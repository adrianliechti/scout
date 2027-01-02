package browser

import (
	"errors"
	"hash/maphash"
	"image"
	"image/color"
	"math"
	"runtime"
	"slices"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/paint"
)

// A Renderer paints a page's viewport again and again into one image, as
// a window shows the page, repainting what changed since the frame before:
//
//   - when the viewport scrolled, the pixels move, and the strips the
//     scrolling uncovers and the fixed and sticky boxes are painted;
//   - when the layout changed, the display items that differ from the
//     frame before (in what they paint, where, or in paint order) are
//     painted, where they were and where they are;
//   - when nothing changed, nothing is;
//   - and when most of it changed, the whole viewport is, in parallel
//     bands.
//
// Images are fetched in the background: a frame shows the ones loaded, and
// the Renderer calls its onChange function when more have.
type Renderer struct {
	page     *Page
	parallel int
	loader   imageLoader

	// the last frame (on the page's event loop)
	img    *image.RGBA
	ctx    *Context
	tree   *layout.Tree
	sx, sy float64
	scale  float64
	items  []itemSig // its display items
	images uint64
	frames uint64 // the frames' documents (framesRevision)
	canvas uint64 // its canvas background's signature
	sticky bool   // its layout has sticky boxes
	live   bool   // it has canvases in view
	nonce  uint64

	selection paint.TextSelection
	highlight *paint.Highlight
}

// RenderOptions say how to render a frame.
type RenderOptions struct {
	// Scale is the device scale factor (0: the page's, see
	// SetDeviceScaleFactor).
	Scale float64
	// Full repaints the whole viewport.
	Full bool
	// Live blinks the text caret and repaints the canvases in view whose
	// bitmaps changed. The frame's damage includes them.
	Live bool
}

// RenderFrame is a rendered viewport.
type RenderFrame struct {
	// Image is the viewport, at Scale device pixels per CSS px. The
	// Renderer paints the next frame into the same image: it is valid
	// until the next call of Render.
	Image *image.RGBA
	Scale float64
	// Shift is how far the pixels of the frame before moved, in device
	// pixels: the viewport scrolled by -Shift. Pixels moved beyond the
	// image are gone.
	Shift image.Point
	// Damage are the areas of Image painted afresh, after the shift. A
	// view that keeps a copy of the image moves its pixels by Shift, then
	// copies the damaged areas. A frame with no damage and no shift is the
	// frame before.
	Damage []image.Rectangle
}

// Changed reports whether the frame differs from the frame before.
func (f RenderFrame) Changed() bool { return len(f.Damage) > 0 || f.Shift != (image.Point{}) }

// NewRenderer returns a renderer of p's viewport. onChange, if not nil, is
// called from another goroutine when images the page shows have loaded,
// and a new frame would show them.
func (p *Page) NewRenderer(onChange func()) *Renderer {
	p.painted.Store(true)
	return &Renderer{page: p, parallel: runtime.GOMAXPROCS(0), loader: newImageLoader(p, onChange)}
}

// gutterMoved reports whether the viewport clip in the document changed.
// Scrolling parallel to a gutter can still reuse the usual pixels.
func gutterMoved(old, tree *layout.Tree, dx, dy float64) bool {
	view, vp := tree.Scrollport(), tree.Viewport
	if old != nil && old != tree && old.Scrollport() != view && (old.Scrollport() != old.Viewport || view != vp) {
		return true
	}
	return dx != 0 && view.W != vp.W || dy != 0 && view.H != vp.H
}

// Render paints the next frame. It is for one goroutine at a time: the
// frame's image is the one the next call paints into.
func (r *Renderer) Render(o RenderOptions) (RenderFrame, error) {
	var f RenderFrame
	var err error
	perr := r.page.Do(func(c *Context) {
		if c == nil {
			err = errors.New("render: no document")
			return
		}
		f, err = r.frame(c, o)
	})
	if perr != nil {
		return RenderFrame{}, perr
	}
	return f, err
}

