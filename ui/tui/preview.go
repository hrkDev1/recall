package main

import (
	"bytes"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"golang.org/x/image/draw"
)

type cachedImagePreview struct {
	art string
	w   int
	h   int
}

type sixelPlacement struct {
	rowOffset int
	seq       string
}

var (
	iconCache         = make(map[string]string)
	iconPathCache     = make(map[string]string)
	iconSearchDirs    = initIconSearchDirs()
	imagePreviewCache = make(map[string]cachedImagePreview)
	sixelPreviewCache = make(map[string]cachedImagePreview)
	clipPreviewCache  = make(map[string]string)
)

func initIconSearchDirs() []string {
	home, _ := os.UserHomeDir()
	return []string{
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
}

func resolveIconPNG(iconName string) string {
	if iconName == "" {
		return ""
	}
	if cached, ok := iconPathCache[iconName]; ok {
		return cached
	}
	if strings.HasSuffix(iconName, ".png") || strings.HasSuffix(iconName, ".jpg") || strings.HasSuffix(iconName, ".jpeg") {
		if _, err := os.Stat(iconName); err == nil {
			iconPathCache[iconName] = iconName
			return iconName
		}
	}
	for _, dir := range iconSearchDirs {
		for _, ext := range []string{".png", ".jpg", ".jpeg"} {
			p := filepath.Join(dir, iconName+ext)
			if _, err := os.Stat(p); err == nil {
				iconPathCache[iconName] = p
				return p
			}
		}
	}
	iconPathCache[iconName] = ""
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

func renderPreviewPane(item SearchItem, query, activeLogs, clipText, statusLine string, width, height, scroll int) (string, int, *sixelPlacement) {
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

		if statusLine == "" {
			statusLine = "○ Checking..."
		}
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
		if isImageFile(item.Path) {
			header := accent.Render("📄 " + item.Title)
			if supportsSixel() {
				maxPxW := max(80, (width-6)*8)
				maxPxH := max(64, (height-9)*16)
				cacheKey := fmt.Sprintf("sixel-file:%s:%d:%d", item.Path, maxPxW, maxPxH)
				var entry cachedImagePreview
				ok := false
				if entry, ok = sixelPreviewCache[cacheKey]; !ok {
					if seq, iw, ih, ok2 := renderSixelFile(item.Path, maxPxW, maxPxH); ok2 {
						entry = cachedImagePreview{art: seq, w: iw, h: ih}
						sixelPreviewCache[cacheKey] = entry
						ok = true
					}
				}
				if ok {
					dimLine := subStyle.Render(fmt.Sprintf("%dx%d px (Sixel)  •  Ctrl+C copy path  •  Ctrl+O open folder", entry.w, entry.h))
					top := lipgloss.JoinVertical(lipgloss.Left, header, metaLine, dimLine, divider, "")
					return top, 0, &sixelPlacement{rowOffset: lipgloss.Height(top), seq: entry.art}
				}
			}
			maxW := max(16, width-6)
			maxH := max(8, (height-9)*2)
			if art, imgW, imgH, ok := renderImagePreview(item.Path, maxW, maxH); ok {
				dimLine := subStyle.Render(fmt.Sprintf("%dx%d px  •  Ctrl+C copy path  •  Ctrl+O open folder", imgW, imgH))
				return lipgloss.JoinVertical(lipgloss.Left, header, metaLine, dimLine, divider, "", art), 0, nil
			}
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
		out = lipgloss.JoinVertical(lipgloss.Left, header, subStyle.Render(item.Sub), "", divider, "", logBox, "", subStyle.Render("Ctrl+X: Stop process   •   Ctrl+C: Copy command"))

	case "clip":
		header := accent.Render("⎘  Clipboard Entry #" + item.SessionID)
		if item.Binary == "true" {
			if supportsSixel() {
				maxPxW := max(80, (width-6)*8)
				maxPxH := max(64, (height-9)*16)
				cacheKey := fmt.Sprintf("sixel-clip:%s:%d:%d", item.SessionID, maxPxW, maxPxH)
				var entry cachedImagePreview
				ok := false
				if entry, ok = sixelPreviewCache[cacheKey]; !ok {
					if raw, err := exec.Command("cliphist", "decode", item.SessionID).Output(); err == nil {
						if seq, iw, ih, ok2 := renderSixelBytes(raw, maxPxW, maxPxH); ok2 {
							entry = cachedImagePreview{art: seq, w: iw, h: ih}
							sixelPreviewCache[cacheKey] = entry
							ok = true
						}
					}
				}
				if ok {
					dimLine := subStyle.Render(fmt.Sprintf("%dx%d px (Sixel)  •  Enter: Restore to clipboard", entry.w, entry.h))
					top := lipgloss.JoinVertical(lipgloss.Left, header, subStyle.Render(item.Sub), "", divider, "", dimLine, "")
					return top, 0, &sixelPlacement{rowOffset: lipgloss.Height(top), seq: entry.art}
				}
			}
			maxW := max(16, width-6)
			maxH := max(8, (height-9)*2)
			cacheKey := fmt.Sprintf("img:%s:%d:%d", item.SessionID, maxW, maxH)
			if cached, ok := clipPreviewCache[cacheKey]; ok {
				out = lipgloss.JoinVertical(lipgloss.Left, header, subStyle.Render(item.Sub), "", divider, "", cached)
			} else if raw, err := exec.Command("cliphist", "decode", item.SessionID).Output(); err == nil {
				if art, imgW, imgH, ok := renderImageBytes(raw, maxW, maxH); ok {
					dimLine := subStyle.Render(fmt.Sprintf("%dx%d px  •  Enter: Restore to clipboard", imgW, imgH))
					rendered := lipgloss.JoinVertical(lipgloss.Left, dimLine, "", art)
					clipPreviewCache[cacheKey] = rendered
					out = lipgloss.JoinVertical(lipgloss.Left, header, subStyle.Render(item.Sub), "", divider, "", rendered)
				}
			}
			if out == "" {
				infoBox := lipgloss.NewStyle().
					Border(lipgloss.RoundedBorder()).
					BorderForeground(lipgloss.Color("#45475a")).
					Padding(1, 1).
					Width(max(16, width-4)).
					Render(textStyle.Render(item.Title + "\n\nBinary/Image payload — press Enter to restore to Wayland clipboard."))
				out = lipgloss.JoinVertical(lipgloss.Left, header, subStyle.Render(item.Sub), "", divider, "", infoBox)
			}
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

			subLine := "Enter: Open full view   •   Ctrl+C: Copy   •   Ctrl+X: Delete"
			if maxScroll > 0 {
				subLine = fmt.Sprintf("Lines %d-%d/%d (PgUp/PgDn)   •   Enter: Open   •   Ctrl+C: Copy", s+1, end, total)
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
			return visible, ms, nil
		}
		out = strings.Join(lines[:height], "\n")
	}
	return out, maxScroll, nil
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
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Over, nil)

	out := encodeHalfBlocks(dst, w, h)
	iconCache[key] = out
	return out
}

func isImageFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif":
		return true
	default:
		return false
	}
}

