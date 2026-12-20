package browser

import "testing"

// text-emphasis (css-text-decor-4 §3), with Chrome 158's values.

// TestEmphasisValues covers the parsing and serialization of the
// text-emphasis properties, their computed values (a fill alone resolved
// by the writing mode of the element that inherits it, currentcolor
// inherited as itself, right left out of the position), the shorthand,
// the -webkit- aliases and CSS.supports.
func TestEmphasisValues(t *testing.T) {
	got := anchorCase(t, `<div id=p style="text-emphasis: filled; color: red"><div id=c style="writing-mode: vertical-rl; color: blue">x</div><div id=d style="color: green">y</div></div>
<div id=q style="text-emphasis: open; writing-mode: vertical-lr"><div id=s style="writing-mode: sideways-rl">z</div></div>
<div id=e style="-webkit-text-emphasis: triangle #00f; -webkit-text-emphasis-position: left under">a</div>
<div id=f style="text-emphasis: red 'ab'">a</div><div id=g style="text-emphasis-style: sesame filled; text-emphasis-position: over right">a</div>`,
		`[["p","c","d","q","s","e","f","g"].map(id => ["text-emphasis-style","text-emphasis-color","text-emphasis-position","text-emphasis"].map(p => cs(id, p)).join("/")).join(" | "),
 ["e","f","g"].map(id => document.getElementById(id).style.cssText).join(" "),
 (() => { const s = document.createElement("div").style, out = [];
   for (const [p, v] of [["text-emphasis-style","Dot Open"],["text-emphasis-style","'\\25B2'"],["text-emphasis-style","dot circle"],["text-emphasis-style","filled 'x'"],
     ["text-emphasis-position","right"],["text-emphasis-position","under right"],["text-emphasis","red none"],["text-emphasis","filled red dot"],["text-emphasis","red red"],["text-emphasis","currentcolor"]]) {
     s.cssText = ""; s.setProperty(p, v); out.push(s.getPropertyValue(p) + ":" + CSS.supports(p, v));
   }
   return out.join(" ") })()].join(" || ")`)
	want := "dot/rgb(255, 0, 0)/over/dot rgb(255, 0, 0) | sesame/rgb(0, 0, 255)/over/sesame rgb(0, 0, 255) | dot/rgb(0, 128, 0)/over/dot rgb(0, 128, 0) | " +
		"open sesame/rgb(0, 0, 0)/over/open sesame rgb(0, 0, 0) | open dot/rgb(0, 0, 0)/over/open dot rgb(0, 0, 0) | " +
		"triangle/rgb(0, 0, 255)/under left/triangle rgb(0, 0, 255) | \"ab\"/rgb(255, 0, 0)/over/\"ab\" rgb(255, 0, 0) | sesame/rgb(0, 0, 0)/over/sesame rgb(0, 0, 0) || " +
		"text-emphasis: triangle rgb(0, 0, 255); text-emphasis-position: under left; text-emphasis: \"ab\" red; " +
		"text-emphasis-style: filled sesame; text-emphasis-position: over right; || " +
		"open dot:true \"▲\":true :false :false :false under right:true none red:true :false :false currentcolor:true"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestEmphasisLayout: lines make room for emphasis marks as Chrome's do
// (layout/emphasis_test.go has more), and the rectangles of the text
// don't include the marks.
func TestEmphasisLayout(t *testing.T) {
	got := anchorCase(t, `<style>div{width:200px;margin-bottom:10px;line-height:1}</style>
<div id=a style="text-emphasis:dot">Hello world hello world hello world</div>
<div id=b style="-webkit-text-emphasis:sesame red;text-emphasis-position:under">Hello world hello world hello world</div>
<div id=c style="writing-mode:vertical-rl;height:100px;width:auto;display:inline-block;text-emphasis:filled">日本語の文章です。日本語</div>`,
		`["a","b","c"].map(r).join(" ") + " | " + ["a","b"].map(id => { const g = document.createRange(); g.selectNodeContents(document.getElementById(id).firstChild);
		  return [...g.getClientRects()].map(q => [q.y, q.height].join(",")).join(" ") }).join(" | ")`)
	want := "0,0,200,48 0,58,200,48 0,116,25,100 | 7,17 31,17 | 57,17 81,17"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestEmphasisRuby: the marks of a ruby base whose annotation is on their
// side go beyond it (the annotation's em box), and its line makes room for
// them.
func TestEmphasisRuby(t *testing.T) {
	got := anchorCase(t, `<div id=a style="width:300px;font-size:20px;line-height:1;text-emphasis:dot red">ab<ruby id=r>base<rt id=t>ann</rt></ruby>cd text text text text text text text text</div><div id=b>x</div>`,
		`["a","r","t","b"].map(r).join(" ")`)
	want := "0,0,300,68 22.25,18,43.38,22 22.25,9,43.38,11 0,68,1280,18"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
