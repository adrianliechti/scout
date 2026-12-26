package browser

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCompositorFailure(t *testing.T) {
	_, p := newTestPage(t)
	cp := p.NewCompositor(nil)
	_, err := cp.Frame(CompositeOptions{Before: func(*Context) { panic("before frame") }})
	if !errors.Is(err, ErrCompositorFailed) || !strings.Contains(err.Error(), "before frame") {
		t.Fatalf("frame error: %v", err)
	}
	// If a paint failed, no contents exist for the fades prepared before it.
	cp.fades = []canvasFade{{at: 3}}
	if _, err := cp.take(&loopFrame{err: ErrCompositorFailed}); !errors.Is(err, ErrCompositorFailed) {
		t.Fatalf("partial frame error: %v", err)
	}
}

// rasterWindow is a window that scrolls by itself, for a Compositor's
// CompositeOptions.Before and Window.
type rasterWindow struct {
	mu       sync.Mutex
	x, y     float64
	scrolled bool
}

func (w *rasterWindow) scroll(x, y float64) {
	w.mu.Lock()
	w.x, w.y, w.scrolled = x, y, true
	w.mu.Unlock()
}

func (w *rasterWindow) options(o CompositeOptions) CompositeOptions {
	o.Before = func(c *Context) {
		w.mu.Lock()
		x, y, ok := w.x, w.y, w.scrolled
		w.scrolled = false
		w.mu.Unlock()
		if ok {
			c.ScrollViewportTo(x, y)
		}
	}
	o.Window = func() (float64, float64, bool) {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.x, w.y, w.scrolled
	}
	return o
}

// Layout can finish after a frame off the loop has already seen the next
// scroll. The older position is still the page's, but it must not turn
// prefetch around.
func TestCompositorScrollDuringLayout(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(320, 240)
	loadHTML(t, p, `<!doctype html><body style="margin:0;height:6000px;background:gold">`)
	cp := p.NewCompositor(nil)
	win := &rasterWindow{}
	o := win.options(CompositeOptions{TileSize: 128, Budget: time.Minute})
	if _, err := cp.Frame(o); err != nil {
		t.Fatal(err)
	}
	win.scroll(0, 100)
	sampled, resume := make(chan struct{}), make(chan struct{})
	before := o.Before
	o.Before = func(c *Context) {
		before(c)
		close(sampled)
		<-resume
	}
	q := cp.queue(o)
	select {
	case <-sampled:
	case <-q.done:
		t.Fatalf("frame finished before layout: %v", q.err)
	}
	win.scroll(0, 700)
	_, painted := cp.raster(o, q)
	close(resume)
	<-q.done
	f, err := cp.take(q)
	if err != nil || !painted || f.ScrollY != 100 {
		t.Fatalf("off-loop paint: %t, page at %g: %v", painted, f.ScrollY, err)
	}
	if cp.ty != 700 || cp.dir != 1 {
		t.Errorf("prefetch follows y=%g, direction %g, want 700 down", cp.ty, cp.dir)
	}
}

// rasterPage is rendererPage with form controls, whose attributes
// painting reads.
func rasterPage() string {
	return strings.Replace(rendererPage(), "<main>", `<main><p><input type=checkbox checked> <input value=text> <progress value=3 max=10></progress>
<meter value=.4></meter> <select><option>One</option><option>Two</option></select> <img alt="no image" style="width:80px;height:20px"></p>`, 1)
}

// TestCompositorRasterWhileBusy scrolls while a task of the page runs: the
// frames paint the tiles that come into view off the event loop, from the
// page as it was, and the window then shows what a screenshot shows.
func TestCompositorRasterWhileBusy(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(500, 400)
	loadHTML(t, p, rasterPage())
	if _, err := p.ScreenshotImage(t.Context(), ScreenshotOptions{}); err != nil { // (loads the images)
		t.Fatal(err)
	}
	cp := p.NewCompositor(nil)
	w := newTestWindow(t)
	win := &rasterWindow{}
	o := win.options(CompositeOptions{Scale: 2, TileSize: 128})
	frame := func() CompositorFrame {
		t.Helper()
		f, err := cp.Frame(o)
		if err != nil {
			t.Fatal(err)
		}
		w.apply(f)
		return f
	}
	for f := frame(); f.More; f = frame() {
	}
	w.check(p, "first frame")

	// a task that holds the loop until the frames are painted
	release, busy, started := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		_ = p.Do(func(*Context) { close(started); <-release })
		close(busy)
	}()
	<-started // (on a loaded machine the task may start late: a frame on the loop would paint first)
	painted := make(chan struct{})
	go func() {
		select {
		case <-painted:
		case <-time.After(time.Minute):
			close(release) // (the frames waited for the task: fail, not hang)
		}
	}()
	// (as far as the snapshot has the inline SVG images: Compositor.reach)
	for _, y := range []float64{300, 700, 1000} {
		win.scroll(0, y)
		for {
			f := frame()
			if !f.OffLoop {
				t.Fatalf("y %v: a frame off the loop doesn't say so", y)
			}
			if f.Reset || f.LayersChanged {
				t.Fatalf("y %v: a frame off the loop reset or changed the layers", y)
			}
			if !f.More {
				break
			}
		}
		select {
		case <-busy:
			t.Fatalf("y %v: the frames waited for the task", y)
		default:
		}
	}
	close(painted)
	pre := w.compose(0, 1000)
	close(release)
	<-busy
	for f := frame(); f.More || f.ScrollY != 1000; f = frame() {
	}
	w.check(p, "after the task")
	if n, worst := diffRGBA(pre, w.compose(0, 1000), 8); n > len(pre.Pix)/400 {
		t.Errorf("the tiles painted off the loop differ from the page's: %d channels (worst %d)", n, worst)
	}
}

// TestCompositorRasterWhilePageChanges paints off the loop while the page
// changes its document, attributes, styles and layout all the time (run
// with -race): the frames paint from their snapshot, and the window then
// shows what a screenshot shows.
func TestCompositorRasterWhilePageChanges(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(500, 400)
	loadHTML(t, p, rasterPage()+`<script>
window.churn = ms => {
	const end = Date.now() + ms;
	for (let i = 0; Date.now() < end; i++) {
		document.querySelector('input[type=checkbox]').checked = i % 2 == 0;
		document.querySelector('input[type=checkbox]').toggleAttribute('checked');
		document.querySelector('input:not([type])').setAttribute('value', 'v' + i);
		document.querySelector('progress').value = i % 10;
		document.querySelector('meter').setAttribute('value', (i % 10) / 10);
		document.querySelector('select').append(new Option('o' + i));
		document.querySelector('img[alt]').alt = 'alt ' + i;
		for (const c of document.querySelectorAll('circle')) c.setAttribute('r', 8 + i % 8);
		document.querySelector('.card b').textContent = 'Card ' + i;
		document.body.style.paddingTop = (i % 3) + 'px';
		document.body.offsetHeight; // (lays the page out again)
	}
}</script>`)
	if _, err := p.ScreenshotImage(t.Context(), ScreenshotOptions{}); err != nil {
		t.Fatal(err)
	}
	cp := p.NewCompositor(nil)
	w := newTestWindow(t)
	win := &rasterWindow{}
	o := win.options(CompositeOptions{Scale: 2, TileSize: 128})
	frame := func() CompositorFrame {
		t.Helper()
		f, err := cp.Frame(o)
		if err != nil {
			t.Fatal(err)
		}
		w.apply(f)
		return f
	}
	for f := frame(); f.More; f = frame() {
	}
	off := 0 // frames that painted while the page changed
	for round := range 3 {
		done := make(chan struct{})
		go func() {
			_ = p.Do(func(c *Context) { _, _ = c.Evaluate(`churn(400)`) })
			close(done)
		}()
		for i := 0; ; i++ {
			win.scroll(0, float64((round*7+i)%12)*150)
			f := frame()
			select {
			case <-done:
			default:
				if len(f.Tiles) > 0 {
					off++
				}
				continue
			}
			break
		}
	}
	if off == 0 {
		t.Error("no frame painted while the page changed")
	}
	win.scroll(0, 600)
	for f := frame(); f.More || f.ScrollY != 600; f = frame() {
	}
	w.check(p, "after the changes")
}
