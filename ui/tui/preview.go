package main

import (
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"golang.org/x/image/draw"
)

var iconCache = make(map[string]string)

func resolveIconPNG(iconName string) string {
	if iconName == "" {
		return ""
	}
	if strings.HasSuffix(iconName, ".png") || strings.HasSuffix(iconName, ".jpg") || strings.HasSuffix(iconName, ".jpeg") {
		if _, err := os.Stat(iconName); err == nil {
			return iconName
		}
	}
	home, _ := os.UserHomeDir()
	searchdirs := []string{
		filepath.Join(home, ".local/share/icons/hicolor/48x48/apps"),
		filepath.Join(home, ".local/share/icons/hicolor/64x64/apps"),
		filepath.Join(home, ".local/share/icons/hicolor/128x128/apps"),
		filepath.Join(home, ".local/share/icons/hicolor/256x256/apps"),
		"/usr/share/icons/hicolor/48x48/apps",
		"/usr/share/icons/hicolor/64x64/apps",
		"/usr/share/icons/hicolor/128x128/apps",
		"/usr/share/icons/hicolor/256x256/apps",
		"/usr/share/icons/hicolor/512x512/apps",
		"/usr/share/icons/hicolor/32x32/apps",
		"/usr/share/icons/breeze/apps/48",
		"/usr/share/pixmaps",
	}
	for _, dir := range searchdirs {
		for _, ext := range []string{".png", ".jpg", ".jpeg"} {
			p := filepath.Join(dir, iconName+ext)
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	return ""
}

func formatsize(bytes int64) string {
	switch {
	case bytes >= 1024*1024:
		return fmt.Sprintf("%.1f MB", float64(bytes)/(1024*1024))
	case bytes >= 1024:
		return fmt.Sprintf("%.1f KB", float64(bytes)/1024)
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

func highlightQueryTerms(text, query string, accent lipgloss.Style) string {
	words := strings.Fields(query)
	out := text
	for _, w := range words {
		if len(w) < 2 {
			continue
		}
		lowerOut := strings.ToLower(out)
		lowerW := strings.ToLower(w)
		idx := strings.Index(lowerOut, lowerW)
		if idx != -1 {
			matched := out[idx : idx+len(w)]
			out = out[:idx] + accent.Render(matched) + out[idx+len(w):]
		}
	}
	return out
}
func readfilepreview(path string, maxlines int) string {
	if strings.EqualFold(filepath.Ext(path), ".pdf") {
		if out, err := exec.Command("pdftotext", "-l", "1", path, "-").Output(); err == nil {
			txt := strings.TrimSpace(string(out))
			if len(txt) > 16000 {
				txt = txt[:16000]
			}
			return txt
		}
		return "[PDF Document — press Enter to open in viewer]"
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		return "[Unable to read file preview]"
	}
	lines := strings.Split(string(raw), "\n")
	if len(lines) > maxlines {
		lines = append(lines[:maxlines], "...")
	}
	joined := strings.Join(lines, "\n")
	if len(joined) > 32768 {
		joined = joined[:32768] + "\n..."
	}
	return joined
}

func sliceScrollableText(rendered string, scroll, availLines int) (string, int, int, int, int) {
	lines := strings.Split(rendered, "\n")
	total := len(lines)
	if availLines < 1 {
		availLines = 1
	}
	maxScroll := max(0, total-availLines)
	s := scroll
	if s < 0 {
		s = 0
	} else if s > maxScroll {
		s = maxScroll
	}
	end := min(total, s+availLines)
	return strings.Join(lines[s:end], "\n"), s, end, total, maxScroll
}

func renderPreviewPane(item SearchItem, query, activeLogs, clipText string, width, height, scroll int) (string, int) {
	accent := lipgloss.NewStyle().Foreground(lipgloss.Color("#89b4fa")).Bold(true)
	subStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#7f849c"))
	textStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#cdd6f4"))
	divider := subStyle.Render(strings.Repeat("─", max(10, width-4)))

	var out string
	maxScroll := 0

	switch item.Type {
	case "app":
		iconArt := renderIconBlocks(item.Icon, item.Title, 20, 14)
		titleBlock := lipgloss.JoinVertical(lipgloss.Left,
			accent.Render(item.Title),
			subStyle.Render("Application"),
			"",
			textStyle.Width(max(16, width-28)).Render(item.Sub),
		)
		topRow := lipgloss.JoinHorizontal(lipgloss.Top, iconArt, "   ", titleBlock)

		statusLine := runtimeStatus(item.Binary)
		metaBox := lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("#45475a")).
			Padding(0, 1).
			Width(max(16, width-4)).
			Render(strings.Join([]string{
				fmt.Sprintf("Desktop ID : %s", item.DesktopID),
				fmt.Sprintf("Categories : %s", item.Categories),
				fmt.Sprintf("Exec       : %s", item.Exec),
				fmt.Sprintf("State      : %s", statusLine),
			}, "\n"))

		out = lipgloss.JoinVertical(lipgloss.Left, topRow, "", divider, "", metaBox)

	case "tool":
		header := accent.Render("⚙  " + item.Title)
		cmdBox := lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("#45475a")).
			Padding(0, 1).
			Width(max(16, width-4)).
			Render(fmt.Sprintf("Command:\n%s", item.Exec))

		var sysInfo []string
		if loadBytes, err := os.ReadFile("/proc/loadavg"); err == nil {
			fields := strings.Fields(string(loadBytes))
			if len(fields) >= 3 {
				sysInfo = append(sysInfo, fmt.Sprintf("CPU Load : %s %s %s", fields[0], fields[1], fields[2]))
			}
		}
		if batBytes, err := os.ReadFile("/sys/class/power_supply/BAT0/capacity"); err == nil {
			sysInfo = append(sysInfo, fmt.Sprintf("Battery  : %s%%", strings.TrimSpace(string(batBytes))))
		}

		telemetry := ""
		if len(sysInfo) > 0 {
			telemetry = "\n\n" + subStyle.Render(strings.Join(sysInfo, "  •  "))
		}
		out = lipgloss.JoinVertical(lipgloss.Left, header, subStyle.Render("System Utility / Action"), "", divider, "", cmdBox, telemetry)

	case "file":
		metaLine := subStyle.Render(item.Path)
		if info, err := os.Stat(item.Path); err == nil {
			metaLine = subStyle.Render(fmt.Sprintf("%s  •  Modified %s\n%s",
				formatsize(info.Size()),
				info.ModTime().Format(time.DateTime),
				item.Path,
			))
		}
		body := readfilepreview(item.Path, 500)
		headerLines := 1 + lipgloss.Height(metaLine) + 3
		availLines := max(3, height-headerLines)
		wrapped := textStyle.Width(max(16, width-4)).Render(body)
		visible, s, end, total, ms := sliceScrollableText(wrapped, scroll, availLines)
		maxScroll = ms
		headerText := "📄 " + item.Title
		if maxScroll > 0 {
			headerText += fmt.Sprintf("  [%d-%d/%d • PgUp/PgDn]", s+1, end, total)
		}
		header := accent.Render(headerText)
		out = lipgloss.JoinVertical(lipgloss.Left, header, metaLine, "", divider, "", visible)

	case "exec":
		header := lipgloss.NewStyle().Foreground(lipgloss.Color("#a6e3a1")).Bold(true).Render("⌘  " + item.Title)
		hint := "Enter: Open in embedded PTY   •   Alt+Enter / Shift+Enter: Run in background"
		if item.SessionID != "" {
			hint = "Enter: Attach to live PTY session   •   Ctrl+X: Kill session"
		}
		box := lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("#45475a")).
			Padding(0, 1).
			Width(max(16, width-4)).
			Render(fmt.Sprintf("Binary : %s\nCmd    : %s", item.Path, item.Exec))
		out = lipgloss.JoinVertical(lipgloss.Left, header, subStyle.Render(item.Sub), "", divider, "", box, "", textStyle.Render(hint))

	case "proc":
		header := lipgloss.NewStyle().Foreground(lipgloss.Color("#a6e3a1")).Bold(true).Render("⚙  " + item.Title)
		lines := strings.Split(strings.TrimRight(activeLogs, "\n"), "\n")
		maxLines := max(6, height-10)
		if len(lines) > maxLines {
			lines = lines[len(lines)-maxLines:]
		}
		body := strings.Join(lines, "\n")
		if strings.TrimSpace(body) == "" {
			body = "[waiting for output...]"
		}
		logBox := lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("#45475a")).
			Padding(0, 1).
			Width(max(16, width-4)).
			Render(textStyle.Width(max(12, width-8)).Render(body))
		out = lipgloss.JoinVertical(lipgloss.Left, header, subStyle.Render(item.Sub), "", divider, "", logBox, "", subStyle.Render("Ctrl+X: Stop process   •   Ctrl+Y: Copy command"))

	case "clip":
		header := accent.Render("⎘  Clipboard Entry #" + item.SessionID)
		if item.Binary == "true" {
			infoBox := lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()).
				BorderForeground(lipgloss.Color("#45475a")).
				Padding(1, 1).
				Width(max(16, width-4)).
				Render(textStyle.Render(item.Title + "\n\nBinary/Image payload — press Enter to restore to Wayland clipboard."))
			out = lipgloss.JoinVertical(lipgloss.Left, header, subStyle.Render(item.Sub), "", divider, "", infoBox)
		} else {
			body := clipText
			if body == "" {
				body = item.Title
			}
			highlighted := highlightQueryTerms(body, query, accent)
			availLines := max(3, height-7)
			wrapped := textStyle.Width(max(12, width-8)).Render(highlighted)
			visible, s, end, total, ms := sliceScrollableText(wrapped, scroll, availLines)
			maxScroll = ms

			subLine := "Enter: Open full view   •   Ctrl+Y: Copy   •   Ctrl+X: Delete"
			if maxScroll > 0 {
				subLine = fmt.Sprintf("Lines %d-%d/%d (PgUp/PgDn)   •   Enter: Open   •   Ctrl+Y: Copy", s+1, end, total)
			}

			clipBox := lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()).
				BorderForeground(lipgloss.Color("#45475a")).
				Padding(0, 1).
				Width(max(16, width-4)).
				Render(visible)

			out = lipgloss.JoinVertical(lipgloss.Left,
				header,
				subStyle.Render(subLine),
				"",
				divider,
				"",
				clipBox,
			)
		}

	default:
		header := accent.Render("📖 " + item.Title)
		pathLine := subStyle.Render(item.Path)
		highlighted := highlightQueryTerms(item.Sub, query, accent)
		availLines := max(3, height-8)
		wrapped := textStyle.Width(max(12, width-8)).Render(highlighted)
		visible, s, end, total, ms := sliceScrollableText(wrapped, scroll, availLines)
		maxScroll = ms

		label := "Matched Passage:"
		if maxScroll > 0 {
			label = fmt.Sprintf("Matched Passage (Lines %d-%d/%d • PgUp/PgDn):", s+1, end, total)
		}

		passageBox := lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("#45475a")).
			Padding(1, 1).
			Width(max(16, width-4)).
			Render(visible)

		out = lipgloss.JoinVertical(lipgloss.Left,
			header,
			pathLine,
			"",
			subStyle.Render(label),
			passageBox,
		)
	}

	if lines := strings.Split(out, "\n"); len(lines) > height {
		if maxScroll == 0 {
			visible, _, _, _, ms := sliceScrollableText(out, scroll, height)
			return visible, ms
		}
		out = strings.Join(lines[:height], "\n")
	}
	return out, maxScroll
}

