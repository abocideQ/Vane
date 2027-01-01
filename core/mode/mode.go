// Package mode implements Vane's three-way (smart / global / direct) hot
// switching state machine with selective precise connection termination.
//
// Switching never restarts mihomo, never reloads runtime.yaml and never
// recreates the TUN adapter: it only issues three PUT /proxies/{group} calls
// and terminates stale non-guarded connections via DELETE /connections/{id}.
package mode

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"vane/core/guard"
	"vane/core/mihomo"
)

// Mode is one of the three hot-switchable routing modes.
type Mode string

const (
	Smart  Mode = "smart"
	Global Mode = "global"
	Direct Mode = "direct"
)

// AllModes lists the modes in UI order.
func AllModes() []Mode { return []Mode{Smart, Global, Direct} }

// Parse validates and normalizes a mode string.
func Parse(s string) (Mode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "smart", "智能", "智能分流":
		return Smart, nil
	case "global", "全局", "全局代理":
		return Global, nil
	case "direct", "直连", "全局直连":
		return Direct, nil
	default:
		return "", fmt.Errorf("invalid mode %q (want smart|global|direct)", s)
	}
}

// Controller is the subset of the mihomo API used by the switcher.
type Controller interface {
	SelectProxy(ctx context.Context, group, name string) error
	GetConnections(ctx context.Context) (*mihomo.ConnectionsSnapshot, error)
	CloseConnection(ctx context.Context, id string) error
}

// Targets computes group selections for a mode.
func Targets(m Mode, smartFallbackProxy bool) map[string]string {
	switch m {
	case Global:
		return map[string]string{
			mihomo.GroupDomestic: mihomo.GroupProxy,
			mihomo.GroupOverseas: mihomo.GroupProxy,
			mihomo.GroupFallback: mihomo.GroupProxy,
		}
	case Direct:
		return map[string]string{
			mihomo.GroupDomestic: "DIRECT",
			mihomo.GroupOverseas: "DIRECT",
			mihomo.GroupFallback: "DIRECT",
		}
	default: // Smart
		fallback := mihomo.ProxySmart
		if smartFallbackProxy {
			fallback = mihomo.GroupProxy
		}
		return map[string]string{
			mihomo.GroupDomestic: "DIRECT",
			mihomo.GroupOverseas: mihomo.GroupProxy,
			mihomo.GroupFallback: fallback,
		}
	}
}

// SwitchResult reports timings and connection termination statistics.
type SwitchResult struct {
	Mode         Mode              `json:"mode"`
	ElapsedMs    float64           `json:"elapsedMs"`
	Closed       int               `json:"closed"`
	Kept         int               `json:"kept"`
	FailedCloses int               `json:"failedCloses"`
	Targets      map[string]string `json:"targets"`
	DisconnectMs float64           `json:"disconnectMs"`
}

// Switcher performs serialized three-way mode switches.
type Switcher struct {
	mu                 sync.Mutex
	ctrl               Controller
	current            Mode
	smartFallbackProxy bool
	guarded            func() map[string]bool
	self               map[string]bool
	now                func() time.Time
}

// NewSwitcher creates a switcher. guarded returns the current guarded process
// set (normalized); self is the set of Vane's own process names.
func NewSwitcher(ctrl Controller, guarded func() map[string]bool, self map[string]bool, initial Mode) *Switcher {
	if guarded == nil {
		guarded = func() map[string]bool { return map[string]bool{} }
	}
	if self == nil {
		self = guard.SelfProcessSet()
	}
	if initial == "" {
		initial = Smart
	}
	return &Switcher{ctrl: ctrl, current: initial, guarded: guarded, self: self, now: time.Now}
}

// Current returns the last applied mode.
func (s *Switcher) Current() Mode {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current
}

// SetSmartFallbackProxy toggles whether smart mode falls back directly to
// Vane-Proxy (pure overseas) instead of Vane-SmartRouter.
func (s *Switcher) SetSmartFallbackProxy(v bool) {
	s.mu.Lock()
	s.smartFallbackProxy = v
	s.mu.Unlock()
}

// SmartFallbackProxy reports the fallback sub-switch.
func (s *Switcher) SmartFallbackProxy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.smartFallbackProxy
}

type proxySnapshotter interface {
	GetProxy(ctx context.Context, name string) (mihomo.ProxyInfo, error)
}

