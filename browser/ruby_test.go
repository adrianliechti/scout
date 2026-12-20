package browser

import "testing"

// TestRuby covers ruby layout: columns as wide as the wider of base and
// annotation, annotations over and under their bases at the base's em
// box (as tall as their text), the overhang of a wide annotation over
// the text beside its ruby, lines that break between columns only where
// the bases' text may, line spacing for annotations, ruby-align, empty
// bases, and innerText. Chrome's values (Arial, so that the fonts are
// the same).
func TestRuby(t *testing.T) {
	got := anchorCase(t, `<style>div{margin-bottom:10px}</style>
		<div id=d1 style="width:120px"><ruby id=r1>one<rt>a</rt>two<rt>bb</rt>three<rt>ccc</rt>four<rt>dddd</rt>five<rt>e</rt></ruby></div>
		<div id=d2 style="width:120px"><ruby id=r2 style="ruby-position:under">one<rt>a</rt>two<rt>bb</rt>three<rt>ccc</rt>four<rt>dddd</rt>five<rt id=t2>e</rt></ruby></div>
		<div id=d3 style="width:100px">some words here <ruby id=r3>ruby<rt id=t3>annotation</rt></ruby> and more words follow</div>
		<div id=d4 style="text-align:center">x <ruby id=r4>abc<rt id=t4>long annotation text</rt></ruby> y</div>
		<div id=d5 style="line-height:30px">aa <ruby id=r5>bb<rt id=t5>cc</rt></ruby> dd</div>
		<p id=p6>A <ruby id=r6><rb>Tokyo</rb><rp>(</rp><rt id=t6>to-kyo</rt><rp>)</rp></ruby> trip.</p>
		<div id=d7><ruby id=r7>a<rt id=t7a>x</rt><rt id=t7b>y</rt></ruby>z</div>
		<div id=d8 style="display:block ruby"><span id=s8>base</span><rt id=t8>ann</rt></div>`,
		`["d1","r1","d2","r2","t2","d3","r3","t3","d4","r4","t4","d5","r5","t5","r6","t6","r7","t7a","t7b","t8"].map(id => r(id).split(",").map(v => Math.round(v*10)/10).join(",")).join(" ") + " | " +
		[d3.innerText, p6.innerText, d8.innerText, getComputedStyle(t6).fontSize, getComputedStyle(t6).display, getComputedStyle(t8).display].join(" | ")`)
	want := "0,0,120,26 0,8,140.6,17 0,36,120,26 0,36,140.6,17 115.7,53,24.9,9 0,72,100,79 36.5,97,31.1,17 33.3,89,37.4,9 " +
		"0,161,1280,18 609.1,161,61.8,17 605.1,153,69.8,9 0,189,1280,30 22.3,195,17.8,17 22.3,187,17.8,9 " +
		"14.2,235,41.8,17 14.2,227,41.8,9 0,269,12.9,17 0,261,8.9,9 8.9,261,4,9 34.7,297,26.7,17 | " +
		"some words here rubyannotation and more words follow | A Tokyoto-kyo trip. | baseann | 8px | ruby-text | inline"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
