// Package paint renders a laid-out document (scout/layout) into an image:
// backgrounds (colors, images, gradients), borders with radii, text in its
// fonts, images, form controls and list markers, in CSS paint order with
// overflow clipping, opacity and visibility, filters, backdrop-filters,
// blend modes and clip-path shapes (effects.go), at a device scale factor.
package paint

import (
	"image"
	"image/color"
	"math"
	"slices"
	"sync"
	"sync/atomic"

	"golang.org/x/image/draw"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/f64"
	"golang.org/x/image/vector"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/parallel"
	"github.com/adrianliechti/scout/layout"
)

// TextSelection is the selection in a focused text control. A collapsed
// selection paints a caret. A nil Node paints neither.
type TextSelection struct {
	Node       *html.Node
	Start, End int
}

// Options control painting.
type Options struct {
	// Clip is the document area to paint in CSS px (default: the
	// viewport, or the whole document with FullPage).
	Clip layout.Rect
	// FullPage paints the whole document when Clip is empty.
	FullPage bool
	// ScrollX and ScrollY are the viewport's scroll position: fixed boxes
	// are painted relative to it.
	ScrollX, ScrollY float64
	// Scale is the device scale factor (default 1).
	Scale float64
	// Background is the canvas color where the document has none
	// (default CanvasColor; transparent: a zero color.NRGBA).
	Background color.Color
	// Image returns the decoded content of a replaced element (img, video
	// poster, canvas, input type=image, svg), nil if none.
	Image func(n *html.Node) image.Image
	// URLImage returns a decoded background or list-style image, nil if
	// none.
	URLImage func(url string) image.Image
	// MediaControls returns the state of the controls of an audio or
	// video element, which are drawn over its content (nil: none, or
	// hidden now).
	MediaControls func(n *html.Node) *MediaControls
	// Checked returns the checkedness of a checkbox or radio button
	// (default: its checked attribute).
	Checked   func(n *html.Node) bool
	Selection TextSelection
	// Progress is where in its cycle (0 to 1) the bar of a progress
	// element without a value is, which moves to and fro.
	Progress float64
	// Refs returns what resolves the ids of the SVG elements that the
	// effects of an element reference (layout.Style.Refs): an SVG without
	// a drawing of its own, with the callbacks of an inline <svg>.
	Refs func(n *html.Node) *SVG
	// Highlight is the document's selection, and what the user searches it
	// for (nil: none).
	Highlight *Highlight
	// MaxPixels bounds the image size (default 16384×16384); a larger
	// area is cut at the bottom.
	MaxPixels int
	// Parallel is the most goroutines that paint parts of the image at
	// once (0 or 1: the calling goroutine alone). Image, URLImage and
	// Checked are called by one goroutine at a time all the same.
	Parallel int
	// Items, if not nil, are the display items to paint in place of the
	// tree's: a part of its display list, in paint order, with the starts
	// and ends of the opacity groups around them. A compositor paints the
	// layers it moves by itself this way. PaintInto then leaves the tree's
	// display list as it is (Tree.DisplayList builds it when the tree
	// changed): several goroutines can paint one tree with their Items.
	Items []layout.DisplayItem
	// Below, with Items, are the display items painted below them (in
	// layers below): a backdrop-filter filters what they paint, and an
	// element of Items that blends (mix-blend-mode) in a transparent
	// layer (NoCanvas) blends with it, painted into the layer.
	Below []layout.DisplayItem
	// NoCanvas leaves out the canvas background (the root's or the
	// body's): the image is transparent where no item paints, unless
	// Background is set.
	NoCanvas bool
	// Whole, if not empty, are the bounds of a larger image the image
	// painted is a part of, in its pixels (a tile's, its document's):
	// content drawn through a rotation, skew or non-uniform scale is
	// resampled on the larger image's pixel grid, so that its parts
	// painted apart join.
	Whole image.Rectangle
	// Cache, if not nil, keeps the images painters derive from those of
	// img elements and style sheets, for the images painted after with the
	// same Cache. Image must then return such an image as another value
	// when it changes.
	Cache *Cache
}

type painter struct {
	dst    *image.RGBA     // the area this painter paints, of the image
	full   image.Rectangle // the whole image's bounds
	sh     *shared
	opt    Options
	s      float64
	ox, oy float64 // document position of the image origin (CSS px)
	tree   *layout.Tree
	alpha  float64 // the opacity of the current group
	// masking is set while decorations paint into the layer of a mask;
	// maskLayers are the mask layers an ItemMask paints
	masking    bool
	maskLayers []layout.BackgroundLayer
	// clipping: text paints into the mask of a background, without its
	// shadows
	clipping bool
	strokeW  float64 // not 0: glyphs' outlines are drawn, so wide
	stack    []frame // the open groups
	rz       *vector.Rasterizer
	roundOps []pathOp // shared only while drawing a single rounded box
	curves   *roundRaster
	buf      sfnt.Buffer
	textBuf  *textBuffer

	// glyphMasks is set while text shadows paint: color glyphs (emoji)
	// paint as masks of the shadow's color
	glyphMasks bool
	// ink, while a decoration line asks which parts of it the glyphs of its
	// text cross, takes them in place of the picture (decoration.go)
	ink *inkGaps

	canvasBox *layout.Box // the box whose background paints the canvas

	// legend is set while the decorations of a fieldset with a rendered
	// legend paint (legendDecorations)
	legend *legendPaint

	// the items being painted and their effect groups (effects.go); dead
	// counts the open effect groups that paint nothing here, depth the
	// effect groups open
	items      []layout.DisplayItem
	outside    *layout.Clipping // the clips the effect group being painted is under (clips.go)
	fxs        map[*layout.DisplayItem]*fxInfo
	dead       int
	depth      int
	rootCanvas bool // the root's effect group paints the canvas

	dimming *dimming // nil when the picture isn't dimmed (find.go)
}

// Paint renders a laid-out document.
func Paint(t *layout.Tree, opt Options) *image.RGBA {
	w, h := Size(t, opt)
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	PaintInto(dst, dst.Bounds(), t, opt)
	return dst
}

// Size returns the size in device pixels of the image Paint renders.
func Size(t *layout.Tree, opt Options) (w, h int) {
	opt.normalize()
	clip := opt.area(t)
	w = int(math.Ceil(clip.W*opt.Scale - 0.001))
	h = int(math.Ceil(clip.H*opt.Scale - 0.001))
	w = min(max(w, 1), 16384)
	h = max(h, 1)
	maxPx := opt.MaxPixels
	if maxPx <= 0 {
		maxPx = 16384 * 16384
	}
	if w*h > maxPx {
		h = max(1, maxPx/w)
	}
	return w, h
}

