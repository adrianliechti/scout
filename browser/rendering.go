package browser

import (
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// A document's rendering updates (HTML's "update the rendering"): at a
// frame, its scroll events fire (scroll.go), its animation frame callbacks
// run, then the observers of its layout (observe.go). Frames are 1/60 s apart, on a grid that starts at
// the document's time origin, and are only made when something waits for
// one: callbacks, or observers whose layout may have changed. A hidden
// page (SetVisible) has none.

// frameInterval is the time between two frames.
const frameInterval = time.Second / 60

// frameRequest is an animation frame callback; fn is nil once cancelled.
type frameRequest struct {
	id int
	fn callable
}

type rendering struct {
	callbacks []frameRequest // for the next frame
	running   []frameRequest // the current frame's
	lastID    int
	timer     int       // the timer of the queued frame (0: none)
	at        time.Time // and its time
	ended     time.Time // the end of the last frame
	// scroll events for the next frame, and what the user scrolls, whose
	// scrollend comes when it rests (scroll.go)
	scrolls   []scrollEvent
	scrolling []*html.Node
	smooth    []*smoothScroll // scroll_smooth.go
	rest      time.Duration
	canvases  []*cvSurface // drawn on, for elements on another loop (canvas_screen.go)
	observing observing    // observe.go
	focusGen  int          // the layoutGen the focus was looked at for (focusFixup)
}

// requestFrame queues an animation frame callback and returns its handle.
func (c *Context) requestFrame(fn callable) int {
	r := &c.rendering
	r.lastID++
	r.callbacks = append(r.callbacks, frameRequest{r.lastID, fn})
	c.queueFrame(time.Time{})
	return r.lastID
}

func (c *Context) cancelFrame(id int) {
	r := &c.rendering
	for i := range r.callbacks {
		if r.callbacks[i].id == id {
			r.callbacks = append(r.callbacks[:i], r.callbacks[i+1:]...)
			return
		}
	}
	for i := range r.running {
		if r.running[i].id == id {
			r.running[i].fn = nil
			return
		}
	}
}

// rendersFrames reports whether c's document can have work for a frame:
// scripts, or lazy images.
func (c *Context) rendersFrames() bool {
	return !c.disposed && (c.realmIfMade != nil || len(c.rendering.observing.lazy) > 0 || len(c.focus.auto.waiting) > 0)
}

// queueFrame has a frame made at the next point of the grid, not before
// after. A frame that took long leaves the page's other tasks time before
// the next one.
func (c *Context) queueFrame(after time.Time) {
	r := &c.rendering
	if !c.rendersFrames() || c.page.hidden.Load() && c.worker == nil {
		return // (SetVisible queues it)
	}
	t := time.Now()
	if e := r.ended.Add(r.rest); e.After(t) {
		t = e
	}
	if after.After(t) {
		t = after
	}
	at := c.timeOrigin.Add((t.Sub(c.timeOrigin)/frameInterval + 1) * frameInterval)
	if r.timer != 0 {
		if !r.at.After(at) {
			return
		}
		c.clearTimer(r.timer)
	}
	r.at = at
	r.timer = c.addTask(at, c.runFrame)
}

// OnFrame has f called after every frame that the page made (its animation
// callbacks): a window that shows the page need not look for changes all the
// time to be in time with it. f runs on the event loop, and must return soon.
func (p *Page) OnFrame(f func()) { p.onFrame.Store(&f) }

// runFrame makes a frame.
func (c *Context) runFrame() {
	r := &c.rendering
	r.timer = 0
	if !c.rendersFrames() || c.page.hidden.Load() && c.worker == nil {
		return
	}
	if c.worker == nil && c.renderBlocked() { // render_blocking.go
		c.queueFrame(time.Time{})
		return
	}
	start := time.Now()
	if c.worker == nil {
		c.flushAutofocus() // focus.go
		c.focusFixup()
		c.stepSmoothScrolls(start)
		c.stepSelectScroll()
		c.runScrollSteps()
	}
	if len(r.callbacks) > 0 {
		// Every callback gets the frame's time.
		frame := start.Sub(c.timeOrigin) / frameInterval * frameInterval
		now := js.Number(float64(frame.Microseconds()/100) / 10)
		r.running, r.callbacks = r.callbacks, r.running[:0]
		for i := range r.running {
			fn := r.running[i].fn
			if fn == nil {
				continue
			}
			if c.disposed || c.page.pendingNav != nil {
				break
			}
			r.running[i].fn = nil
			_, _ = c.Call(fn, c.window().Value(), now)
		}
		if c.page.pendingNav != nil { // the rest wait for a frame, should the navigation not happen
			var rest []frameRequest
			for _, q := range r.running {
				if q.fn != nil {
					rest = append(rest, q)
				}
			}
			r.callbacks = append(rest, r.callbacks...)
		}
		clear(r.running)
		r.running = r.running[:0]
	}
	c.observeLayout()
	c.endGLFrame()  // webgl.go
	c.endGPUFrame() // webgpu_canvas.go
	c.presentCanvases()
	if f := c.page.onFrame.Load(); f != nil && c.worker == nil {
		(*f)()
	}
	r.ended = time.Now()
	r.rest = min(r.ended.Sub(start)/2, frameInterval)
	// A frame requested during a slow one may already be due. Put it
	// behind this frame's intersection notifications so the two frames'
	// observations don't reach a lazy loader in the same callback.
	if r.observing.queued && r.timer != 0 && !r.at.After(r.ended) {
		c.clearTimer(r.timer)
		r.at = r.ended
		r.timer = c.addTask(r.at, c.runFrame)
	}
	if r.pending() || c.mouse.text.beyond {
		c.queueFrame(time.Time{})
	}
}

// pending reports whether something waits for a frame.
func (r *rendering) pending() bool {
	return len(r.callbacks) > 0 || len(r.scrolls) > 0 || len(r.scrolling) > 0 || len(r.smooth) > 0
}

// ---------------------------------------------------------------------------
// Page visibility

// timerThrottleDelay is how long a page is hidden before its timers are
// throttled, and timerThrottle the interval they then run at, both as in
// Chrome.
const (
	timerThrottleDelay = 10 * time.Second
	timerThrottle      = time.Second
)

// visibility is the page's visibilityState.
func (p *Page) visibility() string {
	if p.hidden.Load() {
		return "hidden"
	}
	return "visible"
}

// visibility is the visibilityState of the document d: one that is not
// shown in a frame is hidden.
func (c *Context) visibility(d *html.Node) string {
	if d != c.doc || c.unloadHidden || c.disposed {
		return "hidden"
	}
	return c.page.visibility()
}

// SetVisible tells the page whether the user can see it: whether it is
// the selected tab of a window that is not minimized. A page starts
// visible. A hidden one makes no frames (animation frame callbacks, resize
// and intersection observers wait until it is visible again), and after a
// while its timers run once a second, unless it is audible.
func (p *Page) SetVisible(visible bool) {
	p.post(func() { p.setHidden(!visible) })
}

func (p *Page) setHidden(hidden bool) {
	if p.hidden.Load() == hidden {
		return
	}
	p.hidden.Store(hidden)
	if hidden && p.ctx != nil && p.ctx.fullscreenElement() != nil {
		p.ctx.ExitFullscreen()
	}
	p.hiddenGen++
	p.closePopup()
	var docs []*Context
	if p.ctx != nil {
		docs = append(docs, p.ctx)
	}
	for _, c := range p.frameContexts() {
		if c.worker == nil {
			docs = append(docs, c)
		}
	}
	for _, c := range docs {
		if c.disposed || c.realmIfMade == nil {
			continue
		}
		if hidden { // (the user left the tab)
			if c.passkey != nil {
				c.passkey.cancel()
			}
			c.fireWindow("blur", false, false)
		}
		if fn := c.helper("visibilityChanged"); fn != nil { // perf.js
			_, _ = c.Call(fn, js.Undefined)
		}
		// (it bubbles to the window)
		c.fire(c.doc, "visibilitychange", true, false)
		if !hidden && !c.disposed {
			c.fireWindow("focus", false, false)
		}
	}
	if hidden {
		gen := p.hiddenGen
		time.AfterFunc(timerThrottleDelay, func() {
			p.post(func() {
				if p.hiddenGen == gen {
					p.throttleTimers(true)
				}
			})
		})
		return
	}
	p.throttleTimers(false)
	if p.ctx != nil {
		p.ctx.startPrefetch()
	}
	for _, c := range append(docs, p.worldContexts(docs)...) {
		if r := &c.rendering; !c.disposed && (r.pending() || r.observing.on || len(r.observing.lazy) > 0) {
			c.queueFrame(time.Time{})
		}
	}
}

// throttleTimers has the timers scripts set run at whole seconds only, or
// at their own times again.
func (p *Page) throttleTimers(on bool) {
	if p.throttled == on {
		return
	}
	p.throttled = on
	cs := p.frameContexts()
	if p.ctx != nil {
		cs = append(cs, p.ctx)
	}
	for _, c := range append(cs, p.worldContexts(cs)...) {
		if c.worker == nil {
			c.retimeTimers()
		}
	}
}

// audible reports whether a media element of the page plays sound.
func (p *Page) audible() bool {
	cs := p.frameContexts()
	if p.ctx != nil {
		cs = append(cs, p.ctx)
	}
	for _, c := range cs {
		if c.hs == nil {
			continue
		}
		for _, m := range c.hs.allMedia() {
			if m.running && !m.muted && m.volume > 0 {
				return true
			}
		}
	}
	return false
}
