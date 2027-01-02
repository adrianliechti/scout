package browser

import (
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// A page has one event loop: the goroutine of Page.run, on which all of its
// documents live. It runs the timers and the queued tasks in the order they
// became due, one at a time, as Chrome's scheduler does. Its workers have
// loops of their own (worker_page.go).
//
// Chrome runs other sites' frames in processes of their own. Here they share
// the loop, so while the page has work waiting they get a part of the time
// (asideShare) and otherwise all of it: a page is not held up by the
// advertising in it.

// lane is what a task or timer competes in for the loop's time.
type lane int32

const (
	laneMain  lane = iota // the page's own documents, and what belongs to none
	laneAside             // other sites' frames
	numLanes
)

// asideShare: while both lanes have work waiting, laneAside gets the loop
// once laneMain had asideShare times as long as it.
const asideShare = 3

// laterWait is how long, while the page is parsed, its queued work goes
// ahead of a task that can wait (Page.later).
const laterWait = 250 * time.Millisecond

// queuedTask is a task, and when it was queued.
type queuedTask struct {
	fn func()
	at time.Time
}

// taskQueue holds the tasks that wait for the event loop.
type taskQueue struct {
	mu       sync.Mutex
	input    []func()
	commits  map[*navRequest]struct{} // outstanding StartNavigation and Reload callbacks
	hasInput atomic.Bool
	lanes    [numLanes]struct {
		tasks []queuedTask // from next on
		next  int
	}
	wake chan struct{} // tells a waiting loop of a new task
}

// push queues fn. Any goroutine may call it.
func (q *taskQueue) push(l lane, fn func()) {
	q.mu.Lock()
	q.lanes[l].tasks = append(q.lanes[l].tasks, queuedTask{fn, time.Now()})
	q.mu.Unlock()
	q.signal()
}

func (q *taskQueue) signal() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// The window queues commands in order. A Stop following an address bar
// submission must see the navigation it cancels. The atomic flag lets
// the parser check for waiting input without taking a lock per script.
func (p *Page) postInput(fn func()) {
	q := &p.tasks
	q.mu.Lock()
	q.pushInput(fn)
	q.mu.Unlock()
	q.signal()
}

// Called with q.mu held.
func (q *taskQueue) pushInput(fn func()) {
	q.input = append(q.input, fn)
	q.hasInput.Store(true)
}

func (p *Page) runInput() {
	q := &p.tasks
	if !q.hasInput.Load() {
		return
	}
	q.mu.Lock()
	fn := q.input[0]
	q.input = slices.Delete(q.input, 0, 1)
	q.hasInput.Store(len(q.input) != 0)
	q.mu.Unlock()
	p.discreteInput = false
	p.runTask(fn)
	if p.discreteInput {
		p.firstNext = time.Time{}
	}
}

// heads returns when each lane's first task was queued: zero, if none is.
func (q *taskQueue) heads() (at [numLanes]time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i := range q.lanes {
		if l := &q.lanes[i]; l.next < len(l.tasks) {
			at[i] = l.tasks[l.next].at
		}
	}
	return at
}

// take removes l's first task.
func (q *taskQueue) take(l lane) func() {
	q.mu.Lock()
	defer q.mu.Unlock()
	t := &q.lanes[l]
	fn := t.tasks[t.next].fn
	t.tasks[t.next] = queuedTask{}
	t.next++
	if n := len(t.tasks); t.next == n {
		t.tasks, t.next = t.tasks[:0], 0
	} else if t.next >= 64 && t.next*2 >= n {
		rest := copy(t.tasks, t.tasks[t.next:])
		clear(t.tasks[rest:])
		t.tasks, t.next = t.tasks[:rest], 0
	}
	return fn
}

// post queues a task that belongs to no document, or to the page's.
func (p *Page) post(fn func()) { p.tasks.push(laneMain, fn) }

// post queues a task of c's.
func (c *Context) post(fn func()) { c.page.tasks.push(c.lane.load(), fn) }

// laneOf is a document's lane. Network goroutines read it.
type laneOf struct{ v atomic.Int32 }

func (l *laneOf) load() lane   { return lane(l.v.Load()) }
func (l *laneOf) set(new lane) { l.v.Store(int32(new)) }

// laneFor returns the lane of f's document when it has the given origin.
func (f *frame) laneFor(origin string) lane {
	top := f.top()
	if top == f || top.ctx == nil || origin != "null" && sameSiteOrigins(origin, top.ctx.origin()) {
		return laneMain
	}
	return laneAside
}

func (p *Page) run() {
	defer p.guardLoop()
	p.loop()
	if p.of != nil && p.worker.ctx != nil { // it was stopped
		p.worker.ctx.dispose()
		p.tab().emit(ContextDestroyedEvent{Context: p.worker.ctx})
	}
}

func (p *Page) loop() {
	p.timer = time.NewTimer(time.Hour)
	defer p.timer.Stop()
	for {
		if p.Closed() {
			return
		}
		if p.fx != nil {
			clear(p.fx.realms)
			p.fx.realms = p.fx.realms[:0] // no script runs between tasks
		}
		// One input task per page turn. Repeated input cannot starve
		// scripts or timers, and a costly frame cannot throttle input.
		p.runInput()
		p.runFirst()
		p.handlePendingNav()
		p.endOfTask()
		p.checkLayouts() // observe.go
		if resume := p.resumeScripts; resume != nil {
			p.resumeScripts = nil
			p.runTask(resume)
			continue
		}
		wait, ran := p.runNext()
		if ran || p.tasks.hasInput.Load() {
			continue
		}
		if !p.timer.Stop() {
			select {
			case <-p.timer.C:
			default:
			}
		}
		p.timer.Reset(wait)
		p.busy = false
		select {
		case fn := <-p.first:
			p.runFirstTask(fn)
		case <-p.tasks.wake:
		case <-p.timer.C:
		case <-p.closed:
			return
		}
	}
}

// yieldScripts gives a waiting frame or input event a turn between scripts.
// Resume before unrelated timers or network callbacks can jump the queue.
// A nested parser (e.g. document.write) must finish synchronously.
func (p *Page) yieldScripts() bool {
	return (p.tasks.hasInput.Load() || len(p.first) != 0 && !time.Now().Before(p.firstNext)) &&
		p.jsDepth == 0 && p.resumeScripts == nil && p.pendingNav == nil
}

// runNext runs the timer or task that is next in its lane's order. With none,
// it runs an idle callback, or returns how long the loop can wait.
func (p *Page) runNext() (wait time.Duration, ran bool) {
	start := time.Now()
	heads := p.tasks.heads()
	var due [numLanes]*Context // whose first timer is next
	var next time.Time
	clear(p.docs)
	p.docs = p.appendDocs(p.docs[:0])
	for _, c := range p.docs {
		if len(c.timers) == 0 || c.disposed {
			continue
		}
		t := c.timers[0]
		if t.when.After(start) {
			if next.IsZero() || t.when.Before(next) {
				next = t.when
			}
			continue
		}
		l := c.lane.load()
		if at := heads[l]; !at.IsZero() && !t.when.Before(at) {
			continue // after the task
		}
		if due[l] == nil || t.before(due[l].timers[0]) {
			due[l] = c
		}
	}
	waits := func(l lane) bool { return due[l] != nil || !heads[l].IsZero() }
	later := false
	if len(p.later) > 0 {
		at := p.later[0].at
		if p.ctx == nil || p.ctx.mainParser == nil {
			// in its turn
			head := heads[laneMain]
			later = (head.IsZero() || at.Before(head)) && (due[laneMain] == nil || at.Before(due[laneMain].timers[0].when))
		} else {
			later = !waits(laneMain) || start.Sub(at) >= laterWait && start.Sub(p.laterRan) >= laterWait
		}
	}
	if later {
		due[laneMain], heads[laneMain] = nil, p.later[0].at
	}
	l := laneMain
	both := waits(laneMain) && waits(laneAside)
	switch {
	case both:
		if p.laneRan[laneAside]*asideShare < p.laneRan[laneMain] {
			l = laneAside
		}
	case waits(laneAside):
		l = laneAside
	case waits(laneMain):
	default:
		wait = time.Hour
		if !next.IsZero() {
			wait = next.Sub(start)
		}
		return p.runIdleCallback(p.docs, wait)
	}
	if !both {
		p.laneRan = [numLanes]time.Duration{}
	}
	if c := due[l]; c != nil {
		c.runTimer()
	} else if later && l == laneMain {
		fn := p.later[0].fn
		p.later = slices.Delete(p.later, 0, 1)
		p.runTask(fn)
		p.laterRan = time.Now()
	} else {
		p.runTask(p.tasks.take(l))
	}
	if both {
		p.laneRan[l] += time.Since(start)
	}
	return 0, true
}

// appendDocs appends the page's documents, its frames' and popups', their
// isolated worlds, and the realm of a worker's page: whatever has timers.
func (p *Page) appendDocs(out []*Context) []*Context {
	first := len(out)
	if c := p.ctx; c != nil && !c.disposed {
		out = append(out, c)
	}
	out = p.appendFrameContexts(out)
	for _, c := range out[first:] {
		if c.mainWorld == nil {
			out = append(out, c.worlds...)
		}
	}
	return out
}
