package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/hinshun/vt10x"
)

type ptyOutputMsg struct{ id string }
type ptyExitMsg struct {
	id   string
	code int
}

type StreamFrame struct {
	Type string `json:"type"`
	Data string `json:"data,omitempty"`
	Cols uint16 `json:"cols,omitempty"`
	Rows uint16 `json:"rows,omitempty"`
	Code int    `json:"code,omitempty"`
}

type PTYSession struct {
	ID      string
	Title   string
	conn    net.Conn
	writeMu sync.Mutex

	mu           sync.Mutex
	vt           vt10x.Terminal
	rows         int
	cols         int
	exited       bool
	exitCode     int
	notify       chan struct{}
	historyLines []string
	curLine      strings.Builder
	escState     int
	escBuf       strings.Builder
	pendingCR    bool
	scrollOffset int
	copiedUntil  time.Time
}

func attachDaemonPTY(sessionID, title string, cols, rows int) (*PTYSession, error) {
	if cols < 20 {
		cols = 80
	}
	if rows < 6 {
		rows = 24
	}
	conn, err := net.DialTimeout("unix", socketPath, 500*time.Millisecond)
	if err != nil {
		return nil, err
	}

	handshake, _ := json.Marshal(SearchRequest{
		Action:    "attach_pty",
		SessionID: sessionID,
		Cols:      uint16(cols),
		Rows:      uint16(rows),
	})
	if _, err := conn.Write(append(handshake, '\n')); err != nil {
		_ = conn.Close()
		return nil, err
	}

	sess := &PTYSession{
		ID:     sessionID,
		Title:  title,
		conn:   conn,
		vt:     vt10x.New(vt10x.WithSize(cols, rows)),
		rows:   rows,
		cols:   cols,
		notify: make(chan struct{}, 1),
	}

	go func() {
		scanner := bufio.NewScanner(conn)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			var f StreamFrame
			if err := json.Unmarshal(scanner.Bytes(), &f); err != nil {
				continue
			}
			switch f.Type {
			case "out":
				if raw, err := base64.StdEncoding.DecodeString(f.Data); err == nil {
					sess.mu.Lock()
					_, _ = sess.vt.Write(raw)
					sess.appendOutputLocked(raw)
					sess.mu.Unlock()
					select {
					case sess.notify <- struct{}{}:
					default:
					}
				}
			case "exit":
				sess.mu.Lock()
				sess.exited = true
				sess.exitCode = f.Code
				sess.mu.Unlock()
				select {
				case sess.notify <- struct{}{}:
				default:
				}
				return
			}
		}
	}()

	return sess, nil
}

func waitForPTYActivity(s *PTYSession) tea.Cmd {
	return func() tea.Msg {
		<-s.notify
		s.mu.Lock()
		exited := s.exited
		code := s.exitCode
		s.mu.Unlock()
		if exited {
			return ptyExitMsg{id: s.ID, code: code}
		}
		return ptyOutputMsg{id: s.ID}
	}
}

func (s *PTYSession) sendFrame(f StreamFrame) {
	if s.conn == nil {
		return
	}
	b, _ := json.Marshal(f)
	b = append(b, '\n')
	s.writeMu.Lock()
	_, _ = s.conn.Write(b)
	s.writeMu.Unlock()
}

func (s *PTYSession) Resize(cols, rows int) {
	if cols < 20 || rows < 5 {
		return
	}
	s.mu.Lock()
	if s.cols == cols && s.rows == rows {
		s.mu.Unlock()
		return
	}
	s.cols = cols
	s.rows = rows
	s.vt.Resize(cols, rows)
	s.mu.Unlock()
	s.sendFrame(StreamFrame{Type: "resize", Cols: uint16(cols), Rows: uint16(rows)})
}

func (s *PTYSession) WriteInput(data []byte) {
	s.sendFrame(StreamFrame{Type: "in", Data: base64.StdEncoding.EncodeToString(data)})
}

