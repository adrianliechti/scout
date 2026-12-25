package browser

import (
	"slices"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// Each document promotes its own element to the top layer. For an embedded
// player the containing documents promote the frame elements, so the page
// still lays out, paints and hit tests the player's own overlays.
type fullscreenState struct {
	stack      []fullscreenEntry
	transition bool // suppress scroll anchoring while the player changes its containing block
	restore    *[2]float64
	allow      []string // Permissions-Policy response directive, nil if unspecified
}

type fullscreenEntry struct {
	node   *html.Node
	child  *Context // set only when promoted by the child document
	scroll [2]float64
}

func (c *Context) fullscreenElement() *html.Node {
	if s := c.fullscreen.stack; len(s) > 0 {
		return s[len(s)-1].node
	}
	return nil
}

func (c *Context) fullscreenAllows(origin string) bool {
	a := c.fullscreen.allow
	return a == nil || slices.Contains(a, "*") || slices.Contains(a, origin)
}

func (c *Context) fullscreenEnabled() bool {
	for {
		f := c.bctx()
		if c.disposed || c.disposing || f == nil || f.ctx != c || !c.fullscreenAllows(c.origin()) {
			return false
		}
		if f.parent == nil {
			return true
		}
		p := f.owner
		if p == nil || !p.isConnected(f.element) || !p.fullscreenAllows(c.origin()) || !frameAllowsFullscreen(p, c, f.element) {
			return false
		}
		c = p
	}
}

func frameAllowsFullscreen(parent, child *Context, frame *html.Node) bool {
	same := sameOrigin(parent, child)
	for d := range strings.SplitSeq(attr(frame, "allow"), ";") {
		parts := strings.Fields(d)
		if len(parts) == 0 || parts[0] != "fullscreen" {
			continue
		}
		// An empty allowlist on the iframe means the origin of its src.
		allowed := parts[1:]
		if len(allowed) == 0 {
			allowed = []string{"'src'"}
		}
		for _, a := range allowed {
			switch a {
			case "*":
				return true
			case "'self'":
				if same {
					return true
				}
			case "'src'":
				if hasAttr(frame, "srcdoc") || strings.TrimSpace(attr(frame, "src")) == "" {
					return same
				}
				if u, err := parent.baseURL().Parse(attr(frame, "src")); err == nil && urlOrigin(u) == child.origin() {
					return true
				}
			default:
				if a == child.origin() && a != "null" {
					return true
				}
			}
		}
		return false
	}
	return same || hasAttr(frame, "allowfullscreen")
}

func (c *Context) requestFullscreen(n *html.Node) bool {
	_, active := c.activationState()
	if !active || !c.fullscreenEnabled() || c.visibility(c.doc) == "hidden" || !c.isConnected(n) ||
		isHTMLTag(n, "dialog") || c.popoverShowing(n) {
		c.queueFullscreenEvent(n, "fullscreenerror")
		return false
	}
	c.consumeActivation()
	c.pushFullscreen(n, nil)
	return true
}

func (c *Context) pushFullscreen(n *html.Node, child *Context) {
	if c.fullscreenElement() == n {
		return
	}
	if f := c.bctx(); f.parent != nil {
		f.owner.pushFullscreen(f.element, c)
	}
	// Requesting an element already in the stack moves it to the front.
	c.fullscreen.stack = slices.DeleteFunc(c.fullscreen.stack, func(e fullscreenEntry) bool { return e.node == n })
	x, y := c.windowScroll()
	c.fullscreen.restore = nil
	c.fullscreen.stack = append(c.fullscreen.stack, fullscreenEntry{n, child, [2]float64{x, y}})
	c.addToTopLayer(n)
	c.fullscreenChanged(n)
}

// ExitFullscreen is the window's unconditional exit, including nested
// requests and requests by a player in a child frame.
func (c *Context) ExitFullscreen() {
	if f := c.bctx(); f != nil && f.top().ctx != nil {
		c = f.top().ctx
	}
	c.popFullscreen(true)
}

func (c *Context) popFullscreen(all bool) {
	for len(c.fullscreen.stack) > 0 {
		i := len(c.fullscreen.stack) - 1
		e := c.fullscreen.stack[i]
		c.fullscreen.stack[i] = fullscreenEntry{}
		c.fullscreen.stack = c.fullscreen.stack[:i]
		if e.child != nil {
			e.child.popFullscreen(true)
		}
		if e.node != documentElement(c.doc) {
			c.fullscreen.restore = &e.scroll
		}
		c.dropFromTopLayer(e.node)
		c.fullscreenChanged(e.node)
		if !all {
			break
		}
	}
}

// A script exits one level. Unwind any iframe ancestors that were promoted
// solely to show this document.
func (c *Context) exitFullscreen() {
	c.popFullscreen(false)
	for c.fullscreenElement() == nil {
		f := c.bctx()
		if f == nil || f.owner == nil {
			break
		}
		s := f.owner.fullscreen.stack
		if len(s) == 0 || s[len(s)-1].child != c {
			break
		}
		c = f.owner
		c.popFullscreen(false)
	}
}

func (c *Context) fullscreenChanged(n *html.Node) {
	if c.disposed || c.disposing {
		return
	}
	c.fullscreen.transition = true
	c.cssChanged() // :fullscreen and @media (display-mode: fullscreen)
	c.queueFullscreenEvent(n, "fullscreenchange")
}

func (c *Context) queueFullscreenEvent(n *html.Node, typ string) {
	if c.page == nil || c.unheard() {
		return
	}
	c.queueTask(0, func() {
		if !c.isConnected(n) {
			n = c.doc
		}
		for _, name := range []string{typ, "webkit" + typ} {
			ev := c.newEventObject("Event", name, true, false)
			c.events.Get(ev).composed = true
			c.dispatch(c.wrap(n).Object(), ev)
			if c.disposed {
				return
			}
		}
		if typ == "fullscreenchange" {
			c.evaluateMediaQueries()
			if isHTMLTag(n, "video") {
				event := "webkitendfullscreen"
				if n == c.fullscreenElement() {
					event = "webkitbeginfullscreen"
				}
				c.fire(n, event, false, false)
			}
		}
	})
}

func (c *Context) jsFullscreenElement(this js.Value) (js.Value, error) {
	scope := c.thisNode(this)
	n := c.retargetNode(c.fullscreenElement(), scope)
	if n == nil || rootOf(n) != scope {
		return js.Null, nil
	}
	return c.wrap(n), nil
}

func (c *Context) jsFullscreenEnabled(this js.Value) (js.Value, error) {
	return js.Bool(c.thisNode(this) == c.doc && c.fullscreenEnabled()), nil
}

func (c *Context) jsFullscreen(this js.Value) (js.Value, error) {
	return js.Bool(c.thisNode(this) == c.doc && c.fullscreenElement() != nil), nil
}

func (c *Context) jsRequestFullscreen(call *js.Call) (js.Value, error) {
	if !c.requestFullscreen(c.thisElement(call.This())) {
		return c.rejectedPromise(c.realm().NewError(js.KindTypeError, "Fullscreen request denied").Value()), nil
	}
	return c.resolvedPromise(js.Undefined), nil
}

func (c *Context) jsExitFullscreen(call *js.Call) (js.Value, error) {
	if c.thisNode(call.This()) != c.doc || c.fullscreenElement() == nil {
		return c.rejectedPromise(c.realm().NewError(js.KindTypeError, "Document is not in fullscreen").Value()), nil
	}
	c.exitFullscreen()
	return c.resolvedPromise(js.Undefined), nil
}

func (c *Context) webkitRequestFullscreen(call *js.Call) (js.Value, error) {
	c.requestFullscreen(c.thisElement(call.This()))
	return js.Undefined, nil
}

func (c *Context) webkitExitFullscreen(call *js.Call) (js.Value, error) {
	if n := c.thisNode(call.This()); c.fullscreenElement() != nil && (n == c.doc || n == c.fullscreenElement()) {
		c.exitFullscreen()
	}
	return js.Undefined, nil
}
