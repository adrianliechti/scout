package layout

import "github.com/adrianliechti/scout/html"

// Geometry of selected text.

// TextSpan is the selected part of a text fragment: its rectangle, as high
// as the line, relative to the fragment's (a box that moves takes it
// along).
type TextSpan struct {
	Frag int // index in the text box's Frags
	Rect Rect
	// End: the selection goes on after the fragment's text.
	End bool
}

// TextSpans returns the spans of bytes [start, end) of a text node's data,
// one for each of its fragments with some of them.
func (t *Tree) TextSpans(n *html.Node, start, end int) []TextSpan {
	b := t.Box(n)
	if b == nil || b.kind != kText || end <= start {
		return nil
	}
	var out []TextSpan
	for i := range b.Frags {
		f := &b.Frags[i]
		if end <= f.Start || start >= f.End {
			continue
		}
		length := f.W
		if f.Vertical {
			length = f.H
		}
		from, to := 0.0, length
		src := n.Data[f.Start:f.End]
		if start > f.Start {
			from = min(t.textWidth(b, src, start-f.Start), length)
		}
		if end < f.End {
			to = min(t.textWidth(b, src, end-f.Start), length)
		}
		to = max(from, to)
		if f.RTL || f.Vertical && b.Style.WritingMode == SidewaysLR {
			from, to = length-to, length-from
		}
		out = append(out, TextSpan{Frag: i, Rect: b.lineSpan(f, from, to), End: end >= f.End})
	}
	return out
}

// lineSpan returns the rectangle of a text fragment's line from from to to
// along it, relative to the fragment.
func (b *Box) lineSpan(f *Frag, from, to float64) Rect {
	r := Rect{X: from, W: to - from, H: f.H}
	if f.Vertical {
		r = Rect{Y: from, W: f.W, H: to - from}
	}
	if c := b.container; c != nil && f.Line < len(c.Lines) {
		ln := &c.Lines[f.Line]
		if f.Vertical {
			r.X, r.W = ln.X-f.X, ln.W
		} else {
			r.Y, r.H = ln.Y-f.Y, ln.H
		}
	}
	return r
}

// Widen makes the span w longer at its end, where the text's direction
// has it: a selected line break.
func (s *TextSpan) Widen(b *Box, w float64) {
	f := &b.Frags[s.Frag]
	back := f.RTL || f.Vertical && b.Style.WritingMode == SidewaysLR
	switch {
	case f.Vertical && back:
		s.Rect.Y -= w
		fallthrough
	case f.Vertical:
		s.Rect.H += w
	case back:
		s.Rect.X -= w
		fallthrough
	default:
		s.Rect.W += w
	}
}

// SpaceWidth returns the width of a space of a text box.
func (t *Tree) SpaceWidth(b *Box) float64 {
	if t.lc == nil {
		t.lc = &lctx{}
	}
	return t.lc.measureText(" ", b.Style)
}

// CaretIn returns the caret before byte off of a text node's data: the
// fragment it is in, and its rectangle relative to the fragment, no width
// along the line. The node has fragments.
func (t *Tree) CaretIn(n *html.Node, off int) (frag int, r Rect) {
	b := t.Box(n)
	frag = len(b.Frags) - 1
	for i := range b.Frags {
		if g := &b.Frags[i]; off >= g.Start && off <= g.End {
			frag = i
			break
		}
	}
	f := &b.Frags[frag]
	length := f.W
	if f.Vertical {
		length = f.H
	}
	off = min(max(off, f.Start), f.End)
	w := min(t.textWidth(b, n.Data[f.Start:f.End], off-f.Start), length)
	if f.RTL || f.Vertical && b.Style.WritingMode == SidewaysLR {
		w = length - w
	}
	if f.Vertical {
		return frag, Rect{Y: w, W: f.W}
	}
	return frag, Rect{X: w, H: f.H}
}