func (s *PTYSession) Detach() {
	if s.conn != nil {
		_ = s.conn.Close()
	}
}

func (s *PTYSession) IsExited() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exited
}

func (s *PTYSession) MarkCopied() {
	s.mu.Lock()
	s.copiedUntil = time.Now().Add(2 * time.Second)
	s.mu.Unlock()
}

func (s *PTYSession) ScrollBy(delta int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	wrapped := s.wrappedHistoryLocked()
	maxOffset := max(0, len(wrapped)-s.rows)
	s.scrollOffset = max(0, min(maxOffset, s.scrollOffset+delta))
}

func (s *PTYSession) ScrollToTop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	wrapped := s.wrappedHistoryLocked()
	s.scrollOffset = max(0, len(wrapped)-s.rows)
}

func (s *PTYSession) ScrollToBottom() {
	s.mu.Lock()
	s.scrollOffset = 0
	s.mu.Unlock()
}

func (s *PTYSession) FullOutputText() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	lines := make([]string, 0, len(s.historyLines)+1)
	for _, l := range s.historyLines {
		lines = append(lines, stripANSI(l))
	}
	if s.curLine.Len() > 0 {
		lines = append(lines, stripANSI(s.curLine.String()))
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return "$ " + s.Title
	}
	return "$ " + s.Title + "\n" + strings.Join(lines, "\n")
}

func (s *PTYSession) appendOutputLocked(raw []byte) {
	const maxHistoryLines = 10000
	pushLine := func() {
		s.historyLines = append(s.historyLines, s.curLine.String())
		if len(s.historyLines) > maxHistoryLines {
			s.historyLines = s.historyLines[len(s.historyLines)-maxHistoryLines:]
		}
		s.curLine.Reset()
	}

	for _, b := range raw {
		switch s.escState {
		case 1:
			switch b {
			case '[':
				s.escState = 2
				s.escBuf.Reset()
			case ']':
				s.escState = 3
			default:
				s.escState = 0
			}
			continue
		case 2:
			s.escBuf.WriteByte(b)
			if b >= 0x40 && b <= 0x7e {
				if b == 'm' {
					s.curLine.WriteString("\x1b[")
					s.curLine.WriteString(s.escBuf.String())
				}
				s.escState = 0
			}
			continue
		case 3:
			if b == 0x07 {
				s.escState = 0
			} else if b == 0x1b {
				s.escState = 4
			}
			continue
		case 4:
			if b == '\\' {
				s.escState = 0
			} else {
				s.escState = 3
			}
			continue
		}

		if s.pendingCR {
			s.pendingCR = false
			if b == '\n' {
				pushLine()
				continue
			}
			// Standalone \r overwrites the current line (e.g. progress bars).
			s.curLine.Reset()
		}

		switch b {
		case 0x1b:
			s.escState = 1
		case '\r':
			s.pendingCR = true
		case '\n':
			pushLine()
		case '\t':
			s.curLine.WriteString("    ")
		default:
			if b >= 0x20 || b >= 0x80 {
				s.curLine.WriteByte(b)
			}
		}
	}
}

func (s *PTYSession) wrappedHistoryLocked() []string {
	rawLines := make([]string, 0, len(s.historyLines)+1)
	rawLines = append(rawLines, s.historyLines...)
	if s.curLine.Len() > 0 {
		rawLines = append(rawLines, s.curLine.String())
	}

	width := max(1, s.cols)
	var wrapped []string
	for _, line := range rawLines {
		wrapped = append(wrapped, wrapANSILine(line, width)...)
	}
	return wrapped
}

