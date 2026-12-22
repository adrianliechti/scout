// Package zstd decodes Zstandard compressed data (RFC 8878) in pure Go, as
// the zstd content coding of HTTP carries it (RFC 9659): without
// dictionaries, in frames whose window is no larger than 8 MiB. It does not
// verify the frames' optional checksums.
package zstd

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"math/bits"
)

var (
	errInvalid = errors.New("zstd: invalid data")
	errWindow  = errors.New("zstd: window too large")
	errDict    = errors.New("zstd: unknown dictionary")
)

const (
	maxWindow = 8 << 20
	maxBlock  = 128 << 10
)

// A Reader decodes the frames of a compressed stream. What a compressor
// flushed can be read once it arrived.
type Reader struct {
	in  *bufio.Reader
	err error

	// out is the end of the output, at least a window's worth of it: the
	// matches copy from there. out[:sent] was read.
	out  []byte
	sent int

	// The frame, if in one.
	frame    bool
	checksum bool
	window   int
	start    int // where it starts in out: matches reach no farther
	rep      [3]int

	// The tables of the frame's last blocks, which a block may use again.
	huff              []huffEntry // indexed by huffBits bits
	huffBits          uint
	litLen, off, matc fseTable

	block    []byte
	literals []byte
	fseBuf   [3][]fseEntry
}

// NewReader returns a Reader that decodes r.
func NewReader(r io.Reader) *Reader {
	in, ok := r.(*bufio.Reader)
	if !ok {
		in = bufio.NewReaderSize(r, 32<<10)
	}
	return &Reader{in: in}
}

func (z *Reader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for z.sent == len(z.out) {
		if z.err != nil {
			return 0, z.err
		}
		z.err = z.next()
	}
	n := copy(p, z.out[z.sent:])
	z.sent += n
	return n, nil
}

// WriteTo writes the rest of the output to w.
func (z *Reader) WriteTo(w io.Writer) (int64, error) {
	var total int64
	for {
		if z.sent < len(z.out) {
			n, err := w.Write(z.out[z.sent:])
			z.sent += n
			total += int64(n)
			if err != nil {
				return total, err
			}
		}
		if z.err == io.EOF {
			return total, nil
		}
		if z.err != nil {
			return total, z.err
		}
		z.err = z.next()
	}
}

// next decodes the next frame header or block.
func (z *Reader) next() (err error) {
	defer func() {
		if err == io.EOF && z.frame {
			err = io.ErrUnexpectedEOF
		}
	}()
	if !z.frame {
		return z.header()
	}
	var h [3]byte
	if _, err := io.ReadFull(z.in, h[:]); err != nil {
		return err
	}
	v := int(h[0]) | int(h[1])<<8 | int(h[2])<<16
	last, typ, size := v&1 != 0, v>>1&3, v>>3
	// The history of the frame that matches can reach moves to the front
	// once it is behind as much again.
	if keep := max(z.start, len(z.out)-z.window); keep > z.window+maxBlock && z.sent == len(z.out) {
		n := copy(z.out, z.out[keep:])
		z.out, z.sent, z.start = z.out[:n], n, 0
	}
	switch typ {
	case 0: // raw
		if size > maxBlock {
			return errInvalid
		}
		n := len(z.out)
		z.out = grow(z.out, size)
		if _, err := io.ReadFull(z.in, z.out[n:]); err != nil {
			z.out = z.out[:n]
			return err
		}
	case 1: // one byte, repeated
		if size > maxBlock {
			return errInvalid
		}
		b, err := z.in.ReadByte()
		if err != nil {
			return err
		}
		n := len(z.out)
		z.out = grow(z.out, size)
		for i := range z.out[n:] {
			z.out[n+i] = b
		}
	case 2:
		if size > maxBlock {
			return errInvalid
		}
		z.block = grow(z.block[:0], size)
		if _, err := io.ReadFull(z.in, z.block); err != nil {
			return err
		}
		if err := z.compressed(z.block); err != nil {
			return err
		}
	default:
		return errInvalid
	}
	if last {
		z.frame = false
		if z.checksum {
			if _, err := z.in.Discard(4); err != nil {
				return io.ErrUnexpectedEOF
			}
		}
	}
	return nil
}

