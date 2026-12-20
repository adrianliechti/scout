package browser

import (
	"bytes"
	"context"
	"errors"
	"hash/maphash"
	"image"
	"math"
	"net/url"
	"runtime"
	"sort"
	"sync"
	"time"

	"golang.org/x/net/html"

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
	live   bool   // it has live items in view
	nonce  uint64
	saved  []byte // the pixels of live areas, compared after repainting

	selection paint.TextSelection
}

// RenderOptions say how to render a frame.
type RenderOptions struct {
	// Scale is the device scale factor (0: the page's, see
	// SetDeviceScaleFactor).
	Scale float64
	// Full repaints the whole viewport.
	Full bool
	// Live blinks the text caret and repaints canvases in view. The
	// frame's damage includes those whose pixels changed.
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
	return &Renderer{page: p, parallel: runtime.GOMAXPROCS(0), loader: newImageLoader(p, onChange)}
}

// Render paints the next frame. It is for one goroutine at a time: the
// frame's image is the one the next call paints into.
func (r *Renderer) Render(o RenderOptions) (RenderFrame, error) {
	var f RenderFrame
	var err error
	var fetch []string
	var base *url.URL
	var doc *Context
	perr := r.page.Do(func(c *Context) {
		if c == nil {
			err = errors.New("render: no document")
			return
		}
		f, fetch, err = r.frame(c, o)
		base, doc = c.url, c
	})
	if perr != nil {
		return RenderFrame{}, perr
	}
	if len(fetch) > 0 {
		r.loader.fetch(fetch, base, doc)
	}
	return f, err
}

// frame paints the next frame on the event loop, and lists the images to
// fetch.
func (r *Renderer) frame(c *Context, o RenderOptions) (RenderFrame, []string, error) {
	selection := c.fieldSelection(o.Live)
	tree := c.layoutTree() // (moves sticky boxes to the scroll position)
	if tree == nil || tree.Root == nil {
		return RenderFrame{}, nil, errors.New("render: no document")
	}
	scale := o.Scale
	if scale <= 0 {
		scale = c.page.deviceScale
	}
	if scale <= 0 || math.IsNaN(scale) {
		scale = 1
	}
	sx, sy := c.windowScroll()
	opt := paint.Options{
		ScrollX:       sx,
		ScrollY:       sy,
		Scale:         scale,
		Image:         c.paintImages(nil, scale, 0),
		URLImage:      c.lyState().paintable,
		MediaControls: c.mediaControls,
		Checked:       c.isChecked,
		Selection:     selection,
		Parallel:      r.parallel,
	}
	w, h := paint.Size(tree, opt)
	bounds := image.Rect(0, 0, w, h)

	// (a frame's document changed out of sight: paint everything)
	stale := r.loader.takeMerged()
	if c != r.ctx {
		r.loader.forget()
	}
	full := o.Full || stale || r.img == nil || r.img.Bounds() != bounds || c != r.ctx || scale != r.scale
	images := c.sampleImages(time.Now(), 0)
	frames := c.framesRevision(0)
	layoutChanged := tree != r.tree || r.selection != selection
	changed := layoutChanged || images != r.images || frames != r.frames
	r.images, r.frames = images, frames
	r.selection = selection
	if !full && !changed && sx == r.sx && sy == r.sy {
		// (sticky boxes move with the scroll position only)
		f := RenderFrame{Image: r.img, Scale: scale}
		if o.Live && r.live {
			f.Damage = r.repaintLive(tree, opt)
		}
		return f, nil, nil
	}
	var fetch []string
	if full || layoutChanged {
		fetch = r.loader.missing(c)
	}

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
	canvas := canvasSig(tree) ^ canvasImages(c.lyState(), tree)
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
	if canvas != r.canvas {
		full = true // the canvas background changed
	}

	var damage []image.Rectangle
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
		damage = withBackdrops(damage, tree, opt)
		damage = coalesce(damage, bounds)
		area := 0
		for _, d := range damage {
			area += d.Dx() * d.Dy()
		}
		if area > w*h*3/5 {
			full = true // as fast in one go
		}
	}

	if !full && o.Live {
		for _, it := range items {
			if it.live {
				damage = append(damage, it.area)
			}
		}
		damage = coalesce(damage, bounds)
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
		if it.live && it.area.Overlaps(bounds) {
			r.live = true
			break
		}
	}
	return f, fetch, nil
}

