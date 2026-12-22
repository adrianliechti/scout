// Package brotli decodes Brotli compressed data (RFC 7932) in pure Go.
//
// It decodes complete streams held in memory, as WOFF2 fonts embed them
// (Decode), and streams as they arrive, as HTTP's br content coding sends
// them (Reader), with the standard window sizes (not the large-window
// extension). The
// static dictionary and the word transforms are from the reference
// implementation (MIT license, see LICENSE).
package brotli

import (
	"errors"
	"io"
	"math"
	"slices"
)

var (
	errInvalid   = errors.New("brotli: invalid data")
	errTruncated = errors.New("brotli: truncated data")
	errTooLarge  = errors.New("brotli: data exceeds the size limit")
)

// Decode decodes a complete Brotli stream. It fails on malformed or
// truncated input, and once the output would exceed maxSize bytes. Input
// after the stream's last meta-block is ignored.
func Decode(src []byte, maxSize int) (out []byte, err error) {
	defer catch(&err)
	d := decoder{r: reader{src: src}, max: maxSize}
	d.header()
	for !d.metaBlock() {
	}
	d.end()
	return d.out, nil
}

// catch recovers a decoding error, one of the errors above or the
// input's, in which the decoder panics; programming errors propagate,
// including array bounds errors.
func catch(err *error) {
	switch v := recover(); v {
	case nil:
	case errInvalid, errTruncated, errTooLarge:
		*err = v.(error)
	default:
		if e, ok := v.(readError); ok {
			*err = e.err
			return
		}
		panic(v)
	}
}

// A Reader decodes a stream as it arrives. What the compressor flushed can
// be read once it arrived.
type Reader struct {
	d    decoder
	sent int // d.out[:sent] was read
	last bool
	err  error
}

// NewReader returns a Reader that decodes r.
func NewReader(r io.Reader) *Reader {
	return &Reader{d: decoder{r: reader{in: r}, max: math.MaxInt}}
}

func (z *Reader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for z.sent == len(z.d.out) {
		if z.err != nil {
			return 0, z.err
		}
		z.err = z.next()
	}
	n := copy(p, z.d.out[z.sent:])
	z.sent += n
	return n, nil
}

// next decodes the next meta-block, once the output before was read.
func (z *Reader) next() (err error) {
	defer catch(&err)
	d := &z.d
	if d.window == 0 {
		d.header()
	}
	if z.last {
		d.end()
		return io.EOF
	}
	if n := len(d.out); n > 4*d.window {
		copy(d.out, d.out[n-d.window:]) // what copies reach back to
		d.out = d.out[:d.window]
		z.sent = d.window
	}
	z.last = d.metaBlock()
	return nil
}

type decoder struct {
	r      reader
	out    []byte
	max    int
	window int    // the largest backward distance
	dist   [4]int // the last distances, a ring with the last at idx&3
	idx    int

	// Buffers reused by meta-blocks.
	blocks         [3]blocks // literals, commands, distances
	modes          []uint8
	litMap, dstMap []uint8
	tables         []uint32 // the prefix codes' tables
	codes          [][]uint32
	offs           []int
	scratch        []uint32
	lens           [704]uint8
	sorted         [704]uint16
}

// header reads the window size (RFC 7932 §9.1).
func (d *decoder) header() {
	r := &d.r
	wbits := 16
	if r.bits(1) == 1 {
		if n := r.bits(3); n != 0 {
			wbits = 17 + n
		} else {
			switch n := r.bits(3); n {
			case 0:
				wbits = 17
			case 1: // large window
				panic(errInvalid)
			default:
				wbits = 8 + n
			}
		}
	}
	d.window = 1<<wbits - 16
	d.dist, d.idx = [4]int{16, 15, 11, 4}, 3
}

// end checks the stream's end, after the last meta-block.
func (d *decoder) end() {
	r := &d.r
	r.align()
	if r.offset() > len(r.src) {
		panic(errTruncated)
	}
}

