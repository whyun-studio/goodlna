package dmr

import (
	"encoding/xml"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/whyun-studio/goodlna/internal/player"
	"github.com/whyun-studio/goodlna/internal/upnp"
)

// fakePlayer records calls and lets tests inject events.
type fakePlayer struct {
	mu     sync.Mutex
	calls  []string
	st     player.Status
	events chan player.Event
}

func newFake() *fakePlayer {
	return &fakePlayer{st: player.Status{Idle: true, Volume: 80}, events: make(chan player.Event, 16)}
}

func (f *fakePlayer) rec(s string) {
	f.mu.Lock()
	f.calls = append(f.calls, s)
	f.mu.Unlock()
}

func (f *fakePlayer) Load(url, title string, start float64) error {
	f.rec(fmt.Sprintf("load %s %q %g", url, title, start))
	f.mu.Lock()
	f.st = player.Status{Running: true, Volume: f.st.Volume, Mute: f.st.Mute, Duration: 125}
	f.mu.Unlock()
	return nil
}
func (f *fakePlayer) SetPause(p bool) error {
	f.rec(fmt.Sprintf("pause %v", p))
	f.mu.Lock()
	f.st.Paused = p
	f.mu.Unlock()
	return nil
}
func (f *fakePlayer) Stop() error                 { f.rec("stop"); return nil }
func (f *fakePlayer) Seek(s float64) error        { f.rec(fmt.Sprintf("seek %g", s)); return nil }
func (f *fakePlayer) SetVolume(v int) error       { f.rec(fmt.Sprintf("volume %d", v)); return nil }
func (f *fakePlayer) SetMute(m bool) error        { f.rec(fmt.Sprintf("mute %v", m)); return nil }
func (f *fakePlayer) Events() <-chan player.Event { return f.events }
func (f *fakePlayer) Status() player.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.st
}
func (f *fakePlayer) Calls() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, "; ")
}

func setup(t *testing.T) (*httptest.Server, *fakePlayer, *Renderer) {
	t.Helper()
	fp := newFake()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	r := New(&Device{UUID: "11111111-2222-4333-8444-555555555555", FriendlyName: "测试投屏", Version: "t"}, fp, log)
	mux := http.NewServeMux()
	r.Register(mux)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts, fp, r
}

func soap(t *testing.T, ts *httptest.Server, svc, action string, args ...upnp.KV) (int, map[string]string, string) {
	t.Helper()
	var b strings.Builder
	b.WriteString(`<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:` + action + ` xmlns:u="urn:schemas-upnp-org:service:` + svc + `:1">`)
	for _, a := range args {
		b.WriteString("<" + a.K + ">" + upnp.Escape(a.V) + "</" + a.K + ">")
	}
	b.WriteString(`</u:` + action + `></s:Body></s:Envelope>`)
	req, _ := http.NewRequest("POST", ts.URL+"/dmr/ctl/"+svc, strings.NewReader(b.String()))
	req.Header.Set("SOAPACTION", `"urn:schemas-upnp-org:service:`+svc+`:1#`+action+`"`)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return resp.StatusCode, nil, string(body)
	}
	parsed, err := upnp.ParseSOAP(strings.NewReader(string(body)), "")
	if err != nil {
		t.Fatalf("%s response: %v\n%s", action, err, body)
	}
	return 200, parsed.Args, string(body)
}

var id0 = upnp.KV{K: "InstanceID", V: "0"}

func transportState(t *testing.T, ts *httptest.Server) string {
	t.Helper()
	_, out, body := soap(t, ts, "AVTransport", "GetTransportInfo", id0)
	if out == nil {
		t.Fatalf("GetTransportInfo: %s", body)
	}
	return out["CurrentTransportState"]
}

