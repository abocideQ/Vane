package router

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"time"

	"vane/core/script"
)

// handleUDPAssociate implements a minimal SOCKS5 UDP ASSOCIATE relay. Because
// the staggered race is a TCP + TLS handshake mechanism, UDP datagrams are
// routed using quick decisions only (override -> script -> cache -> DIRECT);
// datagrams explicitly destined for PROXY/REJECT are dropped so that clients
// fall back to TCP through the full decision pipeline.
func (s *Server) handleUDPAssociate(ctl net.Conn) {
	in, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		_ = writeSocks5Reply(ctl, 0x01)
		return
	}
	defer in.Close()
	boundPort := in.LocalAddr().(*net.UDPAddr).Port
	reply := []byte{0x05, 0x00, 0x00, 0x01, 127, 0, 0, 1, byte(boundPort >> 8), byte(boundPort)}
	if _, err := ctl.Write(reply); err != nil {
		return
	}
	out, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return
	}
	defer out.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		var b [64]byte
		for {
			if _, err := ctl.Read(b[:]); err != nil {
				return
			}
		}
	}()

	var clientAddr atomic.Value // *net.UDPAddr

	// Remote -> client pump.
	go func() {
		buf := make([]byte, 65535)
		for {
			select {
			case <-done:
				return
			default:
			}
			_ = out.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
			n, src, err := out.ReadFromUDP(buf)
			if err != nil {
				continue
			}
			v := clientAddr.Load()
			if v == nil {
				continue
			}
			ca := v.(*net.UDPAddr)
			pkt := buildUDPResponse(src, buf[:n])
			_, _ = in.WriteToUDP(pkt, ca)
		}
	}()

	buf := make([]byte, 65535)
	for {
		select {
		case <-done:
			return
		default:
		}
		_ = in.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		n, src, err := in.ReadFromUDP(buf)
		if err != nil {
			continue
		}
		clientAddr.Store(src)
		host, port, payload, err := parseUDPRequest(buf[:n])
		if err != nil || port <= 0 {
			continue
		}
		decision := s.udpDecision(host, port)
		if decision == "REJECT" || decision == "PROXY" {
			s.record(Entry{Host: host, Port: port, Decision: decision, Reason: "udp quick decision", Source: "udp"})
			continue
		}
		target, err := s.resolveUDPTarget(host, port)
		if err != nil {
			continue
		}
		_, _ = out.WriteToUDP(payload, target)
	}
}

func (s *Server) udpDecision(host string, port int) string {
	h := normalizeHost(host)
	if isLoopbackTarget(h) {
		return "DIRECT"
	}
	if ov, ok := s.matchOverride(h); ok {
		d, _ := parseTarget(ov.Target)
		if d == "" {
			return "DIRECT"
		}
		return d
	}
	if eng := s.getScript(); eng != nil {
		res := eng.Eval(script.RouteContext{Host: h, Port: port, Protocol: "udp", IP: ipLiteralOrEmpty(h)})
		if res.Decision != "" && res.Decision != "AUTO" {
			if d, _ := parseTarget(res.Decision); d != "" {
				return d
			}
		}
	}
	if cached, ok := s.lookupCache(h); ok {
		switch cached.Decision {
		case "PROXY", "REJECT", "DIRECT":
			return cached.Decision
		}
	}
	return "DIRECT"
}

func (s *Server) resolveUDPTarget(host string, port int) (*net.UDPAddr, error) {
	h := normalizeHost(host)
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}, nil
	}
	if ip := net.ParseIP(h); ip != nil {
		return &net.UDPAddr{IP: ip, Port: port}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ans := s.getResolver().Resolve(ctx, host)
	if len(ans.IPs) > 0 {
		return &net.UDPAddr{IP: ans.IPs[0], Port: port}, nil
	}
	ips, err := net.LookupIP(host)
	if err != nil || len(ips) == 0 {
		return nil, errors.New("udp resolve failed")
	}
	return &net.UDPAddr{IP: ips[0], Port: port}, nil
}

func parseUDPRequest(data []byte) (host string, port int, payload []byte, err error) {
	if len(data) < 4 || data[0] != 0 || data[1] != 0 {
		return "", 0, nil, errors.New("invalid socks5 udp header")
	}
	if data[2] != 0 {
		return "", 0, nil, errors.New("fragmented udp unsupported")
	}
	p := data[4:]
	switch data[3] {
	case 0x01:
		if len(p) < 4+2 {
			return "", 0, nil, errors.New("short udp ipv4")
		}
		host = net.IP(p[:4]).String()
		p = p[4:]
	case 0x03:
		if len(p) < 1 {
			return "", 0, nil, errors.New("short udp domain")
		}
		l := int(p[0])
		p = p[1:]
		if len(p) < l+2 {
			return "", 0, nil, errors.New("short udp domain data")
		}
		host = string(p[:l])
		p = p[l:]
	case 0x04:
		if len(p) < 16+2 {
			return "", 0, nil, errors.New("short udp ipv6")
		}
		host = net.IP(p[:16]).String()
		p = p[16:]
	default:
		return "", 0, nil, errors.New("bad udp atyp")
	}
	port = int(binary.BigEndian.Uint16(p[:2]))
	return host, port, p[2:], nil
}

func buildUDPResponse(from *net.UDPAddr, payload []byte) []byte {
	var hdr []byte
	if ip4 := from.IP.To4(); ip4 != nil {
		hdr = append([]byte{0, 0, 0, 0x01}, ip4...)
	} else {
		hdr = append([]byte{0, 0, 0, 0x04}, from.IP.To16()...)
	}
	hdr = append(hdr, byte(from.Port>>8), byte(from.Port))
	return append(hdr, payload...)
}
