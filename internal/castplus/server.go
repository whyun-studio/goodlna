// Package castplus receives screen mirroring from Huawei/Honor phones over
// the Cast+ ("HiSight") protocol: dfinder CoAP discovery, OneHop pairing
// with a PIN (HiChain SPEKE), an RTSP-like encrypted control channel and
// RTP/PES media over TCP. The decrypted H.264/AAC is re-muxed to MPEG-TS and
// played by mpv from a loopback HTTP URL.
//
// The protocol is undocumented; this follows the behaviour of the receiver
// SDK embedded in third-party TV apps and was verified against real phones.
package castplus

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/whyun-studio/goodlna/internal/i18n"
	"github.com/whyun-studio/goodlna/internal/netif"
)

// UI shows the pairing PIN. dismiss closes it.
type UI interface {
	ShowPIN(phone, pin string) (dismiss func())
}

// Player plays the live stream.
type Player interface {
	LoadLive(url, title string) error
	SetLiveCrop(crop string) error       // mpv video-crop for the current stream, "" for none
	LiveAudioPosition() (float64, error) // audio playback position, seconds of stream time (not rebased)
	LiveVideoPosition() (float64, error) // timestamp of the frame on screen, same time base
	SetLiveSpeed(speed float64) error
	Stop() error
}

type Options struct {
	Name     string // shown in the phone's list
	UDID     string // stable 64-hex-digit identity
	Ifaces   []netif.Iface
	HTTPPort int // where Register's handler is served
	Player   Player
	UI       UI // nil: the PIN is only logged
	Log      *slog.Logger
	// Buffer is the jitter buffer delay: smooths over Wi-Fi pauses shorter
	// than it, and adds that much latency. 0: none.
	Buffer time.Duration
}

// LivePath is the loopback URL path mpv reads.
const LivePath = "/castplus/live.ts"

const (
	viewerGrace   = 3 * time.Second  // viewer gone this long -> end the session
	viewerTimeout = 20 * time.Second // never got a viewer -> end the session
)

type Server struct {
	opt  Options
	disc *discovery
	ln   net.Listener

	mu     sync.Mutex
	cur    *active
	nextID int
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

type active struct {
	id     int
	phone  string
	hub    *hub
	cancel context.CancelFunc
}

func New(opt Options) *Server { return &Server{opt: opt} }

// Register adds the live stream handler.
func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc(LivePath, s.serveLive)
}

