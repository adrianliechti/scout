package font

import (
	"encoding/binary"
	"testing"
)

func TestMacHanFallback(t *testing.T) {
	for _, tc := range []struct {
		lang, family, want string
	}{
		{"zh-Hans", "serif", "pingfang sc"},
		{"ZH-cn", "system-ui", "pingfang sc"},
		{"", "Arial", "pingfang sc"},
		{"en", "sans-serif", "pingfang sc"},
		{"", "serif", ""},
		{"ja", "sans-serif", ""},
		{"ko-KR", "Arial", ""},
		{"zh-Hant-TW", "Arial", ""},
	} {
		if got := macHanFallback([]string{tc.family}, tc.lang); got != tc.want {
			t.Errorf("lang=%q family=%s: got %q, want %q", tc.lang, tc.family, got, tc.want)
		}
	}
}

// The two faces can have different units per em and glyph indices. The
// metric tables here map A and B to glyphs 1 and 2 at 1000 units per em.
func TestSubstituteMetrics(t *testing.T) {
	src, _ := Face(Sans, 400, false)
	src.load()
	orig := src.glyph('A')
	head, hhea := make([]byte, 20), make([]byte, 36)
	binary.BigEndian.PutUint16(head[18:], 1000)
	binary.BigEndian.PutUint16(hhea[4:], 900)
	binary.BigEndian.PutUint16(hhea[6:], 65536-200)
	binary.BigEndian.PutUint16(hhea[34:], 3)
	tables := map[string][]byte{
		"head": head, "hhea": hhea,
		"hmtx": {0, 0, 0, 0, 1, 244, 0, 0, 2, 238, 0, 0},
		"cmap": {
			0, 0, 0, 1, 0, 3, 0, 10, 0, 0, 0, 12,
			0, 12, 0, 0, 0, 0, 0, 28, 0, 0, 0, 0, 0, 0, 0, 1,
			0, 0, 0, 'A', 0, 0, 0, 'B', 0, 0, 0, 1,
		},
		// A single track with a nonzero identifier and +20 units at 14px.
		"trak": {
			0, 1, 0, 0, 0, 0, 0, 12, 0, 0, 0, 0,
			0, 1, 0, 1, 0, 0, 0, 28,
			0, 1, 0, 0, 1, 0, 0, 32,
			0, 14, 0, 0, 0, 20,
		},
	}
	f := src.withPingFangMetrics(tables, "PingFangSC-Regular", 400)
	if f.glyph('A').g != orig.g || f.glyph('A').adv != uint16(f.upem/2) || f.glyph('B').adv != uint16(f.upem*3/4) {
		t.Fatalf("substitute widths or indices: A=%+v B=%+v", f.glyph('A'), f.glyph('B'))
	}
	if f.ascent != 900*(f.upem/1000) || f.descent != 200*(f.upem/1000) || f.tracking(14) != 0.28 {
		t.Errorf("substitute metrics: ascent=%v descent=%v tracking=%v", f.ascent, f.descent, f.tracking(14))
	}
	if src.glyph('A') != orig || src.tracking(14) != 0 || f.glyph('C') != src.glyph('C') {
		t.Fatal("changed original face or an unmapped character")
	}
	for name, b := range tables {
		tables[name] = b[:len(b)-1]
		if src.withPingFangMetrics(tables, "PingFangSC-Regular", 400) != src {
			t.Errorf("accepted truncated %s", name)
		}
		tables[name] = b
	}
	// One weight axis, one region with positive deltas of +50 and
	// +100 for the original font's glyphs 1 and 2. The glyph numbers
	// in the substitute font are unrelated.
	tables["fvar"] = []byte{
		0, 1, 0, 0, 0, 16, 0, 2, 0, 1, 0, 20, 0, 0, 0, 8,
		'w', 'g', 'h', 't', 0, 100, 0, 0, 1, 144, 0, 0, 2, 88, 0, 0, 0, 0, 1, 0,
	}
	tables["HVAR"] = []byte{
		0, 1, 0, 0, 0, 0, 0, 20, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
		0, 1, 0, 0, 0, 12, 0, 1, 0, 0, 0, 22,
		0, 1, 0, 1, 0, 0, 64, 0, 64, 0,
		0, 3, 0, 0, 0, 1, 0, 0, 0, 50, 100,
	}
	for _, weight := range []int{400, 500, 600} {
		face := src.withPingFangMetrics(tables, "var", weight)
		a, b := face.glyph('A'), face.glyph('B')
		if a.g != orig.g || a.adv != uint16((500+float64(weight-400)/4)*face.upem/1000+0.5) || b.adv != uint16((750+float64(weight-400)/2)*face.upem/1000+0.5) {
			t.Errorf("weight %d: A=%+v B=%+v", weight, a, b)
		}
	}

}
