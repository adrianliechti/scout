package browser

import (
	"strings"
	"time"

	"github.com/adrianliechti/scout/html"
)

// renderBlockTimeout bounds, in milliseconds after the time origin, how
// long a document stays render-blocked.
const renderBlockTimeout = 10000

// A preloaded font can avoid a layout in the fallback face. As in Chrome,
// give those downloads up to 100 ms from the first rendering opportunity.
const fontBlockTimeout = 100 * time.Millisecond

// renderBlocked reports whether the document is render-blocked (the HTML
// standard's term), which holds back its rendering opportunities: the
// animation frame callbacks. A document is render-blocked while its parser
// has not reached <body>, and while the parser has yet to reach the target
// of a connected <link rel=expect blocking=render> (a target that is not an
// element, such as "#top", blocks until parsing ends), and while style
// sheets of the head load that the parser inserted, or that say so with
// blocking=render; for at most renderBlockTimeout.
func (c *Context) renderBlocked() bool {
	if c.disposed || c.now() > renderBlockTimeout {
		return false
	}
	if c.cssRenderBlocking() {
		return true
	}
	if c.mainParser != nil {
		if docBody(c.doc) == nil {
			return true
		}
		if c.renderBlockVer != c.treeVersion || !c.renderBlockSet {
			c.renderBlockVer, c.renderBlockSet = c.treeVersion, true
			c.renderBlockVal = c.expectBlocks(c.doc)
		}
		if c.renderBlockVal {
			return true
		}
	}
	// A hint added after rendering has begun must never stop it again.
	if c.fontBlockDone {
		return false
	}
	if wf := c.webfonts; wf != nil && wf.preloads > 0 {
		// Run the timeout in order with font completions. A frame can
		// otherwise overtake a download queued while a script was busy.
		if c.fontBlockTimer == 0 {
			c.fontBlockTimer = c.MainWorld().addTask(time.Now().Add(fontBlockTimeout), func() {
				c.fontBlockDone = true
			})
		}
		return true
	}
	if c.fontBlockTimer != 0 {
		c.MainWorld().clearTimer(c.fontBlockTimer)
		c.fontBlockTimer = 0
	}
	// A high-priority compositor request can interrupt a short parse
	// between two scripts, or overtake the parser's continuation after
	// a style sheet arrived. Give work already ready to run at most
	// one frame interval to finish before showing that partial layout.
	if c.parserRunnable() {
		now := time.Now()
		if c.parserFrameDeadline.IsZero() {
			c.parserFrameDeadline = now.Add(frameInterval)
		}
		if now.Before(c.parserFrameDeadline) {
			return true
		}
	}
	c.fontBlockDone = true
	return false
}

// parserRunnable excludes waits on the network. A slow script, even
// one blocking the parser, must not hold up painting the content above it.
func (c *Context) parserRunnable() bool {
	lp := c.mainParser
	if lp == nil {
		// The parser can also yield between ready deferred scripts.
		return c.readyState == "interactive" && c.page != nil && c.page.ctx == c && c.page.resumeScripts != nil
	}
	if !lp.main || lp.stopped || lp.waiting && c.cssBlocksScripts() {
		return false
	}
	if b := lp.blocking; b != nil && b.fetch != nil {
		select {
		case <-b.fetch.done:
		default:
			return false
		}
	}
	return true
}

// expectBlocks reports whether a render-blocking <link rel=expect> in root's
// shadow-including tree still waits for its target.
func (c *Context) expectBlocks(root *html.Node) bool {
	blocked := false
	var visit func(n *html.Node) bool
	visit = func(n *html.Node) bool {
		if blocked {
			return false
		}
		if n.Type != html.ElementNode {
			return true
		}
		if isTag(n, "link") && c.expectWaits(n) {
			blocked = true
			return false
		}
		if sr := c.shadowRoots.get(n); sr != nil {
			walkDescendants(sr, visit)
		}
		return true
	}
	walkDescendants(root, visit)
	return blocked
}

// expectWaits reports whether link n is a render-blocking expect link whose
// target the document does not have yet.
func (c *Context) expectWaits(n *html.Node) bool {
	if !hasToken(attr(n, "rel"), "expect") || !hasToken(attr(n, "blocking"), "render") {
		return false
	}
	if m, ok := getAttr(n, "media"); ok && !c.cssMediaTextMatches(m) {
		return false
	}
	href, ok := getAttr(n, "href")
	if !ok {
		return false
	}
	u, err := c.resolve(href)
	// (net/url drops an empty fragment: the attribute tells "#" apart)
	if err != nil || !strings.Contains(href, "#") || !sameDocumentURL(u, c.url) {
		return false
	}
	frag := u.Fragment
	if frag == "" || strings.EqualFold(frag, "top") {
		return true // not an element: blocks until parsing ends
	}
	return c.indicatedElement(frag) == nil
}

// indicatedElement returns the element of the document tree that fragment
// frag indicates: the first with that id, else the first <a> with that name.
func (c *Context) indicatedElement(frag string) *html.Node {
	var byName *html.Node
	found := findFirst(c.doc, func(e *html.Node) bool {
		if v, ok := getAttr(e, "id"); ok && v == frag {
			return true
		}
		if byName == nil && isTag(e, "a") && attr(e, "name") == frag {
			byName = e
		}
		return false
	})
	if found != nil {
		return found
	}
	return byName
}

// hasToken reports whether the space-separated list s contains tok (ASCII
// case-insensitively).
func hasToken(s, tok string) bool {
	for _, t := range strings.Fields(s) {
		if strings.EqualFold(t, tok) {
			return true
		}
	}
	return false
}
