package browser

import (
	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/paint"
)

// lyStyler is a layout.Drawer: inline <svg>s show the content of their
// <foreignObject>s in boxes.

// Drawn returns the <foreignObject>s an inline <svg> shows. lyState.drawn
// has the <svg>s that have some.
func (s *lyStyler) Drawn(svg *html.Node) []*html.Node {
	c := s.c
	var out []*html.Node
	var walk func(n *html.Node, depth int)
	walk = func(n *html.Node, depth int) {
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type != html.ElementNode || depth > 64 {
				continue
			}
			switch ch.Data {
			case "foreignObject":
				if c.svgDisplayed(ch, svg) {
					out = append(out, ch)
				}
			case "g", "a", "switch", "svg":
				walk(ch, depth+1)
			}
		}
	}
	walk(svg, 0)
	ly := c.lyState()
	if len(out) > 0 {
		if ly.drawn == nil {
			ly.drawn = map[*html.Node]bool{}
		}
		ly.drawn[svg] = true
	} else {
		delete(ly.drawn, svg)
	}
	return out
}

// svgDisplayed tells whether n and the elements it is in, up to the inline
// <svg> root, are displayed.
func (c *Context) svgDisplayed(n, root *html.Node) bool {
	for ; n != nil && n != root; n = n.Parent {
		if c.cssGet(c.cssStyleOf(n, ""), "display") == "none" {
			return false
		}
	}
	return true
}

// svgTextRendered tells whether the text in an element of a drawing, whose
// parent's is, has boxes.
func (c *Context) svgTextRendered(n *html.Node) bool {
	switch n.Data {
	case "title", "desc", "metadata", "style", "script":
		return false
	case "foreignObject":
		return c.lyBox(n) != nil
	}
	p := n.Parent
	return p == nil || p.Namespace != "svg" || p.Data != "switch" || paint.SVGSwitched(p) == n
}

// Place returns where the drawing of an inline <svg> puts them. (Their
// content is laid out zoomed, the drawing is not.)
func (s *lyStyler) Place(svg *html.Node, w, h float64) []layout.Drawn {
	c := s.c
	z := c.zoomOf(svg)
	fs := c.svgImage(svg, w/z, h/z).Foreigns(w/z, h/z)
	out := make([]layout.Drawn, len(fs))
	for i, f := range fs {
		f.To.E *= z
		f.To.F *= z
		out[i] = layout.Drawn{Node: f.Node, W: f.W * z, H: f.H * z, To: f.To, Opacity: f.Opacity, Clips: f.Clips, Over: f.Over}
		if f.Inset != nil {
			for j := range f.Inset {
				f.Inset[j] *= z
			}
			out[i].Inset = f.Inset
		}
	}
	return out
}

// InDrawnClip tests the same SVG clips that apply when the box paints.
func (s *lyStyler) InDrawnClip(b *layout.Box, x, y float64) bool {
	return s.c.svgRefs(b.Node).InClip(b, x, y)
}

// lyDrawnIn returns the inline <svg> whose layout the style of an element
// of its drawing may change: one that shows <foreignObject>s.
func (c *Context) lyDrawnIn(n *html.Node) *html.Node {
	if n.Namespace != "svg" || len(c.ly.drawn) == 0 {
		return nil
	}
	if r := svgRoot(n); r != n && c.ly.drawn[r] {
		return r
	}
	return nil
}
