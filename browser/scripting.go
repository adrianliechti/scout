package browser

import (
	"errors"
	"sync/atomic"

	"github.com/adrianliechti/scout/js"
)

// errFrozen is returned by JavaScript entry points of a frozen page.
var errFrozen = errors.New("the page is frozen")

// scriptSwitch lets other goroutines turn JavaScript off:
//   - disabled (SetScriptsEnabled): the page's scripts are not prepared, so
//     its own JavaScript never starts; the browser's internal tasks run.
//   - frozen (Freeze): every JavaScript entry point refuses to run.
//
// running is the runtime executing a top-level task, for interrupting it.
type scriptSwitch struct {
	disabled atomic.Bool
	frozen   atomic.Bool
	running  atomic.Pointer[js.Runtime]
}

// SetScriptsEnabled turns the page's JavaScript on or off, like CDP's
// Emulation.setScriptExecutionDisabled: while off, script elements are not
// run (HTML's "scripting is disabled"), and turning it off interrupts the
// script running now. Timers and listeners that scripts registered before
// keep running; use Freeze to stop everything. Any goroutine may call it.
func (p *Page) SetScriptsEnabled(on bool) {
	p.js.disabled.Store(!on)
	if !on {
		p.interruptScript("scripts disabled")
	}
	p.eachWorker(func(w *Page) { w.SetScriptsEnabled(on) })
}

// ScriptsEnabled reports whether the page's scripts run.
func (p *Page) ScriptsEnabled() bool { return !p.js.disabled.Load() }

// Freeze stops all JavaScript on the page for good: the running script is
// interrupted, and timers, listeners, promise jobs and scripts no longer
// run (nor does the load event's internal work). The DOM stays readable at
// once, however busy the page's scripts kept the event loop. Meant for
// taking a final snapshot (cmd/scout); any goroutine may call it.
func (p *Page) Freeze() {
	p.js.frozen.Store(true)
	p.interruptScript(frozenReason)
	p.eachWorker((*Page).Freeze)
}

const frozenReason = "page frozen"

// whyFrozen is what a script is interrupted with that starts as the page is
// frozen.
func (p *Page) whyFrozen() string {
	if p.worker != nil && p.worker.stopped.Load() {
		return interruptDisposed
	}
	return frozenReason
}

func (p *Page) interruptScript(reason string) {
	if vm := p.js.running.Load(); vm != nil {
		vm.Interrupt(reason)
	}
}

// scriptsOff reports whether script elements must not run.
func (p *Page) scriptsOff() bool { return p.js.disabled.Load() || p.js.frozen.Load() }
