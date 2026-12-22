package browser

import (
	"context"
	"image/color"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestImageSetValues checks what is an image-set() and how it computes.
// The results are Chrome's.
func TestImageSetValues(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<div id=d></div>`)
	for v, want := range map[string]string{
		`image-set("a" 1x, 'b' 2x)`:                              `image-set(url("a") 1dppx, url("b") 2dppx)`,
		`-webkit-image-set(url(a) 1x, url(b) 192dpi)`:            `image-set(url("a") 1dppx, url("b") 2dppx)`,
		`image-set(url(a) type("image/avif"), url(b))`:           `image-set(url("a") 1dppx type("image/avif"), url("b") 1dppx)`,
		`image-set(url(a) type('image/png') 2x)`:                 `image-set(url("a") 2dppx type("image/png"))`,
		`image-set(url(a) calc(1x + 1dppx), url(b) calc(-2x))`:   `image-set(url("a") 2dppx, url("b") 0dppx)`,
		`none, image-set(linear-gradient(red, blue) 1x), url(c)`: `none, image-set(linear-gradient(rgb(255, 0, 0), rgb(0, 0, 255)) 1dppx), url("c")`,
		`image-set("a" 0x)`:                                      `image-set(url("a") 0dppx)`,
		`image-set("a" -1x)`:                                     "none",
		`image-set()`:                                            "none",
		`image-set("a",)`:                                        "none",
		`image-set(none 1x)`:                                     "none",
		`image-set(1x "a")`:                                      "none",
		`image-set("a" 1x 2x)`:                                   "none",
		`image-set("a" 10px)`:                                    "none",
		`image-set("a" type(image/png))`:                         "none",
		`image-set(image-set("a" 1x) 1x)`:                        "none",
	} {
		for _, prop := range []string{"backgroundImage", "background"} {
			got := eval(t, p, `d.style = ''; d.style.`+prop+` = `+"`"+v+"`"+`; getComputedStyle(d).backgroundImage.replaceAll('about:blank', '').replace(/url\("[^"]*\//g, 'url("')`)
			if got != want {
				t.Errorf("%s: %s: got %s, want %s", prop, v, got, want)
			}
		}
	}
}

// TestImageSetPainting picks by the display's density and by type, and
// sizes the image by its resolution.
func TestImageSetPainting(t *testing.T) {
	const page = `<!DOCTYPE html><body style="margin:0"><style>
		div { width: 60px; height: 60px; background: no-repeat }
		#a { background-image: image-set("/20x20-a1.png" 1x, "/40x40-a2.png" 2x) }
		#b { background: no-repeat image-set("/20x20-b.jxl" type("image/jxl"), "/20x20-b.png" type("image/png")) }
		#c { background-image: image-set("/60x60-c.png" 3x) }
		#d::before { content: image-set("/30x30-d1.png" 1x, "/60x60-d2.png" 2x) }
	</style><div id=a></div><div id=b></div><div id=c></div><div id=d></div>`
	for _, tc := range []struct {
		dpr      float64
		requests string
	}{
		{1, "20x20-a1.png 20x20-b.png 30x30-d1.png 60x60-c.png"},
		{2, "20x20-b.png 40x40-a2.png 60x60-c.png 60x60-d2.png"},
	} {
		srv := newImageServer(t, page)
		p := srv.open(t, tc.dpr)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		img, err := p.ScreenshotImage(ctx, ScreenshotOptions{Scale: tc.dpr})
		if err != nil {
			t.Fatal(err)
		}
		for i, size := range []int{20, 20, 20, 30} {
			at := func(x, y int) bool {
				s := int(tc.dpr)
				return img.At(x*s, (60*i+y)*s) != color.RGBA{255, 255, 255, 255}
			}
			if !at(1, 1) || !at(size-1, size-1) || at(size+1, 1) || at(1, size+1) {
				t.Errorf("at %gx, image %d isn't %d px large", tc.dpr, i, size)
			}
		}
		srv.mu.Lock()
		var got []string
		for k := range srv.got {
			got = append(got, k)
		}
		srv.mu.Unlock()
		slices.Sort(got)
		if g := strings.Join(got, " "); g != tc.requests {
			t.Errorf("at %gx: requests %s, want %s", tc.dpr, g, tc.requests)
		}
	}
}

// TestDensityChange moves a page to a denser display.
func TestDensityChange(t *testing.T) {
	srv := newImageServer(t, `<!DOCTYPE html><body style="margin:0"><style>
		div { width: 60px; height: 60px; background: no-repeat image-set("/20x20-a1.png" 1x, "/40x40-a2.png" 2x) }
		@media (min-resolution: 2dppx) { div { width: 80px } }
	</style><div id=a></div><img id=i srcset="/20x20-i1.png 1x, /40x40-i2.png 2x">
	<iframe id=f srcdoc="<img srcset='/20x20-f1.png 1x, /40x40-f2.png 2x'>"></iframe>
	<script>window.log = []; matchMedia('(min-resolution: 2dppx)').onchange = e => log.push(e.matches); addEventListener('resize', () => log.push('resize'))</script>`)
	p := srv.open(t, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	state := func() string {
		if _, err := p.ScreenshotImage(ctx, ScreenshotOptions{}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
		return eval(t, p, `[a.offsetWidth, i.currentSrc.split('/').pop(), i.naturalWidth, f.contentDocument.images[0].currentSrc.split('/').pop(), log].join()`)
	}
	if got, want := state(), "60,20x20-i1.png,20,20x20-f1.png,"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	p.SetDeviceScaleFactor(2)
	if got, want := state(), "80,40x40-i2.png,20,40x40-f2.png,true"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if srv.got["40x40-a2.png"] != 1 {
		t.Error("the background's image for the display was not loaded")
	}
}

// TestMediaListenersStay: a MediaQueryList with listeners outlives a
// garbage collection, though the page keeps no reference to it.
func TestMediaListenersStay(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<script>window.log = [];
		const q = '(min-width: 900px)', cb = () => log.push('removed');
		matchMedia(q).onchange = e => log.push('on ' + e.matches);
		matchMedia(q).addEventListener('change', e => log.push('add ' + e.matches));
		matchMedia(q).addEventListener('change', e => log.push('once ' + e.matches), { once: true });
		matchMedia(q).addListener(e => log.push('old ' + e.matches));
		{ const m = matchMedia(q); m.addEventListener('change', cb); m.removeEventListener('change', cb) }
		{ const m = matchMedia(q); m.onchange = cb; m.onchange = null }
	</script>`)
	for i, want := range []string{"on false,add false,once false,old false", "on true,add true,old true"} {
		for range 3 {
			runtime.GC()
			time.Sleep(10 * time.Millisecond)
		}
		p.SetViewport([]int{500, 1200}[i], 500)
		eval(t, p, "document.body.offsetWidth")
		time.Sleep(50 * time.Millisecond)
		if got := eval(t, p, "log.splice(0).join()"); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	_ = p.Do(func(c *Context) {
		if len(c.listening) != 3 {
			t.Errorf("%d lists are kept, want 3", len(c.listening))
		}
	})
}
