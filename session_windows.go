package main

import (
	"os"
	"syscall"
	"unsafe"
)

// inServiceSession reports whether we run in session 0 (Windows services,
// SSH logins, scheduled tasks "run whether user is logged on or not"). Windows
// started there never appear on the user's desktop, so mpv would play
// invisibly or fail to create its window.
func inServiceSession() bool {
	var session uint32
	proc := syscall.NewLazyDLL("kernel32.dll").NewProc("ProcessIdToSessionId")
	r, _, _ := proc.Call(uintptr(os.Getpid()), uintptr(unsafe.Pointer(&session)))
	return r != 0 && session == 0
}
