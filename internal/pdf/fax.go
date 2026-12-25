package pdf

import "math/bits"

// CCITTFaxDecode is common in one-bit document scans. K selects
// one-dimensional Group 3 (zero), mixed Group 3 (positive), or Group 4
// (negative). Decode exactly the image height, without relying on a
// sender's optional end-of-block markers.
type faxParams struct {
	k                    int
	align, eol, blackIs1 bool
}

type faxBits struct {
	b   []byte
	pos int
}

func (r *faxBits) bit() int {
	if r.pos >= 8*len(r.b) {
		return -1
	}
	v := (r.b[r.pos/8] >> (7 - r.pos%8)) & 1
	r.pos++
	return int(v)
}

func (r *faxBits) zeros() int {
	for n := 0; ; n++ {
		switch r.bit() {
		case 1:
			return n
		case -1:
			return -1
		}
	}
}

// Peek at the next 13 bits, enough for the longest run-length code.
// Pad with zeroes here and check the actual code length when consumed.
func (r *faxBits) peek() int {
	i := r.pos / 8
	if i >= len(r.b) {
		return 0
	}
	v := int(r.b[i]) << 16
	if i+1 < len(r.b) {
		v |= int(r.b[i+1]) << 8
	}
	if i+2 < len(r.b) {
		v |= int(r.b[i+2])
	}
	return v >> (11 - r.pos%8) & 8191
}

func (r *faxBits) run(black int) int {
	length := 0
	for {
		v := faxRuns[black][r.peek()]
		r.pos += int(v >> 12)
		if v == 0 || r.pos > len(r.b)*8 {
			return -1
		}
		n := int(v & 4095)
		length += n
		if n < 64 {
			return length
		}
		if length > maxSide {
			return -1
		}
	}
}

func (f faxParams) decode(data []byte, w, h int) []byte {
	r := faxBits{b: data}
	stride := (w + 7) / 8
	out := make([]byte, stride*h)
	// Each reference line is a list of positions where the color
	// changes. The imaginary first reference line is all white.
	var prev, changes []int
	for y := range h {
		if f.align {
			r.pos = (r.pos + 7) &^ 7
		}
		oneD := f.k == 0
		if f.k >= 0 {
			if f.eol || r.peek()>>2 == 0 {
				if r.zeros() < 11 {
					return nil
				}
			}
			if f.k > 0 {
				tag := r.bit()
				if tag < 0 {
					return nil
				}
				oneD = tag == 1
			}
		}
		row := out[y*stride:][:stride]
		x, black, i := -1, 0, 0
		paint := func(to int, change bool) bool {
			if to < max(x, 0) || to > w {
				return false
			}
			if black == 1 {
				for p := max(x, 0); p < to; p++ {
					row[p/8] |= 0x80 >> (p % 8)
				}
			}
			if change {
				changes = append(changes, to)
				black ^= 1
			}
			x = to
			return true
		}
		for steps := 0; x < w; steps++ {
			if steps > w+1 {
				return nil
			}
			if oneD {
				if !paint(max(x, 0)+r.run(black), true) {
					return nil
				}
				continue
			}
			mode := r.zeros()
			if mode < 0 || mode > 5 {
				return nil
			}
			if mode == 2 { // Horizontal: two alternating runs.
				for range 2 {
					if !paint(max(x, 0)+r.run(black), true) {
						return nil
					}
				}
				continue
			}
			// b1 is the next transition to the opposite color in the
			// reference line. In pass mode skip to the one after b1.
			for i < len(prev) && prev[i] <= x {
				i++
			}
			j := i
			if j%2 != black {
				j++
			}
			if mode == 3 {
				j++
			}
			to := w
			if j < len(prev) {
				to = prev[j]
			}
			if mode != 0 && mode != 3 { // Vertical with an offset of 1, 2 or 3.
				sign := r.bit()
				if sign < 0 {
					return nil
				}
				distance := mode
				if mode >= 4 {
					distance -= 2
				}
				to += distance * (2*sign - 1)
			}
			if !paint(to, mode != 3) {
				return nil
			}
		}
		if !f.blackIs1 {
			for i := range row {
				row[i] = ^row[i]
			}
		}
		prev, changes = changes, prev[:0]
	}
	return out
}

