package main

import (
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"time"

	"golang.org/x/image/draw"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/paint"
)

// capture assembles the patches the desktop actually received. Asking for
// a screenshot on each frame would force an extra layout and paint.
type capture struct {
	start     time.Time
	interval  time.Duration
	pending   browser.CompositorFrame
	pendingAt time.Duration
	layers    []browser.CompositorLayer
	tiles     map[browser.TileRef]*image.RGBA
	contents  map[int]browser.LayerContent
	frames    []sample
	bytes     int
}

type sample struct {
	at  time.Duration
	img *image.RGBA
}

const captureBudget = 128 << 20

func (c *capture) apply(f browser.CompositorFrame) {
	c.applyAt(f, time.Since(c.start))
}

func (c *capture) applyAt(f browser.CompositorFrame, at time.Duration) {
	if len(c.frames) >= 24 || c.bytes >= captureBudget || f.Deferred {
		return
	}
	if f.Reset || c.tiles == nil {
		c.layers = nil
		c.tiles = map[browser.TileRef]*image.RGBA{}
		c.contents = map[int]browser.LayerContent{}
	}
	if f.LayersChanged {
		c.layers = slices.Clone(f.Layers)
		ids := map[int]bool{}
		for _, l := range f.Layers {
			ids[l.ID] = true
		}
		for k := range c.tiles {
			if !ids[k.Layer] {
				delete(c.tiles, k)
			}
		}
		for k := range c.contents {
			if !ids[k] {
				delete(c.contents, k)
			}
		}
	}
	for _, k := range f.Drops {
		delete(c.tiles, k)
	}
	for _, u := range f.Tiles {
		dst := c.tiles[u.TileRef]
		if dst == nil || dst.Rect.Size() != u.Size {
			dst = image.NewRGBA(image.Rectangle{Max: u.Size})
			c.tiles[u.TileRef] = dst
		}
		draw.Draw(dst, u.Image.Rect, u.Image, u.Image.Rect.Min, draw.Src)
	}
	for _, l := range f.Contents {
		if old := c.contents[l.Layer]; l.Size != (image.Point{}) && old.Image != nil {
			draw.Draw(old.Image, l.Image.Rect, l.Image, l.Image.Rect.Min, draw.Src)
			l.Image = old.Image
		} else if l.Image != nil {
			img := *l.Image
			img.Pix = slices.Clone(img.Pix)
			l.Image = &img
		}
		c.contents[l.Layer] = l
	}
	if len(c.frames) == 0 && !shows(f) {
		return
	}
	// Even between samples we must apply every patch. Keep just the
	// viewport state to draw the last update if the page stops painting.
	if n := len(c.frames); n > 0 && at-c.frames[n-1].at < c.interval {
		f.Layers, f.Drops, f.Tiles, f.Contents, f.Scrollers = nil, nil, nil, nil, nil
		c.pending, c.pendingAt = f, at
		return
	}
	c.snapshot(f, at)
}

func (c *capture) snapshot(f browser.CompositorFrame, at time.Duration) {
	c.pending = browser.CompositorFrame{}
	s, sx, sy := f.Scale, f.ScrollX, f.ScrollY
	bounds := image.Rect(0, 0, int(math.Ceil(s*f.ViewportWidth-.001)), int(math.Ceil(s*f.ViewportHeight-.001)))
	if bounds.Empty() || bounds.Dx() > (captureBudget-c.bytes)/4/bounds.Dy() {
		return
	}
	img := image.NewRGBA(bounds)
	draw.Draw(img, bounds, image.NewUniform(f.Background), image.Point{}, draw.Src)
	scroll := image.Pt(int(math.Round(s*sx)), int(math.Round(s*sy)))
	for _, l := range c.layers {
		if l.Kind == browser.DocumentLayer {
			for k, t := range c.tiles {
				if k.Layer == l.ID {
					p := image.Pt(k.X*f.TileSize, k.Y*f.TileSize+l.TileY).Sub(scroll)
					draw.Draw(img, t.Rect.Add(p), t, t.Rect.Min, draw.Over)
				}
			}
			continue
		}
		part := c.contents[l.ID]
		if part.Image == nil {
			continue
		}
		x, y := part.X, part.Y
		switch l.Kind {
		case browser.CanvasLayer:
			if !l.Fixed {
				x -= sx
				y -= sy
			}
			r := image.Rect(int(math.Round(x*s)), int(math.Round(y*s)), int(math.Round((x+part.W)*s)), int(math.Round((y+part.H)*s)))
			draw.ApproxBiLinear.Scale(img, r, part.Image, part.Image.Rect, draw.Over, nil)
			continue
		case browser.StickyLayer:
			dx, dy := l.Sticky.Offset(sx, sy)
			x, y = x+dx-sx, y+dy-sy
		}
		p := image.Pt(paint.SnapPixel(x*s), paint.SnapPixel(y*s))
		draw.Draw(img, part.Image.Rect.Add(p), part.Image, part.Image.Rect.Min, draw.Over)
	}
	c.frames = append(c.frames, sample{at, img})
	c.bytes += len(img.Pix)
}

// Encode outside the timed interval, in a private directory per run.
func (c *capture) save(parent string) (string, error) {
	if c.pending.Scale > 0 {
		c.snapshot(c.pending, c.pendingAt)
	}
	if err := os.MkdirAll(parent, 0700); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(parent, "load-")
	if err != nil {
		return "", err
	}
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	for i, s := range c.frames {
		path := filepath.Join(dir, fmt.Sprintf("%02d-%05dms.png", i, s.at.Milliseconds()))
		f, err := os.Create(path)
		if err != nil {
			return "", err
		}
		err = enc.Encode(f, s.img)
		if e := f.Close(); err == nil {
			err = e
		}
		if err != nil {
			return "", err
		}
	}
	return dir, nil
}