// frame paints the next frame on the event loop, and starts fetching the
// images it lacks.
func (r *Renderer) frame(c *Context, o RenderOptions) (RenderFrame, error) {
	r.loader.merge(c) // (the images that arrived, before the layout)
	c.page.liveFrame = o.Live
	selection := c.fieldSelection(o.Live)
	tree := c.layoutTree() // (moves sticky boxes to the scroll position)
	if tree == nil || tree.Root == nil {
		return RenderFrame{}, errors.New("render: no document")
	}
	scale := o.Scale
	if scale <= 0 {
		scale = c.page.deviceScale
	}
	if scale <= 0 || math.IsNaN(scale) {
		scale = 1
	}
	highlight := c.highlight(o.Live)
	sx, sy := c.windowScroll()
	opt := paint.Options{
		ScrollX:       sx,
		ScrollY:       sy,
		Scale:         scale,
		Highlight:     highlight,
		Image:         c.paintImages(nil, scale, 0, nil),
		URLImage:      c.lyState().paintable,
		Refs:          c.svgRefs,
		MediaControls: c.mediaControls,
		Checked:       c.isChecked,
		Selection:     selection,
		Parallel:      r.parallel,
	}
	w, h := paint.Size(tree, opt)
	bounds := image.Rect(0, 0, w, h)

	// (a frame's document changed out of sight: paint everything)
	stale := r.loader.takeMerged() || gutterMoved(r.tree, tree, sx-r.sx, sy-r.sy)
	full := o.Full || stale || r.img == nil || r.img.Bounds() != bounds || c != r.ctx || scale != r.scale || highlight.Dims() != r.highlight.Dims()
	images := c.sampleImages(time.Now(), 0)
	opt.Progress = c.lyState().busy.phase
	frames := c.framesRevision(0)
	layoutChanged := tree != r.tree || frames != r.frames || r.selection != selection
	changed := layoutChanged || images != r.images
	shown := r.highlight
	r.images, r.frames = images, frames
	r.selection, r.highlight = selection, highlight
	if !full && !changed && highlight != shown && !r.sticky {
		// only what is selected, or the caret, changed
	} else if highlight != shown {
		changed = true
	} else if !full && !changed && sx == r.sx && sy == r.sy {
		// (sticky boxes move with the scroll position only)
		f := RenderFrame{Image: r.img, Scale: scale}
		if o.Live && r.live {
			f.Damage = r.repaintLive(c, tree, opt)
		}
		return f, nil
	}
	r.loader.update(c, full || layoutChanged || sx != r.sx || sy != r.sy)

	// the pixels move with the document when it scrolled by whole pixels
	var shift image.Point
	if !full && (sx != r.sx || sy != r.sy) {
		dx, dy := (r.sx-sx)*scale, (r.sy-sy)*scale
		shift = image.Pt(int(math.Round(dx)), int(math.Round(dy)))
		if math.Abs(dx-float64(shift.X)) > 1e-6 || math.Abs(dy-float64(shift.Y)) > 1e-6 || abs(shift.X) >= w || abs(shift.Y) >= h {
			full = true // a shift by part of a pixel, or past the image
		}
	}

	var items []itemSig
	canvas := canvasSig(c.lyState(), tree)
	if !full && !changed && !r.sticky {
		// the same layout, scrolled: the same items, moved along
		items = make([]itemSig, len(r.items))
		for i, it := range r.items {
			if !it.fixed {
				it.area = it.area.Add(shift)
			}
			items[i] = it
		}
	} else {
		items = r.signatures(c, tree, opt)
	}
	if canvas != r.canvas || shift != (image.Point{}) && paint.CanvasSource(tree).FixedBackground() {
		full = true // the canvas background changed
	}

	var damage []image.Rectangle
	if !full && !changed && highlight != shown {
		damage = rehighlight(items, tree, opt, shown, func(it *itemSig, a image.Rectangle) image.Rectangle { return a })
	}
	if !full {
		switch {
		case shift.Y < 0:
			damage = append(damage, image.Rect(0, h+shift.Y, w, h))
		case shift.Y > 0:
			damage = append(damage, image.Rect(0, 0, w, shift.Y))
		}
		switch {
		case shift.X < 0:
			damage = append(damage, image.Rect(w+shift.X, 0, w, h))
		case shift.X > 0:
			damage = append(damage, image.Rect(0, 0, shift.X, h))
		}
		if shift != (image.Point{}) {
			// the fixed and sticky boxes, where they were (moved along)
			// and where they are
			for _, it := range r.items {
				if it.moves {
					damage = append(damage, it.area.Add(shift))
				}
			}
			for _, it := range items {
				if it.moves {
					damage = append(damage, it.area)
				}
			}
		}
		if changed {
			damage = append(damage, diffItems(r.items, items, shift)...)
		}
		if o.Live {
			// (items moved along keep the versions they were signed with)
			damage = append(damage, redrawn(c, items)...)
		}
		if len(damage) > 0 {
			damage = withBackdrops(damage, nil, paint.BackdropAreas(tree.DisplayList(), tree, opt))
		}
		damage = coalesce(damage, bounds)
		area := 0
		for _, d := range damage {
			area += d.Dx() * d.Dy()
		}
		if area > w*h*3/5 {
			full = true // as fast in one go
		}
	}

	f := RenderFrame{Scale: scale}
	if full {
		if r.img == nil || r.img.Bounds() != bounds {
			r.img = image.NewRGBA(bounds)
		}
		paint.PaintInto(r.img, bounds, tree, opt)
		f.Damage = []image.Rectangle{bounds}
	} else {
		shiftImage(r.img, shift.X, shift.Y)
		for _, d := range damage {
			paint.PaintInto(r.img, d, tree, opt)
		}
		f.Shift, f.Damage = shift, damage
	}
	f.Image = r.img
	r.ctx, r.tree, r.sx, r.sy, r.scale = c, tree, sx, sy, scale
	r.items, r.canvas = items, canvas
	r.live = false
	for _, it := range items {
		if it.canvas != nil && it.area.Overlaps(bounds) {
			r.live = true
			break
		}
	}
	return f, nil
}

