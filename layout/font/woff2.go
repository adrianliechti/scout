package font

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/andybalholm/brotli"
)

// The tags a WOFF2 table directory refers to by index.
var woff2Tags = [63]string{
	"cmap", "head", "hhea", "hmtx", "maxp", "name", "OS/2", "post", "cvt ", "fpgm", "glyf", "loca", "prep",
	"CFF ", "VORG", "EBDT", "EBLC", "gasp", "hdmx", "kern", "LTSH", "PCLT", "VDMX", "vhea", "vmtx", "BASE",
	"GDEF", "GPOS", "GSUB", "EBSC", "JSTF", "MATH", "CBDT", "CBLC", "COLR", "CPAL", "SVG ", "sbix", "acnt",
	"avar", "bdat", "bloc", "bsln", "cvar", "fdsc", "feat", "fmtx", "fvar", "gvar", "hsty", "just", "lcar",
	"mort", "morx", "opbd", "prop", "trak", "Zapf", "Silf", "Glat", "Gloc", "Feat", "Sill",
}

type woff2Table struct {
	tag       uint32
	transform bool   // glyf and loca in transform 0, hmtx in transform 1
	origLen   int    // in the font
	length    int    // as stored, transformed or not
	data      []byte // as stored
}

// woff2File is the directory of a WOFF2 file.
type woff2File struct {
	flavor     uint32 // of the first font
	tables     []woff2Table
	font       []int // the first font's tables
	size       int   // of the stored tables
	stream     int   // offset of the compressed stream
	compressed int   // and its length
}

// readWOFF2 reads the header and the table directory of a WOFF2 file, and
// the collection directory if it has one.
func readWOFF2(data []byte) woff2File {
	if len(data) < 48 || u32(data, 8) != uint32(len(data)) {
		webFontFail(errWebFontData)
	}
	f := woff2File{flavor: u32(data, 4), compressed: int(u32(data, 20))}
	n := int(u16(data, 12))
	if n == 0 || n > maxWebFontTables {
		webFontFail(errWebFontData)
	}
	for _, off := range []int{28, 40} { // metadata and private data
		if start, length := u32(data, off), u32(data, off+4); start != 0 && uint64(start)+uint64(length) > uint64(len(data)) {
			webFontFail(errWebFontData)
		}
	}

	r := &woffBuffer{b: data, off: 48}
	f.tables = make([]woff2Table, n)
	for i := range f.tables {
		t := &f.tables[i]
		flags := r.u8()
		if flags&63 == 63 {
			t.tag = r.u32()
		} else {
			t.tag = sfntTag(woff2Tags[flags&63])
		}
		version := flags >> 6
		switch t.tag {
		case sfntTag("glyf"), sfntTag("loca"):
			t.transform = version == 0 // 3 for none
		case sfntTag("hmtx"):
			t.transform = version == 1
			fallthrough
		default:
			if version != 0 && !t.transform {
				webFontFail(errWebFontData) // unknown transform
			}
		}
		t.origLen = r.base128()
		t.length = t.origLen
		if t.transform {
			t.length = r.base128()
			if t.tag == sfntTag("loca") && t.length != 0 {
				webFontFail(errWebFontData)
			}
		}
		if f.size += t.length; f.size > maxWebFontSize {
			webFontFail(errWebFontSize)
		}
	}

	f.font = make([]int, n)
	for i := range f.font {
		f.font[i] = i
	}
	if f.flavor == sfntTag("ttcf") {
		if v := r.u32(); v != 0x00010000 && v != 0x00020000 {
			webFontFail(errWebFontData)
		}
		fonts := r.u255()
		if fonts == 0 {
			webFontFail(errWebFontData)
		}
		for i := range fonts {
			k := r.u255()
			if k == 0 || k > maxWebFontTables {
				webFontFail(errWebFontData)
			}
			flavor := r.u32()
			if i == 0 {
				f.flavor, f.font = flavor, make([]int, k)
			}
			for j := range k {
				t := r.u255()
				if t >= n {
					webFontFail(errWebFontData)
				}
				if i == 0 {
					f.font[j] = t
				}
			}
		}
	}
	checkSFNTVersion(f.flavor)
	f.stream = r.off
	r.bytes(f.compressed)
	return f
}

