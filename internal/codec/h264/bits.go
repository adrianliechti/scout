package h264

import (
	"bytes"
	"encoding/binary"
	"math/bits"
	"slices"
)

// reader reads the bits of a NAL unit's payload, without its emulation
// prevention bytes and followed by padding, so that it need not look for
// the end: pos is over end then.
type reader struct {
	b        []byte
	pos, end int // in bits; end is where the trailing bits start
}

const padding = 16

// newReader starts at the byte after a NAL unit's header. It keeps the
// payload in buf.
func newReader(nal, buf []byte) reader {
	src := nal[1:]
	buf = slices.Grow(buf[:0], len(src)+padding)
	// Copy up to each emulation prevention byte in one go.
	for {
		i := bytes.Index(src, []byte{0, 0, 3})
		if i < 0 {
			buf = append(buf, src...)
			break
		}
		buf = append(buf, src[:i+2]...)
		src = src[i+3:]
	}
	n := len(buf)
	for n > 0 && buf[n-1] == 0 {
		n--
	}
	end := 0
	if n > 0 {
		end = n*8 - 1 - bits.TrailingZeros8(buf[n-1])
	}
	buf = append(buf[:n], make([]byte, padding)...)
	return reader{b: buf, end: end}
}

// more tells whether there is data before the trailing bits
// (more_rbsp_data()).
func (r *reader) more() bool { return r.pos < r.end }

// over tells whether more was read than there is.
func (r *reader) over() bool { return r.pos > r.end }

// peek returns the next n bits, up to 32.
func (r *reader) peek(n int) uint32 {
	at := min(r.pos>>3, len(r.b)-8)
	return uint32(binary.BigEndian.Uint64(r.b[at:]) << (r.pos & 7) >> (64 - n))
}

func (r *reader) u(n int) int {
	if n == 0 {
		return 0
	}
	v := r.peek(n)
	r.pos += n
	return int(v)
}

func (r *reader) flag() bool { return r.u(1) == 1 }

// ue and se read Exp-Golomb codes.
func (r *reader) ue() int {
	n := bits.LeadingZeros32(r.peek(32))
	if n > 31 {
		r.pos = r.end + 64
		return 0
	}
	r.pos += n
	return r.u(n+1) - 1
}

func (r *reader) se() int {
	v := r.ue()
	if v&1 == 1 {
		return (v + 1) / 2
	}
	return -v / 2
}
