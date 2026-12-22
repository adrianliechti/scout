package browser

import (
	"time"

	"github.com/adrianliechti/scout/js"
)

// Idle callbacks (requestIdleCallback) run when the event loop has nothing
// else to do. An idle period lasts until the next timer is due, idlePeriod
// at most; a callback requested during one waits for the next.

const idlePeriod = 50 * time.Millisecond

// idleCallback is a callback that waits for an idle period.
type idleCallback struct {
	id     int
	fn     callable
	period int // the page's idle period in which it was requested
	timer  int // the task that runs it at its timeout; 0 if it has none
}

type idleCallbacks struct {
	seq     int
	waiting []*idleCallback
	// the deadlines of the callbacks that run
	deadlines map[*js.Object]idleDeadline
}

type idleDeadline struct {
	end      time.Time
	timedOut bool
}

// requestIdle is requestIdleCallback; a positive timeout is when fn runs at
// the latest.
func (c *Context) requestIdle(fn callable, timeout time.Duration) int {
	c.idle.seq++
	cb := &idleCallback{id: c.idle.seq, fn: fn, period: c.page.idlePeriods}
	c.idle.waiting = append(c.idle.waiting, cb)
	if timeout > 0 {
		cb.timer = c.addTask(time.Now().Add(timeout), func() {
			cb.timer = 0
			if c.cancelIdle(cb.id) {
				c.runIdle(cb, idleDeadline{timedOut: true})
			}
		})
	}
	return cb.id
}

// cancelIdle is cancelIdleCallback. It reports whether id was waiting.
func (c *Context) cancelIdle(id int) bool {
	for i, cb := range c.idle.waiting {
		if cb.id == id {
			c.idle.waiting = append(c.idle.waiting[:i:i], c.idle.waiting[i+1:]...)
			if cb.timer != 0 {
				c.clearTimer(cb.timer)
			}
			return true
		}
	}
	return false
}

func (c *Context) runIdle(cb *idleCallback, d idleDeadline) {
	o := c.classes()["IdleDeadline"].instance()
	if c.idle.deadlines == nil {
		c.idle.deadlines = map[*js.Object]idleDeadline{}
	}
	c.idle.deadlines[o] = d
	defer delete(c.idle.deadlines, o) // the idle period ends with the callback
	_, _ = c.Call(cb.fn, c.window().Value(), o.Value())
}

// runIdleCallback runs the next idle callback of the documents, if one may
// run in the time until the next timer, wait. Otherwise it returns how long
// the loop can wait.
func (p *Page) runIdleCallback(docs []*Context, wait time.Duration) (_ time.Duration, ran bool) {
	now := time.Now()
	for _, c := range docs {
		if c.disposed || len(c.idle.waiting) == 0 {
			continue
		}
		if at := c.throttled(now); p.idleEnd.Before(at) && at.After(now) {
			p.idleEnd = at // a hidden page's, as its timers
		}
		if !now.Before(p.idleEnd) {
			if wait < time.Millisecond {
				return wait, false
			}
			p.idlePeriods++
			p.idleEnd = now.Add(min(wait, idlePeriod))
		}
		if cb := c.idle.waiting[0]; cb.period < p.idlePeriods && !c.throttled(now).After(now) {
			c.cancelIdle(cb.id)
			c.runIdle(cb, idleDeadline{end: p.idleEnd})
			return 0, true
		}
		wait = min(wait, p.idleEnd.Sub(now))
	}
	return wait, false
}

// installIdleCallbacks defines requestIdleCallback and its interface.
func (c *Context) installIdleCallbacks() {
	vm, w := c.realm(), c.window()
	_ = w.Set("requestIdleCallback", newFn(vm, "requestIdleCallback", func(call *js.Call) (js.Value, error) {
		cb, ok := assertFunction(call.Arg(0))
		if !ok {
			return js.Undefined, js.TypeError("Failed to execute 'requestIdleCallback' on 'Window': parameter 1 is not of type 'IdleRequestCallback'.")
		}
		var timeout time.Duration
		if o, ok := asObj(call.Arg(1)); ok {
			timeout = time.Duration(uint32(toInt(jsGet(o, "timeout")))) * time.Millisecond
		}
		return js.Int(int64(c.requestIdle(cb, timeout))), nil
	}))
	_ = w.Set("cancelIdleCallback", newFn(vm, "cancelIdleCallback", func(call *js.Call) (js.Value, error) {
		c.cancelIdle(int(toInt(call.Arg(0))))
		return js.Undefined, nil
	}))
	deadline := func(v js.Value) idleDeadline {
		o, _ := asObj(v)
		return c.idle.deadlines[o]
	}
	cl := c.defineClass("IdleDeadline", nil, nil)
	cl.method("timeRemaining", func(call *js.Call) (js.Value, error) {
		left := time.Until(deadline(call.This()).end)
		return js.Number(max(float64(left.Microseconds())/1000, 0)), nil
	})
	cl.getter("didTimeout", func(this js.Value) (js.Value, error) { return js.Bool(deadline(this).timedOut), nil })
}
