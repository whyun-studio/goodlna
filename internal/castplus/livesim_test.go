package castplus

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"testing"
	"time"

	"github.com/whyun-studio/goodlna/internal/player"
)

// TestLiveLatencyWithMPV replays a recorded MPEG-TS file (H.264 + AAC in
// ADTS) as the units a phone would send, at real-time pace and with the
// stalls a phone causes, through the session's mux, the hub and a real mpv
// driven by the latency controller. It reports how far playback trails the
// phone's clock.
//
//	GOODLNA_LIVESIM_TS=test.ts GOODLNA_LIVESIM_MPV=mpv.exe go test -run LiveLatency -v ./internal/castplus/
func TestLiveLatencyWithMPV(t *testing.T) {
	tsPath, mpvPath := os.Getenv("GOODLNA_LIVESIM_TS"), os.Getenv("GOODLNA_LIVESIM_MPV")
	if tsPath == "" || mpvPath == "" {
		t.Skip("set GOODLNA_LIVESIM_TS and GOODLNA_LIVESIM_MPV")
	}
	data, err := os.ReadFile(tsPath)
	if err != nil {
		t.Fatal(err)
	}
	// The phone sends audio and video on separate connections, each in real
	// time; a file interleaves them up to the muxer's max delay apart.
	units := demuxTS(data)
	sort.SliceStable(units, func(i, j int) bool { return ptsDiff(units[i].pts, units[j].pts) < 0 })
	if len(units) == 0 {
		t.Fatal("no units in the file")
	}
	const (
		stallAt     = 8.0 // s of media: the network stalls ...
		stallFor    = 3 * time.Second
		quietFrom   = 14.0 // s of media: the phone sends no audio ...
		quietUntil  = 20.0
		stillFrom   = 23.0 // ... a still screen: no video ...
		stillUntil  = 27.0
		idleFrom    = 30.0 // ... nothing at all (still and silent)
		idleUntil   = 34.0
		jitterEvery = 5.0 // s of media: a Wi-Fi pause ...
		jitterFor   = 300 * time.Millisecond
	)
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	h := newHub()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ch, gop, ok := h.subscribe()
		if !ok {
			http.NotFound(w, r)
			return
		}
		defer h.unsubscribe(ch)
		w.Header().Set("Content-Type", "video/mp2t")
		rc := http.NewResponseController(w)
		w.Write(gop)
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
	})}
	go srv.Serve(ln)
	defer srv.Close()
	url := fmt.Sprintf("http://%s/live.ts", ln.Addr())

	mpv := player.New(player.Options{Path: mpvPath, Title: "livesim", Log: log,
		Args: []string{"--vo=null", "--ao=null"}})
	stop := make(chan struct{})
	go mpv.Run(stop)
	defer close(stop)

	buffer := DefaultBuffer
	if v := os.Getenv("GOODLNA_LIVESIM_BUFFER_MS"); v != "" {
		ms, err := strconv.Atoi(v)
		if err != nil {
			t.Fatal(err)
		}
		buffer = time.Duration(ms) * time.Millisecond
	}
	sess := &session{log: log, hub: h, buffer: buffer}
	srvc := &Server{opt: Options{Player: mpv, Log: log}}
	sess.onStreaming = func() {
		go func() {
			time.Sleep(time.Second) // mpv takes about this long to start in a real session
			if err := mpv.LoadLive(url, "livesim"); err != nil {
				t.Error(err)
				return
			}
			srvc.controlLatency(ctx, &sess.clock, buffer, func() error { return mpv.LoadLive(url, "livesim") })
		}()
	}
	in := make(chan *unit, 64)
	done := make(chan struct{})
	defer close(done)
	go sess.mux(in, done)

	// The phone: send units when the wall clock reaches their media time.
	go func() {
		first := units[0].pts
		start := time.Now()
		stalled := false
		nextJitter := jitterEvery
		for _, u := range units {
			media := float64(ptsDiff(u.pts, first)) / 90000
			quiet := !u.video && media >= quietFrom && media < quietUntil
			still := u.video && media >= stillFrom && media < stillUntil
			idle := media >= idleFrom && media < idleUntil
			if quiet || still || idle {
				continue
			}
			if !stalled && media >= stallAt {
				stalled = true
				time.Sleep(stallFor) // then a burst: media time is behind the wall clock
			}
			if media >= nextJitter {
				nextJitter += jitterEvery
				time.Sleep(jitterFor)
			}
			if wait := time.Duration(media*float64(time.Second)) - time.Since(start); wait > 0 {
				select {
				case <-ctx.Done():
					return
				case <-time.After(wait):
				}
			}
			select {
			case in <- u:
			case <-ctx.Done():
				return
			}
		}
		log.Info("livesim: end of file")
	}()

	// Picture freezes: the frame on screen does not change for over 200 ms
	// (counted outside the still and idle scenes).
	var freezes []string
	go func() {
		begin := time.Now()
		var last float64
		var since time.Time
		for ctx.Err() == nil {
			time.Sleep(20 * time.Millisecond)
			p := getFloat(mpv, "time-pos")
			now := time.Now()
			if p != last {
				if el := now.Sub(begin).Seconds(); !since.IsZero() && now.Sub(since) > 200*time.Millisecond && el > 5 && (el < stillFrom || el > idleUntil+3) {
					freezes = append(freezes, fmt.Sprintf("%.1fs:%dms", el, now.Sub(since).Milliseconds()))
				}
				last, since = p, now
			}
		}
	}()
	worst, sum, n := 0.0, 0.0, 0
	for i := 0; i < 72; i++ {
		time.Sleep(500 * time.Millisecond)
		pos, err := mpv.LiveAudioPosition()
		est, ok := sess.clock.estimate(time.Now())
		if err != nil || !ok {
			t.Logf("t=%4.1fs  not playing", float64(i+1)/2)
			continue
		}
		est = (est - uint64(ticks(buffer))) & ptsMask // delays beyond the jitter buffer
		lag := float64(ptsDiff(est, uint64(pos*90000)&ptsMask)) / 90000
		speed := getFloat(mpv, "speed")
		vlag := float64(ptsDiff(est, uint64(getFloat(mpv, "time-pos")*90000)&ptsMask)) / 90000
		t.Logf("t=%4.1fs  audio-delay=%5.2fs  last-frame=%5.2fs  speed=%.2f  avsync=%.2f  drops=%.0f/%.0f", float64(i+1)/2, lag, vlag, speed, getFloat(mpv, "avsync"), getFloat(mpv, "frame-drop-count"), getFloat(mpv, "decoder-frame-drop-count"))
		if i > 8 {
			worst = max(worst, lag)
			sum += lag
			n++
		}
	}
	if n > 0 {
		t.Logf("after start-up: worst audio delay %.2fs, mean %.2fs", worst, sum/float64(n))
		t.Logf("picture freezes over 200 ms: %d %v", len(freezes), freezes)
	}
}

