package router

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

const maxFirstPacket = 16 * 1024

// FirstPacket buffers the client's first bytes (typically a TLS ClientHello)
// so they can be replayed identically to whichever upstream wins the race.
type FirstPacket struct {
	ready chan struct{}
	data  []byte
	err   error
}

// StartFirstPacket begins reading the first packet from client in the
// background. noDataTimeout bounds how long we wait for protocols where the
// server speaks first. The client read deadline is cleared before ready closes.
func StartFirstPacket(client net.Conn, noDataTimeout time.Duration) *FirstPacket {
	fp := &FirstPacket{ready: make(chan struct{})}
	if noDataTimeout <= 0 {
		noDataTimeout = 120 * time.Millisecond
	}
	go func() {
		defer close(fp.ready)
		defer func() { _ = client.SetReadDeadline(time.Time{}) }()
		_ = client.SetReadDeadline(time.Now().Add(noDataTimeout))
		buf := make([]byte, 0, 2048)
		tmp := make([]byte, 4096)
		decidedTLS := false
		isTLS := false
		need := 0
		for len(buf) < maxFirstPacket {
			n, err := client.Read(tmp)
			if n > 0 {
				remaining := maxFirstPacket - len(buf)
				if n > remaining {
					n = remaining
				}
				buf = append(buf, tmp[:n]...)
				if !decidedTLS && len(buf) >= 5 {
					decidedTLS = true
					if looksLikeTLS(buf) {
						isTLS = true
						need = 5 + int(binary.BigEndian.Uint16(buf[3:5]))
						if need <= 5 {
							need = 5
						}
						if need > maxFirstPacket {
							need = maxFirstPacket
						}
					}
				}
				if isTLS {
					if len(buf) >= need {
						break
					}
					// ClientHello record is fragmented across TCP segments.
					_ = client.SetReadDeadline(time.Now().Add(600 * time.Millisecond))
					continue
				}
				if decidedTLS || len(buf) > 0 {
					// Non-TLS: first chunk is enough. Try one short extra read
					// to coalesce bytes already queued.
					_ = client.SetReadDeadline(time.Now().Add(3 * time.Millisecond))
					if n2, _ := client.Read(tmp); n2 > 0 {
						remaining := maxFirstPacket - len(buf)
						if n2 > remaining {
							n2 = remaining
						}
						buf = append(buf, tmp[:n2]...)
					}
					break
				}
			}
			if err != nil {
				if ne, ok := err.(net.Error); ok && ne.Timeout() {
					// No data within the grace window: server-speaks-first protocol.
					break
				}
				if len(buf) == 0 {
					if !errors.Is(err, io.EOF) {
						fp.err = err
					} else {
						fp.err = err
					}
				}
				break
			}
		}
		// If we have fewer than 5 bytes and it looks like a slow TLS header, still return what we got.
		if len(buf) > 0 {
			fp.data = append([]byte(nil), buf...)
		}
	}()
	return fp
}

