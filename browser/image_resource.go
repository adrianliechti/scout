package browser

import (
	"context"
	"errors"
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
	done chan struct{} // closed once the rest is there
	res  *resourceResponse
	err  error
	ok   bool // it is an image
	// tainted: of another origin that doesn't let the document's read it
	tainted bool
	w, h    int // its size

	settled bool     // the event loop knows
	then    []func() // to run then
}

// startImageLoad downloads image u, for element n or a style (nil).
func (c *Context) startImageLoad(u *url.URL, n *html.Node) *imageLoad {
	p := c.page
	l := &imageLoad{done: make(chan struct{})}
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
	p.requestStarted()
	req := c.imgRequest(u, n)
	origin := c.origin()
	if req.mode == "cors" {
		req.cors = &corsState{origin: origin, credentials: !req.noCookie && req.ownCookies == ""}
		req.onRedirect = c.corsRedirect(&req)
	}
	timeout := p.resourceTimeout()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		go func() {
			select {
			case <-p.closed:
				cancel()
			case <-ctx.Done():
			}
		}()
		l.res, l.err = p.doRequest(ctx, req)
		if l.err == nil && l.res.status != 0 && l.res.status < 400 {
			if l.tainted, l.err = p.readableImage(l.res, req.cors, origin); l.err == nil {
				l.w, l.h, l.ok = imageSize(l.res.body, l.res.headers.Get("Content-Type"))
			}
		}
		close(l.done)
		c.post(func() {
			defer p.requestFinished()
			l.settled = true
			for _, fn := range l.then {
				fn()
			}
			l.then = nil
		})
	}()
	return l
}

// imageLoadOf returns the download of image u for element n (nil: for a
// style), if the document has one that didn't fail.
func (c *Context) imageLoadOf(u *url.URL, n *html.Node) *imageLoad {
	k := preloadKey(u, n)
	l := c.imgPreloads[k]
	if l == nil {
		l = c.imgLoads[k].Value()
	}
	if l != nil && l.settled && !l.ok {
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

// readableImage tells whether the response to a request for an image is
// one that scripts of origin must not read, only show: one of another
// origin, or that came by way of one. To a request in cors mode (cors is
// not nil), such a response has to allow it.
func (p *Page) readableImage(res *resourceResponse, cors *corsState, origin string) (tainted bool, err error) {
	other := res.workerType == "opaque"
	if res.workerType == "" {
		other = responseCrossOrigin(origin, res)
	}
	if !other || p.b.corsDisabled() {
		return false, nil
	}
	if cors == nil {
		return true, nil
	}
	if res.workerType != "" {
		return false, errors.New("an opaque response to a CORS request")
	}
	return false, cors.allowed(res.headers, redirectOrigin(res.urlList, origin))
}