func getFloat(m *player.MPV, name string) float64 {
	raw, err := m.Get(name)
	if err != nil {
		return 0
	}
	var v float64
	json.Unmarshal(raw, &v)
	return v
}

// demuxTS turns an MPEG-TS file into units: one per video PES, one per ADTS
// frame, as the phone sends them.
func demuxTS(data []byte) []*unit {
	var out []*unit
	pmtPID, videoPID, audioPID := -1, -1, -1
	pes := map[int][]byte{}
	flushPES := func(pid int) {
		p := pes[pid]
		delete(pes, pid)
		if len(p) < 14 || p[0] != 0 || p[1] != 0 || p[2] != 1 || p[7]&0x80 == 0 {
			return
		}
		pts := readPTS(p[9:14])
		es := p[9+int(p[8]):]
		if pid == videoPID {
			out = append(out, &unit{video: true, pts: pts, data: es, key: h264Types(es)&(1<<5) != 0})
			return
		}
		for i := 0; isADTS(es); i++ {
			n := int(es[3]&3)<<11 | int(es[4])<<3 | int(es[5])>>5
			if n < 7 || n > len(es) {
				break
			}
			out = append(out, &unit{pts: (pts + uint64(i*aacFrameTicks)) & ptsMask, data: es[:n]})
			es = es[n:]
		}
	}
	for off := 0; off+188 <= len(data); off += 188 {
		pkt := data[off : off+188]
		pid := int(pkt[1]&0x1f)<<8 | int(pkt[2])
		pusi := pkt[1]&0x40 != 0
		p := pkt[4:]
		if pkt[3]&0x20 != 0 {
			p = p[1+int(p[0]):]
		}
		if pkt[3]&0x10 == 0 {
			continue
		}
		switch {
		case pid == 0 && pusi && pmtPID < 0 && len(p) > 12:
			pmtPID = int(p[11]&0x1f)<<8 | int(p[12])
		case pid == pmtPID && pusi && videoPID < 0 && len(p) > 12:
			secLen := int(p[2]&0x0f)<<8 | int(p[3])
			infoLen := int(p[11]&0x0f)<<8 | int(p[12])
			for i := 13 + infoLen; i+5 <= secLen && i+5 <= len(p); {
				st, epid := p[i], int(p[i+1]&0x1f)<<8|int(p[i+2])
				switch st {
				case 0x1b:
					videoPID = epid
				case 0x0f:
					audioPID = epid
				}
				i += 5 + (int(p[i+3]&0x0f)<<8 | int(p[i+4]))
			}
		case pid == videoPID || pid == audioPID:
			if pusi {
				flushPES(pid)
			}
			pes[pid] = append(pes[pid], p...)
		}
	}
	flushPES(videoPID)
	flushPES(audioPID)
	return out
}
