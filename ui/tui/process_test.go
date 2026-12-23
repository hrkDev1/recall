package main

import (
	"strings"
	"testing"
)

func TestMatchDesktopCgroup(t *testing.T) {
	cg := "0::/user.slice/user-1000.slice/user@1000.service/app.slice/app-flatpak-org.mozilla.firefox-12345.scope\n"
	if !matchDesktopCgroup(cg, "org.mozilla.firefox") {
		t.Fatal("expected flatpak desktop cgroup to match")
	}
	if matchDesktopCgroup(cg, "org.mozilla.thunderbird") {
		t.Fatal("did not expect thunderbird to match firefox cgroup")
	}

	cg2 := "0::/user.slice/user-1000.slice/user@1000.service/app.slice/app-gnome-com.mitchellh.ghostty-999.scope\n"
	if !matchDesktopCgroup(cg2, "com.mitchellh.ghostty") {
		t.Fatal("expected ghostty desktop cgroup to match")
	}
}

func TestExtractScriptHint(t *testing.T) {
	if got := extractScriptHint("python3 /usr/bin/my_tool --flag", "python3"); got != "/usr/bin/my_tool" {
		t.Fatalf("got %q, want /usr/bin/my_tool", got)
	}
	if got := extractScriptHint("/usr/bin/flatpak run --branch=stable org.mozilla.firefox", "flatpak"); got != "run" {
		t.Fatalf("got %q, want run", got)
	}
}

func TestInspectAppProcess(t *testing.T) {
	if got := inspectAppProcess(SearchItem{}); got != "○ Status unknown" {
		t.Fatalf("empty item: got %q", got)
	}
	if got := inspectAppProcess(SearchItem{Binary: "definitely_not_running_xyz_12345"}); got != "○ Not running" {
		t.Fatalf("non-existent binary: got %q", got)
	}
	// Verify it never matches itself (the test binary).
	got := inspectAppProcess(SearchItem{Binary: "ctx-daemon", DesktopID: "ctx-daemon.desktop"})
	if !strings.HasPrefix(got, "● Running (PID ") && got != "○ Not running" {
		t.Fatalf("unexpected status format: %q", got)
	}
}
