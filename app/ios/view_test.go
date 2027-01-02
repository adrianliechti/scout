package main

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/engine"
)

type snapshot struct {
	size   image.Point
	pixel  color.RGBA
	scroll engine.ScrollState
}

type testScreen struct {
	tiles     map[browser.TileRef]*image.RGBA
	base      int
	frames    chan snapshot
	locations chan engine.Location
	fields    chan string
	copies    chan string
}

func newScreen() *testScreen {
	return &testScreen{frames: make(chan snapshot, 64), locations: make(chan engine.Location, 64),
		fields: make(chan string, 8), copies: make(chan string, 8)}
}

// Sample a pixel from the document tiles at the engine's scroll position.
func (s *testScreen) draw(f browser.CompositorFrame, scroll engine.ScrollState) {
	if f.Reset || s.tiles == nil {
		s.tiles = make(map[browser.TileRef]*image.RGBA)
	}
	if len(f.Layers) > 0 {
		s.base = f.Layers[0].ID
	}
	for _, k := range f.Drops {
		delete(s.tiles, k)
	}
	for _, update := range f.Tiles {
		s.tiles[update.TileRef] = update.Image
	}
	px := func(x float64) int { return int(math.Round(x * f.Scale)) }
	size := image.Pt(px(f.ViewportWidth), px(f.ViewportHeight))
	x, y := size.X-20+px(scroll.X), 4+px(scroll.Y)
	var pixel color.RGBA
	if f.TileSize > 0 {
		if tile := s.tiles[browser.TileRef{Layer: s.base, X: x / f.TileSize, Y: y / f.TileSize}]; tile != nil {
			pixel = tile.RGBAAt(x%f.TileSize, y%f.TileSize)
		}
	}
	select {
	case s.frames <- snapshot{size, pixel, scroll}:
	default:
	}
}
func (s *testScreen) locate(l engine.Location) { s.locations <- l }
func (s *testScreen) keyboard(kind string)     { s.fields <- kind }
func (s *testScreen) clipboard(text []byte)    { s.copies <- string(text) }

func waitFor[T any](t *testing.T, ch <-chan T, match func(T) bool) T {
	t.Helper()
	timeout := time.NewTimer(10 * time.Second)
	defer timeout.Stop()
	var last T
	for {
		select {
		case last = <-ch:
			if match(last) {
				return last
			}
		case <-timeout.C:
			t.Fatalf("timed out, last update: %+v", last)
		}
	}
}

