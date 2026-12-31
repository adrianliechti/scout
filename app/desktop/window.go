package main

import (
	"context"
	"net/http"
	"strconv"
	"sync"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/providers/search"
)

// app is Scout with its windows. They share one browser.Browser, and with
// it the profile: cookies, storage and the browsing history. Private
// windows share another, which keeps nothing on disk and records no
// history, while one of them is open. Each window has its tabs and, in
// native mode, a renderer of its own for their pages.
type app struct {
	http.Handler
	ctx     context.Context // ends with the app
	browser *browser.Browser
	history *history
	prefs   *preferences
	native  bool // windows paint natively: each gets a renderer

	mu        sync.Mutex
	renderers map[string]*shell.Renderer // by window ID; "" is the first window
	links     map[string]*windowLinks    // regular windows only
	opening   *windowLinks               // a regular window requested by the OS
	documents openedDocuments
	windows   map[string]*windowState
	parked    map[string]*parkedTab // tabs on their way to another window (moving.go)
	private   map[string]bool       // the private windows open, by ID
	incognito *browser.Browser      // the private windows' (nil: none open)
	next      int

	open       func(shell.WindowOptions) (appWindow, error)
	newPrivate func() *browser.Browser
}

// appWindow is the part of a shell.Window Scout uses after opening it.
type appWindow interface {
	Show() error
	Close() error
}

func newApp(ctx context.Context, b *browser.Browser, h *history, first *shell.Renderer) *app {
	a := &app{
		ctx: ctx, browser: b, history: h, native: first != nil,
		renderers: map[string]*shell.Renderer{},
		links:     map[string]*windowLinks{"": newWindowLinks()},
		windows:   map[string]*windowState{"": {}},
		private:   map[string]bool{},
		open: func(opts shell.WindowOptions) (appWindow, error) {
			return shell.NewWindow(opts)
		},
		newPrivate: func() *browser.Browser { return browser.New(browser.Options{}) },
	}
	if first != nil {
		a.renderers[""] = first
	}
	return a
}

// browserFor is the browser of a window's pages, and whether the window
// is private (nil: no such window is open).
func (a *app) browserFor(window string) (*browser.Browser, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.windows[window] == nil {
		return nil, false
	}
	if a.private[window] {
		return a.incognito, true
	}
	return a.browser, false
}

// search is the provider of the user's web searches.
func (a *app) search() search.Provider {
	if a == nil {
		return search.Default()
	}
	return a.prefs.search()
}

func (a *app) isPrivate(window string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.private[window]
}

// close closes the browsers, writing what the pages stored to the profile.
func (a *app) close() {
	a.mu.Lock()
	b := a.incognito
	a.incognito = nil
	a.mu.Unlock()
	if b != nil {
		b.Close()
	}
	a.browser.Close()
}

// renderer is the renderer of a window's pages, nil in canvas mode or once
// the window closed.
func (a *app) renderer(window string) *shell.Renderer {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.renderers[window]
}

// Match main in scout.css and the Start Page until the first frame sets
// the viewport color. Private windows darken only the toolbars.
func browserBackground(dark bool) string {
	if dark {
		return "#1a1c20"
	}
	return "#faf9f6"
}

// newWindow opens a window showing url, or the start page for "", private
// or not. It returns when the native window has opened.
func (a *app) newWindow(url string, private bool) error {
	return a.openWindow(openWindow{url: url, private: private})
}

// openWindow is a window to open.
type openWindow struct {
	url      string
	origin   string // of the page that opens it ("": the user does)
	private  bool
	links    *windowLinks // those waiting for it (nil: none)
	tab      string       // a tab of another window to show, instead of url (windowState)
	position *shell.Point // on the screen (nil: next to the window in front)
}

func (a *app) openWindow(o openWindow) error {
	a.mu.Lock()
	a.next++
	id := strconv.Itoa(a.next)
	var r *shell.Renderer
	if a.native {
		r = new(shell.Renderer)
		a.renderers[id] = r
	}
	state := &windowState{tab: o.tab}
	a.windows[id] = state
	if o.private {
		a.private[id] = true
		if a.incognito == nil {
			a.incognito = a.newPrivate()
		}
	} else {
		if o.links == nil {
			o.links = newWindowLinks()
		}
		if o.tab != "" {
			o.links.started = true // the moved tab takes the place of the start page
		}
		a.links[id] = o.links
	}
	a.mu.Unlock()
	params := map[string]string{"window": id}
	if o.url != "" {
		params["open"] = o.url
	}
	if o.origin != "" {
		params["origin"] = o.origin
	}
	// A new window can open after the system appearance changed.
	opts := shell.WindowOptions{Params: params, Renderer: r, OnClose: func() { a.forget(id) }, Auxiliary: o.private,
		Position: o.position, OnWindowCreated: windowCreated, BackgroundColor: browserBackground(shell.DarkMode())}
	if !o.private {
		opts.OnOpenURLs = func(urls []string) { a.openURLs(id, urls) }
	}
	w, err := a.open(opts)
	if err != nil {
		a.forget(id)
		return err
	}
	a.mu.Lock()
	state.native = w
	a.mu.Unlock()
	return nil
}

// forget forgets a window that closed. The last private window to close
// takes what its pages stored with it.
func (a *app) forget(window string) {
	a.mu.Lock()
	delete(a.renderers, window)
	delete(a.links, window)
	delete(a.windows, window)
	var done *browser.Browser
	if a.private[window] {
		delete(a.private, window)
		if len(a.private) == 0 {
			done, a.incognito = a.incognito, nil
		}
	}
	a.mu.Unlock()
	if done != nil {
		go done.Close()
	}
}
