package layout

import "slices"

// outlined reports whether b has an outline to paint.
func (b *Box) outlined() bool {
	if b.kind == kText || b.kind == kBreak {
		return false
	}
	ol := &b.Style.Outline
	return ol.Style > BorderHidden && ol.Width > 0 && ol.Color.A != 0 && !b.HiddenCell()
}

// OutlineRects returns the rectangles that the outline of b goes around as
// one shape, in its layout coordinates, as in Blink: its border box in each
// column, or the fragments of an inline box and what stands in its lines.
// A focus ring (Outline.Auto) goes around what overflows the box too.
func (b *Box) OutlineRects() []Rect {
	auto := b.Style.Outline.Auto
	var out []Rect
	own := func(b *Box) int {
		n := len(out)
		switch {
		case b.IsInline():
			for i := range b.Frags {
				out = append(out, b.Frags[i].Rect)
			}
		case len(b.Pieces()) > 0:
			out = append(out, b.Pieces()...)
		default:
			out = append(out, b.BorderBox())
		}
		return n
	}
	// (what a focus ring goes around is mostly in the box: only the rest
	// matters)
	var whole []Rect
	var inside func(p *Box)
	inside = func(p *Box) {
		if p.skip {
			return
		}
		for _, ch := range p.Children {
			if ch.kind == kBreak || ch.kind != kText && ch.isOutOfFlow() {
				continue
			}
			inline := ch.IsInline()
			if auto && ch.kind != kInline || !inline && (ch.inlineLevel || ch.isFloat()) {
				n := own(ch)
				keep := out[:n]
				for _, r := range out[n:] {
					if r.W > 0 && r.H > 0 && !coveredBy(r, whole) {
						keep = append(keep, r)
					}
				}
				out = keep
			}
			if inline || auto && !ch.Style.clips() {
				inside(ch)
			}
		}
	}
	if b.IsInline() {
		if auto && b.cont != nil {
			return nil // (in its first piece's)
		}
		own(b)
		out = slices.DeleteFunc(out, func(r Rect) bool { return r.W <= 0 || r.H <= 0 })
		inside(b)
		if auto && b.noEnd {
			b.splitBy(func(ch *Box) {
				if own(ch); ch.IsInline() || !ch.Style.clips() {
					inside(ch)
				}
			})
			out = slices.DeleteFunc(out, func(r Rect) bool { return r.W <= 0 || r.H <= 0 })
		}
		return out
	}
	own(b)
	if auto && !b.Style.clips() {
		whole = slices.Clone(out)
		inside(b)
	}
	return out
}

// splitBy calls f with the blocks that split b, an inline box, and its other
// pieces.
func (b *Box) splitBy(f func(*Box)) {
	x := b
	for x.IsInline() && x.Parent != nil {
		x = x.Parent
	}
	if x.Parent == nil || !x.anonymous {
		return
	}
	var piece func(p *Box) *Box
	piece = func(p *Box) *Box {
		if p.cont == b {
			return p
		}
		if p.anonymous || p.kind == kInline {
			for _, ch := range p.Children {
				if q := piece(ch); q != nil {
					return q
				}
			}
		}
		return nil
	}
	all := x.Parent.Children
	for _, ch := range all[slices.Index(all, x)+1:] {
		p := piece(ch)
		if p == nil {
			f(ch)
			continue
		}
		if f(p); !p.noEnd {
			return
		}
	}
}

// coveredBy reports whether one of rs has r in it.
func coveredBy(r Rect, rs []Rect) bool {
	for _, o := range rs {
		if r.X >= o.X && r.Y >= o.Y && r.X+r.W <= o.X+o.W && r.Y+r.H <= o.Y+o.H {
			return true
		}
	}
	return false
}
