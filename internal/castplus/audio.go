package castplus

import (
	"sync"
	"time"
)

// Silence. While the phone has nothing to play it sends no audio at all, and
// mpv's clock, which follows the audio, stops: the picture freezes or falls
// behind, and stays behind for the rest of the session. The HiSight sink
// keeps its audio timeline running through silence; we do the same by
// sending silent AAC frames whenever the phone's audio is missing, and drop
// real audio that arrives too late to be played in time (the HiSight audio
// decoder does that as well).

const (
	ptsMask       = 1<<33 - 1
	aacFrameTicks = 1920 // 1024 samples at 48 kHz, in 90 kHz ticks

	silenceAfter  = 200 * time.Millisecond // no audio this long: start filling
	silenceMargin = 50 * time.Millisecond  // fill up to this far behind the clock
	silenceTick   = 40 * time.Millisecond
	maxFill       = time.Second            // a larger hole jumps instead of queueing silence
	maxLateDrop   = 300 * time.Millisecond // drop late audio for at most this long in a row
)

// silentADTS is one frame of silence: AAC-LC, 48 kHz, stereo, 1024 samples,
// the format the phones send.
var silentADTS = []byte{0xff, 0xf1, 0x4c, 0x80, 0x01, 0xbf, 0xfc, 0x21, 0x10, 0x04, 0x60, 0x8c, 0x1c}

// ptsDiff returns a-b for 33-bit timestamps, in ticks.
func ptsDiff(a, b uint64) int64 {
	d := int64((a - b) & ptsMask)
	if d >= 1<<32 {
		d -= 1 << 33
	}
	return d
}

func ticks(d time.Duration) int64 { return int64(d) * 90000 / int64(time.Second) }

// mediaClock estimates the phone's current media time from the timestamps
// received and the wall clock. Each unit gives an offset, pts minus the wall
// time it arrived at; the clock follows the largest (the least delayed
// unit). It moves up at once, and every clockWindow it settles to the
// largest offset seen in the last window, so a PC clock that runs a little
// faster than the phone's does not build up a phantom delay. The mux
// updates it; the latency controller reads it.
type mediaClock struct {
	mu       sync.Mutex
	set      bool
	base     time.Time // offsets are relative to this
	off      uint64    // current offset (33-bit)
	winOff   uint64    // largest offset in the current window
	winHas   bool
	winStart time.Time
	last     time.Time // newest arrival
}

const clockWindow = 2 * time.Second

func (c *mediaClock) observe(pts uint64, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.last = now
	if !c.set {
		c.set, c.base, c.off, c.winOff, c.winHas, c.winStart = true, now, pts, pts, true, now
		return
	}
	o := (pts - uint64(ticks(now.Sub(c.base)))) & ptsMask
	if ptsDiff(o, c.off) > 0 {
		c.off = o
	}
	if !c.winHas || ptsDiff(o, c.winOff) > 0 {
		c.winOff, c.winHas = o, true
	}
	if now.Sub(c.winStart) >= clockWindow {
		c.off = c.winOff
		c.winHas, c.winStart = false, now
	}
}

func (c *mediaClock) estimate(now time.Time) (uint64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.set {
		return 0, false
	}
	return (c.off + uint64(ticks(now.Sub(c.base)))) & ptsMask, true
}

// age is how long ago the newest unit arrived.
func (c *mediaClock) age(now time.Time) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.set {
		return 0
	}
	return now.Sub(c.last)
}

// audioTrack is the audio timeline we send, touched only by mux.
type audioTrack struct {
	seen  bool // the phone sent audio at least once
	pts   uint64
	at    time.Time
	quiet bool

	next      uint64 // where the next frame we send starts
	nextSet   bool
	filling   bool
	dropped   int
	dropSince time.Time

	realEnd uint64    // where the phone's last frame we sent ends ...
	realAt  time.Time // ... and when it arrived
	realSet bool
	foreign bool // the phone's AAC is not 48 kHz stereo: our silence would not fit
}

