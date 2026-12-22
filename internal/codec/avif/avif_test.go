package avif

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"image"
	"os"
	"testing"
)

func fixture(t testing.TB, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name + ".avif")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// The synthetic patterns are FFmpeg testsrc and testsrc2, encoded as
// 4:2:0 stills with SVT-AV1; the others are drawn, and encoded with libaom
// or (segments, sequence) SVT-AV1 so that they use the tool of their name.
// Compare the visible planes with the hashes of the raw YUV from an
// independent decoder (dav1d, without film grain).
func TestDecode(t *testing.T) {
	for _, tc := range []struct {
		name               string
		w, h, depth, tiles int
		digest             string
		uses               func(f *frame) bool
	}{
		{"bars", 64, 64, 8, 1, "7fbff74d21945ecc735b88518db84a071a779c499ab408194d7cf7939b02e97f", nil},
		{"pattern", 98, 126, 8, 1, "19dfe0e9aa8cad866e51104be6cae3e4a4eaa0467934d73d07b7c89a9c24b136", nil},
		{"tiled", 320, 256, 8, 4, "18d16513b33ebe9e2d3f372eec13f667cb2214ce2ad6a587abdb56363114b230", nil},
		{"tiled10", 640, 480, 10, 4, "b181677bc3236ea0b64e2fbc4f379f06f327448c1bdafdf17d39c3cfab694db9",
			func(f *frame) bool { return f.qm[0] != 15 }},
		{"copies", 180, 140, 8, 1, "3e51ad9467898c1b41ff981b5566d6bd536a0a8577b9118534689d328f96347d",
			func(f *frame) bool { return f.intrabc && f.subX == 1 }},
		{"copies444", 180, 140, 8, 1, "6721084197fd28d84d4087e29aa194d8023399b2054249abce67257e5bfb7265",
			func(f *frame) bool { return f.intrabc && f.subX == 0 }},
		{"grain", 150, 130, 8, 1, "b44c37cdb6fbe01816c3b8c168f93a5b4c337952d7a19a4960787af07e13e923",
			func(f *frame) bool { return f.seq.grain }},
		{"half", 150, 130, 8, 1, "204a4dd70c010646d02bb978279786dab6af44ff693c4bf4dd72a5d5c1155f03",
			func(f *frame) bool { return f.subX == 1 && f.subY == 0 }},
		{"levels", 150, 130, 8, 1, "8c0e4cdcd9fdedf2b5044d325035cee6e71a16dabd205fe87914d2e7df82911e",
			func(f *frame) bool { return f.deltaQ && f.deltaLF }},
		{"restored", 150, 130, 8, 1, "17a30099ecd4a9352fe6850b4a0e361d4550f1080e97761000b8daf3a6c7795a",
			func(f *frame) bool { return f.restore[0].kind != restoreNone }},
		{"segments", 150, 130, 8, 1, "10ee1ac470706d197086ef99ceb8fd27409fc10dd04174732f230fadc9ce1078",
			func(f *frame) bool { return f.segmented }},
		{"sequence", 150, 130, 10, 1, "97971c3f1d664ba0cd051028b11ac57867eae41aef0a9a71a8fa33d9d91ddb6a",
			func(f *frame) bool { return !f.seq.reduced }},
		{"wide", 150, 130, 8, 1, "d37d96fd19bc5a475346ecb56b25a7081ea30276cc05548435e7e929445db832",
			func(f *frame) bool { return f.subX == 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := fixture(t, tc.name)
			cfg, err := DecodeConfig(data)
			if err != nil || cfg.Width != tc.w || cfg.Height != tc.h {
				t.Fatalf("config = %v, %v", cfg, err)
			}
			img, err := Decode(data)
			if err != nil {
				t.Fatal(err)
			}
			if img.Bounds() != image.Rect(0, 0, tc.w, tc.h) {
				t.Fatalf("bounds = %v", img.Bounds())
			}
			f := parse(data).main.decode()
			if f.depth != tc.depth || f.tiles.next != tc.tiles {
				t.Fatalf("got depth %d, %d tiles", f.depth, f.tiles.next)
			}
			if tc.uses != nil && !tc.uses(f) {
				t.Fatal("doesn't use the tool")
			}
			if got := planesHash(f); got != tc.digest {
				t.Errorf("decoded YUV hash = %s, want %s", got, tc.digest)
			}
		})
	}
}

func planesHash(f *frame) string {
	sum := sha256.New()
	for i := range f.channels() {
		p := f.planes[i]
		sx, sy := f.subsampling(i)
		w, h := (f.width+sx)>>sx, (f.height+sy)>>sy
		row := make([]byte, 0, w*2)
		for j := range h {
			row = row[:0]
			for _, v := range p.pix[j*p.stride : j*p.stride+w] {
				if f.depth == 10 {
					row = binary.LittleEndian.AppendUint16(row, uint16(v))
				} else {
					row = append(row, byte(v))
				}
			}
			sum.Write(row)
		}
	}
	return fmt.Sprintf("%x", sum.Sum(nil))
}

