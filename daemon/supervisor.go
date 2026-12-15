package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
)

var interactiveBins = map[string]bool{
	"vim": true, "nvim": true, "vi": true, "nano": true, "emacs": true,
	"htop": true, "btop": true, "top": true, "iotop": true, "nvtop": true,
	"ssh": true, "mosh": true, "telnet": true, "sftp": true, "ftp": true,
	"tmux": true, "screen": true, "less": true, "more": true, "man": true,
	"fzf": true, "ranger": true, "lf": true, "yazi": true, "mc": true,
	"lazygit": true, "lazydocker": true, "k9s": true, "ncdu": true,
	"bash": true, "zsh": true, "fish": true, "sh": true,
	"gdb": true, "lldb": true, "psql": true, "mysql": true, "sqlite3": true,
	"redis-cli": true, "mongosh": true, "bluetoothctl": true, "nmtui": true,
}

type PathResolver struct {
	mu   sync.RWMutex
	bins map[string]string
}

func newresolve() *PathResolver {
	bins := make(map[string]string, 2048)
	for _, dir := range effectivePathDirs() {
		entries, err := os.ReadDir(dir)
		if err != nil {
			log.Print(err)
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if _, exists := bins[name]; exists {
				continue
			}
			full := filepath.Join(dir, name)
			if info, err := os.Stat(full); err == nil && !info.IsDir() && info.Mode()&0111 != 0 {
				bins[name] = full
			}
		}
	}
	return &PathResolver{bins: bins}
}

func effectivePathDirs() []string {
	seen := make(map[string]bool)
	var dirs []string
	add := func(d string) {
		if d != "" && !seen[d] {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}

	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		add(d)
	}
	if home, err := os.UserHomeDir(); err == nil {
		add(filepath.Join(home, ".local", "bin"))
		add(filepath.Join(home, "go", "bin"))
		add(filepath.Join(home, ".cargo", "bin"))
	}
	for _, sysDir := range []string{"/usr/local/sbin", "/usr/local/bin", "/usr/sbin", "/usr/bin", "/sbin", "/bin"} {
		add(sysDir)
	}
	return dirs
}

func (p *PathResolver) Resolve(bin string) (string, bool) {
	if bin == "" {
		return "", false
	}

	p.mu.RLock()
	cached, ok := p.bins[bin]
	p.mu.RUnlock()

	if ok {
		if _, err := os.Stat(cached); err == nil {
			return cached, true
		}
		p.mu.Lock()
		delete(p.bins, bin)
		p.mu.Unlock()
	}
	if found, err := exec.LookPath(bin); err == nil {
		if abs, err := filepath.Abs(found); err == nil {
			found = abs
		}
		p.mu.Lock()
		p.bins[bin] = found
		p.mu.Unlock()
		return found, true
	}
	for _, dir := range effectivePathDirs() {
		full := filepath.Join(dir, bin)
		if info, err := os.Stat(full); err == nil && !info.IsDir() && info.Mode()&0111 != 0 {
			p.mu.Lock()
			p.bins[bin] = full
			p.mu.Unlock()
			return full, true
		}
	}
	return "", false
}

func (p *PathResolver) DetectSearchItem(raw string) (SearchItem, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.HasPrefix(trimmed, ">") || strings.HasPrefix(trimmed, "=") {
		return SearchItem{}, false
	}
	tokens := splitExecArgs(trimmed)
	idx := 0
	for idx < len(tokens) && isEnvTok(tokens[idx]) {
		idx++
	}
	if idx >= len(tokens) {
		return SearchItem{}, false
	}

	bin := tokens[idx]
	args := tokens[idx+1:]
	shellMeta := hasShellMeta(trimmed)

	var resolved string
	if bin == "cd" && shellMeta {
		resolved = "/bin/sh"
	} else {
		var ok bool
		resolved, ok = p.Resolve(bin)
		if !ok {
			return SearchItem{}, false
		}
	}

	base := filepath.Base(resolved)
	interactive := interactiveBins[base]
	if (base == "python" || base == "python3" || base == "node" || base == "irb" || base == "lua") && len(args) == 0 && !shellMeta {
		interactive = true
	}

	sub := "Open in embedded PTY • Alt+Enter / Shift+Enter detached • " + resolved

	return SearchItem{
		Type:     "exec",
		Title:    trimmed,
		Sub:      sub,
		Path:     resolved,
		Exec:     trimmed,
		Binary:   base,
		Terminal: interactive,
	}, true
}

