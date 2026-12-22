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
	Clock  bool // the picker is a time's
	Button bool // the button shows (not in a disabled or read-only input)
	At     int  // the part with the focus, len(Parts) for the button, -1: none
	All    bool // the text is selected

	// Ratio is the device pixel ratio: Blink scales the padding that it
	// makes room for by it twice.
	Ratio          float64
	Mark, MarkText color.NRGBA // the colors of the field with the focus
}

// DatePart is a field, or the text between two.
type DatePart struct {
	Text string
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
	Y, H        float64   // the fields' top and height
	Baseline    float64
	Button      Rect // the picker's button
	Icon, Inset float64
}

// The button of Chrome's date and time inputs: an icon with padding, and
// for a time a margin before it.
func dateButton(size, zoom float64, clock bool) (icon, pad, margin float64) {
	if clock {
		return 1.05 * size, 3 * zoom, 8 * zoom
	}
	return size, 2 * zoom, 0
}

// datePad is the padding around a field.
const datePad = 1.0

// dateSize is the size of a date or time input that shows d.
func (lc *lctx) dateSize(d *DateText, st *Style) (w, h float64) {
	m, datePad := lc.metrics(st), datePad*st.zoom()
	for _, p := range d.Parts {
		pw := lc.measureText(p.Text, st)
		for _, s := range p.Room {
			pw = math.Max(pw, lc.measureText(s, st))
		}
		if w += pw; p.Room != nil {
			w += 2 * datePad * math.Max(d.Ratio, 1)
		}
	}
	icon, pad, margin := dateButton(m.size, st.zoom(), d.Clock)
	return math.Ceil(w) + icon + 2*pad + margin, math.Max(m.lh+2*datePad, icon+2*pad)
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
	datePad := datePad * st.zoom()
	icon, pad, margin := dateButton(m.size, st.zoom(), d.Clock)
	f := &DateField{Icon: icon, Inset: pad, TextW: math.Max(0, c.W-icon-2*pad-margin)}
	x := 0.0
	for _, p := range d.Parts {
		w := lc.measureText(p.Text, st)
		if p.Room != nil {
			w += 2 * datePad
		}
		f.X, f.W = append(f.X, x), append(f.W, w)
		x += w
	}
	if free := f.TextW - x; free > 0 {
		switch st.TextAlign {
		case TextAlignCenter:
			free /= 2
		case TextAlignRight, TextAlignEnd:
		default:
			free = 0
		}
		for i := range f.X {
			f.X[i] += free
		}
	}
	line := (c.H-(m.lh+2*datePad))/2 + datePad // the line's top
	f.Baseline = line + (m.lh-(m.asc+m.desc))/2 + m.asc
	f.Y, f.H = f.Baseline-m.asc-datePad, m.asc+m.desc+2*datePad
	f.Button = Rect{X: f.TextW + margin, Y: (c.H - icon - 2*pad) / 2, W: icon + 2*pad, H: icon + 2*pad}
	return f
}

// PartAt returns the field at x, y, or len(d.Parts) for the button, or -1.
func (f *DateField) PartAt(d *DateText, x, y float64) int {
	if b := f.Button; d.Button && x >= b.X && x < b.X+b.W && y >= b.Y && y < b.Y+b.H {
		return len(d.Parts)
	}
	if x < 0 || x >= f.TextW || y < f.Y || y >= f.Y+f.H {
		return -1
	}
	for i, p := range d.Parts {
		if p.Room != nil && x >= f.X[i] && x < f.X[i]+f.W[i] {
			return i
		}
	}
	return -1
}
