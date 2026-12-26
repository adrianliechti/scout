package paint

import (
	"slices"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// The content of a <foreignObject> of an inline <svg> is laid out and
// painted as other HTML, between the shapes before it and those after
// (layout/foreign.go). Where one of these is over it, the drawing is painted
// in slices: SVG.Over says between which.

// SVGForeign is a <foreignObject> a drawing shows.
type SVGForeign struct {
	Node *html.Node
	W, H float64
	// To maps its box, with its corner at the origin, to the viewport.
	To layout.Xform
	// Opacity is that of the elements it is in.
	Opacity float64
	// Inset is how far in from its edges (top, right, bottom, left) the
	// <svg>s it is in and the boxes around <clipPath>s of those elements
	// clip it, nil if there are none.
	Inset *[4]float64
	// Over: something that follows it is over it, for the eye or the
	// pointer.
	Over bool
}

// Foreigns returns the <foreignObject>s of the SVG laid out at w×h CSS px,
// in paint order. (An SVG is for this and hit tests, or for painting.)
func (s *SVG) Foreigns(w, h float64) []SVGForeign {
	s.hits = true
	root := s.scene(w, h)
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []SVGForeign
	type leaf struct {
		r     frect
		after int // how many of out are below it
	}
	var leaves []leaf
	var walk func(n *svgNode, m svgMatrix, opacity float64, view *frect)
	walk = func(n *svgNode, m svgMatrix, opacity float64, view *frect) {
		m = m.mul(n.m)
		if n.foreign {
			b := n.box
			to := m.mul(svgMatrix{1, 0, 0, 1, b.x0, b.y0})
			f := SVGForeign{Node: n.src, W: b.w(), H: b.h(), To: to.xform(), Opacity: opacity}
			if view != nil {
				if in, ok := f.To.Invert(); ok {
					r := in.Rect(layout.Rect{X: view.x0, Y: view.y0, W: view.w(), H: view.h()})
					f.Inset = &[4]float64{r.Y, f.W - r.Right(), f.H - r.Bottom(), r.X}
				}
			}
			out = append(out, f)
			return
		}
		clip := func(r frect) {
			if view != nil {
				r = frect{max(r.x0, view.x0), max(r.y0, view.y0), min(r.x1, view.x1), min(r.y1, view.y1)}
				r.x1, r.y1 = max(r.x0, r.x1), max(r.y0, r.y1)
			}
			view = &r
		}
		if n.view != nil {
			clip(m.box(*n.view))
		}
		if n.fx != nil {
			opacity *= n.fx.opacity
			if c := n.fx.clip; c != nil && c.shape == nil {
				clip(c.bounds(n, m))
			}
		}
		for _, k := range n.kids {
			walk(k, m, opacity, view)
		}
		if len(out) > 0 {
			if r, ok := n.covers(); ok {
				leaves = append(leaves, leaf{m.box(r), len(out)})
			}
		}
	}
	walk(root, svgIdentity, 1, nil)
	for i := range out {
		f := &out[i]
		b := f.To.Rect(layout.Rect{W: f.W, H: f.H})
		for _, l := range leaves {
			if l.after > i && l.r.x0 < b.Right() && l.r.x1 > b.X && l.r.y0 < b.Bottom() && l.r.y1 > b.Y {
				f.Over = true
				break
			}
		}
	}
	return out
}

// bounds returns the box around a <clipPath> of n, whose space m maps to the
// viewport.
func (c *svgClip) bounds(n *svgNode, m svgMatrix) (r frect) {
	cm, ok := c.matrix(n, m)
	if !ok {
		return r
	}
	for i, k := range c.kids {
		b, _ := k.bounds()
		b = cm.mul(k.m).box(b)
		if i == 0 {
			r = b
		} else {
			r = frect{min(r.x0, b.x0), min(r.y0, b.y0), max(r.x1, b.x1), max(r.y1, b.y1)}
		}
	}
	return r
}

// covers returns the box that a shape, text or image paints in or takes the
// pointer in, false for none (and for what only has kids).
func (n *svgNode) covers() (frect, bool) {
	if n.text != nil {
		return n.text.box(0, len(n.text.chars))
	}
	if n.path == nil && n.src.Data != "image" {
		return frect{}, false
	}
	fill, stroke := !n.look.fill.none(), !n.look.stroke.none()
	if n.hit == 0 && !fill && !stroke {
		return frect{}, false
	}
	r, ok := n.bounds()
	if stroke {
		d := n.look.line.width / 2
		r = frect{r.x0 - d, r.y0 - d, r.x1 + d, r.y1 + d}
	}
	return r, ok
}

// Slice returns the image of a part of the drawing: what is painted between
// the element i-1 and the element i of Over.
func (s *SVG) Slice(i int) *SVG {
	if len(s.Over) == 0 || i < 0 || i > len(s.Over) || s.of != nil {
		return s
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.slices == nil {
		s.slices = make([]*SVG, len(s.Over)+1)
	}
	l := s.slices[i]
	if l == nil {
		l = &SVG{Root: s.Root, W: s.W, H: s.H, Props: s.Props, Overflow: s.Overflow, Raster: s.Raster, of: s, slice: i}
		s.slices[i] = l
	}
	if s.Sig != 0 {
		l.Sig, l.SigOf = s.Sig^uint64(i+1)*0x9e3779b97f4a7c15, s.SigOf
	}
	return l
}

// Blank tells whether a slice paints nothing.
func (s *SVG) Blank() bool {
	if s.of == nil || s.Raster != nil {
		return false
	}
	return !s.scene(s.IntrinsicSize()).paints()
}

func (n *svgNode) paints() bool {
	return n.img != nil || n.path != nil && !(n.look.fill.none() && n.look.stroke.none() && len(n.marks) == 0) ||
		n.fx != nil && len(n.fx.filters) > 0 || slices.ContainsFunc(n.kids, (*svgNode).paints)
}

// part returns the part i of a scene, at counting the elements of Over
// passed: nil for none of it.
func (n *svgNode) part(at *int, i int) *svgNode {
	if n.foreign {
		if n.over {
			*at++
		}
		return nil
	}
	if len(n.kids) == 0 || n.path != nil || n.text != nil {
		if *at != i {
			return nil
		}
		return n
	}
	n.bounds() // (its effects are of the whole)
	c := *n
	c.kids = nil
	for _, k := range n.kids {
		if k = k.part(at, i); k != nil {
			c.kids = append(c.kids, k)
		}
	}
	if c.kids == nil {
		return nil
	}
	return &c
}
