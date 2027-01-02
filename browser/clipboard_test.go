package browser

import (
	"errors"
	"reflect"
	"runtime"
	"testing"
	"time"
	"weak"
)

func TestClipboardReleasedWithBrowser(t *testing.T) {
	w := func() weak.Pointer[Browser] {
		b := New(Options{})
		defer b.Close()
		b.SetPermission("clipboard-read", "granted")
		b.SetClipboard("browser-local")
		return weak.Make(b)
	}()
	for range 100 {
		runtime.GC()
		if w.Value() == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("clipboard or permissions retained a closed browser")
}

func TestClipboardEditing(t *testing.T) {
	p := inputTestPage(t, `<textarea maxlength="6">A🍎BC</textarea><script>
	const el = document.querySelector("textarea"), events = [];
	el.focus(); el.setSelectionRange(1,3);
	let saved;
	for (const type of ["copy","cut","paste","beforeinput","input"]) {
		el.addEventListener(type, e => {
			if (!e.isTrusted || !e.bubbles || !e.composed || e.cancelable !== (type !== "input")) events.push("invalid");
			if (type === "paste") {
				saved = e.clipboardData;
				saved.setData("text/plain","ignored");
				events.push(saved.getData("text/html"),saved.getData("text/plain"),saved.files[0].name);
			}
			events.push(type + (e.inputType ? "/" + e.inputType : ""));
		});
	}
	</script>`)
	if err := p.Do(func(c *Context) {
		if got := c.Copy(); string(got["text/plain"]) != "🍎" {
			t.Errorf("copy = %q", got)
		}
		if got := c.Cut(); string(got["text/plain"]) != "🍎" {
			t.Errorf("cut = %q", got)
		}
		c.Paste(ClipboardItem{"text/plain": []byte("x\r\nyz"), "text/html": []byte("<b>x</b>"), "image/png": {1, 2, 3}})
	}); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{
		{"events.join('|')", "copy|cut|beforeinput/deleteByCut|input/deleteByCut|<b>x</b>|x\r\nyz|image.png|paste|beforeinput/insertFromPaste|input/insertFromPaste"},
		{"el.value", "Ax\nyBC"},
		{"[el.selectionStart,el.selectionEnd].join()", "4,4"},
		{"saved.types.length + ':' + saved.files.length", "0:0"},
	})
	if got := p.b.Clipboard(); got != "🍎" {
		t.Errorf("paste changed browser-local clipboard to %q", got)
	}
}

func TestClipboardCancellation(t *testing.T) {
	p := inputTestPage(t, `<input value="abc"><script>
	const el = document.querySelector('input');
	el.focus(); el.select();
	el.oncopy = e => {
		e.clipboardData.setData("text","copy");
		e.clipboardData.setData("text/html","<i>copy</i>");
		e.clipboardData.setData("application/x-foo","123");
		e.preventDefault();
	};
	el.oncut = el.onpaste = e => e.preventDefault();
	let edits = 0;
	el.onbeforeinput = e => { edits++; e.preventDefault(); };
	</script>`)
	if err := p.Do(func(c *Context) {
		got := c.Copy()
		want := ClipboardItem{"text/plain": []byte("copy"), "text/html": []byte("<i>copy</i>"), "application/x-foo": []byte("123")}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("custom copy = %q, want %q", got, want)
		}
		if got := c.Cut(); got != nil {
			t.Errorf("canceled cut = %q", got)
		}
		c.Paste(want)
	}); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{{"el.value", "abc"}, {"edits", "0"}})
	eval(t, p, "el.oncut = el.onpaste = null")
	if err := p.Do(func(c *Context) {
		if got := c.Cut(); string(got["text/plain"]) != "abc" {
			t.Errorf("cut before canceled deletion = %q", got)
		}
		c.Paste(ClipboardItem{"text/plain": []byte("xyz")})
	}); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{{"el.value", "abc"}, {"edits", "2"}})
}

func TestClipboardProtectedFields(t *testing.T) {
	p := inputTestPage(t, `<input type=password value="secret"><input readonly value="read only">
	<script>const [pw,ro]=document.querySelectorAll("input"); pw.focus(); pw.select()</script>`)
	p.b.SetClipboard("keep")
	if err := p.Do(func(c *Context) {
		if c.Copy() != nil || c.Cut() != nil || c.selectedFieldText(c.keyTarget()) != "" {
			t.Error("password can be copied, cut or dragged")
		}
	}); err != nil {
		t.Fatal(err)
	}
	if p.b.Clipboard() != "keep" {
		t.Error("password overwrote clipboard")
	}
	eval(t, p, "ro.focus();ro.select()")
	if err := p.Do(func(c *Context) {
		if got := c.Copy(); string(got["text/plain"]) != "read only" || c.Cut() != nil {
			t.Errorf("read-only field: copy = %q or cut succeeded", got)
		}
		c.Paste(ClipboardItem{"text/plain": []byte("oops")})
	}); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{{"pw.value", "secret"}, {"ro.value", "read only"}})
}

func TestClipboardEditableRange(t *testing.T) {
	p := inputTestPage(t, `<div contenteditable>one <b>two</b> three</div><script>
	const host=document.querySelector("div"), sel=getSelection(), events=[];
	host.focus(); sel.selectAllChildren(host.querySelector("b"));
	host.onbeforeinput = host.oninput = e => {
		if (e.inputType === "insertFromPaste") events.push(e.type + "/" + e.dataTransfer.getData("text/html"));
	};
	</script>`)
	if err := p.Do(func(c *Context) {
		c.Paste(ClipboardItem{"text/plain": []byte("new"), "text/html": []byte("<b>new</b>")})
		c.InsertText("!")
	}); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{
		{"host.innerHTML", "one <b>new!</b> three"},
		{"events.join()", "beforeinput/<b>new</b>,input/<b>new</b>"},
	})
}