// TestAlpha compares a picture whose colors are multiplied with its alpha
// with one whose are not.
func TestAlpha(t *testing.T) {
	decode := func(name string) *image.NRGBA {
		img, err := Decode(fixture(t, name))
		if err != nil {
			t.Fatal(err)
		}
		return img.(*image.NRGBA)
	}
	plain, multiplied := decode("alpha"), decode("premultiplied")
	diff, n := 0, 0
	for y := range 130 {
		for x := range 150 {
			a, b := plain.NRGBAAt(x, y), multiplied.NRGBAAt(x, y)
			if want := x * 255 / 149; abs(int(a.A)-want) > 6 || abs(int(b.A)-want) > 6 {
				t.Fatalf("alpha at %d, %d: %d and %d, want %d", x, y, a.A, b.A, want)
			}
			if a.A > 128 {
				diff += abs(int(a.R)-int(b.R)) + abs(int(a.G)-int(b.G)) + abs(int(a.B)-int(b.B))
				n += 3
			}
		}
	}
	if diff > 8*n {
		t.Errorf("colors differ by %d on average", diff/n)
	}
}

// TestGrid decodes a grid of four pictures of 64 by 64, cut to 100 by 90.
func TestGrid(t *testing.T) {
	cell := parse(fixture(t, "bars")).main
	const w, h = 100, 90
	be16 := func(v ...int) (b []byte) {
		for _, v := range v {
			b = binary.BigEndian.AppendUint16(b, uint16(v))
		}
		return b
	}
	box := func(kind string, body ...[]byte) []byte {
		b := bytes.Join(body, nil)
		return append(append(binary.BigEndian.AppendUint32(nil, uint32(len(b)+8)), kind...), b...)
	}
	full := func(kind string, body ...[]byte) []byte {
		return box(kind, append([][]byte{{0, 0, 0, 0}}, body...)...)
	}
	size := func(w, h int) []byte {
		return full("ispe", binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(nil, uint32(w)), uint32(h)))
	}
	item := func(id int, kind string) []byte {
		return box("infe", []byte{2, 0, 0, 0}, be16(id, 0), []byte(kind), []byte{0})
	}
	grid := append([]byte{0, 0, 1, 1}, be16(w, h)...)
	config := append([]byte{129, 0, 0, 0}, cell.config...)
	build := func(start int) []byte {
		loc := full("iloc", []byte{0x44, 0}, be16(5))
		at := func(id, off, n int) {
			loc = append(loc, be16(id, 0, 1, 0, off, 0, n)...)
		}
		at(1, start, len(grid))
		for i := range 4 {
			at(2+i, start+len(grid), len(cell.payload))
		}
		binary.BigEndian.PutUint32(loc, uint32(len(loc)))
		assoc := append(be16(0, 5), 0, 1, 1, 1)
		for i := range 4 {
			assoc = append(assoc, 0, byte(2+i), 2, 2, 3)
		}
		meta := full("meta", full("pitm", be16(1)),
			full("iinf", be16(5), item(1, "grid"), item(2, "av01"), item(3, "av01"), item(4, "av01"), item(5, "av01")),
			full("iref", box("dimg", be16(1, 4, 2, 3, 4, 5))),
			box("iprp", box("ipco", size(w, h), size(64, 64), box("av1C", config)), full("ipma", assoc)), loc)
		return append(append(box("ftyp", []byte("avif"), be16(0, 0), []byte("avif")), meta...), box("mdat", grid, cell.payload)...)
	}
	data := build(0)
	data = build(len(data) - len(grid) - len(cell.payload))
	got, err := Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	one, _ := Decode(fixture(t, "bars"))
	if got.Bounds() != image.Rect(0, 0, w, h) {
		t.Fatalf("bounds = %v", got.Bounds())
	}
	for y := range h {
		for x := range w {
			if g, want := got.At(x, y), one.At(x%64, y%64); g != want {
				t.Fatalf("at %d, %d: %v, want %v", x, y, g, want)
			}
		}
	}
}

func TestBadData(t *testing.T) {
	data := fixture(t, "bars")
	for n := 0; n < len(data); n++ {
		if _, err := Decode(data[:n]); err == nil {
			t.Fatalf("decoded prefix of length %d", n)
		}
	}
	for _, tc := range []struct {
		name, box string
		offset    int
		value     uint32
	}{
		{"overflowing extent", "iloc", 18, 0xffffffff},
		{"oversized frame", "ispe", 8, 0xffffffff},
		{"missing primary", "pitm", 4, 0xffff0000},
		{"corrupt tile", "mdat", 20, 0xffffffff},
	} {
		t.Run(tc.name, func(t *testing.T) {
			broken := bytes.Clone(data)
			binary.BigEndian.PutUint32(broken[bytes.Index(broken, []byte(tc.box))+tc.offset:], tc.value)
			if _, err := Decode(broken); err == nil {
				t.Error("invalid file decoded")
			}
		})
	}
}

func FuzzDecode(f *testing.F) {
	f.Add(fixture(f, "bars"))
	f.Add(fixture(f, "pattern"))
	f.Add(fixture(f, "tiled10"))
	f.Add(fixture(f, "copies"))
	f.Add(fixture(f, "restored"))
	f.Add(fixture(f, "segments"))
	f.Add(fixture(f, "sequence"))
	f.Fuzz(func(t *testing.T, data []byte) {
		cfg, err := DecodeConfig(data)
		if err != nil {
			return
		}
		if img, err := Decode(data); err == nil && img.Bounds() != image.Rect(0, 0, cfg.Width, cfg.Height) {
			t.Errorf("inconsistent dimensions: %v, %v", cfg, img.Bounds())
		}
	})
}
