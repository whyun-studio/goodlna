// goodlna is a small DLNA/UPnP media server and renderer: point it at
// directories and TVs on the LAN can browse and play them; turn on the
// renderer and phones can cast videos to this PC (played with mpv).
//
// Two builds come from this source:
//
//	goodlna.exe      -ldflags "-H windowsgui -X main.guiBuild=true": tray icon + settings page
//	goodlna-cli.exe  console build:
//	  goodlna-cli [-config goodlna.toml] [-dir D:\Videos ...] [-renderer] [-name X] [-port 8200] [-v]
//	  goodlna-cli discover [-st ssdp:all] [-wait 3s]
//	  goodlna-cli cast list|play|pause|resume|stop|seek|volume|status ...
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/whyun-studio/goodlna/internal/app"
	"github.com/whyun-studio/goodlna/internal/config"
	"github.com/whyun-studio/goodlna/internal/netif"
	"github.com/whyun-studio/goodlna/internal/ssdp"
	"github.com/whyun-studio/goodlna/internal/state"
)

// version is overridden at release time: -ldflags "-X main.version=X.Y.Z".
var version = "0.3.1"

// guiBuild is set with -ldflags "-X main.guiBuild=true" for the tray build.
var guiBuild = "false"

func main() {
	if guiBuild == "true" {
		if err := runTray(os.Args[1:]); err != nil {
			fatalDialog(err)
		}
		return
	}
	setupConsole()
	var err error
	switch {
	case len(os.Args) > 1 && os.Args[1] == "discover":
		err = runDiscover(os.Args[2:])
	case len(os.Args) > 1 && os.Args[1] == "cast":
		err = runCast(os.Args[2:])
	default:
		err = runServer(os.Args[1:])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		os.Exit(1)
	}
}

func defaultConfigPath() string {
	if exe, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), "goodlna.toml")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return "goodlna.toml"
}

func newLogger(verbose bool) *slog.Logger {
	level := slog.LevelInfo
	if verbose {
		level = slog.LevelDebug
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
}

func runServer(args []string) error {
	fs := flag.NewFlagSet("goodlna", flag.ExitOnError)
	cfgPath := fs.String("config", defaultConfigPath(), "配置文件路径")
	statePath := fs.String("state", state.DefaultPath(), "状态文件路径（保存设备 UUID 和 BOOTID）")
	var dirs []string
	fs.Func("dir", "共享目录（可重复；指定后忽略配置文件里的 [[share]]）", func(s string) error {
		dirs = append(dirs, s)
		return nil
	})
	name := fs.String("name", "", "媒体服务器名（覆盖配置）")
	port := fs.Int("port", 0, "HTTP 端口（覆盖配置）")
	renderer := fs.Bool("renderer", false, "开启投屏接收（手机投屏到本机，用 mpv 播放）")
	mpvPath := fs.String("mpv", "", "mpv 路径（覆盖配置）")
	verbose := fs.Bool("v", false, "输出调试日志（每个 SSDP/HTTP/SOAP 请求）")
	fs.Parse(args)

	log := newLogger(*verbose)
	cfg, found, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	if found {
		log.Info("已加载配置", "path", *cfgPath)
	}
	if len(dirs) > 0 {
		cfg.MediaServer = true
		cfg.Shares = nil
		for _, d := range dirs {
			cfg.Shares = append(cfg.Shares, config.Share{Path: d})
		}
	}
	if *name != "" {
		cfg.Name = *name
	}
	if *port != 0 {
		cfg.Port = *port
	}
	if *renderer {
		cfg.Renderer.Enabled = true
	}
	if *mpvPath != "" {
		cfg.Renderer.MPV = *mpvPath
	}

	svc := app.New(app.Options{
		Version: version, StatePath: *statePath, Log: log,
		Strict: true, ServiceSession: inServiceSession(),
	})
	if err := svc.Restart(cfg); err != nil {
		return err
	}
	log.Info("如果手机/电视看不到本机，以管理员身份运行以下命令放行防火墙：\n" + app.FirewallHint(cfg.Port))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
	log.Info("正在退出…")
	svc.Stop()
	return nil
}

func runDiscover(args []string) error {
	fs := flag.NewFlagSet("goodlna discover", flag.ExitOnError)
	st := fs.String("st", "ssdp:all", "搜索目标（ssdp:all / upnp:rootdevice / urn:schemas-upnp-org:device:MediaServer:1 …）")
	wait := fs.Duration("wait", 3*time.Second, "等待应答的时间")
	all := fs.Bool("all-ifaces", false, "在所有启用的网卡上搜索（包括被判定为虚拟网卡的）")
	fs.Parse(args)

	ifaces, err := searchIfaces(*all)
	if err != nil {
		return err
	}
	for _, i := range ifaces {
		fmt.Printf("在 %s (%s) 上搜索 %s …\n", i.Name, i.IP, *st)
	}
	rs, err := ssdp.Search(context.Background(), ifaces, *st, *wait)
	if err != nil {
		return err
	}
	if len(rs) == 0 {
		fmt.Println("没有收到任何应答。")
		return nil
	}
	for _, r := range rs {
		fmt.Printf("\n[%s] 来自 %s\n  LOCATION: %s\n  SERVER:   %s\n  ST:       %s\n  USN:      %s\n",
			r.Iface, r.From, r.Location, r.Server, r.ST, r.USN)
	}
	fmt.Printf("\n共 %d 条应答。\n", len(rs))
	return nil
}

// searchIfaces returns the interfaces client commands search on.
func searchIfaces(all bool) ([]netif.Iface, error) {
	var ifaces []netif.Iface
	var err error
	if all {
		ifaces, err = allIfaces()
	} else {
		ifaces, _, err = netif.Select(nil)
	}
	if err == nil && len(ifaces) == 0 {
		err = errors.New("没有可用的网卡")
	}
	return ifaces, err
}

func allIfaces() ([]netif.Iface, error) {
	all, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []netif.Iface
	for _, ifc := range all {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 || ifc.Flags&net.FlagMulticast == 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
				out = append(out, netif.Iface{Interface: ifc, IP: n.IP.To4(), Net: &net.IPNet{IP: n.IP.To4(), Mask: n.Mask[len(n.Mask)-4:]}})
				break
			}
		}
	}
	return out, nil
}
