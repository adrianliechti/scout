package browser

import (
	"errors"
	"hash/maphash"
	"image"
	"image/color"
	"math"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/parallel"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/paint"
)

// A Compositor renders a page for a window that composites its layers and
// scrolls them by itself, on the GPU, as browsers do: the window scrolls
// at once, at the display's rate, and tells the page where it scrolled
// (Context.ScrollViewportTo), and the page catches up. The page is cut
// into layers, in paint order (LayerKind):
//
//   - document layers, which scroll with the document, come in tiles of
//     the document, which the window keeps: a frame paints the tiles that
//     come near the viewport and repaints what changed in those the window
//     has (the display items that differ in what they paint, where, or in
//     paint order, as Renderer finds them);
//   - fixed layers stay in the viewport;
//   - sticky layers the window moves by their StickyConstraint as it
//     scrolls, as layout would;
//   - video layers show the frames of a video that the page's MediaHost
//     plays, where the window draws them itself: what the page paints
//     after the video is in the layers above;
//   - canvas layers have the bitmap of a canvas, which the window scales
//     (CompositeOptions.Canvases).
//
// A frame that only scrolled paints the tiles that came near the viewport
// and nothing else. Images are fetched in the background: a frame shows
// the ones loaded, and the Compositor calls its onChange function when more
// have. Frames go ahead of the page's queued tasks (Page.DoFirst), and
// while a task the page runs holds them back, the tiles that the window
// scrolls to are painted off the event loop (compositor_raster.go).
type Compositor struct {
	page    *Page
	loader  imageLoader
	workers int

	// the frame before (on the page's event loop)
	ctx               *Context
	gen               uint64
	images, canvasSig uint64
	frames            uint64 // the frames' documents (framesRevision)
	tree              *layout.Tree
	scale             float64
	tile              int
	anchor, gridY     float64 // anchorY at the grid's origin and its current offset (CSS px)
	pw, ph            int     // the document's size in device pixels
	sx, sy            float64
	dir               float64   // where the viewport scrolled last: 1 down, -1 up
	vel               float64   // how fast it scrolls down (CSS px a second; up: < 0)
	ty                float64   // the last scroll position less scroll anchoring (track)
	at                time.Time // when the viewport last moved, or the first frame
	nonce             uint64
	signs             signBuf
	nextID            int
	layers            []*compLayer
	moved             bool // the last layering has other layers, or some elsewhere (sameShown)
	scroll            []Scroller
	popup             int // the popup's layer (popup.go; 0: none)

	selection paint.TextSelection
	highlight *paint.Highlight
	canvases  map[*html.Node]*canvasUse // those that change (compositor_canvas.go)
	looks     map[*html.Node]canvasLook // of all canvases, in the last layering
	pause     time.Duration             // canvasPause
	took      time.Duration             // the last frame, on the loop
	readings  []layerReading            // bitmaps of the frame that the GPU has yet to deliver
	fades     []canvasFade              // those of them to fade
	overlays  func(*CompositorFrame)    // fixed layers that sample those bitmaps

	// frames off the event loop (compositor_raster.go)
	mu      sync.Mutex      // the frames' state, above: a frame on the loop or off it holds it
	queued  *loopFrame      // the frame queued on the loop, not returned yet (Frame's)
	commits uint64          // counts the layerings (relayer)
	changed time.Time       // when the last of them was
	row     int             // how many came within still of the one before
	still   time.Duration   // snapStill
	snap    *compSnap       // what frames off the loop paint
	last    CompositorFrame // the sizes and colors of the last frame on the loop
	more    bool            // the last frame off the loop had more to paint (More)

	// the images derived from those the page shows, for the tiles and
	// frames after; dropped when nothing painted for a while
	cache *paint.Cache
	idle  *time.Timer
	tiles *tileBuffers
	// An embedded document and the tiles that show it can each fill
	// the pool at high device scales. Keep their reuse independent.
	embedded *tileBuffers
}

// derivedKept is how long a compositor that paints nothing keeps the images
// it derived: a page at rest does without them.
const derivedKept = 3 * time.Second

// CompositeOptions say how to render a frame.
type CompositeOptions struct {
	// Scale is the device scale factor (0: the page's, see
	// SetDeviceScaleFactor).
	Scale float64
	// TileSize is the size of the tiles of document layers in device
	// pixels (default 512).
	TileSize int
	// MoveTiles: the window applies CompositorLayer.TileY to document
	// tiles. This keeps the tiles of content moved by scroll anchoring.
	MoveTiles bool
	// Prefetch is how far beyond the viewport tiles are painted, in
	// viewport heights in the direction of the scrolling (half that in the
	// other; default 1), and further while the viewport scrolls fast: as
	// far as it scrolls in skewTime, up to skewLimit viewports. Keep is
	// how far the window keeps them (default 2.5, and at least that far
	// ahead): a frame drops the tiles further away.
	Prefetch, Keep float64
	// Budget bounds the time a frame paints tiles out of view (default
	// 8ms). With Window the default also limits how many pixels a frame
	// adds out of view. Tiles in view are always painted together, so that
	// a frame never shows parts of two layouts.
	Budget time.Duration
	// Live blinks the text caret and repaints the canvases whose bitmaps
	// changed (as the page draws, not in every frame).
	Live bool
	// Canvases: the window shows CanvasLayers, for the canvases that change
	// all the time (with Live).
	Canvases bool
	// Full renders the page afresh, as a new generation.
	Full bool
	// Before, if not nil, runs on the event loop as the frame starts, in
	// the same task: a window scrolls the viewport there to where it is
	// now (Context.ScrollViewportTo), so that a frame that waited for a
	// busy page paints the tiles where the window is when it runs.
	Before func(c *Context)
	// Window, if not nil, returns where the window scrolled the viewport
	// (CSS px) since Before told the page, if it did: while a task of the
	// page holds the frame back, Frame paints the tiles there off the
	// event loop (see Compositor.raster).
	Window func() (x, y float64, scrolled bool)
	// Visual, unless empty, is the part of the viewport the window shows
	// (CSS px of the viewport) while it magnifies the page, as a pinch
	// does: the tiles in view, and those painted ahead, are this part's.
	Visual layout.Rect
}

// LayerKind is how a layer moves when the viewport scrolls.
type LayerKind uint8

const (
	// DocumentLayer scrolls with the document. It comes in tiles.
	DocumentLayer LayerKind = iota
	// FixedLayer stays in the viewport.
	FixedLayer
	// StickyLayer scrolls with the document and moves by the offset of
	// its Sticky constraint at the viewport's scroll position.
	StickyLayer
	// VideoLayer shows a video's frames, which the window gets from the
	// page's MediaHost, where its Video placement says. It has no tiles
	// or content of its own.
	VideoLayer
	// CanvasLayer shows a canvas: its LayerContent is the bitmap, and where
	// the window scales it to. It scrolls with the document, or stays in
	// the viewport when Fixed.
	CanvasLayer
)

// CompositorLayer is a layer of the page.
type CompositorLayer struct {
	ID   int
	Kind LayerKind
	// Opaque: the layer covers what is below it (the bottom document
	// layer, which paints the canvas). The others are transparent where
	// they paint nothing.
	Opaque bool
	// TileY offsets the grid of a DocumentLayer in device pixels when
	// MoveTiles is enabled. The first row can then have a negative index.
	TileY int
	// Sticky is a StickyLayer's constraint: its content is drawn moved by
	// Sticky.Offset at the viewport's scroll position. (Also a
	// VideoLayer's, whose video is in a sticky box: Video.Stuck.)
	Sticky layout.StickyConstraint
	// Video is a VideoLayer's placement.
	Video VideoPlacement
	// Fixed: a CanvasLayer stays in the viewport.
	Fixed bool
}

// VideoPlacement says where a VideoLayer shows its video's frames.
type VideoPlacement struct {
	// Player is the MediaHost's player of the video.
	Player int
	// Rect is the video's content box, in CSS px: of the document, or of
	// the viewport when Fixed. A video in a sticky box (Stuck) moves by
	// the layer's Sticky constraint.
	Rect  layout.Rect
	Fixed bool
	Stuck bool
	// Fit is its object-fit: contain, cover, fill, none or scale-down.
	Fit string
	// Clip, unless empty, is the part of the page the video shows in (its
	// ancestors' overflow clips), in Rect's coordinates.
	Clip layout.Rect
	// Show: the video shows its frames; else what is painted below it
	// (its poster) shows.
	Show bool
}

// TileRef names a tile of a document layer: its column and row, so that
// its top left pixel is (X*TileSize, Y*TileSize + TileY) of the document at the
// frame's scale.
type TileRef struct{ Layer, X, Y int }

// TileUpdate is the new content of a tile, or of part of it.
type TileUpdate struct {
	TileRef
	// Size is the tile's size in pixels: TileSize, but at the document's
	// right and bottom edges. A tile whose size differs from the size the
	// window has, or that the window doesn't have, is painted whole.
	Size image.Point
	// Image is what was painted, at its place in the tile: Image.Bounds()
	// is the area of the tile painted.
	Image *image.RGBA
}

// LayerContent is the new content of a fixed, sticky or canvas layer.
type LayerContent struct {
	Layer int
	// X and Y are where the top left corner of Image goes, in CSS px: in
	// the viewport for a fixed layer; in the document, without the sticky
	// offset, for a sticky layer. Image's pixels are device pixels where
	// the layer is where it was painted; a sticky layer's are where the
	// box sticks to the viewport.
	X, Y float64
	// W and H are the size of a canvas layer in CSS px: Image fills it,
	// scaled. (0: another layer, whose pixels are device pixels.)
	W, H float64
	// Image is the content, its Bounds() at (0, 0); nil when the layer
	// paints nothing. A canvas layer's is valid until the next frame.
	Image *image.RGBA
	// Size, when not zero, is the size of a content the window has, of
	// which Image is only a part that changed, its Bounds() where that
	// is. A layer can have several of them in a frame.
	Size image.Point
	// Damage, when non-nil, is the only part of Image that changed.
	// An empty rectangle means only the layer's position changed.
	Damage *image.Rectangle
}

// Patch returns the pixels to upload at their place in the layer, or
// nil when the window can keep the image or the layer paints nothing.
func (c LayerContent) Patch() *image.RGBA {
	if c.Damage == nil || c.Image == nil {
		return c.Image
	}
	if c.Damage.Empty() {
		return nil
	}
	return c.Image.SubImage(*c.Damage).(*image.RGBA)
}

