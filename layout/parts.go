package layout

import (
	"math"
	"strings"

	"github.com/adrianliechti/scout/html"
)

// The parts of inputs: the arrows of a number, the button that clears a
// search, the indicator of a picker or of suggestions, and the swatch of a
// color. Pages style them by their pseudo-elements; they are boxes below
// the replaced box of the input, laid out after its text as the items of
// the flex container Chrome has in there, and leave the text less room.

// The pseudo-elements of the parts.
const (
	SpinButton      = "-webkit-inner-spin-button"
	ClearButton     = "-webkit-search-cancel-button"
	PickerIndicator = "-webkit-calendar-picker-indicator"
	SwatchWrapper   = "-webkit-color-swatch-wrapper"
	Swatch          = "-webkit-color-swatch"
)

// InputParts returns the pseudo-elements of the parts of an input in order
// ("" none). A color's swatch is in its wrapper.
func InputParts(n *html.Node) [2]string {
	if !isTag(n, "input") {
		return [2]string{}
	}
	list := ""
	if hasAttr(n, "list") {
		list = PickerIndicator
	}
	switch InputType(n) {
	case "number":
		if list != "" {
			return [2]string{list, SpinButton}
		}
		return [2]string{SpinButton}
	case "search":
		return [2]string{ClearButton, list}
	case "text", "email", "tel", "url":
		return [2]string{list}
	case "date", "month", "week", "time", "datetime-local":
		return [2]string{PickerIndicator}
	case "color":
		return [2]string{SwatchWrapper, Swatch}
	}
	return [2]string{}
}

// InputType returns the type of an input, "text" for an unknown one.
func InputType(n *html.Node) string {
	switch t := strings.ToLower(strings.TrimSpace(attr(n, "type"))); t {
	case "hidden", "search", "tel", "url", "email", "password", "date", "month", "week", "time", "datetime-local",
		"number", "range", "color", "checkbox", "radio", "file", "submit", "image", "reset", "button":
		return t
	}
	return "text"
}

// fillParts adds the boxes of the parts of an input, b.
func (bd *builder) fillParts(b *Box, n *html.Node) {
	in := b
	for i, name := range InputParts(n) {
		if name == "" {
			continue
		}
		if name == Swatch {
			if len(b.Children) == 0 {
				b.pseudoSt[i] = bd.ps.PseudoStyle(n, name)
				continue // (its wrapper is not displayed)
			}
			in = b.Children[0]
		}
		b.pseudoSt[i] = bd.pseudo(in, n, name)
	}
}

// hasParts reports whether b is an input with boxes of its parts.
func (b *Box) hasParts() bool {
	return b.kind == kReplaced && len(b.Children) > 0 && isTag(b.Node, "input")
}

// layoutPart lays out a part in a content box of the width cw. A height of
// its own is not of percents (cbH < 0) but in a color input.
func (lc *lctx) layoutPart(p *Box, cw, cbH, h float64) {
	c := cons{cbW: cw, cbH: cbH, w: -1, h: -1, shrink: true, availW: math.Max(cw, tiny)}
	if h >= 0 && p.Style.AlignSelf == AlignStretch && p.Style.Height.IsAuto() {
		p.edges(cw)
		c.h = p.clampH(math.Max(p.bpV(), h-p.mV()), cbH)
	}
	lc.layout(p, c, nil, 0, 0)
}

// partsSize returns the room the parts of an input take along its line, and
// the height they need.
func (lc *lctx) partsSize(b *Box) (w, h float64) {
	if !b.hasParts() {
		return 0, 0
	}
	for _, p := range b.Children {
		if p.isOutOfFlow() {
			continue
		}
		lc.layoutPart(p, 0, -1, -1)
		w += p.W + p.mH()
		h = math.Max(h, p.H+p.mV())
	}
	return w, h
}

// layoutParts lays out the parts of an input whose content box is cw by ch:
// at its end, on a line as high as the text and they are, in the middle of
// its height. It returns the width left for the text.
func (lc *lctx) layoutParts(b *Box, cw, ch float64) float64 {
	if !b.hasParts() {
		return cw
	}
	x0, y0 := b.Border[Left]+b.Padding[Left], b.Border[Top]+b.Padding[Top]
	if p := b.Children[0]; p.Pseudo == SwatchWrapper {
		lc.layoutPart(p, cw, ch, -1)
		p.x, p.y = x0+p.Margin[Left], y0+p.Margin[Top]
		return cw
	}
	line, used := lc.metrics(b.Style).normal, 0.0
	if b.Style.Date != nil {
		_, line = lc.dateSize(b.Style.Date, b.Style)
	}
	for _, p := range b.Children {
		if !p.isOutOfFlow() {
			lc.layoutPart(p, cw, -1, -1)
			line = math.Max(line, p.H+p.mV())
			used += p.W + p.mH()
		}
	}
	y0 += b.partsTop(ch, line)
	at, text := lc.partsRoom(b, cw, used)
	x0 += at
	at = text // from the start of the line
	for _, p := range b.Children {
		if p.isOutOfFlow() {
			// (alone in the container)
			p.static = staticPos{x: x0, y: y0, set: true, w: cw, h: line, fy: 0.5}
			if p.Style.AlignSelf == AlignStretch {
				p.static.fy = 0
			}
			if b.Style.RTL {
				p.static.fx = 1
			}
			continue
		}
		if p.Style.AlignSelf == AlignStretch && p.Style.Height.IsAuto() {
			lc.layoutPart(p, cw, -1, line)
		}
		x := at + p.Margin[Left]
		if at += p.W + p.mH(); b.Style.RTL {
			x = cw - at + p.Margin[Left]
		}
		free := line - p.H - p.mV()
		switch p.Style.AlignSelf {
		case AlignStretch, AlignStart, AlignSelfStart, AlignBaseline:
			free = 0
		case AlignEnd, AlignSelfEnd, AlignLastBaseline:
		default:
			free /= 2
		}
		p.x, p.y = x0+x, y0+free+p.Margin[Top]
	}
	return text
}

