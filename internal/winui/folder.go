//go:build windows

package winui

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/whyun-studio/goodlna/internal/i18n"
)

// The folder picker is the Vista+ IFileOpenDialog with FOS_PICKFOLDERS, called
// through raw COM vtables (no cgo).

var (
	ole32                           = windows.NewLazySystemDLL("ole32.dll")
	shell32                         = windows.NewLazySystemDLL("shell32.dll")
	user32                          = windows.NewLazySystemDLL("user32.dll")
	procCoCreateInstance            = ole32.NewProc("CoCreateInstance")
	procCoTaskMemFree               = ole32.NewProc("CoTaskMemFree")
	procSHCreateItemFromParsingName = shell32.NewProc("SHCreateItemFromParsingName")
	procCreateWindowExW             = user32.NewProc("CreateWindowExW")
	procDestroyWindow               = user32.NewProc("DestroyWindow")
	procGetForegroundWindow         = user32.NewProc("GetForegroundWindow")
	procGetWindowThreadProcessId    = user32.NewProc("GetWindowThreadProcessId")
	procAttachThreadInput           = user32.NewProc("AttachThreadInput")
	procSetForegroundWindow         = user32.NewProc("SetForegroundWindow")
	procGetSystemMetrics            = user32.NewProc("GetSystemMetrics")
	kernelGetCurrentThreadId        = kernel32.NewProc("GetCurrentThreadId")
)

var (
	clsidFileOpenDialog = windows.GUID{Data1: 0xDC1C5A9C, Data2: 0xE88A, Data3: 0x4DDE, Data4: [8]byte{0xA5, 0xA1, 0x60, 0xF8, 0x2A, 0x20, 0xAE, 0xF7}}
	iidIFileOpenDialog  = windows.GUID{Data1: 0xD57C7288, Data2: 0xD4AD, Data3: 0x4768, Data4: [8]byte{0xBE, 0x02, 0x9D, 0x96, 0x95, 0x32, 0xD9, 0x60}}
	iidIShellItem       = windows.GUID{Data1: 0x43826D1E, Data2: 0xE718, Data3: 0x42EE, Data4: [8]byte{0xBC, 0x55, 0xA1, 0xE2, 0x61, 0xC3, 0x7B, 0xFE}}
)

// vtable slots
const (
	vtRelease        = 2
	vtShow           = 3
	vtSetOptions     = 9
	vtGetOptions     = 10
	vtSetFolder      = 12
	vtSetTitle       = 17
	vtGetResult      = 20
	vtGetDisplayName = 5 // IShellItem
)

const (
	fosNoChangeDir      = 0x8
	fosPickFolders      = 0x20
	fosForceFileSystem  = 0x40
	fosPathMustExist    = 0x800
	sigdnFileSysPath    = 0x80058000
	hresultCancelled    = 0x800704C7
	clsctxInprocServer  = 1
	coinitApartment     = 0x2
	coinitDisableOle1DD = 0x4
)

type comObject struct{ vtbl *[32]uintptr }

