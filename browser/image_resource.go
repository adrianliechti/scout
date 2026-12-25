package browser

import (
	"context"
	"image"
	"net/url"
	"weak"

	"github.com/adrianliechti/scout/html"
)

// An imageLoad is the download of an image, which everything in a document
// that shows it shares: its img elements and painting. The document knows
// it for as long as one of them holds it, so that another element that
// shows the same image has it at once (HTML's list of available images; as
// Chrome's memory cache).
type imageLoad struct {
	policies  int
	integrity string        // preload hints only
	done      chan struct{} // closed once the rest is there
	res       *resourceResponse
	err       error
	ok        bool // it is an image
	// tainted: of another origin that doesn't let the document's read it
	tainted bool
	w, h    int // its size

	settled bool     // the event loop knows
	then    []func() // to run then
}

// startImageLoad downloads image u, for element n or a style (nil).
func (c *Context) startImageLoad(u *url.URL, n *html.Node) *imageLoad {
	p := c.page
	l := &imageLoad{done: make(chan struct{}), policies: len(c.cspList())}
	if isHTMLTag(n, "link") {
		l.integrity = attr(n, "integrity")
	}
	if c.imgLoads == nil {
		c.imgLoads = map[string]weak.Pointer[imageLoad]{}
	}
	if len(c.imgLoads) > c.imgLoadsMax {
		for k, w := range c.imgLoads {
			if w.Value() == nil {
				delete(c.imgLoads, k)
			}
		}
		c.imgLoadsMax = 2*len(c.imgLoads) + 64
	}
	c.imgLoads[preloadKey(u, n)] = weak.Make(l)
	requests := c.resourceStarted()
	req := c.imgRequest(u, n)
	origin := c.origin()
	ctx, cancel := context.WithTimeout(c.resourceContext(), p.resourceTimeout())
	go func() {
		defer cancel()
		l.fetch(ctx, p, req, origin)
		close(l.done)
		c.post(func() {
			defer requests.finished()
			l.settled = true
			for _, fn := range l.then {
				fn()
			}
			l.then = nil
		})
	}()
	return l
}

func (l *imageLoad) fetch(ctx context.Context, p *Page, req resourceRequest, origin string) {
	defer p.b.recoverLoad("image", &l.err)
	l.res, l.err = p.doRequest(ctx, req)
	if l.err == nil && l.res.status != 0 {
		if l.tainted, l.err = p.elementResponse(l.res, req.cors, origin); l.err == nil {
			if l.err = checkIntegrity(l.integrity, l.res.url, l.res.body, l.tainted); l.err != nil {
				return
			}
			l.w, l.h, l.ok = imageSize(l.res.body, l.res.headers.Get("Content-Type"))
		}
	}
}

// The scanner can cross a meta policy for images when that policy adds
// no restrictions to network images. Reuse its request after insertion.
func (l *imageLoad) matches(u *url.URL, p []*cspPolicy) bool {
	return l.policies == len(p) || l.policies < len(p) &&
		(u.Scheme == "https" || u.Scheme == "http") && unrestrictedWebImages(p[l.policies:])
}

// imageLoadOf returns the download of image u for element n (nil: for a
// style). A pending hint is consumed once even when it failed. Later
// attempts may retry a failure.
func (c *Context) imageLoadOf(u *url.URL, n *html.Node) *imageLoad {
	k := preloadKey(u, n)
	if l := c.imgPreloads[k]; l != nil && l.matches(u, c.cspList()) {
		return l
	}
	l := c.imgLoads[k].Value()
	if l != nil && (!l.matches(u, c.cspList()) || l.settled && !l.ok) {
		return nil
	}
	return l
}

// image waits for the download and decodes the image to paint.
func (l *imageLoad) image(ctx context.Context, u string) image.Image {
	select {
	case <-l.done:
	case <-ctx.Done():
		return nil
	}
	if !l.ok {
		return nil
	}
	return decodePaintImage(u, l.res.body, l.res.headers.Get("Content-Type"))
}
