//go:build windows

package i18n

import "golang.org/x/sys/windows"

var procGetUserDefaultUILanguage = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetUserDefaultUILanguage")

// Detect returns the Windows display language: Chinese for any Chinese
// variant, English otherwise.
func Detect() Lang {
	if procGetUserDefaultUILanguage.Find() != nil {
		return Chinese
	}
	id, _, _ := procGetUserDefaultUILanguage.Call()
	const langChinese = 0x04 // PRIMARYLANGID of every zh-* LANGID
	if id&0x3ff == langChinese {
		return Chinese
	}
	return English
}
