//go:build windows

package main

import (
	"fmt"

	"github.com/whyun-studio/goodlna/internal/i18n"
	"github.com/whyun-studio/goodlna/internal/winui"
)

// mirrorUI shows the screen mirroring PIN in a message box that closes
// itself once pairing finishes.
type mirrorUI struct{}

func (mirrorUI) ShowPIN(phone, pin string) func() {
	return winui.ShowNotice(i18n.T("GooDLNA 屏幕镜像", "GooDLNA screen mirroring"),
		fmt.Sprintf(i18n.T("“%s”请求把屏幕投到这台电脑。\n\n请在手机上输入配对码：\n\n%s",
			"\"%s\" wants to mirror its screen to this PC.\n\nEnter this PIN on the phone:\n\n%s"), phone, pin))
}
