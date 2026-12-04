// Package ssdp implements the discovery side of UPnP: answering M-SEARCH and
// announcing ssdp:alive / ssdp:byebye on every selected interface.
package ssdp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/ipv4"

	"github.com/whyun-studio/goodlna/internal/netif"

	"github.com/whyun-studio/goodlna/internal/i18n"
)

const (
	Port = 1900
	Addr = "239.255.255.250:1900"
)

var groupIP = net.IPv4(239, 255, 255, 250)

// Device is one UPnP root device served over HTTP on HTTPPort.
type Device struct {
	UUID         string
	DeviceType   string
	ServiceTypes []string
	DescPath     string // e.g. "/desc.xml"
}

// Config describes what is announced.
type Config struct {
	Devices        []Device
	HTTPPort       int
	Server         string // SERVER header
	BootID         int
	ConfigID       int
	MaxAge         int // seconds, CACHE-CONTROL
	NotifyInterval time.Duration
	Ifaces         []netif.Iface
	Log            *slog.Logger
}

// target is one (NT/ST, USN) pair we announce, and the description it points to.
type target struct{ nt, usn, descPath string }

func (c *Config) targets() []target {
	var ts []target
	for _, d := range c.Devices {
		uuid := "uuid:" + d.UUID
		ts = append(ts,
			target{"upnp:rootdevice", uuid + "::upnp:rootdevice", d.DescPath},
			target{uuid, uuid, d.DescPath},
			target{d.DeviceType, uuid + "::" + d.DeviceType, d.DescPath},
		)
		for _, s := range d.ServiceTypes {
			ts = append(ts, target{s, uuid + "::" + s, d.DescPath})
		}
	}
	return ts
}

func (c *Config) location(ip net.IP, descPath string) string {
	return fmt.Sprintf("http://%s:%d%s", ip, c.HTTPPort, descPath)
}

// Server is a running SSDP responder/announcer.
type Server struct {
	cfg     Config
	conn    *net.UDPConn
	senders []*sender
	wg      sync.WaitGroup
	cancel  context.CancelFunc
}

type sender struct {
	iface netif.Iface
	conn  *net.UDPConn
	pc    *ipv4.PacketConn
}

// Start binds UDP 1900, joins the multicast group on every interface and
// begins answering and announcing.
func Start(ctx context.Context, cfg Config) (*Server, error) {
	if len(cfg.Ifaces) == 0 {
		return nil, errors.New(i18n.T("没有可用的网卡", "no usable network interface"))
	}
	lc := net.ListenConfig{Control: reuseAddr}
	pconn, err := lc.ListenPacket(ctx, "udp4", fmt.Sprintf("0.0.0.0:%d", Port))
	if err != nil {
		return nil, i18n.E("绑定 UDP %d 失败: %w", "cannot bind UDP %d: %w", Port, err)
	}
	conn := pconn.(*net.UDPConn)
	pc := ipv4.NewPacketConn(conn)
	_ = pc.SetMulticastLoopback(true)

	s := &Server{cfg: cfg, conn: conn}
	joined := 0
	for _, ifc := range cfg.Ifaces {
		if err := pc.JoinGroup(&ifc.Interface, &net.UDPAddr{IP: groupIP}); err != nil {
			cfg.Log.Warn(i18n.T("加入组播组失败", "cannot join the multicast group"), "iface", ifc.Name, "ip", ifc.IP, "err", err)
			continue
		}
		snd, err := newSender(ifc)
		if err != nil {
			cfg.Log.Warn(i18n.T("创建组播发送 socket 失败", "cannot create the multicast send socket"), "iface", ifc.Name, "ip", ifc.IP, "err", err)
			continue
		}
		s.senders = append(s.senders, snd)
		joined++
		for _, d := range cfg.Devices {
			cfg.Log.Info(i18n.T("SSDP 已就绪", "SSDP ready"), "iface", ifc.Name, "device", d.DeviceType, "location", cfg.location(ifc.IP, d.DescPath))
		}
	}
	if joined == 0 {
		conn.Close()
		return nil, i18n.E("所有网卡都无法加入组播组 %s", "no interface could join the multicast group %s", Addr)
	}

	ctx, s.cancel = context.WithCancel(ctx)
	s.wg.Add(2)
	go func() { defer s.wg.Done(); s.readLoop(ctx) }()
	go func() { defer s.wg.Done(); s.notifyLoop(ctx) }()
	return s, nil
}

