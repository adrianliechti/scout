package browser

import (
	"bytes"
	"fmt"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/webgl"
	"github.com/adrianliechti/scout/webgl/soft"
)

// laterDriver is the software driver with a GPU's reads: what they read is
// there once gate lets them through.
type laterDriver struct {
	webgl.Driver
	gate func()
}

func (d *laterDriver) ReadLater(from webgl.Surface, r webgl.Rect) func(use func([]byte)) error {
	pix := make([]byte, 4*r.W*r.H)
	d.Read(from, r, pix)
	return func(use func([]byte)) error {
		d.gate()
		use(pix)
		return nil
	}
}

func laterPage(t *testing.T, gate func()) *Page {
	t.Helper()
	b := New(Options{WebGL: func() (webgl.Driver, error) { return &laterDriver{soft.New(), gate}, nil }})
	t.Cleanup(b.Close)
	return b.NewPage()
}

// TestCompositorCanvasLater has the page draw on while a frame waits for the
// GPU to deliver what it shows.
func TestCompositorCanvasLater(t *testing.T) {
	t.Run("canvas", func(t *testing.T) { testCompositorCanvasLater(t, false) })
	t.Run("fixed backdrop", func(t *testing.T) { testCompositorCanvasLater(t, true) })
}

func testCompositorCanvasLater(t *testing.T, backdrop bool) {
	gate := make(chan struct{}, 100)
	waits := make(chan struct{}, 100)
	p := laterPage(t, func() { waits <- struct{}{}; <-gate })
	defer close(gate)
	p.SetViewport(420, 330)
	overlay := ""
	if backdrop {
		overlay = `<div style="position:fixed;top:10px;left:10px;width:40px;height:40px;backdrop-filter:blur(3px)"></div>`
	}
	loadHTML(t, p, `<!DOCTYPE html><body style="margin:0"><canvas id=c width=80 height=60 style="width:300px;height:240px"></canvas>`+overlay+`<script>
		const gl = c.getContext('webgl', {premultipliedAlpha: false});
		let drawn = 0;
		function draw(x) { gl.clearColor(x / 255, 0, 0, 1); gl.clear(gl.COLOR_BUFFER_BIT); drawn = x }</script>`)
	shown := func() int { // in a screenshot
		t.Helper()
		b, err := p.Screenshot(t.Context(), ScreenshotOptions{})
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		r, _, _, _ := img.At(20, 20).RGBA()
		return int(r >> 8)
	}
	cp := p.NewCompositor(nil)
	cp.pause = time.Hour
	made := make(chan struct{}, 1)
	p.OnFrame(func() {
		select {
		case made <- struct{}{}:
		default:
		}
	})
	draw := func(x int) {
		t.Helper()
		eval(t, p, fmt.Sprintf(`requestAnimationFrame(() => draw(%d))`, x))
		// The page makes other frames too, whose notice may be the one here:
		// it has drawn once it says so.
		for eval(t, p, `drawn`) != fmt.Sprint(x) {
			<-made
		}
	}
	almostBusy := func() bool { // the next change gives the canvas a layer
		for _, u := range cp.canvases {
			return u.changes == canvasBusy-1
		}
		return false
	}
	type result struct {
		f   CompositorFrame
		err error
	}
	frames := make(chan result, 1)
	start := func() {
		go func() {
			f, err := cp.Frame(CompositeOptions{Scale: 1, Live: true, Canvases: true})
			frames <- result{f, err}
		}()
	}
	red := func(r result) int {
		t.Helper()
		if r.err != nil {
			t.Fatal(r.err)
		}
		want := 1
		if backdrop {
			want++
		}
		if len(r.f.Contents) != want || r.f.Contents[0].Image == nil {
			t.Fatalf("a frame has %d contents", len(r.f.Contents))
		}
		red := int(r.f.Contents[0].Image.RGBAAt(5, 5).R)
		if backdrop {
			im := r.f.Contents[1].Image
			if got := int(im.RGBAAt(im.Rect.Dx()/2, im.Rect.Dy()/2).R); got != red {
				t.Errorf("backdrop shows %d, canvas shows %d", got, red)
			}
		}
		return red
	}
	for i := 0; !almostBusy(); i++ {
		if i > 30 {
			t.Fatal("the canvas isn't found to be busy")
		}
		draw(i + 1)
		start()
		r := <-frames
		if r.err != nil {
			t.Fatal(r.err)
		}
		if len(r.f.Contents) > 0 && !backdrop {
			t.Fatal("a frame did not wait for the GPU")
		}
	}
	draw(100)
	start()
	<-waits
	// The frame waits, and the page draws the next.
	draw(150)
	select {
	case <-frames:
		t.Fatal("the frame did not wait for the GPU")
	default:
	}
	gate <- struct{}{}
	first := <-frames
	if got := red(first); got != 100 {
		t.Errorf("the first frame shows %d, want 100", got)
	}
	// The window has the first image until the next frame is there, whatever
	// the page does.
	if got := shown(); got != 150 {
		t.Errorf("a screenshot shows %d, want 150", got)
	}
	draw(200)
	if got := shown(); got != 200 {
		t.Errorf("a screenshot shows %d, want 200", got)
	}
	if got := red(first); got != 100 {
		t.Errorf("the first frame's image became %d", got)
	}
	// Whoever needs a picture on its way waits for it.
	draw(220)
	start()
	<-waits
	gate <- struct{}{}
	if got := shown(); got != 220 {
		t.Errorf("a screenshot shows %d, want 220", got)
	}
	if got := red(first); got != 100 {
		t.Errorf("the first frame's image became %d before there was another", got)
	}
	if got := red(<-frames); got != 220 {
		t.Errorf("a frame shows %d, want 220", got)
	}
	// So does a page that goes away.
	draw(230)
	start()
	<-waits
	gate <- struct{}{}
	loadHTML(t, p, `<!DOCTYPE html>gone`)
	if got := red(<-frames); got != 230 {
		t.Errorf("a frame shows %d, want 230", got)
	}
}

// TestCompositorCanvasLayer has canvases that change in every frame, and
// compares what a window shows that scales their bitmaps with a screenshot.
func TestCompositorCanvasLayer(t *testing.T) {
	const canvas = `<canvas id=c width=80 height=60 style="width:300px;height:240px;%s"></canvas>`
	const overlay = `<div id=o style="position:absolute;left:20px;top:30px;width:120px;height:50px;background:rgba(0,0,255,.5);color:#fff">over</div>`
	draw := `var x = 0; function draw(id = 'c') { x += 3; const v = document.getElementById(id), g = v.getContext('2d'), w = v.width, h = v.height; g.clearRect(0, 0, w, h);
		g.fillStyle = 'rgba(200, 40, 0, .5)'; g.fillRect(x % 40, 5, 30, h / 2); g.fillStyle = '#080'; g.fillRect(0, h / 2, w, h / 4) }`
	const gl = `var gl, x = 0; function draw() { gl ??= document.getElementById('c').getContext('webgl'); x += .05; gl.clearColor(x, .2, 0, .5); gl.clear(gl.COLOR_BUFFER_BIT); }`
	kinds := func(w *testWindow) string {
		s := ""
		for _, l := range w.layers {
			s += string("dfsvc"[l.Kind])
		}
		return s
	}
	for _, c := range []struct {
		name, body, script string
		layers             string // document, fixed, sticky, canvas
		then               []string
	}{
		{"canvas", fmt.Sprintf(canvas, ""), draw, "dc", nil},
		{"webgl", fmt.Sprintf(canvas, ""), gl, "dc", nil},
		{"webgl read later", fmt.Sprintf(canvas, "") + overlay, gl, "dcd", []string{`c.width = 100`, `c.height = 77; c.width = 90`, `o.remove()`}},
		{"overlay", fmt.Sprintf(canvas, "") + overlay, draw, "dcd", []string{
			`o.textContent = 'other text'`, `o.style.top = '60px'`, `c.style.marginLeft = '17px'`, `c.style.width = '333px'`, `c.width = 100`, `c.height = 77`,
			`scrollTo(0, 60)`, `scrollTo(0, 0)`, `o.remove()`}},
		{"background below", `<div style="background:linear-gradient(red, blue);padding:10px">` + fmt.Sprintf(canvas, "border:3px solid; padding: 5px; background: #ff0") + `</div>`, draw, "dc", []string{`c.style.background = 'none'`}},
		{"fixed", fmt.Sprintf(canvas, "position:fixed;left:30px;top:10px") + overlay, draw, "dcd", []string{`scrollTo(0, 80)`}},
		{"fixed with a border", fmt.Sprintf(canvas, "position:fixed;left:30px;top:10px;border:2px solid red") + overlay, draw, "dfcd", []string{`scrollTo(0, 80)`}}, // (its box is below it)
		{"in a fixed box", `<div style="position:fixed;left:30px;top:10px;background:#cde">` + fmt.Sprintf(canvas, "") + `<b>text</b></div>`, draw, "dfcf", []string{`scrollTo(0, 80)`}},
		{"scaled", fmt.Sprintf(canvas, "transform:translate(20px,10px) scale(1.2,.9)"), draw, "dc", nil},
		{"two", fmt.Sprintf(canvas, "") + `<canvas id=d width=200 height=200></canvas>` + overlay, draw + `; const one = draw; draw = () => { one(); one('d') }`, "dccd", nil},
		{"inside a clip", `<div style="overflow:hidden;width:400px">` + fmt.Sprintf(canvas, "") + `</div>`, draw, "dc", []string{`c.parentNode.style.width = '100px'`}},

		{"clipped", `<div style="overflow:hidden;width:200px">` + fmt.Sprintf(canvas, "") + `</div>`, draw, "d", []string{`c.parentNode.style.width = '400px'`}},
		{"round", fmt.Sprintf(canvas, "border-radius:20px"), draw, "d", nil},
		{"in a round clip", `<div style="overflow:hidden;border-radius:30px;width:300px">` + fmt.Sprintf(canvas, "") + `</div>`, draw, "d", nil},
		{"turned", fmt.Sprintf(canvas, "transform:rotate(5deg)"), draw, "d", nil},
		{"mirrored", fmt.Sprintf(canvas, "transform:scaleX(-1)"), draw, "d", nil},
		{"translucent", `<div style="opacity:.5">` + fmt.Sprintf(canvas, "") + `</div>`, draw, "dc", []string{`c.parentNode.style.opacity = 1`, `c.parentNode.style.opacity = 0`, `c.parentNode.style.opacity = .7`}},
		{"translucent webgl", `<div style="opacity:.5;background:#fd8">` + fmt.Sprintf(canvas, "opacity:.6") + `</div>`, gl, "dc", []string{`c.style.opacity = 1`, `c.style.opacity = .1`}},
		{"translucent webgl read later", `<div style="opacity:.5;background:#fd8">` + fmt.Sprintf(canvas, "opacity:.6") + `</div>` + overlay, gl, "dcd", []string{`c.style.opacity = 1`, `c.style.opacity = 0`, `c.style.opacity = .3`}},
		{"in a translucent box", `<div style="opacity:.5;background:#cde">text` + fmt.Sprintf(canvas, "") + `<b>text</b></div>`, draw, "dcd", []string{`c.parentNode.style.opacity = .8`}},
		{"filtered", fmt.Sprintf(canvas, "filter:invert(1)"), draw, "d", nil},
		{"under a backdrop filter", fmt.Sprintf(canvas, "") + `<div style="position:absolute;left:20px;top:30px;width:120px;height:50px;backdrop-filter:blur(3px)"></div>`, draw, "d", nil},
		{"under a fixed backdrop", fmt.Sprintf(canvas, "") + `<div style="position:fixed;left:20px;top:30px;width:120px;height:50px;backdrop-filter:blur(3px)"></div>`, draw, "dcf", []string{`scrollTo(0, 25)`, `c.style.marginLeft='250px'`, `c.style.marginLeft='0'`, `c.style.display='none'`}},
		{"fixed backdrop webgl read later", fmt.Sprintf(canvas, "position:fixed;left:0;top:0") + `<div style="position:fixed;left:50px;top:50px;width:100px;height:50px;backdrop-filter:blur(3px)"></div>`, gl, "dcf", []string{`c.style.opacity='.4'`, `scrollTo(0, 70)`}},
		{"two fixed backdrops", fmt.Sprintf(canvas, "position:fixed;left:0;top:0") + `<div style="position:fixed;left:20px;top:20px;width:40px;height:40px;backdrop-filter:blur(3px)"></div><div style="position:fixed;right:150px;top:20px;width:40px;height:40px;backdrop-filter:blur(3px)"></div>`, draw, "dcff", nil},
		{"blended", `<div style="background:#aaf">` + fmt.Sprintf(canvas, "mix-blend-mode:multiply") + `</div>`, draw, "d", nil},
		{"contained", fmt.Sprintf(canvas, "object-fit:contain"), draw, "d", nil},
		{"small", `<canvas id=c width=60 height=50></canvas>`, draw, "d", nil},
		{"shrunk", `<canvas id=c width=900 height=700 style="width:200px;height:160px"></canvas>`, draw, "d", nil},
		{"sticky", `<div style="position:sticky;top:0">` + fmt.Sprintf(canvas, "") + `</div>`, draw, "ds", nil},
		{"drawn now and then", fmt.Sprintf(canvas, "") + overlay, draw, "d", nil},
		{"not asked for", fmt.Sprintf(canvas, "") + overlay, draw, "d", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var p *Page
			if strings.HasSuffix(c.name, "webgl read later") {
				p = laterPage(t, func() { time.Sleep(3 * time.Millisecond) })
			} else {
				_, p = newTestPage(t)
			}
			p.SetViewport(420, 330)
			loadHTML(t, p, `<!DOCTYPE html><body style="margin:0;height:3000px">`+c.body+`<script>`+c.script+`</script>`)
			cp := p.NewCompositor(nil)
			cp.pause = time.Hour // (however slow the machine is)
			rare := c.name == "drawn now and then"
			if rare {
				cp.pause = -time.Hour
			}
			w := newTestWindow(t)
			o := CompositeOptions{Scale: 2, Live: true, Canvases: c.name != "not asked for"}
			frame := func(script string) CompositorFrame {
				if got := eval(t, p, script); strings.HasPrefix(got, "ERR") {
					t.Fatal(got)
				}
				if strings.Contains(c.name, "webgl") { // (it shows what was drawn at the end of the page's frame)
					eval(t, p, `var shown = false; requestAnimationFrame(() => setTimeout(() => { shown = true }))`)
					for eval(t, p, `shown`) != "true" {
						time.Sleep(time.Millisecond)
					}
				}
				f, err := cp.Frame(o)
				if err != nil {
					t.Fatal(err)
				}
				w.apply(f)
				return f
			}
			busy := func() bool {
				for _, u := range cp.canvases {
					if !u.layer && !rare {
						return false
					}
				}
				return len(cp.canvases) > 0 || !o.Canvases || rare
			}
			frame("draw()")
			if got := kinds(w); strings.Contains(got, "c") {
				t.Errorf("layers %q before the canvas is known to be busy", got)
			}
			for i := 0; i < canvasBusy+1 || !busy(); i++ {
				if frame("draw()"); i > 30 {
					t.Fatal("the canvas isn't found to be busy")
				}
				w.check(p, c.name)
			}
			for frame("").More { // (tiles out of view)
			}
			if got := kinds(w); got != c.layers {
				t.Errorf("layers %q, want %q", got, c.layers)
			}
			if f := frame("draw()"); c.layers == "dc" || c.layers == "dcd" {
				if len(f.Tiles) > 0 || len(f.Contents) != 1 || f.LayersChanged {
					t.Errorf("a frame has %d tiles, %d contents, layers changed: %v", len(f.Tiles), len(f.Contents), f.LayersChanged)
				}
			}
			if f := frame(""); f.Changed() {
				t.Error("a frame without a change has some")
			}
			for _, s := range c.then {
				frame(s)
				w.check(p, c.name+": "+s)
				frame("draw()")
				w.check(p, c.name+": "+s+", drawn")
			}
			switch c.name {
			case "inside a clip", "clipped":
				if got, was := kinds(w), c.layers; got == was {
					t.Errorf("layers %q as before", got)
				}
			}
			frame("c.remove(); draw = () => {}")
			w.check(p, c.name+": removed")
			if len(cp.canvases) > 0 && c.name != "two" {
				t.Error("a canvas that is gone is still known")
			}
		})
	}
}

