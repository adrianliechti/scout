package browser

import (
	"math"
	"strconv"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// Resizing a box by its corner (the resize property), as Chrome does: a
// drag of the corner sets the width and height of its style attribute.

// resizeMin is the least width and height a drag makes a border box.
const resizeMin = 15

// resizeDrag is the box the primary button resizes.
type resizeDrag struct {
	n    *html.Node
	x, y float64 // where it was pressed, in its layout coordinates
	w, h float64 // its border box then
}

// resizerAt returns the element whose corner is under a viewport point of
// hit, the element there.
func (c *Context) resizerAt(hit *html.Node, x, y float64) *html.Node {
	for n := hit; n != nil; n = c.cssInheritParent(n) {
		b := c.lyBox(n)
		if b == nil || !b.IsScrollContainer() && !isTag(n, "iframe") {
			continue
		}
		if r, _, _, ok := b.Resizer(); ok {
			if x, y, ok := c.inBox(b, x, y); ok && x >= r.X && x < r.Right() && y >= r.Y && y < r.Bottom() {
				return n
			}
		}
		return nil
	}
	return nil
}

// inBox maps a viewport point to b's layout coordinates.
func (c *Context) inBox(b *layout.Box, x, y float64) (float64, float64, bool) {
	if !b.Fixed() {
		sx, sy := c.windowScroll()
		x, y = x+sx, y+sy
	}
	return b.Xform().Inverse(x, y)
}

// PartCursor returns the CSS cursor for a viewport point of n, the element
// there, on the corner that resizes a box or on a part of an input: ""
// elsewhere, where it is the element's own.
func (c *Context) PartCursor(n *html.Node, x, y float64) string {
	if c.mouse.resizing.n != nil {
		n = c.mouse.resizing.n
	} else if at := c.partAt(n, x, y); at.n != nil {
		cur := c.cssGet(c.cssStyleOf(n, at.name), "cursor")
		if cur == "auto" {
			cur = "default"
		}
		return cur
	} else if n = c.resizerAt(n, x, y); n == nil {
		return ""
	}
	b := c.lyBox(n)
	if b == nil {
		return ""
	}
	_, width, height, _ := b.Resizer()
	switch {
	case !height:
		return "ew-resize"
	case !width:
		return "ns-resize"
	case b.ResizerAtLeft():
		return "nesw-resize"
	}
	return "nwse-resize"
}

// pressResizer starts resizing the box whose corner the primary button
// pressed, n (resizerAt).
func (c *Context) pressResizer(n *html.Node, m MouseInit) bool {
	b := c.lyBox(n)
	if b == nil || m.Button != 0 {
		return false
	}
	x, y, ok := c.inBox(b, m.X, m.Y)
	if ok {
		r := b.BorderBox()
		c.mouse.resizing = resizeDrag{n: n, x: x, y: y, w: r.W, h: r.H}
	}
	return ok
}

// resizeTo makes the box that is resized as much larger as the pointer
// moved since it was pressed.
func (c *Context) resizeTo(m MouseInit) {
	d := c.mouse.resizing
	if c.disposed || !c.isConnected(d.n) {
		return
	}
	b := c.lyBox(d.n)
	if b == nil {
		return
	}
	_, width, height, ok := b.Resizer()
	x, y, in := c.inBox(b, m.X, m.Y)
	if !ok || !in {
		return
	}
	dx, dy := x-d.x, y-d.y
	if b.ResizerAtLeft() {
		dx = -dx
	}
	zoom := c.zoomOf(d.n)
	r, inner := b.BorderBox(), b.ContentBox()
	border := c.cssProp(d.n, "box-sizing") == "border-box"
	decl := &cssStyleDecl{c: c, kind: sdInline, n: d.n}
	set := func(prop string, size, content, to float64) {
		size, to = size/zoom, math.Max(to/zoom, resizeMin)
		if to == size {
			return
		}
		if !border {
			to += content/zoom - size
		}
		decl.setProperty(prop, strconv.Itoa(int(math.Round(to)))+"px", "")
	}
	if width {
		set("width", r.W, inner.W, d.w+dx)
	}
	if height {
		set("height", r.H, inner.H, d.h+dy)
	}
}
