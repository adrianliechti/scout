package brotli

import "math/bits"

// Prefix codes decode through two-level tables: a root table indexed by the
// next 8 bits, whose entries for longer codes point to a second-level table
// indexed by the bits after them. An entry holds the symbol (or the second
// table's offset) above 8 bits of code length (or 8 + the second table's
// index bits).
const rootBits = 8

// sym decodes a symbol with the table of a prefix code.
func (r *reader) sym(t []uint32) int {
	if r.n < 15 {
		r.needSym(t)
	}
	e := t[r.val&(1<<rootBits-1)]
	if e&0xff > rootBits {
		r.val >>= rootBits
		r.n -= rootBits
		e = t[e>>8+uint32(r.val)&(1<<(e&0xff-rootBits)-1)]
	}
	r.val >>= e & 0xff
	r.n -= uint(e & 0xff)
	return int(e >> 8)
}

// The code lengths of the code length code, in the order they are sent, and
// the static code they are sent with (by the next 4 bits: length, value).
var (
	codeLengthOrder = [18]uint8{1, 2, 3, 4, 0, 5, 17, 6, 16, 7, 8, 9, 10, 11, 12, 13, 14, 15}
	codeLengthLen   = [16]uint8{2, 2, 2, 3, 2, 2, 2, 4, 2, 2, 2, 3, 2, 2, 2, 4}
	codeLengthValue = [16]uint8{0, 4, 3, 2, 0, 4, 3, 1, 0, 4, 3, 2, 0, 4, 3, 5}
)

// readCode reads a prefix code over alphabet symbols (RFC 7932 §3.4, §3.5)
// and appends its decoding table to dst.
func (d *decoder) readCode(dst []uint32, alphabet int) []uint32 {
	r := &d.r
	hskip := r.bits(2)
	if hskip == 1 {
		return d.readSimpleCode(dst, alphabet)
	}

	// The code length code: lengths 0-5 of the symbols 0-17.
	var clens [18]uint8
	space, num := 32, 0
	for _, s := range codeLengthOrder[hskip:] {
		if r.n < 4 {
			r.need(4)
		}
		p := r.val & 15
		r.val >>= codeLengthLen[p]
		r.n -= uint(codeLengthLen[p])
		v := codeLengthValue[p]
		clens[s] = v
		if v != 0 {
			space -= 32 >> v
			num++
			if space <= 0 {
				break
			}
		}
	}
	if num != 1 && space != 0 {
		panic(errInvalid)
	}
	var count [16]uint16
	var sorted [18]uint16
	for _, l := range clens {
		count[l]++
	}
	sortSymbols(clens[:], &count, sorted[:])
	var clTable [32]uint32
	if num == 1 {
		fill(clTable[:], uint32(sorted[0])<<8)
	} else {
		buildTable(clTable[:0], 5, &count, sorted[:num])
	}

	// The symbols' code lengths: 0-15, or 16 to repeat the last non-zero
	// length 3-6 times, 17 to repeat zero 3-10 times. Repeating a repeat
	// code multiplies its count.
	lens := d.lens[:alphabet]
	clear(lens)
	sym, prev, repeat, repeatLen := 0, uint8(8), 0, uint8(0)
	space = 1 << 15
	for sym < alphabet && space > 0 {
		if r.n < 8 {
			r.need(8)
		}
		e := clTable[r.val&31]
		r.val >>= e & 0xff
		r.n -= uint(e & 0xff)
		l := uint8(e >> 8)
		if l < 16 {
			repeat = 0
			if l != 0 {
				lens[sym] = l
				prev = l
				space -= 1 << 15 >> l
			}
			sym++
			continue
		}
		extra, rl := uint(2), prev
		if l == 17 {
			extra, rl = 3, 0
		}
		delta := r.bits(extra)
		if repeatLen != rl {
			repeat, repeatLen = 0, rl
		}
		old := repeat
		if repeat > 0 {
			repeat = (repeat - 2) << extra
		}
		repeat += delta + 3
		n := repeat - old
		if n > alphabet-sym {
			panic(errInvalid)
		}
		if rl != 0 {
			fill(lens[sym:sym+n], rl)
			space -= n << (15 - rl)
		}
		sym += n
	}
	if space != 0 {
		panic(errInvalid)
	}
	count = [16]uint16{}
	for _, l := range lens {
		count[l]++
	}
	sorted2 := d.sorted[:alphabet]
	sortSymbols(lens, &count, sorted2)
	return buildTable(dst, rootBits, &count, sorted2[:alphabet-int(count[0])])
}

