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
	Action string      `json:"action,omitempty"`
	Key    string      `json:"key,omitempty"`
	Item   *SearchItem `json:"item,omitempty"`
	Query  string      `json:"q"`
	Mode   string      `json:"mode"`
}

type SearchItem struct {
	Type       string `json:"type"`
	Title      string `json:"title"`
	Sub        string `json:"sub"`
	Path       string `json:"path"`
	Exec       string `json:"exec"`
	WorkDir    string `json:"work_dir,omitempty"`
	Terminal   bool   `json:"terminal,omitempty"`
	Icon        string `json:"icon,omitempty"`
	DesktopID   string `json:"desktop_id,omitempty"`
	DesktopPath string `json:"desktop_path,omitempty"`
	Categories  string `json:"categories,omitempty"`
	Binary      string `json:"binary,omitempty"`
}

type SearchResponse struct {
	Results []SearchItem `json:"results"`
}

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

var categoryTabs = []struct {
	Key   string
	Label string
}{
	{"all", "All"},
	{"app", "Apps"},
	{"tool", "Commands"},
	{"file", "Files"},
	{"note", "Docs"},
}

type model struct {
	query         string
	cursor        int
	activeTab     int
	allResults    []SearchItem
	filteredItems []SearchItem
	searching     bool
	seq           int
	width         int
	height        int
	lastLatencyMs int64
	statusBanner  string
}

func sendDaemonAction(req SearchRequest) error {
	conn, err := net.DialTimeout("unix", socketPath, 400*time.Millisecond)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))

	reqBytes, err := json.Marshal(req)
	if err != nil {
		return err
	}
	reqBytes = append(reqBytes, '\n')
	if _, err := conn.Write(reqBytes); err != nil {
		return err
	}

	scanner := bufio.NewScanner(conn)
	scanner.Scan()
	return scanner.Err()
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
	return tea.Tick(200*time.Millisecond, func(time.Time) tea.Msg {
		return debounceMsg{seq: seq, query: q}
	})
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

func (m model) Init() tea.Cmd {
	return queryDaemon("", "fast")
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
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
		if msg.mode == "deep" {
			m.searching = false
		}
		if msg.err != nil {
			m.statusBanner = "daemon offline"
			return m, nil
		}
		m.statusBanner = ""
		m.lastLatencyMs = msg.latencyMs
		m.allResults = msg.results
		m.rebuildItems()
		return m, nil

	case tea.KeyMsg:
		switch msg.Type {
		case tea.KeyEsc:
			return m, tea.Quit

		case tea.KeyCtrlC:
			if m.query != "" {
				m.query = ""
				m.cursor = 0
				m.seq++
				m.searching = false
				return m, queryDaemon("", "fast")
			}
			return m, tea.Quit

		case tea.KeyTab:
			m.activeTab = (m.activeTab + 1) % len(categoryTabs)
			m.cursor = 0
			m.rebuildItems()
			return m, nil

		case tea.KeyShiftTab:
			m.activeTab = (m.activeTab - 1 + len(categoryTabs)) % len(categoryTabs)
			m.cursor = 0
			m.rebuildItems()
			return m, nil

		case tea.KeyUp, tea.KeyCtrlP:
			if len(m.filteredItems) > 0 {
				m.cursor = (m.cursor - 1 + len(m.filteredItems)) % len(m.filteredItems)
			}
			return m, nil

		case tea.KeyDown, tea.KeyCtrlN:
			if len(m.filteredItems) > 0 {
				m.cursor = (m.cursor + 1) % len(m.filteredItems)
			}
			return m, nil

		case tea.KeyEnter:
			if len(m.filteredItems) > 0 && m.cursor < len(m.filteredItems) {
				target := m.filteredItems[m.cursor]
				if err := sendDaemonAction(SearchRequest{Action: "launch", Item: &target}); err != nil && target.Exec != "" {
					cmd := exec.Command("sh", "-c", "setsid -f "+target.Exec+" >/dev/null 2>&1 || "+target.Exec+" >/dev/null 2>&1 &")
					_ = cmd.Start()
				}
				return m, tea.Quit
			}
			return m, nil

		case tea.KeyCtrlY:
			if len(m.filteredItems) > 0 && m.cursor < len(m.filteredItems) {
				target := m.filteredItems[m.cursor]
				clip := target.Path
				if clip == "" {
					clip = target.Exec
				}
				_ = exec.Command("sh", "-c", fmt.Sprintf("printf '%%s' %q | wl-copy 2>/dev/null || printf '%%s' %q | xclip -selection clipboard 2>/dev/null", clip, clip)).Run()
				m.statusBanner = "copied to clipboard"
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
			m.seq++
			return m, tea.Batch(queryDaemon(m.query, "fast"), scheduleDebounce(m.seq, m.query))

		case tea.KeyRunes:
			m.query += string(msg.Runes)
			m.cursor = 0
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
	default:
		return "◫", "Doc"
	}
}

func (m model) View() string {
	if m.width == 0 {
		m.width = 110
		m.height = 30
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
	if len(m.filteredItems) > 0 && m.cursor < len(m.filteredItems) {
		rightBody = renderPreviewPane(m.filteredItems[m.cursor], m.query, rightWidth-2, paneHeight)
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
		"↑↓ navigate • Enter open • Tab category • Ctrl+C clear/quit • Ctrl+Y copy • Ctrl+O folder • Esc quit",
	)
	footerPad := max(1, m.width-2-lipgloss.Width(keysHelp)-lipgloss.Width(counterPill))
	footer := keysHelp + strings.Repeat(" ", footerPad) + counterPill

	return lipgloss.JoinVertical(lipgloss.Left,
		searchBar,
		lipgloss.JoinHorizontal(lipgloss.Top, leftPane, rightPane),
		footer,
	)
}

func main() {
	m := model{}

	p := tea.NewProgram(m, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "ctx-tui error: %v\n", err)
		os.Exit(1)
	}
}
