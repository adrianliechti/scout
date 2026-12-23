package browser

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/scout/layout"
)

const partsPage = `<!DOCTYPE html><style>input{font:16px Arial;width:100px;height:24px;box-sizing:border-box;display:block;margin:4px}</style>
<input id=n type=number value=5><input id=mx type=number value=5 max=5><input id=mn type=number value=3 min=0 step=5><input id=em type=number>
<input id=bad type=number value=2.5><input id=ro type=number value=5 readonly><input id=di type=number value=5 disabled><input id=pd type=number value=5>
<input id=pb type=number value=5><input id=cn type=number value=5 style="cursor:pointer"><input id=off type=number value=5 class=off>
<input id=s type=search value=abc><input id=se type=search><input id=sr type=search value=abc readonly><input id=sp type=search value=abc><input id=sm type=search value=abc>
<input id=l list=x value=abc><datalist id=x></datalist>
<style>.off::-webkit-inner-spin-button{appearance:none;display:none}</style>
<script>
var log = [];
for (const t of ['mousedown', 'focus', 'beforeinput', 'input', 'mouseup', 'change', 'click', 'search'])
	document.addEventListener(t, (e) => e.target.id && log.push(t + (e.inputType ? ':' + e.inputType : '') + (t == 'input' ? '=' + e.target.value : '')), true);
pd.addEventListener('mousedown', (e) => e.preventDefault()); sm.addEventListener('mousedown', (e) => e.preventDefault());
pb.addEventListener('beforeinput', (e) => e.preventDefault()); sp.addEventListener('click', (e) => e.preventDefault());
</script>`