func renderInitialsBox(title string) string {
	initials := strings.ToUpper(strings.TrimSpace(title))
	if len(initials) > 2 {
		initials = initials[:2]
	}
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("#89b4fa")).
		Foreground(lipgloss.Color("#89b4fa")).
		Bold(true).
		Padding(1, 2).
		Render(initials)
}

func renderIconBlocks(iconName, title string, w, h int) string {
	key := fmt.Sprintf("%s:%d:%d", iconName, w, h)
	if cached, ok := iconCache[key]; ok {
		return cached
	}

	pngPath := resolveIconPNG(iconName)
	if pngPath == "" {
		res := renderInitialsBox(title)
		iconCache[key] = res
		return res
	}

	f, err := os.Open(pngPath)
	if err != nil {
		res := renderInitialsBox(title)
		iconCache[key] = res
		return res
	}
	defer f.Close()

	src, _, err := image.Decode(f)
	if err != nil {
		res := renderInitialsBox(title)
		iconCache[key] = res
		return res
	}

	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.BiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Over, nil)

	var sb strings.Builder
	for y := 0; y < h; y += 2 {
		for x := 0; x < w; x++ {
			r1, g1, b1, a1 := dst.At(x, y).RGBA()
			r2, g2, b2, a2 := dst.At(x, y+1).RGBA()

			topTrans := (a1 >> 8) < 60
			botTrans := (a2 >> 8) < 60

			switch {
			case topTrans && botTrans:
				sb.WriteString(" ")
			case topTrans && !botTrans:
				sb.WriteString(fmt.Sprintf("\x1b[38;2;%d;%d;%dm▄\x1b[0m", r2>>8, g2>>8, b2>>8))
			case !topTrans && botTrans:
				sb.WriteString(fmt.Sprintf("\x1b[38;2;%d;%d;%dm▀\x1b[0m", r1>>8, g1>>8, b1>>8))
			default:
				sb.WriteString(fmt.Sprintf("\x1b[48;2;%d;%d;%dm\x1b[38;2;%d;%d;%dm▄\x1b[0m",
					r1>>8, g1>>8, b1>>8, r2>>8, g2>>8, b2>>8))
			}
		}
		if y+2 < h {
			sb.WriteByte('\n')
		}
	}

	out := sb.String()
	iconCache[key] = out
	return out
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
