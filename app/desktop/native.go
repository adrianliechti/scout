package main

import (
	"cmp"
	"image"
	"math"
	"slices"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/engine"
	"github.com/adrianliechti/scout/paint"
)

// The socket writer owns the presentation state. Images are borrowed from
// Scout for just one Present. Only their geometry and shell IDs live here.
type drawingSurface interface {
	Present(image.Rectangle, []shell.Layer) error
	Close()
}

type nativePage struct {
	surface drawingSurface
	bounds  image.Rectangle
	// device px per CSS px of the window, the page zoom (CSS px of the
	// window per CSS px of the page), and the frames' device px per CSS px
	// of the page
	ratio, zoom, scale float64
	hidden             bool
	cover              float64 // height covered by the omnibar, in window CSS px
	modal              bool    // the window paints the page behind a dialog
	x, y, shift        float64 // the page's scroll position, and the last frame's Shift
	seq                uint64
	glide              bool // the window scrolls on by itself (engine.Tab.Glide)
	// a pinch magnifies the viewport pinch times, showing it from vx, vy
	// (CSS px of the page's viewport)
	pinch, vx, vy float64
	nextID        uint64
	layers        []browser.CompositorLayer
	tiles         map[browser.TileRef]*nativeTile
	ordered       map[int][]*nativeTile
	overlays
	// video returns a player's video (the tab's mediaHost), videoIDs the
	// shell layer of each video layer.
	video    func(player int) *shell.Video
	videoIDs map[int]uint64
}

type nativeTile struct {
	id      uint64
	x, y    float64 // CSS pixels in the document, or the viewport for fixed content
	w, h    float64 // what a canvas's bitmap is scaled to (0: the pixels are device pixels)
	size    image.Point
	updates []*image.RGBA
}

func (n *nativePage) viewport(in input) {
	switch in.Type {
	case "open", "resize":
		n.ratio, n.zoom = in.Ratio, cmp.Or(in.Zoom, 1)
		w, h := in.Width*n.zoom, in.Height*n.zoom
		n.bounds = image.Rect(n.pixel(in.Left), n.pixel(in.Top), n.pixel(in.Left+w), n.pixel(in.Top+h))
		if in.Type == "open" {
			n.hidden = in.Hidden
			n.pinch = 1
		}
	case "hidden":
		n.hidden = in.Hidden
	case "cover":
		n.cover = min(8192, max(0, in.Height))
		n.modal = in.Modal
	case "scroll":
		// A header can shrink while the window scrolls back to the top.
		n.x, n.y, n.seq, n.glide = in.Mouse.X, max(0, in.Mouse.Y+n.shift-in.Shift), in.Seq, in.Glide
		n.pinch, n.vx, n.vy = max(1, in.Pinch), in.Visual.X, in.Visual.Y
		if n.pinch == 1 {
			n.vx, n.vy = 0, 0
		}
	case "disconnect":
		n.highlight = nil
	}
}

// pixel converts CSS px of the window to device px.
func (n *nativePage) pixel(css float64) int {
	return int(math.Round(css * n.ratio))
}

// device converts CSS px of the page's viewport, from where a pinch shows
// it, to device px of the surface.
func (n *nativePage) device(css float64) int {
	return paint.SnapPixel(css * n.ratio * n.zoom * max(1, n.pinch))
}

func (n *nativePage) apply(f browser.CompositorFrame, s engine.ScrollState) {
	n.scale = f.Scale
	if s.UserSeq != n.seq || n.glide && s.Shift != n.shift && !s.Smooth {
		n.y = max(0, n.y+s.Shift-n.shift) // (the page moved under a newer scroll, or one under way)
	} else if s.PageScrolled && !s.Smooth {
		n.x, n.y = s.X, s.Y
	}
	n.shift = s.Shift
	if f.Reset || n.tiles == nil {
		n.tiles = make(map[browser.TileRef]*nativeTile)
		n.layers = nil
		n.ordered = nil
		n.highlight = nil
	}
	if f.LayersChanged {
		// Moving a grid or a sticky layer keeps the same tile groups.
		if !slices.EqualFunc(n.layers, f.Layers, func(a, b browser.CompositorLayer) bool { return a.ID == b.ID }) {
			keep := make(map[int]bool, len(f.Layers))
			for _, l := range f.Layers {
				keep[l.ID] = true
			}
			for ref := range n.tiles {
				if !keep[ref.Layer] {
					delete(n.tiles, ref)
					delete(n.ordered, ref.Layer)
				}
			}
		}
		n.layers = append(n.layers[:0], f.Layers...)
	}
	for _, r := range f.Drops {
		n.ordered = nil
		delete(n.tiles, r)
	}
	for _, t := range f.Tiles {
		tile := n.tiles[t.TileRef]
		if tile == nil {
			n.ordered = nil
			n.nextID++
			tile = &nativeTile{id: n.nextID, x: float64(t.X*f.TileSize) / f.Scale, y: float64(t.Y*f.TileSize) / f.Scale}
			n.tiles[t.TileRef] = tile
		}
		tile.size = t.Size
		tile.updates = append(tile.updates, t.Image)
	}
	for _, c := range f.Contents {
		ref := browser.TileRef{Layer: c.Layer}
		if c.Image == nil {
			n.ordered = nil
			delete(n.tiles, ref)
			continue
		}
		tile := n.tiles[ref]
		if tile == nil {
			n.ordered = nil
			n.nextID++
			tile = &nativeTile{id: n.nextID}
			n.tiles[ref] = tile
		}
		tile.x, tile.y, tile.w, tile.h = c.X, c.Y, c.W, c.H
		tile.size = c.ContentSize()
		if c.Damage == nil {
			tile.updates = tile.updates[:0]
		}
		if patch := c.Patch(); patch != nil {
			tile.updates = append(tile.updates, patch)
		}
	}
}

