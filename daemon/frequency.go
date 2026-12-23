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
	mu        sync.RWMutex
	path      string
	Records   map[string]FRecord `json:"records"`
	Favorites map[string]bool    `json:"favorites,omitempty"`
}

func loadFStore() *FreStore {
	home, _ := os.UserHomeDir()
	p := filepath.Join(home, ".ctx", "fre.json")
	fs := &FreStore{
		path:      p,
		Records:   make(map[string]FRecord),
		Favorites: make(map[string]bool),
	}
	if raw, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(raw, fs)
		if fs.Records == nil {
			fs.Records = make(map[string]FRecord)
		}
		if fs.Favorites == nil {
			fs.Favorites = make(map[string]bool)
		}
	}
	return fs
}

func itemfrekey(item SearchItem) string {
	if item.SessionID != "" && (item.Type == "clip" || item.Type == "proc" || item.Type == "exec") {
		return item.Type + ":" + item.SessionID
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

func (fs *FreStore) ToggleFavorite(item SearchItem) bool {
	if fs == nil || (item.Type != "app" && item.Type != "tool") {
		return false
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.Favorites == nil {
		fs.Favorites = make(map[string]bool)
	}
	key := itemfrekey(item)
	nowFav := !fs.Favorites[key]
	if nowFav {
		fs.Favorites[key] = true
	} else {
		delete(fs.Favorites, key)
	}
	_ = os.MkdirAll(filepath.Dir(fs.path), 0o755)
	if data, err := json.MarshalIndent(fs, "", "  "); err == nil {
		_ = os.WriteFile(fs.path, data, 0o644)
	}
	return nowFav
}

func (fs *FreStore) IsFavorite(item SearchItem) bool {
	if fs == nil || (item.Type != "app" && item.Type != "tool") {
		return false
	}
	fs.mu.RLock()
	defer fs.mu.RUnlock()
	return fs.Favorites[itemfrekey(item)]
}

func (fs *FreStore) scoreAt(item SearchItem, now int64) float64 {
	if fs == nil {
		return 0
	}
	boost := 0.0
	if (item.Type == "app" || item.Type == "tool") && fs.Favorites[itemfrekey(item)] {
		boost = 10000.0
	}
	rec, ok := fs.Records[itemfrekey(item)]
	if !ok || rec.Count == 0 {
		return boost
	}
	age := float64(now-rec.LastUsed) / 3600.0
	if age < 0 {
		age = 0
	}
	recw := 1.0 / (1.0 + age/72.0)
	return boost + (1.0+math.Log2(float64(rec.Count)))*recw*25.0
}

func (fs *FreStore) Score(item SearchItem) float64 {
	if fs == nil {
		return 0
	}
	fs.mu.RLock()
	defer fs.mu.RUnlock()
	return fs.scoreAt(item, time.Now().Unix())
}

func matchQualityScore(item SearchItem, q string) float64 {
	if q == "" {
		return 0
	}
	title := strings.ToLower(item.Title)
	if item.Type == "tool" {
		if idx := strings.Index(title, ": "); idx != -1 {
			title = title[idx+2:]
		}
		if q == "ss" && strings.Contains(strings.ToLower(item.Title), "screenshot") {
			return 75.0
		}
	}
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
	if len(items) <= 1 {
		return
	}
	type scoredItem struct {
		item  SearchItem
		score float64
		lower string
	}
	now := time.Now().Unix()
	scored := make([]scoredItem, len(items))
	if fs != nil {
		fs.mu.RLock()
	}
	for i, it := range items {
		scored[i] = scoredItem{
			item:  it,
			score: matchQualityScore(it, q) + fs.scoreAt(it, now),
			lower: strings.ToLower(it.Title),
		}
	}
	if fs != nil {
		fs.mu.RUnlock()
	}

	typePriority := func(t string) int {
		switch t {
		case "app":
			return 0
		case "tool":
			return 1
		case "exec", "proc":
			return 2
		case "clip":
			return 3
		case "note":
			return 4
		case "file":
			return 5
		default:
			return 6
		}
	}

	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		pi, pj := typePriority(scored[i].item.Type), typePriority(scored[j].item.Type)
		if pi != pj {
			return pi < pj
		}
		return scored[i].lower < scored[j].lower
	})
	for i, s := range scored {
		items[i] = s.item
	}
}
