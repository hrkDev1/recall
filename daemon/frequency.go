package main

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type FRecord struct {
	Count    int   `json:"count"`
	LastUsed int64 `json:"last_used"`
}

type FreStore struct {
	mu      sync.RWMutex
	path    string
	Records map[string]FRecord `json:"records"`
}

func loadFStore() *FreStore {
	home, _ := os.UserHomeDir()
	p := filepath.Join(home, ".ctx", "fre.json")
	fs := &FreStore{
		path:    p,
		Records: make(map[string]FRecord),
	}
	if raw, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(raw, fs)
		if fs.Records == nil {
			fs.Records = make(map[string]FRecord)
		}
	}
	return fs
}

func itemfrekey(item SearchItem) string {
	if item.Type == "clip" && item.SessionID != "" {
		return "clip:" + item.SessionID
	}
	if item.DesktopID != "" {
		return "app:" + item.DesktopID
	}
	if item.Path != "" {
		return "path:" + item.Path
	}
	return item.Type + ":" + item.Title
}

func (fs *FreStore) RecordLaunch(item SearchItem) {
	if fs == nil {
		return
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()

	key := itemfrekey(item)
	rec := fs.Records[key]
	rec.Count++
	rec.LastUsed = time.Now().Unix()
	fs.Records[key] = rec

	_ = os.MkdirAll(filepath.Dir(fs.path), 0o755)
	if data, err := json.MarshalIndent(fs, "", "  "); err == nil {
		_ = os.WriteFile(fs.path, data, 0o644)
	}
}

func (fs *FreStore) Score(item SearchItem) float64 {
	if fs == nil {
		return 0
	}
	fs.mu.RLock()
	rec, ok := fs.Records[itemfrekey(item)]
	fs.mu.RUnlock()

	if !ok || rec.Count == 0 {
		return 0
	}
	age := float64(time.Now().Unix()-rec.LastUsed) / 3600.0
	if age < 0 {
		age = 0
	}
	recw := 1.0 / (1.0 + age/72.0)
	return (1.0 + math.Log2(float64(rec.Count))) * recw * 25.0
}

func matchQualityScore(item SearchItem, q string) float64 {
	if q == "" {
		return 0
	}
	title := strings.ToLower(item.Title)
	sub := strings.ToLower(item.Sub)

	switch {
	case title == q:
		return 100.0
	case strings.HasPrefix(title, q):
		return 75.0
	case strings.Contains(title, q):
		return 45.0
	case strings.Contains(sub, q):
		return 20.0
	default:
		return 15.0
	}
}

func rankSearchItems(items []SearchItem, q string, fs *FreStore) {
	sort.SliceStable(items, func(i, j int) bool {
		si := matchQualityScore(items[i], q) + fs.Score(items[i])
		sj := matchQualityScore(items[j], q) + fs.Score(items[j])
		if si != sj {
			return si > sj
		}
		return strings.ToLower(items[i].Title) < strings.ToLower(items[j].Title)
	})
}
