package main

import (
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type ZenEntry struct {
	Title    string
	URL      string
	Kind     string // "tab" or "bookmark"
}

type ZenCache struct {
	mu           sync.RWMutex
	tabs         []ZenEntry
	tabsAt       time.Time
	tabsLoading  bool
	marks        []ZenEntry
	marksAt      time.Time
	marksLoading bool
}

var zenQuickSites = []struct {
	Keys  []string
	Title string
	URL   string
}{
	{[]string{"youtube", "yt"}, "YouTube", "https://www.youtube.com"},
	{[]string{"github", "gh"}, "GitHub", "https://github.com"},
	{[]string{"gitlab", "gl"}, "GitLab", "https://gitlab.com"},
	{[]string{"reddit"}, "Reddit", "https://www.reddit.com"},
	{[]string{"gmail", "mail"}, "Gmail", "https://mail.google.com"},
	{[]string{"chatgpt", "gpt"}, "ChatGPT", "https://chatgpt.com"},
	{[]string{"gemini"}, "Gemini", "https://gemini.google.com"},
	{[]string{"claude"}, "Claude", "https://claude.ai"},
	{[]string{"twitter", "x"}, "X (Twitter)", "https://x.com"},
	{[]string{"whatsapp", "wa"}, "WhatsApp Web", "https://web.whatsapp.com"},
	{[]string{"drive"}, "Google Drive", "https://drive.google.com"},
	{[]string{"leetcode", "lc"}, "LeetCode", "https://leetcode.com"},
	{[]string{"stackoverflow", "so"}, "Stack Overflow", "https://stackoverflow.com"},
}

func openURLCmd(targetURL string) string {
	for _, bin := range []string{"zen-browser", "zen-bin"} {
		if _, err := exec.LookPath(bin); err == nil {
			return fmt.Sprintf("%s --new-tab %q", bin, targetURL)
		}
	}
	return fmt.Sprintf("xdg-open %q", targetURL)
}

func newZenCache() *ZenCache {
	c := &ZenCache{}
	go c.ReloadBookmarks()
	go c.ReloadTabs()
	return c
}

func (c *ZenCache) Tabs() []ZenEntry {
	c.mu.RLock()
	stale := time.Since(c.tabsAt) >= 15*time.Second
	out := make([]ZenEntry, len(c.tabs))
	copy(out, c.tabs)
	c.mu.RUnlock()
	if stale {
		go c.ReloadTabs()
	}
	return out
}

func (c *ZenCache) Bookmarks() []ZenEntry {
	c.mu.RLock()
	stale := time.Since(c.marksAt) >= 60*time.Second
	out := make([]ZenEntry, len(c.marks))
	copy(out, c.marks)
	c.mu.RUnlock()
	if stale {
		go c.ReloadBookmarks()
	}
	return out
}

func (c *ZenCache) ReloadTabs() {
	c.mu.Lock()
	if c.tabsLoading {
		c.mu.Unlock()
		return
	}
	c.tabsLoading = true
	c.mu.Unlock()

	tabs := loadZenOpenTabs()

	c.mu.Lock()
	c.tabs = tabs
	c.tabsAt = time.Now()
	c.tabsLoading = false
	c.mu.Unlock()
}

func (c *ZenCache) ReloadBookmarks() {
	c.mu.Lock()
	if c.marksLoading {
		c.mu.Unlock()
		return
	}
	c.marksLoading = true
	c.mu.Unlock()

	marks := loadZenBookmarks()

	c.mu.Lock()
	c.marks = marks
	c.marksAt = time.Now()
	c.marksLoading = false
	c.mu.Unlock()
}

func findZenProfileDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	for _, pat := range []string{
		filepath.Join(home, ".config", "zen", "*", "places.sqlite"),
		filepath.Join(home, ".zen", "*", "places.sqlite"),
	} {
		if matches, err := filepath.Glob(pat); err == nil && len(matches) > 0 {
			return filepath.Dir(matches[0])
		}
	}
	return ""
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

// decompressLZ4Block decompresses a raw LZ4 block (used by Mozilla mozLz40 files).
func decompressLZ4Block(src []byte, dstLen int) ([]byte, bool) {
	dst := make([]byte, 0, dstLen)
	i := 0
	for i < len(src) {
		token := src[i]
		i++
		litLen := int(token >> 4)
		if litLen == 15 {
			for i < len(src) {
				b := src[i]
				i++
				litLen += int(b)
				if b != 255 {
					break
				}
			}
		}
		if i+litLen > len(src) {
			return nil, false
		}
		dst = append(dst, src[i:i+litLen]...)
		i += litLen
		if i >= len(src) {
			break
		}
		if i+2 > len(src) {
			return nil, false
		}
		offset := int(src[i]) | int(src[i+1])<<8
		i += 2
		if offset == 0 || offset > len(dst) {
			return nil, false
		}
		matchLen := int(token&0x0f) + 4
		if matchLen == 19 {
			for i < len(src) {
				b := src[i]
				i++
				matchLen += int(b)
				if b != 255 {
					break
				}
			}
		}
		for k := 0; k < matchLen; k++ {
			dst = append(dst, dst[len(dst)-offset])
		}
	}
	return dst, true
}

func loadZenOpenTabs() []ZenEntry {
	profDir := findZenProfileDir()
	if profDir == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(profDir, "sessionstore-backups", "recovery.jsonlz4"))
	if err != nil || len(raw) < 12 || string(raw[:8]) != "mozLz40\x00" {
		return nil
	}
	uncompressedLen := int(binary.LittleEndian.Uint32(raw[8:12]))
	if uncompressedLen <= 0 || uncompressedLen > 64*1024*1024 {
		return nil
	}
	jsonBytes, ok := decompressLZ4Block(raw[12:], uncompressedLen)
	if !ok {
		return nil
	}

	var session struct {
		Windows []struct {
			Tabs []struct {
				Index   int `json:"index"`
				Entries []struct {
					URL   string `json:"url"`
					Title string `json:"title"`
				} `json:"entries"`
			} `json:"tabs"`
			ClosedTabs []struct {
				State struct {
					Index   int `json:"index"`
					Entries []struct {
						URL   string `json:"url"`
						Title string `json:"title"`
					} `json:"entries"`
				} `json:"state"`
			} `json:"_closedTabs"`
		} `json:"windows"`
	}
	if err := json.Unmarshal(jsonBytes, &session); err != nil {
		return nil
	}

	seen := make(map[string]bool)
	var out []ZenEntry
	for _, w := range session.Windows {
		for _, tab := range w.Tabs {
			idx := tab.Index - 1
			if idx < 0 || idx >= len(tab.Entries) {
				idx = len(tab.Entries) - 1
			}
			if idx < 0 {
				continue
			}
			e := tab.Entries[idx]
			if !strings.HasPrefix(e.URL, "http") || seen[e.URL] {
				continue
			}
			seen[e.URL] = true
			title := strings.TrimSpace(e.Title)
			if title == "" {
				title = e.URL
			}
			out = append(out, ZenEntry{Title: title, URL: e.URL, Kind: "tab"})
		}
		for _, ct := range w.ClosedTabs {
			idx := ct.State.Index - 1
			if idx < 0 || idx >= len(ct.State.Entries) {
				idx = len(ct.State.Entries) - 1
			}
			if idx < 0 {
				continue
			}
			e := ct.State.Entries[idx]
			if !strings.HasPrefix(e.URL, "http") || seen[e.URL] {
				continue
			}
			seen[e.URL] = true
			title := strings.TrimSpace(e.Title)
			if title == "" {
				title = e.URL
			}
			out = append(out, ZenEntry{Title: title, URL: e.URL, Kind: "closed"})
		}
	}
	return out
}

