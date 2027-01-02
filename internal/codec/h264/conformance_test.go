package h264

import (
	"bufio"
	"bytes"
	"cmp"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/adrianliechti/scout/internal/codec"
)

// sum is the MD5 of the part of a frame that is shown, its planes one after
// the other, as ffmpeg's framemd5 has it.
func sum(f *Frame) string {
	h := md5.New()
	for i := range 3 {
		r := f.Crop
		if i > 0 {
			r.Min, r.Max = r.Min.Div(2), r.Max.Div(2)
		}
		for y := r.Min.Y; y < r.Max.Y; y++ {
			if f.Depth > 8 {
				_ = binary.Write(h, binary.LittleEndian, f.Deep[i][y*f.Strides[i]:][r.Min.X:r.Max.X])
			} else {
				h.Write(f.Planes[i][y*f.Strides[i]:][r.Min.X:r.Max.X])
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// decodeAll returns the checksums of a stream's pictures, in the order they
// are shown.
func decodeAll(d *Decoder, data []byte) ([]string, error) {
	type shown struct {
		sequence, order int
		sum             string
	}
	var got []shown
	err := d.Decode(codec.SplitAnnexB(data), func(f *Frame) {
		got = append(got, shown{f.Sequence, f.Order, sum(f)})
	})
	slices.SortStableFunc(got, func(a, b shown) int {
		return cmp.Or(cmp.Compare(a.sequence, b.sequence), cmp.Compare(a.order, b.order))
	})
	var out []string
	for _, g := range got {
		out = append(out, g.sum)
	}
	return out, err
}

func compare(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%d pictures, want %d", len(got), len(want))
	}
	wrong, first := 0, 0
	for i := range min(len(got), len(want)) {
		if got[i] != want[i] {
			if wrong++; wrong == 1 {
				first = i
			}
		}
	}
	if wrong > 0 {
		t.Errorf("%d of %d pictures are wrong, the first is %d", wrong, len(want), first)
	}
}

// The streams of testdata are x264's, and their checksums ffmpeg's: two
// slices a picture, CABAC with weighted and temporal direct prediction,
// the 8x8 transform with scaling matrices, 10 bits, no color, and a live
// stream in small slices without key frames.
func TestStreams(t *testing.T) {
	sums, err := os.ReadFile("testdata/sums.txt")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(sums)) {
		f := strings.Fields(line)
		for _, workers := range []int{1, 3} {
			data, err := os.ReadFile(filepath.Join("testdata", f[0]))
			if err != nil {
				t.Fatal(err)
			}
			t.Run(f[0], func(t *testing.T) {
				got, err := decodeAll(&Decoder{Workers: workers}, data)
				if err != nil {
					t.Error(err)
				}
				compare(t, got, f[1:])
			})
		}
	}
}

// The size, the depth and the tools of a stream may change with its key
// frames.
func TestResize(t *testing.T) {
	sums, err := os.ReadFile("testdata/sums.txt")
	if err != nil {
		t.Fatal(err)
	}
	var stream []byte
	var want []string
	for line := range strings.Lines(string(sums) + string(sums)) {
		f := strings.Fields(line)
		data, err := os.ReadFile(filepath.Join("testdata", f[0]))
		if err != nil {
			t.Fatal(err)
		}
		stream, want = append(stream, data...), append(want, f[1:]...)
	}
	got, err := decodeAll(&Decoder{}, stream)
	if err != nil {
		t.Error(err)
	}
	compare(t, got, want)
}

// TestConformance decodes the streams of a directory whose pictures'
// checksums, from ffmpeg -flags unaligned -f framemd5, are in another: those of the ITU's
// suite (JVT-site/draft_conformance).
func TestConformance(t *testing.T) {
	dir, refs := os.Getenv("SCOUT_H264_STREAMS"), os.Getenv("SCOUT_H264_SUMS")
	if dir == "" {
		t.Skip("without SCOUT_H264_STREAMS and SCOUT_H264_SUMS")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	for _, name := range files {
		t.Run(filepath.Base(name), func(t *testing.T) {
			t.Parallel()
			data, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			ref, err := os.ReadFile(filepath.Join(refs, filepath.Base(name)+".md5"))
			if err != nil {
				t.Skip("no checksums")
			}
			var want []string
			for s := bufio.NewScanner(bytes.NewReader(ref)); s.Scan(); {
				if f := strings.Fields(s.Text()); len(f) > 0 && !strings.HasPrefix(f[0], "#") {
					want = append(want, f[len(f)-1])
				}
			}
			got, err := decodeAll(&Decoder{}, data)
			if _, ok := err.(unsupported); ok {
				t.Skip(err)
			}
			if err != nil {
				t.Errorf("after %d pictures: %v", len(got), err)
			}
			compare(t, got, want)
		})
	}
}