// Drive the same single tab and input path as the UIKit app without a
// simulator, an Apple account, or an external website.
func TestBrowse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/":
			fmt.Fprint(w, `<!doctype html><title>Fields</title>
			<style>body{margin:0;background:#123456} input,label,textarea{display:block;box-sizing:border-box;margin:0;height:50px;width:250px}</style>
			<form action="/submit"><input type="search" name="q" aria-label="Query"></form>
			<input id="pin" type="password">
			<input readonly>
			<textarea></textarea>
			<label for="pin">Focus password</label>
			<input inputmode="none">`)
		case "/submit":
			fmt.Fprintf(w, "<title>Submitted</title><h1>%s</h1>", r.URL.Query().Get("q"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	s := newScreen()
	v := new(view)
	v.open(s, 390, 660, 2, false, device{major: 17})
	defer v.close()
	loaded := func(title string) engine.Location {
		t.Helper()
		return waitFor(t, s.locations, func(l engine.Location) bool { return !l.Loading && l.Title == title })
	}
	if start := loaded("Scout"); start.URL != "" {
		t.Fatal("unexpected start URL")
	}
	waitFor(t, s.frames, func(f snapshot) bool { return f.size == image.Pt(780, 1320) })
	v.input("navigate", server.URL+"/")
	loaded("Fields")
	waitFor(t, s.frames, func(f snapshot) bool { return f.pixel == (color.RGBA{0x12, 0x34, 0x56, 255}) })
	for _, field := range []struct {
		y    float64
		want string
	}{
		{75, "password"}, {125, ""}, {175, "textarea"}, {225, "password"}, {275, ""}, {25, "search"},
	} {
		v.tab.Tap(30, field.y, v.keyboard)
		got := waitFor(t, s.fields, func(string) bool { return true })
		if got != field.want {
			t.Fatalf("tap at y=%v: field %q, want %q", field.y, got, field.want)
		}
	}
	v.input("insert", "scoutπx")
	v.input("delete", "")
	v.input("enter", "")
	if l := loaded("Submitted"); l.URL != server.URL+"/submit?q=scout%CF%80" || !l.CanGoBack {
		t.Fatalf("submission: %+v", l)
	}
	v.input("back", "")
	if l := loaded("Fields"); !l.CanGoForward {
		t.Error("forward unavailable after back")
	}
	v.input("forward", "")
	loaded("Submitted")
	v.resize(1024, 720, 1, true)
	waitFor(t, s.frames, func(f snapshot) bool { return f.size == image.Pt(1024, 720) })
	v.input("home", "")
	loaded("Scout")
}

func TestTapCopyButton(t *testing.T) {
	s := newScreen()
	v := new(view)
	v.open(s, 390, 660, 2, false, device{major: 17})
	defer v.close()
	waitFor(t, s.locations, func(l engine.Location) bool { return !l.Loading && l.Title == "Scout" })
	v.input("navigate", `data:text/html,<title>Copy</title><button style="width:200px;height:60px" onclick="navigator.clipboard.writeText('Hello 🍎')">Copy</button>`)
	waitFor(t, s.locations, func(l engine.Location) bool { return !l.Loading && l.Title == "Copy" })
	v.tab.Tap(40, 30, v.keyboard)
	if got := waitFor(t, s.copies, func(string) bool { return true }); got != "Hello 🍎" {
		t.Errorf("copied %q", got)
	}
}

func TestScrolling(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><title>Scroll</title><style>
			body{margin:0} div{height:600px;background:#123456} div+div{background:#abcdef}
			</style><div></div><div></div>`)
	}))
	defer server.Close()
	s := newScreen()
	v := new(view)
	v.open(s, 390, 480, 2, false, device{major: 17})
	defer v.close()
	waitFor(t, s.locations, func(l engine.Location) bool { return !l.Loading && l.Title == "Scout" })
	v.input("navigate", server.URL+"/")
	top := func(f snapshot) bool { return f.pixel == (color.RGBA{0x12, 0x34, 0x56, 255}) }
	bottom := func(f snapshot) bool { return f.pixel == (color.RGBA{0xab, 0xcd, 0xef, 255}) }
	waitFor(t, s.frames, top)
	for range 20 {
		v.tab.Wheel(40, 80, 0, 32, true)
	}
	waitFor(t, s.frames, bottom)
	v.tab.Wheel(32, 100, 0, -650, true)
	waitFor(t, s.frames, top)
}

func TestNativeScrolling(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><title>Ready</title>
			<body style="height:5000px;margin:0;background:#123456">
			<script>
			addEventListener("scroll", () => document.title = "Offset " + scrollY)
			addEventListener("wheel", e => e.preventDefault(), {passive:false})
			</script>`)
	}))
	defer server.Close()
	s := newScreen()
	v := new(view)
	v.open(s, 390, 480, 2, false, device{major: 17})
	defer v.close()
	loaded := func(title string) {
		t.Helper()
		waitFor(t, s.locations, func(l engine.Location) bool { return !l.Loading && l.Title == title })
	}
	loaded("Scout")
	v.input("navigate", server.URL+"/")
	loaded("Ready")
	// UIKit scrolls first. The wheel only notifies the page, and if the
	// page cancels it, UIKit restores the previous position.
	v.tab.ScrollTo(0, 640, 0, 1)
	loaded("Offset 640")
	v.tab.Wheel(32, 100, 0, 640, false)
	f := waitFor(t, s.frames, func(f snapshot) bool { return f.scroll.WheelCanceled })
	if f.scroll.UserSeq != 1 || f.scroll.Y != 640 {
		t.Fatalf("wheel applied twice or lost its sequence: %+v", f.scroll)
	}
	v.tab.ScrollTo(0, 0, 0, 2)
	loaded("Offset 0")
}

func TestMobileIdentity(t *testing.T) {
	for _, tc := range []struct {
		device device
		want   string
	}{
		{device{major: 17}, "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) Mobile Scout/1.0"},
		{device{tablet: true, major: 27}, "Mozilla/5.0 (iPad; CPU OS 27_0 like Mac OS X) Mobile Scout/1.0"},
	} {
		got := tc.device.userAgent()
		p := browser.DeriveProfile(got, nil, 390, 780)
		if got != tc.want || p.Engine != "scout" || !p.Mobile || p.MaxTouchPoints == 0 {
			t.Errorf("invalid mobile profile: %q (%s, mobile %t, touch points %d)", got, p.Engine, p.Mobile, p.MaxTouchPoints)
		}
	}
}
