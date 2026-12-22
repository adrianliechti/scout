package main

import (
	"context"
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
	ctx     context.Context // ends with the app
	browser *browser.Browser
	history *history
	prefs   *preferences
	native  bool // windows paint natively: each gets a renderer

	mu              sync.Mutex
	renderers       map[string]*shell.Renderer // by window ID; "" is the first window
	private         map[string]bool            // the private windows open, by ID
	incognito       *browser.Browser           // the private windows' (nil: none open)
	next            int
	settingsOpen    bool
	settingsCurrent string // current page when Settings opened, never from a private window

	// open opens a window: shell.OpenWindow, but for tests. newPrivate
	// makes the browser of private windows.
	open       func(shell.WindowOptions) error
	newPrivate func() *browser.Browser
}

func newApp(ctx context.Context, b *browser.Browser, h *history, first *shell.Renderer) *app {
	a := &app{ctx: ctx, browser: b, history: h, native: first != nil, renderers: map[string]*shell.Renderer{},
		private: map[string]bool{}, open: shell.OpenWindow, newPrivate: func() *browser.Browser { return browser.New(browser.Options{}) }}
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

// newWindow opens a window showing url, or the start page for "", private
// or not. It returns when the native window has opened.
func (a *app) newWindow(url string, private bool) error {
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
	}
	a.mu.Unlock()
	params := map[string]string{"window": id}
	if url != "" {
		params["open"] = url
	}
	err := a.open(shell.WindowOptions{Params: params, Renderer: r, OnClose: func() { a.forget(id) }})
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