func wrapANSILine(line string, width int) []string {
	if line == "" {
		return []string{""}
	}
	var out []string
	var cur strings.Builder
	vis := 0
	i := 0
	hasANSI := false

	for i < len(line) {
		if line[i] == 0x1b && i+1 < len(line) && line[i+1] == '[' {
			j := i + 2
			for j < len(line) && !(line[j] >= 0x40 && line[j] <= 0x7e) {
				j++
			}
			if j < len(line) {
				cur.WriteString(line[i : j+1])
				hasANSI = true
				i = j + 1
				continue
			}
		}

		// Decode one UTF-8 rune.
		r := rune(line[i])
		sz := 1
		if line[i] >= 0x80 {
			for _, rr := range line[i:] {
				r = rr
				sz = len(string(rr))
				break
			}
		}
		if vis >= width {
			if hasANSI {
				cur.WriteString("\x1b[0m")
			}
			out = append(out, cur.String())
			cur.Reset()
			vis = 0
		}
		cur.WriteRune(r)
		vis++
		i += sz
	}

	if hasANSI {
		cur.WriteString("\x1b[0m")
	}
	out = append(out, cur.String())
	return out
}

func stripANSI(s string) string {
	var out strings.Builder
	out.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && !(s[j] >= 0x40 && s[j] <= 0x7e) {
				j++
			}
			if j < len(s) {
				i = j + 1
				continue
			}
		}
		out.WriteByte(s[i])
		i++
	}
	return out.String()
}

func (s *PTYSession) RenderScreen() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.scrollOffset > 0 {
		wrapped := s.wrappedHistoryLocked()
		total := len(wrapped)
		end := max(0, total-s.scrollOffset)
		start := max(0, end-s.rows)
		visible := wrapped[start:end]

		var out strings.Builder
		for i := 0; i < s.rows; i++ {
			if i < len(visible) {
				out.WriteString(visible[i])
			}
			if i+1 < s.rows {
				out.WriteByte('\n')
			}
		}
		return out.String()
	}

	s.vt.Lock()
	defer s.vt.Unlock()

	cur := s.vt.Cursor()
	cursorVisible := s.vt.CursorVisible() && !s.exited

	var out strings.Builder
	for y := 0; y < s.rows; y++ {
		for x := 0; x < s.cols; x++ {
			cell := s.vt.Cell(x, y)
			ch := cell.Char
			if ch == 0 {
				ch = ' '
			}
			if cursorVisible && cur.X == x && cur.Y == y {
				out.WriteString("\x1b[7m")
				out.WriteRune(ch)
				out.WriteString("\x1b[0m")
				continue
			}

			var codes []string
			if cell.FG != vt10x.DefaultFG {
				if cell.FG < 256 {
					codes = append(codes, fmt.Sprintf("38;5;%d", cell.FG))
				} else {
					codes = append(codes, fmt.Sprintf("38;2;%d;%d;%d", (cell.FG>>16)&0xff, (cell.FG>>8)&0xff, cell.FG&0xff))
				}
			}
			if cell.BG != vt10x.DefaultBG {
				if cell.BG < 256 {
					codes = append(codes, fmt.Sprintf("48;5;%d", cell.BG))
				} else {
					codes = append(codes, fmt.Sprintf("48;2;%d;%d;%d", (cell.BG>>16)&0xff, (cell.BG>>8)&0xff, cell.BG&0xff))
				}
			}
			if len(codes) > 0 {
				out.WriteString("\x1b[" + strings.Join(codes, ";") + "m")
				out.WriteRune(ch)
				out.WriteString("\x1b[0m")
			} else {
				out.WriteRune(ch)
			}
		}
		if y+1 < s.rows {
			out.WriteByte('\n')
		}
	}
	return out.String()
}

