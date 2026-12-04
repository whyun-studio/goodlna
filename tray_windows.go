//go:build windows

package main

import (
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"fyne.io/systray"

	"github.com/whyun-studio/goodlna/internal/app"
	"github.com/whyun-studio/goodlna/internal/config"
	"github.com/whyun-studio/goodlna/internal/settings"
	"github.com/whyun-studio/goodlna/internal/state"
	"github.com/whyun-studio/goodlna/internal/winui"
)

const appName = "goodlna"

// trayPaths: config roams with the user (%APPDATA%), the log and the
// settings-URL handoff file stay on this machine (%LOCALAPPDATA%).
func trayPaths() (cfgPath, logPath, urlFile string) {
	roaming, err := os.UserConfigDir()
	if err != nil {
		roaming = "."
	}
	local := os.Getenv("LOCALAPPDATA")
	if local == "" {
		local = roaming
	}
	return filepath.Join(roaming, appName, "goodlna.toml"),
		filepath.Join(local, appName, "goodlna.log"),
		filepath.Join(local, appName, "settings-url")
}

func runTray(args []string) error {
	fs := flag.NewFlagSet(appName, flag.ContinueOnError)
	autostart := fs.Bool("autostart", false, "launched at login: do not open the settings page")
	verbose := fs.Bool("v", false, "debug log")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfgPath, logPath, urlFile := trayPaths()

	inst, url, err := winui.Acquire(`Local\goodlna-tray`, urlFile)
	if err != nil {
		return err
	}
	if inst == nil {
		// Already running: a second launch (Start menu, double click) means
		// "show me the settings".
		if url != "" && !*autostart {
			return winui.OpenURL(url)
		}
		if !*autostart {
			winui.MessageBox("GooDLNA", "GooDLNA 已经在运行了。点击任务栏通知区域的 GooDLNA 图标打开设置。", false)
		}
		return nil
	}
	defer inst.Release()

	logs := app.NewLogBuffer(1000)
	log, closer, err := app.NewFileLogger(logPath, logs, *verbose)
	if err != nil {
		return fmt.Errorf("无法创建日志文件: %w", err)
	}
	defer closer.Close()
	log.Info("GooDLNA 启动", "version", version, "config", cfgPath)

	cfg, found, err := config.Load(cfgPath)
	if err != nil {
		return fmt.Errorf("配置文件有错误，请修改或删除后重试：\n%s\n\n%w", cfgPath, err)
	}
	if !found {
		// First run: phone-to-PC casting is what most people want; the media
		// server waits until a folder is added.
		cfg.Renderer.Enabled = true
		if err := config.Save(cfgPath, cfg); err != nil {
			log.Warn("无法保存配置", "err", err)
		}
	}

	svc := app.New(app.Options{
		Version: version, StatePath: state.DefaultPath(), Log: log,
		Strict: false, ServiceSession: inServiceSession(),
	})
	defer svc.Stop()
	ctl := settings.NewController(cfgPath, cfg, svc)
	startErr := ctl.Start() // logged by the service, shown on the page

	platform := winui.NewPlatform(appName)
	t := &tray{ctl: ctl, platform: platform, log: log}
	srv := settings.NewServer(settings.Options{
		Controller: ctl, Logs: logs, Platform: platform, Version: version,
		LogPath: logPath, OnQuit: quitTray, Log: log,
	})
	if err := srv.Listen(); err != nil {
		return fmt.Errorf("无法启动设置页: %w", err)
	}
	t.url = srv.URL()
	if err := inst.Publish(t.url); err != nil {
		log.Warn("无法写入设置页地址", "err", err)
	}
	log.Info("设置页已就绪", "addr", "127.0.0.1")

	if !*autostart && (!found || startErr != nil) {
		t.openSettings()
	}
	systray.Run(t.onReady, func() { log.Info("正在退出…") })
	return nil
}

// quitTray is the only way goodlna quits on purpose (menu or settings page);
// any other WM_CLOSE to the tray window is ignored, see winui.GuardTrayWindow.
func quitTray() {
	winui.AllowQuit()
	systray.Quit()
}

func fatalDialog(err error) {
	winui.MessageBox("GooDLNA", "GooDLNA 无法启动：\n\n"+err.Error(), true)
	os.Exit(1)
}

type tray struct {
	ctl      *settings.Controller
	platform *winui.Platform
	log      *slog.Logger
	url      string

	status, server, renderer, autostart *systray.MenuItem
}

func (t *tray) openSettings() {
	if err := winui.OpenURL(t.url); err != nil {
		t.log.Error("无法打开浏览器", "err", err)
	}
}

