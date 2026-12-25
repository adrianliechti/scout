package browser

import (
	"encoding/binary"
	"image"
	"math"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/paint"
)

// A canvas that changes all the time, as games' and charts' in motion do,
// gets a layer of its own (CompositeOptions.Canvases): the window has its
// bitmap and scales it to its size on the display, as the GPU does best.
// Painted in tiles it is scaled here, in software, for every frame: on a
// display with two pixels a CSS pixel usually to several times the pixels
// it has. So does one that an animation fades or moves, as YouTube's glow
// around a video, two small canvases that take turns: what is below them
// needn't be painted again then either.

// A canvas is busy when canvasBusy frames found it changed, none later than
// canvasPause after the one before (and the time that one took).
const (
	canvasBusy  = 3
	canvasPause = 250 * time.Millisecond
)

// Smaller ones (device px) aren't worth a layer.
const canvasLayerPixels = 128 * 128

const maxCanvasLayers = 4

// canvasUse is what a compositor knows of a canvas that changes.
type canvasUse struct {
	changes int
	at      time.Time // of the last
	layer   bool      // it was busy: it gets a layer, if it can have one
}

// canvasLook is how a canvas is shown, but for its place in the layout: what
// animations change.
type canvasLook struct {
	alpha float64 // the opacity of the groups it is in
	xform layout.Xform
}

// canvasChanged counts a change of a canvas, one a frame, and reports whether
// it has become busy.
func (cp *Compositor) canvasChanged(n *html.Node, now time.Time) bool {
	u := cp.canvases[n]
	if u == nil {
		if cp.canvases == nil {
			cp.canvases = map[*html.Node]*canvasUse{}
		}
		u = &canvasUse{}
		cp.canvases[n] = u
	}
	if u.changes > 0 && u.at.Equal(now) {
		return false
	}
	if now.Sub(u.at) > cp.pause+cp.took {
		u.changes = 0
	}
	u.at = now
	if u.changes++; u.changes != canvasBusy {
		return false
	}
	u.layer = true
	return true
}

// plainCanvasBox reports whether an item is the box of a canvas without
// decorations: it paints nothing.
func plainCanvasBox(it *layout.DisplayItem, sig *itemSig) bool {
	return it.Kind == layout.ItemBox && sig.area.Empty() && it.Box != nil && isHTMLTag(it.Box.Node, "canvas")
}

// pairCanvas gives the canvas that is the first of items a layer if the next
// is one with a layer that covers some of it: it takes no more layers for
// what is between them, and the page may draw on them by turns.
func (cp *Compositor) pairCanvas(list []layout.DisplayItem, items []itemSig) {
	n := items[0].canvas
	if u := cp.canvases[n]; u != nil && u.layer {
		return
	}
	for i := 1; i < len(items); i++ {
		s := &items[i]
		if plainCanvasBox(&list[s.index], s) {
			continue
		}
		if u := cp.canvases[s.canvas]; s.canvas != nil && u != nil && u.layer && s.area.Overlaps(items[0].area) {
			cp.canvases[n] = &canvasUse{layer: true}
		}
		return
	}
}

// busyCanvases counts the canvases' changes since the frame before, and
// reports whether one has become busy.
func (cp *Compositor) busyCanvases(c *Context, now time.Time) (more bool) {
	for _, l := range cp.layers {
		if l.Kind == CanvasLayer {
			continue
		}
		for _, k := range l.live {
			sg := &l.sigs[k]
			n := sg.canvas
			if isFrameElement(n) || c.canvasVersion(n) == sg.drawn {
				continue
			}
			if cp.canvasChanged(n, now) {
				more = true
			}
		}
	}
	return more
}

// keepCanvases forgets the canvases that the layers no longer have.
func (cp *Compositor) keepCanvases() {
	if len(cp.canvases) == 0 {
		return
	}
	shown := map[*html.Node]bool{}
	for _, l := range cp.layers {
		for _, k := range l.live {
			shown[l.sigs[k].canvas] = true
		}
	}
	for n := range cp.canvases {
		if !shown[n] {
			delete(cp.canvases, n)
		}
	}
}

// blendsInTiles reports whether a backdrop needs the canvas in its tiles.
// A fixed layer samples the display list below it (paint.Options.Below)
// and can therefore see a canvas even when it has its own layer.
func blendsInTiles(list []layout.DisplayItem) bool {
	for i := range list {
		it := &list[i]
		if it.Kind == layout.ItemPushOpacity && it.Effects && !it.Box.Fixed() && (len(it.Box.Style.BackdropFilter) > 0 || it.Box.Style.Blend != layout.BlendNormal) {
			return true
		}
	}
	return false
}

// canvasPlace returns where the window shows the bitmap of the canvas that
// it paints (CSS px of the document, or of the viewport for a fixed one),
// if all there is to do is to scale it.
func (cp *Compositor) canvasPlace(c *Context, it *layout.DisplayItem, scale float64) (layout.Rect, bool) {
	b := it.Box
	u := cp.canvases[b.Node]
	if u == nil || !u.layer {
		return layout.Rect{}, false
	}
	s := c.lyState().cvSurfaces.get(b.Node)
	st := b.Style
	if s == nil || !s.allocated() || st.ObjectFit != layout.ObjectFill || st.ContentImage != "" || st.HasRadius() || st.Visibility != layout.Visible {
		return layout.Rect{}, false
	}
	x := b.Xform()
	if x.B != 0 || x.C != 0 || !(x.A > 0) || !(x.D > 0) {
		return layout.Rect{}, false
	}
	r := x.Rect(b.ContentBox())
	w, h := r.W*scale, r.H*scale
	if w*h < canvasLayerPixels || w > maxLayerPixels || h > maxLayerPixels || s.w > maxLayerPixels || s.h > maxLayerPixels ||
		float64(s.w) > 2*w || float64(s.h) > 2*h { // (much smaller than its bitmap: that takes a better filter)
		return layout.Rect{}, false
	}
	for cl := it.Clips; cl != nil; cl = cl.Up {
		if cl.Shaped != nil || !contains(cl.Bounds, r) {
			return layout.Rect{}, false
		}
	}
	return r, true
}