func loadZenBookmarks() []ZenEntry {
	profDir := findZenProfileDir()
	if profDir == "" {
		return nil
	}
	srcDB := filepath.Join(profDir, "places.sqlite")
	tmpDir, err := os.MkdirTemp("", "ctx-zen-*")
	if err != nil {
		return nil
	}
	defer os.RemoveAll(tmpDir)

	dstDB := filepath.Join(tmpDir, "places.sqlite")
	if err := copyFile(srcDB, dstDB); err != nil {
		return nil
	}
	for _, suf := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(srcDB + suf); err == nil {
			_ = copyFile(srcDB+suf, dstDB+suf)
		}
	}

	db, err := sql.Open("sqlite", fmt.Sprintf("file:%s?mode=ro", dstDB))
	if err != nil {
		return nil
	}
	defer db.Close()

	seen := make(map[string]bool)
	var out []ZenEntry
	if rows, err := db.Query(`
		SELECT COALESCE(b.title, p.title, ''), p.url
		FROM moz_bookmarks b
		JOIN moz_places p ON b.fk = p.id
		WHERE b.type = 1 AND p.url LIKE 'http%'
		ORDER BY b.lastModified DESC
		LIMIT 200
	`); err == nil {
		defer rows.Close()
		for rows.Next() {
			var title, u string
			if err := rows.Scan(&title, &u); err == nil && u != "" && !seen[u] {
				seen[u] = true
				if strings.TrimSpace(title) == "" {
					title = u
				}
				out = append(out, ZenEntry{Title: title, URL: u, Kind: "bookmark"})
			}
		}
	}
	return out
}

