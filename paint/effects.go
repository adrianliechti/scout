package paint

import (
	"bytes"
	"fmt"
	"hash/maphash"
	"image"
	"image/color"
	"math"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/adrianliechti/scout/internal/parallel"
	"github.com/adrianliechti/scout/layout"
)

// Effects (Filter Effects 1 and 2, CSS Masking 1, Compositing and Blending
// 1): a stacking context with a filter, a clip-path shape, a
// backdrop-filter, masks or a mix-blend-mode, or one a descendant blends in
// (layout.DisplayItem.Effects), is painted offscreen, into a layer of its
// own. At its end the layer goes through the filter functions, is clipped
// to the shape, masked and is drawn over (or blended with) what is below it, at
// the group's opacity, as Chrome draws its effect nodes. A backdrop-filter
// first filters what is painted below the box, within its border box.
//
// A layer covers what the group paints within reach of the area painted:
// a blur or a drop shadow there may come from content outside it.

// fxInfo is what the painters know of an effect group before painting it.
type fxInfo struct {
	index int             // the group's start, in its items
	ext   image.Rectangle // where it may paint, its filters' outsets included (device px)
	reach int             // how far its filters move paint (device px)
}

// frame is an open group: an opacity group, or an effect group (fx).
type frame struct {
	alpha float64 // the painter's group opacity before it
	fx    *fxGroup
}

// fxGroup is an effect group being painted.
type fxGroup struct {
	it    *layout.DisplayItem
	dst   *image.RGBA      // the target it is drawn into at its end
	alpha float64          // the opacity of the groups it is in
	outer *layout.Clipping // the clips outside the group it is in
	buf   *effectBuffers   // nil when nothing in the group paints here
}

// A group owns its layer until it is composited, including while painting
// nested groups. Fixed and sticky layers can be a full window at device
// scale. Keep buffers up to 2048 x 2048, excluding larger page captures.
type effectBuffers struct {
	layer *image.RGBA
	clip  *image.Alpha
}

var effectPool = sync.Pool{New: func() any { return new(effectBuffers) }}

const maxEffectPixels = 2048 * 2048

func (buf *effectBuffers) reset(r image.Rectangle) {
	im := buf.layer
	if im == nil || r.Dx() > cap(im.Pix)/4/r.Dy() {
		buf.layer = image.NewRGBA(r)
		return
	}
	im.Rect, im.Stride = r, 4*r.Dx()
	im.Pix = im.Pix[:im.Stride*r.Dy()]
	clear(im.Pix)
}

func (buf *effectBuffers) release() {
	if cap(buf.layer.Pix) <= 4*maxEffectPixels && (buf.clip == nil || cap(buf.clip.Pix) <= maxEffectPixels) {
		effectPool.Put(buf)
	}
}

// effectInfo finds the extent of each effect group in items, and the
// filters' reach.
func (p *painter) effectInfo(items []layout.DisplayItem) map[*layout.DisplayItem]*fxInfo {
	var out map[*layout.DisplayItem]*fxInfo
	type open struct {
		it    *layout.DisplayItem
		g     *fxInfo
		outer *layout.Clipping
	}
	outside := p.outside
	p.outside = nil
	defer func() { p.outside = outside }()
	var stack []open
	effects := 0
	unite := func(r image.Rectangle) {
		for k := len(stack) - 1; k >= 0; k-- {
			if g := stack[k].g; g != nil {
				g.ext = g.ext.Union(r)
				return
			}
		}
	}
	finish := func(o open) {
		effects--
		p.outside = o.outer
		p.groupExtent(o.it, o.g)
		ext := o.g.ext
		if r, ok := p.groupClip(o.it); ok {
			ext = ext.Intersect(p.boxRect(o.it.Box, r).Inset(-1))
		}
		unite(ext)
	}
	for i := range items {
		it := &items[i]
		switch it.Kind {
		case layout.ItemPushOpacity:
			var g *fxInfo
			o := p.outside
			if it.Effects {
				if out == nil {
					out = map[*layout.DisplayItem]*fxInfo{}
				}
				g = &fxInfo{index: i}
				out[it] = g
				effects++
				p.enter(it)
			}
			stack = append(stack, open{it, g, o})
			continue
		case layout.ItemPopOpacity:
			if n := len(stack); n > 0 {
				o := stack[n-1]
				stack = stack[:n-1]
				if o.g != nil {
					finish(o)
				}
			}
			continue
		}
		if effects > 0 && it.Box != nil {
			unite(p.itemArea(it))
		}
	}
	for k := len(stack) - 1; k >= 0; k-- {
		if stack[k].g != nil {
			finish(stack[k])
		}
		stack = stack[:k]
	}
	return out
}

// itemArea is where an item may paint, in device pixels (as ItemAreas).
func (p *painter) itemArea(it *layout.DisplayItem) image.Rectangle {
	r := p.extent(it)
	if !it.Xform.IsIdentity() {
		r = it.Xform.Rect(r)
	}
	d := p.boxRect(it.Box, r).Inset(-2) // antialiasing (as visible)
	if r, ok := p.clipOf(it); ok {
		d = d.Intersect(p.boxRect(it.Box, r).Inset(-1))
	}
	return d
}

// everywhere is a group's extent when it paints the canvas.
var everywhere = image.Rect(-1<<24, -1<<24, 1<<24, 1<<24)

// groupExtent grows the extent of what an effect group's items paint by
// its filters' outsets and its border box (a backdrop-filter paints
// there). It isn't cut to the clips the group is under: its filters may
// move what is outside them into them.
func (p *painter) groupExtent(it *layout.DisplayItem, g *fxInfo) {
	b := it.Box
	if b == p.tree.Root {
		g.ext = everywhere // (with the canvas)
	}
	st := b.Style
	g.reach = p.filterReach(it, st.Filter)
	g.ext = p.filterExtent(it, g.ext)
	if len(st.BackdropFilter) > 0 {
		bb := b.BorderBox()
		if !it.Xform.IsIdentity() {
			bb = it.Xform.Rect(bb)
		}
		g.ext = g.ext.Union(p.boxRect(b, bb).Inset(-1))
	}
	if len(st.MaskLayers) > 0 && g.reach == 0 {
		r := p.maskExtent(b, st.MaskLayers)
		if !it.Xform.IsIdentity() {
			r = it.Xform.Rect(r)
		}
		g.ext = g.ext.Intersect(p.boxRect(b, r).Inset(-1))
	}
}

// fxScale returns the scale from a group's CSS px to device pixels (a
// transform's mean scale), and its transform's linear part.
func (p *painter) fxScale(it *layout.DisplayItem) (float64, layout.Xform) {
	x := it.Xform
	k := math.Sqrt(math.Abs(x.Det()))
	if !(k > 0) || math.IsInf(k, 0) {
		k = 1
	}
	return p.s * k, layout.Xform{A: x.A * p.s, B: x.B * p.s, C: x.C * p.s, D: x.D * p.s}
}

// filterReach returns how far filters of an effect group's box move paint,
// one after the other, in device pixels.
func (p *painter) filterReach(it *layout.DisplayItem, ops []layout.FilterOp) (n int) {
	if len(ops) == 0 {
		return 0
	}
	sc, lin := p.fxScale(it)
	for _, op := range ops {
		if op.Ref != "" {
			if ref, f := p.filterRef(it, op.Ref); f != nil {
				n += f.reach(ref.n, ref.m)
			}
			continue
		}
		n += opReach(op, sc, lin)
	}
	return min(n, 1<<16)
}

