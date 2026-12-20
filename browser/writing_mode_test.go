package browser

import "testing"

// Writing modes (css-writing-modes-4) and the logical properties
// (css-logical-1) in vertical ones, with Chrome's values.

// TestWritingModeComputed covers writing-mode's computed values, an
// inline box in another writing mode than its parent (inline-block),
// and the logical properties mapped to the physical ones of vertical-rl,
// vertical-lr right to left and sideways-lr, as getComputedStyle reports
// them; and the boxes they give.
func TestWritingModeComputed(t *testing.T) {
	got := anchorCase(t, `<style>.v{writing-mode:vertical-rl;height:200px}</style>
<div id=a style="writing-mode:tb-rl"></div><div id=b style="writing-mode:lr"></div>
<div id=c style="writing-mode:sideways-lr;text-orientation:sideways-right"></div>
<span id=d style="writing-mode:vertical-rl">x</span>
<div class=v><span id=e style="writing-mode:vertical-lr">y</span><span id=f>z</span>
<div id=g style="margin-block-start:10px;margin-inline-end:20px;inline-size:100px;block-size:30px;padding-inline-start:3px;border-block:2px solid;float:inline-start"></div></div>
<div class=v style="writing-mode:vertical-lr;direction:rtl"><div id=h style="margin-inline-start:7px;inset-inline-end:1px;border-inline-start:4px solid;position:relative"></div></div>
<div id=i style="writing-mode:sideways-lr;margin-inline-start:5px;margin-block-end:6px"></div>`,
		`[cs("a","writing-mode"), cs("b","writing-mode"), cs("c","writing-mode")+"/"+cs("c","text-orientation"), cs("a","-webkit-writing-mode"), cs("d","display"), cs("e","display"), cs("f","display"),
 ["margin-top","margin-right","margin-bottom","margin-left","width","height","padding-top","border-right-width","border-left-width","border-top-width","float","margin-block-start","inline-size"].map(p => cs("g",p)).join(" "),
 ["margin-top","margin-bottom","right","bottom","top","border-bottom-width","border-top-width","margin-inline-start"].map(p => cs("h",p)).join(" "),
 ["margin-top","margin-bottom","margin-left","margin-right"].map(p => cs("i",p)).join(" "),
 r("g"), r("h")].join(" | ")`)
	want := "vertical-rl | horizontal-tb | sideways-lr/sideways | vertical-rl | inline-block | inline-block | inline | " +
		"0px 10px 20px 0px 30px 100px 3px 2px 2px 0px inline-start 10px 100px | 0px 7px 0px -1px 1px 4px 0px 7px | " +
		"0px 5px 0px 6px | 0,18,34,103 | 0,219,0,193"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestWebkitWritingMode: -webkit-writing-mode and -webkit-text-orientation
// declarations set writing-mode and text-orientation (Chrome's
// surrogates), keeping their own names in declaration blocks.
func TestWebkitWritingMode(t *testing.T) {
	got := anchorCase(t, `<div id=a style="-webkit-text-orientation:upright;writing-mode:vertical-rl">x</div><div id=b>y</div>
<div id=w style="-webkit-writing-mode:vertical-rl;height:100px">webkit</div>`,
		`[cs("a","text-orientation"), cs("a","-webkit-text-orientation"), cs("b","-webkit-text-orientation"), cs("w","writing-mode"), r("w"),
 (() => { const d = document.createElement("div"); d.style.webkitWritingMode = "vertical-lr"; return d.style.writingMode + "/" + d.style.cssText })()].join(" | ")`)
	want := "upright | upright | vertical-right | vertical-rl | 0,35,18,100 | /-webkit-writing-mode: vertical-lr;"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