// withBackdrops adds to damage what the areas above it that filter what is
// below them (paint.BackdropAreas) make of it, and those above them, and what
// they make of below, which is painted somewhere else.
func withBackdrops(damage, below []image.Rectangle, areas []paint.BackdropArea) []image.Rectangle {
	n := len(damage)
	for _, a := range areas {
		var rs []image.Rectangle
		for _, d := range below {
			if r := a.Changed(d); !r.Empty() {
				rs = append(rs, r)
			}
		}
		for _, d := range damage {
			if r := a.Changed(d); !r.In(d) {
				rs = append(rs, r)
			}
		}
		if len(rs) > 4 {
			for _, r := range rs[1:] {
				rs[0] = rs[0].Union(r)
			}
			rs = rs[:1]
		}
		for _, r := range rs {
			if !slices.ContainsFunc(damage[n:], r.In) {
				damage = append(damage, r)
			}
		}
	}
	return damage
}

// repaintLive repaints the canvases of the frame whose bitmaps changed,
// and what filters them from above, and returns where.
func (r *Renderer) repaintLive(c *Context, tree *layout.Tree, opt paint.Options) []image.Rectangle {
	areas := redrawn(c, r.items)
	if len(areas) == 0 {
		return nil
	}
	areas = coalesce(withBackdrops(areas, nil, paint.BackdropAreas(tree.DisplayList(), tree, opt)), r.img.Bounds())
	for _, a := range areas {
		paint.PaintInto(r.img, a, tree, opt)
	}
	return areas
}

// redrawn returns the areas of the canvases among items whose bitmaps
// changed since they were painted, and records that they are painted now.
func redrawn(c *Context, items []itemSig) []image.Rectangle {
	var areas []image.Rectangle
	for i := range items {
		if items[i].redrawn(c) {
			areas = append(areas, items[i].area)
		}
	}
	return areas
}

// itemSig is a display item as painted in a frame: what it paints and
// where.
type itemSig struct {
	sig   uint64          // its content, geometry, style, clip, transform, opacity, highlight
	base  uint64          // sig without the highlight
	area  image.Rectangle // where it may paint in the frame's image (beyond it too)
	index int             // its index in the display list
	reach int             // how far the filters it is in move it (device px)
	fixed bool            // it stays in the viewport when the document scrolls
	moves bool            // it moves otherwise than the document (fixed, sticky)
	far   bool            // it is not signed (signItems)
	refs  bool            // an effect it is in is an SVG element's (paint.Options.Refs)
	solid bool            // a flat, unclipped fill, opaque up to its edges
	// canvas is a canvas element's, or a frame's: what it shows changes
	// without the layout, when its bitmap (one in the frame's document)
	// does; drawn is the version of the bitmap
	// painted (canvasVersion)
	canvas *html.Node
	drawn  uint64
	flat   *flatSig // what it paints, if that is a plain rectangle
}

// flatSig signs an item that fills a rectangle with one color: how, and
// where. Where two of them that differ in their edges overlap, they paint
// the same.
type flatSig struct {
	sig   uint64
	edges [4][2]float64 // the box's, and those of what clips it (top, right, bottom, left)
}

// flatOf returns what an item of b paints if it is the plain background of
// a box: nil else.
func flatOf(b *layout.Box, it *layout.DisplayItem, a *paint.ItemArea, dy float64) *flatSig {
	st := b.Style
	if it.Kind != layout.ItemBox || st.BgColor.A == 0 || st.BgClip != layout.AreaBorder || len(st.BgLayers) > 0 || len(a.Effects) > 0 ||
		paint.HasBorder(b) || len(st.BoxShadow) > 0 || st.NativeAppearance || st.ColumnRule.Width > 0 ||
		st.Radius != [4]layout.Corner{} || !it.Xform.IsIdentity() || it.Clips != nil && it.Clips.Shaped != nil ||
		b.TablePart() || b.CollapsedBorders() || b.HiddenCell() || len(b.Pieces()) > 0 || b.BehindCell() != [4]*layout.Box{} {
		return nil
	}
	if _, _, legend := b.LegendGap(); legend {
		return nil
	}
	if _, caption := b.CaptionInset(); caption {
		return nil
	}
	h := newSig()
	h.color(st.BgColor)
	h.f64(a.Alpha)
	h.bool(b.Fixed())
	r, c := b.BorderBox(), it.Clip
	r.Y -= dy
	if it.Clipped {
		c.Y -= dy
	} else {
		c = layout.Rect{}
	}
	return &flatSig{h.h, [4][2]float64{{r.Y, c.Y}, {r.X + r.W, c.X + c.W}, {r.Y + r.H, c.Y + c.H}, {r.X, c.X}}}
}