// metaBlock decodes a meta-block (RFC 7932 §9.2) and reports whether it was
// the last.
func (d *decoder) metaBlock() (last bool) {
	r := &d.r
	last = r.bits(1) == 1
	if last && r.bits(1) == 1 { // empty
		return true
	}
	nibbles := r.bits(2) + 4
	if nibbles == 7 { // metadata
		if r.bits(1) != 0 {
			panic(errInvalid)
		}
		n, size := r.bits(2), 0
		for i := range n {
			b := r.bits(8)
			if i == n-1 && n > 1 && b == 0 {
				panic(errInvalid)
			}
			size |= b << (8 * i)
		}
		if n > 0 {
			size++
		}
		r.align()
		r.bytes(size, func([]byte) {})
		return last
	}
	size := 0
	for i := range nibbles {
		v := r.bits(4)
		if i == nibbles-1 && nibbles > 4 && v == 0 {
			panic(errInvalid)
		}
		size |= v << (4 * i)
	}
	size++
	if size > d.max-len(d.out) {
		panic(errTooLarge)
	}
	d.out = slices.Grow(d.out, size)
	if !last && r.bits(1) == 1 { // uncompressed
		r.align()
		r.bytes(size, func(b []byte) { d.out = append(d.out, b...) })
		return false
	}
	d.compressed(size)
	return last
}

// blocks are the block types and counts of one category of symbols
// (RFC 7932 §6).
type blocks struct {
	n          int // number of types
	typ, count int
	last       [2]int   // the second-to-last and last type
	types, cnt []uint32 // prefix codes
}

func (d *decoder) readBlocks(b *blocks) {
	b.n = d.r.varLen8() + 1
	b.typ, b.count, b.last = 0, 1<<28, [2]int{1, 0}
	if b.n > 1 {
		b.types = d.readCode(b.types[:0], b.n+2)
		b.cnt = d.readCode(b.cnt[:0], 26)
		b.count = d.blockCount(b)
	}
}

// switchBlock starts the next block.
func (d *decoder) switchBlock(b *blocks) {
	t := d.r.sym(b.types)
	switch t {
	case 0:
		t = b.last[0]
	case 1:
		t = b.last[1] + 1
	default:
		t -= 2
	}
	if t >= b.n {
		t -= b.n
	}
	b.last = [2]int{b.last[1], t}
	b.typ = t
	b.count = d.blockCount(b)
}

func (d *decoder) blockCount(b *blocks) int {
	c := d.r.sym(b.cnt)
	return int(blockBase[c]) + d.r.bits(uint(blockBits[c]))
}

// contextMap reads a context map (RFC 7932 §7.3) into m and returns the
// number of prefix codes it maps to.
func (d *decoder) contextMap(m []uint8) int {
	r := &d.r
	n := r.varLen8() + 1
	clear(m)
	if n < 2 {
		return n
	}
	rle := 0
	if r.bits(1) == 1 {
		rle = r.bits(4) + 1
	}
	d.scratch = d.readCode(d.scratch[:0], n+rle)
	code := d.scratch
	for i := 0; i < len(m); {
		switch s := r.sym(code); {
		case s == 0:
			i++
		case s <= rle:
			run := 1<<s + r.bits(uint(s))
			if run > len(m)-i {
				panic(errInvalid)
			}
			i += run // of zeros
		default:
			m[i] = uint8(s - rle)
			i++
		}
	}
	if r.bits(1) == 1 { // inverse move-to-front
		var mtf [256]uint8
		for i := range mtf {
			mtf[i] = uint8(i)
		}
		for i, v := range m {
			x := mtf[v]
			m[i] = x
			copy(mtf[1:int(v)+1], mtf[:v])
			mtf[0] = x
		}
	}
	return n
}

// readCodes reads n prefix codes over alphabet symbols.
func (d *decoder) readCodes(n, alphabet int) {
	for range n {
		d.offs = append(d.offs, len(d.tables))
		d.tables = d.readCode(d.tables, alphabet)
	}
}

func resize[T any](s []T, n int) []T { return slices.Grow(s[:0], n)[:n] }

var shortDelta = [6]int{-1, 1, -2, 2, -3, 3}

