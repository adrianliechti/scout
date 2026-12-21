package browser

import (
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// An iframe can acquire images after the parent has finished laying out.
// The next paint must discover them without scrolling or resizing the page.
func TestFrameImagesAfterFirstPaint(t *testing.T) {
	red := color.RGBA{255, 0, 0, 255}
	src := "data:image/png;base64," + base64.StdEncoding.EncodeToString(solidPNG(t, red))
	for _, mode := range []string{"compositor", "renderer"} {
		t.Run(mode, func(t *testing.T) {
			_, p := newTestPage(t)
			p.SetViewport(100, 80)
			loadHTML(t, p, `<!doctype html><body style="margin:0"><iframe id=f style="border:0;width:80px;height:60px" srcdoc="<body style='margin:0'>"></iframe>`)
			changed := make(chan struct{}, 1)
			onChange := func() { changed <- struct{}{} }
			var paint func() *image.RGBA
			if mode == "compositor" {
				cp := p.NewCompositor(onChange)
				w := newTestWindow(t)
				paint = func() *image.RGBA {
					f, err := cp.Frame(CompositeOptions{Scale: 1})
					if err != nil {
						t.Fatal(err)
					}
					w.apply(f)
					return w.compose(0, 0)
				}
			} else {
				r := p.NewRenderer(onChange)
				paint = func() *image.RGBA {
					f, err := r.Render(RenderOptions{Scale: 1})
					if err != nil {
						t.Fatal(err)
					}
					return f.Image
				}
			}
			paint()
			eval(t, p, `f.contentDocument.body.innerHTML = '<img style="display:block" src="`+src+`"><div style="height:20px;background:url(`+src+`)"></div>'`)
			paint()
			waitChange(t, changed)
			img := paint()
			for _, pt := range []image.Point{{4, 4}, {20, 16}} {
				if got := img.RGBAAt(pt.X, pt.Y); got != red {
					t.Errorf("frame at %v: got %v, want red", pt, got)
				}
			}
		})
	}
}

// TestIframeScreenshot checks that screenshots paint frame documents in
// their iframes' content boxes, transparent where the document has no
// background, with Chrome's default frame border, and that a frame's
// viewport is its iframe's laid-out content box.
func TestIframeScreenshot(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/":
			io.WriteString(w, `<!DOCTYPE html><body style="margin:0;background:#ffd">
<iframe id=a style="margin:5px" src="/a"></iframe><iframe id=b style="margin:5px;width:200px;height:100px" srcdoc="<body style='background:#cfc'>"></iframe>
<div style="width:400px"><iframe id=c style="width:100%;height:80px;border:0" srcdoc="<body style='margin:0'><div style='height:10px;background:blue'></div>"></iframe></div>`)
		case "/a":
			io.WriteString(w, `<!DOCTYPE html><body style="margin:0"><div style="width:50px;height:20px;background:red"></div>`)
		}
	}))
	defer srv.Close()
	if err := p.Navigate(ctx, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `[0, 1, 2].map(i => frames[i].innerWidth + 'x' + frames[i].innerHeight).join()`); got != "300x150,200x100,400x80" {
		t.Errorf("frame viewports: %s", got)
	}
	// the bottom margin edge of the inline iframes sits on the baseline,
	// with the strut's descent below it
	if got := eval(t, p, `String(document.getElementById('c').getBoundingClientRect().y)`); got != "168" {
		t.Errorf("#c top: %s, want 168", got)
	}

	img, err := p.ScreenshotImage(ctx, ScreenshotOptions{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	near := func(c color.RGBA, want color.RGBA) bool {
		d := func(a, b uint8) int { return max(int(a)-int(b), int(b)-int(a)) }
		return d(c.R, want.R) <= 2 && d(c.G, want.G) <= 2 && d(c.B, want.B) <= 2
	}
	for _, tc := range []struct {
		what string
		x, y int
		want color.RGBA
	}{
		{"#a content", 10, 10, color.RGBA{255, 0, 0, 255}},
		{"#a transparent", 150, 100, color.RGBA{255, 255, 221, 255}},
		{"#a top border", 150, 5, color.RGBA{154, 154, 154, 255}},
		{"#a left border", 6, 80, color.RGBA{154, 154, 154, 255}},
		{"#a bottom border", 150, 158, color.RGBA{238, 238, 238, 255}},
		{"#a right border", 308, 80, color.RGBA{238, 238, 238, 255}},
		{"#b background", 400, 100, color.RGBA{204, 255, 204, 255}},
		{"#c content", 200, 172, color.RGBA{0, 0, 255, 255}},
		{"#c transparent", 200, 200, color.RGBA{255, 255, 221, 255}},
	} {
		if got := img.RGBAAt(tc.x, tc.y); !near(got, tc.want) {
			t.Errorf("%s at (%d,%d): %v, want %v", tc.what, tc.x, tc.y, got, tc.want)
		}
	}
}
