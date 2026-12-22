package browser

import (
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// waitQueued waits until n DoFirst tasks are queued.
func waitQueued(t *testing.T, p *Page, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(p.first) < n {
		if time.Now().After(deadline) {
			t.Fatal("DoFirst task not queued")
		}
		time.Sleep(time.Millisecond)
	}
}

// block keeps the event loop busy until the channel it returns is closed.
func block(p *Page) (release chan struct{}) {
	started := make(chan struct{})
	release = make(chan struct{})
	p.post(func() {
		close(started)
		<-release
	})
	<-started
	return release
}

// A DoFirst task runs before the tasks the page queued: a window's frames
// and input get through while the page is busy.
func TestDoFirstBeforeQueuedTasks(t *testing.T) {
	_, p := newTestPage(t)
	var order []string // (on the loop)
	release := block(p)
	for range 3 {
		p.post(func() { order = append(order, "task") })
	}
	done := make(chan error)
	go func() { done <- p.DoFirst(func(*Context) { order = append(order, "first") }) }()
	waitQueued(t, p, 1)
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	_ = p.Do(func(*Context) {}) // (after the tasks)
	if got := strings.Join(order, " "); got != "first task task task" {
		t.Errorf("order = %q, want the DoFirst task first", got)
	}
}

// Each timer is a task: a DoFirst task goes between two timers that are
// due together.
func TestDoFirstBetweenTimers(t *testing.T) {
	_, p := newTestPage(t)
	eval(t, p, `window.log = [];
setTimeout(() => { log.push('1'); const end = Date.now() + 300; while (Date.now() < end); });
setTimeout(() => log.push('2'))`)
	time.Sleep(50 * time.Millisecond) // (the first timer runs)
	if err := p.DoFirst(func(c *Context) { _, _ = c.Evaluate(`log.push('first')`) }); err != nil {
		t.Fatal(err)
	}
	waitFor(t, p, `log.join(' ')`, "1 first 2")
}

// After a DoFirst task, the page's queued tasks have their turn before the
// next DoFirst task goes ahead of them; with nothing queued, it runs at
// once.
func TestDoFirstPageTurn(t *testing.T) {
	_, p := newTestPage(t)
	if err := p.DoFirst(func(*Context) { time.Sleep(50 * time.Millisecond) }); err != nil {
		t.Fatal(err)
	}
	var turn time.Duration
	_ = p.Do(func(*Context) { turn = time.Until(p.firstNext) })
	if turn <= 0 || turn > firstTurn {
		t.Errorf("page's turn after a DoFirst task of 50ms = %v, want (0, %v]", turn, firstTurn)
	}

	var order []string                                                   // (on the loop)
	_ = p.Do(func(*Context) { p.firstNext = time.Now().Add(time.Hour) }) // the page's turn
	release := block(p)
	for range 3 {
		p.post(func() { order = append(order, "task") })
	}
	done := make(chan error)
	go func() { done <- p.DoFirst(func(*Context) { order = append(order, "first") }) }()
	waitQueued(t, p, 1)
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the DoFirst task waits although the page has nothing queued")
	}
	if got := strings.Join(order, " "); got != "task task task first" {
		t.Errorf("order = %q, want the page's tasks first", got)
	}
}

// While the user scrolls, a DoFirst task gives the page a shorter turn
// (scrollShare): the window's frames come at the display's rate.
func TestDoFirstPageTurnWhileScrolling(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<p style="height:3000px">tall</p>`)
	if err := p.DoFirst(func(c *Context) {
		c.ScrollViewportTo(0, 10) // (the user scrolls)
		time.Sleep(50 * time.Millisecond)
	}); err != nil {
		t.Fatal(err)
	}
	var turn time.Duration
	_ = p.Do(func(*Context) { turn = time.Until(p.firstNext) })
	if turn > scrollTurn {
		t.Errorf("page's turn after a DoFirst task of 50ms while scrolling = %v, want at most %v", turn, scrollTurn)
	}
}

// Timers and queued tasks run in the order they became due: neither the
// timers nor the tasks of a busy page hold up the others.
func TestTimersAndTasksInOrder(t *testing.T) {
	_, p := newTestPage(t)
	eval(t, p, `window.log = []; window.note = (s) => { log.push(s) }`)
	note := func(s string) func() {
		return func() { _, _ = p.ctx.Evaluate("note('" + s + "')") }
	}
	release := block(p)
	var queued time.Time // task 2
	p.post(func() {
		note("task 1")()
		p.ctx.addTask(queued.Add(time.Millisecond), note("timer after"))
		p.ctx.addTask(queued.Add(-time.Millisecond), note("timer before"))
		p.ctx.addTask(queued.Add(-time.Second), note("timer long due"))
	})
	p.post(note("task 2"))
	q := &p.tasks.lanes[laneMain]
	queued = q.tasks[len(q.tasks)-1].at
	time.Sleep(3 * time.Millisecond) // (every timer is due)
	close(release)
	waitFor(t, p, `log.join(', ')`, "task 1, timer long due, timer before, task 2, timer after")
}

// While the page has work waiting, other sites' frames get a part of the
// event loop's time, and all of it otherwise.
func TestOtherSitesFramesGiveWay(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/" {
			other := strings.Replace("http://"+r.Host, "127.0.0.1", "localhost", 1)
			fmt.Fprintf(w, `<iframe src=/same></iframe><iframe src=%s/other></iframe><iframe srcdoc=x></iframe><iframe sandbox src=/sandboxed></iframe>`, other)
			return
		}
		fmt.Fprintf(w, `%s<iframe srcdoc="in %s"></iframe>`, r.URL.Path[1:], r.URL.Path[1:])
	}))
	defer site.Close()
	_, p := newTestPage(t)
	openSite(t, p, site.URL)
	lanes := map[string]lane{}
	var other *Context
	_ = p.Do(func(c *Context) {
		for _, d := range p.frameContexts() {
			text := textContent(d.doc)
			if lanes[text] = d.lane.load(); text == "other" {
				other = d
			}
		}
	})
	want := map[string]lane{"same": laneMain, "in same": laneMain, "x": laneMain, "other": laneAside, "in other": laneAside,
		"sandboxed": laneAside, "in sandboxed": laneAside}
	if !maps.Equal(lanes, want) {
		t.Errorf("lanes = %v, want %v", lanes, want)
	}
	if other == nil {
		t.Fatal("no document of the other site")
	}
	var order strings.Builder // (on the loop)
	task := func(s string) func() {
		return func() {
			order.WriteString(s)
			time.Sleep(2 * time.Millisecond)
		}
	}
	release := block(p)
	for range 6 {
		other.post(task("o"))
	}
	for range 12 {
		p.post(task("p"))
	}
	done := make(chan struct{})
	other.post(func() { close(done) })
	close(release)
	<-done
	got := order.String()
	if n := strings.Count(got[:12], "o"); !strings.HasPrefix(got, "p") || n < 2 || n > 4 {
		t.Errorf("order = %s, want the page's tasks (p) to have about 3/4 of the time", got)
	}
}
