//go:build windows

package winui

import (
	"fmt"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	procFindWindowW  = user32.NewProc("FindWindowW")
	procPostMessageW = user32.NewProc("PostMessageW")

	noticeSeq atomic.Int64
)

// ShowNotice shows a non-blocking, topmost message box. The returned
// function closes it if the user has not already done so.
func ShowNotice(title, text string) (dismiss func()) {
	// A unique title lets us find this box again to close it.
	title = fmt.Sprintf("%s (%d)", title, noticeSeq.Add(1))
	t, _ := syscall.UTF16PtrFromString(title)
	m, _ := syscall.UTF16PtrFromString(text)
	done := make(chan struct{})
	go func() {
		defer close(done)
		windows.MessageBox(0, m, t, windows.MB_OK|windows.MB_ICONINFORMATION|windows.MB_SETFOREGROUND|windows.MB_TOPMOST)
	}()
	var once atomic.Bool
	return func() {
		if !once.CompareAndSwap(false, true) {
			return
		}
		// The box may still be on its way up; retry briefly.
		for range 20 {
			select {
			case <-done:
				return
			default:
			}
			if h, _, _ := procFindWindowW.Call(0, uintptr(unsafe.Pointer(t))); h != 0 {
				procPostMessageW.Call(h, wmClose, 0, 0)
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
}