type RingBuffer struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func NewRingBuffer(maxByte int) *RingBuffer {
	return &RingBuffer{max: maxByte}
}

func (r *RingBuffer) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(p) >= r.max {
		r.buf = append([]byte(nil), p[len(p)-r.max:]...)
		return len(p), nil
	}
	if len(r.buf)+len(p) > r.max {
		drop := len(r.buf) + len(p) - r.max
		r.buf = append(r.buf[drop:], p...)
	} else {
		r.buf = append(r.buf, p...)
	}
	return len(p), nil
}

func (r *RingBuffer) Bytes() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]byte(nil), r.buf...)
}

type BGProcess struct {
	ID        string
	CmdLine   string
	WorkDir   string
	StartedAt time.Time
	Logs      *RingBuffer
	mu        sync.Mutex
	cmd       *exec.Cmd
	pid       int
	exited    bool
	exitCode  int
}

type DaemonPTY struct {
	ID        string
	CmdLine   string
	WorkDir   string
	StartedAt time.Time
	Replay    *RingBuffer

	mu       sync.Mutex
	cmd      *exec.Cmd
	ptmx     *os.File
	rows     uint16
	cols     uint16
	exited   bool
	exitCode int
	clients  map[chan []byte]struct{}
}

type Supervisor struct {
	mu    sync.RWMutex
	bg    map[string]*BGProcess
	ptys  map[string]*DaemonPTY
	order []string
}

func newSupervisor() *Supervisor {
	return &Supervisor{
		bg:   make(map[string]*BGProcess),
		ptys: make(map[string]*DaemonPTY),
	}
}

func isEnvTok(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	for i := 0; i < eq; i++ {
		c := tok[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || (i > 0 && c >= '0' && c <= '9')
		if !ok {
			return false
		}
	}
	return true
}

func hasShellMeta(raw string) bool {
	inSingle, inDouble, esc := false, false, false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if esc {
			esc = false
			continue
		}
		if c == '\\' && !inSingle {
			esc = true
			continue
		}
		if c == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if c == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if !inSingle && !inDouble && strings.ContainsRune("|&;><$`", rune(c)) {
			return true
		}
	}
	return false
}

func buildCommand(raw, workDir string, extraEnv []string) *exec.Cmd {
	var cmd *exec.Cmd
	if hasShellMeta(raw) {
		cmd = exec.Command("/bin/sh", "-c", raw)
	} else {
		tokens := splitExecArgs(raw)
		var env []string
		idx := 0
		for idx < len(tokens) && isEnvTok(tokens[idx]) {
			env = append(env, tokens[idx])
			idx++
		}
		if idx >= len(tokens) {
			return nil
		}
		cmd = exec.Command(tokens[idx], tokens[idx+1:]...)
		extraEnv = append(extraEnv, env...)
	}
	env := buildGuiEnv()
	pathEntry := "PATH=" + strings.Join(effectivePathDirs(), string(os.PathListSeparator))
	replacedPath := false
	for i, entry := range env {
		if strings.HasPrefix(entry, "PATH=") {
			env[i] = pathEntry
			replacedPath = true
			break
		}
	}
	if !replacedPath {
		env = append(env, pathEntry)
	}
	cmd.Env = append(env, extraEnv...)
	if workDir != "" {
		cmd.Dir = workDir
	} else if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	return cmd
}

