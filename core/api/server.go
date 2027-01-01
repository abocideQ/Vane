package api

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"vane/core/mode"
	"vane/core/script"
	"vane/core/store"
	"vane/core/sub"
)

// Server is Vane's local HTTP + WebSocket API server. It can also serve the
// embedded frontend (headless daemon) or act as a middleware handler for Wails.
type Server struct {
	app    *App
	mux    *http.ServeMux
	static fs.FS

	mu      sync.Mutex
	httpSrv *http.Server
	ln      net.Listener
}

// NewServer creates an API server. staticFS may be nil when only the API is needed.
func NewServer(app *App, staticFS fs.FS) *Server {
	s := &Server{app: app, mux: http.NewServeMux(), static: staticFS}
	s.registerRoutes()
	return s
}

// IsAllowedOrigin reports whether an Origin header may call the local API.
// Only loopback origins and the Wails WebView origin are allowed; arbitrary
// public websites must never be able to read or mutate Vane's local API.
func IsAllowedOrigin(origin string) bool {
	origin = strings.TrimSpace(origin)
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	switch scheme {
	case "http", "https", "wails":
	default:
		return false
	}
	if host == "localhost" || host == "127.0.0.1" || host == "::1" {
		return true
	}
	// Wails v3 WebView origins (e.g. http://wails.localhost, wails://wails).
	if host == "wails.localhost" || host == "wails" {
		return true
	}
	return false
}

// authorizeRequest enforces the per-process X-Vane-Token on every /api route.
// WebSocket upgrades may pass ?token= because browsers cannot set custom
// headers on native WebSocket connections.
func (s *Server) authorizeRequest(r *http.Request) bool {
	token := r.Header.Get("X-Vane-Token")
	if token == "" && r.URL.Path == "/api/ws" {
		token = r.URL.Query().Get("token")
	}
	expected := s.app.APIToken()
	if token == "" || expected == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(token), []byte(expected)) == 1
}

// Handler returns the root HTTP handler (API routes + optional static UI).
// It applies an Origin allowlist (loopback + Wails), handles CORS preflight,
// and requires the per-process X-Vane-Token on all /api requests.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		isAPI := strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api"
		if isAPI {
			origin := r.Header.Get("Origin")
			if origin != "" {
				if !IsAllowedOrigin(origin) {
					writeErr(w, http.StatusForbidden, "origin not allowed")
					return
				}
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Add("Vary", "Origin")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Vane-Token, Authorization")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
				w.Header().Set("Access-Control-Max-Age", "600")
			}
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if !s.authorizeRequest(r) {
				writeErr(w, http.StatusUnauthorized, "missing or invalid X-Vane-Token")
				return
			}
		}
		s.mux.ServeHTTP(w, r)
	})
}

// Start listens on addr (e.g. "127.0.0.1:17890" or "127.0.0.1:0").
func (s *Server) Start(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("api listen %s: %w", addr, err)
	}
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	s.mu.Lock()
	s.ln = ln
	s.httpSrv = srv
	s.mu.Unlock()
	go func() {
		_ = srv.Serve(ln)
	}()
	return nil
}

// Addr returns the bound address.
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln == nil {
		return ""
	}
	return s.ln.Addr().String()
}

// Shutdown gracefully stops the HTTP server.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	srv := s.httpSrv
	s.mu.Unlock()
	if srv == nil {
		return nil
	}
	return srv.Shutdown(ctx)
}

