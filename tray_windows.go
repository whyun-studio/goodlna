//go:build windows

package main

import (
	"flag"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"fyne.io/systray"

	"github.com/whyun-studio/goodlna/internal/app"
	"github.com/whyun-studio/goodlna/internal/config"
	"github.com/whyun-studio/goodlna/internal/i18n"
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
			winui.MessageBox("GooDLNA", i18n.T("GooDLNA 已经在运行了。点击任务栏通知区域的 GooDLNA 图标打开设置。", "GooDLNA is already running. Click the GooDLNA icon in the notification area to open the settings."), false)
		}
		return nil
	}
	defer inst.Release()

	logs := app.NewLogBuffer(1000)
	log, closer, err := app.NewFileLogger(logPath, logs, *verbose)
	if err != nil {
		return i18n.E("无法创建日志文件: %w", "cannot create the log file: %w", err)
	}
	defer closer.Close()
	captureCrashes(filepath.Join(filepath.Dir(logPath), "crash.log"))
	raisePriority()
	log.Info(i18n.T("GooDLNA 启动", "GooDLNA starting"), "version", version, "config", cfgPath)

	cfg, found, err := config.Load(cfgPath)
	i18n.Set(cfg.Language)
	if err != nil {
		return i18n.E("配置文件有错误，请修改或删除后重试：\n%s\n\n%w", "The config file has an error. Fix or delete it and try again:\n%s\n\n%w", cfgPath, err)
	}
	if !found {
		// First run: phone-to-PC casting is what most people want; the media
		// server waits until a folder is added.
		cfg.Renderer.Enabled = true
		if err := config.Save(cfgPath, cfg); err != nil {
			log.Warn(i18n.T("无法保存配置", "cannot save the config"), "err", err)
		}
	}

	svc := app.New(app.Options{
		Version: version, StatePath: state.DefaultPath(), Log: log,
		Strict: false, ServiceSession: inServiceSession(), MirrorUI: mirrorUI{},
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
		return i18n.E("无法启动设置页: %w", "cannot start the settings page: %w", err)
	}
	t.url = srv.URL()
	if err := inst.Publish(t.url); err != nil {
		log.Warn(i18n.T("无法写入设置页地址", "cannot write the settings page address"), "err", err)
	}
	log.Info(i18n.T("设置页已就绪", "settings page ready"), "addr", "127.0.0.1")

	if !*autostart && (!found || startErr != nil) {
		t.openSettings()
	}
	systray.Run(t.onReady, func() { log.Info(i18n.T("正在退出…", "quitting…")) })
	return nil
}

// quitTray is the only way goodlna quits on purpose (menu or settings page);
// any other WM_CLOSE to the tray window is ignored, see winui.GuardTrayWindow.
func quitTray() {
	winui.AllowQuit()
	systray.Quit()
}

func fatalDialog(err error) {
	winui.MessageBox("GooDLNA", i18n.T("GooDLNA 无法启动：\n\n", "GooDLNA cannot start:\n\n")+err.Error(), true)
	os.Exit(1)
}

type tray struct {
	ctl      *settings.Controller
	platform *winui.Platform
	log      *slog.Logger
	url      string

	status, open, server, renderer, autostart, quit *systray.MenuItem
	lang                                            i18n.Lang // language of the menu labels
}

func (t *tray) openSettings() {
	if err := winui.OpenURL(t.url); err != nil {
		t.log.Error(i18n.T("无法打开浏览器", "cannot open the browser"), "err", err)
	}
}

