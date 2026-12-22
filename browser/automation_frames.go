package browser

import (
	"net/http"
	"net/url"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// Browsing contexts for automation front-ends (WebDriver window handles and
// frames). Everything here runs on the page's event loop (Page.Do).

// Frame is a browsing context: a page's top-level one, an iframe's or a
// popup's (window.open, target=_blank). It outlives the documents it shows.
// Frames are comparable: equal values are the same browsing context. The
// zero Frame is no browsing context.
type Frame struct{ f *frame }

// TopFrame returns the page's top-level browsing context.
func (p *Page) TopFrame() Frame {
	if p.fx == nil {
		return Frame{}
	}
	return Frame{p.fx.top}
}

// Popups lists the page's open auxiliary browsing contexts (windows opened
// by window.open or target=_blank links), oldest first.
func (p *Page) Popups() []Frame {
	if p.fx == nil {
		return nil
	}
	out := make([]Frame, 0, len(p.fx.popups))
	for _, f := range p.fx.popups {
		if !f.discarded {
			out = append(out, Frame{f})
		}
	}
	return out
}

// Frame returns the browsing context showing c (zero for a document that
// is not shown, such as a worker's or one made by DOMParser).
func (c *Context) Frame() Frame { return Frame{c.bctx()} }

// ChildFrame returns the browsing context of an iframe or frame element of
// c's document (zero if el has none).
func (c *Context) ChildFrame(el *html.Node) Frame { return Frame{c.frameOf(el)} }

// ChildFrames lists the child browsing contexts of c's document in tree
// order (window.frames).
func (c *Context) ChildFrames() []Frame {
	kids := c.childFrames()
	out := make([]Frame, len(kids))
	for i, f := range kids {
		out[i] = Frame{f}
	}
	return out
}

// WindowFrame returns the browsing context of a Window or WindowProxy value
// seen from c (zero if v is not a window).
func (c *Context) WindowFrame(v js.Value) Frame {
	o := v.Object()
	if o == nil {
		return Frame{}
	}
	if gc := c.page.globals[o]; gc != nil {
		return Frame{gc.bctx()}
	}
	if f := c.page.proxyFrames.Get(o); f != nil {
		return Frame{f}
	}
	return Frame{}
}

// Window returns how f's window is seen from c: c's own global object or a
// WindowProxy (null when f shows no document).
func (c *Context) Window(f Frame) js.Value {
	if f.f == nil {
		return js.Null
	}
	return c.windowFor(f.f)
}

// IsZero reports whether f is the zero Frame.
func (f Frame) IsZero() bool { return f.f == nil }

// Page returns the page f belongs to.
func (f Frame) Page() *Page {
	if f.f == nil {
		return nil
	}
	return f.f.page
}

// Context returns the document f shows (nil if f was discarded).
func (f Frame) Context() *Context {
	if f.f == nil || f.f.discarded || f.f.ctx == nil || f.f.ctx.disposed {
		return nil
	}
	return f.f.ctx
}

// Discarded reports whether f was closed or removed from its document.
func (f Frame) Discarded() bool { return f.f == nil || f.f.discarded }

// Parent returns the browsing context whose document holds f's frame
// element (zero for top-level browsing contexts).
func (f Frame) Parent() Frame {
	if f.f == nil {
		return Frame{}
	}
	return Frame{f.f.parent}
}

// Top returns the top-level browsing context f is nested in (f itself for a
// top-level one).
func (f Frame) Top() Frame {
	if f.f == nil {
		return Frame{}
	}
	return Frame{f.f.top()}
}

// Element returns the iframe or frame element showing f (nil for top-level
// browsing contexts).
func (f Frame) Element() *html.Node {
	if f.f == nil {
		return nil
	}
	return f.f.element
}

// IsPopup reports whether f is an auxiliary browsing context.
func (f Frame) IsPopup() bool { return f.f != nil && f.f.popup }

// Opener returns the browsing context that opened a popup (zero if none,
// or for noopener popups).
func (f Frame) Opener() Frame {
	if f.f == nil || f.f.opener == nil {
		return Frame{}
	}
	return Frame{f.f.opener}
}

// Name returns the browsing context name (window.name at creation, or the
// frame element's name attribute).
func (f Frame) Name() string {
	if f.f == nil {
		return ""
	}
	return f.f.name
}

// Close closes a popup, like window.close() in it. Other browsing contexts
// are left alone (close the Page instead).
func (f Frame) Close() {
	if f.f != nil && f.f.popup {
		f.f.discard()
	}
}

// Loading reports whether f is navigating: a document is being fetched for
// it or a navigation is about to start. Whether the current document has
// finished loading is its ReadyState.
func (f Frame) Loading() bool {
	fr := f.f
	if fr == nil || fr.discarded {
		return false
	}
	if fr.parent == nil && !fr.popup && fr.page.pendingNav != nil {
		return true
	}
	return fr.fetching > 0
}

// Navigate loads u in a popup or child frame on behalf of the user agent.
// It returns at once; Loading reports the navigation in flight. The page's
// top-level browsing context navigates with Page.StartNavigation.
func (f Frame) Navigate(u *url.URL) {
	fr := f.f
	if fr == nil || fr.discarded || u == nil {
		return
	}
	req := &navRequest{url: u, method: http.MethodGet, histIndex: -1, browserUI: true}
	if fr.parent == nil && !fr.popup {
		fr.page.requestNavigation(req)
		return
	}
	fr.navigate(req, nil)
}

// GoHistory traverses f's session history by delta entries, as the browser's
// back and forward buttons do. It reports whether there was an entry to go
// to; the traversal may complete later (see Loading).
func (f Frame) GoHistory(delta int) bool {
	fr := f.f
	if fr == nil || fr.discarded || fr.ctx == nil || fr.ctx.disposed || delta == 0 {
		return false
	}
	c := fr.ctx
	h := c.histFor()
	i := h.idx + delta
	if i < 0 || i >= len(h.entries) {
		return false
	}
	if fr.parent == nil && !fr.popup {
		fr.page.historyGo(delta)
		return true
	}
	c.traverseTo(h, h.entries[i], true)
	return true
}

// Reload reloads the document f shows.
func (f Frame) Reload() {
	fr := f.f
	if fr == nil || fr.discarded || fr.ctx == nil {
		return
	}
	u := *fr.ctx.url
	req := &navRequest{url: &u, method: http.MethodGet, replace: true, reload: true, histIndex: -1, browserUI: true}
	if fr.parent == nil && !fr.popup {
		fr.page.requestNavigation(req)
		return
	}
	fr.navigate(req, nil)
}
