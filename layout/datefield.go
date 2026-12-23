package layout

import (
	"image/color"
	"math"
	"strings"
)

// DateText is what a date or time input shows: its fields with the text
// between them, and the button for its picker.
type DateText struct {
	Parts  []DatePart
	Button bool // the button shows (not in a disabled or read-only input)
	// Edit is the box of the text, as wide as there is room for, and Inner
	// that around the fields in it.
	Edit, Inner DateBox
	At          int  // the part with the focus, len(Parts) for the button, -1: none
	All         bool // the text is selected

	// Ratio is the device pixel ratio: Blink scales the padding that it
	// makes room for by it twice.
	Ratio          float64
	Mark, MarkText color.NRGBA // the colors of the field with the focus
}

// DateBox is the look of a part of the text: what pages style by its
// pseudo-elements.
type DateBox struct {
	Padding [4]float64
	Color   color.NRGBA
	BgColor color.NRGBA
}

// DatePart is a field, or the text between two.
type DatePart struct {
	Text string
	DateBox
	// Room are the widest texts of a field, whose widest the input is
	// wide enough for; nil for text between fields.
	Room []string
}

// String is the text of all parts.
func (d *DateText) String() string {
	var sb strings.Builder
	for _, p := range d.Parts {
		sb.WriteString(p.Text)
	}
	return sb.String()
}

// DateField is where a date or time input shows its parts, in its content
// box.
type DateField struct {
	X, W        []float64 // the parts' left edges and widths
	TextW       float64   // the width of what shows of them
	Edit, Inner Rect      // the boxes around them
	Line        Rect      // the parts' text, all of it: its ascent and descent
	Baseline    float64
	Button      Rect // the picker's button
}

// around returns the padding of b on both sides, and above and below.
func (b *DateBox) around() (h, v float64) {
	return b.Padding[Left] + b.Padding[Right], b.Padding[Top] + b.Padding[Bottom]
}

// dateSize is the size of the text of a date or time input that shows d.
func (lc *lctx) dateSize(d *DateText, st *Style) (w, h float64) {
	for i := range d.Parts {
		p := &d.Parts[i]
		pw := lc.measureText(p.Text, st)
		for _, s := range p.Room {
			pw = math.Max(pw, lc.measureText(s, st))
		}
		if p.Room != nil {
			// (Blink reckons with the padding of its own style sheet,
			// whatever the page's and the zoom)
			w += 2 * math.Max(d.Ratio, 1)
		}
		w += pw
	}
	eh, ev := d.Edit.around()
	_, iv := d.Inner.around()
	return math.Ceil(w) + eh, lc.metrics(st).lh + ev + iv
}

// DateField returns where b, a date or time input's box, shows its parts;
// nil for others and in vertical text.
func (b *Box) DateField() *DateField {
	st := b.Style
	if st == nil || st.Date == nil || st.WritingMode != HorizontalTB {
		return nil
	}
	lc := &lctx{}
	d, m, c := st.Date, lc.metrics(st), b.ContentBox()
	field := b.FieldBox()
	f := &DateField{TextW: field.W}
	eh, ev := d.Edit.around()
	ih, iv := d.Inner.around()
	x := 0.0
	for i := range d.Parts {
		p := &d.Parts[i]
		pad, _ := p.around()
		w := math.Ceil(lc.measureText(p.Text, st)*64)/64 + pad // (a LayoutUnit)
		f.X, f.W = append(f.X, x), append(f.W, w)
		x += w
	}
	x0 := field.X - c.X
	left := x0 + d.Edit.Padding[Left]
	if free := f.TextW - eh - ih - x; free > 0 {
		switch st.TextAlign {
		case TextAlignCenter:
			left += free / 2
		case TextAlignRight, TextAlignEnd:
			left += free
		}
	}
	f.Edit = Rect{x0, b.partsTop(c.H, m.lh+ev+iv), f.TextW, m.lh + ev + iv}
	f.Inner = Rect{left, f.Edit.Y + d.Edit.Padding[Top], x + ih, m.lh + iv}
	left += d.Inner.Padding[Left]
	for i := range f.X {
		f.X[i] += left
	}
	above, _ := m.leading()
	f.Baseline = f.Inner.Y + d.Inner.Padding[Top] + above
	f.Line = Rect{left, f.Baseline - m.asc, x, m.asc + m.desc}
	if p := b.Part(PickerIndicator); p != nil {
		f.Button = p.BorderBox()
		f.Button.X, f.Button.Y = f.Button.X-c.X, f.Button.Y-c.Y
	}
	return f
}

// Part returns the box of part i.
func (f *DateField) Part(d *DateText, i int) Rect {
	p := &d.Parts[i].Padding
	return Rect{f.X[i], f.Line.Y - p[Top], f.W[i], f.Line.H + p[Top] + p[Bottom]}
}

// PartAt returns the field at x, y, or -1.
func (f *DateField) PartAt(d *DateText, x, y float64) int {
	for i, p := range d.Parts {
		if r := f.Part(d, i); p.Room != nil && x >= math.Max(f.Edit.X, r.X) && x < math.Min(f.Edit.Right(), r.Right()) && y >= r.Y && y < r.Bottom() {
			return i
		}
	}
	return -1
}
