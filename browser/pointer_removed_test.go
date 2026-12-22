package browser

import (
	"context"
	"testing"
	"time"
)

// Removing the element under the mouse leaves the hover to the one it was in,
// without a mouseout, and removing the pressed one leaves no click: the
// events Chrome fires.
func TestPointerElementRemoved(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>body { margin: 0 } div { padding: 20px } #m, #i { height: 100px } #m:hover { color: rgb(1, 1, 1) } #m:active { top: 1px }</style>
<div id=o><div id=m><div id=i>x</div></div></div><script>
window.log = [];
for (const e of document.querySelectorAll('div')) for (const t of ['mouseover', 'mouseout', 'mouseenter', 'mouseleave', 'click', 'mousedown', 'mouseup'])
	e.addEventListener(t, ev => { if (ev.target === e) log.push(t + ' ' + e.id + ' ' + (ev.relatedTarget ? ev.relatedTarget.id : '-')) });
window.take = () => [i2.matches(':hover'), getComputedStyle(m).color, getComputedStyle(m).top].concat(log.splice(0)).join(', ');
window.i2 = i;
</script>`); err != nil {
		t.Fatal(err)
	}
	mouse := func(kind string, x, y float64) func() {
		return func() {
			p.Do(func(c *Context) { c.MouseEvent(kind, MouseInit{X: x, Y: y, Button: 0, ClickCount: 1}) })
		}
	}
	js := func(src string) func() { return func() { eval(t, p, src) } }
	for _, tc := range []struct {
		do   func()
		want string
	}{
		{mouse("mouseMoved", 60, 60), "true, rgb(1, 1, 1), auto, mouseover i -, mouseenter o -, mouseenter m -, mouseenter i -"},
		{js(`i.remove()`), "false, rgb(1, 1, 1), auto"},
		{mouse("mouseMoved", 61, 61), "false, rgb(1, 1, 1), auto, mouseover m m"},
		{js(`m.append(i2)`), "false, rgb(1, 1, 1), auto"},
		{mouse("mouseMoved", 60, 60), "true, rgb(1, 1, 1), auto, mouseout m i, mouseover i m, mouseenter i m"},
		{mouse("mousePressed", 60, 60), "true, rgb(1, 1, 1), 1px, mousedown i -"},
		{js(`i.remove()`), "false, rgb(1, 1, 1), 1px"},
		{mouse("mouseReleased", 60, 60), "false, rgb(1, 1, 1), auto, mouseover m m, mouseup m -"},
	} {
		tc.do()
		if got := eval(t, p, `take()`); got != tc.want {
			t.Errorf("got  %s\nwant %s", got, tc.want)
		}
	}
}
