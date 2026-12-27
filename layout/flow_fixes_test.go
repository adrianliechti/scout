package layout_test

import (
	"testing"

	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/layouttest"
)

// A sticky box moves with the viewport's scroll position (Tree.Scroll),
// within its containing block (Chrome's values).
func TestStickyScroll(t *testing.T) {
	d := lay(t, `<body style="margin:0"><div id=h style="position:sticky;top:10px;height:50px"></div><div style="height:2000px"></div></body>`)
	d.rect("h", 0, 10, 800, 50)
	if !d.tree.Scroll(0, 500) {
		t.Fatal("Scroll: no sticky boxes")
	}
	d.rect("h", 0, 510, 800, 50)
	d.tree.Scroll(0, 3000) // the body ends at 2050
	d.rect("h", 0, 2000, 800, 50)
	if lay(t, `<div style="position:relative;top:10px">x</div>`).tree.Scroll(0, 100) {
		t.Error("Scroll: a tree without sticky boxes depends on the scroll position")
	}
}

// The second line needs the same width as the same words set alone,
// even if the preceding line ended between two layout units.
func TestWrappedLineRounding(t *testing.T) {
	d := lay(t, sans+`<style>p{margin:0;font:16px/20px Arial;width:126.296875px}</style>
 <p id=alone>late at night again</p>
 <p id=wrapped>W aaaaaaaaaa late at night again</p>
 <p id=wider style="width:126.3125px">W aaaaaaaaaa late at night again</p>`)
	d.eq("alone", d.find("alone").H, 40)
	d.eq("wrapped", d.find("wrapped").H, 60)
	d.eq("one layout unit wider", d.find("wider").H, 40)
}

func TestBlockInInlineStaticPosition(t *testing.T) {
	d := lay(t, sans+`<style>
		section {display:flow-root;position:relative}
		header {height:32px;margin-bottom:8px}
		h3 {position:absolute;margin:0;width:1px;height:20px}
		.part {display:inline} p {height:24px;margin:16px 0 8px}
	</style>
	<section><header></header><h3 id=a></h3><div class=part><div><p></p></div></div></section>
	<section id=b><header></header><h3 id=plain></h3><div><p></p></div></section>
	<section id=c><header></header><h3 id=negative></h3><div class=part><div id=empty></div><p style="margin-top:-16px"></p></div></section>
	<section id=d><header></header><h3 id=end></h3><div class=part><div></div></div><p></p></section>
    <section id=e><h3 id=first></h3><div class=part><div id=lead></div><p></p></div></section>`)
	d.eq("static position in split inline", d.find("a").Y, 48)
	d.eq("ordinary block", d.find("plain").Y-d.find("b").Y, 40)
	d.eq("negative margin", d.find("negative").Y-d.find("c").Y, 24)
	d.eq("collapsed empty block", d.find("empty").Y-d.find("c").Y, 24)
	d.eq("outside the inline", d.find("end").Y-d.find("d").Y, 40)
	d.eq("no previous block", d.find("first").Y-d.find("e").Y, 0)
	d.eq("initial empty block", d.find("lead").Y-d.find("e").Y, 16)
}

// Inline content is painted once, in the inline phase of its (pseudo)
// stacking context: that of a positioned inline box, and the text of a
// float (whose text runs share its style) in a float.
func TestInlinePaintedOnce(t *testing.T) {
	for _, tc := range []struct {
		src  string
		want int
	}{
		{`<p>a <span style="position:relative;top:1px">text <b>bold</b></span></p>`, 5}, // "a ", span, "text ", b, "bold"
		{`<div style="float:left"><div style="float:left">text <b>bold</b></div></div>`, 3},
	} {
		root, s := layouttest.Parse(tc.src)
		tree := layout.Layout(root, s, layout.Options{ViewportWidth: 800, ViewportHeight: 600})
		n := 0
		for _, it := range tree.DisplayList() {
			if it.Kind == layout.ItemText || it.Kind == layout.ItemInline {
				n++
			}
		}
		if n != tc.want {
			t.Errorf("%s: %d inline and text items, want %d", tc.src, n, tc.want)
		}
	}
}

// Clearance in flex and grid items, whose layouts the cache keeps: the
// same geometry with and without it, and Chrome's.
func TestClearanceCached(t *testing.T) {
	defer layout.SetCache(true)
	const src = `<body style="margin:0"><div style="display:flex;flex-direction:column">
		<div id=i1><div style="float:left;width:100px;height:40px"></div><div style="clear:both"></div></div>
		<div style="display:grid"><div id=i2><div style="float:right;width:10px;height:30px"></div><div style="clear:right"></div><p style="margin:5px 0">x</p></div></div>
		</div></body>`
	var geo [2]string
	for i, on := range []bool{false, true} {
		layout.SetCache(on)
		d := lay(t, src)
		d.rect("i1", 0, 0, 800, 40)
		d.eq("i2 height", d.find("i2").H, 58) // 30, then p and its margins
		geo[i] = d.tree.Geometry()
	}
	if geo[0] != geo[1] {
		t.Error("the layout differs with the cache")
	}
}

