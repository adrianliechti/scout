package font

import (
	"bytes"
	"encoding/binary"
	"math/bits"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"

	"github.com/adrianliechti/scout/internal/codec/brotli"
)

func readWebFont(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata/woff", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Web fonts decode to the fonts they were made from, or for the ones from
// Google Fonts to the same font in the other format (see testdata/woff).
func TestUnwrapFont(t *testing.T) {
	for _, tc := range []struct{ file, ref string }{
		{"roboto.woff2", "roboto.ttf"},               // glyf, loca and hmtx transforms, overlap bitmap
		{"roboto-digits.woff2", "roboto-digits.ttf"}, // hmtx with lsbs, without monospaced lsbs
		{"roboto-null.woff2", "roboto.ttf"},
		{"roboto.woff", "roboto.ttf"},
		{"roboto-vf.woff2", "roboto-vf.ttf"}, // gvar, fvar, avar, HVAR
		{"robotocff.woff2", "robotocff.otf"},
		{"notoserif-latin.woff2", "notoserif-latin.woff"},
		{"collection.woff2", "collection.ttc"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			got, err := unwrapFont(readWebFont(t, tc.file))
			if err != nil {
				t.Fatal(err)
			}
			want, err := unwrapFont(readWebFont(t, tc.ref))
			if err != nil {
				t.Fatal(err)
			}
			checkSFNT(t, got)
			compareTables(t, got, want)
			compareGlyf(t, got, want)
			compareFonts(t, got, want)
		})
	}
}

func TestUnwrapFontFormats(t *testing.T) {
	for _, name := range []string{"roboto.ttf", "robotocff.otf"} {
		data := readWebFont(t, name)
		if got, err := unwrapFont(data); err != nil || &got[0] != &data[0] {
			t.Errorf("%s: not returned as is (%v)", name, err)
		}
	}
	for _, name := range []string{"collection.ttc", "collection.woff2"} {
		data, err := unwrapFont(readWebFont(t, name))
		if err != nil {
			t.Fatal(name, err)
		}
		checkSFNT(t, data)
		f, err := sfnt.Parse(data)
		if err != nil {
			t.Fatal(name, err)
		}
		var buf sfnt.Buffer
		zero, _ := f.GlyphIndex(&buf, '0')
		a, _ := f.GlyphIndex(&buf, 'A')
		if zero == 0 || a != 0 {
			t.Errorf("%s: not the first font (the digits)", name)
		}
	}
	for _, data := range [][]byte{nil, []byte("wOF"), []byte("typ1\x00\x01"), []byte("<!DOCTYPE html>")} {
		if _, err := unwrapFont(data); err != errWebFontFormat {
			t.Errorf("%q: %v", data, err)
		}
	}
}

// Malformed fonts fail without panicking. WOFF and WOFF2 data that is cut
// short fails.
func TestUnwrapFontCorrupt(t *testing.T) {
	files, _ := filepath.Glob("testdata/woff/*.*")
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		wrapped := bytes.HasPrefix(data, []byte("wOF"))
		for n := 0; n < len(data); n += max(1, len(data)/100) {
			if _, err := unwrapFont(data[:n]); err == nil && wrapped {
				t.Errorf("%s: no error for %d of %d bytes", f, n, len(data))
			}
		}
		b := bytes.Clone(data)
		for i := 0; i < 8*len(b); i += max(1, 8*len(b)/300) {
			b[i/8] ^= 1 << (i % 8)
			unwrapFont(b)
			b[i/8] ^= 1 << (i % 8)
		}
	}
	// Data inconsistent with the WOFF2 directory: in stored (uncompressed)
	// Brotli streams, corrupt the transformed glyf table.
	stored := storedWOFF2(t, readWebFont(t, "roboto.woff2"))
	if _, err := unwrapFont(stored); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(stored)*8; i += max(1, 8*len(stored)/3000) {
		b := bytes.Clone(stored)
		b[i/8] ^= 1 << (i % 8)
		unwrapFont(b)
	}
}

func FuzzUnwrapFont(f *testing.F) {
	files, _ := filepath.Glob("testdata/woff/*.*")
	for _, name := range files {
		data, _ := os.ReadFile(name)
		f.Add(data)
		if bytes.HasPrefix(data, []byte("wOF2")) {
			f.Add(storedWOFF2(f, data))
		}
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		out, err := unwrapFont(data)
		if err != nil || len(out) > 0 && &out[0] == &data[0] {
			return
		}
		checkSFNT(t, out)
	})
}

