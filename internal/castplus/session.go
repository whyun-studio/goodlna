package castplus

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/whyun-studio/goodlna/internal/i18n"
)

const (
	controlMaxFrame   = 65000
	dialTimeout       = 5 * time.Second
	rtcpTimeout       = 2 * time.Second
	keepAliveInterval = 10 * time.Second
	negotiateTimeout  = 30 * time.Second
	dualMediaDevice   = 7 // his_device_type: video and audio on separate TCP connections
)

const (
	cseqAnnounce = 1
	cseqOptions  = 2
	cseqSetup    = 3
	cseqPlay     = 4
)

// session is one mirroring session after pairing: RTSP control, media,
// RTCP, the remote-control socket and the TS output.
type session struct {
	log         *slog.Logger
	peer, local net.IP
	p           *pake
	controlPort int
	hub         *hub
	onStreaming func()            // first key frame is ready for viewers
	onCrop      func(crop string) // the visible part of the picture changed; must not block

	ctrl      net.Conn
	encrypted bool

	geom  geometry   // last picture geometry seen, touched only by mux
	aud   audioTrack // touched only by mux
	clock mediaClock
	// buffer is the jitter buffer delay (0: none); latency is measured
	// against the phone's clock minus it.
	buffer time.Duration

	mu      sync.Mutex
	closers []io.Closer
	held    map[int]net.Listener // reserved media ports, released right before their dial
	failed  chan error           // fatal errors from helper goroutines
}

func (s *session) track(c io.Closer) {
	s.mu.Lock()
	s.closers = append(s.closers, c)
	s.mu.Unlock()
}

func (s *session) closeAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.closers {
		c.Close()
	}
	s.closers = nil
}

func (s *session) fail(err error) {
	select {
	case s.failed <- err:
	default:
	}
}

func (s *session) dial(localPort, remotePort int, timeout time.Duration) (net.Conn, error) {
	if localPort != 0 {
		s.release(localPort)
	}
	d := net.Dialer{Timeout: timeout, LocalAddr: &net.TCPAddr{IP: s.local, Port: localPort}}
	c, err := d.Dial("tcp4", net.JoinHostPort(s.peer.String(), strconv.Itoa(remotePort)))
	if err != nil {
		return nil, err
	}
	s.track(c)
	return c, nil
}

func writeFrame(w io.Writer, b []byte) error {
	frame := make([]byte, 4, 4+len(b))
	binary.BigEndian.PutUint32(frame, uint32(len(b)))
	_, err := w.Write(append(frame, b...))
	return err
}

func readFrame(r io.Reader, limit int) ([]byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := int(binary.BigEndian.Uint32(hdr[:]))
	if n == 0 || n > limit {
		return nil, fmt.Errorf("invalid frame length %d", n)
	}
	b := make([]byte, n)
	_, err := io.ReadFull(r, b)
	return b, err
}

func (s *session) send(msg string) error {
	b := []byte(msg)
	if s.encrypted {
		b = s.p.seal(b)
	}
	s.ctrl.SetWriteDeadline(time.Now().Add(dialTimeout))
	return writeFrame(s.ctrl, b)
}

// run drives the session until the phone stops, ctx is cancelled or
// something breaks.
func (s *session) run(ctx context.Context) error {
	s.failed = make(chan error, 1)
	defer s.closeAll()
	var err error
	if s.ctrl, err = s.dial(0, s.controlPort, dialTimeout); err != nil {
		return fmt.Errorf("control connection: %w", err)
	}
	if err := s.send(announceRequest()); err != nil {
		return err
	}

	frames := make(chan []byte)
	go func() {
		for {
			b, err := readFrame(s.ctrl, controlMaxFrame)
			if err != nil {
				s.fail(fmt.Errorf("control channel: %w", err))
				return
			}
			select {
			case frames <- b:
			case <-ctx.Done():
				return
			}
		}
	}()

	c := &controller{s: s, pending: map[int]string{}, nextCSeq: cseqPlay + 1}
	negotiate := time.NewTimer(negotiateTimeout)
	defer negotiate.Stop()
	var keepAlive <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-s.failed:
			return err
		case <-negotiate.C:
			if !c.playing {
				return errors.New("negotiation timed out")
			}
		case <-keepAlive:
			if err := c.keepAlive(); err != nil {
				return err
			}
		case b := <-frames:
			done, err := c.handle(b)
			if err != nil {
				return err
			}
			if done {
				return nil
			}
			if c.playing && keepAlive == nil {
				t := time.NewTicker(keepAliveInterval)
				defer t.Stop()
				keepAlive = t.C
			}
		}
	}
}

