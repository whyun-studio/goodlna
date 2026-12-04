//go:build windows

// Package winui holds the small amount of Windows UI the tray build needs:
// the native folder picker, "start with Windows", opening URLs, message boxes
// and single-instance detection. No WebView, no GUI toolkit.
package winui

import (
	_ "embed"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/whyun-studio/goodlna/internal/i18n"
)

//go:embed icon.ico
var Icon []byte

var (
	kernel32                      = windows.NewLazySystemDLL("kernel32.dll")
	procGetCurrentPackageFullName = kernel32.NewProc("GetCurrentPackageFullName")
)

// Packaged reports whether we run from an MSIX package (Microsoft Store).
func Packaged() bool {
	if procGetCurrentPackageFullName.Find() != nil {
		return false
	}
	var n uint32
	r, _, _ := procGetCurrentPackageFullName.Call(uintptr(unsafe.Pointer(&n)), 0)
	const appmodelErrorNoPackage = 15700
	return r != appmodelErrorNoPackage
}

// OpenURL opens url with the default handler (browser, ms-settings:...).
func OpenURL(url string) error {
	u, err := syscall.UTF16PtrFromString(url)
	if err != nil {
		return err
	}
	verb, _ := syscall.UTF16PtrFromString("open")
	return windows.ShellExecute(0, verb, u, nil, nil, windows.SW_SHOWNORMAL)
}

// MessageBox shows a modal message; error=true uses the error icon.
func MessageBox(title, text string, isError bool) {
	t, _ := syscall.UTF16PtrFromString(title)
	m, _ := syscall.UTF16PtrFromString(text)
	flags := uint32(windows.MB_OK | windows.MB_SETFOREGROUND | windows.MB_TOPMOST)
	if isError {
		flags |= windows.MB_ICONERROR
	} else {
		flags |= windows.MB_ICONINFORMATION
	}
	windows.MessageBox(0, m, t, flags)
}

// Instance is the single-instance lock.
type Instance struct {
	mutex   windows.Handle
	urlFile string
}

// Acquire takes the named lock. If another instance holds it, it returns
// (nil, url) where url is what that instance published (may be empty).
func Acquire(name, urlFile string) (*Instance, string, error) {
	n, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return nil, "", err
	}
	h, err := windows.CreateMutex(nil, false, n)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		if h != 0 {
			windows.CloseHandle(h)
		}
		b, _ := os.ReadFile(urlFile)
		return nil, strings.TrimSpace(string(b)), nil
	}
	if err != nil {
		return nil, "", err
	}
	return &Instance{mutex: h, urlFile: urlFile}, "", nil
}

// Publish records the settings URL so a second launch can open it. The file
// lives in the user's local app data, readable only by this user.
func (i *Instance) Publish(url string) error {
	if err := os.MkdirAll(filepath.Dir(i.urlFile), 0o700); err != nil {
		return err
	}
	return os.WriteFile(i.urlFile, []byte(url), 0o600)
}

func (i *Instance) Release() {
	os.Remove(i.urlFile)
	windows.CloseHandle(i.mutex)
}

// Platform implements settings.Platform.
type Platform struct {
	exe     string
	appName string
}

func NewPlatform(appName string) *Platform {
	exe, _ := os.Executable()
	return &Platform{exe: exe, appName: appName}
}

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`

func (p *Platform) runValue() string { return `"` + p.exe + `" --autostart` }

// Autostart: packaged apps use the manifest StartupTask, which the user
// controls in Settings > Apps > Startup; we cannot read it without WinRT, so
// the page links there instead.
func (p *Platform) Autostart() (enabled, managed bool) {
	if Packaged() {
		return false, true
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false, false
	}
	defer k.Close()
	v, _, err := k.GetStringValue(p.appName)
	return err == nil && strings.EqualFold(v, p.runValue()), false
}

func (p *Platform) SetAutostart(enabled bool) error {
	if Packaged() {
		return errors.New(i18n.T("商店版的开机启动请在 Windows 设置 > 应用 > 启动 中修改", "For the Store version, change startup in Windows Settings > Apps > Startup"))
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if enabled {
		return k.SetStringValue(p.appName, p.runValue())
	}
	if err := k.DeleteValue(p.appName); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

func (p *Platform) OpenStartupSettings() error { return OpenURL("ms-settings:startupapps") }

func (p *Platform) PickFolder(initial string) (string, bool, error) {
	return PickFolder(i18n.T("选择要共享的文件夹", "Choose a folder to share"), initial)
}
