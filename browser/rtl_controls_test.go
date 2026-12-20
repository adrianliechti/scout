package browser

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Form controls right to left, which Chrome mirrors: the values are
// Chromium's, measured with the same fonts.

// TestRTLFieldCaret scans text fields with caretPositionFromPoint, as a
// click places the caret: the insertion point under each x and its
// caret's x. A right-to-left field sets its text from the right, and a
// field lays bidirectional text out by the bidi algorithm: neutrals at
// a run's end go the paragraph's way ("!Hello world"), and where runs of
// two directions meet, the insertion point is the one of the lower
// level (a click left of an rtl field's text is its end).
func TestRTLFieldCaret(t *testing.T) {
	got := anchorCase(t, `<style>input{font:16px Arial;display:block;margin:0 0 10px 0;width:200px;border:0;padding:0 10px;height:20px}</style>
<input id=a dir=rtl value="abc">
<input id=b dir=rtl value="Hello world!">
<input id=c value="שלום">
<input id=d dir=rtl value="שלום abc">
<input id=e value="abc שלום def">
<input id=g dir=rtl value="  abc  ">`,
		`["a","b","c","d","e","g"].map(id => { const el = document.getElementById(id), y = el.getBoundingClientRect().y + 10, out = [];
  let prev = null;
  for (let x = 0; x < 220; x++) { const c = document.caretPositionFromPoint(x, y); if (c.offset !== prev) { out.push(x + ":" + c.offset + "@" + c.getClientRect().x.toFixed(1)); prev = c.offset } }
  return id + " " + out.join(" ") }).join("\n")`)
	want := map[string]string{
		"a": "0:3@210.0 189:1@193.1 198:2@202.0 207:0@184.2",
		"b": "0:12@126.4 129:11@130.8 137:1@142.4 147:2@151.3 154:3@154.9 157:4@158.4 163:5@167.3 170:6@171.8 178:7@183.3 188:8@192.2 195:9@197.5 200:10@201.1 206:0@130.9",
		"c": "0:0@45.2 16:3@20.8 23:2@25.0 30:1@33.5 40:4@10.0",
		"d": "0:8@170.4 150:6@153.5 158:7@162.4 167:5@144.6 173:4@174.8 181:3@185.7 188:2@189.8 195:1@198.3 205:0@210.0",
		// (Chrome puts the caret at offsets 4 and 8, between an ltr and
		// an rtl run of an ltr paragraph, after the character before:
		// 40.2 and 40.3; scout before the one after, 75.4)
		"e": "0:0@10.0 15:1@18.9 24:2@27.8 32:3@35.8 39:4@75.4 46:7@51.1 54:6@55.3 60:5@63.7 70:8@75.4 78:9@79.9 85:10@88.8 94:11@97.7 100:12@102.1",
		"g": "0:7@166.4 169:6@170.9 174:5@175.3 180:3@184.2 189:4@193.1 198:2@175.3 204:1@205.5 208:0@210.0",
	}
	for _, line := range strings.Split(got, "\n") {
		id, scan, _ := strings.Cut(line, " ")
		if !sameCaretScan(scan, want[id]) {
			t.Errorf("#%s: got  %s\n    want %s", id, scan, want[id])
		}
	}
}

// sameCaretScan compares scans of "x:offset@caretX": the offsets
// exactly, x within 1px, the caret's x within 0.2px.
func sameCaretScan(got, want string) bool {
	g, w := strings.Fields(got), strings.Fields(want)
	if len(g) != len(w) {
		return false
	}
	for i := range g {
		var gx, go_, wx, wo int
		var gc, wc float64
		if _, err := fmt.Sscanf(g[i], "%d:%d@%g", &gx, &go_, &gc); err != nil {
			return false
		}
		if _, err := fmt.Sscanf(w[i], "%d:%d@%g", &wx, &wo, &wc); err != nil {
			return false
		}
		if go_ != wo || math.Abs(float64(gx-wx)) > 1 || math.Abs(gc-wc) > 0.2 {
			return false
		}
	}
	return true
}