func TestClipboardFocusedFrame(t *testing.T) {
	p := inputTestPage(t, `<iframe srcdoc="<input value=before>"></iframe>`)
	eval(t, p, "const el=document.querySelector('iframe').contentDocument.querySelector('input');el.focus()")
	if err := p.Do(func(c *Context) {
		c.KeyDown(KeyInit{Key: "a", Modifiers: 4})
		if got := c.Copy(); string(got["text/plain"]) != "before" {
			t.Errorf("frame copy = %q", got)
		}
		c.Paste(ClipboardItem{"text/plain": []byte("after")})
		c.KeyDown(KeyInit{Key: "!", Text: "!"})
	}); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{{"el.value", "after!"}})
}

func TestAsyncClipboardFormats(t *testing.T) {
	p := inputTestPage(t, "<p>clipboard</p>")
	p.b.SetPermission("clipboard-read", "granted")
	eval(t, p, `var result;
	navigator.clipboard.write([new ClipboardItem({
		"text/plain": "hello", "text/html": Promise.resolve("<b>hello</b>"),
		"image/png": new Blob([new Uint8Array([0,255,1])], {type:"image/png"})
	})]).then(() => navigator.clipboard.read()).then(([item]) => Promise.all([
		item.getType("text/html").then(b => b.text()),
		item.getType("image/png").then(b => b.arrayBuffer()).then(b => new Uint8Array(b).join()),
		navigator.clipboard.readText(),
	])).then(values => result = values.join("|")).catch(e => result=String(e))`)
	waitFor(t, p, "result", "<b>hello</b>|0,255,1|hello")
	p.b.SetPermission("clipboard-read", "denied")
	eval(t, p, `navigator.clipboard.read().then(() => result="unexpected read", e => result=e.name)`)
	waitFor(t, p, "result", "NotAllowedError")
}

func TestScriptClipboardWriter(t *testing.T) {
	p := inputTestPage(t, `<input value="selected"><button onclick="window.result=navigator.clipboard.writeText('button')">Copy</button>`)
	p.b.SetClipboard("keep")
	p.SetClipboardWriter(func(item ClipboardItem) error {
		t.Errorf("unexpected write to window: %q", item)
		return nil
	})
	denied := func(expr string) {
		t.Helper()
		if got := evalWait(t, p, expr+`.then(() => 'wrote', e => e.name)`); got != "NotAllowedError" {
			t.Errorf("%s: %s", expr, got)
		}
	}
	// A script-generated click must not give the page clipboard access.
	eval(t, p, `document.querySelector('button').click()`)
	denied("result")
	expect(t, p, `const field = document.querySelector("input"); field.select(); document.execCommand("cut")`, "false")
	expect(t, p, "field.value", "selected")
	if err := p.Do(func(c *Context) { c.UserGesture() }); err != nil {
		t.Fatal(err)
	}
	p.SetVisible(false)
	denied(`navigator.clipboard.write([new ClipboardItem({"text/plain":"hidden"})])`)
	p.SetVisible(true)
	p.b.SetPermission("clipboard-write", "denied")
	denied(`navigator.clipboard.writeText("denied")`)
	expect(t, p, `document.execCommand("copy")`, "false")
	if got := p.b.Clipboard(); got != "keep" {
		t.Errorf("blocked copy changed browser clipboard to %q", got)
	}
}

func TestClipboardWriteFailure(t *testing.T) {
	p := inputTestPage(t, `<textarea>original</textarea>`)
	p.b.SetClipboard("keep")
	p.SetClipboardWriter(func(ClipboardItem) error { return errors.New("busy") })
	eval(t, p, `const field = document.querySelector('textarea'); field.select()`)
	if err := p.Do(func(c *Context) {
		if c.Cut() != nil {
			t.Error("window cut succeeded")
		}
		c.UserGesture()
	}); err != nil {
		t.Fatal(err)
	}
	expect(t, p, `document.execCommand("cut")`, "false")
	expect(t, p, "field.value", "original")
	if got := evalWait(t, p, `navigator.clipboard.writeText('no').then(() => 'wrote', e => e.name)`); got != "NotAllowedError" {
		t.Errorf("writeText: %s", got)
	}
	if got := p.b.Clipboard(); got != "keep" {
		t.Errorf("failed write changed browser clipboard to %q", got)
	}
}

func TestClipboardBinaryAndText(t *testing.T) {
	p := inputTestPage(t, `<body><script>
	let result;
	document.oncopy = e => {
		e.preventDefault();
		e.clipboardData.setData("text/plain", "fallback");
		e.clipboardData.setData("application/x-label", "Résumé");
		e.clipboardData.items.add(new File([new Uint8Array([255, 31, 128])], "bytes", {type:"application/x-data"}));
	};
	document.onpaste = e => {
		const dt = e.clipboardData, file = dt.files[0];
		const types = [dt.getData("text"), dt.getData("application/x-label"), file.type];
		file.arrayBuffer().then(buf => result = types.concat(new Uint8Array(buf).join()).join("|"));
	};
	</script>`)
	if err := p.Do(func(c *Context) {
		item := c.Copy()
		c.Paste(item)
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, p, "result", "fallback|Résumé|application/x-data|255,31,128")
}