// withBackdrops adds to damage the areas of the backdrop-filters that
// filter what is painted in it (paint.BackdropAreas).
func withBackdrops(damage []image.Rectangle, t *layout.Tree, opt paint.Options) []image.Rectangle {
	if len(damage) == 0 {
		return damage
	}
	n := len(damage)
	for _, a := range paint.BackdropAreas(t, opt) {
		for _, d := range damage[:n] {
			if d.Overlaps(a) {
				damage = append(damage, a)
				break
			}
		}
	}
	return damage
}

// repaintLive repaints the live items of the frame and returns the areas
// whose pixels changed.
func (r *Renderer) repaintLive(tree *layout.Tree, opt paint.Options) []image.Rectangle {
	var areas []image.Rectangle
	for _, it := range r.items {
		if it.live {
			areas = append(areas, it.area)
		}
	}
	var out []image.Rectangle
	for _, a := range coalesce(areas, r.img.Bounds()) {
		r.saved = r.saved[:0]
		for y := a.Min.Y; y < a.Max.Y; y++ {
			i := r.img.PixOffset(a.Min.X, y)
			r.saved = append(r.saved, r.img.Pix[i:i+4*a.Dx()]...)
		}
		paint.PaintInto(r.img, a, tree, opt)
		k := 0
		for y := a.Min.Y; y < a.Max.Y; y++ {
			i := r.img.PixOffset(a.Min.X, y)
			n := 4 * a.Dx()
			if !bytes.Equal(r.saved[k:k+n], r.img.Pix[i:i+n]) {
				out = append(out, a)
				break
			}
			k += n
		}
	}
	return out
}

// itemSig is a display item as painted in a frame: what it paints and
// where.
type itemSig struct {
	sig   uint64          // its content, geometry, style, clip, transform, opacity
	area  image.Rectangle // where it may paint in the frame's image (beyond it too)
	index int             // its index in the display list
	fixed bool            // it stays in the viewport when the document scrolls
	moves bool            // it moves otherwise than the document (fixed, sticky)
	live  bool            // a canvas or video: what it shows changes without the layout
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
	out := signItems(c, t, opt, &r.nonce, nil)
	list := t.DisplayList()
	for k := range out {
		if b := list[out[k].index].Box; b != nil {
			out[k].moves = b.Fixed() || sticky[b]
		}
	}
	return out
}

// signItems returns the signatures of the display items that paint, in
// paint order, and where they paint in the image opt renders. offset, if
// not nil, returns an offset (CSS px) the geometry of a box's items is
// signed without: a box the compositor moves by itself is the same item
// wherever it moved. nonce counts the items that differ in every frame.
func signItems(c *Context, t *layout.Tree, opt paint.Options, nonce *uint64, offset func(b *layout.Box) (dx, dy float64)) []itemSig {
	list := t.DisplayList()
	areas := paint.ItemAreas(t, opt)
	ly := c.lyState()
	loaded := ly.signImage
	out := make([]itemSig, len(areas))
	for k, a := range areas {
		it := &list[a.Index]
		b := it.Box
		var dx, dy float64
		if offset != nil && b != nil {
			dx, dy = offset(b)
		}
		rect := func(h *sigHash, r layout.Rect) {
			r.X -= dx
			r.Y -= dy
			h.rect(r)
		}
		h := sigHash{h: 14695981039346656037}
		h.u64(uint64(it.Kind))
		h.u64(uint64(it.Frag))
		h.f64(a.Alpha)
		for _, e := range a.Effects {
			// the effect groups it is in: their filters, shapes, blending
			// and geometry
			h.ptr(e.Style)
			rect(&h, e.BorderBox())
			h.f64s(e.Margin[:])
			h.f64s(e.Border[:])
			h.f64s(e.Padding[:])
		}
		h.bool(it.Clipped)
		if it.Clipped {
			rect(&h, it.Clip)
		}
		h.xform(it.Xform)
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
			if rb := it.RoundClip; rb != nil {
				rect(&h, rb.BorderBox())
				h.ptr(rb.Style)
				h.f64s(rb.Border[:])
			}
			switch it.Kind {
			case layout.ItemBox, layout.ItemInline:
				for _, l := range b.Style.BgLayers {
					loaded(&h, l.URL)
				}
				for _, l := range b.Style.MaskLayers {
					loaded(&h, l.URL)
				}
			}
			switch it.Kind {
			case layout.ItemInline, layout.ItemText:
				if it.Frag < len(b.Frags) {
					fr := &b.Frags[it.Frag]
					rect(&h, fr.Rect)
					h.f64(fr.Baseline - dy)
					h.str(fr.Text)
					h.f64(fr.WordGap)
					h.bool(fr.First)
					h.bool(fr.Last)
					h.bool(fr.Trunc)
					h.u64(uint64(fr.TruncN))
					h.f64(fr.TruncW)
					if e := fr.Ellipsis; e != nil {
						h.f64(e.X - dx)
						h.str(e.Text)
						h.ptr(e.Style)
					}
				}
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
		if dx != 0 || dy != 0 {
			area = area.Sub(image.Pt(int(math.Round(dx*opt.Scale)), int(math.Round(dy*opt.Scale))))
		}
		out[k] = itemSig{sig: h.h, area: area, index: a.Index, fixed: b != nil && b.Fixed(),
			live: it.Kind == layout.ItemReplaced && b != nil && b.Pseudo == "" && b.Node != nil && isHTMLTag(b.Node, "canvas")}
	}
	return out
}

// replacedSig adds what a replaced element shows to its signature: the
// image of a URL, its animation frame and whether it is loaded,
// the checkedness of a control, the layout of a frame's document, an
// inline SVG document's elements and their styles (a video: its poster, or
// nothing while a video layer shows its frames); canvases and very large
// SVG documents, painted from what the layout does not show, differ in
// every frame.
func replacedSig(h *sigHash, c *Context, b *layout.Box, nonce *uint64) {
	n := b.Node
	if n == nil || b.Pseudo != "" {
		return
	}
	switch {
	case n.Namespace == "svg" && svgSig(h, c, n):
	case isHTMLTag(n, "canvas"), n.Namespace == "svg":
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
			if _, fallback := ly.images[u].(undecodedImage); fallback {
				ly.signImage(h, c.imgPaintFallback(n))
			}
		}
		h.bool(c.isChecked(n))
	}
}

