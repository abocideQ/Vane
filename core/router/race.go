package router

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"
)

// Learning cache TTL tiers.
const (
	TTLDirect       = 24 * time.Hour
	TTLProxyBlocked = 7 * 24 * time.Hour
	TTLProxyTimeout = 30 * time.Minute
)

// RaceOptions configures one staggered race.
type RaceOptions struct {
	First             *FirstPacket
	Direct            func(ctx context.Context) (net.Conn, error)
	Proxy             func(ctx context.Context) (net.Conn, error)
	Stagger           time.Duration
	ValidationTimeout time.Duration
}

// RaceOutcome is the result of the staggered racing state machine.
type RaceOutcome struct {
	Winner   string // "direct" | "proxy"
	Decision string // "DIRECT" | "PROXY"
	Conn     net.Conn
	Reason   string
	CacheTTL time.Duration
	HardFail bool
	Elapsed  time.Duration
	SNI      string
	IsTLS    bool
	Err      error
}

type attemptResult struct {
	ok     bool
	hard   bool
	conn   net.Conn
	prefix []byte
	reason string
	err    error
	at     time.Time
}

func (r attemptResult) finish() attemptResult {
	r.at = time.Now()
	return r
}

func runAttempt(ctx context.Context, isProxy bool, fp *FirstPacket, dial func(context.Context) (net.Conn, error), validationTimeout time.Duration) attemptResult {
	conn, err := dial(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return attemptResult{err: ctx.Err()}.finish()
		}
		hard := !isProxy && isHardDialError(err)
		return attemptResult{hard: hard, reason: err.Error(), err: err}.finish()
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	data, ferr := fp.Wait(ctx)
	if ctx.Err() != nil {
		_ = conn.Close()
		return attemptResult{err: ctx.Err()}.finish()
	}
	if ferr != nil && len(data) == 0 {
		_ = conn.Close()
		return attemptResult{hard: true, reason: "client closed: " + ferr.Error(), err: ferr}.finish()
	}
	isTLS := looksLikeTLS(data)
	if len(data) > 0 {
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if _, err := conn.Write(data); err != nil {
			_ = conn.Close()
			hard := !isProxy
			return attemptResult{hard: hard, reason: "first packet write failed: " + err.Error(), err: err}.finish()
		}
		_ = conn.SetWriteDeadline(time.Time{})
	}
	if len(data) == 0 || !isTLS {
		// Non-TLS (or server-speaks-first): valid TCP connection is enough.
		return attemptResult{ok: true, conn: conn, reason: "tcp-connected"}.finish()
	}
	var pre bytes.Buffer
	ok, hard, reason := validateServerHello(conn, &pre, validationTimeout)
	if !ok {
		_ = conn.Close()
		return attemptResult{hard: hard, reason: reason, err: errors.New(reason)}.finish()
	}
	return attemptResult{ok: true, conn: conn, prefix: pre.Bytes(), reason: reason}.finish()
}

func isHardDialError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return false
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return false
	}
	s := strings.ToLower(err.Error())
	for _, k := range []string{"refused", "reset", "forcibly closed", "no route", "unreachable", "network is down", "connection aborted", "broken pipe"} {
		if strings.Contains(s, k) {
			return true
		}
	}
	return false
}

