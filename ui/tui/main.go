package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

var socketPath = resolveSocketPath()

func resolveSocketPath() string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return filepath.Join(dir, "ctx.sock")
	}
	return fmt.Sprintf("/tmp/ctx-%d.sock", os.Getuid())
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

type uiMode int

const (
	modeSearch uiMode = iota
	modeTerminal
	modeClip
)

type debounceMsg struct {
	seq   int
	query string
}

type resultsMsg struct {
	query     string
	mode      string
	results   []SearchItem
	latencyMs int64
	err       error
}

type logsMsg struct {
	sessionID string
	logs      string
	err       error
}

type logsTickMsg struct {
	sessionID string
}

var categoryTabs = []struct {
	Key   string
	Label string
}{
	{"all", "All"},
	{"app", "Apps"},
	{"tool", "Commands"},
	{"file", "Files"},
	{"note", "Docs"},
	{"exec", "Exec"},
	{"proc", "Tasks"},
	{"clip", "Clip"},
}

type procStatusMsg struct {
	key    string
	status string
}

type procCacheEntry struct {
	status    string
	fetchedAt time.Time
}

type model struct {
	query           string
	cursor          int
	activeTab       int
	allResults      []SearchItem
	filteredItems   []SearchItem
	searching       bool
	seq             int
	width           int
	height          int
	lastLatencyMs   int64
	statusBanner    string
	mode            uiMode
	activeSession   *PTYSession
	activeLogs      string
	activeLogID     string
	clipPreviewID   string
	clipPreviewText string
	previewScroll   int
	clipViewID      string
	clipViewTitle   string
	clipViewText    string
	clipViewBinary  bool
	clipViewScroll  int
	clipCopiedUntil time.Time
	procCache       map[string]procCacheEntry
}

func sendDaemonRPC(req SearchRequest) (SearchResponse, error) {
	conn, err := net.DialTimeout("unix", socketPath, 400*time.Millisecond)
	if err != nil {
		return SearchResponse{}, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	reqBytes, err := json.Marshal(req)
	if err != nil {
		return SearchResponse{}, err
	}
	reqBytes = append(reqBytes, '\n')
	if _, err := conn.Write(reqBytes); err != nil {
		return SearchResponse{}, err
	}

	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return SearchResponse{}, err
		}
		return SearchResponse{}, fmt.Errorf("no response from daemon")
	}

	var resp SearchResponse
	if err := json.Unmarshal(scanner.Bytes(), &resp); err != nil {
		return SearchResponse{}, err
	}
	if resp.Error != "" {
		return resp, fmt.Errorf("%s", resp.Error)
	}
	return resp, nil
}

func sendDaemonAction(req SearchRequest) error {
	_, err := sendDaemonRPC(req)
	return err
}

func copyTextToClipboard(text string) error {
	if wl, err := exec.LookPath("wl-copy"); err == nil {
		cmd := exec.Command(wl)
		cmd.Stdin = strings.NewReader(text)
		if err := cmd.Run(); err == nil {
			return nil
		}
	}
	if xc, err := exec.LookPath("xclip"); err == nil {
		cmd := exec.Command(xc, "-selection", "clipboard")
		cmd.Stdin = strings.NewReader(text)
		if err := cmd.Run(); err == nil {
			return nil
		}
	}
	return fmt.Errorf("no clipboard tool (wl-copy/xclip) available")
}

func copyClipItem(id, fallbackText string, isBinary bool) error {
	if id != "" {
		if err := sendDaemonAction(SearchRequest{Action: "clip_copy", SessionID: id}); err == nil {
			return nil
		} else if isBinary || fallbackText == "" {
			return err
		}
	}
	if fallbackText != "" && !isBinary {
		return copyTextToClipboard(fallbackText)
	}
	return fmt.Errorf("nothing to copy")
}

func fetchDaemonLogs(sessionID string) tea.Cmd {
	return func() tea.Msg {
		resp, err := sendDaemonRPC(SearchRequest{
			Action:    "get_logs",
			SessionID: sessionID,
		})
		return logsMsg{
			sessionID: sessionID,
			logs:      resp.Logs,
			err:       err,
		}
	}
}

func scheduleLogTick(sessionID string) tea.Cmd {
	return tea.Tick(500*time.Millisecond, func(time.Time) tea.Msg {
		return logsTickMsg{sessionID: sessionID}
	})
}

