package browser

import (
	"fmt"
	"testing"
)

// Links open where the click asks to, as in Chrome.
func TestOpenLinkAside(t *testing.T) {
	t.Parallel()
	_, p := newTestPage(t)
	const html = `<!DOCTYPE html><style>body { margin: 0 } a, svg, iframe { position: absolute; left: 0; width: 100px; height: 20px; border: 0 }</style>
		<a style="top:0" href="https://example.test/link"><b>link</b></a>
		<a style="top:20px" href="#here">fragment</a>
		<a style="top:40px" href="https://example.test/canceled" onclick="event.preventDefault()" onauxclick="event.preventDefault()">canceled</a>
		<a style="top:60px" href="javascript:void(document.title = 'ran')">script</a>
		<svg style="top:80px"><a href="https://example.test/svg"><rect width="100" height="20"/></a></svg>
		<iframe style="top:100px" sandbox srcdoc="<body style='margin:0'><a href='https://example.test/boxed'>boxed</a>"></iframe>
		<p style="position:absolute;top:120px">no link`
	p.SetViewport(400, 300)
	loadHTML(t, p, html)
	var opened string
	p.Subscribe(func(ev Event) {
		if ev, ok := ev.(WindowOpenEvent); ok {
			opened += fmt.Sprintf("%s background=%v window=%v", ev.URL, ev.Background, ev.NewWindow)
		}
	})
	do := func(fn func(c *Context)) {
		t.Helper()
		if err := p.Do(fn); err != nil {
			t.Fatal(err)
		}
	}
	key, other := modCtrl, modMeta
	do(func(c *Context) {
		if c.onMac() {
			key, other = modMeta, modCtrl
		}
	})
	click := func(y float64, button, modifiers int) string {
		t.Helper()
		opened = ""
		do(func(c *Context) {
			m := MouseInit{X: 10, Y: y, Button: button, Buttons: map[int]int{0: 1, 1: 4}[button], ClickCount: 1, Modifiers: modifiers}
			c.MouseEvent("mouseMoved", MouseInit{X: 10, Y: y, Button: -1})
			c.MouseEvent("mousePressed", m)
			m.Buttons = 0
			c.MouseEvent("mouseReleased", m)
		})
		do(func(*Context) {})
		return opened
	}
	const link = "https://example.test/link"
	if got := click(10, 0, key); got != "" {
		t.Errorf("a page that no window shows opened %q", got)
	}
	do(func(c *Context) { c.page.StopLoading() })
	p.ShowPopups(true)
	loadHTML(t, p, html)
	for _, c := range []struct {
		name              string
		y                 float64
		button, modifiers int
		want              string
	}{
		{"command", 10, 0, key, link + " background=true window=false"},
		{"command and shift", 10, 0, key | modShift, link + " background=false window=false"},
		{"shift", 10, 0, modShift, link + " background=false window=true"},
		{"middle", 10, 1, 0, link + " background=true window=false"},
		{"middle and shift", 10, 1, modShift, link + " background=false window=false"},
		{"middle on another key", 10, 1, other, link + " background=true window=false"},
		{"canceled", 50, 0, key, ""},
		{"canceled middle", 50, 1, 0, ""},
		{"svg", 90, 0, key, "https://example.test/svg background=true window=false"},
		{"svg middle", 90, 1, 0, "https://example.test/svg background=true window=false"},
		{"sandboxed", 110, 0, key, ""},
		{"sandboxed middle", 110, 1, 0, ""},
		{"no link", 130, 1, 0, ""},
		{"script", 70, 1, 0, ""},
	} {
		if got := click(c.y, c.button, c.modifiers); got != c.want {
			t.Errorf("%s: opened %q, want %q", c.name, got, c.want)
		}
	}
	// a script's click has no keys of the user
	opened = ""
	eval(t, p, `document.querySelectorAll('a')[1].dispatchEvent(new MouseEvent('click', { metaKey: true, ctrlKey: true, bubbles: true, cancelable: true }))`)
	if got := eval(t, p, `location.hash`); got != "#here" || opened != "" {
		t.Errorf("a script's click went to %q and opened %q", got, opened)
	}
}