// storedWOFF2 rewrites a WOFF2 file with its tables in uncompressed Brotli
// meta-blocks.
func storedWOFF2(t testing.TB, data []byte) []byte {
	t.Helper()
	var f woff2File
	func() {
		defer func() {
			if v := recover(); v != nil {
				t.Fatal(v)
			}
		}()
		f = readWOFF2(data)
	}()
	tables, err := brotli.Decode(data[f.stream:f.stream+f.compressed], f.size)
	if err != nil {
		t.Fatal(err)
	}
	w := storeBrotli(tables)
	out := append(bytes.Clone(data[:f.stream]), w...)
	binary.BigEndian.PutUint32(out[8:], uint32(len(out)))
	binary.BigEndian.PutUint32(out[20:], uint32(len(w)))
	return out
}

// storeBrotli writes data as a Brotli stream of uncompressed meta-blocks.
func storeBrotli(data []byte) []byte {
	var w []byte
	var acc, n uint
	put := func(v, bits uint) {
		acc |= v << n
		for n += bits; n >= 8; n -= 8 {
			w = append(w, byte(acc))
			acc >>= 8
		}
	}
	align := func() {
		if n > 0 {
			put(0, 8-n)
		}
	}
	put(0, 1) // window size 16
	for len(data) > 0 {
		k := min(len(data), 1<<16)
		put(0, 1) // not last
		put(0, 2) // 4 nibbles of length
		put(uint(k-1), 16)
		put(1, 1) // uncompressed
		align()
		w, data = append(w, data[:k]...), data[k:]
	}
	put(3, 2) // last, empty
	align()
	return w
}

// checkSFNT checks the layout of font data as buildSFNT writes it: tables
// sorted by tag, 4-byte aligned and zero-padded, checksums.
func checkSFNT(t *testing.T, b []byte) {
	t.Helper()
	if len(b) < 12 || len(b)%4 != 0 {
		t.Fatalf("%d bytes", len(b))
	}
	n := int(u16(b, 4))
	log := bits.Len(uint(n)) - 1
	if int(u16(b, 6)) != 16<<log || int(u16(b, 8)) != log || int(u16(b, 10)) != 16*n-16<<log {
		t.Errorf("table directory header %x", b[4:12])
	}
	end := 12 + 16*n
	for i := range n {
		rec := b[12+16*i:]
		tag, sum, off, length := u32(rec, 0), u32(rec, 4), int(u32(rec, 8)), int(u32(rec, 12))
		if i > 0 && tag <= u32(b, 12+16*(i-1)) {
			t.Errorf("table %d: tags out of order", i)
		}
		padded := (length + 3) &^ 3
		if off != end || off+padded > len(b) {
			t.Fatalf("table %d: at %d+%d, want %d", i, off, length, end)
		}
		data := bytes.Clone(b[off : off+padded])
		if slices.ContainsFunc(data[length:], func(c byte) bool { return c != 0 }) {
			t.Errorf("table %d: padding", i)
		}
		if tag == sfntTag("head") {
			clear(data[8:12])
		}
		if sfntChecksum(data) != sum {
			t.Errorf("table %d: checksum", i)
		}
		end = off + padded
	}
	if end != len(b) {
		t.Errorf("%d bytes after the tables", len(b)-end)
	}
	if _, ok := tableDir(b)["head"]; ok && sfntChecksum(b) != 0xb1b0afba {
		t.Errorf("checkSumAdjustment")
	}
}

// compareTables compares the tables other than glyf and loca byte for byte,
// head except for its checkSumAdjustment and flag 11 (the font was
// transformed, as WOFF2 encoders set it).
func compareTables(t *testing.T, got, want []byte) {
	t.Helper()
	g, w := tableDir(got), tableDir(want)
	for tag := range w {
		if _, ok := g[tag]; !ok {
			t.Errorf("no %q table", tag)
		}
	}
	for tag, a := range g {
		b, ok := w[tag]
		switch {
		case !ok:
			t.Errorf("extra %q table", tag)
			continue
		case tag == "glyf" || tag == "loca":
			continue
		case tag == "head" && len(a) == len(b) && len(a) > 18:
			a, b = bytes.Clone(a), bytes.Clone(b)
			clear(a[8:12])
			clear(b[8:12])
			a[16] &^= 8
			b[16] &^= 8
		}
		if !bytes.Equal(a, b) {
			t.Errorf("%q table differs", tag)
		}
	}
}

