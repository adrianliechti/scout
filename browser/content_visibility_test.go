package browser

import (
	"context"
	"testing"
	"time"
)

// cvPage loads body (a 1280x720 viewport, margin 0) for the
// content-visibility tests.
func cvPage(t *testing.T, body string) *Page {
	t.Helper()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p.SetViewport(1280, 720)
	if err := p.SetContent(ctx, `<!DOCTYPE html><meta charset=utf-8><style>body{margin:0}</style>`+body); err != nil {
		t.Fatal(err)
	}
	return p
}

const cvHelpers = `const R = id => { const r = document.getElementById(id).getBoundingClientRect(); return [r.y, r.height].map(v => Math.round(v*100)/100).join(",") };
	const V = id => document.getElementById(id).checkVisibility({contentVisibilityAuto: true});`

// TestContentVisibility covers content-visibility: auto near and far from
// the viewport (contain-intrinsic-size, with and without auto, none, a
// single axis), hidden, an inline-block, getBoundingClientRect inside
// skipped contents (laid out all the same), innerText (which leaves the
// skipped contents out, as Chrome's does), checkVisibility and the
// computed contain-intrinsic-* values. Chrome's values.
func TestContentVisibility(t *testing.T) {
	p := cvPage(t, `<style>.cv{content-visibility:auto;contain-intrinsic-size:auto 500px}#far{margin-top:3000px}</style>
		<div class=cv id=near><p id=np>near text</p></div>
		<div class=cv id=far><p id=fp>far text <b id=fb>bold</b></p></div>
		<div class=cv id=far2 style="contain-intrinsic-size:300px 200px;margin-top:2000px"><p>far2</p></div>
		<div class=cv id=far3 style="contain-intrinsic-size:none;margin-top:2000px"><p>far3</p></div>
		<div class=cv id=far4 style="contain-intrinsic-height:auto 100px;contain-intrinsic-width:50px;margin-top:2000px"><p>far4</p></div>
		<div id=hid style="content-visibility:hidden;contain-intrinsic-size:40px"><p id=hp>hidden text</p></div>
		<div id=hid2 style="content-visibility:hidden"><p id=hp2>hidden text 2</p></div>
		<div id=inl style="display:inline-block;content-visibility:hidden;contain-intrinsic-size:30px 20px">x</div>
		<div id=vis style="content-visibility:visible">vis</div>`)
	got := eval(t, p, `(() => { `+cvHelpers+`
		const cs = (id, p) => getComputedStyle(document.getElementById(id)).getPropertyValue(p);
		return [["near","np","far","fp","far2","far3","far4","hid","hp","hid2","hp2","inl","vis"].map(R).join(" "),
			JSON.stringify(document.body.innerText), JSON.stringify(document.getElementById("far").innerText),
			[V("fp"), document.getElementById("fp").checkVisibility(), document.getElementById("hp").checkVisibility(), V("np"), V("far")].join(","),
			[cs("near","contain-intrinsic-size"), cs("far2","contain-intrinsic-width"), cs("far4","contain-intrinsic-size"), cs("far3","contain-intrinsic-height")].join("|"),
			document.documentElement.scrollHeight].join(" | ") })()`)
	want := `0,50 16,18 3050,500 3066,18 5550,200 7750,0 9750,100 9850,40 9866,18 9890,0 9906,18 9890,20 9914,18 | ` +
		`"near text\n\nvis" | "" | false,true,false,true,true | auto 500px|auto 300px|auto 50px auto 100px|auto none | 9932`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestContentVisibilityScroll scrolls to a far element with
// content-visibility: auto, whose contents are then laid out, and back:
// skipped again, it keeps the size it had (its last remembered size);
// those in a scroller far from the viewport stay skipped, however it
// scrolls. The contentvisibilityautostatechange events follow. Chrome's
// values.
func TestContentVisibilityScroll(t *testing.T) {
	p := cvPage(t, `<style>body{font:16px Arial}.cv{content-visibility:auto;contain-intrinsic-size:auto 500px}
		#a{margin-top:3000px;padding:10px} #b{contain-intrinsic-size:auto 300px;margin-top:100px}
		#sc{height:200px;overflow:auto;margin-top:50px} .s{content-visibility:auto;contain-intrinsic-size:auto 100px}</style>
		<div class=cv id=a><div id=ac style="height:1000px">tall content</div></div>
		<div class=cv id=b><p id=bp>b text</p></div>
		<div id=sc><div style="height:250px"></div><div class=s id=c1><p id=p1>c1</p></div><div style="height:3000px"></div><div class=s id=c4><p id=p4>c4</p></div></div>
		<script>window.log = []; for (const id of ["a", "b", "c1", "c4"]) document.getElementById(id).addEventListener("contentvisibilityautostatechange", e => log.push(id + ":" + e.skipped));</script>`)
	got := eval(t, p, `(() => { `+cvHelpers+`
		const out = [[R("a"), R("b"), V("ac"), V("bp"), V("p1"), V("p4")].join(" ")];
		scrollTo(0, 2950);
		out.push([R("a"), R("b"), V("ac"), V("bp")].join(" "));
		scrollTo(0, 0);
		out.push([R("a"), R("b"), V("ac")].join(" "));
		document.getElementById("sc").scrollTop = 3100;
		out.push([V("p1"), V("p4")].join(" "));
		return out.join(" | ") })()`)
	want := "3000,520 3620,300 false false false false | 50,1020 1170,50 true true | 3000,1020 4120,50 false | false false"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	time.Sleep(100 * time.Millisecond)
	ev := eval(t, p, `log.join(" ")`)
	if want := "a:true b:true c1:true c4:true a:false b:false a:true b:true"; ev != want {
		t.Errorf("events %q, want %q", ev, want)
	}
	if got := eval(t, p, `typeof ContentVisibilityAutoStateChangeEvent + " " + new ContentVisibilityAutoStateChangeEvent("x", {skipped: true}).skipped`); got != "function true" {
		t.Errorf("ContentVisibilityAutoStateChangeEvent: %s", got)
	}
}

// TestContentIntrinsicSizeCSSOM covers contain-intrinsic-size, a
// shorthand of contain-intrinsic-width and -height. Chrome's values.
func TestContentIntrinsicSizeCSSOM(t *testing.T) {
	p := cvPage(t, `<div id=x></div>`)
	got := eval(t, p, `(() => { const d = document.getElementById("x"), out = [];
		for (const v of ["auto 1px", "1px 2px", "auto 1px auto 2px", "none", "auto none", "auto", "10px auto 20px", "auto 10px 20px", "-1px"])
			out.push(CSS.supports("contain-intrinsic-size", v));
		d.style.containIntrinsicSize = "auto 10px auto 20px"; out.push(d.style.cssText);
		d.style.cssText = "contain-intrinsic-width: auto 5px; contain-intrinsic-height: auto 5px"; out.push(d.style.cssText);
		d.style.cssText = "contain-intrinsic-size: auto 1px 2px"; out.push(d.style.cssText, d.style.containIntrinsicHeight);
		const cs = getComputedStyle(d); out.push(cs.containIntrinsicSize, cs.containIntrinsicWidth);
		d.style.cssText = "contain-intrinsic-size: auto 2em"; out.push(getComputedStyle(d).containIntrinsicSize);
		return out.join(" | ") })()`)
	want := "true | true | true | true | true | false | true | true | false | contain-intrinsic-size: auto 10px auto 20px; | " +
		"contain-intrinsic-size: auto 5px; | contain-intrinsic-size: auto 1px 2px; | 2px | auto 1px 2px | auto 1px | auto 32px"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// Containment on the inline axis still lets the content size the other
// axis. Remember that geometry when hiding a previously visible section.
func TestContentVisibilityContainerSizes(t *testing.T) {
	p := cvPage(t, `<style>
article{contain-intrinsic-size:auto 31px auto 42px;display:inline-block;vertical-align:top;}
article div{width:66px;height:85px;}
#i{container-type:inline-size}
#b{container-type:size}
#v{container-type:inline-size;writing-mode:vertical-lr}
#c{contain:inline-size}
</style>
<article id=a><div></div></article>
<article id=b><div></div></article>
<article id=i><div></div></article>
<article id=v><div></div></article>
<article id=c><div></div></article>
<article id=toggle><div></div></article>`)
	const measure = `Array.from(document.querySelectorAll("article"), el => el.offsetWidth+"x"+el.offsetHeight).join()`
	check := func(want string) {
		t.Helper()
		if got := eval(t, p, measure); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	check("66x85,31x42,31x85,66x42,31x85,66x85")
	eval(t, p, `document.getElementById("toggle").style.containerType="size"`)
	const contained = "66x85,31x42,31x85,66x42,31x85,31x42"
	check(contained)
	eval(t, p, `for (const el of document.querySelectorAll("article")) el.style.contentVisibility="hidden"`)
	check(contained)
	eval(t, p, `for (const el of document.querySelectorAll("article")) el.style.containIntrinsicSize="auto 21px auto 22px"`)
	check(contained)
}
