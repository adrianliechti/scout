package browser

// Videos in frames: a frame's document is painted as the content of its
// frame element, all of it at once. When the page's host plays a video of
// the frame's document, the compositor paints the frame in parts instead,
// cut at the video: the part up to the video (its poster) where the frame
// element is, the video's own layer, then the rest of the frame's
// document in a layer above it, as browsers composite a frame's layers
// with the page's.

import (
	"image"
	"image/color"
	"math"
	"reflect"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/paint"
)

// frameVideo is a video of a frame's document that the host plays.
type frameVideo struct {
	node *html.Node
	v    VideoPlacement // in the page's coordinates
}

// framePart is the part of a frame's document a layer paints as the
// content of the frame element: the display items after the video from
// (nil: from the start) up to the video to (nil: to the end), with to's.
type framePart struct {
	cc       *Context
	from, to *html.Node
}

// frameVideos returns the videos of the document of frame box b that the
// host plays, placed in c's document: where the frame element shows them,
// clipped to its content box.
func (c *Context) frameVideos(b *layout.Box) []frameVideo {
	f := c.frameOf(b.Node)
	if f == nil || f.ctx == nil || f.ctx.disposed || !c.videoInFullscreen(b) {
		return nil
	}
	cc := f.ctx
	any := false
	for _, m := range cc.hstate().allMedia() {
		any = any || m.feed != nil && m.feed.video
	}
	if !any {
		return nil
	}
	tree := cc.layoutTree()
	if tree == nil || tree.Root == nil {
		return nil
	}
	cb := b.Xform().Rect(b.ContentBox())
	if cb.Empty() {
		return nil
	}
	clip, _ := ancestorClip(b, cb)
	clip = clip.Intersect(cb)
	sx, sy := cc.windowScroll()
	var out []frameVideo
	for _, it := range tree.DisplayList() {
		vb := it.Box
		if it.Kind != layout.ItemReplaced || vb == nil || vb.Pseudo != "" || !isHTMLTag(vb.Node, "video") {
			continue
		}
		v, ok := cc.videoPlacement(vb)
		if !ok {
			continue
		}
		place := func(r layout.Rect) layout.Rect {
			if !v.Fixed {
				r.X, r.Y = r.X-sx, r.Y-sy
			}
			r.X, r.Y = r.X+cb.X, r.Y+cb.Y
			return r
		}
		vclip := clip
		if !v.Clip.Empty() {
			vclip = vclip.Intersect(place(v.Clip))
		}
		v.Rect, v.Clip, v.Fixed = place(v.Rect), vclip, b.Fixed()
		if v.Clip.Empty() {
			v.Clip = layout.Rect{X: v.Rect.X, Y: v.Rect.Y} // (clipped away: an empty clip shows nothing)
			v.Show = false
		}
		out = append(out, frameVideo{vb.Node, v})
	}
	return out
}

// framesRevision changes when what the frames of the document show may
// have: a frame's layout or scroll position, or its frames'. A renderer
// paints the frame elements again then (their content is painted from
// their documents, which the document's own layout doesn't follow).
func (c *Context) framesRevision(depth int) uint64 {
	if depth+1 >= maxPaintedFrameDepth {
		return 0
	}
	h := uint64(14695981039346656037)
	mix := func(v uint64) {
		h ^= v
		h *= 1099511628211
	}
	for _, f := range c.childFrames() {
		cc := f.ctx
		if cc == nil || cc.disposed || c.lyBox(f.element) == nil {
			continue
		}
		if cc.renderBlocked() {
			mix(1)
			continue
		}
		mix(uint64(reflect.ValueOf(cc.layoutTree()).Pointer()))
		if sel := cc.fieldSelection(c.page.liveFrame); sel.Node != nil {
			mix(uint64(reflect.ValueOf(sel.Node).Pointer()))
			mix(uint64(sel.Start)<<32 | uint64(sel.End))
		}
		if h := cc.highlight(c.page.liveFrame); h != nil {
			mix(uint64(reflect.ValueOf(h).Pointer()))
		}
		x, y := cc.windowScroll()
		mix(math.Float64bits(x))
		mix(math.Float64bits(y))
		mix(cc.framesRevision(depth + 1))
	}
	return h
}

