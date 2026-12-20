package main

import (
	"context"
	"strconv"
	"sync"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/browser"
)

// app is Scout with its windows. They share one browser.Browser, and with
// it cookies and storage. Each window has its tabs and, in native mode, a
// renderer of its own for their pages.
type app struct {
	ctx     context.Context // ends with the app
	browser *browser.Browser
	native  bool // windows paint natively: each gets a renderer

	mu        sync.Mutex
	renderers map[string]*shell.Renderer // by window ID; "" is the first window
	next      int

	// open opens a window: shell.OpenWindow, but for tests.
	open func(shell.WindowOptions) error
}

func newApp(ctx context.Context, b *browser.Browser, first *shell.Renderer) *app {
	a := &app{ctx: ctx, browser: b, native: first != nil, renderers: map[string]*shell.Renderer{}, open: shell.OpenWindow}
	if first != nil {
		a.renderers[""] = first
	}
	return a
}

// renderer is the renderer of a window's pages, nil in canvas mode or once
// the window closed.
func (a *app) renderer(window string) *shell.Renderer {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.renderers[window]
}

// newWindow opens a window showing url, or the start page for "". It
// returns when the native window has opened.
func (a *app) newWindow(url string) error {
	a.mu.Lock()
	a.next++
	id := strconv.Itoa(a.next)
	var r *shell.Renderer
	if a.native {
		r = new(shell.Renderer)
		a.renderers[id] = r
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

func (a *app) forget(window string) {
	a.mu.Lock()
	delete(a.renderers, window)
	a.mu.Unlock()
}
