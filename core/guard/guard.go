// Package guard implements Vane's tunnel / mesh / remote process guard list.
//
// Guarded processes are always placed at layer 1 of the mihomo rule set
// (PROCESS-NAME,<name>,DIRECT), their domains are merged into dns.fake-ip-filter
// and their CIDRs into tun.route-exclude-address. They are also preserved by the
// selective connection closer when switching modes.
package guard

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"vane/assets"
)

// Categories used by the built-in preset list.
const (
	CategoryTunnel = "tunnel"
	CategoryMesh   = "mesh"
	CategoryRemote = "remote"
)

// DefaultRouteExcludeCIDRs are always excluded from the TUN route table.
var DefaultRouteExcludeCIDRs = []string{
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"100.64.0.0/10",
	"127.0.0.0/8",
	"169.254.0.0/16",
	"224.0.0.0/4",
	"fc00::/7",
	"fe80::/10",
}

// BaseFakeIPFilters are always merged into dns.fake-ip-filter.
var BaseFakeIPFilters = []string{
	"*.lan",
	"*.local",
	"localhost.ptlogin2.qq.com",
	"time.*.com",
	"ntp.*.com",
	"time.*.gov",
	"time.*.edu.cn",
	"time.*.apple.com",
	"ntp.*.apple.com",
	"*.pool.ntp.org",
	"*.msftconnecttest.com",
	"*.msftncsi.com",
	"www.msftconnecttest.com",
}

// ProcessNames holds per-OS process executable names for a guard preset.
type ProcessNames struct {
	Windows []string `json:"windows"`
	Linux   []string `json:"linux"`
}

// Preset is one built-in guard entry from assets/presets/tunnel_guard.json.
type Preset struct {
	ID                  string       `json:"id"`
	Name                string       `json:"name"`
	Category            string       `json:"category"`
	EnabledByDefault    bool         `json:"enabledByDefault"`
	Processes           ProcessNames `json:"processes"`
	FakeIPBypassDomains []string     `json:"fakeIpBypassDomains"`
	ExcludeCIDRs        []string     `json:"excludeCIDRs"`
}

// PresetWithState is a preset plus its current enable state.
type PresetWithState struct {
	Preset
	Enabled bool `json:"enabled"`
}

// CustomRule is a user-added guard entry (typically selected from running processes).
type CustomRule struct {
	ID                  string    `json:"id"`
	Name                string    `json:"name"`
	ProcessName         string    `json:"processName"`
	FakeIPBypassDomains []string  `json:"fakeIpBypassDomains"`
	ExcludeCIDRs        []string  `json:"excludeCIDRs"`
	CreatedAt           time.Time `json:"createdAt"`
}

// State is the persisted guard configuration.
type State struct {
	PresetEnabled  map[string]bool `json:"presetEnabled,omitempty"`
	Customs        []CustomRule    `json:"customs,omitempty"`
	UpdatedPresets []Preset        `json:"updatedPresets,omitempty"`
}

// Effective is the merged output used by config generation, mode switching and the router.
type Effective struct {
	Processes           []string        `json:"processes"`
	GuardedProcesses    map[string]bool `json:"-"`
	FakeIPBypassDomains []string        `json:"fakeIpBypassDomains"`
	FakeIPFilter        []string        `json:"fakeIpFilter"`
	RouteExcludeCIDRs   []string        `json:"routeExcludeCIDRs"`
}

// Manager owns presets and custom guard rules.
type Manager struct {
	mu      sync.RWMutex
	presets []Preset
	state   State
}

// NewManager builds a Manager from persisted state. If state contains no
// hot-updated presets, the embedded preset list is used.
func NewManager(state State) (*Manager, error) {
	m := &Manager{}
	if len(state.UpdatedPresets) > 0 {
		m.presets = append([]Preset(nil), state.UpdatedPresets...)
	} else {
		presets, err := ParsePresets(assets.TunnelGuardPresetsJSON)
		if err != nil {
			return nil, err
		}
		m.presets = presets
	}
	m.state = state
	if m.state.PresetEnabled == nil {
		m.state.PresetEnabled = map[string]bool{}
	}
	return m, nil
}