// resized returns where what an item paints changes when it takes the
// place of another in the frame before, whose area is was: all it and the
// other cover, but for what is inside of both where both are flat.
func (it *itemSig) resized(old *itemSig, was image.Rectangle) []image.Rectangle {
	if it.flat == nil || old.flat == nil || it.flat.sig != old.flat.sig {
		return []image.Rectangle{was, it.area}
	}
	// (the areas are 2 px larger than what is painted, whose edges may
	// have antialiasing)
	const edge = 4
	all, in := was.Union(it.area), was.Intersect(it.area)
	a, b := &old.flat.edges, &it.flat.edges
	if a[0] != b[0] {
		in.Min.Y += edge
	}
	if a[1] != b[1] {
		in.Max.X -= edge
	}
	if a[2] != b[2] {
		in.Max.Y -= edge
	}
	if a[3] != b[3] {
		in.Min.X += edge
	}
	if in.Empty() {
		return []image.Rectangle{was, it.area}
	}
	return []image.Rectangle{
		{Min: all.Min, Max: image.Pt(all.Max.X, in.Min.Y)},
		{Min: image.Pt(all.Min.X, in.Max.Y), Max: all.Max},
		{Min: image.Pt(all.Min.X, in.Min.Y), Max: image.Pt(in.Min.X, in.Max.Y)},
		{Min: image.Pt(in.Max.X, in.Min.Y), Max: image.Pt(all.Max.X, in.Max.Y)},
	}
}

// redrawn reports whether the item is a canvas whose bitmap changed since
// it was painted, and records that it is painted now.
func (it *itemSig) redrawn(c *Context) bool {
	if it.canvas == nil {
		return false
	}
	v := c.canvasVersion(it.canvas)
	if v == it.drawn {
		return false
	}
	it.drawn = v
	return true
}

// signBuf is memory for signItems.
type signBuf struct {
	areas []paint.ItemArea
	sigs  []itemSig
}

// signatures returns the items of a frame, and records whether the layout
// has sticky boxes.
func (r *Renderer) signatures(c *Context, t *layout.Tree, opt paint.Options) []itemSig {
	r.sticky = t.Scroll(opt.ScrollX, opt.ScrollY) // (the position it has)
	var sticky map[*layout.Box]bool               // the sticky boxes and what is in them
	if r.sticky {
		sticky = map[*layout.Box]bool{}
		t.Root.Walk(func(b *layout.Box) bool {
			if b.Style == nil || b.Style.Position != layout.PositionSticky {
				return true
			}
			b.Walk(func(d *layout.Box) bool {
				sticky[d] = true
				return true
			})
			return false
		})
	}
	out := signItems(c, t, opt, &r.nonce, nil, image.Rectangle{}, &signBuf{})
	list := t.DisplayList()
	for k := range out {
		if b := list[out[k].index].Box; b != nil {
			out[k].moves = b.Fixed() || sticky[b] || b.FixedBackground()
		}
	}
	return out
}

