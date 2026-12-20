package browser

import (
	"image/color"
	"testing"
	"time"
)

func TestTextareaEditing(t *testing.T) {
	p := inputTestPage(t, `<!doctype html><body style="margin:0">
	<textarea id="field" rows="1" style="display:block;font:16px/24px monospace;width:250px;
		field-sizing:content;padding:16px;border:0;transform:translateX(10px)"></textarea>
	<script>
	const el=document.querySelector("textarea");
	el.focus();
	el.onkeydown = e => { if (e.key === "Enter" && !e.shiftKey) e.preventDefault() };
	const edits = [];
	el.oninput = e => edits.push(e.inputType);
	</script>`)
	_ = p.Do(func(c *Context) {
		c.InsertText("first  row")
		k := KeyInit{Key: "Enter", Code: "Enter", Text: "\r", KeyCode: 13}
		c.KeyDown(k)
		k.Modifiers = 8
		c.KeyDown(k)
	})
	expectEval(t, p, [][2]string{
		{`el.offsetHeight`, "80"},
		{`el.value`, "first  row\n"},
		{`edits.join()`, "insertText,insertLineBreak"},
	})
	_ = p.Do(func(c *Context) {
		c.InsertText("second")
		// Drag backwards from the end of the second line to its start.
		c.MouseEvent("mousePressed", MouseInit{X: 180, Y: 52, ClickCount: 1})
		c.MouseEvent("mouseMoved", MouseInit{X: 26, Y: 52, Buttons: 1})
		c.MouseEvent("mouseReleased", MouseInit{X: 26, Y: 52, ClickCount: 1})
	})
	expectEval(t, p, [][2]string{
		{`el.value.slice(el.selectionStart,el.selectionEnd)`, "second"},
		{`el.selectionDirection`, "backward"},
	})
	_ = p.Do(func(c *Context) {
		c.KeyDown(KeyInit{Key: "x", Text: "x"})
		c.KeyDown(KeyInit{Key: "ArrowUp"})
		c.KeyDown(KeyInit{Key: "ArrowRight", Modifiers: 8})
	})
	expectEval(t, p, [][2]string{
		{`el.value`, "first  row\nx"},
		{`el.value.slice(el.selectionStart,el.selectionEnd)`, "i"},
	})
	_ = p.Do(func(c *Context) {
		c.MouseEvent("mousePressed", MouseInit{X: 38, Y: 24, ClickCount: 2})
		c.MouseEvent("mouseReleased", MouseInit{X: 38, Y: 24, ClickCount: 2})
		c.InsertText("new")
	})
	if got := eval(t, p, "el.value"); got != "new  row\nx" {
		t.Fatal(got)
	}
}

func TestTextFieldGraphemes(t *testing.T) {
	p := inputTestPage(t, `<input id="field"><script>const el=document.querySelector("input");el.focus()</script>`)
	_ = p.Do(func(c *Context) {
		c.InsertText("a👩🏽‍💻e\u0301b")
		c.KeyDown(KeyInit{Key: "ArrowLeft"})
		c.KeyDown(KeyInit{Key: "Backspace"})
		c.KeyDown(KeyInit{Key: "ArrowLeft", Modifiers: 8})
	})
	expectEval(t, p, [][2]string{
		{`el.value`, "a👩🏽‍💻b"},
		{`el.value.slice(el.selectionStart,el.selectionEnd)`, "👩🏽‍💻"},
	})
	_ = p.Do(func(c *Context) {
		c.KeyDown(KeyInit{Key: "Delete"})
		c.KeyDown(KeyInit{Key: "a", Modifiers: 4})
		c.InsertText("ok")
	})
	if got := eval(t, p, "el.value"); got != "ok" {
		t.Fatal(got)
	}
}

func TestFieldSelectionDrag(t *testing.T) {
	p := inputTestPage(t, `<body style="margin:0"><input value="hello" style="font:16px/20px monospace;border:0;padding:0;display:block">
	<script>
	const el=document.querySelector("input");
	el.focus();
	el.select();
	let dragged="";
	el.ondragstart=e=>dragged=e.dataTransfer.getData("text/plain");
	</script>`)
	_ = p.Do(func(c *Context) {
		c.MouseEvent("mousePressed", MouseInit{X: 10, Y: 10, ClickCount: 1})
		c.MouseEvent("mouseMoved", MouseInit{X: 60, Y: 50, Buttons: 1})
		c.MouseEvent("mouseReleased", MouseInit{X: 60, Y: 50, ClickCount: 1})
	})
	if got := eval(t, p, "dragged"); got != "hello" {
		t.Errorf("dragged %q", got)
	}
	_ = p.Do(func(c *Context) {
		c.MouseEvent("mousePressed", MouseInit{X: 10, Y: 10, ClickCount: 1})
		c.MouseEvent("mouseReleased", MouseInit{X: 10, Y: 10, ClickCount: 1})
		c.InsertText("!")
	})
	if got := eval(t, p, "el.value"); got != "h!ello" {
		t.Fatal(got)
	}
}

