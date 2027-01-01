package platform

import (
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/shirou/gopsutil/v3/process"
)

// ProcessInfo is a deduplicated running process entry returned by /api/processes.
type ProcessInfo struct {
	Name      string `json:"name"`
	ExePath   string `json:"exePath"`
	PIDCount  int    `json:"pidCount"`
	IsGuarded bool   `json:"isGuarded"`
}

func normProcKey(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	n = strings.ReplaceAll(n, `\`, "/")
	if i := strings.LastIndex(n, "/"); i >= 0 {
		n = n[i+1:]
	}
	return strings.TrimSuffix(n, ".exe")
}

// ListProcesses enumerates running processes with gopsutil, deduplicated by
// process name, and marks those covered by the guarded process set.
func ListProcesses(guarded map[string]bool) ([]ProcessInfo, error) {
	procs, err := process.Processes()
	if err != nil {
		return nil, err
	}
	byKey := map[string]*ProcessInfo{}
	for _, p := range procs {
		name, err := p.Name()
		if err != nil {
			continue
		}
		name = strings.TrimSpace(filepath.Base(name))
		if name == "" || name == "." || name == "/" {
			continue
		}
		key := strings.ToLower(name)
		info, ok := byKey[key]
		if !ok {
			info = &ProcessInfo{Name: name}
			byKey[key] = info
		}
		info.PIDCount++
		if info.ExePath == "" {
			if exe, err := p.Exe(); err == nil && exe != "" {
				info.ExePath = exe
			}
		}
	}
	out := make([]ProcessInfo, 0, len(byKey))
	for _, info := range byKey {
		k := normProcKey(info.Name)
		info.IsGuarded = guarded[k] || guarded[strings.ToLower(info.Name)]
		out = append(out, *info)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsGuarded != out[j].IsGuarded {
			return out[i].IsGuarded
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

// PlatformName returns the runtime OS name used in telemetry / diagnostics.
func PlatformName() string { return runtime.GOOS }