func (n *nativePage) present() error {
	if n.scale == 0 {
		return nil
	}
	bounds := n.bounds
	if n.hidden || n.modal {
		bounds = image.Rectangle{}
	}
	// Keep visual order stable on scroll. Regroup only when membership changes.
	if n.ordered == nil {
		n.ordered = make(map[int][]*nativeTile)
		for ref, t := range n.tiles {
			n.ordered[ref.Layer] = append(n.ordered[ref.Layer], t)
		}
		for _, tiles := range n.ordered {
			slices.SortFunc(tiles, func(a, b *nativeTile) int { return cmp.Compare(a.id, b.id) })
		}
	}
	order := make([]shell.Layer, 0, len(n.tiles))
	for _, l := range n.layers {
		if l.Kind == browser.VideoLayer {
			if v, ok := n.videoLayer(l); ok {
				order = append(order, v)
			}
			continue
		}
		dx, dy := -n.x-n.vx, -n.y-n.vy
		switch l.Kind {
		case browser.DocumentLayer:
			dy += float64(l.TileY) / n.scale
		case browser.FixedLayer:
			dx, dy = -n.vx, -n.vy
		case browser.StickyLayer:
			x, y := l.Sticky.Offset(n.x, n.y)
			dx += x
			dy += y
		case browser.CanvasLayer:
			if l.Fixed {
				dx, dy = -n.vx, -n.vy
			}
		}
		// Round shared edges together at fractional DPI.
		for _, t := range n.ordered[l.ID] {
			x, y := t.x+dx, t.y+dy
			left, top := n.device(x), n.device(y)
			w, h := t.w, t.h
			if w == 0 {
				w, h = float64(t.size.X)/n.scale, float64(t.size.Y)/n.scale
			}
			right, bottom := n.device(x+w), n.device(y+h)
			r := image.Rect(left, top, max(left+1, right), max(top+1, bottom))
			order = append(order, shell.Layer{ID: t.id, Size: t.size, Bounds: r, Updates: t.updates})
			t.updates = nil
		}
	}
	order = n.appendOverlays(order)
	// Native layers sit above the web view. Clip off just the strip the
	// omnibar covers, keeping every layer at its original window position.
	if !bounds.Empty() && n.cover > 0 {
		dy := min(bounds.Dy(), n.pixel(n.cover))
		bounds.Min.Y += dy
		for i := range order {
			order[i].Bounds = order[i].Bounds.Sub(image.Pt(0, dy))
		}
	}
	return n.surface.Present(bounds, order)
}

// videoLayer is the shell layer showing a video layer's frames: its
// content box, scrolled as the video moves, while the video shows them
// (else its poster, painted below, shows).
func (n *nativePage) videoLayer(l browser.CompositorLayer) (shell.Layer, bool) {
	p := l.Video
	if !p.Show || n.video == nil || p.Rect.W <= 0 || p.Rect.H <= 0 {
		return shell.Layer{}, false
	}
	v := n.video(p.Player)
	if v == nil {
		return shell.Layer{}, false
	}
	dx, dy := -n.x-n.vx, -n.y-n.vy
	if p.Fixed {
		dx, dy = -n.vx, -n.vy
	}
	if p.Stuck {
		x, y := l.Sticky.Offset(n.x, n.y)
		dx += x
		dy += y
	}
	x, y := p.Rect.X+dx, p.Rect.Y+dy
	r := image.Rect(n.device(x), n.device(y), n.device(x+p.Rect.W), n.device(y+p.Rect.H))
	if r.Empty() {
		return shell.Layer{}, false
	}
	if n.videoIDs == nil {
		n.videoIDs = map[int]uint64{}
	}
	id, ok := n.videoIDs[l.ID]
	if !ok {
		n.nextID++
		id = n.nextID
		n.videoIDs[l.ID] = id
	}
	return shell.Layer{ID: id, Bounds: r, Video: v, Fit: videoFit(p.Fit)}, true
}
