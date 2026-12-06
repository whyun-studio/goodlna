package castplus

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// Media arrives on plain TCP as 4-byte length + RTP packet. RTP carries
// MPEG PES packets (video stream 0xE0, audio 0xC0) split across packets;
// the PES payload is IV || AES-CTR(elementary stream) with the service key.

const (
	mediaMaxFrame = 10 << 20
	maxPES        = 10 << 20
	rtpVideo      = 96
	rtpAudio      = 97
)

type rtpPacket struct {
	payload []byte
	typ     int
	seq     uint16
	marker  bool
}

func parseRTP(b []byte) (rtpPacket, error) {
	if len(b) < 12 || b[0]&0xc0 != 0x80 {
		return rtpPacket{}, errors.New("not RTP v2")
	}
	typ := int(b[1] & 0x7f)
	off := 12 + int(b[0]&0x0f)*4
	if (typ != 96 && typ != 97 && typ != 98) || off >= len(b) {
		return rtpPacket{}, fmt.Errorf("unsupported RTP type %d", typ)
	}
	// HiSight counts video extension bytes directly; audio has a one-byte flag.
	if b[0]&0x10 != 0 {
		if typ == rtpVideo {
			if len(b)-off < 4 || binary.BigEndian.Uint16(b[off:])&1 == 0 {
				return rtpPacket{}, errors.New("bad RTP extension")
			}
			off += 4 + int(binary.BigEndian.Uint16(b[off+2:]))
		} else {
			off++
		}
	}
	if off >= len(b) {
		return rtpPacket{}, errors.New("empty RTP payload")
	}
	return rtpPacket{payload: b[off:], typ: typ, seq: binary.BigEndian.Uint16(b[2:]), marker: b[1]&0x80 != 0}, nil
}

// unit is one decrypted access unit.
type unit struct {
	video bool
	pts   uint64 // 90 kHz
	data  []byte
	key   bool // H.264 IDR
}

func readPTS(b []byte) uint64 {
	return uint64(b[0]&0x0e)<<29 | uint64(b[1])<<22 | uint64(b[2]&0xfe)<<14 | uint64(b[3])<<7 | uint64(b[4])>>1
}

// h264Types returns a bit mask of the NAL unit types in an Annex B stream.
func h264Types(b []byte) uint32 {
	var types uint32
	for i := 2; i+1 < len(b); i++ {
		if b[i] == 1 && b[i-1] == 0 && b[i-2] == 0 && b[i+1]&0x80 == 0 {
			if t := b[i+1] & 0x1f; t > 0 && t <= 23 {
				types |= 1 << t
			}
		}
	}
	return types
}

// assembler rebuilds PES packets from one RTP stream.
type assembler struct {
	video   bool
	pake    *pake
	pes     []byte
	lastSeq uint16
	started bool
}

func startsPES(b []byte, video bool) bool {
	if len(b) < 4 || b[0] != 0 || b[1] != 0 || b[2] != 1 {
		return false
	}
	if video {
		return b[3]&0xf0 == 0xe0
	}
	return b[3]&0xe0 == 0xc0
}

// push adds one RTP packet; it returns a unit when a PES packet completes.
func (a *assembler) push(pkt rtpPacket) (*unit, error) {
	if startsPES(pkt.payload, a.video) {
		a.pes = a.pes[:0]
		a.started = true
	} else if !a.started || len(a.pes) == 0 || (pkt.seq != a.lastSeq+1 && !(a.lastSeq == 64999 && pkt.seq == 0)) {
		// Lost the start of this PES (or a packet in it): wait for the next one.
		a.pes = a.pes[:0]
		a.started = false
		return nil, nil
	}
	a.lastSeq = pkt.seq
	if len(a.pes)+len(pkt.payload) > maxPES {
		a.pes, a.started = a.pes[:0], false
		return nil, errors.New("PES too large")
	}
	a.pes = append(a.pes, pkt.payload...)
	declared := 0
	if len(a.pes) >= 6 {
		declared = int(binary.BigEndian.Uint16(a.pes[4:]))
	}
	if (a.video && pkt.marker) || (!a.video && declared != 0 && len(a.pes) >= declared+6) {
		u, err := a.finish()
		a.pes, a.started = a.pes[:0], false
		return u, err
	}
	return nil, nil
}

func (a *assembler) finish() (*unit, error) {
	pes := a.pes
	if len(pes) < 14 || pes[6] != 0x84 || pes[7]&0x80 == 0 {
		return nil, errors.New("unexpected PES header")
	}
	if d := int(binary.BigEndian.Uint16(pes[4:])); d != 0 && d+6 != len(pes) {
		return nil, errors.New("PES length mismatch")
	}
	// The HiSight PES extension length is used only when its private extension flag is set.
	off := 14
	if pes[7]&1 != 0 && pes[8] != 0 {
		off = 15 + int(pes[8])
	}
	if off > len(pes) || len(pes)-off <= ivSize {
		return nil, errors.New("PES payload too short")
	}
	plain, err := a.pake.open(pes[off:])
	if err != nil {
		return nil, err
	}
	u := &unit{video: a.video, pts: readPTS(pes[9:14]), data: plain}
	if a.video {
		u.key = h264Types(plain)&(1<<5) != 0
	}
	return u, nil
}

// readMedia reads length-prefixed RTP from r and sends decrypted units to
// out until r fails.
func readMedia(r io.Reader, video bool, p *pake, out chan<- *unit, done <-chan struct{}, logBad func(error)) error {
	a := &assembler{video: video, pake: p}
	var hdr [4]byte
	buf := make([]byte, 64*1024)
	bad := 0
	for {
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			return err
		}
		n := binary.BigEndian.Uint32(hdr[:])
		if n == 0 || n > mediaMaxFrame {
			return fmt.Errorf("invalid media frame length %d", n)
		}
		if int(n) > cap(buf) {
			buf = make([]byte, n)
		}
		b := buf[:n]
		if _, err := io.ReadFull(r, b); err != nil {
			return err
		}
		pkt, err := parseRTP(b)
		var u *unit
		if err == nil {
			u, err = a.push(pkt)
		}
		if err != nil {
			if bad++; bad <= 3 {
				logBad(err)
			}
			continue
		}
		if u != nil {
			select {
			case out <- u:
			case <-done:
				return nil
			}
		}
	}
}