// ContentSize is the size of the whole content, in the pixels of Image.
func (c LayerContent) ContentSize() image.Point {
	if c.Image == nil || c.Size != (image.Point{}) {
		return c.Size
	}
	return c.Image.Rect.Size()
}

// Scroller is an element that scrolls its content: a scroll container
// with user scrollable overflow, or a frame whose document scrolls.
type Scroller struct {
	// Rect is its padding box (a frame's content box) in CSS px, of the
	// document or, for a fixed one, of the viewport.
	Rect  layout.Rect
	Fixed bool
	// X and Y: it can scroll horizontally, vertically.
	X, Y bool
	// ScrollX and ScrollY are its scroll position, MaxX and MaxY the
	// furthest it scrolls.
	ScrollX, ScrollY, MaxX, MaxY float64
}

// CompositorFrame is what changed since the frame before. A window
// applies it in the order of its fields: Reset, Layers, Drops, Tiles and
// Contents.
type CompositorFrame struct {
	// Deferred: keep the previous frame until the new document can
	// restore its scroll position. No other fields are set.
	Deferred bool
	// OffLoop: the frame was painted off the event loop, for where the
	// window scrolled (CompositeOptions.Window). Its sizes and scroll
	// position are those of the last frame on the loop: the page may have
	// scrolled since.
	OffLoop bool
	// Reset: the window drops all layers and their tiles (another
	// document, scale or tile size). Generation counts the resets.
	Reset      bool
	Generation uint64
	Scale      float64
	TileSize   int
	// Width and Height are the document's scrollable size, in CSS px, at
	// least the viewport's, ViewportWidth and ViewportHeight.
	Width, Height                 float64
	ViewportWidth, ViewportHeight float64
	// ScrollX and ScrollY are the page's scroll position: where the
	// window scrolled it, or where the page itself did.
	ScrollX, ScrollY float64
	// ScrollShift is how much of it is scroll anchoring's
	// (Context.ScrollShift).
	ScrollShift float64
	// UserScrollX and UserScrollY: the user may scroll the viewport on
	// that axis (not when the document's overflow is hidden there).
	UserScrollX, UserScrollY bool
	Fullscreen               bool // the document requests the whole window
	// Background is the canvas's color, for where no tile is painted yet.
	Background color.NRGBA

	// Layers, when LayersChanged, are the layers in paint order: the
	// window drops the tiles and contents of the others.
	LayersChanged bool
	Layers        []CompositorLayer
	// Drops are tiles to drop: far from the viewport, or changed out of
	// view.
	Drops []TileRef
	// Tiles are the tiles painted.
	Tiles []TileUpdate
	// Contents are the new contents of fixed, sticky and canvas layers.
	Contents []LayerContent
	// Scrollers, when ScrollersChanged, are the elements that scroll
	// their content, for a window that sends the wheel over them to the
	// page rather than scroll the viewport.
	ScrollersChanged bool
	Scrollers        []Scroller
	// More: tiles near the viewport are still to be painted, by the next
	// frame.
	More bool
}

// Changed reports whether the window has anything to apply.
func (f *CompositorFrame) Changed() bool {
	return f.Reset || f.LayersChanged || f.ScrollersChanged || len(f.Drops) > 0 || len(f.Tiles) > 0 || len(f.Contents) > 0
}

// Prefetching while the viewport scrolls: the tiles as far ahead as it
// scrolls in skewTime, up to skewLimit viewport heights. The speed is
// taken as 0 when the viewport has not moved for scrollStill.
const (
	skewTime    = 500 * time.Millisecond
	skewLimit   = 4
	scrollStill = 100 * time.Millisecond
)

// Layer limits: a page whose fixed and sticky boxes cut the document into
// more document layers than maxDocLayers paints later runs into the last
// one. The same applies to fixed layers. A native video always starts a
// new run above it, even at the limit (at most one extra of each kind
// per video), so menus and controls stay above the movie.
const (
	maxDocLayers   = 4
	maxFixedLayers = 8
	maxVideoLayers = 8
	maxLayerPixels = 16384
)

type compLayer struct {
	CompositorLayer
	key   layerKey
	items []layout.DisplayItem // its display items, in opacity groups
	open  []int                // the opacity groups open at its last item (display list indexes)
	first int                  // the display list index of its first item
	// backdrop: an item filters or blends with what is painted below it
	// (backdrop-filter, mix-blend-mode): the layer paints that below it,
	// from the display items before first (paint.Options.Below), again
	// where that changes or moves (repaint)
	backdrop         bool
	fixedBackgrounds []image.Rectangle // document areas whose backgrounds track the viewport
	sigs             []itemSig         // its items' (areas: of the document, the viewport, or without the sticky offset)
	covered          int               // leading items completely hidden by a solid fill in this layer
	live             []int             // its canvases' items (indexes in sigs)
	// memory for those of the next frame
	spareItems []layout.DisplayItem
	spareSigs  []itemSig

	// a document layer's tiles the window has
	tiles map[image.Point]*compTile

	// the parts of frames' documents its frame elements show, where a
	// frame's video cuts it (media_frames.go)
	frameParts map[*html.Node]framePart
	// what it paints of videos with a layer and controls: their poster
	// (below the layer), or their controls (above it)
	videoParts map[*html.Node]videoPart

	// a fixed or sticky layer's content: the area its items paint
	// (device px), the image's top left corner and size (device px),
	// whether to paint all of it again, and else the parts of a fixed
	// layer's to (image pixels)
	rect   image.Rectangle
	origin [2]float64
	size   image.Point
	stale  bool
	dirty  []image.Rectangle
	bands  imageBands
	placed [2]float64 // where the window has that image
	// where that or a canvas layer's was in the document when the layers
	// above it last looked (device px)
	seen image.Rectangle

	// a canvas layer's content: where it shows (CSS px), its opacity, and
	// its bitmap at that
	canvas layout.Rect
	alpha  float64
	bitmap *image.RGBA
}

type compTile struct {
	size  image.Point
	empty bool              // a transparent layer paints nothing there: the window has no tile
	dirty []image.Rectangle // what to repaint, in tile pixels
	bands imageBands        // only for tiles painted more than once
}

// layerKey identifies a layer from frame to frame.
type layerKey struct {
	kind   LayerKind
	n      int        // successive layers of a kind, or parts of a sticky box
	node   *html.Node // sticky layers: the sticky box's; video and canvas layers: the element
	pseudo string
}

// NewCompositor returns a compositor of p. onChange, if not nil, is called
// from another goroutine when images the page shows have loaded, and a
// new frame would show them.
func (p *Page) NewCompositor(onChange func()) *Compositor {
	p.painted.Store(true)
	return &Compositor{page: p, loader: newImageLoader(p, onChange), workers: runtime.GOMAXPROCS(0),
		cache: paint.NewCache(0), tiles: new(tileBuffers), embedded: new(tileBuffers), pause: canvasPause, still: snapStill}
}

// A window can give back the pixels it has uploaded. Keep a bounded
// number of buffers per compositor, including the edges of the document,
// partial updates and fixed layers. Drop them when the page goes idle.
type tileBuffers struct {
	mu    sync.Mutex
	free  []*image.RGBA
	bytes int
	idle  *time.Timer
}

const (
	defaultTileSize = 512
	tileBufferLimit = 24 << 20
	maxTileBuffers  = 96
)

func (b *tileBuffers) take(r image.Rectangle) *image.RGBA {
	w, h := r.Dx(), r.Dy()
	if w <= 0 || h <= 0 || w > maxLayerPixels || h > maxLayerPixels || w*h*4 > tileBufferLimit {
		return image.NewRGBA(r)
	}
	n := w * h * 4
	// Search from the newest, taking the smallest buffer that fits.
	// Don't tie up a full tile for a tiny patch.
	b.mu.Lock()
	best, limit := -1, 4*n
	for i := len(b.free) - 1; i >= 0; i-- {
		if size := cap(b.free[i].Pix); size >= n && size <= limit {
			best = i
			if size == n {
				break
			}
			limit = size - 1
		}
	}
	if best < 0 {
		b.mu.Unlock()
		return image.NewRGBA(r)
	}
	im := b.free[best]
	b.free = slices.Delete(b.free, best, best+1)
	b.bytes -= cap(im.Pix)
	b.mu.Unlock()

	// PaintInto replaces every pixel in the rectangle. Clear any unused
	// tail so extending Pix to its capacity cannot reveal a prior frame.
	if len(im.Pix) > n {
		clear(im.Pix[n:])
	}
	im.Pix, im.Rect, im.Stride = im.Pix[:n], r, 4*w
	return im
}

// put is called under the lock. Prefer the most recently used sizes.
func (b *tileBuffers) put(im *image.RGBA) {
	if im == nil || len(im.Pix) == 0 || cap(im.Pix) > tileBufferLimit {
		return
	}
	n := 0
	b.bytes += cap(im.Pix)
	for b.bytes > tileBufferLimit || len(b.free)-n >= maxTileBuffers {
		b.bytes -= cap(b.free[n].Pix)
		n++
	}
	b.free = append(slices.Delete(b.free, 0, n), im)
}

// frameBuffers holds the intermediate images of embedded documents for
// one paint. The serialized image callback lends them to all tile workers
// until the last worker finishes. They never belong to the window.
type frameBuffers struct {
	pool *tileBuffers
	used []*image.RGBA
}

func (b *frameBuffers) take(r image.Rectangle) *image.RGBA {
	im := b.pool.take(r)
	b.used = append(b.used, im)
	return im
}

func (b *frameBuffers) release() {
	if len(b.used) == 0 {
		return
	}
	b.pool.mu.Lock()
	defer b.pool.mu.Unlock()
	for _, im := range b.used {
		b.pool.put(im)
	}
	b.pool.expire()
}

// ReleaseFrame lets the compositor reuse the pixels of a frame. It is
// optional. Pass the frame unmodified, once, after the window has finished
// reading its pixels. Its images must not be used again.
func (cp *Compositor) ReleaseFrame(f CompositorFrame) {
	if len(f.Tiles) == 0 && len(f.Contents) == 0 {
		return
	}
	b := cp.tiles
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range f.Tiles {
		b.put(f.Tiles[i].Image)
		f.Tiles[i].Image = nil
	}
	for i := range f.Contents {
		c := &f.Contents[i]
		if c.W == 0 && c.H == 0 { // canvas bitmaps belong to their surfaces
			b.put(c.Image)
			c.Image = nil
		}
	}
	b.expire()
}

