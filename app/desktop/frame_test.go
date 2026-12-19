package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"math"
	"testing"

	"github.com/adrianliechti/scout/app/internal/engine"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/layout"
)

// decodeFrame reads the same packet as page.js. A line ending in a pixel
// must not split the header, and each patch starts just after the last.
func decodeFrame(t *testing.T, packet []byte) (frame, []byte) {
	t.Helper()
	line, pixels, ok := bytes.Cut(packet, []byte{'\n'})
	var f frame
	if !ok || json.Unmarshal(line, &f) != nil {
		t.Fatal("invalid compositor header")
	}
	var want int
	for _, u := range f.Updates {
		want += u.Area.Dx() * u.Area.Dy() * 4
	}
	if len(pixels) != want {
		t.Fatalf("got %d bytes of pixels, want %d", len(pixels), want)
	}
	return f, pixels
}

func TestFrame(t *testing.T) {
	// A one-pixel-wide patch at an offset, with padding between its rows.
	img := image.NewRGBA(image.Rect(0, 0, 6, 6))
	patch := img.SubImage(image.Rect(2, 1, 3, 3)).(*image.RGBA)
	patch.SetRGBA(2, 1, color.RGBA{R: 64, A: 128})
	patch.SetRGBA(2, 2, color.RGBA{G: 10, A: 255})
	fixed := image.NewRGBA(image.Rect(0, 0, 1, 1))
	fixed.SetRGBA(0, 0, color.RGBA{B: 254, A: 255})
	constraint := layout.StickyConstraint{Inset: [4]float64{5, math.NaN(), math.NaN(), 2}}
	f := browser.CompositorFrame{
		LayersChanged: true, TileSize: 512, Scale: 2,
		Layers: []browser.CompositorLayer{
			{ID: 0}, {ID: 1, Kind: browser.FixedLayer}, {ID: 2, Kind: browser.StickyLayer, Sticky: constraint},
		},
		Tiles: []browser.TileUpdate{{
			TileRef: browser.TileRef{X: 1, Y: 2}, Size: image.Pt(512, 512), Image: patch,
		}},
		Contents: []browser.LayerContent{{Layer: 1, X: 4, Y: 6, Image: fixed}, {Layer: 2}},
		Drops:    []browser.TileRef{{Y: 7}},
	}
	s := engine.ScrollState{UserSeq: 42, PageScrolled: true, Y: 17}
	packet, err := encodeFrame(f, s, false)
	if err != nil {
		t.Fatal(err)
	}
	img.SetRGBA(2, 1, color.RGBA{}) // the tab can reuse its pixels now
	got, pixels := decodeFrame(t, packet)
	if got.ScrollState != s || len(got.Updates) != 3 || got.Drops[0].Y != 7 {
		t.Fatalf("wrong geometry: %+v", got)
	}
	if u := got.Updates[0]; u.Left != 256 || u.Top != 512 || u.Size != f.Tiles[0].Size || u.Area != patch.Bounds() {
		t.Fatalf("wrong patch: %+v", u)
	}
	if got.Updates[1].Top != 6 || got.Updates[2].Size != (image.Point{}) {
		t.Fatalf("wrong layer contents: %+v", got.Updates)
	}
	if in := got.Layers[2].Sticky.Inset; *in[0] != 5 || in[1] != nil || in[2] != nil || *in[3] != 2 {
		t.Fatalf("wrong sticky insets: %v", in)
	}
	if !bytes.Equal(pixels, []byte{128, 0, 0, 128, 0, 10, 0, 255, 0, 0, 254, 255}) {
		t.Fatalf("unexpected RGBA: %v", pixels)
	}
}
