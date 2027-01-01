package mihomo

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"vane/core/platform"
)

// Status describes the sidecar mihomo process.
type Status struct {
	Running   bool      `json:"running"`
	Healthy   bool      `json:"healthy"`
	PID       int       `json:"pid"`
	BinPath   string    `json:"binPath"`
	Version   string    `json:"version,omitempty"`
	LastError string    `json:"lastError,omitempty"`
	StartedAt time.Time `json:"startedAt,omitempty"`
}

// Manager owns the official mihomo sidecar process lifecycle.
type Manager struct {
	mu             sync.Mutex
	binPath        string
	workDir        string
	configPath     string
	controllerAddr string
	secret         string
	client         *Client

	cmd       *exec.Cmd
	running   bool
	stopping  bool
	lastErr   string
	version   string
	startedAt time.Time
	waitCh    chan struct{}
	logger    func(line string)
	onExit    func()
}

// NewManager creates a sidecar manager. configPath is the generated runtime.yaml.
func NewManager(binPath, workDir, configPath, controllerAddr, secret string) *Manager {
	return &Manager{
		binPath:        binPath,
		workDir:        workDir,
		configPath:     configPath,
		controllerAddr: controllerAddr,
		secret:         secret,
		client:         NewClient(controllerAddr, secret),
	}
}

// Client returns the controller API client.
func (m *Manager) Client() *Client { return m.client }

// ConfigPath returns the runtime.yaml path.
func (m *Manager) ConfigPath() string { return m.configPath }

// BinPath returns the configured mihomo binary path.
func (m *Manager) BinPath() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.binPath
}

// SetLogger installs a line-oriented log sink (mihomo stdout/stderr).
func (m *Manager) SetLogger(fn func(line string)) {
	m.mu.Lock()
	m.logger = fn
	m.mu.Unlock()
}

// SetOnExit installs a callback invoked when the sidecar exits unexpectedly.
func (m *Manager) SetOnExit(fn func()) {
	m.mu.Lock()
	m.onExit = fn
	m.mu.Unlock()
}

func (m *Manager) logLine(line string) {
	m.mu.Lock()
	fn := m.logger
	m.mu.Unlock()
	if fn != nil {
		fn(line)
	}
}

// Start launches mihomo with the generated config and waits until the
// controller API is healthy.
func (m *Manager) Start(ctx context.Context) error {
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return nil
	}
	if _, err := os.Stat(m.binPath); err != nil {
		m.lastErr = fmt.Sprintf("mihomo binary not found: %s", m.binPath)
		m.mu.Unlock()
		return errors.New(m.lastErr)
	}
	if err := os.MkdirAll(m.workDir, 0o755); err != nil {
		m.lastErr = err.Error()
		m.mu.Unlock()
		return err
	}
	cmd := exec.Command(m.binPath, "-d", m.workDir, "-f", m.configPath)
	platform.HideConsole(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		m.lastErr = err.Error()
		m.mu.Unlock()
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		m.lastErr = err.Error()
		m.mu.Unlock()
		return err
	}
	if err := cmd.Start(); err != nil {
		m.lastErr = fmt.Sprintf("start mihomo: %v", err)
		m.mu.Unlock()
		return errors.New(m.lastErr)
	}
	waitCh := make(chan struct{})
	m.cmd = cmd
	m.waitCh = waitCh
	m.running = true
	m.stopping = false
	m.lastErr = ""
	m.version = ""
	m.startedAt = time.Now()
	m.mu.Unlock()

	go m.pump(stdout, "mihomo")
	go m.pump(stderr, "mihomo")
	go func(c *exec.Cmd, ch chan struct{}) {
		err := c.Wait()
		m.mu.Lock()
		intentional := m.stopping
		var onExit func()
		current := m.cmd == c
		if current {
			m.running = false
			m.cmd = nil
			m.version = ""
			if !intentional {
				if err != nil {
					m.lastErr = fmt.Sprintf("mihomo exited: %v", err)
				} else {
					m.lastErr = "mihomo exited unexpectedly"
				}
				onExit = m.onExit
			}
		}
		m.stopping = false
		close(ch)
		m.mu.Unlock()
		if current && !intentional {
			if err != nil {
				m.logLine("[vane] mihomo process exited unexpectedly: " + err.Error())
			} else {
				m.logLine("[vane] mihomo process exited unexpectedly")
			}
			if onExit != nil {
				onExit()
			}
		} else if intentional {
			m.logLine("[vane] mihomo process stopped")
		}
	}(cmd, waitCh)

	// Wait for API health.
	deadline := time.Now().Add(20 * time.Second)
	for {
		if ctx.Err() != nil {
			_ = m.Stop()
			return ctx.Err()
		}
		if !m.IsRunning() {
			m.mu.Lock()
			le := m.lastErr
			m.mu.Unlock()
			if le == "" {
				le = "mihomo exited during startup"
			}
			return errors.New(le)
		}
		hctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		ver, err := m.client.Version(hctx)
		cancel()
		if err == nil {
			m.mu.Lock()
			m.version = ver
			m.mu.Unlock()
			m.logLine("[vane] mihomo is ready: " + ver)
			return nil
		}
		if time.Now().After(deadline) {
			_ = m.Stop()
			err := fmt.Errorf("mihomo controller did not become healthy: %v", err)
			m.mu.Lock()
			m.lastErr = err.Error()
			m.mu.Unlock()
			return err
		}
		select {
		case <-ctx.Done():
			_ = m.Stop()
			return ctx.Err()
		case <-time.After(120 * time.Millisecond):
		}
	}
}

