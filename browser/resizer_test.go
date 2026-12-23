package browser

import (
	"context"
	"fmt"
	"testing"
)

const resizerPage = `<!DOCTYPE html><style>body{margin:20px;font:16px Arial}div.r{overflow:auto;width:100px;height:60px;border:3px solid;padding:5px;margin:5px;}</style>
<textarea id=ta>text</textarea><textarea id=no style="resize:none">x</textarea><textarea id=dis disabled>x</textarea>
<div class=r id=both style="resize:both">both both both both both both both both both both</div><div class=r id=h style="resize:horizontal">h</div>
<div class=r id=v style="resize:vertical">v</div><div class=r id=vis style="resize:both;overflow:visible">vis</div>
<div class=r id=rtl style="resize:both;direction:rtl;margin-left:200px">rtl</div>
<div class=r id=bb style="resize:both;box-sizing:border-box;max-width:150px;min-height:40px">bb</div><div class=r id=inl style="resize:inline">inline</div>
<div class=r id=blk style="resize:block">block</div><div class=r id=zoom style="resize:both;zoom:2">zoom</div>
<div class=r id=pd style="resize:both">pd</div><div class=r id=pp style="resize:both">pp</div><div class=r id=hid style="resize:both;overflow:hidden">hid</div>
<div class=r id=clip style="resize:both;overflow:clip">clip</div><div class=r id=tf style="resize:both;transform:scale(2);transform-origin:0 0;margin-bottom:90px">tf</div>
<div class=r id=vrl style="resize:block;writing-mode:vertical-rl">vrl</div>
<div class=r id=cov style="resize:both;position:relative"><div style="position:absolute;inset:0"></div></div><iframe id=fr style="resize:both"></iframe>
<div class=r id=imp style="resize:both;width:80px!important">hm</div>
<script>pd.addEventListener('mousedown', (e) => e.preventDefault()); pp.addEventListener('pointerdown', (e) => e.preventDefault())</script>`

// TestResizer drags the corners of boxes: the sizes they get in their style
// attribute are Chrome's.
func TestResizer(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(700, 700)
	if err := p.SetContent(context.Background(), resizerPage); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id             string
		fx, fy, dx, dy float64 // from the box's right or left (> 0) and bottom, and the way dragged
		w, h, cursor   string
	}{
		{"ta", -6, -6, 40, 30, "216px", "60px", "nwse-resize"},
		{"ta", -14, -14, 10, 10, "226px", "70px", "nwse-resize"},
		{"ta", -19, -5, 10, 10, "226px", "70px", ""},
		{"ta", -5, -5, -400, -400, "9px", "9px", "nwse-resize"},
		{"no", -6, -6, 40, 30, "", "", ""},
		{"dis", -6, -6, 40, 30, "216px", "60px", "nwse-resize"},
		{"both", -8, -8, 21, 11, "121px", "71px", "nwse-resize"},
		{"both", -17, -17, 21, 11, "142px", "82px", "nwse-resize"},
		{"both", -19, -19, 21, 11, "142px", "82px", ""},
		{"h", -8, -8, 21, 11, "121px", "", "ew-resize"},
		{"v", -8, -8, 21, 11, "", "71px", "ns-resize"},
		{"vis", -8, -8, 21, 11, "", "", ""},
		{"rtl", -8, -8, 21, 11, "", "", ""},
		{"rtl", 8, -8, -21, 11, "121px", "71px", "nesw-resize"},
		{"bb", -8, -8, 100, -50, "200px", "15px", "nwse-resize"},
		{"inl", -8, -8, 21, 11, "121px", "", "ew-resize"},
		{"blk", -8, -8, 21, 11, "", "71px", "ns-resize"},
		{"zoom", -20, -20, 20, 10, "110px", "65px", "nwse-resize"},
		{"pd", -8, -8, 20, 10, "", "", "nwse-resize"},
		{"pp", -8, -8, 20, 10, "", "", "nwse-resize"},
		{"hid", -8, -8, 20, 10, "120px", "70px", "nwse-resize"},
		{"clip", -8, -8, 20, 10, "", "", ""},
		{"tf", -12, -12, 20, 10, "110px", "65px", "nwse-resize"},
		{"vrl", -8, -8, 20, 10, "120px", "", "ew-resize"},
		{"cov", -8, -8, 20, 10, "120px", "70px", "nwse-resize"},
		{"fr", -8, -8, 20, 10, "320px", "160px", "nwse-resize"},
		{"imp", -8, -8, 20, 10, "100px", "70px", "nwse-resize"},
	} {
		at := eval(t, p, `(() => { const e = document.getElementById('`+tc.id+`'); e.scrollIntoView({ block: 'nearest' }); const r = e.getBoundingClientRect(); return [r.x, r.y, r.width, r.height].join(' '); })()`)
		var x, y, w, h float64
		if _, err := fmt.Sscan(at, &x, &y, &w, &h); err != nil {
			t.Fatal(tc.id, at, err)
		}
		if x += tc.fx; tc.fx < 0 {
			x += w
		}
		y += h + tc.fy
		cursor := ""
		if err := p.Do(func(c *Context) {
			c.MouseEvent("mouseMoved", MouseInit{X: x, Y: y})
			cursor = c.ResizeCursor(c.HitTest(x, y), x, y)
			c.MouseEvent("mousePressed", MouseInit{X: x, Y: y, ClickCount: 1})
			c.MouseEvent("mouseMoved", MouseInit{X: x + tc.dx/2, Y: y + tc.dy/2, Buttons: 1})
			c.MouseEvent("mouseMoved", MouseInit{X: x + tc.dx, Y: y + tc.dy, Buttons: 1})
			c.MouseEvent("mouseReleased", MouseInit{X: x + tc.dx, Y: y + tc.dy, ClickCount: 1})
		}); err != nil {
			t.Fatal(err)
		}
		if cursor != tc.cursor {
			t.Errorf("%s: cursor %q, want %q", tc.id, cursor, tc.cursor)
		}
		got := eval(t, p, `getSelection().removeAllRanges(), `+tc.id+`.style.width + ' ' + `+tc.id+`.style.height`)
		want := tc.w + " " + tc.h
		if got != want {
			t.Errorf("%s dragged by %v, %v at %v, %v: %q, want %q", tc.id, tc.dx, tc.dy, tc.fx, tc.fy, got, want)
		}
	}
}
