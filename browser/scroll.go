package browser

import (
	"math"
	"time"

	"github.com/adrianliechti/scout/internal/jsport"
	"github.com/adrianliechti/scout/js"
)

// Window scrolling (CSSOM View "scroll", "scrollTo", "scrollBy", scrollX/Y)
// and its events. The viewport scrolls between 0 and the end of the
// document. A scroll that moves the viewport queues a scroll event (one per
// frame, whatever the number of moves) and a scrollend event once a frame
// passed without moving it ("run the scroll steps").

type scrollState struct {
	x, y          float64
	pendingScroll bool // the viewport moved since the last frame
	pendingEnd    bool // a scrollend is due once the viewport stops moving
	frameQueued   bool
}

// scrollState returns c's viewport scroll state.
func (c *Context) scrollState() *scrollState {
	p := c.page
	if p.scrolls == nil {
		p.scrolls = map[*Context]*scrollState{}
	}
	s := p.scrolls[c]
	if s == nil {
		for k := range p.scrolls {
			if k.disposed {
				delete(p.scrolls, k)
			}
		}
		s = &scrollState{}
		p.scrolls[c] = s
	}
	return s
}

// windowScroll returns the viewport's scroll position.
func (c *Context) windowScroll() (float64, float64) {
	if p := c.page; p.scrolls != nil {
		if s := p.scrolls[c]; s != nil {
			return s.x, s.y
		}
	}
	return 0, 0
}

// ScrollViewportTo scrolls the viewport to (x, y) as the user does (no
// smooth scrolling), within the document: for a window that scrolls by
// itself, see Compositor. The page gets its scroll events at its next
// animation frame.
func (c *Context) ScrollViewportTo(x, y float64) {
	c.page.userScrolled = time.Now() // (frames go first while the user scrolls)
	if c.reloadScroll != nil && c.scrollRestoration == "auto" {
		// The window can keep scrolling while the parser is still building
		// the new document. Keep its latest position if it doesn't fit yet.
		*c.reloadScroll = [2]float64{x, y}
		c.restoreReloadScroll(false)
		return
	}
	c.scrollViewportTo(x, y)
}

// ViewportScroll returns the viewport's scroll position.
func (c *Context) ViewportScroll() (x, y float64) { return c.windowScroll() }

// restoreReloadScroll waits for enough of the document to scroll to the
// saved position. At load, clamp it to the new document's extent.
func (c *Context) restoreReloadScroll(final bool) {
	p := c.reloadScroll
	if p == nil || c.scrollRestoration == "manual" {
		c.reloadScroll = nil
		return
	}
	if !final {
		root := documentElement(c.doc)
		if root == nil {
			return
		}
		mx, my, _ := c.maxScroll(root)
		if p[0] > mx || p[1] > my {
			return
		}
	}
	c.scrollViewportTo(p[0], p[1])
}

// scrollViewportTo moves the viewport to (x, y).
func (c *Context) scrollViewportTo(x, y float64) {
	c.reloadScroll = nil // a new user or script scroll takes precedence
	clamp := func(v float64) float64 {
		if math.IsNaN(v) || v < 0 {
			return 0
		}
		if math.IsInf(v, 1) {
			return math.MaxFloat32
		}
		return v
	}
	lo := 0.0
	if root := documentElement(c.doc); root != nil {
		// not beyond the document's end (its start, leftwards, where its
		// scroll origin is at the right)
		mx, my, _ := c.maxScroll(root)
		lo, mx = c.scrollRangeX(root, mx)
		if math.IsNaN(x) {
			x = 0
		}
		x, y = math.Min(math.Max(x, lo), mx), math.Min(clamp(y), my)
	} else {
		x, y = clamp(x), clamp(y)
	}
	s := c.scrollState()
	if x == s.x && y == s.y {
		return // no movement, no event
	}
	s.x, s.y = x, y
	s.pendingScroll, s.pendingEnd = true, true
	c.queueScrollFrame()
}

func (c *Context) queueScrollFrame() {
	s := c.scrollState()
	if s.frameQueued || c.disposed || c.realm == nil {
		return
	}
	s.frameQueued = true
	c.addTimer(newFn(c.realm, "", func(*js.Call) (js.Value, error) {
		c.runScrollSteps()
		return js.Undefined, nil
	}), 16*time.Millisecond, false, nil)
}

// runScrollSteps fires the frame's scroll event at the document (it
// bubbles to the window), then scrollend when no scroll handler moved the
// viewport again.
func (c *Context) runScrollSteps() {
	s := c.scrollState()
	s.frameQueued = false
	if c.disposed {
		return
	}
	c.cvFrame()
	if s.pendingScroll {
		s.pendingScroll = false
		c.dispatchSimple(c.wrap(c.doc), "scroll", true, false)
	}
	if s.pendingEnd && !s.pendingScroll {
		s.pendingEnd = false
		c.dispatchSimple(c.wrap(c.doc), "scrollend", true, false)
	}
	if s.pendingScroll || s.pendingEnd {
		c.queueScrollFrame()
	}
}

