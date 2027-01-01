//go:build linux

package platform

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
)

func newPlatform() Platform { return linuxPlatform{} }

type linuxPlatform struct{}

func (linuxPlatform) Name() string { return "linux" }

// HideConsole is a no-op on Linux.
func HideConsole(cmd *exec.Cmd) {}

func openURL(rawURL string) error {
	u := strings.TrimSpace(rawURL)
	if !strings.HasPrefix(strings.ToLower(u), "http://") && !strings.HasPrefix(strings.ToLower(u), "https://") {
		return errors.New("only http(s) URLs are allowed")
	}
	if _, err := exec.LookPath("xdg-open"); err != nil {
		return errors.New("xdg-open not found; cannot open browser automatically")
	}
	return exec.Command("xdg-open", u).Start()
}

func revealPath(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("path is empty")
	}
	if _, err := os.Stat(path); err != nil {
		return err
	}
	if _, err := exec.LookPath("xdg-open"); err != nil {
		return errors.New("xdg-open not found; cannot open file manager automatically")
	}
	return exec.Command("xdg-open", filepath.Dir(path)).Start()
}

func trimWorkingSet() {
	// best-effort: advise the kernel to reclaim pages (madvise MADV_DONTNEED)
	runtime.GC()
	debug.FreeOSMemory()
}

func (linuxPlatform) IsElevated() bool { return os.Geteuid() == 0 }

func (linuxPlatform) CheckTunPrivilege(binPath string) (bool, string) {
	if os.Geteuid() == 0 {
		return true, "root"
	}
	if strings.TrimSpace(binPath) == "" {
		return false, "未找到 mihomo 内核路径"
	}
	out, err := exec.Command("getcap", binPath).CombinedOutput()
	if err != nil {
		return false, "未授予 TUN 能力：请点击“一键授予 TUN 权限”(pkexec setcap)"
	}
	s := strings.ToLower(string(out))
	if strings.Contains(s, "cap_net_admin") && strings.Contains(s, "cap_net_bind_service") {
		return true, "cap_net_admin,cap_net_bind_service"
	}
	return false, "未授予 TUN 能力：请点击“一键授予 TUN 权限”"
}

func (linuxPlatform) GrantTunPrivilege(binPath string) error {
	binPath = strings.TrimSpace(binPath)
	if binPath == "" {
		return errors.New("mihomo binary path is empty")
	}
	if os.Geteuid() == 0 {
		return exec.Command("setcap", "cap_net_admin,cap_net_bind_service=+ep", binPath).Run()
	}
	if _, err := exec.LookPath("pkexec"); err != nil {
		return errors.New("pkexec not found; run as root: setcap cap_net_admin,cap_net_bind_service=+ep " + binPath)
	}
	cmd := exec.Command("pkexec", "setcap", "cap_net_admin,cap_net_bind_service=+ep", binPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("pkexec setcap failed: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (linuxPlatform) RequestElevation() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	args := append([]string{exe}, elevationArgs()...)
	cmd := exec.Command("pkexec", args...)
	return cmd.Start()
}

func (linuxPlatform) SetAutoStart(enabled bool, exePath string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(home, ".config", "autostart")
	file := filepath.Join(dir, "vane.desktop")
	if !enabled {
		if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	content := "[Desktop Entry]\nType=Application\nName=Vane\nComment=Vane minimal smart proxy\nExec=\"" + exePath + "\"\nX-GNOME-Autostart-enabled=true\n"
	return os.WriteFile(file, []byte(content), 0o644)
}

func (linuxPlatform) IsAutoStart(exePath string) bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	b, err := os.ReadFile(filepath.Join(home, ".config", "autostart", "vane.desktop"))
	if err != nil {
		return false
	}
	return strings.Contains(string(b), exePath)
}
