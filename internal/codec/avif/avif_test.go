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
// 4:2:0 stills with SVT-AV1. Compare the visible planes with the
// hashes of the raw YUV from an independent decoder (dav1d).
func TestDecode(t *testing.T) {
	for _, tc := range []struct {
		name               string
		w, h, depth, tiles int
		digest             string
	}{
		{"bars", 64, 64, 8, 1, "7fbff74d21945ecc735b88518db84a071a779c499ab408194d7cf7939b02e97f"},
		{"pattern", 98, 126, 8, 1, "19dfe0e9aa8cad866e51104be6cae3e4a4eaa0467934d73d07b7c89a9c24b136"},
		{"tiled", 320, 256, 8, 4, "18d16513b33ebe9e2d3f372eec13f667cb2214ce2ad6a587abdb56363114b230"},
		{"tiled10", 640, 480, 10, 4, "b181677bc3236ea0b64e2fbc4f379f06f327448c1bdafdf17d39c3cfab694db9"},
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
			if tc.name == "tiled10" && f.qm[0] == 15 {
				t.Fatal("expected quantization matrices")
			}
			sum := sha256.New()
			for i := range 3 {
				p := f.planes[i]
				sub := min(1, i)
				row := make([]byte, 0, tc.w*2)
				for j := range tc.h >> sub {
					row = row[:0]
					for _, v := range p.pix[j*p.stride : j*p.stride+(tc.w>>sub)] {
						if f.depth == 10 {
							row = binary.LittleEndian.AppendUint16(row, uint16(v))
						} else {
							row = append(row, byte(v))
						}
					}
					sum.Write(row)
				}
			}
			if got := fmt.Sprintf("%x", sum.Sum(nil)); got != tc.digest {
				t.Errorf("decoded YUV hash = %s, want %s", got, tc.digest)
			}
		})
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