// controller is the RTSP state machine.
type controller struct {
	s            *session
	peerAccepted bool // phone answered our ANNOUNCE
	ackSent      bool // we answered the phone's ANNOUNCE
	setupSent    bool
	playing      bool
	devType      int
	mediaPort    int // our first local media port
	pending      map[int]string
	nextCSeq     int
}

func (c *controller) request(kind, msg string, cseq int) error {
	c.pending[cseq] = kind
	return c.s.send(msg)
}

func (c *controller) keepAlive() error {
	cseq := c.nextCSeq
	c.nextCSeq++
	return c.request("KEEPALIVE", keepAliveRequest(cseq), cseq)
}

// handle processes one control frame; done means the phone ended the session.
func (c *controller) handle(b []byte) (bool, error) {
	s := c.s
	if s.encrypted {
		plain, err := s.p.open(b)
		if err != nil {
			return false, err
		}
		b = plain
	}
	m, err := parseRTSP(b)
	if err != nil {
		return false, err
	}
	if !s.encrypted {
		return false, c.handlePlain(m)
	}
	if m.method == "" {
		return false, c.handleResponse(m)
	}
	switch m.method {
	case "OPTIONS":
		if err := s.send(optionsReply(m.cseq)); err != nil {
			return false, err
		}
		return false, c.request("OPTIONS", optionsRequest(cseqOptions), cseqOptions)
	case "GET_PARAMETER":
		return false, s.send(getParameterReply(m))
	case "SET_PARAMETER":
		return c.handleSetParameter(m)
	default:
		s.log.Debug("castplus: unhandled RTSP request", "method", m.method, "cseq", m.cseq)
		return false, s.send(fmt.Sprintf("RTSP/1.0 200 OK\r\nCseq: %d\r\n\r\n", m.cseq))
	}
}

func (c *controller) handlePlain(m *rtspMsg) error {
	s := c.s
	switch {
	case m.method == "" && m.status == 200 && m.cseq == cseqAnnounce:
		c.peerAccepted = true
	case m.method == "ANNOUNCE" && strings.Contains(strings.ToLower(m.fields["encrypt_description"]), "aes128ctr"):
		// Answered in plaintext; AES-CTR starts once both sides agreed.
		if err := s.send(okWithDate(m.cseq)); err != nil {
			return err
		}
		c.ackSent = true
	default:
		return fmt.Errorf("unexpected message before encryption was negotiated (method %q, status %d)", m.method, m.status)
	}
	if c.peerAccepted && c.ackSent {
		s.encrypted = true
		s.log.Debug("castplus: control channel encrypted")
	}
	return nil
}

