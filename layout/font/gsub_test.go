package font

import (
	"os"
	"testing"
)

func TestLigatures(t *testing.T) {
	data, err := os.ReadFile("testdata/icons/MaterialIcons-subset.ttf")
	if err != nil {
		t.Fatal(err)
	}
	f, err := Parse(data, "")
	if err != nil {
		t.Fatal(err)
	}
	home := f.Glyph(0xe88a)
	for _, tc := range []struct {
		s    string
		ok   bool
		want uint16
	}{
		{"home", true, uint16(home)}, {"search", true, uint16(f.Glyph(0xe8b6))},
		{"hom", false, 0}, {"homes", false, 0}, {"h", false, 0}, {"xyz", false, 0},
	} {
		g, adv, ok := f.Ligature(tc.s, 24)
		if ok != tc.ok || ok && (g.ID != tc.want || g.Font != f || adv != 24) {
			t.Errorf("%q: %+v %v %v", tc.s, g, adv, ok)
		}
	}
	// a composite asks the face of the first character
	c := NewComposite([]Part{{Font: f}}, faces[Sans][0], false)
	if g, _, ok := c.Ligature("home", 24); !ok || g.Font != f || g.ID != uint16(home) {
		t.Errorf("composite: %+v %v", g, ok)
	}
	// Liberation Sans forms no ligatures
	if _, _, ok := faces[Sans][0].Ligature("fi", 16); ok {
		t.Error("ligature in Liberation Sans")
	}
}
