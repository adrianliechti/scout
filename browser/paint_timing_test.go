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