// ttGlyph is a parsed glyf entry: for simple glyphs the on-curve flags,
// the first point's overlap flag and the points; for composite glyphs the
// components and instructions as stored.
type ttGlyph struct {
	contours  int16
	bbox      [4]int16
	endPts    []uint16
	instrs    []byte
	flags     []byte
	xs, ys    []int
	composite []byte
}

func parseTTGlyph(t *testing.T, b []byte) (g ttGlyph) {
	t.Helper()
	if len(b) == 0 {
		return
	}
	r := &woffBuffer{b: b}
	defer func() {
		if v := recover(); v != nil {
			t.Fatalf("glyph %x: %v", b, v)
		}
	}()
	g.contours = int16(r.u16())
	for i := range g.bbox {
		g.bbox[i] = int16(r.u16())
	}
	if g.contours < 0 {
		start, more, instrs := r.off, true, false
		for more {
			f := r.u16()
			size := 4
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
			r.bytes(size)
			more, instrs = f&composMore != 0, instrs || f&composInstrs != 0
		}
		if instrs {
			r.bytes(r.u16())
		}
		g.composite = b[start:r.off]
		return g
	}
	for range g.contours {
		g.endPts = append(g.endPts, uint16(r.u16()))
	}
	g.instrs = r.bytes(r.u16())
	n := 0
	if g.contours > 0 {
		n = int(g.endPts[len(g.endPts)-1]) + 1
	}
	var flags []byte
	for len(flags) < n {
		f := r.u8()
		k := 1
		if f&glyfRepeat != 0 {
			k += int(r.u8())
		}
		for range k {
			flags = append(flags, f)
		}
	}
	coords := func(short, same byte) (v []int) {
		c := 0
		for _, f := range flags[:n] {
			switch {
			case f&short != 0 && f&same != 0:
				c += int(r.u8())
			case f&short != 0:
				c -= int(r.u8())
			case f&same == 0:
				c += int(int16(r.u16()))
			}
			v = append(v, c)
		}
		return v
	}
	g.xs = coords(glyfXShort, glyfXSame)
	g.ys = coords(glyfYShort, glyfYSame)
	for i, f := range flags[:n] {
		if i == 0 {
			f &= glyfOnCurve | glyfOverlap
		} else {
			f &= glyfOnCurve
		}
		g.flags = append(g.flags, f)
	}
	return g
}

// glyphs returns the entries of a font's glyf table.
func glyphs(t *testing.T, font []byte) [][]byte {
	t.Helper()
	tables := tableDir(font)
	glyf, loca, head := tables["glyf"], tables["loca"], tables["head"]
	n := int(u16(tables["maxp"], 4))
	long := i16(head, 50) == 1
	if long && len(loca) != 4*(n+1) || !long && len(loca) != 2*(n+1) {
		t.Fatalf("loca: %d bytes for %d glyphs", len(loca), n)
	}
	offset := func(i int) int {
		if long {
			return int(u32(loca, 4*i))
		}
		return 2 * int(u16(loca, 2*i))
	}
	var gs [][]byte
	for i := range n {
		start, end := offset(i), offset(i+1)
		if start > end || end > len(glyf) {
			t.Fatalf("glyph %d at %d-%d", i, start, end)
		}
		gs = append(gs, glyf[start:end])
	}
	return gs
}

func compareGlyf(t *testing.T, got, want []byte) {
	t.Helper()
	if _, ok := tableDir(want)["glyf"]; !ok {
		return
	}
	g, w := glyphs(t, got), glyphs(t, want)
	if len(g) != len(w) {
		t.Fatalf("%d glyphs, want %d", len(g), len(w))
	}
	for i := range g {
		a, b := parseTTGlyph(t, g[i]), parseTTGlyph(t, w[i])
		if a.contours != b.contours || a.bbox != b.bbox || !slices.Equal(a.endPts, b.endPts) ||
			!bytes.Equal(a.instrs, b.instrs) || !bytes.Equal(a.flags, b.flags) || !slices.Equal(a.xs, b.xs) ||
			!slices.Equal(a.ys, b.ys) || !bytes.Equal(a.composite, b.composite) {
			t.Errorf("glyph %d: %+v, want %+v", i, a, b)
		}
	}
}