func (t *tray) onReady() {
	if err := winui.GuardTrayWindow(); err != nil {
		t.log.Warn(i18n.T("无法保护托盘窗口，Alt+F4 可能会退出 GooDLNA", "cannot protect the tray window; Alt+F4 may quit GooDLNA"), "err", err)
	}
	systray.SetIcon(winui.Icon)
	systray.SetTooltip("GooDLNA")
	// Left click opens the page; right click shows the menu. Callbacks run on
	// the window thread, so hand off to a goroutine.
	systray.SetOnTapped(func() { go t.openSettings() })

	t.status = systray.AddMenuItem("GooDLNA", "")
	t.status.Disable()
	t.open = systray.AddMenuItem("", "")
	systray.AddSeparator()
	cfg := t.ctl.Config()
	t.server = systray.AddMenuItemCheckbox("", "", cfg.MediaServer)
	t.renderer = systray.AddMenuItemCheckbox("", "", cfg.Renderer.Enabled)
	systray.AddSeparator()
	enabled, _ := t.platform.Autostart()
	t.autostart = systray.AddMenuItemCheckbox("", "", enabled)
	systray.AddSeparator()
	t.quit = systray.AddMenuItem("", "")
	t.relabel()

	go func() {
		for {
			select {
			case <-t.open.ClickedCh:
				t.openSettings()
			case <-t.server.ClickedCh:
				t.toggleServer()
			case <-t.renderer.ClickedCh:
				t.toggle(func(c *config.Config) { c.Renderer.Enabled = !c.Renderer.Enabled })
			case <-t.autostart.ClickedCh:
				t.toggleAutostart()
			case <-t.quit.ClickedCh:
				quitTray()
				return
			}
		}
	}()
	go t.refreshLoop()
}

// relabel sets the menu texts in the current language.
func (t *tray) relabel() {
	t.lang = i18n.Current()
	t.open.SetTitle(i18n.T("打开设置", "Open settings"))
	t.open.SetTooltip(i18n.T("在浏览器中打开设置页", "Open the settings page in your browser"))
	t.server.SetTitle(i18n.T("媒体库共享", "Media library"))
	t.server.SetTooltip(i18n.T("让电视、手机浏览本机共享的文件夹", "Let TVs and phones browse the folders shared from this PC"))
	t.renderer.SetTitle(i18n.T("投屏接收", "Cast receiver"))
	t.renderer.SetTooltip(i18n.T("让手机把视频投到本机播放", "Let phones cast videos to this PC"))
	if _, managed := t.platform.Autostart(); managed {
		t.autostart.SetTitle(i18n.T("开机启动设置…", "Startup settings…"))
	} else {
		t.autostart.SetTitle(i18n.T("开机时启动", "Start with Windows"))
	}
	t.quit.SetTitle(i18n.T("退出", "Quit"))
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
		t.log.Error(i18n.T("应用设置失败", "applying settings failed"), "err", err)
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
		t.log.Error(i18n.T("设置开机启动失败", "changing startup failed"), "err", err)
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
	if i18n.Current() != t.lang {
		t.relabel()
	}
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
		line = i18n.T("⚠ 出错了，点击图标查看", "⚠ Error — click the icon for details")
		tip = i18n.T("GooDLNA：出错了", "GooDLNA: error")
	case !st.Running && len(st.Warnings) > 0:
		line = i18n.T("⚠ 未运行，点击图标查看原因", "⚠ Not running — click the icon to see why")
		tip = i18n.T("GooDLNA：未运行", "GooDLNA: not running")
	case !st.Running:
		line = i18n.T("未开启任何功能", "Nothing turned on")
		tip = i18n.T("GooDLNA：未开启", "GooDLNA: off")
	default:
		var parts []string
		if st.Server != nil {
			parts = append(parts, i18n.T("共享中", "sharing"))
		}
		if st.Renderer != nil {
			parts = append(parts, i18n.T("等待投屏", "ready to cast"))
		}
		line = i18n.T("运行中：", "Running: ") + joinOr(parts)
		tip = "GooDLNA" + i18n.T("：", ": ") + joinOr(parts)
		if len(st.Warnings) > 0 {
			line += i18n.T("（有提醒）", " (with warnings)")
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
		return i18n.T("空闲", "idle")
	}
	return strings.Join(parts, i18n.T("，", ", "))
}

// captureCrashes appends fatal errors (an unrecovered panic in any goroutine)
// to path: the tray build has no console, so they would otherwise vanish.
func captureCrashes(path string) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close() // SetCrashOutput keeps its own duplicate
	debug.SetCrashOutput(f, debug.CrashOptions{})
}