// expire schedules the release of idle buffers under the lock.
func (b *tileBuffers) expire() {
	if len(b.free) != 0 {
		if b.idle == nil {
			b.idle = time.AfterFunc(derivedKept, func() {
				b.mu.Lock()
				b.free, b.bytes = nil, 0
				b.mu.Unlock()
			})
		} else {
			b.idle.Reset(derivedKept)
		}
	}
}

// Frame renders the next frame. It is for one goroutine at a time. It runs
// on the event loop ahead of the tasks the page has queued (Page.DoFirst),
// so a window gets its frames while the page is busy. A task the page is
// running holds it back all the same: then, when the window has scrolled
// (CompositeOptions.Window), Frame paints the tiles that came into view
// off the loop, from the page as the last frame on the loop left it, as
// Chrome's compositor rasterizes the tree it committed last (see raster).
// The frame on the loop comes with a later call.
func (cp *Compositor) Frame(o CompositeOptions) (CompositorFrame, error) {
	q := cp.queued
	if q != nil && o.Full && !q.full {
		// (a frame afresh replaces what the one queued changes)
		cp.wait(q)
		if _, err := cp.take(q); err != nil {
			cp.queued = nil
			return CompositorFrame{}, err
		}
		q = nil
	}
	if q == nil {
		q = cp.queue(o)
		cp.queued = q
	}
	for closed := false; q.late != nil && !q.ran.Load() && !closed; {
		select {
		case <-q.done:
		case <-cp.page.closed:
			closed = true
		case <-q.late.C:
			if f, ok := cp.raster(o, q); ok {
				return f, nil
			}
		}
	}
	cp.wait(q)
	cp.queued = nil
	return cp.take(q)
}

// frame renders the next frame on the event loop, and starts fetching the
// images it lacks.
func (cp *Compositor) frame(c *Context, o CompositeOptions, newerScroll bool) (CompositorFrame, error) {
	c.page.paintingFrames, c.page.liveFrame = true, o.Live
	defer func() { c.page.paintingFrames = false }()
	// A live window would take an intermediate frame at (0, 0) for a
	// request to scroll back to the top.
	if o.Live && (!o.Full && c.reloadScroll != nil || c.renderBlocked()) {
		return CompositorFrame{Deferred: true}, nil
	}
	start := time.Now()
	defer func() { cp.took = time.Since(start) }()
	cp.cache.NextFrame()
	selection := c.fieldSelection(o.Live)
	tree := c.layoutTree() // (moves sticky boxes to the scroll position)
	if tree == nil || tree.Root == nil {
		return CompositorFrame{}, errors.New("composite: no document")
	}
	scale := o.Scale
	if scale <= 0 {
		scale = c.page.deviceScale
	}
	if scale <= 0 || math.IsNaN(scale) {
		scale = 1
	}
	ts := o.TileSize
	if ts <= 0 {
		ts = defaultTileSize
	}
	sx, sy := c.windowScroll()
	vw, vh := c.viewport()
	w, h := vw, vh
	if root := documentElement(c.doc); root != nil {
		mx, my, _ := c.maxScroll(root)
		w, h = vw+mx, vh+my
	}
	pw, ph := devicePixels(w*scale), devicePixels(h*scale)

	merged := cp.loader.takeMerged()
	f := CompositorFrame{Scale: scale, TileSize: ts, Width: w, Height: h, ViewportWidth: vw, ViewportHeight: vh,
		ScrollX: sx, ScrollY: sy, ScrollShift: c.page.scrollShift}
	f.UserScrollX, f.UserScrollY = c.ViewportUserScrolls()
	f.Fullscreen = c.fullscreenElement() != nil
	now := time.Now()
	if o.Full || c != cp.ctx || scale != cp.scale || ts != cp.tile || gutterMoved(cp.tree, tree, sx-cp.sx, sy-cp.sy) {
		cp.gen++
		cp.layers, cp.tree, cp.scroll, cp.canvases, cp.looks = nil, nil, nil, nil, nil
		cp.cache.Clear()
		f.Reset = true
		cp.dir, cp.vel, cp.ty, cp.at = 1, 0, sy-f.ScrollShift, now
	} else if !newerScroll {
		cp.track(sy-f.ScrollShift, now)
	}
	f.Generation = cp.gen

	highlight := c.highlight(o.Live)
	f.Background = highlight.DimColor(canvasBackground(tree))
	var buffers *frameBuffers
	if len(c.childFrames()) != 0 {
		buffers = &frameBuffers{pool: cp.embedded}
		defer buffers.release()
	}
	opt := paint.Options{
		Clip:          layout.Rect{W: w, H: h},
		Highlight:     highlight,
		ScrollX:       sx,
		ScrollY:       sy,
		Scale:         scale,
		Image:         c.paintImages(nil, scale, 0, buffers),
		URLImage:      c.lyState().paintable,
		Refs:          c.svgRefs,
		MediaControls: c.mediaControls,
		Checked:       c.isChecked,
		Selection:     selection,
		Cache:         cp.cache,
	}
	images := c.sampleImages(time.Now(), 0)
	opt.Progress = c.lyState().busy.phase
	frames := c.framesRevision(0)
	// (the tiles dim the canvases around the matches of a search)
	dims := highlight.Dims()
	canvases := o.Live && o.Canvases && !dims
	turned := dims != cp.highlight.Dims()
	busy := canvases && cp.busyCanvases(c, now)
	prevGrid := cp.gridY
	cp.moveGrid(c, tree, o.MoveTiles && !f.Reset, scale, ts)
	layoutChanged := f.Reset || tree != cp.tree || frames != cp.frames || merged || cp.selection != selection || cp.gridY != prevGrid
	relayered := layoutChanged || cp.images != images || busy || turned
	if !relayered && cp.highlight != highlight && !cp.rehighlight(tree, opt, ts) {
		relayered = true
	}
	cp.images, cp.frames = images, frames
	cp.selection, cp.highlight = selection, highlight
	// (the images nearest the viewport first: when it scrolled, the order
	// changes)
	cp.loader.update(c, layoutChanged || sx != cp.sx || sy != cp.sy)
	if relayered {
		cp.commits++
		cp.relayer(c, tree, opt, ts, pw, ph, canvases, now, &f)
		if turned {
			cp.repaintAll(pw, ph, ts)
		}
		if sc := c.scrollers(tree); f.Reset || !slices.Equal(sc, cp.scroll) {
			f.ScrollersChanged, f.Scrollers, cp.scroll = true, sc, sc
		}
	}
	if pw != cp.pw || ph != cp.ph || cp.gridY != prevGrid {
		cp.resize(pw, ph, ts, &f)
	}
	scrolled := sx != cp.sx || sy != cp.sy
	if scrolled || cp.tree != nil && cp.tree.Viewport != tree.Viewport {
		var damage map[*compLayer][]image.Rectangle
		// The document moves under fixed layers, but under a sticky
		// layer only while it sticks. Changes in lower layers, including
		// a fixed one crossing the sticky box, are handled by repaint.
		for _, l := range cp.layers {
			if len(l.fixedBackgrounds) > 0 {
				if l.Kind == DocumentLayer {
					if damage == nil {
						damage = make(map[*compLayer][]image.Rectangle)
					}
					damage[l] = l.fixedBackgrounds
				} else {
					l.stale = true
				}
			}
			if !l.backdrop || l.Kind == DocumentLayer || l.stale {
				continue
			}
			if l.Kind == StickyLayer {
				ox, oy := l.Sticky.Offset(cp.sx, cp.sy)
				x, y := l.Sticky.Offset(sx, sy)
				if x == ox && y == oy {
					continue
				}
			}
			l.stale = true
		}
		if !relayered || len(damage) > 0 {
			repaint(cp.layers, damage, tree, opt, ts, false, false)
		}
	}
	cp.ctx, cp.tree, cp.scale, cp.tile, cp.pw, cp.ph, cp.sx, cp.sy = c, tree, scale, ts, pw, ph, sx, sy

	if o.Live && !relayered {
		// (relayering signs the canvases' bitmaps, and repaints those that
		// changed with the rest)
		cp.redraw(c, tree, opt, ts)
	}
	jobs := cp.jobs(o, ts, cp.sx, cp.sy, vw, vh, &f, nil)
	if len(jobs) > 0 {
		if cp.idle == nil {
			cp.idle = time.AfterFunc(derivedKept, cp.cache.Clear)
		} else {
			cp.idle.Reset(derivedKept)
		}
	}
	paints := time.Now()
	cp.canvasContents(c, &f)
	nowJobs := cp.deferBackdrops(c, jobs, tree, opt, o)
	cp.paint(nowJobs, tree, opt, o, &f, func(l *compLayer) []layout.DisplayItem { return l.items })
	if relayered {
		// what animations cost, for how often they run (cssUnseen)
		cost := paints.Sub(start) + time.Since(paints)*time.Duration(min(cp.workers, len(jobs)))
		c.page.frameCost = (c.page.frameCost + float64(cost)/float64(time.Millisecond)) / 2
	}
	if o.Live && relayered && len(jobs) > 0 && c.awaitingPaint() {
		cp.timePaint(c, tree, opt, start)
	}
	cp.popupLayer(c, scale, &f)
	c.page.unseen = !scrolled && !f.Reset && !(relayered && cp.moved) && len(f.Contents) == 0 && !slices.ContainsFunc(jobs, func(j compJob) bool { return !j.near })
	cp.last = f.metrics()
	if o.Window != nil && !cp.animating(now, relayered, now.Sub(c.page.userScrolled) < scrollingFor) {
		cp.snapshot(c, tree, opt, false)
	}
	return f, nil
}

// A skip link or an icon can register first-contentful-paint on its own.
// While parsing, give the window priority until a frame shows some text
// or a larger image, like WebKit's visually non-empty layout milestone.
// This affects scheduling only. Small pages finish at the end of parsing.
func (c *Context) awaitingPaint() bool {
	return len(c.paintMarks) < 2 || c.readyState == "loading" && !c.visualContent
}