func keyMsgToBytes(msg tea.KeyMsg) []byte {
	switch msg.Type {
	case tea.KeyRunes:
		if msg.Alt {
			return append([]byte{0x1b}, []byte(string(msg.Runes))...)
		}
		return []byte(string(msg.Runes))
	case tea.KeySpace:
		return []byte{' '}
	case tea.KeyEnter:
		return []byte{'\r'}
	case tea.KeyBackspace:
		return []byte{0x7f}
	case tea.KeyTab:
		return []byte{'\t'}
	case tea.KeyShiftTab:
		return []byte("\x1b[Z")
	case tea.KeyEsc:
		return []byte{0x1b}
	case tea.KeyUp:
		return []byte("\x1b[A")
	case tea.KeyDown:
		return []byte("\x1b[B")
	case tea.KeyRight:
		return []byte("\x1b[C")
	case tea.KeyLeft:
		return []byte("\x1b[D")
	case tea.KeyHome:
		return []byte("\x1b[H")
	case tea.KeyEnd:
		return []byte("\x1b[F")
	case tea.KeyPgUp:
		return []byte("\x1b[5~")
	case tea.KeyPgDown:
		return []byte("\x1b[6~")
	case tea.KeyDelete:
		return []byte("\x1b[3~")
	case tea.KeyInsert:
		return []byte("\x1b[2~")
	case tea.KeyCtrlC:
		return []byte{0x03}
	case tea.KeyCtrlD:
		return []byte{0x04}
	case tea.KeyCtrlZ:
		return []byte{0x1a}
	case tea.KeyCtrlL:
		return []byte{0x0c}
	case tea.KeyCtrlA:
		return []byte{0x01}
	case tea.KeyCtrlE:
		return []byte{0x05}
	case tea.KeyCtrlK:
		return []byte{0x0b}
	case tea.KeyCtrlU:
		return []byte{0x15}
	case tea.KeyCtrlW:
		return []byte{0x17}
	case tea.KeyCtrlR:
		return []byte{0x12}
	case tea.KeyCtrlP:
		return []byte{0x10}
	case tea.KeyCtrlN:
		return []byte{0x0e}
	case tea.KeyCtrlB:
		return []byte{0x02}
	case tea.KeyCtrlF:
		return []byte{0x06}
	case tea.KeyCtrlY:
		return []byte{0x19}
	case tea.KeyCtrlO:
		return []byte{0x0f}
	}
	return nil
}

func renderEmbeddedTerminalView(sess *PTYSession, width, height int) string {
	accent := lipgloss.Color("#89b4fa")
	green := lipgloss.Color("#a6e3a1")
	yellow := lipgloss.Color("#f9e2af")
	red := lipgloss.Color("#f38ba8")
	dim := lipgloss.Color("#7f849c")

	sess.mu.Lock()
	exited := sess.exited
	code := sess.exitCode
	scrollOffset := sess.scrollOffset
	copied := time.Now().Before(sess.copiedUntil)
	sess.mu.Unlock()

	var badges []string
	if copied {
		badges = append(badges, lipgloss.NewStyle().Foreground(green).Bold(true).Render("✓ COPIED"))
	}
	if scrollOffset > 0 {
		badges = append(badges, lipgloss.NewStyle().Foreground(yellow).Bold(true).Render(fmt.Sprintf("↑ SCROLL (-%dL)", scrollOffset)))
	}

	stateBadge := lipgloss.NewStyle().Foreground(green).Bold(true).Render("● PTY ACTIVE")
	if exited {
		col := dim
		if code != 0 {
			col = red
		}
		stateBadge = lipgloss.NewStyle().Foreground(col).Bold(true).Render(fmt.Sprintf("■ EXITED (%d)", code))
	}
	badges = append(badges, stateBadge)
	rightHeader := strings.Join(badges, "  ")

	headerLeft := lipgloss.NewStyle().Foreground(accent).Bold(true).Render("⌘ " + sess.Title)
	spacer := max(1, width-4-lipgloss.Width(headerLeft)-lipgloss.Width(rightHeader))
	header := headerLeft + strings.Repeat(" ", spacer) + rightHeader

	screenBox := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(accent).
		Padding(0, 1).
		Width(width - 2).
		Render(sess.RenderScreen())

	footer := lipgloss.NewStyle().Foreground(dim).Render(
		"PgUp/PgDn/↑↓ scroll • Ctrl+Y copy cmd+output • Ctrl+Q detach • Ctrl+X kill",
	)
	return lipgloss.JoinVertical(lipgloss.Left, header, screenBox, footer)
}
