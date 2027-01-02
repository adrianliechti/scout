package browser

import (
	"context"
	"image"
	"net/url"
	"weak"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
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
	load, untrack := c.stoppableLoad()
	ctx, cancel := context.WithTimeout(load, p.resourceTimeout())
	go func() {
		defer cancel()
		l.fetch(ctx, p, req, origin)
		close(l.done)
		c.post(func() {
			defer requests.finished()
			untrack()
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
	if l != nil {
		policies := c.cspList()
		// The img-src shortcut in matches doesn't cover object-src.
		if l.settled && !l.ok || isObjectElement(n) && l.policies != len(policies) || !l.matches(u, policies) {
			return nil
		}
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

// loadBackgroundImages starts CSS background requests before the document
// fires load. They must not depend on a compositor or screenshot painting
// the document. The renderer can reuse the same downloads.
func (c *Context) loadBackgroundImages() {
	if c.css == nil || c.page == nil || !c.page.b.opts.LoadImages {
		return
	}
	tree := c.layoutTree()
	if tree == nil || tree.Root == nil {
		return
	}
	var seen map[string]bool
	tree.Root.Walk(func(b *layout.Box) bool {
		if b.Style == nil {
			return true
		}
		if b.Style.Display == layout.DisplayNone {
			return false
		}
		if len(b.Style.BgLayers) == 0 || b.Node == nil || b.Node.Type != html.ElementNode {
			return true
		}
		// A stylesheet from another origin must not expose its image
		// URLs in this document's resource timing entries. Leave those
		// requests to the painter until it can carry the sheet's origin.
		es := c.cssStyleOf(b.Node, b.Pseudo)
		_, _, m, ok := c.cssDeclFor(es, "background-image")
		if !ok || m == nil || m.base != nil && urlOrigin(m.base) != c.origin() {
			return true
		}
		for _, layer := range b.Style.BgLayers {
			raw := layer.URL
			if raw == "" || seen[raw] {
				continue
			}
			if _, ok := c.lyState().images[raw]; ok {
				continue
			}
			u, ok := paintableURL(raw)
			if !ok || u.Scheme != "http" && u.Scheme != "https" {
				continue
			}
			if seen == nil {
				seen = make(map[string]bool)
			}
			seen[raw] = true
			l := c.imgPreload(u, nil)
			if !l.settled && c.delayLoad() {
				l.then = append(l.then, c.undelayLoad)
			}
		}
		return true
	})
}
