package main

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

type DesktopApp struct {
	Name        string
	Comment     string
	Exec        string
	WorkDir     string
	Terminal    bool
	Icon        string
	DesktopID   string
	DesktopPath string
	Categories  string
	Keywords    string
	Binary      string
}

var fieldCodeRe = regexp.MustCompile(`%[fFuUdDnNickvm]`)

func desktopAppDirs() []string {
	home, _ := os.UserHomeDir()
	candidates := []string{
		filepath.Join(home, ".local/share/applications"),
		filepath.Join(home, ".local/share/flatpak/exports/share/applications"),
	}
	if xdg := os.Getenv("XDG_DATA_DIRS"); xdg != "" {
		for _, base := range strings.Split(xdg, ":") {
			base = strings.TrimSpace(base)
			if base != "" {
				candidates = append(candidates, filepath.Join(base, "applications"))
			}
		}
	}
	candidates = append(candidates,
		"/usr/local/share/applications",
		"/usr/share/applications",
		"/var/lib/flatpak/exports/share/applications",
	)

	seenDirs := make(map[string]bool, len(candidates))
	var dirs []string
	for _, d := range candidates {
		clean := filepath.Clean(d)
		if !seenDirs[clean] {
			seenDirs[clean] = true
			dirs = append(dirs, clean)
		}
	}
	return dirs
}

func loadDesktopApps() []DesktopApp {
	dirs := desktopAppDirs()
	seen := make(map[string]bool)
	var apps []DesktopApp

	for _, dir := range dirs {
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".desktop") {
				return nil
			}
			if seen[d.Name()] {
				return nil
			}
			seen[d.Name()] = true

			if app, ok := parseDesktopFile(p, d.Name()); ok {
				apps = append(apps, app)
			}
			return nil
		})
	}
	return apps
}

func parseDesktopFile(path, desktopID string) (DesktopApp, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return DesktopApp{}, false
	}

	var app DesktopApp
	app.DesktopID = desktopID
	app.DesktopPath = path
	inMainSection := false
	noDisplay := false
	hidden := false
	entryType := ""
	tryExec := ""

	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			inMainSection = (line == "[Desktop Entry]")
			continue
		}
		if !inMainSection {
			continue
		}
		kv := strings.SplitN(line, "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.TrimSpace(kv[0])
		v := strings.TrimSpace(kv[1])

		switch k {
		case "Type":
			entryType = v
		case "NoDisplay":
			noDisplay = strings.EqualFold(v, "true")
		case "Hidden":
			hidden = strings.EqualFold(v, "true")
		case "TryExec":
			tryExec = v
		case "Name":
			app.Name = v
		case "Comment":
			app.Comment = v
		case "GenericName":
			if app.Comment == "" {
				app.Comment = v
			}
		case "Icon":
			app.Icon = v
		case "Categories":
			app.Categories = v
		case "Keywords":
			app.Keywords = v
		case "Path":
			app.WorkDir = v
		case "Terminal":
			app.Terminal = strings.EqualFold(v, "true")
		case "Exec":
			cleaned := strings.TrimSpace(fieldCodeRe.ReplaceAllString(v, ""))
			cleaned = strings.ReplaceAll(cleaned, "%%", "%")
			app.Exec = cleaned
			fields := strings.Fields(cleaned)
			if len(fields) > 0 {
				app.Binary = filepath.Base(fields[0])
			}
		}
	}
	if entryType != "Application" || noDisplay || hidden || app.Name == "" || app.Exec == "" {
		return DesktopApp{}, false
	}
	if tryExec != "" {
		if _, err := exec.LookPath(tryExec); err != nil {
			return DesktopApp{}, false
		}
	}
	return app, true
}

func runtimeStatus(binary string) string {
	if binary == "" {
		return "○ Status unknown"
	}
	out, err := exec.Command("pgrep", "-x", binary).Output()
	if err != nil || len(strings.TrimSpace(string(out))) == 0 {
		return "○ Not running"
	}
	pids := strings.Fields(string(out))
	pid := pids[0]

	var memStr string
	if statusBytes, err := os.ReadFile(filepath.Join("/proc", pid, "status")); err == nil {
		for _, line := range strings.Split(string(statusBytes), "\n") {
			if strings.HasPrefix(line, "VmRSS:") {
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					if kb, err := strconv.ParseFloat(fields[1], 64); err == nil {
						memStr = fmt.Sprintf(", %.0f MB RAM", kb/1024.0)
					}
				}
				break
			}
		}
	}
	return fmt.Sprintf("● Running (PID %s%s)", pid, memStr)
}

type AppCache struct {
	mu   sync.RWMutex
	apps []DesktopApp
}

func newAppCache() *AppCache {
	return &AppCache{apps: loadDesktopApps()}
}
func (c *AppCache) Reload() {
	updated := loadDesktopApps()
	c.mu.Lock()
	c.apps = updated
	c.mu.Unlock()
}
func (c *AppCache) List() []DesktopApp {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]DesktopApp, len(c.apps))
	copy(out, c.apps)
	return out
}

func (c *AppCache) FindByDesktopID(desktopID string) (DesktopApp, bool) {
	if desktopID == "" {
		return DesktopApp{}, false
	}
	c.mu.RLock()
	for _, app := range c.apps {
		if app.DesktopID == desktopID {
			c.mu.RUnlock()
			return app, true
		}
	}
	c.mu.RUnlock()

	for _, dir := range desktopAppDirs() {
		p := filepath.Join(dir, desktopID)
		if app, ok := parseDesktopFile(p, desktopID); ok {
			return app, true
		}
	}
	return DesktopApp{}, false
}