func (c *ZenCache) Search(q string) []SearchItem {
	q = strings.TrimSpace(q)
	ql := strings.ToLower(q)
	if ql == "" {
		return nil
	}

	var items []SearchItem

	// 1. Explicit "zen <query>" search option
	if strings.HasPrefix(ql, "zen ") {
		sq := strings.TrimSpace(q[4:])
		if sq != "" {
			searchURL := "https://www.google.com/search?q=" + url.QueryEscape(sq)
			items = append(items, SearchItem{
				Type:  "tool",
				Title: "Zen Search: " + sq,
				Sub:   "New tab web search • " + searchURL,
				Exec:  openURLCmd(searchURL),
			})
		}
	}

	// 2. Quick-site shortcut first (e.g. "youtube" -> https://www.youtube.com)
	for _, s := range zenQuickSites {
		for _, k := range s.Keys {
			if ql == k || (len(ql) >= 3 && strings.HasPrefix(k, ql)) {
				items = append(items, SearchItem{
					Type:  "tool",
					Title: "Zen: " + s.Title,
					Sub:   "Open in new tab • " + s.URL,
					Exec:  openURLCmd(s.URL),
				})
				break
			}
		}
	}

	// 3. Currently open tabs (instead of old history)
	isAll := ql == "zen" || ql == "tab" || ql == "tabs"
	isBookmarks := ql == "bookmarks" || ql == "bookmark"
	seenURL := make(map[string]bool)

	if !isBookmarks {
		for _, t := range c.Tabs() {
			if !isAll && !strings.Contains(strings.ToLower(t.Title), ql) && !strings.Contains(strings.ToLower(t.URL), ql) {
				continue
			}
			if seenURL[t.URL] {
				continue
			}
			seenURL[t.URL] = true
			prefix := "Zen [Tab]: "
			subPrefix := "Open tab • "
			if t.Kind == "closed" {
				prefix = "Zen [Closed]: "
				subPrefix = "Recently closed • Reopen in new tab • "
			}
			items = append(items, SearchItem{
				Type:  "tool",
				Title: prefix + t.Title,
				Sub:   subPrefix + t.URL,
				Exec:  openURLCmd(t.URL),
			})
			if len(items) >= 12 {
				return items
			}
		}
	}

	// 4. Bookmarks
	for _, b := range c.Bookmarks() {
		if !isAll && !isBookmarks && !strings.Contains(strings.ToLower(b.Title), ql) && !strings.Contains(strings.ToLower(b.URL), ql) {
			continue
		}
		if seenURL[b.URL] {
			continue
		}
		seenURL[b.URL] = true
		items = append(items, SearchItem{
			Type:  "tool",
			Title: "Zen ★ " + b.Title,
			Sub:   "Bookmark • Open in new tab • " + b.URL,
			Exec:  openURLCmd(b.URL),
		})
		if len(items) >= 12 {
			return items
		}
	}

	return items
}
