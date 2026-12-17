// Package app runs goodlna's services (media server, renderer, SSDP) from a
// config, and can stop and restart them in-process when the config changes.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/whyun-studio/goodlna/internal/castplus"
	"github.com/whyun-studio/goodlna/internal/config"
	"github.com/whyun-studio/goodlna/internal/dmr"
	"github.com/whyun-studio/goodlna/internal/dms"
	"github.com/whyun-studio/goodlna/internal/hls"
	"github.com/whyun-studio/goodlna/internal/i18n"
	"github.com/whyun-studio/goodlna/internal/media"
	"github.com/whyun-studio/goodlna/internal/netif"
	"github.com/whyun-studio/goodlna/internal/player"
	"github.com/whyun-studio/goodlna/internal/ssdp"
	"github.com/whyun-studio/goodlna/internal/state"
	"github.com/whyun-studio/goodlna/internal/upnp"
)

// Status describes what is running, for the settings page and the tray.
type Status struct {
	Running   bool          `json:"running"`
	Error     string        `json:"error,omitempty"`
	Warnings  []string      `json:"warnings,omitempty"`
	Missing   []string      `json:"missingShares,omitempty"` // configured shares that are unavailable now
	Port      int           `json:"port"`
	Ifaces    []IfaceInfo   `json:"ifaces"`
	Skipped   []SkippedInfo `json:"skipped"`
	Server    *DeviceInfo   `json:"server,omitempty"`
	Renderer  *DeviceInfo   `json:"renderer,omitempty"`
	SelfCheck string        `json:"selfCheck"` // "pending", "ok", "failed", ""
	Mirror    bool          `json:"mirror"`    // screen mirroring receiver is listening
	Since     time.Time     `json:"since"`
}

type IfaceInfo struct {
	Name string `json:"name"`
	IP   string `json:"ip"`
}

type SkippedInfo struct {
	Name   string `json:"name"`
	IP     string `json:"ip"`
	Reason string `json:"reason"`
}

type DeviceInfo struct {
	Name string `json:"name"`
	UUID string `json:"uuid"`
	MPV  string `json:"mpv,omitempty"`
}

// Options are fixed for the life of the Service.
type Options struct {
	Version   string
	StatePath string
	Log       *slog.Logger
	// Strict makes Start fail on a missing share or when nothing is enabled
	// (command line); otherwise missing shares become warnings (tray).
	Strict bool
	// ServiceSession: we run in Windows session 0, so mpv windows are invisible.
	ServiceSession bool
	// MirrorUI shows the screen mirroring PIN; nil logs it only.
	MirrorUI castplus.UI
}

// Service owns one running instance at a time.
type Service struct {
	opt Options

	mu     sync.Mutex
	run    *instance
	status Status
}

type instance struct {
	cancel  context.CancelFunc
	httpSrv *http.Server
	ssdp    *ssdp.Server
	mpvStop chan struct{}
	mpvDone chan struct{}

	renderer *dmr.Renderer
	mirror   *castplus.Server
}

func New(opt Options) *Service { return &Service{opt: opt} }

// Status returns a snapshot.
func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// Restart stops what is running and starts again with cfg. Errors are also
// recorded in Status.
func (s *Service) Restart(cfg config.Config) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopLocked()
	err := s.startLocked(cfg)
	if err != nil {
		s.status = Status{Error: err.Error(), Port: cfg.Port}
		s.opt.Log.Error(i18n.T("启动失败", "start failed"), "err", err)
	}
	return err
}

// Stop stops everything (sending ssdp:byebye).
func (s *Service) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopLocked()
	s.status = Status{}
}

