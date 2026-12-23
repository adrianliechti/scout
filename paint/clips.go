package paint

import (
	"image"

	"golang.org/x/image/draw"

	"github.com/adrianliechti/scout/layout"
)

// An item is under a chain of clips (layout.Clipping), each with the
// transform of its box. The upright rectangles among them are one rectangle
// (clipOf); those with rounded corners, or that a transform turns or slants,
// have a shape of their own. The first of these often have the item's own
// transform: they clip it as it is painted, in its coordinates
// (paintClipped); those further out clip what shows of it (clipTo).
//
// What an effect group paints is clipped as a whole by the clips the group
// is under, after its filters: the items in it are clipped by those in the
// group only (painter.outside).

// clipOf returns the rectangle the clips of an item leave it, unless they
// clip nothing.
func (p *painter) clipOf(it *layout.DisplayItem) (r layout.Rect, ok bool) {
	if p.outside == nil {
		return it.Clip, it.Clipped
	}
	for c := it.Clips; c != nil && c != p.outside; c = c.Up {
		if ok {
			r = r.Intersect(c.Bounds)
		} else {
			r, ok = c.Bounds, true
		}
	}
	return r, ok
}

// shaped returns the first clip from c on that has a shape, but for those
// outside the group being painted.
func (p *painter) shaped(c *layout.Clipping) *layout.Clipping {
	if c == nil {
		return nil
	}
	c = c.Shaped
	if c != nil && p.outside != nil && c == p.outside.Shaped {
		return nil
	}
	return c
}

// enter makes the clips an effect group is under those outside, and returns
// the ones that were (to be set again at its end).
func (p *painter) enter(it *layout.DisplayItem) *layout.Clipping {
	o := p.outside
	if it.Clips != nil && !it.Escapes {
		p.outside = it.Clips
	}
	return o
}

// groupClip is clipOf for an effect group as a whole.
func (p *painter) groupClip(it *layout.DisplayItem) (layout.Rect, bool) {
	if it.Escapes {
		return layout.Rect{}, false
	}
	return p.clipOf(it)
}

// outerClips returns the clips with a shape of an item from the first one on
// that has another transform than it.
func (p *painter) outerClips(it *layout.DisplayItem) *layout.Clipping {
	c := p.shaped(it.Clips)
	for c != nil && c.Xform == it.Xform {
		c = p.shaped(c.Up)
	}
	return c
}

// clipCurve returns the rectangle a clip clips to and its radii, in the
// painter's current coordinates, without the clip's transform.
func (p *painter) clipCurve(c *layout.Clipping) (frect, radii) {
	if !c.Round {
		return p.frect(c.Box, c.Rect), radii{}
	}
	bb := c.Box.BorderBox()
	sr := p.frect(c.Box, bb).snap()
	o := frect{float64(sr.Min.X), float64(sr.Min.Y), float64(sr.Max.X), float64(sr.Max.Y)}
	bw := p.borderWidths(c.Box, allSides)
	if c.Box.IsTable() && c.Box.CollapsedBorders() {
		bw = [4]float64{} // (they are clipped too)
	}
	return o.inset(bw[0], bw[1], bw[2], bw[3]),
		p.boxRadii(c.Box.Style, bb.W, bb.H, allSides).shrink(bw[0], bw[1], bw[2], bw[3])
}

// clipShape returns what a clip clips to in device pixels: a rectangle with
// its radii, or (path not nil) a path, if its transform turns or stretches
// it.
func (p *painter) clipShape(c *layout.Clipping) (area frect, rad radii, pa *path) {
	x := c.Xform
	if x.IsIdentity() {
		area, rad = p.clipCurve(c)
		return area, rad, nil
	}
	if k, ok := x.Uniform(); ok {
		// (as item paints under such a transform)
		s, ox, oy := p.s, p.ox, p.oy
		var sx, sy float64
		if c.Box.Fixed() {
			sx, sy = p.opt.ScrollX, p.opt.ScrollY
		}
		p.s, p.ox, p.oy = s*k, (ox-x.E-(1-k)*sx)/k, (oy-x.F-(1-k)*sy)/k
		area, rad = p.clipCurve(c)
		p.s, p.ox, p.oy = s, ox, oy
		return area, rad, nil
	}
	// the curve in CSS px, mapped
	r := c.Rect
	if c.Round {
		bb, bw := c.Box.BorderBox(), c.Box.Border
		if c.Box.IsTable() && c.Box.CollapsedBorders() {
			bw = [4]float64{}
		}
		s := p.s
		p.s = 1
		rad = p.boxRadii(c.Box.Style, bb.W, bb.H, allSides).shrink(bw[layout.Top], bw[layout.Right], bw[layout.Bottom], bw[layout.Left])
		p.s = s
	}
	// (one that clips in one direction only has no end in the other)
	const far = 1e6
	r = r.Intersect(layout.Rect{X: -far, Y: -far, W: 2 * far, H: 2 * far})
	var own path
	own.roundRect(frect{r.X, r.Y, r.Right(), r.Bottom()}, rad, false)
	out := own.mapped(func(px, py float64) (float64, float64) {
		px, py = x.Point(px, py)
		return p.fx(c.Box, px), p.fy(c.Box, py)
	})
	return frect{}, radii{}, &out
}

// clipTo paints into dst clipped to c and the clips around it. ext bounds
// what paint draws. The painter's coordinates are those without a transform.
func (p *painter) clipTo(dst *image.RGBA, ext image.Rectangle, c *layout.Clipping, paint func(dst *image.RGBA)) {
	if up := p.shaped(c.Up); up != nil {
		inner := paint
		paint = func(dst *image.RGBA) { p.clipTo(dst, ext, up, inner) }
	}
	area, rad, pa := p.clipShape(c)
	if pa == nil {
		p.roundClipped(dst, ext, area, rad, paint)
		return
	}
	r := ext.Intersect(dst.Bounds()).Intersect(pathBounds(pa, dst.Bounds()).Inset(-1))
	if r.Empty() {
		return
	}
	m := p.maskPath(r, pa)
	if whole(m) {
		paint(dst.SubImage(r).(*image.RGBA))
		return
	}
	tmp := image.NewRGBA(r)
	paint(tmp)
	draw.DrawMask(dst, r, tmp, r.Min, m, r.Min, draw.Over)
}

// whole reports whether a mask covers all.
func whole(m *image.Alpha) bool {
	for _, v := range m.Pix {
		if v != 255 {
			return false
		}
	}
	return true
}

// clipsMask returns the coverage over r (device pixels) of the clips with a
// shape an effect group is under; nil if they cover all of it.
func (p *painter) clipsMask(it *layout.DisplayItem, r image.Rectangle) *image.Alpha {
	if it.Escapes {
		return nil
	}
	var out *image.Alpha
	for c := p.shaped(it.Clips); c != nil; c = p.shaped(c.Up) {
		area, rad, pa := p.clipShape(c)
		var m *image.Alpha
		switch {
		case pa != nil:
			m = p.maskPath(r, pa)
		case !rad.zero() && touchesCorners(r, area, rad):
			m = p.roundedMask(r, area, rad)
		default:
			continue // (the item's Clip has it)
		}
		if out == nil {
			out = m
		} else {
			mulMask(out, m)
		}
	}
	return out
}
