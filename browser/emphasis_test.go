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
