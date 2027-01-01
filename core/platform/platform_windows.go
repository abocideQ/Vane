//go:build windows

package platform

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func newPlatform() Platform { return windowsPlatform{} }

type windowsPlatform struct{}

func (windowsPlatform) Name() string { return "windows" }

// HideConsole hides the console window of a child process on Windows and
// prevents Windows from allocating a new console for CUI children (e.g. mihomo).
func HideConsole(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW
}

const (
	inetSettingsKey = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`
	defaultOverride = "localhost;127.*;10.*;172.16.*;172.17.*;172.18.*;172.19.*;172.2*;172.30.*;172.31.*;192.168.*;100.64.*;<local>"
)

var (
	wininetDLL            = syscall.NewLazyDLL("wininet.dll")
	procInternetSetOption = wininetDLL.NewProc("InternetSetOptionW")
)

const (
	internetOptionRefresh         = 37
	internetOptionSettingsChanged = 39
)

func notifyWinInet() {
	_, _, _ = procInternetSetOption.Call(0, internetOptionSettingsChanged, 0, 0)
	_, _, _ = procInternetSetOption.Call(0, internetOptionRefresh, 0, 0)
}

func (windowsPlatform) GetSystemProxy() (SystemProxyState, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, inetSettingsKey, registry.QUERY_VALUE)
	if err != nil {
		return SystemProxyState{}, fmt.Errorf("open internet settings: %w", err)
	}
	defer k.Close()
	raw := map[string]string{}
	// ProxyEnable (DWORD)
	if v, _, err := k.GetIntegerValue("ProxyEnable"); err == nil {
		raw["ProxyEnable"] = fmt.Sprintf("%d", v)
	} else if errors.Is(err, registry.ErrNotExist) {
		raw["ProxyEnable"] = AbsentMarker
	} else {
		return SystemProxyState{}, err
	}
	for _, name := range []string{"ProxyServer", "ProxyOverride", "AutoConfigURL"} {
		if v, _, err := k.GetStringValue(name); err == nil {
			raw[name] = v
		} else if errors.Is(err, registry.ErrNotExist) {
			raw[name] = AbsentMarker
		} else {
			return SystemProxyState{}, err
		}
	}
	return SystemProxyState{Backend: "windows", Raw: raw}, nil
}

func (windowsPlatform) SetSystemProxy(addr string) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, inetSettingsKey, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open internet settings for write: %w", err)
	}
	defer k.Close()
	if err := k.SetDWordValue("ProxyEnable", 1); err != nil {
		return err
	}
	if err := k.SetStringValue("ProxyServer", addr); err != nil {
		return err
	}
	if err := k.SetStringValue("ProxyOverride", defaultOverride); err != nil {
		return err
	}
	notifyWinInet()
	return nil
}

func (windowsPlatform) RestoreSystemProxy(state SystemProxyState) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, inetSettingsKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open internet settings for restore: %w", err)
	}
	defer k.Close()
	var firstErr error
	for name, raw := range state.Raw {
		if raw == AbsentMarker {
			if err := k.DeleteValue(name); err != nil && !errors.Is(err, registry.ErrNotExist) && firstErr == nil {
				firstErr = err
			}
			continue
		}
		if name == "ProxyEnable" {
			var v uint32
			_, _ = fmt.Sscanf(raw, "%d", &v)
			if err := k.SetDWordValue(name, v); err != nil && firstErr == nil {
				firstErr = err
			}
			continue
		}
		if err := k.SetStringValue(name, raw); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	notifyWinInet()
	return firstErr
}

func (windowsPlatform) ClearSystemProxy() error {
	k, err := registry.OpenKey(registry.CURRENT_USER, inetSettingsKey, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open internet settings for clear: %w", err)
	}
	defer k.Close()
	if err := k.SetDWordValue("ProxyEnable", 0); err != nil {
		return err
	}
	notifyWinInet()
	return nil
}

func (windowsPlatform) IsElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

func (windowsPlatform) CheckTunPrivilege(binPath string) (bool, string) {
	if windows.GetCurrentProcessToken().IsElevated() {
		return true, "administrator"
	}
	return false, "TUN 模式需要管理员权限：请点击“以管理员身份重启”后再开启"
}

func (windowsPlatform) GrantTunPrivilege(binPath string) error {
	return errors.New("Windows 下 TUN 需要以管理员身份运行 Vane，请使用“以管理员身份重启”")
}

func (windowsPlatform) RequestElevation() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	verbPtr, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	exePtr, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	var argsPtr *uint16
	if args := elevationArgs(); len(args) > 0 {
		escaped := make([]string, 0, len(args))
		for _, a := range args {
			escaped = append(escaped, syscall.EscapeArg(a))
		}
		argsPtr, err = windows.UTF16PtrFromString(strings.Join(escaped, " "))
		if err != nil {
			return err
		}
	}
	var dirPtr *uint16
	if cwd, err := os.Getwd(); err == nil && cwd != "" {
		dirPtr, _ = windows.UTF16PtrFromString(cwd)
	}
	return windows.ShellExecute(0, verbPtr, exePtr, argsPtr, dirPtr, windows.SW_SHOWNORMAL)
}

const runKeyPath = `Software\Microsoft\Windows\CurrentVersion\Run`

func (windowsPlatform) SetAutoStart(enabled bool, exePath string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if !enabled {
		if err := k.DeleteValue("Vane"); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return err
		}
		return nil
	}
	return k.SetStringValue("Vane", `"`+exePath+`"`)
}

func (windowsPlatform) IsAutoStart(exePath string) bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetStringValue("Vane")
	if err != nil {
		return false
	}
	return strings.EqualFold(strings.Trim(v, `"`), strings.Trim(exePath, `"`))
}

var (
	psapiDLL            = syscall.NewLazyDLL("psapi.dll")
	procEmptyWorkingSet = psapiDLL.NewProc("EmptyWorkingSet")
)

func openURL(rawURL string) error {
	u := strings.TrimSpace(rawURL)
	if !strings.HasPrefix(strings.ToLower(u), "http://") && !strings.HasPrefix(strings.ToLower(u), "https://") {
		return errors.New("only http(s) URLs are allowed")
	}
	cmd := exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	HideConsole(cmd)
	return cmd.Start()
}

func revealPath(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("path is empty")
	}
	if _, err := os.Stat(path); err != nil {
		return err
	}
	return exec.Command("explorer", "/select,", path).Start()
}

func trimWorkingSet() {
	if procEmptyWorkingSet.Find() != nil {
		return
	}
	if h, err := windows.GetCurrentProcess(); err == nil {
		_, _, _ = procEmptyWorkingSet.Call(uintptr(h))
	}
}

// ensure unsafe is referenced for older x/sys versions
var _ = unsafe.Pointer(nil)