// installWindowScroll defines scroll, scrollTo, scrollBy and the scroll
// position attributes on the window.
func (c *Context) installWindowScroll(w *js.Object, replaceable func(name string, get func() js.Value)) {
	vm := c.realm
	finite := func(v js.Value) float64 {
		f := toNum(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0
		}
		return f
	}
	// target reads scroll(x, y) or scroll({left, top}) relative to (bx, by).
	target := func(call *js.Call, name string, bx, by float64, rel bool) (float64, float64, bool) {
		x, y := c.windowScroll()
		if call.Len() >= 2 {
			dx, dy := finite(call.Args()[0]), finite(call.Args()[1])
			if rel {
				return x + dx, y + dy, true
			}
			return dx, dy, true
		}
		opt := call.Arg(0)
		if isNullish(opt) {
			return x, y, call.Len() > 0 || rel
		}
		o, ok := asObj(opt)
		if !ok {
			c.throwType("Failed to execute '" + name + "' on 'Window': The provided value is not of type 'ScrollToOptions'.")
		}
		checkScrollBehavior(c, o, name, "Window")
		nx, ny := bx, by
		if rel {
			nx, ny = x, y
		}
		if v := jsGet(o, "left"); !v.IsUndefined() {
			if rel {
				nx = x + finite(v)
			} else {
				nx = finite(v)
			}
		}
		if v := jsGet(o, "top"); !v.IsUndefined() {
			if rel {
				ny = y + finite(v)
			} else {
				ny = finite(v)
			}
		}
		return nx, ny, true
	}
	scrollTo := func(name string) func(*js.Call) (js.Value, error) {
		return func(call *js.Call) (js.Value, error) {
			return c.scrollPromise(func() {
				if !c.windowThis(call.This()) {
					c.throwType("Illegal invocation")
				}
				x, y := c.windowScroll()
				if nx, ny, ok := target(call, name, x, y, false); ok {
					c.scrollViewportTo(nx, ny)
				}
			})
		}
	}
	_ = w.Set("scroll", newFn(vm, "scroll", scrollTo("scroll")))
	_ = w.Set("scrollTo", newFn(vm, "scrollTo", scrollTo("scrollTo")))
	_ = w.Set("scrollBy", newFn(vm, "scrollBy", func(call *js.Call) (js.Value, error) {
		return c.scrollPromise(func() {
			if !c.windowThis(call.This()) {
				c.throwType("Illegal invocation")
			}
			x, y := c.windowScroll()
			if nx, ny, ok := target(call, "scrollBy", x, y, true); ok {
				c.scrollViewportTo(nx, ny)
			}
		})
	}))
	for _, name := range []string{"scroll", "scrollTo", "scrollBy"} {
		if f, ok := asObj(jsGet(w, name)); ok {
			_ = defineData(f, "name", js.Str(name), false, true, false)
		}
	}
	for _, name := range []string{"scrollX", "pageXOffset"} {
		replaceable(name, func() js.Value { x, _ := c.windowScroll(); return js.Number(x) })
	}
	for _, name := range []string{"scrollY", "pageYOffset"} {
		replaceable(name, func() js.Value { _, y := c.windowScroll(); return js.Number(y) })
	}
}

// scrollPromise runs the steps of a scroll method (scroll, scrollTo,
// scrollBy, scrollIntoView) and returns its promise, as Chrome does:
// resolved with {interrupted: false} once the (instant) scroll is done,
// rejected with what the steps threw (an argument that is no dictionary).
func (c *Context) scrollPromise(steps func()) (v js.Value, err error) {
	defer func() {
		if r := recover(); r != nil {
			t, ok := r.(*jsport.HostThrow)
			if !ok {
				panic(r)
			}
			v, err = c.rejectedPromise(jsErrorValue(c.realm, t.Unwrap())), nil
		}
	}()
	steps()
	o := c.realm.NewObject()
	_ = o.Set("interrupted", js.False)
	return c.resolvedPromise(o.Value()), nil
}

// checkScrollBehavior throws for a ScrollOptions dictionary o whose
// behavior is no ScrollBehavior.
func checkScrollBehavior(c *Context, o *js.Object, method, iface string) {
	if b := jsGet(o, "behavior"); !b.IsUndefined() {
		switch v := toStr(b); v {
		case "auto", "instant", "smooth":
		default:
			c.throwType("Failed to execute '" + method + "' on '" + iface + "': Failed to read the 'behavior' property from 'ScrollOptions': The provided value '" + v + "' is not a valid enum value of type ScrollBehavior.")
		}
	}
}
