//go:build linux

package platform

import (
	"context"
	"errors"
	"log"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
)

var soMarkWarnOnce sync.Once

func defaultRoutingMark() int { return 6666 }

var linuxVirtualPrefixes = []string{
	"lo", "tun", "tap", "wg", "utun", "tailscale", "zt", "docker", "br-",
	"veth", "virbr", "cni", "flannel", "kube", "podman", "vane", "mihomo", "clash",
}

func looksVirtualLinux(name string) bool {
	l := strings.ToLower(name)
	for _, p := range linuxVirtualPrefixes {
		if strings.HasPrefix(l, p) || strings.Contains(l, p) {
			return true
		}
	}
	return false
}

// PhysicalInterface returns the first physical interface with an IPv4 address.
func PhysicalInterface() (InterfaceInfo, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return InterfaceInfo{}, err
	}
	for _, ifi := range ifaces {
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagLoopback != 0 {
			continue
		}
		if looksVirtualLinux(ifi.Name) {
			continue
		}
		// skip interfaces without carrier when operstate is available
		if b, err := os.ReadFile("/sys/class/net/" + ifi.Name + "/operstate"); err == nil {
			state := strings.TrimSpace(string(b))
			if state != "up" && state != "unknown" {
				continue
			}
		}
		addrs, err := ifi.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			ip4 := ip.To4()
			if ip4 != nil && !ip4.IsLoopback() && !ip4.IsLinkLocalUnicast() {
				return InterfaceInfo{Name: ifi.Name, Index: ifi.Index, IPv4: ip4.String()}, nil
			}
		}
	}
	return InterfaceInfo{}, errors.New("no physical network interface with IPv4 address found")
}

// NewDirectDialFunc returns a dialer whose sockets carry SO_MARK so that
// Smart Router traffic bypasses TUN rules coordinated with mihomo routing-mark.
func NewDirectDialFunc(mark int) DialFunc {
	if mark <= 0 {
		mark = defaultRoutingMark()
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		d := &net.Dialer{
			Timeout:   5 * time.Second,
			KeepAlive: 30 * time.Second,
			Control: func(network, address string, c syscall.RawConn) error {
				var serr error
				if err := c.Control(func(fd uintptr) {
					serr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_MARK, mark)
				}); err != nil {
					return err
				}
				if serr != nil && IsSOmarkPermissionError(serr) {
					// Unprivileged processes cannot set SO_MARK. Degrade gracefully:
					// the layer-1 PROCESS-NAME rule (vane-daemon / vane-desktop)
					// already prevents Smart Router traffic from looping through TUN.
					soMarkWarnOnce.Do(func() {
						log.Printf("[vane] SO_MARK 不可用（%v），已降级为进程白名单防回环", serr)
					})
					return nil
				}
				return serr
			},
		}
		return d.DialContext(ctx, network, addr)
	}
}

// PhysicalIPv4 returns the physical interface IPv4 (for diagnostics).
func PhysicalIPv4() string {
	info, err := PhysicalInterface()
	if err != nil {
		return ""
	}
	return info.IPv4
}