func queryDaemon(q, mode string) tea.Cmd {
	return func() tea.Msg {
		start := time.Now()
		conn, err := net.DialTimeout("unix", socketPath, 400*time.Millisecond)
		if err != nil {
			return resultsMsg{query: q, mode: mode, err: err}
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

		reqBytes, _ := json.Marshal(SearchRequest{Query: q, Mode: mode})
		reqBytes = append(reqBytes, '\n')
		if _, err := conn.Write(reqBytes); err != nil {
			return resultsMsg{query: q, mode: mode, err: err}
		}

		scanner := bufio.NewScanner(conn)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		if !scanner.Scan() {
			return resultsMsg{query: q, mode: mode, err: fmt.Errorf("no response from daemon")}
		}

		var resp SearchResponse
		if err := json.Unmarshal(scanner.Bytes(), &resp); err != nil {
			return resultsMsg{query: q, mode: mode, err: err}
		}
		return resultsMsg{
			query:     q,
			mode:      mode,
			results:   resp.Results,
			latencyMs: time.Since(start).Milliseconds(),
		}
	}
}

func scheduleDebounce(seq int, q string) tea.Cmd {
	return tea.Tick(300*time.Millisecond, func(time.Time) tea.Msg {
		return debounceMsg{seq: seq, query: q}
	})
}

func itemKey(item SearchItem) string {
	if item.Path != "" {
		return item.Type + ":" + item.Path
	}
	if item.SessionID != "" && (item.Type == "clip" || item.Type == "proc" || item.Type == "exec") {
		return item.Type + ":" + item.SessionID
	}
	return item.Type + ":" + item.Title + ":" + item.Exec
}

func (m *model) rebuildItems() {
	tabKey := categoryTabs[m.activeTab].Key
	if tabKey == "all" {
		m.filteredItems = m.allResults
	} else {
		var filtered []SearchItem
		for _, item := range m.allResults {
			if item.Type == tabKey {
				filtered = append(filtered, item)
			}
		}
		m.filteredItems = filtered
	}

	if m.cursor >= len(m.filteredItems) {
		m.cursor = max(0, len(m.filteredItems)-1)
	}
}

func (m model) countByTab(tabKey string) int {
	if tabKey == "all" {
		return len(m.allResults)
	}
	count := 0
	for _, item := range m.allResults {
		if item.Type == tabKey {
			count++
		}
	}
	return count
}

func (m *model) cycleTab(dir int) {
	n := len(categoryTabs)
	for step := 1; step < n; step++ {
		idx := (m.activeTab + (step*dir)%n + n) % n
		if m.countByTab(categoryTabs[idx].Key) > 0 {
			m.activeTab = idx
			m.cursor = 0
			m.previewScroll = 0
			m.rebuildItems()
			return
		}
	}
}

func (m *model) scrollPreviewDown(step int) {
	if len(m.filteredItems) == 0 || m.cursor >= len(m.filteredItems) {
		return
	}
	w, h := m.width, m.height
	if w == 0 {
		w, h = 110, 30
	}
	paneHeight := max(12, h-7)
	leftWidth := (w - 4) / 2
	rightWidth := w - leftWidth - 4
	_, maxScroll, _ := renderPreviewPane(m.filteredItems[m.cursor], m.query, m.activeLogs, m.clipPreviewText, m.currentProcStatus(), rightWidth-2, paneHeight, m.previewScroll)
	m.previewScroll = min(maxScroll, m.previewScroll+step)
}

func procCacheKey(item SearchItem) string {
	if item.DesktopID != "" {
		return item.DesktopID
	}
	if item.Binary != "" {
		return item.Binary
	}
	return item.Title
}

func (m model) currentProcStatus() string {
	if len(m.filteredItems) == 0 || m.cursor >= len(m.filteredItems) {
		return ""
	}
	item := m.filteredItems[m.cursor]
	if item.Type != "app" || m.procCache == nil {
		return ""
	}
	if entry, ok := m.procCache[procCacheKey(item)]; ok {
		return entry.status
	}
	return ""
}

func (m model) maybeFetchProcStatus() tea.Cmd {
	if len(m.filteredItems) == 0 || m.cursor >= len(m.filteredItems) {
		return nil
	}
	item := m.filteredItems[m.cursor]
	if item.Type != "app" {
		return nil
	}
	key := procCacheKey(item)
	if m.procCache != nil {
		if entry, ok := m.procCache[key]; ok && time.Since(entry.fetchedAt) < 2*time.Second {
			return nil
		}
	}
	return func() tea.Msg {
		return procStatusMsg{key: key, status: inspectAppProcess(item)}
	}
}

func (m model) Init() tea.Cmd {
	return queryDaemon("", "fast")
}

func (m *model) syncLogPolling() tea.Cmd {
	if m.mode == modeSearch && len(m.filteredItems) > 0 && m.cursor < len(m.filteredItems) {
		target := m.filteredItems[m.cursor]
		if target.Type == "proc" && target.SessionID != "" {
			m.clipPreviewID = ""
			m.clipPreviewText = ""
			if m.activeLogID != target.SessionID {
				m.activeLogID = target.SessionID
				m.activeLogs = ""
				return tea.Batch(fetchDaemonLogs(target.SessionID), scheduleLogTick(target.SessionID))
			}
			return nil
		}
		if target.Type == "clip" && target.SessionID != "" {
			m.activeLogID = ""
			m.activeLogs = ""
			if target.Binary == "true" {
				m.clipPreviewID = ""
				m.clipPreviewText = ""
				return nil
			}
			if m.clipPreviewID != target.SessionID {
				m.clipPreviewID = target.SessionID
				m.clipPreviewText = ""
				return fetchClip(target.SessionID)
			}
			return nil
		}
	}
	m.activeLogID = ""
	m.activeLogs = ""
	m.clipPreviewID = ""
	m.clipPreviewText = ""
	return nil
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.mode == modeTerminal && m.activeSession != nil {
		switch msg := msg.(type) {
		case tea.WindowSizeMsg:
			m.width = msg.Width
			m.height = msg.Height
			m.activeSession.Resize(max(20, m.width-4), max(6, m.height-4))
			return m, nil

		case ptyOutputMsg:
			if msg.id == m.activeSession.ID {
				return m, waitForPTYActivity(m.activeSession)
			}
			return m, nil

		case ptyExitMsg:
			return m, nil

		case tea.KeyMsg:
			switch msg.Type {
			case tea.KeyCtrlQ:
				m.activeSession.Detach()
				m.activeSession = nil
				m.mode = modeSearch
				return m, queryDaemon(m.query, "fast")

			case tea.KeyCtrlX:
				id := m.activeSession.ID
				m.activeSession.Detach()
				m.activeSession = nil
				m.mode = modeSearch
				_ = sendDaemonAction(SearchRequest{Action: "kill_session", SessionID: id})
				return m, queryDaemon(m.query, "fast")

			default:
				if b := keyMsgToBytes(msg); len(b) > 0 {
					m.activeSession.WriteInput(b)
				}
				return m, nil
			}
		}
		return m, nil
	}

	if m.mode == modeClip {
		switch msg := msg.(type) {
		case tea.WindowSizeMsg:
			m.width = msg.Width
			m.height = msg.Height
			return m, nil

		case clipmsg:
			if msg.id == m.clipViewID {
				m.clipViewText = msg.text
			}
			return m, nil

		case tea.KeyMsg:
			switch msg.Type {
			case tea.KeyEsc, tea.KeyCtrlQ:
				m.mode = modeSearch
				return m, nil

			case tea.KeyUp, tea.KeyCtrlP, tea.KeyShiftUp:
				m.clipViewScroll = max(0, m.clipViewScroll-1)
				return m, nil

			case tea.KeyDown, tea.KeyCtrlN, tea.KeyShiftDown:
				m.scrollClipModalDown(1)
				return m, nil

			case tea.KeyPgUp, tea.KeyCtrlU:
				step := max(3, (m.height-4)/2)
				m.clipViewScroll = max(0, m.clipViewScroll-step)
				return m, nil

			case tea.KeyPgDown, tea.KeyCtrlD:
				step := max(3, (m.height-4)/2)
				m.scrollClipModalDown(step)
				return m, nil

			case tea.KeyCtrlY:
				if err := copyClipItem(m.clipViewID, m.clipViewText, m.clipViewBinary); err != nil {
					m.statusBanner = err.Error()
				} else {
					m.statusBanner = ""
					m.clipCopiedUntil = time.Now().Add(2 * time.Second)
				}
				return m, nil

			case tea.KeyCtrlX:
				if m.clipViewID != "" {
					_ = sendDaemonAction(SearchRequest{Action: "clip_delete", SessionID: m.clipViewID})
					m.clipPreviewID = ""
					m.clipPreviewText = ""
					m.mode = modeSearch
					return m, queryDaemon(m.query, "fast")
				}
				return m, nil
			}
		}
		return m, nil
	}

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case procStatusMsg:
		if m.procCache == nil {
			m.procCache = make(map[string]procCacheEntry)
		}
		m.procCache[msg.key] = procCacheEntry{status: msg.status, fetchedAt: time.Now()}
		return m, nil

	case debounceMsg:
		if msg.seq == m.seq && strings.TrimSpace(msg.query) != "" {
			m.searching = true
			return m, queryDaemon(msg.query, "deep")
		}
		return m, nil

	case resultsMsg:
		if msg.query != m.query {
			return m, nil
		}
		if msg.err != nil {
			if msg.mode == "deep" {
				m.searching = false
				return m, nil
			}
			m.statusBanner = "daemon offline"
			return m, nil
		}
		m.statusBanner = ""
		if msg.mode == "deep" {
			m.searching = false
			seen := make(map[string]bool, len(m.allResults))
			for _, item := range m.allResults {
				seen[itemKey(item)] = true
			}
			for _, item := range msg.results {
				k := itemKey(item)
				if !seen[k] {
					seen[k] = true
					m.allResults = append(m.allResults, item)
				}
			}
		} else {
			m.lastLatencyMs = msg.latencyMs
			m.allResults = msg.results
		}
		m.rebuildItems()
		return m, tea.Batch(m.syncLogPolling(), m.maybeFetchProcStatus())

	case logsMsg:
		if msg.sessionID == m.activeLogID && msg.err == nil {
			m.activeLogs = msg.logs
		}
		return m, nil

	case clipmsg:
		if msg.id == m.clipPreviewID {
			m.clipPreviewText = msg.text
			m.previewScroll = 0
		}
		return m, nil

	case logsTickMsg:
		if m.mode == modeSearch && len(m.filteredItems) > 0 && m.cursor < len(m.filteredItems) {
			target := m.filteredItems[m.cursor]
			if target.Type == "proc" && target.SessionID == msg.sessionID && m.activeLogID == msg.sessionID {
				return m, tea.Batch(fetchDaemonLogs(msg.sessionID), scheduleLogTick(msg.sessionID))
			}
		}
		return m, nil

	case tea.KeyMsg:
		switch msg.Type {
		case tea.KeyEsc:
			return m, tea.Quit

		case tea.KeyCtrlC, tea.KeyCtrlY:
			if len(m.filteredItems) > 0 && m.cursor < len(m.filteredItems) {
				target := m.filteredItems[m.cursor]
				if target.Type == "clip" {
					fallback := target.Title
					if m.clipPreviewID == target.SessionID && m.clipPreviewText != "" {
						fallback = m.clipPreviewText
					}
					if err := copyClipItem(target.SessionID, fallback, target.Binary == "true"); err != nil {
						m.statusBanner = err.Error()
					} else {
						m.statusBanner = "copied to clipboard"
					}
					return m, nil
				}
				clip := target.Path
				if clip == "" {
					clip = target.Exec
				}
				if err := copyTextToClipboard(clip); err != nil {
					m.statusBanner = err.Error()
				} else {
					m.statusBanner = "copied to clipboard"
				}
			}
			return m, nil

		case tea.KeyCtrlF:
			if len(m.filteredItems) > 0 && m.cursor < len(m.filteredItems) {
				target := m.filteredItems[m.cursor]
				if target.Type != "app" && target.Type != "tool" {
					m.statusBanner = "only apps & tools can be pinned"
					return m, nil
				}
				if resp, err := sendDaemonRPC(SearchRequest{Action: "toggle_fav", Item: &target}); err == nil {
					if resp.Logs == "pinned" {
						m.statusBanner = "★ pinned"
					} else {
						m.statusBanner = resp.Logs
					}
					if strings.TrimSpace(m.query) == "" {
						return m, queryDaemon("", "fast")
					}
					return m, queryDaemon(m.query, "fast")
				}
			}
			return m, nil

		case tea.KeyCtrlB:
			for idx, tab := range categoryTabs {
				if tab.Key == "proc" {
					m.activeTab = idx
					break
				}
			}
			m.query = ""
			m.cursor = 0
			m.previewScroll = 0
			m.seq++
			m.searching = false
			m.rebuildItems()
			return m, tea.Batch(queryDaemon("", "fast"), m.syncLogPolling())

		case tea.KeyTab:
			m.cycleTab(1)
			return m, tea.Batch(m.syncLogPolling(), m.maybeFetchProcStatus())

		case tea.KeyShiftTab:
			m.cycleTab(-1)
			return m, tea.Batch(m.syncLogPolling(), m.maybeFetchProcStatus())

		case tea.KeyUp, tea.KeyCtrlP:
			if len(m.filteredItems) > 0 {
				m.cursor = (m.cursor - 1 + len(m.filteredItems)) % len(m.filteredItems)
				m.previewScroll = 0
			}
			return m, tea.Batch(m.syncLogPolling(), m.maybeFetchProcStatus())

		case tea.KeyDown, tea.KeyCtrlN:
			if len(m.filteredItems) > 0 {
				m.cursor = (m.cursor + 1) % len(m.filteredItems)
				m.previewScroll = 0
			}
			return m, tea.Batch(m.syncLogPolling(), m.maybeFetchProcStatus())

		case tea.KeyPgUp, tea.KeyCtrlU:
			step := max(3, (m.height-7)/2)
			m.previewScroll = max(0, m.previewScroll-step)
			return m, nil

		case tea.KeyShiftUp:
			m.previewScroll = max(0, m.previewScroll-1)
			return m, nil

		case tea.KeyPgDown, tea.KeyCtrlD:
			step := max(3, (m.height-7)/2)
			m.scrollPreviewDown(step)
			return m, nil

		case tea.KeyShiftDown:
			m.scrollPreviewDown(1)
			return m, nil

		case tea.KeyCtrlX:
			if len(m.filteredItems) > 0 && m.cursor < len(m.filteredItems) {
				target := m.filteredItems[m.cursor]
				if target.Type == "clip" && target.SessionID != "" {
					_ = sendDaemonAction(SearchRequest{Action: "clip_delete", SessionID: target.SessionID})
					m.clipPreviewID = ""
					m.clipPreviewText = ""
					return m, queryDaemon(m.query, "fast")
				}
				if target.SessionID != "" {
					_ = sendDaemonAction(SearchRequest{Action: "kill_session", SessionID: target.SessionID})
					return m, queryDaemon(m.query, "fast")
				}
			}
			return m, m.maybeFetchProcStatus()

		case tea.KeyEnter:
			if len(m.filteredItems) > 0 && m.cursor < len(m.filteredItems) {
				target := m.filteredItems[m.cursor]
				cols := max(20, m.width-4)
				rows := max(6, m.height-4)

				if target.SessionID != "" && target.Type == "exec" {
					sess, err := attachDaemonPTY(target.SessionID, target.Title, cols, rows)
					if err != nil {
						m.statusBanner = err.Error()
						return m, nil
					}
					m.activeSession = sess
					m.mode = modeTerminal
					return m, waitForPTYActivity(sess)
				}

				if target.Type == "exec" {
					if target.Terminal != msg.Alt {
						resp, err := sendDaemonRPC(SearchRequest{
							Action: "run_pty",
							Item:   &target,
							Cols:   uint16(cols),
							Rows:   uint16(rows),
						})
						if err != nil {
							m.statusBanner = err.Error()
							return m, nil
						}
						sess, err := attachDaemonPTY(resp.SessionID, target.Title, cols, rows)
						if err != nil {
							m.statusBanner = err.Error()
							return m, nil
						}
						m.activeSession = sess
						m.mode = modeTerminal
						return m, waitForPTYActivity(sess)
					}
					resp, err := sendDaemonRPC(SearchRequest{Action: "run_bg", Item: &target})
					if err != nil {
						m.statusBanner = err.Error()
						return m, nil
					}
					m.statusBanner = "running in background"
					return m, tea.Batch(
						queryDaemon(m.query, "fast"),
						tea.Tick(60*time.Millisecond, func(time.Time) tea.Msg {
							return logsMsg{sessionID: resp.SessionID, logs: ""}
						}))
				}

				if target.Type == "proc" {
					return m, fetchDaemonLogs(target.SessionID)
				}

				if target.Type == "clip" {
					m.mode = modeClip
					m.clipViewID = target.SessionID
					m.clipViewTitle = target.Title
					m.clipViewBinary = (target.Binary == "true")
					m.clipViewScroll = 0
					m.clipCopiedUntil = time.Time{}
					if m.clipPreviewID == target.SessionID && m.clipPreviewText != "" {
						m.clipViewText = m.clipPreviewText
						return m, nil
					}
					m.clipViewText = target.Title
					if !m.clipViewBinary && target.SessionID != "" {
						return m, fetchClip(target.SessionID)
					}
					return m, nil
				}

				if err := sendDaemonAction(SearchRequest{Action: "launch", Item: &target}); err != nil && target.Exec != "" {
					cmd := exec.Command("sh", "-c", "setsid -f "+target.Exec+" >/dev/null 2>&1 || "+target.Exec+" >/dev/null 2>&1 &")
					_ = cmd.Start()
				}
				return m, tea.Quit
			}
			return m, nil

		case tea.KeyCtrlO:
			if len(m.filteredItems) > 0 && m.cursor < len(m.filteredItems) {
				target := m.filteredItems[m.cursor]
				if target.Path != "" {
					dir := filepath.Dir(target.Path)
					_ = exec.Command("xdg-open", dir).Start()
					return m, tea.Quit
				}
			}
			return m, nil

		case tea.KeyBackspace, tea.KeyDelete:
			if len(m.query) > 0 {
				runes := []rune(m.query)
				m.query = string(runes[:len(runes)-1])
				m.cursor = 0
				m.previewScroll = 0
				m.seq++
				if strings.TrimSpace(m.query) == "" {
					m.searching = false
					return m, queryDaemon("", "fast")
				}
				return m, tea.Batch(queryDaemon(m.query, "fast"), scheduleDebounce(m.seq, m.query))
			}
			return m, nil

		case tea.KeySpace:
			m.query += " "
			m.cursor = 0
			m.previewScroll = 0
			m.seq++
			return m, tea.Batch(queryDaemon(m.query, "fast"), scheduleDebounce(m.seq, m.query))

		case tea.KeyRunes:
			m.query += string(msg.Runes)
			m.cursor = 0
			m.previewScroll = 0
			m.seq++
			return m, tea.Batch(queryDaemon(m.query, "fast"), scheduleDebounce(m.seq, m.query))
		}
	}
	return m, nil
}