// filterExtent returns where an effect group's box's filters paint, if what
// it holds paints in ext.
func (p *painter) filterExtent(it *layout.DisplayItem, ext image.Rectangle) image.Rectangle {
	ops := it.Box.Style.Filter
	for i := range ops {
		if ops[i].Ref == "" {
			ext = ext.Inset(-p.filterReach(it, ops[i:i+1]))
		} else if ref, f := p.filterRef(it, ops[i].Ref); f != nil {
			_, px, ok := f.region(ref.n, ref.m)
			if !ok {
				return image.Rectangle{}
			}
			ext = px.out()
		}
	}
	return ext
}

// opReach returns how far a filter function moves paint, in device pixels.
func opReach(op layout.FilterOp, sc float64, lin layout.Xform) int {
	switch op.Fn {
	case "blur":
		return blurReach(op.V * sc)
	case "drop-shadow":
		dx, dy := lin.Point(op.Shadow.X, op.Shadow.Y)
		return int(math.Ceil(math.Max(math.Abs(dx), math.Abs(dy)))) + blurReach(op.Shadow.Blur*sc)
	}
	return 0
}

// hasSpatial reports whether filter functions move paint (or read
// around a pixel).
func hasSpatial(ops []layout.FilterOp) bool {
	for _, op := range ops {
		if op.Fn == "blur" || op.Fn == "drop-shadow" || op.Ref != "" {
			return true
		}
	}
	return false
}

// pushEffect starts an effect group: the backdrop-filter filters what is
// below, and what the group paints goes to a layer.
func (p *painter) pushEffect(it *layout.DisplayItem) {
	g := &fxGroup{it: it, dst: p.dst, alpha: p.alpha, outer: p.outside}
	p.stack = append(p.stack, frame{alpha: p.alpha, fx: g})
	info := p.fxs[it]
	opacity := p.alpha * it.Opacity
	if p.dead > 0 || info == nil || opacity <= 0.002 {
		p.dead++
		return
	}
	b := it.Box
	// the area within reach of what is painted, of what the group paints
	need := p.dst.Bounds().Inset(-info.reach)
	if r, ok := p.groupClip(it); ok {
		need = need.Intersect(p.boxRect(b, r).Inset(-1 - info.reach))
	}
	area := info.ext.Intersect(need)
	if area.Empty() {
		p.dead++
		return
	}
	if len(b.Style.BackdropFilter) > 0 && b.Style.Visibility == layout.Visible {
		p.backdrop(it, info, opacity)
	}
	g.buf = effectPool.Get().(*effectBuffers)
	g.buf.reset(area)
	p.dst, p.alpha = g.buf.layer, 1
	p.enter(it)
	p.depth++
	if b == p.tree.Root && p.rootCanvas {
		p.canvas() // the canvas is the root's to filter
	}
}

// popEffect ends an effect group: its layer is filtered, clipped and
// drawn into the target below.
func (p *painter) popEffect(g *fxGroup) {
	p.dst, p.alpha, p.outside = g.dst, g.alpha, g.outer
	if g.buf == nil {
		p.dead--
		return
	}
	defer g.buf.release()
	p.depth--
	it := g.it
	b := it.Box
	st := b.Style
	layer := g.buf.layer
	shared := false // layer is the cache's: it must not be changed
	if len(st.Filter) > 0 {
		if made := p.refiltered(it, layer, st.Filter); made != nil {
			layer, shared = made, true
		} else {
			layer = p.filters(it, layer, st.Filter, false)
		}
	}
	mask := func(m *image.Alpha) {
		if shared {
			copy(g.buf.layer.Pix, layer.Pix)
			layer, shared = g.buf.layer, false
		}
		mulAlpha(layer, m)
	}
	r := layer.Bounds().Intersect(p.dst.Bounds())
	if cr, ok := p.groupClip(it); ok {
		r = r.Intersect(p.boxRect(b, cr))
	}
	if r.Empty() {
		return
	}
	m := p.clipsMask(it, r)
	mode := st.Blend
	if b == p.tree.Root {
		mode = layout.BlendNormal
	}
	opacity := g.alpha * it.Opacity
	if st.ClipShape != nil {
		if shape := p.shapeMask(it, layer.Bounds(), g.buf.clip); shape != nil {
			g.buf.clip = shape
			// With just one mask and no blending or opacity adjustment,
			// source-over applies exactly the same rounding as mulAlpha.
			if m == nil && mode == layout.BlendNormal && opacity == 1 && !st.HasClipRefs() && len(st.MaskLayers) == 0 && r.In(shape.Rect) {
				m = shape
			} else {
				mask(shape)
			}
		}
	}
	if st.HasClipRefs() {
		if m := p.clipRefs(it, layer.Bounds()); m != nil {
			mask(m)
			giveMask(m)
		}
	}
	if len(st.MaskLayers) > 0 {
		mask(p.mask(it, layer.Bounds()))
	}
	if mode != layout.BlendNormal && p.depth == 0 && p.opt.NoCanvas && p.opt.Below != nil {
		// a transparent layer of a compositor: what it blends with is
		// below it, which it paints there
		p.fillBelow(it, r)
	}
	composite(p.dst, r, layer, opacity, m, mode)
}

// filterKey identifies what filters made of an effect group's layer by
// its pixels.
type filterKey backdropKey

// refiltered returns the layer of an effect group with its filters applied,
// if the same pixels were filtered in a frame before: an animation next to
// a blurred box repaints both, but changes only one. It returns nil when
// the layer is new, or its filters are cheap. The image is the cache's.
func (p *painter) refiltered(it *layout.DisplayItem, layer *image.RGBA, ops []layout.FilterOp) *image.RGBA {
	if p.opt.Cache == nil || !hasSpatial(ops) || layer.Stride != 4*layer.Rect.Dx() || slices.ContainsFunc(ops, func(op layout.FilterOp) bool { return op.Ref != "" }) {
		return nil
	}
	sig := maphash.Bytes(backdropSeed, layer.Pix)
	if !p.opt.Cache.repeated(sig) {
		return nil
	}
	sc, lin := p.fxScale(it)
	k := cacheKey{from: filterKey{sig, fmt.Sprint(ops), sc, lin}, w: layer.Rect.Dx(), h: layer.Rect.Dy()}
	made := p.opt.Cache.get(k, nil, func() *image.RGBA {
		img := &image.RGBA{Pix: slices.Clone(layer.Pix), Stride: layer.Stride, Rect: layer.Rect}
		applyFilters(img, ops, sc, lin, false)
		return img
	})
	return &image.RGBA{Pix: made.Pix, Stride: made.Stride, Rect: layer.Rect}
}

