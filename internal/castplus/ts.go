package castplus

import (
	"sync"
)

// The decrypted streams are re-muxed into MPEG-TS for mpv. The phone's own
// PTS values (90 kHz, one clock for audio and video) are kept, so mpv does
// the A/V sync.

const (
	tsPacket   = 188
	pidPMT     = 0x1000
	pidVideo   = 0x100
	pidAudio   = 0x101
	streamH264 = 0x1b
	streamAAC  = 0x0f // ADTS
)

var crcTable = func() (t [256]uint32) {
	for i := range t {
		c := uint32(i) << 24
		for range 8 {
			if c&0x80000000 != 0 {
				c = c<<1 ^ 0x04c11db7
			} else {
				c <<= 1
			}
		}
		t[i] = c
	}
	return
}()

func crc32mpeg(b []byte) uint32 {
	c := uint32(0xffffffff)
	for _, x := range b {
		c = c<<8 ^ crcTable[byte(c>>24)^x]
	}
	return c
}

type tsMuxer struct {
	audio bool
	cc    map[uint16]byte
}

func newTSMuxer(audio bool) *tsMuxer {
	return &tsMuxer{audio: audio, cc: map[uint16]byte{}}
}

func (m *tsMuxer) nextCC(pid uint16) byte {
	c := m.cc[pid]
	m.cc[pid] = (c + 1) & 0x0f
	return c
}

// section wraps a PSI section in one TS packet.
func (m *tsMuxer) section(pid uint16, sec []byte) []byte {
	crc := crc32mpeg(sec)
	sec = append(sec, byte(crc>>24), byte(crc>>16), byte(crc>>8), byte(crc))
	p := make([]byte, tsPacket)
	p[0], p[1], p[2], p[3] = 0x47, 0x40|byte(pid>>8), byte(pid), 0x10|m.nextCC(pid)
	p[4] = 0 // pointer field
	n := copy(p[5:], sec)
	for i := 5 + n; i < tsPacket; i++ {
		p[i] = 0xff
	}
	return p
}

func (m *tsMuxer) psi() []byte {
	pat := []byte{0x00, 0xb0, 0x0d, 0x00, 0x01, 0xc1, 0x00, 0x00, 0x00, 0x01, 0xe0 | pidPMT>>8, pidPMT & 0xff}
	es := []byte{streamH264, 0xe0 | pidVideo>>8, pidVideo & 0xff, 0xf0, 0x00}
	if m.audio {
		es = append(es, streamAAC, 0xe0|pidAudio>>8, pidAudio&0xff, 0xf0, 0x00)
	}
	secLen := 9 + len(es) + 4
	pmt := []byte{0x02, 0xb0 | byte(secLen>>8), byte(secLen), 0x00, 0x01, 0xc1, 0x00, 0x00,
		0xe0 | pidVideo>>8, pidVideo & 0xff, 0xf0, 0x00}
	pmt = append(pmt, es...)
	out := m.section(0, pat)
	return append(out, m.section(pidPMT, pmt)...)
}

func ptsBytes(marker byte, pts uint64) []byte {
	pts &= 1<<33 - 1
	return []byte{
		marker<<4 | byte(pts>>29)&0x0e | 1,
		byte(pts >> 22), byte(pts>>14) | 1,
		byte(pts >> 7), byte(pts<<1) | 1,
	}
}

// pes packetizes one access unit. Video carries the PCR (PTS minus 100 ms).
func (m *tsMuxer) pes(u *unit) []byte {
	pid, sid := uint16(pidAudio), byte(0xc0)
	if u.video {
		pid, sid = pidVideo, 0xe0
	}
	hdr := []byte{0, 0, 1, sid, 0, 0, 0x84, 0x80, 5}
	hdr = append(hdr, ptsBytes(2, u.pts)...)
	if l := len(hdr) - 6 + len(u.data); !u.video && l <= 0xffff {
		hdr[4], hdr[5] = byte(l>>8), byte(l)
	}
	payload := append(hdr, u.data...)

	var out []byte
	first := true
	for len(payload) > 0 {
		p := make([]byte, tsPacket)
		p[0], p[1], p[2] = 0x47, byte(pid>>8), byte(pid)
		if first {
			p[1] |= 0x40
		}
		var af []byte
		if first && u.video {
			pcr := u.pts - 9000
			if u.pts < 9000 {
				pcr = 0
			}
			af = []byte{0x10, byte(pcr >> 25), byte(pcr >> 17), byte(pcr >> 9), byte(pcr >> 1), byte(pcr<<7) | 0x7e, 0}
		}
		room := tsPacket - 4
		if af != nil {
			room -= 1 + len(af)
		}
		if len(payload) < room {
			// Stuff with the adaptation field.
			need := room - len(payload)
			if af == nil {
				if need == 1 {
					af = []byte{} // length byte only
				} else {
					af = append([]byte{0x00}, make([]byte, need-2)...)
					for i := 1; i < len(af); i++ {
						af[i] = 0xff
					}
				}
			} else {
				for range need {
					af = append(af, 0xff)
				}
			}
			room = len(payload)
		}
		i := 4
		if af != nil {
			p[3] = 0x30 | m.nextCC(pid)
			p[4] = byte(len(af))
			copy(p[5:], af)
			i = 5 + len(af)
		} else {
			p[3] = 0x10 | m.nextCC(pid)
		}
		copy(p[i:], payload[:room])
		payload = payload[room:]
		out = append(out, p...)
		first = false
	}
	return out
}

// hub fans the TS out to HTTP viewers (normally one mpv). A new viewer gets
// the PSI and everything since the last key frame, so it starts decoding at
// once instead of waiting for the next IDR.
type hub struct {
	mu     sync.Mutex
	gop    []byte
	subs   map[chan []byte]struct{}
	closed bool
}

const maxGOPCache = 8 << 20

func newHub() *hub { return &hub{subs: map[chan []byte]struct{}{}} }

// write publishes TS bytes; keyStart marks the beginning of a GOP (PSI + IDR).
func (h *hub) write(b []byte, keyStart bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if keyStart {
		h.gop = h.gop[:0]
	}
	if len(h.gop)+len(b) <= maxGOPCache {
		h.gop = append(h.gop, b...)
	}
	for ch := range h.subs {
		select {
		case ch <- b:
		default: // viewer stalled; drop it rather than buffer without bound
			delete(h.subs, ch)
			close(ch)
		}
	}
}

func (h *hub) subscribe() (chan []byte, []byte, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, nil, false
	}
	ch := make(chan []byte, 512)
	h.subs[ch] = struct{}{}
	return ch, append([]byte(nil), h.gop...), true
}

func (h *hub) unsubscribe(ch chan []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.subs[ch]; ok {
		delete(h.subs, ch)
		close(ch)
	}
}

func (h *hub) viewers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

func (h *hub) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for ch := range h.subs {
		close(ch)
	}
	h.subs = map[chan []byte]struct{}{}
}
