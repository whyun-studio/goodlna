package dmr

import (
	"encoding/xml"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/whyun-studio/goodlna/internal/i18n"
	"github.com/whyun-studio/goodlna/internal/player"
	"github.com/whyun-studio/goodlna/internal/upnp"
)

// Player is what the renderer needs from mpv (an interface so tests can fake it).
type Player interface {
	Load(url, title string, start float64) error
	SetPause(bool) error
	Stop() error
	Seek(sec float64) error
	SetVolume(int) error
	SetMute(bool) error
	Status() player.Status
	Events() <-chan player.Event
}

// AVTransport states.
const (
	stateNoMedia       = "NO_MEDIA_PRESENT"
	stateStopped       = "STOPPED"
	statePlaying       = "PLAYING"
	statePaused        = "PAUSED_PLAYBACK"
	stateTransitioning = "TRANSITIONING"
)

// Renderer implements AVTransport, RenderingControl and ConnectionManager.
type Renderer struct {
	dev *Device
	p   Player
	log *slog.Logger

	avtEvents *upnp.Subscriptions
	rcsEvents *upnp.Subscriptions
	cmsEvents *upnp.Subscriptions

	mu          sync.Mutex
	uri, meta   string
	title       string
	state       string
	status      string // TransportStatus
	pendingSeek float64
	volume      int
	mute        bool
	lastAVT     string
	lastRCS     string
}

func New(dev *Device, p Player, log *slog.Logger) *Renderer {
	server := upnp.ServerHeader(dev.Version)
	st := p.Status()
	r := &Renderer{
		dev:       dev,
		p:         p,
		log:       log,
		avtEvents: upnp.NewSubscriptions(log, server),
		rcsEvents: upnp.NewSubscriptions(log, server),
		cmsEvents: upnp.NewSubscriptions(log, server),
		state:     stateNoMedia,
		status:    "OK",
		volume:    st.Volume,
		mute:      st.Mute,
	}
	r.lastAVT, r.lastRCS = r.avtLastChange(), r.rcsLastChange()
	go r.watch()
	return r
}

// Register adds the renderer routes (under /dmr/) to mux.
func (r *Renderer) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET "+DescPath, upnp.XMLFile(r.dev.descXML()))
	mux.HandleFunc("GET /dmr/scpd/AVTransport.xml", upnp.XMLFile(avtSCPD))
	mux.HandleFunc("GET /dmr/scpd/RenderingControl.xml", upnp.XMLFile(rcsSCPD))
	mux.HandleFunc("GET /dmr/scpd/ConnectionManager.xml", upnp.XMLFile([]byte(upnp.ConnectionManagerSCPD)))
	mux.HandleFunc("POST /dmr/ctl/AVTransport", upnp.ControlHandler(AVTType, r.avTransport, r.log.Debug))
	mux.HandleFunc("POST /dmr/ctl/RenderingControl", upnp.ControlHandler(RCSType, r.renderingControl, r.log.Debug))
	mux.HandleFunc("POST /dmr/ctl/ConnectionManager", upnp.ControlHandler(CMSType, r.connectionManager, r.log.Debug))
	mux.HandleFunc("/dmr/evt/AVTransport", func(w http.ResponseWriter, req *http.Request) {
		r.avtEvents.Handle(w, req, func() []upnp.KV {
			r.mu.Lock()
			defer r.mu.Unlock()
			return []upnp.KV{{K: "LastChange", V: r.avtLastChange()}}
		})
	})
	mux.HandleFunc("/dmr/evt/RenderingControl", func(w http.ResponseWriter, req *http.Request) {
		r.rcsEvents.Handle(w, req, func() []upnp.KV {
			r.mu.Lock()
			defer r.mu.Unlock()
			return []upnp.KV{{K: "LastChange", V: r.rcsLastChange()}}
		})
	})
	mux.HandleFunc("/dmr/evt/ConnectionManager", func(w http.ResponseWriter, req *http.Request) {
		r.cmsEvents.Handle(w, req, func() []upnp.KV {
			return []upnp.KV{{K: "SourceProtocolInfo", V: ""}, {K: "SinkProtocolInfo", V: sinkProtocolInfo}, {K: "CurrentConnectionIDs", V: "0"}}
		})
	})
}