// backdrop applies a box's backdrop-filter (Filter Effects 2 §3): what is
// painted below it within its border box is filtered, as Chrome reads it:
// from that box alone, mirrored at its edges, and drawn back in its
// border box (rounded), at the box's opacity.
func (p *painter) backdrop(it *layout.DisplayItem, info *fxInfo, opacity float64) {
	b := it.Box
	ops := b.Style.BackdropFilter
	shape, bounds := p.borderShape(it)
	full := p.full
	if full.Empty() {
		full = p.dst.Bounds()
	}
	box := bounds.Intersect(full)
	out := box.Intersect(p.dst.Bounds())
	if r, ok := p.groupClip(it); ok {
		out = out.Intersect(p.boxRect(b, r))
	}
	if out.Empty() {
		return
	}
	clips := p.clipsMask(it, out)
	// (what is further away than the filter reaches does not show in out:
	// nor does it that the pixels there are mirrored from elsewhere)
	src := out.Inset(-p.filterReach(it, ops)).Intersect(box)
	var img *image.RGBA
	switch {
	case src.In(p.dst.Bounds()) && (p.depth > 0 || p.opt.Below == nil):
		img = image.NewRGBA(src)
		copyRect(img, p.dst, src)
	case p.depth == 0:
		// what is below, out of the area painted (or in layers below):
		// painted again
		img = p.paintBelow(info.index, src)
	default:
		src = src.Intersect(p.dst.Bounds())
		img = image.NewRGBA(src)
		copyRect(img, p.dst, src)
	}
	refs := false
	for i := range ops {
		refs = refs || ops[i].Ref != ""
	}
	if refs {
		img = p.filters(it, img, ops, true)
	} else {
		sc, lin := p.fxScale(it)
		img = p.filtered(img, ops, sc, lin)
	}
	m := p.maskPath(out, shape)
	if b.Style.HasClipRefs() {
		if s := p.clipRefs(it, out); s != nil {
			mulMask(m, s)
			giveMask(s)
		}
	}
	if b.Style.ClipShape != nil {
		if s := p.shapeMask(it, out, nil); s != nil {
			mulMask(m, s)
		}
	}
	if len(b.Style.MaskLayers) > 0 {
		mulMask(m, p.mask(it, out))
	}
	if clips != nil {
		mulMask(m, clips)
	}
	if refs { // (they may leave it transparent)
		composite(p.dst, out, img, opacity, m, layout.BlendNormal)
		return
	}
	lerpInto(p.dst, out, img, m, opacity)
}

// backdropKey identifies what a backdrop-filter made of an area by what was
// painted there.
type backdropKey struct {
	of  uint64
	ops string
	sc  float64
	lin layout.Xform
}

// filtered applies a backdrop-filter to img. A frame that repaints what is
// above the backdrop (an animation in a panel of frosted glass) finds the
// same below it as the frame before: that is not blurred again.
func (p *painter) filtered(img *image.RGBA, ops []layout.FilterOp, sc float64, lin layout.Xform) *image.RGBA {
	if p.opt.Cache == nil || !hasSpatial(ops) || img.Stride != 4*img.Rect.Dx() {
		applyFilters(img, ops, sc, lin, true)
		return img
	}
	k := cacheKey{from: backdropKey{maphash.Bytes(backdropSeed, img.Pix), fmt.Sprint(ops), sc, lin}, w: img.Rect.Dx(), h: img.Rect.Dy()}
	made := p.opt.Cache.get(k, nil, func() *image.RGBA {
		applyFilters(img, ops, sc, lin, true)
		return img
	})
	if made.Rect == img.Rect {
		return made
	}
	return &image.RGBA{Pix: made.Pix, Stride: made.Stride, Rect: img.Rect}
}

var backdropSeed = maphash.MakeSeed()

// borderShape returns the outline of an item's border box (with its
// radii) in device pixels, and its pixel bounds.
func (p *painter) borderShape(it *layout.DisplayItem) (*path, image.Rectangle) {
	b := it.Box
	bb := b.BorderBox()
	var pa path
	xf := it.Xform
	if k, ok := xf.Uniform(); ok || xf.IsIdentity() {
		if xf.IsIdentity() {
			k = 1
		}
		o := p.frect(b, xf.Rect(bb))
		sr := o.snap()
		o = frect{float64(sr.Min.X), float64(sr.Min.Y), float64(sr.Max.X), float64(sr.Max.Y)}
		rad := p.boxRadii(b.Style, bb.W, bb.H, allSides)
		for i := range rad {
			rad[i][0] *= k
			rad[i][1] *= k
		}
		pa.roundRect(o, rad, false)
		return &pa, sr
	}
	q := xf.Quad(bb)
	for i, c := range q {
		x, y := p.fx(b, c[0]), p.fy(b, c[1])
		if i == 0 {
			pa.moveTo(x, y)
		} else {
			pa.lineTo(x, y)
		}
	}
	pa.close()
	return &pa, pathBounds(&pa, everywhere).Inset(-1)
}

// paintBelow paints what is below the item at index i of the items
// painted (and Options.Below) in r, for a backdrop.
func (p *painter) paintBelow(i int, r image.Rectangle) *image.RGBA {
	img := image.NewRGBA(r)
	sub := &painter{dst: img, full: p.full, opt: p.opt, s: p.s, ox: p.ox, oy: p.oy, tree: p.tree, alpha: 1, sh: p.sh, rz: p.rz, roundOps: p.roundOps, curves: p.curves,
		canvasBox: p.canvasBox}
	sub.opt.NoCanvas = p.opt.NoCanvas && len(p.opt.Below) == 0
	sub.opt.Below = nil
	sub.paint(nil)
	if len(p.opt.Below) > 0 {
		sub.run(p.opt.Below)
	}
	sub.run(p.items[:i])
	return img
}

// fillBelow paints what is below an effect group into r of a transparent
// layer, for the group to blend with.
func (p *painter) fillBelow(it *layout.DisplayItem, r image.Rectangle) {
	info := p.fxs[it]
	if info == nil {
		return
	}
	below := p.paintBelow(info.index, r)
	copyRect(p.dst, below, r)
}

// copyRect copies the pixels of r from src to dst.
func copyRect(dst, src *image.RGBA, r image.Rectangle) {
	r = r.Intersect(dst.Bounds()).Intersect(src.Bounds())
	for y := r.Min.Y; y < r.Max.Y; y++ {
		d := dst.PixOffset(r.Min.X, y)
		s := src.PixOffset(r.Min.X, y)
		copy(dst.Pix[d:d+4*r.Dx()], src.Pix[s:s+4*r.Dx()])
	}
}

// lerpInto replaces the pixels of r in dst with src's, through a mask and
// at an opacity.
func lerpInto(dst *image.RGBA, r image.Rectangle, src *image.RGBA, m *image.Alpha, opacity float64) {
	r = r.Intersect(dst.Bounds()).Intersect(src.Bounds())
	k := uint32(math.Round(math.Max(0, math.Min(1, opacity)) * 255))
	for y := r.Min.Y; y < r.Max.Y; y++ {
		d := dst.PixOffset(r.Min.X, y)
		s := src.PixOffset(r.Min.X, y)
		mi := -1
		if m != nil {
			mi = m.PixOffset(r.Min.X, y)
		}
		for x := 0; x < r.Dx(); x++ {
			a := k
			if mi >= 0 {
				a = (a*uint32(m.Pix[mi+x]) + 127) / 255
			}
			if a == 0 {
				continue
			}
			for c := 0; c < 4; c++ {
				dv, sv := uint32(dst.Pix[d+4*x+c]), uint32(src.Pix[s+4*x+c])
				dst.Pix[d+4*x+c] = uint8((dv*(255-a) + sv*a + 127) / 255)
			}
		}
	}
}

// mulAlpha scales the pixels of img by a mask (zero outside it).
func mulAlpha(img *image.RGBA, m *image.Alpha) {
	b := img.Bounds()
	in := b.Intersect(m.Rect)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		row := img.Pix[img.PixOffset(b.Min.X, y):][:4*b.Dx()]
		if y < in.Min.Y || y >= in.Max.Y || in.Empty() {
			clear(row)
			continue
		}
		x0, x1 := 4*(in.Min.X-b.Min.X), 4*(in.Max.X-b.Min.X)
		clear(row[:x0])
		clear(row[x1:])
		row = row[x0:x1]
		for x, k := range m.Pix[m.PixOffset(in.Min.X, y):][:in.Dx()] {
			px := row[4*x : 4*x+4 : 4*x+4]
			switch k {
			case 255:
			case 0:
				clear(px)
			default:
				k := uint32(k)
				px[0] = uint8((uint32(px[0])*k + 127) / 255)
				px[1] = uint8((uint32(px[1])*k + 127) / 255)
				px[2] = uint8((uint32(px[2])*k + 127) / 255)
				px[3] = uint8((uint32(px[3])*k + 127) / 255)
			}
		}
	}
}