func TestPasswordGraphemes(t *testing.T) {
	p := inputTestPage(t, `<input id="field" type="password" placeholder="👩🏽‍💻" maxlength="8">
	<script>document.querySelector("input").focus()</script>`)
	_ = p.Do(func(c *Context) {
		n := c.byID("field")
		c.lyBox(n)
		c.InsertText("👩🏽‍💻")
		if line := c.lyBox(n).Field.Lines[0]; line.Text != "•" || line.End != 7 {
			t.Fatalf("masked text %q, length %d", line.Text, line.End)
		}
		c.InsertText("😃")
		if value := c.controlValue(n); value != "👩🏽‍💻" {
			t.Errorf("maxlength split a surrogate pair: %q", value)
		}
		c.KeyDown(KeyInit{Key: "Backspace"})
		if value := c.controlValue(n); value != "" {
			t.Errorf("backspace left %q", value)
		}
	})
}

func TestCaretAndSelectionFrames(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(230, 110)
	if err := p.SetContent(t.Context(), `<!doctype html><style>body{margin:0} textarea{display:block;width:200px;padding:10px;border:none;
		font:16px/24px monospace;caret-color:red;background:white}</style>
	<textarea placeholder="   "></textarea><script>const el=document.querySelector("textarea");el.focus()</script>`); err != nil {
		t.Fatal(err)
	}
	cp, r := p.NewCompositor(nil), p.NewRenderer(nil)
	w := newTestWindow(t)
	frame := func(age time.Duration, changed bool) color.RGBA {
		t.Helper()
		_ = p.Do(func(c *Context) { c.caretSince = time.Now().Add(-age) })
		f, err := cp.Frame(CompositeOptions{Scale: 2, Live: true})
		if err != nil {
			t.Fatal(err)
		}
		w.apply(f)
		v, err := r.Render(RenderOptions{Scale: 2, Live: true})
		if err != nil {
			t.Fatal(err)
		}
		if f.Changed() != changed || v.Changed() != changed {
			t.Fatalf("change: compositor %v, renderer %v, want %v", f.Changed(), v.Changed(), changed)
		}
		a, b := w.compose(0, 0).RGBAAt(20, 44), v.Image.RGBAAt(20, 44)
		if a != b {
			t.Fatalf("compositor %v, renderer %v", a, b)
		}
		return a
	}
	white, red := color.RGBA{255, 255, 255, 255}, color.RGBA{255, 0, 0, 255}
	if got := frame(0, true); got != red {
		t.Errorf("caret: %v", got)
	}
	frame(0, false)
	if got := frame(600*time.Millisecond, true); got != white {
		t.Errorf("hidden: %v", got)
	}
	if got := frame(time.Second, true); got != red {
		t.Errorf("second blink: %v", got)
	}
	eval(t, p, `el.value="   ";el.setSelectionRange(0,2)`)
	if got := frame(0, true); got.B <= got.R {
		t.Errorf("selection: %v", got)
	}
	frame(600*time.Millisecond, false)
	eval(t, p, `el.blur()`)
	if got := frame(0, true); got != white {
		t.Errorf("blur: %v", got)
	}
}

func TestFieldSizingAndScroll(t *testing.T) {
	p := inputTestPage(t, `<textarea rows="1" style="display:block;field-sizing:content;width:55px;max-height:40px;font:16px/20px monospace;border:0;padding:0"></textarea>
	<script>const el=document.querySelector('textarea');el.focus()</script>`)
	_ = p.Do(func(c *Context) { c.InsertText("abcdefg\r\nlast") })
	if _, err := p.NewRenderer(nil).Render(RenderOptions{Live: true}); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{
		{`el.value`, "abcdefg\nlast"},
		{`el.offsetHeight`, "40"},
		{`el.scrollHeight`, "60"},
		{`el.scrollTop`, "20"},
	})
}

func TestVerticalTextLabel(t *testing.T) {
	p := inputTestPage(t, `<div style="display:flex;flex-direction:column;align-items:center;width:28px;height:120px">
	<span id="label" style="font:12px/16px Arial;writing-mode:vertical-rl;rotate:180deg;white-space:nowrap;overflow:hidden">Artifacts</span></div>`)
	_ = p.Do(func(c *Context) {
		n := c.byID("label")
		b := c.lyBox(n)
		if b == nil || b.W != 16 || b.H < 35 {
			t.Errorf("bad label geometry: %v", c.box(n))
			return
		}
		if fr := b.Children[0].Frags; len(fr) != 1 || !fr[0].Vertical || fr[0].H < 35 || fr[0].W > 16 {
			t.Errorf("label text should run down one vertical line: %+v", fr)
		}
		// rotate: 180deg turns the line to read bottom to top
		if x := b.Children[0].Xform(); x.A > -0.99 || x.D > -0.99 {
			t.Errorf("label should read bottom to top: %+v", x)
		}
	})
}