// A wrapping line that floats leave too little room for moves down to the
// next float bottom where it fits, or below the floats (CSS 2 §9.5); a
// float placed at the start of the line stays where it is (Chrome's values).
func TestLineBelowFloats(t *testing.T) {
	const style = `<style>.c{display:flow-root;width:300px;line-height:20px}
		.f{float:left;width:100px;height:100px}
		.m{display:inline-block;height:10px;vertical-align:top}</style>`
	for _, tc := range []struct {
		name, src  string
		x, y, w, h float64 // #m
		bh         float64 // #b's height
	}{
		{"narrow block", `<div class=f></div><div id=b style="width:77px"><span class=m id=m style="width:5px"></span></div>`, 0, 100, 5, 10, 120},
		{"wide atom", `<div class=f></div><div id=b><span class=m id=m style="width:250px"></span></div>`, 0, 100, 250, 10, 120},
		{"wider than the block", `<div class=f></div><div id=b><span class=m id=m style="width:350px"></span></div>`, 0, 100, 350, 10, 120},
		{"fits", `<div class=f></div><div id=b><span class=m id=m style="width:200px"></span></div>`, 100, 0, 200, 10, 20},
		{"nowrap stays", `<div class=f></div><div id=b style="width:77px;white-space:nowrap"><span class=m id=m style="width:5px"></span></div>`, 100, 0, 5, 10, 20},
		{"pre-wrap moves", `<div class=f></div><div id=b style="white-space:pre-wrap"><span class=m id=m style="width:250px"></span></div>`, 0, 100, 250, 10, 120},
		{"next float bottom", `<div class=f style="width:200px;height:40px"></div><div class=f style="width:120px;height:40px;clear:left"></div>
			<div id=b><span class=m id=m style="width:150px"></span></div>`, 120, 40, 150, 10, 60},
		{"right float", `<div class=f style="float:right;width:250px;height:50px"></div><div id=b><span class=m id=m style="width:80px"></span></div>`, 0, 50, 80, 10, 70},
		{"text-indent", `<div class=f></div><div id=b style="text-indent:150px"><span class=m id=m style="width:100px"></span></div>`, 150, 100, 100, 10, 120},
		{"second line", `<div class=f></div><div id=b><span class=m style="width:10px"></span> <span class=m id=m style="width:250px"></span></div>`, 0, 100, 250, 10, 120},
		{"centered", `<div class=f></div><div id=b style="width:77px;text-align:center"><span class=m id=m style="width:7px"></span></div>`, 35, 100, 7, 10, 120},
		{"float at the line start", `<div id=b style="width:200px"><span class=f id=f style="width:150px;height:50px"></span><span class=m id=m style="width:100px"></span></div>`, 0, 50, 100, 10, 70},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := lay(t, sans+style+`<div class=c>`+tc.src+`</div>`)
			d.rect("m", tc.x, tc.y, tc.w, tc.h)
			d.eq("#b height", d.find("b").H, tc.bh)
			if tc.name == "float at the line start" {
				d.rect("f", 0, 0, 150, 50)
			}
		})
	}

	// A word overflow-wrap broke for a narrow line is whole again on the
	// line below the float.
	for _, wrap := range []string{"anywhere", "break-word"} {
		const word = `<span id=m>WWWWW</span>`
		free := lay(t, sans+style+`<div class=c style="overflow-wrap:`+wrap+`">`+word+`</div>`).find("m")
		d := lay(t, sans+style+`<div class=c><div class=f style="width:290px;height:30px"></div><div style="overflow-wrap:`+wrap+`">`+word+`</div></div>`)
		d.rect("m", 0, free.Y+30, free.W, free.H)
	}
}

// A filter (as a transform, and paint containment) makes a box the
// containing block of its fixed positioned descendants, which then scroll
// with it (Chrome's geometry); one with a fixed containing block stays
// in the viewport.
func TestFixedContainingBlock(t *testing.T) {
	d := lay(t, `<body style="margin:0"><div style="height:100px"></div>
		<div style="filter:grayscale(1);margin-left:50px;width:200px;height:100px"><div id=in style="position:fixed;left:10px;top:10px;width:20px;height:20px"></div></div>
		<div id=out style="position:fixed;left:10px;top:10px;width:20px;height:20px"></div>
		<div style="height:2000px"></div></body>`)
	d.rect("in", 60, 110, 20, 20)
	d.rect("out", 10, 10, 20, 20)
	if d.box("in").Fixed() || !d.box("out").Fixed() {
		t.Errorf("fixed: in %v, out %v; want false, true", d.box("in").Fixed(), d.box("out").Fixed())
	}
	// its percentages are of the containing block's
	d = lay(t, `<body style="margin:0"><div style="filter:blur(1px);width:200px;height:100px;margin-top:30px">
		<div id=in style="position:fixed;right:0;bottom:0;width:50%;height:50%"></div></div></body>`)
	d.rect("in", 100, 80, 100, 50)
}