func (c *controller) handleSetParameter(m *rtspMsg) (bool, error) {
	s := c.s
	if err := s.send(okWithDate(m.cseq)); err != nil {
		return false, err
	}
	if v, ok := m.fields["his_device_type"]; ok {
		c.devType = deviceType(v)
	}
	if v, ok := m.fields["his_video_formats"]; ok {
		s.log.Info(i18n.T("屏幕镜像：视频参数", "screen mirroring: video format"), "format", v)
	}
	if v, ok := m.fields["his_extended_field"]; ok {
		s.log.Debug("castplus: extended field", "value", v)
	}
	switch strings.ToUpper(m.fields["his_trigger_method"]) {
	case "":
	case "SETUP":
		if c.setupSent {
			return false, nil
		}
		port, err := s.reserveMediaPorts(c.devType == dualMediaDevice)
		if err != nil {
			return false, err
		}
		c.mediaPort, c.setupSent = port, true
		return false, c.request("SETUP", setupRequest(cseqSetup, port), cseqSetup)
	case "PLAY":
		cseq := c.nextCSeq
		c.nextCSeq++
		return false, c.request("PLAY", playRequest(cseq), cseq)
	case "PAUSE":
		cseq := c.nextCSeq
		c.nextCSeq++
		return false, c.request("PAUSE", simpleRequest("PAUSE", cseq), cseq)
	case "TEARDOWN":
		cseq := c.nextCSeq
		c.nextCSeq++
		c.request("TEARDOWN", simpleRequest("TEARDOWN", cseq), cseq)
		return true, nil
	case "SEND_EVENT_CHANGE":
		s.log.Debug("castplus: event change", "module", m.fields["module_id"], "event", m.fields["event"], "param", m.fields["param"])
	default:
		s.log.Debug("castplus: unknown trigger", "trigger", m.fields["his_trigger_method"])
	}
	return false, nil
}

func (c *controller) handleResponse(m *rtspMsg) error {
	s := c.s
	kind, ok := c.pending[m.cseq]
	if !ok {
		s.log.Debug("castplus: unsolicited RTSP response", "cseq", m.cseq, "status", m.status)
		return nil
	}
	delete(c.pending, m.cseq)
	if m.status != 200 {
		if kind == "SETUP" || kind == "PLAY" && !c.playing {
			return fmt.Errorf("phone rejected %s (status %d)", kind, m.status)
		}
		s.log.Debug("castplus: request failed", "kind", kind, "status", m.status)
		return nil
	}
	switch kind {
	case "SETUP":
		transport := m.fields["transport"]
		serverPort := transportPort(transport, "server_port")
		if serverPort == 0 {
			return fmt.Errorf("SETUP reply without server_port: %q", transport)
		}
		if err := s.connectMedia(c.mediaPort, serverPort, transportPort(transport, "rtcp_port"),
			transportPort(transport, "remotectl_port"), c.devType == dualMediaDevice); err != nil {
			return err
		}
		return c.request("PLAY", playRequest(cseqPlay), cseqPlay)
	case "PLAY":
		if !c.playing {
			s.log.Info(i18n.T("屏幕镜像：手机开始发送画面", "screen mirroring: phone started streaming"))
		}
		c.playing = true
	}
	return nil
}

// reserveMediaPorts picks a local port (and the next one for audio when
// dual) for the media connections, which SETUP announces before they are
// made, and keeps them bound until they are
// dialed. Releasing them early lets another connection take them: on
// machines whose dynamic port range is low, the RTCP dial (local port 0)
// was handed exactly the audio port.
func (s *session) reserveMediaPorts(dual bool) (int, error) {
	for range 16 {
		l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: s.local})
		if err != nil {
			return 0, err
		}
		port := l.Addr().(*net.TCPAddr).Port
		held := map[int]net.Listener{port: l}
		if dual {
			l2, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: s.local, Port: port + 1})
			if err != nil {
				l.Close()
				continue
			}
			held[port+1] = l2
		}
		s.mu.Lock()
		s.held = held
		for _, l := range held {
			s.closers = append(s.closers, l)
		}
		s.mu.Unlock()
		return port, nil
	}
	return 0, errors.New("no adjacent free TCP ports for video and audio")
}

// release frees a reserved port so it can be bound for a dial.
func (s *session) release(port int) {
	s.mu.Lock()
	l := s.held[port]
	delete(s.held, port)
	s.mu.Unlock()
	if l != nil {
		l.Close()
	}
}

