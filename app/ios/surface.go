package main

import (
	"image"
	"math"

	"golang.org/x/image/draw"

	"github.com/adrianliechti/scout/browser"
)

// A frame only contains changes. Keep the tiles and layer contents after
// the compositor reclaims its buffers, never a bitmap of the whole page.
// The tab's paint goroutine owns this surface.
type surface struct {
	layers   []browser.CompositorLayer
	tiles    map[browser.TileRef]*image.RGBA
	contents map[int]browser.LayerContent
	frame    *image.RGBA
}

func (s *surface) paint(f browser.CompositorFrame) *image.RGBA {
	if f.Reset || s.tiles == nil {
		s.layers = nil
		s.tiles = make(map[browser.TileRef]*image.RGBA)
		s.contents = make(map[int]browser.LayerContent)
	}
	if f.LayersChanged {
		s.layers = append(s.layers[:0], f.Layers...)
		alive := make(map[int]bool, len(s.layers))
		for _, l := range s.layers {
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
	for _, k := range f.Drops {
		delete(s.tiles, k)
	}
	for _, u := range f.Tiles {
		t := s.tiles[u.TileRef]
		if t == nil || t.Rect.Size() != u.Size {
			t = image.NewRGBA(image.Rectangle{Max: u.Size})
			s.tiles[u.TileRef] = t
		}
		draw.Draw(t, u.Image.Rect, u.Image, u.Image.Rect.Min, draw.Src)
	}
	for _, c := range f.Contents {
		if c.Image == nil {
			delete(s.contents, c.Layer)
			continue
		}
		pixels := s.contents[c.Layer].Image
		if pixels == nil || pixels.Rect != c.Image.Rect {
			pixels = image.NewRGBA(c.Image.Rect)
		}
		draw.Draw(pixels, c.Image.Rect, c.Image, c.Image.Rect.Min, draw.Src)
		c.Image = pixels
		s.contents[c.Layer] = c
	}

	// Draw into one reusable, tightly packed, premultiplied RGBA buffer.
	scale := f.Scale
	px := func(x float64) int { return int(math.Round(x * scale)) }
	size := image.Pt(max(1, px(f.ViewportWidth)), max(1, px(f.ViewportHeight)))
	if s.frame == nil || s.frame.Rect.Size() != size {
		s.frame = image.NewRGBA(image.Rectangle{Max: size})
	}
	dst := s.frame
	draw.Draw(dst, dst.Rect, image.NewUniform(f.Background), image.Point{}, draw.Src)
	scroll := image.Pt(px(f.ScrollX), px(f.ScrollY))
	for _, l := range s.layers {
		if l.Kind == browser.DocumentLayer {
			// The bottom document layer already includes the background.
			// Copy its scanlines without blending every pixel on each scroll.
			op := draw.Over
			if l.Opaque {
				op = draw.Src
			}
			for ref, tile := range s.tiles {
				if ref.Layer != l.ID {
					continue
				}
				at := image.Pt(ref.X, ref.Y).Mul(f.TileSize).Sub(scroll)
				draw.Draw(dst, tile.Rect.Add(at), tile, image.Point{}, op)
			}
			continue
		}
		c, ok := s.contents[l.ID]
		if !ok {
			continue
		}
		x, y := c.X, c.Y
		switch l.Kind {
		case browser.StickyLayer:
			dx, dy := l.Sticky.Offset(f.ScrollX, f.ScrollY)
			x, y = x+dx-f.ScrollX, y+dy-f.ScrollY
		case browser.CanvasLayer:
			if !l.Fixed {
				x, y = x-f.ScrollX, y-f.ScrollY
			}
			rect := image.Rect(px(x), px(y), px(x+c.W), px(y+c.H))
			draw.ApproxBiLinear.Scale(dst, rect, c.Image, c.Image.Rect, draw.Over, nil)
			continue
		}
		draw.Draw(dst, c.Image.Rect.Add(image.Pt(px(x), px(y))), c.Image, image.Point{}, draw.Over)
	}
	return dst
}
