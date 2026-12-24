package engine

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
)

// recordingView is a testView that records the visits of its tab.
type recordingView struct {
	*testView
	rec *visits
}

type visits struct {
	mu     sync.Mutex
	urls   []string
	titles map[int64]string
	icons  []int64 // the visits given a favicon
}

func (v recordingView) Visit(url, title string) int64 {
	v.rec.mu.Lock()
	defer v.rec.mu.Unlock()
	v.rec.urls = append(v.rec.urls, url)
	id := int64(len(v.rec.urls))
	v.rec.titles[id] = title
	return id
}

func (v recordingView) Favicon(id int64, icon *image.RGBA) {
	v.rec.mu.Lock()
	defer v.rec.mu.Unlock()
	v.rec.icons = append(v.rec.icons, id)
}

func (v recordingView) Retitle(id int64, title string) {
	v.rec.mu.Lock()
	defer v.rec.mu.Unlock()
	v.rec.titles[id] = title
}

func (r *visits) list() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for i, u := range r.urls {
		out = append(out, u+" "+r.titles[int64(i+1)])
	}
	return strings.Join(out, ", ")
}

// TestTabHistory checks the browsing history a tab records (top-level
// navigations to web pages, with their titles, not the tab's own pages,
// failures or frames), the session history the menus of Back and Forward
// list, and the History page's address.
func TestTabHistory(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/late":
			// a title set by a script after the document loaded
			fmt.Fprint(w, `<title>Early</title><script>setTimeout(() => document.title = 'Late', 50)</script>`)
		case "/frame":
			fmt.Fprint(w, `<title>Frame host</title><iframe src="/inner"></iframe>`)
		case "/inner":
			fmt.Fprint(w, `<title>Inner</title><script>history.pushState(null, '', '/inner2')</script>`)
		case "/favicon.ico":
			icon := image.NewRGBA(image.Rect(0, 0, 16, 16))
			draw.Draw(icon, icon.Bounds(), image.NewUniform(color.RGBA{200, 30, 30, 255}), image.Point{}, draw.Src)
			w.Header().Set("Content-Type", "image/png")
			_ = png.Encode(w, icon)
		default:
			fmt.Fprintf(w, "<title>Page %s</title>", r.URL.Path)
		}
	}))
	defer srv.Close()
	b := browser.New(browser.Options{})
	defer b.Close()
	v := newTestView()
	rec := &visits{titles: map[int64]string{}}
	tab := NewTab(b, recordingView{v, rec}, browser.Window{}, 800, 600, 1, false, "")
	defer tab.Close()
	at := func(u string) {
		t.Helper()
		v.waitFor(t, u, func() bool { return v.loc.URL == u && !v.loc.Loading })
	}
	at("")
	tab.Navigate(srv.URL + "/a")
	at(srv.URL + "/a")
	// the page's favicon, once it loaded it
	v.waitFor(t, "the favicon of /a", func() bool {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		return slices.Contains(rec.icons, 1)
	})
	tab.Navigate(srv.URL + "/late")
	at(srv.URL + "/late")
	v.waitFor(t, "the late title", func() bool { return v.loc.Title == "Late" })
	tab.Navigate(srv.URL + "/frame")
	at(srv.URL + "/frame")
	tab.Navigate("http://127.0.0.1:1/") // (nothing listens: an error page)
	v.waitFor(t, "the error page", func() bool { return v.loc.URL == "http://127.0.0.1:1/" && v.loc.Title != "" && !v.loc.Loading })
	tab.Navigate(HistoryURL)
	at(HistoryURL)
	v.mu.Lock()
	title := v.loc.Title
	v.mu.Unlock()
	if title != "History" {
		t.Errorf("the History page's title is %q", title)
	}
	time.Sleep(3 * locationInterval) // (the frame's navigation, had it counted)

	want := srv.URL + "/a Page /a, " + srv.URL + "/late Late, " + srv.URL + "/frame Frame host"
	if got := rec.list(); got != want {
		t.Errorf("visits:\n%s\nwant\n%s", got, want)
	}
	rec.mu.Lock()
	if i := slices.IndexFunc(rec.icons, func(id int64) bool { return id < 1 || id > 3 }); i >= 0 {
		t.Errorf("a favicon for visit %d: %v", rec.icons[i], rec.icons)
	}
	rec.mu.Unlock()

	// Reloading the History page keeps it.
	tab.Reload()
	time.Sleep(3 * locationInterval)
	at(HistoryURL)

	back := tab.SessionHistory(false)
	var got []string
	for _, it := range back {
		got = append(got, fmt.Sprintf("%d %s", it.Delta, it.Title))
	}
	if want := "-1 Can't open the page,-2 Frame host,-3 Late,-4 Page /a,-5 Start Page"; strings.Join(got, ",") != want {
		t.Errorf("back: %s, want %s", strings.Join(got, ","), want)
	}
	if back[1].URL != srv.URL+"/frame" || back[4].URL != "" {
		t.Errorf("back URLs: %+v", back)
	}
	if fwd := tab.SessionHistory(true); len(fwd) != 0 {
		t.Errorf("forward: %+v", fwd)
	}
	tab.Go(-4)
	at(srv.URL + "/a")
	fwd := tab.SessionHistory(true)
	if len(fwd) != 4 || fwd[0].Delta != 1 || fwd[0].Title != "Late" || fwd[3].URL != HistoryURL {
		t.Errorf("forward: %+v", fwd)
	}
	// going back is a visit too
	if got := rec.list(); !strings.HasSuffix(got, srv.URL+"/a Page /a") {
		t.Errorf("visits after going back: %s", got)
	}
}

