package update

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCompareVersionsAndIsNewer(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v0.2.0", "0.1.0", 1},
		{"0.1.0", "v0.1.0", 0},
		{"0.1.0", "0.1.1", -1},
		{"0.10.0", "0.9.9", 1},
		{"1.0.0", "1.0.0-beta.1", 1},
		{"1.0.0-alpha.1", "1.0.0-alpha.2", -1},
		{"1.0.0-beta.10", "1.0.0-beta.2", 1},
		{"v2", "1.9.9", 1},
		{"1.0.0+build5", "1.0.0", 0},
	}
	for _, tc := range cases {
		got := CompareVersions(tc.a, tc.b)
		if (got < 0 && tc.want >= 0) || (got > 0 && tc.want <= 0) || (got == 0 && tc.want != 0) {
			t.Errorf("CompareVersions(%q,%q)=%d want %d", tc.a, tc.b, got, tc.want)
		}
	}
	if !IsNewer("v0.2.0", "0.1.0") || IsNewer("v0.1.0", "0.1.0") || IsNewer("v0.0.9", "0.1.0") {
		t.Errorf("IsNewer mismatch")
	}
	if IsNewer("", "0.1.0") || IsNewer("v0.2.0", "dev") || IsNewer("garbage", "0.1.0") {
		t.Errorf("invalid versions must not report updates")
	}
}

func TestRecommendAsset(t *testing.T) {
	assets := []Asset{
		{Name: "Vane-linux-amd64.AppImage"},
		{Name: "vane-linux-amd64.deb"},
		{Name: "vane-linux-amd64.tar.gz"},
		{Name: "vane-linux-arm64.deb"},
		{Name: "vane-linux-arm64.tar.gz"},
		{Name: "vane-windows-amd64.zip"},
	}
	if got := RecommendAsset(assets, "windows", "amd64"); got != "vane-windows-amd64.zip" {
		t.Errorf("windows/amd64 = %q", got)
	}
	if got := RecommendAsset(assets, "linux", "amd64"); got != "Vane-linux-amd64.AppImage" {
		t.Errorf("linux/amd64 = %q", got)
	}
	if got := RecommendAsset(assets, "linux", "arm64"); got != "vane-linux-arm64.deb" {
		t.Errorf("linux/arm64 = %q", got)
	}
	if got := RecommendAsset(assets, "windows", "arm64"); got != "" {
		t.Errorf("windows/arm64 should have no match, got %q", got)
	}
	if got := RecommendAsset(nil, "linux", "amd64"); got != "" {
		t.Errorf("empty assets should return empty")
	}
}

func TestCheckerCheckWithMockGitHub(t *testing.T) {
	var gotPath, gotAuth, gotAccept, gotUA string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotAccept = r.Header.Get("Accept")
		gotUA = r.Header.Get("User-Agent")
		if r.URL.Path != "/repos/acme/Vane/releases/latest" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name":     "v0.2.0",
			"name":         "Vane v0.2.0",
			"body":         "## 更新内容\n- 修复若干问题",
			"html_url":     "https://github.com/acme/Vane/releases/tag/v0.2.0",
			"published_at": "2027-01-02T00:00:00Z",
			"prerelease":   false,
			"assets": []map[string]any{
				{"name": "vane-windows-amd64.zip", "size": 12345, "browser_download_url": "https://example.com/vane-windows-amd64.zip"},
				{"name": "Vane-linux-amd64.AppImage", "size": 23456, "browser_download_url": "https://example.com/Vane-linux-amd64.AppImage"},
			},
		})
	}))
	defer ts.Close()

	fixedNow := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	c := &Checker{
		Repo: "acme/Vane", CurrentVersion: "0.1.0", APIBase: ts.URL,
		Client: ts.Client(), GOOS: "linux", GOARCH: "amd64",
		Now: func() time.Time { return fixedNow },
	}
	info, err := c.Check(context.Background())
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if gotPath != "/repos/acme/Vane/releases/latest" {
		t.Errorf("path=%q", gotPath)
	}
	if gotAuth != "" {
		t.Errorf("public check must not send Authorization header, got %q", gotAuth)
	}
	if !strings.Contains(gotAccept, "github+json") || !strings.HasPrefix(gotUA, "Vane/0.1.0") {
		t.Errorf("headers Accept=%q UA=%q", gotAccept, gotUA)
	}
	if !info.Checked || !info.HasUpdate || info.LatestVersion != "v0.2.0" || info.CurrentVersion != "0.1.0" {
		t.Errorf("unexpected info: %+v", info)
	}
	if info.ReleaseName != "Vane v0.2.0" || !strings.Contains(info.Notes, "修复若干问题") || info.HTMLURL == "" {
		t.Errorf("release metadata missing: %+v", info)
	}
	if len(info.Assets) != 2 || info.RecommendedAsset != "Vane-linux-amd64.AppImage" {
		t.Errorf("assets/recommended mismatch: %+v", info)
	}
	if !info.CheckedAt.Equal(fixedNow) {
		t.Errorf("CheckedAt=%v want %v", info.CheckedAt, fixedNow)
	}

	// Same version -> no update.
	c.CurrentVersion = "0.2.0"
	info, err = c.Check(context.Background())
	if err != nil || info.HasUpdate {
		t.Errorf("same version should not report update: %+v err=%v", info, err)
	}
}

