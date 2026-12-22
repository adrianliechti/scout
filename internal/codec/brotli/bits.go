package brotli

import (
	"encoding/binary"
	"io"
)

// reader reads the stream's bits, least significant bit of each byte first.
// It buffers up to 63 bits; past the end of the input it reads zero bytes,
// and the decoder fails once it has consumed more bits than the input holds.
//
// With in, src is only the part of the input at hand, which more moves on.
// The reader asks for more only when it needs its bits, so that what a
// compressor flushed is decoded without waiting for what follows.
type reader struct {
	in  io.Reader
	src []byte
	pos int    // next byte of src to buffer, past len(src) after zero bytes
	val uint64 // buffered bits; above the n valid ones are later input bits or zeros
	n   uint   // number of valid bits in val
}

// refill buffers at least 56 bits, or all there are at hand (with in).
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
		} else if r.in != nil {
			return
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

// more reads more input, after all at hand was buffered. At its end, in is
// nil.
func (r *reader) more() {
	const keep = 8 // for offset to go back to
	if cap(r.src) < 32<<10 {
		r.src = append(make([]byte, 0, 32<<10), r.src...)
	}
	k := copy(r.src[:cap(r.src)], r.src[max(0, len(r.src)-keep):])
	for {
		n, err := r.in.Read(r.src[k:cap(r.src)])
		r.src, r.pos = r.src[:k+n], k
		if err == io.EOF {
			r.in = nil
		} else if err != nil {
			panic(readError{err})
		}
		if n > 0 || err != nil {
			return
		}
	}
}

// readError is an error of the reader's in.
type readError struct{ err error }

// need buffers at least n bits, n <= 56.
func (r *reader) need(n uint) {
	for r.refill(); r.n < n; r.refill() {
		r.more()
	}
}

// needSym buffers the bits of the next symbol of the prefix code t.
func (r *reader) needSym(t []uint32) {
	for r.refill(); r.n < 15; r.refill() {
		// (the bits at hand may be all of the code)
		e, n := t[r.val&(1<<rootBits-1)], uint(0)
		if e&0xff > rootBits {
			n = rootBits
			e = t[e>>8+uint32(r.val>>rootBits)&(1<<(e&0xff-rootBits)-1)]
		}
		if n += uint(e & 0xff); n <= r.n {
			return
		}
		r.more()
	}
}

// bits reads an n-bit number, n <= 56.
func (r *reader) bits(n uint) int {
	if r.n < n {
		r.need(n)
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

// bytes calls fn with the next n input bytes, after align: all at once, or
// in parts.
func (r *reader) bytes(n int, fn func([]byte)) {
	for {
		start := r.offset()
		if start > len(r.src) || n > len(r.src)-start && r.in == nil {
			panic(errTruncated)
		}
		k := min(n, len(r.src)-start)
		r.pos, r.val, r.n = start+k, 0, 0
		fn(r.src[start : start+k])
		if n -= k; n == 0 {
			return
		}
		r.more()
	}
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
