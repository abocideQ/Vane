// Package platform isolates every operating-system specific detail of Vane.
// No other package under core/ contains OS-specific code.
package platform

import (
	"context"
	"errors"
	"net"
	"os"
	"syscall"
)

// AbsentMarker is stored in SystemProxyState.Raw when a value did not exist
// before Vane modified it.
const AbsentMarker = "\x00__VANE_ABSENT__"

// SystemProxyState captures the original system proxy configuration before
// Vane enables the system proxy. It is persisted as a dirty flag so that a
// crash or forced kill can be cleaned up on the next start.
type SystemProxyState struct {
	Backend string            `json:"backend"` // windows | gnome | kde | none
	Raw     map[string]string `json:"raw"`
}

// InterfaceInfo describes the physical egress interface selected for anti-loop dialing.
type InterfaceInfo struct {
	Name   string `json:"name"`
	Index  int    `json:"index"`
	IPv4   string `json:"ipv4"`
	IsLoop bool   `json:"-"`
}

// DialFunc matches net.Dialer.DialContext.
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// IsSOmarkPermissionError reports whether err is EPERM/EACCES, which happens
// on Linux when an unprivileged process sets SO_MARK. In that case Vane
// degrades gracefully and relies on the layer-1 PROCESS-NAME rule for anti-loop.
func IsSOmarkPermissionError(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES)
}

// Platform is the cross-platform abstraction implemented separately for
// Windows and Linux.
type Platform interface {
	Name() string
	GetSystemProxy() (SystemProxyState, error)
	SetSystemProxy(addr string) error
	RestoreSystemProxy(state SystemProxyState) error
	ClearSystemProxy() error
	IsElevated() bool
	CheckTunPrivilege(binPath string) (ok bool, detail string)
	GrantTunPrivilege(binPath string) error
	RequestElevation() error
	SetAutoStart(enabled bool, exePath string) error
	IsAutoStart(exePath string) bool
}

// New returns the Platform implementation for the current operating system.
func New() Platform { return newPlatform() }

// elevationArgs returns the original command line arguments plus the internal
// flag telling the elevated child it is replacing the current instance.
func elevationArgs() []string {
	args := append([]string{}, os.Args[1:]...)
	for _, a := range args {
		if a == "--replace-instance" {
			return args
		}
	}
	return append(args, "--replace-instance")
}

// OpenURL opens an http(s) URL with the system default browser.
func OpenURL(rawURL string) error { return openURL(rawURL) }

// RevealPath shows a downloaded file in the system file manager.
func RevealPath(path string) error { return revealPath(path) }

// TrimWorkingSet asks the OS to release unused resident pages of the current
// process (used after destroying the WebView window to minimize tray memory).
func TrimWorkingSet() { trimWorkingSet() }

// DefaultRoutingMark returns the mihomo routing-mark used on this OS.
// Linux uses 6666 to exempt Vane's direct dialer from TUN capture; Windows uses 0
// (physical NIC binding + PROCESS-NAME rule are used instead).
func DefaultRoutingMark() int {
	return defaultRoutingMark()
}
