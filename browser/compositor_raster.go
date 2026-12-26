package browser

import (
	"errors"
	"fmt"
	"image"
	"maps"
	"math"
	"runtime/debug"
	"slices"
	"sync/atomic"
	"time"

	"golang.org/x/image/draw"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/paint"
)

// Frames off the event loop. A frame on the loop lays the page out and
// paints what changed and what came into view; a task the page runs holds
// it back (a script, its style and layout), for hundreds of milliseconds
// on busy pages, while the window scrolls on. Chrome rasterizes tiles on
// other threads from the tree the main thread committed last, so that
// scrolling shows the page as it was rather than nothing. The Compositor
// does the same: a frame on the loop leaves a snapshot of what painting
// the document layers reads (compSnap), and when Frame's frame has not
// started on the loop after rasterWait, Frame paints the tiles near where
// the window scrolled from the snapshot, on its own goroutines (raster).
// The frame on the loop, when it runs, finds the tiles those frames
// painted as the window has them, and repaints what changed since.

// rasterWait is how long Frame waits for its frame to start on the event
// loop before it paints off the loop.
const rasterWait = 2 * time.Millisecond

// ErrCompositorFailed means the compositor panicked and its state can no
// longer be used for incremental frames.
var ErrCompositorFailed = errors.New("compositor failed")

// loopFrame is a frame queued on the event loop (Page.queueFirst).
type loopFrame struct {
	done chan struct{}
	full bool
	// late ticks while the frame has not started, for frames off the loop
	// (nil: there are none). The loop stops it: whoever waits for the frame
	// needn't wake up before it is done.
	late *time.Ticker
	// Before takes the window's scroll position before layout. Frames off
	// the loop can see newer input during layout, even in the same clock tick.
	reading  atomic.Bool // the loop has started Before
	advanced bool        // raster saw a later position (under the Compositor's mu)
	// set on the loop, with the Compositor's mu held: ran, the frame ran
	// (a frame off the loop then gives way to it)
	ran atomic.Bool
	f   CompositorFrame
	err error
}

// begin marks q as run, with the Compositor's mu held.
func (q *loopFrame) begin() {
	q.ran.Store(true)
	if q.late != nil {
		q.late.Stop()
	}
}

// queue queues a frame on the event loop.
func (cp *Compositor) queue(o CompositeOptions) *loopFrame {
	q := &loopFrame{done: make(chan struct{}), full: o.Full}
	if o.Window != nil && !o.Full {
		// (the window may start scrolling while the loop is busy)
		q.late = time.NewTicker(rasterWait)
	}
	cp.page.queueFirst(func(c *Context) {
		if c != nil && !(o.Live && c.renderBlocked()) {
			// the window's scroll position and the layout, before the
			// frames off the loop give way (they paint meanwhile)
			q.reading.Store(true)
			if o.Before != nil {
				o.Before(c)
			}
			cp.loader.merge(c) // (the images that arrived, before the layout)
			c.layoutTree()
		}
		cp.mu.Lock()
		defer cp.mu.Unlock()
		if q.ran.Load() {
			return // (given up: the page closed first)
		}
		q.begin()
		if c == nil {
			q.err = errors.New("composite: no document")
			return
		}
		q.f, q.err = cp.frame(c, o, q.advanced)
	}, func(panicked any) {
		if panicked != nil {
			cp.mu.Lock()
			// A panic can also happen inside frame, after begin. The
			// caller must never receive its partially painted frame.
			if q.err != ErrPageClosed {
				q.begin()
				q.err = fmt.Errorf("%w: %v\n%s", ErrCompositorFailed, panicked, debug.Stack())
			}
			cp.mu.Unlock()
		}
		close(q.done)
	})
	return q
}

// wait waits until q is done, or the page closed: the task may run still
// then, later, and leaves q as it is.
func (cp *Compositor) wait(q *loopFrame) {
	select {
	case <-q.done:
		return
	case <-cp.page.closed:
	}
	cp.mu.Lock()
	if !q.ran.Load() {
		q.begin()
		q.err = ErrPageClosed
		cp.mu.Unlock()
		return
	}
	cp.mu.Unlock()
	// The task started and released mu. Wait for its completion callback
	// to publish any failure before take reads the result.
	<-q.done
}

