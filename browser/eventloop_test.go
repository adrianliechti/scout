package browser

import (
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

// A DoFirst task runs before the tasks the page queued: a window's frames
// and input get through while the page is busy.
func TestDoFirstBeforeQueuedTasks(t *testing.T) {
	_, p := newTestPage(t)
	var order []string // (on the loop)
	release := make(chan struct{})
	p.post(func() { <-release })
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

	var order []string // (on the loop)
	release := make(chan struct{})
	p.post(func() {
		p.firstNext = time.Now().Add(time.Hour) // the page's turn
		<-release
	})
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
