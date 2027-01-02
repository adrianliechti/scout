package proxy

import (
	"fmt"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/devtools"
	"github.com/adrianliechti/scout/internal/engine"
)

// person is a tab of the user's browser, which runs the viewer: Scout, too.
type person struct {
	t *testing.T
	*engine.Tab
	mu     sync.Mutex
	loc    engine.Location
	opened []browser.WindowOpenEvent
}

func (p *person) ShowLocation(loc engine.Location) {
	p.mu.Lock()
	p.loc = loc
	p.mu.Unlock()
}

func (p *person) OpenTab(w browser.WindowOpenEvent) {
	p.mu.Lock()
	p.opened = append(p.opened, w)
	p.mu.Unlock()
}

func (p *person) ShowFrame(browser.CompositorFrame, engine.ScrollState) {}
func (p *person) ShowHover(string, string)                              {}
func (p *person) ShowContextMenu(engine.ContextMenu)                    {}
func (p *person) SetClipboard(browser.ClipboardItem) error              { return nil }
func (p *person) DevToolsMessages([]byte)                               {}
func (p *person) ShowHighlight(*devtools.Highlight)                     {}
func (p *person) ShowInspectMode(bool)                                  {}

func browse(t *testing.T, b *browser.Browser, url string) *person {
	p := &person{t: t}
	p.Tab = engine.NewTab(b, p, browser.Window{}, 400, 300, 1, false, url)
	t.Cleanup(p.Close)
	return p
}

// at waits for the browser to show title at url.
func (p *person) at(title, url string) {
	p.t.Helper()
	var loc engine.Location
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		p.mu.Lock()
		loc = p.loc
		p.mu.Unlock()
		if loc.Title == title && loc.URL == url && !loc.Loading {
			return
		}
	}
	p.t.Fatalf("the browser is at %q %s (loading: %t), want %q %s", loc.Title, loc.URL, loc.Loading, title, url)
}

func (p *person) click(n int) {
	x, y := row(n)
	p.MouseMove(x, y, 0)
	p.MouseDown(x, y, 0, 1, 0)
	p.MouseUp(x, y, 0, 1, 0)
}

// TestBrowse uses a browser with the proxy: what it shows, and the steps in
// its history, are the pages'.
func TestBrowse(t *testing.T) {
	sites := &webOf{handler: func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/favicon.ico" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, page(r.Host+r.URL.Path, `<a href=/two>two</a>`, `<a href=https://b.test/>b</a>`, `<button onclick="history.back()">back</button>`,
			`<input oninput="document.title='typed '+value">`, `<a href=https://b.test/new target=_blank>new</a>`))
	}}
	s, addr := start(t, Options{Browser: browser.Options{Transport: sites}})
	tr := transport(s, addr)
	defer tr.CloseIdleConnections()
	b := browser.New(browser.Options{Transport: tr})
	defer b.Close()

	p := browse(t, b, "https://a.test/")
	p.at("a.test/", "https://a.test/")
	p.click(0)
	p.at("a.test/two", "https://a.test/two")
	p.click(1)
	p.at("b.test/", "https://b.test/")
	p.Back() // the browser's button
	p.at("a.test/two", "https://a.test/two")
	p.click(2) // the page's
	p.at("a.test/", "https://a.test/")
	p.Go(2)
	p.at("b.test/", "https://b.test/")
	p.Navigate("http://a.test/entered")
	p.at("a.test/entered", "http://a.test/entered")
	p.click(3)
	p.InsertText("häl")
	p.at("typed häl", "http://a.test/entered")
	for _, k := range "lo" {
		key := browser.KeyInit{Key: string(k), Text: string(k), Code: fmt.Sprintf("Key%c", k-'a'+'A'), KeyCode: int(k - 'a' + 'A')}
		p.Key(true, key)
		p.Key(false, key)
	}
	p.at("typed hällo", "http://a.test/entered")

	p.click(4)
	var open browser.WindowOpenEvent
	for end := time.Now().Add(20 * time.Second); open.URL == "" && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		p.mu.Lock()
		if len(p.opened) > 0 {
			open = p.opened[0]
		}
		p.mu.Unlock()
	}
	if open.URL != "https://b.test/new" {
		t.Fatalf("opened %+v", open)
	}
	browse(t, b, open.URL).at("b.test/new", "https://b.test/new")
	p.at("typed hällo", "http://a.test/entered")
}

// TestScrollKeys presses keys while the viewer still scrolls for the one
// before.
func TestScrollKeys(t *testing.T) {
	sites := &webOf{handler: func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "<!doctype html><title>tall</title><body style='margin:0;height:3000px'><script>onscroll = () => document.title = 'at ' + Math.round(scrollY)</script>")
	}}
	s, addr := start(t, Options{Browser: browser.Options{Transport: sites}})
	tr := transport(s, addr)
	defer tr.CloseIdleConnections()
	b := browser.New(browser.Options{Transport: tr})
	defer b.Close()
	p := browse(t, b, "https://a.test/")
	p.at("tall", "https://a.test/")
	press := func(key string, wait time.Duration) {
		p.Key(true, browser.KeyInit{Key: key, Code: key})
		p.Key(false, browser.KeyInit{Key: key, Code: key})
		time.Sleep(wait)
	}
	for range 3 {
		press("PageDown", 50*time.Millisecond)
	}
	p.at("at 786", "https://a.test/") // (3 times 7/8 of the viewport)
	press("End", 100*time.Millisecond)
	press("Home", 0)
	p.at("at 0", "https://a.test/")
}
