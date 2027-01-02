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

// maxFrameMbs is the largest picture of each H.264 level, in macroblocks
// (Table A-1).
var maxFrameMbs = map[int]int{9: 99, 10: 99, 11: 396, 12: 396, 13: 396, 20: 396, 21: 792, 22: 1620, 30: 1620,
	31: 3600, 32: 5120, 40: 8192, 41: 8192, 42: 8704, 50: 22080, 51: 36864, 52: 36864, 60: 139264, 61: 139264, 62: 139264}

// AVCMaxFrame returns the largest picture of an H.264 level (level_idc),
// in macroblocks; 0 for an unknown level.
func AVCMaxFrame(level int) int { return maxFrameMbs[level] }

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
	s := AVCStream(sps)
	return s.Width, s.Height, s.Reorder
}

// Stream is what a video stream's headers say of it.
type Stream struct {
	Width, Height int // cropped; 0 when they can't be read
	// Reorder is how many decoded pictures may be held back before the
	// next to display is decoded. Unless ReorderKnown, the stream doesn't
	// say, and it is the most its level allows, which few streams use.
	Reorder      int
	ReorderKnown bool
	Color        Color
}

// Color is a stream's color space, as ITU-T H.273 numbers it; 0 and 2 are
// unknown, except that Matrix 0 is RGB when Known.
type Color struct {
	Known                       bool // the stream describes it
	Primaries, Transfer, Matrix int
	Full                        bool // full range; also without Known
}

// signal reads a VUI's video_signal_type, the same in H.264 and HEVC.
func (c *Color) signal(r *bits) {
	r.u(3) // video_format
	c.Full = r.flag()
	if r.flag() { // colour_description_present_flag
		c.Known = true
		c.Primaries, c.Transfer, c.Matrix = int(r.u(8)), int(r.u(8)), int(r.u(8))
	}
}

