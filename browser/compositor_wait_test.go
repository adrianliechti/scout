package browser

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// TestCompositorFrameWaits checks what Frame does while its frame waits for
// the event loop: it asks where the window scrolled until the frame begins,
// and not after, and gives up when the page closes.
func TestCompositorFrameWaits(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(400, 300)
	loadHTML(t, p, `<!doctype html><body><p>Text</p></body>`)
	cp := p.NewCompositor(nil)
	var asked, before atomic.Int32
	var pause time.Duration
	o := CompositeOptions{Scale: 1, Before: func(*Context) { before.Add(1); time.Sleep(pause) },
		Window: func() (x, y float64, scrolled bool) { asked.Add(1); return 0, 0, false }}
	if _, err := cp.Frame(o); err != nil {
		t.Fatal(err)
	}

	pause = 50 * time.Millisecond
	asked.Store(0)
	if _, err := cp.Frame(o); err != nil || asked.Load() == 0 {
		t.Errorf("a loop that is busy: the window was asked %d times (%v)", asked.Load(), err)
	}
	pause = 0

	// the frame has begun, and takes long
	q := cp.queue(o)
	<-q.done
	n := asked.Load()
	cp.queued = q
	time.Sleep(3 * rasterWait)
	if _, err := cp.Frame(o); err != nil || asked.Load() != n {
		t.Errorf("a frame that has run: the window was asked %d times (%v)", asked.Load()-n, err)
	}
	select {
	case <-q.late.C:
		t.Error("the ticker goes on after the frame")
	case <-time.After(3 * rasterWait):
	}

	// a frame that panics before it begins
	bad := o
	bad.Before = func(*Context) { panic("oh") }
	if _, err := cp.Frame(bad); err == nil || errors.Is(err, ErrPageClosed) {
		t.Errorf("a frame that panics: %v", err)
	}
	if _, err := cp.Frame(o); err != nil {
		t.Errorf("the frame after it: %v", err)
	}

	// the page closes while the loop is busy
	release := make(chan struct{})
	started := make(chan struct{})
	go func() { _ = p.DoFirst(func(*Context) { close(started); <-release }) }()
	<-started
	was := before.Load()
	result := make(chan error, 1)
	go func() { _, err := cp.Frame(o); result <- err }()
	time.Sleep(5 * time.Millisecond)
	closed := make(chan struct{})
	go func() { p.Close(); close(closed) }()
	select {
	case err := <-result:
		if !errors.Is(err, ErrPageClosed) || before.Load() != was {
			t.Errorf("the page closed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("the page closed, and Frame waits on")
	}
	close(release)
	<-closed
}

// TestCompositorSnapshots checks when frames leave a snapshot for those off
// the event loop: always but while the page changes in every frame and does
// not scroll.
func TestCompositorSnapshots(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(400, 300)
	loadHTML(t, p, `<!doctype html><body style="height:5000px"><p>Text</p></body>`)
	cp := p.NewCompositor(nil)
	o := CompositeOptions{Scale: 1, Window: func() (x, y float64, scrolled bool) { return 0, 0, false }}
	frame := func(change bool) (current bool) {
		t.Helper()
		if change {
			eval(t, p, `document.querySelector('p').textContent += '.'`)
		}
		if _, err := cp.Frame(o); err != nil {
			t.Fatal(err)
		}
		cp.mu.Lock()
		defer cp.mu.Unlock()
		return cp.snap != nil && cp.snap.commit == cp.commits
	}
	cp.still = time.Hour
	if !frame(false) || !frame(true) || !frame(false) {
		t.Error("no snapshot of a page that changed once")
	}
	for range snapRow {
		frame(true)
	}
	if frame(true) || frame(false) {
		t.Error("a snapshot of a page that changes all the time")
	}
	if err := p.Do(func(c *Context) { c.ScrollViewportTo(0, 100) }); err != nil {
		t.Fatal(err)
	}
	if !frame(true) || !frame(true) {
		t.Error("no snapshot of a page that scrolls")
	}
	if err := p.Do(func(c *Context) { p.userScrolled = time.Time{} }); err != nil {
		t.Fatal(err)
	}
	if frame(true) {
		t.Error("a snapshot after it scrolled")
	}
	cp.still = 0
	if !frame(false) || !frame(true) {
		t.Error("no snapshot of a page that rests")
	}
}
