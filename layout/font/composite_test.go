package font

import (
	"sync/atomic"
	"testing"
)

func TestComposite(t *testing.T) {
	sans, _ := Face(Sans, 400, false)
	mono, _ := Face(Mono, 400, false)
	serif, _ := Face(Serif, 400, false)
	var loads atomic.Int32
	c := NewComposite([]Part{
		{Font: nil, Ranges: []Range{{'0', '9'}}, Load: func() { loads.Add(1) }}, // not loaded yet
		{Font: mono, Ranges: []Range{{'A', 'Z'}, {' ', ' '}}, Bold: true},
		{Font: serif, Ranges: []Range{{'a', 'm'}}, Oblique: true},
	}, sans, false)
	run := c.NewRun(20)
	for _, tc := range []struct {
		r             rune
		face          *Font
		bold, oblique bool
	}{
		{'A', mono, true, false}, {'a', serif, false, true}, {'z', sans, false, false},
		{'5', sans, false, false}, {' ', mono, true, false}, {0x4e00, sans, false, false},
	} {
		g, _, adv := run.Glyph(tc.r)
		if g.Font != tc.face || g.Bold != tc.bold || g.Oblique != tc.oblique {
			t.Errorf("%q: %s bold %v oblique %v", tc.r, g.Font.Name(), g.Bold, g.Oblique)
		}
		if want := tc.face.Advance(tc.r, 20); adv != want {
			t.Errorf("%q: advance %v, want %v", tc.r, adv, want)
		}
	}
	// the unloaded segment was asked for once, for its digits only
	c.Advance('7', 20)
	if n := loads.Load(); n != 1 {
		t.Errorf("%d loads", n)
	}
	// metrics are the first available font's: the first segment that
	// holds the space
	if got, want := c.Metrics(16), mono.Metrics(16); got != want {
		t.Errorf("metrics %+v, want %+v", got, want)
	}
	// kerning applies between glyphs of one face only: Liberation Sans
	// kerns "AV", here A is mono's and V too, which does not kern
	if k := sans.Kern('A', 'V', 100); k == 0 {
		t.Fatal("no AV kerning in Liberation Sans")
	}
	if got, want := c.Measure("AV", 100), mono.Measure("AV", 100); got != want {
		t.Errorf("AV: %v, want %v", got, want)
	}
	if got, want := c.Measure("Az", 100), mono.Advance('A', 100)+sans.Advance('z', 100); got != want {
		t.Errorf("Az: %v, want %v", got, want)
	}
	// no segment for the space: the fallback's metrics
	d := NewComposite([]Part{{Font: mono, Ranges: []Range{{'A', 'Z'}}}}, serif, false)
	if got, want := d.Metrics(16), serif.Metrics(16); got != want {
		t.Errorf("metrics %+v, want %+v", got, want)
	}
}

// Characters nothing shows need no font: no segment loads after the first
// that takes them, and the system's fonts aren't searched for them.
func TestInvisibleNeedNoFont(t *testing.T) {
	sans, _ := Face(Sans, 400, false)
	mono, _ := Face(Mono, 400, false)
	loads := 0
	c := NewComposite([]Part{
		{Font: mono, Ranges: []Range{{0, 0x10ffff}}},
		{Font: nil, Ranges: []Range{{0, 0x10ffff}}, Load: func() { loads++ }},
	}, sans, false)
	for _, r := range []rune{0xad, 0x200b, 0x200d, 0x200e, 0x200f, 0x202a, 0x2060, 0xfe0f, 0xfeff} {
		if w := c.Advance(r, 20); w != 0 {
			t.Errorf("%U is %v wide", r, w)
		}
		if f := systemFont(r); f != nil {
			t.Errorf("%U: %s", r, f.Name())
		}
	}
	if loads != 0 {
		t.Errorf("%d loads", loads)
	}
}

func BenchmarkMeasureComposite(b *testing.B) {
	sans, _ := Face(Sans, 400, false)
	mono, _ := Face(Mono, 400, false)
	c := NewComposite([]Part{{Font: mono, Ranges: []Range{{0, 0xff}}}, {Font: sans, Ranges: []Range{{0x100, 0x24f}}}}, sans, false)
	const s = "The quick brown fox jumps over the lazy dog. AVATAR To"
	b.SetBytes(int64(len(s)))
	for i := 0; i < b.N; i++ {
		c.Measure(s, 16)
	}
}
