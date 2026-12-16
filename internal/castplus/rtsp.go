package castplus

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// The control channel is RTSP-shaped text in 4-byte-length frames. After a
// plaintext ANNOUNCE exchange that negotiates "aes128ctr;version=1" every
// frame is IV || AES-CTR(message).
//
// Phones format some replies loosely (a blank line before ANNOUNCE's content
// headers, a SETUP reply whose Transport line is counted as its body, a PLAY
// reply with LF-only trailer lines), so the parser does not rely on the
// header/body boundary: every "name: value" line anywhere is a field, and
// bare lines (GET_PARAMETER's requested names) are collected separately.

const hisightVersion = "1.1"

type rtspMsg struct {
	method string // empty for responses
	status int
	cseq   int
	fields map[string]string // lower-case names, first occurrence wins
	names  []string
}

func parseRTSP(b []byte) (*rtspMsg, error) {
	lines := strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
	if len(lines) == 0 {
		return nil, fmt.Errorf("empty RTSP message")
	}
	m := &rtspMsg{cseq: -1, fields: map[string]string{}}
	first := strings.TrimSpace(lines[0])
	if rest, ok := strings.CutPrefix(first, "RTSP/1.0 "); ok {
		code, _, _ := strings.Cut(rest, " ")
		n, err := strconv.Atoi(code)
		if err != nil {
			return nil, fmt.Errorf("bad RTSP status line %q", first)
		}
		m.status = n
	} else {
		f := strings.Fields(first)
		if len(f) < 3 || f[len(f)-1] != "RTSP/1.0" {
			return nil, fmt.Errorf("bad RTSP request line %q", first)
		}
		m.method = f[0]
	}
	for _, l := range lines[1:] {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		name, value, ok := strings.Cut(l, ":")
		if !ok {
			m.names = append(m.names, l)
			continue
		}
		key := strings.ToLower(strings.TrimSpace(name))
		value = strings.TrimSpace(value)
		if key == "cseq" && m.cseq < 0 {
			n, err := strconv.Atoi(value)
			if err != nil {
				return nil, fmt.Errorf("bad CSeq %q", value)
			}
			m.cseq = n
			continue
		}
		if _, dup := m.fields[key]; !dup {
			m.fields[key] = value
		}
	}
	if m.cseq < 0 {
		return nil, fmt.Errorf("RTSP message without CSeq")
	}
	return m, nil
}

// requested reports whether a GET_PARAMETER asked for name.
func (m *rtspMsg) requested(name string) bool {
	for _, n := range m.names {
		if strings.EqualFold(n, name) {
			return true
		}
	}
	_, ok := m.fields[strings.ToLower(name)]
	return ok
}

// transportPort reads name=N (or N-M) from a Transport value.
func transportPort(transport, name string) int {
	for _, tok := range strings.Split(transport, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(tok), "=")
		if !ok || !strings.EqualFold(k, name) {
			continue
		}
		v, _, _ = strings.Cut(v, "-")
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 && n <= 65535 {
			return n
		}
	}
	return 0
}

// rtspDate is the reference receiver's Date format, Java's
// "yyyy-MM-dd HH:mm:ss aa EE".
func rtspDate(t time.Time) string {
	return t.Format("2006-01-02 15:04:05 PM Mon")
}

func announceRequest() string {
	body := "encrypt_description: encrypt_list=aes128ctr;version=1\r\n"
	return fmt.Sprintf("ANNOUNCE * RTSP/1.0\r\nCSeq: 1\r\nContent-Type: text/parameters\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
}

func okWithDate(cseq int) string {
	return fmt.Sprintf("RTSP/1.0 200 OK\r\nDate: %s\r\nCseq: %d\r\n\r\n", rtspDate(time.Now()), cseq)
}

func optionsReply(cseq int) string {
	return fmt.Sprintf("RTSP/1.0 200 OK\r\nCseq: %d\r\nPublic: hisight%s, GET_PARAMETER, SET_PARAMETER\r\n\r\n", cseq, hisightVersion)
}

func optionsRequest(cseq int) string {
	return fmt.Sprintf("OPTIONS * RTSP/1.0\r\nDate: %s\r\nCseq: %d\r\nRequire: hisight%s\r\n\r\n", rtspDate(time.Now()), cseq, hisightVersion)
}

// sinkVideoFormat is the screen the sink declares, in the field order of
// Huawei's sink (HiSight-RTSPEncap) and with its defaults: H.264, 30 fps,
// GOP 30, 1920x1080. With "none" mirroring still works, but the phone's
// computer mode then lays its desktop out on the phone's own portrait panel
// size; it sizes that desktop from the declared screen.
const sinkVideoFormat = "codecs 1;fps 30;gop 30;bitrate 0;vbr-min 0;vbr-max 0;dpi 0;scr-w 1920;scr-h 1080;width 1920;height 1080"

// Capabilities answered to GET_PARAMETER; the parameters without a value
// are acknowledged by omission, as the reference receiver does.
var sinkParameters = []struct{ name, value string }{
	{"his_version", hisightVersion},
	{"his_video_formats", sinkVideoFormat},
	{"his_audio_codecs", "none"},
	{"his_feature", "input_feature_set=;"},
}

func getParameterReply(req *rtspMsg) string {
	var values strings.Builder
	for _, p := range sinkParameters {
		if req.requested(p.name) {
			fmt.Fprintf(&values, "%s: %s\r\n", p.name, p.value)
		}
	}
	if values.Len() == 0 {
		return fmt.Sprintf("RTSP/1.0 200 OK\r\nCseq: %d\r\n\r\n", req.cseq)
	}
	v := values.String()
	return fmt.Sprintf("RTSP/1.0 200 OK\r\nCseq: %d\r\nContent-Type: text/parameters\r\nContent-Length: %d\r\n\r\n%s\r\n", req.cseq, len(v), v)
}

func setupRequest(cseq, port int) string {
	// The reference receiver advertises this transport for its TCP sockets.
	return fmt.Sprintf("SETUP * RTSP/1.0\r\nCSeq: %d\r\nTransport: RTP/AVP/UDP;unicast;client_port=%d\r\n\r\n", cseq, port)
}

func playRequest(cseq int) string {
	return fmt.Sprintf("PLAY * RTSP/1.0\r\nCSeq: %d\r\nTransport: RTP/AVP/UDP;unicast;client_port=-1\r\n\r\n", cseq)
}

func simpleRequest(method string, cseq int) string {
	return fmt.Sprintf("%s * RTSP/1.0\r\nCSeq: %d\r\n\r\n", method, cseq)
}

// keepAliveRequest is the sink's periodic M10 (HiSight-RTSP-Ctl sendM10).
func keepAliveRequest(cseq int) string {
	return fmt.Sprintf("GET_PARAMETER rtsp://localhost/hisight%s RTSP/1.0\r\nDate: %s\r\nCseq: %d\r\n\r\n", hisightVersion, rtspDate(time.Now()), cseq)
}

// deviceType reads "device_type 7;subtype 0;".
func deviceType(v string) int {
	v, _, _ = strings.Cut(v, ";")
	n, _ := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(v), "device_type")))
	return n
}