// compareFonts compares what the sfnt package reads: the character map,
// advances and outlines.
func compareFonts(t *testing.T, got, want []byte) {
	t.Helper()
	g, err := sfnt.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	w, err := sfnt.Parse(want)
	if err != nil {
		t.Fatal(err)
	}
	if g.NumGlyphs() != w.NumGlyphs() || g.UnitsPerEm() != w.UnitsPerEm() {
		t.Fatalf("%d glyphs, %d units per em, want %d, %d", g.NumGlyphs(), g.UnitsPerEm(), w.NumGlyphs(), w.UnitsPerEm())
	}
	var gb, wb sfnt.Buffer
	mapped := 0
	for r := rune(0); r < 0x30000; r++ {
		x, _ := g.GlyphIndex(&gb, r)
		y, _ := w.GlyphIndex(&wb, r)
		if x != y {
			t.Fatalf("rune %U: glyph %d, want %d", r, x, y)
		}
		if x != 0 {
			mapped++
		}
	}
	if mapped == 0 {
		t.Error("no runes mapped")
	}
	ppem := fixed.Int26_6(g.UnitsPerEm()) << 6
	for x := range sfnt.GlyphIndex(g.NumGlyphs()) {
		a, err1 := g.GlyphAdvance(&gb, x, ppem, 0)
		b, err2 := w.GlyphAdvance(&wb, x, ppem, 0)
		if a != b || err1 != nil || err2 != nil {
			t.Errorf("glyph %d: advance %v (%v), want %v (%v)", x, a, err1, b, err2)
		}
		sa, err1 := g.LoadGlyph(&gb, x, ppem, nil)
		sa = slices.Clone(sa)
		sb, err2 := w.LoadGlyph(&wb, x, ppem, nil)
		if !slices.Equal(sa, sb) || err1 != nil || err2 != nil {
			t.Errorf("glyph %d: %d segments (%v), want %d (%v)", x, len(sa), err1, len(sb), err2)
		}
	}
}

type woff2TestTable struct {
	tag     string
	version byte
	origLen int
	data    []byte
}

// buildWOFF2 writes a WOFF2 file of tables in stored Brotli meta-blocks.
func buildWOFF2(t *testing.T, tables []woff2TestTable) []byte {
	t.Helper()
	be := binary.BigEndian
	base128 := func(b []byte, v int) []byte {
		n := 1
		for v>>(7*n) != 0 {
			n++
		}
		for i := n - 1; i > 0; i-- {
			b = append(b, 0x80|byte(v>>(7*i)&0x7f))
		}
		return append(b, byte(v&0x7f))
	}
	dir, stream := []byte{}, []byte{}
	for _, tb := range tables {
		dir = append(append(dir, tb.version<<6|63), tb.tag...)
		dir = base128(dir, tb.origLen)
		if glyf := tb.tag == "glyf" || tb.tag == "loca"; glyf && tb.version != 3 || !glyf && tb.version != 0 {
			dir = base128(dir, len(tb.data))
		}
		stream = append(stream, tb.data...)
	}
	w := storeBrotli(stream)
	data := slices.Concat(make([]byte, 48), dir, w)
	copy(data, "wOF2\x00\x01\x00\x00")
	be.PutUint32(data[8:], uint32(len(data)))
	be.PutUint16(data[12:], uint16(len(tables)))
	be.PutUint32(data[20:], uint32(len(w)))
	return data
}

// transformedGlyf writes a transformed glyf table of n simple glyphs, each
// a contour of the points (k, k) for k = 1 to 10.
func transformedGlyf(n int) []byte {
	var nContours, nPoints, flags, glyphs []byte
	for range n {
		nContours = append(nContours, 0, 1)
		nPoints = append(nPoints, 10)
		for range 10 {
			flags = append(flags, 23) // dx and dy 1 + the 4-bit halves of a byte
			glyphs = append(glyphs, 0)
		}
		glyphs = append(glyphs, 0) // no instructions
	}
	bbox := make([]byte, (n+31)>>5<<2)
	b := binary.BigEndian.AppendUint16(nil, 0)
	b = binary.BigEndian.AppendUint16(b, 0)
	b = binary.BigEndian.AppendUint16(b, uint16(n))
	b = binary.BigEndian.AppendUint16(b, 0) // short loca
	for _, s := range [][]byte{nContours, nPoints, flags, glyphs, nil, bbox, nil} {
		b = binary.BigEndian.AppendUint32(b, uint32(len(s)))
	}
	return slices.Concat(b, nContours, nPoints, flags, glyphs, bbox)
}