// PaintInto paints the area r of the image Paint renders into dst, which
// holds that image: its pixel (0, 0) is the image's top left corner. The
// area r is painted afresh; the rest of dst keeps its pixels. Painting an
// image in parts gives the pixels Paint gives, but for antialiasing
// rounding along the parts' edges.
func PaintInto(dst *image.RGBA, r image.Rectangle, t *layout.Tree, opt Options) {
	opt.normalize()
	r = r.Intersect(dst.Bounds())
	if r.Empty() || t == nil {
		return
	}
	clip := opt.area(t)
	items := opt.Items
	if items == nil {
		items = t.DisplayList() // built once, before painters share it
	}
	sh := &shared{}
	bands := splitBands(r, opt.Parallel)
	if len(bands) > 1 {
		opt = sh.serialize(opt)
	}
	run := func(band image.Rectangle) {
		full := dst.Bounds()
		if !opt.Whole.Empty() {
			full = opt.Whole
		}
		scratch := rasterizers.Get().(*rasterBuffers)
		defer rasterizers.Put(scratch)
		p := &painter{dst: dst.SubImage(band).(*image.RGBA), full: full, opt: opt, s: opt.Scale,
			ox: clip.X, oy: clip.Y, tree: t, alpha: 1, sh: sh, rz: &scratch.rz, roundOps: scratch.round[:0], curves: &scratch.curves}
		p.canvasBox = CanvasSource(p.tree)
		if opt.Highlight.Dims() {
			p.dimming = &dimming{items: items}
		}
		p.paint(items)
		if p.dimming != nil {
			p.dim(p.dst, items)
		}
	}
	if len(bands) == 1 {
		run(bands[0])
		return
	}
	workers := min(opt.Parallel, len(bands))
	var next atomic.Int32
	parallel.Run(workers, func() {
		for {
			i := int(next.Add(1)) - 1
			if i >= len(bands) {
				return
			}
			run(bands[i])
		}
	})
}

// rasterizers are those of painters done, with their buffers: as large as
// what they filled.
var rasterizers = sync.Pool{New: func() any { return new(rasterBuffers) }}

type rasterBuffers struct {
	rz     vector.Rasterizer
	round  [20]pathOp // outer and inner rounded rectangles
	curves roundRaster
}

// A layer lives only until it is drawn into its destination. Its pixels are
// used again across layers and frames, those of up to 4 MiB. A nested layer
// or another tile takes its own.
var (
	layerImages = sync.Pool{New: func() any { return new(image.RGBA) }}
	maskImages  = sync.Pool{New: func() any { return new(image.Alpha) }}
)

// takeLayer returns a transparent image of r.
func takeLayer(r image.Rectangle) *image.RGBA {
	img := layerImages.Get().(*image.RGBA)
	img.Rect, img.Stride, img.Pix = r, 4*r.Dx(), clearBytes(img.Pix, 4*r.Dx()*r.Dy())
	return img
}

// giveLayer gives back an image of takeLayer that nothing uses any more.
func giveLayer(img *image.RGBA) {
	if cap(img.Pix) <= 4*repaintLimit {
		layerImages.Put(img)
	}
}

// takeMask returns a transparent mask of r.
func takeMask(r image.Rectangle) *image.Alpha {
	m := maskImages.Get().(*image.Alpha)
	m.Rect, m.Stride, m.Pix = r, r.Dx(), clearBytes(m.Pix, r.Dx()*r.Dy())
	return m
}

// giveMask gives back a mask that nothing uses any more (nil: none).
func giveMask(m *image.Alpha) {
	if m != nil && cap(m.Pix) <= 4*repaintLimit {
		maskImages.Put(m)
	}
}

// clearBytes returns n zeros, in b if they fit.
func clearBytes(b []byte, n int) []byte {
	if cap(b) < n {
		return make([]byte, n)
	}
	b = b[:n]
	clear(b)
	return b
}

// normalize applies the defaults.
func (o *Options) normalize() {
	if o.Scale <= 0 || math.IsNaN(o.Scale) {
		o.Scale = 1
	}
}

// area is the document area the image shows, in CSS px.
func (o *Options) area(t *layout.Tree) layout.Rect {
	clip := o.Clip
	if clip.W <= 0 || clip.H <= 0 {
		if o.FullPage {
			clip = layout.Rect{X: t.Left, Y: 0, W: t.Width, H: t.Height}
		} else {
			clip = layout.Rect{X: o.ScrollX, Y: o.ScrollY, W: t.Viewport.W, H: t.Viewport.H}
		}
	}
	return clip
}

// Bands: an area worth painting in parallel is cut into bands of rows,
// more than there are painters, so that a painter that finishes early
// takes another.
const (
	minParallelArea = 256 * 256
	minBandHeight   = 32
	bandsPerPainter = 3
)

// splitBands cuts r into the bands painters paint.
func splitBands(r image.Rectangle, parallel int) []image.Rectangle {
	n := min(parallel*bandsPerPainter, r.Dy()/minBandHeight)
	if parallel <= 1 || n <= 1 || r.Dx()*r.Dy() < minParallelArea {
		return []image.Rectangle{r}
	}
	out := make([]image.Rectangle, 0, n)
	for i := range n {
		y0 := r.Min.Y + r.Dy()*i/n
		y1 := r.Min.Y + r.Dy()*(i+1)/n
		out = append(out, image.Rect(r.Min.X, y0, r.Max.X, y1))
	}
	return out
}

// zs is the scale of what the painter gives a size to: the look of
// controls, which zooms with their style (layout's lengths are zoomed).
func (p *painter) zs(st *layout.Style) float64 {
	if st == nil || st.Zoom == 0 {
		return p.s
	}
	return p.s * st.Zoom
}