// ParsePresets decodes a tunnel_guard.json payload.
func ParsePresets(data []byte) ([]Preset, error) {
	var presets []Preset
	if err := json.Unmarshal(data, &presets); err != nil {
		return nil, fmt.Errorf("parse tunnel guard presets: %w", err)
	}
	seen := map[string]bool{}
	for i := range presets {
		p := &presets[i]
		p.ID = strings.TrimSpace(p.ID)
		if p.ID == "" {
			return nil, errors.New("guard preset missing id")
		}
		if seen[p.ID] {
			return nil, fmt.Errorf("duplicate guard preset id %q", p.ID)
		}
		seen[p.ID] = true
		if p.Category == "" {
			p.Category = CategoryTunnel
		}
	}
	return presets, nil
}

// SetUpdatedPresets hot-updates the built-in preset definitions (persisted by store).
func (m *Manager) SetUpdatedPresets(data []byte) error {
	presets, err := ParsePresets(data)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.presets = presets
	m.state.UpdatedPresets = presets
	return nil
}

// Presets returns all presets with their effective enabled state.
func (m *Manager) Presets() []PresetWithState {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]PresetWithState, 0, len(m.presets))
	for _, p := range m.presets {
		out = append(out, PresetWithState{Preset: p, Enabled: m.presetEnabledLocked(p)})
	}
	return out
}

func (m *Manager) presetEnabledLocked(p Preset) bool {
	if v, ok := m.state.PresetEnabled[p.ID]; ok {
		return v
	}
	return p.EnabledByDefault
}

// SetPresetEnabled toggles one built-in preset.
func (m *Manager) SetPresetEnabled(id string, enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.presets {
		if p.ID == id {
			if m.state.PresetEnabled == nil {
				m.state.PresetEnabled = map[string]bool{}
			}
			m.state.PresetEnabled[id] = enabled
			return nil
		}
	}
	return fmt.Errorf("unknown guard preset %q", id)
}

// Customs returns a copy of the custom guard rules.
func (m *Manager) Customs() []CustomRule {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]CustomRule, len(m.state.Customs))
	copy(out, m.state.Customs)
	return out
}

func newID() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("custom-%d", time.Now().UnixNano())
	}
	return "custom-" + hex.EncodeToString(b)
}