func (s *Service) stopLocked() {
	r := s.run
	if r == nil {
		return
	}
	s.run = nil
	if r.mirror != nil {
		r.mirror.Close()
	}
	if r.renderer != nil {
		// Before byebye and before mpv is closed: phones that subscribed get
		// STOPPED instead of being left on "casting".
		r.renderer.Shutdown(2 * time.Second)
	}
	r.cancel()
	if r.ssdp != nil {
		r.ssdp.Close()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	r.httpSrv.Shutdown(ctx)
	cancel()
	if r.mpvStop != nil {
		close(r.mpvStop)
		<-r.mpvDone
	}
	s.opt.Log.Info(i18n.T("服务已停止", "services stopped"))
}

func (s *Service) startLocked(cfg config.Config) error {
	log := s.opt.Log
	var warnings, missing []string
	if s.opt.Strict {
		if err := cfg.Validate(); err != nil {
			return err
		}
	} else {
		w, m, err := cfg.Prepare()
		if err != nil {
			return err
		}
		missing = m
		for _, x := range w {
			log.Warn(x)
		}
		warnings = append(warnings, w...)
	}
	if !cfg.ServerActive() && !cfg.Renderer.Enabled {
		s.status = Status{Missing: missing, Warnings: append(warnings, i18n.T("媒体库和投屏接收都没有开启", "Neither the media library nor casting is turned on")), Port: cfg.Port}
		log.Info(i18n.T("没有启用任何功能", "nothing enabled"))
		return nil
	}

	st, err := state.LoadAndBump(s.opt.StatePath)
	if err != nil {
		return err
	}
	ifaces, skipped, err := netif.Select(cfg.Interfaces)
	if err != nil {
		return err
	}
	status := Status{Port: cfg.Port, Warnings: warnings, Missing: missing, Since: time.Now()}
	for _, sk := range skipped {
		log.Info(i18n.T("跳过网卡", "skipping interface"), "iface", sk.Name, "ip", sk.Addr, "reason", sk.Reason)
		status.Skipped = append(status.Skipped, SkippedInfo{sk.Name, sk.Addr, sk.Reason})
	}
	if len(ifaces) == 0 {
		return errors.New(i18n.T("没有可用的网卡（需要启用、支持组播、私有网段 IPv4）", "no usable network interface (needs to be up, multicast-capable, with a private IPv4 address)"))
	}
	for _, i := range ifaces {
		status.Ifaces = append(status.Ifaces, IfaceInfo{i.Name, i.IP.String()})
	}

	ctx, cancel := context.WithCancel(context.Background())
	run := &instance{cancel: cancel}
	server := upnp.ServerHeader(s.opt.Version)
	mux := http.NewServeMux()
	var devices []ssdp.Device

	if cfg.ServerActive() {
		dev := &dms.Device{UUID: st.UUID, FriendlyName: cfg.Name, Version: s.opt.Version, BootID: st.BootID}
		dms.NewServer(dev, media.NewTree(cfg.Name, cfg.Shares, log), cfg.Shares, log).Register(mux)
		devices = append(devices, ssdp.Device{UUID: st.UUID, DeviceType: dms.DeviceType, ServiceTypes: dms.ServiceTypes, DescPath: dms.DescPath})
		status.Server = &DeviceInfo{Name: cfg.Name, UUID: st.UUID}
		for _, sh := range cfg.Shares {
			log.Info(i18n.T("共享目录", "shared folder"), "name", sh.Name, "path", sh.Path)
		}
	}

	mpvPath, mpvErr := "", error(nil)
	if cfg.Renderer.Enabled {
		mpvPath, mpvErr = player.FindMPV(cfg.Renderer.MPV)
		if mpvErr != nil && !s.opt.Strict {
			// Keep the media server running; the page shows why casting is off.
			log.Warn(i18n.T("投屏接收未启动", "casting not started"), "err", mpvErr)
			status.Warnings = append(status.Warnings, i18n.T("投屏接收未启动：", "Casting is off: ")+mpvErr.Error())
		}
	}
	if mpvErr != nil && s.opt.Strict {
		cancel()
		return mpvErr
	}
	if len(devices) == 0 && mpvErr != nil {
		cancel()
		status.Since = time.Time{}
		s.status = status
		return nil
	}

	if cfg.Renderer.Enabled && mpvErr == nil {
		path := mpvPath
		var extra []string
		if cfg.Renderer.Fullscreen {
			extra = append(extra, "--fullscreen")
		}
		extra = append(extra, cfg.Renderer.MPVArgs...)
		mpv := player.New(player.Options{Path: path, Args: extra, Title: cfg.Renderer.Name, Volume: cfg.Renderer.Volume, Log: log})
		run.mpvStop, run.mpvDone = make(chan struct{}), make(chan struct{})
		go func() { mpv.Run(run.mpvStop); close(run.mpvDone) }()

		rdev := &dmr.Device{UUID: st.RendererUUID, FriendlyName: cfg.Renderer.Name, Version: s.opt.Version}
		splitter := hls.New(fmt.Sprintf("http://127.0.0.1:%d", cfg.Port), log)
		splitter.Register(mux)
		run.renderer = dmr.New(rdev, hlsPlayer{mpv, splitter}, log)
		run.renderer.Register(mux)
		devices = append(devices, ssdp.Device{UUID: st.RendererUUID, DeviceType: dmr.DeviceType, ServiceTypes: dmr.ServiceTypes, DescPath: dmr.DescPath})
		status.Renderer = &DeviceInfo{Name: cfg.Renderer.Name, UUID: st.RendererUUID, MPV: path}
		log.Info(i18n.T("投屏接收已开启", "casting enabled"), "name", cfg.Renderer.Name, "mpv", path)
		if s.opt.ServiceSession {
			msg := i18n.T("GooDLNA 运行在 Windows 会话 0（SSH 登录、系统服务或“不管用户是否登录都运行”的计划任务），mpv 窗口不会出现在桌面上", "GooDLNA is running in Windows session 0 (SSH login, a system service or a scheduled task set to run whether the user is logged on or not), so the mpv window will not appear on the desktop")
			log.Warn(msg)
			status.Warnings = append(status.Warnings, msg)
		}
		if cfg.Renderer.Mirror {
			run.mirror = castplus.New(castplus.Options{
				Name: cfg.Renderer.Name, UDID: st.MirrorUDID, Ifaces: ifaces, HTTPPort: cfg.Port,
				Player: mpv, UI: s.opt.MirrorUI, Log: log,
				Buffer: time.Duration(max(0, cfg.Renderer.MirrorBufferMS)) * time.Millisecond,
			})
			run.mirror.Register(mux)
		}
	}
	stopMPV := func() {
		if run.mpvStop != nil {
			close(run.mpvStop)
			<-run.mpvDone
		}
	}

	// HTTP first, then SSDP: a client that hears us must be able to fetch
	// the description immediately, or it may cache us as offline.
	ln, err := net.Listen("tcp4", fmt.Sprintf(":%d", cfg.Port))
	if err != nil {
		cancel()
		stopMPV()
		return i18n.E("端口 %d 被占用或无法监听: %w", "port %d is in use or cannot be opened: %w", cfg.Port, err)
	}
	run.httpSrv = &http.Server{Handler: upnp.LogRequests(mux, server, log), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := run.httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error(i18n.T("HTTP 服务退出", "HTTP server exited"), "err", err)
		}
	}()

	run.ssdp, err = ssdp.Start(ctx, ssdp.Config{
		Devices:        devices,
		HTTPPort:       cfg.Port,
		Server:         server,
		BootID:         st.BootID,
		ConfigID:       1,
		MaxAge:         1800,
		NotifyInterval: time.Duration(cfg.NotifyInterval) * time.Second,
		Ifaces:         ifaces,
		Log:            log,
	})
	if err != nil {
		cancel()
		run.httpSrv.Close()
		stopMPV()
		return err
	}

	if run.mirror != nil {
		if err := run.mirror.Start(); err != nil {
			// Casting and the media library keep working without it.
			log.Warn(err.Error())
			status.Warnings = append(status.Warnings, err.Error())
			run.mirror = nil
		} else {
			status.Mirror = true
		}
	}

	status.Running = true
	status.SelfCheck = "pending"
	s.run = run
	s.status = status
	log.Info(i18n.T("GooDLNA 已启动", "GooDLNA started"), "version", s.opt.Version, "bootid", st.BootID, "port", cfg.Port)
	go s.selfCheck(ctx, run, ifaces, devices)
	return nil
}