func (t *tray) onReady() {
	if err := winui.GuardTrayWindow(); err != nil {
		t.log.Warn("无法保护托盘窗口，Alt+F4 可能会退出 GooDLNA", "err", err)
	}
	systray.SetIcon(winui.Icon)
	systray.SetTooltip("GooDLNA")
	// Left click opens the page; right click shows the menu. Callbacks run on
	// the window thread, so hand off to a goroutine.
	systray.SetOnTapped(func() { go t.openSettings() })

	t.status = systray.AddMenuItem("GooDLNA", "")
	t.status.Disable()
	open := systray.AddMenuItem("打开设置", "在浏览器中打开设置页")
	systray.AddSeparator()
	cfg := t.ctl.Config()
	t.server = systray.AddMenuItemCheckbox("媒体库共享", "让电视、手机浏览本机共享的文件夹", cfg.MediaServer)
	t.renderer = systray.AddMenuItemCheckbox("投屏接收", "让手机把视频投到本机播放", cfg.Renderer.Enabled)
	systray.AddSeparator()
	enabled, managed := t.platform.Autostart()
	t.autostart = systray.AddMenuItemCheckbox("开机时启动", "", enabled)
	if managed {
		t.autostart.SetTitle("开机启动设置…")
	}
	systray.AddSeparator()
	quit := systray.AddMenuItem("退出", "")

	go func() {
		for {
			select {
			case <-open.ClickedCh:
				t.openSettings()
			case <-t.server.ClickedCh:
				t.toggleServer()
			case <-t.renderer.ClickedCh:
				t.toggle(func(c *config.Config) { c.Renderer.Enabled = !c.Renderer.Enabled })
			case <-t.autostart.ClickedCh:
				t.toggleAutostart()
			case <-quit.ClickedCh:
				quitTray()
				return
			}
		}
	}()
	go t.refreshLoop()
}

func (t *tray) toggleServer() {
	cfg := t.ctl.Config()
	if !cfg.MediaServer && len(cfg.Shares) == 0 {
		// Nothing to share yet: the page is where folders are added.
		t.toggle(func(c *config.Config) { c.MediaServer = true })
		t.openSettings()
		return
	}
	t.toggle(func(c *config.Config) { c.MediaServer = !c.MediaServer })
}

func (t *tray) toggle(fn func(*config.Config)) {
	err := t.ctl.Update(func(c *config.Config) error { fn(c); return nil })
	if err != nil {
		t.log.Error("应用设置失败", "err", err)
	}
	t.refresh()
}

func (t *tray) toggleAutostart() {
	enabled, managed := t.platform.Autostart()
	if managed {
		t.platform.OpenStartupSettings()
		return
	}
	if err := t.platform.SetAutostart(!enabled); err != nil {
		t.log.Error("设置开机启动失败", "err", err)
	}
	t.refresh()
}

func (t *tray) refreshLoop() {
	for {
		t.refresh()
		time.Sleep(2 * time.Second)
	}
}

// refresh syncs the menu with the config/status, which the settings page may
// have changed.
func (t *tray) refresh() {
	cfg := t.ctl.Config()
	setChecked(t.server, cfg.MediaServer)
	setChecked(t.renderer, cfg.Renderer.Enabled)
	if enabled, managed := t.platform.Autostart(); !managed {
		setChecked(t.autostart, enabled)
	}

	st := t.ctl.Service().Status()
	var line, tip string
	switch {
	case st.Error != "":
		line, tip = "⚠ 出错了，点击图标查看", "GooDLNA：出错了"
	case !st.Running && len(st.Warnings) > 0:
		line, tip = "⚠ 未运行，点击图标查看原因", "GooDLNA：未运行"
	case !st.Running:
		line, tip = "未开启任何功能", "GooDLNA：未开启"
	default:
		var parts []string
		if st.Server != nil {
			parts = append(parts, "共享中")
		}
		if st.Renderer != nil {
			parts = append(parts, "等待投屏")
		}
		line = "运行中：" + joinOr(parts)
		tip = "GooDLNA：" + joinOr(parts)
		if len(st.Warnings) > 0 {
			line += "（有提醒）"
		}
	}
	t.status.SetTitle(line)
	systray.SetTooltip(tip)
}

func setChecked(m *systray.MenuItem, on bool) {
	if m.Checked() == on {
		return
	}
	if on {
		m.Check()
	} else {
		m.Uncheck()
	}
}

func joinOr(parts []string) string {
	if len(parts) == 0 {
		return "空闲"
	}
	return strings.Join(parts, "，")
}