// svgSig adds what an inline SVG document paints to a signature: its
// nodes, their attributes, text and styles, and whether the documents its
// <use>s show are loaded. It reports false for a document too large to
// sign.
func svgSig(h *sigHash, c *Context, n *html.Node) bool {
	const maxNodes = 2000
	count := 0
	var walk func(e *html.Node) bool
	walk = func(e *html.Node) bool {
		if count++; count > maxNodes {
			return false
		}
		h.ptr(e)
		switch e.Type {
		case html.ElementNode:
			h.str(e.Data)
			for _, a := range e.Attr {
				h.str(a.Namespace)
				h.str(a.Key)
				h.str(a.Val)
			}
			h.ptr(c.cssStyleOf(e, ""))
		case html.TextNode:
			h.str(e.Data)
		}
		for ch := e.FirstChild; ch != nil; ch = ch.NextSibling {
			if !walk(ch) {
				return false
			}
		}
		h.u64(0)
		return true
	}
	if !walk(n) {
		return false
	}
	ly := c.lyState()
	walkSVGUses(n, func(href string) {
		if doc, _ := c.svgExternalRef(href); doc != "" {
			h.str(doc)
			h.bool(ly.images[doc] != nil)
		}
	})
	return true
}

// canvasSig is the signature of the canvas background: the root's or the
// body's.
func canvasSig(t *layout.Tree) uint64 {
	h := sigHash{h: 14695981039346656037}
	for _, b := range []*layout.Box{t.Root} {
		h.ptr(b.Style)
		h.rect(b.BorderBox())
		for _, ch := range b.Children {
			if ch.Node != nil && ch.Node.Data == "body" {
				h.ptr(ch.Style)
				h.rect(ch.BorderBox())
				break
			}
		}
	}
	return h.h
}

// diffItems returns the areas of the items of a frame that are not in the
// frame before, in the same order, and of the items of the frame before
// that are not in it, moved by shift.
func diffItems(old, cur []itemSig, shift image.Point) []image.Rectangle {
	index := func(items []itemSig) map[uint64][]int32 {
		m := make(map[uint64][]int32, len(items))
		for i, it := range items {
			m[it.sig] = append(m[it.sig], int32(i))
		}
		return m
	}
	// next returns the first index of sig at or after i, -1 if none.
	next := func(m map[uint64][]int32, sig uint64, i int) int {
		l := m[sig]
		k := sort.Search(len(l), func(k int) bool { return int(l[k]) >= i })
		if k == len(l) {
			return -1
		}
		return int(l[k])
	}
	oldAt, curAt := index(old), index(cur)
	var out []image.Rectangle
	gone := func(it itemSig) { out = append(out, it.area.Add(shift)) }
	came := func(it itemSig) { out = append(out, it.area) }
	i, j := 0, 0
	for i < len(old) && j < len(cur) {
		if old[i].sig == cur[j].sig {
			i++
			j++
			continue
		}
		k := next(oldAt, cur[j].sig, i) // cur[j] further on in old
		l := next(curAt, old[i].sig, j) // old[i] further on in cur
		switch {
		case k >= 0 && (l < 0 || k-i <= l-j):
			for ; i < k; i++ {
				gone(old[i])
			}
		case l >= 0:
			for ; j < l; j++ {
				came(cur[j])
			}
		default:
			gone(old[i])
			came(cur[j])
			i++
			j++
		}
	}
	for ; i < len(old); i++ {
		gone(old[i])
	}
	for ; j < len(cur); j++ {
		came(cur[j])
	}
	return out
}

