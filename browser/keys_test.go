package browser

import (
	"strings"
	"testing"
)

// What keys and the mouse do to form controls: the values and the events
// are Chrome's. A step is a key, or what an evaluation says; after each,
// want has the expression's value and the events.
func TestControlKeys(t *testing.T) {
	const events = "input change search submit click"
	for _, tc := range []struct {
		name, body, focus, value string
		steps                    []string // key, want
	}{
		{"number typed", `<input type=number id=n>`, "n", "n.value + ' ' + n.validity.badInput", []string{
			"a", " false|", "1", "1 false|input=insertText@n", "b", "1 false|", "2", "12 false|input=insertText@n",
			".", "12 false|input=insertText@n", "5", "12.5 false|input=insertText@n", ".", "12.5 false|",
			"e", " true|input=insertText@n", "-", " true|input=insertText@n", "3", "12.5e-3 false|input=insertText@n",
			"e", "12.5e-3 false|", "+", "12.5e-3 false|", "Backspace", " true|input=deleteContentBackward@n", "Enter", " true|",
		}},
		{"number stepped", `<input type=number id=n>`, "n", "n.value", []string{
			"ArrowUp", "1|input@n change@n", "ArrowDown", "0|input@n change@n", "ArrowDown", "-1|input@n change@n",
			"!n.value='1.5'", "1.5|", "ArrowUp", "2|input@n change@n", "!n.step='any'", "2|", "ArrowUp", "3|input@n change@n",
			"!n.step='5';n.min='3';n.value=''", "|", "ArrowUp", "3|input@n change@n", "!n.value='1'", "1|", "ArrowUp", "3|input@n change@n",
			"ArrowDown", "3|", "!n.max='9'", "3|", "ArrowUp", "8|input@n change@n", "ArrowUp", "8|", "!n.value='20'", "20|",
			"ArrowDown", "9|input@n change@n", "Shift+ArrowDown", "8|input@n change@n", "!n.readOnly=true", "8|", "ArrowDown", "8|",
		}},
		{"search", `<form onsubmit="event.preventDefault()"><input type=search id=n value=abc><button id=b>x</button></form>`, "n", "n.value", []string{
			"Escape", "|input@n search@n", "Escape", "|", "x", "x|input=insertText@n", "Enter", "x|change@n click@b submit@FORM search@n",
		}},
		{"select", `<form><select id=n><option>Apple<option>Apricot<option disabled>Avocado<optgroup label=X><option>Banana<option>Blueberry</optgroup><hr><option>cherry<option>Date</select><button id=b>x</button></form>`, "n", "n.value", []string{
			"a", "Apricot|input@n change@n", "a", "Apple|input@n change@n", "End", "Date|input@n change@n", "End", "Date|",
			"PageUp", "Blueberry|input@n change@n", "PageDown", "Date|input@n change@n", "Shift+ArrowUp", "Date|",
			"ArrowLeft", "cherry|input@n change@n", "ArrowRight", "Date|input@n change@n", "Enter", "Date|", "Home", "Apple|input@n change@n",
			"ArrowDown", "Apricot|input@n change@n", "ArrowDown", "Banana|input@n change@n",
		}},
		{"radio", `<input type=radio name=r id=a><input type=radio name=r id=b><input type=radio name=r id=c disabled><input type=radio id=x><form><input type=radio name=r id=d></form>`, "a", "document.activeElement.id", []string{
			"ArrowDown", "b|click@b input@b change@b", "ArrowRight", "a|click@a input@a change@a", "ArrowUp", "b|click@b input@b change@b",
			"Control+ArrowUp", "b|", "Shift+ArrowUp", "a|click@a input@a change@a", "Space", "a|", "!x.focus()", "x|", "ArrowDown", "x|",
			"Space", "x|click@x input@x change@x",
		}},
		{"summary", `<details id=n><summary id=s>a</summary>x</details>`, "s", "n.open", []string{
			"Enter", "true|click@s", "Space", "false|click@s",
		}},
		{"list", listBoxes, "m", "chosen(m)", []string{
			"ArrowDown", "a|input@m change@m", "ArrowDown", "b|input@m change@m", "ArrowDown", "c|input@m change@m",
			"Shift+ArrowDown", "ce|input@m change@m", "Shift+ArrowDown", "cef|input@m change@m", "Shift+ArrowUp", "ce|input@m change@m",
			"Control+ArrowDown", "ce|", "Control+Space", "cef|input@m change@m", "Space", "ce|input@m change@m", "End", "h|input@m change@m",
			"Home", "a|input@m change@m", "PageDown", "h|input@m change@m", "f", "f|input@m change@m", "Control+a", "abcefgh|input@m change@m",
			"ArrowUp", "g|input@m change@m",
		}},
		{"list of one", listBoxes, "s", "chosen(s)", []string{
			"ArrowDown", "a|input@s change@s", "ArrowDown", "b|input@s change@s", "ArrowDown", "c|input@s change@s", "ArrowDown", "e|input@s change@s",
			"Shift+ArrowDown", "f|input@s change@s", "End", "h|input@s change@s", "Home", "a|input@s change@s", "PageDown", "h|input@s change@s",
			"f", "f|input@s change@s", "ArrowUp", "e|input@s change@s", "ArrowRight", "e|", "Enter", "e|",
		}},
		// change comes when the editing ends, if the value is another
		{"change", `<input id=i><input id=j value=x>`, "i", "i.value", []string{
			"a", "a|input=insertText@i", "Backspace", "|input=deleteContentBackward@i", "Tab", "|", "!i.focus()", "|",
			"a", "a|input=insertText@i", "Enter", "a|change@i", "Tab", "a|", "!i.focus()", "a|", "c", "ac|input=insertText@i",
			"!i.value='a'", "a|", "Tab", "a|", "!i.focus()", "a|", "d", "ad|input=insertText@i", "!i.value='z'", "z|", "Tab", "z|change@i",
			"!i.focus()", "z|", "!i.value='q'", "q|", "Tab", "q|", "!i.focus()", "q|", "e", "qe|input=insertText@i", "!i.blur()", "qe|change@i",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := inputPage(t, tc.body, events)
			eval(t, p, tc.focus+".focus()")
			for i := 0; i < len(tc.steps); i += 2 {
				if js, ok := strings.CutPrefix(tc.steps[i], "!"); ok {
					eval(t, p, js)
				} else {
					press(t, p, tc.steps[i])
				}
				_ = p.Do(func(*Context) {}) // (search is told in a task)
				if got := eval(t, p, "("+tc.value+") + '|' + L.splice(0).join(' ')"); got != tc.steps[i+1] {
					t.Errorf("%d %s: %s, want %s", i/2, tc.steps[i], got, tc.steps[i+1])
				}
			}
		})
	}
}