// take returns the frame of a loop frame that is done.
func (cp *Compositor) take(q *loopFrame) (CompositorFrame, error) {
	cp.mu.Lock()
	cp.more = false
	readings, fades, overlays := cp.readings, cp.fades, cp.overlays
	cp.readings, cp.fades, cp.overlays = nil, nil, nil
	cp.mu.Unlock()
	for _, r := range readings { // (the page goes on meanwhile)
		r.finish()
	}
	if q.err != nil {
		return CompositorFrame{}, q.err
	}
	if overlays != nil {
		overlays(&q.f)
	}
	for _, d := range fades {
		c := &q.f.Contents[d.at]
		c.Image = d.l.show(c.Image)
	}
	return q.f, nil
}

// metrics returns the sizes and colors a frame tells the window, without
// what it changes.
func (f *CompositorFrame) metrics() CompositorFrame {
	return CompositorFrame{Generation: f.Generation, Scale: f.Scale, TileSize: f.TileSize, Width: f.Width, Height: f.Height,
		ViewportWidth: f.ViewportWidth, ViewportHeight: f.ViewportHeight, ScrollX: f.ScrollX, ScrollY: f.ScrollY, ScrollShift: f.ScrollShift,
		Fullscreen: f.Fullscreen, UserScrollX: f.UserScrollX, UserScrollY: f.UserScrollY, Background: f.Background}
}

// compSnap is what painting the tiles of document layers reads, as a frame
// on the loop left it, for frames off the loop: a copy of the layout's
// boxes, the layers' display items of those, and the images and the
// controls' states, which the page changes meanwhile.
type compSnap struct {
	commit, gen uint64
	y           float64 // the viewport's scroll position (reach)
	tree        *layout.Tree
	// items are the display items of document layers for scrolling and,
	// for overlays, the fixed layers painted after the GPU read completes.
	overlays bool
	items    map[*compLayer][]layout.DisplayItem
	// loopOnly are the areas (device px of the document) of a layer's
	// items that only frames on the loop paint: canvases, videos, frames,
	// live items, SVG images too large to sign
	loopOnly map[*compLayer][]image.Rectangle
	opt      paint.Options
	frozen   map[*html.Node]*html.Node // the copies of elements
}

// A snapshot copies the layout. That is for nothing when the next frame
// changes the page again, as an animation does, unless the window scrolls:
// after snapRow frames that changed it, none snapStill after the one before,
// there is a snapshot when the page rests that long, or scrolls. If a script
// holds the loop just when the window begins to scroll such a page, that
// waits for the next frame on the loop.
const (
	snapRow   = 6
	snapStill = 100 * time.Millisecond
)

// animating reports whether the page changes all the time, and does not
// scroll. changed: the frame at now found it changed.
func (cp *Compositor) animating(now time.Time, changed, scrolls bool) bool {
	rests := now.Sub(cp.changed) > cp.still
	if changed {
		cp.changed = now
		if cp.row++; rests {
			cp.row = 0
		}
	}
	return cp.row >= snapRow && !rests && !scrolls
}