// paint paints the display items into the painter's area.
func (p *painter) paint(items []layout.DisplayItem) {
	var bg color.Color = CanvasColor(p.tree)
	if p.opt.NoCanvas {
		bg = color.Transparent
	}
	if p.opt.Background != nil {
		bg = p.opt.Background
	}
	draw.Draw(p.dst, p.dst.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
	if !p.opt.NoCanvas {
		if len(items) > 0 && items[0].Kind == layout.ItemPushOpacity && items[0].Effects && items[0].Box == p.tree.Root {
			p.rootCanvas = true // (painted in the root's group)
		} else {
			p.canvas()
		}
	}
	// Only the canvas shows through a stable scrollbar gutter. Clip
	// along the inline axis, leaving offscreen tiles on the other axis
	// intact for scrolling.
	if view, vp := p.tree.Scrollport(), p.tree.Viewport; view != vp {
		clip := view.Translate(p.opt.ScrollX, p.opt.ScrollY)
		if p.opt.FullPage {
			clip = view.Translate(p.tree.Left, 0)
			clip.W += p.tree.Width - vp.W
			clip.H += p.tree.Height - vp.H
		}
		r, bounds := p.boxRect(nil, clip), p.dst.Bounds()
		if view.W != vp.W {
			bounds.Min.X, bounds.Max.X = r.Min.X, r.Max.X
		} else {
			bounds.Min.Y, bounds.Max.Y = r.Min.Y, r.Max.Y
		}
		p.dst = p.dst.SubImage(bounds).(*image.RGBA)
	}
	p.run(items)
}

// run paints display items, and ends the groups they leave open.
func (p *painter) run(items []layout.DisplayItem) {
	if len(items) == 0 {
		return
	}
	items0, fxs0, open := p.items, p.fxs, len(p.stack)
	p.items, p.fxs = items, p.sh.effects(p, items)
	for i := 0; i < len(items); {
		it := &items[i]
		if isOpacity(it) || simpleXform(it.Xform) {
			p.item(it)
			i++
			continue
		}
		// a run of items under the same rotation, skew or non-uniform
		// scale paints into one layer, drawn transformed (up to an effect
		// group's start or end)
		j := i + 1
		outer := p.outerClips(it)
		cr, clipped := p.clipOf(it)
		for ; j < len(items); j++ {
			o := &items[j]
			if isOpacity(o) {
				if o.Effects || o.Kind == layout.ItemPopOpacity && p.endsEffect(items[i:j]) {
					break
				}
				continue
			}
			if o.Xform != it.Xform || p.outerClips(o) != outer || o.Box.Fixed() != it.Box.Fixed() {
				break
			}
			if r, ok := p.clipOf(o); ok != clipped || r != cr {
				break
			}
		}
		p.layer(items[i:j])
		i = j
	}
	for len(p.stack) > open {
		p.pop()
	}
	p.items, p.fxs = items0, fxs0
}

// endsEffect reports whether a group's end after run ends an effect group
// (one open before the run).
func (p *painter) endsEffect(run []layout.DisplayItem) bool {
	depth := 0
	for i := range run {
		switch run[i].Kind {
		case layout.ItemPushOpacity:
			depth++
		case layout.ItemPopOpacity:
			depth--
		}
	}
	// the group the end closes is open depth groups above the run's start
	k := len(p.stack) - 1 + depth
	return k >= 0 && k < len(p.stack) && p.stack[k].fx != nil
}

// shared is what the painters of one image share: the callbacks' results,
// asked one at a time, and the background tiles they scaled.
type shared struct {
	mu      sync.Mutex
	images  map[*html.Node]image.Image
	urls    map[string]image.Image
	checked map[*html.Node]bool
	derived derivedCache // (see painter.cache)
	svg     sync.Mutex   // held to render SVG images with callbacks
	// the effect groups of lists of items (by their first item and
	// length)
	fxs map[fxKey]map[*layout.DisplayItem]*fxInfo
}

type fxKey struct {
	first *layout.DisplayItem
	n     int
}

// effects returns the effect groups of items (nil if none), found the
// first time.
func (sh *shared) effects(p *painter, items []layout.DisplayItem) map[*layout.DisplayItem]*fxInfo {
	if len(items) == 0 {
		return nil
	}
	k := fxKey{&items[0], len(items)}
	sh.mu.Lock()
	m, ok := sh.fxs[k]
	sh.mu.Unlock()
	if ok {
		return m
	}
	m = p.effectInfo(items)
	sh.mu.Lock()
	if sh.fxs == nil {
		sh.fxs = map[fxKey]map[*layout.DisplayItem]*fxInfo{}
	}
	sh.fxs[k] = m
	sh.mu.Unlock()
	return m
}

// serialize returns opt with callbacks that call opt's one at a time and
// remember their results.
func (sh *shared) serialize(opt Options) Options {
	if f := opt.Image; f != nil {
		sh.images = map[*html.Node]image.Image{}
		opt.Image = func(n *html.Node) image.Image {
			sh.mu.Lock()
			defer sh.mu.Unlock()
			im, ok := sh.images[n]
			if !ok {
				im = f(n)
				sh.images[n] = im
			}
			return im
		}
	}
	if f := opt.URLImage; f != nil {
		sh.urls = map[string]image.Image{}
		opt.URLImage = func(u string) image.Image {
			sh.mu.Lock()
			defer sh.mu.Unlock()
			im, ok := sh.urls[u]
			if !ok {
				im = f(u)
				sh.urls[u] = im
			}
			return im
		}
	}
	if f := opt.Refs; f != nil {
		refs := map[*html.Node]*SVG{}
		opt.Refs = func(n *html.Node) *SVG {
			sh.mu.Lock()
			defer sh.mu.Unlock()
			s, ok := refs[n]
			if !ok {
				s = f(n)
				refs[n] = s
			}
			return s
		}
	}
	if f := opt.MediaControls; f != nil {
		mcs := map[*html.Node]*MediaControls{}
		opt.MediaControls = func(n *html.Node) *MediaControls {
			sh.mu.Lock()
			defer sh.mu.Unlock()
			mc, ok := mcs[n]
			if !ok {
				mc = f(n)
				mcs[n] = mc
			}
			return mc
		}
	}
	if f := opt.Checked; f != nil {
		sh.checked = map[*html.Node]bool{}
		opt.Checked = func(n *html.Node) bool {
			sh.mu.Lock()
			defer sh.mu.Unlock()
			v, ok := sh.checked[n]
			if !ok {
				v = f(n)
				sh.checked[n] = v
			}
			return v
		}
	}
	return opt
}

func isOpacity(it *layout.DisplayItem) bool {
	return it.Kind == layout.ItemPushOpacity || it.Kind == layout.ItemPopOpacity
}

// simpleXform reports whether the painter maps a transform itself: the
// identity, or a uniform scale and a translation.
func simpleXform(x layout.Xform) bool {
	if x.IsIdentity() {
		return true
	}
	_, ok := x.Uniform()
	return ok
}

// CanvasColor is the color of a document's canvas where it has no
// background: the Canvas system color in the root's color scheme (white,
// or Chrome's dark gray).
func CanvasColor(t *layout.Tree) color.NRGBA {
	if t != nil && t.Root != nil && t.Root.Style != nil && t.Root.Style.DarkScheme {
		return darkCanvas
	}
	return white
}

var darkCanvas = color.NRGBA{0x12, 0x12, 0x12, 0xff}

// canvas paints the root's background (or the body's, propagated to it)
// over the whole canvas.
func (p *painter) canvas() {
	src := p.canvasBox
	if src == nil {
		return
	}
	full := p.dst.Bounds()
	if c := src.Style.BgColor; c.A > 0 {
		fillRect(p.dst, full, c)
	}
	if len(src.Style.BgLayers) > 0 {
		sr := p.boxRect(src, src.BorderBox())
		o := frect{float64(sr.Min.X), float64(sr.Min.Y), float64(sr.Max.X), float64(sr.Max.Y)}
		p.imageLayers(p.dst, src, src.Style.BgLayers, p.bgArea(src, o, radii{}, p.borderWidths(src, allSides), -1), &full)
	}
}

// CanvasSource returns the box whose background paints the canvas, or
// nil if the canvas has just its base color.
func CanvasSource(t *layout.Tree) *layout.Box {
	if t == nil || t.Root == nil || t.Root.Style == nil {
		return nil
	}
	r := t.Root
	if hasBackground(r.Style) {
		return r
	}
	if r.Node != nil && r.Node.Data == "html" {
		for _, c := range r.Children {
			if c.Node != nil && c.Node.Data == "body" && c.Node.Parent == r.Node {
				if c.Style != nil && hasBackground(c.Style) {
					return c
				}
				break
			}
		}
	}
	return nil
}

func hasBackground(st *layout.Style) bool {
	return st.BgColor.A > 0 || len(st.BgLayers) > 0
}

// HasBorder reports whether a box has borders of its own that show (those
// of a table can be painted by themselves: layout.ItemTableBorders).
func HasBorder(b *layout.Box) bool {
	st := b.Style
	if b.CollapsedBorders() {
		return false
	}
	for i, w := range b.Border {
		if w > 0 && st.BorderSt[i] > layout.BorderHidden && st.BorderCol[i].A > 0 {
			return true
		}
	}
	return st.BorderImage != nil
}

// item paints one display item.
func (p *painter) item(it *layout.DisplayItem) {
	switch it.Kind {
	case layout.ItemPushOpacity:
		if it.Effects {
			p.pushEffect(it)
			return
		}
		p.stack = append(p.stack, frame{alpha: p.alpha})
		p.alpha *= it.Opacity
		return
	case layout.ItemPopOpacity:
		p.pop()
		return
	}
	if p.dead > 0 || p.hidden(it) {
		return
	}
	b := it.Box
	clip := p.dst.Bounds()
	if r, ok := p.clipOf(it); ok {
		clip = clip.Intersect(p.boxRect(b, r))
	}
	if clip.Empty() || p.misses(it, clip) {
		return
	}
	p.dimUnder(it)
	dst := p.dst.SubImage(clip).(*image.RGBA)
	if o := p.outerClips(it); o != nil {
		ext := p.extent(it)
		if !it.Xform.IsIdentity() {
			ext = it.Xform.Rect(ext)
		}
		p.clipTo(dst, p.boxRect(b, ext).Inset(-1), o, func(dst *image.RGBA) { p.mapped(dst, it) })
		return
	}
	p.mapped(dst, it)
}

// misses reports whether an item surely paints nothing in clip. Most don't
// where a small part of a page is painted again.
func (p *painter) misses(it *layout.DisplayItem, clip image.Rectangle) bool {
	switch it.Kind {
	case layout.ItemBox, layout.ItemInline, layout.ItemText, layout.ItemReplaced:
	default:
		return false
	}
	r := p.extent(it)
	if !it.Xform.IsIdentity() {
		r = it.Xform.Rect(r)
	}
	return !p.boxRect(it.Box, r).Inset(-3).Overlaps(clip) // (paintItem looks closer, see visible)
}

// mapped paints an item in the coordinates of its transform, a uniform
// scale and translation or none.
func (p *painter) mapped(dst *image.RGBA, it *layout.DisplayItem) {
	b := it.Box
	if xf := it.Xform; !xf.IsIdentity() {
		k, ok := xf.Uniform()
		if !ok {
			return // degenerate (painted by layer otherwise)
		}
		// paint in the transformed coordinates: x' = K*x + E maps to
		// device pixels as (x - ox')*s'
		s0, ox0, oy0 := p.s, p.ox, p.oy
		var sx, sy float64
		if b.Fixed() {
			sx, sy = p.opt.ScrollX, p.opt.ScrollY
		}
		p.s = s0 * k
		p.ox = (ox0 - xf.E - (1-k)*sx) / k
		p.oy = (oy0 - xf.F - (1-k)*sy) / k
		defer func() { p.s, p.ox, p.oy = s0, ox0, oy0 }()
	}
	p.paintClipped(dst, it)
}

// pop ends the innermost group.
func (p *painter) pop() {
	n := len(p.stack)
	if n == 0 {
		return
	}
	f := p.stack[n-1]
	p.stack = p.stack[:n-1]
	if f.fx != nil {
		p.popEffect(f.fx)
		return
	}
	p.alpha = f.alpha
}

// paintClipped paints an item in the painter's current coordinates, clipped
// to the clips under its own transform (the first of its Clips).
func (p *painter) paintClipped(dst *image.RGBA, it *layout.DisplayItem) {
	if cl := p.shaped(it.Clips); cl != nil && cl.Xform == it.Xform {
		p.ownClips(dst, p.boxRect(it.Box, p.extent(it)), it, cl)
		return
	}
	p.paintItem(dst, it)
}

func (p *painter) ownClips(dst *image.RGBA, ext image.Rectangle, it *layout.DisplayItem, cl *layout.Clipping) {
	area, rad := p.clipCurve(cl)
	p.roundClipped(dst, ext, area, rad, func(dst *image.RGBA) {
		if up := p.shaped(cl.Up); up != nil && up.Xform == it.Xform {
			p.ownClips(dst, ext, it, up)
			return
		}
		p.paintItem(dst, it)
	})
}

// roundClipped paints into dst clipped to a rounded rectangle (device
// pixels); ext bounds what paint draws. Where ext misses the corners, it
// paints directly.
func (p *painter) roundClipped(dst *image.RGBA, ext image.Rectangle, area frect, rad radii, paint func(dst *image.RGBA)) {
	r := ext.Inset(-1).Intersect(area.snap()).Intersect(dst.Bounds())
	if r.Empty() {
		return
	}
	if rad.zero() || !touchesCorners(r, area, rad) {
		paint(dst.SubImage(area.snap()).(*image.RGBA))
		return
	}
	if cs, _, ok := roundParts(area, rad, r); ok {
		// Painting over dst, and mixing it by the mask with what was there,
		// gives what painting into a layer and that through the mask over
		// dst does: only the corners need it.
		var under [4]*image.RGBA
		for i, a := range cs {
			if !a.Empty() {
				under[i] = image.NewRGBA(a)
				draw.Draw(under[i], a, dst, a.Min, draw.Src)
			}
		}
		paint(dst.SubImage(r).(*image.RGBA))
		for i, a := range cs {
			if !a.Empty() {
				unmask(dst, under[i], p.roundedMask(a, area, rad))
			}
		}
		return
	}
	tmp := image.NewRGBA(r)
	paint(tmp)
	m := p.roundedMask(r, area, rad)
	draw.DrawMask(dst, r, tmp, r.Min, m, r.Min, draw.Over)
}

// unmask puts under back into dst where m is transparent (and mixes them
// where it is partly).
func unmask(dst, under *image.RGBA, m *image.Alpha) {
	r := m.Rect
	for y := r.Min.Y; y < r.Max.Y; y++ {
		d := dst.Pix[dst.PixOffset(r.Min.X, y):][:4*r.Dx()]
		u := under.Pix[under.PixOffset(r.Min.X, y):][:4*r.Dx()]
		for x, a := range m.Pix[m.PixOffset(r.Min.X, y):][:r.Dx()] {
			switch a {
			case 255:
			case 0:
				copy(d[4*x:4*x+4], u[4*x:4*x+4])
			default:
				for i := 4 * x; i < 4*x+4; i++ {
					d[i] = uint8(div255(uint32(d[i])*uint32(a) + uint32(u[i])*uint32(255-a)))
				}
			}
		}
	}
}

// touchesCorners reports whether r reaches into a rounded corner of area.
func touchesCorners(r image.Rectangle, area frect, rad radii) bool {
	corners := [4]frect{
		{area.x0, area.y0, area.x0 + rad[0][0], area.y0 + rad[0][1]},
		{area.x1 - rad[1][0], area.y0, area.x1, area.y0 + rad[1][1]},
		{area.x1 - rad[2][0], area.y1 - rad[2][1], area.x1, area.y1},
		{area.x0, area.y1 - rad[3][1], area.x0 + rad[3][0], area.y1},
	}
	for _, c := range corners {
		if c.empty() {
			continue
		}
		cr := image.Rect(int(math.Floor(c.x0)), int(math.Floor(c.y0)), int(math.Ceil(c.x1)), int(math.Ceil(c.y1)))
		if cr.Overlaps(r) {
			return true
		}
	}
	return false
}

// paintItem paints an item's content into dst, in the painter's current
// coordinates.
func (p *painter) paintItem(dst *image.RGBA, it *layout.DisplayItem) {
	b := it.Box
	switch it.Kind {
	case layout.ItemBox:
		if !p.visible(b, p.extent(it), dst) {
			return
		}
		if c := p.opt.Highlight.CaretIn(b.Node, it.Frag); c != nil && b.Pseudo == "" && b.Node != nil {
			defer func(dst *image.RGBA, b *layout.Box) { r := b.BorderBox(); p.caret(dst, b, c, r.X, r.Y) }(dst, b)
		}
		if whole, clip, ok := b.PieceBox(it.Frag); ok {
			dst = dst.SubImage(p.boxRect(b, clip)).(*image.RGBA)
			b = whole
		} else {
			defer p.columnRules(dst, b)
		}
		bb := b.BorderBox()
		canvas := b == p.tree.Root || b == p.canvasBox
		if inset, gap, ok := b.LegendGap(); ok {
			p.legendDecorations(dst, b, bb, inset, gap, !canvas)
			return
		}
		if inset, ok := b.CaptionInset(); ok {
			p.legendDecorations(dst, b, bb, inset, layout.Rect{}, !canvas)
			return
		}
		p.partBackgrounds(dst, b, bb)
		if b.HiddenCell() {
			return
		}
		if b.UnderBorders() {
			// (the table's borders were painted before it)
			dst = dst.SubImage(p.boxRect(b, b.PaddingBox())).(*image.RGBA)
		}
		p.decorations(dst, b, bb, -1, !canvas)
		if b.Pseudo != "" && b.Style.NativeAppearance {
			p.partLook(dst, b)
		}
	case layout.ItemMask:
		p.maskItem(dst, b)
	case layout.ItemTableBorders:
		if p.visible(b, p.extent(it), dst) {
			p.tableBorders(dst, b, it.Frag)
		}
	case layout.ItemOutline:
		if p.visible(b, p.extent(it), dst) {
			p.outlineItem(dst, b)
		}
	case layout.ItemResizer:
		if p.visible(b, p.extent(it), dst) {
			p.resizer(dst, b)
		}
	case layout.ItemInline:
		f := b.Frags[it.Frag]
		if !p.visible(b, p.extent(it), dst) {
			return
		}
		p.decorations(dst, b, f.Rect, it.Frag, true)
	case layout.ItemText:
		if !p.visible(b, p.extent(it), dst) {
			return
		}
		p.textItem(dst, b, it.Frag)
	case layout.ItemReplaced:
		if !p.visible(b, p.extent(it), dst) {
			return
		}
		if h := p.opt.Highlight; h != nil && b.Pseudo == "" {
			if c, ok := h.Tint[b.Node]; ok {
				defer func() { fillRect(dst, p.boxRect(b, b.BorderBox()), p.col(c)) }()
			}
		}
		if b.Style.HasRadius() && !nativeControl(b) && !(selfPainted(b.Node) && b.Style.OverflowX == layout.OverflowVisible) {
			// replaced content is clipped to the content box's curve
			bb := b.BorderBox()
			o := p.frect(b, bb)
			sr := o.snap()
			o = frect{float64(sr.Min.X), float64(sr.Min.Y), float64(sr.Max.X), float64(sr.Max.Y)}
			bw := p.borderWidths(b, allSides)
			t, r, bt, l := bw[0]+b.Padding[0]*p.s, bw[1]+b.Padding[1]*p.s, bw[2]+b.Padding[2]*p.s, bw[3]+b.Padding[3]*p.s
			rad := p.boxRadii(b.Style, bb.W, bb.H, allSides).shrink(t, r, bt, l)
			area := o.inset(t, r, bt, l)
			p.roundClipped(dst, p.boxRect(b, bb), area, rad, func(dst *image.RGBA) { p.replaced(dst, b, it.Frag) })
			return
		}
		p.replaced(dst, b, it.Frag)
	case layout.ItemMarker:
		p.marker(dst, b)
	case layout.ItemMark:
		if p.visible(b, p.extent(it), dst) {
			p.ellipsis(dst, b, it.Frag)
		}
	}
}

// extent returns the area an item may paint, in its box's layout
// coordinates: its rectangle grown by shadows, or by an outline.
func (p *painter) extent(it *layout.DisplayItem) layout.Rect {
	b := it.Box
	switch it.Kind {
	case layout.ItemText:
		if it.Frag >= len(b.Frags) {
			return layout.Rect{}
		}
		f := &b.Frags[it.Frag]
		r := layout.Rect{X: f.X - f.H, Y: f.Y - f.H, W: f.W + 2*f.H, H: 3 * f.H}
		if h, ok := b.HyphenRect(f); ok {
			r = r.Union(h)
		}
		return p.highlightExtent(growShadows(r, b.Style.TextShadow), b.Node, it.Frag, f.X, f.Y)
	case layout.ItemMarker:
		r := b.BorderBox()
		if m := b.Marker; m != nil {
			r = r.Union(layout.Rect{X: m.X - 2*m.Size, Y: m.Y - 2*m.Size, W: 8 * m.Size, H: 3 * m.Size})
			if m.BulletR.W > 0 {
				r = r.Union(m.BulletR)
			}
		}
		return r
	case layout.ItemMark:
		r, _ := b.MarkRect(it.Frag)
		return layout.Rect{X: r.X - r.H, Y: r.Y - r.H, W: r.W + 2*r.H, H: r.H * 3}
	case layout.ItemReplaced:
		r := b.ControlExtent()
		if n := b.Node; n != nil && n.Namespace == "svg" && p.opt.Image != nil &&
			(b.Style.OverflowX == layout.OverflowVisible || b.Style.OverflowY == layout.OverflowVisible) {
			if sv, ok := p.opt.Image(n).(*SVG); ok {
				r = r.Union(sv.paintRect(b.ContentBox()))
			}
		}
		return r
	case layout.ItemTableBorders:
		return b.RowBorders(it.Frag)
	case layout.ItemMask:
		return p.maskExtent(b, p.maskLayers)
	case layout.ItemResizer:
		r, _, _, _ := b.Resizer()
		return r
	case layout.ItemOutline:
		rs := b.OutlineRects()
		if len(rs) == 0 {
			return layout.Rect{}
		}
		r := rs[0]
		for _, o := range rs {
			r = r.Union(o)
		}
		w := b.Style.Outline.Width
		if b.Style.Outline.Auto {
			w = 3
		}
		w += math.Max(0, b.Style.Outline.Offset)
		return layout.Rect{X: r.X - w, Y: r.Y - w, W: r.W + 2*w, H: r.H + 2*w}
	}
	r := b.BorderBox()
	if part, _, ok := b.Piece(it.Frag); ok && it.Kind == layout.ItemBox {
		r = part
	}
	if it.Kind == layout.ItemInline {
		if it.Frag >= len(b.Frags) {
			return layout.Rect{}
		}
		r = b.Frags[it.Frag].Rect
	}
	if it.Kind == layout.ItemBox && p.opt.Highlight != nil && b.Node != nil {
		bb := b.BorderBox()
		r = p.highlightExtent(r, b.Node, it.Frag, bb.X, bb.Y)
	}
	if bi := b.Style.BorderImage; bi != nil {
		o := bi.Outsets(b.Border)
		return growShadows(r, b.Style.BoxShadow).Union(layout.Rect{X: r.X - o[layout.Left], Y: r.Y - o[layout.Top],
			W: r.W + o[layout.Left] + o[layout.Right], H: r.H + o[layout.Top] + o[layout.Bottom]})
	}
	return growShadows(r, b.Style.BoxShadow)
}

// growShadows grows r by the area outer shadows cover.
func growShadows(r layout.Rect, sh []layout.Shadow) layout.Rect {
	out := r
	for _, s := range sh {
		if s.Inset {
			continue
		}
		g := s.Spread + 1.5*s.Blur + 1
		out = out.Union(layout.Rect{X: r.X + s.X - g, Y: r.Y + s.Y - g, W: r.W + 2*g, H: r.H + 2*g})
	}
	return out
}

// layer paints a run of items sharing a transform that the painter cannot
// map by itself (rotation, skew, non-uniform scale): into an offscreen
// layer in their layout coordinates, then drawn through the transform.
func (p *painter) layer(run []layout.DisplayItem) {
	var first *layout.DisplayItem
	for i := range run {
		if !isOpacity(&run[i]) {
			first = &run[i]
			break
		}
	}
	keepAlpha := func() {
		for i := range run {
			if isOpacity(&run[i]) {
				p.item(&run[i])
			}
		}
	}
	if first == nil || p.dead > 0 {
		keepAlpha()
		return
	}
	xf := first.Xform
	inv, ok := xf.Invert()
	clip := p.dst.Bounds()
	cr, clipped := p.clipOf(first)
	if clipped {
		clip = clip.Intersect(p.boxRect(first.Box, cr))
	}
	if !ok || clip.Empty() {
		keepAlpha() // a degenerate transform paints nothing
		return
	}
	var sx, sy float64
	if first.Box.Fixed() {
		sx, sy = p.opt.ScrollX, p.opt.ScrollY
	}
	// the local area the items cover, cut to what can reach the clip
	var lb layout.Rect
	have := false
	for i := range run {
		it := &run[i]
		if isOpacity(it) {
			continue
		}
		r := p.extent(it)
		if r.W <= 0 && r.H <= 0 {
			continue
		}
		if !have {
			lb, have = r, true
		} else {
			lb = lb.Union(r)
		}
	}
	local := func(r image.Rectangle) layout.Rect {
		return layout.Rect{X: p.ox + float64(r.Min.X)/p.s - sx, Y: p.oy + float64(r.Min.Y)/p.s - sy, W: float64(r.Dx()) / p.s, H: float64(r.Dy()) / p.s}
	}
	// what the whole image shows of the layer (lf) decides its scale and
	// pixel grid, so that painting the image in parts paints the same
	full := p.full
	if full.Empty() {
		full = p.dst.Bounds()
	}
	if clipped {
		full = full.Intersect(p.boxRect(first.Box, cr))
	}
	lf := lb.Intersect(inv.Rect(local(full)))
	lb = lf.Intersect(inv.Rect(local(clip)))
	if !have || lb.W <= 0 || lb.H <= 0 {
		keepAlpha()
		return
	}
	// paint at the scale the transform shows the layer, so that enlarged
	// text stays sharp
	k := math.Sqrt(math.Abs(xf.Det()))
	ls := p.s * math.Max(1, math.Min(k, 4))
	const maxLayer = 4096 * 4096
	if a := lf.W * ls * lf.H * ls; a > maxLayer {
		ls *= math.Sqrt(maxLayer / a)
	}
	bx, by := lf.X-1/ls, lf.Y-1/ls
	lx0 := bx + math.Floor((lb.X-1/ls-bx)*ls+1e-9)/ls
	ly0 := by + math.Floor((lb.Y-1/ls-by)*ls+1e-9)/ls
	lw := int(math.Ceil((lb.Right()+1/ls-lx0)*ls - 1e-9))
	lh := int(math.Ceil((lb.Bottom()+1/ls-ly0)*ls - 1e-9))
	if lw <= 0 || lh <= 0 {
		keepAlpha()
		return
	}
	for i := range run {
		if !isOpacity(&run[i]) && !p.hidden(&run[i]) {
			p.dimUnder(&run[i])
		}
	}
	img := takeLayer(image.Rect(0, 0, lw, lh))
	defer giveLayer(img)
	dst0, s0, ox0, oy0 := p.dst, p.s, p.ox, p.oy
	p.dst, p.s, p.ox, p.oy = img, ls, lx0+sx, ly0+sy
	for i := range run {
		it := &run[i]
		if isOpacity(it) {
			p.item(it)
			continue
		}
		if p.hidden(it) {
			continue
		}
		p.paintClipped(img, it)
	}
	p.dst, p.s, p.ox, p.oy = dst0, s0, ox0, oy0
	// layer pixel (u, v) is the local point (lx0 + u/ls, ly0 + v/ls)
	m := f64.Aff3{
		p.s * xf.A / ls, p.s * xf.C / ls, p.s * (xf.A*lx0 + xf.C*ly0 + xf.E + sx - p.ox),
		p.s * xf.B / ls, p.s * xf.D / ls, p.s * (xf.B*lx0 + xf.D*ly0 + xf.F + sy - p.oy),
	}
	dst := p.dst.SubImage(clip).(*image.RGBA)
	if o := p.outerClips(first); o != nil {
		p.clipTo(dst, p.boxRect(first.Box, xf.Rect(lb)).Inset(-2), o, func(dst *image.RGBA) {
			transformLayer(dst, m, img)
		})
		return
	}
	transformLayer(dst, m, img)
}

// For rotations and enlargements, bilinear filtering samples only two
// neighbors along each source axis. Use the direct four-sample filter
// when neither row of the inverse transform needs a wider kernel.
func transformLayer(dst *image.RGBA, m f64.Aff3, img *image.RGBA) {
	det := math.Abs(m[0]*m[4] - m[1]*m[3])
	if det > 0 && max(math.Abs(m[0]), math.Abs(m[1]), math.Abs(m[3]), math.Abs(m[4])) <= det {
		draw.ApproxBiLinear.Transform(dst, m, img, img.Rect, draw.Over, nil)
		return
	}
	draw.BiLinear.Transform(dst, m, img, img.Rect, draw.Over, nil)
}

// visible reports whether a box rectangle intersects the area painted.
func (p *painter) visible(b *layout.Box, r layout.Rect, dst *image.RGBA) bool {
	d := p.boxRect(b, r).Inset(-2)
	return d.Overlaps(dst.Bounds())
}

// fx and fy convert document coordinates of a box to device pixels.
func (p *painter) fx(b *layout.Box, x float64) float64 {
	if b != nil && b.Fixed() {
		x += p.opt.ScrollX
	}
	return (x - p.ox) * p.s
}

func (p *painter) fy(b *layout.Box, y float64) float64 {
	if b != nil && b.Fixed() {
		y += p.opt.ScrollY
	}
	return (y - p.oy) * p.s
}

// frect converts a box's document rectangle to device pixels, unsnapped.
func (p *painter) frect(b *layout.Box, r layout.Rect) frect {
	x0, y0 := p.fx(b, r.X), p.fy(b, r.Y)
	return frect{x0, y0, x0 + r.W*p.s, y0 + r.H*p.s}
}

// boxRect converts a box's document rectangle to device pixels, snapped.
func (p *painter) boxRect(b *layout.Box, r layout.Rect) image.Rectangle {
	return p.frect(b, r).snap().Canon()
}

// col applies the group opacity to a color.
func (p *painter) col(c color.NRGBA) color.NRGBA {
	if p.alpha < 1 {
		c.A = uint8(math.Round(float64(c.A) * p.alpha))
	}
	return c
}

// frect is a rectangle in device pixels.
type frect struct{ x0, y0, x1, y1 float64 }

// SnapPixel rounds a device coordinate to the nearest pixel. Round ties
// up even left of or above the origin, and allow for roundoff converting
// a tile's origin to CSS pixels and back. Moving the origin a whole pixel
// must move an edge or a text baseline by exactly one pixel.
func SnapPixel(v float64) int {
	return int(math.Floor(v + 0.5 + 1e-7))
}

func (r frect) snap() image.Rectangle {
	return image.Rect(SnapPixel(r.x0), SnapPixel(r.y0), SnapPixel(r.x1), SnapPixel(r.y1))
}

func (r frect) w() float64 { return r.x1 - r.x0 }
func (r frect) h() float64 { return r.y1 - r.y0 }

func (r frect) empty() bool { return r.x1 <= r.x0 || r.y1 <= r.y0 }

// inset shrinks r by top, right, bottom and left amounts.
func (r frect) inset(t, rt, b, l float64) frect {
	return frect{r.x0 + l, r.y0 + t, math.Max(r.x0+l, r.x1-rt), math.Max(r.y0+t, r.y1-b)}
}

// fillRect fills r with a color (source-over).
func fillRect(dst *image.RGBA, r image.Rectangle, c color.NRGBA) {
	r = r.Intersect(dst.Bounds())
	if r.Empty() || c.A == 0 {
		return
	}
	if c.A == 255 {
		draw.Draw(dst, r, image.NewUniform(c), image.Point{}, draw.Src)
		return
	}
	draw.Draw(dst, r, image.NewUniform(c), image.Point{}, draw.Over)
}

// ItemArea is where a display item may paint in the image Paint renders.
type ItemArea struct {
	Index int             // the item's, in the tree's display list
	Area  image.Rectangle // device pixels: its extent, with shadows and outlines, transformed and clipped (it may reach beyond the image; empty for a box without decorations)
	Alpha float64         // the opacity of its group
	// Effects are the boxes of the effect groups it is in, outermost
	// first: what it paints depends on their filters, clip-path shapes and
	// blend modes, and its Area includes how far their filters move it.
	Effects []*layout.Box
	// Reach is how far these filters move it (device pixels).
	Reach int
}

// ItemAreas returns where the display items that paint (all but opacity
// groups' starts and ends) may paint, in paint order.
func ItemAreas(t *layout.Tree, opt Options) []ItemArea { return AppendItemAreas(nil, t, opt) }

// AppendItemAreas is ItemAreas, appending to out.
func AppendItemAreas(out []ItemArea, t *layout.Tree, opt Options) []ItemArea {
	if t == nil {
		return out
	}
	opt.normalize()
	clip := opt.area(t)
	p := &painter{opt: opt, s: opt.Scale, ox: clip.X, oy: clip.Y, tree: t, alpha: 1}
	items := t.DisplayList()
	out = slices.Grow(out, len(items))
	// the effect groups open: their boxes, how far their filters reach
	// and their clips
	type group struct {
		reach int
		clip  image.Rectangle
		ok    bool
		outer *layout.Clipping
	}
	p.canvasBox = CanvasSource(p.tree)
	var groups []group
	var boxes []*layout.Box
	var open []bool // the groups open: effect groups or not
	for i := range items {
		it := &items[i]
		switch it.Kind {
		case layout.ItemPushOpacity:
			p.stack = append(p.stack, frame{alpha: p.alpha})
			p.alpha *= it.Opacity
			open = append(open, it.Effects)
			if it.Effects {
				r, ok := p.groupClip(it)
				g := group{ok: ok, reach: p.filterReach(it, it.Box.Style.Filter)}
				if ok {
					g.clip = p.boxRect(it.Box, r).Inset(-1)
				}
				g.outer = p.enter(it)
				groups = append(groups, g)
				boxes = append(boxes[:len(boxes):len(boxes)], it.Box) // (a new array: areas keep the one before)
			}
			continue
		case layout.ItemPopOpacity:
			if n := len(p.stack); n > 0 {
				p.alpha = p.stack[n-1].alpha
				p.stack = p.stack[:n-1]
			}
			if n := len(open); n > 0 {
				if open[n-1] {
					p.outside = groups[len(groups)-1].outer
					groups = groups[:len(groups)-1]
					boxes = boxes[:len(boxes)-1]
				}
				open = open[:n-1]
			}
			continue
		}
		a := ItemArea{Index: i, Alpha: p.alpha}
		if it.Box != nil && !p.plain(it, len(boxes) > 0) {
			a.Effects = boxes
			d := p.itemArea(it)
			for k := len(groups) - 1; k >= 0; k-- {
				g := groups[k]
				d = d.Inset(-g.reach)
				a.Reach += g.reach
				if g.ok {
					d = d.Intersect(g.clip)
				}
			}
			a.Area = d
		}
		out = append(out, a)
	}
	return out
}

func (p *painter) hidden(it *layout.DisplayItem) bool {
	return p.alpha <= 0.002 || invisible(it)
}

func invisible(it *layout.DisplayItem) bool {
	return it.Box.Style.Visibility != layout.Visible && it.Kind != layout.ItemMask
}

// plain reports whether an item paints nothing.
func (p *painter) plain(it *layout.DisplayItem, effects bool) bool {
	if effects {
		// Even an undecorated box can paint a backdrop. A hidden one
		// cannot, though its descendants can restore visibility. Each
		// effect group applies its opacity separately (pushEffect).
		return p.alpha == 0 || invisible(it)
	}
	if p.hidden(it) {
		return true
	}
	b := it.Box
	if it.Kind != layout.ItemBox {
		return false
	}
	st := b.Style
	// The background propagated to the canvas is painted separately.
	// A change in the document's height needn't dirty every tile.
	background := hasBackground(st) && (b != p.canvasBox || len(b.Pieces()) != 0)
	// A background on an empty box paints no pixels. Adding antialiasing
	// margins to it can grow a fixed header to the whole viewport when
	// a collapsed bar shares the layer at the bottom of the screen.
	if background && (!b.BorderBox().Empty() || len(b.Pieces()) != 0) || HasBorder(b) || len(st.BoxShadow) > 0 ||
		st.NativeAppearance || st.ColumnRule.Width > 0 && st.ColumnRule.Style > layout.BorderHidden || b.BehindCell() != [4]*layout.Box{} {
		return false
	}
	return b.Node == nil || p.opt.Highlight.CaretIn(b.Node, it.Frag) == nil && p.opt.Highlight.Span(b.Node, it.Frag) == nil
}

// BackdropArea is where a backdrop-filter filters what is painted below it.
type BackdropArea struct {
	image.Rectangle
	Reach int // how far it carries a pixel, in device pixels
}

// Changed returns the part of the area that changes when what is painted
// below it does in d.
func (a BackdropArea) Changed(d image.Rectangle) image.Rectangle {
	if d = d.Intersect(a.Rectangle); d.Empty() {
		return image.Rectangle{}
	}
	return d.Inset(-a.Reach).Intersect(a.Rectangle)
}

// BackdropAreas returns the areas (device pixels) where some of items, which
// are of t, filter what is painted below them (backdrop-filter) or blend with
// it (mix-blend-mode), in paint order: what is painted there depends on what
// is painted below it within Reach.
func BackdropAreas(items []layout.DisplayItem, t *layout.Tree, opt Options) []BackdropArea {
	if t == nil {
		return nil
	}
	opt.normalize()
	clip := opt.area(t)
	p := &painter{opt: opt, s: opt.Scale, ox: clip.X, oy: clip.Y, tree: t, alpha: 1}
	var out []BackdropArea
	for i := range items {
		it := &items[i]
		if !it.UsesBackdrop() {
			continue
		}
		st := it.Box.Style
		var r image.Rectangle
		if st.Blend != layout.BlendNormal { // (what overflows the box does too)
			r = image.Rect(-1<<30, -1<<30, 1<<30, 1<<30)
		} else {
			_, r = p.borderShape(it)
		}
		if it.Clipped {
			r = r.Intersect(p.boxRect(it.Box, it.Clip).Inset(-1))
		}
		if !r.Empty() {
			out = append(out, BackdropArea{r, p.filterReach(it, st.BackdropFilter)})
		}
	}
	return out
}
