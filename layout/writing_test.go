package layout_test

import (
	"math"
	"testing"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/layouttest"
)

// Vertical writing modes (css-writing-modes-4), with Chrome's values.

// textRects checks the rectangles of the text of the element #id.
func (d *doc) textRects(id string, want ...[4]float64) {
	d.t.Helper()
	b := d.box(id)
	var n *layout.Box
	for _, c := range b.Children {
		if c.IsText() {
			n = c
			break
		}
	}
	if n == nil {
		d.t.Fatalf("#%s has no text", id)
	}
	got := d.tree.TextRects(n.Node, 0, len(n.Node.Data))
	if len(got) != len(want) {
		d.t.Errorf("#%s text rects = %v, want %v", id, got, want)
		return
	}
	for i, r := range got {
		w := want[i]
		if math.Abs(r.X-w[0]) > 0.01 || math.Abs(r.Y-w[1]) > 0.01 || math.Abs(r.W-w[2]) > 0.01 || math.Abs(r.H-w[3]) > 0.01 {
			d.t.Errorf("#%s text rect %d = %v, want %v", id, i, r, w)
		}
	}
}

// Blocks flow right to left in vertical-rl and left to right in
// vertical-lr, their margins collapsing in the block axis; percentages
// and auto margins resolve on the logical axes; lines stack in the block
// direction.
func TestVerticalBlocks(t *testing.T) {
	d := lay(t, sans+`<div id=v style="writing-mode:vertical-rl;height:200px;padding:5px 10px 15px 20px">
	<div id=a style="margin:10px 0;width:30px">aa</div>
	<div id=b style="margin:20px 5px 0 15px;height:50%">bb</div>
	<div id=c style="height:60px;margin-top:auto;margin-bottom:auto;width:40px">c</div>
	<p id=p style="margin:0">Some text that wraps in vertical lines</p>
	</div>
	<div id=l style="writing-mode:vertical-lr;height:120px"><span id=s>vertical lr text</span><div id=e style="width:20px;margin-left:7px">e</div></div>`)
	d.rect("v", 0, 0, 174, 220)
	d.rect("a", 134, 15, 30, 180)
	d.rect("b", 111, 25, 18, 100)
	d.rect("c", 56, 75, 40, 60)
	d.rect("p", 20, 5, 36, 200)
	d.textRects("p", [4]float64{39, 5, 17, 167.1875}, [4]float64{21, 5, 17, 88.03125})
	d.rect("l", 0, 220, 45, 120)
	d.rect("s", 1, 220, 17, 94.25)
	d.rect("e", 25, 220, 20, 120)
}

// An orthogonal flow's inline size fits in its containing block's block
// size, else the initial containing block's; its block size is its
// content's, its auto margins in its parent's inline axis center it.
func TestOrthogonalFlows(t *testing.T) {
	d := lay(t, sans+`<div id=o1 style="writing-mode:vertical-rl">Short label</div>
	<div id=o2 style="writing-mode:vertical-rl;margin:0 auto">Centered</div>
	<div id=o3 style="writing-mode:vertical-rl;height:50px">wrapped orthogonal text</div>
	<div style="height:100px"><div id=o4 style="writing-mode:vertical-rl">in definite height block with text that wraps</div></div>
	<p style="margin:0">a <span id=o5 style="display:inline-block;writing-mode:vertical-lr">inline block</span> b</p>
	<div id=o6 style="writing-mode:vertical-rl;float:left">float</div>
	<div style="display:flex"><div id=o7 style="writing-mode:vertical-rl">flex item</div><div id=o8>x</div></div>
	<div style="position:relative;height:100px"><div id=o9 style="writing-mode:vertical-rl;position:absolute;right:10px;top:5px">abs</div></div>`)
	d.rect("o1", 0, 0, 18, 76.5)
	d.rect("o2", 391, 76.5, 18, 65.828125)
	d.rect("o3", 0, 142.328125, 54, 50)
	d.rect("o4", 0, 192.328125, 72, 100)
	d.rect("o5", 13.34375, 292.328125, 18, 79.15625)
	d.rect("o6", 0, 375.484375, 18, 30.25)
	d.rect("o7", 18, 375.484375, 18, 59.578125)
	d.rect("o8", 36, 375.484375, 8, 59.578125)
	d.rect("o9", 772, 440.0625, 18, 25.796875)
}