const listBoxes = `<style>option{height:20px;padding:0}select{padding:0;border:0;display:block;margin:0 0 10px}</style>
<select id=m multiple size=8><option>a0<option>b1<option>c2<option disabled>d3<option>e4<option>f5<option>g6<option>h7</select>
<select id=s size=8><option>a0<option>b1<option>c2<option disabled>d3<option>e4<option>f5<option>g6<option>h7</select>
<script>const chosen = (s) => [...s.selectedOptions].map((o) => o.text[0]).join('')</script>`

func TestListBoxMouse(t *testing.T) {
	p := inputPage(t, listBoxes, "mousedown mouseup input change click")
	check := func(name, id, want string) {
		t.Helper()
		if got := eval(t, p, "chosen("+id+") + '|' + L.splice(0).join(' ')"); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
	const shift, ctrl = 8, 2
	at := func(id string, i int) (x, y float64) {
		_ = p.Do(func(c *Context) { x, y, _, _ = c.Box(c.byID(id)) })
		return x + 5, y + float64(i)*20 + 10
	}
	eval(t, p, "for (const o of document.querySelectorAll('option')) o.id = o.parentNode.id + o.text[0]")
	for _, s := range []struct {
		i, mods int
		want    string
	}{
		{1, 0, "b|mousedown@mb mouseup@mb input@m change@m click@mb"},
		{3, 0, "b|"}, // disabled
		{5, shift, "bcef|mousedown@mf mouseup@mf input@m change@m click@mf"},
		{1, ctrl, "cef|mousedown@mb mouseup@mb input@m change@m click@mb"},
		{6, ctrl, "cefg|mousedown@mg mouseup@mg input@m change@m click@mg"},
		{7, ctrl | shift, "gh|mousedown@mh mouseup@mh input@m change@m click@mh"},
		{2, 0, "c|mousedown@mc mouseup@mc input@m change@m click@mc"},
		{2, 0, "c|mousedown@mc mouseup@mc click@mc"},
	} {
		x, y := at("m", s.i)
		clickAt(t, p, x, y, 1, s.mods)
		check("click", "m", s.want)
	}
	for id, want := range map[string][4]string{
		"m": {"b|mousedown@mb", "bc|", "bcef|", "bce|mouseup@me input@m change@m click@m"},
		"s": {"b|mousedown@sb", "c|", "f|", "e|mouseup@se input@s change@s click@s"},
	} {
		m := &testMouse{t: t, p: p}
		m.x, m.y = at(id, 1)
		m.event("mouseMoved", m.x, m.y, MouseInit{})
		m.event("mousePressed", m.x, m.y, MouseInit{ClickCount: 1})
		check("press", id, want[0])
		for i, o := range []int{2, 5, 4} {
			x, y := at(id, o)
			m.event("mouseMoved", x, y, MouseInit{Buttons: 1})
			if i < 2 {
				check("drag", id, want[i+1])
			}
		}
		x, y := at(id, 4)
		m.event("mouseReleased", x, y, MouseInit{ClickCount: 1})
		check("release", id, want[3])
	}
}

// Disabled controls get pointer events but none of the mouse's buttons.
func TestDisabledControlsMouse(t *testing.T) {
	p := inputPage(t, `<button id=b disabled style="width:80px;height:30px">b</button><br><input id=t disabled value=abc><fieldset disabled id=f style="height:40px"><legend>x</legend>text</fieldset>`,
		"pointerdown mousedown pointerup mouseup click")
	clickOn(t, p, "b")
	wantLog(t, p, "button", "pointerdown@b pointerup@b")
	clickOn(t, p, "t")
	wantLog(t, p, "field", "pointerdown@t pointerup@t")
	var x, y float64
	_ = p.Do(func(c *Context) { x, y, _, _ = c.Box(c.byID("f")) })
	clickAt(t, p, x+30, y+40, 1, 0)
	wantLog(t, p, "fieldset", "pointerdown@f mousedown@f pointerup@f mouseup@f click@f")
}

// Keys scroll the scroller around the focus, or the last press, then the
// page: a line, a page but for 40px (a Mac's), or all the way.
func TestScrollKeys(t *testing.T) {
	p := inputPage(t, `<div style="height:5000px"><a href="#" id=a>a</a><div id=s style="height:100px;width:100px;overflow:auto"><div style="height:1000px">x</div></div><input id=i><textarea id=t readonly>x</textarea></div>`, "")
	for _, s := range [][2]string{
		{"ArrowDown", "40/0"}, {"PageDown", "720/0"}, {"Space", "1400/0"}, {"Shift+Space", "720/0"}, {"Control+ArrowDown", "720/0"},
		{"Shift+ArrowDown", "720/0"}, {"End", "4296/0"}, {"Home", "0/0"}, {"Alt+ArrowDown", "680/0"}, {"Meta+ArrowUp", "0/0"},
		{"!a.focus()", "0/0"}, {"ArrowDown", "40/0"}, {"!scrollTo(0,0)", "0/0"}, {"*s", "0/0"}, {"ArrowDown", "0/40"}, {"PageDown", "0/127"}, {"End", "0/900"}, {"PageDown", "680/900"},
		{"!i.focus({preventScroll: true})", "680/900"}, {"PageUp", "0/900"}, {"ArrowDown", "0/900"}, {"!t.focus()", "0/900"}, {"ArrowDown", "40/900"},
	} {
		if js, ok := strings.CutPrefix(s[0], "!"); ok {
			eval(t, p, js)
		} else if id, ok := strings.CutPrefix(s[0], "*"); ok {
			clickOn(t, p, id)
		} else {
			press(t, p, s[0])
		}
		if got := eval(t, p, "Math.round(scrollY) + '/' + s.scrollTop"); got != s[1] {
			t.Errorf("%s: %s, want %s", s[0], got, s[1])
		}
	}
}

// Scrollers stop on the device's pixels, and the wheel's parts of one add up.
func TestScrollDevicePixels(t *testing.T) {
	p := inputPage(t, `<div id=a style="overflow:auto;width:100px;height:60.56px"><p style="margin:0;height:80.75px;width:120.3px"></div><div style="height:3000px">`, "")
	p.SetDeviceScaleFactor(2)
	for _, s := range [][2]string{{"10.2", "10"}, {"10.5", "10.5"}, {"10.7", "10.5"}, {"0.4", "0.5"}, {"100", "20.5"}} { // (Chrome's)
		if got := eval(t, p, "a.scrollTop = "+s[0]+"; String(a.scrollTop)"); got != s[1] {
			t.Errorf("scrollTop = %s: %s, want %s", s[0], got, s[1])
		}
	}
	eval(t, p, "a.scrollTop = 0")
	for i, want := range []string{"0 0", "0.5 0", "0.5 0", "1 0"} {
		_ = p.Do(func(c *Context) { c.wheelScroll(c.byID("a"), 0, .24) })
		if got := eval(t, p, "a.scrollTop + ' ' + scrollY"); got != want {
			t.Errorf("wheel %d: %s, want %s", i+1, got, want)
		}
	}
}
