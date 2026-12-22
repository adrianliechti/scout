package avif

import (
	"encoding/binary"
	"math/bits"
)

// Bit reader for AV1 fixed-width syntax elements.
type reader struct {
	data []byte
	pos  int
}

func (r *reader) read(n int) int {
	if r.pos+n > len(r.data)*8 {
		panic(invalid)
	}
	v := 0
	for n > 0 {
		m := min(n, 8-r.pos%8)
		b := int(r.data[r.pos>>3])
		r.pos += m
		v = v<<m | (b>>((-r.pos)&7))&(1<<m-1)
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
	data   []byte
	next   int    // the first byte of data that isn't in the window
	window uint64 // the value (AV1 §8.2), then count bits of what follows, inverted
	count  int
	span   uint32
	frozen bool
}

func (e *entropy) start(b []byte) {
	e.data, e.next = b, 0
	e.window, e.count = 0, -15
	e.span = 32768
	e.fill()
}

// fill reads as many bytes as the window has room for.
func (e *entropy) fill() {
	n := (48 - e.count) >> 3
	v := ^uint64(0)
	if e.next+8 <= len(e.data) {
		v = ^binary.BigEndian.Uint64(e.data[e.next:]) >> (64 - 8*n)
	} else {
		if e.next > len(e.data)+8 {
			panic(invalid)
		}
		for i := range n { // (the data ends with implicit zeros)
			v <<= 8
			if e.next+i < len(e.data) {
				v |= uint64(^e.data[e.next+i])
			} else {
				v |= 255
			}
		}
		v &= 1<<(8*n) - 1
	}
	e.window = e.window<<(8*n) | v
	e.count += 8 * n
	e.next += n
}

// shrink sets the span, which it doubles until it has its highest bit.
func (e *entropy) shrink(span uint32) {
	n := bits.LeadingZeros16(uint16(span))
	e.span = span << n
	e.count -= n
	if e.count < 0 {
		e.fill()
	}
}

func (e *entropy) symbol(cdf []uint16) int {
	n := len(cdf) - 1
	value := uint32(e.window >> (e.count & 63))
	high, low, r := e.span, uint32(0), e.span>>8
	i := 0
	for ; ; i++ {
		low = (r*uint32((32768-cdf[i])>>6))>>1 + uint32(4*(n-1-i))
		if value >= low {
			break
		}
		high = low
	}
	e.window -= uint64(low) << (e.count & 63)
	e.shrink(high - low)
	if !e.frozen {
		times := cdf[n]
		rate := 3 + min(log2(n), 2) + int(times>>4)
		for j := range cdf[:n-1] {
			if j < i {
				cdf[j] -= cdf[j] >> (rate & 15)
			} else {
				cdf[j] += (32768 - cdf[j]) >> (rate & 15)
			}
		}
		if times < 32 {
			cdf[n]++
		}
	}
	return i
}

func (e *entropy) bit() int {
	low := (e.span>>8)<<7 + 4
	at := uint64(low) << (e.count & 63)
	if e.window < at {
		e.shrink(low)
		return 1
	}
	e.window -= at
	e.shrink(e.span - low)
	return 0
}

func (e *entropy) literal(n int) int {
	v := 0
	for range n {
		v = 2*v + e.bit()
	}
	return v
}

// finish checks that the data ends with a one and zeros.
func (e *entropy) finish() {
	r := reader{data: e.data, pos: e.next*8 - e.count - 15}
	if !r.flag() {
		panic(invalid)
	}
	for r.pos < len(r.data)*8 {
		if r.read(min(8, len(r.data)*8-r.pos)) != 0 {
			panic(invalid)
		}
	}
}