// shapeMask rasterizes an item's clip-path shape (layout.Box.ClipPath)
// over bounds; nil when it has none.
func (p *painter) shapeMask(it *layout.DisplayItem, bounds image.Rectangle, spare *image.Alpha) *image.Alpha {
	b := it.Box
	g, ok := b.ClipPath()
	if !ok {
		return nil
	}
	xf := it.Xform
	dev := func(x, y float64) (float64, float64) {
		x, y = xf.Point(x, y)
		return p.fx(b, x), p.fy(b, y)
	}
	pa := shapePath(&g)
	all := pa.mapped(dev).flattened(0.02)
	if g.EvenOdd {
		return evenOddMask(bounds, &all)
	}
	if spare != nil && !bounds.Empty() && bounds.Dx() <= cap(spare.Pix)/bounds.Dy() {
		spare.Rect, spare.Stride = bounds, bounds.Dx()
		spare.Pix = spare.Pix[:spare.Stride*bounds.Dy()]
		clear(spare.Pix)
		return p.maskPathInto(spare, &all)
	}
	return p.maskPath(bounds, &all) // (nonzero)
}

// shapePath returns the path of a basic shape.
func shapePath(g *layout.Shape) (pa path) {
	switch g.Kind {
	case layout.ShapeCircle, layout.ShapeEllipse:
		if g.RX > 0 && g.RY > 0 {
			pa.ellipse(frect{g.CX - g.RX, g.CY - g.RY, g.CX + g.RX, g.CY + g.RY}, false)
		}
	case layout.ShapeInset:
		r := g.Rect
		pa.roundRect(frect{r.X, r.Y, r.Right(), r.Bottom()}, radii(g.Radii), false)
	case layout.ShapePolygon:
		if g.RX > 0 {
			var p pen
			for i := range g.Points {
				a, b, r, cw := g.PolygonCorner(i)
				if i == 0 {
					p.move(a[0], a[1])
				} else {
					p.line(a[0], a[1])
				}
				if r > 0 {
					p.arc(r, r, 0, false, cw, b[0], b[1])
				}
			}
			p.end()
			return p.path
		}
		for i, pt := range g.Points {
			if i == 0 {
				pa.moveTo(pt[0], pt[1])
			} else {
				pa.lineTo(pt[0], pt[1])
			}
		}
		pa.close()
	case layout.ShapePath:
		if g.Outline != nil {
			return outlinePath(g.Outline, g.Ref)
		}
		return parsePathAt(g.Path, g.Ref.X, g.Ref.Y)
	}
	return pa
}

// outlinePath resolves commands directly against the clip reference box.
// Control points can be relative to the start or end of the segment,
// independently of the origin used for the segment's endpoint.
func outlinePath(outline *layout.ShapeOutline, ref layout.Rect) path {
	var p pathPen
	p.ops = make([]pathOp, 0, len(outline.Commands)+1)
	point := func(a [2]layout.Length, x, y float64) (float64, float64) {
		return x + a[0].Or(ref.W, 0), y + a[1].Or(ref.H, 0)
	}
	p.move(point(outline.Start, ref.X, ref.Y))
	for i := range outline.Commands {
		c := &outline.Commands[i]
		ox, oy := ref.X, ref.Y
		if c.Relative {
			ox, oy = p.x, p.y
		}
		x, y := point(c.End, ox, oy)
		ctrl := func(j int) (float64, float64) {
			switch c.Anchor[j] {
			case layout.ShapeStart:
				return point(c.Control[j], p.x, p.y)
			case layout.ShapeEnd:
				return point(c.Control[j], x, y)
			}
			return point(c.Control[j], ref.X, ref.Y)
		}
		var v [7]float64
		switch c.Verb {
		case 'H':
			v[0] = x
		case 'V':
			v[0] = y
		case 'C':
			v[0], v[1] = ctrl(0)
			v[2], v[3] = ctrl(1)
			v[4], v[5] = x, y
		case 'S', 'Q':
			v[0], v[1] = ctrl(0)
			v[2], v[3] = x, y
		case 'A':
			r := c.Control[0]
			if c.Circular {
				v[0] = r[0].Or(math.Hypot(ref.W, ref.H)/math.Sqrt2, 0)
				v[1] = v[0]
			} else {
				v[0], v[1] = point(r, 0, 0)
			}
			v[2] = c.Angle
			if c.Large {
				v[3] = 1
			}
			if c.Sweep {
				v[4] = 1
			}
			v[5], v[6] = x, y
		default:
			v[0], v[1] = x, y
		}
		p.command(c.Verb, &v, 0, 0)
	}
	return p.path
}

// evenOddMask rasterizes a path of lines into a mask with the even-odd
// fill rule, antialiased by area: the signed areas the edges cover are
// accumulated along each row, as font rasterizers do, and the winding
// folded (two windings are none).
func evenOddMask(bounds image.Rectangle, pa *path) *image.Alpha {
	m := image.NewAlpha(bounds)
	w, h := bounds.Dx(), bounds.Dy()
	if w == 0 || h == 0 {
		return m
	}
	stride := w + 2
	acc := make([]float32, stride*h)
	ox, oy := float64(bounds.Min.X), float64(bounds.Min.Y)
	var line func(x0, y0, x1, y1 float64)
	var edge func(x0, y0, x1, y1 float64)
	line = func(x0, y0, x1, y1 float64) {
		// split where it crosses the mask's sides: beyond them, a piece
		// counts as if along them (it covers the row from there, or
		// nothing in the mask)
		for _, bx := range [2]float64{0, float64(w)} {
			if (x0 < bx) != (x1 < bx) && x0 != bx && x1 != bx {
				y := y0 + (y1-y0)*(bx-x0)/(x1-x0)
				line(x0, y0, bx, y) // (the other side may cross too)
				line(bx, y, x1, y1)
				return
			}
		}
		edge(x0, y0, x1, y1)
	}
	edge = func(x0, y0, x1, y1 float64) {
		x0, x1 = math.Max(0, math.Min(float64(w), x0)), math.Max(0, math.Min(float64(w), x1))
		dir := float32(1)
		if y0 > y1 {
			x0, y0, x1, y1 = x1, y1, x0, y0
			dir = -1
		}
		if y1-y0 < 1e-9 {
			return
		}
		dxdy := (x1 - x0) / (y1 - y0)
		x := x0
		if y0 < 0 {
			x -= y0 * dxdy
		}
		for y := max(0, int(y0)); y < min(h, int(math.Ceil(y1))); y++ {
			row := acc[y*stride : (y+1)*stride]
			dy := math.Min(float64(y+1), y1) - math.Max(float64(y), y0)
			xn := x + dxdy*dy
			d := float32(dy) * dir
			xa, xb := math.Min(x, xn), math.Max(x, xn)
			fa := math.Floor(xa)
			ia := int(fa)
			ib := int(math.Ceil(xb))
			if ib <= ia+1 {
				mid := float32(0.5*(x+xn) - fa)
				row[ia] += d - d*mid
				row[ia+1] += d * mid
			} else {
				sl := 1 / (xb - xa)
				fx := xa - fa
				a0 := float32(0.5 * sl * (1 - fx) * (1 - fx))
				fx1 := xb - math.Ceil(xb) + 1
				am := float32(0.5 * sl * fx1 * fx1)
				row[ia] += d * a0
				if ib == ia+2 {
					row[ia+1] += d * (1 - a0 - am)
				} else {
					a1 := float32(sl * (1.5 - fx))
					row[ia+1] += d * (a1 - a0)
					for k := ia + 2; k < ib-1; k++ {
						row[k] += d * float32(sl)
					}
					a2 := a1 + float32(ib-ia-3)*float32(sl)
					row[ib-1] += d * (1 - a2 - am)
				}
				row[ib] += d * am
			}
			x = xn
		}
	}
	var sx, sy, cx, cy float64
	open := false
	for _, op := range pa.ops {
		switch op.kind {
		case 0:
			if open {
				line(cx, cy, sx, sy)
			}
			sx, sy = op.p[0][0]-ox, op.p[0][1]-oy
			cx, cy, open = sx, sy, true
		case 1:
			x, y := op.p[0][0]-ox, op.p[0][1]-oy
			line(cx, cy, x, y)
			cx, cy = x, y
		case 4:
			if open {
				line(cx, cy, sx, sy)
				cx, cy, open = sx, sy, false
			}
		}
	}
	if open {
		line(cx, cy, sx, sy)
	}
	for y := 0; y < h; y++ {
		var sum float32
		row := acc[y*stride:]
		out := m.Pix[y*m.Stride:][:w]
		for x := range out {
			sum += row[x]
			a := float32(math.Mod(math.Abs(float64(sum)), 2))
			if a > 1 {
				a = 2 - a
			}
			out[x] = to8(a)
		}
	}
	return m
}