// timePaint reports the first frame that shows something of the page, and
// the first that shows content of it (Paint Timing's first-paint and
// first-contentful-paint).
func (cp *Compositor) timePaint(c *Context, tree *layout.Tree, opt paint.Options, start time.Time) {
	something, content := false, false
	chars := 0
	for _, it := range tree.DisplayList() {
		b := it.Box
		if b == nil || b.Style == nil {
			continue
		}
		switch it.Kind {
		case layout.ItemText:
			for range strings.TrimSpace(b.Frags[it.Frag].Text) {
				content = true
				chars++
				if chars > 32 {
					c.visualContent = true
					break
				}
			}
		case layout.ItemReplaced:
			if b.Node != nil && opt.Image != nil && opt.Image(b.Node) != nil {
				content = true
				c.visualContent = b.W*b.H > 32*32
			}
			something = true
		case layout.ItemBox, layout.ItemInline:
			something = something || b.Style.BgColor.A > 0 || len(b.Style.BgLayers) > 0 || b.Border != [4]float64{}
		}
		if c.visualContent || content && c.readyState != "loading" {
			break
		}
	}
	if len(c.paintMarks) == 2 || !something && !content {
		return
	}
	began := float64(start.Sub(c.timeOrigin).Microseconds()/100) / 10
	if len(c.paintMarks) == 0 {
		c.markPaint(paintMark{"first-paint", began, c.now()})
	}
	if content {
		shown := c.now()
		if len(c.paintMarks) == 1 && c.paintMarks[0].paint == began {
			shown = c.paintMarks[0].shown
		}
		c.markPaint(paintMark{"first-contentful-paint", began, shown})
	}
}

// track follows the viewport's scrolling, to paint ahead of it. Subtract
// scroll anchoring on and off the loop: a collapsing header can otherwise
// reverse the direction between two scroll samples.
func (cp *Compositor) track(y float64, now time.Time) {
	// Frames for images or animations between two scroll samples don't
	// shorten the interval over which the viewport moved. Counting from
	// the last paint can make a slow scroll prefetch several screens.
	if y != cp.ty {
		dy, dt := y-cp.ty, now.Sub(cp.at).Seconds()
		cp.dir = math.Copysign(1, dy)
		// Two wheel steps can arrive almost together. Average distance
		// over time, giving the previous speed two frames at 60 Hz.
		const frame = 1.0 / 60
		if dy*cp.vel > 0 {
			cp.vel += (dy - dt*cp.vel) / (dt + 2*frame)
		} else {
			cp.vel = dy / max(dt, frame)
		}
		cp.ty, cp.at = y, now
	} else if now.Sub(cp.at) > scrollStill {
		cp.vel = 0
	}
}

// devicePixels rounds a length in device pixels up, as paint.Size does.
func devicePixels(v float64) int { return max(1, int(math.Ceil(v-0.001))) }

// canvasBackground is the color of the canvas: the root's background color, or
// the body's, propagated to it (paint.CanvasColor when it has none).
func canvasBackground(t *layout.Tree) color.NRGBA {
	base := paint.CanvasColor(t)
	src := paint.CanvasSource(t)
	if src == nil || src.Style.BgColor.A == 0 {
		return base
	}
	c := src.Style.BgColor
	if c.A < 255 {
		// over the canvas color of the window
		a := float64(c.A) / 255
		mix := func(v, b uint8) uint8 { return uint8(math.Round(float64(v)*a + float64(b)*(1-a))) }
		c = color.NRGBA{mix(c.R, base.R), mix(c.G, base.G), mix(c.B, base.B), 255}
	}
	return c
}

// moveGrid follows the viewport anchor. Compare and paint document items
// in that grid's coordinates, like a sticky layer. During a transition
// keep even the fraction of a pixel so that a resizing header doesn't
// invalidate every line at every frame. Snap back to the device grid
// when the transition ends. A patterned canvas has its own origin.
func (cp *Compositor) moveGrid(c *Context, tree *layout.Tree, enabled bool, scale float64, ts int) {
	at := c.lyState().anchorY
	y := at - cp.anchor
	if enabled && y != 0 {
		if b := paint.CanvasSource(tree); b != nil && len(b.Style.BgLayers) > 0 {
			enabled = false
		}
	}
	if !enabled || math.Abs(y*scale) > float64(ts) {
		cp.anchor, cp.gridY = at, 0
		return
	}
	if c.css == nil || c.css.anim == nil || len(c.css.anim.trans) == 0 {
		y = math.Round(y*scale) / scale
	}
	cp.gridY = y
}

