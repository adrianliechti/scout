package browser

import (
	"context"
	"strings"
	"testing"
	"time"
)

// inputPage loads a page that logs events of some types at elements with
// an id in L.
func inputPage(t *testing.T, body, types string) *Page {
	t.Helper()
	_, p := newTestPage(t)
	p.SetViewport(1280, 720)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><meta charset=utf-8><style>body{margin:8px;font:16px Arial}</style><script>window.L = [];
		for (const x of '`+types+`'.split(' ').filter(Boolean)) addEventListener(x, (e) => L.push(e.type + (e.key ? '=' + e.key : '') + (e.inputType ? '=' + e.inputType : '') + '@' + (e.target.id || e.target.nodeName || 'window')), true)</script>`+body); err != nil {
		t.Fatal(err)
	}
	return p
}

// press presses keys, named as in DOM's KeyboardEvent.key with their
// modifiers (Shift+Tab); a single character types it.
func press(t *testing.T, p *Page, keys ...string) {
	t.Helper()
	for _, name := range keys {
		k := testKey(name)
		if err := p.Do(func(c *Context) { c.KeyDown(k) }); err != nil {
			t.Fatal(err)
		}
		_ = p.Do(func(c *Context) { c.KeyUp(k) })
	}
}

func testKey(name string) KeyInit {
	var k KeyInit
	for {
		m, rest, ok := strings.Cut(name, "+")
		if !ok || rest == "" {
			break
		}
		k.Modifiers |= map[string]int{"Alt": 1, "Control": 2, "Meta": 4, "Shift": 8}[m]
		name = rest
	}
	k.Key = name
	switch {
	case name == "Space":
		k.Key, k.Text = " ", " "
	case name == "Enter":
		k.Text = "\r"
	case len([]rune(name)) == 1 && k.Modifiers&(1|2|4) == 0:
		k.Text = name
	}
	return k
}

// clickAt clicks count times at a point of the viewport.
func clickAt(t *testing.T, p *Page, x, y float64, count, modifiers int) {
	t.Helper()
	for i := 1; i <= count; i++ {
		m := MouseInit{X: x, Y: y, ClickCount: i, Modifiers: modifiers}
		_ = p.Do(func(c *Context) { c.MouseEvent("mouseMoved", m) })
		_ = p.Do(func(c *Context) { c.MouseEvent("mousePressed", m) })
		_ = p.Do(func(c *Context) { c.MouseEvent("mouseReleased", m) })
	}
}

// clickOn clicks near the top left corner of the element with an id.
func clickOn(t *testing.T, p *Page, id string) {
	t.Helper()
	var x, y float64
	_ = p.Do(func(c *Context) { x, y, _, _ = c.Box(c.elementByID(c.doc, id)) })
	clickAt(t, p, x+5, y+5, 1, 0)
}

// wantLog compares the events since the last call, and forgets them.
func wantLog(t *testing.T, p *Page, name, want string) {
	t.Helper()
	time.Sleep(30 * time.Millisecond) // (the queued toggle and close events)
	if got := eval(t, p, `L.splice(0).join(' ')`); got != want {
		t.Errorf("%s: %s\nwant %s", name, got, want)
	}
}

// What a person's Escape and clicks outside close, in Chrome's order.
func TestCloseByUser(t *testing.T) {
	t.Run("popovers", func(t *testing.T) {
		p := inputPage(t, `<button id=o popovertarget=q>o</button><div id=q popover>pop<button id=n popovertarget=r>n</button><div id=r popover style="inset:auto;top:300px;left:300px">in</div></div><p id=t>text</p>`, "beforetoggle toggle focus blur")
		clickOn(t, p, "o")
		wantLog(t, p, "open", "focus@o beforetoggle@q toggle@q")
		clickOn(t, p, "n")
		wantLog(t, p, "open nested", "blur@o focus@n beforetoggle@r toggle@r")
		clickOn(t, p, "r")
		wantLog(t, p, "click in nested", "blur@n")
		clickOn(t, p, "q")
		wantLog(t, p, "click in outer", "beforetoggle@r toggle@r")
		clickOn(t, p, "t")
		wantLog(t, p, "click outside", "beforetoggle@q toggle@q")
		clickOn(t, p, "o")
		clickOn(t, p, "o")
		wantLog(t, p, "button twice", "focus@o beforetoggle@q toggle@q beforetoggle@q toggle@q")
		clickOn(t, p, "o")
		clickOn(t, p, "n")
		_ = eval(t, p, `L.length = 0`)
		press(t, p, "Escape")
		wantLog(t, p, "Escape", "beforetoggle@r toggle@r")
		press(t, p, "Escape")
		wantLog(t, p, "Escape", "beforetoggle@q blur@n focus@o toggle@q")
		if got := eval(t, p, `document.querySelectorAll(':popover-open').length + document.activeElement.id`); got != "0o" {
			t.Error(got)
		}
		// a drag out of a popover, or into it, closes nothing
		clickOn(t, p, "o")
		_ = p.Do(func(c *Context) { c.MouseEvent("mousePressed", MouseInit{X: 640, Y: 360, ClickCount: 1}) })
		_ = p.Do(func(c *Context) { c.MouseEvent("mouseReleased", MouseInit{X: 5, Y: 600, ClickCount: 1}) })
		if got := eval(t, p, `q.matches(':popover-open')`); got != "true" {
			t.Error("a drag closed the popover")
		}
	})
	t.Run("dialogs", func(t *testing.T) {
		p := inputPage(t, `<dialog id=d><button id=x>x</button></dialog><button id=o onclick="d.showModal()">o</button><button id=u onclick="L.push('under')">under</button>`, "cancel close focus blur click")
		clickOn(t, p, "o")
		clickOn(t, p, "u")
		wantLog(t, p, "click under", "focus@o click@o blur@o focus@x blur@x click@d")
		if got := eval(t, p, `document.elementFromPoint(100, 15).id`); got != "d" {
			t.Error("over the page:", got)
		}
		press(t, p, "Escape")
		wantLog(t, p, "Escape", "cancel@d focus@o close@d")
		_ = eval(t, p, `d.showModal(); d.closedBy = 'none'; L.length = 0`)
		press(t, p, "Escape")
		wantLog(t, p, "closedby=none", "")
		_ = eval(t, p, `d.closedBy = 'any'`)
		clickAt(t, p, 5, 600, 1, 0)
		if got := eval(t, p, `L.splice(0).filter((x) => /cancel|click/.test(x)).join() + d.open`); got != "cancel@dfalse" {
			t.Error("closedby=any:", got)
		}
	})
}