func TestWOFF2Synthetic(t *testing.T) {
	head := make([]byte, 54)
	binary.BigEndian.PutUint32(head[12:], 0x5f0f3cf5)
	maxp := func(n int) []byte { return []byte{0, 0, 0x50, 0, byte(n >> 8), byte(n)} }

	// 4000 glyphs of 36 bytes outgrow short loca offsets.
	const n = 4000
	font, err := unwrapFont(buildWOFF2(t, []woff2TestTable{
		{"head", 0, 54, head},
		{"maxp", 0, 6, maxp(n)},
		{"glyf", 0, 0, transformedGlyf(n)},
		{"loca", 0, 2 * (n + 1), nil},
	}))
	if err != nil {
		t.Fatal(err)
	}
	checkSFNT(t, font)
	if i16(tableDir(font)["head"], 50) != 1 {
		t.Error("loca not long")
	}
	gs := glyphs(t, font)
	g := parseTTGlyph(t, gs[n-1])
	if len(gs) != n || g.bbox != [4]int16{1, 1, 10, 10} || g.xs[9] != 10 || g.ys[9] != 10 {
		t.Errorf("glyph %+v", g)
	}

	for name, tables := range map[string][]woff2TestTable{
		"loca with data": {{"head", 0, 54, head}, {"glyf", 0, 0, transformedGlyf(2)}, {"loca", 0, 6, []byte{0}}},
		"loca size":      {{"head", 0, 54, head}, {"glyf", 0, 0, transformedGlyf(2)}, {"loca", 0, 8, nil}},
		"loca only":      {{"head", 0, 54, head}, {"loca", 0, 6, nil}},
		"one transform":  {{"head", 0, 54, head}, {"glyf", 0, 0, transformedGlyf(2)}, {"loca", 3, 6, make([]byte, 6)}},
		"hmtx transform": {{"head", 0, 54, head}, {"hhea", 0, 36, make([]byte, 36)}, {"hmtx", 1, 4, []byte{3, 0, 1}}},
		"name transform": {{"head", 0, 54, head}, {"name", 1, 4, []byte{0, 0, 0, 0}}},
		"twice":          {{"head", 0, 54, head}, {"head", 0, 54, head}},
	} {
		if _, err := unwrapFont(buildWOFF2(t, tables)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func BenchmarkUnwrapFont(b *testing.B) {
	for _, name := range []string{"notoserif-latin.woff2", "roboto.woff2", "roboto.woff"} {
		data := readWebFont(b, name)
		out, err := unwrapFont(data)
		if err != nil {
			b.Fatal(err)
		}
		b.Run(name, func(b *testing.B) {
			b.SetBytes(int64(len(out)))
			for b.Loop() {
				unwrapFont(data)
			}
		})
	}
}

// Transformed hmtx tables keep either kind of left side bearings, or none:
// the ones they omit are the glyphs' xMin.
func TestReconstructHmtx(t *testing.T) {
	xMins := []int16{10, 20, 30, -40}
	u16s := func(v ...int16) (b []byte) {
		for _, x := range v {
			b = binary.BigEndian.AppendUint16(b, uint16(x))
		}
		return b
	}
	for _, tc := range []struct {
		data, want []byte
	}{
		{slices.Concat([]byte{1}, u16s(100, 200), u16s(3, 4)), u16s(100, 10, 200, 20, 3, 4)},
		{slices.Concat([]byte{2}, u16s(100, 200), u16s(1, 2)), u16s(100, 1, 200, 2, 30, -40)},
		{slices.Concat([]byte{3}, u16s(100, 200)), u16s(100, 10, 200, 20, 30, -40)},
		{slices.Concat([]byte{0}, u16s(100, 200), u16s(1, 2), u16s(3, 4)), nil},
		{slices.Concat([]byte{7}, u16s(100, 200)), nil},
		{slices.Concat([]byte{1}, u16s(100, 200), u16s(3)), nil},
	} {
		var got []byte
		func() {
			defer func() {
				if v := recover(); v != nil {
					if _, ok := v.(webFontError); !ok {
						panic(v)
					}
				}
			}()
			got = reconstructHmtx(tc.data, 2, xMins)
		}()
		if !bytes.Equal(got, tc.want) {
			t.Errorf("%x: %x, want %x", tc.data, got, tc.want)
		}
	}
}