func typeGlyphAndBadge(t string) (string, string) {
	switch t {
	case "app":
		return "❖", "App"
	case "tool":
		return ">_", "Cmd"
	case "file":
		return "▤", "File"
	case "exec":
		return "⌘", "EXEC"
	case "proc":
		return "⚙", "TASK"
	case "clip":
		return "⎘", "Clip"
	default:
		return "◫", "Doc"
	}
}

func (m *model) scrollClipModalDown(step int) {
	w, h := m.width, m.height
	if w == 0 {
		w, h = 110, 30
	}
	availLines := max(4, h-4)
	body := m.clipViewText
	if m.clipViewBinary {
		body = m.clipViewTitle + "\n\nBinary/Image payload — press Ctrl+Y to copy to Wayland clipboard."
	}
	wrapped := lipgloss.NewStyle().Width(max(16, w-6)).Render(body)
	_, _, _, _, maxScroll := sliceScrollableText(wrapped, m.clipViewScroll, availLines)
	m.clipViewScroll = min(maxScroll, m.clipViewScroll+step)
}

func renderClipModalView(m model) string {
	accent := lipgloss.Color("#89b4fa")
	green := lipgloss.Color("#a6e3a1")
	dim := lipgloss.Color("#7f849c")
	textCol := lipgloss.Color("#cdd6f4")

	body := m.clipViewText
	if m.clipViewBinary {
		body = m.clipViewTitle + "\n\nBinary/Image payload — press Ctrl+Y to copy to Wayland clipboard."
	}
	if body == "" {
		body = m.clipViewTitle
	}

	availLines := max(4, m.height-4)
	wrapped := lipgloss.NewStyle().Foreground(textCol).Width(max(16, m.width-6)).Render(body)
	visible, s, end, total, maxScroll := sliceScrollableText(wrapped, m.clipViewScroll, availLines)

	var badges []string
	if time.Now().Before(m.clipCopiedUntil) {
		badges = append(badges, lipgloss.NewStyle().Foreground(green).Bold(true).Render("✓ COPIED"))
	} else if m.statusBanner != "" {
		badges = append(badges, lipgloss.NewStyle().Foreground(dim).Render("["+m.statusBanner+"]"))
	}
	if maxScroll > 0 {
		badges = append(badges, lipgloss.NewStyle().Foreground(dim).Render(fmt.Sprintf("Lines %d-%d/%d", s+1, end, total)))
	}
	rightHeader := strings.Join(badges, "  ")

	headerLeft := lipgloss.NewStyle().Foreground(accent).Bold(true).Render("⎘ Clipboard Entry #" + m.clipViewID)
	spacer := max(1, m.width-4-lipgloss.Width(headerLeft)-lipgloss.Width(rightHeader))
	header := headerLeft + strings.Repeat(" ", spacer) + rightHeader

	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(accent).
		Padding(0, 1).
		Width(m.width - 2).
		Height(availLines).
		Render(visible)

	footer := lipgloss.NewStyle().Foreground(dim).Render(
		"↑↓/PgUp/PgDn scroll • Ctrl+Y copy • Ctrl+X delete • Esc back",
	)
	return lipgloss.JoinVertical(lipgloss.Left, header, box, footer)
}

