package main

import (
	"image"
	"image/color"
	"image/draw"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
)

func TestJourney(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/bad" {
			w.WriteHeader(http.StatusNotFound)
		}
		io.WriteString(w, `<!doctype html><style>body{height:3000px}</style><h1>Page</h1><p>Text</p>`)
	}))
	defer srv.Close()
	o := options{w: 400, h: 300, scale: 1, shifts: true, reload: true, watch: "h1,p",
		via: srv.URL + "/next", timeout: 5 * time.Second, settle: 130 * time.Millisecond,
		dir: t.TempDir(), frames: t.TempDir(), record: true, scroll: 1}
	r, err := measure(o, srv.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	if r.Frames == "" || r.Load <= 0 || len(r.Shifts) != 6 {
		t.Fatalf("result: %+v", r)
	}
	for i, want := range []string{"load", "scroll", "reload", "visit", "back", "forward"} {
		p := r.Shifts[i]
		if p.Name != want || p.Moves != 0 {
			t.Errorf("phase %d: %+v", i, p)
		}
	}
	o.scroll, o.reload, o.via = 0, false, ""
	_, err = measure(o, srv.URL+"/bad")
	if err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("missing document: %v", err)
	}
}

func TestCaptureInterval(t *testing.T) {
	c := capture{interval: 100 * time.Millisecond}
	frame := browser.CompositorFrame{
		Scale: 1, TileSize: 4, ViewportWidth: 4, ViewportHeight: 4, LayersChanged: true,
		Layers: []browser.CompositorLayer{{ID: 1, Kind: browser.DocumentLayer}},
	}
	red := color.RGBA{R: 255, A: 255}
	for x, ms := range []int{10, 30, 110, 115} {
		img := image.NewRGBA(image.Rect(x, 0, x+1, 1))
		img.SetRGBA(x, 0, red)
		frame.Tiles = []browser.TileUpdate{{TileRef: browser.TileRef{Layer: 1}, Size: image.Pt(4, 4), Image: img}}
		c.applyAt(frame, time.Duration(ms)*time.Millisecond)
		frame.LayersChanged = false
	}
	if len(c.frames) != 2 || c.frames[1].img.RGBAAt(1, 0) != red || c.frames[1].img.RGBAAt(3, 0) == red {
		t.Fatal("an intermediate patch was lost or an earlier frame was overwritten")
	}
	if _, err := c.save(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if len(c.frames) != 3 || c.frames[2].at != 115*time.Millisecond || c.frames[2].img.RGBAAt(3, 0) != red {
		t.Fatal("missing last update inside the sampling interval")
	}
	c.bytes = captureBudget - 1
	c.applyAt(frame, time.Second)
	if len(c.frames) != 3 {
		t.Fatal("saved a frame larger than the remaining budget")
	}
}

func TestCapture(t *testing.T) {
	fill := func(bounds image.Rectangle, color color.RGBA) *image.RGBA {
		img := image.NewRGBA(bounds)
		draw.Draw(img, bounds, image.NewUniform(color), image.Point{}, draw.Src)
		return img
	}
	ref := browser.TileRef{Layer: 1}
	size := image.Pt(8, 8)
	frame := browser.CompositorFrame{
		Reset: true, Scale: 1, TileSize: 8, ViewportWidth: 8, ViewportHeight: 8, LayersChanged: true,
		Layers:     []browser.CompositorLayer{{ID: 1, Kind: browser.DocumentLayer}, {ID: 2, Kind: browser.FixedLayer}},
		Background: color.NRGBA{R: 255, G: 255, B: 255, A: 255},
	}
	c := capture{start: time.Now()}
	c.apply(frame)
	if len(c.frames) != 0 {
		t.Fatal("counted an empty frame")
	}
	red, blue := color.RGBA{R: 255, A: 255}, color.RGBA{B: 255, A: 255}
	frame.Reset, frame.LayersChanged = false, false
	frame.Tiles = []browser.TileUpdate{{TileRef: ref, Size: size, Image: fill(image.Rectangle{Max: size}, red)}}
	frame.Contents = []browser.LayerContent{{Layer: 2, X: 1, Y: 1, Image: fill(image.Rect(0, 0, 3, 3), blue)}}
	c.apply(frame)
	frame.Tiles[0].Image = fill(image.Rect(5, 5, 8, 8), blue)
	frame.Contents[0].Image.SetRGBA(0, 0, red)
	frame.Contents = nil
	c.apply(frame)
	c.apply(browser.CompositorFrame{Deferred: true})
	if len(c.frames) != 2 || c.frames[0].img.RGBAAt(6, 6) != red ||
		c.frames[1].img.RGBAAt(6, 6) != blue || c.frames[1].img.RGBAAt(0, 0) != red ||
		c.frames[1].img.RGBAAt(1, 1) != blue {
		t.Fatal("compositor frames lost a patch, an earlier frame or a retained layer")
	}
}
