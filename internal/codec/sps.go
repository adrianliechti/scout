package codec

import "encoding/binary"

// bits reads a NAL unit's RBSP (emulation prevention bytes removed) bit
// by bit; reading past its end yields zeros and sets bad.
type bits struct {
	b   []byte
	pos int
	bad bool
}

func rbsp(nal []byte) []byte {
	out := make([]byte, 0, len(nal))
	zeros := 0
	for _, c := range nal {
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

func (r *bits) u(n int) uint32 {
	var v uint32
	for i := 0; i < n; i++ {
		if r.pos >= len(r.b)*8 {
			r.bad = true
			return v
		}
		v = v<<1 | uint32(r.b[r.pos/8]>>(7-r.pos%8))&1
		r.pos++
	}
	return v
}

func (r *bits) flag() bool { return r.u(1) == 1 }

// ue reads an unsigned Exp-Golomb code.
func (r *bits) ue() uint32 {
	zeros := 0
	for !r.bad && r.u(1) == 0 {
		zeros++
		if zeros > 31 {
			r.bad = true
			return 0
		}
	}
	return (1<<zeros - 1) + r.u(zeros)
}

func (r *bits) se() int32 {
	v := r.ue()
	if v&1 == 1 {
		return int32((v + 1) / 2)
	}
	return -int32(v / 2)
}

// maxDpbMbs is the decoded picture buffer's size in macroblocks of each
// H.264 level (Table A-1).
var maxDpbMbs = map[uint32]int{9: 396, 10: 396, 11: 900, 12: 2376, 13: 2376, 20: 2376, 21: 4752, 22: 8100, 30: 8100,
	31: 18000, 32: 20480, 40: 32768, 41: 32768, 42: 34816, 50: 110400, 51: 184320, 52: 184320, 60: 696320, 61: 696320, 62: 696320}

// AVCReorder returns how many decoded pictures an H.264 stream may hold
// back before the next to display is decoded, from its SPS (a NAL unit,
// header included): 0 when they come in display order.
func AVCReorder(sps []byte) int {
	_, _, reorder := AVCInfo(sps)
	return reorder
}

// AVCInfo returns the cropped picture size and reordering depth from an
// SPS. Transport streams have no container header giving the picture size.
func AVCInfo(sps []byte) (width, height, depth int) {
	if len(sps) < 4 {
		return 0, 0, 0
	}
	r := &bits{b: rbsp(sps[1:])}
	profile := r.u(8)
	constraints := r.u(8)
	level := r.u(8)
	r.ue() // seq_parameter_set_id
	chroma := uint32(1)
	noReorder := profile == 66
	switch profile {
	case 100, 110, 122, 244, 44, 83, 86, 118, 128, 138, 139, 134, 135:
		chroma = r.ue()
		if chroma > 3 {
			return 0, 0, 0
		}
		if chroma == 3 {
			r.u(1)
		}
		r.ue()
		r.ue()
		r.u(1)
		if r.flag() { // seq_scaling_matrix_present_flag
			n := 8
			if chroma == 3 {
				n = 12
			}
			for i := 0; i < n; i++ {
				if r.flag() {
					size := 16
					if i >= 6 {
						size = 64
					}
					last, next := int32(8), int32(8)
					for j := 0; j < size && next != 0; j++ {
						next = (last + r.se() + 256) % 256
						if next != 0 {
							last = next
						}
					}
				}
			}
		}
		if constraints&0x10 != 0 && (profile == 44 || profile == 100 || profile == 110 || profile == 122 || profile == 244) {
			noReorder = true // the intra profiles
		}
	}
	r.ue() // log2_max_frame_num_minus4
	pocType := r.ue()
	switch pocType {
	case 0:
		r.ue()
	case 1:
		r.u(1)
		r.se()
		r.se()
		n := r.ue()
		for i := uint32(0); i < n && !r.bad; i++ {
			r.se()
		}
	}
	r.ue() // max_num_ref_frames
	r.u(1) // gaps_in_frame_num_value_allowed_flag
	w := r.ue() + 1
	h := r.ue() + 1
	if w == 0 || h == 0 || w > 4096 || h > 4096 {
		return 0, 0, 0
	}
	cropX, cropY := 1, 1
	if chroma == 1 || chroma == 2 {
		cropX = 2
	}
	if chroma == 1 {
		cropY = 2
	}
	frameMbsOnly := r.flag()
	if !frameMbsOnly {
		r.u(1)
		h *= 2
		cropY *= 2
	}
	r.u(1) // direct_8x8_inference_flag
	width, height = int(w)*16, int(h)*16
	if r.flag() {
		left, right, top, bottom := r.ue(), r.ue(), r.ue(), r.ue()
		if max(left, right, top, bottom) > 131072 {
			return 0, 0, 0
		}
		width -= int(left+right) * cropX
		height -= int(top+bottom) * cropY
	}
	if r.bad || width <= 0 || height <= 0 {
		return 0, 0, 0
	}
	if noReorder || pocType == 2 {
		return width, height, 0 // output order is decoding order
	}
	dpb := 16
	if mbs, ok := maxDpbMbs[level]; ok && w*h > 0 {
		dpb = min(mbs/int(w*h), 16)
	}
	if !r.flag() { // vui_parameters_present_flag
		return width, height, dpb
	}
	if r.flag() { // aspect_ratio_info_present_flag
		if r.u(8) == 255 {
			r.u(16)
			r.u(16)
		}
	}
	if r.flag() { // overscan_info_present_flag
		r.u(1)
	}
	if r.flag() { // video_signal_type_present_flag
		r.u(4)
		if r.flag() {
			r.u(24)
		}
	}
	if r.flag() { // chroma_loc_info_present_flag
		r.ue()
		r.ue()
	}
	if r.flag() { // timing_info_present_flag
		r.u(32)
		r.u(32)
		r.u(1)
	}
	hrd := func() {
		n := r.ue()
		r.u(8)
		for i := uint32(0); i <= n && !r.bad; i++ {
			r.ue()
			r.ue()
			r.u(1)
		}
		r.u(20)
	}
	nal, vcl := r.flag(), false
	if nal {
		hrd()
	}
	if vcl = r.flag(); vcl {
		hrd()
	}
	if nal || vcl {
		r.u(1)
	}
	r.u(1)                  // pic_struct_present_flag
	if !r.flag() || r.bad { // bitstream_restriction_flag
		return width, height, dpb
	}
	r.u(1)
	r.ue()
	r.ue()
	r.ue()
	r.ue()
	reorder := r.ue()
	if r.bad || reorder > 16 {
		return width, height, dpb
	}
	return width, height, int(reorder)
}

// HEVCReorder returns how many decoded pictures an HEVC stream may hold
// back, from the SPS of its hvcC (sps_max_num_reorder_pics of its
// highest sub-layer); 0 without one.
func HEVCReorder(hvcC []byte) int {
	sps := hevcSPS(hvcC)
	if len(sps) < 3 {
		return 0
	}
	r := &bits{b: rbsp(sps[2:])}
	r.u(4)
	maxSub := int(r.u(3))
	r.u(1)
	// profile_tier_level(1, maxSub)
	r.u(8 + 32 + 48)
	r.u(8) // general_level_idc
	var profile, level [8]bool
	for i := 0; i < maxSub; i++ {
		profile[i], level[i] = r.flag(), r.flag()
	}
	if maxSub > 0 {
		for i := maxSub; i < 8; i++ {
			r.u(2)
		}
	}
	for i := 0; i < maxSub; i++ {
		if profile[i] {
			r.u(88)
		}
		if level[i] {
			r.u(8)
		}
	}
	r.ue() // sps_seq_parameter_set_id
	if r.ue() == 3 {
		r.u(1)
	}
	r.ue()
	r.ue()
	if r.flag() { // conformance_window_flag
		r.ue()
		r.ue()
		r.ue()
		r.ue()
	}
	r.ue()
	r.ue()
	r.ue() // log2_max_pic_order_cnt_lsb_minus4
	first := maxSub
	if r.flag() { // sps_sub_layer_ordering_info_present_flag
		first = 0
	}
	reorder := uint32(0)
	for i := first; i <= maxSub; i++ {
		r.ue()
		reorder = r.ue()
		r.ue()
	}
	if r.bad || reorder > 16 {
		return 16
	}
	return int(reorder)
}

// hevcSPS returns the first SPS NAL unit of an hvcC.
func hevcSPS(hvcC []byte) []byte {
	if len(hvcC) < 23 {
		return nil
	}
	b := hvcC[23:]
	for n := int(hvcC[22]); n > 0 && len(b) >= 3; n-- {
		typ := b[0] & 0x3F
		count := int(binary.BigEndian.Uint16(b[1:]))
		b = b[3:]
		for i := 0; i < count && len(b) >= 2; i++ {
			l := int(binary.BigEndian.Uint16(b))
			if len(b) < 2+l {
				return nil
			}
			if typ == 33 {
				return b[2 : 2+l]
			}
			b = b[2+l:]
		}
	}
	return nil
}