// mapped returns the path with its points mapped by f (an affine map, for
// which mapping the control points maps the curves).
func (pa *path) mapped(f func(x, y float64) (float64, float64)) path {
	var out path
	out.addMapped(pa, f)
	return out
}

// addMapped adds o, mapped by f.
func (pa *path) addMapped(o *path, f func(x, y float64) (float64, float64)) {
	pa.ops = slices.Grow(pa.ops, len(o.ops))
	for _, op := range o.ops {
		for i := range [5]int{1, 1, 2, 3, 0}[op.kind] {
			x, y := f(op.p[i][0], op.p[i][1])
			pa.ext(x, y)
			op.p[i] = [2]float64{x, y}
		}
		pa.ops = append(pa.ops, op)
	}
}

// flattened returns the path with its curves cut into lines that stray
// at most about tol pixels from them (the rasterizer's own cuts are
// coarser: a circle's edges would come out inside it).
func (pa path) flattened(tol float64) path {
	var out path
	var x0, y0 float64
	segments := func(dd float64) int {
		return max(1, min(256, int(math.Ceil(math.Sqrt(0.75*dd/tol)))))
	}
	for _, op := range pa.ops {
		switch op.kind {
		case 0:
			out.moveTo(op.p[0][0], op.p[0][1])
			x0, y0 = op.p[0][0], op.p[0][1]
		case 1:
			out.lineTo(op.p[0][0], op.p[0][1])
			x0, y0 = op.p[0][0], op.p[0][1]
		case 2:
			q := op.p
			n := segments(math.Hypot(x0-2*q[0][0]+q[1][0], y0-2*q[0][1]+q[1][1]))
			for i := 1; i <= n; i++ {
				t := float64(i) / float64(n)
				u := 1 - t
				out.lineTo(u*u*x0+2*u*t*q[0][0]+t*t*q[1][0], u*u*y0+2*u*t*q[0][1]+t*t*q[1][1])
			}
			x0, y0 = q[1][0], q[1][1]
		case 3:
			q := op.p
			dd := math.Max(math.Hypot(x0-2*q[0][0]+q[1][0], y0-2*q[0][1]+q[1][1]),
				math.Hypot(q[0][0]-2*q[1][0]+q[2][0], q[0][1]-2*q[1][1]+q[2][1]))
			n := segments(3 * dd)
			for i := 1; i <= n; i++ {
				t := float64(i) / float64(n)
				u := 1 - t
				out.lineTo(u*u*u*x0+3*u*u*t*q[0][0]+3*u*t*t*q[1][0]+t*t*t*q[2][0],
					u*u*u*y0+3*u*u*t*q[0][1]+3*u*t*t*q[1][1]+t*t*t*q[2][1])
			}
			x0, y0 = q[2][0], q[2][1]
		case 4:
			out.close()
		}
	}
	return out
}

// composite draws src over dst in r through a mask (nil: none) at an
// opacity, blended in a mode (Compositing and Blending 1 §5.8): on
// premultiplied pixels, co = cs·(1 − αb) + cb·(1 − αs) + αs·αb·B(Cb, Cs).
func composite(dst *image.RGBA, r image.Rectangle, src *image.RGBA, opacity float64, m *image.Alpha, mode layout.BlendMode) {
	r = r.Intersect(dst.Bounds()).Intersect(src.Bounds())
	if r.Empty() {
		return
	}
	k := uint32(math.Round(math.Max(0, math.Min(1, opacity)) * 255))
	if k == 0 {
		return
	}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		d := dst.Pix[dst.PixOffset(r.Min.X, y):][:4*r.Dx()]
		s := src.Pix[src.PixOffset(r.Min.X, y):][:4*r.Dx()]
		var mr []uint8
		if m != nil {
			mr = m.Pix[m.PixOffset(r.Min.X, y):][:r.Dx()]
		}
		for x := 0; x < r.Dx(); x++ {
			a := k
			if mr != nil {
				a = (a*uint32(mr[x]) + 127) / 255
			}
			sa := uint32(s[4*x+3])
			if a == 0 || sa == 0 && mode != layout.BlendPlusLighter {
				continue
			}
			sp := s[4*x : 4*x+4 : 4*x+4]
			dp := d[4*x : 4*x+4 : 4*x+4]
			if mode == layout.BlendNormal {
				if a == 255 {
					if sa == 255 {
						copy(dp, sp)
						continue
					}
					ia := 255 - sa
					dp[0] = sp[0] + uint8((uint32(dp[0])*ia+127)/255)
					dp[1] = sp[1] + uint8((uint32(dp[1])*ia+127)/255)
					dp[2] = sp[2] + uint8((uint32(dp[2])*ia+127)/255)
					dp[3] = sp[3] + uint8((uint32(dp[3])*ia+127)/255)
					continue
				}
				// source-over
				var sv [4]uint32
				for c := 0; c < 4; c++ {
					sv[c] = (uint32(sp[c])*a + 127) / 255
				}
				ia := 255 - sv[3]
				for c := 0; c < 4; c++ {
					dp[c] = uint8(sv[c] + (uint32(dp[c])*ia+127)/255)
				}
				continue
			}
			blendPixel(dp, sp, float32(a)/255, mode)
		}
	}
}

// blendPixel blends one premultiplied source pixel (at an opacity) into a
// premultiplied backdrop pixel.
func blendPixel(dp, sp []uint8, k float32, mode layout.BlendMode) {
	as := float32(sp[3]) / 255 * k
	ab := float32(dp[3]) / 255
	var cs, cb [3]float32 // unpremultiplied
	for c := 0; c < 3; c++ {
		if sp[3] > 0 {
			cs[c] = float32(sp[c]) / float32(sp[3])
		}
		if dp[3] > 0 {
			cb[c] = float32(dp[c]) / float32(dp[3])
		}
	}
	if mode == layout.BlendPlusLighter {
		for c := 0; c < 3; c++ {
			v := cs[c]*as + cb[c]*ab
			dp[c] = to8(min(v, 1))
		}
		dp[3] = to8(min(as+ab, 1))
		return
	}
	var bl [3]float32
	if mode >= layout.BlendHue {
		bl = blendNonSeparable(cb, cs, mode)
	} else {
		for c := 0; c < 3; c++ {
			bl[c] = blendChannel(cb[c], cs[c], mode)
		}
	}
	ao := as + ab - as*ab
	for c := 0; c < 3; c++ {
		v := cs[c]*as*(1-ab) + cb[c]*ab*(1-as) + as*ab*bl[c]
		dp[c] = to8(min(v, ao))
	}
	dp[3] = to8(ao)
}