// LineCaret returns a caret at the start of line i of a block without text
// there, relative to its border box.
func (b *Box) LineCaret(i int) Rect {
	bb, r := b.BorderBox(), b.ContentBox()
	f, _ := b.Style.Font()
	m := f.Metrics(b.Style.FontSize)
	h := m.Ascent + m.Descent
	y, lh := r.Y, m.LineHeight
	switch st := b.Style; {
	case st.LineHeight > 0:
		lh = st.LineHeight
	case st.LineHeightNum > 0:
		lh = st.LineHeightNum * st.FontSize
	}
	if i < len(b.Lines) {
		y, lh = b.Lines[i].Y, b.Lines[i].H
	}
	x := r.X
	if b.Style.RTL {
		x += r.W - 1
	}
	if b.Style.TextAlign == TextAlignCenter {
		x = r.X + r.W/2
	}
	return Rect{X: x - bb.X, Y: y + (lh-h)/2 - bb.Y, H: h}
}

// LineOf returns the rectangle of the line a text fragment is on.
func (b *Box) LineOf(f *Frag) Rect {
	r := b.lineSpan(f, 0, f.W)
	if f.Vertical {
		r = b.lineSpan(f, 0, f.H)
	}
	r.X += f.X
	r.Y += f.Y
	return r
}

// Place is where something inline is: the line it is on, and from where to
// where along it, its start first (the right of right-to-left text). It
// has document coordinates, y ones on a vertical line.
type Place struct {
	Block      *Box
	Line       int
	Start, End float64
}

// PlaceOf returns the place of bytes [start, end) of a text node, or of
// an inline-level element.
func (t *Tree) PlaceOf(n *html.Node, start, end int) (Place, bool) {
	b := t.Box(n)
	if b == nil {
		return Place{}, false
	}
	if len(b.Frags) == 0 || b.kind != kText && b.kind != kBreak {
		// an atomic inline: the line its middle is on
		r := b.BorderBox()
		for p := b.Parent; p != nil; p = p.Parent {
			for i, l := range p.Lines {
				vert := p.Style.WritingMode.Vertical()
				if mid := r.Y + r.H/2; !vert && mid >= l.Y && mid <= l.Y+l.H {
					pl := Place{p, i, r.X, r.X + r.W}
					if p.Style.RTL {
						pl.Start, pl.End = pl.End, pl.Start
					}
					return pl, true
				}
				if mid := r.X + r.W/2; vert && mid >= l.X && mid <= l.X+l.W {
					return Place{p, i, r.Y, r.Y + r.H}, true
				}
			}
			if !p.IsInline() {
				break
			}
		}
		return Place{}, false
	}
	i := len(b.Frags) - 1
	for j := range b.Frags {
		if g := &b.Frags[j]; start >= g.Start && (start < g.End || b.kind == kBreak) {
			i = j
			break
		}
	}
	f := &b.Frags[i]
	from, length := f.X, f.W
	if f.Vertical {
		from, length = f.Y, f.H
	}
	at := func(off int) float64 {
		if b.kind == kBreak || off <= f.Start {
			return 0
		}
		return min(t.textWidth(b, n.Data[f.Start:f.End], min(off, f.End)-f.Start), length)
	}
	p := Place{b.container, f.Line, at(start), at(end)}
	if f.RTL || f.Vertical && b.Style.WritingMode == SidewaysLR {
		p.Start, p.End = length-p.Start, length-p.End
	}
	p.Start, p.End = p.Start+from, p.End+from
	return p, p.Block != nil
}

// HasText reports whether the layout shows some of a text node's text.
func (t *Tree) HasText(n *html.Node) bool {
	b := t.Box(n)
	return b != nil && b.kind == kText && len(b.Frags) > 0
}

// Shows reports whether byte off of a text node is on a line.
func (t *Tree) Shows(n *html.Node, off int) bool {
	b := t.Box(n)
	if b == nil {
		return false
	}
	for i := range b.Frags {
		if f := &b.Frags[i]; off >= f.Start && off < f.End {
			return true
		}
	}
	return false
}
