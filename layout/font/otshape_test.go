package font

import (
	"fmt"
	"strings"
	"testing"
)

// dumpShaped formats glyphs as gid:cluster:advance:xoffset:yoffset.
func dumpShaped(gs []shapedGlyph) string {
	var b strings.Builder
	for i, g := range gs {
		if i > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "%d:%d:%d:%d:%d", g.gid, g.cluster, g.xAdv, g.xOff, g.yOff)
	}
	return b.String()
}

// TestShapeEngine shapes Latin text with the default shaper in the
// embedded Liberation Sans, whose GSUB has ligature, single and chaining
// contextual substitutions ('ccmp') and whose GPOS has pair kerning,
// mark-to-base, mark-to-mark and chaining contextual positioning. The
// glyphs, clusters (bytes), advances and offsets are HarfBuzz 15's.
func TestShapeEngine(t *testing.T) {
	latin := &otScript{name: "Latin", tags: []uint32{tag("latn")}}
	f, _ := Face(Sans, 400, false)
	for _, tc := range []struct{ text, want string }{
		{"AVATAR Wave To", "36:0:1214:0:0 57:1:1214:0:0 36:2:1214:0:0 55:3:1099:0:0 36:4:1366:0:0 53:5:1479:0:0 " +
			"3:6:569:0:0 58:7:1857:0:0 68:8:1139:0:0 89:9:1024:0:0 72:10:1139:0:0 3:11:532:0:0 55:12:1024:0:0 82:13:1139:0:0"},
		// mark-to-base, mark-to-mark
		{"q\u0301 x\u0323\u0302", "84:0:1139:0:0 707:0:0:-364:-340 3:3:569:0:0 91:4:1024:0:0 741:4:0:156:0 708:4:0:0:0"},
		// a ccmp ligature (i and diaeresis), a soft-dotted j
		{"i\u0308 j\u0301", "177:0:569:0:0 3:3:569:0:0 77:4:455:0:0 707:4:0:50:40"},
		// composition (a and grave), stacked marks
		{"a\u0300\u0301\u0302", "162:0:1139:0:0 707:0:0:-404:40 708:0:0:0:0"},
		{"P\u0303\u0331", "51:0:1366:0:0 755:0:0:-746:50 709:0:0:0:0"},
		{"n\u0306\u0328y", "81:0:1139:0:0 746:0:0:-289:10 712:0:0:0:0 92:5:1024:0:0"},
		{"Yo\u0302v", "60:0:1366:0:0 182:1:1139:0:0 89:4:1024:0:0"},
	} {
		if got := dumpShaped(f.shape(tc.text, 0, joinCtx{}, latin, otLanguage(""), 0, nil)); got != tc.want {
			t.Errorf("%q:\n got %s\nwant %s", tc.text, got, tc.want)
		}
	}
}

// TestSyllableMachine checks longest-match scanning: the longest match
// wins, the first pattern among equally long ones.
func TestSyllableMachine(t *testing.T) {
	m := newMachine(
		seq(cats(1), star(cats(2))), // 1 2*
		seq(cats(1), cats(2)),       // 1 2, never longer than the first
		seq(opt(cats(3)), plus(cats(4))),
		anyCat(),
	)
	for _, tc := range []struct {
		cs       []uint8
		n, which int
	}{
		{[]uint8{1, 2, 2, 5}, 3, 0},
		{[]uint8{1, 2}, 2, 0},
		{[]uint8{3, 4, 4}, 3, 2},
		{[]uint8{3, 5}, 1, 3},
		{[]uint8{5}, 1, 3},
	} {
		if n, which := m.match(tc.cs); n != tc.n || which != tc.which {
			t.Errorf("%v: %d %d, want %d %d", tc.cs, n, which, tc.n, tc.which)
		}
	}
}

// A font's kern feature can adjust the position and advance even of
// a single glyph. Exercise the normal text path including a space.
func TestSinglePositionKern(t *testing.T) {
	f, err := Parse(embeddedData(t, "LiberationSans-Regular"), "")
	if err != nil {
		t.Fatal(err)
	}
	space, a := f.glyph(' ').g, f.glyph('A').g
	var data []byte
	for _, x := range []uint16{
		1, 0, 10, 30, 44, // GPOS header
		1, 0x6c61, 0x746e, 8, 4, 0, 0, 0xffff, 1, 0, // latn
		1, 0x6b65, 0x726e, 8, 0, 1, 0, // kern
		1, 4, 1, 0, 1, 8, // SinglePos
		1, 10, 5, 15, 30, // xPlacement and xAdvance
		1, 2, space, a,
	} {
		data = append(data, byte(x>>8), byte(x))
	}
	o := f.ot()
	o.gsub = otTable{}
	o.gpos = parseOTTable(data, false, o)
	f.kern = kernTable{}
	for _, disabled := range []bool{false, true} {
		r := f.NewRun(f.upem)
		r.NoKern, r.WordSpacing = disabled, 7
		for _, s := range []string{"A", " "} {
			g, n, _, adv := r.GlyphCluster(s)
			want := f.Advance(rune(s[0]), f.upem)
			if s == " " {
				want += 7
			}
			x := 0.0
			if !disabled {
				x, want = 15, want+30
			}
			if n != 1 || adv != want || g.X != x {
				t.Errorf("%q NoKern=%t: length %d, x %g, advance %g, want 1, %g, %g", s, disabled, n, g.X, adv, x, want)
			}
		}
	}
}