func to8(v float32) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 1 {
		return 255
	}
	return uint8(v*255 + 0.5)
}

// blendChannel is a separable blend function B(Cb, Cs) (Compositing and
// Blending 1 §10.1).
func blendChannel(cb, cs float32, mode layout.BlendMode) float32 {
	switch mode {
	case layout.BlendMultiply:
		return cb * cs
	case layout.BlendScreen:
		return cb + cs - cb*cs
	case layout.BlendOverlay:
		return blendChannel(cs, cb, layout.BlendHardLight)
	case layout.BlendDarken:
		return min(cb, cs)
	case layout.BlendLighten:
		return max(cb, cs)
	case layout.BlendColorDodge:
		switch {
		case cb == 0:
			return 0
		case cs >= 1:
			return 1
		}
		return min(1, cb/(1-cs))
	case layout.BlendColorBurn:
		switch {
		case cb >= 1:
			return 1
		case cs <= 0:
			return 0
		}
		return 1 - min(1, (1-cb)/cs)
	case layout.BlendHardLight:
		if cs <= 0.5 {
			return cb * 2 * cs
		}
		return blendChannel(cb, 2*cs-1, layout.BlendScreen)
	case layout.BlendSoftLight:
		if cs <= 0.5 {
			return cb - (1-2*cs)*cb*(1-cb)
		}
		var d float32
		if cb <= 0.25 {
			d = ((16*cb-12)*cb + 4) * cb
		} else {
			d = float32(math.Sqrt(float64(cb)))
		}
		return cb + (2*cs-1)*(d-cb)
	case layout.BlendDifference:
		if cb > cs {
			return cb - cs
		}
		return cs - cb
	case layout.BlendExclusion:
		return cb + cs - 2*cb*cs
	}
	return cs
}

// blendNonSeparable is a non-separable blend function (Compositing and
// Blending 1 §10.2).
func blendNonSeparable(cb, cs [3]float32, mode layout.BlendMode) [3]float32 {
	switch mode {
	case layout.BlendHue:
		return setLum(setSat(cs, sat(cb)), lum(cb))
	case layout.BlendSaturation:
		return setLum(setSat(cb, sat(cs)), lum(cb))
	case layout.BlendColor:
		return setLum(cs, lum(cb))
	}
	return setLum(cb, lum(cs)) // luminosity
}

func lum(c [3]float32) float32 { return 0.3*c[0] + 0.59*c[1] + 0.11*c[2] }

func setLum(c [3]float32, l float32) [3]float32 {
	d := l - lum(c)
	c = [3]float32{c[0] + d, c[1] + d, c[2] + d}
	// clip color
	l = lum(c)
	n := min(c[0], c[1], c[2])
	x := max(c[0], c[1], c[2])
	for i := range c {
		if n < 0 && l-n != 0 {
			c[i] = l + (c[i]-l)*l/(l-n)
		}
		if x > 1 && x-l != 0 {
			c[i] = l + (c[i]-l)*(1-l)/(x-l)
		}
	}
	return c
}

func sat(c [3]float32) float32 { return max(c[0], c[1], c[2]) - min(c[0], c[1], c[2]) }

func setSat(c [3]float32, s float32) [3]float32 {
	// the indexes of the max, mid and min components
	i0, i1, i2 := 0, 1, 2
	if c[i0] < c[i1] {
		i0, i1 = i1, i0
	}
	if c[i1] < c[i2] {
		i1, i2 = i2, i1
	}
	if c[i0] < c[i1] {
		i0, i1 = i1, i0
	}
	var out [3]float32
	if c[i0] > c[i2] {
		out[i1] = (c[i1] - c[i2]) * s / (c[i0] - c[i2])
		out[i0] = s
	}
	return out
}

// colorOp is a color filter function as an affine map of unpremultiplied
// sRGB (Filter Effects 1 §13: Chrome applies the shorthands in sRGB),
// clamped, and an alpha factor.
type colorOp struct {
	m [12]float32 // r' = m0 r + m1 g + m2 b + m3, ...
	a float32
}

// colorOpOf returns the map of a color filter function.
func colorOpOf(op layout.FilterOp) (colorOp, bool) {
	a := float32(math.Max(0, op.V))
	id := colorOp{m: [12]float32{1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0}, a: 1}
	mat := func(m [9]float64) colorOp {
		return colorOp{m: [12]float32{float32(m[0]), float32(m[1]), float32(m[2]), 0, float32(m[3]), float32(m[4]), float32(m[5]), 0,
			float32(m[6]), float32(m[7]), float32(m[8]), 0}, a: 1}
	}
	g := 1 - math.Min(1, float64(a))
	s := float64(a)
	switch op.Fn {
	case "invert":
		a = min(a, 1)
		return colorOp{m: [12]float32{1 - 2*a, 0, 0, a, 0, 1 - 2*a, 0, a, 0, 0, 1 - 2*a, a}, a: 1}, true
	case "brightness":
		return colorOp{m: [12]float32{a, 0, 0, 0, 0, a, 0, 0, 0, 0, a, 0}, a: 1}, true
	case "contrast":
		o := 0.5 - 0.5*a
		return colorOp{m: [12]float32{a, 0, 0, o, 0, a, 0, o, 0, 0, a, o}, a: 1}, true
	case "opacity":
		id.a = min(a, 1)
		return id, true
	case "grayscale":
		return mat([9]float64{0.2126 + 0.7874*g, 0.7152 - 0.7152*g, 0.0722 - 0.0722*g, 0.2126 - 0.2126*g, 0.7152 + 0.2848*g, 0.0722 - 0.0722*g,
			0.2126 - 0.2126*g, 0.7152 - 0.7152*g, 0.0722 + 0.9278*g}), true
	case "sepia":
		return mat([9]float64{0.393 + 0.607*g, 0.769 - 0.769*g, 0.189 - 0.189*g, 0.349 - 0.349*g, 0.686 + 0.314*g, 0.168 - 0.168*g,
			0.272 - 0.272*g, 0.534 - 0.534*g, 0.131 + 0.869*g}), true
	case "saturate":
		return mat([9]float64{0.213 + 0.787*s, 0.715 - 0.715*s, 0.072 - 0.072*s, 0.213 - 0.213*s, 0.715 + 0.285*s, 0.072 - 0.072*s,
			0.213 - 0.213*s, 0.715 - 0.715*s, 0.072 + 0.928*s}), true
	case "hue-rotate":
		r := op.V * math.Pi / 180
		c, sn := math.Cos(r), math.Sin(r)
		return mat([9]float64{0.213 + c*0.787 - sn*0.213, 0.715 - c*0.715 - sn*0.715, 0.072 - c*0.072 + sn*0.928,
			0.213 - c*0.213 + sn*0.143, 0.715 + c*0.285 + sn*0.140, 0.072 - c*0.072 - sn*0.283,
			0.213 - c*0.213 - sn*0.787, 0.715 - c*0.715 + sn*0.715, 0.072 + c*0.928 + sn*0.072}), true
	}
	return id, false
}