func (s *Server) registerRoutes() {
	m := s.mux
	m.HandleFunc("GET /api/health", s.handleHealth)
	m.HandleFunc("GET /api/status", s.handleStatus)
	m.HandleFunc("GET /api/mode", s.handleGetMode)
	m.HandleFunc("PUT /api/mode", s.handleSetMode)
	m.HandleFunc("PUT /api/power", s.handleSetPower)
	m.HandleFunc("PUT /api/takeover", s.handleSetTakeover)
	m.HandleFunc("POST /api/elevate", s.handleElevate)
	m.HandleFunc("POST /api/tun/grant", s.handleGrantTun)
	m.HandleFunc("GET /api/settings", s.handleGetSettings)
	m.HandleFunc("PUT /api/settings", s.handleUpdateSettings)
	m.HandleFunc("GET /api/processes", s.handleProcesses)
	m.HandleFunc("GET /api/guard", s.handleGetGuard)
	m.HandleFunc("PUT /api/guard/presets", s.handleUpdateGuardPresets)
	m.HandleFunc("PUT /api/guard/presets/{id}", s.handleSetGuardPreset)
	m.HandleFunc("POST /api/guard/custom", s.handleAddCustomGuard)
	m.HandleFunc("DELETE /api/guard/custom/{id}", s.handleRemoveCustomGuard)
	m.HandleFunc("GET /api/subscriptions", s.handleListSubscriptions)
	m.HandleFunc("POST /api/subscriptions", s.handleAddSubscription)
	m.HandleFunc("POST /api/qr/decode", s.handleDecodeQR)
	m.HandleFunc("POST /api/file/pick", s.handlePickFile)
	m.HandleFunc("POST /api/subscriptions/{id}/refresh", s.handleRefreshSubscription)
	m.HandleFunc("PUT /api/subscriptions/{id}/auto-update", s.handleSetSubscriptionAutoUpdate)
	m.HandleFunc("DELETE /api/subscriptions/{id}", s.handleDeleteSubscription)
	m.HandleFunc("GET /api/nodes", s.handleListNodes)
	m.HandleFunc("POST /api/nodes/delay", s.handleTestDelay)
	m.HandleFunc("PUT /api/node", s.handleSelectNode)
	m.HandleFunc("GET /api/overrides", s.handleListOverrides)
	m.HandleFunc("POST /api/overrides", s.handleAddOverride)
	m.HandleFunc("DELETE /api/overrides", s.handleDeleteOverride)
	m.HandleFunc("GET /api/script", s.handleGetScript)
	m.HandleFunc("PUT /api/script", s.handleSaveScript)
	m.HandleFunc("POST /api/script/test", s.handleTestScript)
	m.HandleFunc("GET /api/update", s.handleGetUpdate)
	m.HandleFunc("POST /api/update/check", s.handleCheckUpdate)
	m.HandleFunc("POST /api/update/download", s.handleDownloadUpdate)
	m.HandleFunc("POST /api/update/open", s.handleOpenUpdateURL)
	m.HandleFunc("POST /api/update/reveal", s.handleRevealUpdateFile)
	m.HandleFunc("GET /api/learning", s.handleLearning)
	m.HandleFunc("GET /api/logs", s.handleLogs)
	m.HandleFunc("GET /api/logs/export", s.handleLogsExport)
	m.HandleFunc("GET /api/ws", s.handleWS)
	m.HandleFunc("/", s.handleStatic)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<20)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			writeErr(w, http.StatusBadRequest, "request body is empty")
		} else {
			writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		}
		return false
	}
	return true
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": s.app.Version()})
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.app.Status(r.Context()))
}

func (s *Server) handleGetMode(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"mode": string(s.app.modeSw.Current())})
}

func (s *Server) handleSetMode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mode string `json:"mode"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	m, err := mode.Parse(req.Mode)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	res, err := s.app.SetMode(ctx, m)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error(), "result": res})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleSetPower(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	res, err := s.app.SetPower(ctx, req.Enabled)
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "result": res})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleSetTakeover(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Takeover string `json:"takeover"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := s.app.SetTakeover(ctx, req.Takeover); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.app.Status(r.Context()))
}

func (s *Server) handleElevate(w http.ResponseWriter, r *http.Request) {
	if err := s.app.RequestElevation(); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"requested": true})
}

func (s *Server) handleGrantTun(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	if err := s.app.GrantTun(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.app.Status(r.Context()))
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.app.settingsSnapshot())
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var patch SettingsPatch
	if !decodeBody(w, r, &patch) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	st, err := s.app.UpdateSettings(ctx, patch)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "settings": st})
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleProcesses(w http.ResponseWriter, r *http.Request) {
	list, err := s.app.Processes(r.URL.Query().Get("q"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleGetGuard(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.app.Guard())
}

func (s *Server) handleUpdateGuardPresets(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}
	raw = bytes.TrimSpace(raw)
	// Accept either a raw JSON array or {"presets":[...]}.
	if len(raw) > 0 && raw[0] == '{' {
		var wrapper struct {
			Presets json.RawMessage `json:"presets"`
		}
		if err := json.Unmarshal(raw, &wrapper); err != nil || len(wrapper.Presets) == 0 {
			writeErr(w, http.StatusBadRequest, "invalid preset payload")
			return
		}
		raw = wrapper.Presets
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := s.app.UpdateGuardPresets(ctx, raw); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.app.Guard())
}

func (s *Server) handleSetGuardPreset(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := s.app.SetGuardPreset(ctx, id, req.Enabled); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.app.Guard())
}

