package main

import (
	"strings"
)

// unquoteSystemdEnv removes shell-style quoting added by `systemctl --user show-environment`
// (e.g. QT_QPA_PLATFORM=$'wayland;xcb' -> wayland;xcb).
func unquoteSystemdEnv(v string) string {
	if len(v) >= 3 && strings.HasPrefix(v, "$'") && strings.HasSuffix(v, "'") {
		inner := v[2 : len(v)-1]
		var sb strings.Builder
		sb.Grow(len(inner))
		for i := 0; i < len(inner); i++ {
			if inner[i] == '\\' && i+1 < len(inner) {
				i++
				switch inner[i] {
				case 'n':
					sb.WriteByte('\n')
				case 't':
					sb.WriteByte('\t')
				case 'r':
					sb.WriteByte('\r')
				case '\\':
					sb.WriteByte('\\')
				case '\'':
					sb.WriteByte('\'')
				default:
					sb.WriteByte(inner[i])
				}
				continue
			}
			sb.WriteByte(inner[i])
		}
		return sb.String()
	}
	if len(v) >= 2 && strings.HasPrefix(v, "'") && strings.HasSuffix(v, "'") {
		return v[1 : len(v)-1]
	}
	if len(v) >= 2 && strings.HasPrefix(v, "\"") && strings.HasSuffix(v, "\"") {
		return v[1 : len(v)-1]
	}
	return v
}

type envProfile struct {
	name string
	env  map[string]string
}

var toolkitEnvDB = map[string]envProfile{
	"qt": {
		name: "qt",
		env: map[string]string{
			"QT_QPA_PLATFORM":             "wayland;xcb",
			"QT_AUTO_SCREEN_SCALE_FACTOR": "1",
		},
	},
	"gtk": {
		name: "gtk",
		env: map[string]string{
			"GDK_BACKEND": "wayland,x11",
		},
	},
	"electron": {
		name: "electron",
		env: map[string]string{
			"ELECTRON_OZONE_PLATFORM_HINT": "auto",
		},
	},
	"mozilla": {
		name: "mozilla",
		env: map[string]string{
			"MOZ_ENABLE_WAYLAND": "1",
		},
	},
	"sdl": {
		name: "sdl",
		env: map[string]string{
			"SDL_VIDEODRIVER": "wayland,x11",
		},
	},
	"java": {
		name: "java",
		env: map[string]string{
			"_JAVA_AWT_WM_NONREPARENTING": "1",
		},
	},
}

var appProfileOverrides = map[string]string{
	"dolphin":        "qt",
	"whatsie":        "qt",
	"qps":            "qt",
	"kate":           "qt",
	"okular":         "qt",
	"vlc":            "qt",
	"qbittorrent":    "qt",
	"obs":            "qt",
	"kdenlive":       "qt",
	"konsole":        "qt",
	"gwenview":       "qt",
	"ark":            "qt",
	"spectacle":      "qt",
	"thunar":         "gtk",
	"nautilus":       "gtk",
	"nemo":           "gtk",
	"gimp":           "gtk",
	"inkscape":       "gtk",
	"evince":         "gtk",
	"pavucontrol":    "gtk",
	"code":           "electron",
	"codium":         "electron",
	"discord":        "electron",
	"vesktop":        "electron",
	"obsidian":       "electron",
	"slack":          "electron",
	"spotify":        "electron",
	"github-desktop": "electron",
	"antigravity":    "electron",
	"chrome":         "electron",
	"chromium":       "electron",
	"brave":          "electron",
	"firefox":        "mozilla",
	"zen-bin":        "mozilla",
	"zen-browser":    "mozilla",
	"thunderbird":    "mozilla",
	"librewolf":      "mozilla",
	"steam":          "sdl",
	"heroic":         "sdl",
	"lutris":         "sdl",
	"android-studio": "java",
	"intellij":       "java",
	"idea":           "java",
}

// detectAppToolkit chooses at most one toolkit env profile for the item so
// conflicting toolkit variables are not injected unnecessarily.
func detectAppToolkit(item SearchItem) string {
	bin := strings.ToLower(strings.TrimSuffix(item.Binary, ".exe"))
	if p, ok := appProfileOverrides[bin]; ok {
		return p
	}
	desk := strings.ToLower(strings.TrimSuffix(item.DesktopID, ".desktop"))
	for k, p := range appProfileOverrides {
		if strings.Contains(desk, k) || strings.Contains(bin, k) {
			return p
		}
	}
	cats := strings.ToLower(item.Categories)
	switch {
	case strings.Contains(cats, "qt") || strings.Contains(cats, "kde"):
		return "qt"
	case strings.Contains(cats, "gtk") || strings.Contains(cats, "gnome"):
		return "gtk"
	case strings.Contains(cats, "game"):
		return "sdl"
	case strings.Contains(cats, "java"):
		return "java"
	default:
		return ""
	}
}

// toolkitExclusiveKeys lists variables that should only be set for their matching toolkit.
var toolkitExclusiveKeys = map[string]string{
	"QT_QPA_PLATFORM":             "qt",
	"QT_AUTO_SCREEN_SCALE_FACTOR": "qt",
	"GDK_BACKEND":                 "gtk",
	"ELECTRON_OZONE_PLATFORM_HINT": "electron",
	"MOZ_ENABLE_WAYLAND":          "mozilla",
	"SDL_VIDEODRIVER":             "sdl",
	"_JAVA_AWT_WM_NONREPARENTING": "java",
}

func buildAppEnv(target SearchItem) []string {
	base := buildGuiEnv()
	profileName := detectAppToolkit(target)
	if profileName == "" {
		return base
	}

	hasWayland := false
	envMap := make(map[string]string, len(base))
	var keys []string
	for _, entry := range base {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if k == "WAYLAND_DISPLAY" && v != "" {
			hasWayland = true
		}
		// Drop conflicting exclusive toolkit vars belonging to other toolkits.
		if owner, exclusive := toolkitExclusiveKeys[k]; exclusive && owner != profileName {
			continue
		}
		if _, exists := envMap[k]; !exists {
			keys = append(keys, k)
		}
		envMap[k] = v
	}

	if hasWayland {
		if prof, ok := toolkitEnvDB[profileName]; ok {
			for k, v := range prof.env {
				if _, exists := envMap[k]; !exists {
					keys = append(keys, k)
				}
				// Always ensure QT_QPA_PLATFORM / GDK_BACKEND / etc. are clean (unquoted).
				envMap[k] = v
			}
		}
	}

	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+envMap[k])
	}
	return out
}