// Hold the first location update while the page commits another navigation.
type heldHistoryView struct {
	recordingView
	resume <-chan struct{}
}

func (v heldHistoryView) ShowLocation(loc Location) {
	v.testView.ShowLocation(loc)
	if loc.Title == "/one" && !loc.Loading {
		<-v.resume
	}
}

func TestTabHistoryRace(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "<title>%s</title>", r.URL.Path)
	}))
	defer srv.Close()
	b := browser.New(browser.Options{})
	defer b.Close()
	hold, resume := context.WithCancel(t.Context())
	defer resume()
	rec := &visits{titles: map[int64]string{}}
	v := heldHistoryView{recordingView{newTestView(), rec}, hold.Done()}
	tab := NewTab(b, v, browser.Window{}, 360, 300, 1, false, srv.URL+"/one")
	defer tab.Close()
	v.waitFor(t, "the first page", func() bool { return v.loc.Title == "/one" && !v.loc.Loading })
	if err := tab.page.Navigate(t.Context(), srv.URL+"/two"); err != nil {
		t.Fatal(err)
	}
	resume()
	v.waitFor(t, "the second title in history", func() bool { return strings.HasSuffix(rec.list(), " /two") })
	want := srv.URL + "/one /one, " + srv.URL + "/two /two"
	if got := rec.list(); got != want {
		t.Errorf("visits: %s, want %s", got, want)
	}
}

// TestTabCapture paints the whole page and lists its links where the
// picture shows them.
func TestTabCapture(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	v := newTestView()
	page := `<!doctype html><title>Capture</title><body style="margin:0">
		<div style="height:1500px"><a href="https://example.com/" style="display:block;width:100px;height:20px">out</a></div>
		<a href="#end" style="display:block;height:30px">down</a>
		<a href="javascript:void(0)">script</a>
		<div id="end" style="height:400px">end</div>
		<a href="https://example.com/x" style="position:fixed;top:5px;left:300px;width:50px;height:10px;display:block">fixed</a>`
	tab := NewTab(b, v, browser.Window{}, 400, 300, 2, false, dataURL(page))
	defer tab.Close()
	v.wait(t, "the page", func(s shown) bool { return s.f.Height > 1900 })
	tab.ScrollTo(0, 500, 0, 1)
	v.wait(t, "the scroll", func(s shown) bool { return s.f.ScrollY == 500 })

	c, err := tab.Capture(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if c.Scale != 2 || c.Title != "Capture" || c.Image.Rect.Dx() != 800 || c.Image.Rect.Dy() < 2*1900 {
		t.Fatalf("capture: scale %v, title %q, %v", c.Scale, c.Title, c.Image.Rect)
	}
	var links []string
	for _, l := range c.Links {
		links = append(links, fmt.Sprintf("%s %.0f,%.0f %.0fx%.0f %.0f", l.URL, l.X, l.Y, l.W, l.H, l.Target))
	}
	want := []string{
		"https://example.com/ 0,0 100x20 -1",
		"data: 0,1500 400x30 1548", // (the URL is the page's; the script link's line is above #end)
		"https://example.com/x 300,5 50x10 -1",
	}
	if len(links) != 3 || links[0] != want[0] || !strings.HasSuffix(links[1], strings.TrimPrefix(want[1], "data:")) || links[2] != want[2] {
		t.Errorf("links:\n%s", strings.Join(links, "\n"))
	}
}