// TestRTLFieldScroll: a field's scroll origin is where its text starts,
// at the right of a right-to-left one, at the bottom of a vertical one
// whose text starts there; its overflow runs the other way, so
// scrollLeft or scrollTop runs negative. (Chrome's furthest offset is
// 1px past the origin and 1px further from it, the caret's width that
// its scrollable area adds at the right or the bottom: -116 to 1.)
func TestRTLFieldScroll(t *testing.T) {
	got := anchorCase(t, `<style>input,textarea{font:16px/20px Arial;padding:0;border:0;margin:2px;resize:none}</style>
<input id=a style="width:200px" value="The quick brown fox jumps over the lazy dog">
<input id=b dir=rtl style="width:200px" value="The quick brown fox jumps over the lazy dog">
<textarea id=c dir=rtl wrap=off style="width:200px;height:40px">The quick brown fox jumps over the lazy dog
x</textarea>
<div style="writing-mode:vertical-rl">
<input id=d dir=rtl style="height:200px" value="The quick brown fox jumps over the lazy dog">
<input id=e dir=rtl style="height:200px;writing-mode:vertical-lr" value="The quick brown fox jumps over the lazy dog">
<input id=f style="height:200px;writing-mode:sideways-lr" value="The quick brown fox jumps over the lazy dog">
<input id=g dir=rtl style="height:200px;writing-mode:sideways-lr" value="The quick brown fox jumps over the lazy dog">
<textarea id=h dir=rtl wrap=off style="height:200px;width:40px">The quick brown fox jumps over the lazy dog
x</textarea>
</div>`,
		`["a","b","c","d","e","f","g","h"].map(id => { const e = document.getElementById(id);
  e.scrollLeft = -1e4; e.scrollTop = -1e4; const lo = [e.scrollLeft, e.scrollTop];
  e.scrollLeft = 1e4; e.scrollTop = 1e4; const hi = [e.scrollLeft, e.scrollTop];
  return [...lo, ...hi].map(Math.round).join(",") }).join(" ")`)
	// Chrome: 0,0,117,0 -116,0,1,0 -116,0,1,0 0,-116,0,1 0,-116,0,1
	// 0,-116,0,1 0,0,0,117 0,-116,0,1
	want := "0,0,117,0 -117,0,0,0 -117,0,0,0 0,-117,0,0 0,-117,0,0 0,-117,0,0 0,0,0,117 0,-117,0,0"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestRTLFieldKeys: the arrows along a field's lines move its caret
// logically, by the block's direction: ArrowLeft forward when right to
// left (ArrowUp in a vertical field whose text starts at the bottom),
// as Chrome does. A selection collapses to its line-left or line-right
// end as its own text runs: left to right text's start is at the left
// whatever the field's direction, right-to-left text's at the right, and
// a selection whose ends run different ways goes the block's way.
func TestRTLFieldKeys(t *testing.T) {
	p := inputTestPage(t, `<style>input,textarea{font:16px monospace}</style>
<input id=a dir=rtl value="abcdef" style="writing-mode:vertical-rl">
<input id=b dir=rtl value="abcdef" style="writing-mode:sideways-lr">
<input id=c dir=rtl value="abcdef" style="writing-mode:vertical-lr">
<textarea id=t dir=rtl rows=3 cols=6 style="font:16px/20px monospace;writing-mode:vertical-rl">abc
def
ghi</textarea>
<textarea id=u dir=rtl rows=3 cols=6 style="font:16px/20px monospace">abc
def
ghi</textarea>
<input id=h1 dir=rtl value="שלום עולם"><input id=h2 value="שלום עולם"><input id=l1 dir=rtl value="abc def">
<input id=m1 dir=rtl value="abשלום"><input id=v1 dir=rtl value="abc def" style="writing-mode:vertical-rl">`)
	key := func(id string, s, e int, key string) string {
		eval(t, p, fmt.Sprintf(`(() => { const e = document.getElementById(%q); e.focus(); e.setSelectionRange(%d, %d) })()`, id, s, e))
		_ = p.Do(func(c *Context) { c.KeyDown(KeyInit{Key: key}) })
		return eval(t, p, id+`.selectionStart + "-" + `+id+`.selectionEnd`)
	}
	var got []string
	for _, id := range []string{"a", "b", "c", "t", "u"} {
		var r []string
		for _, k := range []string{"ArrowDown", "ArrowUp", "ArrowLeft", "ArrowRight", "Home", "End"} {
			s, _, _ := strings.Cut(key(id, 5, 5, k), "-")
			r = append(r, s)
		}
		for _, k := range []string{"ArrowLeft", "ArrowRight"} {
			s, _, _ := strings.Cut(key(id, 2, 4, k), "-")
			r = append(r, s)
		}
		got = append(got, id+" "+strings.Join(r, " "))
	}
	for _, id := range []string{"h1", "h2", "l1", "m1", "v1"} {
		var r []string
		for _, sel := range [][2]int{{1, 3}, {1, 4}} {
			for _, k := range []string{"ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown"} {
				r = append(r, key(id, sel[0], sel[1], k))
			}
		}
		got = append(got, id+" "+strings.Join(r, " "))
	}
	want := []string{"a 4 6 6 0 0 6 6 0", "b 6 4 0 6 0 6 0 6", "c 4 6 0 6 0 6 0 6", "t 4 6 9 1 4 7 8 0", "u 9 1 6 4 4 7 2 4",
		"h1 3-3 1-1 0-0 9-9 4-4 1-1 0-0 9-9", "h2 3-3 1-1 0-0 9-9 4-4 1-1 0-0 9-9", "l1 1-1 3-3 0-0 7-7 1-1 4-4 0-0 7-7",
		"m1 3-3 1-1 0-0 6-6 4-4 1-1 0-0 6-6", "v1 7-7 0-0 1-1 3-3 7-7 0-0 1-1 4-4"}
	if g, w := strings.Join(got, "\n"), strings.Join(want, "\n"); g != w {
		t.Errorf("got\n%s\nwant\n%s", g, w)
	}
}

// TestTemporalInputDirection: Chrome computes a date or time input left
// to right whatever its context or its own direction, after its logical
// properties took the cascaded one (padding-inline-start: 1px on the
// right); getComputedStyle reads logical properties with the computed
// one.
func TestTemporalInputDirection(t *testing.T) {
	got := anchorCase(t, `<div dir=rtl>
<input id=a type=date><input id=b type=time><input id=c type=datetime-local><input id=d type=month><input id=e type=week>
<input id=f type=date style="appearance:none">
<input id=g type=date style="padding-inline-start:10px;margin-inline-start:20px;border-inline-start:5px solid red">
</div>
<input id=h type=date style="direction:rtl"><input id=i type=text dir=rtl><input id=k type=date dir=auto value="2024-01-02">`,
		`[..."abcdefghik"].map(id => { const s = getComputedStyle(document.getElementById(id));
  return id + ":" + [s.direction, s.paddingLeft, s.paddingRight, s.paddingInlineStart, s.marginRight, s.borderRightWidth].join(",") }).join(" ")`)
	want := "a:ltr,0px,1px,0px,0px,2px b:ltr,0px,1px,0px,0px,2px c:ltr,0px,1px,0px,0px,2px d:ltr,0px,1px,0px,0px,2px " +
		"e:ltr,0px,1px,0px,0px,2px f:ltr,0px,1px,0px,0px,2px g:ltr,0px,10px,0px,20px,5px h:ltr,0px,1px,0px,0px,2px " +
		"i:rtl,2px,2px,2px,0px,2px k:ltr,1px,0px,1px,0px,2px"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestDirAutoDirection: an element with dir=auto, or a <bdi> without
// dir, computes the direction of its text (a text control's of its
// value, not its placeholder), and a tel input without dir stays left
// to right in a right-to-left context. Typing into a dir=auto field
// turns it.
func TestDirAutoDirection(t *testing.T) {
	p := inputTestPage(t, `<div dir=rtl><input id=tel type=tel value=123><input id=tel2 type=tel dir=rtl><input id=email type=email></div>
<div id=d1 dir=auto>שלום</div><div id=d2 dir=auto>abc</div>
<p><bdi id=b1>שלום</bdi> <bdi id=b2>abc</bdi> <bdi id=b3 dir=auto>שלום</bdi></p>
<div dir=rtl><span id=s1 dir=foo>x</span> <span id=s2 dir=auto>123</span></div>
<input id=i1 dir=auto value="שלום abc"><input id=i2 dir=auto value="abc שלום"><input id=i3 dir=auto><textarea id=t1 dir=auto>שלום</textarea>
<input id=i4 dir=auto placeholder="שלום"><input id=i5 dir=auto type=password value="שלום"><button id=b5 dir=auto>שלום</button>
<select id=sel dir=auto><option>שלום</option></select>`)
	got := eval(t, p, `[..."tel tel2 email d1 d2 b1 b2 b3 s1 s2 i1 i2 i3 t1 i4 i5 b5 sel".split(" ")].map(id => { const e = document.getElementById(id);
  return id + ":" + getComputedStyle(e).direction + (e.matches(":dir(rtl)") ? "R" : "L") }).join(" ")`)
	want := "tel:ltrL tel2:rtlR email:rtlR d1:rtlR d2:ltrL b1:rtlR b2:ltrL b3:rtlR s1:rtlR s2:ltrL i1:rtlR i2:ltrL i3:ltrL " +
		"t1:rtlR i4:ltrL i5:rtlR b5:rtlR sel:rtlR"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	eval(t, p, `i3.focus()`)
	_ = p.Do(func(c *Context) { c.InsertText("ש") })
	a := eval(t, p, `getComputedStyle(i3).direction`)
	eval(t, p, `i3.value = "abc"`)
	if b := eval(t, p, `getComputedStyle(i3).direction`); a != "rtl" || b != "ltr" {
		t.Errorf("dir=auto field after typing Hebrew: %s, after setting abc: %s; want rtl, ltr", a, b)
	}
}

// TestSlider moves range inputs with the mouse and the keyboard, as
// Chrome does: a press moves the thumb under the pointer (its center
// travels the slider less 16px) and a drag with it, firing input, and
// change once the button is up; the keys step the value, firing input
// and change. The minimum is at the inline start: the right when right
// to left, the top of a vertical-lr slider, its bottom when right to
// left. ArrowLeft decreases a slider's value unless right to left and
// horizontal; ArrowUp increases it unless its minimum is at the top.
func TestSlider(t *testing.T) {
	p := inputTestPage(t, `<style>body{margin:0} input{display:block;margin:10px;width:200px}</style>
<input id=a type=range value=50>
<input id=b type=range value=50 dir=rtl>
<input id=c type=range value=50 style="writing-mode:vertical-lr;height:200px;width:auto">
<input id=d type=range value=50 dir=rtl style="writing-mode:vertical-lr;height:200px;width:auto">
<input id=e type=range value=5 min=0 max=10 step=1 dir=rtl>
<script>var vlog = []; for (const e of document.querySelectorAll('input')) for (const t of ['mousedown', 'input', 'mouseup', 'change', 'click'])
  e.addEventListener(t, ev => vlog.push(t + ':' + e.value));</script>`)
	var got []string
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		var r [4]float64
		fmt.Sscanf(eval(t, p, `(() => { const r = document.getElementById('`+id+`').getBoundingClientRect(); return [r.x, r.y, r.width, r.height].join(" ") })()`), "%g %g %g %g", &r[0], &r[1], &r[2], &r[3])
		vert := r[3] > r[2]
		at := func(f float64) (float64, float64) {
			if vert {
				return r[0] + r[2]/2, r[1] + r[3]*f
			}
			return r[0] + r[2]*f, r[1] + r[3]/2
		}
		res := []string{id}
		reset := `document.getElementById('` + id + `').value = ` + map[bool]string{true: "5", false: "50"}[id == "e"] + `; vlog.length = 0`
		for _, f := range []float64{0.25, 0.75} {
			eval(t, p, reset)
			x, y := at(f)
			_ = p.Do(func(c *Context) {
				c.MouseEvent("mousePressed", MouseInit{X: x, Y: y, Button: 0, Buttons: 1, ClickCount: 1})
				c.MouseEvent("mouseReleased", MouseInit{X: x, Y: y, Button: 0, ClickCount: 1})
			})
			res = append(res, eval(t, p, `vlog.join(" ")`))
		}
		// a drag from the middle to a tenth, in three moves
		eval(t, p, reset)
		x0, y0 := at(0.5)
		x1, y1 := at(0.1)
		_ = p.Do(func(c *Context) {
			c.MouseEvent("mousePressed", MouseInit{X: x0, Y: y0, Button: 0, Buttons: 1, ClickCount: 1})
			for i := 1; i <= 3; i++ {
				k := float64(i) / 3
				c.MouseEvent("mouseMoved", MouseInit{X: x0 + (x1-x0)*k, Y: y0 + (y1-y0)*k, Buttons: 1})
			}
			c.MouseEvent("mouseReleased", MouseInit{X: x1, Y: y1, Button: 0, ClickCount: 1})
		})
		res = append(res, eval(t, p, `vlog.join(" ")`))
		var keys []string
		for _, k := range []string{"ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown", "PageUp", "PageDown", "Home", "End"} {
			eval(t, p, reset+`; document.getElementById('`+id+`').focus()`)
			_ = p.Do(func(c *Context) { c.KeyDown(KeyInit{Key: k}) })
			keys = append(keys, eval(t, p, `document.getElementById('`+id+`').value + "(" + vlog.length + ")"`))
		}
		got = append(got, strings.Join(append(res, strings.Join(keys, " ")), " | "))
	}
	want := []string{
		"a | mousedown:50 input:23 mouseup:23 change:23 click:23 | mousedown:50 input:77 mouseup:77 change:77 click:77 | " +
			"mousedown:50 input:36 input:21 input:7 mouseup:7 change:7 click:7 | 49(2) 51(2) 51(2) 49(2) 60(2) 40(2) 0(2) 100(2)",
		"b | mousedown:50 input:77 mouseup:77 change:77 click:77 | mousedown:50 input:23 mouseup:23 change:23 click:23 | " +
			"mousedown:50 input:64 input:79 input:93 mouseup:93 change:93 click:93 | 51(2) 49(2) 51(2) 49(2) 60(2) 40(2) 0(2) 100(2)",
		"c | mousedown:50 input:23 mouseup:23 change:23 click:23 | mousedown:50 input:77 mouseup:77 change:77 click:77 | " +
			"mousedown:50 input:36 input:21 input:7 mouseup:7 change:7 click:7 | 49(2) 51(2) 49(2) 51(2) 60(2) 40(2) 0(2) 100(2)",
		"d | mousedown:50 input:77 mouseup:77 change:77 click:77 | mousedown:50 input:23 mouseup:23 change:23 click:23 | " +
			"mousedown:50 input:64 input:79 input:93 mouseup:93 change:93 click:93 | 49(2) 51(2) 51(2) 49(2) 60(2) 40(2) 0(2) 100(2)",
		"e | mousedown:5 input:8 mouseup:8 change:8 click:8 | mousedown:5 input:2 mouseup:2 change:2 click:2 | " +
			"mousedown:5 input:6 input:8 input:9 mouseup:9 change:9 click:9 | 6(2) 4(2) 6(2) 4(2) 6(2) 4(2) 0(2) 10(2)",
	}
	if g, w := strings.Join(got, "\n"), strings.Join(want, "\n"); g != w {
		t.Errorf("got\n%s\nwant\n%s", g, w)
	}
}

// TestRTLControlPaint checks what right-to-left controls paint: a text
// field's value at the right, a slider's thumb and a meter's fill from
// the right, a menu list's chevron at the left and its text at the
// right, a list box's options at the right, and a file input's button
// at the right, its file's name to the left of it; a date input stays
// left to right.
func TestRTLControlPaint(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><body style="margin:0;font:16px Arial" dir=rtl>
<style>div{margin:6px 10px;height:24px} input,select{font-family:Arial}</style>
<div><input id=t value="WW"></div>
<div><input id=r type=range value=20></div>
<div><meter id=m value=0.25></meter></div>
<div><select id=s><option>One</select></div>
<div style="height:60px"><select id=l size=3><option>One<option>Option two<option>3</select></div>
<div><input id=f type=file></div>
<div><input id=d type=date></div>`); err != nil {
		t.Fatal(err)
	}
	img, err := p.ScreenshotImage(ctx, ScreenshotOptions{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	box := func(id string) image.Rectangle {
		f := strings.Split(eval(t, p, `(() => { const r = document.getElementById('`+id+`').getBoundingClientRect(); return [r.x, r.y, r.right, r.bottom].map(Math.round).join() })()`), ",")
		n := func(i int) int { v, _ := strconv.Atoi(f[i]); return v }
		return image.Rect(n(0), n(1), n(2), n(3))
	}
	dark := func(c color.RGBA) bool { return c.R < 100 && c.G < 100 && c.B < 100 }
	ink := func(r image.Rectangle, is func(color.RGBA) bool) image.Rectangle {
		var out image.Rectangle
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				if is(img.RGBAAt(x, y)) {
					out = out.Union(image.Rect(x, y, x+1, y+1))
				}
			}
		}
		return out
	}
	if r, in := box("t"), ink(box("t").Inset(3), dark); in.Empty() || in.Max.X < r.Max.X-6 || in.Min.X < r.Min.X+r.Dx()/2 {
		t.Errorf("text ink %v in field %v: want it at the right", in, r)
	}
	blue := func(c color.RGBA) bool { return c.B > 200 && c.R < 60 && c.G < 160 }
	// the thumb, the widest blue, 20% from the right
	r := box("r")
	thumb := ink(image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Min.Y+2), blue)
	if want := r.Max.X - 8 - int(0.2*float64(r.Dx()-16)); thumb.Empty() || (thumb.Min.X+thumb.Max.X)/2 < want-2 || (thumb.Min.X+thumb.Max.X)/2 > want+2 {
		t.Errorf("slider thumb %v in %v: want it centered at x=%d", thumb, r, want)
	}
	if fill, c := ink(r, blue), (thumb.Min.X+thumb.Max.X)/2; fill.Max.X < r.Max.X-2 || fill.Min.X < c-10 {
		t.Errorf("slider fill %v in %v: want it from the thumb to the right", fill, r)
	}
	green := func(c color.RGBA) bool { return c.G > 100 && c.R < 60 && c.B < 60 }
	if m, in := box("m"), ink(box("m"), green); in.Empty() || in.Max.X < m.Max.X-1 || in.Dx() > m.Dx()/4+2 {
		t.Errorf("meter fill %v in %v: want a quarter from the right", in, m)
	}
	s := box("s")
	if in := ink(image.Rect(s.Min.X+1, s.Min.Y+1, s.Min.X+14, s.Max.Y-1), dark); in.Empty() || in.Dx() > 8 {
		t.Errorf("select chevron ink %v in %v: want it at the left", in, s)
	}
	if in := ink(image.Rect(s.Min.X+14, s.Min.Y+1, s.Max.X-1, s.Max.Y-1), dark); in.Empty() || in.Max.X < s.Max.X-8 {
		t.Errorf("select text ink %v in %v: want it at the right", in, s)
	}
	l := box("l")
	if in := ink(image.Rect(l.Min.X+1, l.Min.Y+1, l.Max.X-1, l.Min.Y+17), dark); in.Empty() || in.Max.X < l.Max.X-6 || in.Min.X < l.Min.X+l.Dx()/2 {
		t.Errorf("list box option ink %v in %v: want it at the right", in, l)
	}
	f := box("f")
	face := func(c color.RGBA) bool { return c == color.RGBA{239, 239, 239, 255} }
	if face := ink(f, face); face.Empty() || face.Max.X < f.Max.X-2 || face.Min.X < f.Max.X-110 {
		t.Errorf("file button %v in %v: want it at the right", face, f)
	}
	d := box("d")
	if icon := ink(image.Rect(d.Max.X-16, d.Min.Y+2, d.Max.X-1, d.Max.Y-2), dark); icon.Empty() {
		t.Errorf("date input %v: want its icon at the right, left to right", d)
	}
}
