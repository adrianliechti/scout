package codec

// VP9Size returns the size of a VP9 key frame (VP9 bitstream specification,
// 6.2); 0 for another frame.
func VP9Size(b []byte) (width, height int) {
	r := &bits{b: b}
	if r.u(2) != 2 { // frame_marker
		return 0, 0
	}
	profile := r.u(1) | r.u(1)<<1
	if profile == 3 && r.flag() { // reserved_zero
		return 0, 0
	}
	if r.u(2) != 0 { // show_existing_frame or frame_type
		return 0, 0
	}
	r.u(2) // show_frame and error_resilient_mode
	if r.u(24) != 0x498342 {
		return 0, 0
	}
	if profile >= 2 {
		r.u(1) // ten_or_twelve_bit
	}
	if r.u(3) != 7 { // color_space, other than RGB
		r.u(1) // color_range
		if profile&1 == 1 {
			r.u(2) // subsampling_x, subsampling_y
		}
	} else if profile&1 == 0 { // RGB requires profile 1 or 3
		return 0, 0
	}
	if profile&1 == 1 && r.flag() { // reserved_zero
		return 0, 0
	}
	width, height = int(r.u(16))+1, int(r.u(16))+1
	if r.bad {
		return 0, 0
	}
	return width, height
}

// VP9Superframe reports whether a VP9 chunk holds more than one frame (Annex
// B): those of its spatial layers, the smallest first, or frames not shown.
func VP9Superframe(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	marker := b[len(b)-1]
	frames, size := int(marker&7)+1, int(marker>>3&3)+1
	index := 2 + frames*size
	start := len(b) - index
	if marker>>5 != 6 || frames == 1 || start < 0 || b[start] != marker {
		return false
	}
	// A coincidental pair of markers must not inhibit a size change.
	var total uint64
	for off := start + 1; off < len(b)-1; off += size {
		var n uint64
		for i := range size {
			n |= uint64(b[off+i]) << (8 * i)
		}
		if n == 0 {
			return false
		}
		total += n
	}
	return total == uint64(start)
}