// snapshot leaves frames off the loop a snapshot of the frame just
// rendered, when the layers changed since the last, or the viewport moved
// a screen away from where it was (the images it renders are near it).
func (cp *Compositor) snapshot(c *Context, tree *layout.Tree, opt paint.Options, overlays bool) {
	if s := cp.snap; s != nil && s.commit == cp.commits && s.gen == cp.gen && (!overlays || s.overlays) && math.Abs(cp.sy-s.y) < cp.last.ViewportHeight {
		return
	}
	old := cp.snap
	cp.snap = nil
	if tree == nil || tree.Root == nil {
		return
	}
	s := &compSnap{commit: cp.commits, gen: cp.gen, y: cp.sy, overlays: overlays, items: map[*compLayer][]layout.DisplayItem{},
		loopOnly: map[*compLayer][]image.Rectangle{}}

	// the elements whose attributes painting reads, copied: the page may
	// change them while a frame off the loop paints
	frozen := map[*html.Node]*html.Node{}
	var freeze func(n *html.Node) *html.Node
	freeze = func(n *html.Node) *html.Node {
		if f, ok := frozen[n]; ok {
			return f
		}
		var f *html.Node
		if n.Type == html.ElementNode && n.Namespace == "" {
			switch n.Data {
			case "input", "progress", "meter", "img":
				if old != nil {
					if f = old.frozen[n]; f != nil && slices.Equal(f.Attr, n.Attr) {
						break
					}
				}
				f = copyNode(n, false)
			case "html":
				f = copyNode(n, false)
			case "select":
				f = copyNode(n, true) // (and its options)
			case "body":
				// (the body's background propagates to the canvas while it
				// is the root's child)
				f = copyNode(n, false)
				if p := n.Parent; p != nil && isHTMLTag(p, "html") {
					f.Parent = freeze(p)
				}
			}
		}
		if f != nil {
			frozen[n] = f
		}
		return f
	}
	var reuse *layout.Tree // (no frame off the loop paints the last any more: they hold mu)
	spare := map[int][]layout.DisplayItem{}
	if old != nil {
		reuse = old.tree
		for l, items := range old.items {
			spare[l.ID] = items
		}
	}
	clone, box := tree.Clone(func(b *layout.Box) *html.Node {
		if b.Node == nil {
			return nil
		}
		return freeze(b.Node)
	}, reuse)
	s.tree, s.frozen = clone, frozen
	node := func(n *html.Node) *html.Node {
		if f := frozen[n]; f != nil {
			return f
		}
		return n
	}

	// the clips, with the boxes of the clone; nil if it hasn't one
	cloned := map[*layout.Clipping]*layout.Clipping{}
	var slab []layout.Clipping
	var clips func(cl *layout.Clipping) *layout.Clipping
	clips = func(cl *layout.Clipping) *layout.Clipping {
		if n, ok := cloned[cl]; ok {
			return n
		}
		if len(slab) == 0 {
			slab = make([]layout.Clipping, 32)
		}
		n := &slab[0]
		slab = slab[1:]
		*n = *cl
		n.Box = box(cl.Box)
		ok := n.Box != nil
		if cl.Up != nil {
			n.Up = clips(cl.Up)
			ok = ok && n.Up != nil
		}
		switch {
		case !ok:
			n = nil
		case cl.Shaped == cl:
			n.Shaped = n
		case cl.Shaped != nil:
			n.Shaped = clips(cl.Shaped)
		}
		cloned[cl] = n
		return n
	}

	// what the callbacks answer, for the replaced elements of the layers
	images := map[*html.Node]image.Image{}
	checked := map[*html.Node]bool{}
	list := tree.DisplayList()
	sc := opt.Scale
	reach := cp.reach()
	for _, l := range cp.layers {
		if (l.Kind != DocumentLayer || l.backdrop) && !(overlays && l.Kind == FixedLayer) || l.frameParts != nil || l.videoParts != nil {
			continue
		}
		items := spare[l.ID]
		if n := len(l.items); cap(items) < n {
			items = make([]layout.DisplayItem, n+n/16)
		}
		items = items[:len(l.items)]
		ok := true
		for i, it := range l.items {
			if it.Box != nil {
				if it.Box = box(it.Box); it.Box == nil {
					ok = false
				}
			}
			if it.Clips != nil {
				if it.Clips = clips(it.Clips); it.Clips == nil {
					ok = false
				}
			}
			items[i] = it
		}
		if !ok {
			continue
		}
		var loopOnly []image.Rectangle
		for _, sg := range l.sigs {
			it := &list[sg.index]
			b := it.Box
			if sg.canvas != nil || sg.refs {
				loopOnly = append(loopOnly, sg.area)
				continue
			}
			if it.Kind != layout.ItemReplaced || b == nil || b.Node == nil || b.Pseudo != "" {
				continue
			}
			n := b.Node
			switch {
			case n.Namespace == "svg" && n.Data == "svg":
				// (rendering reads the page's styles: those near the
				// viewport, not all of them again when the page restyles)
				if !sg.area.Overlaps(reach) {
					loopOnly = append(loopOnly, sg.area)
					continue
				}
				if im, ok := cp.inlineSVG(b, opt, sc); ok {
					images[n] = im
				} else {
					loopOnly = append(loopOnly, sg.area)
				}
			case n.Namespace == "svg", isHTMLTag(n, "canvas"), isFrameElement(n), isMediaElement(n):
				loopOnly = append(loopOnly, sg.area)
			default:
				if opt.Image != nil {
					images[node(n)] = opt.Image(n)
				}
				if opt.Checked != nil && isHTMLTag(n, "input") {
					checked[node(n)] = opt.Checked(n)
				}
			}
		}
		s.items[l] = items
		if len(loopOnly) != 0 {
			s.loopOnly[l] = loopOnly
		}
	}

	urls := maps.Clone(c.lyState().images)
	s.opt = opt
	s.opt.Image = func(n *html.Node) image.Image { return images[n] }
	s.opt.URLImage = func(u string) image.Image {
		im := urls[u]
		if _, undecoded := im.(undecodedImage); undecoded {
			return nil
		}
		return im
	}
	s.opt.Checked = func(n *html.Node) bool { return checked[n] }
	s.opt.MediaControls = nil
	if n := s.opt.Selection.Node; n != nil {
		s.opt.Selection.Node = node(n)
	}
	s.opt.Highlight = opt.Highlight.Map(node)
	cp.snap = s
}

