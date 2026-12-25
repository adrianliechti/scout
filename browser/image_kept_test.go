package browser

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// siteFunc serves requests in-process.
type siteFunc func(*http.Request) *http.Response

func (f siteFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r), nil }

func siteResponse(r *http.Request, status int, typ string, body []byte, h ...string) *http.Response {
	hdr := http.Header{"Content-Type": {typ}}
	for i := 0; i+1 < len(h); i += 2 {
		hdr.Add(h[i], h[i+1])
	}
	return &http.Response{StatusCode: status, Status: http.StatusText(status), Header: hdr, Request: r,
		Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body))}
}

func solidPNG(t *testing.T, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, c.A
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// waitChange waits for a renderer's onChange.
func waitChange(t *testing.T, ch chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatal("no change reported for loaded images")
	}
}

// An img whose source changes keeps painting its image until the new one
// has loaded, as Chrome does, and paints as broken when the new one fails.
func TestImageKeptWhileNewSourceLoads(t *testing.T) {
	red, blue := color.RGBA{255, 0, 0, 255}, color.RGBA{0, 0, 255, 255}
	redPNG, bluePNG := solidPNG(t, red), solidPNG(t, blue)
	release := make(chan struct{})
	var once sync.Once
	b := New(Options{Transport: siteFunc(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/":
			return siteResponse(r, 200, "text/html", []byte(`<!DOCTYPE html><body style="margin:0;background:white">`+
				`<img id=i src=/red.png style="display:block;width:40px;height:40px">`))
		case "/red.png":
			return siteResponse(r, 200, "image/png", redPNG)
		case "/blue.png":
			<-release
			return siteResponse(r, 200, "image/png", bluePNG)
		}
		return siteResponse(r, 404, "text/plain", nil)
	})})
	t.Cleanup(func() { once.Do(func() { close(release) }); b.Close() })
	p := b.NewPage()
	p.SetViewport(100, 60)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, "http://site.test/"); err != nil {
		t.Fatal(err)
	}
	changed := make(chan struct{}, 1)
	r := p.NewRenderer(func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	at := func() color.RGBA {
		t.Helper()
		f, err := r.Render(RenderOptions{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		return f.Image.RGBAAt(20, 20)
	}
	at()
	waitChange(t, changed)
	if c := at(); c != red {
		t.Fatalf("first image: %v", c)
	}

	eval(t, p, `i.src = '/blue.png'`)
	for range 3 {
		if c := at(); c != red {
			t.Fatalf("while the new source loads: %v, want the old image", c)
		}
	}
	once.Do(func() { close(release) })
	waitChange(t, changed)
	if c := at(); c != blue {
		t.Fatalf("new image: %v", c)
	}

	eval(t, p, `i.src = '/missing.png'`)
	if c := at(); c != blue {
		t.Fatalf("while the missing source loads: %v, want the old image", c)
	}
	deadline := time.Now().Add(10 * time.Second)
	for at() == blue {
		if time.Now().After(deadline) {
			t.Fatal("a failed source still paints the old image")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := eval(t, p, `i.currentSrc`); !strings.HasSuffix(got, "/missing.png") {
		t.Errorf("currentSrc = %q", got)
	}
}

// The images in view are fetched first, and each shows as it arrives: a
// page whose images below the fold are slow paints the one in view all the
// same.
func TestImageLoaderViewportFirst(t *testing.T) {
	green := color.RGBA{0, 160, 0, 255}
	greenPNG := solidPNG(t, green)
	release := make(chan struct{})
	var once sync.Once
	var page strings.Builder
	page.WriteString(`<!DOCTYPE html><body style="margin:0;background:white"><div style="height:4000px;position:relative">`)
	for i := range 2 * imageWorkers {
		fmt.Fprintf(&page, `<img src=/far%d.png style="position:absolute;top:%dpx;width:20px;height:20px">`, i, 2000+30*i)
	}
	page.WriteString(`<img src=/near.png style="position:absolute;top:0;width:40px;height:40px"></div>`)
	b := New(Options{Transport: siteFunc(func(r *http.Request) *http.Response {
		switch {
		case r.URL.Path == "/":
			return siteResponse(r, 200, "text/html", []byte(page.String()))
		case r.URL.Path == "/near.png":
			return siteResponse(r, 200, "image/png", greenPNG)
		case strings.HasPrefix(r.URL.Path, "/far"):
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return siteResponse(r, 200, "image/png", greenPNG)
		}
		return siteResponse(r, 404, "text/plain", nil)
	})})
	t.Cleanup(func() { once.Do(func() { close(release) }); b.Close() })
	p := b.NewPage()
	p.SetViewport(100, 60)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, "http://site.test/"); err != nil {
		t.Fatal(err)
	}
	changed := make(chan struct{}, 1)
	cp := p.NewCompositor(func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	if _, err := cp.Frame(CompositeOptions{Scale: 1}); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(10 * time.Second)
	for {
		select {
		case <-changed:
		case <-deadline:
			t.Fatal("the image in view did not show while the others load")
		}
		if _, err := cp.Frame(CompositeOptions{Scale: 1}); err != nil {
			t.Fatal(err)
		}
		shown := false
		_ = p.Do(func(c *Context) { shown = c.lyState().paintable("http://site.test/near.png") != nil })
		if shown {
			break
		}
	}
}

// A carousel translates a track of slides into view. The element and the
// compositor must agree on which slide is close enough to load.
func TestImageLoaderTransformedSlide(t *testing.T) {
	green := color.RGBA{0, 160, 0, 255}
	body := solidPNG(t, green)
	b := New(Options{LoadImages: true, Transport: siteFunc(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/":
			return siteResponse(r, 200, "text/html", []byte(`<!doctype html><body style="margin:0">
				<div style="width:100px;overflow:hidden">
				  <div style="width:4200px;transform:translate3d(-4000px,0,0)">
				    <img loading=lazy src=/away.png style="position:absolute;width:40px;height:40px">
				    <picture><img loading=lazy src=/here.png style="display:block;margin-left:4000px;width:40px;height:40px"></picture>
				  </div>
				</div>`))
		case "/here.png", "/away.png":
			return siteResponse(r, 200, "image/png", body)
		}
		return siteResponse(r, 404, "text/plain", nil)
	})})
	defer b.Close()
	p := b.NewPage()
	p.SetViewport(100, 60)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, "http://site.test/"); err != nil {
		t.Fatal(err)
	}
	got := await(t, p, `(async () => {
		const [away, here] = document.images;
		await here.decode();
		return [here.naturalWidth, here.getBoundingClientRect().x, away.complete].join(" ");
	})()`)
	if got != "8 0 false" {
		t.Fatalf("unexpected slide sizes or loading state: %s", got)
	}
	var dist float64
	if err := p.Do(func(c *Context) {
		c.missingImages(func(u string, use imageUse) {
			if strings.HasSuffix(u, "/here.png") {
				dist = use.dist
			}
		})
	}); err != nil {
		t.Fatal(err)
	}
	if dist != 0 {
		t.Fatalf("visible slide is %gpx from the viewport", dist)
	}

	changed := make(chan struct{}, 1)
	cp := p.NewCompositor(func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	w := newTestWindow(t)
	for {
		f, err := cp.Frame(CompositeOptions{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		w.apply(f)
		if w.compose(0, 0).RGBAAt(15, 15) == green {
			break
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal("the visible slide never painted")
		}
	}
}

func TestImageReplacementReleasesLoadDelay(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	png := solidPNG(t, color.RGBA{A: 255})
	site := siteFunc(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/":
			return siteResponse(r, 200, "text/html", []byte(`<!doctype html>
				<img id=a src="/pending.png"><img id=b src="/pending.png">
				<script>
					window.events = [];
					a.removeAttribute("src");
					b.onload = () => events.push("image");
					b.src = "/next.png";
					window.onload = () => events.push("window");
				</script>`))
		case "/pending.png":
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
		return siteResponse(r, 200, "image/png", png)
	})
	p := openStream(t, Options{Transport: site, LoadImages: true, NavigationTimeout: 3 * time.Second}, "https://site.test/")
	if got := eval(t, p, "events.join()"); got != "image,window" {
		t.Fatal(got)
	}
}

func TestImageSharedLoadDelay(t *testing.T) {
	s := newImageServer(t, `<!doctype html>
		<img id=a src="/16x8-slow.png"><img id=b src="/16x8-slow.png">
		<script>
			window.events = [];
			a.removeAttribute("src");
			b.onload = () => events.push("image");
			window.onload = () => events.push("window");
		</script>`)
	p := s.open(t, 1)
	if got := eval(t, p, "events.join()"); got != "image,window" || s.requests("16x8-slow.png") != 1 {
		t.Fatalf("events %q, requests %d", got, s.requests("16x8-slow.png"))
	}
}

func TestImageAdoptedPicture(t *testing.T) {
	s := newImageServer(t, "<!doctype html>")
	p := s.open(t, 1)
	got := evalAsync(t, p, `
		const other = new DOMParser().parseFromString(
			'<picture><source srcset="/16x8.png"><img src="/12x6.png"></picture>', 'text/html');
		const picture = document.adoptNode(other.querySelector('picture'));
		const img = picture.querySelector('img');
		await img.decode();
		[img.naturalWidth, img.isConnected].join()`)
	if got != "16,false" || s.requests("16x8.png") != 1 || s.requests("12x6.png") != 0 {
		t.Fatalf("adopted picture: %s", got)
	}
}
