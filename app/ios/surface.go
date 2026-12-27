package main

import (
	"image"
	"image/draw"

	"github.com/adrianliechti/scout/browser"
)

// The compositor can update only part of a tile. Merge those patches on the
// paint goroutine so UIKit receives a complete immutable image for each tile
// that changed. Scrolling through cached tiles needs no pixels at all.
type surface struct {
	tiles    map[browser.TileRef]*image.RGBA
	contents map[int]*layerContent
}

// layerContent is the bitmap of a fixed or sticky layer, and its place.
type layerContent struct {
	x, y float64
	img  *image.RGBA
}

// cellSize is the size of the images UIKit gets of a layer's content, in
// device pixels. One image per layer would upload the whole window for
// each step of a small animation.
const cellSize = 256

// cells calls visit for the cells of a layer's content that changed, with
// their column, row and pixels.
func cells(c browser.LayerContent, visit func(column, row int, r image.Rectangle)) {
	bounds := c.Image.Rect
	r := bounds
	if c.Damage != nil {
		r = r.Intersect(*c.Damage)
	}
	if r.Empty() {
		return
	}
	for row := r.Min.Y / cellSize; row*cellSize < r.Max.Y; row++ {
		for column := r.Min.X / cellSize; column*cellSize < r.Max.X; column++ {
			at := image.Pt(column*cellSize, row*cellSize)
			visit(column, row, image.Rectangle{Min: at, Max: at.Add(image.Pt(cellSize, cellSize))}.Intersect(bounds))
		}
	}
}

func (s *surface) update(f *browser.CompositorFrame) {
	if f.Reset || s.tiles == nil {
		s.tiles = make(map[browser.TileRef]*image.RGBA)
		s.contents = make(map[int]*layerContent)
	}
	if f.LayersChanged {
		alive := make(map[int]bool, len(f.Layers))
		for _, l := range f.Layers {
			alive[l.ID] = true
		}
		for k := range s.tiles {
			if !alive[k.Layer] {
				delete(s.tiles, k)
			}
		}
		for id := range s.contents {
			if !alive[id] {
				delete(s.contents, id)
			}
		}
	}
	s.updateContents(f)
	for _, k := range f.Drops {
		delete(s.tiles, k)
	}
	if len(f.Tiles) == 0 {
		return
	}
	changed := make([]browser.TileUpdate, 0, len(f.Tiles))
	seen := make(map[browser.TileRef]bool, len(f.Tiles))
	for _, u := range f.Tiles {
		t := s.tiles[u.TileRef]
		if t == nil || t.Rect.Size() != u.Size {
			t = image.NewRGBA(image.Rectangle{Max: u.Size})
			s.tiles[u.TileRef] = t
		}
		draw.Draw(t, u.Image.Rect, u.Image, u.Image.Rect.Min, draw.Src)
		if !seen[u.TileRef] {
			seen[u.TileRef] = true
			u.Image = t
			changed = append(changed, u)
		}
	}
	f.Tiles = changed
}

// updateContents merges the parts of layers that changed the same way. The
// images it leaves in the frame are whole. Their damage is what UIKit has
// to get again, or nil to replace all that it has of the layer.
func (s *surface) updateContents(f *browser.CompositorFrame) {
	for i := range f.Contents {
		c := &f.Contents[i]
		if c.Image == nil {
			delete(s.contents, c.Layer)
			continue
		}
		if c.W != 0 || c.H != 0 {
			continue // a canvas, scaled to its box
		}
		size := c.ContentSize()
		old := s.contents[c.Layer]
		if old == nil || old.img.Rect.Size() != size {
			old = &layerContent{img: image.NewRGBA(image.Rectangle{Max: size})}
			s.contents[c.Layer] = old
			c.Damage = nil
		} else if c.Damage == nil || old.x != c.X || old.y != c.Y {
			c.Damage = &old.img.Rect
		}
		draw.Draw(old.img, c.Image.Rect, c.Image, c.Image.Rect.Min, draw.Src)
		old.x, old.y = c.X, c.Y
		c.Image, c.Size = old.img, image.Point{}
	}
}
