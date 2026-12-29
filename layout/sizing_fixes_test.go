package layout_test

import "testing"

// TestContentKeywordMinMax: min-content, max-content and fit-content in
// min-width and max-width resolve from the box's content, for blocks and
// for flex items' min and max main sizes (min-height in a column: the
// content height). Two floats make the content 150px wide at min-content
// and 190px at max-content. The expected values are Chrome's.
func TestContentKeywordMinMax(t *testing.T) {
	d := lay(t, `<style>body { margin: 0 } div { display: flow-root }
		.a { float: left; width: 150px; height: 10px } .b { float: left; width: 40px; height: 10px }</style>
		<div style="display:flex;width:100px"><div id=f1 style="min-width:max-content"><i class=a></i><i class=b></i></div><div id=f2 style="width:50px;height:10px;flex:none"></div></div>
		<div style="display:flex;width:400px"><div id=f3 style="flex:1 0 0;max-width:min-content"><i class=a></i><i class=b></i></div></div>
		<div style="display:flex;width:100px"><div id=f4 style="min-width:fit-content;padding:0 5px"><i class=a></i><i class=b></i></div></div>
		<div id=b1 style="width:20px;min-width:max-content"><i class=a></i><i class=b></i></div>
		<div id=b2 style="width:300px;max-width:min-content;padding-left:10px"><i class=a></i><i class=b></i></div>
		<div id=b3 style="width:10px;min-width:fit-content"><i class=a></i><i class=b></i></div>
		<div style="width:170px"><div id=b4 style="max-width:fit-content"><i class=a></i><i class=b></i></div></div>
		<div style="display:flex;flex-direction:column;width:300px"><div id=c1 style="max-width:max-content"><i class=a></i><i class=b></i></div></div>
		<div style="display:flex;flex-direction:column;height:30px;width:300px"><div id=c2 style="min-height:min-content"><div style="height:50px"></div></div></div>
		<div id=b5 style="width:100px;min-width:max-content;max-width:200px"><i class=a></i><i class=b></i></div>
		<div id=b6 style="width:300px;max-width:min-content;min-width:170px"><i class=a></i><i class=b></i></div>`)
	d.rect("f1", 0, 0, 190, 10)
	d.rect("f2", 190, 0, 50, 10)
	d.rect("f3", 0, 10, 150, 20)
	d.rect("f4", 0, 30, 160, 20)
	d.rect("b1", 0, 50, 190, 10)
	d.rect("b2", 0, 60, 160, 20)
	d.rect("b3", 0, 80, 190, 10)
	d.rect("b4", 0, 90, 170, 20)
	d.rect("c1", 0, 110, 190, 10)
	d.rect("c2", 0, 120, 300, 50)
	d.rect("b5", 0, 150, 190, 10)
	d.rect("b6", 0, 160, 170, 20) // the minimum wins
}

// TestPercentHeightRatioWidth: a percentage height that heights further
// up make definite gives a box's max-content width through its ratio, for
// boxes with an aspect-ratio and for replaced ones. The expected values
// are Chrome's.
func TestPercentHeightRatioWidth(t *testing.T) {
	d := lay(t, `<style>body { margin: 0 } .o, .a, .h { display: flex; align-items: center }
		.o { height: 56px } .a { height: 40px } .h { height: 100% }
		.i { height: 100%; aspect-ratio: 1 } .s { flex-shrink: 0; overflow: hidden; height: 100% }
		svg { display: block; height: 100%; width: auto }</style>
		<div class=o><div class=a id=t1><div class=h><div class=i></div></div></div></div>
		<div class=o><div class=a id=t2><div class=h><div class=s><svg viewBox="0 0 98 40"></svg></div></div></div></div>
		<div class=o><div class=o style="height:100%"><div class=a id=t3><div class=h><div class=i></div><div class=s><svg viewBox="0 0 98 40"></svg></div></div></div></div></div>
		<div class=o><div id=t4 style="height:40px"><div style="height:100%"><div class=i></div></div></div></div>
		<div class=o style="align-items:stretch"><div id=t5><div class=i></div></div></div>
		<div class=o><div id=t6 style="height:40px"><div><div class=i></div></div></div></div>
		<div style="float:left;height:40px" id=t7><div class=h style="max-height:50%"><div class=i></div></div></div>`)
	d.rect("t1", 0, 8, 40, 40)
	d.rect("t2", 0, 64, 98, 40)
	d.rect("t3", 0, 120, 138, 40)
	d.rect("t4", 0, 176, 40, 40)
	d.rect("t5", 0, 224, 56, 56)
	d.rect("t6", 0, 288, 0, 40) // (an auto height between them)
	d.rect("t7", 0, 336, 20, 40)
}
