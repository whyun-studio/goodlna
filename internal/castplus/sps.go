package castplus

import "errors"

// The phone re-encodes at a new size when it rotates; the new size is in
// the H.264 sequence parameter set sent with the next IDR frame.

// bitReader reads an RBSP (emulation prevention bytes already removed).
type bitReader struct {
	b   []byte
	pos int // in bits
}

var errShortSPS = errors.New("SPS too short")

func (r *bitReader) bit() (uint, error) {
	if r.pos >= len(r.b)*8 {
		return 0, errShortSPS
	}
	v := uint(r.b[r.pos/8]>>(7-r.pos%8)) & 1
	r.pos++
	return v, nil
}

func (r *bitReader) bits(n int) (uint, error) {
	var v uint
	for range n {
		b, err := r.bit()
		if err != nil {
			return 0, err
		}
		v = v<<1 | b
	}
	return v, nil
}

// ue reads an unsigned Exp-Golomb code.
func (r *bitReader) ue() (uint, error) {
	zeros := 0
	for {
		b, err := r.bit()
		if err != nil {
			return 0, err
		}
		if b == 1 {
			break
		}
		if zeros++; zeros > 31 {
			return 0, errors.New("bad Exp-Golomb code")
		}
	}
	v, err := r.bits(zeros)
	return 1<<zeros - 1 + v, err
}

func (r *bitReader) se() (int, error) {
	v, err := r.ue()
	if v&1 == 1 {
		return int(v+1) / 2, err
	}
	return -int(v / 2), err
}

// unescapeRBSP drops the 0x03 in every 00 00 03 sequence.
func unescapeRBSP(b []byte) []byte {
	out := make([]byte, 0, len(b))
	zeros := 0
	for _, c := range b {
		if zeros >= 2 && c == 3 {
			zeros = 0
			continue
		}
		if c == 0 {
			zeros++
		} else {
			zeros = 0
		}
		out = append(out, c)
	}
	return out
}

// findSPS returns the first SPS NAL unit (without its header byte) in an
// Annex B stream.
func findSPS(b []byte) []byte {
	start := -1
	for i := 2; i+1 < len(b); i++ {
		if b[i] != 1 || b[i-1] != 0 || b[i-2] != 0 {
			continue
		}
		if start >= 0 { // the SPS ends at the next start code
			end := i - 2
			if end > start && b[end-1] == 0 {
				end-- // 4-byte start code
			}
			return b[start:end]
		}
		if b[i+1]&0x1f == 7 {
			start = i + 2
		}
	}
	if start >= 0 && start < len(b) {
		return b[start:]
	}
	return nil
}

// spsSize returns the displayed picture size from an SPS payload.
func spsSize(nal []byte) (width, height int, err error) {
	r := &bitReader{b: unescapeRBSP(nal)}
	profile, err := r.bits(8)
	if err != nil {
		return 0, 0, err
	}
	r.bits(16)                        // constraint flags, level
	if _, err := r.ue(); err != nil { // seq_parameter_set_id
		return 0, 0, err
	}
	chroma := uint(1)
	switch profile {
	case 100, 110, 122, 244, 44, 83, 86, 118, 128, 138, 139, 134, 135:
		if chroma, err = r.ue(); err != nil {
			return 0, 0, err
		}
		if chroma == 3 {
			r.bit() // separate_colour_plane_flag
		}
		r.ue()  // bit_depth_luma_minus8
		r.ue()  // bit_depth_chroma_minus8
		r.bit() // qpprime_y_zero_transform_bypass_flag
		if present, _ := r.bit(); present == 1 {
			lists := 8
			if chroma == 3 {
				lists = 12
			}
			for i := range lists {
				if p, _ := r.bit(); p == 0 {
					continue
				}
				size := 16
				if i >= 6 {
					size = 64
				}
				last, next := 8, 8
				for range size {
					if next != 0 {
						delta, err := r.se()
						if err != nil {
							return 0, 0, err
						}
						next = (last + delta + 256) % 256
					}
					if next != 0 {
						last = next
					}
				}
			}
		}
	}
	r.ue() // log2_max_frame_num_minus4
	pocType, err := r.ue()
	if err != nil {
		return 0, 0, err
	}
	switch pocType {
	case 0:
		r.ue() // log2_max_pic_order_cnt_lsb_minus4
	case 1:
		r.bit() // delta_pic_order_always_zero_flag
		r.se()  // offset_for_non_ref_pic
		r.se()  // offset_for_top_to_bottom_field
		n, err := r.ue()
		if err != nil || n > 255 {
			return 0, 0, errors.New("bad SPS")
		}
		for range n {
			r.se()
		}
	}
	r.ue()  // max_num_ref_frames
	r.bit() // gaps_in_frame_num_value_allowed_flag
	wMbs, _ := r.ue()
	hMapUnits, _ := r.ue()
	frameMbsOnly, _ := r.bit()
	if frameMbsOnly == 0 {
		r.bit() // mb_adaptive_frame_field_flag
	}
	r.bit() // direct_8x8_inference_flag
	cropped, err := r.bit()
	if err != nil {
		return 0, 0, err
	}
	width = int(wMbs+1) * 16
	height = int(hMapUnits+1) * 16 * int(2-frameMbsOnly)
	if cropped == 1 {
		left, _ := r.ue()
		right, _ := r.ue()
		top, _ := r.ue()
		bottom, err := r.ue()
		if err != nil {
			return 0, 0, err
		}
		cx, cy := uint(1), 2-frameMbsOnly
		switch chroma {
		case 1:
			cx, cy = 2, 2*(2-frameMbsOnly)
		case 2:
			cx = 2
		}
		width -= int(cx * (left + right))
		height -= int(cy * (top + bottom))
	}
	if width <= 0 || height <= 0 || width > 8192 || height > 8192 {
		return 0, 0, errors.New("implausible SPS size")
	}
	return width, height, nil
}