func (s *Supervisor) StartBG(raw, workDir string) (*BGProcess, error) {
	cmd := buildCommand(raw, workDir, nil)
	if cmd == nil {
		return nil, fmt.Errorf("empty command")
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if devNull, err := os.Open(os.DevNull); err == nil {
		cmd.Stdin = devNull
		defer devNull.Close()
	}

	logs := NewRingBuffer(64 * 1024)
	cmd.Stdout = logs
	cmd.Stderr = logs

	if err := cmd.Start(); err != nil {
		return nil, err
	}

	proc := &BGProcess{
		ID:        fmt.Sprintf("bg-%d", time.Now().UnixNano()),
		CmdLine:   raw,
		WorkDir:   cmd.Dir,
		StartedAt: time.Now(),
		Logs:      logs,
		cmd:       cmd,
		pid:       cmd.Process.Pid,
	}

	s.mu.Lock()
	s.bg[proc.ID] = proc
	s.order = append([]string{proc.ID}, s.order...)
	s.mu.Unlock()

	go func() {
		err := cmd.Wait()
		code := 0
		if err != nil {
			if exitErr, ok := err.(*exec.ExitError); ok {
				code = exitErr.ExitCode()
			} else {
				code = -1
			}
		}
		proc.mu.Lock()
		proc.exited = true
		proc.exitCode = code
		proc.mu.Unlock()
	}()

	return proc, nil
}

func (s *Supervisor) StartPTY(raw, workDir string, cols, rows uint16) (*DaemonPTY, error) {
	if cols < 20 {
		cols = 80
	}
	if rows < 6 {
		rows = 24
	}
	cmd := buildCommand(raw, workDir, []string{"TERM=xterm-256color"})
	if cmd == nil {
		return nil, fmt.Errorf("empty command")
	}

	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: rows, Cols: cols})
	if err != nil {
		return nil, err
	}

	sess := &DaemonPTY{
		ID:        fmt.Sprintf("pty-%d", time.Now().UnixNano()),
		CmdLine:   raw,
		WorkDir:   cmd.Dir,
		StartedAt: time.Now(),
		Replay:    NewRingBuffer(64 * 1024),
		cmd:       cmd,
		ptmx:      ptmx,
		rows:      rows,
		cols:      cols,
		clients:   make(map[chan []byte]struct{}),
	}

	s.mu.Lock()
	s.ptys[sess.ID] = sess
	s.order = append([]string{sess.ID}, s.order...)
	s.mu.Unlock()

	go func() {
		buf := make([]byte, 8192)
		for {
			n, rErr := ptmx.Read(buf)
			if n > 0 {
				chunk := append([]byte(nil), buf[:n]...)
				_, _ = sess.Replay.Write(chunk)
				sess.mu.Lock()
				for ch := range sess.clients {
					select {
					case ch <- chunk:
					default:
					}
				}
				sess.mu.Unlock()
			}
			if rErr != nil {
				break
			}
		}
		err := cmd.Wait()
		code := 0
		if err != nil {
			if exitErr, ok := err.(*exec.ExitError); ok {
				code = exitErr.ExitCode()
			} else {
				code = -1
			}
		}
		sess.mu.Lock()
		sess.exited = true
		sess.exitCode = code
		for ch := range sess.clients {
			close(ch)
			delete(sess.clients, ch)
		}
		sess.mu.Unlock()
		_ = ptmx.Close()
	}()

	return sess, nil
}

func (s *Supervisor) Kill(id string) bool {
	s.mu.RLock()
	bg, isBG := s.bg[id]
	p, isPTY := s.ptys[id]
	s.mu.RUnlock()

	if isBG {
		bg.mu.Lock()
		if !bg.exited && bg.pid > 0 {
			_ = syscall.Kill(-bg.pid, syscall.SIGTERM)
			time.AfterFunc(800*time.Millisecond, func() {
				_ = syscall.Kill(-bg.pid, syscall.SIGKILL)
			})
		}
		bg.mu.Unlock()
		return true
	}
	if isPTY {
		p.mu.Lock()
		if !p.exited && p.cmd != nil && p.cmd.Process != nil {
			_ = p.cmd.Process.Signal(syscall.SIGTERM)
		}
		if p.ptmx != nil {
			_ = p.ptmx.Close()
		}
		p.mu.Unlock()
		return true
	}
	return false
}

func (s *Supervisor) getlogs(id string) string {
	s.mu.RLock()
	bg, ok := s.bg[id]
	s.mu.RUnlock()
	if !ok {
		return ""
	}
	return string(bg.Logs.Bytes())
}

