package main

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/fsnotify/fsnotify"
	_ "modernc.org/sqlite"
)

var (
	socketPath = resolveSocketPath()
	projectDir = resolveProjectDir()
	pythonBin  = resolvePythonBin(projectDir)
)

func resolveSocketPath() string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return filepath.Join(dir, "ctx.sock")
	}
	return fmt.Sprintf("/tmp/ctx-%d.sock", os.Getuid())
}

func resolveProjectDir() string {
	if env := os.Getenv("CTX_PROJECT_DIR"); env != "" {
		return env
	}
	if cwd, err := os.Getwd(); err == nil {
		if _, err := os.Stat(filepath.Join(cwd, "ctx", "cli.py")); err == nil {
			return cwd
		}
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(filepath.Dir(exe))
		if _, err := os.Stat(filepath.Join(dir, "ctx", "cli.py")); err == nil {
			return dir
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		dir := filepath.Join(home, ".ctx")
		_ = os.MkdirAll(dir, 0o755)
		return dir
	}
	return os.TempDir()
}

func resolvePythonBin(root string) string {
	venvPy := filepath.Join(root, "ctx", "venv", "bin", "python")
	if _, err := os.Stat(venvPy); err == nil {
		return venvPy
	}
	if home, err := os.UserHomeDir(); err == nil {
		installVenvPy := filepath.Join(home, ".local", "share", "recall", "venv", "bin", "python")
		if _, err := os.Stat(installVenvPy); err == nil {
			return installVenvPy
		}
	}
	if py3, err := exec.LookPath("python3"); err == nil {
		return py3
	}
	return "python"
}

type ToolEntry struct {
	Label    string
	Cmd      string
	Terminal bool
}
type Config struct {
	Watch       []string
	IncludeExt  map[string]bool
	ExcludeExt  map[string]bool
	IgnoreDirs  map[string]bool
	IgnoreFiles []string
	Tools       []ToolEntry
	DebounceMs  int
	MaxSizeMB   int64
}
type SearchRequest struct {
	Action    string      `json:"action,omitempty"`
	Key       string      `json:"key,omitempty"`
	Item      *SearchItem `json:"item,omitempty"`
	Query     string      `json:"q"`
	Mode      string      `json:"mode"`
	SessionID string      `json:"session_id,omitempty"`
	Cols      uint16      `json:"cols,omitempty"`
	Rows      uint16      `json:"rows,omitempty"`
}

type SearchItem struct {
	Type        string `json:"type"`
	Title       string `json:"title"`
	Sub         string `json:"sub"`
	Path        string `json:"path"`
	Exec        string `json:"exec"`
	WorkDir     string `json:"work_dir,omitempty"`
	Terminal    bool   `json:"terminal,omitempty"`
	Icon        string `json:"icon,omitempty"`
	DesktopID   string `json:"desktop_id,omitempty"`
	DesktopPath string `json:"desktop_path,omitempty"`
	Categories  string `json:"categories,omitempty"`
	Binary      string `json:"binary,omitempty"`
	SessionID   string `json:"session_id,omitempty"`
}

type SearchResponse struct {
	Results   []SearchItem `json:"results"`
	SessionID string       `json:"session_id,omitempty"`
	Logs      string       `json:"logs,omitempty"`
	Error     string       `json:"error,omitempty"`
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, p[2:])
	}
	return p
}