// is48kStereoLC reports whether an ADTS header is AAC-LC, 48 kHz, stereo.
func is48kStereoLC(b []byte) bool {
	return len(b) >= 4 && b[2]>>6 == 1 && b[2]>>2&0x0f == 3 && (b[2]&1)<<2|b[3]>>6 == 2
}

// emitAudio sends one of the phone's audio frames unless silence already
// covers its time.
func (s *session) emitAudio(m *tsMuxer, u *unit, now time.Time) {
	s.trackAudio(u, now)
	if !m.audio || !isADTS(u.data) {
		return
	}
	a := &s.aud
	a.foreign = !is48kStereoLC(u.data)
	if a.nextSet {
		// Covered by silence already sent (or late after a network stall):
		// drop it, but not for long. A burst after a stall is dropped within
		// moments; a phone whose audio simply runs behind the clock we filled
		// to keeps arriving at its normal pace and rejoins after maxLateDrop
		// (a single step back in time for mpv).
		if d := ptsDiff(u.pts, a.next); d < -aacFrameTicks/2 {
			if a.dropped == 0 {
				a.dropSince = now
			}
			if now.Sub(a.dropSince) < maxLateDrop {
				a.dropped++
				return
			}
		}
	}
	if a.filling || a.dropped > 0 {
		s.log.Debug("castplus: phone audio resumed", "late_frames_dropped", a.dropped)
		a.filling, a.dropped = false, 0
	}
	s.hub.write(m.pes(u), false)
	a.next, a.nextSet = (u.pts+aacFrameTicks)&ptsMask, true
	a.realEnd, a.realAt, a.realSet = a.next, now, true
}

// fillSilence sends silent frames when the phone's audio is missing. The
// silence continues the phone's own audio timeline (where its last frame
// ended, advanced by the wall clock), so that audio which runs a little
// behind the video does not collide with it; before the phone has sent any
// audio it follows the media clock.
func (s *session) fillSilence(m *tsMuxer, began, now time.Time) {
	a := &s.aud
	if !m.audio || a.foreign {
		return
	}
	var est uint64
	if a.realSet {
		est = (a.realEnd + uint64(max(0, ticks(now.Sub(a.realAt))))) & ptsMask
	} else {
		var ok bool
		if est, ok = s.clock.estimate(now); !ok {
			return
		}
		est = (est - uint64(ticks(s.buffer))) & ptsMask // what the jitter buffer releases now
	}
	margin := ticks(silenceMargin)
	if !a.nextSet {
		if now.Sub(began) < silenceAfter {
			return
		}
		a.next, a.nextSet = (est-uint64(margin))&ptsMask, true
	}
	threshold := ticks(silenceAfter)
	if a.filling {
		threshold = margin
	}
	gap := ptsDiff(est, a.next)
	if gap <= threshold {
		return
	}
	if !a.filling {
		a.filling = true
		s.log.Debug("castplus: no audio from the phone, sending silence")
	}
	if gap > ticks(maxFill) {
		a.next = (est - uint64(margin)) & ptsMask
	}
	for ptsDiff(est, a.next) > margin {
		s.hub.write(m.pes(&unit{pts: a.next, data: silentADTS}), false)
		a.next = (a.next + aacFrameTicks) & ptsMask
	}
}

// trackAudio logs gaps in the phone's audio and its silence flag (HiSight
// sets bit 0 of the audio RTP extension byte while the phone is silent).
func (s *session) trackAudio(u *unit, now time.Time) {
	a := &s.aud
	if a.seen {
		ptsGap := time.Duration(ptsDiff(u.pts, a.pts)) * time.Second / 90000
		if wall := now.Sub(a.at); wall > audioGapLog || ptsGap > audioGapLog || ptsGap < 0 {
			s.log.Debug("castplus: audio gap", "wall", wall.Round(time.Millisecond), "pts", ptsGap.Round(time.Millisecond),
				"quiet_before", a.quiet, "quiet_now", u.quiet)
		}
	}
	if u.quiet != a.quiet {
		s.log.Debug("castplus: audio silence flag", "quiet", u.quiet)
	}
	a.seen, a.pts, a.at, a.quiet = true, u.pts, now, u.quiet
}

const audioGapLog = 500 * time.Millisecond
