package main

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"testing"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/layout"
)

func solid(rect image.Rectangle, c color.RGBA) *image.RGBA {
	p := image.NewRGBA(rect)
	draw.Draw(p, rect, image.NewUniform(c), image.Point{}, draw.Src)
	return p
}

func TestSurface(t *testing.T) {
	var s surface
	red := color.RGBA{R: 255, A: 255}
	green := color.RGBA{G: 255, A: 255}
	blue := color.RGBA{B: 255, A: 255}
	ref := browser.TileRef{Layer: 1}
	tile := solid(image.Rect(0, 0, 4, 4), red)
	fixed := solid(image.Rect(0, 0, 1, 1), green)
	f := browser.CompositorFrame{Scale: 2, TileSize: 4, ViewportWidth: 2, ViewportHeight: 2, Reset: true,
		LayersChanged: true, Layers: []browser.CompositorLayer{{ID: 1, Kind: browser.DocumentLayer}, {ID: 2, Kind: browser.FixedLayer}},
		Tiles:    []browser.TileUpdate{{TileRef: ref, Size: tile.Rect.Size(), Image: tile}},
		Contents: []browser.LayerContent{{Layer: 2, Image: fixed}},
	}
	at := func(p *image.RGBA, x, y int, c color.RGBA) {
		t.Helper()
		if got := p.RGBAAt(x, y); got != c {
			t.Fatalf("pixel %d,%d = %v, want %v", x, y, got, c)
		}
	}
	img := s.paint(f)
	at(img, 0, 0, green)
	at(img, 1, 1, red)
	clear(tile.Pix)
	clear(fixed.Pix)
	f.Reset, f.LayersChanged = false, false
	f.Contents, f.Layers = nil, nil
	f.ScrollY = 1
	f.Tiles[0].Image = solid(image.Rect(2, 3, 3, 4), blue)
	img = s.paint(f)
	at(img, 0, 0, green)
	at(img, 1, 1, red)
	at(img, 2, 1, blue)
	f.Tiles = nil
	f.Drops = []browser.TileRef{ref}
	f.LayersChanged = true
	f.Layers = []browser.CompositorLayer{{ID: 3, Kind: browser.CanvasLayer, Fixed: true}}
	f.Contents = []browser.LayerContent{{Layer: 3, X: 1, Y: 1, W: 1, H: 1, Image: solid(image.Rect(0, 0, 1, 1), blue)}}
	img = s.paint(f)
	at(img, 0, 0, color.RGBA{})
	at(img, 3, 3, blue)
	if len(s.tiles) != 0 || len(s.contents) != 1 {
		t.Fatal("did not release obsolete tiles or layers")
	}
	f.Reset = true
	f.LayersChanged = false
	f.Contents = nil
	at(s.paint(f), 3, 3, color.RGBA{})
}

func TestStickyAndTransparentLayers(t *testing.T) {
	var s surface
	red := color.RGBA{R: 255, A: 255}
	green := color.RGBA{G: 255, A: 255}
	blue := color.RGBA{B: 128, A: 128}
	auto := math.NaN()
	tile := solid(image.Rect(0, 0, 8, 8), red)
	overlay := solid(tile.Rect, blue)
	header := solid(image.Rect(0, 0, 3, 1), green)
	f := browser.CompositorFrame{
		Scale: 1, TileSize: 8, ViewportWidth: 3, ViewportHeight: 4, LayersChanged: true,
		Layers: []browser.CompositorLayer{
			{ID: 1, Kind: browser.DocumentLayer, Opaque: true},
			{ID: 2, Kind: browser.DocumentLayer},
			{ID: 3, Kind: browser.StickyLayer, Sticky: layout.StickyConstraint{
				Rect: layout.Rect{Y: 1, W: 3, H: 1}, Container: layout.Rect{W: 3, H: 8},
				Inset: [4]float64{0, auto, auto, auto}, Viewport: true, Width: 3, Height: 4,
			}},
		},
		Tiles: []browser.TileUpdate{
			{TileRef: browser.TileRef{Layer: 1}, Size: tile.Rect.Size(), Image: tile},
			{TileRef: browser.TileRef{Layer: 2}, Size: overlay.Rect.Size(), Image: overlay},
		},
		Contents: []browser.LayerContent{{Layer: 3, Y: 1, Image: header}},
	}
	img := s.paint(f)
	mix := color.RGBA{R: 127, B: 128, A: 255}
	if img.RGBAAt(1, 0) != mix || img.RGBAAt(1, 1) != green {
		t.Fatalf("initial layers: %v %v", img.RGBAAt(1, 0), img.RGBAAt(1, 1))
	}
	f.LayersChanged, f.Tiles, f.Contents = false, nil, nil
	f.ScrollY = 3
	img = s.paint(f)
	if img.RGBAAt(1, 0) != green || img.RGBAAt(1, 1) != mix {
		t.Fatalf("scrolled layers: %v %v", img.RGBAAt(1, 0), img.RGBAAt(1, 1))
	}
	f.Contents = []browser.LayerContent{{Layer: 3, Y: 1, Image: solid(header.Rect, red)}}
	if s.paint(f).RGBAAt(1, 0) != red {
		t.Error("missed sticky header update")
	}
	f.Contents[0].Image = nil
	if s.paint(f).RGBAAt(1, 0) != mix {
		t.Error("header stayed visible after removal")
	}
}

func BenchmarkTabletScroll(b *testing.B) {
	var s surface
	f := browser.CompositorFrame{Scale: 2, TileSize: 512, ViewportWidth: 1330, ViewportHeight: 900,
		LayersChanged: true, Layers: []browser.CompositorLayer{{ID: 1, Kind: browser.DocumentLayer, Opaque: true}}}
	tile := solid(image.Rect(0, 0, 512, 512), color.RGBA{R: 12, G: 67, B: 166, A: 255})
	for y := range 7 {
		for x := range 6 {
			f.Tiles = append(f.Tiles, browser.TileUpdate{TileRef: browser.TileRef{Layer: 1, X: x, Y: y},
				Size: tile.Rect.Size(), Image: tile})
		}
	}
	s.paint(f)
	f.LayersChanged, f.Tiles = false, nil
	b.ReportAllocs()
	for b.Loop() {
		f.ScrollY = math.Mod(f.ScrollY+4, 650)
		s.paint(f)
	}
}
