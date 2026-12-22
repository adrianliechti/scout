package browser

import (
	"sync"
	"time"

	"github.com/adrianliechti/scout/js"
)

// Navigation Timing: the fetch timing of a document's navigation, and the
// iframe resource entries of the container document (Resource Timing).

// navTiming is the fetch timing of a navigation (loader.go fetchDocument).
type navTiming struct {
	start       time.Time // navigation start: the document's time origin
	typ         string    // the navigation type: navigate, reload or back_forward
	redirects   int
	redirectEnd time.Time // the last redirect response
	responseEnd time.Time
}

// frameLoadOwners maps the loader ID of an iframe navigation's fetch to the
// container document, which reports it as an "iframe" resource.
var frameLoadOwners sync.Map // loaderID -> *Context

// takeNavTiming moves a pending navigation timing of p to c (newContext):
// the navigation start becomes the document's time origin.
func (c *Context) takeNavTiming(p *Page) {
	if p == nil || p.nextNavTiming == nil {
		return
	}
	t := p.nextNavTiming
	p.nextNavTiming = nil
	if !t.start.IsZero() && t.start.Before(c.timeOrigin) {
		c.timeOrigin = t.start
	}
	c.navTiming = t
}

// installNavTimingNatives provides N.navigationTiming() and N.timingMarks() for
// perf.js.
func (c *Context) installNavTimingNatives(n *js.Object) {
	_ = n.Set("navigationTiming", newFn(c.realm(), "navigationTiming", func(*js.Call) (js.Value, error) {
		t := c.navTiming
		if t == nil {
			return js.Null, nil
		}
		rel := func(x time.Time) float64 {
			if x.IsZero() {
				return 0
			}
			d := float64(x.Sub(c.timeOrigin).Microseconds()) / 1000
			if d < 0 {
				return 0
			}
			return d
		}
		o := c.realm().NewObject()
		fetchStart := 0.0
		if t.redirects > 0 {
			_ = o.Set("redirectCount", js.Int(int64(t.redirects)))
			_ = o.Set("redirectStart", js.Number(rel(t.start)))
			_ = o.Set("redirectEnd", js.Number(rel(t.redirectEnd)))
			fetchStart = rel(t.redirectEnd)
		}
		_ = o.Set("fetchStart", js.Number(fetchStart))
		if t.typ != "" {
			_ = o.Set("type", js.Str(t.typ))
		}
		_ = o.Set("responseEnd", js.Number(rel(t.responseEnd)))
		return o.Value(), nil
	}))
	// N.timingMarks() passes the milestones reached so far.
	_ = n.Set("timingMarks", newFn(c.realm(), "timingMarks", func(*js.Call) (js.Value, error) {
		d := c
		if c.mainWorld != nil {
			d = c.mainWorld
		}
		for _, m := range d.timingMarks {
			c.passTimingMark(m)
		}
		for _, p := range d.paintMarks {
			c.passPaint(p)
		}
		return js.Undefined, nil
	}))
}

// timingMark is the time of a milestone of a document's life.
type timingMark struct {
	name string // the attribute of PerformanceNavigationTiming
	at   float64
}

// markTiming records that a milestone of the document is reached now, the
// first time it is, for perf.js of its worlds (N.timingMark).
func (c *Context) markTiming(name string) {
	for _, m := range c.timingMarks {
		if m.name == name {
			return
		}
	}
	m := timingMark{name, c.now()}
	c.timingMarks = append(c.timingMarks, m)
	for _, w := range c.allWorlds() {
		w.passTimingMark(m)
	}
}

// paintMark is the first frame that showed something (Paint Timing).
type paintMark struct {
	name         string
	paint, shown float64 // when the frame started, and when it was done
}

// markPaint records a paint of the document for perf.js of its worlds
// (N.painted).
func (c *Context) markPaint(p paintMark) {
	c.paintMarks = append(c.paintMarks, p)
	for _, w := range c.allWorlds() {
		w.passPaint(p)
	}
}

func (c *Context) passPaint(p paintMark) {
	if c.disposed || c.nativeIfMade == nil {
		return
	}
	if fn, ok := assertFunction(jsGet(c.nativeIfMade, "painted")); ok {
		if _, err := fn(js.Undefined, js.Str(p.name), js.Number(p.paint), js.Number(p.shown)); err != nil {
			c.reportException(err)
		}
	}
}

func (c *Context) passTimingMark(m timingMark) {
	if c.disposed || c.nativeIfMade == nil {
		return
	}
	if fn, ok := assertFunction(jsGet(c.nativeIfMade, "timingMark")); ok {
		if _, err := fn(js.Undefined, js.Str(m.name), js.Number(m.at)); err != nil {
			c.reportException(err)
		}
	}
}
