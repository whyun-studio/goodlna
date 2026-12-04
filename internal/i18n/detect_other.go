//go:build !windows

package i18n

import "os"

// Detect reads the POSIX locale variables.
func Detect() Lang {
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(k); v != "" && v != "C" && v != "POSIX" {
			return fromLocale(v)
		}
	}
	return English
}
