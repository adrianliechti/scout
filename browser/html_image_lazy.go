package browser

import (
	"net/url"
	"slices"

	"github.com/adrianliechti/scout/html"
)

// Images with loading=lazy are downloaded when the viewport comes near.
// Until then they are incomplete, and the document's load event doesn't
// wait for them, as in Chrome.

// lazyImageMargin is how near that is, in CSS px: Chrome's margin on a
// fast connection (lazyLoadingImageMarginPx4G).
const lazyImageMargin = 1250

// imageInLastViewport tests the last painted geometry with the current
// scroll offset, without forcing layout for an attribute mutation.
func (c *Context) imageInLastViewport(n *html.Node) bool {
	if c.ly == nil || c.ly.last == nil || c.ly.last.tree == nil || !c.isConnected(n) {
		return false
	}
	last := c.ly.last
	b := last.tree.Box(n)
	return b != nil && c.imageDistance(b, last.vw, last.vh) == 0
}

// watchLazyImage waits for the viewport to come near img n, by the frames'
// look at the layout (observe.go).
func (c *Context) watchLazyImage(n *html.Node) {
	o := &c.rendering.observing
	if slices.Contains(o.lazy, n) {
		return
	}
	c.observingStarts()
	o.lazy = append(o.lazy, n)
	o.lazyFresh = true
	c.queueFrame(o.next)
}

// loadNearImages starts the downloads of the lazy images that the viewport
// is near to, after a layout.
func (c *Context) loadNearImages() {
	o := &c.rendering.observing
	o.lazyFresh = false
	m := observerLen{v: lazyImageMargin}
	margin := [4]observerLen{m, m, m, m}
	root := &observerRoot{margin: margin, scroll: margin, scrolls: true}
	watched := o.lazy
	o.lazy = nil
	for _, n := range watched {
		st := c.hstate().img.get(n)
		if st == nil || !st.deferred || !c.isConnected(n) {
			continue // (it is watched again when it is inserted)
		}
		if !c.intersect(root, n).hit {
			o.lazy = append(o.lazy, n)
			continue
		}
		c.startLazyImage(n, st)
	}
	if len(o.lazy) == 0 {
		c.observingEnded()
	}
}

// startLazyImage downloads the image of a lazy img, of the source that
// suits the size it is laid out with.
func (c *Context) startLazyImage(n *html.Node, st *imgState) {
	st.near = true
	if imgUsesSrcset(n) {
		c.updateImage(n, false)
	}
	if !st.deferred { // (it is another source's, and on its way)
		return
	}
	st.deferred = false
	if u, err := url.Parse(st.url); err == nil {
		c.imgFetch(n, st, u, false)
	}
}

// lazyWidth is the width that lazy img n is laid out with, for sizes=auto:
// 0 before it is.
func (c *Context) lazyWidth(n *html.Node) float64 {
	if st := c.hstate().img.get(n); st == nil || !st.near {
		return 0
	}
	if b := c.lyBox(n); b != nil {
		return b.ContentBox().W
	}
	return 0
}