func loadConfig() Config {
	home, _ := os.UserHomeDir()

	cfgPath := filepath.Join(home, ".ctx", "config.txt")
	if _, err := os.Stat(cfgPath); err != nil {
		cfgPath = filepath.Join(projectDir, "config")
	}
	cfg := Config{
		IncludeExt: make(map[string]bool),
		ExcludeExt: make(map[string]bool),
		IgnoreDirs: map[string]bool{
			".git": true, "node_modules": true, "__pycache__": true, ".venv": true, "venv": true,
		},
		DebounceMs: 2000,
		MaxSizeMB:  15,
	}

	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return cfg
	}
	section := ""
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			continue
		}
		switch section {
		case "watch":
			cfg.Watch = append(cfg.Watch, expandHome(line))
		case "include_ext":
			cfg.IncludeExt[strings.ToLower(line)] = true
		case "exclude_ext":
			cfg.ExcludeExt[strings.ToLower(line)] = true
		case "ignore_dirs":
			cfg.IgnoreDirs[line] = true
		case "ignore_files":
			cfg.IgnoreFiles = append(cfg.IgnoreFiles, line)
		case "tools":
			if parts := strings.SplitN(line, "|", 3); len(parts) >= 2 {
				term := len(parts) == 3 && strings.EqualFold(strings.TrimSpace(parts[2]), "terminal")
				cfg.Tools = append(cfg.Tools, ToolEntry{
					Label:    strings.TrimSpace(parts[0]),
					Cmd:      strings.TrimSpace(parts[1]),
					Terminal: term,
				})
			}
		case "settings":
			if kv := strings.SplitN(line, "=", 2); len(kv) == 2 {
				k := strings.TrimSpace(kv[0])
				v := strings.TrimSpace(kv[1])
				if k == "debounce_ms" {
					if n, err := strconv.Atoi(v); err == nil {
						cfg.DebounceMs = n
					}
				} else if k == "max_file_size_mb" {
					if n, err := strconv.ParseInt(v, 10, 64); err == nil {
						cfg.MaxSizeMB = n
					}
				}
			}
		}
	}
	return cfg
}

func shouldIndex(path string, cfg Config) bool {
	base := filepath.Base(path)
	if strings.HasPrefix(base, ".") || strings.HasPrefix(base, "~$") {
		return false
	}
	for _, pattern := range cfg.IgnoreFiles {
		if matched, err := filepath.Match(pattern, base); err == nil && matched {
			return false
		}
	}
	for _, part := range strings.Split(filepath.Dir(path), string(os.PathSeparator)) {
		if cfg.IgnoreDirs[part] {
			return false
		}
	}
	ext := strings.ToLower(filepath.Ext(base))
	if len(cfg.IncludeExt) > 0 && !cfg.IncludeExt[ext] {
		return false
	}
	if ext != "" && cfg.ExcludeExt[ext] {
		return false
	}
	if info, err := os.Stat(path); err == nil {
		if info.IsDir() || info.Size() == 0 || info.Size() > cfg.MaxSizeMB*1024*1024 {
			return false
		}
	}
	return true
}

