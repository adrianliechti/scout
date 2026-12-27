package browser

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"sync/atomic"
	"testing"
)

// quarteredPNG has a red upper left quarter, and is blue elsewhere.
func quarteredPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			c := color.RGBA{0, 0, 255, 255}
			if x < w/2 && y < h/2 {
				c = color.RGBA{255, 0, 0, 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// An image that is opened by itself shows, centered, from the response of
// the navigation: whatever that one's policy lets a document load, and with
// no other request.
func TestImageNavigation(t *testing.T) {
	small := quarteredPNG(t, 80, 40)
	for _, load := range []bool{false, true} {
		var requests atomic.Int32
		b := New(Options{LoadImages: load, Transport: siteFunc(func(r *http.Request) *http.Response {
			requests.Add(1)
			return siteResponse(r, 200, "image/png", small, "Content-Security-Policy", "default-src 'none'; sandbox")
		})})
		defer b.Close()
		p := b.NewPage()
		p.SetViewport(400, 300)
		openSite(t, p, "https://images.test/files/a%20cat.png?size=2#top")
		shot, err := p.ScreenshotImage(t.Context(), ScreenshotOptions{})
		if err != nil {
			t.Fatal(err)
		}
		for pt, want := range map[[2]int]color.RGBA{
			{10, 10}:   {14, 14, 14, 255},
			{170, 140}: {255, 0, 0, 255},
			{230, 160}: {0, 0, 255, 255},
			{170, 175}: {14, 14, 14, 255},
		} {
			if got := shot.RGBAAt(pt[0], pt[1]); got != want {
				t.Errorf("LoadImages %v, at %v: %v, want %v", load, pt, got, want)
			}
		}
		if n := requests.Load(); n != 1 {
			t.Errorf("LoadImages %v: %d requests, want 1", load, n)
		}
		if got := p.Title(); got != "a cat.png (80×40)" {
			t.Errorf("title = %q", got)
		}
	}
}

func TestImageDocuments(t *testing.T) {
	small := quarteredPNG(t, 80, 40)
	b := New(Options{LoadImages: true, Transport: siteFunc(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/frame":
			return siteResponse(r, 200, "text/html", []byte("<title>HTML</title><iframe src=/big.png></iframe>"))
		case "/big.png":
			return siteResponse(r, 200, "image/png", quarteredPNG(t, 1600, 400))
		case "/named":
			return siteResponse(r, 200, "image/png", small, "Content-Disposition", `inline; filename="photo.png"`)
		case "/missing.png":
			return siteResponse(r, 404, "image/png", small)
		case "/broken.png":
			return siteResponse(r, 200, "image/png", []byte("<script>document.title='bad'</script>"))
		case "/drawing.svg":
			return siteResponse(r, 200, "image/svg+xml", []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`))
		}
		return siteResponse(r, 200, "", small)
	})})
	defer b.Close()
	p := b.NewPage()
	defer p.Close()
	const doc = `[document.contentType, document.title, document.images[0].complete, document.images[0].naturalWidth, document.images[0].width].join()`
	for _, tc := range []struct{ path, expr, want string }{
		{"/named", doc, "image/png,photo.png (80×40),true,80,80"},
		{"/missing.png", doc, "image/png,missing.png (80×40),true,80,80"},
		{"/sniffed", doc, "image/png,sniffed (80×40),true,80,80"},
		{"/broken.png", `[document.title, document.images.length, document.scripts.length, document.images[0].naturalWidth].join()`, "broken.png,1,0,0"},
		{"/drawing.svg", `document.documentElement.localName`, "svg"},
		// as in Chrome, a frame scrolls to show the rest of an image
		{"/frame", `[document.title, frames[0].document.contentType, frames[0].document.images[0].width].join()`, "HTML,image/png,1600"},
	} {
		openSite(t, p, "https://images.test"+tc.path)
		if got := eval(t, p, tc.expr); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.path, got, tc.want)
		}
	}

	openSite(t, p, "https://images.test/frame")
	if got := evalAsync(t, p, `const u = URL.createObjectURL(await (await fetch('/named')).blob()), f = document.createElement('iframe');
		f.src = u;
		await new Promise(resolve => { f.onload = resolve; document.body.append(f) });
		URL.revokeObjectURL(u);
		[f.contentDocument.contentType, f.contentDocument.title, f.contentDocument.images[0].naturalWidth].join()`); got != "image/png,(80×40),80" {
		t.Errorf("blob: %s", got)
	}
}

// A large image fits the viewport, until a click shows its actual size with
// the clicked point in the middle.
func TestImageZoom(t *testing.T) {
	big := quarteredPNG(t, 1600, 800)
	b := New(Options{LoadImages: true, Transport: siteFunc(func(r *http.Request) *http.Response {
		return siteResponse(r, 200, "image/png", big, "Content-Security-Policy", "default-src 'none'")
	})})
	defer b.Close()
	p := b.NewPage()
	defer p.Close()
	p.SetViewport(400, 300)
	openSite(t, p, "https://images.test/big.png")
	m := &testMouse{t: t, p: p}
	click := func(x, y float64) {
		m.event("mouseMoved", x, y, MouseInit{Button: -1})
		m.event("mousePressed", x, y, MouseInit{Buttons: 1, ClickCount: 1})
		m.event("mouseReleased", x, y, MouseInit{ClickCount: 1})
	}
	const state = `(() => { const i = document.images[0], r = i.getBoundingClientRect();
		return [r.x, r.y, r.width, r.height, scrollX, scrollY, getComputedStyle(i).cursor].join() })()`
	check := func(what, want string) {
		t.Helper()
		if got := eval(t, p, state); got != want {
			t.Errorf("%s: %s, want %s", what, got, want)
		}
	}
	check("opened", "0,50,400,200,0,0,zoom-in")
	click(300, 100) // three quarters across, a quarter down
	check("clicked", "-1000,-50,1600,800,1000,50,zoom-out")
	click(10, 10)
	check("clicked again", "0,50,400,200,0,0,zoom-in")
	p.SetViewport(2000, 1000)
	waitEval(t, p, `getComputedStyle(document.images[0]).cursor`, "auto")
	check("resized", "200,100,1600,800,0,0,auto")
	click(300, 200)
	check("fits already", "200,100,1600,800,0,0,auto")
}
