package castplus

import (
	"context"
	"math"
	"time"

	"github.com/whyun-studio/goodlna/internal/i18n"
)

// Latency and lip sync. mpv shows each frame as soon as it is decoded
// (untimed, see player.LoadLive) and plays the sound from its own queue;
// nothing ties the two together, and the speed changes only the sound.
// Every stall (start-up, a Wi-Fi hiccup, a busy decoder) leaves sound queued
// in mpv, and mpv never drops any: the delay would stay for the rest of the
// session. The HiSight sink bounds it instead (it plays late frames sooner,
// drops them, or clears its queue at a key frame). We play the sound a
// little faster while a backlog drains, and reopen the stream at the newest
// key frame when the delay is large.
//
// While the picture moves, the target is the frame on screen: the sound is
// sped up only while it is behind the picture, never past it (draining it
// further would put the sound ahead of the picture, and slowing the sound
// down to wait for a late picture made both fall behind for good in
// testing). On a still screen, which sends no frames, the delay behind the
// phone's clock (newest timestamp received, advanced by the wall clock)
// decides instead; silence keeps the sound moving (see audio.go).
const (
	lagInterval   = 500 * time.Millisecond
	syncStart     = 0.12 // seconds the sound is behind the picture: speed up
	syncDone      = 0.04 // ... back to normal below this
	lagSettled    = 0.5  // still screen: seconds behind the phone to stop catching up ...
	lagSoft       = 0.8  // ... and to start
	maxSpeed      = 1.25
	lagHard       = 2.0 // seconds behind the phone: reopen above this ...
	lagHardTicks  = 2   // ... for this many polls in a row
	reopenBackoff = 10 * time.Second
	lagLogEvery   = 10 * time.Second
	lagSettle     = 1500 * time.Millisecond // after (re)opening, positions are not meaningful yet
	lagStale      = 500 * time.Millisecond  // nothing received this long: nothing to measure
	// The picture is moving when its position advanced at least this much
	// over one poll; at lower frame rates the frame on screen can be too old
	// to compare with the sound.
	minVideoAdvance = 0.3
)

// lagSample is one measurement, in seconds.
type lagSample struct {
	audioLag float64 // phone's clock minus the sound's position
	videoLag float64 // phone's clock minus the picture's position
	moving   bool    // the picture is moving: videoLag is current
}

// lagControl turns samples into actions.
type lagControl struct {
	speed      float64
	hard       int
	lastReopen time.Time
}

// step returns the playback speed to use and whether to reopen the stream.
func (c *lagControl) step(s lagSample, now time.Time) (speed float64, reopen bool) {
	if c.speed == 0 {
		c.speed = 1
	}
	lag := s.audioLag
	if s.moving {
		lag = math.Max(lag, s.videoLag)
	}
	if lag >= lagHard {
		c.hard++
	} else {
		c.hard = 0
	}
	if c.hard >= lagHardTicks && now.Sub(c.lastReopen) >= reopenBackoff {
		c.hard, c.lastReopen, c.speed = 0, now, 1 // a reopened file starts at speed 1
		return 1, true
	}
	// How far the sound is behind its target, and the thresholds to start
	// and stop catching up.
	behind, start, done := s.audioLag, lagSoft, lagSettled
	if s.moving {
		behind, start, done = s.audioLag-s.videoLag, syncStart, syncDone
	}
	switch {
	case behind >= start:
		// 0.1 s behind -> 5 % faster, in steps of 0.05 so that small changes
		// do not touch the speed; 0.3 s is made up in about 2 s.
		c.speed = math.Min(maxSpeed, math.Max(1.05, math.Round((1+behind/2)*20)/20))
	case behind <= done:
		c.speed = 1
	}
	return c.speed, false
}

// controlLatency polls the playback positions until ctx ends. Delays are
// measured beyond the jitter buffer's.
func (s *Server) controlLatency(ctx context.Context, clock *mediaClock, buffer time.Duration, reopen func() error) {
	log := s.opt.Log
	t := time.NewTicker(lagInterval)
	defer t.Stop()
	opened := time.Now() // the stream was just opened
	c := lagControl{lastReopen: opened}
	applied := 1.0
	var lastLog time.Time
	var prevVideo float64
	havePrev := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		now := time.Now()
		if now.Sub(opened) < lagSettle || clock.age(now) > lagStale {
			havePrev = false
			continue
		}
		apos, err := s.opt.Player.LiveAudioPosition()
		if err != nil {
			havePrev = false
			continue // not playing (yet), or no audio track: nothing to measure
		}
		vpos, err := s.opt.Player.LiveVideoPosition()
		if err != nil {
			havePrev = false
			continue
		}
		est, ok := clock.estimate(now)
		if !ok {
			continue
		}
		est = (est - uint64(ticks(buffer))) & ptsMask // the jitter buffer's delay is intended
		smp := lagSample{
			audioLag: float64(ptsDiff(est, uint64(apos*90000)&ptsMask)) / 90000,
			videoLag: float64(ptsDiff(est, uint64(vpos*90000)&ptsMask)) / 90000,
		}
		smp.moving = havePrev && vpos-prevVideo >= minVideoAdvance && vpos-prevVideo < 5
		prevVideo, havePrev = vpos, true
		if smp.audioLag < -5 || smp.audioLag > 600 || smp.videoLag < -5 || smp.videoLag > 600 {
			continue // not our stream's clock (yet)
		}
		speed, again := c.step(smp, now)
		if now.Sub(lastLog) >= lagLogEvery {
			lastLog = now
			log.Debug("castplus: latency", "audio_s", round2(smp.audioLag), "video_s", round2(smp.videoLag),
				"moving", smp.moving, "speed", speed)
		}
		if again {
			log.Info(i18n.T("屏幕镜像：延迟过大，从最新关键帧重新开始", "screen mirroring: too far behind, restarting at the newest key frame"),
				"audio_s", round2(smp.audioLag), "video_s", round2(smp.videoLag))
			if err := reopen(); err != nil {
				log.Debug("castplus: reopen failed", "err", err)
			}
			applied, opened, havePrev = 1, time.Now(), false
			continue
		}
		if speed != applied {
			if err := s.opt.Player.SetLiveSpeed(speed); err == nil {
				log.Debug("castplus: sync speed", "speed", speed, "sound_behind_picture_s", round2(smp.audioLag-smp.videoLag))
				applied = speed
			}
		}
	}
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }
