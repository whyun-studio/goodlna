package castplus

import (
	"bytes"
	"io"
	"log/slog"
	"testing"
	"time"
)

func TestLagControl(t *testing.T) {
	start := time.Now()
	c := lagControl{lastReopen: start}
	at := func(sec float64) time.Time { return start.Add(time.Duration(sec * float64(time.Second))) }
	mv := func(audio, video float64) lagSample { return lagSample{audioLag: audio, videoLag: video, moving: true} }
	still := func(audio float64) lagSample { return lagSample{audioLag: audio, videoLag: audio + 3} }
	steps := []struct {
		t      float64
		s      lagSample
		speed  float64
		reopen bool
	}{
		{1, mv(0.40, 0.35), 1, false},      // in step
		{1.5, mv(0.50, 0.40), 1, false},    // 0.1 s behind: below syncStart
		{2, mv(0.60, 0.30), 1.15, false},   // sound 0.3 s behind the picture: faster
		{2.5, mv(0.90, 0.30), 1.25, false}, // capped
		{3, mv(0.40, 0.30), 1.25, false},   // 0.1 s left: keep going
		{3.5, mv(0.33, 0.30), 1, false},    // caught up
		{4, mv(0.30, 0.80), 1, false},      // sound ahead of a late picture: never slower
		{4.5, mv(1.20, 1.20), 1, false},    // both behind the phone, but in step: leave it
		{5, still(0.6), 1, false},          // still screen: the delay behind the phone counts
		{5.5, still(1.0), 1.25, false},
		{6, still(0.7), 1.25, false}, // hysteresis
		{6.5, still(0.45), 1, false},
		{7, mv(0.43, 0.30), 1.05, false}, // just past syncStart: one step
		{7.5, mv(3, 2.5), 1.25, false},   // 2.5 s behind, first poll
		{8, mv(3, 2.5), 1.25, false},     // second poll, but within the back-off after opening
		{11, mv(3, 2.5), 1, true},        // reopen
		{11.5, still(2.5), 1.25, false},  // still: the sound's delay counts
		{12, still(0.3), 1, false},
	}
	for _, s := range steps {
		speed, reopen := c.step(s.s, at(s.t))
		if speed != s.speed || reopen != s.reopen {
			t.Fatalf("t=%v %+v: got speed %v reopen %v, want %v %v", s.t, s.s, speed, reopen, s.speed, s.reopen)
		}
	}
}

func TestAudioSilenceFlag(t *testing.T) {
	pkt := []byte{0x90, rtpAudio, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0x01, 0xaa, 0xbb}
	r, err := parseRTP(pkt)
	if err != nil {
		t.Fatal(err)
	}
	if r.flag != 1 || len(r.payload) != 2 || r.payload[0] != 0xaa {
		t.Fatalf("flag %d payload %x", r.flag, r.payload)
	}
}

func TestPTSDiffWraps(t *testing.T) {
	if d := ptsDiff(5, ptsMask-4); d != 10 {
		t.Fatalf("across the wrap: %d", d)
	}
	if d := ptsDiff(ptsMask-4, 5); d != -10 {
		t.Fatalf("backwards across the wrap: %d", d)
	}
}

// audioWrites counts the audio PES packets (and how many are our silence)
// written to a hub subscriber.
func audioWrites(ch chan []byte) (frames, silent int) {
	for {
		select {
		case b := <-ch:
			for off := 0; off+188 <= len(b); off += 188 {
				pkt := b[off : off+188]
				pid := uint16(pkt[1]&0x1f)<<8 | uint16(pkt[2])
				if pid != pidAudio || pkt[1]&0x40 == 0 {
					continue
				}
				frames++
				if bytes.Contains(pkt, silentADTS[7:]) {
					silent++
				}
			}
		default:
			return
		}
	}
}

func TestSilenceFill(t *testing.T) {
	s := &session{log: slog.New(slog.NewTextHandler(io.Discard, nil)), hub: newHub()}
	ch, _, _ := s.hub.subscribe()
	m := newTSMuxer(true)
	t0 := time.Now()
	at := func(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }
	const base = 1_000_000
	real := func(ms int) {
		u := &unit{pts: base + uint64(ms*90), data: append(append([]byte(nil), silentADTS[:7]...), 1, 2, 3, 4, 5, 6)}
		s.clock.observe(u.pts, at(ms))
		s.emitAudio(m, u, at(ms))
	}
	// Real audio for 100 ms, then nothing: after 200 ms silence starts and
	// keeps up with the clock.
	for ms := 0; ms <= 100; ms += 21 {
		real(ms)
	}
	if f, sil := audioWrites(ch); f != 5 || sil != 0 {
		t.Fatalf("real audio: %d frames, %d silent", f, sil)
	}
	s.fillSilence(m, t0, at(250))
	if f, _ := audioWrites(ch); f != 0 {
		t.Fatalf("filled %d frames before %v of silence", f, silenceAfter)
	}
	s.fillSilence(m, t0, at(400))
	f, sil := audioWrites(ch)
	if f == 0 || f != sil {
		t.Fatalf("after 300 ms of silence: %d frames, %d silent", f, sil)
	}
	s.fillSilence(m, t0, at(1300))
	f2, _ := audioWrites(ch)
	if want := 900 * 3 / 64; f2 < want-3 || f2 > want+3 {
		t.Fatalf("0.9 s of silence: %d frames, want about %d", f2, want)
	}
	// The phone's audio comes back: frames older than the silence already
	// sent are dropped, newer ones pass.
	real(1200)
	if f, _ := audioWrites(ch); f != 0 {
		t.Fatal("a late frame was sent over the silence")
	}
	real(1300)
	if f, sil := audioWrites(ch); f != 1 || sil != 0 {
		t.Fatalf("resumed audio: %d frames, %d silent", f, sil)
	}
}

func TestMediaClock(t *testing.T) {
	var c mediaClock
	t0 := time.Now()
	// The phone's clock runs 0.1% slow and frames arrive with up to 60 ms of
	// jitter; the timestamps start just below the 33-bit wrap.
	start := uint64(ptsMask - 90000*30)
	for ms := 0; ms <= 100_000; ms += 33 {
		jitter := time.Duration(ms*7919%60) * time.Millisecond
		pts := (start + uint64(float64(ms)*90*0.999)) & ptsMask
		c.observe(pts, t0.Add(time.Duration(ms)*time.Millisecond+jitter))
	}
	now := t0.Add(100 * time.Second)
	est, _ := c.estimate(now)
	want := (start + uint64(100_000*90*0.999)) & ptsMask
	if d := float64(ptsDiff(est, want)) / 90000; d < -0.05 || d > 0.05 {
		t.Fatalf("estimate off by %.3fs after 100 s of a slow clock", d)
	}
	if a := c.age(now.Add(time.Second)); a < 900*time.Millisecond || a > 1100*time.Millisecond { // the last frame arrived up to 60 ms late
		t.Fatalf("age %v", a)
	}
}
