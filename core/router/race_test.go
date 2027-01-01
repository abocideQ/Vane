package router

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

type trackedConn struct {
	net.Conn
	closed atomic.Bool
}

func (c *trackedConn) Close() error {
	c.closed.Store(true)
	return c.Conn.Close()
}

// TestRaceClosesLoserWhenBothAttemptsComplete exercises the case where both
// direct and proxy attempts finish around the same time: whichever loses must
// have its socket closed explicitly (it may already be buffered in the result
// channel with no context.AfterFunc hook left to close it).
func TestRaceClosesLoserWhenBothAttemptsComplete(t *testing.T) {
	for i := 0; i < 4; i++ {
		hello := buildTLSClientHello("loser-leak.example.com")
		_, fp, cleanup := newRaceClient(t, hello)
		sh := buildTLSServerHello()
		var directConn, proxyConn *trackedConn
		var mu atomic.Value // unused placeholder to keep closures simple
		_ = mu
		out := Race(context.Background(), RaceOptions{
			First: fp, Stagger: 30 * time.Millisecond, ValidationTimeout: 2 * time.Second,
			Direct: func(ctx context.Context) (net.Conn, error) {
				// Small per-iteration variation so both orderings occur.
				directConn = &trackedConn{Conn: fakeUpstream("serverhello", time.Duration(35+i*3)*time.Millisecond, sh)}
				return directConn, nil
			},
			Proxy: func(ctx context.Context) (net.Conn, error) {
				proxyConn = &trackedConn{Conn: fakeUpstream("serverhello", time.Duration(35+(3-i)*3)*time.Millisecond, sh)}
				return proxyConn, nil
			},
		})
		if out.Err != nil {
			cleanup()
			t.Fatalf("iteration %d: %v", i, out.Err)
		}
		if directConn == nil || proxyConn == nil {
			cleanup()
			t.Fatalf("iteration %d: both attempts should have started (direct=%v proxy=%v)", i, directConn != nil, proxyConn != nil)
		}
		// Allow the drain goroutine (if any) to observe and close the loser.
		time.Sleep(120 * time.Millisecond)
		if out.Winner == "direct" {
			if !proxyConn.closed.Load() {
				t.Errorf("iteration %d: losing proxy connection was not closed", i)
			}
			if directConn.closed.Load() {
				t.Errorf("iteration %d: winning direct connection was closed prematurely", i)
			}
		} else {
			if !directConn.closed.Load() {
				t.Errorf("iteration %d: losing direct connection was not closed", i)
			}
			if proxyConn.closed.Load() {
				t.Errorf("iteration %d: winning proxy connection was closed prematurely", i)
			}
		}
		_ = out.Conn.Close()
		cleanup()
	}
}

func fakeUpstream(behavior string, delay time.Duration, serverHello []byte) net.Conn {
	a, b := net.Pipe()
	alert := buildTLSAlert()
	go func() {
		defer b.Close()
		buf := make([]byte, 4096)
		_ = b.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, err := b.Read(buf)
		if err != nil {
			return
		}
		if behavior == "nontls" {
			_ = b.SetReadDeadline(time.Time{})
			_, _ = io.Copy(io.Discard, b)
			return
		}
		if delay > 0 {
			time.Sleep(delay)
		}
		switch behavior {
		case "serverhello":
			_, _ = b.Write(append(append([]byte{}, serverHello...), []byte("EXTRA")...))
		case "alert":
			_, _ = b.Write(alert)
		case "close":
			return
		case "hang":
			_ = b.SetReadDeadline(time.Time{})
			_, _ = io.Copy(io.Discard, b)
		}
	}()
	return a
}

func newRaceClient(t *testing.T, hello []byte) (net.Conn, *FirstPacket, func()) {
	t.Helper()
	client, routerSide := net.Pipe()
	fp := StartFirstPacket(routerSide, 120*time.Millisecond)
	go func() {
		_, _ = client.Write(hello)
	}()
	cleanup := func() {
		_ = client.Close()
		_ = routerSide.Close()
	}
	return client, fp, cleanup
}

func readAllExact(t *testing.T, conn net.Conn, want []byte) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, len(want))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("reading winner upstream: %v", err)
	}
	if !bytes.Equal(buf, want) {
		t.Errorf("replayed bytes mismatch: got %d bytes, want %d", len(buf), len(want))
	}
}

