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
	tiles map[browser.TileRef]*image.RGBA
}

func (s *surface) update(f *browser.CompositorFrame) {
	if f.Reset || s.tiles == nil {
		s.tiles = make(map[browser.TileRef]*image.RGBA)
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
	}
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