// signItems returns the signatures of the display items that paint, in
// paint order, and where they paint in the image opt renders. offset, if
// not nil, returns an offset (CSS px) the geometry of a box's items is
// signed without, if the compositor moves the box: it is the same item
// wherever it moved. For document tiles only the signature loses the
// offset: damage is still tracked in document pixels. nonce counts the
// items that differ in every frame. Items above and below near, if it
// is not empty, are not signed: they are
// far (but for the few that are more than their signature to the
// compositor). The result is in buf's memory.
func signItems(c *Context, t *layout.Tree, opt paint.Options, nonce *uint64, offset func(b *layout.Box) (dx, dy float64, moves bool), near image.Rectangle, buf *signBuf) []itemSig {
	list := t.DisplayList()
	areas := paint.AppendItemAreas(buf.areas[:0], t, opt)
	defer func() {
		clear(areas) // (their boxes)
		buf.areas = areas
	}()
	ly := c.lyState()
	loaded := ly.signImage
	canvas := paint.CanvasSource(t)
	if cap(buf.sigs) < len(areas) {
		buf.sigs = make([]itemSig, len(areas)+len(areas)/16)
	}
	out := buf.sigs[:len(areas)]
	// what the SVG elements that effects reference paint
	refs := map[*html.Node]uint64{}
	referenced := func(h *sigHash, b *layout.Box, id string) {
		n := b.Node
		for p := b.Parent; n == nil && p != nil; p = p.Parent {
			n = p.Node
		}
		t := c.svgTarget(n, id)
		if t == nil {
			h.u64(0)
			return
		}
		s, ok := refs[t]
		if !ok {
			rh := newSig()
			if !svgSig(&rh, c, t) {
				*nonce++
				rh.u64(*nonce)
			}
			rh.bool(c.svgLaid(t))
			s = rh.h
			refs[t] = s
		}
		h.u64(s)
	}
	for k, a := range areas {
		it := &list[a.Index]
		b := it.Box
		var dx, dy float64
		fixed, moves := b != nil && b.Fixed(), false
		if offset != nil && b != nil {
			dx, dy, moves = offset(b)
		}
		if len(a.Effects) == 0 && it.Kind != layout.ItemReplaced {
			nothing := a.Area.Empty()
			far := !nothing && !fixed && !moves && !near.Empty() && (a.Area.Max.Y <= near.Min.Y || a.Area.Min.Y >= near.Max.Y)
			if nothing || far {
				// like any other such item
				out[k] = itemSig{base: noSig, sig: highlightSig(noSig, opt.Highlight, it), area: a.Area, index: a.Index, fixed: fixed, far: far}
				continue
			}
		}
		rect := func(h *sigHash, r layout.Rect) {
			r.X -= dx
			r.Y -= dy
			h.rect(r)
		}
		h := newSig()
		h.u64(uint64(it.Kind))
		h.u64(uint64(it.Frag))
		h.f64(a.Alpha)
		refd := false
		for _, e := range a.Effects {
			// the effect groups it is in: their filters, shapes, blending
			// and geometry
			h.ptr(e.Style)
			e.Style.Refs(func(id string) {
				refd = true
				referenced(&h, e, id)
			})
			for i := range e.Style.MaskLayers {
				loaded(&h, e.Style.MaskLayers[i].URL)
			}
			rect(&h, e.BorderBox())
			h.f64s(e.Margin[:])
			h.f64s(e.Border[:])
			h.f64s(e.Padding[:])
		}
		h.bool(it.Clipped)
		if it.Clipped {
			h.transformed(moves, it.Clip.X-dx, it.Clip.Y-dy, it.Clip.W, it.Clip.H)
		}
		h.xform(it.Xform, dx, dy, moves)
		if b != nil {
			h.ptr(b.Node)
			h.str(b.Pseudo)
			if b.Node == nil && b.Parent != nil {
				// an anonymous box's style, inherited from its parent's,
				// is made anew by every layout
				h.ptr(b.Parent.Style)
			} else {
				h.ptr(b.Style)
			}
			h.bool(b.Fixed())
			rect(&h, b.BorderBox())
			h.f64s(b.Border[:])
			h.f64s(b.Padding[:])
			for cl := it.Clips; cl != nil; cl = cl.Up {
				if len(a.Effects) == 0 { // (else also what Clip has: the group's filters see beyond its clips)
					if cl = cl.Shaped; cl == nil {
						break
					}
				}
				rect(&h, cl.Rect)
				h.xform(cl.Xform, dx, dy, moves)
				if cl.Round {
					rect(&h, cl.Box.BorderBox())
					h.ptr(cl.Box.Style)
					h.f64s(cl.Box.Border[:])
				}
			}
			switch it.Kind {
			case layout.ItemBox, layout.ItemInline:
				for _, l := range b.Style.BgLayers {
					loaded(&h, l.URL)
				}
				for _, l := range b.Style.MaskLayers {
					loaded(&h, l.URL)
				}
				if bi := b.Style.BorderImage; bi != nil {
					loaded(&h, bi.Image.URL)
				}
			}
			switch it.Kind {
			case layout.ItemBox:
				// The body can gain or lose its own background just
				// because the root's changed.
				h.bool(b == canvas)
				if part, whole, ok := b.Piece(it.Frag); ok {
					rect(&h, part)
					rect(&h, whole)
				}
				b.ColumnRules(func(r layout.Rect) { rect(&h, r) })
				for _, part := range b.BehindCell() {
					if part == nil || part.Style.BgColor.A == 0 && len(part.Style.BgLayers) == 0 {
						continue
					}
					h.ptr(part.Style)
					rect(&h, part.BorderBox())
					for _, l := range part.Style.BgLayers {
						loaded(&h, l.URL)
					}
				}
			case layout.ItemResizer:
				r, _, _, _ := b.Resizer()
				rect(&h, r)
			case layout.ItemOutline:
				for _, r := range b.OutlineRects() {
					rect(&h, r)
				}
			case layout.ItemTableBorders:
				b.TableBorders(it.Frag, func(t layout.TableBorder) {
					rect(&h, t.Rect)
					h.u64(uint64(t.Side)<<8 | uint64(t.Style))
					h.u64(uint64(t.Color.R)<<24 | uint64(t.Color.G)<<16 | uint64(t.Color.B)<<8 | uint64(t.Color.A))
				})
			case layout.ItemInline, layout.ItemText:
				if it.Frag < len(b.Frags) {
					fr := &b.Frags[it.Frag]
					rect(&h, fr.Rect)
					h.f64(fr.Baseline - dy)
					h.str(fr.Text)
					h.f64(fr.WordGap)
					h.bool(fr.First)
					h.bool(fr.Last)
					if c := fr.Cut; c != nil {
						h.u64(uint64(c.From)<<32 | uint64(c.To))
						h.f64(c.Off)
						h.f64(c.W)
					}
				}
			case layout.ItemMark:
				r, _ := b.MarkRect(it.Frag)
				rect(&h, r)
				h.f64(b.Lines[it.Frag].Baseline - dy)
			case layout.ItemMarker:
				if m := b.Marker; m != nil {
					h.str(m.Text)
					h.f64(m.X - dx)
					h.f64(m.Y - dy)
					h.ptr(m.Font)
					h.bool(m.Oblique)
					h.f64(m.Size)
					h.u64(uint64(m.Bullet))
					rect(&h, m.BulletR)
					h.ptr(m.Style)
					loaded(&h, b.Style.ListStyleImage)
				}
			case layout.ItemReplaced:
				replacedSig(&h, c, b, nonce)
				if b.Field != nil {
					sx, sy := b.ScrollOffset()
					h.f64(sx)
					h.f64(sy)
					if sel := opt.Selection; sel.Node == b.Node {
						h.u64(uint64(sel.Start))
						h.u64(uint64(sel.End))
					}
				}
				loaded(&h, b.Style.ContentImage)
			}
		}
		area := a.Area
		if moves && (dx != 0 || dy != 0) {
			area = area.Sub(image.Pt(int(math.Round(dx*opt.Scale)), int(math.Round(dy*opt.Scale))))
		}
		out[k] = itemSig{base: h.h, sig: highlightSig(h.h, opt.Highlight, it), area: area, index: a.Index, reach: a.Reach, fixed: fixed, refs: refd}
		if it.Kind == layout.ItemReplaced && b != nil && b.Pseudo == "" && b.Node != nil && (isHTMLTag(b.Node, "canvas") || isFrameElement(b.Node)) {
			out[k].canvas, out[k].drawn = b.Node, c.canvasVersion(b.Node)
		}
		if b != nil && b != canvas && out[k].sig == out[k].base { // (without a highlight)
			out[k].flat = flatOf(b, it, &a, dy)
			if out[k].flat != nil && !it.Clipped && a.Alpha == 1 && b.Style.BgColor.A == 255 && len(b.Style.MaskLayers) == 0 {
				// A fixed or sticky layer snaps the box to its own pixel
				// grid. Don't rely on a fractional edge to cover a pixel.
				out[k].solid = !fixed && !moves || pixelAligned(b.BorderBox().Translate(-dx, -dy), opt.Scale)
			}
		}
	}
	return out
}

