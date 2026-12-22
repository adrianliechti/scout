package layout

import (
	"math"
	"os"
	"testing"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout/font"
)

// A text field's insertion points split a ligature's advance evenly
// over its characters, and a textarea doesn't wrap inside one.
func TestFieldLigatures(t *testing.T) {
	data, err := os.ReadFile("font/testdata/Roboto-Ligatures.ttf")
	if err != nil {
		t.Fatal(err)
	}
	f, err := font.Parse(data, "")
	if err != nil {
		t.Fatal(err)
	}
	field := func(tag string, text string, width float64) *TextField {
		st := NewStyle()
		st.Face, st.FontSize, st.ControlText = f, 16, text
		return (&lctx{}).textField(&Box{Node: &html.Node{Type: html.ElementNode, Data: tag}, Style: st}, width)
	}
	line := field("input", "difficult", 300).Lines[0]
	// d i [f f i] c u l t: 1155 498 [1748] 1072 1129 498 670 units of 2048
	units := []float64{0, 1155, 1653, 1653 + 1748.0/3, 1653 + 2*1748.0/3, 3401, 4473, 5602, 6100, 6770}
	for off, u := range units {
		if x, want := line.XAt(off), u*16/2048; math.Abs(x-want) > 1e-6 {
			t.Errorf("x of %d: %v, want %v", off, x, want)
		}
	}
	if off := line.OffsetAt(20); off != 4 {
		t.Errorf("offset at 20: %d", off)
	}
	lines := field("textarea", "difficult", 20).Lines
	if len(lines) < 2 || lines[0].Text != "diffi" {
		t.Errorf("textarea lines %+v", lines)
	}
}
