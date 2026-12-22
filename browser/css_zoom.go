package browser

import (
	"math"
	"strconv"

	"github.com/adrianliechti/scout/html"
)

// CSS zoom (css-viewport-1 §4, as Chrome implements it). Computed values
// are lengths of the unzoomed element. Layout works in zoomed ones: every
// length an element has is as many times longer as its effective zoom says
// (lyStyler.zoom), and what scripts read of a layout is divided by it
// again, except the rectangles of getBoundingClientRect and its like.

// cssZoom returns the effective zoom of es: its zoom times that of what it
// inherits from.
func (c *Context) cssZoom(es *cssElemStyle) float64 {
	if es == nil {
		return 1
	}
	es.values()
	if z := es.vals.zoom; z != 0 {
		return z
	}
	z := 1.0
	if v := c.cssGet(es, "zoom"); v != "1" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
			z = f
		}
	}
	if ps := c.cssParentStyle(es); ps != nil {
		z = float64(float32(z) * float32(c.cssZoom(ps))) // (Chrome's precision)
	} else {
		z = float64(float32(z))
	}
	es.vals.zoom = z
	return z
}

// zoomOf returns the effective zoom of an element, 1 for one that is not
// rendered.
func (c *Context) zoomOf(n *html.Node) float64 {
	if n == nil || n.Type != html.ElementNode {
		return 1
	}
	return c.cssZoom(c.cssStyleOf(n, ""))
}

// cssComputeZoom computes the zoom property: a number, 1 for none.
func cssComputeZoom(spec string) string {
	vals := cssTrimWS(cssParseComponents(spec))
	if len(vals) != 1 {
		return "1"
	}
	z := 0.0
	switch v := &vals[0]; {
	case v.isToken(tkNumber):
		z = v.tok.num
	case v.isToken(tkPercentage):
		z = v.tok.num / 100
	case v.fn:
		if cl, ok := cssParseCalc(v); ok && cl.opaque == "" {
			z = cl.terms[""] + cl.terms["%"]/100
		}
	}
	if z <= 0 {
		return "1"
	}
	return cssNum(z)
}

// lineWidth snaps the width of a line (a border, outline or column rule)
// to whole pixels of the device: down, but not to none.
func (c *Context) lineWidth(w float64) float64 {
	r := c.page.profile().DevicePixelRatio
	if r <= 0 {
		r = 1
	}
	switch d := w * r; {
	case d >= 1:
		return math.Floor(d) / r
	case d > 0:
		return 1 / r
	}
	return w
}
