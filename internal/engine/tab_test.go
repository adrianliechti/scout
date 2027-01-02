package engine

import (
	"encoding/json/v2"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/devtools"
	"github.com/adrianliechti/scout/internal/providers/search"
	"github.com/adrianliechti/scout/layout"
)

func TestResolveInput(t *testing.T) {
	for in, want := range map[string]string{
		"https://go.dev/doc": "https://go.dev/doc",
		"example.com":        "https://example.com",
		"example.com/a?b=c":  "https://example.com/a?b=c",
		"localhost:8080/x":   "http://localhost:8080/x",
		"127.0.0.1":          "http://127.0.0.1",
		"about:blank":        "about:blank",
		"  go.dev  ":         "https://go.dev",
		"giant panda":        "https://html.duckduckgo.com/html/?q=giant+panda",
		"scout://history":    historyURL,
		"Scout://History/":   historyURL,
		"golang":             "https://html.duckduckgo.com/html/?q=golang",
		"":                   "",
	} {
		if got := resolveInput(in, search.DuckDuckGo); got != want {
			t.Errorf("resolveInput(%q) = %q, want %q", in, got, want)
		}
	}
	if got, want := resolveInput("giant panda", search.Google), "https://www.google.com/search?q=giant+panda"; got != want {
		t.Errorf("searched with %q, want %q", got, want)
	}
}

type searchView struct {
	*testView
	provider atomic.Pointer[search.Provider]
}

func (v *searchView) SearchProvider() search.Provider { return *v.provider.Load() }

// A start page follows the current provider, including when revisited.
func TestTabSearchProvider(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	v := &searchView{testView: newTestView()}
	v.provider.Store(&search.Google)
	tab := NewTab(b, v, browser.Window{}, 400, 300, 1, false, "")
	defer tab.Close()
	form := func(want string) {
		t.Helper()
		var got string
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			tab.do(func(c *browser.Context) {
				if v, err := c.Evaluate("document.forms.length ? document.forms[0].action + ' ' + document.forms[0].q.placeholder : ''"); err == nil {
					got = v.String()
				}
			})
			if got == want && tab.Location().URL == "" {
				return
			}
		}
		t.Fatalf("the start page's form is %q, want %q", got, want)
	}
	form("https://www.google.com/search Search Google")
	v.provider.Store(&search.DuckDuckGo)
	tab.Home()
	form("https://html.duckduckgo.com/html/ Search DuckDuckGo")
	v.waitFor(t, "the history", func() bool { return v.loc.CanGoBack })
	if back := tab.SessionHistory(false); len(back) != 1 || back[0].Title != "Start Page" || back[0].URL != "" {
		t.Errorf("back: %+v", back)
	}
	tab.Back()
	v.waitFor(t, "back to the first start page", func() bool { return v.loc.CanGoForward && !v.loc.Loading })
	form("https://html.duckduckgo.com/html/ Search DuckDuckGo")
}

// testView records what a Tab shows.
type testView struct {
	mu         sync.Mutex
	opened     []browser.WindowOpenEvent
	frames     []shown
	loc        Location
	ch         chan struct{}
	devtools   []string // the inspector's messages
	highlights []*devtools.Highlight
	modes      []bool
}

type shown struct {
	f browser.CompositorFrame
	s ScrollState
}

func newTestView() *testView { return &testView{ch: make(chan struct{}, 1)} }

type brokenView struct{ *testView }

func (*brokenView) ShowFrame(browser.CompositorFrame, ScrollState) { panic("frame failed") }

