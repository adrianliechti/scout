package engine

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"math"
	"testing"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/layout"
)

// decodeFrame reads the same packet as page.js. A line ending in a pixel
// must not split the header, and each patch starts just after the last.
func decodeFrame(t *testing.T, packet []byte) (FrameHeader, []byte) {
	t.Helper()
	line, pixels, ok := bytes.Cut(packet, []byte{'\n'})
	var f FrameHeader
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
			{ID: 0, TileY: -96}, {ID: 1, Kind: browser.FixedLayer}, {ID: 2, Kind: browser.StickyLayer, Sticky: constraint},
		},
		Tiles: []browser.TileUpdate{{
			TileRef: browser.TileRef{X: 1, Y: 2}, Size: image.Pt(512, 512), Image: patch,
		}},
		Contents: []browser.LayerContent{{Layer: 1, X: 4, Y: 6, Image: fixed}, {Layer: 2}},
		Drops:    []browser.TileRef{{Y: 7}},
	}
	s := ScrollState{UserSeq: 42, PageScrolled: true, Y: 17}
	packet, err := EncodeFrame(f, s, false)
	if err != nil {
		t.Fatal(err)
	}
	img.SetRGBA(2, 1, color.RGBA{}) // the tab can reuse its pixels now
	got, pixels := decodeFrame(t, packet)
	if got.ScrollState != s || len(got.Updates) != 3 || got.Drops[0].Y != 7 || got.Layers[0].TileY != -96 {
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

	// Only the changed rows of the header travel on the socket. The
	// canvas itself stays the full size.
	packet, err = EncodeFrame(browser.CompositorFrame{
		Scale: 2, Contents: []browser.LayerContent{
			{Layer: 1, Image: img, Damage: &patch.Rect},
			{Layer: 2, Y: 50, Image: fixed, Damage: &image.Rectangle{}},
		},
	}, s, false)
	if err != nil {
		t.Fatal(err)
	}
	got, pixels = decodeFrame(t, packet)
	if u := got.Updates[0]; u.Size != img.Rect.Size() || u.Area != patch.Bounds() || !bytes.Equal(pixels, []byte{0, 0, 0, 0, 0, 10, 0, 255}) {
		t.Fatalf("wrong header patch: %+v %v", u, pixels)
	}
	if u := got.Updates[1]; u.Size != fixed.Rect.Size() || u.Top != 50 || !u.Area.Empty() {
		t.Fatalf("wrong position update: %+v", u)
	}

	// Canvases move like the document or a fixed layer, and are scaled.
	// Their colors may be greater than their alpha.
	fixed.SetRGBA(0, 0, color.RGBA{R: 200, G: 50, A: 100})
	packet, err = EncodeFrame(browser.CompositorFrame{
		LayersChanged: true, Scale: 2,
		Layers:   []browser.CompositorLayer{{ID: 1, Kind: browser.CanvasLayer}, {ID: 2, Kind: browser.CanvasLayer, Fixed: true}},
		Contents: []browser.LayerContent{{Layer: 1, X: 4, Y: 6, W: 30, H: 20, Image: fixed}},
	}, s, false)
	if err != nil {
		t.Fatal(err)
	}
	got, pixels = decodeFrame(t, packet)
	if got.Layers[0].Kind != browser.DocumentLayer || got.Layers[1].Kind != browser.FixedLayer {
		t.Fatalf("wrong layers: %+v", got.Layers)
	}
	if u := got.Updates[0]; u.Left != 4 || u.Top != 6 || u.W != 30 || u.H != 20 || u.Size != image.Pt(1, 1) {
		t.Fatalf("wrong canvas: %+v", u)
	}
	if !bytes.Equal(pixels, []byte{255, 128, 0, 100}) {
		t.Fatalf("unexpected RGBA: %v", pixels)
	}
}
