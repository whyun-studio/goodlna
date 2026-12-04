//go:build windows

package winui

import (
	"errors"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/whyun-studio/goodlna/internal/i18n"
)

// fyne.io/systray quits when its hidden window gets WM_CLOSE. That window
// becomes the foreground window whenever the tray menu is shown and keeps that
// status, so after closing mpv with Alt+F4 the next Alt+F4 (or key repeat)
// lands on it and silently quits goodlna. GuardTrayWindow subclasses the
// window so WM_CLOSE is ignored unless AllowQuit was called first.

var (
	procEnumWindows       = user32.NewProc("EnumWindows")
	procGetClassNameW     = user32.NewProc("GetClassNameW")
	procSetWindowLongPtrW = user32.NewProc("SetWindowLongPtrW")
	procCallWindowProcW   = user32.NewProc("CallWindowProcW")

	quitAllowed atomic.Bool
	origProc    uintptr
	guardProc   = syscall.NewCallback(guardWndProc)
)

const (
	wmClose     = 0x0010
	gwlpWndProc = ^uintptr(3) // -4
)

func guardWndProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	if msg == wmClose && !quitAllowed.Load() {
		return 0
	}
	r, _, _ := procCallWindowProcW.Call(origProc, hwnd, msg, wparam, lparam)
	return r
}

// AllowQuit must be called before systray.Quit (which posts WM_CLOSE).
func AllowQuit() { quitAllowed.Store(true) }

// GuardTrayWindow finds this process's systray window and subclasses it.
// Call it from systray's onReady.
func GuardTrayWindow() error {
	pid := uint32(windows.GetCurrentProcessId())
	var found uintptr
	cb := syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
		var owner uint32
		procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&owner)))
		if owner != pid {
			return 1
		}
		var buf [64]uint16
		n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if windows.UTF16ToString(buf[:n]) == "SystrayClass" {
			found = hwnd
			return 0
		}
		return 1
	})
	procEnumWindows.Call(cb, 0)
	if found == 0 {
		return errors.New(i18n.T("找不到托盘窗口", "tray window not found"))
	}
	prev, _, err := procSetWindowLongPtrW.Call(found, gwlpWndProc, guardProc)
	if prev == 0 {
		return err
	}
	origProc = prev
	return nil
}
