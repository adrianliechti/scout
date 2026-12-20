package browser

import (
	"math"
	"strconv"
	"strings"
	"testing"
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