func TestTabStopDuringNavigation(t *testing.T) {
	started, stopped, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/held" {
			http.NotFound(w, r)
			return
		}
		close(started)
		select {
		case <-r.Context().Done():
			close(stopped)
		case <-release:
		}
	}))
	defer srv.Close()
	b := browser.New(browser.Options{})
	defer b.Close()
	v := newTestView()
	tab := NewTab(b, v, browser.Window{}, 400, 300, 1, false, dataURL("<title>old</title><script>window.stop=()=>{}</script>"))
	defer tab.Close()
	defer close(release)
	v.waitFor(t, "old page", func() bool { return v.loc.Title == "old" && !v.loc.Loading })
	tab.Navigate(srv.URL + "/held")
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("no navigation")
	}
	v.waitFor(t, "loading indicator", func() bool { return v.loc.Loading })
	tab.Stop()
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("Stop did not reach the network")
	}
	v.waitFor(t, "stopped", func() bool { return !v.loc.Loading && v.loc.Title == "old" })
	tab.Navigate(dataURL("<title>next</title>"))
	v.waitFor(t, "next page", func() bool { return v.loc.Title == "next" && !v.loc.Loading })
}

func TestTabFailureIsIsolated(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	good := newTestView()
	other := NewTab(b, good, browser.Window{}, 400, 250, 1, false, "about:blank")
	defer other.Close()
	bad := NewTab(b, &brokenView{newTestView()}, browser.Window{}, 400, 250, 1, false, "about:blank")
	defer bad.Close()
	select {
	case <-bad.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("window wasn't notified of the failed tab")
	}
	bad.Close()
	if !bad.page.Closed() {
		t.Fatal("page still open")
	}
	other.Navigate("data:text/html,<title>alive</title>")
	good.waitFor(t, "navigation in other tab", func() bool { return good.loc.Title == "alive" })
}

func (v *testView) ShowFrame(f browser.CompositorFrame, s ScrollState) {
	v.mu.Lock()
	f.Tiles, f.Contents = nil, nil // (the Tab's images: valid during the call)
	v.frames = append(v.frames, shown{f, s})
	v.mu.Unlock()
	v.poke()
}

func (v *testView) ShowLocation(loc Location) {
	v.mu.Lock()
	v.loc = loc
	v.mu.Unlock()
	v.poke()
}

func (v *testView) poke() {
	select {
	case v.ch <- struct{}{}:
	default:
	}
}

func (v *testView) OpenTab(w browser.WindowOpenEvent) {
	v.mu.Lock()
	v.opened = append(v.opened, w)
	v.mu.Unlock()
	v.poke()
}

func (v *testView) ShowHover(cursor, link string)                 {}
func (v *testView) ShowContextMenu(m ContextMenu)                 {}
func (v *testView) SetClipboard(item browser.ClipboardItem) error { return nil }

func (v *testView) DevToolsMessages(messages []byte) {
	var batch []any
	if json.Unmarshal(messages, &batch) != nil {
		panic("not a JSON array: " + string(messages))
	}
	v.mu.Lock()
	v.devtools = append(v.devtools, string(messages))
	v.mu.Unlock()
	v.poke()
}

func (v *testView) ShowHighlight(h *devtools.Highlight) {
	v.mu.Lock()
	v.highlights = append(v.highlights, h)
	v.mu.Unlock()
	v.poke()
}

func (v *testView) ShowInspectMode(on bool) {
	v.mu.Lock()
	v.modes = append(v.modes, on)
	v.mu.Unlock()
	v.poke()
}

// waitFor waits until ok holds for the view.
func (v *testView) waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		v.mu.Lock()
		done := ok()
		v.mu.Unlock()
		if done {
			return
		}
		select {
		case <-v.ch:
		case <-time.After(20 * time.Millisecond):
		case <-deadline:
			t.Fatalf("waiting for %s", what)
		}
	}
}