// selectWithRollback selects all target groups concurrently, restoring the
// previous group selections if any of the selections fails.
func (s *Switcher) selectWithRollback(ctx context.Context, targets map[string]string) error {
	groups := make([]string, 0, len(targets))
	for g := range targets {
		groups = append(groups, g)
	}
	sort.Strings(groups)

	previous := make(map[string]string, len(groups))
	if getter, ok := s.ctrl.(proxySnapshotter); ok {
		for _, g := range groups {
			if info, err := getter.GetProxy(ctx, g); err == nil && info.Now != "" {
				previous[g] = info.Now
			}
		}
	}
	oldTargets := Targets(s.current, s.smartFallbackProxy)
	for _, g := range groups {
		if previous[g] == "" {
			previous[g] = oldTargets[g]
		}
	}

	type sel struct {
		group string
		err   error
	}
	results := make([]sel, len(groups))
	var wg sync.WaitGroup
	for i, g := range groups {
		wg.Add(1)
		go func(i int, group string) {
			defer wg.Done()
			err := s.ctrl.SelectProxy(ctx, group, targets[group])
			if err != nil {
				err = fmt.Errorf("select %s=%s: %w", group, targets[group], err)
			}
			results[i] = sel{group: group, err: err}
		}(i, g)
	}
	wg.Wait()

	var errs []error
	for _, r := range results {
		if r.err != nil {
			errs = append(errs, r.err)
		}
	}
	if len(errs) == 0 {
		return nil
	}
	// Roll back every group whose selection may have been changed.
	var rollbackErrs []error
	for _, g := range groups {
		prev := previous[g]
		if prev == "" || prev == targets[g] {
			continue
		}
		if err := s.ctrl.SelectProxy(ctx, g, prev); err != nil {
			rollbackErrs = append(rollbackErrs, fmt.Errorf("rollback %s=%s: %w", g, prev, err))
		}
	}
	return errors.Join(append(errs, rollbackErrs...)...)
}

// Reapply restores the strategy group selections for mode m without closing
// connections (used after runtime config reloads).
func (s *Switcher) Reapply(ctx context.Context, m Mode) error {
	switch m {
	case Smart, Global, Direct:
	default:
		return fmt.Errorf("invalid mode %q", m)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	targets := Targets(m, s.smartFallbackProxy)
	if err := s.selectWithRollback(ctx, targets); err != nil {
		return err
	}
	s.current = m
	return nil
}

// SetCurrent updates the recorded mode without touching the controller (used
// when falling back to smart mode while the kernel is not available).
func (s *Switcher) SetCurrent(m Mode) {
	s.mu.Lock()
	s.current = m
	s.mu.Unlock()
}

// Apply switches to mode m: concurrently selects the three strategy groups,
// then terminates every non-guarded connection.
func (s *Switcher) Apply(ctx context.Context, m Mode) (SwitchResult, error) {
	switch m {
	case Smart, Global, Direct:
	default:
		return SwitchResult{}, fmt.Errorf("invalid mode %q", m)
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	start := s.now()
	targets := Targets(m, s.smartFallbackProxy)
	res := SwitchResult{Mode: m, Targets: targets}

	if err := s.selectWithRollback(ctx, targets); err != nil {
		res.ElapsedMs = float64(s.now().Sub(start).Microseconds()) / 1000
		return res, err
	}

	// Collect and selectively terminate connections.
	discStart := s.now()
	snap, err := s.ctrl.GetConnections(ctx)
	if err != nil {
		res.ElapsedMs = float64(s.now().Sub(start).Microseconds()) / 1000
		s.current = m
		return res, fmt.Errorf("mode applied but listing connections failed: %w", err)
	}
	guardSet := s.guarded()
	var closeIDs []string
	for _, c := range snap.Connections {
		proc := c.ProcessName()
		if guard.MatchProcess(proc, guardSet) || guard.MatchProcess(proc, s.self) {
			res.Kept++
			continue
		}
		closeIDs = append(closeIDs, c.ID)
	}
	if len(closeIDs) > 0 {
		sem := make(chan struct{}, 32)
		var mu sync.Mutex
		var cwg sync.WaitGroup
		for _, id := range closeIDs {
			cwg.Add(1)
			sem <- struct{}{}
			go func(id string) {
				defer cwg.Done()
				defer func() { <-sem }()
				if err := s.ctrl.CloseConnection(ctx, id); err != nil {
					mu.Lock()
					res.FailedCloses++
					mu.Unlock()
					return
				}
				mu.Lock()
				res.Closed++
				mu.Unlock()
			}(id)
		}
		cwg.Wait()
	}
	res.DisconnectMs = float64(s.now().Sub(discStart).Microseconds()) / 1000
	res.ElapsedMs = float64(s.now().Sub(start).Microseconds()) / 1000
	s.current = m
	return res, nil
}

// ShouldKeepConnection reports whether a connection owned by process should be
// preserved during a mode switch.
func ShouldKeepConnection(proc string, guarded, self map[string]bool) bool {
	return guard.MatchProcess(proc, guarded) || guard.MatchProcess(proc, self)
}