func (s *Server) handleAddCustomGuard(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProcessName         string   `json:"processName"`
		Name                string   `json:"name"`
		FakeIPBypassDomains []string `json:"fakeIpBypassDomains"`
		ExcludeCIDRs        []string `json:"excludeCIDRs"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if _, err := s.app.AddCustomGuard(ctx, req.ProcessName, req.Name, req.FakeIPBypassDomains, req.ExcludeCIDRs); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.app.Guard())
}

func (s *Server) handleRemoveCustomGuard(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := s.app.RemoveCustomGuard(ctx, r.PathValue("id")); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.app.Guard())
}

func (s *Server) handleListSubscriptions(w http.ResponseWriter, r *http.Request) {
	list, err := s.app.Subscriptions()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if list == nil {
		list = []store.Subscription{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleAddSubscription(w http.ResponseWriter, r *http.Request) {
	var req SubscriptionRequest
	if !decodeBody(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	rec, err := s.app.AddSubscription(ctx, req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

// handleDecodeQR decodes a QR code image locally (PNG/JPEG/GIF, base64 or
// data URL) and returns its text payload. The frontend then treats an
// http(s) URL as a subscription link and anything else as share-link content.
func (s *Server) handleDecodeQR(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Image string `json:"image"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	raw, err := decodeImagePayload(req.Image)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	text, err := sub.DecodeQRImage(raw)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "二维码识别失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"text": text})
}

const maxQRUploadBytes = 8 << 20

func decodeImagePayload(input string) ([]byte, error) {
	s := strings.TrimSpace(input)
	if s == "" {
		return nil, errors.New("请提供二维码图片")
	}
	if strings.HasPrefix(strings.ToLower(s), "data:") {
		idx := strings.Index(s, ",")
		if idx < 0 {
			return nil, errors.New("无效的图片数据")
		}
		s = s[idx+1:]
	}
	s = strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\n', '\r', '\t':
			return -1
		}
		return r
	}, s)
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(s)
	}
	if err != nil {
		return nil, errors.New("图片数据不是有效的 Base64")
	}
	if len(raw) == 0 {
		return nil, errors.New("图片内容为空")
	}
	if len(raw) > maxQRUploadBytes {
		return nil, errors.New("图片过大（最大 8MB）")
	}
	return raw, nil
}