// Text in vertical lines: upright characters advance by the font's
// height when it has no vertical metrics, sideways-lr runs upwards,
// text-align and direction place lines on the inline axis, and inline
// boxes of other sizes align on the central baseline (vertical-lr turns
// what a line holds around: its over side is its block end).
func TestVerticalText(t *testing.T) {
	d := lay(t, sans+`<div id=t1 style="writing-mode:vertical-rl;text-orientation:upright;height:300px">ABC</div>
	<div id=t2 style="writing-mode:sideways-lr;height:300px">Sideways</div>
	<div id=t3 style="writing-mode:vertical-rl;height:300px;text-align:center">Centered</div>
	<div id=t4 style="writing-mode:vertical-rl;height:300px;direction:rtl">Right to left</div>
	<div id=t5 style="writing-mode:vertical-rl;height:300px">x<span id=t6 style="font-size:32px">Big</span>y</div>
	<div id=t7 style="writing-mode:vertical-lr;height:300px">x<span id=t8 style="font-size:32px">Big</span>y</div>`)
	d.textRects("t1", [4]float64{1, 0, 17, 51})
	d.rect("t2", 0, 300, 18, 300)
	d.textRects("t2", [4]float64{0, 531.515625, 17, 68.484375})
	d.textRects("t3", [4]float64{1, 717.078125, 17, 65.828125})
	d.textRects("t4", [4]float64{1, 1119.0625, 17, 80.9375})
	d.rect("t5", 0, 1200, 37, 300)
	d.rect("t6", 1, 1208, 36, 46.25)
	d.rect("t7", 0, 1500, 37, 300)
	d.textRects("t7", [4]float64{11, 1500, 17, 8})
	d.rect("t8", 1, 1508, 36, 46.25)
}

// Laying a vertical document out again from the cache maps the same
// physical geometry: the layout-space geometry is kept.
func TestVerticalRelayout(t *testing.T) {
	const src = sans + `<div style="writing-mode:vertical-rl;height:200px"><p id=p style="margin:5px">Some text that wraps in vertical lines</p><div id=x style="width:30px">x</div></div>`
	root, s := layouttest.Parse(src)
	opt := layout.Options{ViewportWidth: 800, ViewportHeight: 600}
	tree := layout.Layout(root, s, opt)
	p, x := layouttest.Find(root, "p"), layouttest.Find(root, "x")
	want := [2]layout.Rect{tree.BoundingRect(p), tree.BoundingRect(x)}
	for i := 0; i < 2; i++ {
		tree = layout.Relayout(tree, root, s, func(n *html.Node) bool { return n == x }, opt)
		if got := [2]layout.Rect{tree.BoundingRect(p), tree.BoundingRect(x)}; got != want {
			t.Fatalf("relayout %d: %v, want %v", i, got, want)
		}
	}
}

// An HTML root takes its body's writing mode and direction, the
// document's principal writing mode (css-writing-modes-4 §8): a
// vertical-rl body makes the root a vertical-rl block at the right of
// the viewport, whose overflow is to the left.
func TestPrincipalWritingMode(t *testing.T) {
	d := lay(t, `<html id=h><body id=b style="writing-mode:vertical-rl;margin:8px;font:16px Arial"><p id=p style="margin:0;height:100px">text</p></body></html>`)
	d.rect("h", 766, 0, 34, 600)
	d.rect("b", 774, 8, 18, 584)
	d.rect("p", 774, 8, 18, 100)
}

// A text field in a vertical writing mode is as long as a horizontal one
// is wide (#g): its size times the font's horizontal average character
// width and the extra of its maximum one (charWidths), not the central
// baseline's ascent. (Mac Chrome's widths, as TestReplacedAndControls's;
// Chrome on Linux, whose average width comes from the font's OS/2 table,
// makes both 177px plus padding and border.)
func TestVerticalTextFieldSize(t *testing.T) {
	d := lay(t, `<style>body{margin:0} input{padding:0}</style><div style="writing-mode:vertical-rl;height:400px"><input id=d><input id=e size=1></div>
	<input id=f style="writing-mode:vertical-lr"><input id=g>`)
	d.rect("d", 0, 0, 19, 149)
	d.rect("e", 0, 149, 19, 16)
	d.rect("f", 0, 400, 19, 149)
	d.rect("g", 19, 535, 149, 19)
}

// A vertical-lr line's over side is its block end (the right): an atomic
// inline aligned on it keeps its block-start margin on the left, as in
// Chrome.
func TestVerticalLRAtomicMargins(t *testing.T) {
	d := lay(t, sans+`<div style="writing-mode:vertical-lr;height:200px">
	<div style="width:40px"><img id=a style="width:13px;height:13px;margin-left:10px"></div>
	<div style="width:40px"><img id=b style="width:13px;height:13px;margin-right:10px"></div>
	<div style="width:40px">x<span id=c style="display:inline-block;width:13px;height:13px;margin-left:30px"></span>y</div></div>`)
	d.rect("a", 10, 0, 13, 13)
	d.rect("b", 40, 0, 13, 13)
	d.rect("c", 110, 8, 13, 13)
}