func TestRaceDirectWinsFast(t *testing.T) {
	hello := buildTLSClientHello("direct.example.com")
	_, fp, cleanup := newRaceClient(t, hello)
	defer cleanup()
	sh := buildTLSServerHello()
	var proxyCalls int32
	start := time.Now()
	out := Race(context.Background(), RaceOptions{
		First: fp, Stagger: 300 * time.Millisecond, ValidationTimeout: time.Second,
		Direct: func(ctx context.Context) (net.Conn, error) {
			return fakeUpstream("serverhello", 10*time.Millisecond, sh), nil
		},
		Proxy: func(ctx context.Context) (net.Conn, error) {
			atomic.AddInt32(&proxyCalls, 1)
			return nil, errors.New("proxy must not be started")
		},
	})
	if out.Err != nil {
		t.Fatalf("Race error: %v", out.Err)
	}
	if out.Winner != "direct" || out.Decision != "DIRECT" {
		t.Errorf("winner=%s decision=%s, want direct/DIRECT", out.Winner, out.Decision)
	}
	if out.CacheTTL != TTLDirect {
		t.Errorf("direct TTL=%v want 24h", out.CacheTTL)
	}
	if out.SNI != "direct.example.com" {
		t.Errorf("SNI=%q", out.SNI)
	}
	if atomic.LoadInt32(&proxyCalls) != 0 {
		t.Errorf("proxy dial should not be called when direct wins before stagger")
	}
	if d := time.Since(start); d > 250*time.Millisecond {
		t.Errorf("direct win took too long: %v", d)
	}
	readAllExact(t, out.Conn, append(append([]byte{}, sh...), []byte("EXTRA")...))
	_ = out.Conn.Close()
}

func TestRaceProxyWinsAfterStaggerTimeout(t *testing.T) {
	hello := buildTLSClientHello("blackhole.example.com")
	_, fp, cleanup := newRaceClient(t, hello)
	defer cleanup()
	sh := buildTLSServerHello()
	out := Race(context.Background(), RaceOptions{
		First: fp, Stagger: 150 * time.Millisecond, ValidationTimeout: 3 * time.Second,
		Direct: func(ctx context.Context) (net.Conn, error) {
			return fakeUpstream("hang", 0, sh), nil
		},
		Proxy: func(ctx context.Context) (net.Conn, error) {
			return fakeUpstream("serverhello", 0, sh), nil
		},
	})
	if out.Err != nil {
		t.Fatalf("Race error: %v", out.Err)
	}
	if out.Winner != "proxy" || out.Decision != "PROXY" {
		t.Errorf("winner=%s decision=%s, want proxy/PROXY", out.Winner, out.Decision)
	}
	if out.CacheTTL != TTLProxyTimeout {
		t.Errorf("timeout fallback TTL=%v want 30m", out.CacheTTL)
	}
	if out.HardFail {
		t.Errorf("timeout fallback should not be marked HardFail")
	}
	if out.Elapsed < 140*time.Millisecond {
		t.Errorf("proxy should not win before stagger: elapsed=%v", out.Elapsed)
	}
	if out.Elapsed > 700*time.Millisecond {
		t.Errorf("stagger race too slow: %v", out.Elapsed)
	}
	readAllExact(t, out.Conn, append(append([]byte{}, sh...), []byte("EXTRA")...))
	_ = out.Conn.Close()
}

func TestRaceRefusedStartsProxyImmediately(t *testing.T) {
	hello := buildTLSClientHello("refused.example.com")
	_, fp, cleanup := newRaceClient(t, hello)
	defer cleanup()
	sh := buildTLSServerHello()
	var proxyCalls int32
	out := Race(context.Background(), RaceOptions{
		First: fp, Stagger: 300 * time.Millisecond, ValidationTimeout: time.Second,
		Direct: func(ctx context.Context) (net.Conn, error) {
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
		},
		Proxy: func(ctx context.Context) (net.Conn, error) {
			atomic.AddInt32(&proxyCalls, 1)
			return fakeUpstream("serverhello", 0, sh), nil
		},
	})
	if out.Err != nil {
		t.Fatalf("Race error: %v", out.Err)
	}
	if out.Winner != "proxy" || out.CacheTTL != TTLProxyBlocked || !out.HardFail {
		t.Errorf("expected blocked proxy fallback (7d): winner=%s ttl=%v hard=%v", out.Winner, out.CacheTTL, out.HardFail)
	}
	if out.Elapsed >= 300*time.Millisecond {
		t.Errorf("proxy should start immediately on refused, elapsed=%v (stagger=300ms)", out.Elapsed)
	}
	if atomic.LoadInt32(&proxyCalls) != 1 {
		t.Errorf("proxy calls=%d", proxyCalls)
	}
	readAllExact(t, out.Conn, append(append([]byte{}, sh...), []byte("EXTRA")...))
	_ = out.Conn.Close()
}