// relayer cuts the display list of a new layout (or of one whose images
// loaded) into layers, and finds what changed in each since the frame
// before: the layers' tiles get the areas to repaint. busy says that
// canvases that change all the time get layers.
func (cp *Compositor) relayer(c *Context, tree *layout.Tree, opt paint.Options, ts, pw, ph int, busy bool, now time.Time, f *CompositorFrame) {
	sx, sy, s := opt.ScrollX, opt.ScrollY, opt.Scale

	// the boxes in sticky layers, by the sticky positioned box of the
	// layer, and the offsets of those
	var stuck map[*layout.Box]*layout.Box
	offsets := map[*layout.Box][2]float64{}
	if tree.Scroll(sx, sy) {
		stuck = map[*layout.Box]*layout.Box{}
		var walk func(b, root *layout.Box)
		walk = func(b, root *layout.Box) {
			if b.Fixed() {
				root = nil // a fixed box doesn't move with a sticky ancestor
			} else if root == nil {
				if sc, ok := b.Sticky(); ok && sc.Viewport {
					root = b
					dx, dy := sc.Offset(sx, sy)
					offsets[b] = [2]float64{dx, dy}
				}
			}
			if root != nil {
				stuck[b] = root
			}
			for _, ch := range b.Children {
				walk(ch, root)
			}
		}
		walk(tree.Root, nil)
	}
	var offset func(b *layout.Box) (dx, dy float64, moves bool)
	if len(offsets) > 0 || cp.gridY != 0 {
		offset = func(b *layout.Box) (float64, float64, bool) {
			if r := stuck[b]; r != nil {
				o := offsets[r]
				return o[0], o[1], true
			}
			if !b.Fixed() {
				return 0, cp.gridY, false
			}
			return 0, 0, false
		}
	}
	near := cp.near(tree, opt, ts, f)
	sigs := signItems(c, tree, opt, &cp.nonce, offset, near, &cp.signs)

	// cut the items into layers, in runs of the same kind
	list := tree.DisplayList()
	view := image.Pt(int(math.Round(sx*s)), int(math.Round(sy*s)))
	var layers []*compLayer
	videos := 0
	canvases := maxCanvasLayers // that may get a layer
	if !busy || blendsInTiles(list) {
		canvases = 0
	}
	looks := cp.looks
	cp.looks = nil
	type runs struct {
		last          *compLayer
		count, videos int
	}
	var docs, fixed runs
	sticky := map[*layout.Box]*runs{}
	old := make(map[layerKey]*compLayer, len(cp.layers))
	for _, l := range cp.layers {
		old[l.key] = l
	}
	add := func(key layerKey) *compLayer {
		l := &compLayer{CompositorLayer: CompositorLayer{Kind: key.kind}, key: key}
		if key.kind == DocumentLayer {
			l.TileY = int(math.Round(cp.gridY * s))
		}
		if p := old[key]; p != nil {
			// (most frames have about the items of the one before: they
			// take the memory of the one before that)
			l.items, l.sigs = p.spareItems, p.spareSigs
			p.spareItems, p.spareSigs = nil, nil
			if n := len(p.items); cap(l.items) < n {
				l.items = make([]layout.DisplayItem, 0, n+n/16+4)
			}
			if n := len(p.sigs); cap(l.sigs) < n {
				l.sigs = make([]itemSig, 0, n+n/16+4)
			}
		}
		layers = append(layers, l)
		return l
	}
	var cur *compLayer
	// Return the layer for the next item in paint order. A run can only
	// be reused if there has been no video since it was created.
	layerFor := func(b *layout.Box) *compLayer {
		r, limit := &docs, maxDocLayers
		key := layerKey{kind: DocumentLayer}
		root := stuck[b]
		switch {
		case b != nil && b.Fixed():
			r, limit = &fixed, maxFixedLayers
			key.kind = FixedLayer
		case root != nil:
			if sticky[root] == nil {
				sticky[root] = &runs{}
			}
			r, limit = sticky[root], 1
			key = layerKey{kind: StickyLayer, node: root.Node, pseudo: root.Pseudo}
		}
		if r.last == nil || r.videos != videos || (r.last != cur && r.count < limit) {
			key.n = r.count
			r.last = add(key)
			r.count++
			r.videos = videos
			if root != nil {
				r.last.Sticky, _ = root.Sticky()
			}
		}
		return r.last
	}
	cur = layerFor(nil) // the canvas and what is below the first fixed or sticky box
	cur.Opaque = true
	if paint.CanvasSource(tree).FixedBackground() {
		cur.fixedBackgrounds = append(cur.fixedBackgrounds, image.Rect(0, 0, pw, ph))
	}
	var open []int
	k := 0
	for i := range list {
		it := &list[i]
		switch it.Kind {
		case layout.ItemPushOpacity:
			open = append(open, i)
			continue
		case layout.ItemPopOpacity:
			if n := len(open); n > 0 {
				open = open[:n-1]
			}
			continue
		}
		if k >= len(sigs) || sigs[k].index != i {
			continue
		}
		sig := sigs[k]
		k++
		b := it.Box
		if canvases > 0 && plainCanvasBox(it, &sig) {
			continue // (it would be a layer between its canvas and one below)
		}
		// a busy canvas, if there can still be layers above it
		alpha, faded := 1.0, false
		if sig.canvas != nil && canvases > 0 && !isFrameElement(sig.canvas) {
			if alpha, faded = fadedOnly(list, open); faded {
				look := canvasLook{alpha, it.Xform}
				if was, ok := looks[sig.canvas]; ok && was != look {
					cp.canvasChanged(sig.canvas, now)
				}
				if cp.looks == nil {
					cp.looks = map[*html.Node]canvasLook{}
				}
				cp.looks[sig.canvas] = look
				cp.pairCanvas(list, sigs[k-1:])
			}
		}
		if faded && stuck[b] == nil && docs.count < maxDocLayers && fixed.count < maxFixedLayers {
			if r, ok := cp.canvasPlace(c, it, s); ok {
				cur = add(layerKey{kind: CanvasLayer, node: b.Node})
				cur.Fixed, cur.canvas, cur.alpha = b.Fixed(), r, alpha
				cur.add(list, open, it, sig)
				canvases--
				continue
			}
		}
		// Keep independent fixed backdrops above a changing canvas small:
		// two buttons at opposite corners needn't repaint a window-sized
		// bitmap every frame. Never split an opacity group.
		if canvases < maxCanvasLayers && cur == fixed.last && cur != nil && cur.splitBackdrop(list, open) {
			cur = nil
		}
		l := layerFor(b)
		if l.Kind == FixedLayer {
			sig.area = sig.area.Sub(view)
		}
		l.add(list, open, it, sig)
		if l.Kind != FixedLayer && (it.Kind == layout.ItemBox || it.Kind == layout.ItemInline) && b.FixedBackground() {
			l.fixedBackgrounds = append(l.fixedBackgrounds, sig.area)
		}
		cur = l
		video := func(node *html.Node, v VideoPlacement) *compLayer {
			vl := add(layerKey{kind: VideoLayer, node: node})
			if root := stuck[b]; root != nil {
				// The layout already moved this box. The window needs its
				// original position so it can apply the offset as it scrolls.
				d := offsets[root]
				v.Rect = v.Rect.Translate(-d[0], -d[1])
				if !v.Clip.Empty() {
					v.Clip = v.Clip.Translate(-d[0], -d[1])
				}
				vl.Sticky, _ = root.Sticky()
				v.Stuck = true
			}
			vl.Video = v
			videos++
			return vl
		}
		// a video the host plays: its frames go in a layer of their own,
		// above its poster, what is painted after it above that, its
		// controls first
		if it.Kind == layout.ItemReplaced && b != nil && b.Pseudo == "" && isHTMLTag(b.Node, "video") && videos < maxVideoLayers {
			if v, ok := c.videoPlacement(b); ok {
				cur = video(b.Node, v)
				if c.hasControls(b.Node) {
					l.setVideoPart(b.Node, videoPoster)
					up := layerFor(b)
					up.add(list, open, it, sig)
					up.setVideoPart(b.Node, videoControls)
					cur = up
				}
			}
		}
		// a frame whose videos the host plays: it is painted in parts, the
		// videos between them
		if it.Kind == layout.ItemReplaced && b != nil && b.Pseudo == "" && b.Node != nil && isFrameElement(b.Node) && videos < maxVideoLayers {
			fvs := c.frameVideos(b)
			if len(fvs) > maxVideoLayers-videos {
				fvs = fvs[:maxVideoLayers-videos]
			}
			if len(fvs) > 0 {
				cc := c.frameOf(b.Node).ctx
				l.setFramePart(b.Node, framePart{cc: cc, to: fvs[0].node})
				for k, fv := range fvs {
					video(fv.node, fv.v)
					// the rest of the frame, up to its next video, above
					up := layerFor(b)
					up.add(list, open, it, sig)
					part := framePart{cc: cc, from: fv.node}
					if k+1 < len(fvs) {
						part.to = fvs[k+1].node
					}
					up.setFramePart(b.Node, part)
					cur = up
				}
			}
		}
	}

	// match the layers with those of the frame before, and find what
	// changed in them
	same := len(layers) == len(cp.layers)
	cp.moved = !same
	reordered := !same
	var shift image.Point
	if len(cp.layers) > 0 {
		shift.Y = layers[0].TileY - cp.layers[0].TileY
	}
	damaged := map[*compLayer][]image.Rectangle{}
	for i, l := range layers {
		if l.Opaque || l.Kind == FixedLayer || l.Kind == StickyLayer {
			lim := image.Rect(0, 0, pw, ph)
			if l.Kind == FixedLayer {
				lim = image.Rect(0, 0, int(math.Round(f.ViewportWidth*s)), int(math.Round(f.ViewportHeight*s)))
			}
			end := len(list)
			if i+1 < len(layers) {
				end = layers[i+1].first
			}
			l.measure(lim, end, s)
		}
		p := old[l.key]
		if p == nil {
			l.ID = cp.nextID
			cp.nextID++
			l.tiles = map[image.Point]*compTile{}
			l.stale = true
			same, cp.moved, reordered = false, true, true
			continue
		}
		delete(old, l.key)
		l.ID = p.ID
		if !reordered && p != cp.layers[i] {
			reordered = true
		}
		if !cp.moved {
			was := &cp.layers[i].CompositorLayer
			same = same && sameLayer(was, &l.CompositorLayer)
			cp.moved = !same && !sameShown(was, &l.CompositorLayer, cp.sx, cp.sy)
		}
		before, after := p.sigs[p.covered:], l.sigs[l.covered:]
		if l.Kind == DocumentLayer {
			l.tiles = p.tiles
			for i := range before {
				// not signed, but the window may have scrolled there since
				if sg := &before[i]; sg.far && sg.area.Overlaps(near) {
					sg.sig = 0
				}
			}
			diffs := diffItems(before, after, shift)
			if shift.Y > 0 {
				// Pixels previously above the document are now visible.
				diffs = append(diffs, image.Rect(0, 0, pw, shift.Y))
			}
			damaged[l] = diffs
			continue
		}
		// The tiles above this layer moved with the grid, including
		// any pixels that sampled its old position.
		l.bitmap, l.seen = p.bitmap, p.seen.Add(shift)
		if l.size == p.size {
			l.bands, l.placed = p.bands, p.placed
		}
		l.stale = p.stale || l.rect != p.rect || l.origin != p.origin || l.canvas != p.canvas
		if l.stale {
			continue
		}
		if l.Kind == FixedLayer {
			// A page can put all of its content in a fixed box, e.g. to
			// lock its scrolling. An animation repaints its own area only.
			l.dirty = p.dirty
			damaged[l] = diffItems(before, after, image.Point{})
			continue
		}
		l.stale = !slices.EqualFunc(before, after, func(a, b itemSig) bool { return a.sig == b.sig && a.drawn == b.drawn })
	}
	// The canvas background fills the first layer, including the pixels
	// outside the box whose background it is. Backdrops see it too.
	var sig uint64
	if layers[0].covered == 0 {
		sig = canvasSig(c.lyState(), tree)
	}
	if sig != cp.canvasSig {
		cp.canvasSig = sig
		d := image.Rect(0, 0, pw, ph)
		damaged[layers[0]] = []image.Rectangle{d}
	}
	repaint(layers, damaged, tree, opt, ts, cp.moved, reordered)
	was := cp.layers
	cp.layers = layers
	cp.keepCanvases()
	if !same {
		f.LayersChanged = true
		f.Layers = make([]CompositorLayer, len(layers))
		for i, l := range layers {
			f.Layers[i] = l.CompositorLayer
		}
	}
	// nothing reads the items of the frame before any more
	for _, l := range layers {
		if i := slices.IndexFunc(was, func(p *compLayer) bool { return p.ID == l.ID }); i >= 0 {
			p := was[i]
			clear(p.items)
			clear(p.sigs)
			l.spareItems, l.spareSigs = p.items[:0], p.sigs[:0]
			p.items, p.sigs = nil, nil
		}
	}
}

// nearViews is how far from the viewport items are signed, in viewports:
// farther than the tiles that are painted ahead of the fastest scrolling.
var nearViews = skewLimit + 2.0

// near returns the part of the document whose items are compared with those
// of the frame before (all of its width): where there are tiles, and will be
// when the viewport scrolls a little. A tile beyond it is painted without
// that its items are signed, and once more when they are.
func (cp *Compositor) near(t *layout.Tree, opt paint.Options, ts int, f *CompositorFrame) image.Rectangle {
	s := opt.Scale
	y0, y1 := (opt.ScrollY-nearViews*f.ViewportHeight)*s, (opt.ScrollY+(1+nearViews)*f.ViewportHeight)*s
	r := image.Rect(0, int(y0), 1, int(y1))
	for _, l := range cp.layers {
		for p, t := range l.tiles {
			r.Min.Y = min(r.Min.Y, p.Y*ts+l.TileY)
			r.Max.Y = max(r.Max.Y, p.Y*ts+l.TileY+t.size.Y)
		}
	}
	// what a backdrop-filter in a tile sees around it
	reach := 0
	for _, a := range paint.BackdropAreas(t.DisplayList(), t, opt) {
		reach = max(reach, a.Reach)
	}
	r = r.Inset(-reach)
	r.Min.X, r.Max.X = math.MinInt32, math.MaxInt32
	return r
}

// repaintAll has all that the layers show painted again.
func (cp *Compositor) repaintAll(pw, ph, ts int) {
	for _, l := range cp.layers {
		if l.Kind == DocumentLayer {
			l.damage(image.Rect(0, 0, pw, ph), ts)
		} else {
			l.stale = true
		}
	}
}

// rehighlight has what is selected, or the caret, shown as opt has it,
// where only that changed since the frame before. It reports false when
// the layers have to be made anew.
func (cp *Compositor) rehighlight(tree *layout.Tree, opt paint.Options, ts int) bool {
	damaged := map[*compLayer][]image.Rectangle{}
	view := image.Pt(int(math.Round(opt.ScrollX*opt.Scale)), int(math.Round(opt.ScrollY*opt.Scale)))
	same := true
	for _, l := range cp.layers {
		areas := rehighlight(l.sigs, tree, opt, cp.highlight, func(it *itemSig, a image.Rectangle) image.Rectangle {
			if it.fixed {
				a = a.Sub(view)
			}
			return a
		})
		switch {
		case len(areas) == 0:
		case l.Kind == DocumentLayer:
			damaged[l] = areas
		default:
			l.stale = true
			// (a sticky one's areas are where the box is, not where it sticks)
			same = same && l.Kind != StickyLayer && !slices.ContainsFunc(areas, func(a image.Rectangle) bool { return !a.In(l.rect) })
		}
	}
	repaint(cp.layers, damaged, tree, opt, ts, false, false)
	return same
}