func (s *Supervisor) ListItems(query string) []SearchItem {
	q := strings.ToLower(strings.TrimSpace(query))
	s.mu.RLock()
	defer s.mu.RUnlock()

	var out []SearchItem
	for _, id := range s.order {
		if p, ok := s.ptys[id]; ok {
			if q != "" && !strings.Contains(strings.ToLower(p.CmdLine), q) {
				continue
			}
			p.mu.Lock()
			sub := fmt.Sprintf("PTY active • PID %d • Enter to attach", p.cmd.Process.Pid)
			if p.exited {
				sub = fmt.Sprintf("PTY exited (%d) • Enter to view", p.exitCode)
			}
			p.mu.Unlock()
			out = append(out, SearchItem{
				Type:      "exec",
				Title:     p.CmdLine,
				Sub:       sub,
				Exec:      p.CmdLine,
				Terminal:  true,
				SessionID: p.ID,
			})
		} else if b, ok := s.bg[id]; ok {
			if q != "" && !strings.Contains(strings.ToLower(b.CmdLine), q) {
				continue
			}
			b.mu.Lock()
			sub := fmt.Sprintf("BG running • PID %d • Ctrl+X to stop", b.pid)
			if b.exited {
				sub = fmt.Sprintf("BG exited (%d) • logs captured", b.exitCode)
			}
			b.mu.Unlock()
			out = append(out, SearchItem{
				Type:      "proc",
				Title:     b.CmdLine,
				Sub:       sub,
				Exec:      b.CmdLine,
				SessionID: b.ID,
			})
		}
	}
	return out
}

type StreamFrame struct {
	Type string `json:"type"`
	Data string `json:"data,omitempty"`
	Cols uint16 `json:"cols,omitempty"`
	Rows uint16 `json:"rows,omitempty"`
	Code int    `json:"code,omitempty"`
}

func (s *Supervisor) AttachPTYConn(conn net.Conn, id string, cols, rows uint16) {
	s.mu.RLock()
	p, ok := s.ptys[id]
	s.mu.RUnlock()
	if !ok {
		return
	}

	p.mu.Lock()
	if cols >= 20 && rows >= 5 && !p.exited {
		p.cols, p.rows = cols, rows
		_ = pty.Setsize(p.ptmx, &pty.Winsize{Rows: rows, Cols: cols})
	}
	replay := p.Replay.Bytes()
	exited := p.exited
	exitCode := p.exitCode
	ch := make(chan []byte, 64)
	if !exited {
		p.clients[ch] = struct{}{}
	}
	p.mu.Unlock()

	defer func() {
		p.mu.Lock()
		delete(p.clients, ch)
		p.mu.Unlock()
	}()

	var writeMu sync.Mutex
	sendFrame := func(f StreamFrame) error {
		b, _ := json.Marshal(f)
		b = append(b, '\n')
		writeMu.Lock()
		defer writeMu.Unlock()
		_, err := conn.Write(b)
		return err
	}

	if len(replay) > 0 {
		_ = sendFrame(StreamFrame{Type: "out", Data: base64.StdEncoding.EncodeToString(replay)})
	}
	if exited {
		_ = sendFrame(StreamFrame{Type: "exit", Code: exitCode})
		return
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		for chunk := range ch {
			if err := sendFrame(StreamFrame{
				Type: "out",
				Data: base64.StdEncoding.EncodeToString(chunk),
			}); err != nil {
				return
			}
		}
		p.mu.Lock()
		code := p.exitCode
		p.mu.Unlock()
		_ = sendFrame(StreamFrame{Type: "exit", Code: code})
	}()

	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 0, 16*1024), 256*1024)
	for scanner.Scan() {
		var f StreamFrame
		if err := json.Unmarshal(scanner.Bytes(), &f); err != nil {
			continue
		}
		switch f.Type {
		case "in":
			if raw, err := base64.StdEncoding.DecodeString(f.Data); err == nil {
				p.mu.Lock()
				if !p.exited && p.ptmx != nil {
					_, _ = p.ptmx.Write(raw)
				}
				p.mu.Unlock()
			}
		case "resize":
			if f.Cols >= 20 && f.Rows >= 5 {
				p.mu.Lock()
				p.cols, p.rows = f.Cols, f.Rows
				if !p.exited && p.ptmx != nil {
					_ = pty.Setsize(p.ptmx, &pty.Winsize{Rows: f.Rows, Cols: f.Cols})
				}
				p.mu.Unlock()
			}
		}
	}
	<-done
}
