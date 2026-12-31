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
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/devtools"
	"github.com/adrianliechti/scout/internal/engine"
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

type brokenSurface struct{ recordingSurface }

func (*brokenSurface) Present(image.Rectangle, []shell.Layer) error { panic("upload failed") }

func TestTabWriterFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	surface := &brokenSurface{}
	n := &nativePage{surface: surface}
	n.viewport(input{Type: "open", Width: 200, Height: 120, Ratio: 1})
	v := &view{ctx: ctx, cancel: cancel, frames: make(chan paintRequest, 1), tab: &engine.Tab{}}
	done := make(chan struct{})
	v.frames <- paintRequest{frame: browser.CompositorFrame{Reset: true, Scale: 1}, done: done}
	// The surface fails before the writer has a packet for the socket.
	(&showing{view: v}).write(n)
	if ctx.Err() == nil || !surface.closed {
		t.Error("failed tab kept its socket or surface")
	}
	select {
	case <-done:
	default:
		t.Error("painter still waiting for the writer")
	}
}

// The header may collapse after the window has already scrolled back
// to the start. Neither order of the two messages can expose a gap.
func TestNativeScrollAnchoringAtTop(t *testing.T) {
	for _, frameFirst := range []bool{false, true} {
		n := &nativePage{seq: 1, y: 248}
		frame := func() {
			n.apply(browser.CompositorFrame{Scale: 2}, engine.ScrollState{PageScrolled: true, Y: 200, Shift: -48, UserSeq: 1})
		}
		if frameFirst {
			frame()
		}
		n.viewport(input{Type: "scroll", Mouse: browser.MouseInit{Y: 12}, Seq: 2})
		if !frameFirst {
			frame()
		}
		if n.y != 0 {
			t.Errorf("frame first %t: scrolled to %g, want 0", frameFirst, n.y)
		}
	}
}

