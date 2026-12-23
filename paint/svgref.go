package paint

import (
	"image"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// The effects of a box may be SVG elements of the document: a <mask>
// (mask: url(#id)), a <clipPath> or a <filter>. They apply to the box as to
// an SVG element whose bounding box, and origin of user space, is its
// border box (CSS Masking 1 §5, Filter Effects 1 §5).

// svgRef is a box as an SVG element: a node with its bounding box and the
// matrix from its user space to device pixels.
type svgRef struct {
	b *svgBuild
	n *svgNode
	m svgMatrix
	p *svgPainter
}

// svgRef returns the box of an effect group as an SVG element; done, to be
// called after its use, lets the other painters resolve theirs.
func (p *painter) svgRef(it *layout.DisplayItem) (r *svgRef, done func()) {
	b := it.Box
	n := b.Node
	for o := b.Parent; n == nil && o != nil; o = o.Parent {
		n = o.Node // (a pseudo-element's)
	}
	if p.opt.Refs == nil || n == nil {
		return nil, nil
	}
	sv := p.opt.Refs(n)
	if sv == nil {
		return nil, nil
	}
	if p.sh != nil {
		p.sh.svg.Lock()
	}
	sv.prepare()
	z := styleZoom(b.Style)
	bb := b.BorderBox()
	w, h := bb.W/z, bb.H/z
	x := it.Xform
	if x.IsIdentity() {
		x = layout.Xform{A: 1, D: 1}
	}
	ex, ey := x.Point(bb.X, bb.Y)
	k := p.s * z
	r = &svgRef{b: &svgBuild{s: sv, vw: w, vh: h, refs: map[*html.Node]bool{}, n: new(int)},
		n: &svgNode{src: n, m: svgIdentity, box: frect{0, 0, w, h}, hasBox: 1},
		m: svgMatrix{x.A * k, x.B * k, x.C * k, x.D * k, p.fx(b, ex), p.fy(b, ey)}}
	r.p = &svgPainter{px: r.m.scale()}
	return r, func() {
		if p.sh != nil {
			p.sh.svg.Unlock()
		}
	}
}

func refURL(id string) string { return `url("#` + id + `")` }

// maskRef sets the alpha of dst to what the <mask> with an id leaves of a
// box: nothing if there is none.
func (p *painter) maskRef(it *layout.DisplayItem, id string, l *layout.BackgroundLayer, dst *image.RGBA) {
	r, done := p.svgRef(it)
	if r == nil {
		return
	}
	defer done()
	k := r.b.mask(refURL(id))
	if k == nil {
		return
	}
	if l.Luminance {
		k.alpha = false
	}
	for i, a := range r.p.mask(k, r.n, r.m, dst.Rect).Pix {
		dst.Pix[4*i+3] = a
	}
}

// clipRef returns the coverage of the <clipPath> with an id over r, nil if
// there is none.
func (p *painter) clipRef(it *layout.DisplayItem, id string, area image.Rectangle) *image.Alpha {
	r, done := p.svgRef(it)
	if r == nil {
		return nil
	}
	defer done()
	c := r.b.clipPath(r.n.src, refURL(id))
	if c == nil {
		return nil
	}
	return r.p.clipMask(c, r.n, r.m, area)
}

// filterRef returns the <filter> with an id for a box, nil if there is none
// or it has no primitives.
func (p *painter) filterRef(it *layout.DisplayItem, id string) (*svgRef, *svgFilter) {
	r, done := p.svgRef(it)
	if r == nil {
		return nil, nil
	}
	defer done()
	st := svgInitial()
	f := r.b.filterDef(r.b.resource(refURL(id), "filter"), r.n.src, &st)
	if f == nil || len(f.prims) == 0 {
		return nil, nil
	}
	return r, f
}

// filters runs the layer of an effect group's box through filters: mirror
// as applyFilters.
func (p *painter) filters(it *layout.DisplayItem, layer *image.RGBA, ops []layout.FilterOp, mirror bool) *image.RGBA {
	sc, lin := p.fxScale(it)
	for i := 0; i < len(ops); {
		if ops[i].Ref == "" {
			j := i + 1
			for j < len(ops) && ops[j].Ref == "" {
				j++
			}
			applyFilters(layer, ops[i:j], sc, lin, mirror)
			i = j
			continue
		}
		if r, f := p.filterRef(it, ops[i].Ref); f != nil {
			out := r.p.applyFilter(f, layer, r.n, r.m)
			if out == nil {
				out = image.NewRGBA(layer.Rect)
			}
			layer = out
		}
		i++
	}
	return layer
}