func (s *session) connectMedia(localPort, serverPort, rtcpPort, rcPort int, dual bool) error {
	if rtcpPort != 0 {
		s.startRTCP(rtcpPort)
	}
	units := make(chan *unit, 64)
	done := make(chan struct{})
	s.track(closerFunc(func() error { close(done); return nil }))
	start := func(c net.Conn, video bool, label string) {
		go func() {
			err := readMedia(c, video, s.p, units, done, func(err error) {
				s.log.Debug("castplus: bad media packet", "stream", label, "err", err)
			})
			if video {
				s.fail(fmt.Errorf("video connection: %w", err))
			} else if err != nil {
				s.log.Debug("castplus: audio connection ended", "err", err)
			}
		}()
	}
	if dual {
		a, err := s.dial(localPort+1, serverPort, dialTimeout)
		if err != nil {
			return fmt.Errorf("audio connection: %w", err)
		}
		start(a, false, "audio")
	}
	v, err := s.dial(localPort, serverPort, dialTimeout)
	if err != nil {
		return fmt.Errorf("video connection: %w", err)
	}
	start(v, true, "video")
	if rcPort != 0 {
		rc, err := s.dial(0, rcPort, dialTimeout)
		if err != nil {
			s.log.Debug("castplus: remote-control connection failed", "err", err)
		} else {
			go io.Copy(io.Discard, rc) // reverse input (touch on the PC) is not implemented
		}
	}
	go s.mux(units, done)
	return nil
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

// RTCP probes: 44-byte RTCP-like packets, encrypted like control frames.
func rtcpProbe(typ byte, tag string, stamp uint64) []byte {
	b := make([]byte, 44)
	b[0], b[1], b[3] = 0x80, typ, 44
	copy(b[8:12], tag)
	binary.BigEndian.PutUint64(b[12:], stamp)
	return b
}

func (s *session) startRTCP(port int) {
	c, err := s.dial(0, port, rtcpTimeout)
	if err != nil {
		s.log.Debug("castplus: RTCP connection failed", "err", err)
		return
	}
	var wmu sync.Mutex
	write := func(b []byte) {
		wmu.Lock()
		defer wmu.Unlock()
		c.SetWriteDeadline(time.Now().Add(rtcpTimeout))
		writeFrame(c, s.p.seal(b))
	}
	start := time.Now()
	ping := func() uint64 {
		t := uint64(time.Since(start).Milliseconds()) + 1
		write(rtcpProbe(205, "ping", t))
		return t
	}
	last := ping()
	write(rtcpProbe(207, "diff", uint64(time.Now().UnixMilli())))
	go func() {
		replies := 0
		for {
			b, err := readFrame(c, 4096)
			if err != nil {
				return
			}
			plain, err := s.p.open(b)
			if err != nil || len(plain) < 8 || plain[0]>>6 != 2 {
				continue
			}
			if len(plain) >= 20 && plain[1] == 205 && string(plain[8:12]) == "ping" &&
				binary.BigEndian.Uint64(plain[12:]) == last && replies < 5 {
				replies++
				if replies < 5 {
					last = ping()
				}
			}
		}
	}()
}

func isADTS(b []byte) bool { return len(b) > 7 && b[0] == 0xff && b[1]&0xf6 == 0xf0 }

// mux turns units into TS, starting at the first key frame. The PMT lists
// AAC audio unless the phone's first audio frame says otherwise: silence
// fills in until the phone sends any, so there is no need to wait for it.
// Units pass through the jitter buffer (see jitter.go) on the way.
func (s *session) mux(units <-chan *unit, done <-chan struct{}) {
	var (
		m         *tsMuxer
		began     time.Time
		audioOK   = true
		audioSeen bool
		jq        = jitterQueue{delay: s.buffer}
	)
	tick := time.NewTicker(silenceTick)
	defer tick.Stop()
	release := time.NewTimer(time.Hour)
	defer release.Stop()
	out := func(u *unit, now time.Time) {
		if m == nil {
			if !u.video || !u.key {
				return
			}
			m, began = newTSMuxer(audioOK), now
			s.emit(m, u, true, now)
			s.onStreaming()
			return
		}
		s.emit(m, u, false, now)
	}
	for {
		for now := time.Now(); ; {
			wait, ok := jq.due(&s.clock, now)
			if !ok {
				break
			}
			if wait > 0 {
				release.Reset(wait)
				break
			}
			out(jq.pop(), now)
		}
		select {
		case <-done:
			return
		case <-release.C:
		case now := <-tick.C:
			if m != nil {
				s.fillSilence(m, began, now)
			}
		case u := <-units:
			now := time.Now()
			s.clock.observe(u.pts, now)
			if !u.video && !audioSeen {
				audioSeen = true
				if isADTS(u.data) {
					s.log.Debug("castplus: audio is AAC (ADTS)")
				} else {
					s.log.Warn(i18n.T("屏幕镜像：无法识别的音频格式，只播放画面", "screen mirroring: unrecognized audio format, playing video only"),
						"prefix", fmt.Sprintf("% x", u.data[:min(len(u.data), 8)]))
					if m == nil {
						audioOK = false
					}
				}
			}
			jq.push(u, now)
		}
	}
}

func (s *session) emit(m *tsMuxer, u *unit, forceKey bool, now time.Time) {
	if !u.video {
		s.emitAudio(m, u, now)
		return
	}
	s.trackGeometry(u)
	if u.key || forceKey {
		s.hub.write(append(m.psi(), m.pes(u)...), true)
		return
	}
	s.hub.write(m.pes(u), false)
}

// geometry is what the phone is sending: the encoded size (from the SPS)
// and the orientation metadata from the RTP extension.
type geometry struct {
	width, height int
	disp          displayInfo
}

// trackGeometry follows the phone's orientation. A new SPS size needs nothing
// from us (mpv reconfigures, and resizes the window), but the phones seen so
// far keep encoding a portrait frame and letterbox the landscape screen in
// it; then the black bars are cropped away.
func (s *session) trackGeometry(u *unit) {
	g := s.geom
	if u.key {
		if nal := findSPS(u.data); nal != nil {
			if w, h, err := spsSize(nal); err == nil {
				g.width, g.height = w, h
			} else {
				s.log.Debug("castplus: cannot read SPS", "err", err)
			}
		}
	}
	if u.disp != (displayInfo{}) {
		g.disp = u.disp
	}
	if g == s.geom {
		return
	}
	prev := s.geom
	s.geom = g
	if g.width != prev.width || g.height != prev.height {
		orient := i18n.T("竖屏", "portrait")
		if g.width > g.height {
			orient = i18n.T("横屏", "landscape")
		}
		s.log.Info(i18n.T("屏幕镜像：画面尺寸", "screen mirroring: picture size"),
			"size", fmt.Sprintf("%dx%d", g.width, g.height), "orientation", orient)
	}
	if g.disp != prev.disp {
		s.log.Debug("castplus: display info", "rotation", g.disp.rotation, "mode", g.disp.mode,
			"size", fmt.Sprintf("%dx%d", g.disp.width, g.disp.height))
	}
	if c := letterboxCrop(g); c != letterboxCrop(prev) {
		if c == "" {
			s.log.Info(i18n.T("屏幕镜像：手机转回竖屏", "screen mirroring: phone back in portrait"))
		} else {
			s.log.Info(i18n.T("屏幕镜像：手机横屏，裁掉上下黑边", "screen mirroring: phone in landscape, cropping the black bars"), "crop", c)
		}
		if s.onCrop != nil {
			s.onCrop(c)
		}
	}
}

// letterboxCrop returns the mpv video-crop for the landscape picture inside
// a portrait frame ("" for none). The RTP extension says the phone is
// rotated and gives its screen size; the frame keeps the portrait size, so
// the screen is scaled to the frame's width and centered.
func letterboxCrop(g geometry) string {
	d := g.disp
	if (d.rotation != 90 && d.rotation != 270) || g.width <= 0 || g.width >= g.height || d.width <= 0 || d.height <= 0 {
		return ""
	}
	long, short := max(d.width, d.height), min(d.width, d.height)
	h := g.width * short / long &^ 1
	if h <= 0 || h >= g.height {
		return ""
	}
	return fmt.Sprintf("%dx%d+0+%d", g.width, h, (g.height-h)/2&^1)
}
