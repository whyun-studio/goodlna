package media

import (
	"io/fs"
	"syscall"
)

// isHidden reports files with the Windows hidden or system attribute.
func isHidden(_ string, info fs.FileInfo) bool {
	d, ok := info.Sys().(*syscall.Win32FileAttributeData)
	if !ok {
		return false
	}
	return d.FileAttributes&(syscall.FILE_ATTRIBUTE_HIDDEN|syscall.FILE_ATTRIBUTE_SYSTEM) != 0
}
