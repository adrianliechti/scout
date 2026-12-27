package browser

import (
	"context"
	"testing"
	"time"
)

func TestOverflowPropagationContainment(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><style>
		body { margin:0; overflow:hidden }
		footer { position:sticky; bottom:0; height:20px }
	</style><main style="height:2000px"></main><footer></footer>`)
	for _, tc := range []struct {
		root, body string
		contained  bool
	}{
		{"", "", false},
		{"", "container-type:inline-size", true},
		{"", "container-type:scroll-state", false},
		{"contain:style", "", true},
		{"", "", false},
		{"", "contain:layout", true},
		{"content-visibility:auto", "", true},
		{"", "", false},
	} {
		got := eval(t, p, `(() => {
			document.documentElement.style.cssText = '`+tc.root+`';
			document.body.style.cssText = '`+tc.body+`';
			const y = document.querySelector('footer').getBoundingClientRect().y;
			return y === 2000 ? 'body' : y === innerHeight - 20 ? 'viewport' : String(y);
		})()`)
		want := "viewport"
		if tc.contained {
			want = "body"
		}
		if got != want {
			t.Errorf("root %q, body %q: sticky footer at %s, want %s", tc.root, tc.body, got, want)
		}
		var scrolls bool
		if err := p.Do(func(c *Context) { _, scrolls = c.ViewportUserScrolls() }); err != nil {
			t.Fatal(err)
		}
		if scrolls != tc.contained {
			t.Errorf("root %q, body %q: viewport scrollable = %t", tc.root, tc.body, scrolls)
		}
	}
}

// TestFlowFixes: stacking contexts, clearance, aspect-ratio and
// containment in block flow, sticky positioning and static positions in
// lines. The expected values are Chrome's (1440x900 viewport, no
// scrollbars).
func TestFlowFixes(t *testing.T) {
	cases := []struct{ name, html, src, want string }{
		// A float outside a nested block's content area doesn't push
		// its grid down, even when the grid has negative margins.
		// Inside the content area it narrows a stretched box, while
		// a percentage width still uses the whole containing block.
		{"float beside nested blocks", `<style>
			body{margin:0}section{display:flow-root;width:240px;height:60px}
			i{float:left;width:40px;height:45px}
			div{display:grid;width:stretch;height:10px;margin:0 -4px}
			</style>
			<section><i></i><main style="margin-left:48px"><div></div></main></section>
			<section><i></i><div></div></section>
			<section><i></i><div style="width:100%"></div></section>
			<section dir=rtl><i style="float:right"></i><main style="margin-right:40px"><div></div></main></section>
			<section><i></i><main style="margin-left:80px"><div style="width:204px;margin:0"></div></main></section>`,
			`Array.from(document.querySelectorAll('section'), s => {
				const r = s.querySelector('div').getBoundingClientRect();
				return [r.x, r.y - s.getBoundingClientRect().y, r.width].join(',');
			}).join(' ')`,
			"44,0,200 40,0,200 -4,45,240 -4,0,208 80,0,204"},
		// A positioned box with z-index auto paints as if it made a
		// stacking context, but its positioned descendants belong to the
		// enclosing one: the dialog (z-index 2) inside #app is above the
		// backdrop (z-index 1). isolation makes a stacking context, which a
		// negative z-index child paints in, above its background; a
		// relatively positioned box with z-index auto doesn't.
		{"stacking", `<style>body{margin:0;font:16px Arial}
			#app{position:absolute;top:0;left:0;width:100%}
			#dlg{top:50px;left:100px;width:300px;height:200px;background:#fff;position:absolute;z-index:2}
			#bd{top:0;left:0;width:100%;height:500px;background:#000;opacity:.3;position:absolute;z-index:1}
			#iso{isolation:isolate;margin-top:600px;width:200px;height:100px;background:#eee}
			#neg{position:relative;z-index:-1;width:50px;height:50px;background:red}
			#rel{position:relative;margin-top:20px;width:200px;height:100px;background:#eee}
			#neg2{position:absolute;z-index:-1;width:50px;height:50px;background:red}
			</style>
			<div id=app><p>page content</p><div id=dlg>dialog</div></div><div id=bd></div>
			<div id=iso><div id=neg></div></div><div id=rel><div id=neg2></div></div>`,
			`[[150,100],[10,10],[10,610],[10,730]].map(p => document.elementFromPoint(p[0], p[1]).id || document.elementFromPoint(p[0], p[1]).localName).join(' ')`,
			"dlg bd neg rel"},
		// A box with clearance never collapses through: the clearfix's
		// ::after (display: table or block) and an empty cleared div give
		// their container the floats' height, also before it is laid out
		// (s4's top margin doesn't take h4's). An empty block with an
		// aspect-ratio has a height.
		{"clearfix", `<style>body{margin:0;font:16px Arial}
			.c{position:relative;background:#cde}
			.t::after{content:"";display:table;clear:both}
			.b::after{content:"";display:block;clear:both}
			.f{float:left;width:300px;height:100px}
			.abs{position:absolute;top:50%;width:100px;height:40px}
			</style>
			<div class="c t" id=c1><div class=f></div><div class=abs id=a1></div></div>
			<div class="c b" id=c2><div class=f></div></div>
			<div class=c id=c3><div class=f></div><div style="clear:both"></div></div>
			<section id=s4><div class=c id=c4><div class=f style="height:50px"></div><div style="clear:both"></div></div><h2 id=h4 style="margin-top:20px">t</h2></section>
			<div id=o5 style="width:500px"><div style="aspect-ratio:5/1"></div></div>
			<div id=o6 style="width:500px;padding-top:10px"><div style="width:100%;aspect-ratio:5/1"></div></div>`,
			`[c1.offsetHeight, a1.offsetTop, c2.offsetHeight, c3.offsetHeight, s4.offsetTop, h4.offsetTop, o5.offsetHeight, o6.offsetHeight].join(' ')`,
			"100 50 100 100 300 370 100 110"},
		// Layout and paint containment and size containers are
		// independent formatting contexts: margins don't collapse through,
		// floats are contained. Layout and paint containment (not
		// container-type) make the containing block of absolutely
		// positioned descendants; paint containment clips.
		{"contain", `<style>body{margin:0;font:16px Arial}
			.o{width:300px;margin-bottom:10px}
			.b{height:50px;margin:16px 0}
			.fl{float:left;width:50px;height:120px}
			.big{width:500px;height:30px}
			</style>
			<div class=o><div id=k1 style="container-type:inline-size"><div class=b></div></div></div>
			<div class=o><div id=k2 style="contain:layout"><div class=b></div></div></div>
			<div class=o><div id=k3 style="contain:paint"><div class=b></div></div></div>
			<div class=o><div id=k4 style="contain:content"><div class=b></div></div></div>
			<div class=o><div id=k5 style="container-type:inline-size"><div class=fl></div>float inside</div></div>
			<div class=o style="position:relative;height:100px"><div id=k6 style="contain:paint;height:50px"><div id=big class=big></div><div id=a6 style="position:absolute;right:0;bottom:0;width:10px;height:10px"></div></div></div>
			<div class=o style="position:relative;height:100px"><div id=k7 style="container-type:inline-size;height:50px"><div id=a7 style="position:absolute;right:0;bottom:0;width:10px;height:10px"></div></div></div>`,
			`[k1,k2,k3,k4,k5].map(e => e.offsetHeight).join(' ') + ' | ' + [a6, a7].map(e => { const r = e.getBoundingClientRect(); return r.x + ',' + r.y }).join(' ') + ' | ' + document.elementFromPoint(400, big.getBoundingClientRect().y + 5).localName`,
			"82 82 82 82 120 | 290,538 290,698 | body"},
		// Sticky offsets: the viewport (scrolled) or the nearest scroll
		// container's content box is the sticky view rectangle,
		// percentages are of its size, the containing block limits the
		// shift; scrolling moves them.
		{"sticky", `<style>body{margin:0;font:16px Arial;position:relative}
			header{position:sticky;top:0;margin-top:-8px;height:80px;background:#c33}
			.c{height:3000px}
			.s1{position:sticky;top:calc(100% - 40px);height:20px;width:100px}
			.s2{position:sticky;top:50%;height:20px;width:100px}
			.sc{height:200px;overflow:auto;width:300px}
			.ss{position:sticky;top:5px;height:20px}
			.sb{position:sticky;bottom:10px;height:20px}
			</style><div></div><header id=h>H</header>
			<div class=c id=c><div class=s1 id=s1></div><div class=s2 id=s2></div>
			<div class=sc id=sc><div style="height:50px"></div><div class=ss id=ss></div><div style="height:500px"></div><div class=sb id=sb></div><div style="height:100px"></div></div>
			</div>
			<div style="height:2000px"></div>`,
			`(() => { const y = e => e.getBoundingClientRect().y; const r = [h, s1, s2, sc, ss, sb].map(y); scrollTo(0, 2500); sc.scrollTop = 100; return r.concat([h, s1, s2, c].map(y)).concat([ss, sb].map(e => y(e) - y(sc))).join(' ') })()`,
			"0 860 450 112 162 282 0 552 450 -2428 5 170"},
		// The static position of an absolutely positioned box that was
		// inline-level is on its line, after text-align (an empty line's
		// too); spaces hanging at the end of a line belong to no inline
		// box.
		{"static", `<style>body{margin:0;font:16px Arial}
			.w{position:relative;height:60px;text-align:center}
			.s{position:absolute;width:20px;height:20px}
			.b{position:absolute;display:block;width:20px;height:20px}
			.ws{margin-left:4px}
			</style>
			<div class=w><span class=s id=a1></span></div>
			<div class=w>text <span class=s id=a2></span> more</div>
			<div class=w>text <div class=b id=a3></div> more</div>
			<div class=w style="text-align:right">text <span class=s id=a4></span></div>
			<div class=w><div>block</div><span class=s id=a5></span></div>
			<div class=w><div style="position:absolute" id=a6></div></div>
			<div style="font-size:20px"><span style="display:inline-block">Ihr Extra
			<span class=ws id=w1><svg width="12" height="12"></svg>
			</span>
			</span></div>`,
			`[a1, a2, a3, a4, a5, a6].map(e => e.offsetLeft + ',' + e.offsetTop).join(' ') + ' | ' + w1.getBoundingClientRect().width`,
			"720,0 717,0 0,18 1440,0 720,18 0,0 | 12"},
		// An absolutely positioned box whose containing block is outside a
		// scroll container (YouTube's consent dialog: tooltips placed
		// against the dialog, in its scrolling content) neither scrolls
		// with it nor extends its scroll range; counted, the range grew by
		// every pixel scrolled. One inside its scroll container does.
		{"escaping abs", `<style>body{margin:0}
			#dlg{position:fixed;top:0;left:0;width:200px;height:300px}
			.s{overflow:auto;height:100px}
			.tip{position:absolute;top:250px;left:0;width:10px;height:10px}
			</style>
			<div id=dlg><div class=s id=s1><div style="height:150px"></div><span class=tip></span></div>
			<div class=s id=s2 style="position:relative"><div style="height:150px"></div><span class=tip></span></div></div>`,
			`[s1, s2].map(s => { const r = [s.scrollHeight]; for (let i = 0; i < 3; i++) s.scrollTop += 400; return r.concat([s.scrollTop, s.scrollHeight]).join(',') }).join(' ')`,
			"150,50,150 260,160,260"},
	}
	for _, tc := range cases {
		_, p := newTestPage(t)
		p.SetViewport(1440, 900)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := p.SetContent(ctx, "<!DOCTYPE html>"+tc.html)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, got, tc.want)
		}
	}
}
