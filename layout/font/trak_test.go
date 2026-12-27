package font

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestSizeTracking(t *testing.T) {
	// Two horizontal tracks. The default gives +32 units at 8px and
	// -32 at 16px. Its neighbors must not leak into the default.
	b := []byte{
		0, 1, 0, 0, 0, 0, 0, 12, 0, 0, 0, 0,
		0, 2, 0, 2, 0, 0, 0, 36,
		255, 255, 0, 0, 1, 0, 0, 44,
		0, 0, 0, 0, 1, 1, 0, 48,
		0, 8, 0, 0, 0, 16, 0, 0,
		0, 1, 0, 1, 0, 32, 255, 224,
	}
	data := embeddedData(t, "LiberationSans-Regular")
	tabs := tableDir(data)
	tabs["trak"] = b
	data = sfntFromTables(u32(data, 0), tabs)
	web, err := Parse(data, "")
	if err != nil {
		t.Fatal(err)
	}
	if web.tracking(16) != 0 {
		t.Fatal("downloaded font acquired platform tracking")
	}
	path := filepath.Join(t.TempDir(), "tracks.ttf")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	f := loadInstalled(path, 0)
	if f == nil {
		t.Fatal("could not load installed font")
	}
	plain, _ := Face(Sans, 400, false)
	for _, tc := range []struct{ size, units float64 }{{6, 32}, {8, 32}, {10, 16}, {12, 0}, {16, -32}, {20, -32}} {
		gap := tc.units * tc.size / f.UnitsPerEm()
		want := plain.Advance('H', tc.size) + gap
		for _, face := range []*Font{f, NewComposite([]Part{{Font: f}}, plain, false)} {
			if w := face.UntrackedAdvance('H', tc.size); w != plain.Advance('H', tc.size) {
				t.Errorf("column width with tracking at %vpx: %v", tc.size, w)
			}
			run := face.NewRun(tc.size)
			g, _, adv := run.Glyph('H')
			if w := face.Advance('H', tc.size); w != want || adv != want || g.X != gap/2 {
				t.Errorf("size %v: advance %v, painted %v at %v, want %v at %v", tc.size, w, adv, g.X, want, gap/2)
			}
			run.LetterSpacing = 1
			if w := run.Next('H'); w != want+1 {
				t.Errorf("size %v: spaced %v, want %v", tc.size, w, want+1)
			}
			if w := face.Measure("HH", tc.size); w != 2*want {
				t.Errorf("size %v: measured %v, want %v", tc.size, w, 2*want)
			}
		}
	}
	for n := range len(b) {
		if readTracking(b[:n]) != nil {
			t.Fatalf("read truncated table (%d bytes)", n)
		}
	}
	binary.BigEndian.PutUint32(b[40:], 8<<16)
	if readTracking(b) != nil {
		t.Fatal("accepted repeated sizes")
	}
}
