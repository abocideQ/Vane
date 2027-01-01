// Package update implements Vane's GitHub Release based update checker and
// asset downloader. It only talks to the public GitHub Releases API (or a
// compatible endpoint configured through VANE_UPDATE_API_BASE for testing).
package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// DefaultRepo is the public GitHub repository checked for new releases.
const DefaultRepo = "abocideQ/Vane"

// DefaultAPIBase is the GitHub REST API base URL.
const DefaultAPIBase = "https://api.github.com"

// Asset describes one downloadable release asset.
type Asset struct {
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	DownloadURL string `json:"downloadUrl"`
}

// Info is the result of one update check.
type Info struct {
	CurrentVersion   string    `json:"currentVersion"`
	LatestVersion    string    `json:"latestVersion"`
	HasUpdate        bool      `json:"hasUpdate"`
	ReleaseName      string    `json:"releaseName,omitempty"`
	Notes            string    `json:"notes,omitempty"`
	PublishedAt      string    `json:"publishedAt,omitempty"`
	HTMLURL          string    `json:"htmlUrl,omitempty"`
	Prerelease       bool      `json:"prerelease,omitempty"`
	Assets           []Asset   `json:"assets"`
	RecommendedAsset string    `json:"recommendedAsset,omitempty"`
	CheckedAt        time.Time `json:"checkedAt"`
	Checked          bool      `json:"checked"`
}

// Checker checks GitHub Releases for a newer Vane version.
type Checker struct {
	Repo           string
	CurrentVersion string
	APIBase        string
	Client         *http.Client
	// ProxyURLs are tried in order after the direct attempt fails (for example
	// Vane's own local mixed-port proxy when direct GitHub access is blocked).
	ProxyURLs []string
	GOOS      string
	GOARCH    string
	Now       func() time.Time
}

// NewChecker creates a Checker for the default public repository. The repo and
// API base can be overridden with VANE_UPDATE_REPO / VANE_UPDATE_API_BASE
// (the latter exists for local mock-server testing).
func NewChecker(currentVersion string) *Checker {
	repo := strings.TrimSpace(os.Getenv("VANE_UPDATE_REPO"))
	if repo == "" {
		repo = DefaultRepo
	}
	base := strings.TrimSpace(os.Getenv("VANE_UPDATE_API_BASE"))
	if base == "" {
		base = DefaultAPIBase
	}
	return &Checker{
		Repo:           repo,
		CurrentVersion: currentVersion,
		APIBase:        base,
		Client:         &http.Client{Timeout: 15 * time.Second},
		GOOS:           runtime.GOOS,
		GOARCH:         runtime.GOARCH,
		Now:            time.Now,
	}
}

type githubRelease struct {
	TagName     string        `json:"tag_name"`
	Name        string        `json:"name"`
	Body        string        `json:"body"`
	HTMLURL     string        `json:"html_url"`
	PublishedAt string        `json:"published_at"`
	Prerelease  bool          `json:"prerelease"`
	Draft       bool          `json:"draft"`
	Assets      []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

// Check queries the latest GitHub release and compares it with CurrentVersion.
func (c *Checker) Check(ctx context.Context) (Info, error) {
	repo := strings.TrimSpace(c.Repo)
	if repo == "" {
		repo = DefaultRepo
	}
	base := strings.TrimRight(strings.TrimSpace(c.APIBase), "/")
	if base == "" {
		base = DefaultAPIBase
	}
	client := c.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	url := fmt.Sprintf("%s/repos/%s/releases/latest", base, repo)
	clients := []*http.Client{client}
	for _, proxyRaw := range c.ProxyURLs {
		if proxyClient, err := newProxyClient(proxyRaw, 15*time.Second); err == nil {
			clients = append(clients, proxyClient)
		}
	}
	var rel githubRelease
	var firstErr, lastErr error
	ok := false
	for _, cl := range clients {
		if ctx.Err() != nil {
			break
		}
		attemptTimeout := 9 * time.Second
		if len(clients) == 1 {
			attemptTimeout = 15 * time.Second
		}
		attemptCtx, cancel := context.WithTimeout(ctx, attemptTimeout)
		r, err, retryable := c.fetchRelease(attemptCtx, cl, url)
		cancel()
		if err == nil {
			rel = r
			ok = true
			break
		}
		if firstErr == nil {
			firstErr = err
		}
		lastErr = err
		if !retryable {
			return Info{}, err
		}
	}
	if !ok {
		if lastErr == nil {
			lastErr = ctx.Err()
		}
		if lastErr == nil {
			lastErr = errors.New("无法连接更新服务")
		}
		if len(clients) > 1 && firstErr != nil && lastErr != nil && firstErr.Error() != lastErr.Error() {
			return Info{}, fmt.Errorf("%v；本地代理重试失败: %v", firstErr, lastErr)
		}
		return Info{}, lastErr
	}
	tag := strings.TrimSpace(rel.TagName)
	if tag == "" {
		return Info{}, errors.New("发布信息缺少版本号")
	}
	assets := make([]Asset, 0, len(rel.Assets))
	for _, a := range rel.Assets {
		name := strings.TrimSpace(a.Name)
		if name == "" || strings.TrimSpace(a.BrowserDownloadURL) == "" {
			continue
		}
		assets = append(assets, Asset{Name: name, Size: a.Size, DownloadURL: strings.TrimSpace(a.BrowserDownloadURL)})
	}
	goos, goarch := c.GOOS, c.GOARCH
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	current := strings.TrimSpace(c.CurrentVersion)
	if current == "" {
		current = "0.0.0"
	}
	info := Info{
		CurrentVersion:   current,
		LatestVersion:    tag,
		HasUpdate:        IsNewer(tag, current),
		ReleaseName:      strings.TrimSpace(rel.Name),
		Notes:            strings.TrimSpace(rel.Body),
		PublishedAt:      strings.TrimSpace(rel.PublishedAt),
		HTMLURL:          strings.TrimSpace(rel.HTMLURL),
		Prerelease:       rel.Prerelease,
		Assets:           assets,
		RecommendedAsset: RecommendAsset(assets, goos, goarch),
		CheckedAt:        now().UTC(),
		Checked:          true,
	}
	return info, nil
}

func (c *Checker) fetchRelease(ctx context.Context, client *http.Client, url string) (githubRelease, error, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return githubRelease{}, err, false
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "Vane/"+strings.TrimSpace(c.CurrentVersion))
	resp, err := client.Do(req)
	if err != nil {
		return githubRelease{}, fmt.Errorf("无法连接更新服务: %w", err), true
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return githubRelease{}, errors.New("未找到公开的发布仓库或尚无 Release"), false
	case http.StatusForbidden, http.StatusTooManyRequests:
		return githubRelease{}, errors.New("更新服务访问受限或超出频率限制，请稍后重试"), true
	default:
		return githubRelease{}, fmt.Errorf("更新服务返回 HTTP %d", resp.StatusCode), resp.StatusCode >= 500
	}
	var rel githubRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rel); err != nil {
		return githubRelease{}, fmt.Errorf("解析发布信息失败: %w", err), true
	}
	return rel, nil, false
}

