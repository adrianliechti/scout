package browser

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"testing"
	"time"
)

// Icon buttons often move the label out of view with text-indent. It
// still contributes to the intrinsic size of an auto-width button.
func TestInputButtonTextIndent(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(160, 120)
	loadHTML(t, p, `<!doctype html><style>
		body { margin:0 }
		input { display:block; appearance:none; padding:0; border:0; height:24px; width:100px;
			background:white; color:black; font:16px Arial }
		</style>
		<input type=submit value=Send style="text-indent:9999px">
		<input type=reset value=Reset style="text-indent:-9999px">
		<input type=button value=Go style="text-indent:30%; text-align:start">
		<input id=a type=button value=Go style="width:auto">
		<input id=b type=button value=Go style="width:auto; text-indent:15px">`)
	if got := eval(t, p, "b.offsetWidth - a.offsetWidth"); got != "15" {
		t.Errorf("intrinsic width difference = %s, want 15", got)
	}
	for _, scale := range []int{1, 2} {
		im, err := p.ScreenshotImage(t.Context(), ScreenshotOptions{Scale: float64(scale)})
		if err != nil {
			t.Fatal(err)
		}
		left := im.Bounds().Dx()
		for y := range 72 * scale {
			for x := range im.Bounds().Dx() {
				if im.RGBAAt(x, y).R < 128 {
					if y < 48*scale {
						t.Fatalf("%dx: unexpected label at %d,%d", scale, x, y)
					}
					left = min(left, x)
				}
			}
		}
		if left < 30*scale || left > 33*scale {
			t.Errorf("%dx: indented label starts at %d", scale, left)
		}
	}
}

// A custom switch uses the checkbox for its track and ::after for its
// sliding thumb. Clicking the thumb should toggle the checkbox itself.
func TestCheckboxSwitch(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(80, 40)
	loadHTML(t, p, `<!doctype html><style>
		body { margin:0; display:flex }
		input { appearance:none; position:relative; margin:0; flex:none;
			width:36px; height:21px; border-radius:99px; background:#5a5a5a }
		input:checked { background:#3774cb }
		input::after { content:""; display:block; width:17px; height:17px;
			margin:2px; border-radius:50%; background:white }
		input:checked::after { transform:translateX(15px) }
		</style><input id=s type=checkbox role=switch checked>`)
	step := newLookSteps(t, p)
	check := func(left, right color.RGBA) {
		t.Helper()
		for _, scale := range []int{1, 2} {
			im, err := p.ScreenshotImage(t.Context(), ScreenshotOptions{Scale: float64(scale)})
			if err != nil {
				t.Fatal(err)
			}
			l, r := im.RGBAAt(10*scale, 10*scale), im.RGBAAt(25*scale, 10*scale)
			if l != left || r != right {
				t.Errorf("%dx switch: left %v, right %v, want %v, %v", scale, l, r, left, right)
			}
		}
	}
	blue, gray, white := color.RGBA{55, 116, 203, 255}, color.RGBA{90, 90, 90, 255}, color.RGBA{255, 255, 255, 255}
	step("checked", true, func() {})
	check(blue, white)
	step("off", true, func() { click(t, p, 25, 10) })
	expect(t, p, "s.checked", "false")
	check(white, gray)
	step("on", true, func() { click(t, p, 10, 10) })
	check(blue, white)
}

