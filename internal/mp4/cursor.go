package mp4

// cursor reads a box's body. Every read is checked against the bytes
// left: a short one panics with errInvalid, which Open recovers.
type cursor []byte

func (c *cursor) take(n int) cursor {
	if n < 0 || n > len(*c) {
		panic(errInvalid)
	}
	v := (*c)[:n:n]
	*c = (*c)[n:]
	return v
}

func (c *cursor) skip(n int) { c.take(n) }

func (c *cursor) uint(n int) uint64 {
	if n > 8 {
		panic(errInvalid)
	}
	var v uint64
	for _, b := range c.take(n) {
		v = v<<8 | uint64(b)
	}
	return v
}

// fullBox reads a full box's version and flags.
func (c *cursor) fullBox() (int, int) {
	return int(c.uint(1)), int(c.uint(3))
}

type box struct {
	kind string
	body cursor
}

func (c *cursor) box() box {
	size := c.uint(4)
	kind := string(c.take(4))
	header := uint64(8)
	if size == 1 {
		size = c.uint(8)
		header = 16
	}
	if size == 0 {
		size = uint64(len(*c)) + header
	}
	if size < header || size-header > uint64(len(*c)) {
		panic(errInvalid)
	}
	return box{kind, c.take(int(size - header))}
}

// descriptor reads an MPEG-4 descriptor (ISO/IEC 14496-1): its tag and
// body, whose size is coded in up to four bytes of seven bits.
func (c *cursor) descriptor() (byte, cursor) {
	tag := byte(c.uint(1))
	size := 0
	for range 4 {
		b := c.uint(1)
		size = size<<7 | int(b&0x7f)
		if b&0x80 == 0 {
			break
		}
	}
	return tag, c.take(size)
}

// bitReader reads bits, most significant first; past the end it reads
// zeros.
type bitReader struct {
	b   []byte
	pos int
}

func (r *bitReader) bits(n int) uint32 {
	var v uint32
	for range n {
		bit := uint32(0)
		if i := r.pos >> 3; i < len(r.b) {
			bit = uint32(r.b[i]>>(7-r.pos&7)) & 1
		}
		v = v<<1 | bit
		r.pos++
	}
	return v
}
