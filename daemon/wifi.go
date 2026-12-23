package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type WifiProfile struct {
	Name       string
	SSID       string
	Device     string
	Active     bool
	KeyMgmt    string // e.g. wpa-psk, wpa-eap, sae, ""
	EAP        string // e.g. peap, ttls, tls
	Enterprise bool
}

type WifiCache struct {
	mu        sync.RWMutex
	profiles  []WifiProfile
	loadedAt  time.Time
	reloading bool
	avail     map[string]string
	availAt   time.Time
	scanning  bool
}

func newWifiCache() *WifiCache {
	c := &WifiCache{}
	go c.Reload()
	go c.refreshAvailable()
	return c
}

func (c *WifiCache) List() []WifiProfile {
	c.mu.RLock()
	stale := time.Since(c.loadedAt) >= 30*time.Second
	out := make([]WifiProfile, len(c.profiles))
	copy(out, c.profiles)
	c.mu.RUnlock()
	if stale {
		go c.Reload()
	}
	return out
}

func (c *WifiCache) available() map[string]string {
	c.mu.RLock()
	stale := time.Since(c.availAt) >= 15*time.Second
	out := make(map[string]string, len(c.avail))
	for k, v := range c.avail {
		out[k] = v
	}
	c.mu.RUnlock()
	if stale {
		go c.refreshAvailable()
	}
	return out
}

func (c *WifiCache) refreshAvailable() {
	c.mu.Lock()
	if c.scanning {
		c.mu.Unlock()
		return
	}
	c.scanning = true
	c.mu.Unlock()

	avail := scanAvailableWifi()

	c.mu.Lock()
	c.avail = avail
	c.availAt = time.Now()
	c.scanning = false
	c.mu.Unlock()
}

func (c *WifiCache) Reload() {
	c.mu.Lock()
	if c.reloading {
		c.mu.Unlock()
		return
	}
	c.reloading = true
	c.mu.Unlock()

	profiles := loadWifiProfiles()
	saveWifiProfilesFile(profiles)

	c.mu.Lock()
	c.profiles = profiles
	c.loadedAt = time.Now()
	c.reloading = false
	c.mu.Unlock()
}

func loadWifiProfiles() []WifiProfile {
	nmcli, err := exec.LookPath("nmcli")
	if err != nil {
		return nil
	}
	out, err := exec.Command(nmcli, "-t", "-f", "NAME,TYPE,DEVICE", "connection", "show").Output()
	if err != nil {
		return nil
	}

	var profiles []WifiProfile
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 3)
		if len(parts) < 3 || parts[1] != "802-11-wireless" {
			continue
		}
		name := parts[0]
		dev := strings.TrimSpace(parts[2])
		p := WifiProfile{
			Name:   name,
			SSID:   name,
			Device: dev,
			Active: dev != "",
		}
		secOut, secErr := exec.Command(nmcli, "-t", "-f", "802-11-wireless.ssid,802-11-wireless-security.key-mgmt,802-1x.eap", "connection", "show", name).Output()
		if secErr == nil {
			for _, sline := range strings.Split(string(secOut), "\n") {
				if strings.HasPrefix(sline, "802-11-wireless.ssid:") {
					if s := strings.TrimSpace(strings.TrimPrefix(sline, "802-11-wireless.ssid:")); s != "" {
						p.SSID = s
					}
				} else if strings.HasPrefix(sline, "802-11-wireless-security.key-mgmt:") {
					p.KeyMgmt = strings.TrimSpace(strings.TrimPrefix(sline, "802-11-wireless-security.key-mgmt:"))
				} else if strings.HasPrefix(sline, "802-1x.eap:") {
					p.EAP = strings.TrimSpace(strings.TrimPrefix(sline, "802-1x.eap:"))
				}
			}
		}
		p.Enterprise = strings.Contains(strings.ToLower(p.KeyMgmt), "eap")
		profiles = append(profiles, p)
	}
	return profiles
}

// saveWifiProfilesFile writes a secret-free summary of all saved Wi-Fi profiles
// to ~/.ctx/wifi/profiles.txt as a single readable reference point.
func saveWifiProfilesFile(profiles []WifiProfile) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	dir := filepath.Join(home, ".ctx", "wifi")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	var sb strings.Builder
	sb.WriteString("# Saved Wi-Fi profiles (managed via NetworkManager; no plaintext passwords stored)\n")
	for _, p := range profiles {
		state := "saved"
		if p.Active {
			state = "connected (" + p.Device + ")"
		}
		sec := p.KeyMgmt
		if sec == "" {
			sec = "open"
		}
		if p.Enterprise && p.EAP != "" {
			sec += "/" + p.EAP
		}
		sb.WriteString(fmt.Sprintf("%s | %s | %s\n", p.Name, sec, state))
	}
	_ = os.WriteFile(filepath.Join(dir, "profiles.txt"), []byte(sb.String()), 0o644)
}

func normalizeWifiQuery(s string) string {
	s = strings.ToLower(s)
	r := strings.NewReplacer(" ", "", "_", "", "-", "")
	return r.Replace(s)
}

func scanAvailableWifi() map[string]string {
	nmcli, err := exec.LookPath("nmcli")
	if err != nil {
		return nil
	}
	out, err := exec.Command(nmcli, "-t", "-f", "SSID,SIGNAL", "dev", "wifi", "list", "--rescan", "auto").Output()
	if err != nil {
		return nil
	}
	avail := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		ssid, sig, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		norm := normalizeWifiQuery(ssid)
		if norm == "" {
			continue
		}
		if prev, exists := avail[norm]; !exists || sig > prev {
			avail[norm] = strings.TrimSpace(sig)
		}
	}
	return avail
}

func (c *WifiCache) Search(q string) []SearchItem {
	normQ := normalizeWifiQuery(q)
	if normQ == "" {
		return nil
	}
	isWifiAll := normQ == "wifi"
	avail := c.available()

	var items []SearchItem
	for _, p := range c.List() {
		normName := normalizeWifiQuery(p.Name)
		normSSID := normalizeWifiQuery(p.SSID)
		if !isWifiAll && !strings.Contains(normName, normQ) && !strings.Contains(normSSID, normQ) {
			continue
		}
		sig, inRange := avail[normSSID]
		if !inRange {
			sig, inRange = avail[normName]
		}
		if !p.Active && !inRange {
			continue
		}
		sec := p.KeyMgmt
		if sec == "" {
			sec = "open"
		}
		if p.Enterprise {
			if p.EAP != "" {
				sec = "Enterprise " + strings.ToUpper(p.EAP)
			} else {
				sec = "Enterprise (802.1X)"
			}
		}
		status := "Available"
		if p.Active {
			status = "Connected on " + p.Device
		}
		if sig != "" {
			status += " (" + sig + "%)"
		}
		sub := fmt.Sprintf("%s • %s • Enter to connect", sec, status)
		cmd := fmt.Sprintf("nmcli connection up id %q", p.Name)
		if p.Enterprise {
			// Try saved 802.1X credentials first; fall back to interactive prompt if needed.
			cmd = fmt.Sprintf("nmcli connection up id %q || foot -e nmcli --ask connection up id %q", p.Name, p.Name)
		}
		items = append(items, SearchItem{
			Type:  "tool",
			Title: "Wifi: " + p.Name,
			Sub:   sub,
			Exec:  cmd,
		})
	}
	return items
}