func newProxyClient(raw string, timeout time.Duration) (*http.Client, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("empty proxy URL")
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid proxy URL %q", raw)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, fmt.Errorf("unsupported proxy scheme %q", u.Scheme)
	}
	tr := &http.Transport{
		Proxy:                 http.ProxyURL(u),
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		IdleConnTimeout:       30 * time.Second,
	}
	return &http.Client{Transport: tr, Timeout: timeout}, nil
}

// CompareVersions compares two version strings (leading "v" allowed, build
// metadata ignored, pre-release treated as older than the same stable
// version). Returns -1 if a < b, 0 if equal, +1 if a > b.
func CompareVersions(a, b string) int {
	an, apre, aok := parseVersion(a)
	bn, bpre, bok := parseVersion(b)
	if !aok || !bok {
		// Fall back to plain string comparison for non-semver versions.
		return strings.Compare(strings.TrimSpace(a), strings.TrimSpace(b))
	}
	n := len(an)
	if len(bn) > n {
		n = len(bn)
	}
	for i := 0; i < n; i++ {
		av, bv := 0, 0
		if i < len(an) {
			av = an[i]
		}
		if i < len(bn) {
			bv = bn[i]
		}
		if av < bv {
			return -1
		}
		if av > bv {
			return 1
		}
	}
	if apre == "" && bpre != "" {
		return 1
	}
	if apre != "" && bpre == "" {
		return -1
	}
	return comparePrerelease(apre, bpre)
}

// IsNewer reports whether latest is a newer version than current.
func IsNewer(latest, current string) bool {
	ln, _, lok := parseVersion(latest)
	cn, _, cok := parseVersion(current)
	if !lok || !cok || len(ln) == 0 || len(cn) == 0 {
		return false
	}
	return CompareVersions(latest, current) > 0
}