// readSimpleCode reads a code of one to four symbols with fixed lengths.
func (d *decoder) readSimpleCode(dst []uint32, alphabet int) []uint32 {
	r := &d.r
	n := r.bits(2) + 1
	w := uint(bits.Len(uint(alphabet - 1)))
	var syms [4]uint16
	for i := range n {
		s := r.bits(w)
		if s >= alphabet {
			panic(errInvalid)
		}
		for _, t := range syms[:i] {
			if int(t) == s {
				panic(errInvalid)
			}
		}
		syms[i] = uint16(s)
	}
	if n == 1 {
		dst = grow(dst, 1<<rootBits)
		fill(dst[len(dst)-1<<rootBits:], uint32(syms[0])<<8)
		return dst
	}
	var lens [4]uint8
	switch n {
	case 2:
		lens = [4]uint8{1, 1}
	case 3:
		lens = [4]uint8{1, 2, 2}
	default:
		lens = [4]uint8{2, 2, 2, 2}
		if r.bits(1) == 1 {
			lens = [4]uint8{1, 2, 3, 3}
		}
	}
	// Order the symbols by length, then value, as canonical codes do.
	for i := 1; i < n; i++ {
		for j := i; j > 0 && (lens[j] < lens[j-1] || lens[j] == lens[j-1] && syms[j] < syms[j-1]); j-- {
			lens[j], lens[j-1] = lens[j-1], lens[j]
			syms[j], syms[j-1] = syms[j-1], syms[j]
		}
	}
	var count [16]uint16
	for _, l := range lens[:n] {
		count[l]++
	}
	return buildTable(dst, rootBits, &count, syms[:n])
}

// sortSymbols lists the symbols with non-zero lengths by length, then value.
func sortSymbols(lens []uint8, count *[16]uint16, sorted []uint16) {
	var offs [16]int
	for l := 2; l < 16; l++ {
		offs[l] = offs[l-1] + int(count[l-1])
	}
	for s, l := range lens {
		if l != 0 {
			sorted[offs[l]] = uint16(s)
			offs[l]++
		}
	}
}

// buildTable appends the table of a complete canonical prefix code with
// count[l] codes of length l to dst. The symbols are in code order.
func buildTable(dst []uint32, root uint, count *[16]uint16, sorted []uint16) []uint32 {
	base := len(dst)
	size := 1 << root
	dst = grow(dst, size)
	t := dst[base:]
	code, k := 0, 0 // the next code, read most significant bit first
	for l := uint(1); l <= root; l++ {
		for range count[l] {
			e := uint32(sorted[k])<<8 | uint32(l)
			for j := reverse(code, l); j < size; j += 1 << l {
				t[j] = e
			}
			code++
			k++
		}
		code <<= 1
	}
	if k == len(sorted) {
		return dst
	}

	// Codes longer than root bits share second-level tables by their first
	// root bits, each table as large as its longest code needs.
	left := *count
	prefix, sub := -1, 0
	for l := root + 1; l < 16; l++ {
		for range count[l] {
			if p := code >> (l - root); p != prefix {
				prefix = p
				n := l - root
				free := 1 << n
				for n+root < 15 {
					free -= int(left[n+root])
					if free <= 0 {
						break
					}
					n++
					free <<= 1
				}
				sub = len(dst) - base
				dst = grow(dst, 1<<n)
				t = dst[base:]
				t[reverse(p, root)] = uint32(sub)<<8 | uint32(n+root)
				size = 1 << n
			}
			step := l - root
			e := uint32(sorted[k])<<8 | uint32(step)
			for j := reverse(code&(1<<step-1), step); j < size; j += 1 << step {
				t[sub+j] = e
			}
			left[l]--
			code++
			k++
		}
		code <<= 1
	}
	return dst
}

func reverse(code int, n uint) int { return int(bits.Reverse16(uint16(code)) >> (16 - n)) }

// grow extends s by n elements.
func grow(s []uint32, n int) []uint32 {
	if cap(s)-len(s) < n {
		t := make([]uint32, len(s), 2*cap(s)+n)
		copy(t, s)
		s = t
	}
	return s[:len(s)+n]
}

func fill[T any](s []T, v T) {
	for i := range s {
		s[i] = v
	}
}