// compressed decodes a compressed meta-block of size bytes.
func (d *decoder) compressed(size int) {
	r := &d.r
	lit, cmd, dst := &d.blocks[0], &d.blocks[1], &d.blocks[2]
	d.readBlocks(lit)
	d.readBlocks(cmd)
	d.readBlocks(dst)
	v := r.bits(6)
	npostfix := uint(v & 3)
	ndirect := v >> 2 << npostfix
	d.modes = resize(d.modes, lit.n)
	for i := range d.modes {
		d.modes[i] = uint8(r.bits(2))
	}
	d.litMap = resize(d.litMap, lit.n<<6)
	nlit := d.contextMap(d.litMap)
	d.dstMap = resize(d.dstMap, dst.n<<2)
	ndst := d.contextMap(d.dstMap)

	d.tables, d.offs = d.tables[:0], d.offs[:0]
	d.readCodes(nlit, 256)
	d.readCodes(cmd.n, 704)
	d.readCodes(ndst, 16+ndirect+48<<npostfix)
	d.offs = append(d.offs, len(d.tables))
	d.codes = d.codes[:0]
	for i := range len(d.offs) - 1 {
		d.codes = append(d.codes, d.tables[d.offs[i]:d.offs[i+1]])
	}
	litCodes, cmdCodes, dstCodes := d.codes[:nlit], d.codes[nlit:nlit+cmd.n], d.codes[nlit+cmd.n:]

	pos := len(d.out)
	end := pos + size
	buf := d.out[:end]
	var p1, p2 byte // the last two bytes
	if pos > 1 {
		p1, p2 = buf[pos-1], buf[pos-2]
	} else if pos > 0 {
		p1 = buf[0]
	}
	cmap, lut := d.litMap[:64], &contexts[d.modes[0]]
	cmdCode, dmap := cmdCodes[0], d.dstMap[:4]
	for pos < end {
		if cmd.count == 0 {
			d.switchBlock(cmd)
			cmdCode = cmdCodes[cmd.typ]
		}
		cmd.count--
		c := &commands[r.sym(cmdCode)]
		insert := int(c.insBase) + r.bits(uint(c.insBits))
		copyLen := int(c.copyBase) + r.bits(uint(c.copyBits))
		if insert > end-pos {
			panic(errInvalid)
		}
		for range insert {
			if lit.count == 0 {
				d.switchBlock(lit)
				cmap, lut = d.litMap[lit.typ<<6:][:64], &contexts[d.modes[lit.typ]]
			}
			lit.count--
			b := byte(r.sym(litCodes[cmap[lut[p1]|lut[256+int(p2)]]]))
			p1, p2 = b, p1
			buf[pos] = b
			pos++
		}
		if pos == end {
			break
		}

		// The distance (RFC 7932 §4): the last one, or a code that refers
		// to the last distances or carries the distance.
		dist, last := d.dist[d.idx&3], c.lastDist
		if !last {
			if dst.count == 0 {
				d.switchBlock(dst)
				dmap = d.dstMap[dst.typ<<2:][:4]
			}
			dst.count--
			code := r.sym(dstCodes[dmap[min(copyLen, 5)-2]])
			switch {
			case code < 4:
				dist, last = d.dist[(d.idx-code)&3], code == 0
			case code < 10:
				dist += shortDelta[code-4]
			case code < 16:
				dist = d.dist[(d.idx-1)&3] + shortDelta[code-10]
			case code < 16+ndirect:
				dist = code - 15
			default:
				c := code - ndirect - 16
				n := 1 + uint(c>>(npostfix+1))
				offset := (2+c>>npostfix&1)<<n - 4
				dist = (offset+r.bits(n))<<npostfix + c&(1<<npostfix-1) + ndirect + 1
			}
			if dist <= 0 {
				panic(errInvalid)
			}
		}
		if limit := min(pos, d.window); dist > limit {
			// A static dictionary word; these don't count as last distances.
			pos += word(buf[pos:end], dist-limit-1, copyLen)
		} else {
			if !last {
				d.idx++
				d.dist[d.idx&3] = dist
			}
			if copyLen > end-pos {
				panic(errInvalid)
			}
			if src := pos - dist; dist >= copyLen {
				copy(buf[pos:pos+copyLen], buf[src:])
			} else {
				// Overlapping: repeat the last dist bytes.
				for n := 0; n < copyLen; {
					n += copy(buf[pos+n:pos+copyLen], buf[src:pos+n])
				}
			}
			pos += copyLen
		}
		if pos > 1 {
			p1, p2 = buf[pos-1], buf[pos-2]
		} else if pos > 0 {
			p1 = buf[0]
		}
	}
	d.out = buf
}
