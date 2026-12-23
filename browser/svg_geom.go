package browser

import (
	"math"
	"slices"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/paint"
)

// svgDrawing is an inline <svg> as laid out, for the geometry of its
// elements and hit tests.
type svgDrawing struct {
	gen  int // the layoutGen it is of
	svg  *paint.SVG
	hits *paint.SVG // svg for hit tests, once there was one
	w, h float64
	to   layout.Xform // from its viewport to the document's
}

// svgRoot returns the outermost <svg> an SVG element is in, or the
// outermost element of its tree if that is none.
func svgRoot(n *html.Node) *html.Node {
	for p := n.Parent; p != nil && p.Type == html.ElementNode && p.Namespace == "svg" && !svgOutermost(n); p = p.Parent {
		n = p
	}
	return n
}

// svgDrawingOf returns the drawing of an outermost <svg>, nil if it has no
// box.
func (c *Context) svgDrawingOf(root *html.Node) *svgDrawing {
	b := c.lyBox(root)
	if b == nil || root.Data != "svg" {
		return nil
	}
	gen := c.layoutGen()
	if d := c.svgDrawings[root]; d != nil && d.gen == gen {
		return d
	}
	for n, d := range c.svgDrawings {
		if d.gen != gen {
			delete(c.svgDrawings, n)
		}
	}
	r, z := b.ContentBox(), c.zoomOf(root)
	d := &svgDrawing{gen: gen, svg: c.svgImage(root, r.W/z, r.H/z), w: r.W / z, h: r.H / z}
	d.to = layout.Xform{A: z, D: z, E: r.X, F: r.Y}.Then(b.Xform())
	if !b.Fixed() {
		sx, sy := c.windowScroll()
		d.to.E, d.to.F = d.to.E-sx, d.to.F-sy
	}
	if c.svgDrawings == nil {
		c.svgDrawings = map[*html.Node]*svgDrawing{}
	}
	c.svgDrawings[root] = d
	return d
}

// svgPart returns the geometry of an element of an inline <svg>, and its
// drawing; nil if it isn't in one that has a box.
func (c *Context) svgPart(n *html.Node) (*paint.SVGPart, *svgDrawing) {
	if n.Namespace != "svg" || !c.isConnected(n) {
		return nil, nil
	}
	d := c.svgDrawingOf(svgRoot(n))
	if d == nil {
		return nil, nil
	}
	return d.svg.Part(n, d.w, d.h), d
}

// svgBox returns the bounding box of an element of an inline <svg> in
// viewport coordinates, ok false for one that isn't rendered.
func (c *Context) svgBox(n *html.Node) (r rect, ok bool) {
	p, d := c.svgPart(n)
	if p == nil || !p.Laid || !p.Shown {
		return rect{}, false
	}
	b := d.to.Rect(p.Bounds())
	return rect{b.X, b.Y, b.W, b.H}, true
}

// svgHits returns the elements of a part of the drawing of an inline <svg>
// at a viewport point, topmost first, or only that.
func (c *Context) svgHits(b *layout.Box, x, y float64, part int, first bool) []*html.Node {
	root := b.Node
	d := c.svgDrawingOf(root)
	if d == nil {
		return nil
	}
	if x, y, ok := d.to.Inverse(x, y); ok {
		if (x < 0 || y < 0 || x > d.w || y > d.h) && c.cssGet(c.cssStyleOf(root, ""), "overflow-x") != "visible" {
			return nil
		}
		if d.hits == nil {
			d.hits = c.svgImage(root, d.w, d.h)
			d.hits.Over = b.Over()
		}
		return d.hits.Slice(part).HitTest(x, y, d.w, d.h, first)
	}
	return nil
}

// svgShape returns the geometry of a shape, which it has too where it isn't
// displayed, and a path by its attributes in no document.
func (c *Context) svgShape(n *html.Node) *paint.SVGPart {
	if n.Namespace != "svg" || n.Data != "path" && !c.isConnected(n) {
		return nil
	}
	if p, _ := c.svgPart(n); p != nil {
		return p
	}
	if !c.isConnected(n) {
		return (&paint.SVG{Root: &html.Node{Type: n.Type, Data: n.Data, Namespace: n.Namespace, Attr: slices.DeleteFunc(slices.Clone(n.Attr),
			func(a html.Attribute) bool { return a.Key != "d" })}}).Shape()
	}
	return c.svgImage(svgRoot(n), 300, 150).Part(n, 300, 150)
}