func grow(b []byte, n int) []byte {
	if len(b)+n <= cap(b) {
		return b[:len(b)+n]
	}
	c := make([]byte, len(b)+n, max(2*cap(b), len(b)+n, 4<<10))
	copy(c, b)
	return c
}

// header reads a frame's header (RFC 8878 §3.1.1.1), past skippable frames.
func (z *Reader) header() error {
	var b [8]byte
	if _, err := io.ReadFull(z.in, b[:4]); err != nil {
		return err // (io.EOF between frames: the end)
	}
	magic := binary.LittleEndian.Uint32(b[:])
	if magic&^0xf == 0x184D2A50 { // skippable
		if _, err := io.ReadFull(z.in, b[:4]); err != nil {
			return unexpected(err)
		}
		_, err := io.CopyN(io.Discard, z.in, int64(binary.LittleEndian.Uint32(b[:])))
		return unexpected(err)
	}
	if magic != 0xFD2FB528 {
		return errInvalid
	}
	desc, err := z.in.ReadByte()
	if err != nil {
		return unexpected(err)
	}
	if desc&8 != 0 {
		return errInvalid
	}
	single := desc&0x20 != 0
	window := uint64(0)
	if !single {
		w, err := z.in.ReadByte()
		if err != nil {
			return unexpected(err)
		}
		base := uint64(1) << (10 + w>>3)
		window = base + base/8*uint64(w&7)
	}
	if n := [4]int{0, 1, 2, 4}[desc&3]; n > 0 {
		if _, err := io.ReadFull(z.in, b[:n]); err != nil {
			return unexpected(err)
		}
		for _, c := range b[:n] {
			if c != 0 {
				return errDict
			}
		}
	}
	n := [4]int{0, 2, 4, 8}[desc>>6]
	if n == 0 && single {
		n = 1
	}
	if n > 0 {
		b = [8]byte{}
		if _, err := io.ReadFull(z.in, b[:n]); err != nil {
			return unexpected(err)
		}
		size := binary.LittleEndian.Uint64(b[:])
		if n == 2 {
			size += 256
		}
		if single {
			window = size
		}
	}
	if window > maxWindow {
		return errWindow
	}
	z.frame, z.checksum, z.window = true, desc&4 != 0, max(int(window), 1<<10)
	z.start = len(z.out)
	z.rep = [3]int{1, 4, 8}
	z.huff, z.litLen, z.off, z.matc = nil, fseTable{}, fseTable{}, fseTable{}
	return nil
}