// unwrapWOFF2 decompresses a WOFF2 font, or the first font of a WOFF2
// collection.
func unwrapWOFF2(data []byte) []byte {
	f := readWOFF2(data)
	stream, err := decodeBrotli(data[f.stream:f.stream+f.compressed], f.size)
	if err != nil {
		webFontFail(fmt.Errorf("font: WOFF2: %w", err))
	}
	if len(stream) != f.size {
		webFontFail(errWebFontData)
	}
	tables, font := f.tables, f.font
	for i := range tables {
		k := tables[i].length
		tables[i].data, stream = stream[:k:k], stream[k:]
	}

	var glyf, loca, head, hhea, hmtx *woff2Table
	for _, i := range font {
		switch t := &tables[i]; t.tag {
		case sfntTag("glyf"):
			glyf = t
		case sfntTag("loca"):
			loca = t
		case sfntTag("head"):
			head = t
		case sfntTag("hhea"):
			hhea = t
		case sfntTag("hmtx"):
			hmtx = t
		}
	}
	if (glyf == nil) != (loca == nil) || glyf != nil && glyf.transform != loca.transform {
		webFontFail(errWebFontData)
	}
	out := make([]sfntTable, 0, len(font))
	for _, i := range font {
		if t := &tables[i]; !t.transform {
			out = append(out, sfntTable{t.tag, t.data})
		}
	}
	if glyf != nil && glyf.transform {
		if head == nil || len(head.data) < 54 {
			webFontFail(errWebFontData)
		}
		g := reconstructGlyf(glyf.data, loca.origLen)
		if int(i16(head.data, 50)) != g.indexFormat {
			webFontFail(errWebFontData)
		}
		if g.longLoca != g.indexFormat {
			// The glyphs outgrew short offsets.
			h := append([]byte(nil), head.data...)
			binary.BigEndian.PutUint16(h[50:], 1)
			for k := range out {
				if out[k].tag == sfntTag("head") {
					out[k].data = h
				}
			}
		}
		out = append(out, sfntTable{sfntTag("glyf"), g.glyf}, sfntTable{sfntTag("loca"), g.loca})
		if hmtx != nil && hmtx.transform {
			if hhea == nil || len(hhea.data) < 36 {
				webFontFail(errWebFontData)
			}
			out = append(out, sfntTable{sfntTag("hmtx"), reconstructHmtx(hmtx.data, int(u16(hhea.data, 34)), g.xMins)})
		}
	} else if hmtx != nil && hmtx.transform {
		webFontFail(errWebFontData) // lsbs need the glyphs' bounding boxes
	}
	return buildSFNT(f.flavor, out)
}

type glyfTables struct {
	glyf, loca            []byte
	indexFormat, longLoca int
	xMins                 []int16 // by glyph, for hmtx
}

// Simple glyph flags.
const (
	glyfOnCurve   = 1 << 0
	glyfXShort    = 1 << 1
	glyfYShort    = 1 << 2
	glyfRepeat    = 1 << 3
	glyfXSame     = 1 << 4 // or positive, for short x
	glyfYSame     = 1 << 5
	glyfOverlap   = 1 << 6
	composMore    = 1 << 5
	composInstrs  = 1 << 8
	composWords   = 1 << 0
	composScale   = 1 << 3
	composXYScale = 1 << 6
	compos2x2     = 1 << 7
)