// fadedOnly reports whether the groups open, by the indexes of their starts,
// do nothing but fade what is in them, and how much.
func fadedOnly(list []layout.DisplayItem, open []int) (alpha float64, ok bool) {
	alpha = 1
	for _, i := range open {
		if list[i].Effects {
			return 0, false
		}
		alpha *= list[i].Opacity
	}
	return alpha, true
}

// contains reports whether r is in o, but for a rounding error.
func contains(o, r layout.Rect) bool {
	const e = 1.0 / 64
	return r.X >= o.X-e && r.Y >= o.Y-e && r.Right() <= o.Right()+e && r.Bottom() <= o.Bottom()+e
}

// canvasContents adds the bitmaps of canvas layers that changed.
func (cp *Compositor) canvasContents(c *Context, f *CompositorFrame) {
	for _, l := range cp.layers {
		if l.Kind != CanvasLayer || !l.stale {
			continue
		}
		l.stale = false
		content := LayerContent{Layer: l.ID, X: l.canvas.X, Y: l.canvas.Y, W: l.canvas.W, H: l.canvas.H}
		if s := c.lyState().cvSurfaces.get(l.key.node); s != nil {
			if r := s.displayLater(); r != nil {
				cp.readings = append(cp.readings, layerReading{l.key.node, r})
				content.Image = r.img
				if l.alpha < 1 {
					cp.fades = append(cp.fades, canvasFade{l, len(f.Contents)})
				}
			} else if im := s.display(); im != nil && !im.Rect.Empty() {
				content.Image = l.show(im) // (the page draws on while the window takes it)
			}
		}
		f.Contents = append(f.Contents, content)
	}
}

type layerReading struct {
	node *html.Node
	*canvasReading
}

// A fixed backdrop over a GPU canvas needs the very same bitmap the window
// is waiting for. Paint it there, from a snapshot, so the page can prepare
// the next frame while this one is on the GPU. If anything the backdrop
// could see can only be painted on the loop, do the whole job there.
func (cp *Compositor) deferBackdrops(c *Context, jobs []compJob, tree *layout.Tree, opt paint.Options, o CompositeOptions) []compJob {
	if len(cp.readings) == 0 || len(jobs) == 0 {
		return jobs
	}
	var later []compJob
	for _, j := range jobs {
		if j.l.Kind == FixedLayer && j.l.backdrop {
			later = append(later, j)
		}
	}
	if len(later) == 0 {
		return jobs
	}
	cp.snapshot(c, tree, opt, true)
	s := cp.snap
	if s == nil || len(s.items)+len(cp.readings) != len(cp.layers) || len(s.loopOnly) != 0 {
		return jobs
	}
	// A snapshot's display list must have the same cut points (layer.first).
	if len(s.tree.DisplayList()) != len(tree.DisplayList()) {
		return jobs
	}
	readings := cp.readings
	frozen := s.opt
	frozen.ScrollX, frozen.ScrollY = opt.ScrollX, opt.ScrollY
	frozen.Refs = nil
	frozen.Image = func(n *html.Node) image.Image {
		for _, r := range readings {
			if r.node == n {
				return r.img
			}
		}
		return s.opt.Image(n)
	}
	cp.overlays = func(f *CompositorFrame) {
		cp.paint(later, s.tree, frozen, o, f, func(l *compLayer) []layout.DisplayItem { return s.items[l] })
	}
	keep := jobs[:0]
	for _, j := range jobs {
		if j.l.Kind != FixedLayer || !j.l.backdrop {
			keep = append(keep, j)
		}
	}
	return keep
}

// canvasFade is a content of a frame to fade, once the GPU delivered it.
type canvasFade struct {
	l  *compLayer
	at int // its index in the frame's Contents
}

// show returns a copy of a canvas layer's bitmap, at the layer's opacity (nil:
// it can't be seen, as in tiles).
func (l *compLayer) show(im *image.RGBA) *image.RGBA {
	if l.alpha <= 0.002 {
		return nil
	}
	if l.bitmap == nil || l.bitmap.Rect.Size() != im.Rect.Size() {
		l.bitmap = image.NewRGBA(image.Rectangle{Max: im.Rect.Size()})
	}
	alpha := uint32(math.Round(l.alpha * 255))
	for y, n := 0, 4*im.Rect.Dx(); y < im.Rect.Dy(); y++ {
		to, from := l.bitmap.Pix[y*l.bitmap.Stride:][:n], im.Pix[y*im.Stride:][:n]
		if alpha == 255 {
			copy(to, from)
			continue
		}
		for i := 0; i+4 <= n; i += 4 {
			// two channels at a time, divided by 255 and rounded
			c := binary.LittleEndian.Uint32(from[i:])
			a, b := c&0xff00ff*alpha+0x800080, c>>8&0xff00ff*alpha+0x800080
			a, b = (a+a>>8&0xff00ff)>>8&0xff00ff, (b+b>>8&0xff00ff)&0xff00ff00
			binary.LittleEndian.PutUint32(to[i:], a|b)
		}
	}
	return l.bitmap
}