func fastSearch(query string, cfg Config, db *sql.DB, appCache *AppCache, frecency *FreStore, sup *Supervisor, paths *PathResolver, wifiCache *WifiCache, zenCache *ZenCache) []SearchItem {
	q := strings.ToLower(strings.TrimSpace(query))
	var out []SearchItem
	seen := make(map[string]bool)

	addUnique := func(item SearchItem) {
		k := itemfrekey(item)
		if !seen[k] {
			seen[k] = true
			out = append(out, item)
		}
	}
	if q != "" && sup != nil {
		for _, item := range sup.ListItems(query) {
			addUnique(item)
		}
	}

	for _, app := range appCache.List() {
		if q == "" ||
			strings.Contains(strings.ToLower(app.Name), q) ||
			strings.Contains(strings.ToLower(app.Comment), q) ||
			strings.Contains(strings.ToLower(app.Keywords), q) {
			addUnique(SearchItem{
				Type:        "app",
				Title:       app.Name,
				Sub:         app.Comment,
				Exec:        app.Exec,
				WorkDir:     app.WorkDir,
				Terminal:    app.Terminal,
				Icon:        app.Icon,
				DesktopID:   app.DesktopID,
				DesktopPath: app.DesktopPath,
				Categories:  app.Categories,
				Binary:      app.Binary,
			})
		}
	}

	if q != "" {
		for _, clipItem := range listClipboardItems(query, 20) {
			addUnique(clipItem)
		}
		isSSQuery := q == "ss" || strings.Contains("screenshot", q) || strings.Contains("screenshots", q)
		for _, t := range cfg.Tools {
			lowerLabel := strings.ToLower(t.Label)
			if strings.Contains(lowerLabel, q) || (q == "ss" && strings.Contains(lowerLabel, "screenshot")) {
				addUnique(SearchItem{
					Type:     "tool",
					Title:    t.Label,
					Sub:      t.Cmd,
					Exec:     t.Cmd,
					Terminal: t.Terminal,
				})
			}
		}

		if db != nil {
			if rows, err := db.Query("SELECT path FROM files"); err == nil {
				defer rows.Close()
				for rows.Next() {
					var fpath string
					if err := rows.Scan(&fpath); err == nil {
						fname := filepath.Base(fpath)
						if strings.Contains(strings.ToLower(fname), q) {
							addUnique(SearchItem{
								Type:  "file",
								Title: fname,
								Sub:   fpath,
								Path:  fpath,
								Exec:  fmt.Sprintf(`xdg-open %q`, fpath),
							})
						}
					}
				}
			}
		}

		for _, wdir := range cfg.Watch {
			entries, err := os.ReadDir(wdir)
			if err != nil {
				continue
			}
			dirMatch := isSSQuery && strings.Contains(strings.ToLower(wdir), "screenshot")
			for _, ent := range entries {
				if ent.IsDir() {
					continue
				}
				ext := strings.ToLower(filepath.Ext(ent.Name()))
				if ext != ".png" && ext != ".jpg" && ext != ".jpeg" && ext != ".gif" && ext != ".webp" {
					continue
				}
				if dirMatch || strings.Contains(strings.ToLower(ent.Name()), q) {
					fpath := filepath.Join(wdir, ent.Name())
					addUnique(SearchItem{
						Type:  "file",
						Title: ent.Name(),
						Sub:   fpath,
						Path:  fpath,
						Exec:  fmt.Sprintf(`xdg-open %q`, fpath),
					})
				}
			}
		}
	}

	if strings.HasPrefix(q, ">") || strings.HasPrefix(q, "=") {
		return buildFallbackItems(query)
	}

	rankSearchItems(out, q, frecency)
	if q == "" {
		if len(out) > 15 {
			out = out[:15]
		}
		var toolItems []SearchItem
		for _, t := range cfg.Tools {
			toolItems = append(toolItems, SearchItem{
				Type:     "tool",
				Title:    t.Label,
				Sub:      t.Cmd,
				Exec:     t.Cmd,
				Terminal: t.Terminal,
			})
		}
		rankSearchItems(toolItems, "", frecency)
		for _, ti := range toolItems {
			addUnique(ti)
		}
		if sup != nil {
			for _, task := range sup.ListItems("") {
				addUnique(task)
			}
		}
		for _, clip := range listClipboardItems("", 15) {
			addUnique(clip)
		}
		fileCount := 0
		if db != nil {
			if rows, err := db.Query("SELECT path FROM files ORDER BY mtime DESC LIMIT 15"); err == nil {
				defer rows.Close()
				for rows.Next() && fileCount < 15 {
					var fpath string
					if err := rows.Scan(&fpath); err == nil {
						fname := filepath.Base(fpath)
						addUnique(SearchItem{
							Type:  "file",
							Title: fname,
							Sub:   fpath,
							Path:  fpath,
							Exec:  fmt.Sprintf(`xdg-open %q`, fpath),
						})
						fileCount++
					}
				}
			}
		}
		for _, wdir := range cfg.Watch {
			if fileCount >= 15 {
				break
			}
			if !strings.Contains(strings.ToLower(wdir), "screenshot") {
				continue
			}
			entries, err := os.ReadDir(wdir)
			if err != nil {
				continue
			}
			for i := len(entries) - 1; i >= 0 && fileCount < 15; i-- {
				ent := entries[i]
				if ent.IsDir() {
					continue
				}
				ext := strings.ToLower(filepath.Ext(ent.Name()))
				if ext != ".png" && ext != ".jpg" && ext != ".jpeg" && ext != ".gif" && ext != ".webp" {
					continue
				}
				fpath := filepath.Join(wdir, ent.Name())
				addUnique(SearchItem{
					Type:  "file",
					Title: ent.Name(),
					Sub:   fpath,
					Path:  fpath,
					Exec:  fmt.Sprintf(`xdg-open %q`, fpath),
				})
				fileCount++
			}
		}
		return out
	}

	if wifiCache != nil {
		for _, w := range wifiCache.Search(q) {
			addUnique(w)
		}
	}
	if zenCache != nil {
		for _, z := range zenCache.Search(q) {
			addUnique(z)
		}
	}
	if paths != nil {
		if execItem, ok := paths.DetectSearchItem(query); ok {
			addUnique(execItem)
		}
	}
	for _, fb := range buildFallbackItems(query) {
		addUnique(fb)
	}
	return out
}