func (m model) View() string {
	if m.width == 0 {
		m.width = 110
		m.height = 30
	}
	if m.mode == modeTerminal && m.activeSession != nil {
		return renderEmbeddedTerminalView(m.activeSession, m.width, m.height)
	}
	if m.mode == modeClip {
		return renderClipModalView(m)
	}

	accent := lipgloss.Color("#89b4fa")
	borderCol := lipgloss.Color("#45475a")
	selBg := lipgloss.Color("#26263a")
	dim := lipgloss.Color("#7f849c")
	textCol := lipgloss.Color("#cdd6f4")

	modeLabel := fmt.Sprintf("[instant • %d matches]", len(m.filteredItems))
	if m.searching {
		modeLabel = "[ml searching...]"
	} else if m.lastLatencyMs > 0 && strings.TrimSpace(m.query) != "" {
		modeLabel = fmt.Sprintf("[semantic search • %dms • %d matches]", m.lastLatencyMs, len(m.filteredItems))
	}
	if m.statusBanner != "" {
		modeLabel = fmt.Sprintf("[%s]", m.statusBanner)
	}

	leftPrompt := fmt.Sprintf("> %s█", m.query)
	rightStatus := lipgloss.NewStyle().Foreground(dim).Render(modeLabel)
	spacer := max(1, m.width-6-lipgloss.Width(leftPrompt)-lipgloss.Width(rightStatus))

	searchBar := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(accent).
		Padding(0, 1).
		Width(m.width - 2).
		Render(leftPrompt + strings.Repeat(" ", spacer) + rightStatus)

	var pills []string
	for idx, tab := range categoryTabs {
		label := fmt.Sprintf(" %s (%d) ", tab.Label, m.countByTab(tab.Key))
		if idx == m.activeTab {
			pills = append(pills, lipgloss.NewStyle().
				Background(accent).
				Foreground(lipgloss.Color("#11111b")).
				Bold(true).
				Render(label))
		} else {
			pills = append(pills, lipgloss.NewStyle().
				Background(lipgloss.Color("#1e1e2e")).
				Foreground(dim).
				Render(label))
		}
	}
	tabsRow := strings.Join(pills, " ")

	paneHeight := max(12, m.height-7)
	leftWidth := (m.width - 4) / 2
	rightWidth := m.width - leftWidth - 4

	maxVisibleRows := max(3, (paneHeight-3)/3)
	startIdx := 0
	if m.cursor >= maxVisibleRows {
		startIdx = m.cursor - maxVisibleRows + 1
	}
	endIdx := min(len(m.filteredItems), startIdx+maxVisibleRows)

	var itemBlocks []string
	itemBlocks = append(itemBlocks, tabsRow, "")

	if len(m.filteredItems) == 0 {
		itemBlocks = append(itemBlocks, lipgloss.NewStyle().Foreground(dim).Render("  No matching entries."))
	} else {
		for i := startIdx; i < endIdx; i++ {
			item := m.filteredItems[i]
			glyph, badgeText := typeGlyphAndBadge(item.Type)
			selected := (i == m.cursor)

			pointer := "  "
			if selected {
				pointer = "▶ "
			}

			badge := lipgloss.NewStyle().
				Border(lipgloss.NormalBorder(), false, true, false, true).
				BorderForeground(borderCol).
				Foreground(accent).
				Padding(0, 1).
				Render(badgeText)

			availTextW := max(12, leftWidth-16)
			title := item.Title
			if len(title) > availTextW {
				title = title[:availTextW-3] + "..."
			}
			sub := item.Sub
			if len(sub) > availTextW {
				sub = sub[:availTextW-3] + "..."
			}

			titleStyle := lipgloss.NewStyle().Foreground(textCol).Bold(true)
			if selected {
				titleStyle = titleStyle.Foreground(accent)
			}
			subStyle := lipgloss.NewStyle().Foreground(dim)

			textColBlock := lipgloss.JoinVertical(lipgloss.Left,
				fmt.Sprintf("%s%s  %s", pointer, glyph, titleStyle.Render(title)),
				fmt.Sprintf("     %s", subStyle.Render(sub)),
			)

			padW := max(1, leftWidth-6-lipgloss.Width(textColBlock)-lipgloss.Width(badge))
			rowContent := textColBlock + strings.Repeat(" ", padW) + badge

			rowStyle := lipgloss.NewStyle().Width(leftWidth-4).Padding(0, 1)
			if selected {
				rowStyle = rowStyle.Background(selBg)
			}
			itemBlocks = append(itemBlocks, rowStyle.Render(rowContent))
		}
	}

	leftPane := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderCol).
		Width(leftWidth).
		Height(paneHeight).
		Padding(0, 1).
		Render(strings.Join(itemBlocks, "\n"))

	var rightBody string
	var sixel *sixelPlacement
	if len(m.filteredItems) > 0 && m.cursor < len(m.filteredItems) {
		rightBody, _, sixel = renderPreviewPane(m.filteredItems[m.cursor], m.query, m.activeLogs, m.clipPreviewText, m.currentProcStatus(), rightWidth-2, paneHeight, m.previewScroll)
	} else {
		rightBody = lipgloss.NewStyle().Foreground(dim).Render("Select an item to preview.")
	}

	rightPane := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderCol).
		Width(rightWidth).
		Height(paneHeight).
		Padding(0, 1).
		Render(rightBody)

	counter := fmt.Sprintf(" %d/%d ", min(len(m.filteredItems), m.cursor+1), len(m.filteredItems))
	if len(m.filteredItems) == 0 {
		counter = " 0/0 "
	}
	counterPill := lipgloss.NewStyle().
		Background(lipgloss.Color("#26263a")).
		Foreground(accent).
		Bold(true).
		Render(counter)

	keysHelp := lipgloss.NewStyle().Foreground(dim).Render(
		"↑↓ nav • Enter open • Tab cat • Ctrl+F pin • Ctrl+B tasks • Ctrl+C copy • Esc quit",
	)
	footerPad := max(1, m.width-2-lipgloss.Width(keysHelp)-lipgloss.Width(counterPill))
	footer := keysHelp + strings.Repeat(" ", footerPad) + counterPill

	frame := lipgloss.JoinVertical(lipgloss.Left,
		searchBar,
		lipgloss.JoinHorizontal(lipgloss.Top, leftPane, rightPane),
		footer,
	)
	if sixel != nil && sixel.seq != "" {
		row := lipgloss.Height(searchBar) + 2 + sixel.rowOffset
		col := leftWidth + 5
		frame += fmt.Sprintf("\x1b7\x1b[%d;%dH%s\x1b8", row, col, sixel.seq)
	}
	return frame
}

func main() {
	m := model{}

	p := tea.NewProgram(m, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "ctx-tui error: %v\n", err)
		os.Exit(1)
	}
}

type clipmsg struct {
	id   string
	text string
}

func fetchClip(id string) tea.Cmd {
	return func() tea.Msg {
		conn, err := net.DialTimeout("unix", socketPath, 300*time.Millisecond)
		if err != nil {
			return clipmsg{id: id}
		}
		defer conn.Close()
		req, _ := json.Marshal(SearchRequest{Action: "clip_decode", SessionID: id})
		_, _ = conn.Write(append(req, '\n'))
		scanner := bufio.NewScanner(conn)
		scanner.Buffer(make([]byte, 0, 64*1024), 512*1024)
		if scanner.Scan() {
			var resp SearchResponse
			if json.Unmarshal(scanner.Bytes(), &resp) == nil {
				return clipmsg{id: id, text: resp.Logs}
			}
		}
		return clipmsg{id: id}
	}
}
