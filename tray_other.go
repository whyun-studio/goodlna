//go:build !windows

package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/whyun-studio/goodlna/internal/i18n"
)

func runTray([]string) error {
	return errors.New(i18n.T("托盘版本只支持 Windows；请使用命令行版本", "the tray build only runs on Windows; use the command-line build"))
}

func fatalDialog(err error) {
	fmt.Fprintln(os.Stderr, i18n.T("错误:", "Error:"), err)
	os.Exit(1)
}
