package main

import "syscall"

// setupConsole switches the console to UTF-8 so Chinese log lines and file
// names are not garbled on code page 936 consoles.
func setupConsole() {
	k := syscall.NewLazyDLL("kernel32.dll")
	k.NewProc("SetConsoleOutputCP").Call(65001)
	k.NewProc("SetConsoleCP").Call(65001)
}