func TestCheckerErrors(t *testing.T) {
	status := http.StatusNotFound
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"message":"Not Found"}`))
	}))
	defer ts.Close()
	c := &Checker{Repo: "acme/private", CurrentVersion: "0.1.0", APIBase: ts.URL, Client: ts.Client()}
	if _, err := c.Check(context.Background()); err == nil || !strings.Contains(err.Error(), "未找到") {
		t.Errorf("404 should produce friendly error, got %v", err)
	}
	status = http.StatusForbidden
	if _, err := c.Check(context.Background()); err == nil || !strings.Contains(err.Error(), "受限") {
		t.Errorf("403 should produce rate limit error, got %v", err)
	}
	status = http.StatusOK
	if _, err := c.Check(context.Background()); err == nil {
		t.Errorf("invalid JSON should error")
	}
}

func TestCheckerFallsBackToProxy(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/acme/Vane/releases/latest" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name": "v0.3.0",
			"name":     "Vane v0.3.0",
			"assets":   []any{},
		})
	}))
	defer proxy.Close()

	c := &Checker{
		Repo: "acme/Vane", CurrentVersion: "0.2.1",
		APIBase:   "http://127.0.0.1:1",
		Client:    &http.Client{Timeout: 2 * time.Second},
		ProxyURLs: []string{proxy.URL},
	}
	info, err := c.Check(context.Background())
	if err != nil {
		t.Fatalf("Check via proxy: %v", err)
	}
	if !info.HasUpdate || info.LatestVersion != "v0.3.0" {
		t.Fatalf("unexpected info: %+v", info)
	}
}

func TestDownloadAssetFallsBackToProxy(t *testing.T) {
	payload := []byte("proxied-update-payload")
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/file.zip" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(payload)
	}))
	defer proxy.Close()

	asset := Asset{Name: "vane-proxy-test.zip", Size: int64(len(payload)), DownloadURL: "http://127.0.0.1:1/file.zip"}
	path, err := DownloadAssetVia(context.Background(), asset, t.TempDir(), []string{proxy.URL})
	if err != nil {
		t.Fatalf("DownloadAssetVia: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != string(payload) {
		t.Fatalf("downloaded content mismatch: err=%v data=%q", err, data)
	}
}

func TestDownloadAsset(t *testing.T) {
	payload := []byte(strings.Repeat("VANE-UPDATE-DATA-", 2048))
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/file.zip":
			_, _ = w.Write(payload)
		case "/short.zip":
			_, _ = w.Write([]byte("short"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	dir := t.TempDir()
	asset := Asset{Name: "vane-test.zip", Size: int64(len(payload)), DownloadURL: ts.URL + "/file.zip"}
	path, err := DownloadAsset(context.Background(), asset, dir)
	if err != nil {
		t.Fatalf("DownloadAsset: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != string(payload) {
		t.Fatalf("downloaded content mismatch: err=%v len=%d", err, len(data))
	}
	if filepath.Dir(path) != dir || filepath.Base(path) != "vane-test.zip" {
		t.Errorf("unexpected path %q", path)
	}
	// Reuses intact existing file without hitting the server again (server would 404 a bad path).
	asset.DownloadURL = ts.URL + "/no-longer-available.zip"
	if p2, err := DownloadAsset(context.Background(), asset, dir); err != nil || p2 != path {
		t.Errorf("existing file should be reused: %q %v", p2, err)
	}
	// Size mismatch -> error and no final file left behind.
	delta := filepath.Join(t.TempDir(), "d")
	bad := Asset{Name: "vane-bad.zip", Size: 999999, DownloadURL: ts.URL + "/file.zip"}
	if _, err := DownloadAsset(context.Background(), bad, delta); err == nil {
		t.Errorf("size mismatch should fail")
	}
	if _, err := os.Stat(filepath.Join(delta, "vane-bad.zip")); !os.IsNotExist(err) {
		t.Errorf("partial file should not be kept as final file")
	}
	// Unsafe names / URLs are rejected.
	for _, a := range []Asset{
		{Name: "../evil.zip", Size: 1, DownloadURL: ts.URL + "/file.zip"},
		{Name: "sub/evil.zip", Size: 1, DownloadURL: ts.URL + "/file.zip"},
		{Name: "ok.zip", Size: 1, DownloadURL: "file:///etc/passwd"},
		{Name: "", DownloadURL: ts.URL + "/file.zip"},
	} {
		if _, err := DownloadAsset(context.Background(), a, dir); err == nil {
			t.Errorf("unsafe asset should be rejected: %+v", a)
		}
	}
}
