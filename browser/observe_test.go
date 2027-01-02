package browser

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// waitResult waits for window.res of a page that records what it sees, and
// compares it with what Chrome 159 records for the same page.
func waitResult(t *testing.T, p *Page, want string) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if got := eval(t, p, `window.res === undefined ? '' : res`); got != "" {
			g, w := strings.Split(strings.TrimSpace(got), "\n"), strings.Split(strings.TrimSpace(want), "\n")
			for i := 0; i < max(len(g), len(w)); i++ {
				var a, b string
				if i < len(g) {
					a = g[i]
				}
				if i < len(w) {
					b = w[i]
				}
				if a != b {
					t.Errorf("line %d: %s\nwant   %s", i+1, a, b)
				}
			}
			return
		}
		if time.Now().After(end) {
			t.Fatalf("no result; the page's log: %s", eval(t, p, `log.join('\n')`))
		}
	}
}

// TestResizeObserver runs testdata/observers/resize.html, whose .txt holds
// what Chrome 159 logs for it: initial observations (of elements without a
// box too), boxes, writing modes, SVG, the order with animation frames,
// loops, and the interfaces' errors.
func TestResizeObserver(t *testing.T) { observerPage(t, "resize") }

// TestIntersectionObserver does the same for intersect.html: clips, scroll
// containers, roots, margins, frames and changes of style.
func TestIntersectionObserver(t *testing.T) { observerPage(t, "intersect") }

// A gallery watches its controls together and each slide separately.
// The two controls belong in one callback. A scroll in the next task
// must give the slide's lazy loader a new callback for the visible slide.
func TestIntersectionObserverSlide(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(400, 300)
	loadHTML(t, p, `<!doctype html><body style="margin:0">
		<div style="height:1000px"></div><div id=slide style="height:200px">
		<button>Back</button><button>Next</button></div>`)
	if err := p.Do(func(c *Context) {
		_, err := c.Evaluate(`
			const log = [];
			const controls = new IntersectionObserver((entries, observer) => {
				observer.disconnect();
				queueMicrotask(() => log.push("controls " + entries.length));
			});
			for (const button of document.querySelectorAll("button")) controls.observe(button);
			new IntersectionObserver(entries => {
				log.push(entries.map(e => e.isIntersecting).join("/"));
				if (entries.some(e => e.isIntersecting)) window.res = log.join();
			}, {rootMargin: "500px"}).observe(slide);
		`)
		if err != nil {
			t.Error(err)
			return
		}
		// Place the next frame immediately after the notification task.
		c.observeLayout()
		c.queueTask(0, func() {
			c.ScrollViewportTo(0, 900)
			c.observeLayout()
		})
	}); err != nil {
		t.Fatal(err)
	}
	waitResult(t, p, "controls 2,false,true")
}

// A frame that moves the next slide into view can already be due by
// the time the current frame has measured the slide off screen.
func TestIntersectionObserverSlowFrame(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><div style="position:relative;overflow:hidden;height:100px">
		<div id=slide style="position:absolute;right:200vw;width:100px;height:100px"></div>
	</div><script>
		const log = [];
		requestAnimationFrame(() => {
			new IntersectionObserver(entries => {
				log.push(entries[0].isIntersecting);
				if (entries.some(e => e.isIntersecting)) window.res = log.join();
			}).observe(slide);
			requestAnimationFrame(() => slide.style.right = "0");
			const end = performance.now() + 25;
			while (performance.now() < end) {}
		});
	</script>`)
	waitResult(t, p, "false,true")
}

func observerPage(t *testing.T, name string) {
	t.Helper()
	src, err := os.ReadFile("testdata/observers/" + name + ".html")
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("testdata/observers/" + name + ".txt")
	if err != nil {
		t.Fatal(err)
	}
	_, p := newTestPage(t)
	p.SetViewport(1000, 600)
	p.SetDeviceScaleFactor(1)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, string(src)); err != nil {
		t.Fatal(err)
	}
	waitResult(t, p, string(want))
}

// TestResizeObserverWindow checks that observers see what no script
// changed: another window size, a web font's or image's arrival, a hover
// style and a running transition.
func TestResizeObserverWindow(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(800, 600)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>body{margin:0}#h{width:10px;height:10px}#h:hover{width:30px}#t{width:10px;height:5px;transition:width .1s}#i{height:auto}</style>
<div id=w style="height:20px"></div><div id=h></div><div id=t></div><img id=i>
<script>const seen = {}; const ro = new ResizeObserver(es => { for (const e of es) (seen[e.target.id] ||= []).push(e.contentRect.width) });
for (const id of 'whti') ro.observe(document.getElementById(id));</script>`); err != nil {
		t.Fatal(err)
	}
	last := func(id string) string { return `seen.` + id + `?.at(-1)+''` }
	waitFor(t, p, last("w"), "800")
	p.SetViewport(500, 600)
	waitFor(t, p, last("w"), "500")
	if err := p.Do(func(c *Context) { c.mouseInput("mouseMoved", MouseInit{X: 5, Y: 25}, inputRoute{root: c}) }); err != nil {
		t.Fatal(err)
	}
	waitFor(t, p, last("h"), "30")
	eval(t, p, `t.style.width = '90px'`)
	waitFor(t, p, last("t"), "90")
	eval(t, p, `i.src = 'data:image/svg+xml,<svg xmlns="http://www.w3.org/2000/svg" width="44" height="33"/>'`)
	waitFor(t, p, last("i"), "44")

	// Nothing changes: no frames are made.
	time.Sleep(300 * time.Millisecond)
	if err := p.Do(func(c *Context) {
		if n := len(c.timers); n != 0 {
			t.Errorf("%d timers wait in a document that stands still", n)
		}
	}); err != nil {
		t.Fatal(err)
	}
}