// watch turns player events into transport state changes.
func (r *Renderer) watch() {
	for ev := range r.p.Events() {
		st := r.p.Status()
		r.mu.Lock()
		switch ev.Kind {
		case player.EventLoaded:
			if r.state == stateTransitioning {
				r.setState(statePlaying)
			}
			r.status = "OK"
		case player.EventEnded:
			r.log.Info(i18n.T("播放结束", "playback finished"), "title", r.title)
			r.setState(stateStopped)
		case player.EventFailed:
			r.status = "ERROR_OCCURRED"
			r.setState(stateStopped)
		case player.EventExited:
			if r.state != stateNoMedia {
				r.setState(stateStopped)
			}
		case player.EventChanged:
			// Reflect changes made in the mpv window (space bar, mouse wheel).
			if st.Running && !st.Idle {
				if st.Paused && r.state == statePlaying {
					r.setState(statePaused)
				} else if !st.Paused && r.state == statePaused {
					r.setState(statePlaying)
				}
			}
			r.volume, r.mute = st.Volume, st.Mute
		}
		r.notifyLocked()
		r.mu.Unlock()
	}
}

// Shutdown tells control points that playback has stopped, before the
// renderer goes away (quit, or a restart after a settings change). Without it
// a phone keeps showing "casting" for a renderer that no longer exists.
func (r *Renderer) Shutdown(timeout time.Duration) {
	r.mu.Lock()
	active := r.state != stateNoMedia && r.state != stateStopped
	if active {
		r.setState(stateStopped)
		r.lastAVT = r.avtLastChange()
	}
	avt := r.lastAVT
	r.mu.Unlock()
	if !active {
		return
	}
	r.log.Info(i18n.T("投屏接收停止，通知手机播放已结束", "renderer stopping, telling phones playback has ended"), "subscribers", r.avtEvents.Count())
	r.avtEvents.NotifyAndWait([]upnp.KV{{K: "LastChange", V: avt}}, timeout)
}

func (r *Renderer) setState(s string) {
	if r.state != s {
		r.log.Debug(i18n.T("传输状态", "transport state"), "from", r.state, "to", s)
		r.state = s
	}
}

// notifyLocked sends LastChange events for whatever changed since the last one.
func (r *Renderer) notifyLocked() {
	if avt := r.avtLastChange(); avt != r.lastAVT {
		r.lastAVT = avt
		r.avtEvents.Notify([]upnp.KV{{K: "LastChange", V: avt}})
	}
	if rcs := r.rcsLastChange(); rcs != r.lastRCS {
		r.lastRCS = rcs
		r.rcsEvents.Notify([]upnp.KV{{K: "LastChange", V: rcs}})
	}
}

func (r *Renderer) transportActions() string {
	switch r.state {
	case statePlaying:
		return "Pause,Stop,Seek"
	case statePaused:
		return "Play,Stop,Seek"
	case stateStopped:
		return "Play,Seek"
	case stateTransitioning:
		return "Stop"
	}
	return ""
}

func (r *Renderer) avtLastChange() string {
	st := r.p.Status()
	dur := "0:00:00"
	if r.state != stateNoMedia && r.state != stateStopped && st.Duration > 0 {
		dur = fmtTime(st.Duration)
	}
	tracks := "0"
	if r.uri != "" {
		tracks = "1"
	}
	v := func(name, val string) string { return `<` + name + ` val="` + upnp.Escape(val) + `"/>` }
	return `<Event xmlns="urn:schemas-upnp-org:metadata-1-0/AVT/"><InstanceID val="0">` +
		v("TransportState", r.state) + v("TransportStatus", r.status) + v("TransportPlaySpeed", "1") +
		v("CurrentTransportActions", r.transportActions()) +
		v("AVTransportURI", r.uri) + v("AVTransportURIMetaData", r.meta) +
		v("CurrentTrackURI", r.uri) + v("CurrentTrackMetaData", r.meta) +
		v("CurrentTrackDuration", dur) + v("CurrentMediaDuration", dur) +
		v("NumberOfTracks", tracks) + v("CurrentTrack", tracks) +
		v("PlaybackStorageMedium", "NETWORK") + v("CurrentPlayMode", "NORMAL") +
		`</InstanceID></Event>`
}

