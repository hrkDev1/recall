package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

var genericBins = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "fish": true,
	"python": true, "python3": true, "node": true,
	"flatpak": true, "env": true, "gio": true, "gtk-launch": true,
}

type procMatch struct {
	pid  int
	ppid int
	rss  float64 // KB
}

// inspectAppProcess scans /proc directly (no subprocesses) to match processes
// belonging to the given desktop app for the current user, aggregating RSS and
// identifying the root PID.
func inspectAppProcess(item SearchItem) string {
	desktopBase := strings.TrimSuffix(item.DesktopID, ".desktop")
	targetBin := item.Binary
	if targetBin == "" && item.Exec != "" {
		if fields := strings.Fields(item.Exec); len(fields) > 0 {
			targetBin = filepath.Base(fields[0])
		}
	}
	if targetBin == "" && desktopBase == "" {
		return "○ Status unknown"
	}

	selfPID := os.Getpid()
	uid := uint32(os.Getuid())
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return "○ Status unknown"
	}

	isGeneric := genericBins[targetBin]
	scriptHint := extractScriptHint(item.Exec, targetBin)
	desktopLower := strings.ToLower(desktopBase)

	var matches []procMatch
	matchedSet := make(map[int]bool)

	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 1 || pid == selfPID {
			continue
		}
		procDir := filepath.Join("/proc", e.Name())
		info, err := os.Stat(procDir)
		if err != nil {
			continue
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Uid != uid {
			continue
		}

		if !matchesProc(procDir, targetBin, desktopLower, scriptHint, isGeneric) {
			continue
		}

		ppid, rss := readProcStatus(procDir)
		matches = append(matches, procMatch{pid: pid, ppid: ppid, rss: rss})
		matchedSet[pid] = true
	}

	if len(matches) == 0 {
		return "○ Not running"
	}

	sort.Slice(matches, func(i, j int) bool { return matches[i].pid < matches[j].pid })
	rootPID := matches[0].pid
	var totalKB float64
	foundRoot := false
	for _, m := range matches {
		totalKB += m.rss
		if !foundRoot && !matchedSet[m.ppid] {
			rootPID = m.pid
			foundRoot = true
		}
	}

	memStr := ""
	if totalKB > 0 {
		memStr = fmt.Sprintf(", %.0f MB RAM", totalKB/1024.0)
	}
	if len(matches) > 1 {
		return fmt.Sprintf("● Running (PID %d, %d procs%s)", rootPID, len(matches), memStr)
	}
	return fmt.Sprintf("● Running (PID %d%s)", rootPID, memStr)
}

func matchesProc(procDir, targetBin, desktopLower, scriptHint string, isGeneric bool) bool {
	if desktopLower != "" {
		if cg, err := os.ReadFile(filepath.Join(procDir, "cgroup")); err == nil {
			if matchDesktopCgroup(string(cg), desktopLower) {
				return true
			}
		}
	}

	cmdlineBytes, _ := os.ReadFile(filepath.Join(procDir, "cmdline"))
	var argv []string
	if len(cmdlineBytes) > 0 {
		for _, part := range bytes.Split(bytes.TrimRight(cmdlineBytes, "\x00"), []byte{0}) {
			if len(part) > 0 {
				argv = append(argv, string(part))
			}
		}
	}

	if isGeneric {
		if len(argv) == 0 {
			return false
		}
		joined := strings.ToLower(strings.Join(argv, " "))
		if desktopLower != "" && strings.Contains(joined, desktopLower) {
			return true
		}
		if scriptHint != "" && strings.Contains(joined, strings.ToLower(scriptHint)) {
			return true
		}
		return false
	}

	if exePath, err := os.Readlink(filepath.Join(procDir, "exe")); err == nil {
		exePath = strings.TrimSuffix(exePath, " (deleted)")
		if filepath.Base(exePath) == targetBin {
			return true
		}
	}

	if len(argv) > 0 && filepath.Base(argv[0]) == targetBin {
		return true
	}

	if len(targetBin) <= 15 {
		if comm, err := os.ReadFile(filepath.Join(procDir, "comm")); err == nil {
			if strings.TrimSpace(string(comm)) == targetBin {
				return true
			}
		}
	}
	return false
}

func matchDesktopCgroup(cgroup, desktopLower string) bool {
	for _, line := range strings.Split(cgroup, "\n") {
		idx := strings.LastIndex(line, "/app-")
		if idx == -1 {
			continue
		}
		scope := strings.ToLower(line[idx+1:])
		if strings.Contains(scope, "-"+desktopLower+"-") ||
			strings.Contains(scope, "-"+desktopLower+".") ||
			strings.HasPrefix(scope, "app-"+desktopLower+"-") {
			return true
		}
	}
	return false
}

func extractScriptHint(execLine, targetBin string) string {
	fields := strings.Fields(execLine)
	for i, f := range fields {
		base := filepath.Base(f)
		if base == targetBin {
			if i+1 < len(fields) {
				next := fields[i+1]
				if !strings.HasPrefix(next, "-") {
					return next
				}
			}
		}
	}
	return ""
}

func readProcStatus(procDir string) (ppid int, rssKB float64) {
	raw, err := os.ReadFile(filepath.Join(procDir, "status"))
	if err != nil {
		return 0, 0
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "PPid:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				ppid, _ = strconv.Atoi(fields[1])
			}
		} else if strings.HasPrefix(line, "VmRSS:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				rssKB, _ = strconv.ParseFloat(fields[1], 64)
			}
		}
		if ppid != 0 && rssKB != 0 {
			break
		}
	}
	return ppid, rssKB
}