func newSender(ifc netif.Iface) (*sender, error) {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ifc.IP, Port: 0})
	if err != nil {
		return nil, err
	}
	pc := ipv4.NewPacketConn(c)
	if err := pc.SetMulticastInterface(&ifc.Interface); err != nil {
		c.Close()
		return nil, err
	}
	_ = pc.SetMulticastTTL(2)
	_ = pc.SetMulticastLoopback(true)
	return &sender{iface: ifc, conn: c, pc: pc}, nil
}

// Close sends ssdp:byebye on every interface and releases the sockets.
func (s *Server) Close() {
	s.cancel()
	s.conn.Close() // unblocks readLoop
	s.wg.Wait()
	for i := 0; i < 2; i++ {
		for _, snd := range s.senders {
			for _, t := range s.cfg.targets() {
				s.send(snd, s.byebye(t))
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	for _, snd := range s.senders {
		snd.conn.Close()
	}
	s.cfg.Log.Info(i18n.T("已发送 ssdp:byebye", "sent ssdp:byebye"))
}

func (s *Server) notifyLoop(ctx context.Context) {
	announce := func() {
		for _, snd := range s.senders {
			for _, t := range s.cfg.targets() {
				s.send(snd, s.alive(snd.iface.IP, t))
			}
		}
	}
	// UDP is lossy: announce a few times at startup.
	for i := 0; i < 3; i++ {
		announce()
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Duration(300+i*700) * time.Millisecond):
		}
	}
	tk := time.NewTicker(s.cfg.NotifyInterval)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
			announce()
		}
	}
}

func (s *Server) send(snd *sender, msg []byte) {
	dst := &net.UDPAddr{IP: groupIP, Port: Port}
	if _, err := snd.pc.WriteTo(msg, nil, dst); err != nil {
		s.cfg.Log.Debug(i18n.T("发送 NOTIFY 失败", "sending NOTIFY failed"), "iface", snd.iface.Name, "err", err)
	}
}

func (s *Server) alive(ip net.IP, t target) []byte {
	return []byte("NOTIFY * HTTP/1.1\r\n" +
		"HOST: " + Addr + "\r\n" +
		"CACHE-CONTROL: max-age=" + strconv.Itoa(s.cfg.MaxAge) + "\r\n" +
		"LOCATION: " + s.cfg.location(ip, t.descPath) + "\r\n" +
		"NT: " + t.nt + "\r\n" +
		"NTS: ssdp:alive\r\n" +
		"SERVER: " + s.cfg.Server + "\r\n" +
		"USN: " + t.usn + "\r\n" +
		"BOOTID.UPNP.ORG: " + strconv.Itoa(s.cfg.BootID) + "\r\n" +
		"CONFIGID.UPNP.ORG: " + strconv.Itoa(s.cfg.ConfigID) + "\r\n" +
		"\r\n")
}

func (s *Server) byebye(t target) []byte {
	return []byte("NOTIFY * HTTP/1.1\r\n" +
		"HOST: " + Addr + "\r\n" +
		"NT: " + t.nt + "\r\n" +
		"NTS: ssdp:byebye\r\n" +
		"USN: " + t.usn + "\r\n" +
		"BOOTID.UPNP.ORG: " + strconv.Itoa(s.cfg.BootID) + "\r\n" +
		"CONFIGID.UPNP.ORG: " + strconv.Itoa(s.cfg.ConfigID) + "\r\n" +
		"\r\n")
}

