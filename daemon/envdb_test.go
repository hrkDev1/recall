package main

import (
	"strings"
	"testing"
)

func TestUnquoteSystemdEnv(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"$'wayland;xcb'", "wayland;xcb"},
		{"$'a b\\nc'", "a b\nc"},
		{"'wayland'", "wayland"},
		{`"wayland;xcb"`, "wayland;xcb"},
		{"wayland-1", "wayland-1"},
	}
	for _, tc := range cases {
		if got := unquoteSystemdEnv(tc.in); got != tc.want {
			t.Errorf("unquoteSystemdEnv(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestDetectAppToolkit(t *testing.T) {
	if got := detectAppToolkit(SearchItem{Binary: "dolphin", DesktopID: "org.kde.dolphin.desktop"}); got != "qt" {
		t.Fatalf("dolphin: got %q, want qt", got)
	}
	if got := detectAppToolkit(SearchItem{Binary: "whatsie", DesktopID: "com.ktechpit.whatsie.desktop"}); got != "qt" {
		t.Fatalf("whatsie: got %q, want qt", got)
	}
	if got := detectAppToolkit(SearchItem{Binary: "firefox"}); got != "mozilla" {
		t.Fatalf("firefox: got %q, want mozilla", got)
	}
	if got := detectAppToolkit(SearchItem{Binary: "code"}); got != "electron" {
		t.Fatalf("code: got %q, want electron", got)
	}
}

func TestBuildAppEnvNoConflicts(t *testing.T) {
	t.Setenv("WAYLAND_DISPLAY", "wayland-1")
	t.Setenv("QT_QPA_PLATFORM", "$'wayland;xcb'")
	t.Setenv("GDK_BACKEND", "wayland,x11")

	env := buildAppEnv(SearchItem{Binary: "whatsie", DesktopID: "com.ktechpit.whatsie.desktop"})
	var qtVal string
	hasGDK := false
	for _, e := range env {
		if strings.HasPrefix(e, "QT_QPA_PLATFORM=") {
			qtVal = strings.TrimPrefix(e, "QT_QPA_PLATFORM=")
		}
		if strings.HasPrefix(e, "GDK_BACKEND=") {
			hasGDK = true
		}
	}
	if qtVal != "wayland;xcb" {
		t.Fatalf("QT_QPA_PLATFORM = %q, want wayland;xcb", qtVal)
	}
	if hasGDK {
		t.Fatalf("expected GDK_BACKEND to be omitted for qt app")
	}
}
