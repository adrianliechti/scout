package paint

import (
	"image"
	"image/color"

	"github.com/adrianliechti/scout/layout"
)

// Masks (CSS Masking 1 §7): the mask layers of a box are images placed as
// its background images are. Each gives a mask, by its alpha or its
// luminance; from the bottom to the top each is combined with the ones
// below it by its operator (mask-composite), within the layer's clip (as
// Chrome does: outside it, the ones below are left as they are).

// solidMask is an image that masks nothing.
var solidMask = &layout.Gradient{Stops: []layout.GradientStop{{Color: color.NRGBA{A: 255}, Pos: 0}}}

// maskOf returns the mask of mask layers over r. images draws some of them
// (one over the other) into an image. A layer whose image is missing counts
// as if it weren't there, but masks all if it is the only one.
func (p *painter) maskOf(r image.Rectangle, layers []layout.BackgroundLayer, images func(m *image.RGBA, ls []layout.BackgroundLayer)) *image.Alpha {
	out := image.NewAlpha(r)
	im := image.NewRGBA(r)
	plain := true // their alpha is that of one image over the other
	for i := range layers {
		plain = plain && (layers[i].Composite == layout.MaskAdd || i == len(layers)-1) && !layers[i].Luminance && layers[i].Ref == ""
	}
	if plain {
		images(im, layers)
		for i := range out.Pix {
			out.Pix[i] = im.Pix[4*i+3]
		}
		return out
	}
	for k := len(layers) - 1; k >= 0; k-- {
		l := &layers[k]
		if l.URL != "" && (p.opt.URLImage == nil || p.opt.URLImage(l.URL) == nil) {
			continue
		}
		if k < len(layers)-1 {
			clear(im.Pix)
		}
		images(im, layers[k:k+1])
		var clip *image.RGBA
		if k < len(layers)-1 && l.Clip != layout.AreaNone && (l.Composite == layout.MaskSubtract || l.Composite == layout.MaskIntersect) {
			clip = image.NewRGBA(r)
			images(clip, []layout.BackgroundLayer{{Gradient: solidMask, Clip: l.Clip, Origin: l.Clip}})
		}
		for i := range out.Pix {
			px := im.Pix[4*i : 4*i+4 : 4*i+4]
			s := uint32(px[3])
			if l.Luminance && l.Ref == "" { // (of the premultiplied color)
				s = (uint32(px[0])*13933 + uint32(px[1])*46871 + uint32(px[2])*4732 + 1<<15) >> 16
			}
			d := uint32(out.Pix[i])
			c := uint32(255) // of the clip
			if clip != nil {
				c = uint32(clip.Pix[4*i+3])
			}
			switch {
			case k == len(layers)-1: // (nothing below)
			case l.Composite == layout.MaskSubtract:
				s = div255(s*(255-d) + d*(255-c))
			case l.Composite == layout.MaskIntersect:
				s = div255((min(s, c) + 255 - c) * d)
			case l.Composite == layout.MaskExclude:
				s = div255(s*(255-d) + d*(255-s))
			default:
				s += div255(d * (255 - s))
			}
			out.Pix[i] = uint8(min(s, 255))
		}
	}
	return out
}

// mask returns the mask of an effect group's box over r (device pixels),
// under the box's transform.
func (p *painter) mask(it *layout.DisplayItem, r image.Rectangle) *image.Alpha {
	if m := p.verticalMask(it, r); m != nil {
		return m
	}
	run := []layout.DisplayItem{{Kind: layout.ItemMask, Box: it.Box, Xform: it.Xform}}
	dst, alpha, ls := p.dst, p.alpha, p.maskLayers
	p.alpha = 1
	m := p.maskOf(r, it.Box.Style.MaskLayers, func(m *image.RGBA, layers []layout.BackgroundLayer) {
		p.dst, p.maskLayers = m, layers
		if id := layers[0].Ref; id != "" {
			p.maskRef(it, id, &layers[0], m)
		} else if simpleXform(it.Xform) {
			p.item(&run[0])
		} else {
			p.layer(run)
		}
	})
	p.dst, p.alpha, p.maskLayers = dst, alpha, ls
	return m
}