// Race runs the staggered racing state machine:
//
//	t=0    direct attempt (TCP + ClientHello replay + ServerHello validation)
//	early  direct hard failure (RST/refused/TLS alert/EOF) -> start proxy at once
//	t=T    stagger timer (150~600ms) -> start proxy concurrently
//	first valid handshake wins; loser connection is closed immediately.
func Race(ctx context.Context, opt RaceOptions) RaceOutcome {
	start := time.Now()
	if opt.Stagger <= 0 {
		opt.Stagger = 300 * time.Millisecond
	}
	if opt.ValidationTimeout <= 0 {
		opt.ValidationTimeout = 4 * time.Second
	}
	raceCtx, cancelAll := context.WithCancel(ctx)
	defer cancelAll()
	directCtx, cancelDirect := context.WithCancel(raceCtx)
	defer cancelDirect()
	proxyCtx, cancelProxy := context.WithCancel(raceCtx)
	defer cancelProxy()

	directCh := make(chan attemptResult, 1)
	proxyCh := make(chan attemptResult, 1)
	go func() {
		directCh <- runAttempt(directCtx, false, opt.First, opt.Direct, opt.ValidationTimeout)
	}()
	proxyStarted := false
	startProxy := func() {
		if proxyStarted {
			return
		}
		proxyStarted = true
		go func() {
			proxyCh <- runAttempt(proxyCtx, true, opt.First, opt.Proxy, opt.ValidationTimeout)
		}()
	}
	timer := time.NewTimer(opt.Stagger)
	defer timer.Stop()

	var directDone, proxyDone bool
	var dRes, pRes attemptResult

	// The first packet may still be in flight when Race starts; read it lazily
	// once an attempt has completed (successful attempts waited on First.ready).
	firstMeta := func() (isTLS bool, sni string) {
		data := opt.First.snapshot()
		if looksLikeTLS(data) {
			return true, parseClientHelloSNI(data)
		}
		return false, ""
	}

	finish := func(winner string, res attemptResult, directHard bool) RaceOutcome {
		conn := res.conn
		if conn != nil && len(res.prefix) > 0 {
			conn = newPrefixedConn(conn, res.prefix)
		}
		isTLS, sni := firstMeta()
		out := RaceOutcome{
			Conn:    conn,
			SNI:     sni,
			IsTLS:   isTLS,
			Elapsed: time.Since(start),
		}
		if winner == "direct" {
			out.Winner = "direct"
			out.Decision = "DIRECT"
			out.Reason = "direct-ok"
			if !isTLS {
				out.Reason = "direct-tcp-ok"
			}
			out.CacheTTL = TTLDirect
		} else {
			out.Winner = "proxy"
			out.Decision = "PROXY"
			if directHard {
				out.Reason = "direct-blocked"
				out.CacheTTL = TTLProxyBlocked
				out.HardFail = true
			} else if directDone && !dRes.ok {
				out.Reason = "direct-failed"
				out.CacheTTL = TTLProxyTimeout
			} else {
				out.Reason = "stagger-timeout"
				out.CacheTTL = TTLProxyTimeout
			}
		}
		return out
	}

	fail := func() RaceOutcome {
		msg := "both direct and proxy attempts failed"
		var derr, perr error
		if directDone {
			derr = dRes.err
		}
		if proxyDone {
			perr = pRes.err
		}
		if derr != nil || perr != nil {
			msg = fmt.Sprintf("direct: %v; proxy: %v", derr, perr)
		}
		isTLS, sni := firstMeta()
		return RaceOutcome{
			SNI:     sni,
			IsTLS:   isTLS,
			Elapsed: time.Since(start),
			Err:     errors.New(msg),
		}
	}

	// closeAttemptConn closes a completed attempt's connection. Loser cleanup
	// is explicit: once runAttempt returns, its context.AfterFunc hook has been
	// unregistered, so cancelling the loser context alone would NOT close an
	// already-returned (buffered) connection.
	closeAttemptConn := func(r attemptResult) {
		if r.conn != nil {
			_ = r.conn.Close()
		}
	}
	// drainLoser cancels a still-running attempt and reaps its eventual result,
	// closing any connection it returned so no socket/FD can leak.
	drainLoser := func(ch chan attemptResult, cancel context.CancelFunc) {
		cancel()
		go func() {
			select {
			case r := <-ch:
				closeAttemptConn(r)
			case <-time.After(5 * time.Second):
			}
		}()
	}

	for {
		// --- decision phase ---
		if directDone && proxyDone {
			if dRes.ok && pRes.ok {
				if !pRes.at.Before(dRes.at) {
					cancelProxy()
					closeAttemptConn(pRes)
					return finish("direct", dRes, false)
				}
				cancelDirect()
				closeAttemptConn(dRes)
				return finish("proxy", pRes, dRes.hard)
			}
			if dRes.ok {
				cancelProxy()
				closeAttemptConn(pRes)
				return finish("direct", dRes, false)
			}
			if pRes.ok {
				cancelDirect()
				closeAttemptConn(dRes)
				return finish("proxy", pRes, dRes.hard)
			}
			closeAttemptConn(dRes)
			closeAttemptConn(pRes)
			return fail()
		}
		if directDone && dRes.ok {
			// Direct already completed with a valid handshake before the proxy
			// completed (or before it was even started): direct wins.
			if proxyStarted {
				drainLoser(proxyCh, cancelProxy)
			} else {
				cancelProxy()
			}
			return finish("direct", dRes, false)
		}
		if proxyStarted && proxyDone && pRes.ok && !directDone {
			// Proxy completed while direct is still pending: proxy wins.
			drainLoser(directCh, cancelDirect)
			return finish("proxy", pRes, false)
		}
		if directDone && !dRes.ok && !proxyStarted {
			// Direct failed early (RST / refused / TLS alert / EOF / timeout):
			// do not wait for the stagger timer, fire proxy immediately.
			startProxy()
		}
		if directDone && !dRes.ok && proxyDone && !pRes.ok {
			closeAttemptConn(dRes)
			closeAttemptConn(pRes)
			return fail()
		}
		// Proxy failed but direct is still running: keep waiting for direct.
		// Direct failed and proxy pending: keep waiting for proxy.

		select {
		case d := <-directCh:
			if directDone {
				continue
			}
			directDone, dRes = true, d
			select {
			case p := <-proxyCh:
				if !proxyDone {
					proxyDone, pRes = true, p
				}
			default:
			}
		case p := <-proxyCh:
			if proxyDone {
				continue
			}
			proxyDone, pRes = true, p
			select {
			case d := <-directCh:
				if !directDone {
					directDone, dRes = true, d
				}
			default:
			}
		case <-timer.C:
			if !proxyStarted && !(directDone && dRes.ok) {
				startProxy()
			}
		case <-raceCtx.Done():
			// Reap any buffered or already-returned connections before leaving.
			for _, ch := range []chan attemptResult{directCh, proxyCh} {
				select {
				case r := <-ch:
					closeAttemptConn(r)
				default:
				}
			}
			if directDone {
				closeAttemptConn(dRes)
			}
			if proxyDone {
				closeAttemptConn(pRes)
			}
			isTLS, sni := firstMeta()
			return RaceOutcome{SNI: sni, IsTLS: isTLS, Elapsed: time.Since(start), Err: raceCtx.Err()}
		}
	}
}

func (fp *FirstPacket) snapshot() []byte {
	select {
	case <-fp.ready:
		return fp.data
	default:
		return nil
	}
}
