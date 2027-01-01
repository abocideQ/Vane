//go:build windows

package platform

import (
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func TestShouldBindPhysical(t *testing.T) {
	cases := []struct {
		network string
		addr    string
		want    bool
	}{
		{"tcp", "93.184.216.34:443", true},
		{"tcp4", "1.1.1.1:53", true},
		{"udp", "223.5.5.5:53", true},
		{"tcp", "127.0.0.1:18998", false},
		{"tcp", "127.0.0.2:80", false},
		{"tcp", "localhost:8080", false},
		{"tcp", "foo.localhost:8080", false},
		{"tcp", "[::1]:443", false},
		{"tcp6", "[2606:4700:4700::1111]:443", false},
		{"tcp", "[2606:4700:4700::1111]:443", false},
		{"udp", "[2001:4860:4860::8888]:53", false},
		{"tcp", "0.0.0.0:80", false},
	}
	for _, tc := range cases {
		if got := shouldBindPhysical(tc.network, tc.addr); got != tc.want {
			t.Errorf("shouldBindPhysical(%q, %q) = %v, want %v", tc.network, tc.addr, got, tc.want)
		}
	}
}

func TestPhysicalIPCacheTTLAndInvalidate(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	var calls int32
	probeErr := false
	cache := newPhysicalIPCache(30*time.Second, func() (net.IP, error) {
		atomic.AddInt32(&calls, 1)
		if probeErr {
			return nil, errors.New("no interface")
		}
		return net.ParseIP("192.0.2.10"), nil
	})
	cache.now = func() time.Time { return now }

	if ip := cache.get(); ip == nil || ip.String() != "192.0.2.10" {
		t.Fatalf("first probe failed: %v", ip)
	}
	if ip := cache.get(); ip == nil || atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("cached probe should not re-run, calls=%d", calls)
	}
	// Still valid just before TTL.
	now = now.Add(29 * time.Second)
	_ = cache.get()
	if atomic.LoadInt32(&calls) != 1 {
		t.Errorf("cache should still be valid at 29s, calls=%d", calls)
	}
	// Expired after TTL -> re-probe.
	now = now.Add(2 * time.Second)
	_ = cache.get()
	if atomic.LoadInt32(&calls) != 2 {
		t.Errorf("cache should expire after TTL, calls=%d", calls)
	}
	// Explicit invalidation (dial failure / network switch) -> immediate re-probe.
	cache.invalidate()
	_ = cache.get()
	if atomic.LoadInt32(&calls) != 3 {
		t.Errorf("invalidate should force re-probe, calls=%d", calls)
	}
	// Probe failure clears the cache and returns nil.
	cache.invalidate()
	probeErr = true
	if ip := cache.get(); ip != nil {
		t.Errorf("probe failure should return nil, got %v", ip)
	}
	probeErr = false
	if ip := cache.get(); ip == nil {
		t.Errorf("cache should recover after probe succeeds again")
	}
}