// ITU-T T.4 (07/2003), tables 2, 3a and 3b. Each code carries a
// leading 1 to preserve its bit length. The first 64 codes terminate a
// run and the rest add multiples of 64. Pack the bits consumed and the
// run length into a single lookup for both Group 3 and Group 4.
var faxRuns = func() [2][8192]uint16 {
	codes := [2][104]uint16{
		{ // White
			0x0135, 0x0047, 0x0017, 0x0018, 0x001b, 0x001c, 0x001e, 0x001f,
			0x0033, 0x0034, 0x0027, 0x0028, 0x0048, 0x0043, 0x0074, 0x0075,
			0x006a, 0x006b, 0x00a7, 0x008c, 0x0088, 0x0097, 0x0083, 0x0084,
			0x00a8, 0x00ab, 0x0093, 0x00a4, 0x0098, 0x0102, 0x0103, 0x011a,
			0x011b, 0x0112, 0x0113, 0x0114, 0x0115, 0x0116, 0x0117, 0x0128,
			0x0129, 0x012a, 0x012b, 0x012c, 0x012d, 0x0104, 0x0105, 0x010a,
			0x010b, 0x0152, 0x0153, 0x0154, 0x0155, 0x0124, 0x0125, 0x0158,
			0x0159, 0x015a, 0x015b, 0x014a, 0x014b, 0x0132, 0x0133, 0x0134,
			0x003b, 0x0032, 0x0057, 0x00b7, 0x0136, 0x0137, 0x0164, 0x0165,
			0x0168, 0x0167, 0x02cc, 0x02cd, 0x02d2, 0x02d3, 0x02d4, 0x02d5,
			0x02d6, 0x02d7, 0x02d8, 0x02d9, 0x02da, 0x02db, 0x0298, 0x0299,
			0x029a, 0x0058, 0x029b, 0x0808, 0x080c, 0x080d, 0x1012, 0x1013,
			0x1014, 0x1015, 0x1016, 0x1017, 0x101c, 0x101d, 0x101e, 0x101f,
		}, { // Black
			0x0437, 0x000a, 0x0007, 0x0006, 0x000b, 0x0013, 0x0012, 0x0023,
			0x0045, 0x0044, 0x0084, 0x0085, 0x0087, 0x0104, 0x0107, 0x0218,
			0x0417, 0x0418, 0x0408, 0x0867, 0x0868, 0x086c, 0x0837, 0x0828,
			0x0817, 0x0818, 0x10ca, 0x10cb, 0x10cc, 0x10cd, 0x1068, 0x1069,
			0x106a, 0x106b, 0x10d2, 0x10d3, 0x10d4, 0x10d5, 0x10d6, 0x10d7,
			0x106c, 0x106d, 0x10da, 0x10db, 0x1054, 0x1055, 0x1056, 0x1057,
			0x1064, 0x1065, 0x1052, 0x1053, 0x1024, 0x1037, 0x1038, 0x1027,
			0x1028, 0x1058, 0x1059, 0x102b, 0x102c, 0x105a, 0x1066, 0x1067,
			0x040f, 0x10c8, 0x10c9, 0x105b, 0x1033, 0x1034, 0x1035, 0x206c,
			0x206d, 0x204a, 0x204b, 0x204c, 0x204d, 0x2072, 0x2073, 0x2074,
			0x2075, 0x2076, 0x2077, 0x2052, 0x2053, 0x2054, 0x2055, 0x205a,
			0x205b, 0x2064, 0x2065, 0x0808, 0x080c, 0x080d, 0x1012, 0x1013,
			0x1014, 0x1015, 0x1016, 0x1017, 0x101c, 0x101d, 0x101e, 0x101f,
		},
	}
	var table [2][8192]uint16
	for color, words := range codes {
		for i, code := range words {
			n := bits.Len16(code) - 1
			length := i
			if i >= 64 {
				length = (i - 63) * 64
			}
			start := int(code^(1<<n)) << (13 - n)
			for prefix := start; prefix < start+(1<<(13-n)); prefix++ {
				table[color][prefix] = uint16(n<<12 | length)
			}
		}
	}
	return table
}()
