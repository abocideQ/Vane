package mihomo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// Client talks to the mihomo external-controller RESTful API using the
// per-launch random Bearer secret.
type Client struct {
	Addr   string // host:port
	Secret string
	HTTP   *http.Client
}

// NewClient creates a controller API client.
func NewClient(addr, secret string) *Client {
	return &Client{
		Addr:   addr,
		Secret: secret,
		HTTP: &http.Client{
			Transport: &http.Transport{
				DialContext:     (&net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
				MaxIdleConns:    16,
				IdleConnTimeout: 30 * time.Second,
			},
			Timeout: 10 * time.Second,
		},
	}
}

func (c *Client) baseURL() string {
	addr := c.Addr
	if !strings.HasPrefix(addr, "http://") && !strings.HasPrefix(addr, "https://") {
		addr = "http://" + addr
	}
	return strings.TrimRight(addr, "/")
}

func (c *Client) do(ctx context.Context, method, path string, body any) ([]byte, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL()+path, rdr)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Secret != "" {
		req.Header.Set("Authorization", "Bearer "+c.Secret)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(data))
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return nil, fmt.Errorf("mihomo api %s %s: status %d: %s", method, path, resp.StatusCode, msg)
	}
	return data, nil
}

// Version returns the mihomo kernel version string.
func (c *Client) Version(ctx context.Context) (string, error) {
	data, err := c.do(ctx, http.MethodGet, "/version", nil)
	if err != nil {
		return "", err
	}
	var v struct {
		Version string `json:"version"`
		Meta    bool   `json:"meta"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return "", err
	}
	return v.Version, nil
}

// Healthy reports whether the controller API answers.
func (c *Client) Healthy(ctx context.Context) bool {
	_, err := c.Version(ctx)
	return err == nil
}

// ProxyInfo describes a proxy or proxy group.
type ProxyInfo struct {
	Name    string         `json:"name"`
	Type    string         `json:"type"`
	Now     string         `json:"now,omitempty"`
	All     []string       `json:"all,omitempty"`
	Alive   bool           `json:"alive,omitempty"`
	History []DelayHistory `json:"history,omitempty"`
}

// DelayHistory is a single delay test record.
type DelayHistory struct {
	Time  string `json:"time"`
	Delay int    `json:"delay"`
}

// GetProxies lists all proxies and groups.
func (c *Client) GetProxies(ctx context.Context) (map[string]ProxyInfo, error) {
	data, err := c.do(ctx, http.MethodGet, "/proxies", nil)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Proxies map[string]ProxyInfo `json:"proxies"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, err
	}
	return resp.Proxies, nil
}

// GetProxy returns one proxy or group.
func (c *Client) GetProxy(ctx context.Context, name string) (ProxyInfo, error) {
	data, err := c.do(ctx, http.MethodGet, "/proxies/"+url.PathEscape(name), nil)
	if err != nil {
		return ProxyInfo{}, err
	}
	var info ProxyInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return ProxyInfo{}, err
	}
	return info, nil
}

// SelectProxy selects a member inside a proxy group (PUT /proxies/{group}).
func (c *Client) SelectProxy(ctx context.Context, group, name string) error {
	_, err := c.do(ctx, http.MethodPut, "/proxies/"+url.PathEscape(group), map[string]string{"name": name})
	return err
}

// ConnectionMetadata is the metadata block of an active connection.
type ConnectionMetadata struct {
	Network         string `json:"network"`
	Type            string `json:"type"`
	Host            string `json:"host"`
	DestinationIP   string `json:"destinationIP"`
	SourceIP        string `json:"sourceIP"`
	SourcePort      string `json:"sourcePort"`
	DestinationPort string `json:"destinationPort"`
	Process         string `json:"process"`
	ProcessPath     string `json:"processPath"`
	Rule            string `json:"rule"`
	RulePayload     string `json:"rulePayload"`
}

// Connection is one active mihomo connection.
type Connection struct {
	ID          string             `json:"id"`
	Metadata    ConnectionMetadata `json:"metadata"`
	Upload      int64              `json:"upload"`
	Download    int64              `json:"download"`
	Start       string             `json:"start"`
	Chains      []string           `json:"chains"`
	Rule        string             `json:"rule"`
	RulePayload string             `json:"rulePayload"`
}