// ancestorClip intersects r with the overflow clips of b's ancestors, up
// to a fixed box's containing block, and reports whether there were any.
func ancestorClip(b *layout.Box, r layout.Rect) (layout.Rect, bool) {
	clipped := false
	for p := b.Parent; p != nil; p = p.Parent {
		if p.Fixed() != b.Fixed() {
			break
		}
		if st := p.Style; st != nil && (st.OverflowX != layout.OverflowVisible || st.OverflowY != layout.OverflowVisible) {
			r = r.Intersect(p.Xform().Rect(p.PaddingBox()))
			clipped = true
		}
	}
	return r, clipped
}

// framePartImage paints a part of the document of frame element n at its
// content box's size, as frameImage paints all of it. The parts after the
// first leave out the document's canvas: they go over its video. The image
// is one of buffers.
func (c *Context) framePartImage(n *html.Node, part framePart, scale float64, buffers *frameBuffers) image.Image {
	cc := part.cc
	if cc == nil || cc.disposed {
		return nil
	}
	b := c.layoutTree().Box(n)
	if b == nil {
		return nil
	}
	cb := b.ContentBox()
	tree := cc.layoutTree()
	if cb.W <= 0 || cb.H <= 0 || tree == nil || tree.Root == nil {
		return nil
	}
	list := tree.DisplayList()
	at := func(v *html.Node, def int) int {
		if v == nil {
			return def
		}
		for i, it := range list {
			if it.Kind == layout.ItemReplaced && it.Box != nil && it.Box.Node == v && it.Box.Pseudo == "" {
				return i + 1
			}
		}
		return def
	}
	start, end := at(part.from, 0), at(part.to, len(list))
	if start > end {
		start = end
	}
	// the opacity groups open where the part starts
	var items []layout.DisplayItem
	for _, it := range list[:start] {
		switch it.Kind {
		case layout.ItemPushOpacity:
			items = append(items, it)
		case layout.ItemPopOpacity:
			if len(items) > 0 {
				items = items[:len(items)-1]
			}
		}
	}
	// the video the part starts after: its controls are above its layer
	if part.from != nil && start > 0 && cc.hasControls(part.from) {
		items = append(items, list[start-1])
	}
	items = append(items, list[start:end]...)
	ly := cc.lyState()
	sx, sy := cc.windowScroll()
	images := cc.paintImages(nil, scale, 1, buffers)
	bg := frameCanvas(b, tree)
	if part.from != nil {
		bg = color.NRGBA{} // (over the video)
	}
	opt := paint.Options{
		Clip:       layout.Rect{X: sx, Y: sy, W: cb.W, H: cb.H},
		ScrollX:    sx,
		ScrollY:    sy,
		Scale:      scale,
		Background: bg,
		Items:      items,
		NoCanvas:   part.from != nil,
		Image: func(n *html.Node) image.Image {
			if n == part.from {
				return nil // (its poster is below its layer)
			}
			return images(n)
		},
		MediaControls: func(n *html.Node) *paint.MediaControls {
			if n == part.to {
				return nil // (its controls are above its layer)
			}
			return cc.mediaControls(n)
		},
		URLImage:  ly.paintable,
		Refs:      cc.svgRefs,
		Checked:   cc.isChecked,
		Progress:  cc.lyState().busy.phase,
		Selection: cc.fieldSelection(c.page.liveFrame),
		Highlight: cc.highlight(c.page.liveFrame),
	}
	w, h := paint.Size(tree, opt)
	im := buffers.take(image.Rect(0, 0, w, h))
	paint.PaintInto(im, im.Rect, tree, opt)
	return im
}