func parseVersion(v string) (nums []int, pre string, ok bool) {
	s := strings.TrimSpace(v)
	s = strings.TrimPrefix(strings.TrimPrefix(s, "v"), "V")
	if s == "" {
		return nil, "", false
	}
	if i := strings.IndexAny(s, "+"); i >= 0 {
		s = s[:i]
	}
	if i := strings.Index(s, "-"); i >= 0 {
		pre = s[i+1:]
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	for _, p := range parts {
		if p == "" {
			return nil, "", false
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil, "", false
		}
		nums = append(nums, n)
	}
	if len(nums) == 0 {
		return nil, "", false
	}
	return nums, pre, true
}

func comparePrerelease(a, b string) int {
	if a == b {
		return 0
	}
	as := strings.Split(a, ".")
	bs := strings.Split(b, ".")
	n := len(as)
	if len(bs) > n {
		n = len(bs)
	}
	for i := 0; i < n; i++ {
		var x, y string
		if i < len(as) {
			x = as[i]
		}
		if i < len(bs) {
			y = bs[i]
		}
		if x == y {
			continue
		}
		if x == "" {
			return -1
		}
		if y == "" {
			return 1
		}
		xn, xerr := strconv.Atoi(x)
		yn, yerr := strconv.Atoi(y)
		switch {
		case xerr == nil && yerr == nil:
			if xn < yn {
				return -1
			}
			return 1
		case xerr == nil:
			return -1 // numeric identifiers have lower precedence than alphanumeric
		case yerr == nil:
			return 1
		default:
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

func archAliases(arch string) []string {
	switch strings.ToLower(arch) {
	case "amd64", "x64", "x86_64":
		return []string{"amd64", "x86_64", "x64"}
	case "arm64", "aarch64":
		return []string{"arm64", "aarch64"}
	case "386", "x86":
		return []string{"386", "x86", "i386"}
	default:
		return []string{strings.ToLower(arch)}
	}
}

func containsAny(s string, subs []string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// RecommendAsset picks the most suitable release asset name for the given OS
// and CPU architecture, or "" when none matches.
func RecommendAsset(assets []Asset, goos, goarch string) string {
	osName := strings.ToLower(goos)
	aliases := archAliases(goarch)
	var prefs []string
	switch osName {
	case "windows":
		prefs = []string{".zip", ".exe"}
	case "linux":
		if strings.HasPrefix(strings.ToLower(goarch), "arm") || strings.ToLower(goarch) == "aarch64" {
			prefs = []string{".deb", ".tar.gz", ".appimage"}
		} else {
			prefs = []string{".appimage", ".deb", ".tar.gz"}
		}
	default:
		prefs = []string{".tar.gz", ".zip"}
	}
	for _, pref := range prefs {
		for _, a := range assets {
			lower := strings.ToLower(a.Name)
			if !strings.Contains(lower, osName) && !(osName == "windows" && strings.Contains(lower, "win")) {
				continue
			}
			if !containsAny(lower, aliases) {
				continue
			}
			if strings.HasSuffix(lower, pref) {
				return a.Name
			}
		}
	}
	return ""
}

// DownloadAsset downloads a release asset into destDir, verifies its size when
// known and returns the local file path. Already downloaded intact files are
// reused.
func DownloadAsset(ctx context.Context, asset Asset, destDir string) (string, error) {
	return DownloadAssetVia(ctx, asset, destDir, nil)
}

// DownloadAssetVia downloads a release asset, trying a direct connection first
// and then each proxy URL in order.
func DownloadAssetVia(ctx context.Context, asset Asset, destDir string, proxyURLs []string) (string, error) {
	name := strings.TrimSpace(asset.Name)
	if name == "" || name != filepath.Base(name) || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return "", errors.New("无效的更新文件名")
	}
	rawURL := strings.TrimSpace(asset.DownloadURL)
	if !strings.HasPrefix(rawURL, "https://") && !strings.HasPrefix(rawURL, "http://") {
		return "", errors.New("无效的下载地址")
	}
	if asset.Size < 0 || asset.Size > 1<<30 {
		return "", errors.New("更新包大小异常")
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", err
	}
	dest := filepath.Join(destDir, name)
	if st, err := os.Stat(dest); err == nil && st.Mode().IsRegular() && (asset.Size <= 0 || st.Size() == asset.Size) {
		return dest, nil
	}
	clients := []*http.Client{{Timeout: 15 * time.Minute}}
	for _, proxyRaw := range proxyURLs {
		if cl, err := newProxyClient(proxyRaw, 15*time.Minute); err == nil {
			clients = append(clients, cl)
		}
	}
	var firstErr, lastErr error
	for _, cl := range clients {
		if ctx.Err() != nil {
			break
		}
		err := downloadAssetOnce(ctx, cl, asset, dest)
		if err == nil {
			return dest, nil
		}
		if firstErr == nil {
			firstErr = err
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = ctx.Err()
	}
	if lastErr == nil {
		lastErr = errors.New("下载更新失败")
	}
	if len(clients) > 1 && firstErr != nil && lastErr != nil && firstErr.Error() != lastErr.Error() {
		return "", fmt.Errorf("%v；本地代理重试失败: %v", firstErr, lastErr)
	}
	return "", lastErr
}

func downloadAssetOnce(ctx context.Context, client *http.Client, asset Asset, dest string) error {
	rawURL := strings.TrimSpace(asset.DownloadURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Vane-Update-Downloader")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("下载更新失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载更新失败: HTTP %d", resp.StatusCode)
	}
	tmp := dest + ".download"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	written, copyErr := io.Copy(out, io.LimitReader(resp.Body, (1<<30)+1))
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("下载更新中断: %w", copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return closeErr
	}
	if written > 1<<30 {
		_ = os.Remove(tmp)
		return errors.New("更新包超过 1GB，已中止")
	}
	if asset.Size > 0 && written != asset.Size {
		_ = os.Remove(tmp)
		return fmt.Errorf("更新包大小不匹配（期望 %d，实际 %d）", asset.Size, written)
	}
	if written == 0 {
		_ = os.Remove(tmp)
		return errors.New("下载的更新包为空")
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