// reconstructGlyf rebuilds the glyf and loca tables from the transformed
// glyf table (WOFF2 §5.1), padding glyphs to 4 bytes.
func reconstructGlyf(data []byte, locaLen int) glyfTables {
	r := &woffBuffer{b: data}
	r.u16() // reserved
	options := r.u16()
	numGlyphs := r.u16()
	g := glyfTables{indexFormat: r.u16()}
	if g.indexFormat > 1 || locaLen != (numGlyphs+1)*(2<<g.indexFormat) {
		webFontFail(errWebFontData)
	}
	var sizes [7]int
	for i := range sizes {
		sizes[i] = int(r.u32())
	}
	var streams [7]woffBuffer
	for i, size := range sizes {
		streams[i].b = r.bytes(size)
	}
	nContours, nPoints, flags, glyphs, composites, bboxes, instrs := &streams[0], &streams[1], &streams[2], &streams[3], &streams[4], &streams[5], &streams[6]
	var overlap []byte
	if options&1 != 0 {
		overlap = r.bytes((numGlyphs + 7) >> 3)
	}
	bboxBitmap := bboxes.bytes((numGlyphs + 31) >> 5 << 2)

	out := make([]byte, 0, min(3*len(data), 1<<20))
	offsets := make([]int, numGlyphs+1)
	g.xMins = make([]int16, numGlyphs)
	var pts []glyfPoint
	var endPts []int
	for i := range numGlyphs {
		offsets[i] = len(out)
		hasBBox := bboxBitmap[i>>3]&(0x80>>(i&7)) != 0
		switch n := int16(nContours.u16()); {
		case n == 0:
			if hasBBox {
				webFontFail(errWebFontData)
			}
			continue
		case n == -1: // composite
			if !hasBBox {
				webFontFail(errWebFontData)
			}
			out = append(out, 0xff, 0xff)
			out = append(out, bboxes.bytes(8)...)
			begin, more, hasInstrs := composites.off, true, false
			for more {
				f := composites.u16()
				size := 4 // glyph index and arguments
				if f&composWords != 0 {
					size = 6
				}
				switch {
				case f&composScale != 0:
					size += 2
				case f&composXYScale != 0:
					size += 4
				case f&compos2x2 != 0:
					size += 8
				}
				composites.bytes(size)
				more, hasInstrs = f&composMore != 0, hasInstrs || f&composInstrs != 0
			}
			out = append(out, composites.b[begin:composites.off]...)
			if hasInstrs {
				k := glyphs.u255()
				out = binary.BigEndian.AppendUint16(out, uint16(k))
				out = append(out, instrs.bytes(k)...)
			}
		case n > 0: // simple
			endPts, pts = endPts[:0], pts[:0]
			total := 0
			for range n {
				total += nPoints.u255()
				if total > 0x10000 {
					webFontFail(errWebFontData)
				}
				endPts = append(endPts, total-1)
			}
			pts = decodeTriplets(pts, flags.bytes(total), glyphs)
			k := glyphs.u255()
			out = binary.BigEndian.AppendUint16(out, uint16(n))
			if hasBBox {
				out = append(out, bboxes.bytes(8)...)
			} else {
				out = appendBBox(out, pts)
			}
			for _, e := range endPts {
				out = binary.BigEndian.AppendUint16(out, uint16(e))
			}
			out = binary.BigEndian.AppendUint16(out, uint16(k))
			out = append(out, instrs.bytes(k)...)
			out = appendPoints(out, pts, overlap != nil && overlap[i>>3]&(0x80>>(i&7)) != 0)
		default:
			webFontFail(errWebFontData)
		}
		g.xMins[i] = i16(out, offsets[i]+2)
		for len(out)%4 != 0 {
			out = append(out, 0)
		}
		if len(out) > maxWebFontSize {
			webFontFail(errWebFontSize)
		}
	}
	offsets[numGlyphs] = len(out)
	g.glyf = out

	// Short offsets count 2-byte words up to 0xffff.
	g.longLoca = g.indexFormat
	if len(out) > 0x1fffe {
		g.longLoca = 1
	}
	g.loca = make([]byte, 0, (numGlyphs+1)*(2<<g.longLoca))
	for _, o := range offsets {
		if g.longLoca == 1 {
			g.loca = binary.BigEndian.AppendUint32(g.loca, uint32(o))
		} else {
			g.loca = binary.BigEndian.AppendUint16(g.loca, uint16(o>>1))
		}
	}
	return g
}

