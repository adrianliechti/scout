package browser

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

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
		{"overlay", fmt.Sprintf(canvas, "") + overlay, draw, "dcd", []string{
			`o.textContent = 'other text'`, `o.style.top = '60px'`, `c.style.marginLeft = '17px'`, `c.style.width = '333px'`, `c.width = 100`, `c.height = 77`,
			`scrollTo(0, 60)`, `scrollTo(0, 0)`, `o.remove()`}},
		{"background below", `<div style="background:linear-gradient(red, blue);padding:10px">` + fmt.Sprintf(canvas, "border:3px solid; padding: 5px; background: #ff0") + `</div>`, draw, "dc", []string{`c.style.background = 'none'`}},
		{"fixed", fmt.Sprintf(canvas, "position:fixed;left:30px;top:10px") + overlay, draw, "dfcd", []string{`scrollTo(0, 80)`}}, // (its box is below it)
		{"in a fixed box", `<div style="position:fixed;left:30px;top:10px;background:#cde">` + fmt.Sprintf(canvas, "") + `<b>text</b></div>`, draw, "dfcf", []string{`scrollTo(0, 80)`}},
		{"scaled", fmt.Sprintf(canvas, "transform:translate(20px,10px) scale(1.2,.9)"), draw, "dc", nil},
		{"two", fmt.Sprintf(canvas, "") + `<canvas id=d width=200 height=200></canvas>` + overlay, draw + `; const one = draw; draw = () => { one(); one('d') }`, "dcdcd", nil},
		{"inside a clip", `<div style="overflow:hidden;width:400px">` + fmt.Sprintf(canvas, "") + `</div>`, draw, "dc", []string{`c.parentNode.style.width = '100px'`}},

		{"clipped", `<div style="overflow:hidden;width:200px">` + fmt.Sprintf(canvas, "") + `</div>`, draw, "d", []string{`c.parentNode.style.width = '400px'`}},
		{"round", fmt.Sprintf(canvas, "border-radius:20px"), draw, "d", nil},
		{"in a round clip", `<div style="overflow:hidden;border-radius:30px;width:300px">` + fmt.Sprintf(canvas, "") + `</div>`, draw, "d", nil},
		{"turned", fmt.Sprintf(canvas, "transform:rotate(5deg)"), draw, "d", nil},
		{"mirrored", fmt.Sprintf(canvas, "transform:scaleX(-1)"), draw, "d", nil},
		{"translucent", `<div style="opacity:.5">` + fmt.Sprintf(canvas, "") + `</div>`, draw, "d", []string{`c.parentNode.style.opacity = 1`}},
		{"filtered", fmt.Sprintf(canvas, "filter:invert(1)"), draw, "d", nil},
		{"under a backdrop filter", fmt.Sprintf(canvas, "") + `<div style="position:absolute;left:20px;top:30px;width:120px;height:50px;backdrop-filter:blur(3px)"></div>`, draw, "d", nil},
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
			_, p := newTestPage(t)
			p.SetViewport(420, 330)
			loadHTML(t, p, `<!DOCTYPE html><body style="margin:0;height:3000px">`+c.body+`<script>`+c.script+`</script>`)
			cp := p.NewCompositor(nil)
			cp.pause = time.Hour // (however slow the machine is)
			rare := c.name == "drawn now and then"
			if rare {
				cp.pause = -1
			}
			w := newTestWindow(t)
			o := CompositeOptions{Scale: 2, Live: true, Canvases: c.name != "not asked for"}
			frame := func(script string) CompositorFrame {
				if got := eval(t, p, script); strings.HasPrefix(got, "ERR") {
					t.Fatal(got)
				}
				if c.name == "webgl" { // (it shows what was drawn at the end of the page's frame)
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
			case "inside a clip", "translucent", "clipped":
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
