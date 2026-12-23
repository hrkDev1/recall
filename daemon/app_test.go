package main

import "testing"

func TestExtractAppBinary(t *testing.T) {
	cases := []struct {
		exec string
		want string
	}{
		{"firefox %u", "firefox"},
		{"env QT_QPA_PLATFORM=wayland obsidian", "obsidian"},
		{"env -u DISPLAY /usr/bin/ghostty --gtk-single-instance=true", "ghostty"},
		{"nice -n 10 /usr/bin/htop", "htop"},
		{`"/opt/My App/my-app" --flag`, "my-app"},
		{"/usr/bin/flatpak run org.mozilla.firefox", "flatpak"},
	}
	for _, tc := range cases {
		if got := extractAppBinary(tc.exec); got != tc.want {
			t.Errorf("extractAppBinary(%q) = %q, want %q", tc.exec, got, tc.want)
		}
	}
}