type glyfPoint struct {
	x, y    int32
	onCurve bool
}

// decodeTriplets decodes the points of a simple glyph from their flags and
// coordinate triplets (WOFF2 §5.2).
func decodeTriplets(pts []glyfPoint, flags []byte, r *woffBuffer) []glyfPoint {
	var x, y int32
	sign := func(f byte, v int32) int32 {
		if f&1 == 0 {
			return -v
		}
		return v
	}
	for _, f := range flags {
		on := f&0x80 == 0
		f &= 0x7f
		var dx, dy int32
		switch {
		case f < 10:
			dy = sign(f, int32(f&14)<<7+int32(r.u8()))
		case f < 20:
			dx = sign(f, int32((f-10)&14)<<7+int32(r.u8()))
		case f < 84:
			b0, b1 := int32(f-20), int32(r.u8())
			dx = sign(f, 1+b0&0x30+b1>>4)
			dy = sign(f>>1, 1+(b0&0x0c)<<2+b1&0x0f)
		case f < 120:
			b0 := int32(f - 84)
			dx = sign(f, 1+b0/12<<8+int32(r.u8()))
			dy = sign(f>>1, 1+(b0%12)>>2<<8+int32(r.u8()))
		case f < 124:
			b := r.bytes(3)
			dx = sign(f, int32(b[0])<<4+int32(b[1])>>4)
			dy = sign(f>>1, int32(b[1]&0x0f)<<8+int32(b[2]))
		default:
			b := r.bytes(4)
			dx = sign(f, int32(b[0])<<8+int32(b[1]))
			dy = sign(f>>1, int32(b[2])<<8+int32(b[3]))
		}
		x, y = x+dx, y+dy
		pts = append(pts, glyfPoint{x, y, on})
	}
	return pts
}

func appendBBox(out []byte, pts []glyfPoint) []byte {
	var x0, y0, x1, y1 int32
	if len(pts) > 0 {
		x0, y0, x1, y1 = pts[0].x, pts[0].y, pts[0].x, pts[0].y
	}
	for _, p := range pts {
		x0, y0, x1, y1 = min(x0, p.x), min(y0, p.y), max(x1, p.x), max(y1, p.y)
	}
	for _, v := range [4]int32{x0, y0, x1, y1} {
		out = binary.BigEndian.AppendUint16(out, uint16(v))
	}
	return out
}

// appendPoints appends a simple glyph's flags and coordinates as TrueType
// stores them: repeated flags run-length coded, coordinates as deltas of
// one byte where they fit.
func appendPoints(out []byte, pts []glyfPoint, overlap bool) []byte {
	last, repeat, at := -1, 0, 0
	for i, p := range pts {
		f := 0
		if p.onCurve {
			f = glyfOnCurve
		}
		if overlap && i == 0 {
			f |= glyfOverlap
		}
		var prev glyfPoint
		if i > 0 {
			prev = pts[i-1]
		}
		switch dx := p.x - prev.x; {
		case dx == 0:
			f |= glyfXSame
		case dx > -256 && dx < 256:
			f |= glyfXShort
			if dx > 0 {
				f |= glyfXSame
			}
		}
		switch dy := p.y - prev.y; {
		case dy == 0:
			f |= glyfYSame
		case dy > -256 && dy < 256:
			f |= glyfYShort
			if dy > 0 {
				f |= glyfYSame
			}
		}
		if f == last && repeat < 255 {
			out[at] |= glyfRepeat
			repeat++
			continue
		}
		if repeat > 0 {
			out = append(out, byte(repeat))
		}
		at = len(out)
		out = append(out, byte(f))
		last, repeat = f, 0
	}
	if repeat > 0 {
		out = append(out, byte(repeat))
	}
	for axis := range 2 {
		var prev int32
		for _, p := range pts {
			v := p.x
			if axis == 1 {
				v = p.y
			}
			switch d := v - prev; {
			case d == 0:
			case d > -256 && d < 256:
				out = append(out, byte(max(d, -d)))
			default:
				out = binary.BigEndian.AppendUint16(out, uint16(d))
			}
			prev = v
		}
	}
	return out
}

