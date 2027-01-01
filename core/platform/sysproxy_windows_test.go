//go:build windows

package platform

import (
	"os"
	"reflect"
	"testing"
)

// TestWindowsSystemProxyRoundTrip exercises the real HKCU Internet Settings
// registry values and WinInet broadcast. It is opt-in because it briefly
// changes the machine's system proxy, and always restores the original state.
//
//	VANE_TEST_SYSPROXY=1 go test ./core/platform -run TestWindowsSystemProxyRoundTrip -v
func TestWindowsSystemProxyRoundTrip(t *testing.T) {
	if os.Getenv("VANE_TEST_SYSPROXY") != "1" {
		t.Skip("set VANE_TEST_SYSPROXY=1 to run the real system proxy round-trip")
	}
	p := New()
	orig, err := p.GetSystemProxy()
	if err != nil {
		t.Fatalf("GetSystemProxy: %v", err)
	}
	restored := false
	restore := func() {
		if restored {
			return
		}
		restored = true
		if err := p.RestoreSystemProxy(orig); err != nil {
			t.Errorf("RestoreSystemProxy: %v", err)
		}
	}
	defer restore()

	if err := p.SetSystemProxy("127.0.0.1:7890"); err != nil {
		t.Fatalf("SetSystemProxy: %v", err)
	}
	mid, err := p.GetSystemProxy()
	if err != nil {
		t.Fatalf("GetSystemProxy after set: %v", err)
	}
	if mid.Raw["ProxyEnable"] != "1" {
		t.Errorf("ProxyEnable = %q, want 1", mid.Raw["ProxyEnable"])
	}
	if mid.Raw["ProxyServer"] != "127.0.0.1:7890" {
		t.Errorf("ProxyServer = %q", mid.Raw["ProxyServer"])
	}
	if mid.Raw["ProxyOverride"] == "" || mid.Raw["ProxyOverride"] == AbsentMarker {
		t.Errorf("ProxyOverride not set: %q", mid.Raw["ProxyOverride"])
	}

	restore()
	after, err := p.GetSystemProxy()
	if err != nil {
		t.Fatalf("GetSystemProxy after restore: %v", err)
	}
	if !reflect.DeepEqual(after.Raw, orig.Raw) {
		t.Errorf("system proxy not restored.\norig:  %#v\nafter: %#v", orig.Raw, after.Raw)
	}
}
