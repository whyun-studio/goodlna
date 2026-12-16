package main

import "golang.org/x/sys/windows"

// raisePriority keeps casting smooth on a busy PC: started by Task Scheduler,
// goodlna (and the mpv it starts) would run below normal priority, and any
// busy program could hold both up for seconds. goodlna itself needs little
// CPU. Best effort.
func raisePriority() {
	windows.SetPriorityClass(windows.CurrentProcess(), windows.ABOVE_NORMAL_PRIORITY_CLASS)
}