// For a vertical fade over a scrollport, every pixel in a row has the
// same alpha. Paint one column of the gradient at the full box's scale
// instead of allocating a color image for the box and another per tile.
func (p *painter) verticalMask(it *layout.DisplayItem, r image.Rectangle) *image.Alpha {
	b := it.Box
	if len(b.Style.MaskLayers) != 1 || !it.Xform.IsIdentity() || b.IsInline() || len(b.Pieces()) != 0 {
		return nil
	}
	l := &b.Style.MaskLayers[0]
	g := l.Gradient
	if g == nil || g.Radial || g.Conic || g.ToX != 0 || g.Angle != 0 && g.Angle != 180 ||
		l.Luminance || l.Ref != "" || l.Origin != layout.AreaBorder || l.Clip != layout.AreaBorder ||
		l.SizeKind != layout.SizeAuto || offset(l.X, 0) != 0 || offset(l.Y, 0) != 0 {
		return nil
	}
	bb := b.BorderBox()
	box := p.boxRect(b, bb)
	r = r.Intersect(box)
	rad := p.boxRadii(b.Style, bb.W, bb.H, allSides)
	if r.Empty() || box.Dx() > 4096*4096/box.Dy() || !rad.zero() {
		return nil
	}
	column := image.Rect(0, r.Min.Y-box.Min.Y, 1, r.Max.Y-box.Min.Y)
	stripe := gradientImage(g, box.Dx(), box.Dy(), p.s, column)
	m := image.NewAlpha(r)
	for y := range r.Dy() {
		row := m.Pix[y*m.Stride:][:r.Dx()]
		row[0] = stripe.Pix[y*stripe.Stride+3]
		for n := 1; n < len(row); n *= 2 {
			copy(row[n:], row[:n])
		}
	}
	return m
}

// maskItem draws mask layers (p.maskLayers) of a box, in the painter's
// current coordinates.
func (p *painter) maskItem(dst *image.RGBA, b *layout.Box) {
	if b.IsInline() {
		for i := range b.Frags {
			p.maskImages(dst, b, p.maskLayers, b.Frags[i].Rect, i)
		}
		return
	}
	pieces := false
	for i := 0; ; i++ {
		whole, clip, ok := b.PieceBox(i)
		if !ok {
			break
		}
		pieces = true
		p.maskImages(dst.SubImage(p.boxRect(b, clip)).(*image.RGBA), whole, p.maskLayers, whole.BorderBox(), -1)
	}
	if !pieces {
		p.maskImages(dst, b, p.maskLayers, b.BorderBox(), -1)
	}
}

// maskImages draws mask layers of a box whose border box (that of its
// fragment f, unless that is negative) is r.
func (p *painter) maskImages(dst *image.RGBA, b *layout.Box, layers []layout.BackgroundLayer, r layout.Rect, f int) {
	has := allSides
	if f >= 0 {
		has = fragSides(b.Style, &b.Frags[f])
	}
	sr := p.frect(b, r).snap()
	o := frect{float64(sr.Min.X), float64(sr.Min.Y), float64(sr.Max.X), float64(sr.Max.Y)}
	p.imageLayers(dst, b, layers, p.bgArea(b, o, p.boxRadii(b.Style, r.W, r.H, has), p.borderWidths(b, has), f), nil)
}

// maskExtent returns the area outside which mask layers of a box leave
// nothing.
func (p *painter) maskExtent(b *layout.Box, layers []layout.BackgroundLayer) layout.Rect {
	for i := range layers {
		if layers[i].Clip == layout.AreaNone || layers[i].Ref != "" {
			const far = 1e6
			return layout.Rect{X: -far, Y: -far, W: 2 * far, H: 2 * far}
		}
	}
	r := b.BorderBox()
	for i := range b.Frags {
		if b.IsInline() {
			r = r.Union(b.Frags[i].Rect)
		}
	}
	for i := 0; ; i++ {
		part, _, ok := b.Piece(i)
		if !ok {
			return r
		}
		r = r.Union(part)
	}
}
