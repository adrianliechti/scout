package layout_test

import (
	"testing"

	"github.com/adrianliechti/scout/layout"
)

// Emphasis marks (css-text-decor-4 §3), with Chrome 158's values: the
// marks take no room in their line box but move lines apart where they
// would reach into the line before (or after), as ruby annotations do.

// TestEmphasisLineSpacing: marks over the first line overlap the margin
// above it but not a border, and fill the room the line before leaves
// below its em box; the line after under-marks moves down, and the
// last line's extend their block, past its padding. A tight line-height
// moves lines further apart; a span with marks moves only its line.
func TestEmphasisLineSpacing(t *testing.T) {
	d := lay(t, sans+`<style>div.t { width: 200px; margin: 0 0 10px 0 }</style>
<div class=t id=a0>Hello world</div>
<div class=t id=a1 style="text-emphasis: dot">Hello world</div>
<div class=t id=a2 style="line-height: 0.5; text-emphasis: dot">Hello world</div>
<div class=t id=a3 style="text-emphasis: dot; text-emphasis-position: under">Hello world</div>
<div class=t id=a4 style="text-emphasis: dot">Hello world hello world hello world hello world hello world</div>
<div class=t id=a5 style="line-height: 1; text-emphasis: dot">Hello world hello world hello world hello world hello world</div>
<div class=t id=a6 style="line-height: 1; text-emphasis: dot; text-emphasis-position: under">Hello world hello world hello world hello world hello world</div>
<div class=t id=a7 style="line-height: 1">Hello <span id=s7 style="text-emphasis: dot">world</span> hello world hello world <span id=s7b style="text-emphasis: dot">hello</span> world hello world</div>
<div class=t id=a8 style="line-height: 0.5; text-emphasis: dot">Hello world hello world hello world hello world hello world</div>
<div class=t id=a9 style="line-height: 1; font-size: 30px; padding-top: 1px; text-emphasis: circle">Hello world hello world</div>
<div class=t id=a10 style="line-height: 1; font-size: 30px; border-top: 1px solid; text-emphasis: sesame">Hello world hello world</div>
<div class=t id=a11 style="line-height: 1; display: flow-root; margin-top: 20px; text-emphasis: dot">Hello world hello world hello world hello world</div>
<div class=t id=a12 style="line-height: 1; padding-bottom: 5px; text-emphasis: dot; text-emphasis-position: under">Hello world hello world</div>
<div class=t id=a13 style="line-height: 1">Small <span id=s13 style="font-size: 30px; text-emphasis: dot">Big</span> text and more text here to wrap the line</div>
<div class=t id=a14 style="line-height: 1; font-size: 15px; text-emphasis: dot">Odd size 15px text here to wrap the line</div>`)
	d.rect("a0", 0, 0, 200, 18)
	d.rect("a1", 0, 28, 200, 18)
	d.rect("a2", 0, 56, 200, 9)
	d.textRects("a2", [4]float64{0, 52, 79.140625, 17})
	d.rect("a3", 0, 75, 200, 25)
	d.rect("a4", 0, 110, 200, 66)
	d.textRects("a4", [4]float64{0, 110, 198.328125, 17}, [4]float64{0, 134, 157.421875, 17}, [4]float64{0, 158, 38.234375, 17})
	d.rect("a5", 0, 186, 200, 64)
	d.textRects("a5", [4]float64{0, 185, 198.328125, 17}, [4]float64{0, 209, 157.421875, 17}, [4]float64{0, 233, 38.234375, 17})
	d.rect("a6", 0, 260, 200, 72)
	d.rect("a7", 0, 342, 200, 56)
	d.rect("s7", 40.90625, 341, 38.234375, 17)
	d.rect("s7b", 42.6875, 365, 33.8125, 17)
	d.rect("a8", 0, 408, 200, 50)
	d.textRects("a8", [4]float64{0, 405, 198.328125, 17}, [4]float64{0, 425, 157.421875, 17}, [4]float64{0, 445, 38.234375, 17})
	d.rect("a9", 0, 468, 200, 78)
	d.rect("a10", 0, 556, 200, 89)
	d.rect("a11", 0, 665, 200, 48)
	d.textRects("a11", [4]float64{0, 672, 198.328125, 17}, [4]float64{0, 696, 119.171875, 17})
	d.rect("a12", 0, 723, 200, 24)
	d.rect("a13", 0, 757, 200, 50)
	d.rect("s13", 44.453125, 759, 43.359375, 33)
	d.rect("a14", 0, 817, 200, 37)
}