// selfCheck searches for our own devices on every interface. It only proves
// the local stack works (multicast loopback); a TUN or firewall can still block
// the LAN.
func (s *Service) selfCheck(ctx context.Context, run *instance, ifaces []netif.Iface, devices []ssdp.Device) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(500 * time.Millisecond):
	}
	rs, err := ssdp.Search(ctx, ifaces, "upnp:rootdevice", 2*time.Second)
	ok := true
	for _, ifc := range ifaces {
		for _, d := range devices {
			found := false
			for _, r := range rs {
				if r.Iface == ifc.Name && strings.HasPrefix(r.USN, "uuid:"+d.UUID) {
					found = true
				}
			}
			if found {
				s.opt.Log.Info(i18n.T("SSDP 自检通过", "SSDP self-check passed"), "iface", ifc.Name, "device", d.DeviceType)
			} else {
				ok = false
				s.opt.Log.Warn(i18n.T("SSDP 自检失败：本机收不到自己的应答。检查 TUN 代理是否接管了组播、其他程序是否独占了 UDP 1900", "SSDP self-check failed: this PC cannot hear its own replies. Check whether a TUN proxy captures multicast or another program holds UDP 1900"),
					"iface", ifc.Name, "device", d.DeviceType, "err", err)
			}
		}
	}
	s.mu.Lock()
	if s.run == run { // still the same instance
		if ok {
			s.status.SelfCheck = "ok"
		} else {
			s.status.SelfCheck = "failed"
		}
	}
	s.mu.Unlock()
}

// FirewallHint is the netsh commands that open the ports.
func FirewallHint(port int) string {
	return fmt.Sprintf("netsh advfirewall firewall add rule name=\"goodlna HTTP\" dir=in action=allow protocol=TCP localport=%d\n", port) +
		"netsh advfirewall firewall add rule name=\"goodlna SSDP\" dir=in action=allow protocol=UDP localport=1900"
}

// hlsPlayer is mpv with HLS playlists that splice clips together (adverts,
// an intro, then the episode) played clip by clip: see package hls.
type hlsPlayer struct {
	*player.MPV
	hls *hls.Splitter
}

func (p hlsPlayer) Load(url, title string, start float64) error {
	return p.MPV.Load(p.hls.Rewrite(context.Background(), url), title, start)
}