type DeepWorker struct {
	mu      sync.Mutex
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	scanner *bufio.Scanner
}

func (w *DeepWorker) ensureStarted() error {
	if w.cmd != nil && w.cmd.Process != nil {
		return nil
	}
	cmd := exec.Command(pythonBin, "-m", "ctx.cli", "serve")
	cmd.Dir = projectDir

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start serve worker: %w", err)
	}

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	if !scanner.Scan() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return fmt.Errorf("serve worker failed ready handshake: %s", strings.TrimSpace(stderr.String()))
	}

	w.cmd = cmd
	w.stdin = stdin
	w.scanner = scanner
	log.Printf("Deep search worker ready (PID %d)", cmd.Process.Pid)
	return nil
}

func (w *DeepWorker) reset() {
	if w.stdin != nil {
		_ = w.stdin.Close()
	}
	if w.cmd != nil && w.cmd.Process != nil {
		_ = w.cmd.Process.Kill()
		_ = w.cmd.Wait()
	}
	w.cmd = nil
	w.stdin = nil
	w.scanner = nil
}

func (w *DeepWorker) Query(query string, top int) []SearchItem {
	w.mu.Lock()
	defer w.mu.Unlock()

	if err := w.ensureStarted(); err != nil {
		log.Printf("deepSearch worker error: %v", err)
		return []SearchItem{}
	}

	reqBytes, _ := json.Marshal(struct {
		Q   string `json:"q"`
		Top int    `json:"top"`
	}{Q: query, Top: top})
	reqBytes = append(reqBytes, '\n')

	if _, err := w.stdin.Write(reqBytes); err != nil {
		w.reset()
		if err := w.ensureStarted(); err != nil {
			log.Printf("deepSearch restart error: %v", err)
			return []SearchItem{}
		}
		if _, err := w.stdin.Write(reqBytes); err != nil {
			w.reset()
			return []SearchItem{}
		}
	}

	if !w.scanner.Scan() {
		w.reset()
		return []SearchItem{}
	}

	var resp SearchResponse
	if err := json.Unmarshal(w.scanner.Bytes(), &resp); err != nil {
		log.Printf("deepSearch JSON parse error: %v", err)
		return []SearchItem{}
	}
	if resp.Results == nil {
		return []SearchItem{}
	}
	return resp.Results
}