func (s *Server) handleRefreshSubscription(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	rec, err := s.app.RefreshSubscription(ctx, r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (s *Server) handleSetSubscriptionAutoUpdate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AutoUpdate bool `json:"autoUpdate"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	rec, err := s.app.SetSubscriptionAutoUpdate(r.PathValue("id"), req.AutoUpdate)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (s *Server) handleDeleteSubscription(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := s.app.DeleteSubscription(ctx, r.PathValue("id")); err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListNodes(w http.ResponseWriter, r *http.Request) {
	nodes, err := s.app.Nodes()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if nodes == nil {
		nodes = []NodeView{}
	}
	writeJSON(w, http.StatusOK, nodes)
}

func (s *Server) handleTestDelay(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	delay, err := s.app.TestNodeDelay(ctx, req.Name)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": req.Name, "delay": delay})
}

func (s *Server) handleSelectNode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	if err := s.app.SelectNode(ctx, req.Name); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"selected": req.Name})
}

func (s *Server) handleListOverrides(w http.ResponseWriter, r *http.Request) {
	list, err := s.app.ListOverrides()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if list == nil {
		list = []store.Override{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleAddOverride(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Host   string `json:"host"`
		Target string `json:"target"`
		Type   string `json:"type"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	ov, err := s.app.AddOverride(ctx, req.Host, req.Target, req.Type)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

func (s *Server) handleDeleteOverride(w http.ResponseWriter, r *http.Request) {
	host := r.URL.Query().Get("host")
	if host == "" {
		writeErr(w, http.StatusBadRequest, "host query parameter is required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := s.app.DeleteOverride(ctx, host); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleGetScript(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"source":          s.app.Script(),
		"compileError":    errString(s.app.script.CompileError()),
		"defaultTemplate": script.DefaultScript,
	})
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (s *Server) handleSaveScript(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Source string `json:"source"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	compileMsg, err := s.app.SaveScript(req.Source)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"saved": true, "compileError": compileMsg})
}

func (s *Server) handleTestScript(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Source   *string `json:"source"`
		Host     string  `json:"host"`
		Port     int     `json:"port"`
		Protocol string  `json:"protocol"`
		IP       string  `json:"ip"`
		GeoIP    string  `json:"geoip"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if req.Port == 0 {
		req.Port = 443
	}
	if req.Protocol == "" {
		req.Protocol = "tcp"
	}
	res := s.app.TestScript(req.Source, script.RouteContext{
		Host:     req.Host,
		Port:     req.Port,
		Protocol: req.Protocol,
		IP:       req.IP,
		GeoIP:    req.GeoIP,
	})
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGetUpdate(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.app.UpdateInfo())
}

func (s *Server) handleCheckUpdate(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	info, err := s.app.CheckUpdate(ctx, true)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleDownloadUpdate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Asset string `json:"asset"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Asset) == "" {
		writeErr(w, http.StatusBadRequest, "请选择要下载的更新包")
		return
	}
	path, err := s.app.DownloadUpdate(r.Context(), req.Asset)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": path, "asset": req.Asset})
}

func (s *Server) handleOpenUpdateURL(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL string `json:"url"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if err := s.app.OpenUpdateURL(req.URL); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleRevealUpdateFile(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if err := s.app.RevealDownloadedFile(req.Path); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleLearning(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	writeJSON(w, http.StatusOK, s.app.Learning(limit))
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	limit := 200
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	writeJSON(w, http.StatusOK, s.app.Logs().List(limit))
}

func (s *Server) handleLogsExport(w http.ResponseWriter, r *http.Request) {
	name := "vane-logs-" + time.Now().Format("20060102-150405") + ".txt"
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(s.app.Logs().Text()))
}

var wsUpgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	// Browsers always send Origin on WebSocket handshakes; allow only the
	// loopback UI and the Wails WebView origin (plus non-browser clients with
	// no Origin header, which still must present the X-Vane-Token).
	CheckOrigin: func(r *http.Request) bool {
		origin := r.Header.Get("Origin")
		return origin == "" || IsAllowedOrigin(origin)
	},
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	ch := s.app.events.Subscribe()
	defer s.app.events.Unsubscribe(ch)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()
	for {
		select {
		case msg := <-ch:
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if err := conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				return
			}
		case <-done:
			return
		case <-r.Context().Done():
			return
		}
	}
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if s.static == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"name":    "Vane API",
			"version": s.app.Version(),
			"api":     "/api/status",
		})
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	p := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if p == "" || p == "index.html" {
		s.serveIndexHTML(w, r)
		return
	}
	if st, err := fs.Stat(s.static, p); err == nil && !st.IsDir() {
		http.FileServer(http.FS(s.static)).ServeHTTP(w, r)
		return
	}
	// SPA fallback to index.html for client-side routes.
	s.serveIndexHTML(w, r)
}

// ServeIndexHTMLWithToken injects the per-process API token into index.html.
// It is shared by the headless daemon (via handleStatic) and exported so the
// Wails desktop asset handler can use the exact same injection logic.
func InjectTokenIntoHTML(data []byte, token string) []byte {
	encoded, _ := json.Marshal(token)
	inject := []byte("<script>window.__VANE_TOKEN__=" + string(encoded) + ";</script>")
	if bytes.Contains(data, []byte("<head>")) {
		return bytes.Replace(data, []byte("<head>"), append([]byte("<head>"), inject...), 1)
	}
	return append(inject, data...)
}

func (s *Server) serveIndexHTML(w http.ResponseWriter, r *http.Request) {
	data, err := fs.ReadFile(s.static, "index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	data = InjectTokenIntoHTML(data, s.app.APIToken())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(data)
}