func TestNativeMoveTiles(t *testing.T) {
	s := new(recordingSurface)
	n := nativePage{surface: s}
	n.viewport(input{Type: "open", Width: 320, Height: 200, Ratio: 1.5})
	p := image.NewRGBA(image.Rect(0, 0, 16, 16))
	f := browser.CompositorFrame{LayersChanged: true, Scale: 2, TileSize: 512,
		Layers: []browser.CompositorLayer{{ID: 1}},
		Tiles:  []browser.TileUpdate{{TileRef: browser.TileRef{Layer: 1, Y: 1}, Size: p.Rect.Size(), Image: p}}}
	n.apply(f, engine.ScrollState{})
	if err := n.present(); err != nil {
		t.Fatal(err)
	}
	first := s.layers[0]
	f.Tiles, f.Layers[0].TileY = nil, -96
	n.apply(f, engine.ScrollState{})
	if n.ordered == nil {
		t.Error("moving a layer discarded its tile groups")
	}
	if err := n.present(); err != nil {
		t.Fatal(err)
	}
	if got := s.layers[0]; got.ID != first.ID || got.Bounds != first.Bounds.Sub(image.Pt(0, 72)) || len(got.Updates) != 0 {
		t.Fatalf("did not move the retained tile: %+v", got)
	}
	// The tile straddles the top edge. Both ends now fall halfway
	// between pixels, one negative and one positive.
	n.viewport(input{Type: "scroll", Mouse: browser.MouseInit{Y: 209}, Seq: 1})
	if err := n.present(); err != nil {
		t.Fatal(err)
	}
	if got := s.layers[0].Bounds; got.Size() != first.Bounds.Size() {
		t.Fatalf("scroll stretched a tile from %v to %v", first.Bounds, got)
	}
}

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
	area := image.Rect(0, 8, 16, 16)
	n.apply(browser.CompositorFrame{Scale: 2, Contents: []browser.LayerContent{{Layer: 2, X: 4, Y: 10, Image: p, Damage: &area}}}, engine.ScrollState{})
	show(3)
	if got := s.layers[2]; got.ID != old[2].ID || got.Size != p.Rect.Size() || got.Bounds != old[2].Bounds || len(got.Updates) != 1 || got.Updates[0].Rect != area {
		t.Fatalf("wrong header patch: %+v", got)
	}
	n.apply(browser.CompositorFrame{Scale: 2, Contents: []browser.LayerContent{{Layer: 2, X: 4, Y: 30, Image: p, Damage: &image.Rectangle{}}}}, engine.ScrollState{})
	show(3)
	if got := s.layers[2]; got.ID != old[2].ID || got.Bounds != old[2].Bounds.Add(image.Pt(0, 30)) || len(got.Updates) != 0 {
		t.Fatalf("did not move the retained header: %+v", got)
	}
	old = s.layers
	// The omnibar clips the page in window coordinates. It must not
	// move the content, including fixed layers, or reupload its pixels.
	n.viewport(input{Type: "cover", Height: 60})
	show(3)
	if s.bounds != image.Rect(0, 216, 480, 426) {
		t.Fatalf("covered viewport: %v", s.bounds)
	}
	for i, l := range s.layers {
		if l.Bounds.Add(image.Pt(0, 90)) != old[i].Bounds || len(l.Updates) > 0 {
			t.Fatalf("covered layer %d: %+v", i, l)
		}
	}
	n.viewport(input{Type: "cover"})
	show(3)
	if s.bounds.Min.Y != 126 || s.layers[2].Bounds != old[2].Bounds {
		t.Fatal("dismissing the omnibar did not restore the surface")
	}
	n.viewport(input{Type: "cover", Modal: true})
	show(3)
	if !s.bounds.Empty() || n.hidden {
		t.Fatal("a dialog should cover the native surface and leave the page visible to scripts")
	}
	n.viewport(input{Type: "cover"})
	show(3)
	if s.bounds != image.Rect(0, 126, 480, 426) {
		t.Fatalf("viewport after dismissing a dialog: %v", s.bounds)
	}
	n.viewport(input{Type: "scroll", Mouse: browser.MouseInit{Y: 100}, Seq: 2})
	show(3)
	for i, y := range []int{-150, 0, old[2].Bounds.Min.Y} {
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
	// what is above grew: a newer scroll of the window goes along
	y := n.y
	n.apply(browser.CompositorFrame{Scale: 2}, engine.ScrollState{PageScrolled: true, UserSeq: 1, Y: 10, Shift: 20})
	if n.y != y+20 {
		t.Fatalf("scrolled to %v, want %v", n.y, y+20)
	}
	n.apply(browser.CompositorFrame{Scale: 2}, engine.ScrollState{UserSeq: 1})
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

// TestNativeZoom checks how the page zoom and a pinch place the page's
// layers: the zoom scales CSS px of the page to the window's, and a pinch
// magnifies the viewport from the part it shows. Fixed layers move with
// that part, the viewport's own bounds and the link preview do not.
func TestNativeZoom(t *testing.T) {
	s := new(recordingSurface)
	n := nativePage{surface: s}
	// a 320x200 viewport (CSS px of the window) zoomed to 200%
	n.viewport(input{Type: "open", Top: 40, Width: 160, Height: 100, Zoom: 2, Ratio: 1.5})
	p := image.NewRGBA(image.Rect(0, 0, 30, 30)) // at 3 device px per CSS px of the page
	n.apply(browser.CompositorFrame{
		Reset: true, LayersChanged: true, TileSize: 30, Scale: 3, Height: 1000,
		Layers:   []browser.CompositorLayer{{ID: 1}, {ID: 2, Kind: browser.FixedLayer}},
		Tiles:    []browser.TileUpdate{{TileRef: browser.TileRef{Layer: 1, X: 2, Y: 3}, Size: p.Rect.Size(), Image: p}},
		Contents: []browser.LayerContent{{Layer: 2, X: 4, Y: 6, Image: p}},
	}, engine.ScrollState{})
	n.link = "https://example.com/"
	present := func() {
		t.Helper()
		if err := n.present(); err != nil {
			t.Fatal(err)
		}
	}
	present()
	if want := image.Rect(0, 60, 480, 360); s.bounds != want {
		t.Errorf("viewport %v, want %v", s.bounds, want)
	}
	// the tile's CSS px (20, 30, 10 wide) at 3 device px each
	if want := image.Rect(60, 90, 90, 120); s.layers[0].Bounds != want {
		t.Errorf("zoomed tile at %v, want %v", s.layers[0].Bounds, want)
	}
	status := s.layers[2].Bounds
	if status.Min.X != 9 || status.Max.Y != 300-9 {
		t.Errorf("link preview at %v, scaled with the page", status)
	}

	// a pinch magnifies twice, showing the viewport from (10, 20), and the
	// page scrolled down by 5
	n.viewport(input{Type: "scroll", Mouse: browser.MouseInit{Y: 5}, Seq: 1, Pinch: 2, Visual: layout.Rect{X: 10, Y: 20, W: 80, H: 50}})
	present()
	if want := image.Rect(60, 30, 120, 90); s.layers[0].Bounds != want {
		t.Errorf("magnified tile at %v, want %v", s.layers[0].Bounds, want)
	}
	if want := image.Rect(-36, -84, 24, -24); s.layers[1].Bounds != want {
		t.Errorf("magnified fixed layer at %v, want %v", s.layers[1].Bounds, want)
	}
	if s.bounds != image.Rect(0, 60, 480, 360) || s.layers[2].Bounds != status {
		t.Errorf("a pinch moved the viewport (%v) or the link preview (%v)", s.bounds, s.layers[2].Bounds)
	}

	n.viewport(input{Type: "scroll", Mouse: browser.MouseInit{Y: 5}, Seq: 2, Pinch: 1, Visual: layout.Rect{X: 10, Y: 20, W: 160, H: 100}})
	present()
	if want := image.Rect(60, 75, 90, 105); s.layers[0].Bounds != want {
		t.Errorf("tile at %v after the pinch, want %v", s.layers[0].Bounds, want)
	}
}

func TestNativeFallback(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	b := browser.New(browser.Options{})
	defer b.Close()
	v := &view{ctx: ctx, cancel: cancel, events: make(chan event, 64), frames: make(chan paintRequest), painted: make(chan struct{}, 1)}
	tab := engine.NewTab(b, v, browser.Window{}, 200, 120, 1, false, "data:text/html,<title>Test</title><body style='height:1200px;margin:0'>Hello")
	defer tab.Close()
	v.tab = tab
	accepted := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		accepted <- conn
		n := &nativePage{surface: &recordingSurface{failOnScroll: true}}
		n.viewport(input{Type: "open", Width: 200, Height: 120, Ratio: 1})
		(&showing{view: v, conn: conn}).write(n)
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
				v.send("viewport", viewport{<-accepted, input{Type: "scroll", Seq: 1, Mouse: browser.MouseInit{Y: 80}}})
			}
			continue
		}
		if !lost || !frame.Reset || !frame.LayersChanged || len(pixels) == 0 || frame.Height != 1200 {
			t.Fatal("canvas did not receive a full recovery frame")
		}
		return
	}
}

