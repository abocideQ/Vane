// Package script implements the goja-based JavaScript route hook sandbox.
//
// The user script exposes function onRoute(ctx) and receives a read-only ctx
// plus a read-only utils object. Every call runs in a fresh goja.Runtime with
// a hard 50ms timeout enforced through vm.Interrupt. Any syntax error, runtime
// exception, timeout or invalid return value degrades to "AUTO".
package script

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"
)

// DefaultTimeout is the hard per-invocation execution budget.
const DefaultTimeout = 50 * time.Millisecond

// DefaultScript is the commented template shown in the UI script editor.
const DefaultScript = `// Vane 智能分流脚本 · 每次调用超过 50ms 会被强制中断并自动降级为 AUTO
// 可用返回："DIRECT" 直连 | "PROXY" 代理 | "PROXY:US" 指定地区组 | "REJECT" 阻断 | "AUTO" 交给自动竞速
// ctx: { host, port, protocol, ip, geoip }
// utils: utils.matchDomain(host, suffix) · utils.isPrivateIP(ip)
function onRoute(ctx) {
  // 示例：amazon.com 及其子域名走代理
  // if (utils.matchDomain(ctx.host, "amazon.com")) return "PROXY";

  // 示例：局域网 IP 直接连接
  // if (utils.isPrivateIP(ctx.ip)) return "DIRECT";

  // 示例：按解析 IP 的国家/地区分流（geoip 来自内置 Country.mmdb）
  // if (ctx.geoip === "CN") return "DIRECT";

  return "AUTO";
}
`

// RouteContext is the read-only ctx object passed to onRoute.
// Note: the source process name is intentionally not exposed because the
// mihomo -> Smart Router SOCKS5 handshake does not carry reliable process
// identity; advertising an always-empty ctx.process would be misleading.
type RouteContext struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
	IP       string `json:"ip"`
	GeoIP    string `json:"geoip"`
}

// Result is the outcome of one script invocation.
type Result struct {
	Decision  string  `json:"decision"`
	ElapsedMs float64 `json:"elapsedMs"`
	Error     string  `json:"error,omitempty"`
	TimedOut  bool    `json:"timedOut,omitempty"`
	Degraded  bool    `json:"degraded,omitempty"`
	Raw       string  `json:"raw,omitempty"`
}

// Engine holds the compiled user script.
type Engine struct {
	mu         sync.RWMutex
	source     string
	program    *goja.Program
	compileErr error
	timeout    time.Duration
	onWarn     func(msg string)
}

// NewEngine compiles src. A syntax error is stored (not returned) so that
// evaluation degrades to AUTO and logs a warning, matching the spec.
func NewEngine(src string) *Engine {
	e := &Engine{timeout: DefaultTimeout}
	e.SetScript(src)
	return e
}

// SetWarnLogger installs a warning sink.
func (e *Engine) SetWarnLogger(fn func(msg string)) {
	e.mu.Lock()
	e.onWarn = fn
	e.mu.Unlock()
}

// SetTimeout overrides the execution budget (tests may use short values);
// production always uses DefaultTimeout.
func (e *Engine) SetTimeout(d time.Duration) {
	if d > 0 {
		e.mu.Lock()
		e.timeout = d
		e.mu.Unlock()
	}
}

// SetScript compiles and stores src. The returned error reports a syntax
// error while still keeping the source so that callers can decide.
func (e *Engine) SetScript(src string) error {
	var prog *goja.Program
	var compileErr error
	if strings.TrimSpace(src) != "" {
		prog, compileErr = goja.Compile("vane-onroute.js", src, false)
	}
	e.mu.Lock()
	e.source = src
	e.program = prog
	e.compileErr = compileErr
	e.mu.Unlock()
	if compileErr != nil {
		e.warn("script compile error: " + compileErr.Error())
	}
	return compileErr
}

// Script returns the stored script source.
func (e *Engine) Script() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.source
}

// CompileError returns the last compile error, if any.
func (e *Engine) CompileError() error {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.compileErr
}

func (e *Engine) warn(msg string) {
	e.mu.RLock()
	fn := e.onWarn
	e.mu.RUnlock()
	if fn != nil {
		fn(msg)
	}
}

var proxyGroupRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,32}$`)

// NormalizeDecision validates and canonicalizes a script return value.
func NormalizeDecision(v string) (string, bool) {
	s := strings.TrimSpace(v)
	upper := strings.ToUpper(s)
	switch upper {
	case "DIRECT", "PROXY", "REJECT", "AUTO":
		return upper, true
	}
	if len(upper) > 6 && upper[:6] == "PROXY:" {
		group := strings.TrimSpace(s[6:])
		if proxyGroupRe.MatchString(group) {
			return "PROXY:" + strings.ToUpper(group), true
		}
	}
	return "", false
}

// Eval executes the stored script for one connection context.
func (e *Engine) Eval(input RouteContext) Result {
	e.mu.RLock()
	src := e.source
	prog := e.program
	cerr := e.compileErr
	timeout := e.timeout
	e.mu.RUnlock()

	if strings.TrimSpace(src) == "" {
		return Result{Decision: "AUTO"}
	}
	if cerr != nil {
		return degradeResult("compile error: "+cerr.Error(), 0, false)
	}
	return evalProgram(prog, input, timeout)
}

// EvalSource compiles and runs an arbitrary script without touching the saved
// script. Used by the UI "try run" button.
func (e *Engine) EvalSource(src string, input RouteContext) Result {
	if strings.TrimSpace(src) == "" {
		return Result{Decision: "AUTO", Error: "empty script"}
	}
	prog, err := goja.Compile("vane-onroute-try.js", src, false)
	if err != nil {
		return degradeResult("compile error: "+err.Error(), 0, false)
	}
	return evalProgram(prog, input, DefaultTimeout)
}

func degradeResult(msg string, elapsed time.Duration, timedOut bool) Result {
	return Result{
		Decision:  "AUTO",
		ElapsedMs: float64(elapsed.Microseconds()) / 1000,
		Error:     msg,
		TimedOut:  timedOut,
		Degraded:  true,
	}
}

func evalProgram(prog *goja.Program, input RouteContext, timeout time.Duration) Result {
	vm := goja.New()
	vm.SetMaxCallStackSize(1024)
	if _, err := vm.RunProgram(prog); err != nil {
		return degradeResult("script init error: "+err.Error(), 0, false)
	}
	fnVal := vm.Get("onRoute")
	fn, ok := goja.AssertFunction(fnVal)
	if !ok {
		return degradeResult("onRoute is not a function", 0, false)
	}

	// Read-only ctx object.
	ctxObj := vm.NewObject()
	defRO := func(obj *goja.Object, name string, val any) {
		_ = obj.DefineDataProperty(name, vm.ToValue(val), goja.FLAG_FALSE, goja.FLAG_FALSE, goja.FLAG_TRUE)
	}
	defRO(ctxObj, "host", input.Host)
	defRO(ctxObj, "port", input.Port)
	defRO(ctxObj, "protocol", input.Protocol)
	defRO(ctxObj, "ip", input.IP)
	defRO(ctxObj, "geoip", input.GeoIP)

	utilsObj := vm.NewObject()
	_ = utilsObj.DefineDataProperty("matchDomain", vm.ToValue(func(call goja.FunctionCall) goja.Value {
		host := call.Argument(0).String()
		suffix := call.Argument(1).String()
		return vm.ToValue(MatchDomain(host, suffix))
	}), goja.FLAG_FALSE, goja.FLAG_FALSE, goja.FLAG_TRUE)
	_ = utilsObj.DefineDataProperty("isPrivateIP", vm.ToValue(func(call goja.FunctionCall) goja.Value {
		ipStr := call.Argument(0).String()
		ip := net.ParseIP(strings.TrimSpace(ipStr))
		return vm.ToValue(ip != nil && IsPrivateIP(ip))
	}), goja.FLAG_FALSE, goja.FLAG_FALSE, goja.FLAG_TRUE)
	// Expose utils as a read-only global as well as the second argument.
	_ = vm.GlobalObject().DefineDataProperty("utils", utilsObj, goja.FLAG_FALSE, goja.FLAG_FALSE, goja.FLAG_TRUE)

	// Hard timeout via vm.Interrupt.
	timer := time.AfterFunc(timeout, func() {
		vm.Interrupt("timeout")
	})
	start := time.Now()
	val, err := fn(goja.Undefined(), ctxObj, utilsObj)
	elapsed := time.Since(start)
	stopped := timer.Stop()
	_ = stopped

	if err != nil {
		var interrupted *goja.InterruptedError
		if errors.As(err, &interrupted) {
			if stopped {
				// Timer fired just as the call was returning; the runtime is discarded anyway.
			}
			msg := fmt.Sprintf("timeout after %dms", timeout.Milliseconds())
			r := degradeResult(msg, elapsed, true)
			return r
		}
		return degradeResult("runtime error: "+err.Error(), elapsed, false)
	}
	if !stopped {
		return degradeResult("timeout after "+timeout.String(), elapsed, true)
	}
	if val == nil || goja.IsUndefined(val) || goja.IsNull(val) {
		return degradeResult("invalid return value: undefined", elapsed, false)
	}
	if _, isStr := val.Export().(string); !isStr {
		return degradeResult(fmt.Sprintf("invalid return value type %s", val.ExportType()), elapsed, false)
	}
	raw := val.String()
	decision, valid := NormalizeDecision(raw)
	if !valid {
		r := degradeResult(fmt.Sprintf("invalid return value %q", raw), elapsed, false)
		r.Raw = raw
		return r
	}
	return Result{Decision: decision, ElapsedMs: float64(elapsed.Microseconds()) / 1000, Raw: raw}
}

// MatchDomain implements utils.matchDomain(host, suffix): exact or subdomain
// match ignoring case and leading "+." / "*." suffix markers.
func MatchDomain(host, suffix string) bool {
	h := normalizeHost(host)
	s := normalizeHost(suffix)
	s = strings.TrimPrefix(s, "+.")
	s = strings.TrimPrefix(s, "*.")
	s = strings.TrimPrefix(s, ".")
	if h == "" || s == "" {
		return false
	}
	return h == s || strings.HasSuffix(h, "."+s)
}

func normalizeHost(h string) string {
	h = strings.TrimSpace(strings.ToLower(h))
	h = strings.TrimSuffix(h, ".")
	return h
}

var (
	cgnatNet     = mustCIDR("100.64.0.0/10")
	zeroNet      = mustCIDR("0.0.0.0/8")
	reservedNet  = mustCIDR("240.0.0.0/4")
	benchmarkNet = mustCIDR("198.18.0.0/15")
	docNet1      = mustCIDR("192.0.2.0/24")
	docNet2      = mustCIDR("198.51.100.0/24")
	docNet3      = mustCIDR("203.0.113.0/24")
)

func mustCIDR(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		panic(err)
	}
	return n
}

// IsPrivateIP reports whether ip is in a private, loopback, link-local,
// CGNAT or otherwise non-public / reserved range.
func IsPrivateIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() ||
		ip.IsInterfaceLocalMulticast() {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		for _, n := range []*net.IPNet{cgnatNet, zeroNet, reservedNet, benchmarkNet, docNet1, docNet2, docNet3} {
			if n.Contains(ip4) {
				return true
			}
		}
		// limited broadcast
		if ip4[0] == 255 && ip4[1] == 255 && ip4[2] == 255 && ip4[3] == 255 {
			return true
		}
	}
	return false
}
