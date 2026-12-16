package castplus

import "time"

// Jitter buffer. Over Wi-Fi the phone's packets now and then arrive in a
// burst after a pause of a few hundred milliseconds (seen on a 5 GHz LAN
// with a 4 ms median ping: spikes to 270 ms every few minutes). Passed on
// as they arrive, each pause freezes the picture and starves the sound. We
// hold every unit until the phone's clock (see mediaClock) is a fixed delay
// past its timestamp, so the output keeps the phone's pace through any pause
// shorter than the delay, at the cost of that much latency.

// DefaultBuffer is the jitter buffer used when none is configured.
const DefaultBuffer = 400 * time.Millisecond

// maxHold bounds how long a unit waits beyond the buffer delay, in case the
// timestamps jump forward and the clock has not followed yet.
const maxHold = 500 * time.Millisecond

type heldUnit struct {
	u  *unit
	at time.Time // arrival
}

// jitterQueue holds units in arrival order; touched only by mux.
type jitterQueue struct {
	delay time.Duration
	q     []heldUnit
}

func (j *jitterQueue) push(u *unit, now time.Time) { j.q = append(j.q, heldUnit{u, now}) }

// due reports how long until the oldest unit is due (<= 0: now), and false
// when the queue is empty.
func (j *jitterQueue) due(c *mediaClock, now time.Time) (time.Duration, bool) {
	if len(j.q) == 0 {
		return 0, false
	}
	h := j.q[0]
	if wait := h.at.Add(j.delay + maxHold).Sub(now); wait <= 0 {
		return 0, true
	}
	est, ok := c.estimate(now)
	if !ok {
		return 0, true
	}
	age := time.Duration(ptsDiff(est, h.u.pts)) * time.Second / 90000
	return j.delay - age, true
}

// pop removes the oldest unit.
func (j *jitterQueue) pop() *unit {
	u := j.q[0].u
	j.q[0] = heldUnit{}
	j.q = j.q[1:]
	if len(j.q) == 0 {
		j.q = j.q[:0:0] // let the backing array go
	}
	return u
}