// TestCompositorCanvasFades has canvases that nothing draws on while the page
// fades or moves them, as animations do.
func TestCompositorCanvasFades(t *testing.T) {
	const page = `<!DOCTYPE html><body style="margin:0;height:3000px;background:#234"><div style="filter:blur(5px);width:300px;height:200px;background:linear-gradient(red, blue)"></div>
		<div id=o style="position:absolute;left:40px;top:20px;width:240px;height:200px;%s"><canvas id=a width=60 height=50 style="position:absolute;width:100%%;height:100%%"></canvas><canvas id=b width=60 height=50 style="position:absolute;width:100%%;height:100%%"></canvas></div>
		<p style="position:absolute;top:40px;left:60px;color:#fff">above</p><script>
		for (const [v, color] of [[a, '#fc4'], [b, '#4cf']]) { const g = v.getContext('2d'); g.fillStyle = color; g.fillRect(8, 8, 40, 30); g.fillStyle = 'rgba(0, 0, 0, .4)'; g.fillRect(20, 20, 40, 30) }</script>`
	for _, c := range []struct {
		name, style, step string // step is of i
		layers            string
	}{
		{"one over another", "transform:scale(1.5,2)", `b.style.opacity = i % 11 / 10`, "dccd"},
		{"by turns", "", `b.style.opacity = i % 11 / 10; if (i % 5 == 0) { const g = a.getContext('2d'); g.fillStyle = '#' + i * 11; g.fillRect(i, 9, 20, 20) }`, "dccd"},
		{"both", "", `a.style.opacity = 1 - i % 11 / 10; b.style.opacity = i % 11 / 10`, "dccd"},
		{"their box", "", `o.style.opacity = i % 11 / 10`, "dccd"},
		{"moving", "", `o.style.transform = 'translate(' + 5 * i + 'px, 3px)'`, "dccd"},
		{"growing", "", `b.style.transform = 'scale(' + (1 + i / 20) + ')'`, "dccd"},
		{"turning", "", `b.style.transform = 'rotate(' + i + 'deg)'`, "dcd"}, // (it is in tiles, without what is below it)

		{"filtered", "filter:hue-rotate(90deg)", `b.style.opacity = i % 11 / 10`, "d"},
		{"blended", "", `b.style.opacity = i % 11 / 10; b.style.mixBlendMode = 'screen'`, "d"},
		{"once", "", `b.style.opacity = .5`, "d"},
		{"with the layout", "", `o.style.left = 40 + i + 'px'`, "d"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, p := newTestPage(t)
			p.SetViewport(420, 330)
			loadHTML(t, p, fmt.Sprintf(page, c.style))
			cp := p.NewCompositor(nil)
			cp.pause = time.Hour
			// Finish offscreen prefetch on each step so a newly added tile
			// cannot be mistaken for a repaint caused by the next fade.
			o := CompositeOptions{Scale: 2, Live: true, Canvases: true, Budget: time.Minute}
			w := newTestWindow(t)
			for i := range 15 {
				if got := eval(t, p, fmt.Sprintf(`{ const i = %d; %s }`, i, c.step)); strings.HasPrefix(got, "ERR") {
					t.Fatal(got)
				}
				f, err := cp.Frame(o)
				if err != nil {
					t.Fatal(err)
				}
				w.apply(f)
				w.check(p, fmt.Sprintf("%s, step %d", c.name, i))
				if c.layers != "d" && c.name != "turning" && i > canvasBusy+2 && len(f.Tiles) > 0 {
					t.Errorf("step %d paints %d tiles", i, len(f.Tiles))
				}
			}
			got := ""
			for _, l := range w.layers {
				got += string("dfsvc"[l.Kind])
			}
			if got != c.layers {
				t.Errorf("layers %q, want %q", got, c.layers)
			}
		})
	}
}

// TestCompositorCanvasFadesSlowly has frames that take longer than canvasPause.
func TestCompositorCanvasFadesSlowly(t *testing.T) {
	cp := &Compositor{pause: canvasPause}
	n, now := &html.Node{}, time.Now()
	for i := range 6 {
		if got := cp.canvasChanged(n, now); got {
			t.Fatalf("busy after change %d, %v apart", i+1, canvasPause+time.Millisecond)
		}
		now = now.Add(canvasPause + time.Millisecond)
	}
	cp.took = time.Second
	busy := 0
	for range 6 {
		now = now.Add(cp.took + 10*time.Millisecond)
		for range 2 { // (its bitmap and its opacity)
			if cp.canvasChanged(n, now) {
				busy++
			}
		}
	}
	if busy != 1 || !cp.canvases[n].layer {
		t.Errorf("found to be busy %d times", busy)
	}
}