func pixelAligned(r layout.Rect, scale float64) bool {
	aligned := func(x float64) bool { return x*scale == math.Round(x*scale) }
	return aligned(r.X) && aligned(r.Y) && aligned(r.W) && aligned(r.H)
}

// highlightSig adds the selection, the caret and the matches of a search that
// an item shows to its signature.
func highlightSig(base uint64, hl *paint.Highlight, it *layout.DisplayItem) uint64 {
	b := it.Box
	if hl == nil || b == nil || b.Node == nil || b.Pseudo != "" {
		return base
	}
	h := sigHash{h: base}
	switch it.Kind {
	case layout.ItemReplaced:
		if col, ok := hl.Tint[b.Node]; ok {
			h.color(col)
		}
		if hl.Dims() && hl.Find.Frames[b.Node] {
			h.bool(true)
		}
	case layout.ItemBox, layout.ItemText:
		if sp := hl.Span(b.Node, it.Frag); sp != nil {
			h.rect(sp.Rect)
			h.color(sp.Background)
			h.bool(sp.Keep)
			h.color(sp.Color)
		}
		if k := hl.CaretIn(b.Node, it.Frag); k != nil {
			h.rect(k.Rect)
			h.color(k.Color)
		}
		for _, m := range hl.MarksIn(b.Node, it.Frag) {
			h.rect(m.Rect)
			h.bool(m.Current)
			h.bool(m.Before)
			h.bool(m.After)
		}
	}
	return h.h
}

// rehighlight signs the items of a frame again whose highlight is another
// than the frame before's, old, with everything else the same. It returns
// where they paint; at moves an item's area to where its area is in items.
func rehighlight(items []itemSig, t *layout.Tree, opt paint.Options, old *paint.Highlight, at func(it *itemSig, area image.Rectangle) image.Rectangle) []image.Rectangle {
	nodes := opt.Highlight.Changed(old)
	if len(nodes) == 0 {
		return nil
	}
	var damage []image.Rectangle
	list := t.DisplayList()
	area := paint.HighlightAreas(t, opt)
	for k := range items {
		s := &items[k]
		it := &list[s.index]
		if it.Box == nil || !nodes[it.Box.Node] {
			continue
		}
		sig := highlightSig(s.base, opt.Highlight, it)
		if sig == s.sig {
			continue
		}
		s.sig = sig
		if a := area(it); !a.Empty() {
			s.area = s.area.Union(at(s, a.Inset(-s.reach)))
		}
		damage = append(damage, s.area)
	}
	return damage
}

// replacedSig adds what a replaced element shows to its signature: the
// image of a URL, its animation frame and whether it is loaded,
// the checkedness of a control, the layout and highlight of a frame's document, an
// inline SVG document's elements and their styles (a video: its poster, or
// nothing while a video layer shows its frames); very large SVG documents,
// painted from what the layout does not show, differ in every frame. (A
// canvas's bitmap is not signed: diffItems compares itemSig.drawn.)
func replacedSig(h *sigHash, c *Context, b *layout.Box, nonce *uint64) {
	n := b.Node
	if n == nil || b.Pseudo != "" {
		return
	}
	switch {
	case n.Namespace == "svg" && svgSig(h, c, n):
	case isHTMLTag(n, "canvas"):
	case n.Namespace == "svg":
		*nonce++
		h.u64(*nonce)
	case isFrameElement(n):
		if f := c.frameOf(n); f != nil && f.ctx != nil && !f.ctx.disposed {
			cc := f.ctx
			h.ptr(cc)
			h.ptr(cc.layoutTree())
			h.u64(cc.lyState().subtreeRevision)
			x, y := cc.windowScroll()
			h.f64(x)
			h.f64(y)
			h.ptr(cc.highlight(c.page.liveFrame))
			h.u64(cc.framesRevision(1)) // (and in its frames)
		}
	default:
		if isMediaElement(n) {
			c.signControls(h, n)
		}
		u := c.replacedURL(n)
		h.str(u)
		if u != "" {
			ly := c.lyState()
			ly.signImage(h, u)
			if k := ly.keptImage(n, u); k != "" {
				h.str(k)
				ly.signImage(h, k)
			}
		}
		h.bool(c.isChecked(n))
		if isTag(n, "progress", "meter", "input", "img") {
			// (value, min, max, low, high, optimum, type, alt)
			for _, a := range n.Attr {
				h.str(a.Key)
				h.str(a.Val)
			}
			if b := &c.lyState().busy; n.Data == "progress" && len(b.nodes) > 0 {
				h.f64(b.phase)
			}
		}
	}
}

