package layout

import "strings"

// Chrome makes no box for an inline element that shows nothing itself: the
// rectangles it reports of one are those of the text and boxes in it. They
// differ from the box it would have where these are taller, as a link with
// padding is, or where text and elements are side by side.

// inlineRects returns the rectangles of an inline box: its fragments, or
// what is in it when it has no box of its own.
func (b *Box) inlineRects() []Rect {
	if b.kind == kInline && !b.noStart && !b.noEnd && !b.boxed() { // (one a block splits has a box)
		if out := b.contentRects(nil); len(out) > 0 {
			return out
		}
	}
	out := make([]Rect, 0, len(b.Frags))
	for i := range b.Frags {
		out = append(out, b.Frags[i].Rect)
	}
	return out
}

// contentRects appends the rectangles of what is in an inline box, in tree
// order.
func (b *Box) contentRects(out []Rect) []Rect {
	for _, c := range b.Children {
		switch {
		case c.kind == kRubyCol:
			if len(c.Children) > 0 { // its base
				out = c.Children[0].contentRects(out)
			}
		case c.kind == kInline && !c.noStart && !c.noEnd && !c.boxed():
			n := len(out)
			if out = c.contentRects(out); len(out) > n {
				continue
			}
			fallthrough
		case c.kind == kInline || c.kind == kText:
			for i := range c.Frags {
				f := &c.Frags[i]
				if f.W == 0 && f.Text != "" && strings.Trim(f.Text, " ") == "" && !f.Vertical {
					continue // (spaces removed at the end of a line)
				}
				out = append(out, f.Rect)
				if r, ok := c.HyphenRect(f); ok {
					out = append(out, r)
				}
				if f.Cut != nil { // (as in Chrome: what is shown of it too, and the ellipsis)
					if f.IsCut() && f.Cut.To > f.Cut.From {
						out = append(out, f.shownRect())
					}
					if f.Cut.Mark && c.container != nil {
						if r, ok := c.container.MarkRect(f.Line); ok {
							out = append(out, r)
						}
					}
				}
			}
		case c.kind == kBreak:
			for i := range c.Frags {
				r := c.Frags[i].Rect
				if c.Frags[i].Vertical {
					r.H = 0
				} else {
					r.W = 0
				}
				out = append(out, r)
				if f := &c.Frags[i]; f.Cut != nil && f.Cut.Mark && c.container != nil {
					if r, ok := c.container.MarkRect(f.Line); ok {
						out = append(out, r)
					}
				}
			}
		}
	}
	return out
}

// boxed reports whether an inline box has a box of its own in Chrome: it
// shows something or is where others are positioned, the boxes in it are
// placed unlike its text, or there is nothing in it.
func (b *Box) boxed() bool {
	st := b.Style
	if st.Position != PositionStatic || st.Opacity < 1 || st.Isolated && !st.FixedCB ||
		len(st.Filter) > 0 || len(st.BackdropFilter) > 0 ||
		st.BgColor.A > 0 || len(st.BgLayers) > 0 || st.BorderImage != nil || len(st.BoxShadow) > 0 ||
		st.Outline.Auto || st.Outline.Width > 0 && st.Outline.Style > BorderHidden ||
		b.isRuby() || st.TextSecurity != 0 || st.Border != [4]float64{} || !zeroSides(&st.Padding) || !zeroSides(&st.Margin) || len(st.AnchorNames) > 0 {
		return true
	}
	return b.isBlank() || !b.alike(b)
}

func zeroSides(s *[4]Length) bool {
	for i := range s {
		if l := &s[i]; l.Kind != LengthFixed || l.Px != 0 || l.Pct != 0 || l.Calc != nil || l.Anchor != nil {
			return false
		}
	}
	return true
}

// isBlank reports whether an inline box has nothing but white space that
// collapses and inline boxes like it.
func (b *Box) isBlank() bool {
	for _, c := range b.Children {
		switch c.kind {
		case kText:
			if !c.Style.WhiteSpace.collapsesSpaces() || strings.Trim(c.textString(), " \t\n\r\f") != "" {
				return false
			}
		case kInline:
			if st := c.Style; st.Border != [4]float64{} || !zeroSides(&st.Padding) || !zeroSides(&st.Margin) || !c.isBlank() {
				return false
			}
		default:
			if c.inlineLevel {
				return false
			}
		}
	}
	return true
}

// alike reports whether what is in p, a part of the inline box b, has the
// font height and baseline of b's text.
func (b *Box) alike(p *Box) bool {
	for _, c := range p.Children {
		switch c.kind {
		case kText, kBreak:
			if !sameHeight(b.Style, c.Style) {
				return false
			}
		case kInline:
			if c.Style.VerticalAlign != VABaseline || !zeroSides(&c.Style.Margin) || !sameHeight(b.Style, c.Style) {
				return false
			}
		case kRubyCol:
			if len(c.Children) > 0 && !b.alike(c.Children[0]) {
				return false
			}
		default:
			if c.inlineLevel { // an image, a control, an inline-block
				return false
			}
		}
	}
	return true
}

// sameHeight reports whether the fonts of two styles have the same ascent
// and descent.
func sameHeight(a, b *Style) bool {
	if a == b {
		return true
	}
	fa, _ := a.Font()
	fb, _ := b.Font()
	if fa == fb && a.FontSize == b.FontSize {
		return true
	}
	ma, mb := fa.Metrics(max(a.FontSize, 0)), fb.Metrics(max(b.FontSize, 0))
	return ma.Ascent == mb.Ascent && ma.Descent == mb.Descent
}