func (o *comObject) call(slot int, args ...uintptr) uintptr {
	r, _, _ := syscall.SyscallN(o.vtbl[slot], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	return r
}

func (o *comObject) release() { o.call(vtRelease) }

func hrError(what string, hr uintptr) error {
	return i18n.E("%s 失败 (HRESULT 0x%08X)", "%s failed (HRESULT 0x%08X)", what, uint32(hr))
}

var pickerMu sync.Mutex

// PickFolder shows the folder picker in front of other windows and blocks
// until the user chooses or cancels.
func PickFolder(title, initial string) (string, bool, error) {
	if !pickerMu.TryLock() {
		return "", false, errors.New(i18n.T("选择文件夹的窗口已经打开了，请先完成或关闭它", "The folder picker is already open; finish or close it first"))
	}
	defer pickerMu.Unlock()

	type result struct {
		path string
		ok   bool
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		// COM apartment + modal loop must stay on one OS thread.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		p, ok, err := pickFolder(title, initial)
		ch <- result{p, ok, err}
	}()
	r := <-ch
	return r.path, r.ok, r.err
}

func pickFolder(title, initial string) (string, bool, error) {
	if err := windows.CoInitializeEx(0, coinitApartment|coinitDisableOle1DD); err != nil {
		return "", false, fmt.Errorf("CoInitializeEx: %w", err)
	}
	defer windows.CoUninitialize()

	var dlg *comObject
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidFileOpenDialog)), 0, clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidIFileOpenDialog)), uintptr(unsafe.Pointer(&dlg)))
	if hr != 0 {
		return "", false, hrError(i18n.T("创建文件夹选择窗口", "creating the folder picker"), hr)
	}
	defer dlg.release()

	var opts uint32
	dlg.call(vtGetOptions, uintptr(unsafe.Pointer(&opts)))
	opts |= fosPickFolders | fosForceFileSystem | fosPathMustExist | fosNoChangeDir
	if hr := dlg.call(vtSetOptions, uintptr(opts)); hr != 0 {
		return "", false, hrError("SetOptions", hr)
	}
	if t, err := syscall.UTF16PtrFromString(title); err == nil {
		dlg.call(vtSetTitle, uintptr(unsafe.Pointer(t)))
	}
	if initial != "" {
		if st, err := os.Stat(initial); err == nil && st.IsDir() {
			if item := shellItem(initial); item != nil {
				dlg.call(vtSetFolder, uintptr(unsafe.Pointer(item)))
				item.release()
			}
		}
	}

	owner := foregroundOwner()
	if owner != 0 {
		defer procDestroyWindow.Call(owner)
	}
	hr = dlg.call(vtShow, owner)
	runtime.KeepAlive(title)
	if uint32(hr) == hresultCancelled {
		return "", false, nil
	}
	if hr != 0 {
		return "", false, hrError(i18n.T("显示文件夹选择窗口", "showing the folder picker"), hr)
	}

	var item *comObject
	if hr := dlg.call(vtGetResult, uintptr(unsafe.Pointer(&item))); hr != 0 {
		return "", false, hrError("GetResult", hr)
	}
	defer item.release()
	var name *uint16
	if hr := item.call(vtGetDisplayName, sigdnFileSysPath, uintptr(unsafe.Pointer(&name))); hr != 0 {
		return "", false, hrError("GetDisplayName", hr)
	}
	defer procCoTaskMemFree.Call(uintptr(unsafe.Pointer(name)))
	return windows.UTF16PtrToString(name), true, nil
}

func shellItem(path string) *comObject {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil
	}
	var item *comObject
	hr, _, _ := procSHCreateItemFromParsingName.Call(uintptr(unsafe.Pointer(p)), 0,
		uintptr(unsafe.Pointer(&iidIShellItem)), uintptr(unsafe.Pointer(&item)))
	if hr != 0 {
		return nil
	}
	return item
}

// foregroundOwner creates an invisible topmost window in the middle of the
// screen and brings it to the foreground, so the dialog opens on top of the
// browser instead of behind it. Windows only lets the foreground thread move
// the focus, so we briefly attach our input queue to the browser's.
func foregroundOwner() uintptr {
	const (
		wsPopup        = 0x80000000
		wsExTopmost    = 0x8
		wsExToolWindow = 0x80
		smCxScreen     = 0
		smCyScreen     = 1
	)
	cls, _ := syscall.UTF16PtrFromString("STATIC")
	cx, _, _ := procGetSystemMetrics.Call(smCxScreen)
	cy, _, _ := procGetSystemMetrics.Call(smCyScreen)
	hwnd, _, _ := procCreateWindowExW.Call(wsExTopmost|wsExToolWindow, uintptr(unsafe.Pointer(cls)), 0,
		wsPopup, cx/2, cy/3, 0, 0, 0, 0, 0, 0)
	if hwnd == 0 {
		return 0
	}
	fg, _, _ := procGetForegroundWindow.Call()
	self, _, _ := kernelGetCurrentThreadId.Call()
	if fg != 0 {
		other, _, _ := procGetWindowThreadProcessId.Call(fg, 0)
		if other != 0 && other != self {
			procAttachThreadInput.Call(self, other, 1)
			procSetForegroundWindow.Call(hwnd)
			procAttachThreadInput.Call(self, other, 0)
			return hwnd
		}
	}
	procSetForegroundWindow.Call(hwnd)
	return hwnd
}
