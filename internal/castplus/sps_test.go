package castplus

import (
	"bytes"
	"encoding/binary"
	"testing"
)

type bitWriter struct {
	b []byte
	n int
}

func (w *bitWriter) bit(v uint) {
	if w.n%8 == 0 {
		w.b = append(w.b, 0)
	}
	w.b[len(w.b)-1] |= byte(v&1) << (7 - w.n%8)
	w.n++
}

func (w *bitWriter) bits(v uint, n int) {
	for i := n - 1; i >= 0; i-- {
		w.bit(v >> i)
	}
}

func (w *bitWriter) ue(v uint) {
	v++
	n := 0
	for x := v; x > 1; x >>= 1 {
		n++
	}
	w.bits(0, n)
	w.bits(v, n+1)
}

func (w *bitWriter) se(v int) {
	if v > 0 {
		w.ue(uint(2*v - 1))
	} else {
		w.ue(uint(-2 * v))
	}
}

// escape inserts emulation prevention bytes.
func escape(b []byte) []byte {
	var out []byte
	zeros := 0
	for _, c := range b {
		if zeros >= 2 && c <= 3 {
			out = append(out, 3)
			zeros = 0
		}
		out = append(out, c)
		if c == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return out
}

// makeSPS writes an SPS for a w x h 4:2:0 progressive picture.
func makeSPS(profile uint, w, h int, scaling bool) []byte {
	bw := &bitWriter{}
	bw.bits(profile, 8)
	bw.bits(0, 8)  // constraints
	bw.bits(40, 8) // level 4.0
	bw.ue(0)       // sps id
	if profile == 100 {
		bw.ue(1) // chroma_format_idc 4:2:0
		bw.ue(0)
		bw.ue(0)
		bw.bit(0)
		if scaling {
			bw.bit(1)
			for i := range 8 {
				if i == 0 || i == 6 {
					bw.bit(1)
					size := 16
					if i == 6 {
						size = 64
					}
					for range size {
						bw.se(1)
					}
				} else {
					bw.bit(0)
				}
			}
		} else {
			bw.bit(0)
		}
	}
	bw.ue(0) // log2_max_frame_num_minus4
	bw.ue(2) // pic_order_cnt_type
	bw.ue(1) // max_num_ref_frames
	bw.bit(0)
	mbW, mbH := (w+15)/16, (h+15)/16
	bw.ue(uint(mbW - 1))
	bw.ue(uint(mbH - 1))
	bw.bit(1) // frame_mbs_only
	bw.bit(1) // direct_8x8
	if mbW*16 != w || mbH*16 != h {
		bw.bit(1)
		bw.ue(0)
		bw.ue(uint(mbW*16-w) / 2)
		bw.ue(0)
		bw.ue(uint(mbH*16-h) / 2)
	} else {
		bw.bit(0)
	}
	bw.bit(0) // vui
	bw.bit(1) // rbsp stop bit
	return escape(bw.b)
}

func TestSPSSize(t *testing.T) {
	for _, c := range []struct {
		profile uint
		w, h    int
		scaling bool
	}{
		{66, 1080, 2340, false},
		{66, 2340, 1080, false},
		{100, 1920, 1080, false},
		{100, 1080, 2340, true},
		{100, 16, 16, false}, // all-zero size fields: exercises emulation prevention
	} {
		sps := makeSPS(c.profile, c.w, c.h, c.scaling)
		stream := append([]byte{0, 0, 0, 1, 0x67}, sps...)
		stream = append(stream, 0, 0, 0, 1, 0x68, 0xce, 0x3c, 0x80, 0, 0, 1, 0x65, 0x88)
		nal := findSPS(stream)
		if !bytes.Equal(nal, sps) {
			t.Fatalf("%+v: findSPS % x, want % x", c, nal, sps)
		}
		w, h, err := spsSize(nal)
		if err != nil || w != c.w || h != c.h {
			t.Fatalf("%+v: got %dx%d %v", c, w, h, err)
		}
	}
	if findSPS([]byte{0, 0, 1, 0x65, 1, 2}) != nil {
		t.Fatal("found an SPS in a slice")
	}
}

func TestDisplayExtension(t *testing.T) {
	ext := make([]byte, 20)
	copy(ext, []byte{0x00, 0x10, 0x01, 0x04})
	ext[8], ext[9] = 0x40, 0x40
	binary.BigEndian.PutUint16(ext[12:], 2340)
	binary.BigEndian.PutUint16(ext[14:], 1080)
	d, ok := parseDisplayExt(ext)
	if !ok || d != (displayInfo{rotation: 90, mode: 2, width: 2340, height: 1080}) {
		t.Fatalf("%+v %v", d, ok)
	}
	if _, ok := parseDisplayExt(ext[:12]); ok {
		t.Fatal("short extension accepted")
	}

	// It reaches parseRTP's result.
	pkt := []byte{0x90, rtpVideo, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0, byte(len(ext))}
	pkt = append(append(pkt, ext...), 0, 0, 1, 0xe0)
	r, err := parseRTP(pkt)
	if err != nil || !bytes.Equal(r.ext, ext) || !bytes.Equal(r.payload, []byte{0, 0, 1, 0xe0}) {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestLetterboxCrop(t *testing.T) {
	portrait := displayInfo{width: 1080, height: 2340}
	for _, c := range []struct {
		g    geometry
		want string
	}{
		{geometry{1080, 2340, portrait}, ""},
		{geometry{1080, 2340, displayInfo{rotation: 90, width: 1080, height: 2340}}, "1080x498+0+920"},
		{geometry{1080, 2340, displayInfo{rotation: 270, width: 2340, height: 1080}}, "1080x498+0+920"},
		{geometry{1080, 2340, displayInfo{rotation: 180, width: 1080, height: 2340}}, ""},
		{geometry{2340, 1080, displayInfo{rotation: 90, width: 1080, height: 2340}}, ""}, // phone re-encoded: nothing to crop
		{geometry{1080, 2340, displayInfo{rotation: 90}}, ""},                            // no screen size
		{geometry{0, 0, displayInfo{rotation: 90, width: 1080, height: 2340}}, ""},       // no SPS yet
	} {
		if got := letterboxCrop(c.g); got != c.want {
			t.Errorf("%+v: %q, want %q", c.g, got, c.want)
		}
	}
}