// Start binds UDP 5684 and TCP 62110 and starts advertising.
func (s *Server) Start() error {
	d, err := newDiscovery(s.opt.Name, s.opt.UDID, s.opt.Ifaces, s.opt.Log)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp4", ":"+strconv.Itoa(oneHopPort))
	if err != nil {
		d.conn.Close()
		return i18n.E("屏幕镜像：无法监听 TCP %d: %w", "screen mirroring: cannot listen on TCP %d: %w", oneHopPort, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.disc, s.ln, s.cancel = d, ln, cancel
	s.wg.Add(2)
	go func() { defer s.wg.Done(); d.run(ctx) }()
	go func() { defer s.wg.Done(); s.accept(ctx) }()
	s.opt.Log.Info(i18n.T("屏幕镜像已开启", "screen mirroring enabled"), "name", s.opt.Name)
	return nil
}

// Close ends any session and stops listening.
func (s *Server) Close() {
	if s.cancel == nil {
		return
	}
	s.cancel()
	s.ln.Close()
	s.mu.Lock()
	if s.cur != nil {
		s.cur.cancel()
	}
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *Server) accept(ctx context.Context) {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			s.opt.Log.Debug("castplus: accept failed", "err", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		s.mu.Lock()
		busy := s.cur != nil
		var a *active
		if !busy {
			s.nextID++
			sctx, cancel := context.WithCancel(ctx)
			a = &active{id: s.nextID, hub: newHub(), cancel: cancel}
			s.cur = a
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				s.serve(sctx, a, conn)
			}()
		}
		s.mu.Unlock()
		if busy {
			s.opt.Log.Info(i18n.T("屏幕镜像：已有手机在投屏，拒绝新的连接", "screen mirroring: busy with another phone, refusing connection"), "from", conn.RemoteAddr())
			conn.Close()
		}
	}
}

func ipOf(a net.Addr) net.IP {
	if t, ok := a.(*net.TCPAddr); ok {
		return t.IP.To4()
	}
	return nil
}

func (s *Server) serve(ctx context.Context, a *active, conn net.Conn) {
	log := s.opt.Log
	defer func() {
		conn.Close()
		a.cancel()
		if a.hub.viewers() > 0 {
			s.opt.Player.Stop() // still showing our stream: close the window
		}
		a.hub.close()
		s.mu.Lock()
		if s.cur == a {
			s.cur = nil
		}
		s.mu.Unlock()
	}()
	peer, local := ipOf(conn.RemoteAddr()), ipOf(conn.LocalAddr())
	phone := s.disc.peerName(peer)
	if phone == "" {
		phone = peer.String()
	}
	a.phone = phone
	log.Info(i18n.T("屏幕镜像：手机请求连接", "screen mirroring: phone wants to connect"), "phone", phone, "ip", peer)

	pr, err := pair(conn, s.opt.UDID, func(pin string) func() {
		log.Info(i18n.T("屏幕镜像：请在手机上输入配对码", "screen mirroring: enter the PIN on the phone"), "phone", phone, "pin", pin)
		if s.opt.UI == nil {
			return func() {}
		}
		return s.opt.UI.ShowPIN(phone, pin)
	})
	if err != nil {
		if errors.Is(err, errPINMismatch) {
			log.Warn(i18n.T("屏幕镜像：配对码不正确", "screen mirroring: wrong PIN"), "phone", phone)
		} else {
			log.Warn(i18n.T("屏幕镜像：配对失败", "screen mirroring: pairing failed"), "phone", phone, "err", err)
		}
		return
	}
	log.Info(i18n.T("屏幕镜像：配对成功", "screen mirroring: paired"), "phone", phone)
	conn.SetDeadline(time.Time{})
	go func() { // the OneHop socket lives on independently; drain it
		buf := make([]byte, 4096)
		for {
			if _, err := conn.Read(buf); err != nil {
				return
			}
		}
	}()

	sess := &session{log: log, peer: peer, local: local, p: pr.pake, controlPort: pr.controlPort, hub: a.hub, buffer: s.opt.Buffer}
	crops := make(chan string, 1)
	var (
		cropMu   sync.Mutex
		lastCrop string
	)
	sess.onCrop = func(c string) { // keep only the latest
		cropMu.Lock() // the mux and the latency controller both send
		defer cropMu.Unlock()
		lastCrop = c
		select {
		case <-crops:
		default:
		}
		crops <- c
	}
	go s.applyCrops(ctx, crops)
	sess.onStreaming = func() {
		url := fmt.Sprintf("http://127.0.0.1:%d%s?s=%d", s.opt.HTTPPort, LivePath, a.id)
		title := i18n.T("屏幕镜像 - ", "Screen mirroring - ") + phone
		// reopen restarts playback at the newest key frame (the hub replays
		// from there), dropping whatever mpv had queued.
		reopen := func() error {
			if err := s.opt.Player.LoadLive(url, title); err != nil {
				return err
			}
			cropMu.Lock()
			c := lastCrop
			cropMu.Unlock()
			if c != "" { // the crop is file-local: apply it again
				sess.onCrop(c)
			}
			return nil
		}
		if err := s.opt.Player.LoadLive(url, title); err != nil {
			log.Warn(i18n.T("屏幕镜像：无法打开播放器", "screen mirroring: cannot open the player"), "err", err)
			a.cancel()
			return
		}
		// Already rotated when the stream started: send the crop again now that
		// the player has the file (onStreaming runs on the mux goroutine, which
		// owns sess.geom).
		if c := letterboxCrop(sess.geom); c != "" {
			sess.onCrop(c)
		}
		go s.watchViewer(ctx, a)
		go s.controlLatency(ctx, &sess.clock, sess.buffer, reopen)
	}
	err = sess.run(ctx)
	switch {
	case ctx.Err() != nil:
		log.Info(i18n.T("屏幕镜像已结束", "screen mirroring ended"), "phone", phone)
	case err != nil:
		log.Warn(i18n.T("屏幕镜像中断", "screen mirroring interrupted"), "phone", phone, "err", err)
	default:
		log.Info(i18n.T("手机结束了屏幕镜像", "the phone ended screen mirroring"), "phone", phone)
	}
}

// watchViewer ends the session when nobody watches: the mpv window was
// closed, or a DLNA cast replaced the stream.
func (s *Server) watchViewer(ctx context.Context, a *active) {
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	started := time.Now()
	var seen bool
	var goneSince time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if a.hub.viewers() > 0 {
			seen, goneSince = true, time.Time{}
			continue
		}
		if !seen {
			if time.Since(started) > viewerTimeout {
				s.opt.Log.Warn(i18n.T("屏幕镜像：播放器没有来取流", "screen mirroring: the player never opened the stream"))
				a.cancel()
				return
			}
			continue
		}
		if goneSince.IsZero() {
			goneSince = time.Now()
		} else if time.Since(goneSince) > viewerGrace {
			s.opt.Log.Info(i18n.T("屏幕镜像：播放窗口已关闭", "screen mirroring: the player window was closed"))
			a.cancel()
			return
		}
	}
}

func (s *Server) serveLive(w http.ResponseWriter, r *http.Request) {
	if ip := net.ParseIP(hostOnly(r.RemoteAddr)); ip == nil || !ip.IsLoopback() {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	s.mu.Lock()
	a := s.cur
	s.mu.Unlock()
	if a == nil {
		http.NotFound(w, r)
		return
	}
	ch, gop, ok := a.hub.subscribe()
	if !ok {
		http.NotFound(w, r)
		return
	}
	defer a.hub.unsubscribe(ch)
	w.Header().Set("Content-Type", "video/mp2t")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	if len(gop) > 0 {
		if _, err := w.Write(gop); err != nil {
			return
		}
	}
	rc.Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case b, ok := <-ch:
			if !ok {
				return
			}
			if _, err := w.Write(b); err != nil {
				return
			}
			rc.Flush()
		}
	}
}

func hostOnly(addr string) string {
	h, _, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	return h
}

// applyCrops hands crop changes to the player. The first one can arrive
// before mpv has opened the stream, so failures are retried for a while.
func (s *Server) applyCrops(ctx context.Context, crops <-chan string) {
	for {
		var c string
		select {
		case <-ctx.Done():
			return
		case c = <-crops:
		}
		for try := 0; ; try++ {
			err := s.opt.Player.SetLiveCrop(c)
			if err == nil {
				break
			}
			if try == 20 {
				s.opt.Log.Debug("castplus: cannot crop", "crop", c, "err", err)
				break
			}
			select {
			case <-ctx.Done():
				return
			case c = <-crops: // a newer value replaces the one that failed
			case <-time.After(250 * time.Millisecond):
			}
		}
	}
}