func unexpected(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

// compressed decodes a compressed block (RFC 8878 §3.1.1.3).
func (z *Reader) compressed(b []byte) error {
	b, err := z.readLiterals(b)
	if err != nil {
		return err
	}
	// The sequences: how many, and their codes' tables.
	if len(b) == 0 {
		return errInvalid
	}
	n := int(b[0])
	switch {
	case n == 0:
		if len(b) != 1 {
			return errInvalid
		}
		z.out = append(z.out, z.literals...)
		return nil
	case n < 128:
		b = b[1:]
	case n < 255 && len(b) >= 2:
		n, b = (n-128)<<8+int(b[1]), b[2:]
	case n == 255 && len(b) >= 3:
		n, b = int(b[1])+int(b[2])<<8+0x7f00, b[3:]
	default:
		return errInvalid
	}
	if len(b) == 0 || b[0]&3 != 0 {
		return errInvalid
	}
	modes := b[0]
	b = b[1:]
	for i, t := range []struct {
		table  *fseTable
		def    *fseTable
		maxLog uint
		maxSym int
	}{{&z.litLen, &litLenDefault, 9, 35}, {&z.off, &offDefault, 8, 31}, {&z.matc, &matchDefault, 9, 52}} {
		switch modes >> (6 - 2*i) & 3 {
		case 0:
			*t.table = *t.def
		case 1: // a single code
			if len(b) == 0 || int(b[0]) > t.maxSym {
				return errInvalid
			}
			z.fseBuf[i] = append(z.fseBuf[i][:0], fseEntry{sym: b[0]})
			*t.table = fseTable{z.fseBuf[i], 0}
			b = b[1:]
		case 2:
			var norm [256]int16
			nsym, log, used, err := readCounts(b, norm[:t.maxSym+1], t.maxLog)
			if err != nil {
				return err
			}
			b = b[used:]
			z.fseBuf[i] = buildFSE(z.fseBuf[i], norm[:nsym], log)
			*t.table = fseTable{z.fseBuf[i], log}
		case 3:
			if t.table.t == nil {
				return errInvalid
			}
		}
	}
	return z.sequences(b, n)
}

// The baselines and extra bits of literal and match length codes
// (RFC 8878 §3.1.1.3.2.1.1).
var (
	litLenBase = [36]uint32{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 18, 20, 22, 24, 28, 32, 40,
		48, 64, 128, 256, 512, 1024, 2048, 4096, 8192, 16384, 32768, 65536}
	litLenBits = [36]uint8{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 1, 1, 1, 2, 2, 3, 3,
		4, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	matchBase = [53]uint32{3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26,
		27, 28, 29, 30, 31, 32, 33, 34, 35, 37, 39, 41, 43, 47, 51, 59, 67, 83, 99, 131, 259, 515, 1027, 2051,
		4099, 8195, 16387, 32771, 65539}
	matchBits = [53]uint8{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
		0, 0, 0, 0, 0, 0, 0, 0, 1, 1, 1, 1, 2, 2, 3, 3, 4, 4, 5, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
)

// sequences runs n sequences coded in b: each copies literals to the
// output, then a match from it (RFC 8878 §3.1.1.3.2.1.2 and §3.1.1.4).
func (z *Reader) sequences(b []byte, n int) error {
	var r revReader
	if !r.init(b) {
		return errInvalid
	}
	lt, ot, mt := z.litLen.t, z.off.t, z.matc.t
	r.fill()
	ls, os, ms := r.get(z.litLen.log), r.get(z.off.log), r.get(z.matc.log)
	first := len(z.out)
	out, lits := z.out, z.literals
	for i := range n {
		le, oe, me := lt[ls], ot[os], mt[ms]
		r.fill()
		offset := 1<<oe.sym + r.get(uint(oe.sym))
		r.fill()
		match := int(matchBase[me.sym]) + r.get(uint(matchBits[me.sym]))
		lit := int(litLenBase[le.sym]) + r.get(uint(litLenBits[le.sym]))
		if offset > 3 {
			offset -= 3
			z.rep = [3]int{offset, z.rep[0], z.rep[1]}
		} else {
			k := offset - 1
			if lit == 0 {
				k++
			}
			switch k {
			case 0:
				offset = z.rep[0]
			case 1:
				offset = z.rep[1]
				z.rep[0], z.rep[1] = offset, z.rep[0]
			default:
				if offset = z.rep[2]; k == 3 {
					offset = z.rep[0] - 1
				}
				z.rep = [3]int{offset, z.rep[0], z.rep[1]}
			}
		}
		if i < n-1 {
			r.fill()
			ls = int(le.base) + r.get(uint(le.bits))
			ms = int(me.base) + r.get(uint(me.bits))
			os = int(oe.base) + r.get(uint(oe.bits))
		}
		if r.n < 0 || lit > len(lits) || len(out)+lit+match-first > maxBlock {
			return errInvalid
		}
		out = append(out, lits[:lit]...)
		lits = lits[lit:]
		pos := len(out)
		if offset <= 0 || offset > pos-z.start || offset > max(z.window, 1<<10) {
			return errInvalid
		}
		out = grow(out, match)
		if src := pos - offset; offset >= match {
			copy(out[pos:], out[src:src+match])
		} else {
			// Overlapping: repeat the last offset bytes.
			for k := 0; k < match; {
				k += copy(out[pos+k:], out[src:pos+k])
			}
		}
	}
	if !r.done() || len(out)+len(lits)-first > maxBlock {
		return errInvalid
	}
	z.out = append(out, lits...)
	return nil
}

// readLiterals decodes a block's literals section into z.literals and
// returns the rest of the block (RFC 8878 §3.1.1.3.1).
func (z *Reader) readLiterals(b []byte) ([]byte, error) {
	if len(b) == 0 {
		return nil, errInvalid
	}
	typ, format := b[0]&3, b[0]>>2&3
	if typ < 2 { // raw, or one byte repeated
		var size, h int
		switch {
		case format&1 == 0:
			size, h = int(b[0]>>3), 1
		case format == 1 && len(b) >= 2:
			size, h = int(b[0]>>4)|int(b[1])<<4, 2
		case format == 3 && len(b) >= 3:
			size, h = int(b[0]>>4)|int(b[1])<<4|int(b[2])<<12, 3
		default:
			return nil, errInvalid
		}
		b = b[h:]
		if size > maxBlock {
			return nil, errInvalid
		}
		if typ == 0 {
			if size > len(b) {
				return nil, errInvalid
			}
			z.literals = append(z.literals[:0], b[:size]...)
			return b[size:], nil
		}
		if len(b) == 0 {
			return nil, errInvalid
		}
		z.literals = grow(z.literals[:0], size)
		for i := range z.literals {
			z.literals[i] = b[0]
		}
		return b[1:], nil
	}
	h := [4]int{3, 3, 4, 5}[format]
	width := [4]uint{10, 10, 14, 18}[format]
	if len(b) < h {
		return nil, errInvalid
	}
	var v uint64
	for i, c := range b[:h] {
		v |= uint64(c) << (8 * i)
	}
	size, comp := int(v>>4&(1<<width-1)), int(v>>(4+width)&(1<<width-1))
	b = b[h:]
	if comp > len(b) || size > maxBlock || size == 0 {
		return nil, errInvalid
	}
	data, rest := b[:comp], b[comp:]
	if typ == 2 {
		n, err := z.readHuffman(data)
		if err != nil {
			return nil, err
		}
		data = data[n:]
	} else if z.huff == nil {
		return nil, errInvalid
	}
	z.literals = grow(z.literals[:0], size)
	if format == 0 {
		return rest, z.decodeHuffman(z.literals, data)
	}
	if len(data) < 6 {
		return nil, errInvalid
	}
	sizes := [3]int{int(data[0]) | int(data[1])<<8, int(data[2]) | int(data[3])<<8, int(data[4]) | int(data[5])<<8}
	data = data[6:]
	part := (size + 3) / 4
	if sizes[0]+sizes[1]+sizes[2] > len(data) || 3*part > size {
		return nil, errInvalid
	}
	dst := z.literals
	for _, n := range sizes {
		if err := z.decodeHuffman(dst[:part], data[:n]); err != nil {
			return nil, err
		}
		dst, data = dst[part:], data[n:]
	}
	return rest, z.decodeHuffman(dst, data)
}

type huffEntry struct{ sym, bits uint8 }

// readHuffman reads a Huffman tree description and makes z.huff of it
// (RFC 8878 §4.2.1). It returns the description's size.
func (z *Reader) readHuffman(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, errInvalid
	}
	var weights [256]uint8
	n, used := 0, 1
	if h := int(b[0]); h >= 128 { // four bits each
		n = h - 127
		used += (n + 1) / 2
		if len(b) < used {
			return 0, errInvalid
		}
		for i := range n {
			weights[i] = b[1+i/2] >> (4 * (1 - i&1)) & 15
		}
	} else {
		used += h
		if len(b) < used {
			return 0, errInvalid
		}
		var norm [16]int16
		data := b[1:used]
		nsym, log, m, err := readCounts(data, norm[:13], 6)
		if err != nil {
			return 0, err
		}
		table := buildFSE(nil, norm[:nsym], log)
		var r revReader
		if !r.init(data[m:]) {
			return 0, errInvalid
		}
		r.fill()
		s := [2]int{r.get(log), r.get(log)}
		if r.n < 0 {
			return 0, errInvalid
		}
		// Two states take turns, until one has no bits left to go on: the
		// other's symbol is the last.
		for i := 0; ; i ^= 1 {
			if n >= 254 {
				return 0, errInvalid
			}
			e := table[s[i]]
			weights[n] = e.sym
			n++
			r.fill()
			if r.n < int(e.bits) {
				weights[n] = table[s[i^1]].sym
				n++
				break
			}
			s[i] = int(e.base) + r.get(uint(e.bits))
		}
	}
	// The last symbol's weight completes the sum to a power of two.
	sum := 0
	var count [14]int
	for _, w := range weights[:n] {
		if w > 12 {
			return 0, errInvalid
		}
		if w > 0 {
			sum += 1 << (w - 1)
		}
		count[w]++
	}
	if sum == 0 {
		return 0, errInvalid
	}
	maxBits := bits.Len(uint(sum))
	left := 1<<maxBits - sum
	if maxBits > 11 || left&(left-1) != 0 {
		return 0, errInvalid
	}
	weights[n] = uint8(bits.Len(uint(left)))
	count[weights[n]]++
	n++
	// Codes in order of weight, then of symbol.
	var start [14]int
	at := 0
	for w := 1; w <= maxBits+1 && w < len(start); w++ {
		start[w] = at
		at += count[w] << (w - 1)
	}
	if at != 1<<maxBits {
		return 0, errInvalid
	}
	if cap(z.huff) < 1<<maxBits {
		z.huff = make([]huffEntry, 1<<11)
	}
	z.huff, z.huffBits = z.huff[:1<<maxBits], uint(maxBits)
	for sym, w := range weights[:n] {
		if w == 0 {
			continue
		}
		e := huffEntry{uint8(sym), uint8(maxBits + 1 - int(w))}
		cells := z.huff[start[w]:][:1<<(w-1)]
		for i := range cells {
			cells[i] = e
		}
		start[w] += len(cells)
	}
	return used, nil
}

// decodeHuffman fills dst from a bitstream of literals.
func (z *Reader) decodeHuffman(dst, b []byte) error {
	var r revReader
	if !r.init(b) {
		return errInvalid
	}
	table, shift := z.huff, 64-z.huffBits
	for len(dst) >= 4 {
		r.fill() // (four codes of up to 11 bits)
		val, used := r.val, 0
		for i := range 4 {
			e := table[val>>shift]
			dst[i] = e.sym
			val <<= e.bits
			used += int(e.bits)
		}
		r.val = val
		r.n -= used
		dst = dst[4:]
	}
	for i := range dst {
		r.fill()
		e := table[r.val>>shift]
		dst[i] = e.sym
		r.val <<= e.bits
		r.n -= int(e.bits)
	}
	if !r.done() {
		return errInvalid
	}
	return nil
}

// A revReader reads a bitstream from its end: the bits below the highest
// one set of the last byte, the most significant first.
type revReader struct {
	b   []byte // what is not buffered yet
	val uint64 // the next bits, at the top; zeros or later bits after the n
	n   int    // how many bits are buffered; negative: more were read than there are
}

func (r *revReader) init(b []byte) bool {
	if len(b) == 0 || b[len(b)-1] == 0 {
		return false
	}
	last := b[len(b)-1]
	r.n = bits.Len8(last) - 1
	r.val = uint64(last) << (64 - r.n)
	r.b = b[:len(b)-1]
	return true
}

// fill buffers at least 56 bits, or all there are.
func (r *revReader) fill() {
	if r.n < 0 {
		return
	}
	if len(r.b) >= 8 {
		k := (63 - r.n) >> 3
		r.val |= binary.LittleEndian.Uint64(r.b[len(r.b)-8:]) >> r.n
		r.b = r.b[:len(r.b)-k]
		r.n += k << 3
		return
	}
	for r.n <= 56 && len(r.b) > 0 {
		r.val |= uint64(r.b[len(r.b)-1]) << (56 - r.n)
		r.b = r.b[:len(r.b)-1]
		r.n += 8
	}
}

// get reads n buffered bits.
func (r *revReader) get(n uint) int {
	v := r.val >> (64 - n)
	r.val <<= n
	r.n -= int(n)
	return int(v)
}

// done reports whether all bits were read, and no more.
func (r *revReader) done() bool { return r.n == 0 && len(r.b) == 0 }