// TestPageVisibility checks what a page sees of being hidden and shown
// again, that animation frames wait meanwhile, and that its timers are
// throttled then.
func TestPageVisibility(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><iframe srcdoc="<script>document.addEventListener('visibilitychange', () => parent.log.push('frame ' + document.visibilityState))</script>"></iframe>
<script>var log = []; const state = () => document.visibilityState + ' ' + document.hidden + ' ' + document.webkitHidden + ' ' + document.hasFocus();
let frames = 0; const loop = () => { frames++; requestAnimationFrame(loop) }; loop();
addEventListener('visibilitychange', (e) => log.push('window ' + e.target.nodeName + ' ' + e.isTrusted + ' ' + state()));
for (const t of ['blur', 'focus']) addEventListener(t, () => log.push(t));
document.onvisibilitychange = () => log.push('document');</script>`); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `state() + ' ' + document.implementation.createHTMLDocument('').visibilityState`); got != "visible false false true hidden" {
		t.Errorf("at first: %s", got)
	}
	p.SetVisible(false)
	p.SetVisible(false) // (nothing new)
	waitFor(t, p, `log.join('|')`, "blur|document|window #document true hidden true true false|frame hidden")
	n := eval(t, p, `frames`)
	time.Sleep(80 * time.Millisecond)
	if got := eval(t, p, `frames`); got != n {
		t.Errorf("a hidden page had %s frames, then %s", n, got)
	}
	// its timers, as they are once it was hidden for a while
	if err := p.Do(func(c *Context) { p.throttleTimers(true) }); err != nil {
		t.Fatal(err)
	}
	eval(t, p, `let ticks = 0; const iv = setInterval(() => ticks++, 5); setTimeout(() => ticks += 1000, 1)`)
	time.Sleep(1100 * time.Millisecond)
	if got := eval(t, p, `ticks < 1000 || ticks > 1003 ? ticks : 'throttled'`); got != "throttled" {
		t.Errorf("timers of a hidden page ran %s times in 1.1 s", got)
	}
	eval(t, p, `log.length = ticks = 0`)
	p.SetVisible(true)
	waitFor(t, p, `log.join('|')`, "document|window #document true visible false false true|focus|frame visible")
	waitFor(t, p, `(frames > `+n+`) + ' ' + (ticks > 3)`, "true true")
	if got := eval(t, p, `performance.getEntriesByType('visibility-state').map(e => e.name).join()`); got != "visible,hidden,visible" {
		t.Errorf("visibility-state entries: %s", got)
	}
}

// TestAnimationFrames checks the frames' grid: one time per frame for all
// callbacks, 60 frames a second, handles of their own.
func TestAnimationFrames(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><script>const log = [];
let a, b; requestAnimationFrame(t => { a = t; cancelAnimationFrame(c); Promise.resolve().then(() => log.push('microtask')) });
requestAnimationFrame(t => { b = t; log.push('second') });
const c = requestAnimationFrame(() => log.push('cancelled'));
const d = requestAnimationFrame(() => log.push('cancelled')); cancelAnimationFrame(d);
const times = []; const step = (t) => { times.push(t); if (times.length < 31) return requestAnimationFrame(step);
  const span = times[30] - times[0];
  window.res = [a === b, log.join(), c, d, a <= performance.now(), times.every((t, i) => !i || t - times[i - 1] > 16), span >= 499 && span < 900].join(' ') };
requestAnimationFrame(step);</script>`); err != nil {
		t.Fatal(err)
	}
	waitResult(t, p, "true microtask,second 3 4 true true true")
}