// reconstructHmtx rebuilds the hmtx table from its transform 1 (WOFF2
// §5.4), whose omitted left side bearings are the glyphs' xMin.
func reconstructHmtx(data []byte, numHMetrics int, xMins []int16) []byte {
	r := &woffBuffer{b: data}
	flags := r.u8()
	numGlyphs := len(xMins)
	if flags&0xfc != 0 || flags&3 == 0 || numHMetrics < 1 || numHMetrics > numGlyphs {
		webFontFail(errWebFontData)
	}
	adv := r.bytes(2 * numHMetrics)
	var prop, mono []byte // left side bearings
	if flags&1 == 0 {
		prop = r.bytes(2 * numHMetrics)
	}
	if flags&2 == 0 {
		mono = r.bytes(2 * (numGlyphs - numHMetrics))
	}
	out := make([]byte, 0, 2*numHMetrics+2*numGlyphs)
	for i := range numGlyphs {
		if i < numHMetrics {
			out = append(out, adv[2*i:2*i+2]...)
		}
		switch k := 2 * (i - numHMetrics); {
		case i < numHMetrics && prop != nil:
			out = append(out, prop[2*i:2*i+2]...)
		case i >= numHMetrics && mono != nil:
			out = append(out, mono[k:k+2]...)
		default:
			out = binary.BigEndian.AppendUint16(out, uint16(xMins[i]))
		}
	}
	return out
}

// woffBuffer reads big-endian numbers; reading past its end fails.
type woffBuffer struct {
	b   []byte
	off int
}

func (r *woffBuffer) bytes(n int) []byte {
	if n < 0 || n > len(r.b)-r.off {
		webFontFail(errWebFontData)
	}
	r.off += n
	return r.b[r.off-n : r.off]
}

func (r *woffBuffer) u8() byte    { return r.bytes(1)[0] }
func (r *woffBuffer) u16() int    { return int(binary.BigEndian.Uint16(r.bytes(2))) }
func (r *woffBuffer) u32() uint32 { return binary.BigEndian.Uint32(r.bytes(4)) }

// base128 reads a UIntBase128: big-endian 7-bit groups, the last with the
// high bit clear, in at most 5 bytes and without leading zeros.
func (r *woffBuffer) base128() int {
	var v uint32
	for i := range 5 {
		b := r.u8()
		if i == 0 && b == 0x80 || v>>25 != 0 {
			webFontFail(errWebFontData)
		}
		v = v<<7 | uint32(b&0x7f)
		if b&0x80 == 0 {
			if v > maxWebFontSize {
				webFontFail(errWebFontSize)
			}
			return int(v)
		}
	}
	webFontFail(errWebFontData)
	return 0
}

// u255 reads a 255UInt16.
func (r *woffBuffer) u255() int {
	switch b := r.u8(); b {
	case 253:
		return r.u16()
	case 254:
		return 253*2 + int(r.u8())
	case 255:
		return 253 + int(r.u8())
	default:
		return int(b)
	}
}

// decodeBrotli decompresses a Brotli stream that holds at most size
// bytes: the memory it takes grows with what the stream decodes to, not
// with the size a font claims.
func decodeBrotli(src []byte, size int) (out []byte, err error) {
	defer func() {
		if v := recover(); v != nil {
			out, err = nil, fmt.Errorf("brotli: %v", v)
		}
	}()
	out, err = io.ReadAll(io.LimitReader(brotli.NewReader(bytes.NewReader(src)), int64(size)+1))
	if err != nil {
		return nil, err
	}
	if len(out) > size {
		return nil, errors.New("brotli: more data than the font's tables")
	}
	return out, nil
}
