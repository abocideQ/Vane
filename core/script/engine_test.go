package script

import (
	"net"
	"strings"
	"testing"
	"time"
)

func TestScriptNormalDecisions(t *testing.T) {
	src := `
function onRoute(ctx) {
  if (ctx.host.endsWith("amazon.com")) return "PROXY";
  if (utils.matchDomain(ctx.host, "+.google.com")) return "PROXY:us";
  if (ctx.host === "localhost") return "DIRECT";
  if (ctx.host === "ads.example.com") return "REJECT";
  if (utils.isPrivateIP(ctx.ip)) return "DIRECT";
  return "AUTO";
}`
	e := NewEngine(src)
	cases := []struct {
		ctx  RouteContext
		want string
	}{
		{RouteContext{Host: "www.amazon.com", Port: 443, Protocol: "tcp"}, "PROXY"},
		{RouteContext{Host: "mail.google.com", Port: 443}, "PROXY:US"},
		{RouteContext{Host: "localhost", Port: 80}, "DIRECT"},
		{RouteContext{Host: "ads.example.com", Port: 443}, "REJECT"},
		{RouteContext{Host: "printer.local", IP: "192.168.1.10"}, "DIRECT"},
		{RouteContext{Host: "unknown.example.org"}, "AUTO"},
	}
	for _, tc := range cases {
		res := e.Eval(tc.ctx)
		if res.Decision != tc.want {
			t.Errorf("host %s: got %q want %q (result %+v)", tc.ctx.Host, res.Decision, tc.want, res)
		}
		if res.Degraded {
			t.Errorf("host %s unexpectedly degraded: %+v", tc.ctx.Host, res)
		}
	}
}

func TestScriptInfiniteLoopHardTimeout(t *testing.T) {
	e := NewEngine(`function onRoute(ctx) { while(true){} }`)
	var res Result
	start := time.Now()
	res = e.Eval(RouteContext{Host: "loop.example.com", Port: 443, Protocol: "tcp"})
	elapsed := time.Since(start)
	if res.Decision != "AUTO" {
		t.Errorf("dead loop must degrade to AUTO, got %q", res.Decision)
	}
	if !res.TimedOut {
		t.Errorf("expected TimedOut=true: %+v", res)
	}
	if !strings.Contains(res.Error, "timeout") {
		t.Errorf("expected timeout error, got %q", res.Error)
	}
	// hard budget 50ms; allow CI scheduling slack but stay far below 1s
	if elapsed > 400*time.Millisecond {
		t.Errorf("timeout took too long: %v", elapsed)
	}
	if res.ElapsedMs > 400 {
		t.Errorf("reported elapsed too large: %v", res.ElapsedMs)
	}
	// The engine must remain usable after a timeout.
	res2 := e.Eval(RouteContext{Host: "again.example.com"})
	if res2.Decision != "AUTO" || !res2.TimedOut {
		t.Errorf("second call should also time out cleanly: %+v", res2)
	}
}

func TestScriptRepeatedInfiniteLoopsDoNotLeakOrBlock(t *testing.T) {
	e := NewEngine(`function onRoute(ctx) { while(true){} }`)
	for i := 0; i < 10; i++ {
		start := time.Now()
		res := e.Eval(RouteContext{Host: "loop.test"})
		if !res.TimedOut || res.Decision != "AUTO" {
			t.Fatalf("iteration %d: %+v", i, res)
		}
		if d := time.Since(start); d > 500*time.Millisecond {
			t.Fatalf("iteration %d blocked for %v", i, d)
		}
	}
}

func TestScriptSyntaxErrorDegrades(t *testing.T) {
	e := NewEngine(`function onRoute(ctx) { this is not valid js `)
	if e.CompileError() == nil {
		t.Fatalf("expected compile error")
	}
	res := e.Eval(RouteContext{Host: "x.example.com"})
	if res.Decision != "AUTO" || !res.Degraded {
		t.Errorf("syntax error should degrade to AUTO: %+v", res)
	}
}

func TestScriptInvalidReturnDegrades(t *testing.T) {
	cases := []string{
		`function onRoute(ctx) { return "DIRECTX"; }`,
		`function onRoute(ctx) { return 42; }`,
		`function onRoute(ctx) { return; }`,
		`function onRoute(ctx) { return "PROXY:"; }`,
		`function onRoute(ctx) { return "PROXY:${bad group}"; }`,
		`function onRoute(ctx) { throw new Error("boom"); }`,
		`var notAFunction = 1;`,
	}
	for _, src := range cases {
		e := NewEngine(src)
		res := e.Eval(RouteContext{Host: "h.example.com"})
		if res.Decision != "AUTO" || !res.Degraded {
			t.Errorf("src %q: expected degraded AUTO, got %+v", src, res)
		}
	}
}