// canvasSig signs what paints the canvas. Only a background image
// depends on the size and position of its source box.
func canvasSig(ly *lyState, t *layout.Tree) uint64 {
	h := newSig()
	h.color(paint.CanvasColor(t))
	if b := paint.CanvasSource(t); b != nil {
		h.color(b.Style.BgColor)
		if len(b.Style.BgLayers) > 0 {
			h.ptr(b.Style)
			h.rect(b.BorderBox())
			h.f64s(b.Border[:])
			h.f64s(b.Padding[:])
			for _, l := range b.Style.BgLayers {
				ly.signImage(&h, l.URL)
			}
		}
	}
	return h.h
}

// diffItems returns the areas of the items of a frame that are not in the
// frame before, in the same order, and of the items of the frame before
// that are not in it, moved by shift. Items without a signature are passed
// by.
func diffItems(old, cur []itemSig, shift image.Point) []image.Rectangle {
	// most frames change a few items: what is the same before and after
	// them needs no index
	same := func(a, b itemSig) bool { return a.sig == b.sig && a.drawn == b.drawn }
	at := 0
	for at < len(old) && at < len(cur) && same(old[at], cur[at]) {
		at++
	}
	old, cur = old[at:], cur[at:]
	for len(old) > 0 && len(cur) > 0 && same(old[len(old)-1], cur[len(cur)-1]) {
		old, cur = old[:len(old)-1], cur[:len(cur)-1]
	}
	if len(old) == 0 && len(cur) == 0 {
		return nil
	}
	// Index the first occurrence of each signature, linking duplicates
	// in paint order instead of allocating a slice for every item. The
	// positions are one-based, so a missing key ends the chain.
	type positions struct {
		first map[uint64]int32
		more  []int32
	}
	index := func(items []itemSig) positions {
		n := 0
		for i := range items {
			if items[i].sig != noSig {
				n++
			}
		}
		p := positions{first: make(map[uint64]int32, n)}
		for i := len(items) - 1; i >= 0; i-- {
			sig := items[i].sig
			if sig == noSig {
				continue
			}
			if k := p.first[sig]; k != 0 {
				if p.more == nil {
					p.more = make([]int32, len(items))
				}
				p.more[i] = k
			}
			p.first[sig] = int32(i + 1)
		}
		return p
	}
	// The two cursors only advance. An occurrence passed once won't
	// be looked up again.
	next := func(p positions, sig uint64, i int) int {
		k := p.first[sig]
		if k != 0 && int(k) <= i {
			for k != 0 && int(k) <= i {
				if p.more == nil {
					return -1
				}
				k = p.more[k-1]
			}
			p.first[sig] = k
		}
		return int(k) - 1
	}
	oldAt, curAt := index(old), index(cur)
	var out []image.Rectangle
	gone := func(it itemSig) { out = append(out, it.area.Add(shift)) }
	came := func(it itemSig) { out = append(out, it.area) }
	signed := func(items []itemSig, i int) int {
		for i < len(items) && items[i].sig == noSig {
			i++
		}
		return i
	}
	i, j := 0, 0
	for {
		i, j = signed(old, i), signed(cur, j)
		if i >= len(old) || j >= len(cur) {
			break
		}
		if old[i].sig == cur[j].sig {
			if old[i].drawn != cur[j].drawn {
				came(cur[j]) // a canvas whose bitmap changed
			}
			i++
			j++
			continue
		}
		k := next(oldAt, cur[j].sig, i) // cur[j] further on in old
		l := next(curAt, old[i].sig, j) // old[i] further on in cur
		switch {
		case k >= 0 && (l < 0 || k-i <= l-j):
			for ; i < k; i = signed(old, i+1) {
				gone(old[i])
			}
		case l >= 0:
			for ; j < l; j = signed(cur, j+1) {
				came(cur[j])
			}
		default:
			for _, r := range cur[j].resized(&old[i], old[i].area.Add(shift)) {
				if !r.Empty() {
					out = append(out, r)
				}
			}
			i++
			j++
		}
	}
	for ; i < len(old); i = signed(old, i+1) {
		gone(old[i])
	}
	for ; j < len(cur); j = signed(cur, j+1) {
		came(cur[j])
	}
	return out
}

// sigHash hashes the parts of a signature (FNV-1a over 64-bit words).
type sigHash struct{ h uint64 }

func newSig() sigHash { return sigHash{h: noSig} }

// noSig is the signature of nothing.
const noSig = 14695981039346656037