// sigHash hashes the parts of a signature (FNV-1a over 64-bit words).
type sigHash struct{ h uint64 }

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

func (s *sigHash) xform(x layout.Xform) {
	s.f64s([]float64{x.A, x.B, x.C, x.D, x.E, x.F})
}

// ptr adds the identity of a pointer.
func (s *sigHash) ptr(p any) { s.u64(maphash.Comparable(sigSeed, p)) }

var sigSeed = maphash.MakeSeed()

// imageLoader fetches the images a document shows in the background
// and adds them to it.
type imageLoader struct {
	page     *Page
	onChange func()

	mu       sync.Mutex // the fetches, from their goroutines
	fetching map[string]bool
	failed   map[string]bool
	merged   bool // images were added to the document since takeMerged
	fontWait bool // waiting for the document's fonts (watchFonts)
}

func newImageLoader(p *Page, onChange func()) imageLoader {
	return imageLoader{page: p, onChange: onChange, fetching: map[string]bool{}, failed: map[string]bool{}}
}

// watchFonts starts loading the fonts c's document asked for and calls
// onChange once they have loaded.
func (l *imageLoader) watchFonts(c *Context) {
	waits := c.fontsPending()
	if len(waits) == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fontWait {
		return // (a watch is on: it will ask for the frame that shows them)
	}
	l.fontWait = true
	go func() {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			select {
			case <-l.page.closed:
				cancel()
			case <-ctx.Done():
			}
		}()
		waitFonts(ctx, waits)
		l.mu.Lock()
		l.fontWait = false
		l.mu.Unlock()
		if ctx.Err() == nil && l.onChange != nil {
			l.onChange()
		}
	}()
}

// takeMerged reports whether images were added to the document since it
// was called before.
func (l *imageLoader) takeMerged() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	m := l.merged
	l.merged = false
	return m
}

// forget forgets the fetches for another document (they are dropped).
func (l *imageLoader) forget() {
	l.mu.Lock()
	defer l.mu.Unlock()
	clear(l.fetching)
	clear(l.failed)
}

// missing lists the images c's document and its frames show that are not
// loaded, fetched or failed.
func (l *imageLoader) missing(c *Context) []string {
	urls := c.paintImageURLs()
	l.watchFonts(c)
	l.mu.Lock()
	defer l.mu.Unlock()
	out := urls[:0]
	for _, u := range urls {
		if !l.fetching[u] && !l.failed[u] {
			out = append(out, u)
		}
	}
	const batch = 300 // (fetchImages' limit)
	if len(out) > batch {
		out = out[:batch]
	}
	for _, u := range out {
		l.fetching[u] = true
	}
	return out
}

// fetch fetches images in the background and adds them to the documents
// of doc that show them.
func (l *imageLoader) fetch(urls []string, base *url.URL, doc *Context) {
	go func() {
		got := l.page.fetchImages(context.Background(), urls, base, 30*time.Second)
		merged := false
		_ = l.page.Do(func(c *Context) {
			if c != doc || c.disposed {
				return
			}
			var merge func(c *Context, depth int)
			merge = func(c *Context, depth int) {
				if len(c.missingImageURLs()) > 0 {
					merged = true
				}
				c.mergeImages(got)
				if depth+1 >= maxPaintedFrameDepth {
					return
				}
				for _, f := range c.childFrames() {
					if f.ctx != nil && !f.ctx.disposed {
						merge(f.ctx, depth+1)
					}
				}
			}
			merge(c, 0)
		})
		l.mu.Lock()
		for _, u := range urls {
			delete(l.fetching, u)
			if got[u] == nil {
				l.failed[u] = true
			}
		}
		if merged {
			// what the items with these images paint changed, not their
			// signatures
			l.merged = true
		}
		l.mu.Unlock()
		if len(got) > 0 && l.onChange != nil {
			l.onChange()
		}
	}()
}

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
		for _, o := range open {
			out = append(out, o)
		}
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
