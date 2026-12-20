package browser

import (
	"context"
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Form controls in vertical writing modes, which Chrome lays out and
// paints along their inline axis: the values are Chrome's.

// TestVerticalControlBoxes covers the boxes of controls in vertical-rl
// and, right to left, vertical-lr containers and in sideways-lr: their
// natural sizes are logical (a range input is 16px wide and 129px long),
// a color input's UA size is inline-size and block-size, and a checkbox
// or radio button keeps its physical margins, the left one at a
// vertical-lr line's block start.
func TestVerticalControlBoxes(t *testing.T) {
	got := anchorCase(t, `<style>.c{block-size:30px} .v{writing-mode:vertical-rl;height:300px} input,select,button{font-family:Arial}</style>
<div class=v>
<div class=c><input id=cb type=checkbox></div>
<div class=c><input id=rd type=radio></div>
<div class=c><input id=rg type=range></div>
<div class=c><meter id=mt value=.5></meter></div>
<div class=c><progress id=pg value=5 max=10></progress></div>
<div class=c style="block-size:40px"><input id=co type=color></div>
<div class=c><input id=fi type=file></div>
<div class=c><button id=bt>Button</button></div>
<div class=c><input id=ib type=submit></div>
<div class=c style="block-size:60px"><select id=lb size=3><option>One<option>Two<option>3</select></div>
</div>
<div class=v style="writing-mode:vertical-lr;direction:rtl">
<div class=c><input id=cb2 type=checkbox></div>
<div class=c><input id=rd2 type=radio></div>
<div class=c><input id=rg2 type=range></div>
<div class=c style="block-size:40px"><input id=co2 type=color></div>
</div>
<div class=c style="writing-mode:sideways-lr;height:200px"><input id=rg3 type=range></div>`,
		`["cb","rd","rg","mt","pg","co","fi","lb","cb2","rd2","rg2","co2","rg3"].map(id => id + " " + r(id).split(",").map(v => Math.round(v)).join(",")).join(" | ") +
 " | ib " + r("ib").split(",").slice(0, 3).join(",") +
 " | " + ["width","height","inline-size","block-size","padding"].map(p => cs("co", p)).join(" ")`)
	want := "cb 324,3,13,13 | rd 294,3,13,13 | rg 262,2,16,129 | mt 230,0,16,80 | pg 200,0,16,160 | co 163,0,27,50 | " +
		"fi 129,0,21,253 | lb 7,0,53,31 | cb2 4,584,13,13 | rd2 35,587,13,13 | rg2 62,469,16,129 | co2 90,550,27,50 | " +
		"rg3 2,669,16,129 | ib 69,0,21 | 27px 50px 50px 27px 1px 2px"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestVerticalControlBaselines aligns controls on vertical lines as
// Chrome: a text field or date input by the central baseline of its
// text, a color input and a checkbox by their margin boxes' middles; on
// vertical-lr lines, whose over side is the right, too.
func TestVerticalControlBaselines(t *testing.T) {
	got := anchorCase(t, `<style>.c{block-size:80px} input{font-family:Arial}</style>
<div style="writing-mode:vertical-rl;height:300px">
<div class=c>ab<input id=a1 value=x></div>
<div class=c>ab<input id=a2 type=color></div>
<div class=c>ab<input id=a3 type=checkbox></div>
<div class=c>ab<input id=a4 type=date></div>
</div>
<div style="writing-mode:vertical-lr;height:300px">
<div class=c>ab<input id=b1 value=x></div>
<div class=c>ab<input id=b2 type=color></div>
<div class=c>ab<input id=b3 type=checkbox></div>
<div class=c>ab<input id=b4 type=date></div>
</div>`,
		`[...document.querySelectorAll("input")].map(e => { const c = e.parentNode.getBoundingClientRect(), b = e.getBoundingClientRect(), r = document.createRange();
  r.selectNodeContents(e.parentNode.firstChild); const t = r.getBoundingClientRect(); return [b.x - c.x, b.width, t.x - c.x].join(",") }).join(" ")`)
	// the controls' offsets and widths, and the text's offset, from the
	// left of their 80px wide lines
	want := "59,21,61 53,27,58.5 64,13,62.5 58.67,21.33,60.84 0,21,2 0,27,5.5 4,13,2.5 0,21.33,2.16"
	if !nearNumbers(got, want, 0.51) {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// nearNumbers reports whether two lists of comma and space separated
// numbers are equal within tol.
func nearNumbers(got, want string, tol float64) bool {
	split := func(s string) []string {
		return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' })
	}
	g, w := split(got), split(want)
	if len(g) != len(w) {
		return false
	}
	for i := range g {
		a, err1 := strconv.ParseFloat(g[i], 64)
		b, err2 := strconv.ParseFloat(w[i], 64)
		if err1 != nil || err2 != nil || math.Abs(a-b) > tol {
			return false
		}
	}
	return true
}

// TestVerticalFieldScroll: a vertical textarea's lines overflow in the
// block direction, leftwards in vertical-rl, whose scroll origin is then
// at the right (negative scrollLeft); a vertical input's text overflows
// downwards.
func TestVerticalFieldScroll(t *testing.T) {
	got := anchorCase(t, `<style>textarea,input{font:13.333px Arial}</style>
<textarea id=a style="writing-mode:vertical-rl" rows=3 cols=10>line one
line two
line three
line four
line five
line six</textarea>
<textarea id=b style="writing-mode:vertical-lr" rows=3 cols=10>line one
line two
line three
line four
line five
line six</textarea>
<input id=c style="writing-mode:vertical-rl" size=5 value="a long value that overflows the box">`,
		`["a","b","c"].map(id => { const e = document.getElementById(id), o = [e.scrollWidth, e.clientWidth];
  e.scrollLeft = -1000; o.push(e.scrollLeft); e.scrollLeft = 1000; o.push(e.scrollLeft);
  e.scrollTop = 1000; o.push(e.scrollTop > 0 && Math.abs(e.scrollTop - (e.scrollHeight - e.clientHeight)) < 1); return o.join(",") }).join(" ")`)
	if want := "94,49,-45,0,false 94,49,0,45,false 17,17,0,0,true"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestVerticalFieldCaret finds the insertion point under a point of a
// vertical field (caretPositionFromPoint, as a click does) along its
// lines, which run down (up in sideways-lr) and follow one another
// leftwards in vertical-rl and rightwards in vertical-lr. The caret's
// rectangle spans its line, as scout's horizontal ones do (Chrome's are
// 1px thinner: 24,19,0).
func TestVerticalFieldCaret(t *testing.T) {
	got := anchorCase(t, `<input id=i value="abcdef" style="font:16px monospace;writing-mode:vertical-rl">
<input id=j value="abcdef" style="font:16px monospace;writing-mode:sideways-lr">
<textarea id=t rows=3 cols=6 style="font:16px/20px monospace;writing-mode:vertical-rl">abc
def
ghi</textarea>
<textarea id=u rows=3 cols=6 style="font:16px/20px monospace;writing-mode:vertical-lr">abc
def
ghi</textarea>`,
		`[["i",3,20],["i",8,40],["j",8,20],["t",5,30],["t",25,30],["t",45,30],["u",5,30],["u",25,30],["u",45,22]].map(([id, dx, dy]) => {
  const b = document.getElementById(id).getBoundingClientRect(), c = document.caretPositionFromPoint(b.x + dx, b.y + dy);
  return c.offsetNode.id + c.offset }).join(" ") + " " + (() => { const b = t.getBoundingClientRect(), r = document.caretPositionFromPoint(b.x + 25, b.y + 30).getClientRect();
  return [r.x - b.x, r.width, r.height].join(",") })()`)
	if want := "i2 i4 j6 t11 t7 t3 u3 u7 u10 23,20,0"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestVerticalFieldUpright: characters set upright in a vertical field
// (CJK, or any with text-orientation: upright) advance by their vertical
// advances, as painted, which wraps the lines of a textarea and places
// the caret: the offsets under points, and the caret's top.
func TestVerticalFieldUpright(t *testing.T) {
	got := anchorCase(t, `<input id=i value="ABCD" style="font:16px Arial;writing-mode:vertical-rl;text-orientation:upright">
<textarea id=t rows=2 style="font:16px/20px Arial;writing-mode:vertical-rl;text-orientation:upright;height:60px">ABCDEFG</textarea>`,
		`[["i",10,30],["i",10,45],["t",30,30],["t",10,30]].map(([id, dx, dy]) => { const b = document.getElementById(id).getBoundingClientRect(),
  c = document.caretPositionFromPoint(b.x + dx, b.y + dy); return c.offset + "@" + Math.round((c.getClientRect().y - b.y) * 100) / 100 }).join(" ")`)
	if want := "2@38 2@38 2@37 5@37"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestVerticalFieldKeys: in a vertical field the arrows along the lines
// move the caret along them (ArrowDown forward, but backward in
// sideways-lr, whose lines run up) and the others to the next line, on
// the left in vertical-rl, on the right in vertical-lr and sideways-lr.
func TestVerticalFieldKeys(t *testing.T) {
	p := inputTestPage(t, `<input id=j value="abcdef" style="font:16px monospace;writing-mode:sideways-lr">
<textarea id=t rows=3 cols=6 style="font:16px/20px monospace;writing-mode:vertical-rl">abc
def
ghi</textarea>
<textarea id=u rows=3 cols=6 style="font:16px/20px monospace;writing-mode:vertical-lr">abc
def
ghi</textarea>`)
	var got []string
	for _, id := range []string{"t", "u", "j"} {
		for _, key := range []string{"ArrowDown", "ArrowUp", "ArrowLeft", "ArrowRight"} {
			eval(t, p, `(() => { const e = document.getElementById('`+id+`'); e.focus(); e.setSelectionRange(5, 5) })()`)
			_ = p.Do(func(c *Context) { c.KeyDown(KeyInit{Key: key}) })
			got = append(got, eval(t, p, id+`.selectionStart`))
		}
	}
	if g, want := strings.Join(got, " "), "6 4 9 1 6 4 1 9 4 6 0 6"; g != want {
		t.Errorf("got  %s\nwant %s", g, want)
	}
}

// TestVerticalControlPaint checks what vertical controls paint: a text
// field's text runs down its length, a slider's thumb and a meter's fill
// start at the inline start, the top, or the bottom when right to left,
// and a menu list's chevron sits at the inline end.
func TestVerticalControlPaint(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><body style="margin:0;font:16px Arial">
<div style="writing-mode:vertical-rl;height:300px">
<input id=t value="WWWWWWWW" style="font:16px Arial"><div style="block-size:10px"></div>
<input id=r type=range value=20><div style="block-size:10px"></div>
<input id=r2 type=range value=20 dir=rtl><div style="block-size:10px"></div>
<meter id=m value=0.25></meter><div style="block-size:10px"></div>
<meter id=m2 value=0.25 dir=rtl></meter><div style="block-size:10px"></div>
<select id=s style="font-family:Arial"><option>One</select>
</div>`); err != nil {
		t.Fatal(err)
	}
	img, err := p.ScreenshotImage(ctx, ScreenshotOptions{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	box := func(id string) image.Rectangle {
		var r image.Rectangle
		p.Do(func(c *Context) {
			v, _ := c.Evaluate(`(() => { const r = document.getElementById('` + id + `').getBoundingClientRect(); return [r.x, r.y, r.right, r.bottom].map(Math.round).join() })()`)
			f := strings.Split(v.String(), ",")
			n := func(i int) int { v, _ := strconv.Atoi(f[i]); return v }
			r = image.Rect(n(0), n(1), n(2), n(3))
		})
		return r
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
	// the text: a column within the field's content box
	t1 := box("t")
	if in := ink(t1.Inset(3), dark); in.Dy() < 80 || in.Dx() > 14 || in.Min.Y > t1.Min.Y+6 {
		t.Errorf("text ink %v in field %v: want a column from the top", in, t1)
	}
	blue := func(c color.RGBA) bool { return c.B > 200 && c.R < 60 && c.G < 160 }
	// the thumb at 20% from the top, or the bottom
	for _, tc := range []struct {
		id  string
		rtl bool
	}{{"r", false}, {"r2", true}} {
		r := box(tc.id)
		want := r.Min.Y + 8 + int(0.2*float64(r.Dy()-16))
		if tc.rtl {
			want = r.Max.Y - 8 - int(0.2*float64(r.Dy()-16))
		}
		in := ink(r, blue)
		// the thumb is the widest part of the blue
		thumb := ink(image.Rect(r.Min.X, r.Min.Y, r.Min.X+2, r.Max.Y), blue)
		if thumb.Empty() || (thumb.Min.Y+thumb.Max.Y)/2 < want-2 || (thumb.Min.Y+thumb.Max.Y)/2 > want+2 {
			t.Errorf("#%s thumb %v (blue %v), want centered at y=%d", tc.id, thumb, in, want)
		}
	}
	green := func(c color.RGBA) bool { return c.G > 100 && c.R < 60 && c.B < 60 }
	for _, tc := range []struct {
		id  string
		rtl bool
	}{{"m", false}, {"m2", true}} {
		r := box(tc.id)
		in := ink(r, green)
		if in.Empty() || in.Dy() > r.Dy()/4+2 || !tc.rtl && in.Min.Y > r.Min.Y+1 || tc.rtl && in.Max.Y < r.Max.Y-1 {
			t.Errorf("#%s fill %v in %v (right to left: %v)", tc.id, in, r, tc.rtl)
		}
	}
	// the chevron in the last 12px, the text above it
	s := box("s")
	if in := ink(image.Rect(s.Min.X+1, s.Max.Y-14, s.Max.X-1, s.Max.Y-1), dark); in.Empty() || in.Dx() > 8 {
		t.Errorf("select chevron ink %v in %v", in, s)
	}
	if in := ink(image.Rect(s.Min.X+1, s.Min.Y+1, s.Max.X-1, s.Max.Y-14), dark); in.Dy() < 15 {
		t.Errorf("select text ink %v in %v", in, s)
	}
}