// repaint has the damaged areas of document and fixed layers (of the
// document, and of the viewport) painted again, and what filters or blends
// with something below it where that changed: there, in the layers that are
// painted again, and where those that move with the viewport are now and
// were before. Only a change in the stack itself (reordered) invalidates
// every backdrop in the tiles. A moving header can only affect the filters
// it crosses.
func repaint(layers []*compLayer, damaged map[*compLayer][]image.Rectangle, tree *layout.Tree, opt paint.Options, ts int, moved, reordered bool) {
	var changed []image.Rectangle // in the document, device px
	view := image.Pt(int(math.Round(opt.ScrollX*opt.Scale)), int(math.Round(opt.ScrollY*opt.Scale)))
	for i, l := range layers {
		if l.Kind == DocumentLayer {
			ds := damaged[l]
			if l.backdrop && (reordered || len(ds)+len(changed) > 0) {
				areas := paint.BackdropAreas(l.items, tree, opt)
				if reordered && i > 0 {
					for _, a := range areas {
						ds = append(ds, a.Rectangle)
					}
				}
				ds = withBackdrops(ds, changed, areas)
			}
			for _, d := range ds {
				l.damage(d, ts)
			}
			changed = append(changed, ds...)
			continue
		}
		at := l.inDocument(opt)
		ds := damaged[l]
		for i := range ds {
			ds[i] = ds[i].Add(view)
		}
		if l.backdrop && !l.stale {
			switch below := overlapsAny(changed, at); {
			case moved || below && l.Kind != FixedLayer:
				l.stale = true
			case below || len(ds) > 0:
				ds = withBackdrops(ds, changed, paint.BackdropAreas(l.items, tree, opt))
			}
		}
		if moved || l.stale || at != l.seen {
			changed = append(changed, at, l.seen)
		}
		l.seen = at
		if l.stale {
			l.dirty = nil
			continue
		}
		changed = append(changed, ds...)
		for _, d := range ds {
			// (the scroll position is rounded)
			d = d.Sub(view).Sub(l.rect.Min).Inset(-1).Intersect(image.Rectangle{Max: l.size})
			if !d.Empty() {
				l.dirty = append(l.dirty, d)
			}
		}
	}
}

// inDocument returns where in the document a layer is that is not part of
// it, with the pixels its edges may touch.
func (l *compLayer) inDocument(opt paint.Options) image.Rectangle {
	s := opt.Scale
	view := image.Pt(int(math.Floor(opt.ScrollX*s)), int(math.Floor(opt.ScrollY*s)))
	r := l.rect
	switch l.Kind {
	case CanvasLayer:
		c := l.canvas
		r = image.Rect(int(math.Floor(c.X*s)), int(math.Floor(c.Y*s)), int(math.Ceil((c.X+c.W)*s)), int(math.Ceil((c.Y+c.H)*s)))
		if l.Fixed {
			r = r.Add(view)
		}
	case FixedLayer:
		r = r.Add(view)
	case StickyLayer:
		dx, dy := l.Sticky.Offset(opt.ScrollX, opt.ScrollY)
		r = r.Add(image.Pt(int(math.Floor(dx*s)), int(math.Floor(dy*s))))
	}
	if r.Empty() {
		return image.Rectangle{}
	}
	return r.Inset(-2) // (rounded)
}

func (l *compLayer) splitBackdrop(list []layout.DisplayItem, open []int) bool {
	if len(open) == 0 {
		return l.backdrop && len(l.open) > 0
	}
	if len(l.open) > 0 && open[0] == l.open[0] {
		return false
	}
	return l.backdrop || list[open[0]].UsesBackdrop()
}

// add adds a display item to the layer, in the opacity groups it is in
// (the display list indexes of their starts).
func (l *compLayer) add(list []layout.DisplayItem, open []int, it *layout.DisplayItem, sig itemSig) {
	if len(l.items) == 0 {
		l.first = sig.index
		if len(open) > 0 {
			l.first = open[0]
		}
	}
	for _, j := range open {
		if g := &list[j]; g.Effects || g.Opacity == 0 {
			// (what blends in an effect group blends with what it paints)
			l.backdrop = l.backdrop || g.UsesBackdrop()
			break
		}
	}
	n := 0
	for n < len(l.open) && n < len(open) && l.open[n] == open[n] {
		n++
	}
	for j := len(l.open) - 1; j >= n; j-- {
		l.items = append(l.items, layout.DisplayItem{Kind: layout.ItemPopOpacity, Box: list[l.open[j]].Box})
	}
	for _, j := range open[n:] {
		l.items = append(l.items, list[j])
	}
	l.open = append(l.open[:n], open[n:]...)
	l.items = append(l.items, *it)
	l.sigs = append(l.sigs, sig)
	if sig.canvas != nil {
		l.live = append(l.live, len(l.sigs)-1)
	}
}

// videoPart is what a layer paints of a video with a video layer.
type videoPart uint8

const (
	videoPoster   videoPart = iota + 1 // its poster, not its controls
	videoControls                      // its controls alone
)

func (l *compLayer) setVideoPart(n *html.Node, p videoPart) {
	if l.videoParts == nil {
		l.videoParts = map[*html.Node]videoPart{}
	}
	l.videoParts[n] = p
}

func (l *compLayer) setFramePart(n *html.Node, p framePart) {
	if l.frameParts == nil {
		l.frameParts = map[*html.Node]framePart{}
	}
	l.frameParts[n] = p
}

// measure finds what a layer paints. A solid background can hide the
// entire canvas, or a menu sliding under a toolbar. Only skip items up to
// the next layer: a backdrop in that layer could see them otherwise.
func (l *compLayer) measure(lim image.Rectangle, end int, scale float64) {
	// Offscreen items, e.g. closed drawers, should not extend the
	// bounding rectangle of the visible part of the layer.
	var r image.Rectangle
	if l.Opaque {
		r = lim // the canvas
	}
	for i := range l.sigs {
		s := &l.sigs[i]
		// A flat fill has only the 2px antialiasing margin of
		// paint.ItemArea around its actual rectangle.
		if s.index < end && s.solid && !r.Empty() && r.In(s.area.Inset(2)) {
			l.covered = i
		}
		if !l.Opaque {
			r = r.Union(s.area.Intersect(lim))
		}
	}
	if l.Opaque {
		return
	}
	if r.Dx() > maxLayerPixels {
		r.Max.X = r.Min.X + maxLayerPixels
	}
	if r.Dy() > maxLayerPixels {
		r.Max.Y = r.Min.Y + maxLayerPixels
	}
	l.rect = r
	l.place(scale)
}

// place places a fixed or sticky layer's image over its area. A sticky
// layer's pixels are those of its box where it sticks to the viewport:
// the image is moved by the fraction of a device pixel the box's offset
// moves it by there, so that a window drawing it at a scroll position of
// whole device pixels draws them on the display's.
func (l *compLayer) place(s float64) {
	l.origin = [2]float64{float64(l.rect.Min.X), float64(l.rect.Min.Y)}
	l.size = l.rect.Size()
	if l.Kind != StickyLayer || l.rect.Empty() {
		return
	}
	frac := func(v float64) float64 { return v - math.Floor(v) }
	l.origin[0] += frac(l.Sticky.Rect.X*s) - 1
	l.origin[1] += frac(l.Sticky.Rect.Y*s) - 1
	l.size = l.size.Add(image.Pt(1, 1))
}

// sameLayer reports whether the window has a layer as it is (NaN insets
// are equal).
func sameLayer(a, b *CompositorLayer) bool {
	if a.ID != b.ID || a.Kind != b.Kind || a.Opaque != b.Opaque || a.TileY != b.TileY || a.Video != b.Video || a.Fixed != b.Fixed {
		return false
	}
	if a.Kind != StickyLayer && !a.Video.Stuck {
		return true
	}
	sa, sb := &a.Sticky, &b.Sticky
	for i := range sa.Inset {
		if math.Float64bits(sa.Inset[i]) != math.Float64bits(sb.Inset[i]) {
			return false
		}
	}
	return sa.Rect == sb.Rect && sa.Container == sb.Container && sa.Viewport == sb.Viewport &&
		sa.Width == sb.Width && sa.Height == sb.Height
}

// sameShown reports whether two layers show the same with the window
// scrolled to sx, sy: a sticky one can stick for longer as the page grows.
func sameShown(a, b *CompositorLayer, sx, sy float64) bool {
	c := *b
	if a.Sticky.Rect == b.Sticky.Rect {
		ax, ay := a.Sticky.Offset(sx, sy)
		bx, by := b.Sticky.Offset(sx, sy)
		if ax == bx && ay == by {
			c.Sticky = a.Sticky
		}
	}
	return sameLayer(a, &c)
}

// tileRow returns the first row to consider at y, relative to the grid.
// When the grid moves down, row -1 covers the top of the document.
func tileRow(y, ts int) int {
	if y < 0 {
		return -1
	}
	return y / ts
}

// damage marks an area of the document (device px) to repaint in the
// tiles the window has. A tile the window doesn't have because it was
// empty is painted whole when it is wanted.
func (l *compLayer) damage(d image.Rectangle, ts int) {
	if d.Empty() {
		return
	}
	d = d.Sub(image.Pt(0, l.TileY))
	x0, y0 := max(d.Min.X, 0)/ts, tileRow(d.Min.Y, ts)
	x1, y1 := (d.Max.X+ts-1)/ts, (d.Max.Y+ts-1)/ts
	if (x1-x0)*(y1-y0) > len(l.tiles) {
		for p, t := range l.tiles {
			l.damageTile(p, t, d, ts)
		}
		return
	}
	for ty := y0; ty < y1; ty++ {
		for tx := x0; tx < x1; tx++ {
			p := image.Pt(tx, ty)
			if t := l.tiles[p]; t != nil {
				l.damageTile(p, t, d, ts)
			}
		}
	}
}

func (l *compLayer) damageTile(p image.Point, t *compTile, d image.Rectangle, ts int) {
	o := p.Mul(ts)
	r := d.Sub(o).Intersect(image.Rectangle{Max: t.size})
	if r.Empty() {
		return
	}
	if t.empty {
		delete(l.tiles, p) // (painted whole when wanted)
		return
	}
	t.dirty = append(t.dirty, r)
}

// resize drops the tiles beyond the document's new size, and those whose
// size changed (painted whole when wanted).
func (cp *Compositor) resize(pw, ph, ts int, f *CompositorFrame) {
	for _, l := range cp.layers {
		if l.Kind != DocumentLayer {
			continue
		}
		for p, t := range l.tiles {
			if tileSize(p, ts, pw, ph-l.TileY) != t.size {
				delete(l.tiles, p)
				if !t.empty {
					f.Drops = append(f.Drops, TileRef{l.ID, p.X, p.Y})
				}
			}
		}
	}
}