func startSocketServer(cfg Config, db *sql.DB, worker *DeepWorker, appCache *AppCache, fre *FreStore, sup *Supervisor, paths *PathResolver, wifiCache *WifiCache, zenCache *ZenCache) {
	_ = os.Remove(socketPath)
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		log.Fatalf("failed to listen on %s: %v", socketPath, err)
	}
	defer ln.Close()
	log.Printf("Listening on %s", socketPath)

	for {
		conn, err := ln.Accept()
		if err != nil {
			continue
		}
		go func(c net.Conn) {
			defer c.Close()
			scanner := bufio.NewScanner(c)
			for scanner.Scan() {
				var req SearchRequest
				if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
					continue
				}

				switch req.Action {
				case "record":
					if req.Key != "" {
						fre.RecordLaunch(SearchItem{
							DesktopID: strings.TrimPrefix(req.Key, "app:"),
							Path:      strings.TrimPrefix(req.Key, "path:"),
							Title:     req.Key,
						})
					}
					_, _ = c.Write([]byte(`{"results":[]}` + "\n"))
					continue

				case "launch":
					if req.Item != nil {
						fre.RecordLaunch(*req.Item)
						executeItem(*req.Item, appCache)
					}
					_, _ = c.Write([]byte(`{"results":[]}` + "\n"))
					continue

				case "run_bg":
					if req.Item != nil {
						proc, err := sup.StartBG(req.Item.Exec, req.Item.WorkDir)
						if err != nil {
							b, _ := json.Marshal(SearchResponse{Error: err.Error()})
							_, _ = c.Write(append(b, '\n'))
						} else {
							b, _ := json.Marshal(SearchResponse{SessionID: proc.ID})
							_, _ = c.Write(append(b, '\n'))
						}
					}
					continue

				case "run_pty":
					if req.Item != nil {
						sess, err := sup.StartPTY(req.Item.Exec, req.Item.WorkDir, req.Cols, req.Rows)
						if err != nil {
							b, _ := json.Marshal(SearchResponse{Error: err.Error()})
							_, _ = c.Write(append(b, '\n'))
						} else {
							b, _ := json.Marshal(SearchResponse{SessionID: sess.ID})
							_, _ = c.Write(append(b, '\n'))
						}
					}
					continue

				case "attach_pty":
					sup.AttachPTYConn(c, req.SessionID, req.Cols, req.Rows)
					return

				case "kill_session":
					sup.Kill(req.SessionID)
					_, _ = c.Write([]byte(`{"results":[]}` + "\n"))
					continue

				case "get_logs":
					b, _ := json.Marshal(SearchResponse{Logs: sup.getlogs(req.SessionID)})
					_, _ = c.Write(append(b, '\n'))
					continue

				case "clip_list":
					items := listClipboardItems(req.Query, 80)
					b, _ := json.Marshal(SearchResponse{Results: items})
					_, _ = c.Write(append(b, '\n'))
					continue

				case "clip_decode":
					txt := decodeClipboardItem(req.SessionID)
					b, _ := json.Marshal(SearchResponse{Logs: txt})
					_, _ = c.Write(append(b, '\n'))
					continue

				case "clip_copy":
					if err := copyClipboardItemToWayland(req.SessionID); err != nil {
						b, _ := json.Marshal(SearchResponse{Error: err.Error()})
						_, _ = c.Write(append(b, '\n'))
					} else {
						_, _ = c.Write([]byte(`{"results":[]}` + "\n"))
					}
					continue

				case "clip_delete":
					_ = deleteClipboardItem(req.SessionID)
					_, _ = c.Write([]byte(`{"results":[]}` + "\n"))
					continue
				case "toggle_fav":
					msg := "only apps & tools can be pinned"
					if req.Item != nil && (req.Item.Type == "app" || req.Item.Type == "tool") {
						if fre.ToggleFavorite(*req.Item) {
							msg = "pinned"
						} else {
							msg = "unpinned"
						}
					}
					b, _ := json.Marshal(SearchResponse{Logs: msg})
					_, _ = c.Write(append(b, '\n'))
					continue
				}

				var results []SearchItem
				if req.Mode == "deep" {
					results = deepsearchhelper(req.Query, cfg, db, worker, appCache, fre, sup, paths, wifiCache, zenCache)
				} else {
					results = fastSearch(req.Query, cfg, db, appCache, fre, sup, paths, wifiCache, zenCache)
				}

				respBytes, _ := json.Marshal(SearchResponse{Results: results})
				respBytes = append(respBytes, '\n')
				_, _ = c.Write(respBytes)
			}
		}(conn)
	}
}