// partsTop returns how far down in the height ch of a control its line is.
func (b *Box) partsTop(ch, line float64) float64 {
	st := b.Style
	if st.Date != nil && (st.Display == DisplayFlex || st.Display == DisplayInlineFlex) && (st.FlexDirection == FlexColumn || st.FlexDirection == FlexColumnReverse) {
		return 0
	}
	if st.Date != nil && (st.Display == DisplayFlex || st.Display == DisplayInlineFlex || st.Display == DisplayGrid || st.Display == DisplayInlineGrid) {
		switch st.AlignItems {
		case AlignStart, AlignSelfStart, AlignBaseline:
			return 0
		case AlignEnd, AlignSelfEnd, AlignLastBaseline:
			return ch - line
		}
	}
	return (ch - line) / 2
}

// partsRoom returns where on the width cw the text of a control and the
// parts after it, used wide, start, and the width of the text. They take
// all of it, but in a date input that is a flex container: there they are
// an item no wider than they need to be.
func (lc *lctx) partsRoom(b *Box, cw, used float64) (at, text float64) {
	st := b.Style
	if st.Date == nil {
		return 0, math.Max(0, cw-used)
	}
	a := AlignStart
	switch st.Display {
	case DisplayFlex, DisplayInlineFlex:
		if st.FlexDirection == FlexColumn || st.FlexDirection == FlexColumnReverse {
			return 0, math.Max(0, cw-used)
		}
		if a = st.JustifyContent; st.FlexDirection == FlexRowReverse {
			switch a {
			case AlignEnd:
				a = AlignStart
			case AlignCenter, AlignSpaceAround, AlignSpaceEvenly, AlignLeft:
			default:
				a = AlignEnd
			}
		}
	case DisplayGrid, DisplayInlineGrid:
		if a = st.JustifyItems; a == AlignNormal || a == AlignStretch || a == AlignAuto {
			return 0, math.Max(0, cw-used)
		}
	default:
		return 0, math.Max(0, cw-used)
	}
	text, _ = lc.dateSize(st.Date, st)
	switch free := cw - used - text; a {
	case AlignCenter, AlignSpaceAround, AlignSpaceEvenly:
		at = free / 2
	case AlignEnd, AlignRight:
		at = free
	}
	return at, text
}

// FieldBox returns where the text of b, an input or a textarea, is: its
// content box without the room of the parts after the text.
func (b *Box) FieldBox() Rect {
	r := b.ContentBox()
	if !b.hasParts() {
		return r
	}
	wm, used := b.Style.WritingMode, 0.0
	for _, p := range b.Children {
		switch {
		case p.isOutOfFlow():
		case wm.Vertical():
			used += p.H + p.mV()
		default:
			used += p.W + p.mH()
		}
	}
	if wm.Vertical() {
		h := math.Max(0, r.H-used)
		if (wm == SidewaysLR) != b.Style.RTL { // (the text starts at the bottom)
			r.Y += r.H - h
		}
		r.H = h
		return r
	}
	at, w := (&lctx{}).partsRoom(b, r.W, used)
	if r.X += at; b.Style.RTL {
		r.X += r.W - w
	}
	r.W = w
	return r
}

// Part returns the box of a part of the input b, nil when it has none.
func (b *Box) Part(name string) *Box {
	if !b.hasParts() {
		return nil
	}
	for _, p := range b.Children {
		if p.Pseudo == name {
			return p
		}
		if name == Swatch {
			for _, q := range p.Children {
				if q.Pseudo == name {
					return q
				}
			}
		}
	}
	return nil
}

// clipsPlaceholder reports whether b is an input that shows a placeholder,
// which does not scroll.
func (b *Box) clipsPlaceholder() bool { return b.Style.ControlPlaceholder && isTag(b.Node, "input") }

// partsOverflow computes the scroll sizes of an input with parts: those of
// its text, where that is longer than its room.
func (b *Box) partsOverflow(sp *spill) {
	for _, p := range b.Children {
		p.overflow(sp)
	}
	pb := b.PaddingBox()
	b.ScrollW, b.ScrollH = pb.W, pb.H
	if f := b.Field; f != nil && !b.clipsPlaceholder() {
		r := b.FieldBox()
		w, h := f.Width, float64(len(f.Lines))*f.LineHeight
		if b.Style.WritingMode.Vertical() {
			w, h = h, w
		}
		b.ScrollW += math.Max(0, w-r.W)
		b.ScrollH += math.Max(0, h-r.H)
	}
}

// PartMarker returns where the triangle of the indicator of an input with
// suggestions is: that of an open disclosure, in the part's first line.
func (b *Box) PartMarker() Rect {
	m := (&lctx{}).metrics(b.Style)
	asc, _ := m.leading()
	d := 0.66 * b.Style.FontSize
	r := b.ContentBox()
	if b.Style.RTL {
		r.X += r.W - d
	}
	return Rect{r.X, r.Y + asc - d, d, d}
}