func (r *Renderer) rcsLastChange() string {
	mute := "0"
	if r.mute {
		mute = "1"
	}
	return `<Event xmlns="urn:schemas-upnp-org:metadata-1-0/RCS/"><InstanceID val="0">` +
		`<Volume channel="Master" val="` + strconv.Itoa(r.volume) + `"/>` +
		`<Mute channel="Master" val="` + mute + `"/>` +
		`<PresetNameList val="FactoryDefaults"/>` +
		`</InstanceID></Event>`
}

var (
	errInstance = &upnp.Error{Code: upnp.ErrInvalidInstanceID, Desc: "Invalid InstanceID"}
	errAction   = &upnp.Error{Code: upnp.ErrInvalidAction, Desc: "Invalid Action"}
	errArgs     = &upnp.Error{Code: upnp.ErrInvalidArgs, Desc: "Invalid Args"}
	errNoMedia  = &upnp.Error{Code: upnp.ErrNoContents, Desc: "No contents"}
	errTransNA  = &upnp.Error{Code: upnp.ErrTransitionNA, Desc: "Transition not available"}
)

func checkInstance(args map[string]string) error {
	if strings.TrimSpace(args["InstanceID"]) != "0" {
		return errInstance
	}
	return nil
}

func (r *Renderer) avTransport(hr *http.Request, req upnp.Request) ([]upnp.KV, error) {
	if err := checkInstance(req.Args); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	defer r.notifyLocked()

	switch req.Action {
	case "SetAVTransportURI":
		return nil, r.setURI(hr, req.Args["CurrentURI"], req.Args["CurrentURIMetaData"])
	case "Play":
		return nil, r.play()
	case "Pause":
		if r.state != statePlaying && r.state != stateTransitioning {
			return nil, errTransNA
		}
		if err := r.p.SetPause(true); err != nil {
			return nil, err
		}
		r.setState(statePaused)
		return nil, nil
	case "Stop":
		if r.state == stateNoMedia {
			return nil, nil
		}
		if err := r.p.Stop(); err != nil {
			return nil, err
		}
		r.setState(stateStopped)
		return nil, nil
	case "Seek":
		return nil, r.seek(req.Args["Unit"], req.Args["Target"])
	case "Next", "Previous":
		return nil, nil
	case "GetTransportInfo":
		return []upnp.KV{{K: "CurrentTransportState", V: r.state}, {K: "CurrentTransportStatus", V: r.status}, {K: "CurrentSpeed", V: "1"}}, nil
	case "GetPositionInfo":
		return r.positionInfo(), nil
	case "GetMediaInfo":
		tracks, dur := "0", "0:00:00"
		if r.uri != "" {
			tracks = "1"
		}
		if st := r.p.Status(); st.Duration > 0 && r.state != stateStopped && r.state != stateNoMedia {
			dur = fmtTime(st.Duration)
		}
		return []upnp.KV{
			{K: "NrTracks", V: tracks}, {K: "MediaDuration", V: dur},
			{K: "CurrentURI", V: r.uri}, {K: "CurrentURIMetaData", V: r.meta},
			{K: "NextURI", V: ""}, {K: "NextURIMetaData", V: ""},
			{K: "PlayMedium", V: "NETWORK"}, {K: "RecordMedium", V: "NOT_IMPLEMENTED"}, {K: "WriteStatus", V: "NOT_IMPLEMENTED"},
		}, nil
	case "GetDeviceCapabilities":
		return []upnp.KV{{K: "PlayMedia", V: "NETWORK"}, {K: "RecMedia", V: "NOT_IMPLEMENTED"}, {K: "RecQualityModes", V: "NOT_IMPLEMENTED"}}, nil
	case "GetTransportSettings":
		return []upnp.KV{{K: "PlayMode", V: "NORMAL"}, {K: "RecQualityMode", V: "NOT_IMPLEMENTED"}}, nil
	case "GetCurrentTransportActions":
		return []upnp.KV{{K: "Actions", V: r.transportActions()}}, nil
	}
	return nil, errAction
}

