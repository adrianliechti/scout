package font

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"testing"
)

// The ink bounds Chrome's measureText reports for single glyphs of the same
// fonts (loaded as web fonts): actualBoundingBoxLeft, Right, Ascent and
// Descent are -x0, x1, -y0 and y1.
func TestGlyphBoundsChrome(t *testing.T) {
	sans, _ := Face(Sans, 400, false)
	italic, _ := Face(Sans, 400, true)
	serif, _ := Face(Serif, 400, false)
	mono, _ := Face(Mono, 400, false)
	for _, tc := range []struct {
		f    *Font
		r    rune
		size float64
		want [4]float64
	}{
		{sans, 'g', 10, [4]float64{0, -6, 5, 3}},
		{sans, 'g', 48, [4]float64{2, -26, 24, 10}},
		{sans, '_', 10, [4]float64{-1, 1, 6, 2}},
		{sans, 'x', 7.5, [4]float64{0, -4, 4, 0}},
		{italic, 'f', 48, [4]float64{1, -35, 18, 0}},
		{serif, 'f', 16, [4]float64{0, -12, 6, 0}},
		{mono, '—', 16, [4]float64{-1, -5, 10, -3}},
	} {
		x0, y0, x1, y1, ok := tc.f.GlyphBounds(uint16(tc.f.Glyph(tc.r)), tc.size)
		if got := [4]float64{x0, y0, x1, y1}; !ok || got != tc.want {
			t.Errorf("%s %q @%v: bounds %v (ok %v), want %v", tc.f.Name(), tc.r, tc.size, got, ok, tc.want)
		}
	}
	if _, _, _, _, ok := sans.GlyphBounds(uint16(sans.Glyph(' ')), 16); ok {
		t.Error("a space has ink bounds")
	}
}

// Chrome's top and bottom text baselines: the em box split by the OS/2
// typographic ascender and descender, in 1/64 px.
func TestEmBox(t *testing.T) {
	sans, _ := Face(Sans, 400, false)
	if a, d := sans.EmBox(20); a != 15.515625 || d != 4.484375 {
		t.Errorf("Liberation Sans em box at 20px = %v, %v; want 15.515625, 4.484375", a, d)
	}
}

func TestParse(t *testing.T) {
	mono, _ := Face(Mono, 400, false)
	if _, err := Parse([]byte("%!PS-AdobeFont-1.0"), ""); !errors.Is(err, ErrFormat) {
		t.Errorf("Type 1: %v, want ErrFormat", err)
	}
	if _, err := Parse([]byte("wOF2\x00\x01\x00\x00"), ""); err == nil {
		t.Error("a truncated WOFF2 font parsed")
	}
	for name, data := range map[string][]byte{"ttf": mono.data, "woff": encodeWOFF(t, mono.data)} {
		f, err := Parse(data, "")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if f.Name() != "LiberationMono" || f.Bold() || f.Italic() {
			t.Errorf("%s: name %q bold %v italic %v", name, f.Name(), f.Bold(), f.Italic())
		}
		if got, want := f.Measure("Hello, world!", 16), mono.Measure("Hello, world!", 16); got != want {
			t.Errorf("%s: width %v, want %v", name, got, want)
		}
		if got, want := f.Metrics(16), mono.Metrics(16); got.Ascent != want.Ascent || got.Descent != want.Descent {
			t.Errorf("%s: metrics %+v, want %+v", name, got, want)
		}
	}
}

// encodeWOFF wraps an OpenType font in WOFF 1.0, compressing every table.
func encodeWOFF(t *testing.T, otf []byte) []byte {
	t.Helper()
	n := int(u16(otf, 4))
	var head, body bytes.Buffer
	head.Write([]byte("wOFF"))
	head.Write(otf[:4])
	for _, v := range []uint32{0, uint32(n)<<16 | 0, uint32(len(otf)), 1 << 16, 0, 0, 0, 0, 0} {
		_ = binary.Write(&head, binary.BigEndian, v)
	}
	off := 44 + 20*n
	var dir bytes.Buffer
	for i := 0; i < n; i++ {
		rec := otf[12+16*i:]
		data := otf[u32(rec, 8) : u32(rec, 8)+u32(rec, 12)]
		var z bytes.Buffer
		zw := zlib.NewWriter(&z)
		_, _ = zw.Write(data)
		_ = zw.Close()
		comp := z.Bytes()
		if len(comp) >= len(data) {
			comp = data
		}
		dir.Write(rec[:4])
		for _, v := range []uint32{uint32(off + body.Len()), uint32(len(comp)), uint32(len(data)), u32(rec, 4)} {
			_ = binary.Write(&dir, binary.BigEndian, v)
		}
		body.Write(comp)
		for body.Len()%4 != 0 {
			body.WriteByte(0)
		}
	}
	out := append(head.Bytes(), dir.Bytes()...)
	out = append(out, body.Bytes()...)
	binary.BigEndian.PutUint32(out[8:], uint32(len(out)))
	return out
}