func TestScriptSandboxRejectsDangerousAccess(t *testing.T) {
	// goja provides no require/process/fs/exec; attempts must throw and degrade.
	dangerous := []string{
		`function onRoute(ctx) { return require("fs").readFileSync("/etc/passwd") ? "DIRECT" : "DIRECT"; }`,
		`function onRoute(ctx) { return process.env.HOME ? "DIRECT" : "DIRECT"; }`,
		`function onRoute(ctx) { return this.constructor.constructor("return process")().exit(1); }`,
		`function onRoute(ctx) { return new ActiveXObject("WScript.Shell").Run("calc"); }`,
	}
	for _, src := range dangerous {
		e := NewEngine(src)
		res := e.Eval(RouteContext{Host: "x"})
		if res.Decision != "AUTO" || !res.Degraded || res.Error == "" {
			t.Errorf("dangerous access was not rejected: src=%s res=%+v", src, res)
		}
	}
	// Pure JS must not see Node/deno host globals.
	e := NewEngine(`function onRoute(ctx) {
		if (typeof require !== "undefined") return "DIRECT";
		if (typeof process !== "undefined") return "DIRECT";
		if (typeof Deno !== "undefined") return "DIRECT";
		if (typeof window !== "undefined") return "DIRECT";
		return "AUTO";
	}`)
	res := e.Eval(RouteContext{Host: "x"})
	if res.Decision != "AUTO" || res.Degraded {
		t.Errorf("host globals leaked into sandbox: %+v", res)
	}
}

func TestScriptReadOnlyContextAndUtils(t *testing.T) {
	e := NewEngine(`function onRoute(ctx) {
		ctx.host = "evil.com"; ctx.port = 1;
		var ok = ctx.host === "original.example.com" && ctx.port === 8443 && ctx.protocol === "tcp" && ctx.geoip === "US";
		if (!ok) return "REJECT";
		utils.matchDomain = function() { return true; };
		var stillWorks = utils.matchDomain("a.other.org", "other.com") === false;
		if (!stillWorks) return "PROXY";
		if (utils.isPrivateIP("100.64.1.2") !== true) return "PROXY:US";
		if (utils.isPrivateIP("8.8.8.8") !== false) return "PROXY:US";
		return "DIRECT";
	}`)
	res := e.Eval(RouteContext{Host: "original.example.com", Port: 8443, Protocol: "tcp", GeoIP: "US"})
	if res.Decision != "DIRECT" || res.Degraded {
		t.Errorf("ctx/utils should be read-only: %+v", res)
	}
}

func TestMatchDomainAndPrivateIP(t *testing.T) {
	if !MatchDomain("a.b.example.com", "example.com") || !MatchDomain("example.com", "+.example.com") || !MatchDomain("x.y", "*.y") {
		t.Errorf("matchDomain false negatives")
	}
	if MatchDomain("notexample.com", "example.com") || MatchDomain("", "x") || MatchDomain("x", "") {
		t.Errorf("matchDomain false positives")
	}
	for _, ip := range []string{"127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "100.64.0.1", "169.254.1.1", "0.0.0.0", "224.0.0.1", "240.0.0.1", "255.255.255.255", "198.18.0.1", "::1", "fc00::1", "fe80::1"} {
		if !IsPrivateIP(parseIP(t, ip)) {
			t.Errorf("%s should be private/reserved", ip)
		}
	}
	for _, ip := range []string{"8.8.8.8", "1.1.1.1", "223.5.5.5", "2606:4700:4700::1111"} {
		if IsPrivateIP(parseIP(t, ip)) {
			t.Errorf("%s should be public", ip)
		}
	}
}

func TestEvalSourceDoesNotChangeSavedScript(t *testing.T) {
	e := NewEngine(DefaultScript)
	res := e.EvalSource(`function onRoute(ctx){ return ctx.host === "try.example.com" ? "DIRECT" : "PROXY:JP"; }`, RouteContext{Host: "try.example.com"})
	if res.Decision != "DIRECT" || res.Degraded {
		t.Errorf("EvalSource result: %+v", res)
	}
	if e.Script() != DefaultScript {
		t.Errorf("EvalSource modified saved script")
	}
	if res := e.EvalSource(`function onRoute(ctx){`, RouteContext{}); res.Decision != "AUTO" || !res.Degraded {
		t.Errorf("EvalSource syntax error should degrade: %+v", res)
	}
}

func TestDefaultTemplateReturnsAuto(t *testing.T) {
	e := NewEngine(DefaultScript)
	res := e.Eval(RouteContext{Host: "anything.example.com", Port: 443, Protocol: "tcp"})
	if res.Decision != "AUTO" || res.Degraded {
		t.Errorf("default template should return AUTO cleanly: %+v", res)
	}
}

func parseIP(t *testing.T, s string) net.IP {
	t.Helper()
	ip := net.ParseIP(s)
	if ip == nil {
		t.Fatalf("bad ip %s", s)
	}
	return ip
}
