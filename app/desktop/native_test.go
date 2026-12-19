package main

import (
	"context"
	"errors"
	"image"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/app/internal/engine"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/devtools"
	"github.com/adrianliechti/scout/layout"
	"github.com/coder/websocket"
)

type recordingSurface struct {
	bounds       image.Rectangle
	layers       []shell.Layer
	closed       bool
	failOnScroll bool
}

func (s *recordingSurface) Present(bounds image.Rectangle, layers []shell.Layer) error {
	s.bounds, s.layers = bounds, layers
	if s.closed || (s.failOnScroll && len(layers) > 0 && layers[0].Bounds.Min.Y < 0) {
		return errors.New("device lost")
	}
	return nil
}
func (s *recordingSurface) Close() { s.closed = true }

func TestNativePresentation(t *testing.T) {
	s := new(recordingSurface)
	n := nativePage{surface: s}
	n.viewport(input{Type: "open", Top: 84, Width: 320, Height: 200, Ratio: 1.5})
	p := image.NewRGBA(image.Rect(0, 0, 16, 16))
	stick := layout.StickyConstraint{
		Width: 320, Height: 200, Rect: layout.Rect{Y: 50, W: 100, H: 8},
		Container: layout.Rect{W: 320, H: 2000}, Inset: [4]float64{0, math.NaN(), math.NaN(), math.NaN()},
	}
	f := browser.CompositorFrame{
		Reset: true, LayersChanged: true, TileSize: 512, Scale: 2, Height: 2000,
		Layers:   []browser.CompositorLayer{{ID: 1}, {ID: 3, Kind: browser.StickyLayer, Sticky: stick}, {ID: 2, Kind: browser.FixedLayer}},
		Tiles:    []browser.TileUpdate{{TileRef: browser.TileRef{Layer: 1, X: 1}, Size: p.Rect.Size(), Image: p}},
		Contents: []browser.LayerContent{{Layer: 2, X: 4, Y: 10, Image: p}, {Layer: 3, Y: 50, Image: p}},
	}
	show := func(count int) {
		t.Helper()
		if err := n.present(); err != nil {
			t.Fatal(err)
		}
		if len(s.layers) != count {
			t.Fatalf("got %d layers, want %d", len(s.layers), count)
		}
	}
	n.apply(f, engine.ScrollState{})
	show(3)
	if s.bounds != image.Rect(0, 126, 480, 426) || s.layers[0].Bounds != image.Rect(384, 0, 396, 12) || s.layers[1].Bounds.Min.Y != 75 || s.layers[2].Bounds.Min.Y != 15 {
		t.Fatalf("wrong viewport, order or scaling: %v %+v", s.bounds, s.layers)
	}
	old := s.layers
	n.viewport(input{Type: "scroll", Mouse: browser.MouseInit{Y: 100}, Seq: 2})
	show(3)
	for i, y := range []int{-150, 0, 15} {
		if s.layers[i].Bounds.Min.Y != y || s.layers[i].ID != old[i].ID || len(s.layers[i].Updates) != 0 {
			t.Fatalf("scroll moved or repainted layer %d incorrectly: %+v", i, s.layers[i])
		}
	}
	u := f.Tiles[0]
	u.Image = p.SubImage(image.Rect(2, 2, 4, 7)).(*image.RGBA)
	n.apply(browser.CompositorFrame{Scale: 2, Tiles: []browser.TileUpdate{u, u}}, engine.ScrollState{PageScrolled: true, UserSeq: 1, Y: 10})
	show(3)
	if len(s.layers[0].Updates) != 2 || s.layers[0].Bounds.Min.Y != -150 {
		t.Fatal("lost patches or accepted stale scroll")
	}
	n.viewport(input{Type: "hidden", Hidden: true})
	show(3)
	if !s.bounds.Empty() || len(s.layers[0].Updates) != 0 {
		t.Fatal("background tab visible or replaying old pixels")
	}
	n.viewport(input{Type: "hidden"})
	n.apply(browser.CompositorFrame{Scale: 2, Drops: []browser.TileRef{u.TileRef}, Contents: []browser.LayerContent{{Layer: 2}}}, engine.ScrollState{})
	show(1)
	if s.bounds.Empty() || s.layers[0].ID != old[1].ID {
		t.Fatal("lost sticky layer across tab switch")
	}
	n.highlight = &devtools.Highlight{Content: devtools.Rect{Y: 150, W: 200, H: 40}, Label: "section"}
	n.link = "https://example.com/"
	show(4)
	show(4)
	for _, l := range s.layers {
		if len(l.Updates) != 0 {
			t.Fatal("unchanged overlay uploaded again")
		}
	}
	n.apply(browser.CompositorFrame{Scale: 2, LayersChanged: true}, engine.ScrollState{})
	n.link = ""
	n.viewport(input{Type: "disconnect"})
	show(0)
}

func TestNativeFallback(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	b := browser.New(browser.Options{})
	defer b.Close()
	v := &view{ctx: ctx, cancel: cancel, events: make(chan event, 64), frames: make(chan paintRequest), painted: make(chan struct{}, 1)}
	tab := engine.NewTab(b, v, 200, 120, 1, false, "data:text/html,<title>Test</title><body style='height:1200px;margin:0'>Hello")
	defer tab.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		n := &nativePage{surface: &recordingSurface{failOnScroll: true}}
		n.viewport(input{Type: "open", Width: 200, Height: 120, Ratio: 1})
		v.write(conn, tab, n)
	}))
	defer server.Close()
	defer cancel()
	conn, _, err := websocket.Dial(ctx, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	conn.SetReadLimit(4 << 20)
	lost := false
	for {
		kind, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if kind != websocket.MessageBinary {
			continue
		}
		frame, pixels := decodeFrame(t, data)
		if frame.Native {
			if len(pixels) != 0 || len(frame.Updates) > 0 || len(frame.Layers) > 0 || frame.LayersChanged {
				t.Fatal("native pixels or layers crossed the socket")
			}
			if !lost && frame.Height == 1200 {
				lost = true
				v.send("viewport", input{Type: "scroll", Seq: 1, Mouse: browser.MouseInit{Y: 80}})
			}
			continue
		}
		if !lost || !frame.Reset || !frame.LayersChanged || len(pixels) == 0 || frame.Height != 1200 {
			t.Fatal("canvas did not receive a full recovery frame")
		}
		return
	}
}
