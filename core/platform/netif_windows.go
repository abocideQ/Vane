//go:build windows

package platform

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func defaultRoutingMark() int { return 0 }

var (
	iphlpapiDLL          = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetBestInterface = iphlpapiDLL.NewProc("GetBestInterface")
)

var virtualIfaceHints = []string{
	"wintun", "mihomo", "clash", "tun", "tap", "wg", "wireguard", "utun",
	"tailscale", "zerotier", "vpn", "hyper-v", "vmware", "virtualbox",
	"loopback", "isatap", "teredo", "bluetooth", "vane", "docker",
	"vethernet", "npcap", "wsl", "sing-box", "sangfor", "easyconnect",
}

func looksVirtualInterface(name string) bool {
	l := strings.ToLower(strings.TrimSpace(name))
	for _, h := range virtualIfaceHints {
		if h == "wg" {
			// only match wg followed by digit, to avoid excluding real adapters
			if strings.HasPrefix(l, "wg") && len(l) > 2 && l[2] >= '0' && l[2] <= '9' {
				return true
			}
			continue
		}
		if strings.Contains(l, h) {
			return true
		}
	}
	return false
}

// PhysicalInterface selects the default physical egress interface, excluding
// Wintun / TUN / VPN / virtual adapters.
func PhysicalInterface() (InterfaceInfo, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return InterfaceInfo{}, err
	}
	bestIdx := bestInterfaceIndex()
	byIndex := map[int]net.Interface{}
	for _, ifi := range ifaces {
		byIndex[ifi.Index] = ifi
	}
	findIPv4 := func(ifi net.Interface) string {
		addrs, err := ifi.Addrs()
		if err != nil {
			return ""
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
			if ip4 != nil && !ip4.IsLoopback() && !ip4.IsLinkLocalUnicast() && !ip4.IsUnspecified() {
				return ip4.String()
			}
		}
		return ""
	}
	eligible := func(ifi net.Interface) bool {
		return ifi.Flags&net.FlagUp != 0 && ifi.Flags&net.FlagLoopback == 0 && !looksVirtualInterface(ifi.Name)
	}
	if bestIdx > 0 {
		if ifi, ok := byIndex[bestIdx]; ok && eligible(ifi) {
			if ip := findIPv4(ifi); ip != "" {
				return InterfaceInfo{Name: ifi.Name, Index: ifi.Index, IPv4: ip}, nil
			}
		}
	}
	for _, ifi := range ifaces {
		if !eligible(ifi) {
			continue
		}
		if ip := findIPv4(ifi); ip != "" {
			return InterfaceInfo{Name: ifi.Name, Index: ifi.Index, IPv4: ip}, nil
		}
	}
	return InterfaceInfo{}, errors.New("no physical network interface with IPv4 address found")
}

func bestInterfaceIndex() int {
	// Ask Windows which interface routes to a public address (1.1.1.1).
	dest := binary.LittleEndian.Uint32([]byte{1, 1, 1, 1})
	var idx uint32
	r1, _, _ := procGetBestInterface.Call(uintptr(unsafe.Pointer(&dest)), uintptr(unsafe.Pointer(&idx)))
	if r1 == 0 {
		return int(idx)
	}
	return 0
}

// physicalIPCache caches the probe for a short TTL and can be invalidated
// immediately when a dial fails (e.g. laptop switched Wi-Fi / woke from sleep).
type physicalIPCache struct {
	mu    sync.Mutex
	ttl   time.Duration
	probe func() (net.IP, error)
	now   func() time.Time
	ip    net.IP
	at    time.Time
}

func newPhysicalIPCache(ttl time.Duration, probe func() (net.IP, error)) *physicalIPCache {
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	return &physicalIPCache{ttl: ttl, probe: probe, now: time.Now}
}

func (c *physicalIPCache) get() net.IP {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if c.ip != nil && !c.at.IsZero() && now.Sub(c.at) < c.ttl {
		return c.ip
	}
	ip, err := c.probe()
	if err != nil || ip == nil {
		c.ip = nil
		c.at = time.Time{}
		return nil
	}
	c.ip = ip
	c.at = now
	return ip
}

func (c *physicalIPCache) invalidate() {
	c.mu.Lock()
	c.ip = nil
	c.at = time.Time{}
	c.mu.Unlock()
}

// shouldBindPhysical reports whether a dial target qualifies for binding to
// the physical egress adapter. Loopback targets and IPv6 targets are never
// bound: binding an IPv4 source address would break 127.0.0.1 and IPv6 dials.
func shouldBindPhysical(network, addr string) bool {
	n := strings.ToLower(network)
	if strings.Contains(n, "6") {
		return false
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if host == "" {
		return false
	}
	lower := strings.ToLower(host)
	if lower == "localhost" || strings.HasSuffix(lower, ".localhost") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() || ip.IsUnspecified() {
			return false
		}
		// Only IPv4 targets can be bound to the IPv4 physical address.
		return ip.To4() != nil
	}
	return true
}

// NewDirectDialFunc returns a dialer that dynamically binds outbound
// connections to the current physical egress IPv4 address. The probe is cached
// for a short TTL, invalidated and retried on failure, and skipped for
// loopback / IPv6 targets. PROCESS-NAME layer-1 rules remain the primary
// anti-loop guarantee, so an unbound retry is still safe.
func NewDirectDialFunc(mark int) DialFunc {
	cache := newPhysicalIPCache(30*time.Second, func() (net.IP, error) {
		info, err := PhysicalInterface()
		if err != nil {
			return nil, err
		}
		return net.ParseIP(info.IPv4), nil
	})
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		dial := func(bind net.IP) (net.Conn, error) {
			d := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
			if bind != nil {
				if strings.HasPrefix(strings.ToLower(network), "udp") {
					d.LocalAddr = &net.UDPAddr{IP: bind}
				} else {
					d.LocalAddr = &net.TCPAddr{IP: bind}
				}
			}
			return d.DialContext(ctx, network, addr)
		}
		if !shouldBindPhysical(network, addr) {
			return dial(nil)
		}
		physIP := cache.get()
		if physIP == nil {
			return dial(nil)
		}
		conn, err := dial(physIP)
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, err
		}
		// Network may have changed (Wi-Fi switch / wake from sleep): invalidate
		// the cache, re-probe once, retry with the fresh IP, then retry unbound.
		cache.invalidate()
		if fresh := cache.get(); fresh != nil && !fresh.Equal(physIP) {
			if conn2, err2 := dial(fresh); err2 == nil {
				return conn2, nil
			}
		}
		return dial(nil)
	}
}

// PhysicalIPv4 returns the cached physical interface IPv4 (for diagnostics).
func PhysicalIPv4() string {
	info, err := PhysicalInterface()
	if err != nil {
		return ""
	}
	return info.IPv4
}