func (s *Server) readLoop(ctx context.Context) {
	buf := make([]byte, 4096)
	for {
		n, src, err := s.conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			s.cfg.Log.Debug(i18n.T("SSDP 读取错误", "SSDP read error"), "err", err)
			continue
		}
		req, err := parseRequest(buf[:n])
		if err != nil || req.Method != "M-SEARCH" {
			continue // NOTIFYs from other devices, junk
		}
		s.handleSearch(ctx, req, src)
	}
}

func (s *Server) handleSearch(ctx context.Context, req *http.Request, src *net.UDPAddr) {
	if !strings.Contains(req.Header.Get("MAN"), "ssdp:discover") {
		return
	}
	st := req.Header.Get("ST")
	matches := match(s.cfg.targets(), st)
	if len(matches) == 0 {
		return
	}
	ifc, _ := netif.ForPeer(s.cfg.Ifaces, src.IP)
	s.cfg.Log.Debug(i18n.T("收到 M-SEARCH", "M-SEARCH received"), "from", src, "st", st, "ua", req.Header.Get("USER-AGENT"), "reply_ip", ifc.IP)

	mx, _ := strconv.Atoi(strings.TrimSpace(req.Header.Get("MX")))
	mx = max(1, min(mx, 3))
	delay := rand.N(time.Duration(mx) * time.Second / 2)
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		for _, t := range matches {
			if _, err := s.conn.WriteToUDP(s.response(ifc.IP, t), src); err != nil {
				s.cfg.Log.Debug(i18n.T("回复 M-SEARCH 失败", "replying to M-SEARCH failed"), "to", src, "err", err)
				return
			}
		}
	}()
}

func (s *Server) response(ip net.IP, t target) []byte {
	return []byte("HTTP/1.1 200 OK\r\n" +
		"CACHE-CONTROL: max-age=" + strconv.Itoa(s.cfg.MaxAge) + "\r\n" +
		"DATE: " + time.Now().UTC().Format(http.TimeFormat) + "\r\n" +
		"EXT:\r\n" +
		"LOCATION: " + s.cfg.location(ip, t.descPath) + "\r\n" +
		"SERVER: " + s.cfg.Server + "\r\n" +
		"ST: " + t.nt + "\r\n" +
		"USN: " + t.usn + "\r\n" +
		"BOOTID.UPNP.ORG: " + strconv.Itoa(s.cfg.BootID) + "\r\n" +
		"CONFIGID.UPNP.ORG: " + strconv.Itoa(s.cfg.ConfigID) + "\r\n" +
		"Content-Length: 0\r\n" +
		"\r\n")
}

// match returns the targets an M-SEARCH ST asks for. For versioned URNs a
// search for an older or equal version matches, and the reply echoes the ST.
func match(targets []target, st string) []target {
	st = strings.TrimSpace(st)
	if st == "ssdp:all" {
		return targets
	}
	var out []target
	for _, t := range targets {
		if t.nt == st {
			out = append(out, t)
			continue
		}
		if strings.HasPrefix(st, "urn:") {
			tBase, tVer, ok1 := splitVersion(t.nt)
			sBase, sVer, ok2 := splitVersion(st)
			if ok1 && ok2 && tBase == sBase && sVer <= tVer {
				uuidPart, _, _ := strings.Cut(t.usn, "::")
				out = append(out, target{st, uuidPart + "::" + st, t.descPath})
			}
		}
	}
	return out
}

func splitVersion(urn string) (base string, ver int, ok bool) {
	i := strings.LastIndexByte(urn, ':')
	if i < 0 {
		return "", 0, false
	}
	v, err := strconv.Atoi(urn[i+1:])
	if err != nil {
		return "", 0, false
	}
	return urn[:i], v, true
}

// parseRequest parses an SSDP datagram ("M-SEARCH * HTTP/1.1" / "NOTIFY * ...").
// Some clients omit the final blank line, which net/http would treat as a
// truncated header block, so one is appended.
func parseRequest(b []byte) (*http.Request, error) {
	s := string(b)
	if !strings.HasSuffix(s, "\r\n\r\n") && !strings.HasSuffix(s, "\n\n") {
		s += "\r\n\r\n"
	}
	return http.ReadRequest(bufio.NewReader(strings.NewReader(s)))
}