func waitState(t *testing.T, ts *httptest.Server, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		got := transportState(t, ts)
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("state %s, want %s", got, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

const meta = `<DIDL-Lite xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/" xmlns:dc="http://purl.org/dc/elements/1.1/"><item id="1" parentID="0" restricted="1"><dc:title>第1集, 片头 &amp; 正片</dc:title></item></DIDL-Lite>`

func TestCastFlow(t *testing.T) {
	ts, fp, _ := setup(t)

	if s := transportState(t, ts); s != "NO_MEDIA_PRESENT" {
		t.Fatalf("initial %s", s)
	}
	if code, _, body := soap(t, ts, "AVTransport", "Play", id0, upnp.KV{K: "Speed", V: "1"}); code != 500 || !strings.Contains(body, "<errorCode>702</errorCode>") {
		t.Fatalf("Play without media: %d %s", code, body)
	}

	uri := "http://192.168.6.20:9000/video.mp4?a=1&b=2"
	if code, _, body := soap(t, ts, "AVTransport", "SetAVTransportURI", id0,
		upnp.KV{K: "CurrentURI", V: uri}, upnp.KV{K: "CurrentURIMetaData", V: meta}); code != 200 {
		t.Fatalf("SetAVTransportURI: %d %s", code, body)
	}
	waitState(t, ts, "STOPPED")
	if fp.Calls() != "" {
		t.Fatalf("SetAVTransportURI alone must not start playback: %s", fp.Calls())
	}

	// A seek while stopped becomes the start position of the next Play.
	soap(t, ts, "AVTransport", "Seek", id0, upnp.KV{K: "Unit", V: "REL_TIME"}, upnp.KV{K: "Target", V: "0:01:05"})
	soap(t, ts, "AVTransport", "Play", id0, upnp.KV{K: "Speed", V: "1"})
	if got := fp.Calls(); got != `load `+uri+` "第1集, 片头 & 正片" 65` {
		t.Fatalf("calls: %s", got)
	}
	waitState(t, ts, "TRANSITIONING")
	fp.events <- player.Event{Kind: player.EventLoaded}
	waitState(t, ts, "PLAYING")

	fp.mu.Lock()
	fp.st.Position = 70.6
	fp.mu.Unlock()
	_, pi, _ := soap(t, ts, "AVTransport", "GetPositionInfo", id0)
	if pi["RelTime"] != "0:01:10" || pi["TrackDuration"] != "0:02:05" || pi["TrackURI"] != uri || pi["Track"] != "1" {
		t.Fatalf("position: %v", pi)
	}
	_, mi, _ := soap(t, ts, "AVTransport", "GetMediaInfo", id0)
	if mi["CurrentURI"] != uri || mi["CurrentURIMetaData"] != meta || mi["MediaDuration"] != "0:02:05" {
		t.Fatalf("media info: %v", mi)
	}

	soap(t, ts, "AVTransport", "Pause", id0)
	waitState(t, ts, "PAUSED_PLAYBACK")
	soap(t, ts, "AVTransport", "Play", id0, upnp.KV{K: "Speed", V: "1"})
	waitState(t, ts, "PLAYING")
	soap(t, ts, "AVTransport", "Seek", id0, upnp.KV{K: "Unit", V: "ABS_TIME"}, upnp.KV{K: "Target", V: "00:00:30.500"})
	if code, _, body := soap(t, ts, "AVTransport", "Seek", id0, upnp.KV{K: "Unit", V: "X_DLNA_REL_BYTE"}, upnp.KV{K: "Target", V: "1"}); code != 500 || !strings.Contains(body, "710") {
		t.Fatalf("bad seek unit: %d %s", code, body)
	}

	// The user pauses in the mpv window: state follows.
	fp.mu.Lock()
	fp.st.Paused = true
	fp.mu.Unlock()
	fp.events <- player.Event{Kind: player.EventChanged}
	waitState(t, ts, "PAUSED_PLAYBACK")
	fp.mu.Lock()
	fp.st.Paused = false
	fp.mu.Unlock()
	fp.events <- player.Event{Kind: player.EventChanged}
	waitState(t, ts, "PLAYING")

	// End of file -> STOPPED; Play again restarts from the beginning.
	fp.events <- player.Event{Kind: player.EventEnded}
	waitState(t, ts, "STOPPED")
	soap(t, ts, "AVTransport", "Play", id0, upnp.KV{K: "Speed", V: "1"})
	fp.events <- player.Event{Kind: player.EventLoaded}
	waitState(t, ts, "PLAYING")

	// The window is closed -> STOPPED.
	fp.events <- player.Event{Kind: player.EventExited}
	waitState(t, ts, "STOPPED")

	want := `load ` + uri + ` "第1集, 片头 & 正片" 65; pause true; pause false; seek 30.5; load ` + uri + ` "第1集, 片头 & 正片" 0`
	if got := fp.Calls(); got != want {
		t.Fatalf("calls:\n got  %s\n want %s", got, want)
	}
}

func TestNewURIWhilePlayingSwitches(t *testing.T) {
	ts, fp, _ := setup(t)
	soap(t, ts, "AVTransport", "SetAVTransportURI", id0, upnp.KV{K: "CurrentURI", V: "http://a/1.mp4"}, upnp.KV{K: "CurrentURIMetaData", V: ""})
	soap(t, ts, "AVTransport", "Play", id0, upnp.KV{K: "Speed", V: "1"})
	fp.events <- player.Event{Kind: player.EventLoaded}
	waitState(t, ts, "PLAYING")
	soap(t, ts, "AVTransport", "SetAVTransportURI", id0, upnp.KV{K: "CurrentURI", V: "http://a/2.mp4"}, upnp.KV{K: "CurrentURIMetaData", V: ""})
	waitState(t, ts, "TRANSITIONING")
	// Re-sending the same URI must not restart it.
	soap(t, ts, "AVTransport", "SetAVTransportURI", id0, upnp.KV{K: "CurrentURI", V: "http://a/2.mp4"}, upnp.KV{K: "CurrentURIMetaData", V: ""})
	if got := fp.Calls(); got != `load http://a/1.mp4 "" 0; load http://a/2.mp4 "" 0` {
		t.Fatalf("calls: %s", got)
	}
	soap(t, ts, "AVTransport", "Stop", id0)
	waitState(t, ts, "STOPPED")
}

func TestInvalidInstanceAndAction(t *testing.T) {
	ts, _, _ := setup(t)
	if code, _, body := soap(t, ts, "AVTransport", "GetTransportInfo", upnp.KV{K: "InstanceID", V: "3"}); code != 500 || !strings.Contains(body, "718") {
		t.Fatalf("%d %s", code, body)
	}
	if code, _, body := soap(t, ts, "AVTransport", "Frob", id0); code != 500 || !strings.Contains(body, "401") {
		t.Fatalf("%d %s", code, body)
	}
}

func TestRenderingControl(t *testing.T) {
	ts, fp, _ := setup(t)
	ch := upnp.KV{K: "Channel", V: "Master"}
	_, out, _ := soap(t, ts, "RenderingControl", "GetVolume", id0, ch)
	if out["CurrentVolume"] != "80" {
		t.Fatalf("initial volume %v", out)
	}
	soap(t, ts, "RenderingControl", "SetVolume", id0, ch, upnp.KV{K: "DesiredVolume", V: "35"})
	soap(t, ts, "RenderingControl", "SetMute", id0, ch, upnp.KV{K: "DesiredMute", V: "true"})
	_, v, _ := soap(t, ts, "RenderingControl", "GetVolume", id0, ch)
	_, m, _ := soap(t, ts, "RenderingControl", "GetMute", id0, ch)
	if v["CurrentVolume"] != "35" || m["CurrentMute"] != "1" {
		t.Fatalf("volume %v mute %v", v, m)
	}
	if code, _, _ := soap(t, ts, "RenderingControl", "SetVolume", id0, ch, upnp.KV{K: "DesiredVolume", V: "300"}); code != 500 {
		t.Fatal("volume 300 should fail")
	}
	if got := fp.Calls(); got != "volume 35; mute true" {
		t.Fatalf("calls: %s", got)
	}
}

func TestConnectionManagerSink(t *testing.T) {
	ts, _, _ := setup(t)
	_, out, _ := soap(t, ts, "ConnectionManager", "GetProtocolInfo")
	if out["Source"] != "" || !strings.Contains(out["Sink"], "http-get:*:video/mp4:*") || !strings.HasSuffix(out["Sink"], "http-get:*:*:*") {
		t.Fatalf("%v", out)
	}
}

func TestDescriptionsAreXML(t *testing.T) {
	ts, _, _ := setup(t)
	for _, p := range []string{"/dmr/desc.xml", "/dmr/scpd/AVTransport.xml", "/dmr/scpd/RenderingControl.xml", "/dmr/scpd/ConnectionManager.xml"} {
		resp, err := http.Get(ts.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		var v struct{ XMLName xml.Name }
		if resp.StatusCode != 200 || xml.Unmarshal(b, &v) != nil {
			t.Fatalf("%s: %d %s", p, resp.StatusCode, b)
		}
	}
}

// TestLastChangeEvents checks a subscribed phone hears state changes, with
// the LastChange document escaped once inside the NOTIFY body.
func TestLastChangeEvents(t *testing.T) {
	ts, fp, r := setup(t)
	bodies := make(chan string, 20)
	cb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies <- string(b)
	}))
	defer cb.Close()

	req, _ := http.NewRequest("SUBSCRIBE", ts.URL+"/dmr/evt/AVTransport", nil)
	req.Header.Set("CALLBACK", "<"+cb.URL+">")
	req.Header.Set("NT", "upnp:event")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("subscribe: %v %v", err, resp)
	}
	resp.Body.Close()

	next := func() string {
		select {
		case b := <-bodies:
			var ps struct {
				LastChange string `xml:"property>LastChange"`
			}
			if err := xml.Unmarshal([]byte(b), &ps); err != nil {
				t.Fatalf("bad NOTIFY body: %v\n%s", err, b)
			}
			return ps.LastChange
		case <-time.After(2 * time.Second):
			t.Fatal("no event")
		}
		return ""
	}
	if lc := next(); !strings.Contains(lc, `<TransportState val="NO_MEDIA_PRESENT"/>`) {
		t.Fatalf("initial: %s", lc)
	}
	soap(t, ts, "AVTransport", "SetAVTransportURI", id0, upnp.KV{K: "CurrentURI", V: "http://a/1.mp4?x=1&y=2"}, upnp.KV{K: "CurrentURIMetaData", V: meta})
	lc := next()
	if !strings.Contains(lc, `<TransportState val="STOPPED"/>`) || !strings.Contains(lc, `<AVTransportURI val="http://a/1.mp4?x=1&amp;y=2"/>`) {
		t.Fatalf("after SetAVTransportURI: %s", lc)
	}
	var ev struct {
		Inst struct {
			Meta struct {
				Val string `xml:"val,attr"`
			} `xml:"AVTransportURIMetaData"`
		} `xml:"InstanceID"`
	}
	if err := xml.Unmarshal([]byte(lc), &ev); err != nil || ev.Inst.Meta.Val != meta {
		t.Fatalf("LastChange not parseable or metadata mangled: %v\n%s", err, lc)
	}
	soap(t, ts, "AVTransport", "Play", id0, upnp.KV{K: "Speed", V: "1"})
	if lc := next(); !strings.Contains(lc, `val="TRANSITIONING"`) {
		t.Fatalf("after Play: %s", lc)
	}
	fp.events <- player.Event{Kind: player.EventLoaded}
	if lc := next(); !strings.Contains(lc, `val="PLAYING"`) || !strings.Contains(lc, `<CurrentTrackDuration val="0:02:05"/>`) {
		t.Fatalf("after loaded: %s", lc)
	}

	// Shutdown (quit / settings restart) must deliver STOPPED before it
	// returns, or the phone keeps showing "casting".
	r.Shutdown(2 * time.Second)
	select {
	case b := <-bodies:
		if !strings.Contains(b, "STOPPED") {
			t.Fatalf("after Shutdown: %s", b)
		}
	default:
		t.Fatal("Shutdown returned before the STOPPED event was delivered")
	}
}

func TestTimeHelpers(t *testing.T) {
	for in, want := range map[string]float64{"0:01:05": 65, "01:02:03.5": 3723.5, "90": 90, "2:30": 150} {
		if got, err := parseTime(in); err != nil || got != want {
			t.Errorf("parseTime(%q) = %v, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "a:b", "1:2:3:4", "-5"} {
		if _, err := parseTime(bad); err == nil {
			t.Errorf("parseTime(%q) should fail", bad)
		}
	}
	if fmtTime(3723.9) != "1:02:03" || fmtTime(-1) != "0:00:00" {
		t.Fatal(fmtTime(3723.9))
	}
}