func startWatcher(cfg Config) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		log.Fatalf("fsnotify error: %v", err)
	}
	defer watcher.Close()

	addRecursive := func(root string) {
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if cfg.IgnoreDirs[d.Name()] || (p != root && strings.HasPrefix(d.Name(), ".")) {
					return filepath.SkipDir
				}
				_ = watcher.Add(p)
			}
			return nil
		})
	}

	var watchDirs []string
	for _, w := range cfg.Watch {
		if _, err := os.Stat(w); err == nil {
			addRecursive(w)
			watchDirs = append(watchDirs, w)
			log.Printf("Watching: %s", w)
		}
	}

	if len(watchDirs) > 0 {
		go func(dirs []string) {
			for _, dir := range dirs {
				cmd := exec.Command(pythonBin, "-m", "ctx.cli", "index", dir)
				cmd.Dir = projectDir
				if out, err := cmd.CombinedOutput(); err != nil {
					log.Printf("startup sync %s error: %v\n%s", dir, err, string(out))
				} else {
					log.Printf("Startup sync complete: %s", dir)
				}
			}
		}(watchDirs)
	}

	var mu sync.Mutex
	pending := make(map[string]bool)
	var timer *time.Timer

	flush := func() {
		mu.Lock()
		if len(pending) == 0 {
			mu.Unlock()
			return
		}
		batch := make([]string, 0, len(pending))
		for p := range pending {
			batch = append(batch, p)
		}
		pending = make(map[string]bool)
		mu.Unlock()

		args := append([]string{"-m", "ctx.cli", "index-files"}, batch...)
		cmd := exec.Command(pythonBin, args...)
		cmd.Dir = projectDir
		if out, err := cmd.CombinedOutput(); err != nil {
			log.Printf("index-files error: %v\n%s", err, string(out))
		} else {
			log.Printf("Indexed batch (%d files)", len(batch))
		}
	}

	for {
		select {
		case event, ok := <-watcher.Events:
			if !ok {
				return
			}
			if event.Has(fsnotify.Create) {
				if info, err := os.Stat(event.Name); err == nil && info.IsDir() {
					addRecursive(event.Name)
					continue
				}
			}
			if event.Has(fsnotify.Remove) || event.Has(fsnotify.Rename) || shouldIndex(event.Name, cfg) {
				mu.Lock()
				pending[event.Name] = true
				if timer != nil {
					timer.Stop()
				}
				timer = time.AfterFunc(time.Duration(cfg.DebounceMs)*time.Millisecond, flush)
				mu.Unlock()
			}
		case err, ok := <-watcher.Errors:
			if !ok {
				return
			}
			log.Printf("watcher error: %v", err)
		}
	}
}

func main() {
	cfg := loadConfig()
	dbPath := filepath.Join(projectDir, "index.db")

	dsn := fmt.Sprintf("file:%s?mode=ro&_pragma=busy_timeout(3000)&_pragma=journal_mode(WAL)", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		log.Printf("warning: could not open db at %s: %v", dbPath, err)
	} else {
		defer db.Close()
	}

	worker := &DeepWorker{}
	go func() {
		worker.mu.Lock()
		defer worker.mu.Unlock()
		if err := worker.ensureStarted(); err != nil {
			log.Printf("warning: initial deep worker start failed: %v", err)
		}
	}()

	appCache := newAppCache()
	fre := loadFStore()
	sup := newSupervisor()
	paths := newresolve()
	wifiCache := newWifiCache()
	zenCache := newZenCache()

	go startSocketServer(cfg, db, worker, appCache, fre, sup, paths, wifiCache, zenCache)
	startWatcher(cfg)
}

func deepsearchhelper(query string, cfg Config, db *sql.DB, worker *DeepWorker, appcache *AppCache, fre *FreStore, sup *Supervisor, paths *PathResolver, wifiCache *WifiCache, zenCache *ZenCache) []SearchItem {
	q := strings.ToLower(strings.TrimSpace(query))
	if strings.HasPrefix(q, ">") || strings.HasPrefix(q, "=") {
		return buildFallbackItems(query)
	}
	base := fastSearch(query, cfg, db, appcache, fre, sup, paths, wifiCache, zenCache)
	seen := make(map[string]bool, len(base))
	for _, item := range base {
		seen[itemfrekey(item)] = true
	}
	for _, item := range worker.Query(query, 6) {
		k := itemfrekey(item)
		if !seen[k] {
			seen[k] = true
			base = append(base, item)
		}
	}
	rankSearchItems(base, q, fre)

	if execItem, ok := paths.DetectSearchItem(query); ok {
		k := itemfrekey(execItem)
		if !seen[k] {
			seen[k] = true
			base = append([]SearchItem{execItem}, base...)
		}
	}
	return base
}