// installSVGGeometry gives svg.js the geometry of elements.
func (c *Context) installSVGGeometry(n *js.Object) {
	vm := c.realm()
	set := func(name string, f func(n *html.Node, call *js.Call) js.Value) {
		_ = n.Set(name, newFn(vm, name, func(call *js.Call) (js.Value, error) {
			e := c.nodeArg(call.Arg(0))
			if e == nil {
				return js.Undefined, nil
			}
			return f(e, call), nil
		}))
	}
	list := func(v ...float64) js.Value {
		out := make([]js.Value, len(v))
		for i, f := range v {
			out[i] = js.Number(float64(float32(f)))
		}
		return vm.NewArray(out...).Value()
	}
	// svgBox(el) is the object bounding box: x, y, width and height
	set("svgBox", func(e *html.Node, _ *js.Call) js.Value {
		p, _ := c.svgPart(e)
		if p == nil {
			return js.Undefined
		}
		r := p.Box()
		return list(r.X, r.Y, r.W, r.H)
	})
	// svgMatrix(el, screen) maps its space to the viewport of the outermost
	// <svg>, or to the page's
	set("svgMatrix", func(e *html.Node, call *js.Call) js.Value {
		p, d := c.svgPart(e)
		if p == nil {
			return js.Undefined
		}
		m := p.Matrix
		if call.Arg(1).Truthy() {
			m = m.Then(d.to)
		}
		return list(m.A, m.B, m.C, m.D, m.E, m.F)
	})
	// svgChars(el) are the characters of a text: 8 numbers each (or for a
	// cluster), the UTF-16 units, position, advance, rotation, ascent,
	// descent, and 1 for a hidden one or 2 for one of right-to-left text
	set("svgChars", func(e *html.Node, _ *js.Call) js.Value {
		var out []float64
		if p, _ := c.svgPart(e); p != nil {
			for _, ch := range p.Chars() {
				kind := 0.0
				if ch.Hidden {
					kind = 1
				} else if ch.Back {
					kind = 2
				}
				out = append(out, float64(ch.Units), ch.X, ch.Y, ch.Advance, ch.Angle, ch.Ascent, ch.Descent, kind)
			}
		}
		return list(out...)
	})
	// svgLength(el) is the length of a shape's path, undefined for an empty
	// one, null for one that has none; svgPointAt(el, distance) a point on it
	set("svgLength", func(e *html.Node, _ *js.Call) js.Value {
		p := c.svgShape(e)
		if p == nil {
			return js.Null
		}
		if l, ok := p.Length(); ok {
			return js.Number(float64(float32(l)))
		}
		return js.Undefined
	})
	set("svgPointAt", func(e *html.Node, call *js.Call) js.Value {
		if p := c.svgShape(e); p != nil {
			if d := toNum(call.Arg(1)); !math.IsNaN(d) {
				if x, y, ok := p.PointAt(d); ok {
					return list(x, y)
				}
			}
		}
		return js.Undefined
	})
	// svgHas(el, x, y, stroke) tells whether a point is in its fill or
	// stroke
	set("svgHas", func(e *html.Node, call *js.Call) js.Value {
		p, _ := c.svgPart(e)
		if p == nil {
			return js.False
		}
		x, y := toNum(call.Arg(1)), toNum(call.Arg(2))
		if call.Arg(3).Truthy() {
			return js.Bool(p.InStroke(x, y))
		}
		return js.Bool(p.InFill(x, y))
	})
}

// svgLaid tells whether an element of an inline <svg> is laid out, so that
// what references it can use it: what it is in is displayed, but for <g>s.
func (c *Context) svgLaid(n *html.Node) bool {
	if !c.isConnected(n) {
		return false
	}
	for p := n; p != nil; {
		if p.Type == html.ElementNode && c.cssGet(c.cssStyleOf(p, ""), "display") == "none" && (p.Namespace != "svg" || p.Data != "g") {
			return false
		}
		var ok bool
		if p, ok = c.renderParent(p); !ok {
			return false
		}
	}
	return true
}

// inSVGLink tells whether a press on n is on an SVG link.
func inSVGLink(n *html.Node) bool {
	for ; n != nil && n.Namespace == "svg"; n = n.Parent {
		if n.Data == "a" && svgHrefOf(n) != "" {
			return true
		}
	}
	return false
}
