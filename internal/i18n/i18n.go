// Package i18n picks between the Chinese and English text of user-facing
// strings. Strings are written inline as pairs, T("中文", "English"), so the
// two versions sit next to each other and cannot drift apart.
//
// The language is process-wide: Set it from the config ("" or "auto" follows
// the OS UI language) before producing any text.
package i18n

import (
	"fmt"
	"strings"
	"sync/atomic"
)

// Lang is a supported UI language.
type Lang int32

const (
	Chinese Lang = iota
	English
)

// Tag is the value used in HTML and the config: "zh-CN" or "en".
func (l Lang) Tag() string {
	if l == English {
		return "en"
	}
	return "zh-CN"
}

var current atomic.Int32 // Lang

func init() { current.Store(int32(Detect())) }

// Parse maps a config value to a language; ok is false for "" / "auto" and
// unknown values, meaning "follow the system".
func Parse(s string) (l Lang, ok bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	switch {
	case s == "en" || strings.HasPrefix(s, "en-"):
		return English, true
	case s == "zh" || strings.HasPrefix(s, "zh-"):
		return Chinese, true
	}
	return Chinese, false
}

// Valid reports whether s is an accepted config value.
func Valid(s string) bool {
	if _, ok := Parse(s); ok {
		return true
	}
	s = strings.ToLower(strings.TrimSpace(s))
	return s == "" || s == "auto"
}

// Set selects the language from a config value ("" or "auto": the system's).
func Set(s string) {
	l, ok := Parse(s)
	if !ok {
		l = Detect()
	}
	current.Store(int32(l))
}

// Current is the selected language.
func Current() Lang { return Lang(current.Load()) }

// T returns the text for the current language.
func T(zh, en string) string {
	if Current() == English {
		return en
	}
	return zh
}

// F is fmt.Sprintf on T(zh, en).
func F(zh, en string, a ...any) string { return fmt.Sprintf(T(zh, en), a...) }

// E is fmt.Errorf on T(zh, en); %w works.
func E(zh, en string, a ...any) error { return fmt.Errorf(T(zh, en), a...) }

// fromLocale maps an OS locale name (zh_CN.UTF-8, en-US, zh-Hant-TW...) to a
// language: Chinese for any Chinese locale, English otherwise.
func fromLocale(name string) Lang {
	if l, ok := Parse(strings.ReplaceAll(name, "_", "-")); ok {
		return l
	}
	return English
}
