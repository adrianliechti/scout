package avif

import "math/bits"

// Bit reader for AV1 fixed-width syntax elements. Tile data alone can
// consume up to fourteen implicit zero bits (AV1 §8.2).
type reader struct {
	data []byte
	pos  int
}

func (r *reader) read(n int) int {
	if r.pos+n > len(r.data)*8 {
		panic(invalid)
	}
	return r.take(n)
}

func (r *reader) take(n int) int {
	v := 0
	for n > 0 {
		i := r.pos >> 3
		m := min(n, 8-r.pos%8)
		r.pos += m
		v <<= m
		if i < len(r.data) {
			v |= (int(r.data[i]) >> ((-r.pos) & 7)) & ((1 << m) - 1)
		}
		n -= m
	}
	return v
}

func (r *reader) flag() bool { return r.read(1) != 0 }

func (r *reader) delta() int {
	if !r.flag() {
		return 0
	}
	return int(int8(r.read(7)<<1)) >> 1
}

func log2(x int) int { return bits.Len(uint(x)) - 1 }

func btoi(v bool) int {
	if v {
		return 1
	}
	return 0
}

func clip(x int) byte { return byte(max(0, min(255, x))) }

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// An adaptive arithmetic decoder is initialized independently for each tile.
// Each cumulative probability is expressed in 1/32768ths.
type entropy struct {
	reader
	span, value int
	frozen      bool
}

func (e *entropy) start(b []byte) {
	e.reader = reader{data: b}
	e.span = 32768
	e.value = 32767 ^ e.take(15)
}

func (e *entropy) symbol(cdf []uint16) int {
	n := len(cdf) - 1
	high := e.span
	for i := 0; ; i++ {
		low := ((e.span>>8)*((32768-int(cdf[i]))>>6))>>1 + 4*(n-1-i)
		if e.value < low {
			high = low
			continue
		}
		e.value -= low
		e.span = high - low
		shift := 15 - log2(e.span)
		e.span <<= shift
		e.value = ((e.value+1)<<shift - 1) ^ e.take(shift)
		if e.pos > len(e.data)*8+14 {
			panic(invalid)
		}
		if !e.frozen {
			rate := 3 + min(log2(n), 2) + int(cdf[n]>>4)
			for j := 0; j < i; j++ {
				cdf[j] -= cdf[j] >> rate
			}
			for j := i; j < n-1; j++ {
				cdf[j] += (32768 - cdf[j]) >> rate
			}
			if cdf[n] < 32 {
				cdf[n]++
			}
		}
		return i
	}
}

func (e *entropy) bit() int { return e.symbol([]uint16{16384, 32768, 0}) }

func (e *entropy) literal(n int) int {
	v := 0
	for range n {
		v = 2*v + e.bit()
	}
	return v
}

func (e *entropy) finish() {
	e.pos -= 15
	if !e.flag() {
		panic(invalid)
	}
	for e.pos < len(e.data)*8 {
		if e.read(min(8, len(e.data)*8-e.pos)) != 0 {
			panic(invalid)
		}
	}
}
