package font

import (
	"slices"
	"testing"
)

func TestParseSubset(t *testing.T) {
	for _, file := range []string{"roboto.ttf", "robotocff.otf"} {
		data := readWebFont(t, file)
		f, err := Parse(data, "")
		if err != nil {
			t.Fatal(err)
		}
		g := uint16(f.Glyph('a'))
		var tables []sfntTable
		for k, b := range tableDir(data) {
			if k != "cmap" && k != "post" {
				tables = append(tables, sfntTable{sfntTag(k), b})
			}
		}
		subset := buildSFNT(u32(data, 0), tables)
		if _, err := Parse(subset, ""); err == nil {
			t.Fatal("accepted an incomplete web font")
		}
		s, err := ParseSubset(subset, "test")
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		if segs := s.Outline(g); len(segs) == 0 || !slices.Equal(segs, f.Outline(g)) || s.Glyph('a') != 0 {
			t.Errorf("%s: subset did not preserve the original outline for glyph %d", file, g)
		}
	}
}