func (r *Renderer) setURI(hr *http.Request, uri, meta string) error {
	uri = strings.TrimSpace(uri)
	if uri == "" {
		if r.state != stateNoMedia {
			r.p.Stop()
		}
		r.uri, r.meta, r.title = "", "", ""
		r.setState(stateNoMedia)
		return nil
	}
	same := uri == r.uri
	r.uri, r.meta, r.title = uri, meta, didlTitle(meta)
	r.pendingSeek = 0
	r.status = "OK"
	r.log.Info(i18n.T("收到投屏", "cast received"), "title", r.title, "uri", uri, "from", hr.RemoteAddr, "ua", hr.UserAgent())

	switch r.state {
	case statePlaying, stateTransitioning:
		// Spec: a new URI while playing keeps playing (the new one).
		if same {
			return nil
		}
		if err := r.p.Load(r.uri, r.title, 0); err != nil {
			return r.loadFailed(err)
		}
		r.setState(stateTransitioning)
	case statePaused:
		if !same {
			r.p.Stop()
			r.setState(stateStopped)
		}
	default:
		r.setState(stateStopped)
	}
	return nil
}

func (r *Renderer) play() error {
	switch r.state {
	case stateNoMedia:
		return errNoMedia
	case statePaused:
		if err := r.p.SetPause(false); err != nil {
			return err
		}
		r.setState(statePlaying)
		return nil
	case statePlaying, stateTransitioning:
		return nil
	}
	if err := r.p.Load(r.uri, r.title, r.pendingSeek); err != nil {
		return r.loadFailed(err)
	}
	r.pendingSeek = 0
	r.setState(stateTransitioning)
	return nil
}

func (r *Renderer) loadFailed(err error) error {
	r.log.Error(i18n.T("无法启动播放", "cannot start playback"), "err", err)
	r.status = "ERROR_OCCURRED"
	r.setState(stateStopped)
	return &upnp.Error{Code: upnp.ErrActionFailed, Desc: err.Error()}
}

func (r *Renderer) seek(unit, target string) error {
	switch unit {
	case "REL_TIME", "ABS_TIME":
	case "TRACK_NR":
		return nil // single-track transport
	default:
		return &upnp.Error{Code: upnp.ErrSeekModeNotSupport, Desc: "Seek mode not supported"}
	}
	sec, err := parseTime(target)
	if err != nil {
		return &upnp.Error{Code: upnp.ErrIllegalSeekTarget, Desc: "Illegal seek target"}
	}
	switch r.state {
	case stateNoMedia:
		return errTransNA
	case stateStopped:
		r.pendingSeek = sec // applied by the next Play
		return nil
	}
	return r.p.Seek(sec)
}

func (r *Renderer) positionInfo() []upnp.KV {
	st := r.p.Status()
	pos, dur := "0:00:00", "0:00:00"
	if r.state == statePlaying || r.state == statePaused || r.state == stateTransitioning {
		pos = fmtTime(st.Position)
		if st.Duration > 0 {
			dur = fmtTime(st.Duration)
		}
	}
	track := "0"
	if r.uri != "" {
		track = "1"
	}
	return []upnp.KV{
		{K: "Track", V: track}, {K: "TrackDuration", V: dur},
		{K: "TrackMetaData", V: r.meta}, {K: "TrackURI", V: r.uri},
		{K: "RelTime", V: pos}, {K: "AbsTime", V: pos},
		{K: "RelCount", V: "2147483647"}, {K: "AbsCount", V: "2147483647"},
	}
}

