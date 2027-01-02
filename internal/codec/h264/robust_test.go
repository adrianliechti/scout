package h264

import (
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/adrianliechti/scout/internal/codec"
)

// Damaged streams must fail, or decode to something, without a panic and
// soon.
func TestDamaged(t *testing.T) {
	files, _ := filepath.Glob("testdata/*.264")
	if dir := os.Getenv("SCOUT_H264_STREAMS"); dir != "" {
		more, _ := filepath.Glob(filepath.Join(dir, "*"))
		files = append(files, more...)
	}
	rnd := rand.New(rand.NewSource(1))
	failed, pictures := 0, 0
	for _, name := range files {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		data = data[:min(len(data), 60000)]
		for range 12 {
			bad := append([]byte(nil), data...)
			for range 1 + rnd.Intn(8) {
				bad[rnd.Intn(len(bad))] = byte(rnd.Intn(256))
			}
			if rnd.Intn(4) == 0 {
				at := rnd.Intn(len(bad))
				bad = append(bad[:at], bad[min(len(bad), at+rnd.Intn(500)):]...)
			}
			d := &Decoder{}
			start := time.Now()
			// Each unit may fail; those after it still must not panic.
			for _, n := range codec.SplitAnnexB(bad) {
				if d.Decode([][]byte{n}, func(*Frame) { pictures++ }) != nil {
					failed++
				}
			}
			if took := time.Since(start); took > 20*time.Second {
				t.Errorf("%s took %v", name, took)
			}
		}
	}
	if len(files) > 0 && (failed == 0 || pictures == 0) {
		t.Errorf("%d units failed, %d pictures decoded", failed, pictures)
	}
}

// A random access point can be followed by a long pause or a stream
// needing fewer references. The old pictures must not stay live.
func TestReleasePictures(t *testing.T) {
	b, err := os.ReadFile("testdata/high.264")
	if err != nil {
		t.Fatal(err)
	}
	nals := codec.SplitAnnexB(b)
	var d Decoder
	ignore := func(*Frame) {}
	if err := d.Decode(nals, ignore); err != nil {
		t.Fatal(err)
	}
	for i, n := range nals {
		if n[0]&31 == 1 { // replay through the first IDR
			if err := d.Decode(nals[:i], ignore); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	if len(d.refs) != 1 {
		t.Fatalf("got %d references after IDR", len(d.refs))
	}
	for _, old := range d.refs[1:cap(d.refs)] {
		if old != nil {
			t.Error("previous reference picture retained")
			break
		}
	}
	if d.parser.colocated != nil {
		t.Error("previous B slice's motion retained")
	}
}

func TestSharedMotion(t *testing.T) {
	var d Decoder
	m := d.newMotion(1)
	m.mv[0][0].x = 42
	d.refs = []*picture{{motion: m}, {motion: m, missing: true}}
	d.slide(2)
	if d.newMotion(1) == m || m.mv[0][0].x != 42 {
		t.Fatal("reused motion still referenced by a gap")
	}
	d.slide(1)
	if d.newMotion(1) != m || m.mv[0][0].x != 0 {
		t.Fatal("motion not cleared for reuse")
	}
}
