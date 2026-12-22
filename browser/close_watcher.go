package browser

import (
	"slices"
	"time"

	"github.com/adrianliechti/scout/js"
)

// Close watchers (HTML §6.10): modal dialogs, popovers and scripts'
// CloseWatchers, which the person's close requests (the Escape key) close,
// the last opened first.

type closeWatcher struct {
	// cancel asks whether it may close (the cancel event), which a page
	// can prevent only with canPrevent
	cancel func(canPrevent bool) bool
	close  func()
	// enabled: nil is always
	enabled   func() bool
	canceling bool
}

// closeWatchers is a document's close watcher manager. What opened without
// the person having done anything in between is one group, which one close
// request closes.
type closeWatchers struct {
	groups     [][]*closeWatcher
	allowed    int  // how many groups there may be, less one
	nextAllows bool // the next user activation allows another
	// the last activation that let a page prevent a close
	usedActivation time.Time
}

func (c *Context) openCloseWatcher(w *closeWatcher) {
	m := &c.sel.watchers
	if len(m.groups) <= m.allowed || len(m.groups) == 0 {
		m.groups = append(m.groups, []*closeWatcher{w})
	} else {
		i := len(m.groups) - 1
		m.groups[i] = append(m.groups[i], w)
	}
	m.nextAllows = true
}

func (m *closeWatchers) active(w *closeWatcher) bool {
	return w != nil && slices.ContainsFunc(m.groups, func(g []*closeWatcher) bool { return slices.Contains(g, w) })
}

func (m *closeWatchers) destroy(w *closeWatcher) {
	if w == nil {
		return
	}
	for i, g := range m.groups {
		if j := slices.Index(g, w); j >= 0 {
			if g = slices.Delete(g, j, j+1); len(g) > 0 {
				m.groups[i] = g
			} else {
				m.groups = slices.Delete(m.groups, i, i+1)
			}
			return
		}
	}
}

// activated notes the person's interaction with the page.
func (m *closeWatchers) activated() {
	if m.nextAllows {
		m.allowed++
		m.nextAllows = false
	}
}

func (c *Context) closeCloseWatcher(w *closeWatcher) {
	if m := &c.sel.watchers; m.active(w) {
		m.destroy(w)
		w.close()
	}
}

// requestClose asks a close watcher to close: person, for a close request
// of theirs, which a page cannot prevent again and again. It reports
// whether it closed.
func (c *Context) requestClose(w *closeWatcher, person bool) bool {
	m := &c.sel.watchers
	if !m.active(w) || w.enabled != nil && !w.enabled() || w.canceling {
		return true
	}
	canPrevent := !person || len(m.groups) <= m.allowed && !c.activation.IsZero() && c.activation != m.usedActivation
	w.canceling = true
	ok := w.cancel == nil || w.cancel(canPrevent)
	w.canceling = false
	if !ok {
		m.usedActivation = c.activation
		return false
	}
	c.closeCloseWatcher(w)
	return true
}

// closeRequest handles the person's close request; it reports whether
// something was there to close.
func (c *Context) closeRequest() bool {
	m := &c.sel.watchers
	done := false
	if n := len(m.groups); n > 0 {
		g := slices.Clone(m.groups[n-1])
		for _, w := range slices.Backward(g) {
			if w.enabled == nil || w.enabled() {
				done = true
			}
			if !c.requestClose(w, true) {
				return true // (as in Chrome, it may prevent the next too)
			}
		}
	}
	if m.allowed > 0 {
		m.allowed--
	}
	return done
}

// closeWatcherHost gives webapis.js's CloseWatcher its close watcher.
func (c *Context) closeWatcherHost(call *js.Call) (js.Value, error) {
	cancel, ok := assertFunction(call.Arg(0))
	onclose, ok2 := assertFunction(call.Arg(1))
	if !ok || !ok2 {
		return js.Undefined, nil
	}
	w := &closeWatcher{
		cancel: func(canPrevent bool) bool {
			v, err := c.Call(cancel, js.Undefined, js.Bool(canPrevent))
			return err != nil || v.Truthy()
		},
		close: func() { _, _ = c.Call(onclose, js.Undefined) },
	}
	c.openCloseWatcher(w)
	return newFn(c.realm(), "", func(call *js.Call) (js.Value, error) {
		switch toStr(call.Arg(0)) {
		case "destroy":
			c.sel.watchers.destroy(w)
		case "close":
			c.closeCloseWatcher(w)
		case "request":
			c.requestClose(w, false)
		}
		return js.Undefined, nil
	}), nil
}