func (r *Renderer) renderingControl(_ *http.Request, req upnp.Request) ([]upnp.KV, error) {
	if err := checkInstance(req.Args); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	defer r.notifyLocked()

	switch req.Action {
	case "GetVolume":
		return []upnp.KV{{K: "CurrentVolume", V: strconv.Itoa(r.volume)}}, nil
	case "SetVolume":
		v, err := strconv.Atoi(strings.TrimSpace(req.Args["DesiredVolume"]))
		if err != nil || v < 0 || v > 100 {
			return nil, errArgs
		}
		if err := r.p.SetVolume(v); err != nil {
			return nil, err
		}
		r.volume = v
		return nil, nil
	case "GetMute":
		m := "0"
		if r.mute {
			m = "1"
		}
		return []upnp.KV{{K: "CurrentMute", V: m}}, nil
	case "SetMute":
		m, ok := parseBool(req.Args["DesiredMute"])
		if !ok {
			return nil, errArgs
		}
		if err := r.p.SetMute(m); err != nil {
			return nil, err
		}
		r.mute = m
		return nil, nil
	case "ListPresets":
		return []upnp.KV{{K: "CurrentPresetNameList", V: "FactoryDefaults"}}, nil
	case "SelectPreset":
		return nil, nil
	}
	return nil, errAction
}

func (r *Renderer) connectionManager(_ *http.Request, req upnp.Request) ([]upnp.KV, error) {
	switch req.Action {
	case "GetProtocolInfo":
		return []upnp.KV{{K: "Source", V: ""}, {K: "Sink", V: sinkProtocolInfo}}, nil
	case "GetCurrentConnectionIDs":
		return []upnp.KV{{K: "ConnectionIDs", V: "0"}}, nil
	case "GetCurrentConnectionInfo":
		if strings.TrimSpace(req.Args["ConnectionID"]) != "0" {
			return nil, &upnp.Error{Code: 706, Desc: "Invalid connection reference"}
		}
		return []upnp.KV{
			{K: "RcsID", V: "0"}, {K: "AVTransportID", V: "0"}, {K: "ProtocolInfo", V: ""},
			{K: "PeerConnectionManager", V: ""}, {K: "PeerConnectionID", V: "-1"},
			{K: "Direction", V: "Input"}, {K: "Status", V: "OK"},
		}, nil
	}
	return nil, errAction
}

// fmtTime formats seconds as H:MM:SS (DLNA's H+:MM:SS).
func fmtTime(sec float64) string {
	if sec < 0 || math.IsNaN(sec) {
		sec = 0
	}
	s := int(sec)
	return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
}

// parseTime parses H+:MM:SS[.fff], MM:SS or plain seconds.
func parseTime(s string) (float64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("empty time")
	}
	parts := strings.Split(s, ":")
	if len(parts) > 3 {
		return 0, fmt.Errorf("bad time %q", s)
	}
	var total float64
	for _, p := range parts {
		v, err := strconv.ParseFloat(p, 64)
		if err != nil || v < 0 {
			return 0, fmt.Errorf("bad time %q", s)
		}
		total = total*60 + v
	}
	return total, nil
}

func parseBool(s string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes":
		return true, true
	case "0", "false", "no":
		return false, true
	}
	return false, false
}

// didlTitle extracts dc:title from DIDL-Lite metadata, if any.
func didlTitle(meta string) string {
	if meta == "" {
		return ""
	}
	var d struct {
		Items []struct {
			Title string `xml:"title"`
		} `xml:"item"`
	}
	if xml.Unmarshal([]byte(meta), &d) != nil || len(d.Items) == 0 {
		return ""
	}
	return strings.TrimSpace(d.Items[0].Title)
}
