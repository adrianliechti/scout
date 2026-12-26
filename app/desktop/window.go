package main

import (
	"context"
	"net/http"
	"strconv"
	"sync"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/browser"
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
	private   map[string]bool  // the private windows open, by ID
	incognito *browser.Browser // the private windows' (nil: none open)
	next      int

	// Settings can wait for the UI thread without blocking OS link delivery.
	settingsMu sync.Mutex
	settings   *settingsWindow

	open       func(shell.WindowOptions) (appWindow, error)
	newPrivate func() *browser.Browser
}

// appWindow is the part of a shell.Window Scout uses after opening it.
type appWindow interface {
	Show() error
	Close() error
	Bounds() (shell.Rect, error)
	SetBounds(shell.Rect) error
}

func newApp(ctx context.Context, b *browser.Browser, h *history, first *shell.Renderer) *app {
	a := &app{
		ctx: ctx, browser: b, history: h, native: first != nil,
		renderers: map[string]*shell.Renderer{},
		links:     map[string]*windowLinks{"": newWindowLinks()},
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
	if a.private[window] {
		return a.incognito, true
	}
	return a.browser, false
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
	return a.openWindow(url, "", private, nil)
}

// openWindow opens a window showing url, for a page of an origin ("": for
// the user).
func (a *app) openWindow(url, origin string, private bool, links *windowLinks) error {
	a.mu.Lock()
	a.next++
	id := strconv.Itoa(a.next)
	var r *shell.Renderer
	if a.native {
		r = new(shell.Renderer)
		a.renderers[id] = r
	}
	if private {
		a.private[id] = true
		if a.incognito == nil {
			a.incognito = a.newPrivate()
		}
	} else {
		if links == nil {
			links = newWindowLinks()
		}
		a.links[id] = links
	}
	a.mu.Unlock()
	params := map[string]string{"window": id}
	if url != "" {
		params["open"] = url
	}
	if origin != "" {
		params["origin"] = origin
	}
	// A new window can open after the system appearance changed.
	opts := shell.WindowOptions{Params: params, Renderer: r, OnClose: func() { a.forget(id) }, Auxiliary: private,
		BackgroundColor: browserBackground(shell.DarkMode())}
	if !private {
		opts.OnOpenURLs = func(urls []string) { a.openURLs(id, urls) }
	}
	_, err := a.open(opts)
	if err != nil {
		a.forget(id)
	}
	return err
}

// forget forgets a window that closed. The last private window to close
// takes what its pages stored with it.
func (a *app) forget(window string) {
	a.mu.Lock()
	delete(a.renderers, window)
	delete(a.links, window)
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
