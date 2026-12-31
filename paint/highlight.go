package paint

import (
	"image"
	"image/color"
	"math"
	"slices"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// Highlight is what a document shows as selected, and its caret. It is
// not changed once painted: a new selection makes a new one.
type Highlight struct {
	// Text has the selected parts of text nodes.
	Text map[*html.Node][]HighlightSpan
	// Tint colors what the images and other replaced elements selected
	// show.
	Tint map[*html.Node]color.NRGBA
	// Caret, if not nil, is the insertion caret.
	Caret *Caret
	// Find, if not nil, is what the user searches the page for.
	Find *Find
}

// HighlightSpan is a selected part of a text fragment (layout.TextSpan),
// its background and, unless Keep, the color of its text.
type HighlightSpan struct {
	layout.TextSpan
	Background, Color color.NRGBA
	Keep              bool // the text keeps its color
}

// Caret is a caret in the box of a node: a text node's fragment Frag
// (Rect is relative to it), or an element without text (Rect is relative
// to its border box).
type Caret struct {
	Node  *html.Node
	Frag  int
	Rect  layout.Rect
	Color color.NRGBA
}

// DefaultHighlight is the background of a selection without ::selection
// styles.
var DefaultHighlight = color.NRGBA{64, 145, 255, 112}

// Span returns the selected part of a text node's fragment, nil if there
// is none.
func (h *Highlight) Span(n *html.Node, frag int) *HighlightSpan {
	if h == nil {
		return nil
	}
	spans := h.Text[n]
	for i := range spans {
		if spans[i].Frag == frag {
			return &spans[i]
		}
	}
	return nil
}

// CaretIn returns the caret if it is in fragment frag of a box of n.
func (h *Highlight) CaretIn(n *html.Node, frag int) *Caret {
	if h == nil || h.Caret == nil || h.Caret.Node != n || h.Caret.Frag != frag {
		return nil
	}
	return h.Caret
}

// Map returns h for other nodes: those node returns.
func (h *Highlight) Map(node func(*html.Node) *html.Node) *Highlight {
	if h == nil {
		return nil
	}
	out := &Highlight{Text: h.Text, Tint: map[*html.Node]color.NRGBA{}, Caret: h.Caret, Find: h.Find}
	for n, c := range h.Tint {
		out.Tint[node(n)] = c
	}
	if h.Caret != nil {
		cp := *h.Caret
		cp.Node = node(cp.Node)
		out.Caret = &cp
	}
	return out
}

func (r relRect) at(x, y float64) layout.Rect {
	return layout.Rect{X: r.X + x, Y: r.Y + y, W: r.W, H: r.H}
}

type relRect layout.Rect

// textItem paints a fragment of a text box, the selected part over the
// selection's background and in its color, and the caret in it.
func (p *painter) textItem(dst *image.RGBA, b *layout.Box, i int) {
	fr := &b.Frags[i]
	h := p.opt.Highlight
	if h == nil {
		p.text(dst, b, fr, nil)
		return
	}
	if sp := h.Span(b.Node, i); sp == nil {
		p.text(dst, b, fr, nil)
	} else {
		r := p.boxRect(b, relRect(sp.Rect).at(fr.X, fr.Y))
		fillRect(dst, r, p.col(sp.Background))
		if sp.Keep {
			p.text(dst, b, fr, nil)
		} else {
			// the text in three parts: before, selected, after
			part := func(x0, y0, x1, y1 int, c *color.NRGBA) {
				if s := image.Rect(x0, y0, x1, y1).Intersect(dst.Rect); x0 < x1 && y0 < y1 && !s.Empty() {
					p.text(dst.SubImage(s).(*image.RGBA), b, fr, c)
				}
			}
			d := dst.Rect
			if fr.Vertical {
				part(d.Min.X, d.Min.Y, d.Max.X, r.Min.Y, nil)
				part(d.Min.X, r.Min.Y, d.Max.X, r.Max.Y, &sp.Color)
				part(d.Min.X, r.Max.Y, d.Max.X, d.Max.Y, nil)
			} else {
				part(d.Min.X, d.Min.Y, r.Min.X, d.Max.Y, nil)
				part(r.Min.X, d.Min.Y, r.Max.X, d.Max.Y, &sp.Color)
				part(r.Max.X, d.Min.Y, d.Max.X, d.Max.Y, nil)
			}
		}
	}
	p.drawMarks(dst, b, i)
	if c := h.CaretIn(b.Node, i); c != nil {
		p.caret(dst, b, c, fr.X, fr.Y)
	}
}

// caret paints a caret, its rectangle relative to (x, y): a pixel at least.
func (p *painter) caret(dst *image.RGBA, b *layout.Box, c *Caret, x, y float64) {
	r := p.boxRect(b, relRect(c.Rect).at(x, y))
	w := int(math.Max(1, math.Round(p.s)))
	if c.Rect.W == 0 {
		r.Max.X = r.Min.X + w
	}
	if c.Rect.H == 0 {
		r.Max.Y = r.Min.Y + w
	}
	fillRect(dst, r, p.col(c.Color))
}

// HighlightAreas returns a function for where the selection and the caret
// of opt paint in a display item of t, without the filters it is in, in
// device pixels (ItemArea).
func HighlightAreas(t *layout.Tree, opt Options) func(it *layout.DisplayItem) image.Rectangle {
	opt.normalize()
	clip := opt.area(t)
	p := &painter{opt: opt, s: opt.Scale, ox: clip.X, oy: clip.Y, tree: t, alpha: 1}
	return func(it *layout.DisplayItem) image.Rectangle {
		b := it.Box
		// (from the item's corner: from an empty Rect it would reach to the
		// page's)
		var r layout.Rect
		switch {
		case b == nil || b.Node == nil:
			return image.Rectangle{}
		case it.Kind == layout.ItemText && it.Frag < len(b.Frags):
			f := &b.Frags[it.Frag]
			r = p.highlightExtent(layout.Rect{X: f.X, Y: f.Y}, b.Node, it.Frag, f.X, f.Y)
		case it.Kind == layout.ItemBox:
			bb := b.BorderBox()
			r = p.highlightExtent(layout.Rect{X: bb.X, Y: bb.Y}, b.Node, it.Frag, bb.X, bb.Y)
		}
		if r.W <= 0 || r.H <= 0 {
			return image.Rectangle{}
		}
		if !it.Xform.IsIdentity() {
			r = it.Xform.Rect(r)
		}
		d := p.boxRect(b, r).Inset(-2)
		if it.Clipped {
			d = d.Intersect(p.boxRect(b, it.Clip).Inset(-1))
		}
		return d
	}
}

// Changed returns the nodes that show other parts selected or marked, or the
// caret otherwise, in h than in old. (One that dims the page and one that
// doesn't differ everywhere: Dims.)
func (h *Highlight) Changed(old *Highlight) map[*html.Node]bool {
	var a, b Highlight
	if old != nil {
		a = *old
	}
	if h != nil {
		b = *h
	}
	out := map[*html.Node]bool{}
	for n, spans := range a.Text {
		if !slices.Equal(spans, b.Text[n]) {
			out[n] = true
		}
	}
	for n := range b.Text {
		if _, ok := a.Text[n]; !ok {
			out[n] = true
		}
	}
	for n, c := range a.Tint {
		if d, ok := b.Tint[n]; !ok || c != d {
			out[n] = true
		}
	}
	for n := range b.Tint {
		if _, ok := a.Tint[n]; !ok {
			out[n] = true
		}
	}
	var fa, fb Find
	if a.Find != nil {
		fa = *a.Find
	}
	if b.Find != nil {
		fb = *b.Find
	}
	for n, marks := range fa.Marks {
		if !slices.Equal(marks, fb.Marks[n]) {
			out[n] = true
		}
	}
	for n := range fb.Marks {
		if _, ok := fa.Marks[n]; !ok {
			out[n] = true
		}
	}
	if a.Caret != b.Caret {
		for _, c := range []*Caret{a.Caret, b.Caret} {
			if c != nil {
				out[c.Node] = true
			}
		}
	}
	return out
}

// highlightExtent grows the area a box's item paints by its selection and
// caret.
func (p *painter) highlightExtent(r layout.Rect, n *html.Node, frag int, x, y float64) layout.Rect {
	h := p.opt.Highlight
	if h == nil {
		return r
	}
	if sp := h.Span(n, frag); sp != nil {
		r = r.Union(relRect(sp.Rect).at(x, y))
	}
	if c := h.CaretIn(n, frag); c != nil {
		k := relRect(c.Rect).at(x, y)
		k.W, k.H = math.Max(k.W, 2), math.Max(k.H, 2)
		r = r.Union(k)
	}
	marks := h.MarksIn(n, frag)
	for i := range marks {
		m, _ := marks[i].shape(x, y, false)
		const o = findPad + findOutline // (whichever way the text goes)
		r = r.Union(layout.Rect{X: m.X - o, Y: m.Y - o, W: m.W + 2*o, H: m.H + 2*o})
	}
	return r
}
