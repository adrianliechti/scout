package main

import (
	"image"
	"testing"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/app/internal/engine"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/layout"
)

func TestNativeVideo(t *testing.T) {
	s := new(recordingSurface)
	video := new(shell.Video) // (only its identity matters here)
	n := nativePage{surface: s, video: func(player int) *shell.Video {
		if player == 7 {
			return video
		}
		return nil
	}}
	n.viewport(input{Type: "open", Width: 320, Height: 200, Ratio: 2})
	p := image.NewRGBA(image.Rect(0, 0, 16, 16))
	place := browser.VideoPlacement{Player: 7, Rect: layout.Rect{X: 10, Y: 300, W: 160, H: 90}, Fit: "cover", Show: true}
	f := browser.CompositorFrame{
		Reset: true, LayersChanged: true, TileSize: 512, Scale: 2, Height: 2000,
		Layers:   []browser.CompositorLayer{{ID: 1}, {ID: 4, Kind: browser.VideoLayer, Video: place}, {ID: 2, Kind: browser.FixedLayer}},
		Tiles:    []browser.TileUpdate{{TileRef: browser.TileRef{Layer: 1}, Size: p.Rect.Size(), Image: p}},
		Contents: []browser.LayerContent{{Layer: 2, Image: p}},
	}
	n.apply(f, engine.ScrollState{})
	if err := n.present(); err != nil {
		t.Fatal(err)
	}
	// In paint order, between the document and what is above it.
	if len(s.layers) != 3 || s.layers[1].Video != video || s.layers[1].Fit != shell.FitCover || s.layers[1].Bounds != image.Rect(20, 600, 340, 780) {
		t.Fatalf("video layer: %+v", s.layers)
	}
	id := s.layers[1].ID
	if id == s.layers[0].ID || id == s.layers[2].ID {
		t.Fatal("video layer shares an ID")
	}
	// It scrolls with the document, keeping its ID.
	n.viewport(input{Type: "scroll", Mouse: browser.MouseInit{Y: 100}})
	if err := n.present(); err != nil {
		t.Fatal(err)
	}
	if s.layers[1].Bounds.Min.Y != 400 || s.layers[1].ID != id {
		t.Fatalf("scrolled video layer: %+v", s.layers[1])
	}
	// Fixed: it stays; hidden (its poster shows) or without a video: none.
	for _, c := range []struct {
		place browser.VideoPlacement
		n     int
		y     int
	}{
		{browser.VideoPlacement{Player: 7, Rect: place.Rect, Fixed: true, Show: true}, 3, 600},
		{browser.VideoPlacement{Player: 7, Rect: place.Rect}, 2, 0},
		{browser.VideoPlacement{Player: 8, Rect: place.Rect, Show: true}, 2, 0},
	} {
		n.apply(browser.CompositorFrame{LayersChanged: true, Scale: 2, Layers: []browser.CompositorLayer{{ID: 1}, {ID: 4, Kind: browser.VideoLayer, Video: c.place}, {ID: 2, Kind: browser.FixedLayer}}}, engine.ScrollState{})
		if err := n.present(); err != nil {
			t.Fatal(err)
		}
		if len(s.layers) != c.n || c.n == 3 && s.layers[1].Bounds.Min.Y != c.y {
			t.Fatalf("%+v: %+v", c.place, s.layers)
		}
	}
}

func TestMediaHostWithoutVideo(t *testing.T) {
	// Without a renderer (or where go-shell plays no video) media play
	// silently: nothing to call.
	h := newMediaHost(nil)
	h.OpenPlayer(1, []browser.MediaTrack{{Kind: "video", Codec: "avc1.64001f", Timescale: 90000}})
	h.Enqueue(1, 0, []browser.MediaSample{{Data: []byte{1}}})
	h.SetPlayback(1, browser.MediaPlayback{Rate: 1})
	h.ClosePlayer(1)
	h.close()
	if h.video(1) != nil {
		t.Fatal("a player without a renderer")
	}
	var _ browser.MediaHost = &view{mediaHost: h}
	for fit, want := range map[string]shell.VideoFit{"contain": shell.FitContain, "cover": shell.FitCover, "fill": shell.FitFill, "none": shell.FitContain} {
		if videoFit(fit) != want {
			t.Errorf("videoFit(%s)", fit)
		}
	}
	if st := shellTrack(browser.MediaTrack{Kind: "video", Codec: "vp09.00.10.08", Width: 640, Height: 360, CodedWidth: 640, CodedHeight: 368, Timescale: 1000}); !st.Video || st.Height != 368 || st.Timescale != 1000 {
		t.Errorf("shellTrack = %+v", st)
	}
}
