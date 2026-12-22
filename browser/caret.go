package browser

import (
	"math"
	"weak"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/layout"
)

// Caret positions from points (CSSOM View): document.caretPositionFromPoint
// and Chrome's document.caretRangeFromPoint.

// caretPos is a DOM position under a viewport point: a text node and an
// offset in its data (UTF-16 units), an element and a child index, or a
// text control and an offset in its value (field).
type caretPos struct {
	node  *html.Node
	off   int
	field bool
	rect  rect // the caret, in viewport coordinates (zero when it has none)
}

// caretAt returns the position nearest viewport point (x, y), as Chrome
// finds it: in a text control under the point, its value; else the
// nearest text of the element under the point; else that element's start.
// There is none outside the viewport.
func (c *Context) caretAt(x, y float64) (caretPos, bool) {
	vw, vh := c.viewport()
	if math.IsNaN(x) || math.IsNaN(y) || x < 0 || y < 0 || x > vw || y > vh {
		return caretPos{}, false
	}
	hits := c.elementsFromPoint(c.doc, x, y, true)
	if len(hits) == 0 {
		return caretPos{}, false
	}
	h := hits[0]
	t := c.layoutTree()
	if b := t.Box(h); b != nil && b.Field != nil && len(b.Field.Lines) > 0 {
		if off, ok := c.fieldOffset(h, MouseInit{X: x, Y: y}); ok {
			i := b.Field.LineAt(off)
			r := b.ContentBox()
			sx, sy := b.ScrollOffset()
			fr := b.FieldRect(b.Field.Lines[i].XAt(off), float64(i)*b.Field.LineHeight, 0, b.Field.LineHeight)
			cr := layout.Rect{X: r.X + fr.X - sx, Y: r.Y + fr.Y - sy, W: fr.W, H: fr.H}
			return caretPos{node: h, off: off, field: true, rect: c.toViewport(b, cr)}, true
		}
	}
	sx, sy := c.windowScroll()
	var best *html.Node
	var bestFrag layout.Frag
	bestDy, bestDx := math.Inf(1), math.Inf(1)
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type == html.ElementNode {
				walk(ch)
				continue
			}
			if ch.Type != html.TextNode {
				continue
			}
			frags, fixed := t.TextFrags(ch)
			px, py := x+sx, y+sy
			if fixed {
				px, py = x, y
			}
			for _, f := range frags {
				dy := math.Max(0, math.Max(f.Y-py, py-(f.Y+f.H)))
				dx := math.Max(0, math.Max(f.X-px, px-(f.X+f.W)))
				if f.Vertical {
					dx, dy = dy, dx // (across the line first: x on a vertical one)
				}
				if dy < bestDy || dy == bestDy && dx < bestDx {
					best, bestFrag, bestDy, bestDx = ch, f, dy, dx
				}
			}
		}
	}
	walk(h)
	if best == nil {
		return caretPos{node: h}, true
	}
	_, fixed := t.TextFrags(best)
	px, py := x+sx, y+sy
	if fixed {
		px, py = x, y
	}
	boff, ok := t.TextOffsetAt(best, px, bestFrag.Y+bestFrag.H/2)
	if bestFrag.Vertical {
		boff, ok = t.TextOffsetAt(best, bestFrag.X+bestFrag.W/2, py)
	}
	if !ok {
		return caretPos{node: h}, true
	}
	p := caretPos{node: best, off: utf16Len(best.Data[:boff])}
	if cr, ok := t.CaretRect(best, boff); ok {
		p.rect = c.toViewport(t.Box(best), cr)
	}
	return p, true
}

// installCaretFromPoint defines Document's caretPositionFromPoint and
// caretRangeFromPoint, and the CaretPosition interface.
func (c *Context) installCaretFromPoint(doc *class) {
	carets := map[weak.Pointer[js.Object]]*caretPos{}
	limit := 64
	cl := c.defineClass("CaretPosition", nil, nil)
	this := func(v js.Value) *caretPos {
		if o, ok := asObj(v); ok {
			if p := carets[weak.Make(o)]; p != nil {
				return p
			}
		}
		c.throwType("Illegal invocation")
		return nil
	}
	cl.getter("offsetNode", func(v js.Value) (js.Value, error) { return c.wrap(this(v).node), nil })
	cl.getter("offset", func(v js.Value) (js.Value, error) { return js.Int(int64(this(v).off)), nil })
	cl.method("getClientRect", func(call *js.Call) (js.Value, error) {
		p := this(call.This())
		if p.field || p.node.Type == html.TextNode {
			return c.domRect(p.rect), nil
		}
		return c.domRect(rect{}), nil
	})
	point := func(call *js.Call, name string) (float64, float64) {
		x, y := toNum(call.Arg(0)), toNum(call.Arg(1))
		if math.IsNaN(x) || math.IsInf(x, 0) || math.IsNaN(y) || math.IsInf(y, 0) {
			c.throwType("Failed to execute '%s' on 'Document': The provided double value is non-finite.", name)
		}
		return x, y
	}
	doc.method("caretPositionFromPoint", func(call *js.Call) (js.Value, error) {
		d := c.thisNode(call.This())
		x, y := point(call, "caretPositionFromPoint")
		if d != c.doc {
			return js.Null, nil
		}
		p, ok := c.caretAt(x, y)
		if !ok {
			return js.Null, nil
		}
		if len(carets) >= limit {
			for k := range carets {
				if k.Value() == nil {
					delete(carets, k)
				}
			}
			limit = 2*len(carets) + 64
		}
		o := cl.instance()
		carets[weak.Make(o)] = &p
		return o.Value(), nil
	})
	doc.method("caretRangeFromPoint", func(call *js.Call) (js.Value, error) {
		d := c.thisNode(call.This())
		x, y := 0.0, 0.0
		if call.Len() > 0 {
			x = toNum(call.Arg(0))
		}
		if call.Len() > 1 {
			y = toNum(call.Arg(1))
		}
		if d != c.doc {
			return js.Null, nil
		}
		p, ok := c.caretAt(x, y)
		if !ok {
			return js.Null, nil
		}
		b := boundary{p.node, p.off}
		if p.field {
			// a text control's value is no DOM: the position before it
			b = boundary{p.node.Parent, nodeIndex(p.node)}
		}
		return c.newRangeObject(&liveRange{start: b, end: b}).Value(), nil
	})
}