func TestRaceTLSAlertStartsProxyImmediately(t *testing.T) {
	hello := buildTLSClientHello("sni-rst.example.com")
	_, fp, cleanup := newRaceClient(t, hello)
	defer cleanup()
	sh := buildTLSServerHello()
	out := Race(context.Background(), RaceOptions{
		First: fp, Stagger: 300 * time.Millisecond, ValidationTimeout: time.Second,
		Direct: func(ctx context.Context) (net.Conn, error) {
			return fakeUpstream("alert", 0, sh), nil
		},
		Proxy: func(ctx context.Context) (net.Conn, error) {
			return fakeUpstream("serverhello", 0, sh), nil
		},
	})
	if out.Err != nil {
		t.Fatalf("Race error: %v", out.Err)
	}
	if out.Winner != "proxy" || out.CacheTTL != TTLProxyBlocked || !out.HardFail {
		t.Errorf("TLS alert should trigger blocked proxy fallback (7d): winner=%s ttl=%v hard=%v", out.Winner, out.CacheTTL, out.HardFail)
	}
	if out.Elapsed >= 280*time.Millisecond {
		t.Errorf("TLS alert should switch before stagger timer, elapsed=%v", out.Elapsed)
	}
	readAllExact(t, out.Conn, append(append([]byte{}, sh...), []byte("EXTRA")...))
	_ = out.Conn.Close()
}

func TestRaceDirectWinsConcurrentRace(t *testing.T) {
	hello := buildTLSClientHello("race-direct.example.com")
	_, fp, cleanup := newRaceClient(t, hello)
	defer cleanup()
	sh := buildTLSServerHello()
	var proxyCalls int32
	out := Race(context.Background(), RaceOptions{
		First: fp, Stagger: 40 * time.Millisecond, ValidationTimeout: 2 * time.Second,
		Direct: func(ctx context.Context) (net.Conn, error) {
			return fakeUpstream("serverhello", 130*time.Millisecond, sh), nil
		},
		Proxy: func(ctx context.Context) (net.Conn, error) {
			atomic.AddInt32(&proxyCalls, 1)
			return fakeUpstream("serverhello", 400*time.Millisecond, sh), nil
		},
	})
	if out.Err != nil {
		t.Fatalf("Race error: %v", out.Err)
	}
	if atomic.LoadInt32(&proxyCalls) != 1 {
		t.Errorf("proxy should have been started by stagger timer")
	}
	if out.Winner != "direct" || out.CacheTTL != TTLDirect {
		t.Errorf("faster direct should win with 24h TTL: winner=%s ttl=%v", out.Winner, out.CacheTTL)
	}
	if out.Elapsed > 320*time.Millisecond {
		t.Errorf("direct winner should not wait for slower proxy: %v", out.Elapsed)
	}
	readAllExact(t, out.Conn, append(append([]byte{}, sh...), []byte("EXTRA")...))
	_ = out.Conn.Close()
}

