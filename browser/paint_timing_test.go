package browser

import (
	"context"
	"testing"
	"time"
)

// TestPaintTiming: the frames a window shows give the page its paint
// entries; a page nothing shows has none.
func TestPaintTiming(t *testing.T) {
	_, p := newTestPage(t)
	if err := p.SetContent(context.Background(), `<!DOCTYPE html><style>body { background: #eef }</style><div id=d></div>`); err != nil {
		t.Fatal(err)
	}
	eval(t, p, `seen = []; new PerformanceObserver(l => l.getEntries().forEach(e => seen.push(e.name))).observe({ type: 'paint', buffered: true })`)
	entries := `performance.getEntriesByType('paint').map(e => e.name + ' ' + e.duration + ' ' + (e.startTime === e.presentationTime && e.paintTime > 0 && e.paintTime <= e.startTime && e.startTime <= performance.now() + 1)).join('|')`
	if got := eval(t, p, entries); got != "" {
		t.Errorf("entries before a frame: %s", got)
	}
	comp := p.NewCompositor(nil)
	frame := func() {
		t.Helper()
		if _, err := comp.Frame(CompositeOptions{Live: true}); err != nil {
			t.Fatal(err)
		}
	}
	frame()
	if got, want := eval(t, p, entries), "first-paint 0 true"; got != want {
		t.Errorf("entries of an empty page: %s, want %s", got, want)
	}
	eval(t, p, `d.textContent = 'text'`)
	frame()
	eval(t, p, `d.textContent = 'more text'`)
	frame()
	if got, want := eval(t, p, entries), "first-paint 0 true|first-contentful-paint 0 true"; got != want {
		t.Errorf("entries: %s, want %s", got, want)
	}
	time.Sleep(20 * time.Millisecond)
	if got, want := eval(t, p, `seen.join()`), "first-paint,first-contentful-paint"; got != want {
		t.Errorf("observed: %s, want %s", got, want)
	}
}

// A short skip link counts for the web's Paint Timing API. The frame
// scheduler should still favor the window while the header is arriving.
func TestInitialFramePacing(t *testing.T) {
	for _, complete := range []bool{false, true} {
		_, p := newTestPage(t)
		loadHTML(t, p, "<!doctype html><title>test</title>")
		eval(t, p, `document.open();document.write('<!doctype html><a href="#main">Skip to content</a>')`)
		comp := p.NewCompositor(nil)
		check := func(want bool) {
			t.Helper()
			if _, err := comp.Frame(CompositeOptions{Live: true}); err != nil {
				t.Fatal(err)
			}
			if err := p.Do(func(c *Context) {
				if len(c.paintMarks) != 2 || c.awaitingPaint() != want {
					t.Errorf("ready %s, paint entries %d, awaiting %t, want %t",
						c.readyState, len(c.paintMarks), c.awaitingPaint(), want)
				}
			}); err != nil {
				t.Fatal(err)
			}
		}
		check(true)
		if complete {
			eval(t, p, "document.close()")
		} else {
			eval(t, p, `document.write("<main>An article with enough text to read while loading</main>")`)
		}
		check(false)
	}
}
