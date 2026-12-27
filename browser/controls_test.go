package browser

import (
	"context"
	"fmt"
	"image/color"
	"testing"
	"time"
)

// TestDefaultFormControls checks Chrome's default control boxes (UA style
// sheet and intrinsic sizes, as Chromium lays them out with the same
// fonts) and their native look, which an author border gives up.
func TestDefaultFormControls(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><body style="margin:0">
<div><input id=t> <button id=b>Click me</button> <select id=s><option>Two longer</option></select></div>
<div><textarea id=ta></textarea> <input type=checkbox id=cb> <input type=file id=f></div>
<div><input id=red style="border:1px solid red"> <input type=date id=d value="2024-05-06"></div>`); err != nil {
		t.Fatal(err)
	}
	rects := map[string]string{
		"t":   "153x21", // Mac Chrome's text field widths (layout.charWidths)
		"b":   "67x21",
		"s":   "84x19", // Mac Chrome's menu list: 16px beside the text
		"ta":  "182x36",
		"cb":  "13x13",
		"f":   "253x21",
		"red": "151x19",
		"d":   "125x21",
	}
	for id, want := range rects {
		got := eval(t, p, `(() => { const r = document.getElementById('`+id+`').getBoundingClientRect(); return Math.round(r.width) + 'x' + Math.round(r.height) })()`)
		if got != want {
			t.Errorf("#%s: %s, want %s", id, got, want)
		}
	}
	if got := eval(t, p, `(() => { const s = getComputedStyle(document.getElementById('t')); return [s.borderTopWidth, s.borderTopStyle, s.paddingLeft, s.backgroundColor, s.appearance].join() })()`); got != "2px,inset,2px,rgb(255, 255, 255),auto" {
		t.Errorf("input style: %s", got)
	}
	if got := eval(t, p, `(() => { const s = getComputedStyle(document.getElementById('b')); return [s.boxSizing, s.paddingLeft, s.backgroundColor, s.textAlign].join() })()`); got != "border-box,6px,rgb(239, 239, 239),center" {
		t.Errorf("button style: %s", got)
	}

	img, err := p.ScreenshotImage(ctx, ScreenshotOptions{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	at := func(id string, dx, dy float64) color.RGBA {
		var x, y float64
		p.Do(func(c *Context) {
			v, _ := c.Evaluate(`(() => { const r = document.getElementById('` + id + `').getBoundingClientRect(); return r.x + ',' + r.y })()`)
			fmt.Sscanf(v.String(), "%g,%g", &x, &y)
		})
		return img.RGBAAt(int(x+dx), int(y+dy))
	}
	gray := color.RGBA{118, 118, 118, 255}
	// native: a 1px gray line, the rest of the 2px border is the fill
	if c := at("t", 0, 10); c != gray {
		t.Errorf("input border pixel %v, want %v", c, gray)
	}
	if c := at("t", 1, 10); c != (color.RGBA{255, 255, 255, 255}) {
		t.Errorf("input inner border pixel %v, want white", c)
	}
	if c := at("b", 0, 10); c != gray {
		t.Errorf("button border pixel %v, want %v", c, gray)
	}
	if c := at("b", 3, 10); c != (color.RGBA{239, 239, 239, 255}) {
		t.Errorf("button fill pixel %v", c)
	}
	// author border: CSS painting
	if c := at("red", 0, 10); c != (color.RGBA{255, 0, 0, 255}) {
		t.Errorf("author border pixel %v, want red", c)
	}
}

// TestPlaceholderColor covers ::placeholder styles: Chrome's gray by
// default, an author's color, and transparent (galaxus.ch's search field
// hides its placeholder under a label of its own).
func TestPlaceholderColor(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>body{margin:0} input,textarea{display:block;font:40px Arial;border:0;padding:0;width:300px;height:50px;resize:none}
		.r::placeholder{color:red} .t::placeholder{color:transparent}</style>
		<input id=d placeholder="█████"><input id=r class=r placeholder="█████"><input id=t class=t placeholder="█████"><textarea id=ta class=r placeholder="█████"></textarea>`); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `[getComputedStyle(document.getElementById("d"), "::placeholder").color, getComputedStyle(document.getElementById("r"), "::placeholder").color].join()`); got != "rgb(117, 117, 117),rgb(255, 0, 0)" {
		t.Errorf("computed ::placeholder colors: %s", got)
	}
	img, err := p.ScreenshotImage(ctx, ScreenshotOptions{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	// the middle of the first block glyph of each field
	for _, c := range []struct {
		y    int
		want color.RGBA
	}{{25, color.RGBA{117, 117, 117, 255}}, {75, color.RGBA{255, 0, 0, 255}}, {125, color.RGBA{255, 255, 255, 255}}, {175, color.RGBA{255, 0, 0, 255}}} {
		if got := img.RGBAAt(12, c.y); got != c.want {
			t.Errorf("placeholder pixel at y %d: %v, want %v", c.y, got, c.want)
		}
	}
}

// The intrinsic width includes fractional columns. Rounding each column
// independently at 14.5px would lose five CSS pixels at the default size.
func TestFractionalControlColumns(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><style>input, textarea { font:14.5px Arial }</style>
		<input size=21><textarea cols=20></textarea>`)
	if got := eval(t, p, `Array.from(document.querySelectorAll('input,textarea'), n => n.offsetWidth).join()`); got != "166,167" {
		t.Errorf("column widths = %s, want 166,167", got)
	}
}

func TestInputLineHeight(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><style>
		input { font:36px Arial; padding:0; border:0 }
	</style><input><input style="line-height:1.01"><input style="line-height:1.1">
	<input value="sample" style="line-height:37px"><input style="line-height:1.5">`)
	got := eval(t, p, `(() => {
		const h = [...document.querySelectorAll('input')].map(el => el.getBoundingClientRect().height);
		return [h[0] === h[1], ...h.slice(2)].join();
	})()`)
	if got != "true,39.59375,37,54" {
		t.Errorf("text input height: %s", got)
	}
}

// An input can have a percentage height in an auto-height container.
// Its intrinsic height then uses the editor's normal line height even
// when the host has a larger or smaller explicit line height.
func TestInputPercentageHeight(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><style>
		input { font:36px Arial; padding:0; border:0 }
	</style><div><input>
	<input style="height:100%; line-height:1.5">
	<input style="height:calc(10% + 10px); line-height:1.1">
	<input style="height:60px; line-height:1.5"></div>`)
	got := eval(t, p, `(() => {
		const fields = [...document.querySelectorAll('input')];
		const h = fields.map(el => el.getBoundingClientRect().height);
		return [h[0] === h[1], h[0] === h[2], h[3], getComputedStyle(fields[1]).lineHeight].join();
	})()`)
	if got != "true,true,60,54px" {
		t.Errorf("text input height: %s", got)
	}
}
