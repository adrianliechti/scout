package browser

import (
	"context"
	"testing"
	"time"
)

// gridCase lays out body (Arial 16px, a .g class for display: grid) and
// returns what the JavaScript expression expr gives: r(id) is an element's
// x,y,width,height and tr(id, prop) a computed list of px values, rounded
// to 0.1px.
func gridCase(t *testing.T, body, expr string) string {
	t.Helper()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p.SetViewport(1440, 900)
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>body{margin:0;font:16px Arial} .g{display:grid}</style>`+body); err != nil {
		t.Fatal(err)
	}
	return eval(t, p, `(() => {
		const r = id => { const b = document.getElementById(id).getBoundingClientRect(); return [b.x, b.y, b.width, b.height].map(v => Math.round(v*10)/10).join(",") };
		const tr = (id, p) => getComputedStyle(document.getElementById(id))[p].split(" ").map(v => Math.round(parseFloat(v)*10)/10).join(" ");
		return `+expr+` })()`)
}

// TestGridLineNames covers track lists: lists of several grid line names,
// the names in a repeat() (each repetition's), the Nth line of a name from
// the end (theguardian.com's template), and functions with no space between
// them (cnn.com). The values are Chrome's.
func TestGridLineNames(t *testing.T) {
	got := gridCase(t, `
		<div class=g style="column-gap:20px;width:1000px;grid-template-columns:minmax(0,1fr) [decoration-start title-start] repeat(3,60px) [title-end content-start] repeat(12,60px) [content-end hide-start] 60px [decoration-end hide-end] minmax(0,1fr);grid-template-rows:[headline-start content-start] auto [headline-end] auto [content-end]"><div id=a style="grid-column:title;grid-row:headline;height:20px"></div><div id=b style="grid-column:content;grid-row:content;height:20px"></div><div id=c style="grid-column:hide;grid-row:headline;height:20px"></div></div>
		<div class=g style="grid-template-columns:repeat(3,[col] 100px [col-end]) [last];width:300px"><div id=d style="grid-column:col 2;height:10px"></div><div id=e style="grid-column:col-end -1 / last;height:10px"></div><div id=f style="grid-column:col -1;height:10px"></div></div>
		<div class=g style="grid-template-columns:minmax(0,1fr)max(100px,10%);width:400px"><div id=g style="height:10px"></div><div id=h style="height:10px"></div></div>`,
		`["a","b","c","d","e","f","g","h"].map(r).join(" ")`)
	if want := "20,0,220,20 260,0,940,20 1220,0,60,20 100,20,100,10 300,20,0,10 200,30,100,10 0,40,300,10 300,40,100,10"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestGridSpanningItems covers items spanning several tracks: their extra
// space goes first to the tracks that may still grow (an empty track has no
// limit), then to the others (css-grid-2 §12.5.1); fit-content() tracks
// grow up to their argument. The values are Chrome's.
func TestGridSpanningItems(t *testing.T) {
	got := gridCase(t, `
		<div class=g id=a style="column-gap:24px;width:1376px;grid-template-columns:minmax(0,1fr) 446px;align-content:start"><div style="grid-column:1;height:50px"></div><div style="grid-column:1;height:50px"></div><div style="grid-area:1/2/span 3;height:200px"></div></div>
		<div class=g id=b style="grid-template-columns:100px 100px;gap:16px;width:216px"><div style="grid-row:1/3;height:285px"></div><div style="height:130px"></div><div style="height:108px"></div><div style="grid-column:1/3;height:10px"></div></div>
		<div class=g id=c style="grid-template-columns:fit-content(150px) fit-content(150px) 1fr;width:700px"><div>short</div><div>a long text that wraps inside fit content track</div><div>fr</div><div style="grid-column:1/3">span over two fit-content tracks with plenty of text here</div></div>
		<div class=g id=d style="grid-template-columns:auto auto auto;width:600px;justify-content:start"><div style="grid-column:1/3">span 1-2 with long words inside it here</div><div style="grid-column:2/4">span 2-3 short</div><div>x</div></div>`,
		`[tr("a","gridTemplateRows"), tr("b","gridTemplateRows"), tr("c","gridTemplateColumns"), tr("d","gridTemplateColumns")].join(" | ")`)
	if want := "50 50 100 | 145.5 123.5 10 | 150 150 400 | 8 264.2 42.7"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestGridMinimumContribution covers minimum contributions: an item's
// min-width if not auto, else its automatic minimum, 0 when it spans several
// tracks one of them flexible (css-grid-2 §6.6); items crossing flexible
// tracks grow only those (nytimes.com, bbc.com). The values are Chrome's.
func TestGridMinimumContribution(t *testing.T) {
	got := gridCase(t, `
		<div class=g id=a style="grid-template-columns:1fr 1fr;width:600px"><div style="min-width:0"><div style="white-space:nowrap">A very long line of text that does not wrap at all and keeps going and going on</div></div><div>B</div></div>
		<div class=g style="grid-template-columns:repeat(20,1fr);column-gap:33px;width:1200px"><div id=b style="grid-column:span 14;white-space:nowrap">A very long line of text that does not wrap at all, it just keeps going and going on and on and on and on and on and on</div><div style="grid-column:span 6">Short</div></div>
		<div class=g id=c style="grid-template-columns:minmax(0,1fr) auto;grid-template-areas:'heading cta' 'promos promos';width:1000px"><div style="grid-area:heading">News headlines</div><div style="grid-area:promos"><div style="width:800px;height:20px"></div></div><div style="grid-area:cta">View more</div></div>
		<div class=g id=d style="grid-template-columns:minmax(auto,100px) 1fr;width:500px"><div>Supercalifragilisticexpialidocious</div><div>x</div></div>
		<div class=g id=e style="grid-template-rows:auto 1fr auto;height:200px;width:300px"><div>head</div><div style="overflow:auto"><div style="height:400px"></div></div><div>foot</div></div>`,
		`[tr("a","gridTemplateColumns"), r("b"), tr("c","gridTemplateColumns"), tr("d","gridTemplateColumns"), tr("e","gridTemplateRows")].join(" | ")`)
	if want := "300 300 | 0,18,830.1,18 | 924.7 75.3 | 100 400 | 18 164 18"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestGridAspectRatio covers grid items with an aspect-ratio, sized as
// blocks (css-grid-2 §6.2): the width fills the area unless the height is
// given or stretched, the ratio gives the other size. The values are Chrome's.
func TestGridAspectRatio(t *testing.T) {
	got := gridCase(t, `
		<div class=g style="grid-template-columns:489px 489px;gap:16px"><div id=a style="aspect-ratio:5/4">short text</div><div id=b style="aspect-ratio:2/1;height:50px"></div></div>
		<div class=g style="grid-template-columns:300px;grid-template-rows:200px"><div id=c style="aspect-ratio:2/1;justify-self:center"></div></div>
		<div class=g style="grid-template-columns:300px;grid-template-rows:200px"><div id=d style="aspect-ratio:2/1;align-self:stretch"></div></div>`,
		`["a","b","c","d"].map(r).join(" ")`)
	if want := "0,0,489,391.2 505,0,100,50 -50,391.2,400,200 0,591.2,400,200"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestAbsStaticPositionAligned covers the static position of absolutely
// positioned children of flex and grid containers, aligned as the sole item
// (css-flexbox-1 §4.1, css-grid-2 §10.1): in the padding box of a grid
// that is their containing block, else in the content box. The values are Chrome's.
func TestAbsStaticPositionAligned(t *testing.T) {
	got := gridCase(t, `
		<div style="display:flex;align-items:center;justify-content:flex-end;width:400px;height:100px;position:relative"><span>text</span><div id=a style="position:absolute;width:40px;height:20px"></div></div>
		<div style="display:flex;flex-direction:column;justify-content:center;align-items:flex-end;width:400px;height:100px;position:relative"><div id=b style="position:absolute;width:40px;height:20px"></div></div>
		<div style="display:flex;flex-direction:row-reverse;flex-wrap:wrap-reverse;width:400px;height:100px;position:relative"><div id=c style="position:absolute;width:40px;height:20px"></div></div>
		<div class=g style="place-items:center;width:400px;height:100px;position:relative;padding:5px 10px"><div id=d style="position:absolute;width:40px;height:20px"></div></div>
		<div style="position:relative"><div class=g style="justify-items:end;align-items:end;width:400px;height:100px;padding:5px 10px"><div id=e style="position:absolute;width:40px;height:20px"></div></div></div>`,
		`["a","b","c","d","e"].map(id => { const e = document.getElementById(id); return e.offsetLeft + "," + e.offsetTop }).join(" ")`)
	if want := "360,40 360,40 360,80 190,45 370,85"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestSubgrid covers subgrids (css-grid-2 §9): their items placed on
// the parent's tracks and lines, named as there or by the subgrid, with the
// parent's gap unless it has its own, and sizing the parent's tracks with
// the subgrid's edges as extra margin (tagesanzeiger.ch, card rows). The values are Chrome's.
func TestSubgrid(t *testing.T) {
	got := gridCase(t, `
		<div class=g style="grid-template-columns:repeat(12,1fr);width:1200px;column-gap:20px"><div style="grid-column:1/-1;display:grid;grid-template-columns:subgrid"><div id=a style="grid-column:3/-4;height:40px"></div><div id=b style="grid-column:2/12;height:60px"></div></div></div>
		<div class=g id=c style="grid-template-columns:repeat(3,1fr);width:900px;column-gap:20px;row-gap:6px">
			<div style="grid-row:span 3;display:grid;grid-template-rows:subgrid"><h3 style="margin:0">Short title</h3><p style="margin:0">Body one two three</p><div>Foot</div></div>
			<div style="grid-row:span 3;display:grid;grid-template-rows:subgrid"><h3 style="margin:0">A much longer title that wraps onto several lines here</h3><p style="margin:0">Body</p><div>Foot</div></div>
			<div style="grid-row:span 3;display:grid;grid-template-rows:subgrid"><h3 style="margin:0">Mid title</h3><p style="margin:0">A long body text that goes on and on over a couple of lines in the card</p><div id=d>Foot<br>two</div></div>
		</div>
		<div class=g style="grid-template-columns:[full-start] 50px [content-start] 1fr [content-end] 50px [full-end];width:600px"><div style="grid-column:full;display:grid;grid-template-columns:subgrid;padding:4px 8px;border:2px solid"><div id=e style="grid-column:content">content</div><div id=f style="grid-column:full">full</div></div></div>
		<div class=g style="grid-template-columns:100px 200px 300px;width:600px;column-gap:20px"><div style="grid-column:2/4;display:grid;grid-template-columns:subgrid [x] [y] [z];column-gap:4px"><div id=g style="grid-column:y/z">yz</div><div id=h style="grid-column:x">x</div></div></div>
		<div class=g id=i style="grid-template-columns:auto auto auto;width:600px;justify-content:start;column-gap:20px"><div style="grid-column:1/-1;display:grid;grid-template-columns:subgrid"><div>alpha</div><div>beta gamma delta</div><div>e</div></div><div>one</div><div>two</div><div>three three three three</div></div>`,
		`[r("a"), r("b"), tr("c","gridTemplateRows"), r("d"), r("e"), r("f"), r("g"), r("h"), tr("i","gridTemplateColumns")].join(" | ")`)
	if want := "203.3,0,691.7,40 | 101.7,40,996.7,60 | 44 36 36 | 613.3,192,286.7,36 | 50,234,500,18 | 10,252,580,18 | 332,276,308,18 | 120,294,208,18 | 39.2 128.1 159.2"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestFlexAspectRatioBase covers flex items with a preferred aspect ratio
// and a definite cross size: the flex base size is that size through the
// ratio (css-flexbox-1 §9.2.3 B), from a definite height or a stretch in a
// single-line container of definite height, and the automatic minimum is no
// less (theguardian.com's videos). The values are Chrome's.
func TestFlexAspectRatioBase(t *testing.T) {
	got := gridCase(t, `
		<div style="width:620px"><div style="display:flex;align-items:center;justify-content:space-around;aspect-ratio:1.25"><div id=a style="aspect-ratio:1.25;max-width:100%;height:100%"><video id=b style="display:block;height:auto;width:100%;aspect-ratio:1.25"></video></div></div></div>
		<div style="width:620px;height:200px;display:flex"><div id=c style="aspect-ratio:2;padding:5px"></div><div id=d style="aspect-ratio:2;margin:10px 0;box-sizing:border-box;padding:4px"></div></div>
		<div style="width:620px;height:200px;display:flex;flex-wrap:wrap"><div id=e style="aspect-ratio:2"><span>x</span></div></div>
		<div style="width:600px;height:20px;display:flex"><div id=f style="aspect-ratio:2">verylongunbreakablewordhere</div></div>`,
		`["a","b","c","d","e","f"].map(r).join(" ")`)
	if want := "0,0,620,496 0,0,620,496 0,496,390,200 390,506,360,180 0,696,8,200 0,896,215.3,20"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestRatioContainerMinHeight covers flex and grid containers whose height
// comes from their aspect ratio: min-height: auto makes their content's
// height a minimum (css-sizing-4 §5.2.1), unless they clip, up to
// max-height (galaxus.ch's product tiles). The values are Chrome's.
func TestRatioContainerMinHeight(t *testing.T) {
	got := gridCase(t, `
		<div id=a style="width:100px;aspect-ratio:1;display:flex;flex-direction:column;justify-content:center"><div id=b style="padding:8px;margin-bottom:8px;overflow:hidden"><div style="aspect-ratio:1"></div></div></div>
		<div id=c style="width:100px;aspect-ratio:1;display:flex"><div style="height:130px;width:20px"></div></div>
		<div id=d style="width:100px;aspect-ratio:1;display:grid"><div style="height:140px"></div></div>
		<div id=e style="width:100px;aspect-ratio:1;display:flex;overflow:hidden"><div style="height:150px;width:20px"></div></div>
		<div id=f style="width:100px;aspect-ratio:1;display:grid;max-height:120px"><div style="height:150px"></div></div>
		<div id=g style="width:100px;aspect-ratio:1;display:flex;flex-direction:column"><div id=h style="height:50px;flex:1"></div></div>`,
		`["a","b","c","d","e","f","g","h"].map(r).join(" ")`)
	if want := "0,0,100,108 0,0,100,100 0,108,100,130 0,238,100,140 0,378,100,100 0,478,100,120 0,598,100,100 0,598,100,100"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// The count is a CSS integer. A math function can have commas of its
// own and can still depend on the element's font size after substitution.
func TestGridRepeatMath(t *testing.T) {
	got := gridCase(t, `
		<div id=menu class=g style="display:inline-grid;--items:4;grid-template-columns:repeat(min(var(--items),2),249px);border:1px solid"></div>
		<div id=rows class=g style="grid-template-rows:repeat(clamp(1,2.5,4),minmax(10px,20px))"></div>
		<div id=sum class=g style="grid-template-columns:repeat(calc(1 + 3 * sign(100em - 1px)),150px)"></div>
		<div id=floor1 class=g style="grid-template-columns:repeat(calc(-2),20px)"></div>
		<div id=small class=g style="grid-template-columns:repeat(max(2,min(4,3)),minmax(1px,30px) 15px)"></div>`,
		`[document.getElementById("menu").offsetWidth,tr("menu","gridTemplateColumns"),tr("rows","gridTemplateRows"),
		  tr("sum","gridTemplateColumns"),tr("floor1","gridTemplateColumns"),tr("small","gridTemplateColumns")].join("|")`)
	if want := "500|249 249|20 20 20|150 150 150 150|20|30 15 30 15 30 15"; got != want {
		t.Errorf("calculated repeat counts = %q, want %q", got, want)
	}
}