// applyColorOps runs the pixels of img through color functions, each
// clamped as Chrome clamps them.
func applyColorOps(img *image.RGBA, ops []colorOp) {
	if len(ops) == 0 {
		return
	}
	clamp := func(v float32) float32 { return max(0, min(1, v)) }
	var lastIn, lastOut [4]uint8
	have := false
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		row := img.Pix[img.PixOffset(b.Min.X, y):][:4*b.Dx()]
		for i := 0; i < len(row); i += 4 {
			px := [4]uint8{row[i], row[i+1], row[i+2], row[i+3]}
			if px[3] == 0 {
				continue
			}
			if have && px == lastIn {
				copy(row[i:i+4], lastOut[:])
				continue
			}
			al := float32(px[3]) / 255
			r, g, bl := float32(px[0])/255/al, float32(px[1])/255/al, float32(px[2])/255/al
			for _, o := range ops {
				m := &o.m
				r, g, bl = clamp(m[0]*r+m[1]*g+m[2]*bl+m[3]), clamp(m[4]*r+m[5]*g+m[6]*bl+m[7]), clamp(m[8]*r+m[9]*g+m[10]*bl+m[11])
				al *= o.a
			}
			out := [4]uint8{to8(r * al), to8(g * al), to8(bl * al), to8(al)}
			copy(row[i:i+4], out[:])
			lastIn, lastOut, have = px, out, true
		}
	}
}

// applyFilters runs a layer through filter functions, in order: sc is the
// scale of CSS px to device pixels, lin the transform of offsets; mirror:
// a blur reads the layer mirrored beyond its edges (a backdrop), else
// transparent.
func applyFilters(img *image.RGBA, ops []layout.FilterOp, sc float64, lin layout.Xform, mirror bool) {
	var run []colorOp
	flush := func() {
		applyColorOps(img, run)
		run = run[:0]
	}
	for _, op := range ops {
		if c, ok := colorOpOf(op); ok {
			run = append(run, c)
			continue
		}
		flush()
		switch op.Fn {
		case "blur":
			blurRGBA(img, op.V*sc, mirror)
		case "drop-shadow":
			sh := op.Shadow
			dx, dy := lin.Point(sh.X, sh.Y)
			dropShadow(img, dx, dy, sh.Blur*sc, sh.Color)
		}
	}
	flush()
}

// blurBoxes returns the box blurs whose three passes make a Gaussian blur
// of standard deviation sigma, as SVG 1.1 §15.17 (feGaussianBlur) gives
// them and Chrome (Skia) blurs: boxes of size d = ⌊σ·3·√(2π)/4 + 0.5⌋
// centered on the pixel when d is odd; else two of size d centered on its
// left and right edges, and one of size d + 1. off is how many pixels
// before the pixel a box starts.
func blurBoxes(sigma float64) (n int, size, off [3]int) {
	d := int(math.Floor(sigma*3*math.Sqrt(2*math.Pi)/4 + 0.5))
	if d <= 1 {
		return 0, size, off
	}
	if d%2 == 1 {
		r := (d - 1) / 2
		return 3, [3]int{d, d, d}, [3]int{r, r, r}
	}
	return 3, [3]int{d, d, d + 1}, [3]int{d / 2, d/2 - 1, d / 2}
}

// blurReach returns how far a blur of standard deviation sigma spreads
// paint, in pixels.
func blurReach(sigma float64) int {
	n, size, _ := blurBoxes(sigma)
	if n == 0 {
		return 0
	}
	return 3*size[2]/2 + 1
}

// blurRGBA blurs a premultiplied image in place (blurBoxes), reading
// beyond its edges transparent, or mirrored.
func blurRGBA(img *image.RGBA, sigma float64, mirror bool) {
	b := img.Bounds()
	blurPlane(img.Pix[img.PixOffset(b.Min.X, b.Min.Y):], img.Stride, b.Dx(), b.Dy(), 4, sigma, mirror)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		fixPremul(img.Pix[img.PixOffset(b.Min.X, y):][:4*b.Dx()])
	}
}

// blurPlane blurs w×h samples of ch channels (rows stride bytes apart)
// in place: the rows, then the columns, in strips of columns.
func blurPlane(pix []uint8, stride, w, h, ch int, sigma float64, mirror bool) {
	// Fixed layers such as a frosted header can cover the entire
	// viewport width in a single compositor job. The row and column
	// passes each split independently, with a barrier between them.
	if w*h >= 200_000 && ch == 4 && w >= 128 && h >= 8 {
		if workers := min(4, runtime.GOMAXPROCS(0)); workers > 1 {
			var row, col atomic.Int32
			parallel.Run(workers, func() {
				i := int(row.Add(1)) - 1
				y0, y1 := i*h/workers, (i+1)*h/workers
				blurRows(pix[y0*stride:], stride, w, y1-y0, ch, sigma, mirror)
			})
			parallel.Run(workers, func() {
				i := int(col.Add(1)) - 1
				x0, x1 := i*w/workers, (i+1)*w/workers
				blurColumns(pix[x0*ch:], stride, x1-x0, h, ch, sigma, mirror)
			})
			return
		}
	}
	blurRows(pix, stride, w, h, ch, sigma, mirror)
	blurColumns(pix, stride, w, h, ch, sigma, mirror)
}

func blurRows(pix []uint8, stride, w, h, ch int, sigma float64, mirror bool) {
	n, size, off := blurBoxes(sigma)
	if n == 0 || w == 0 || h == 0 {
		return
	}
	pad := blurReach(sigma)
	fb := floatBufs.Get().(*floatBuf)
	defer floatBufs.Put(fb)
	buf := fb.take(&fb.buf, (w+2*pad)*ch)
	tmp := fb.take(&fb.tmp, len(buf))
	for y := 0; y < h; {
		row := pix[y*stride:][:ch*w]
		// Adjacent identical rows need only one horizontal pass.
		last := y + 1
		for last < h && bytes.Equal(row, pix[last*stride:][:ch*w]) {
			last++
		}
		center := buf[ch*pad:][:ch*w]
		for i, v := range row {
			center[i] = float32(v)
		}
		blurPadding(buf, w, ch, pad, mirror)
		out := boxPasses(buf, tmp, ch, size, off)[ch*pad:][:ch*w]
		for i, v := range out {
			row[i] = round8(v)
		}
		y++
		for ; y < last; y++ {
			copy(pix[y*stride:], row)
		}
	}
}

// blurPadding extends a row or strip with the reflected edge pixels or
// zeroes. The buffers come from the same scratch pool as box shadows.
func blurPadding(buf []float32, n, ch, pad int, mirror bool) {
	if !mirror {
		clear(buf[:pad*ch])
		clear(buf[(pad+n)*ch:])
		return
	}
	for i := range pad {
		j := mirrorIndex(i, n)
		copy(buf[(pad-1-i)*ch:][:ch], buf[(pad+j)*ch:][:ch])
		copy(buf[(pad+n+i)*ch:][:ch], buf[(pad+n-1-j)*ch:][:ch])
	}
}

// Each channel is independent, so the final strip can leave its
// unused channels alone.
const blurStrip = 32

func blurColumns(pix []uint8, stride, w, h, ch int, sigma float64, mirror bool) {
	n, size, off := blurBoxes(sigma)
	if n == 0 || w == 0 || h == 0 {
		return
	}
	pad := blurReach(sigma)
	const sc = blurStrip
	fb := floatBufs.Get().(*floatBuf)
	defer floatBufs.Put(fb)
	buf := fb.take(&fb.buf, (h+2*pad)*sc)
	tmp := fb.take(&fb.tmp, len(buf))
	for x0 := 0; x0 < w*ch; x0 += sc {
		sw := min(sc, w*ch-x0)
		for y := 0; y < h; y++ {
			src := pix[y*stride+x0:][:sw]
			dst := buf[(y+pad)*sc:][:sw]
			for i, v := range src {
				dst[i] = float32(v)
			}
		}
		blurPadding(buf, h, sc, pad, mirror)
		out := boxStrip(buf, tmp, size, off, pad, h)
		for y := 0; y < h; y++ {
			row := pix[y*stride+x0:][:sw]
			o := out[(y+pad)*sc:][:sw]
			for i := range row {
				row[i] = round8(o[i])
			}
		}
	}
}

