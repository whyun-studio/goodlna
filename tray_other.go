//go:build !windows

package main

import (
	"errors"
	"fmt"
	"os"
)

func runTray([]string) error {
	return errors.New("托盘版本只支持 Windows；请使用命令行版本")
}

func fatalDialog(err error) {
	fmt.Fprintln(os.Stderr, "错误:", err)
	os.Exit(1)
}