func splitExecArgs(raw string) []string {
	var args []string
	var cur strings.Builder
	var quote rune
	escaped := false

	for _, r := range raw {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' && quote != '\'' {
			escaped = true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		if r == '"' || r == '\'' {
			quote = r
			continue
		}
		if r == ' ' || r == '\t' {
			if cur.Len() > 0 {
				args = append(args, cur.String())
				cur.Reset()
			}
			continue
		}
		cur.WriteRune(r)
	}
	if cur.Len() > 0 {
		args = append(args, cur.String())
	}
	return args
}

func resolveTerminalEmulator() string {
	if env := os.Getenv("TERMINAL"); env != "" {
		if p, err := exec.LookPath(env); err == nil {
			return p
		}
	}
	for _, term := range []string{"foot", "kitty", "alacritty", "wezterm", "gnome-terminal", "konsole", "xfce4-terminal", "xterm"} {
		if p, err := exec.LookPath(term); err == nil {
			return p
		}
	}
	return ""
}

func openFileWithDefault(filePath string, appCache *AppCache) *exec.Cmd {
	if filePath == "" {
		return nil
	}
	// Check if the default MIME handler is a terminal application (e.g. micro, vim, nvim)
	if mimeOut, err := exec.Command("xdg-mime", "query", "filetype", filePath).Output(); err == nil {
		mimeType := strings.TrimSpace(string(mimeOut))
		if mimeType != "" {
			if defOut, err := exec.Command("xdg-mime", "query", "default", mimeType).Output(); err == nil {
				desktopID := strings.TrimSpace(string(defOut))
				if app, ok := appCache.FindByDesktopID(desktopID); ok && app.Terminal {
					term := resolveTerminalEmulator()
					args := splitExecArgs(app.Exec)
					if term != "" && len(args) > 0 {
						termArgs := append([]string{"-e"}, args...)
						termArgs = append(termArgs, filePath)
						return exec.Command(term, termArgs...)
					}
				}
			}
		}
	}

	if gioBin, err := exec.LookPath("gio"); err == nil {
		return exec.Command(gioBin, "open", filePath)
	}
	return exec.Command("xdg-open", filePath)
}

var sessionEnvKeys = map[string]bool{
	"WAYLAND_DISPLAY":              true,
	"DISPLAY":                      true,
	"XAUTHORITY":                   true,
	"XDG_SESSION_TYPE":             true,
	"XDG_CURRENT_DESKTOP":          true,
	"XDG_SESSION_DESKTOP":          true,
	"XDG_SESSION_ID":               true,
	"XDG_SESSION_PATH":             true,
	"XDG_SEAT":                     true,
	"XDG_SEAT_PATH":                true,
	"XDG_VTNR":                     true,
	"XDG_RUNTIME_DIR":              true,
	"DBUS_SESSION_BUS_ADDRESS":     true,
	"NIRI_SOCKET":                  true,
	"HYPRLAND_INSTANCE_SIGNATURE":  true,
	"SWAYSOCK":                     true,
	"QT_QPA_PLATFORM":              true,
	"GDK_BACKEND":                  true,
	"EGL_PLATFORM":                 true,
	"ELECTRON_OZONE_PLATFORM_HINT": true,
	"MOZ_ENABLE_WAYLAND":           true,
	"SDL_VIDEODRIVER":              true,
}

func buildGuiEnv() []string {
	envMap := make(map[string]string)
	var keys []string
	setEnv := func(k, v string, overwrite bool) {
		if _, exists := envMap[k]; !exists {
			keys = append(keys, k)
			envMap[k] = v
		} else if overwrite {
			envMap[k] = v
		}
	}

	for _, e := range os.Environ() {
		if k, v, ok := strings.Cut(e, "="); ok {
			setEnv(k, v, true)
		}
	}

	// Pull live graphical session variables from systemd --user (ctx-daemon
	// often starts before the compositor imports WAYLAND_DISPLAY / XDG_SESSION_TYPE).
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "systemctl", "--user", "show-environment").Output(); err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			if k, v, ok := strings.Cut(line, "="); ok && k != "" {
				setEnv(k, unquoteSystemdEnv(v), sessionEnvKeys[k])
			}
		}
	}

	runtimeDir := envMap["XDG_RUNTIME_DIR"]
	if runtimeDir == "" {
		runtimeDir = fmt.Sprintf("/run/user/%d", os.Getuid())
		setEnv("XDG_RUNTIME_DIR", runtimeDir, true)
	}
	if envMap["DBUS_SESSION_BUS_ADDRESS"] == "" {
		busPath := filepath.Join(runtimeDir, "bus")
		if _, err := os.Stat(busPath); err == nil {
			setEnv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+busPath, true)
		}
	}
	if envMap["WAYLAND_DISPLAY"] == "" {
		if matches, err := filepath.Glob(filepath.Join(runtimeDir, "wayland-[0-9]*")); err == nil {
			for _, m := range matches {
				if !strings.HasSuffix(m, ".lock") {
					setEnv("WAYLAND_DISPLAY", filepath.Base(m), true)
					break
				}
			}
		}
	}
	if envMap["DISPLAY"] == "" {
		if matches, err := filepath.Glob("/tmp/.X11-unix/X*"); err == nil && len(matches) > 0 {
			for _, m := range matches {
				// Avoid picking up a root-owned display-manager X socket on pure Wayland sessions.
				if info, statErr := os.Stat(m); statErr == nil {
					if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Uid != uint32(os.Getuid()) && envMap["WAYLAND_DISPLAY"] != "" {
						continue
					}
				}
				num := strings.TrimPrefix(filepath.Base(m), "X")
				if num != "" {
					setEnv("DISPLAY", ":"+num, true)
					break
				}
			}
		}
	}
	if envMap["WAYLAND_DISPLAY"] != "" {
		if envMap["XDG_SESSION_TYPE"] == "" {
			setEnv("XDG_SESSION_TYPE", "wayland", true)
		}
		if envMap["ELECTRON_OZONE_PLATFORM_HINT"] == "" {
			setEnv("ELECTRON_OZONE_PLATFORM_HINT", "auto", true)
		}
	}

	env := make([]string, 0, len(keys))
	for _, k := range keys {
		env = append(env, k+"="+envMap[k])
	}
	return env
}