// boxStrip is boxPasses for a strip of columns. Work backwards from
// the rows to paint to find the range each pass needs from the one
// before it. The padding covers the extra row read by the last slide.
func boxStrip(buf, tmp []float32, size, off [3]int, pad, h int) []float32 {
	const sc = blurStrip
	type strip = [sc]float32
	in, out := buf, tmp
	start, end := pad, h+pad
	var starts, ends [3]int
	for i := 2; i >= 0; i-- {
		starts[i], ends[i] = start, end
		start -= off[i]
		end += size[i] - 1 - off[i]
	}
	for pass, d := range size {
		o := off[pass]
		inv := 1 / float64(d)
		var sums [sc]float64
		lo := starts[pass] - o
		for j := lo; j < lo+d; j++ {
			row := (*strip)(in[j*sc:])
			for c, v := range row {
				sums[c] += float64(v)
			}
		}
		for i := starts[pass]; i < ends[pass]; i++ {
			dst := (*strip)(out[i*sc:])
			add := (*strip)(in[(i-o+d)*sc:])
			sub := (*strip)(in[(i-o)*sc:])
			for c, v := range &sums {
				dst[c] = float32(v * inv)
				sums[c] = v + float64(add[c]) - float64(sub[c])
			}
		}
		in, out = out, in
	}
	return in
}

// mirrorIndex reflects an index outside [0, n) back into it (edge pixels
// repeated, as Skia's mirror tile mode).
func mirrorIndex(i, n int) int {
	p := 2 * n
	i %= p
	if i < 0 {
		i += p
	}
	if i >= n {
		i = p - 1 - i
	}
	return i
}

func round8(v float32) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v + 0.5)
}

// fixPremul keeps premultiplied colors within their alpha (rounding).
func fixPremul(row []uint8) {
	for i := 0; i+3 < len(row); i += 4 {
		a := row[i+3]
		row[i] = min(row[i], a)
		row[i+1] = min(row[i+1], a)
		row[i+2] = min(row[i+2], a)
	}
}

// boxPasses runs three box blurs over a signal of interleaved channels
// (zero beyond it), alternating between buf and tmp, and returns the
// result. It slides a window of sums along the signal, a sample (all its
// channels) at a time. Accumulate the float32 samples in float64 here
// and in boxStrip. Otherwise the rounding errors from earlier samples
// change the result when a partial repaint starts elsewhere.
func boxPasses(buf, tmp []float32, ch int, size, off [3]int) []float32 {
	switch ch {
	case 1:
		return boxPasses1(buf, tmp, size, off)
	case 4:
		return boxPasses4(buf, tmp, size, off)
	}
	in, out := buf, tmp
	n := len(buf) / ch
	sums := make([]float64, ch)
	for pass := 0; pass < 3; pass++ {
		d, o := size[pass], off[pass]
		inv := 1 / float64(d)
		clear(sums)
		// out[i] = Σ in[i-o .. i-o+d-1] / d
		for j := max(0, -o); j < min(n, d-o); j++ {
			row := in[j*ch : (j+1)*ch]
			for c, v := range row {
				sums[c] += float64(v)
			}
		}
		for i := 0; i < n; i++ {
			dst := out[i*ch : (i+1)*ch]
			sums := sums[:len(dst)]
			for c := range dst {
				dst[c] = float32(sums[c] * inv)
			}
			if j := i - o + d; j < n {
				row := in[j*ch : (j+1)*ch]
				for c, v := range row {
					sums[c] += float64(v)
				}
			}
			if j := i - o; j >= 0 {
				row := in[j*ch : (j+1)*ch]
				for c, v := range row {
					sums[c] -= float64(v)
				}
			}
		}
		in, out = out, in
	}
	return in
}

// boxPasses1 is boxPasses for one channel.
func boxPasses1(buf, tmp []float32, size, off [3]int) []float32 {
	in, out := buf, tmp
	n := len(buf)
	for pass := 0; pass < 3; pass++ {
		d, o := size[pass], off[pass]
		inv := 1 / float64(d)
		var sum float64
		for j := max(0, -o); j < min(n, d-o); j++ {
			sum += float64(in[j])
		}
		for i := range out[:n] {
			out[i] = float32(sum * inv)
			if j := i - o + d; j < n {
				sum += float64(in[j])
			}
			if j := i - o; j >= 0 {
				sum -= float64(in[j])
			}
		}
		in, out = out, in
	}
	return in
}

// boxPasses4 is boxPasses for pixels (four channels).
func boxPasses4(buf, tmp []float32, size, off [3]int) []float32 {
	in, out := buf, tmp
	n := len(buf) / 4
	for pass := 0; pass < 3; pass++ {
		d, o := size[pass], off[pass]
		inv := 1 / float64(d)
		var s0, s1, s2, s3 float64
		for j := max(0, -o); j < min(n, d-o); j++ {
			p := in[4*j : 4*j+4 : 4*j+4]
			s0, s1, s2, s3 = s0+float64(p[0]), s1+float64(p[1]), s2+float64(p[2]), s3+float64(p[3])
		}
		for i := 0; i < n; i++ {
			q := out[4*i : 4*i+4 : 4*i+4]
			q[0], q[1], q[2], q[3] = float32(s0*inv), float32(s1*inv), float32(s2*inv), float32(s3*inv)
			if j := i - o + d; j < n {
				p := in[4*j : 4*j+4 : 4*j+4]
				s0, s1, s2, s3 = s0+float64(p[0]), s1+float64(p[1]), s2+float64(p[2]), s3+float64(p[3])
			}
			if j := i - o; j >= 0 {
				p := in[4*j : 4*j+4 : 4*j+4]
				s0, s1, s2, s3 = s0-float64(p[0]), s1-float64(p[1]), s2-float64(p[2]), s3-float64(p[3])
			}
		}
		in, out = out, in
	}
	return in
}

// dropShadow draws a layer over its drop shadow (Filter Effects 1 §13.11):
// its alpha offset by (dx, dy) device pixels, blurred and colored.
func dropShadow(img *image.RGBA, dx, dy, sigma float64, col color.NRGBA) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w == 0 || h == 0 || col.A == 0 {
		return
	}
	ox, oy := int(math.Round(dx)), int(math.Round(dy))
	sh := image.NewAlpha(b)
	for y := 0; y < h; y++ {
		sy := y - oy
		if sy < 0 || sy >= h {
			continue
		}
		for x := 0; x < w; x++ {
			sx := x - ox
			if sx < 0 || sx >= w {
				continue
			}
			sh.Pix[y*sh.Stride+x] = img.Pix[sy*img.Stride+4*sx+3]
		}
	}
	blurPlane(sh.Pix, sh.Stride, w, h, 1, sigma, false)
	ca := float32(col.A) / 255
	cr, cg, cb := float32(col.R)*ca, float32(col.G)*ca, float32(col.B)*ca // premultiplied
	for y := 0; y < h; y++ {
		row := img.Pix[y*img.Stride:][:4*w]
		for x := 0; x < w; x++ {
			s := sh.Pix[y*sh.Stride+x]
			if s == 0 {
				continue
			}
			p := row[4*x : 4*x+4 : 4*x+4]
			// the shadow (c·αc·s) under the layer
			k := float32(s) / 255 * float32(255-p[3]) / 255
			p[0] = round8(float32(p[0]) + cr*k)
			p[1] = round8(float32(p[1]) + cg*k)
			p[2] = round8(float32(p[2]) + cb*k)
			p[3] = round8(float32(p[3]) + 255*ca*k)
		}
	}
}