// tileSize returns the size of the tile p of a document of pw×ph pixels.
func tileSize(p image.Point, ts, pw, ph int) image.Point {
	return image.Pt(max(0, min(ts, pw-p.X*ts)), max(0, min(ts, ph-p.Y*ts)))
}

// compJob is something to paint: (part of) a tile, or of a layer's content.
type compJob struct {
	l     *compLayer
	tile  image.Point
	t     *compTile // nil: a new tile
	rect  image.Rectangle
	part  bool // rect is the part of a layer's content to paint (image pixels)
	near  bool // out of view: painted as the budget allows
	dist  int
	img   *image.RGBA
	empty bool // a new tile of a transparent layer whose items miss it
}

// jobs lists what the frame paints with the viewport at (sx, sy), and
// drops the tiles out of reach. A frame off the loop paints from snap: the
// document layers' tiles it can paint (raster).
func (cp *Compositor) jobs(o CompositeOptions, ts int, sx, sy, vw, vh float64, f *CompositorFrame, snap *compSnap) []compJob {
	s := f.Scale
	if v := o.Visual; v.W > 0 && v.H > 0 {
		sx, sy, vw, vh = sx+v.X, sy+v.Y, min(v.W, vw), min(v.H, vh)
	}
	doc := image.Rect(0, 0, cp.pw, cp.ph)
	view := image.Rect(int(math.Floor(sx*s)), int(math.Floor(sy*s)),
		int(math.Ceil((sx+vw)*s)), int(math.Ceil((sy+vh)*s))).Intersect(doc)
	prefetch, keep := o.Prefetch, o.Keep
	if prefetch <= 0 {
		prefetch = 1
	}
	if keep <= 0 {
		keep = 2.5
	}
	keep = max(keep, prefetch)
	// the tiles where the viewport will be soon at the speed it scrolls,
	// like Chrome's skewport, as the budget allows (nearest first)
	ahead := int(prefetch * vh * s)
	before, after := ahead/2, max(ahead, int(min(math.Abs(cp.vel)*skewTime.Seconds(), skewLimit*vh)*s))
	reach := int(keep * vh * s)
	behind, beyond := reach, max(reach, after)
	if cp.dir < 0 {
		before, after = after, before
		behind, beyond = beyond, behind
	}
	side := int(vw * s / 2)
	want := image.Rect(view.Min.X-side, view.Min.Y-before, view.Max.X+side, view.Max.Y+after).Intersect(doc)
	kept := image.Rect(view.Min.X-int(vw*s), view.Min.Y-behind, view.Max.X+int(vw*s), view.Max.Y+beyond).Intersect(doc)
	center := image.Pt((view.Min.X+view.Max.X)/2, (view.Min.Y+view.Max.Y)/2)

	var jobs []compJob
	for _, l := range cp.layers {
		if l.Kind == VideoLayer || l.Kind == CanvasLayer {
			continue // (the window draws it)
		}
		var loopOnly []image.Rectangle
		if snap != nil {
			if _, ok := snap.items[l]; !ok || l.Kind != DocumentLayer {
				continue
			}
			loopOnly = snap.loopOnly[l]
		}
		if l.Kind != DocumentLayer {
			if l.stale {
				jobs = append(jobs, compJob{l: l, rect: l.rect})
				continue
			}
			l.dirty = coalesce(l.dirty, image.Rectangle{Max: l.size})
			for _, d := range l.dirty {
				jobs = append(jobs, compJob{l: l, rect: d, part: true})
			}
			continue
		}
		// The grid can start up to a tile above or below the document.
		offset := image.Pt(0, l.TileY)
		// the tiles the window has
		for p, t := range l.tiles {
			tr := image.Rectangle{Max: t.size}.Add(p.Mul(ts)).Add(offset)
			switch {
			case !tr.Overlaps(kept):
				delete(l.tiles, p)
				if !t.empty {
					f.Drops = append(f.Drops, TileRef{l.ID, p.X, p.Y})
				}
				continue
			case len(t.dirty) > 0 && !tr.Overlaps(want):
				// changed out of view: painted again when wanted
				delete(l.tiles, p)
				f.Drops = append(f.Drops, TileRef{l.ID, p.X, p.Y})
				continue
			}
			near := !tr.Overlaps(view)
			t.dirty = coalesce(t.dirty, image.Rectangle{Max: t.size})
			for _, d := range t.dirty {
				if overlapsAny(loopOnly, d.Add(tr.Min)) {
					continue
				}
				jobs = append(jobs, compJob{l: l, tile: p, t: t, rect: d, near: near, dist: dist(tr, center)})
			}
		}
		// the tiles wanted that the window doesn't have
		var reach image.Rectangle
		if !l.Opaque {
			for _, sg := range l.sigs {
				reach = reach.Union(sg.area)
			}
		}
		for ty := tileRow(want.Min.Y-l.TileY, ts); ty*ts+l.TileY < want.Max.Y; ty++ {
			for tx := want.Min.X / ts; tx*ts < want.Max.X; tx++ {
				p := image.Pt(tx, ty)
				if l.tiles[p] != nil {
					continue
				}
				size := tileSize(p, ts, cp.pw, cp.ph-l.TileY)
				tr := image.Rectangle{Max: size}.Add(p.Mul(ts)).Add(offset)
				if overlapsAny(loopOnly, tr) {
					continue
				}
				j := compJob{l: l, tile: p, rect: image.Rectangle{Max: size}, near: !tr.Overlaps(view), dist: dist(tr, center)}
				if !l.Opaque && !l.paints(tr, reach) {
					j.empty = true
				}
				jobs = append(jobs, j)
			}
		}
	}
	return jobs
}

// overlapsAny reports whether r overlaps any of rs.
func overlapsAny(rs []image.Rectangle, r image.Rectangle) bool {
	for _, x := range rs {
		if x.Overlaps(r) {
			return true
		}
	}
	return false
}

// paints reports whether an item of a transparent document layer paints
// in a tile. reach bounds them all.
func (l *compLayer) paints(tr, reach image.Rectangle) bool {
	if !tr.Overlaps(reach) {
		return false
	}
	for _, s := range l.sigs {
		if s.area.Overlaps(tr) {
			return true
		}
	}
	return false
}

func dist(r image.Rectangle, p image.Point) int {
	c := image.Pt((r.Min.X+r.Max.X)/2, (r.Min.Y+r.Max.Y)/2)
	return abs(c.X-p.X) + abs(c.Y-p.Y)
}

// paint paints the jobs, those in view first and all of them, those out
// of view as the budget allows, and adds what it painted to the frame.
// items returns a layer's display items (of tree's boxes).
func (cp *Compositor) paint(jobs []compJob, tree *layout.Tree, opt paint.Options, o CompositeOptions, f *CompositorFrame, items func(*compLayer) []layout.DisplayItem) {
	sort.SliceStable(jobs, func(i, j int) bool {
		if jobs[i].near != jobs[j].near {
			return !jobs[i].near
		}
		return jobs[i].near && jobs[i].dist < jobs[j].dist
	})
	budget := o.Budget
	if budget <= 0 {
		budget = 8 * time.Millisecond
		if o.Window != nil {
			// The painters can fill several screens in 8ms, but the
			// window can't scroll while uploading them. Once the frame
			// fills the reusable buffers, leave further tiles to the next.
			left := tileBufferLimit
			for i := range jobs {
				j := &jobs[i]
				if j.empty {
					continue
				}
				if j.near && left <= 0 {
					jobs = jobs[:i]
					f.More = true
					break
				}
				left -= 4 * j.rect.Dx() * j.rect.Dy()
			}
		}
	}
	// the parts of frames the layers show, painted here, on the event
	// loop, before the painters share them
	parts := map[*compLayer]map[*html.Node]image.Image{}
	buffers := &frameBuffers{pool: cp.embedded}
	defer buffers.release()
	for i := range jobs {
		l := jobs[i].l
		if l.frameParts == nil || parts[l] != nil || jobs[i].empty {
			continue
		}
		m := map[*html.Node]image.Image{}
		for n, p := range l.frameParts {
			m[n] = cp.ctx.framePartImage(n, p, f.Scale, buffers)
		}
		parts[l] = m
	}
	opt = serializeCallbacks(opt)
	opt.Parallel = 1
	// what layers that filter or blend with it paint below them, built
	// before the painters share the tree
	var below []layout.DisplayItem
	for i := range jobs {
		if jobs[i].l.backdrop {
			below = tree.DisplayList()
			break
		}
	}
	painted := cp.run(jobs, tree, opt, f.TileSize, time.Now().Add(budget), parts, items, below)
	for i := range jobs {
		if painted[i] {
			cp.commit(&jobs[i], f)
		} else {
			f.More = true
		}
	}
}

// fewPixels are painted sooner than other threads are awake to help.
const fewPixels = 128 * 128