// A native checkbox has its own size. A grid takes its width from the
// tracks. Without the native appearance both dimensions fit the content.
func TestCheckableAppearance(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><style>
		input { display:block; margin:0 }
		input::before { content:""; display:block; width:24px; height:17px; margin:2px }
		.custom input { appearance:none }
		</style><input type=checkbox><input type=radio style="display:grid">`)
	const sizes = `Array.from(document.querySelectorAll("input"), el => el.offsetWidth + "x" + el.offsetHeight).join()`
	expect(t, p, sizes, "13x13,28x13")
	expect(t, p, `document.body.className = "custom"; `+sizes, "28x21,28x21")
	expect(t, p, `document.body.className = ""; `+sizes, "13x13,28x13")
	expect(t, p, `const box = document.querySelector("input"); box.style.display = "contents"; getComputedStyle(box).display`, "none")
}

// newLookSteps returns a function that does something to p's document and
// checks that both renderers then show what a new picture shows, and whether
// it changed.
func newLookSteps(t *testing.T, p *Page) func(name string, change bool, do func()) {
	t.Helper()
	r := p.NewRenderer(nil)
	cp := p.NewCompositor(nil)
	w := newTestWindow(t)
	var last []byte
	return func(name string, change bool, do func()) {
		t.Helper()
		do()
		f, err := r.Render(RenderOptions{Live: true})
		if err != nil {
			t.Fatal(err)
		}
		frame, err := cp.Frame(CompositeOptions{Live: true})
		if err != nil {
			t.Fatal(err)
		}
		w.apply(frame)
		shot, err := p.ScreenshotImage(context.Background(), ScreenshotOptions{})
		if err != nil {
			t.Fatal(err)
		}
		for what, im := range map[string]*image.RGBA{"viewport": f.Image, "tiles": w.compose(0, 0)} {
			if n, worst := diffRGBA(shot, im, 8); n > 0 { // (rounding, where antialiased edges meet tiles)
				t.Errorf("%s: %d channels of the %s differ from a new picture (worst %d)", name, n, what, worst)
			}
		}
		if same := bytes.Equal(shot.Pix, last); same == change && last != nil {
			t.Errorf("%s: changed %v, want %v", name, !same, change)
		}
		last = bytes.Clone(shot.Pix)
	}
}

// What changes a control's look repaints it, in both renderers as in a
// new picture.
func TestControlLookChanges(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(300, 260)
	loadHTML(t, p, `<!doctype html><style>
		body{margin:0}body>*{position:absolute;margin:0;left:20px}
		.t{appearance:none}.t::-webkit-slider-runnable-track{height:6px;background:#ccc}
		.t::-webkit-slider-thumb{appearance:none;width:12px;height:12px;background:red}
		.t:hover::-webkit-slider-thumb{background:blue;box-shadow:0 0 0 8px #00f3}
		.big::-webkit-slider-thumb{width:20px;height:20px;background:green}
		.g::-webkit-slider-runnable-track{background:gold}
		.p{appearance:none}.p::-webkit-progress-value{background:teal}.q::-webkit-progress-value{background:purple}.q::-webkit-progress-bar{border-radius:9px}
	</style><input type=range id=a style="top:10px"><input type=range id=b class=t style="top:50px"><input type=checkbox id=c style="top:90px"><input type=radio id=r style="top:110px">
	<button id=d style="top:130px;width:60px;height:20px"></button><progress id=e class=p value=.3 style="top:160px"></progress><progress id=f value=.3 style="top:190px"></progress><meter id=m value=.3 style="top:220px"></meter>`)
	step := newLookSteps(t, p)
	js := func(src string) func() { return func() { eval(t, p, src+"; 0") } }
	m := &testMouse{t: t, p: p}
	mouse := func(typ string, x, y float64) func() {
		in := MouseInit{}
		if typ != "mouseMoved" {
			in.ClickCount = 1
		}
		return func() { m.event(typ, x, y, in) }
	}
	step("first", true, func() {})
	for _, at := range [][2]float64{{85, 18}, {85, 53}, {27, 97}, {27, 117}, {50, 140}} {
		step("hover", true, mouse("mouseMoved", at[0], at[1]))
		step("press", at[1] != 53, mouse("mousePressed", at[0], at[1]))
		step("release", at[1] != 53, mouse("mouseReleased", at[0], at[1]))
	}
	step("leave", true, mouse("mouseMoved", 290, 250))
	step("blur", false, js(`document.activeElement.blur()`))
	step("checked", true, js(`c.checked = !c.checked`))
	step("indeterminate", true, js(`c.indeterminate = true`))
	step("value", true, js(`a.value = 80; b.value = 20`))
	step("thumb class", true, js(`b.classList.add('big')`))
	step("track class", true, js(`b.classList.add('g')`))
	step("progress class", true, js(`e.classList.add('q')`))
	step("no class", true, js(`b.className = 't'; e.className = 'p'`))
	step("progress value", true, js(`e.value = f.value = m.value = .7`))
	step("disabled", true, js(`for (const x of [a, c, r, d]) x.disabled = true`))
	step("accent", true, js(`document.body.style.accentColor = 'red'`))
	step("dark", true, js(`document.documentElement.style.colorScheme = 'dark'`))

	// the bar without a value moves, while it is in view
	later := func() {
		if err := p.Do(func(c *Context) { b := &c.lyState().busy; b.start = b.start.Add(-300 * time.Millisecond) }); err != nil {
			t.Fatal(err)
		}
	}
	step("no value", true, js(`f.removeAttribute('value')`))
	cp := p.NewCompositor(nil)
	frames := func() bool {
		later()
		f, err := cp.Frame(CompositeOptions{Live: true})
		if err != nil {
			t.Fatal(err)
		}
		return f.Changed()
	}
	frames()
	if !frames() || !frames() {
		t.Error("the bar does not move")
	}
	js(`f.style.top = '4000px'`)()
	frames()
	if frames() {
		t.Error("a bar out of view repaints")
	}
	js(`f.style.top = '190px'; f.value = 1`)()
	frames()
	if frames() {
		t.Error("a bar with a value moves")
	}
}

// What changes a background clipped to text, the text's fill and stroke,
// list markers and list images repaints them.
func TestTextLookChanges(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(300, 320)
	loadHTML(t, p, `<!doctype html><style>
		body{margin:8px;font:bold 24px/30px sans-serif}p,ul{margin:0}ul{padding-left:50px}
		.g{background:linear-gradient(90deg,red,blue) text;color:transparent}
		.blue::marker{color:blue}.big::marker{font-size:40px}.text::marker{content:"q "}.none::marker{content:none}.none b::before{content:"n"}
		.fill{-webkit-text-fill-color:green}.stroke{-webkit-text-stroke:1px gold}.under{text-decoration:underline}.first{paint-order:stroke}
	</style><p class=g id=a>one <b id=b>two</b> <span id=s style="position:relative">three</span></p><p id=f>fill</p>
	<ul><li id=l>item<li id=m style="list-style:inside">inside</ul><details id=d><summary>Sum</summary>det</details>`)
	step := newLookSteps(t, p)
	js := func(src string) func() { return func() { eval(t, p, src+"; 0") } }
	step("first", true, func() {})
	step("text", true, js(`b.textContent = 'other'`))
	step("opacity", false, js(`b.style.opacity = '.3'`))
	step("moved", true, js(`s.style.left = '30px'`))
	step("color", true, js(`b.style.color = 'gold'`))
	step("hidden", true, js(`s.style.visibility = 'hidden'`))
	step("no clip", true, js(`a.className = ''`))
	step("clip", true, js(`a.className = 'g'`))
	step("fill", true, js(`f.className = 'fill'`))
	step("underline", true, js(`f.className = 'fill under'`))
	step("stroke", true, js(`f.className = 'fill under stroke'`))
	step("order", true, js(`f.className = 'fill under stroke first'`))
	for _, id := range []string{"l", "m"} {
		for _, class := range []string{"blue", "blue big", "big", "text", "blue text", "none", ""} {
			step(id+" "+class, true, js(id+`.className = '`+class+`'`))
		}
		step(id+" type", true, js(id+`.style.listStyleType = 'square'`))
		step(id+" color", true, js(id+`.style.color = 'teal'`))
		step(id+" string", true, js(id+`.style.listStyleType = '"- "'`))
	}
	step("open", true, js(`d.open = true`))
	step("rtl", true, js(`document.body.dir = 'rtl'`))
}
