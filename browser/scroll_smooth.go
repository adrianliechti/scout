package browser

import (
	"math"
	"slices"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// Smooth scrolling (CSSOM View "perform a scroll" with smooth behavior):
// scrolls of scripts with behavior: 'smooth', or of a scroller whose
// scroll-behavior is smooth, take a step each frame. The curve and the
// duration are Chrome's.

// scrollKind is what moves a scroller.
type scrollKind uint8

const (
	scrollByScript scrollKind = iota // done at once
	scrollByUser                     // done when a frame passes without another
	scrollStep                       // a frame of a smooth scroll
)

// smoothScroll is a scroller on its way to a position.
type smoothScroll struct {
	target   *html.Node // an element, or the document for the viewport
	from, to [2]float64
	start    time.Time
	length   time.Duration
	done     float64 // the part of the way it has made
	waits    []*scrollWait
}

// scrollWait is the promise of a scroll method: it is resolved when every
// scroll the method started is over.
type scrollWait struct {
	left        int
	interrupted bool
	resolve     func(js.Value)
}

// smoothLength is how long a smooth scroll of a distance takes.
func smoothLength(distance float64) time.Duration {
	return time.Duration(math.Min(math.Sqrt(distance), 90) / 60 * float64(time.Second))
}

// smoothCurve is how much of the way a smooth scroll has made in a part of
// its time.
func smoothCurve(t float64) float64 { return cssBezier(.4, 0, 0, 1, t) }

// scrollsSmoothly reports whether a script's scroll of an element (the
// root: the viewport) with a ScrollBehavior is smooth.
func (c *Context) scrollsSmoothly(n *html.Node, behavior string) bool {
	if !c.rendersFrames() || c.page.hidden.Load() {
		return false
	}
	if behavior != "auto" {
		return behavior == "smooth"
	}
	return n != nil && c.cssGet(c.cssStyleOf(n, ""), "scroll-behavior") == "smooth"
}

// scrollTo scrolls an element (the root: the viewport) to (x, y) as a
// script, a link or the focus does, with a ScrollBehavior.
func (c *Context) scrollTo(n *html.Node, x, y float64, behavior string) {
	target := n
	if c.isRootScroller(n) {
		n, target = documentElement(c.doc), c.doc
	}
	if !c.scrollsSmoothly(n, behavior) {
		c.scrollElement(n, x, y, scrollByScript)
		return
	}
	var from, to [2]float64
	if target == c.doc {
		c.reloadScroll = nil
		to[0], to[1] = c.clampViewportScroll(x, y)
		from[0], from[1] = c.windowScroll()
	} else {
		var ok bool
		if to[0], to[1], ok = c.clampElementScroll(n, x, y); !ok {
			return
		}
		from = c.lyState().scroll.get(n)
	}
	r := &c.rendering
	if i := r.smoothScrollOf(target); i >= 0 {
		if s := r.smooth[i]; s.to == to { // (it goes there already)
			c.awaitScroll(s)
			return
		}
		c.endSmoothScroll(target, true)
		if to == from {
			c.scrollEnded(target)
		}
	}
	if to == from {
		return
	}
	s := &smoothScroll{target: target, from: from, to: to, start: time.Now(),
		length: smoothLength(math.Max(math.Abs(to[0]-from[0]), math.Abs(to[1]-from[1])))}
	r.smooth = append(r.smooth, s)
	c.awaitScroll(s)
	c.queueFrame(time.Time{})
}

// smoothScrollOf returns the index of target's smooth scroll, or -1.
func (r *rendering) smoothScrollOf(target *html.Node) int {
	return slices.IndexFunc(r.smooth, func(s *smoothScroll) bool { return s.target == target })
}

// awaitScroll has the promise of the running scroll method wait for s.
func (c *Context) awaitScroll(s *smoothScroll) {
	if w := c.scrollWait; w != nil && !slices.Contains(s.waits, w) {
		w.left++
		s.waits = append(s.waits, w)
	}
}

// endSmoothScroll takes target off its way, if it is on one.
func (c *Context) endSmoothScroll(target *html.Node, interrupted bool) {
	r := &c.rendering
	i := r.smoothScrollOf(target)
	if i < 0 {
		return
	}
	s := r.smooth[i]
	r.smooth = slices.Delete(r.smooth, i, i+1)
	for _, w := range s.waits {
		w.left--
		w.interrupted = w.interrupted || interrupted
		if w.left == 0 && w.resolve != nil {
			w.resolve(c.scrollResult(w.interrupted))
		}
	}
}

// stepSmoothScrolls moves what scrolls smoothly for the frame of now.
func (c *Context) stepSmoothScrolls(now time.Time) {
	r := &c.rendering
	if len(r.smooth) == 0 {
		return
	}
	dpr := c.page.profile().DevicePixelRatio
	if dpr <= 0 {
		dpr = 1
	}
	for _, s := range slices.Clone(r.smooth) {
		if c.disposed {
			return
		}
		if !slices.Contains(r.smooth, s) {
			continue
		}
		at := s.to
		if t := now.Sub(s.start); t < s.length {
			s.done = smoothCurve(float64(t) / float64(s.length))
			for i := range at {
				at[i] = math.Round((s.from[i]+(s.to[i]-s.from[i])*s.done)*dpr) / dpr
			}
		} else {
			s.done = 1
		}
		if s.target == c.doc {
			c.scrollViewport(at[0], at[1], scrollStep)
		} else if _, _, ok := c.maxScroll(s.target); !ok || !c.isConnected(s.target) {
			c.endSmoothScroll(s.target, true)
			continue
		} else {
			c.scrollElement(s.target, at[0], at[1], scrollStep)
		}
		if s.done == 1 {
			c.endSmoothScroll(s.target, false)
			c.scrollEnded(s.target)
		}
	}
}

// smoothScrollMoved keeps target on its way from y, where scroll anchoring
// moved it: it ends where it was to end.
func (c *Context) smoothScrollMoved(target *html.Node, y float64) {
	r := &c.rendering
	if i := r.smoothScrollOf(target); i >= 0 {
		if s := r.smooth[i]; s.done < 1 {
			s.from[1] = (y - s.to[1]*s.done) / (1 - s.done)
		}
	}
}

// scrollResult is what the promise of a scroll method is resolved with.
func (c *Context) scrollResult(interrupted bool) js.Value {
	o := c.realm().NewObject()
	_ = o.Set("interrupted", js.Bool(interrupted))
	return o.Value()
}