// TestEmphasisVertical: in vertical-rl lines the marks are on the right
// (over) side, the block-start one, or the left (text-emphasis-position
// left); in vertical-lr, the right side is the block end; sideways-lr
// sets them on the right, its under side. An inline-block makes room for
// the marks of its first line.
func TestEmphasisVertical(t *testing.T) {
	const ja = "日本語の文章です。強調点を付けます。日本語の文章です。"
	d := lay(t, sans+`<style>div.v { height: 120px; display: inline-block; vertical-align: top; margin-right: 10px; line-height: 1 }</style>
<div><div id=v0 class=v style="writing-mode: vertical-rl; text-emphasis: dot">`+ja+`</div><div id=v1 class=v style="writing-mode: vertical-rl; text-emphasis: dot; text-emphasis-position: over left">`+ja+`</div><div id=v2 class=v style="writing-mode: vertical-lr; text-emphasis: dot">`+ja+`</div><div id=v3 class=v style="writing-mode: vertical-lr; text-emphasis: dot; text-emphasis-position: over left">`+ja+`</div><div id=v4 class=v style="writing-mode: vertical-rl; line-height: normal; text-emphasis: dot">Hello world hello world hello</div><div id=v5 class=v style="writing-mode: sideways-rl; text-emphasis: dot">Hello world hello world hello</div><div id=v6 class=v style="writing-mode: sideways-lr; text-emphasis: dot">Hello world hello world hello</div></div>`)
	d.rect("v0", 0, 8, 75, 120)
	d.textRects("v0", [4]float64{50, 8, 17, 107.421875}, [4]float64{25, 8, 17, 89.078125}, [4]float64{0, 8, 17, 34.28125})
	d.rect("v1", 85, 8, 72, 120)
	d.textRects("v1", [4]float64{141, 8, 17, 107.421875}, [4]float64{117, 8, 17, 89.078125}, [4]float64{93, 8, 17, 34.28125})
	d.rect("v2", 167, 8, 75, 120)
	d.textRects("v2", [4]float64{167, 8, 17, 107.421875}, [4]float64{192, 8, 17, 89.078125}, [4]float64{217, 8, 17, 34.28125})
	d.rect("v3", 252, 8, 72, 120)
	d.rect("v4", 334, 8, 51, 120)
	d.rect("v5", 395, 8, 48, 120)
	d.rect("v6", 453, 8, 48, 120)
}

// TestEmphasisAtomic: an atomic inline with emphasis marks of its own
// (an image inheriting them too) has them over its top edge, which moves
// its line down; under its top, they don't reach out of it.
func TestEmphasisAtomic(t *testing.T) {
	d := lay(t, sans+`<style>.ib { display: inline-block; width: 50px; height: 30px } div.t { margin-bottom: 10px; width: 300px }</style>
<div class=t id=d1 style="line-height: 1"><span class=ib id=i1 style="text-emphasis: dot; text-emphasis-position: under"></span> text<br>second line</div>
<div class=t id=d2 style="line-height: 1"><span class=ib id=i2 style="text-emphasis: dot; text-emphasis-position: under; vertical-align: top"></span> text<br>second line</div>
<div class=t id=d3 style="line-height: 1">first line<br><span class=ib id=i3 style="text-emphasis: dot"></span> text</div>
<div class=t id=d4 style="line-height: 1">first line<br><span class=ib id=i4 style="text-emphasis: dot; vertical-align: bottom"></span> text</div>
<div class=t id=d5 style="line-height: 1; text-emphasis: dot">first line<br><img id=i5 style="width: 20px; height: 20px"> text</div>
<div class=t id=d6 style="line-height: 1; text-emphasis: dot; text-emphasis-position: under"><img id=i6 style="width: 20px; height: 20px; vertical-align: -10px"> text<br>last line</div>`)
	d.rect("d1", 0, 0, 300, 49)
	d.rect("d2", 0, 59, 300, 46)
	d.rect("d3", 0, 115, 300, 57)
	d.rect("i3", 0, 139, 50, 30)
	d.rect("d4", 0, 182, 300, 54)
	d.rect("i4", 0, 206, 50, 30)
	d.rect("d5", 0, 246, 300, 47)
	d.rect("i5", 0, 270, 20, 20)
	d.rect("d6", 0, 303, 300, 48)
	d.rect("i6", 0, 306, 20, 20)
}

// TestEmphasisTakes: which characters take a mark (Chrome's
// CanReceiveTextEmphasis).
func TestEmphasisTakes(t *testing.T) {
	for _, c := range "aZ09漢あア#%&@§¶‰﹟＃٪+=$^`|~©°€☆😀\u0301\ue000" {
		if !layout.EmphasisTakes(c) {
			t.Errorf("%U takes no mark", c)
		}
	}
	for _, c := range " \t\n\u00a0\u3000\u2028\u200b\u200d\u00ad.,;:!?'\"()[]{}-_/\\*。、「」・…―〜\u1361\u0f0b\U00010100\U000e0001\u0378" {
		if layout.EmphasisTakes(c) {
			t.Errorf("%U takes a mark", c)
		}
	}
}

// TestEmphasisRoom: the room above a block's first line for its marks is
// its padding, the margins collapsing at its top and what the block
// before it leaves below its last line (with that block's padding, when
// there is some), through blocks without lines; not its parent's padding,
// nor anything past a border or at the start of a formatting context.
func TestEmphasisRoom(t *testing.T) {
	d := lay(t, `<style>body { margin: 8px; font-family: Arial; font-size: 16px } .e { text-emphasis: dot; line-height: 1 } .lh { line-height: 1 } .lo { line-height: 20px }</style>
<div id=a0 class=e>first block</div>
<div style="padding-top: 3px"><div id=a1 class=e>nested in padding</div></div>
<div class=lh style="padding-bottom: 3px">text with padding bottom</div>
<div id=a2 class=e>after padding</div>
<div class=lh style="margin-bottom: 20px">text</div>
<div id=a3 class=e style="margin-top: -15px">negative margin</div>
<div class=lo>x</div>
<div style="height: 3px"></div>
<div id=a4 class=e>after empty after space</div>
<div class=lo style="padding-bottom: 2px">y</div>
<div id=a5 class=e>after padded</div>
<div class=lo>x</div>
<div style="height: 1px; border-bottom: 1px solid"></div>
<div id=a6 class=e>after border block</div>`)
	d.rect("a0", 8, 8, 784, 16)
	d.rect("a1", 8, 27, 784, 24)
	d.rect("a2", 8, 70, 784, 24)
	d.rect("a3", 8, 115, 784, 19)
	d.rect("a4", 8, 157, 784, 19)
	d.rect("a5", 8, 198, 784, 20)
	d.rect("a6", 8, 240, 784, 24)
}