// TestInputParts presses the arrows of numbers and the clear button of
// search fields: the events are Chrome's.
func TestInputParts(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(400, 700)
	if err := p.SetContent(context.Background(), partsPage); err != nil {
		t.Fatal(err)
	}
	mouse := func(typ, id string, right, down float64, buttons int) (cursor string) {
		t.Helper()
		if err := p.Do(func(c *Context) {
			r := c.lyBox(c.byID(id)).BorderBox()
			x, y := r.Right()-right, r.Y+down
			c.MouseEvent(typ, MouseInit{X: x, Y: y, ClickCount: 1, Buttons: buttons})
			cursor = c.PartCursor(c.HitTest(x, y), x, y)
		}); err != nil {
			t.Fatal(err)
		}
		return cursor
	}
	logged := func(id string) string {
		t.Helper()
		return eval(t, p, `log.splice(0).join(' ') + ' | ' + `+id+`.value`)
	}
	press := func(id string, right, down float64) {
		mouse("mouseMoved", id, right, down, 0)
		mouse("mousePressed", id, right, down, 1)
	}
	const up, below = 6, 18 // the halves of the arrows
	for _, tc := range []struct {
		id          string
		right, down float64
		want        string
	}{
		{"n", 9, up, "mousedown focus beforeinput:insertText input=6 mouseup change click | 6"},
		{"n", 9, below, "mousedown beforeinput:insertText input=5 mouseup change click | 5"},
		{"n", 40, up, "mousedown mouseup click | 5"},
		{"mx", 9, up, "mousedown focus mouseup click | 5"},
		{"mn", 9, up, "mousedown focus beforeinput:insertText input=5 mouseup change click | 5"},
		{"mn", 9, below, "mousedown beforeinput:insertText input=0 mouseup change click | 0"},
		{"mn", 9, below, "mousedown mouseup click | 0"},
		{"em", 9, up, "mousedown focus beforeinput:insertText input=1 mouseup change click | 1"},
		{"bad", 9, up, "mousedown focus beforeinput:insertText input=3.5 mouseup change click | 3.5"},
		{"ro", 9, up, "mousedown focus mouseup click | 5"},
		{"di", 9, up, " | 5"},
		{"pd", 9, up, "mousedown mouseup click | 5"},
		{"pb", 9, up, "mousedown focus beforeinput:insertText mouseup click | 5"},
		{"off", 9, up, "mousedown focus mouseup click | 5"},
		{"s", 9, 12, "mousedown focus mouseup click input= search | "},
		{"s", 9, 12, "mousedown mouseup click | "},
		{"se", 9, 12, "mousedown change focus mouseup click | "},
		{"sr", 9, 12, "mousedown focus mouseup click | abc"},
		{"sp", 9, 12, "mousedown focus mouseup click | abc"},
		{"sm", 9, 12, "mousedown mouseup click change search | "},
	} {
		press(tc.id, tc.right, tc.down)
		mouse("mouseReleased", tc.id, tc.right, tc.down, 0)
		if got := logged(tc.id); got != tc.want {
			t.Errorf("%s at %v, %v:\ngot  %s\nwant %s", tc.id, tc.right, tc.down, got, tc.want)
		}
	}

	// at its limit the number is selected, else the caret is after it
	press("mx", 9, up)
	mouse("mouseReleased", "mx", 9, up, 0)
	if got := eval(t, p, `String(getSelection())`); got != "5" {
		t.Errorf("selected at the limit: %q", got)
	}

	// the clear button only acts where the press began and ended
	eval(t, p, `s.value = sp.value = 'abc', log.length = 0`)
	press("s", 9, 12)
	mouse("mouseMoved", "s", 60, 12, 1)
	mouse("mouseReleased", "s", 60, 12, 0)
	if got, want := logged("s"), "mousedown focus mouseup click | abc"; got != want {
		t.Errorf("released outside: %s, want %s", got, want)
	}
	press("s", 90, 12)
	mouse("mouseMoved", "s", 9, 12, 1)
	mouse("mouseReleased", "s", 9, 12, 0)
	if got, want := logged("s"), "mousedown mouseup click | abc"; got != want {
		t.Errorf("pressed outside: %s, want %s", got, want)
	}

	// an arrow held down repeats, up and down by where the mouse is
	eval(t, p, `n.value = 5, log.length = 0`)
	press("n", 9, up)
	value := func(ok func(v int) bool, what string) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			v := 0
			fmt.Sscan(eval(t, p, `n.value`), &v)
			if ok(v) {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("%s: %d", what, v)
			}
		}
	}
	value(func(v int) bool { return v >= 8 }, "held on the upper arrow")
	mouse("mouseMoved", "n", 9, below, 1)
	value(func(v int) bool { return v <= 4 }, "moved to the lower arrow")
	mouse("mouseMoved", "n", 60, 300, 1)
	value(func(v int) bool { return v <= 1 }, "moved out, below")
	mouse("mouseReleased", "n", 60, 300, 0)
	v := eval(t, p, `n.value`)
	time.Sleep(3 * spinEvery)
	if got := eval(t, p, `n.value`); got != v {
		t.Errorf("after the release: %s, then %s", v, got)
	}
	if got := eval(t, p, `log.join(' ')`); strings.Count(got, "change") != 1 {
		t.Errorf("held: %s", got)
	}

	// the cursor over them
	for _, tc := range []struct {
		id    string
		right float64
		want  string
	}{{"n", 9, "default"}, {"n", 60, ""}, {"cn", 9, "default"}, {"off", 9, ""}, {"s", 9, "default"}, {"s", 60, ""}} {
		if got := mouse("mouseMoved", tc.id, tc.right, 12, 0); got != tc.want {
			t.Errorf("cursor of %s at %v: %q, want %q", tc.id, tc.right, got, tc.want)
		}
	}

	// a field gets the arrow of its suggestions with the first of them
	part := func() (ok bool) {
		_ = p.Do(func(c *Context) { ok = c.lyBox(c.byID("l")).Part(layout.PickerIndicator) != nil })
		return ok
	}
	if part() {
		t.Error("an arrow without suggestions")
	}
	eval(t, p, `x.innerHTML = '<option>a'`)
	if !part() {
		t.Error("no arrow with suggestions")
	}
	eval(t, p, `x.id = 'y'`)
	if part() {
		t.Error("an arrow with another list")
	}
}
