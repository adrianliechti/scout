package browser

import (
	"image"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// A canvas that changes all the time, as games' and charts' in motion do,
// gets a layer of its own (CompositeOptions.Canvases): the window has its
// bitmap and scales it to its size on the display, as the GPU does best.
// Painted in tiles it is scaled here, in software, for every frame: on a
// display with two pixels a CSS pixel usually to several times the pixels
// it has.

// A canvas is busy when canvasBusy frames found it changed, none later than
// canvasPause after the one before.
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
			u := cp.canvases[n]
			if u == nil {
				if cp.canvases == nil {
					cp.canvases = map[*html.Node]*canvasUse{}
				}
				u = &canvasUse{}
				cp.canvases[n] = u
			}
			if now.Sub(u.at) > cp.pause {
				u.changes = 0
			}
			u.at = now
			if u.changes++; u.changes == canvasBusy {
				u.layer, more = true, true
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

// blendsBelow reports whether something is painted depending on what is
// below it (backdrop-filter, mix-blend-mode), which has to be in tiles then.
func blendsBelow(list []layout.DisplayItem) bool {
	for i := range list {
		it := &list[i]
		if it.Kind == layout.ItemPushOpacity && it.Effects && (len(it.Box.Style.BackdropFilter) > 0 || it.Box.Style.Blend != layout.BlendNormal) {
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
				cp.readings = append(cp.readings, r)
				content.Image = r.img
			} else if im := s.display(); im != nil && !im.Rect.Empty() {
				// (the page draws on while the window takes it)
				if l.bitmap == nil || l.bitmap.Rect.Size() != im.Rect.Size() {
					l.bitmap = image.NewRGBA(image.Rectangle{Max: im.Rect.Size()})
				}
				for y, n := 0, 4*im.Rect.Dx(); y < im.Rect.Dy(); y++ {
					copy(l.bitmap.Pix[y*l.bitmap.Stride:][:n], im.Pix[y*im.Stride:])
				}
				content.Image = l.bitmap
			}
		}
		f.Contents = append(f.Contents, content)
	}
}
