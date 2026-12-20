package brotli

import "encoding/binary"

// reader reads the stream's bits, least significant bit of each byte first.
// It buffers up to 63 bits; past the end of the input it reads zero bytes,
// and the decoder fails once it has consumed more bits than the input holds.
type reader struct {
	src []byte
	pos int    // next byte of src to buffer, past len(src) after zero bytes
	val uint64 // buffered bits; above the n valid ones are later input bits or zeros
	n   uint   // number of valid bits in val
}

// refill buffers at least 56 bits.
func (r *reader) refill() {
	if r.pos+8 <= len(r.src) {
		r.val |= binary.LittleEndian.Uint64(r.src[r.pos:]) << r.n
		r.pos += int(63-r.n) >> 3
		r.n |= 56
		return
	}
	for r.n < 56 {
		if r.pos < len(r.src) {
			r.val |= uint64(r.src[r.pos]) << r.n
		}
		r.pos++
		r.n += 8
	}
	// A stream that ends within its last eight bytes never needs more
	// than eight bytes past them buffered.
	if r.pos > len(r.src)+8 {
		panic(errTruncated)
	}
}

// bits reads an n-bit number, n <= 56.
func (r *reader) bits(n uint) int {
	if r.n < n {
		r.refill()
	}
	v := r.val & (1<<n - 1)
	r.val >>= n
	r.n -= n
	return int(v)
}

// align skips to the next byte boundary. The skipped bits must be zero.
func (r *reader) align() {
	k := r.n & 7
	if r.val&(1<<k-1) != 0 {
		panic(errInvalid)
	}
	r.val >>= k
	r.n -= k
}

// offset returns the number of input bytes consumed, after align.
func (r *reader) offset() int { return r.pos - int(r.n>>3) }

// bytes returns the next n input bytes, after align.
func (r *reader) bytes(n int) []byte {
	start := r.offset()
	if start > len(r.src) || n > len(r.src)-start {
		panic(errTruncated)
	}
	r.pos, r.val, r.n = start+n, 0, 0
	return r.src[start : start+n]
}

// varLen8 reads a number in 0-255 coded with 1 to 11 bits (RFC 7932 §9.2).
func (r *reader) varLen8() int {
	if r.bits(1) == 0 {
		return 0
	}
	n := uint(r.bits(3))
	if n == 0 {
		return 1
	}
	return 1<<n + r.bits(n)
}