// A canvas's bitmap is scaled by the shell to where the canvas is.
func TestNativeCanvas(t *testing.T) {
	s := new(recordingSurface)
	n := nativePage{surface: s}
	n.viewport(input{Type: "open", Width: 320, Height: 200, Ratio: 2})
	bitmap, tile := image.NewRGBA(image.Rect(0, 0, 100, 50)), image.NewRGBA(image.Rect(0, 0, 16, 16))
	show := func(f browser.CompositorFrame) {
		t.Helper()
		n.apply(f, engine.ScrollState{})
		if err := n.present(); err != nil {
			t.Fatal(err)
		}
	}
	content := []browser.LayerContent{{Layer: 4, X: 10, Y: 300, W: 160, H: 90, Image: bitmap}}
	show(browser.CompositorFrame{
		Reset: true, LayersChanged: true, TileSize: 512, Scale: 2, Height: 2000,
		Layers:   []browser.CompositorLayer{{ID: 1}, {ID: 4, Kind: browser.CanvasLayer}, {ID: 2}},
		Tiles:    []browser.TileUpdate{{TileRef: browser.TileRef{Layer: 1}, Size: tile.Rect.Size(), Image: tile}, {TileRef: browser.TileRef{Layer: 2}, Size: tile.Rect.Size(), Image: tile}},
		Contents: content,
	})
	check := func(what string, y, updates int) {
		t.Helper()
		if len(s.layers) != 3 {
			t.Fatalf("%s: %d layers", what, len(s.layers))
		}
		if l := s.layers[1]; l.Size != image.Pt(100, 50) || l.Bounds != image.Rect(20, y, 340, y+180) || len(l.Updates) != updates {
			t.Fatalf("%s: %+v", what, l)
		}
	}
	check("shown", 600, 1)
	n.viewport(input{Type: "scroll", Mouse: browser.MouseInit{Y: 100}})
	show(browser.CompositorFrame{Scale: 2})
	check("scrolled", 400, 0)
	show(browser.CompositorFrame{Scale: 2, Contents: content})
	check("drawn", 400, 1)
	show(browser.CompositorFrame{LayersChanged: true, Scale: 2, Contents: content,
		Layers: []browser.CompositorLayer{{ID: 1}, {ID: 4, Kind: browser.CanvasLayer, Fixed: true}, {ID: 2}}})
	check("fixed", 600, 1)
}
