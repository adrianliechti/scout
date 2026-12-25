package main

import (
	"context"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// Only a native open event can add a document. The grant lasts for this
// run so Reload and Back work, and is never used by the private browser.
type openedDocuments struct{ files sync.Map }

func (d *openedDocuments) allowed(raw string) bool {
	// A fragment such as #page=2 is a location in the same document.
	file, _, _ := strings.Cut(raw, "#")
	_, ok := d.files.Load(file)
	return ok
}

// Each regular window gets one queue that outlives its web view's page.
// Writers hold a.mu and merge batches so the native thread never waits
// for a connection. Only the initial page can take a link for data-start.
type windowLinks struct {
	started bool
	pending chan []string
}

func newWindowLinks() *windowLinks {
	return &windowLinks{pending: make(chan []string, 1)}
}

func (l *windowLinks) take() []string {
	select {
	case urls := <-l.pending:
		return urls
	default:
		return nil
	}
}

// Queue a batch from a native event or file picker for the chosen
// window, including while its web view is still starting up.
func (a *app) openURLs(window string, urls []string) {
	for _, raw := range urls {
		if u, err := url.Parse(raw); err == nil && u.Scheme == "file" {
			u.Fragment, u.RawFragment = "", ""
			a.documents.files.Store(u.String(), true)
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	links := a.links[window]
	if links == nil {
		// Only private windows or Settings remain. Links that arrive
		// while a regular window is opening belong to it too.
		if a.opening == nil {
			a.opening = newWindowLinks()
			go a.openRegularWindow(a.opening)
		}
		links = a.opening
	}
	if len(urls) > 0 {
		links.pending <- append(links.take(), urls...)
	}
}

func (a *app) openRegularWindow(links *windowLinks) {
	if err := a.openWindow("", "", false, links); err != nil {
		log.Printf("open links: %v", err)
	}
	a.mu.Lock()
	a.opening = nil
	a.mu.Unlock()
}

// The first link at launch replaces the start page or homepage. Leave
// any further links for the window to open in their own tabs.
func (a *app) firstURL(window string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	links := a.links[window]
	if links == nil || links.started {
		return ""
	}
	links.started = true
	urls := links.take()
	if len(urls) == 0 {
		return ""
	}
	if len(urls) > 1 {
		links.pending <- urls[1:]
	}
	return urls[0]
}

// Give the window its own connection. A tab can be loading, hidden, or
// closed while a link is on its way.
func (a *app) serveOpenURLs(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	links := a.links[r.URL.Query().Get("window")]
	a.mu.Unlock()
	if links == nil {
		http.Error(w, "no regular window", http.StatusGone)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx := conn.CloseRead(a.ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case urls := <-links.pending:
			writeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := wsjson.Write(writeCtx, conn, urls)
			cancel()
			if err != nil {
				// The view may be reloading. Its next connection should
				// receive these before any more recent links.
				a.mu.Lock()
				links.pending <- append(urls, links.take()...)
				a.mu.Unlock()
				return
			}
		}
	}
}
