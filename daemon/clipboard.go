package main

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
	"unicode/utf8"
)

func listClipboardItems(query string, limit int) []SearchItem {
	bin, err := exec.LookPath("cliphist")
	if err != nil {
		return nil
	}

	out, err := exec.Command(bin, "list").Output()
	if err != nil {
		return nil
	}

	q := strings.ToLower(strings.TrimSpace(query))
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")

	var items []SearchItem
	for _, line := range lines {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) != 2 {
			continue
		}
		id := strings.TrimSpace(parts[0])
		preview := strings.TrimSpace(parts[1])
		if q != "" && !strings.Contains(strings.ToLower(preview), q) {
			continue
		}
		isBinary := strings.HasPrefix(preview, "[[ binary data")
		sub := fmt.Sprintf("Clipboard #%s • Enter to copy", id)
		if isBinary {
			sub = fmt.Sprintf("Binary / Image #%s • Enter to copy to Wayland clipboard", id)
		}

		items = append(items, SearchItem{
			Type:      "clip",
			Title:     preview,
			Sub:       sub,
			SessionID: id, // reuse SessionID field to carry cliphist entry ID
			Binary:    fmt.Sprintf("%v", isBinary),
		})

		if limit > 0 && len(items) >= limit {
			break
		}
	}
	return items
}

func deleteClipboardItem(id string) error {
	if id == "" {
		return nil
	}
	bin, err := exec.LookPath("cliphist")
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, "delete")
	cmd.Stdin = strings.NewReader(id + "\t\n")
	return cmd.Run()
}

func decodeClipboardItem(id string) string {
	if id == "" {
		return ""
	}
	bin, err := exec.LookPath("cliphist")
	if err != nil {
		return "[cliphist not found]"
	}

	cmd := exec.Command(bin, "decode", id)
	raw, err := cmd.Output()
	if err != nil {
		return fmt.Sprintf("[decode error: %v]", err)
	}

	if !utf8.Valid(raw) {
		return fmt.Sprintf("[Binary payload • %d bytes • press Enter to copy to clipboard]", len(raw))
	}

	txt := string(raw)
	if len(txt) > 4000 {
		txt = txt[:4000] + "\n... [truncated]"
	}
	return txt
}

func copyClipboardItemToWayland(id string) error {
	if id == "" {
		return fmt.Errorf("empty cliphist id")
	}
	clipbin, err := exec.LookPath("cliphist")
	if err != nil {
		return err
	}
	dec := exec.Command(clipbin, "decode", id)
	raw, err := dec.Output()
	if err != nil {
		return err
	}
	wlcopy, err := exec.LookPath("wl-copy")
	if err != nil {
		return fmt.Errorf("wl-copy not found: %w", err)
	}
	cp := exec.Command(wlcopy)
	cp.Env = buildGuiEnv()
	cp.Stdin = bytes.NewReader(raw)
	return cp.Run()
}