// Wait blocks until the first packet is available or ctx is cancelled.
func (fp *FirstPacket) Wait(ctx context.Context) ([]byte, error) {
	select {
	case <-fp.ready:
		return fp.data, fp.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// looksLikeTLS reports whether data starts with a TLS handshake record header.
func looksLikeTLS(data []byte) bool {
	return len(data) >= 5 && data[0] == 0x16 && data[1] == 0x03 && data[2] >= 0x01 && data[2] <= 0x04
}

// parseClientHelloSNI extracts the SNI host_name from a TLS ClientHello record.
// It returns "" when the data is not a parseable ClientHello or has no SNI.
func parseClientHelloSNI(data []byte) string {
	if !looksLikeTLS(data) {
		return ""
	}
	recLen := int(binary.BigEndian.Uint16(data[3:5]))
	if 5+recLen > len(data) {
		// work with what we have; bounds checks below protect parsing
	}
	p := data[5:]
	if len(p) < 4 || p[0] != 0x01 {
		return ""
	}
	hsLen := int(p[1])<<16 | int(p[2])<<8 | int(p[3])
	p = p[4:]
	if hsLen < len(p) {
		p = p[:hsLen]
	}
	// version(2) + random(32)
	if len(p) < 34 {
		return ""
	}
	p = p[34:]
	// session id
	if len(p) < 1 {
		return ""
	}
	sidLen := int(p[0])
	p = p[1:]
	if len(p) < sidLen {
		return ""
	}
	p = p[sidLen:]
	// cipher suites
	if len(p) < 2 {
		return ""
	}
	csLen := int(binary.BigEndian.Uint16(p[:2]))
	p = p[2:]
	if len(p) < csLen {
		return ""
	}
	p = p[csLen:]
	// compression methods
	if len(p) < 1 {
		return ""
	}
	cmLen := int(p[0])
	p = p[1:]
	if len(p) < cmLen {
		return ""
	}
	p = p[cmLen:]
	// extensions
	if len(p) < 2 {
		return ""
	}
	extLen := int(binary.BigEndian.Uint16(p[:2]))
	p = p[2:]
	if len(p) > extLen {
		p = p[:extLen]
	}
	for len(p) >= 4 {
		typ := binary.BigEndian.Uint16(p[:2])
		l := int(binary.BigEndian.Uint16(p[2:4]))
		p = p[4:]
		if l > len(p) {
			return ""
		}
		ext := p[:l]
		p = p[l:]
		if typ != 0x0000 {
			continue
		}
		// server_name extension: list length(2) then entries
		if len(ext) < 2 {
			return ""
		}
		listLen := int(binary.BigEndian.Uint16(ext[:2]))
		ext = ext[2:]
		if listLen > len(ext) {
			listLen = len(ext)
		}
		ext = ext[:listLen]
		for len(ext) >= 3 {
			nameType := ext[0]
			nameLen := int(binary.BigEndian.Uint16(ext[1:3]))
			ext = ext[3:]
			if nameLen > len(ext) {
				return ""
			}
			name := ext[:nameLen]
			ext = ext[nameLen:]
			if nameType == 0 {
				return strings.TrimSpace(string(name))
			}
		}
	}
	return ""
}

// validateServerHello reads the server's first TLS record(s) and verifies a
// valid ServerHello handshake message (not an alert, EOF or garbage).
// Every byte read is appended to pre so the winning connection can replay it
// to the client without loss.
func validateServerHello(conn net.Conn, pre *bytes.Buffer, timeout time.Duration) (ok bool, hard bool, reason string) {
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	defer func() { _ = conn.SetReadDeadline(time.Time{}) }()
	hdr := make([]byte, 5)
	if _, err := io.ReadFull(conn, hdr); err != nil {
		if ne, isTimeout := err.(net.Error); isTimeout && ne.Timeout() {
			return false, false, "tls handshake timeout"
		}
		return false, true, "tls eof: " + err.Error()
	}
	pre.Write(hdr)
	recType := hdr[0]
	recLen := int(binary.BigEndian.Uint16(hdr[3:5]))
	if recLen < 0 || recLen > 18432 {
		return false, true, "invalid tls record length"
	}
	body := make([]byte, recLen)
	if recLen > 0 {
		if _, err := io.ReadFull(conn, body); err != nil {
			if ne, isTimeout := err.(net.Error); isTimeout && ne.Timeout() {
				return false, false, "tls handshake timeout"
			}
			return false, true, "tls record truncated: " + err.Error()
		}
		pre.Write(body)
	}
	if recType == 0x15 {
		return false, true, "tls alert"
	}
	if recType != 0x16 {
		return false, true, fmt.Sprintf("unexpected tls record type 0x%02x", recType)
	}
	if len(body) < 4 {
		return false, true, "short tls handshake"
	}
	if body[0] != 0x02 {
		return false, true, fmt.Sprintf("unexpected handshake type 0x%02x", body[0])
	}
	return true, false, "tls serverhello"
}

func isTimeoutErr(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// prefixedConn replays already-read bytes before reading from the underlying conn.
type prefixedConn struct {
	net.Conn
	prefix []byte
}

func newPrefixedConn(c net.Conn, prefix []byte) net.Conn {
	if len(prefix) == 0 {
		return c
	}
	cp := append([]byte(nil), prefix...)
	return &prefixedConn{Conn: c, prefix: cp}
}

func (p *prefixedConn) Read(b []byte) (int, error) {
	if len(p.prefix) > 0 {
		n := copy(b, p.prefix)
		p.prefix = p.prefix[n:]
		return n, nil
	}
	return p.Conn.Read(b)
}

// CloseWrite propagates half-close to the underlying TCP connection.
func (p *prefixedConn) CloseWrite() error {
	if cw, ok := p.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}