func startDetachedCmd(cmd *exec.Cmd, label string) {
	if cmd == nil {
		return
	}
	if len(cmd.Env) == 0 {
		cmd.Env = buildGuiEnv()
	}
	if devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0); err == nil {
		cmd.Stdin = devNull
		cmd.Stdout = devNull
		cmd.Stderr = devNull
		defer devNull.Close()
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		log.Printf("launch failed (%s): %v", label, err)
		return
	}
	go func() { _ = cmd.Wait() }()
}

func executeItem(target SearchItem, appCache *AppCache) {
	var cmd *exec.Cmd

	switch target.Type {
	case "app":
		if target.Terminal {
			args := splitExecArgs(target.Exec)
			term := resolveTerminalEmulator()
			if term == "" || len(args) == 0 {
				log.Printf("launch failed (%s): no terminal emulator or empty exec", target.Title)
				return
			}
			cmd = exec.Command(term, append([]string{"-e"}, args...)...)
		} else if target.DesktopPath != "" {
			if gioBin, err := exec.LookPath("gio"); err == nil {
				cmd = exec.Command(gioBin, "launch", target.DesktopPath)
			}
		}
		if cmd == nil {
			args := splitExecArgs(target.Exec)
			if len(args) == 0 {
				return
			}
			cmd = exec.Command(args[0], args[1:]...)
		}

	case "file", "note":
		if target.Path != "" {
			cmd = openFileWithDefault(target.Path, appCache)
		} else if target.Exec != "" {
			cmd = exec.Command("sh", "-c", target.Exec)
		}

	default:
		if target.Exec == "" {
			return
		}
		if target.Terminal {
			term := resolveTerminalEmulator()
			if term == "" {
				log.Printf("launch failed (%s): no terminal emulator found", target.Title)
				return
			}
			cmd = exec.Command(term, "-e", "sh", "-c", target.Exec)
		} else {
			cmd = exec.Command("sh", "-c", target.Exec)
		}
	}

	if cmd == nil {
		return
	}
	if target.WorkDir != "" {
		cmd.Dir = target.WorkDir
	}
	cmd.Env = buildAppEnv(target)
	startDetachedCmd(cmd, target.Title)
}