// TestTabDevTools connects the web inspector to a tab: it has the page's
// console from the start, highlights elements, and its element picker
// takes a click from the page.
func TestTabDevTools(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	v := newTestView()
	page := `<!doctype html><title>Inspect</title><body style="margin:0">
		<div id="box" style="height:100px" onclick="console.log('clicked')">box</div>
		<script>console.log('early', 1)</script>`
	tab := NewTab(b, v, browser.Window{}, 400, 300, 1, false, dataURL(page))
	defer tab.Close()
	v.wait(t, "the page", func(s shown) bool { return s.f.Height > 0 })

	tab.DevToolsConnect()
	tab.DevToolsSend(`{"id":1,"method":"Inspector.enable"}`)
	has := func(s string) func() bool {
		return func() bool { return strings.Contains(strings.Join(v.devtools, "\n"), s) }
	}
	v.waitFor(t, "the console's history", has(`"text":"early 1"`))
	tab.DevToolsSend(`{"id":2,"method":"DOM.getDocument"}`)
	v.waitFor(t, "the document", has(`"id":2,"result":{"root"`))

	// the picker: the mouse highlights, a click picks (not clicking the page)
	tab.DevToolsSend(`{"id":3,"method":"DOM.setInspectMode","params":{"enabled":true}}`)
	v.waitFor(t, "the picker on", func() bool { return len(v.modes) == 1 && v.modes[0] })
	tab.MouseMove(50, 50, 0)
	v.waitFor(t, "a highlight", func() bool {
		return len(v.highlights) > 0 && v.highlights[len(v.highlights)-1] != nil &&
			strings.HasPrefix(v.highlights[len(v.highlights)-1].Label, "div#box  400 × 100")
	})
	tab.MouseDown(50, 50, 0, 1, 0)
	tab.MouseUp(50, 50, 0, 1, 0)
	v.waitFor(t, "the element picked", has(`"method":"DOM.inspect"`))
	v.waitFor(t, "the picker off", func() bool { return len(v.modes) == 2 && !v.modes[1] })
	v.mu.Lock()
	clicked := has(`"text":"clicked"`)()
	v.mu.Unlock()
	if clicked {
		t.Error("the page got the picker's click")
	}
	// a click now goes to the page
	tab.MouseDown(50, 50, 0, 1, 0)
	tab.MouseUp(50, 50, 0, 1, 0)
	v.waitFor(t, "the page's click", has(`"text":"clicked"`))

	// Escape turns the picker off
	tab.DevToolsSend(`{"id":4,"method":"DOM.setInspectMode","params":{"enabled":true}}`)
	v.waitFor(t, "the picker on again", func() bool { return len(v.modes) == 3 })
	k := browser.KeyInit{Key: "Escape", Code: "Escape", KeyCode: 27}
	tab.Key(true, k)
	v.waitFor(t, "the picker off again", func() bool { return len(v.modes) == 4 && !v.modes[3] })

	tab.DevToolsDisconnect()
}

// wait waits for a frame for which ok holds.
func (v *testView) wait(t *testing.T, what string, ok func(shown) bool) shown {
	t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		v.mu.Lock()
		for _, f := range v.frames {
			if ok(f) {
				v.mu.Unlock()
				return f
			}
		}
		v.frames = v.frames[:0]
		v.mu.Unlock()
		select {
		case <-v.ch:
		case <-deadline:
			t.Fatalf("no frame: %s", what)
		}
	}
}

// waitScrolled waits until the page is scrolled to y. (No frame may show
// that: the window is there already, and off the event loop or ahead of the
// scrolling what it needs there was painted.)
func waitScrolled(t *testing.T, tab *Tab, y float64) {
	t.Helper()
	var at float64
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if tab.do(func(c *browser.Context) { _, at = c.ViewportScroll() }) && at == y {
			return
		}
	}
	t.Fatalf("the page is at %v, not at %v", at, y)
}