// reach returns the part of the document (device px) where the window may
// scroll before the next frame on the loop: the tiles kept around the
// viewport, and further ahead in the direction it scrolls, as far as it
// scrolls in a second.
func (cp *Compositor) reach() image.Rectangle {
	f := &cp.last
	s, vw, vh := f.Scale, f.ViewportWidth, f.ViewportHeight
	before, after := 2.5*vh, 2.5*vh+min(math.Abs(cp.vel), skewLimit*vh)
	if cp.dir < 0 {
		before, after = after, before
	}
	return image.Rect(int((cp.sx-vw)*s), int((cp.sy-before)*s), int(math.Ceil((cp.sx+2*vw)*s)), int(math.Ceil((cp.sy+vh+after)*s)))
}

// inlineSVG returns an inline SVG image for frames off the loop: its
// renderings at the size its box shows it, made now (or for a frame
// before, if it paints the same), and scaled from those for other sizes
// (a transformed image). ok is false for an image too large to sign.
func (cp *Compositor) inlineSVG(b *layout.Box, opt paint.Options, sc float64) (image.Image, bool) {
	n := b.Node
	var sv *paint.SVG
	if opt.Image != nil {
		sv, _ = opt.Image(n).(*paint.SVG)
	}
	if sv == nil {
		return nil, true
	}
	if sv.Sig == 0 {
		return nil, false
	}
	cb := b.ContentBox()
	kw := int(math.Round((cb.X+cb.W)*sc) - math.Round(cb.X*sc))
	kh := int(math.Round((cb.Y+cb.H)*sc) - math.Round(cb.Y*sc))
	if kw <= 0 || kh <= 0 {
		return nil, true
	}
	ims := make([]*image.RGBA, len(sv.Over)+1)
	for i := range ims {
		if s := sv.Slice(i); !s.Blank() {
			ims[i] = cp.cache.SVG(s, kw, kh)
		}
	}
	raster := &paint.SVG{W: sv.W, H: sv.H, Over: sv.Over, Overflow: sv.Overflow}
	raster.Raster = func(slice, w, h int) *image.RGBA {
		im := ims[slice]
		if im == nil || w == kw && h == kh {
			return im
		}
		scaled := image.NewRGBA(raster.RasterBounds(w, h))
		draw.CatmullRom.Scale(scaled, scaled.Bounds(), im, im.Bounds(), draw.Src, nil)
		return scaled
	}
	return raster, true
}

// copyNode returns a copy of an element without parent and siblings:
// with its attributes, and with copies of its children if deep.
func copyNode(n *html.Node, deep bool) *html.Node {
	c := &html.Node{Type: n.Type, DataAtom: n.DataAtom, Data: n.Data, Namespace: n.Namespace, Attr: slices.Clone(n.Attr)}
	if deep {
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			c.AppendChild(copyNode(ch, true))
		}
	}
	return c
}

// raster renders a frame off the event loop, while the frame q waits
// there: the tiles of the document layers near where the window scrolled,
// from the snapshot of the last frame on the loop. ok is false when q ran
// meanwhile (its frame comes first), or there is no snapshot of the
// layers as they are.
func (cp *Compositor) raster(o CompositeOptions, q *loopFrame) (f CompositorFrame, ok bool) {
	duringLayout := q.reading.Load()
	x, y, scrolled := o.Window()
	if !scrolled || q.ran.Load() {
		return f, false // (without waiting for q's frame, which holds mu)
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	s := cp.snap
	if q.ran.Load() || s == nil || s.commit != cp.commits || s.gen != cp.gen || cp.last.Scale == 0 {
		return f, false
	}
	f = cp.last
	f.OffLoop = true
	vw, vh := f.ViewportWidth, f.ViewportHeight
	x = min(max(x, 0), max(f.Width-vw, 0))
	y = min(max(y, 0), max(f.Height-vh, 0))
	q.advanced = q.advanced || duringLayout
	cp.track(y-f.ScrollShift, time.Now())
	jobs := cp.jobs(o, f.TileSize, x, y, vw, vh, &f, s)
	if len(jobs) == 0 && len(f.Drops) == 0 {
		if cp.more {
			// The frame before had more to paint, and the scrolling has
			// slowed since: what it would have painted is no longer
			// wanted. A frame with nothing new says so.
			cp.more = false
			return f, true
		}
		return f, false // (nothing to show: wait for the loop)
	}
	cp.paint(jobs, s.tree, s.opt, o, &f, func(l *compLayer) []layout.DisplayItem { return s.items[l] })
	cp.more = f.More
	return f, true
}