func (s *sigHash) u64(v uint64) {
	s.h ^= v
	s.h *= 1099511628211
}

func (s *sigHash) f64(v float64) { s.u64(math.Float64bits(v)) }

func (s *sigHash) f64s(v []float64) {
	for _, f := range v {
		s.f64(f)
	}
}

func (s *sigHash) bool(v bool) {
	if v {
		s.u64(1)
	} else {
		s.u64(2)
	}
}

func (s *sigHash) str(v string) { s.u64(maphash.String(sigSeed, v)) }

func (s *sigHash) rect(r layout.Rect) {
	s.f64(r.X)
	s.f64(r.Y)
	s.f64(r.W)
	s.f64(r.H)
}

func (s *sigHash) color(c color.NRGBA) {
	s.u64(uint64(c.R)<<24 | uint64(c.G)<<16 | uint64(c.B)<<8 | uint64(c.A))
}

// transformed ignores roundoff from mapping a sticky box and its clip
// to document coordinates and back. Only the signature is rounded, to
// a millionth of a CSS pixel.
func (s *sigHash) transformed(sticky bool, values ...float64) {
	if !sticky {
		s.f64s(values)
		return
	}
	for _, v := range values {
		s.u64(uint64(int64(math.Round(v * 1e6))))
	}
}

func (s *sigHash) xform(x layout.Xform, dx, dy float64, sticky bool) {
	// Like the rectangles, compare transforms in the sticky layer's
	// coordinates. A rotated icon's origin moves with the layer: map
	// (x+dx, y+dy) and subtract (dx, dy) from the result.
	if dx != 0 || dy != 0 {
		x.E += (x.A-1)*dx + x.C*dy
		x.F += x.B*dx + (x.D-1)*dy
	}
	s.f64s([]float64{x.A, x.B, x.C, x.D})
	s.transformed(sticky, x.E, x.F)
}

// ptr adds the identity of a pointer.
func (s *sigHash) ptr(p any) { s.u64(maphash.Comparable(sigSeed, p)) }

var sigSeed = maphash.MakeSeed()

// shiftImage moves the pixels of img by (dx, dy); the uncovered pixels
// keep what they had.
func shiftImage(img *image.RGBA, dx, dy int) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if dx == 0 && dy == 0 || abs(dx) >= w || abs(dy) >= h {
		return
	}
	// the columns that stay in view, in the source and destination rows
	sx0, dx0, n := 0, dx, w-abs(dx)
	if dx < 0 {
		sx0, dx0 = -dx, 0
	}
	row := func(y int) []byte { return img.Pix[y*img.Stride : y*img.Stride+4*w] }
	if dy <= 0 {
		for y := 0; y < h+dy; y++ {
			copy(row(y)[4*dx0:4*(dx0+n)], row(y - dy)[4*sx0:4*(sx0+n)])
		}
	} else {
		for y := h - 1; y >= dy; y-- {
			copy(row(y)[4*dx0:4*(dx0+n)], row(y - dy)[4*sx0:4*(sx0+n)])
		}
	}
}

// coalesce merges overlapping and nearby rectangles, cut to bounds, into
// a few: the cells of a grid they touch, joined in rows and then in
// columns of equal rows.
func coalesce(rects []image.Rectangle, bounds image.Rectangle) []image.Rectangle {
	const cell = 32
	var in []image.Rectangle
	for _, r := range rects {
		if r = r.Intersect(bounds); !r.Empty() {
			in = append(in, r)
		}
	}
	if len(in) <= 1 {
		return in
	}
	cw := (bounds.Dx() + cell - 1) / cell
	ch := (bounds.Dy() + cell - 1) / cell
	grid := make([]bool, cw*ch)
	for _, r := range in {
		x0, y0 := (r.Min.X-bounds.Min.X)/cell, (r.Min.Y-bounds.Min.Y)/cell
		x1, y1 := (r.Max.X-bounds.Min.X+cell-1)/cell, (r.Max.Y-bounds.Min.Y+cell-1)/cell
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				grid[y*cw+x] = true
			}
		}
	}
	var out []image.Rectangle
	var open []image.Rectangle // the runs of the row above, in cells
	for y := 0; y <= ch; y++ {
		var runs []image.Rectangle
		if y < ch {
			for x := 0; x < cw; {
				if !grid[y*cw+x] {
					x++
					continue
				}
				x0 := x
				for x < cw && grid[y*cw+x] {
					x++
				}
				runs = append(runs, image.Rect(x0, y, x, y+1))
			}
		}
		// a run under one of the same columns extends it
		next := runs[:0:0]
		for _, run := range runs {
			for i, o := range open {
				if o.Min.X == run.Min.X && o.Max.X == run.Max.X {
					run.Min.Y = o.Min.Y
					open = append(open[:i], open[i+1:]...)
					break
				}
			}
			next = append(next, run)
		}
		out = append(out, open...)
		open = next
	}
	for i, r := range out {
		out[i] = image.Rect(bounds.Min.X+r.Min.X*cell, bounds.Min.Y+r.Min.Y*cell,
			bounds.Min.X+r.Max.X*cell, bounds.Min.Y+r.Max.Y*cell).Intersect(bounds)
	}
	return out
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