// TestTabScrolling checks the handshake of the window's scrolling with the
// page's: the window's isn't the page's own, a key's is, smoothly.
func TestTabScrolling(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	var page strings.Builder
	page.WriteString("<!doctype html><title>Tall</title><body style='margin:0'>")
	for i := range 100 {
		fmt.Fprintf(&page, "<p style='height:40px;margin:0'>Line %d</p>", i)
	}
	v := newTestView()
	tab := NewTab(b, v, browser.Window{}, 400, 300, 1, false, dataURL(page.String()))
	defer tab.Close()

	v.wait(t, "the page", func(s shown) bool { return s.f.Height >= 4000 })

	tab.ScrollTo(0, 500, 0, 1)
	waitScrolled(t, tab, 500)

	// (the first frame that says that the page scrolled: the window's
	// scrolling isn't taken for the page's)
	k := browser.KeyInit{Key: "PageDown", Code: "PageDown", KeyCode: 34}
	tab.Key(true, k)
	tab.Key(false, k)
	s := v.wait(t, "scrolled by a key", func(s shown) bool { return s.s.PageScrolled })
	if want := 500 + math.Floor(300*0.875); s.s.Y != want || !s.s.Smooth || s.s.UserSeq != 1 {
		t.Errorf("Page Down: %+v, want the page at %v, smoothly", s.s, want)
	}

	// (its load may end after its first frames)
	loc := func() Location {
		v.mu.Lock()
		defer v.mu.Unlock()
		return v.loc
	}
	for range 200 {
		if !loc().Loading {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if loc := loc(); loc.Title != "Tall" || loc.Loading {
		t.Errorf("location %+v", loc)
	}
}

// TestTabGlide scrolls a page with keys while the window still animates the
// scrolling of the one before: each goes on from where that ends.
func TestTabGlide(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	v := newTestView()
	tab := NewTab(b, v, browser.Window{}, 400, 300, 1, false, dataURL("<!doctype html><body style='margin:0;height:4000px'>"))
	defer tab.Close()
	v.wait(t, "the page", func(s shown) bool { return s.f.Height >= 4000 })
	const step = 262 // (of Page Down)
	key := func(name string, want float64, seq uint64) {
		t.Helper()
		k := browser.KeyInit{Key: name, Code: name}
		v.mu.Lock()
		v.frames = v.frames[:0]
		v.mu.Unlock()
		tab.Key(true, k)
		tab.Key(false, k)
		s := v.wait(t, name, func(s shown) bool { return s.s.PageScrolled })
		if s.s.Y != want || !s.s.Smooth || s.s.UserSeq != seq {
			t.Errorf("%s: %+v, want the page at %v, smoothly, after %d", name, s.s, want, seq)
		}
	}
	key("PageDown", step, 0)
	tab.Glide(0, 30, 0)
	waitScrolled(t, tab, 30)
	key("PageDown", 2*step, 0)
	tab.Glide(0, 100, 0)
	waitScrolled(t, tab, 100)
	key("PageUp", step, 0)
	tab.Glide(0, 120, 0)
	waitScrolled(t, tab, 120)
	key("Home", 0, 0)
	tab.Glide(0, 50, 0)
	tab.Glide(0, 0, 0)
	waitScrolled(t, tab, 0)
	key("End", 3700, 0)
	tab.Glide(0, 200, 0)
	waitScrolled(t, tab, 200)
	// The user scrolls: the next key goes on from there.
	tab.ScrollTo(0, 500, 0, 1)
	waitScrolled(t, tab, 500)
	key("PageDown", 500+step, 1)
}

// TestTabZoom zooms a page to 200%, as the window does: its resize
// listeners find the viewport halved and devicePixelRatio doubled.
func TestTabZoom(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	v := newTestView()
	page := `<!doctype html><title>Zoom</title><script>
		addEventListener('resize', () => document.title = innerWidth + ' ' + devicePixelRatio)</script>`
	tab := NewTab(b, v, browser.Window{}, 400, 300, 2, false, dataURL(page))
	defer tab.Close()
	v.waitFor(t, "the page", func() bool { return v.loc.Title == "Zoom" })
	tab.Resize(200, 150, 4)
	v.waitFor(t, "the zoomed page", func() bool { return v.loc.Title != "Zoom" })
	v.mu.Lock()
	title := v.loc.Title
	v.mu.Unlock()
	if title != "200 4" {
		t.Errorf("resize listener found %q, want innerWidth 200, devicePixelRatio 4", title)
	}
}

// TestTabMagnify renders a page that a pinch magnifies at the scale the
// window asks for, which the page's devicePixelRatio does not follow, and
// at the page's own scale again when the pinch ends.
func TestTabMagnify(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	v := newTestView()
	tab := NewTab(b, v, browser.Window{}, 400, 300, 2, false, dataURL("<!doctype html><title>Pinch</title><p>Hello"))
	defer tab.Close()
	v.wait(t, "the page", func(s shown) bool { return s.f.Scale == 2 })

	tab.SetVisualViewport(layout.Rect{X: 100, Y: 50, W: 160, H: 120})
	tab.Magnify(5)
	v.wait(t, "the magnified page", func(s shown) bool { return s.f.Reset && s.f.Scale == 5 })
	var ratio string
	tab.do(func(c *browser.Context) {
		if r, err := c.Evaluate("devicePixelRatio"); err == nil {
			ratio = r.String()
		}
	})
	if ratio != "2" {
		t.Errorf("devicePixelRatio %q while magnified, want 2", ratio)
	}

	tab.SetVisualViewport(layout.Rect{})
	tab.Magnify(0)
	v.wait(t, "the page at its own scale", func(s shown) bool { return s.f.Reset && s.f.Scale == 2 })
}

// TestTabScrollAnchoring loads something above what the user sees: the
// window scrolls along, also when it scrolled on since the frame.
func TestTabScrollAnchoring(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	v := newTestView()
	tab := NewTab(b, v, browser.Window{}, 400, 300, 1, false, dataURL(`<!doctype html><body style="margin:0">
		<div id="ad"></div>`+strings.Repeat("<p style='height:40px;margin:0'>Line</p>", 100)))
	defer tab.Close()
	v.wait(t, "the page", func(s shown) bool { return s.f.Height == 4000 })
	grow := func(h int) {
		tab.do(func(c *browser.Context) { _, _ = c.Evaluate(fmt.Sprintf("ad.style.height = '%dpx'", h)) })
	}
	tab.ScrollTo(0, 500, 0, 1)
	waitScrolled(t, tab, 500)
	grow(100)
	s := v.wait(t, "the ad", func(s shown) bool { return s.f.Height == 4100 })
	if s.s.Y != 600 || s.s.Shift != 100 || !s.s.PageScrolled || s.s.UserSeq != 1 {
		t.Errorf("content above grew by 100: %+v", s.s)
	}
	// the window scrolled by 50 before it got that frame
	tab.ScrollTo(0, 550, 0, 2)
	waitScrolled(t, tab, 650)
	tab.do(func(c *browser.Context) { _, _ = c.Evaluate("document.body.style.background = 'red'") }) // (for a frame)
	s = v.wait(t, "the next scroll", func(s shown) bool { return s.s.UserSeq == 2 && (s.s.PageScrolled || s.f.ScrollY == 650) })
	if s.s.Y != 650 || s.s.PageScrolled {
		t.Errorf("scrolled by 50 from before: %+v", s.s)
	}
	// the page grew and the window scrolled by 50 before the same frame:
	// the window learns where that is, at 800 instead of 700
	tab.do(func(c *browser.Context) {
		_, _ = c.Evaluate("ad.style.height = '200px'; ad.offsetHeight")
		tab.ScrollTo(0, 700, 100, 3)
	})
	s = v.wait(t, "both", func(s shown) bool { return s.f.Height == 4200 })
	if s.s.Y != 800 || s.s.Shift != 200 || !s.s.PageScrolled || s.s.UserSeq != 3 {
		t.Errorf("content above grew by 100 as the window scrolled: %+v", s.s)
	}
}

type hoverView struct {
	*testView
	hover chan string
}

func (v *hoverView) ShowHover(cursor, link string) { v.hover <- cursor + " " + link }

// The pointer can be over the same link in both windows. Each needs its
// own cursor and link preview.
func TestTabMovedHover(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	v := &hoverView{newTestView(), make(chan string, 2)}
	tab := NewTab(b, v, browser.Window{}, 400, 300, 1, false, dataURL(
		`<!doctype html><body style="margin:0"><a href="https://example.org/link" style="display:block;height:100px">Link</a>`))
	defer tab.Close()
	v.wait(t, "the page", func(s shown) bool { return s.f.Height > 0 })
	for i := range 2 {
		if i == 1 {
			tab.Moved()
		}
		tab.MouseMove(20, 20, 0)
		select {
		case got := <-v.hover:
			if got != "pointer https://example.org/link" {
				t.Errorf("window %d got %q", i+1, got)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no hover in window %d", i+1)
		}
	}
}

// TestTabMoved shows a scrolled page in another window: it gets a whole
// frame that places it where the page is, and scrolls it from there.
func TestTabMoved(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	v := newTestView()
	tab := NewTab(b, v, browser.Window{}, 400, 300, 1, false, dataURL(`<!doctype html><title>Tall</title><body style="margin:0">
		<div id="ad"></div>`+strings.Repeat("<p style='height:40px;margin:0'>Line</p>", 100)))
	defer tab.Close()
	v.wait(t, "the page", func(s shown) bool { return s.f.Height == 4000 })
	tab.ScrollTo(0, 500, 0, 6)
	waitScrolled(t, tab, 500)
	tab.do(func(c *browser.Context) { _, _ = c.Evaluate("ad.style.height = '100px'") })
	v.wait(t, "the page to shift", func(s shown) bool { return s.s.Shift == 100 })
	v.waitFor(t, "the location", func() bool { return v.loc.Title == "Tall" && !v.loc.Loading })

	forget := func() {
		v.mu.Lock()
		v.loc = Location{}
		v.mu.Unlock()
	}
	forget()
	tab.Moved()
	s := v.wait(t, "a whole frame", func(s shown) bool { return s.f.Reset })
	if !s.s.PageScrolled || s.s.Smooth || s.s.Y != 600 || s.s.Shift != 100 || s.s.UserSeq != 0 {
		t.Errorf("the first frame of the other window: %+v", s.s)
	}
	v.waitFor(t, "the location again", func() bool { return v.loc.Title == "Tall" })
	tab.ScrollTo(0, 700, 100, 1)
	waitScrolled(t, tab, 700)

	// The window before scrolled the page, which doesn't know yet.
	tab.do(func(*browser.Context) {
		tab.ScrollTo(0, 900, 100, 2)
		tab.Moved()
	})
	s = v.wait(t, "a whole frame again", func(s shown) bool { return s.f.Reset })
	if s.s.Y != 900 {
		s = v.wait(t, "where the page is", func(s shown) bool { return s.s.Y == 900 })
	}
	if !s.s.PageScrolled || s.s.UserSeq != 0 {
		t.Errorf("moved as it scrolled: %+v", s.s)
	}
}

// TestTabScrollBusy scrolls a page that keeps its event loop busy: frames
// painted off the loop, which don't know yet that the page followed, don't
// take the window back to where it was.
func TestTabScrollBusy(t *testing.T) {
	tab := &Tab{userSeq: 1, expect: [2]float64{0, 500}}
	if s := tab.scrollState(&browser.CompositorFrame{OffLoop: true}); s.PageScrolled {
		t.Errorf("a frame from before the page scrolled: %+v", s)
	}
	if s := tab.scrollState(&browser.CompositorFrame{ScrollY: 500}); s.PageScrolled {
		t.Errorf("the frame after it: %+v", s)
	}
	// Another window takes the page over: a frame off the loop places it,
	// and so does the next one on the loop.
	tab.moved = true
	for i, want := range []bool{false, true, true, false} {
		f := browser.CompositorFrame{ScrollY: 500, OffLoop: i < 2, Reset: i == 1}
		if s := tab.scrollState(&f); s.PageScrolled != want {
			t.Errorf("frame %d in another window: %+v", i, s)
		}
	}

	b := browser.New(browser.Options{})
	defer b.Close()
	v := newTestView()
	tab = NewTab(b, v, browser.Window{}, 400, 300, 1, false, dataURL(`<!doctype html><body style="margin:0">`+
		strings.Repeat("<p style='height:40px;margin:0'>Line</p>", 500)+
		`<script>setInterval(() => { const t = performance.now(); while (performance.now() - t < 6); }, 7)</script>`))
	defer tab.Close()
	v.wait(t, "the page", func(s shown) bool { return s.f.Height == 20000 })
	for i := range 100 {
		tab.ScrollTo(0, float64(100+i*120), 0, uint64(i+1))
		time.Sleep(15 * time.Millisecond)
	}
	waitScrolled(t, tab, 100+99*120)
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, f := range v.frames {
		if f.s.PageScrolled {
			t.Errorf("the window's scrolling taken for the page's: %+v", f.s)
		}
	}
}

// A site reloads after dismissing a dialog. The first frame of the
// replacement document must keep the window where the user scrolled.
func TestTabScrollDuringReload(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	v := newTestView()
	page := `<!doctype html><body style="margin:0;height:4000px">
		<button onclick="this.remove(); document.title = 'Closed'">Close</button>`
	tab := NewTab(b, v, browser.Window{}, 400, 300, 1, false, dataURL(page))
	defer tab.Close()
	first := v.wait(t, "the page", func(s shown) bool { return s.f.Height == 4000 })
	tab.MouseDown(10, 10, 0, 1, 0)
	tab.MouseUp(10, 10, 0, 1, 0)
	v.waitFor(t, "the dismissal", func() bool { return v.loc.Title == "Closed" })
	tab.ScrollTo(0, 850, 0, 1)
	waitScrolled(t, tab, 850)
	tab.do(func(c *browser.Context) { _, _ = c.Evaluate("location.reload()") })
	next := v.wait(t, "the first frame of the reload", func(s shown) bool { return s.f.Generation > first.f.Generation })
	if !next.f.Reset || next.f.ScrollY != 850 || next.s.PageScrolled {
		t.Errorf("reload moved the window: reset=%t scroll=%+v", next.f.Reset, next.s)
	}
}

// TestTabClose closes a tab while it renders: the process goes on.
func TestTabClose(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	v := newTestView()
	tab := NewTab(b, v, browser.Window{}, 400, 300, 2, false, "")
	v.wait(t, "the start page", func(s shown) bool { return s.f.Height > 0 })
	tab.MouseMove(100, 100, 0)
	tab.ScrollTo(0, 10, 0, 1)
	tab.Close()
	tab.MouseMove(120, 100, 0)
	tab.Resize(500, 300, 2)
	time.Sleep(time.Second)
}

// TestTabCloseLoading closes tabs while they load, scroll and render pages.
func TestTabCloseLoading(t *testing.T) {
	if testing.Short() {
		t.Skip("loads pages from the network")
	}
	b := browser.New(browser.Options{})
	defer b.Close()
	for _, u := range []string{"https://en.wikipedia.org/wiki/Giant_panda", "https://www.blick.ch", "https://go.dev"} {
		for _, after := range []time.Duration{300 * time.Millisecond, 3 * time.Second} {
			v := newTestView()
			tab := NewTab(b, v, browser.Window{}, 800, 600, 2, false, u)
			time.Sleep(after)
			tab.ScrollTo(0, 400, 0, 1)
			tab.MouseMove(200, 200, 0)
			time.Sleep(50 * time.Millisecond)
			tab.Close()
		}
	}
	time.Sleep(2 * time.Second)
}

// A tab's icon follows the document and is cleared on navigation.
func TestTabIcon(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	v := newTestView()
	page := "<!doctype html><title>Icon</title><link rel=icon href='data:image/x-icon;base64,AAABAAEAAQEAAAEAIAAwAAAAFgAAACgAAAABAAAAAgAAAAEAIAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAP//AAAAAA=='>"
	tab := NewTab(b, v, browser.Window{}, 400, 300, 1, false, dataURL(page))
	defer tab.Close()
	v.waitFor(t, "tab icon", func() bool { return v.loc.Icon != nil && v.loc.Icon.RGBAAt(16, 16).R == 255 })
	tab.Navigate(dataURL("<!doctype html><title>Next</title>"))
	v.waitFor(t, "next tab location without stale icon", func() bool { return v.loc.Title == "Next" && !v.loc.Loading && v.loc.Icon == nil })
	tab.Home()
	v.waitFor(t, "start page icon", func() bool {
		return v.loc.Title == "Scout" && v.loc.Icon != nil && v.loc.Icon.RGBAAt(16, 16).A != 0
	})
}

func TestFullscreenWindow(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	v := newTestView()
	tab := NewTab(b, v, browser.Window{}, 480, 320, 1, false, dataURL(`<title>Ready</title>
	<button style="width:120px;height:80px" onclick="document.documentElement.requestFullscreen()">Size</button>`))
	defer tab.Close()
	v.waitFor(t, "ready", func() bool { return v.loc.Title == "Ready" && !v.loc.Loading })
	tab.Tap(30, 30, func(string) {})
	full := v.wait(t, "fullscreen", func(s shown) bool { return s.f.Fullscreen })
	for _, native := range []bool{true, false} {
		packet, err := EncodeFrame(full.f, full.s, native)
		if err != nil {
			t.Fatal(err)
		}
		var h FrameHeader
		line, _, _ := strings.Cut(string(packet), "\n")
		if err := json.Unmarshal([]byte(line), &h); err != nil || !h.Fullscreen {
			t.Fatalf("native %t: fullscreen=%v, err=%v", native, h.Fullscreen, err)
		}
	}
	tab.ExitFullscreen()
	v.waitFor(t, "exit", func() bool { return len(v.frames) > 0 && !v.frames[len(v.frames)-1].f.Fullscreen })
}

func TestFrameActivity(t *testing.T) {
	var a frameActivity
	start := time.Now()
	a.changed(start, true)
	// An update twice a second previously kept polling at 120 Hz forever.
	for i := 1; i <= 6; i++ {
		now := start.Add(time.Duration(i) * time.Second / 2)
		a.changed(now, false)
		if a.idle(now.Add(time.Second / 60)) {
			t.Fatal("missed the frame after a change")
		}
		if idle := a.idle(now.Add(idleInterval)); idle != (i >= 2) {
			t.Fatalf("idle after blink %d = %v", i, idle)
		}
	}
	// An animation can start while polling slowly.
	now := a.last.Add(idleInterval)
	a.changed(now, false)
	if a.idle(now.Add(500*time.Millisecond)) || !a.idle(now.Add(2*time.Second)) {
		t.Fatal("motion did not hold the full frame rate for a second")
	}
	now = now.Add(3 * time.Second)
	a.changed(now, false)
	if a.idle(now.Add(500 * time.Millisecond)) {
		t.Fatal("first change after idle did not restore the full rate")
	}
	for range 3 {
		now = now.Add(500 * time.Millisecond)
		a.changed(now, false)
	}
	now = now.Add(500 * time.Millisecond)
	a.changed(now, true)
	if a.idle(now.Add(500 * time.Millisecond)) {
		t.Fatal("a requested repaint was mistaken for another blink")
	}
}
