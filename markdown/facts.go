package markdown

import (
	"math"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// What the layout says about the nodes being converted, read from the
// display list that painting uses: which text a reader can see, whether an
// element's box is block- or inline-level, and where text was painted, so
// that pieces of text that render apart are kept apart.

// shown says how a node is shown on the page.
type shown uint8

const (
	unknown shown = iota // no box: collapsed white space, or what the layout doesn't cover
	// drawn: painted where a reader can see it, or scrolled out of view
	// inside a box of real size (a scroller, a carousel), where they can
	// bring it
	drawn
	// srOnly: text for readers who can't see the page (screen-reader
	// only: a box of a pixel, clipped to nothing) in a part that is drawn
	srOnly
	// hidden: out of sight: off the page (an off-canvas panel, a skip
	// link waiting for focus) or in a box collapsed to nothing (a closed
	// menu or accordion)
	hidden
	invisible // visibility: hidden
)

// place is where a piece of text was painted.
type place struct {
	r    layout.Rect // document px
	size float64     // font size
	ok   bool
	// vertical: text on a vertical line (a vertical writing mode), whose
	// lines run down the page
	vertical bool
}

// textFacts is what the layout says about a text node.
type textFacts struct {
	shown       shown // the best of its fragments
	first, last place // its first and last fragments
}

// facts is the layout of one document as Convert reads it.
type facts struct {
	t    *layout.Tree
	text map[*html.Node]*textFacts
	// elems is how an element's box is shown (the best of its items)
	elems map[*html.Node]shown
	// painted holds the elements with a drawn box of some size, not
	// transparent, or drawn generated content (an icon)
	painted map[*html.Node]bool
}

func newFacts(t *layout.Tree) *facts {
	if t == nil || t.Root == nil {
		return nil
	}
	f := &facts{t: t, text: map[*html.Node]*textFacts{}, elems: map[*html.Node]shown{}, painted: map[*html.Node]bool{}}
	t.UpdateScrollSizes()
	doc := layout.Rect{W: t.Width, H: t.Height}
	items := t.DisplayList()
	// first the elements' boxes, which the text's classification reads
	var opacity []float64
	alpha := 1.0
	for i := range items {
		it := &items[i]
		switch it.Kind {
		case layout.ItemPushOpacity:
			opacity = append(opacity, alpha)
			alpha *= it.Opacity
			continue
		case layout.ItemPopOpacity:
			if len(opacity) > 0 {
				alpha, opacity = opacity[len(opacity)-1], opacity[:len(opacity)-1]
			}
			continue
		case layout.ItemText, layout.ItemBox, layout.ItemInline, layout.ItemReplaced:
		default:
			continue
		}
		b := it.Box
		n := b.Node
		if it.Kind == layout.ItemText {
			if n != nil && n.Type == html.TextNode {
				continue
			}
			// generated content (::before, ::after): its element's
			for p := b; p != nil; p = p.Parent {
				if p.Node != nil {
					n = p.Node
					break
				}
			}
		}
		if n == nil || n.Type != html.ElementNode {
			continue
		}
		r := itemRect(it)
		s := classify(it, r, doc)
		if s == srOnly {
			s = f.srOnly(b, doc) // (clip clips the box itself)
		}
		if old := f.elems[n]; old == unknown || s < old {
			f.elems[n] = s
		}
		if s == drawn && !r.Empty() && alpha > 0.01 {
			f.painted[n] = true
		}
	}
	for i := range items {
		it := &items[i]
		n := it.Box.Node
		if it.Kind != layout.ItemText || n == nil || n.Type != html.TextNode {
			continue
		}
		r := itemRect(it)
		s := classify(it, r, doc)
		if s == srOnly {
			s = f.srOnly(it.Box.Parent, doc)
		}
		tf := f.text[n]
		if tf == nil {
			tf = &textFacts{}
			f.text[n] = tf
		}
		if tf.shown == unknown || s < tf.shown {
			tf.shown = s
		}
		if !r.Empty() {
			p := place{r: r, size: it.Box.Style.FontSize, ok: true, vertical: it.Box.Style.WritingMode.Vertical()}
			if !tf.first.ok {
				tf.first = p
			}
			tf.last = p
		}
	}
	// the contents content-visibility: auto skips are not painted, but
	// laid out where they would be: they are read as drawn there, like
	// content scrolled out of view
	t.Root.Walk(func(b *layout.Box) bool {
		if !b.Skipped() || b.Style.ContentVisibility != layout.CVAuto {
			return true
		}
		b.Walk(func(x *layout.Box) bool {
			n := x.Node
			if n == nil || x == b {
				return true
			}
			if n.Type == html.ElementNode && x.Pseudo == "" {
				if f.elems[n] == unknown {
					f.elems[n] = drawn
				}
				return true
			}
			if !x.IsText() || n.Type != html.TextNode || f.text[n] != nil {
				return true
			}
			tf := &textFacts{shown: drawn}
			for _, fr := range x.Frags {
				if fr.Rect.Empty() {
					continue
				}
				p := place{r: fr.Rect, size: x.Style.FontSize, ok: true, vertical: fr.Vertical}
				if !tf.first.ok {
					tf.first = p
				}
				tf.last = p
			}
			f.text[n] = tf
			return true
		})
		return false
	})
	return f
}

func itemRect(it *layout.DisplayItem) layout.Rect {
	r := it.Rect()
	if !it.Xform.IsIdentity() {
		r = it.Xform.Rect(r)
	}
	return r
}

// classify tells how a display item is shown; srOnly stands for clipped
// away, which facts.srOnly tells apart.
func classify(it *layout.DisplayItem, r, doc layout.Rect) shown {
	st := it.Box.Style
	switch {
	case st.Visibility != layout.Visible:
		return invisible
	case it.Kind == layout.ItemText && st.FontSize < 1:
		return hidden
	}
	if it.Clipped {
		if it.Clip.W < 2 || it.Clip.H < 2 {
			return srOnly
		}
		if r.W > 0 || r.H > 0 {
			if r = r.Intersect(it.Clip); r.W <= 0 || r.H <= 0 {
				return srOnly
			}
		}
	}
	if offPage(r, doc) {
		return hidden // an off-canvas panel and its scroller
	}
	return drawn
}

// offPage reports whether r is out of the document, where no scrolling
// brings it.
func offPage(r, doc layout.Rect) bool {
	return r.Right() <= 0 || r.Bottom() <= 0 || r.X >= doc.W || r.Y >= doc.H
}

// srOnly tells how what is clipped away in from (text's parent, or the
// clipped box) is shown, by the boxes that clip it, nearest first:
//   - screen-reader-only text: a short label in a box of a pixel's width
//     (width: 1px; overflow: hidden, clip: rect(0 0 0 0)) in a part that
//     is drawn;
//   - a box otherwise collapsed to nothing (height: 0; overflow: hidden)
//     is a closed menu, accordion or list: hidden;
//   - a box of real size, smaller than the page and on it (a scroller, a
//     carousel), where the text is scrolled or slid out of view: drawn;
//   - clipped by the page alone (body { overflow-x: hidden }), or in
//     parts off the page, the text is off the page like an off-canvas
//     menu: hidden.
func (f *facts) srOnly(from *layout.Box, doc layout.Rect) shown {
	for p := from; p != nil; p = p.Parent {
		if p.Node == nil || p.Node.Type != html.ElementNode || p.IsInline() {
			continue
		}
		st := p.Style
		clips := st.ClipKind != layout.ClipNone
		if !clips && st.OverflowX == layout.OverflowVisible && st.OverflowY == layout.OverflowVisible {
			continue
		}
		r := p.BorderBox()
		if !clips && r.W >= 2 && r.H >= 2 {
			if r.W >= 0.9*doc.W && r.H >= 0.5*doc.H || offPage(p.Xform().Rect(r), doc) {
				continue // the page's, or a slide or panel out of it
			}
			return drawn
		}
		if r.W > 2 && !clips || len(strings.TrimSpace(textOf(p.Node))) > 200 {
			return hidden
		}
		for q := p.Parent; q != nil; q = q.Parent {
			if q.Node != nil && q.Node.Type == html.ElementNode {
				if s := f.elems[q.Node]; s == unknown || s == drawn {
					return srOnly
				}
				return hidden
			}
		}
		return srOnly
	}
	return hidden
}

// textOf returns the text of n's subtree, up to a little more than 200
// bytes.
func textOf(n *html.Node) string {
	var sb strings.Builder
	var walk func(x *html.Node)
	walk = func(x *html.Node) {
		if sb.Len() > 256 {
			return
		}
		if x.Type == html.TextNode {
			sb.WriteString(x.Data)
			return
		}
		for ch := x.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(n)
	return sb.String()
}

// block reports whether n's box is block-level; laid is false when n has
// no box (display: contents, or no layout), whose tag decides then.
func (f *facts) block(n *html.Node) (block, laid bool) {
	if f == nil {
		return false, false
	}
	b := f.t.Box(n)
	if b == nil {
		return false, false
	}
	if b.Style.Position == layout.PositionAbsolute || b.Style.Position == layout.PositionFixed {
		// out of flow, it breaks no line: its display before the layout
		// blockified it says what it is (a span of screen-reader text,
		// a badge, a dropdown's panel)
		return !b.Style.Display.IsInlineLevel(), true
	}
	return !b.IsInlineLevel(), true
}

// textShown returns how a text node is shown (unknown: it has no box).
func (f *facts) textShown(n *html.Node) shown {
	if f == nil {
		return unknown
	}
	if tf := f.text[n]; tf != nil {
		return tf.shown
	}
	return unknown
}

// elemShown returns how an element's box is shown (unknown: it has none).
func (f *facts) elemShown(n *html.Node) shown {
	if f == nil {
		return unknown
	}
	return f.elems[n]
}

// paintedIn reports whether n or an element in its subtree is drawn with
// some size: the icon of a link whose text is visually hidden.
func (f *facts) paintedIn(n *html.Node) bool {
	if f == nil {
		return false
	}
	if f.painted[n] {
		return true
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type == html.ElementNode && f.paintedIn(ch) {
			return true
		}
	}
	return false
}

// span returns where the text in n's subtree was first and last painted.
func (f *facts) span(n *html.Node) (first, last place) {
	if f == nil {
		return
	}
	var walk func(x *html.Node)
	walk = func(x *html.Node) {
		if x.Type == html.TextNode {
			if tf := f.text[x]; tf != nil && tf.first.ok {
				if !first.ok {
					first = tf.first
				}
				last = tf.last
			}
			return
		}
		for ch := x.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(n)
	return
}

// isRuby reports whether n's box is a ruby container.
func (f *facts) isRuby(n *html.Node) bool {
	if f == nil {
		return false
	}
	b := f.t.Box(n)
	return b != nil && b.Style != nil && b.Style.Display == layout.DisplayRuby && b.IsInline()
}

// boxPlace returns where an element's box (an image) was painted.
func (f *facts) boxPlace(n *html.Node) place {
	if f == nil {
		return place{}
	}
	b := f.t.Box(n)
	if b == nil {
		return place{}
	}
	r := b.BorderBox()
	if r.Empty() {
		return place{}
	}
	return place{r: b.Xform().Rect(r), size: b.Style.FontSize, ok: true, vertical: b.Style.WritingMode.Vertical() && b.IsInline()}
}

// apart reports whether two pieces of text render apart, so that a space
// has to separate them (<span>a</span><span>b</span> with a margin, flex
// items, table cells): unless b continues a's line where a ends (or, right
// to left, ends where a starts) within a fraction of a space.
func apart(a, b place) bool {
	a, b = lineAxes(a, b)
	overlap := math.Min(a.r.Bottom(), b.r.Bottom()) - math.Max(a.r.Y, b.r.Y)
	if overlap < 0.5*math.Min(a.r.H, b.r.H) {
		return true
	}
	near := 0.15 * math.Max(a.size, b.size)
	return math.Abs(b.r.X-a.r.Right()) > near && math.Abs(a.r.X-b.r.Right()) > near
}

// lineAxes returns two places with x along their lines: vertical lines'
// rectangles transposed.
func lineAxes(a, b place) (place, place) {
	if a.vertical && b.vertical {
		a.r = layout.Rect{X: a.r.Y, Y: a.r.X, W: a.r.H, H: a.r.W}
		b.r = layout.Rect{X: b.r.Y, Y: b.r.X, W: b.r.H, H: b.r.W}
	}
	return a, b
}

// sameLine reports whether text painted at b is on the line of text
// painted at a, beside it: blocks side by side.
func sameLine(a, b place) bool {
	a, b = lineAxes(a, b)
	overlap := math.Min(a.r.Bottom(), b.r.Bottom()) - math.Max(a.r.Y, b.r.Y)
	if overlap < 0.5*math.Min(a.r.H, b.r.H) {
		return false
	}
	return b.r.X >= a.r.Right()-1 || b.r.Right() <= a.r.X+1
}
