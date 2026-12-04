package i18n

import (
	"errors"
	"testing"
)

func TestSetAndT(t *testing.T) {
	defer Set("")
	Set("en")
	if got := T("你好", "hello"); got != "hello" {
		t.Fatalf("en: %q", got)
	}
	if Current().Tag() != "en" {
		t.Fatal(Current().Tag())
	}
	Set("zh-CN")
	if got := F("端口 %d", "port %d", 80); got != "端口 80" {
		t.Fatalf("zh: %q", got)
	}
	base := errors.New("x")
	if err := E("失败: %w", "failed: %w", base); !errors.Is(err, base) {
		t.Fatal("E must wrap")
	}
}

func TestParse(t *testing.T) {
	for in, want := range map[string]bool{"": true, "auto": true, "en": true, "EN-us": true, "zh-CN": true, "zh": true, "fr": false} {
		if Valid(in) != want {
			t.Errorf("Valid(%q) = %v", in, !want)
		}
	}
	for in, want := range map[string]Lang{"zh_CN.UTF-8": Chinese, "zh_TW": Chinese, "en_US.UTF-8": English, "de_DE": English} {
		if got := fromLocale(in); got != want {
			t.Errorf("fromLocale(%q) = %v", in, got)
		}
	}
}
