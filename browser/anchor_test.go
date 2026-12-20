package browser

import (
	"context"
	"testing"
	"time"
)

// anchorCase lays out body in a 1280x720 viewport and returns what the
// JavaScript expression expr gives: r(id) is an element's x,y,width,height
// rounded to 0.01px.
func anchorCase(t *testing.T, body, expr string) string {
	t.Helper()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p.SetViewport(1280, 720)
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>body{margin:0;font:16px Arial}</style>`+body); err != nil {
		t.Fatal(err)
	}
	return eval(t, p, `(() => {
		const r = id => { const b = document.getElementById(id).getBoundingClientRect(); return [b.x, b.y, b.width, b.height].map(v => Math.round(v*100)/100).join(",") };
		const cs = (id, p) => getComputedStyle(document.getElementById(id)).getPropertyValue(p);
		return `+expr+` })()`)
}

// TestAnchorFunctions covers anchor() on every side keyword, percentages,
// fallbacks (a nested anchor() too), anchor-size(), the inset shorthand
// and margins, an anchor named in the function, and a fixed box. The
// values are Chrome's.
func TestAnchorFunctions(t *testing.T) {
	got := anchorCase(t, `<style>
		#anc{anchor-name:--a;position:absolute;left:500px;top:600px;width:50px;height:50px}
		.t{position:absolute;position-anchor:--a;width:5px;height:5px}
		#tip{top:anchor(bottom);left:anchor(left);width:10px;height:10px}
		#t2{position-anchor:normal;top:anchor(--a top);right:anchor(--a left);width:20px;height:20px}
		#t3{bottom:anchor(top);left:anchor(center);width:20px;height:20px}
		#t4{top:anchor(50%);left:calc(anchor(right) + 5px);width:anchor-size(width);height:calc(anchor-size(height) / 2)}
		#t5{position-anchor:--nope;top:anchor(bottom, 33px);left:anchor(left);width:10px;height:10px}
		#t6{top:anchor(--nope bottom, anchor(top));left:anchor(start);width:10px;height:10px}
		#t7{inset:anchor(top) anchor(right) anchor(bottom) anchor(left);width:auto;height:auto}
		#t8{position:fixed;left:anchor(right);top:anchor(top)}
		#t9{left:anchor(inside);top:anchor(outside)}
		#t10{right:anchor(inside);bottom:anchor(outside)}
		#t11{left:anchor(self-end);top:anchor(end)}
		#t12{top:anchor(--a 25%);left:anchor(-50%)}
		#t13{top:anchor(bottom);left:anchor(left);margin:4px 3px}
		</style><div id=anc></div><div class=t id=tip></div><div class=t id=t2></div><div class=t id=t3></div>
		<div class=t id=t4></div><div class=t id=t5></div><div class=t id=t6></div><div class=t id=t7></div>
		<div class=t id=t8></div><div class=t id=t9></div><div class=t id=t10></div><div class=t id=t11></div>
		<div class=t id=t12></div><div class=t id=t13></div>`,
		`["tip","t2","t3","t4","t5","t6","t7","t8","t9","t10","t11","t12","t13"].map(r).join(" ") + " " + cs("t2","right") + " " + cs("t4","width")`)
	want := "500,650,10,10 480,600,20,20 525,580,20,20 555,625,50,25 0,33,10,10 500,600,10,10 500,600,50,50 " +
		"550,600,5,5 500,650,5,5 545,595,5,5 550,650,5,5 475,612.5,5,5 503,654,5,5 780px 50px"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestPositionArea covers position-area: one and two keywords, spans,
// logical and generic keywords, the alignment normal takes in each
// area, auto sizes, insets and margins in the area, explicit
// self-alignment, and anchor-center. Chrome's values.
func TestPositionArea(t *testing.T) {
	got := anchorCase(t, `<style>
		#anc{anchor-name:--a;position:absolute;left:500px;top:300px;width:100px;height:50px}
		.p{position:absolute;position-anchor:--a;width:20px;height:10px}
		</style><div id=anc></div>
		<div class=p id=p1 style="position-area:top"></div><div class=p id=p2 style="position-area:bottom right"></div>
		<div class=p id=p3 style="position-area:center left"></div><div class=p id=p4 style="position-area:span-left bottom"></div>
		<div class=p id=p5 style="position-area:block-end inline-start"></div><div class=p id=p6 style="position-area:y-start x-end"></div>
		<div class=p id=p7 style="position-area:start end"></div><div class=p id=p8 style="position-area:center"></div>
		<div class=p id=p9 style="position-area:top;width:auto;height:auto">x</div>
		<div class=p id=p10 style="position-area:bottom span-right;width:auto">xx</div>
		<div class=p id=p11 style="position-area:top;margin:5px"></div>
		<div class=p id=p12 style="position-area:top;top:10px;bottom:3px"></div>
		<div class=p id=p13 style="position-area:bottom;justify-self:start;align-self:end;height:auto">a</div>
		<div class=p id=p14 style="top:anchor(bottom);justify-self:anchor-center"></div>
		<div class=p id=p15 style="left:anchor(right);align-self:anchor-center"></div>
		<div class=p id=p16 style="top:anchor(bottom);justify-self:anchor-center;width:300px"></div>`,
		`["p1","p2","p3","p4","p5","p6","p7","p8","p10","p11","p12","p14","p15","p16"].map(r).join(" ") + " " +
		[r("p9").split(",")[1], r("p13").split(",").slice(0,2)].join(" ") + " " + cs("p2","position-area") + "|" + cs("p5","position-area") + "|" + cs("p9","top")`)
	want := "540,290,20,10 600,350,20,10 480,320,20,10 580,350,20,10 480,350,20,10 600,290,20,10 600,290,20,10 " +
		"540,320,20,10 500,350,16,10 540,285,20,10 540,287,20,10 540,350,20,10 600,320,20,10 400,350,300,10 " +
		"282 0,702 right bottom|end start|0px"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestPositionTry covers position-try-fallbacks: flips when the box
// overflows its inset-modified containing block at the viewport's edge
// (flip-block, flip-inline, both, flip-start), @position-try rules, a
// position-area option, an unknown name, position-try-order, and
// getComputedStyle reading the chosen option. Chrome's values.
func TestPositionTry(t *testing.T) {
	got := anchorCase(t, `<style>
		.a{position:absolute;width:100px;height:40px}
		#a1{anchor-name:--a1;left:20px;top:660px} #a2{anchor-name:--a2;left:1200px;top:100px} #a3{anchor-name:--a3;left:600px;top:10px}
		.p{position:absolute;width:50px;height:30px}
		#f1{position-anchor:--a1;top:anchor(bottom);left:anchor(left);position-try-fallbacks:flip-block}
		#f2{position-anchor:--a2;top:anchor(bottom);left:anchor(right);position-try-fallbacks:flip-inline}
		#f3{position-anchor:--a2;top:anchor(bottom);left:anchor(right);position-try-fallbacks:flip-block, flip-inline}
		#f4{position-anchor:--a3;bottom:anchor(top);left:anchor(left);position-try-fallbacks:flip-block}
		#f5{position-anchor:--a1;position-area:bottom;position-try-fallbacks:--t1}
		@position-try --t1 { position-area: right; width: 70px }
		#f6{position-anchor:--a2;top:anchor(bottom);left:anchor(right);position-try-fallbacks:--t2, flip-inline}
		@position-try --t2 { left: anchor(left); top: anchor(top); width: 500px }
		#f7{position-anchor:--a1;position-area:bottom;position-try-fallbacks:top}
		#f8{position-anchor:--a1;top:anchor(bottom);left:anchor(left);position-try-fallbacks:flip-start}
		#f9{position-anchor:--a2;top:anchor(bottom);left:anchor(right);position-try-fallbacks:flip-block flip-inline}
		#f10{position-anchor:--a1;top:anchor(bottom);left:anchor(left);margin-top:10px;position-try-fallbacks:flip-block}
		#f11{position-anchor:--a2;top:anchor(bottom);left:anchor(right);position-try-fallbacks:--nope, flip-inline}
		#f12{position-anchor:--a3;top:anchor(bottom);height:800px;left:0;position-try:most-height flip-block}
		</style><div class=a id=a1></div><div class=a id=a2></div><div class=a id=a3></div>
		<div class=p id=f1></div><div class=p id=f2></div><div class=p id=f3></div><div class=p id=f4></div><div class=p id=f5></div>
		<div class=p id=f6></div><div class=p id=f7></div><div class=p id=f8></div><div class=p id=f9></div><div class=p id=f10></div>
		<div class=p id=f11></div><div class=p id=f12></div>`,
		`["f1","f2","f3","f4","f5","f6","f7","f8","f9","f10","f11","f12"].map(r).join(" ") + " " +
		[cs("f1","bottom"), cs("f5","position-area"), cs("f10","margin-top"), cs("f10","margin-bottom"), cs("f12","position-try-order")].join("|")`)
	want := "20,630,50,30 1150,140,50,30 1150,140,50,30 600,50,50,30 120,665,70,30 1150,140,50,30 45,630,50,30 " +
		"120,660,30,50 1150,70,50,30 20,620,50,30 1150,140,50,30 0,50,50,800 60px|right|0px|10px|most-height"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestAnchorScroll covers anchors in scroll containers: the positioned
// box moves with its default anchor's scrolling (an anchor() naming
// another anchor resolves at the initial scroll position), and
// position-visibility hides it (from hit testing too) once the anchor is
// scrolled out of sight. Also implicit anchors (popover invokers),
// anchor-scope, and the scrollable containing block of a box with a
// default anchor. Chrome's values.
func TestAnchorScroll(t *testing.T) {
	got := anchorCase(t, `<style>body{height:3000px}
		#sc{position:relative;margin-top:50px;margin-left:50px;width:300px;height:200px;overflow:auto;border:1px solid}
		#sa{anchor-name:--s;margin-top:150px;margin-left:40px;width:60px;height:20px}
		.f{position:fixed;width:10px;height:10px}
		#st{position:absolute;position-anchor:--s;top:anchor(bottom);left:anchor(left);width:10px;height:10px}
		#so{position-anchor:--s;top:anchor(bottom);left:anchor(right)}
		#so2{position-anchor:--s;top:anchor(bottom);left:calc(anchor(right) + 20px);position-visibility:always}
		#so3{top:anchor(--s bottom);left:calc(anchor(--s right) + 40px)}
		.scope{anchor-scope:--x}
		.x{anchor-name:--x;width:30px;height:30px;margin:10px}
		.xt{position:absolute;position-anchor:--x;top:anchor(top);left:anchor(right);width:5px;height:5px}
		#pop{margin:0;padding:0;border:0;position-area:bottom;width:80px;height:20px}
		#pop2{margin:0;padding:0;border:0;top:anchor(bottom);left:anchor(left);width:80px;height:20px}
		#pop3{margin:0;padding:0;border:0;position-anchor:auto;top:anchor(bottom);left:anchor(left);width:80px;height:20px}
		#a1{anchor-name:--a1;position:absolute;left:20px;top:1000px;width:100px;height:40px}
		#q1{position:absolute;position-anchor:--a1;top:100px;bottom:0;width:50px}
		#q2{position:absolute;top:anchor(--a1 bottom);bottom:0;width:50px}
		#q3{position:absolute;position-anchor:--a1;position-area:bottom;position-try-fallbacks:flip-block;width:50px;height:2500px}
		</style>
		<div id=sc><div id=sa></div><div style="height:400px"></div><div id=st></div></div>
		<div class=f id=so></div><div class=f id=so2></div><div class=f id=so3></div>
		<div class=scope style="position:relative"><div class=x id=x1></div><div class=xt id=xt1></div></div>
		<div class=scope><div class=x id=x2></div><div class=xt id=xt2></div></div>
		<div class=x id=x3></div><div class=xt id=xt3></div>
		<button id=b1 popovertarget=pop style="margin-left:300px">b1</button><button id=b2 popovertarget=pop2>b2</button><button id=b3 popovertarget=pop3>b3</button>
		<div id=pop popover=manual></div><div id=pop2 popover=manual></div><div id=pop3 popover=manual></div>
		<div id=a1></div><div id=q1></div><div id=q2></div><div id=q3></div>`,
		`(() => { b1.click(); b2.click(); b3.click();
		const out = [];
		const hit = id => { const b = document.getElementById(id).getBoundingClientRect(); const e = document.elementFromPoint(b.x + 2, b.y + 2); return e ? e.id : "" };
		for (const top of [100, 200]) {
			sc.scrollTop = top;
			out.push(["st","so","so2","so3"].map(r).join(" "), ["so","so2","so3"].map(hit).join(","));
		}
		const pp = id => { const p = r(id).split(","), b = r(id.replace("pop", "b").replace(/b$/, "b1")).split(","); return (p[0] - b[0]).toFixed(1) + "," + (p[1] - b[1]).toFixed(1) };
		out.push(pp("pop"), r("pop2"), ["xt1","xt2","xt3"].map(r).join(" "), ["q1","q2","q3"].map(r).join(" "));
		return out.join(" | ") })()`)
	want := "91,121,10,10 151,121,10,10 171,121,10,10 191,221,10,10 | so,so2,so3 | " +
		"91,21,10,10 151,21,10,10 171,21,10,10 191,221,10,10 | ,so2,so3 | " +
		"-24.6,21.0 | 1200,700,80,20 | 40,262,5,5 40,302,5,5 40,342,5,5 | 0,100,50,2950 0,1040,50,0 45,1040,50,2500"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestAnchorCSSOM covers the anchor positioning properties' grammar and
// serialization, @supports, and CSSPositionTryRule (its name, its
// style, and the properties it takes). Chrome's values.
func TestAnchorCSSOM(t *testing.T) {
	got := anchorCase(t, `<style>@position-try --foo { top: anchor(bottom); margin: 3px }</style>`,
		`(() => { const o = [];
		o.push(["anchor-name:--test", "(anchor-name:--test) and (container-type:anchored)"].map(q => CSS.supports(q)).join(","));
		o.push([["top","calc(anchor(bottom) + 3px)"], ["margin-top","anchor(bottom)"], ["margin-top","anchor-size(width)"],
			["width","anchor(left)"], ["position-try-fallbacks","flip-block flip-block"], ["position-try-fallbacks","flip-x"],
			["position-area","top top"], ["position-visibility","always no-overflow"], ["position-anchor","x"]].map(p => CSS.supports(p[0], p[1])).join(","));
		const r = document.styleSheets[1].cssRules[0];
		o.push(r.constructor.name, r.name, r.style.cssText, r.style.length, r.style.top);
		r.style.color = "red";
		o.push(r.cssText);
		const s = document.createElement("style");
		s.textContent = "@position-try --q { color: red; top: 1px; position-area: top; width: anchor-size(width); position: fixed; inset: 0; margin-block: 2px; position-anchor: --zz }";
		document.head.append(s);
		o.push(s.sheet.cssRules[0].cssText);
		const d = document.createElement("div");
		d.style.cssText = "position-try: most-width --a, flip-block flip-inline; position-area: span-all top; position-visibility: no-overflow anchors-visible; anchor-name: --a,--b; anchor-scope: all; position-anchor: auto";
		o.push(d.style.cssText);
		d.style.cssText = "position-try-fallbacks: --a flip-block, top left, flip-start; position-area: inline-end block-start";
		o.push(d.style.cssText);
		d.style.cssText = "position-try: normal none; position-area: center left";
		o.push(d.style.cssText);
		const b = getComputedStyle(document.body);
		o.push([b.positionAnchor, b.positionVisibility, b.anchorName, b.positionTryFallbacks].join(","));
		return o.join(" | ") })()`)
	want := "true,true | true,false,true,false,false,true,false,false,false | CSSPositionTryRule | --foo | " +
		"top: anchor(bottom); margin: 3px; | 5 | anchor(bottom) | @position-try --foo { top: anchor(bottom); margin: 3px; } | " +
		"@position-try --q { position-area: top; width: anchor-size(width); inset: 0px; margin-block: 2px; position-anchor: --zz; } | " +
		"position-try: most-width --a, flip-block flip-inline; position-area: top; position-visibility: anchor-visible no-overflow; anchor-name: --a, --b; anchor-scope: all; position-anchor: auto; | " +
		"position-try-fallbacks: --a flip-block, left top, flip-start; position-area: block-start inline-end; | " +
		"position-try: none; position-area: left center; | normal,anchor-visible,none,none"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