// AVCStream reads an H.264 SPS (a NAL unit, header included).
func AVCStream(sps []byte) (s Stream) {
	if len(sps) < 4 {
		return Stream{}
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
			return Stream{}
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
		return Stream{}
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
	width, height := int(w)*16, int(h)*16
	if r.flag() {
		left, right, top, bottom := r.ue(), r.ue(), r.ue(), r.ue()
		if max(left, right, top, bottom) > 131072 {
			return Stream{}
		}
		width -= int(left+right) * cropX
		height -= int(top+bottom) * cropY
	}
	if r.bad || width <= 0 || height <= 0 {
		return Stream{}
	}
	if noReorder || pocType == 2 {
		s.ReorderKnown = true // output order is decoding order
	}
	s.Width, s.Height = width, height
	dpb := 16
	if mbs, ok := maxDpbMbs[level]; ok && w*h > 0 {
		dpb = min(mbs/int(w*h), 16)
	}
	if !s.ReorderKnown {
		s.Reorder = dpb
	}
	if !r.flag() { // vui_parameters_present_flag
		return s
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
		s.Color.signal(r)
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
		return s
	}
	r.u(1)
	r.ue()
	r.ue()
	r.ue()
	r.ue()
	reorder := r.ue()
	if !r.bad && reorder <= 16 && !s.ReorderKnown {
		s.Reorder, s.ReorderKnown = int(reorder), true
	}
	return s
}

// HEVCReorder returns how many decoded pictures an HEVC stream may hold
// back, from the SPS of its hvcC (sps_max_num_reorder_pics of its
// highest sub-layer); 0 without one.
func HEVCReorder(hvcC []byte) int { return HEVCStream(hvcC).Reorder }

// HEVCStream reads the SPS of an hvcC.
func HEVCStream(hvcC []byte) Stream {
	for i, units := range HEVCParameterSets(hvcC) {
		if i == 1 && len(units) > 0 {
			return readHEVC(units[0]).Stream
		}
	}
	return Stream{}
}

// hevcInfo is what an HEVC SPS says of its stream.
type hevcInfo struct {
	Stream
	layers        int // temporal sub-layers
	nested        bool
	profile       []byte // general profile space to level: 12 bytes
	chroma        int
	luma8, color8 int // the samples' bits beyond 8
}

func readHEVC(sps []byte) (s hevcInfo) {
	if len(sps) < 3 {
		return s
	}
	b := rbsp(sps[2:])
	r := &bits{b: b}
	r.u(4)
	maxSub := int(r.u(3))
	s.layers, s.nested = maxSub+1, r.flag()
	if len(b) >= 13 {
		s.profile = b[1:13]
	}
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
	s.chroma = int(r.ue() & 3)
	cropX, cropY := 1, 1
	switch s.chroma {
	case 1:
		cropX, cropY = 2, 2
	case 2:
		cropX = 2
	case 3:
		r.u(1)
	}
	w, h := r.ue(), r.ue()
	if w <= 16384 && h <= 16384 {
		s.Width, s.Height = int(w), int(h)
	}
	if r.flag() { // conformance_window_flag
		left, right, top, bottom := r.ue(), r.ue(), r.ue(), r.ue()
		if max(left, right, top, bottom) <= 16384 {
			s.Width -= int(left+right) * cropX
			s.Height -= int(top+bottom) * cropY
		}
	}
	s.luma8, s.color8 = int(r.ue()&7), int(r.ue()&7)
	pocBits := int(r.ue()) + 4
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
	if r.bad || s.Width <= 0 || s.Height <= 0 {
		s.Width, s.Height = 0, 0
	}
	if r.bad || reorder > 16 {
		reorder = 16
	}
	s.Reorder, s.ReorderKnown = int(reorder), true
	var c Color
	if c.hevc(r, s.chroma, pocBits); !r.bad {
		s.Color = c
	}
	return s
}

// hevc reads the color space of an SPS's VUI, past what comes before it.
func (c *Color) hevc(r *bits, chroma, pocBits int) {
	for range 6 { // block sizes and transform depths
		r.ue()
	}
	if r.flag() && r.flag() { // scaling lists
		for size := range 4 {
			step := 1
			if size == 3 {
				step = 3
			}
			for m := 0; m < 6; m += step {
				if !r.flag() {
					r.ue()
					continue
				}
				if size > 1 {
					r.se()
				}
				for range min(64, 1<<(4+size*2)) {
					r.se()
				}
			}
		}
	}
	r.u(2)
	if r.flag() { // pcm_enabled_flag
		r.u(8)
		r.ue()
		r.ue()
		r.u(1)
	}
	// Short-term reference picture sets: a set may be told from the one
	// before, whose size it then needs.
	sets := int(r.ue())
	if sets > 64 {
		r.bad = true
		return
	}
	last := 0 // pictures in the set before
	for i := range sets {
		if i > 0 && r.flag() { // inter_ref_pic_set_prediction_flag
			r.u(1)
			r.ue()
			n := 0
			for range last + 1 {
				if used := r.flag(); used || r.flag() {
					n++
				}
			}
			last = n
			continue
		}
		n := int(r.ue()) + int(r.ue())
		if n > 16 {
			r.bad = true
			return
		}
		for range n {
			r.ue()
			r.u(1)
		}
		last = n
	}
	if r.flag() { // long_term_ref_pics_present_flag
		n := int(r.ue())
		for i := 0; i < n && !r.bad; i++ {
			r.u(pocBits + 1)
		}
	}
	r.u(2)
	if !r.flag() { // vui_parameters_present_flag
		return
	}
	if r.flag() && r.u(8) == 255 { // aspect_ratio_info_present_flag
		r.u(32)
	}
	if r.flag() { // overscan_info_present_flag
		r.u(1)
	}
	if r.flag() { // video_signal_type_present_flag
		c.signal(r)
	}
}

// HEVCConfig builds an HEVCDecoderConfigurationRecord (hvcC) from VPS, SPS
// and PPS NAL units; nil without all three.
func HEVCConfig(vps, sps, pps [][]byte) []byte {
	if len(vps) == 0 || len(sps) == 0 || len(pps) == 0 {
		return nil
	}
	s := readHEVC(sps[0])
	if s.profile == nil || s.Width == 0 {
		return nil
	}
	nested := byte(0)
	if s.nested {
		nested = 1
	}
	out := append([]byte{1}, s.profile...)
	out = append(out, 0xF0, 0, 0xFC, 0xFC|byte(s.chroma), 0xF8|byte(s.luma8), 0xF8|byte(s.color8), 0, 0,
		byte(s.layers)<<3|nested<<2|3, 3)
	for i, units := range [][][]byte{vps, sps, pps} {
		if len(units) > 0xFFFF {
			return nil
		}
		out = append(out, 0x80|byte(32+i))
		out = binary.BigEndian.AppendUint16(out, uint16(len(units)))
		if out = appendParameterSets(out, units); out == nil {
			return nil
		}
	}
	return out
}

// HEVCParameterSets returns the VPS, SPS and PPS NAL units of an hvcC.
func HEVCParameterSets(hvcC []byte) (sets [3][][]byte) {
	if len(hvcC) < 23 {
		return sets
	}
	b := hvcC[23:]
	for n := int(hvcC[22]); n > 0 && len(b) >= 3; n-- {
		typ := int(b[0]&0x3F) - 32
		count := int(binary.BigEndian.Uint16(b[1:]))
		b = b[3:]
		for i := 0; i < count && len(b) >= 2; i++ {
			l := int(binary.BigEndian.Uint16(b))
			if len(b) < 2+l {
				return sets
			}
			if typ >= 0 && typ < 3 {
				sets[typ] = append(sets[typ], b[2:2+l])
			}
			b = b[2+l:]
		}
	}
	return sets
}
