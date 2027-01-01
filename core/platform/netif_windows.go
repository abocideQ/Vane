//go:build windows

package platform

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"strings"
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

// NewDirectDialFunc returns a dialer bound to the physical egress interface so
// Smart Router probes and direct forwards can never be captured by the TUN.
func NewDirectDialFunc(mark int) DialFunc {
	phys, err := PhysicalInterface()
	var physIP net.IP
	if err == nil {
		physIP = net.ParseIP(phys.IPv4)
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		d := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
		if physIP != nil {
			if strings.HasPrefix(network, "udp") {
				d.LocalAddr = &net.UDPAddr{IP: physIP}
			} else {
				d.LocalAddr = &net.TCPAddr{IP: physIP}
			}
		}
		return d.DialContext(ctx, network, addr)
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
