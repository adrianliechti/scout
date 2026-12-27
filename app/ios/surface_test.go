package main

import (
	"image"
	"image/color"
	"image/draw"
	"testing"

	"github.com/adrianliechti/scout/browser"
)

func solid(rect image.Rectangle, c color.RGBA) *image.RGBA {
	p := image.NewRGBA(rect)
	draw.Draw(p, rect, image.NewUniform(c), image.Point{}, draw.Src)
	return p
}

func TestTilePatches(t *testing.T) {
	var s surface
	red := color.RGBA{R: 255, A: 255}
	green := color.RGBA{G: 255, A: 255}
	blue := color.RGBA{B: 128, A: 128}
	ref := browser.TileRef{Layer: 1, X: 2, Y: 3}
	tile := solid(image.Rect(0, 0, 8, 8), red)
	patch := func(r image.Rectangle, c color.RGBA) browser.TileUpdate {
		return browser.TileUpdate{TileRef: ref, Size: tile.Rect.Size(), Image: solid(r, c)}
	}
	f := browser.CompositorFrame{Reset: true, Tiles: []browser.TileUpdate{{TileRef: ref, Size: tile.Rect.Size(), Image: tile}}}
	s.update(&f)
	clear(tile.Pix)
	f = browser.CompositorFrame{Tiles: []browser.TileUpdate{
		patch(image.Rect(3, 2, 4, 5), green),
		patch(image.Rect(1, 1, 4, 3), blue),
	}}
	s.update(&f)
	if len(f.Tiles) != 1 || f.Tiles[0].Image.Bounds() != tile.Rect {
		t.Fatalf("expected one full tile, got %v", f.Tiles)
	}
	img := f.Tiles[0].Image
	if img.RGBAAt(3, 3) != green || img.RGBAAt(3, 2) != blue || img.RGBAAt(6, 6) != red {
		t.Fatal("patches lost pixels, alpha or paint order")
	}
	f = browser.CompositorFrame{ScrollY: 33}
	s.update(&f)
	if len(f.Tiles) > 0 || s.tiles[ref] != img {
		t.Fatal("scroll retransmitted or replaced a cached tile")
	}
	f.Drops = []browser.TileRef{ref}
	s.update(&f)
	if len(s.tiles) != 0 {
		t.Error("dropped tile retained")
	}
}

func TestTileLifetime(t *testing.T) {
	var s surface
	ref := browser.TileRef{Layer: 1}
	next := browser.TileRef{Layer: 2}
	tile := image.NewRGBA(image.Rect(0, 0, 4, 4))
	f := browser.CompositorFrame{Tiles: []browser.TileUpdate{
		{TileRef: ref, Size: tile.Rect.Size(), Image: tile},
		{TileRef: next, Size: tile.Rect.Size(), Image: tile},
	}}
	s.update(&f)
	f = browser.CompositorFrame{LayersChanged: true, Layers: []browser.CompositorLayer{{ID: 2}}}
	s.update(&f)
	if s.tiles[ref] != nil || s.tiles[next] == nil {
		t.Error("removed the wrong layer")
	}
	s.update(&browser.CompositorFrame{Reset: true})
	if len(s.tiles) > 0 {
		t.Error("navigation retained old tiles")
	}
}

// A fixed layer can be as large as the window. Only the cells an update
// touches may go to UIKit again, with the pixels around it intact.
func TestLayerPatches(t *testing.T) {
	var s surface
	red, green := color.RGBA{R: 255, A: 255}, color.RGBA{G: 255, A: 255}
	size := image.Pt(2*cellSize+10, cellSize+10)
	sent := func(c browser.LayerContent) (n int) {
		cells(c, func(int, int, image.Rectangle) { n++ })
		return n
	}
	update := func(c browser.LayerContent) browser.LayerContent {
		t.Helper()
		f := browser.CompositorFrame{Contents: []browser.LayerContent{c}}
		s.update(&f)
		if got := f.Contents[0].Image; got != nil && got.Rect != (image.Rectangle{Max: c.ContentSize()}) {
			t.Fatalf("incomplete content %v", got.Rect)
		}
		return f.Contents[0]
	}
	full := solid(image.Rectangle{Max: size}, red)
	if c := update(browser.LayerContent{Layer: 1, Image: full}); c.Damage != nil || sent(c) != 6 {
		t.Fatalf("new content: damage %v, %d cells", c.Damage, sent(c))
	}
	clear(full.Pix) // the compositor reuses its buffers
	part := image.Rect(cellSize-4, 20, cellSize+4, 30)
	c := update(browser.LayerContent{Layer: 1, Image: solid(part, green), Size: size, Damage: &part})
	if sent(c) != 2 {
		t.Errorf("sent %d cells for a change in two", sent(c))
	}
	if c.Image.RGBAAt(cellSize, 25) != green || c.Image.RGBAAt(cellSize, 40) != red {
		t.Error("the patch lost pixels")
	}
	if c = update(browser.LayerContent{Layer: 1, Y: 5, Image: solid(image.Rectangle{Max: size}, red), Damage: &image.Rectangle{}}); c.Damage == nil || sent(c) != 6 {
		t.Errorf("moved content: damage %v, %d cells", c.Damage, sent(c))
	}
	if c = update(browser.LayerContent{Layer: 1, Y: 5, Image: solid(image.Rect(0, 0, 8, 8), red)}); c.Damage != nil || sent(c) != 1 {
		t.Errorf("resized content: damage %v, %d cells", c.Damage, sent(c))
	}
	canvas := solid(image.Rect(0, 0, 600, 600), red)
	if c = update(browser.LayerContent{Layer: 2, W: 300, H: 300, Image: canvas}); c.Image != canvas {
		t.Error("copied a canvas")
	}
	update(browser.LayerContent{Layer: 1})
	if len(s.contents) != 0 {
		t.Error("kept the content of an empty layer")
	}
}