func TestRaceProxyWinsConcurrentRace(t *testing.T) {
	hello := buildTLSClientHello("race-proxy.example.com")
	_, fp, cleanup := newRaceClient(t, hello)
	defer cleanup()
	sh := buildTLSServerHello()
	out := Race(context.Background(), RaceOptions{
		First: fp, Stagger: 40 * time.Millisecond, ValidationTimeout: 2 * time.Second,
		Direct: func(ctx context.Context) (net.Conn, error) {
			return fakeUpstream("serverhello", 500*time.Millisecond, sh), nil
		},
		Proxy: func(ctx context.Context) (net.Conn, error) {
			return fakeUpstream("serverhello", 20*time.Millisecond, sh), nil
		},
	})
	if out.Err != nil {
		t.Fatalf("Race error: %v", out.Err)
	}
	if out.Winner != "proxy" || out.CacheTTL != TTLProxyTimeout {
		t.Errorf("faster proxy should win with 30m timeout TTL: winner=%s ttl=%v", out.Winner, out.CacheTTL)
	}
	if out.Elapsed > 350*time.Millisecond {
		t.Errorf("proxy win took too long: %v", out.Elapsed)
	}
	readAllExact(t, out.Conn, append(append([]byte{}, sh...), []byte("EXTRA")...))
	_ = out.Conn.Close()
}

func TestRaceBothFail(t *testing.T) {
	hello := buildTLSClientHello("fail.example.com")
	_, fp, cleanup := newRaceClient(t, hello)
	defer cleanup()
	out := Race(context.Background(), RaceOptions{
		First: fp, Stagger: 60 * time.Millisecond, ValidationTimeout: 500 * time.Millisecond,
		Direct: func(ctx context.Context) (net.Conn, error) {
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
		},
		Proxy: func(ctx context.Context) (net.Conn, error) {
			return nil, errors.New("relay down")
		},
	})
	if out.Err == nil {
		t.Errorf("expected error when both attempts fail")
	}
	if out.Conn != nil {
		t.Errorf("expected nil conn")
	}
}

func TestRaceNonTLS(t *testing.T) {
	hello := []byte("GET / HTTP/1.1\r\nHost: plain.example.com\r\n\r\n")
	_, fp, cleanup := newRaceClient(t, hello)
	defer cleanup()
	var proxyCalls int32
	out := Race(context.Background(), RaceOptions{
		First: fp, Stagger: 200 * time.Millisecond, ValidationTimeout: time.Second,
		Direct: func(ctx context.Context) (net.Conn, error) {
			return fakeUpstream("nontls", 0, nil), nil
		},
		Proxy: func(ctx context.Context) (net.Conn, error) {
			atomic.AddInt32(&proxyCalls, 1)
			return nil, errors.New("no proxy")
		},
	})
	if out.Err != nil {
		t.Fatalf("Race error: %v", out.Err)
	}
	if out.Winner != "direct" || out.CacheTTL != TTLDirect || out.IsTLS {
		t.Errorf("non-TLS direct: winner=%s ttl=%v isTLS=%v", out.Winner, out.CacheTTL, out.IsTLS)
	}
	if out.Reason != "direct-tcp-ok" {
		t.Errorf("reason=%q", out.Reason)
	}
	if atomic.LoadInt32(&proxyCalls) != 0 {
		t.Errorf("proxy should not start for fast non-TLS direct")
	}
	_ = out.Conn.Close()
}

func TestRaceDirectProxyClosedLoser(t *testing.T) {
	hello := buildTLSClientHello("loser.example.com")
	_, fp, cleanup := newRaceClient(t, hello)
	defer cleanup()
	sh := buildTLSServerHello()
	// Proxy wins; direct's upstream server should observe closure without the
	// test ever closing it.
	directClosed := make(chan struct{})
	out := Race(context.Background(), RaceOptions{
		First: fp, Stagger: 30 * time.Millisecond, ValidationTimeout: 2 * time.Second,
		Direct: func(ctx context.Context) (net.Conn, error) {
			a, b := net.Pipe()
			go func() {
				defer b.Close()
				buf := make([]byte, 4096)
				_, _ = b.Read(buf)
				_ = b.SetReadDeadline(time.Now().Add(2 * time.Second))
				// block reading until the router closes the losing conn
				_, err := b.Read(buf)
				if err != nil {
					close(directClosed)
				}
			}()
			return a, nil
		},
		Proxy: func(ctx context.Context) (net.Conn, error) {
			return fakeUpstream("serverhello", 0, sh), nil
		},
	})
	if out.Err != nil || out.Winner != "proxy" {
		t.Fatalf("expected proxy win: %+v", out)
	}
	select {
	case <-directClosed:
	case <-time.After(time.Second):
		t.Errorf("losing direct connection was not closed")
	}
	_ = out.Conn.Close()
}
