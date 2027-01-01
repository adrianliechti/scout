package codec

// AV1 sequence headers (AV1 bitstream specification, 5.5), as much as a
// decoder's configuration needs of them.

const (
	obuSequence  = 1
	obuDelimiter = 2
)

// av1Sequence is what a sequence header says of its stream.
type av1Sequence struct {
	Stream
	profile, level, tier int
	depth, twelve, mono  int
	subX, subY, position int
}

// AV1Sample splits a coded frame (a temporal unit, in the low-overhead
// format) into a decoder configuration record (av1C) of its sequence
// header, nil without one, and the sample a container holds: the unit
// without its temporal delimiter. The stream's size is the largest frame of
// the sequence.
func AV1Sample(unit []byte) (config, sample []byte, stream Stream) {
	rest := unit
	for len(rest) > 0 {
		head := rest[0]
		typ, n := head>>3&15, 1
		if head&4 != 0 { // extension
			n = 2
		}
		size := len(rest) - n
		if head&2 != 0 { // has_size_field
			v, k := 0, 0
			for ; k < 8 && n+k < len(rest); k++ {
				c := rest[n+k]
				v |= int(c&0x7F) << (7 * k)
				if c&0x80 == 0 {
					break
				}
			}
			n += k + 1
			size = v
		}
		if n > len(rest) || size < 0 || size > len(rest)-n {
			return config, unit, stream // (the decoder's to judge)
		}
		payload := rest[n : n+size]
		if typ == obuSequence && config == nil {
			if s, ok := readAV1Sequence(payload); ok {
				stream = s.Stream
				config = append([]byte{0x81, byte(s.profile<<5 | s.level),
					byte(s.tier<<7 | s.depth<<6 | s.twelve<<5 | s.mono<<4 | s.subX<<3 | s.subY<<2 | s.position), 0,
					obuSequence<<3 | 2}, leb128(size)...)
				config = append(config, payload...)
			}
		}
		if typ == obuDelimiter && len(sample) == 0 && len(rest) == len(unit) {
			sample = unit[n+size:]
		}
		rest = rest[n+size:]
	}
	if sample == nil {
		sample = unit
	}
	return config, sample, stream
}

func leb128(v int) []byte {
	var out []byte
	for v >= 0x80 {
		out = append(out, byte(v)|0x80)
		v >>= 7
	}
	return append(out, byte(v))
}

func readAV1Sequence(b []byte) (s av1Sequence, ok bool) {
	r := &bits{b: b}
	s.profile = int(r.u(3))
	r.u(1) // still_picture
	reduced := r.flag()
	if reduced {
		s.level = int(r.u(5))
	} else {
		delay, model := 0, false
		if r.flag() { // timing_info_present_flag
			r.u(32)
			r.u(32)
			if r.flag() {
				r.ue() // (uvlc: an Exp-Golomb code)
			}
			if model = r.flag(); model {
				delay = int(r.u(5)) + 1
				r.u(32)
				r.u(10)
			}
		}
		initial := r.flag()
		for i, n := 0, int(r.u(5)); i <= n && !r.bad; i++ {
			r.u(12)
			level, tier := int(r.u(5)), 0
			if level > 7 {
				tier = int(r.u(1))
			}
			if i == 0 {
				s.level, s.tier = level, tier
			}
			if model && r.flag() {
				r.u(delay)
				r.u(delay)
				r.u(1)
			}
			if initial && r.flag() {
				r.u(4)
			}
		}
	}
	wb, hb := int(r.u(4))+1, int(r.u(4))+1
	s.Width, s.Height = int(r.u(wb))+1, int(r.u(hb))+1
	if !reduced && r.flag() { // frame_id_numbers_present_flag
		r.u(7)
	}
	r.u(3)
	if !reduced {
		r.u(4)
		order := r.flag()
		if order {
			r.u(2)
		}
		screen := uint32(2)
		if !r.flag() {
			screen = r.u(1)
		}
		if screen > 0 && !r.flag() {
			r.u(1)
		}
		if order {
			r.u(3)
		}
	}
	r.u(3)
	// color_config
	s.depth = int(r.u(1))
	if s.profile == 2 && s.depth == 1 {
		s.twelve = int(r.u(1))
	}
	if s.profile != 1 {
		s.mono = int(r.u(1))
	}
	s.ReorderKnown = true // frames are shown in decoding order
	c := &s.Color
	if c.Known = r.flag(); c.Known {
		c.Primaries, c.Transfer, c.Matrix = int(r.u(8)), int(r.u(8)), int(r.u(8))
	}
	switch {
	case s.mono == 1:
		s.subX, s.subY = 1, 1
		c.Full = r.flag()
	case c.Primaries == 1 && c.Transfer == 13 && c.Matrix == 0: // sRGB: 4:4:4
		c.Full = true
	default:
		c.Full = r.flag()
		switch {
		case s.profile == 0:
			s.subX, s.subY = 1, 1
		case s.profile == 2 && s.twelve == 0:
			s.subX = 1
		case s.profile == 2:
			if s.subX = int(r.u(1)); s.subX == 1 {
				s.subY = int(r.u(1))
			}
		}
		if s.subX == 1 && s.subY == 1 {
			s.position = int(r.u(2))
		}
	}
	return s, !r.bad && s.profile <= 2
}