// AddCustom validates and stores a custom guard rule.
func (m *Manager) AddCustom(processName, name string, domains, cidrs []string) (CustomRule, error) {
	proc := NormProcessName(processName)
	if proc == "" {
		return CustomRule{}, errors.New("process name is required")
	}
	if len(proc) > 128 || strings.ContainsAny(proc, `/\`) {
		return CustomRule{}, errors.New("invalid process name")
	}
	domains = cleanStrings(domains)
	for _, d := range domains {
		if strings.ContainsAny(d, " \t\r\n/") {
			return CustomRule{}, fmt.Errorf("invalid fake-ip bypass domain %q", d)
		}
	}
	normCIDRs, err := validateCIDRs(cidrs)
	if err != nil {
		return CustomRule{}, err
	}
	if strings.TrimSpace(name) == "" {
		name = proc
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.state.Customs {
		if strings.EqualFold(c.ProcessName, proc) {
			return CustomRule{}, fmt.Errorf("process %q is already guarded", proc)
		}
	}
	rule := CustomRule{
		ID:                  newID(),
		Name:                strings.TrimSpace(name),
		ProcessName:         proc,
		FakeIPBypassDomains: domains,
		ExcludeCIDRs:        normCIDRs,
		CreatedAt:           time.Now(),
	}
	m.state.Customs = append(m.state.Customs, rule)
	return rule, nil
}

// RemoveCustom deletes a custom guard rule by ID.
func (m *Manager) RemoveCustom(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, c := range m.state.Customs {
		if c.ID == id {
			m.state.Customs = append(m.state.Customs[:i], m.state.Customs[i+1:]...)
			return nil
		}
	}
	return fmt.Errorf("unknown custom guard %q", id)
}

// Snapshot returns the state for persistence.
func (m *Manager) Snapshot() State {
	m.mu.RLock()
	defer m.mu.RUnlock()
	st := State{
		PresetEnabled: make(map[string]bool, len(m.state.PresetEnabled)),
		Customs:       append([]CustomRule(nil), m.state.Customs...),
	}
	for k, v := range m.state.PresetEnabled {
		st.PresetEnabled[k] = v
	}
	if len(m.state.UpdatedPresets) > 0 {
		st.UpdatedPresets = append([]Preset(nil), m.state.UpdatedPresets...)
	}
	return st
}

// Effective merges defaults, enabled presets and custom rules for the current OS.
func (m *Manager) Effective() Effective {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var processes []string
	var bypassDomains []string
	cidrs := []string{}
	for _, p := range m.presets {
		if !m.presetEnabledLocked(p) {
			continue
		}
		processes = append(processes, presetsProcessesForOS(p.Processes)...)
		bypassDomains = append(bypassDomains, p.FakeIPBypassDomains...)
		cidrs = append(cidrs, p.ExcludeCIDRs...)
	}
	for _, c := range m.state.Customs {
		processes = append(processes, processesForCustom(c.ProcessName)...)
		bypassDomains = append(bypassDomains, c.FakeIPBypassDomains...)
		cidrs = append(cidrs, c.ExcludeCIDRs...)
	}

	processes = cleanStrings(processes)
	bypassDomains = cleanStrings(bypassDomains)

	guardSet := map[string]bool{}
	for _, p := range processes {
		guardSet[normalizeKey(p)] = true
	}

	fakeFilter := append([]string{}, BaseFakeIPFilters...)
	fakeFilter = append(fakeFilter, bypassDomains...)
	fakeFilter = cleanStrings(fakeFilter)

	routeExclude := append([]string{}, DefaultRouteExcludeCIDRs...)
	routeExclude = append(routeExclude, cidrs...)
	routeExclude = cleanCIDRStrings(routeExclude)

	return Effective{
		Processes:           processes,
		GuardedProcesses:    guardSet,
		FakeIPBypassDomains: bypassDomains,
		FakeIPFilter:        fakeFilter,
		RouteExcludeCIDRs:   routeExclude,
	}
}

func presetsProcessesForOS(p ProcessNames) []string {
	if runtime.GOOS == "windows" {
		return p.Windows
	}
	return p.Linux
}

func processesForCustom(proc string) []string {
	proc = NormProcessName(proc)
	if runtime.GOOS == "windows" {
		if strings.HasSuffix(strings.ToLower(proc), ".exe") {
			return []string{proc}
		}
		return []string{proc, proc + ".exe"}
	}
	return []string{strings.TrimSuffix(proc, ".exe")}
}

// NormProcessName trims a path and whitespace from a process name.
func NormProcessName(proc string) string {
	proc = strings.TrimSpace(proc)
	if proc == "" {
		return ""
	}
	proc = strings.ReplaceAll(proc, `\`, "/")
	if i := strings.LastIndex(proc, "/"); i >= 0 {
		proc = proc[i+1:]
	}
	return strings.TrimSpace(proc)
}

func normalizeKey(proc string) string {
	p := strings.ToLower(NormProcessName(proc))
	return strings.TrimSuffix(p, ".exe")
}

// MatchProcess reports whether proc is covered by a guarded process set
// produced by Effective or SelfProcessSet. Comparison ignores case, path and
// the optional .exe suffix.
func MatchProcess(proc string, guarded map[string]bool) bool {
	k := normalizeKey(proc)
	if k == "" {
		return false
	}
	return guarded[k]
}

// SelfProcessNames returns the executable names that must never be disconnected
// nor routed through the proxy.
func SelfProcessNames() []string {
	names := []string{"vane", "vane.exe", "vane-daemon", "vane-daemon.exe", "vane-desktop", "vane-desktop.exe"}
	if exe, err := os.Executable(); err == nil {
		names = append(names, filepath.Base(exe))
	}
	if len(os.Args) > 0 && os.Args[0] != "" {
		names = append(names, filepath.Base(os.Args[0]))
	}
	return cleanStrings(names)
}

// SelfProcessSet returns a normalized set including Vane's own process names.
func SelfProcessSet() map[string]bool {
	set := map[string]bool{}
	for _, n := range SelfProcessNames() {
		set[normalizeKey(n)] = true
	}
	return set
}

func cleanStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		key := strings.ToLower(s)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, s)
	}
	return out
}

func cleanCIDRStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		key := strings.ToLower(s)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, s)
	}
	return out
}

func validateCIDRs(in []string) ([]string, error) {
	var out []string
	for _, raw := range in {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		_, ipnet, err := net.ParseCIDR(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid CIDR %q: %w", raw, err)
		}
		out = append(out, ipnet.String())
	}
	out = cleanStrings(out)
	sort.Strings(out)
	return out, nil
}
