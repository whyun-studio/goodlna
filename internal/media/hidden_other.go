//go:build !windows

package media

import "io/fs"

// isHidden: dot-files are already skipped by name on Unix.
func isHidden(_ string, _ fs.FileInfo) bool { return false }