// run paints jobs in parallel, in order: the workers take the next job as
// they finish one, all of those in view, and those out of view until the
// deadline. It reports the jobs painted.
func (cp *Compositor) run(jobs []compJob, tree *layout.Tree, opt paint.Options, ts int, deadline time.Time, parts map[*compLayer]map[*html.Node]image.Image, items func(*compLayer) []layout.DisplayItem, below []layout.DisplayItem) []bool {
	painted := make([]bool, len(jobs))
	work := func(j *compJob) {
		if j.empty {
			return
		}
		o := opt
		o.Items = items(j.l)
		if j.l.backdrop {
			o.Below = below[:j.l.first]
		}
		if p := parts[j.l]; p != nil || j.l.videoParts != nil {
			vp := j.l.videoParts
			o.Image = func(n *html.Node) image.Image {
				if im, ok := p[n]; ok {
					return im
				}
				if vp[n] == videoControls {
					return nil
				}
				return opt.Image(n)
			}
			if opt.MediaControls != nil && vp != nil {
				o.MediaControls = func(n *html.Node) *paint.MediaControls {
					if vp[n] == videoPoster {
						return nil
					}
					return opt.MediaControls(n)
				}
			}
		}
		o.NoCanvas = !j.l.Opaque
		s := opt.Scale
		switch j.l.Kind {
		case DocumentLayer:
			p := j.tile.Mul(ts)
			p.Y += j.l.TileY
			o.Clip = layout.Rect{X: float64(p.X) / s, Y: float64(j.tile.Y*ts)/s + cp.gridY, W: float64(ts) / s, H: float64(ts) / s}
			o.Whole = image.Rect(0, 0, cp.pw, cp.ph).Sub(p)
			j.img = cp.tiles.take(j.rect)
			paint.PaintInto(j.img, j.rect, tree, o)
		default:
			if j.l.rect.Empty() {
				return
			}
			x, y := j.l.origin[0]/s, j.l.origin[1]/s
			if j.l.Kind == FixedLayer {
				x, y = x+opt.ScrollX, y+opt.ScrollY
			} else {
				dx, dy := j.l.Sticky.Offset(opt.ScrollX, opt.ScrollY)
				x, y = x+dx, y+dy
			}
			size := j.l.size
			o.Clip = layout.Rect{X: x, Y: y, W: float64(size.X) / s, H: float64(size.Y) / s}
			// (what is below is not cut where the layer is)
			if j.l.Kind == FixedLayer {
				o.Whole = image.Rect(0, 0, int(math.Round(tree.Viewport.W*s)), int(math.Round(tree.Viewport.H*s))).Sub(j.l.rect.Min)
			} else {
				o.Whole = image.Rect(0, 0, cp.pw, cp.ph).Sub(image.Pt(int(math.Round(x*s)), int(math.Round(y*s))))
			}
			r := image.Rectangle{Max: size}
			if j.part {
				r = j.rect
			}
			j.img = cp.tiles.take(r)
			paint.PaintInto(j.img, r, tree, o)
		}
	}
	var next atomic.Int32
	loop := func() {
		for {
			i := int(next.Add(1)) - 1
			if i >= len(jobs) || jobs[i].near && time.Now().After(deadline) {
				return
			}
			work(&jobs[i])
			painted[i] = true
		}
	}
	workers, area := min(cp.workers, len(jobs)), 0
	for i := range jobs {
		if !jobs[i].empty {
			area += jobs[i].rect.Dx() * jobs[i].rect.Dy()
		}
	}
	if area < fewPixels {
		workers = 1
	}
	parallel.Run(workers, loop)
	return painted
}

// imageBands stores hashes of eight-row strips the window has. Scrolling
// can change only the translucent strip of a header. Loading an image
// can invalidate several tiles without changing their pixels at all.
type imageBands []uint64

// damage returns nil for a full update and an empty rectangle for
// unchanged pixels. A partial strip always goes to the window. Forget
// its old hash so a later repaint can't match obsolete pixels.
func (bands *imageBands) damage(im *image.RGBA, size image.Point) *image.Rectangle {
	if im == nil {
		*bands = nil
		return nil
	}
	const rows = 8
	r := im.Rect
	start, stop := r.Min.Y/rows, (r.Max.Y+rows-1)/rows
	if r.Min.X != 0 || r.Max.X != size.X {
		if *bands != nil {
			clear((*bands)[start:stop])
		}
		return nil
	}
	if *bands == nil {
		*bands = make(imageBands, (size.Y+rows-1)/rows)
	}
	var damage image.Rectangle
	for i := start; i < stop; i++ {
		y, end := i*rows, min((i+1)*rows, size.Y)
		old := (*bands)[i]
		var h uint64
		if y >= r.Min.Y && end <= r.Max.Y {
			h = maphash.Bytes(sigSeed, im.Pix[(y-r.Min.Y)*im.Stride:(end-r.Min.Y)*im.Stride])
		}
		if h == 0 || h != old {
			(*bands)[i] = h
			damage = damage.Union(image.Rect(0, max(y, r.Min.Y), size.X, min(end, r.Max.Y)))
		}
	}
	if damage == r {
		return nil
	}
	return &damage
}

func (b *tileBuffers) recycle(im *image.RGBA) {
	b.mu.Lock()
	b.put(im)
	b.expire()
	b.mu.Unlock()
}

// commit adds a job painted to the frame and records what the window has.
func (cp *Compositor) commit(j *compJob, f *CompositorFrame) {
	l := j.l
	if l.Kind != DocumentLayer {
		damage := l.bands.damage(j.img, l.size)
		content := LayerContent{Layer: l.ID, X: l.origin[0] / f.Scale, Y: l.origin[1] / f.Scale, Image: j.img, Damage: damage}
		if j.part {
			l.dirty = slices.DeleteFunc(l.dirty, func(r image.Rectangle) bool { return r == j.rect })
			content.Size = l.size
			if damage == nil {
				content.Damage = &j.rect
			}
		} else {
			l.stale, l.dirty = false, nil
		}
		if damage != nil && damage.Empty() && l.placed == l.origin {
			cp.tiles.recycle(j.img)
			return
		}
		l.placed = l.origin
		f.Contents = append(f.Contents, content)
		return
	}
	t := j.t
	if t == nil {
		t = &compTile{size: j.rect.Size(), empty: j.empty}
		l.tiles[j.tile] = t
		if j.empty {
			return
		}
	} else {
		t.dirty = slices.DeleteFunc(t.dirty, func(r image.Rectangle) bool { return r == j.rect })
		// Most tiles are only drawn once. Start comparing strips on
		// the first repaint, keeping new tiles cheap while scrolling.
		if d := t.bands.damage(j.img, t.size); d != nil {
			if d.Empty() {
				cp.tiles.recycle(j.img)
				return
			}
			// Keep the whole allocation available to the buffer pool.
			start := j.img.PixOffset(d.Min.X, d.Min.Y)
			n := d.Dy() * j.img.Stride
			copy(j.img.Pix[:n], j.img.Pix[start:start+n])
			clear(j.img.Pix[n:])
			j.img.Pix, j.img.Rect = j.img.Pix[:n], *d
		}
	}
	f.Tiles = append(f.Tiles, TileUpdate{TileRef: TileRef{l.ID, j.tile.X, j.tile.Y}, Size: t.size, Image: j.img})
}

// redraw marks the canvases to repaint whose bitmaps changed since the
// layers had them painted, and what filters them from above, as relayer
// does for the items that changed. (A window that has the tiles a canvas
// is in out of view gets them again when it scrolls to them.)
func (cp *Compositor) redraw(c *Context, tree *layout.Tree, opt paint.Options, ts int) {
	damaged := map[*compLayer][]image.Rectangle{}
	some := false
	for _, l := range cp.layers {
		var areas []image.Rectangle
		for _, k := range l.live {
			if sg := &l.sigs[k]; sg.redrawn(c) {
				areas = append(areas, sg.area)
			}
		}
		switch {
		case len(areas) == 0:
		case l.Kind != DocumentLayer && l.Kind != FixedLayer:
			l.stale, some = true, true
		default:
			damaged[l], some = areas, true
		}
	}
	if some {
		repaint(cp.layers, damaged, tree, opt, ts, false, false)
	}
}

// serializeCallbacks returns opt with callbacks that call opt's one at a
// time and remember their results, for painters that run at once. The
// SVG images they return call into the page one at a time too.
func serializeCallbacks(opt paint.Options) paint.Options {
	var mu sync.Mutex
	if fn := opt.Image; fn != nil {
		m := map[*html.Node]image.Image{}
		opt.Image = func(n *html.Node) image.Image {
			mu.Lock()
			defer mu.Unlock()
			im, ok := m[n]
			if !ok {
				im = fn(n)
				if s, ok := im.(*paint.SVG); ok {
					// (an inline SVG calls into the page as it renders,
					// in the painters of several tiles at once)
					im = s.Locked(&mu)
				}
				m[n] = im
			}
			return im
		}
	}
	if fn := opt.URLImage; fn != nil {
		opt.URLImage = func(u string) image.Image {
			mu.Lock()
			defer mu.Unlock()
			return fn(u)
		}
	}
	if fn := opt.Refs; fn != nil {
		opt.Refs = func(n *html.Node) *paint.SVG {
			mu.Lock()
			defer mu.Unlock()
			return fn(n).Locked(&mu)
		}
	}
	if fn := opt.MediaControls; fn != nil {
		opt.MediaControls = func(n *html.Node) *paint.MediaControls {
			mu.Lock()
			defer mu.Unlock()
			return fn(n)
		}
	}
	if fn := opt.Checked; fn != nil {
		opt.Checked = func(n *html.Node) bool {
			mu.Lock()
			defer mu.Unlock()
			return fn(n)
		}
	}
	return opt
}

// scrollers lists the elements of the document that scroll their content
// at the user's wheel: scroll containers and frames whose documents
// scroll, in tree order.
func (c *Context) scrollers(t *layout.Tree) []Scroller {
	var out []Scroller
	t.UpdateScrollSizes()
	t.Root.Walk(func(b *layout.Box) bool {
		st := b.Style
		if st == nil || st.Display == layout.DisplayNone {
			return false
		}
		n := b.ScrollNode() // (a fieldset's content box scrolls the fieldset)
		if n == nil || b == t.Root || c.isRootScroller(n) {
			return true
		}
		if ux, uy := userScrolls(st.OverflowX), userScrolls(st.OverflowY); (ux || uy) && b.IsScrollContainer() {
			if mx, my := c.scrollRoom(b); ux && mx > 0 || uy && my > 0 {
				x, y := c.elementScroll(n)
				lo, _ := c.scrollRangeX(n, mx)
				top, _ := c.scrollRangeY(n, my)
				x, y = x-lo, y-top // (from the left and top: 0 to MaxX and MaxY)
				out = append(out, Scroller{Rect: b.PaddingBox(), Fixed: b.Fixed(), X: ux && mx > 0, Y: uy && my > 0,
					ScrollX: x, ScrollY: y, MaxX: mx, MaxY: my})
			}
		}
		if isFrameElement(n) {
			if fr := c.frameOf(n); fr != nil && fr.ctx != nil && !fr.ctx.disposed && fr.ctx.doc != nil {
				cc := fr.ctx
				if root := documentElement(cc.doc); root != nil {
					mx, my, _ := cc.maxScroll(root)
					ux, uy := cc.ViewportUserScrolls()
					if ux && mx > 0 || uy && my > 0 {
						x, y := cc.windowScroll()
						out = append(out, Scroller{Rect: b.ContentBox(), Fixed: b.Fixed(), X: ux && mx > 0, Y: uy && my > 0,
							ScrollX: x, ScrollY: y, MaxX: mx, MaxY: my})
					}
				}
			}
		}
		return true
	})
	return out
}
