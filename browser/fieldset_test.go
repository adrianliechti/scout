package browser

import "testing"

// TestFieldsetGeometry covers a fieldset with a rendered legend as the
// DOM sees it, with Chrome's values: the legend on the border, the
// fieldset's client size (its padding box) and scroll size (its content
// box's, below the legend), scrolling that moves the content but not the
// legend, offsets, a legend's align attribute (text-align and
// justify-self), a vertical-rl fieldset's legend on the right, and the
// controls of the first legend of a disabled fieldset, which are not
// disabled. (A font size whose 0.35em padding is whole LayoutUnits.)
func TestFieldsetGeometry(t *testing.T) {
	got := anchorCase(t, `<style>fieldset{font-size:20px}</style><fieldset id=f><legend id=l>Legend text</legend><div id=c>content</div></fieldset>
<fieldset id=s style="height:80px;overflow:auto;position:relative"><legend id=sl>Scroll</legend><div id=sc style="height:200px">tall</div></fieldset>
<fieldset id=a style="width:300px"><legend id=al align=right>Right</legend></fieldset>
<fieldset id=v style="writing-mode:vertical-rl"><legend id=vl>Vertical</legend>content</fieldset>
<form><fieldset id=d disabled><legend><input id=i1><button id=b1>b</button></legend><input id=i2><legend><input id=i3></legend></fieldset></form>`,
		`[r("f"), r("l"), r("c"), (e => [e.offsetLeft, e.offsetTop, e.offsetWidth, e.offsetHeight, e.clientTop, e.clientWidth, e.clientHeight, e.scrollWidth, e.scrollHeight].join(","))(document.getElementById("f")),
 (e => [e.offsetLeft, e.offsetTop, e.offsetParent.id].join(","))(document.getElementById("sl")),
 (e => [e.clientHeight, e.scrollHeight].join(","))(document.getElementById("s")),
 (e => { e.scrollTop = 50; return [e.scrollTop, r("sl"), r("sc"), document.getElementById("sc").offsetTop].join(" ") })(document.getElementById("s")),
 r("al"), cs("al", "text-align"), cs("al", "justify-self"),
 r("v"), r("vl"),
 ["i1", "b1", "i2", "i3"].map(id => document.getElementById(id).matches(":disabled")).join(",")].join(" | ")`)
	want := "2,0,1276,67.5 | 19,0,108.53,23 | 19,30,1242,23 | 2,0,1276,68,2,1272,64,1272,43 | 15,-2,s | 100,220 | 50 19,67.5,54.02,23 19,47.5,1242,200 28 | 268.3,171,50.7,23 | right | right | 0,217.5,67.5,103.59 | 44.5,234.5,23,69.59 | false,false,true,true"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestFieldsetOffsets covers the offsets of a positioned fieldset's
// content, with Chrome's values: an absolutely positioned box's
// containing block is the fieldset's content box, below the legend, and
// Chrome measures its offsets from that box less the fieldset's border
// (scrolling aside).
func TestFieldsetOffsets(t *testing.T) {
	got := anchorCase(t, `<fieldset id=f style="position:relative;border:5px solid;padding:3px 7px"><legend id=l>Pos</legend><div id=a style="position:absolute;top:10px;left:20px">abs</div><div id=b>x<span id=s style="position:absolute">sp</span></div></fieldset>
<fieldset id=g style="position:relative;height:60px;overflow:auto"><legend>Scr</legend><div style="height:200px"></div><div id=c style="position:absolute;top:30px;left:4px">abs</div></fieldset>`,
		`(document.getElementById("g").scrollTop = 20, ["l", "a", "b", "s", "c"].map(id => { const e = document.getElementById(id); return [e.offsetLeft, e.offsetTop, e.offsetParent.id].join(",") }).join(" "))`)
	want := "7,-5,f 15,5,f 7,16,f 10,-2,f 2,28,g"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