func (m *Manager) pump(r io.Reader, prefix string) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		m.logLine(sc.Text())
	}
}

// Stop terminates the mihomo sidecar and waits for it to exit.
func (m *Manager) Stop() error {
	m.mu.Lock()
	cmd := m.cmd
	waitCh := m.waitCh
	if !m.running || cmd == nil {
		m.mu.Unlock()
		return nil
	}
	m.stopping = true
	m.mu.Unlock()
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	select {
	case <-waitCh:
	case <-time.After(5 * time.Second):
		return errors.New("timed out waiting for mihomo to stop")
	}
	return nil
}

// Restart stops and starts the sidecar.
func (m *Manager) Restart(ctx context.Context) error {
	if err := m.Stop(); err != nil {
		return err
	}
	return m.Start(ctx)
}

// IsRunning reports whether the process is currently alive.
func (m *Manager) IsRunning() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.running
}

// Status returns a snapshot of the process state, including a live health probe.
func (m *Manager) Status(ctx context.Context) Status {
	m.mu.Lock()
	st := Status{
		Running:   m.running,
		BinPath:   m.binPath,
		Version:   m.version,
		LastError: m.lastErr,
		StartedAt: m.startedAt,
	}
	if m.cmd != nil && m.cmd.Process != nil {
		st.PID = m.cmd.Process.Pid
	}
	m.mu.Unlock()
	if st.Running {
		hctx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
		ok := m.client.Healthy(hctx)
		cancel()
		st.Healthy = ok
	}
	return st
}

// Reload asks the running mihomo to hot-load its configuration file.
func (m *Manager) Reload(ctx context.Context) error {
	if !m.IsRunning() {
		return ErrNotRunning
	}
	return m.client.ReloadConfig(ctx, m.configPath)
}

// CheckConfig validates a candidate config file with the sidecar binary using
// `mihomo -t` without touching the running process.
func (m *Manager) CheckConfig(ctx context.Context, configPath string) error {
	m.mu.Lock()
	bin := m.binPath
	work := m.workDir
	m.mu.Unlock()
	return CheckConfigFile(ctx, bin, work, configPath)
}

func copyGeoIfMissing(destDir, srcDir, destName string, sourceNames ...string) {
	dest := filepath.Join(destDir, destName)
	if st, err := os.Stat(dest); err == nil && st.Size() > 0 {
		return
	}
	for _, name := range sourceNames {
		src := filepath.Join(srcDir, name)
		st, err := os.Stat(src)
		if err != nil || st.IsDir() || st.Size() == 0 {
			continue
		}
		data, err := os.ReadFile(src)
		if err != nil {
			continue
		}
		if err := os.WriteFile(dest, data, 0o644); err == nil {
			return
		}
	}
}

func ensureGeoDataForCheck(workDir, binPath string) {
	binDir := filepath.Dir(binPath)
	dirs := []string{workDir, filepath.Join(binDir, "geo"), binDir}
	targets := []struct {
		dest    string
		sources []string
	}{
		{"GeoSite.dat", []string{"geosite.dat", "GeoSite.dat"}},
		{"GeoIP.dat", []string{"geoip.dat", "GeoIP.dat"}},
		{"Country.mmdb", []string{"country.mmdb", "Country.mmdb"}},
	}
	for _, t := range targets {
		for _, dir := range dirs {
			if dir == workDir {
				if st, err := os.Stat(filepath.Join(workDir, t.dest)); err == nil && st.Size() > 0 {
					break
				}
				continue
			}
			copyGeoIfMissing(workDir, dir, t.dest, t.sources...)
			if st, err := os.Stat(filepath.Join(workDir, t.dest)); err == nil && st.Size() > 0 {
				break
			}
		}
	}
}

// CheckConfigFile validates configPath with `binPath -t -d workDir -f path`.
func CheckConfigFile(ctx context.Context, binPath, workDir, configPath string) error {
	if st, err := os.Stat(binPath); err != nil || st.IsDir() {
		return fmt.Errorf("mihomo binary not found: %s", binPath)
	}
	_ = os.MkdirAll(workDir, 0o755)
	ensureGeoDataForCheck(workDir, binPath)
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, binPath, "-t", "-d", workDir, "-f", configPath)
	platform.HideConsole(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 600 {
			msg = msg[len(msg)-600:]
		}
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("配置校验失败: %s", msg)
	}
	return nil
}

// CheckBinary verifies that binPath is a runnable mihomo executable.
func CheckBinary(ctx context.Context, binPath string) error {
	binPath = strings.TrimSpace(binPath)
	if binPath == "" {
		return errors.New("内核路径不能为空")
	}
	if st, err := os.Stat(binPath); err != nil || st.IsDir() {
		return fmt.Errorf("内核文件不存在: %s", binPath)
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, binPath, "-v")
	platform.HideConsole(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 300 {
			msg = msg[:300]
		}
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("内核不可用: %s", msg)
	}
	return nil
}
