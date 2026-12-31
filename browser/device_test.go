package browser

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func deviceSite(r *http.Request) *http.Response {
	return &http.Response{StatusCode: 200, Status: "200 OK", Request: r, Header: http.Header{"Content-Type": {"text/html"}},
		Body: io.NopCloser(strings.NewReader("<!doctype html><title>Site</title><p>Hello"))}
}

func openSite(t *testing.T, p *Page, url string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, url); err != nil {
		t.Fatal(err)
	}
	if err := p.WaitIdle(ctx, 20*time.Millisecond); err != nil {
		t.Fatal(err)
	}
}

// settled is the string that src's promise settles with.
func settled(t *testing.T, p *Page, src string) string {
	t.Helper()
	eval(t, p, "window.settledWith = undefined; Promise.resolve("+src+").then(v => { settledWith = 'ok ' + v }, e => { settledWith = 'failed ' + e })")
	for range 200 {
		if v, ok := strings.CutPrefix(eval(t, p, "String(window.settledWith)"), "ok "); ok {
			return v
		} else if strings.HasPrefix(v, "failed") {
			return v
		}
		time.Sleep(5 * time.Millisecond)
	}
	return "pending"
}

func TestDevice(t *testing.T) {
	b := New(Options{UserAgent: chromeMacUA, Transport: siteFunc(deviceSite), Device: &Device{Cores: 12, Memory: 24 << 30, PlatformVersion: "26.1.0", Architecture: "arm"}})
	defer b.Close()
	p := b.NewPage()
	defer p.Close()
	openSite(t, p, "https://a.test/")
	got := settled(t, p, `(async () => {
		const h = await navigator.userAgentData.getHighEntropyValues(['platformVersion', 'architecture']);
		return [navigator.hardwareConcurrency, navigator.deviceMemory, h.platformVersion, h.architecture].join();
	})()`)
	if want := "12,32,26.1.0,arm"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestMemoryClass(t *testing.T) {
	for gib, want := range map[float64]int{0.5: 2, 2: 2, 3.8: 4, 8: 8, 11: 8, 16: 16, 18: 16, 24: 32, 36: 32, 128: 32} {
		if got := memoryClass(int64(gib * (1 << 30))); got != want {
			t.Errorf("memoryClass(%v GiB) = %d, want %d", gib, got, want)
		}
	}
}

func TestSetWindow(t *testing.T) {
	b := New(Options{Transport: siteFunc(deviceSite), ViewportWidth: 1000, ViewportHeight: 700})
	defer b.Close()
	p := b.NewPage()
	defer p.Close()
	openSite(t, p, "https://a.test/")
	const read = `[screenX, screenY, outerWidth, outerHeight, screen.width, screen.height, screen.availLeft, screen.availTop,
		screen.availWidth, screen.availHeight, screen.colorDepth, screen.isExtended, screen.orientation.type, screen.orientation.angle,
		matchMedia('(device-width: 1512px)').matches].join()`
	if got, want := eval(t, p, read), "0,25,1000,787,1440,900,0,25,1440,875,24,false,landscape-primary,0,false"; got != want {
		t.Errorf("without a window: %s, want %s", got, want)
	}
	eval(t, p, `window.log = [];
		screen.onchange = () => log.push('screen');
		screen.orientation.addEventListener('change', e => log.push(e.target.type));
		matchMedia('(device-width: 1512px)').onchange = e => log.push(e.matches);
		addEventListener('mousedown', e => log.push(e.screenX + ',' + e.screenY));
		addEventListener('resize', () => log.push('resize')); ''`)
	w := Window{X: 100, Y: 60, Width: 1000, Height: 790, ViewX: 100, ViewY: 150, Zoom: 2,
		Screen: Screen{Width: 1512, Height: 982, AvailLeft: 70, AvailTop: 33, AvailWidth: 1442, AvailHeight: 949, ColorDepth: 30, Extended: true}}
	p.SetWindow(w)
	if got, want := eval(t, p, read), "100,60,1000,790,1512,982,70,33,1442,949,30,true,landscape-primary,0,true"; got != want {
		t.Errorf("in a window: %s, want %s", got, want)
	}
	_ = p.Do(func(c *Context) {
		c.MouseEvent("mousePressed", MouseInit{X: 10, Y: 20, Button: 0, Buttons: 1, ClickCount: 1})
	})
	w.X = 300 // (moved on the same screen: no event)
	p.SetWindow(w)
	w.Screen = Screen{Width: 1080, Height: 1920}
	p.SetWindow(w)
	if got, want := settled(t, p, `new Promise(r => setTimeout(() => r(log.join(' ')), 20))`), "screen true 120,190 screen portrait-primary false"; got != want {
		t.Errorf("events: %s, want %s", got, want)
	}
	if got, want := settled(t, p, `screen.orientation instanceof ScreenOrientation && screen.orientation.lock('any').catch(e => String(e) + screen.orientation)`), "NotSupportedError: screen.orientation.lock() is not available on this device.[object ScreenOrientation]"; got != want {
		t.Errorf("lock: %s", got)
	}
	if prof := p.Profile(); strings.Contains(prof.orientation(), "landscape") || prof.AvailBottom != 0 {
		t.Errorf("profile: %+v", prof)
	}
}

// A site can ask for Chromium hints even when the browser doesn't
// support them. Retrying the sign-in form would send the same request.
func TestScoutProfile(t *testing.T) {
	const ua = "Mozilla/5.0 (Macintosh) AppleWebKit/605.1.15 Scout/1.0.0 Safari/605.1.15 (like Chrome/159.0.0.0)"
	var forms atomic.Int32
	site := func(r *http.Request) *http.Response {
		if r.UserAgent() != ua || r.Header.Get("Sec-CH-UA") != "" || r.Header.Get("Sec-CH-UA-Arch") != "" {
			t.Errorf("%s: headers %v", r.URL, r.Header)
		}
		switch r.URL.Host + r.URL.Path {
		case "video.test/":
			return siteResponse(r, 302, "text/html", nil, "Location", "https://accounts.test/",
				"Set-Cookie", "flow=started; Secure; HttpOnly; SameSite=Lax")
		case "accounts.test/":
			forms.Add(1)
			return siteResponse(r, 200, "text/html", []byte(`<form method=post action=/next>
				<input name=identifier autocomplete=username><button>Next</button></form>`),
				"Accept-CH", "Sec-CH-UA-Arch", "Critical-CH", "Sec-CH-UA-Arch")
		case "accounts.test/next":
			if r.Method != "POST" || r.FormValue("identifier") != "test@example.invalid" || r.Header.Get("Cookie") != "" {
				t.Errorf("unexpected submission to %s", r.URL)
			}
			return siteResponse(r, 303, "text/html", nil, "Location", "https://video.test/done")
		case "video.test/done":
			if r.Method != "GET" || r.Header.Get("Cookie") != "flow=started" {
				t.Errorf("lost session on return: %s %v", r.Method, r.Header)
			}
			return siteResponse(r, 200, "text/html", []byte("<title>Done</title>"))
		}
		return siteResponse(r, 404, "text/plain", nil)
	}
	b := New(Options{Transport: siteFunc(site), UserAgent: ua})
	defer b.Close()
	p := b.NewPage()
	defer p.Close()
	openSite(t, p, "https://video.test/")
	if forms.Load() != 1 || p.Profile().Engine != "scout" {
		t.Fatalf("loaded %d forms with engine %q", forms.Load(), p.Profile().Engine)
	}
	if got := eval(t, p, `[navigator.userAgent, navigator.vendor, typeof navigator.userAgentData].join('|')`); got != ua+"||undefined" {
		t.Errorf("navigator: %q", got)
	}
	eval(t, p, `document.querySelector("input").focus()`)
	if err := p.Do(func(c *Context) {
		c.InsertText("test")
		c.KeyDown(KeyInit{Key: "@", Code: "KeyL", Text: "@", Modifiers: modAlt})
		c.InsertText("example.invalid")
	}); err != nil {
		t.Fatal(err)
	}
	eval(t, p, `document.querySelector("button").click()`)
	waitEval(t, p, "document.title", "Done")
}

// Hints go to the origin that asked for them, and to the others its policy
// names; a navigation starts over when it lacked a critical one.
func TestClientHints(t *testing.T) {
	var mu sync.Mutex
	var log []string
	site := func(r *http.Request) *http.Response {
		line := r.URL.Host + r.URL.Path
		for _, h := range []string{"Sec-Ch-Ua-Arch", "Sec-Ch-Ua-Platform-Version", "Dpr", "Viewport-Width"} {
			if v := r.Header.Get(h); v != "" {
				line += " " + v
			}
		}
		mu.Lock()
		log = append(log, line)
		mu.Unlock()
		res := deviceSite(r)
		switch r.URL.Path {
		case "/":
			res.Header.Set("Accept-CH", "Sec-CH-UA-Arch, dpr, Viewport-Width, Nonsense")
			res.Header.Set("Critical-CH", "Sec-CH-UA-Arch")
			res.Header.Set("Permissions-Policy", `camera=(), ch-dpr=(self "https://b.test"), ch-viewport-width=()`)
			res.Body = io.NopCloser(strings.NewReader(`<script>
				window.done = Promise.allSettled([fetch('/own'), fetch('/away'), fetch('https://b.test/x'), fetch('https://c.test/x')]).then(() => 'done')</script>`))
		case "/away":
			res.StatusCode, res.Status = 302, "302 Found"
			res.Header.Set("Location", "https://b.test/redirected")
		case "/drop":
			res.Header.Set("Accept-CH", "")
		}
		if r.URL.Host != "a.test" {
			res.Header.Set("Access-Control-Allow-Origin", "*")
		}
		return res
	}
	b := New(Options{UserAgent: chromeMacUA, Transport: siteFunc(site), ViewportWidth: 900})
	defer b.Close()
	p := b.NewPage()
	defer p.Close()
	p.SetDeviceScaleFactor(2)
	visit := func(url string, want ...string) {
		t.Helper()
		openSite(t, p, url)
		settled(t, p, "window.done")
		mu.Lock()
		defer mu.Unlock()
		slices.Sort(log[min(2, len(log)):]) // (the fetches, in any order)
		if !slices.Equal(log, want) {
			t.Errorf("%s:\n got %q\nwant %q", url, log, want)
		}
		log = nil
	}
	visit("https://a.test/", "a.test/", `a.test/ "arm" 2 900`,
		`a.test/away "arm" 2`, `a.test/own "arm" 2`, "b.test/redirected 2", "b.test/x 2", "c.test/x")
	visit("https://a.test/later", `a.test/later "arm" 2 900`)
	visit("https://b.test/", "b.test/", `b.test/ "arm" 2 900`,
		`b.test/away "arm" 2`, `b.test/own "arm" 2`, `b.test/redirected "arm" 2`, `b.test/x "arm" 2`, "c.test/x")
	visit("https://a.test/drop", `a.test/drop "arm" 2 900`)
	visit("https://a.test/after", "a.test/after")
}