func renderImagePreview(path string, maxW, maxH int) (string, int, int, bool) {
	key := fmt.Sprintf("%s:%d:%d", path, maxW, maxH)
	if cached, ok := imagePreviewCache[key]; ok {
		return cached.art, cached.w, cached.h, true
	}
	f, err := os.Open(path)
	if err != nil {
		return "", 0, 0, false
	}
	defer f.Close()

	src, _, err := image.Decode(f)
	if err != nil {
		return "", 0, 0, false
	}
	art, imgW, imgH, ok := scaleAndEncodeImage(src, maxW, maxH)
	if !ok {
		return "", 0, 0, false
	}
	imagePreviewCache[key] = cachedImagePreview{art: art, w: imgW, h: imgH}
	return art, imgW, imgH, true
}

func renderImageBytes(raw []byte, maxW, maxH int) (string, int, int, bool) {
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", 0, 0, false
	}
	return scaleAndEncodeImage(src, maxW, maxH)
}

func scaleAndEncodeImage(src image.Image, maxW, maxH int) (string, int, int, bool) {
	b := src.Bounds()
	imgW, imgH := b.Dx(), b.Dy()
	if imgW <= 0 || imgH <= 0 {
		return "", 0, 0, false
	}

	w, h := imgW, imgH
	if w > maxW {
		h = h * maxW / w
		w = maxW
	}
	if h > maxH {
		w = w * maxH / h
		h = maxH
	}
	if w < 2 {
		w = 2
	}
	if h < 2 {
		h = 2
	}
	if h%2 != 0 {
		h--
	}

	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Over, nil)
	return encodeHalfBlocks(dst, w, h), imgW, imgH, true
}

func encodeHalfBlocks(dst *image.RGBA, w, h int) string {
	var sb strings.Builder
	for y := 0; y+1 < h; y += 2 {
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
	return sb.String()
}