// ProcessName returns the best available process identifier for a connection.
func (c Connection) ProcessName() string {
	if strings.TrimSpace(c.Metadata.Process) != "" {
		return c.Metadata.Process
	}
	return c.Metadata.ProcessPath
}

// Host returns the connection's target host (domain or IP).
func (c Connection) Host() string {
	if c.Metadata.Host != "" {
		return c.Metadata.Host
	}
	return c.Metadata.DestinationIP
}

// ConnectionsSnapshot is the GET /connections payload.
type ConnectionsSnapshot struct {
	DownloadTotal int64        `json:"downloadTotal"`
	UploadTotal   int64        `json:"uploadTotal"`
	Connections   []Connection `json:"connections"`
}

// GetConnections lists active connections.
func (c *Client) GetConnections(ctx context.Context) (*ConnectionsSnapshot, error) {
	data, err := c.do(ctx, http.MethodGet, "/connections", nil)
	if err != nil {
		return nil, err
	}
	var snap ConnectionsSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return nil, err
	}
	return &snap, nil
}

// CloseConnection terminates one active connection.
func (c *Client) CloseConnection(ctx context.Context, id string) error {
	_, err := c.do(ctx, http.MethodDelete, "/connections/"+url.PathEscape(id), nil)
	return err
}

// CloseAllConnections terminates every active connection.
func (c *Client) CloseAllConnections(ctx context.Context) error {
	_, err := c.do(ctx, http.MethodDelete, "/connections", nil)
	return err
}

// ProxyDelay measures delay for one proxy using mihomo.
func (c *Client) ProxyDelay(ctx context.Context, name, testURL string, timeoutMS int) (int, error) {
	if testURL == "" {
		testURL = "https://www.gstatic.com/generate_204"
	}
	if timeoutMS <= 0 {
		timeoutMS = 5000
	}
	q := url.Values{}
	q.Set("url", testURL)
	q.Set("timeout", strconv.Itoa(timeoutMS))
	data, err := c.do(ctx, http.MethodGet, "/proxies/"+url.PathEscape(name)+"/delay?"+q.Encode(), nil)
	if err != nil {
		return 0, err
	}
	var resp struct {
		Delay int `json:"delay"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return 0, err
	}
	return resp.Delay, nil
}

// ReloadConfig asks mihomo to hot-reload a configuration file
// (PUT /configs?force=true). Never used for three-way mode switching.
func (c *Client) ReloadConfig(ctx context.Context, path string) error {
	_, err := c.do(ctx, http.MethodPut, "/configs?force=true", map[string]string{"path": path})
	return err
}

// Traffic is one sample from the /traffic websocket.
type Traffic struct {
	Up   int64 `json:"up"`
	Down int64 `json:"down"`
}

// WatchTraffic streams traffic samples until ctx is cancelled, reconnecting on
// failures. Samples are delivered to onSample.
func (c *Client) WatchTraffic(ctx context.Context, onSample func(Traffic)) {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		err := c.watchTrafficOnce(ctx, onSample)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 5*time.Second {
				backoff += time.Second
			}
		} else {
			backoff = time.Second
		}
	}
}

func (c *Client) watchTrafficOnce(ctx context.Context, onSample func(Traffic)) error {
	wsURL := c.baseURL()
	if strings.HasPrefix(wsURL, "http://") {
		wsURL = "ws://" + strings.TrimPrefix(wsURL, "http://")
	} else if strings.HasPrefix(wsURL, "https://") {
		wsURL = "wss://" + strings.TrimPrefix(wsURL, "https://")
	}
	wsURL += "/traffic"
	header := http.Header{}
	if c.Secret != "" {
		header.Set("Authorization", "Bearer "+c.Secret)
	}
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, resp, err := dialer.DialContext(ctx, wsURL, header)
	if err != nil {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		return err
	}
	defer conn.Close()
	// Close the socket when ctx is cancelled.
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		var t Traffic
		if err := json.Unmarshal(data, &t); err == nil {
			onSample(t)
		}
	}
}

// ErrNotRunning is returned when the mihomo process is not running.
var ErrNotRunning = errors.New("mihomo is not running")
