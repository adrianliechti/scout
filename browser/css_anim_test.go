package browser

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Effect values: paused animations and negative delays sample one time, the
// expected values are Chrome's.
func TestCSSAnimationValues(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	src := `<!DOCTYPE html><style>
@keyframes fadein { from { opacity: 0 } to { opacity: 1 } }
.fade { opacity: 0; animation: fadein 1s ease-out forwards paused }
@keyframes spin { to { transform: rotate(360deg) } }
.spin { animation: spin 1s linear infinite paused }
@keyframes grow { 0% { width: 0px; animation-timing-function: steps(4, end) } 50% { width: 100px } 100% { width: 300px } }
.grow { animation: grow 2s linear paused }
@keyframes col { from { background-color: red } to { background-color: rgba(0, 0, 255, 0.5) } }
.col { animation: col 1s linear paused }
@keyframes alt { from { margin-left: 0px } to { margin-left: 100px } }
.alt { animation: alt 1s linear 3 alternate both paused }
@keyframes shd { from { box-shadow: 0 0 0 red } to { box-shadow: 10px 20px 30px blue } }
.shd { animation: shd 1s linear paused }
.w { width: 100px; transition: width 1s ease-in-out }
.c { color: rgb(255, 0, 0); transition: color 1s linear }
</style><body><script>
const mk = (cls, style) => { const d = document.createElement('div'); d.className = cls; d.setAttribute('style', style || ''); document.body.appendChild(d); return d; };
window.cs = (el, prop) => getComputedStyle(el).getPropertyValue(prop);
window.anim = (cls, delay, prop) => cs(mk(cls, 'animation-delay: -' + delay + 's'), prop);
window.trans = (cls, delay, prop, value) => { const d = mk(cls, 'transition-delay: -' + delay + 's'); cs(d, prop); d.style.setProperty(prop, value); return cs(d, prop); };
window.mk = mk;
</script>`
	if err := p.SetContent(ctx, src); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		`anim('fade', 0, 'opacity')`:    "0",
		`anim('fade', 0.25, 'opacity')`: "0.378138",
		`anim('fade', 0.75, 'opacity')`: "0.906535",
		`cs(mk('fade', 'animation-delay: -2s; animation-play-state: running'), 'opacity')`: "1",
		`anim('spin', 0.125, 'transform')`:                                                 "matrix(0.707107, 0.707107, -0.707107, 0.707107, 0, 0)",
		`anim('spin', 2.25, 'transform')`:                                                  "matrix(0, 1, -1, 0, 0, 0)",
		`anim('grow', 0.3, 'width')`:                                                       "25px",
		`anim('grow', 1.5, 'width')`:                                                       "200px",
		`anim('col', 0.5, 'background-color')`:                                             "rgba(170, 0, 85, 0.753)",
		`anim('alt', 1.25, 'margin-left')`:                                                 "75px",
		`anim('alt', 5, 'margin-left')`:                                                    "100px",
		`anim('shd', 0.5, 'box-shadow')`:                                                   "rgb(128, 0, 128) 5px 10px 15px 0px",
		`trans('w', 0.5, 'width', '300px')`:                                                "200px",
		`trans('c', 0.5, 'color', 'rgb(0, 0, 255)')`:                                       "rgb(128, 0, 128)",
		`(() => { const d = mk('w', 'transition-delay: 0.5s'); cs(d, 'width'); d.style.width = '300px'; return cs(d, 'width') })()`: "100px",
		// Web Animations
		`(() => { const d = mk('', ''); const a = d.animate({ opacity: [0, 1], transform: ['translateY(10px)', 'none'] }, { duration: 1000, fill: 'forwards' }); a.pause(); a.currentTime = 400; const v = cs(d, 'opacity') + ' ' + cs(d, 'transform'); a.finish(); return v + ' | ' + cs(d, 'opacity') })()`: "0.4 matrix(1, 0, 0, 1, 0, 6) | 1",
		`(() => { const d = mk('', ''); const a = d.animate([{ marginTop: '0px', easing: 'steps(2)' }, { marginTop: '100px' }], 1000); a.pause(); a.currentTime = 600; const v = cs(d, 'margin-top'); a.cancel(); return v + ' ' + cs(d, 'margin-top') })()`:                                                  "50px 0px",
		`(() => { const d = mk('', 'opacity: 0.3'); const a = d.animate([{ opacity: 1 }], 1000); a.pause(); a.currentTime = 500; const v = cs(d, 'opacity'); a.finish(); a.commitStyles(); a.cancel(); return v + ' ' + d.style.opacity })()`:                                                                 "0.65 1",
		`(() => { const d = mk('', ''); const a = d.animate([{ width: '10px' }, { width: '20px' }], { duration: 1000, iterations: Infinity }); a.pause(); a.currentTime = 2500; return cs(d, 'width') + ' ' + d.getAnimations().length + ' ' + a.effect.getComputedTiming().progress })()`:                    "15px 1 0.5",
		`(() => { const d = mk('', ''); const a = d.animate([{ width: '0px' }, { width: '100px' }], { duration: 1000, easing: 'ease-in' }); a.pause(); a.currentTime = 500; return a.effect.getComputedTiming().progress.toFixed(4) })()`:                                                                     "0.3154",
		`(() => { try { document.body.animate([], { easing: 'bogus' }); return 'no throw' } catch (e) { return e.name } })()`:                                                                                                                                                                                 "TypeError",
	}
	for src, want := range cases {
		if got := eval(t, p, src); got != want {
			t.Errorf("%s = %q, want %q", src, got, want)
		}
	}
}

// A root scroll timeline samples the scroll offset, including when it
// moves backwards. With no overflow along its axis it has no effect.
func TestCSSRootScrollAnimation(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(620, 480)
	loadHTML(t, p, `<!doctype html><style>
body { margin: 0 }
#track { width: calc(100vw + 200px); height: 10px }
@keyframes grow { from { width: 120px } to { width: 320px } }
@keyframes fade { from { opacity: 0 } to { opacity: 1 } }
#bar { position: fixed; width: 70px; animation: grow linear both;
       animation-timeline: scroll(root inline); animation-range-start: 20px; animation-range-end: 180px }
#label { opacity: .6; animation: fade linear both; animation-timeline: scroll(root) }
</style><div id=track></div><div id=bar><span id=label>Notice</span></div>`)
	for _, tc := range [][2]string{
		{"scrollTo(0, 0)", "120,0.6"},
		{"scrollTo(100, 0)", "220,0.6"},
		{"scrollTo(200, 0)", "320,0.6"},
		{"scrollTo(0, 0)", "120,0.6"},
		{"track.style.height = 'calc(100vh + 100px)'; scrollTo(100, 25)", "220,0.25"},
		{"scrollTo(0, 75)", "120,0.75"},
		{"track.remove()", "70,0.6"},
	} {
		if got := eval(t, p, tc[0]+`; [bar.offsetWidth, getComputedStyle(label).opacity].join()`); got != tc[1] {
			t.Errorf("%s: got %q, want %q", tc[0], got, tc[1])
		}
	}
}

// The scrollport's own mask animates over just the last 20px. A child
// uses the same scrollport by default, but over the full range.
func TestCSSElementScrollAnimation(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(300, 300)
	loadHTML(t, p, `<!doctype html><style>
@property --edge {syntax:"<length>";initial-value:0px;inherits:false}
body{margin:0;background:white}
@keyframes fade { from { --edge:var(--space) } to { --edge:0 } }
@keyframes track { from {opacity:0} to {opacity:1} }
#pane{--space:20px;overflow:auto;height:100px;width:160px;background:black;
 mask-image:linear-gradient(black calc(100% - var(--edge)),transparent);
 animation:fade linear both;animation-timeline:scroll(self y);
 animation-range:calc(100% - var(--space)) 100%}
#content{height:200px;opacity:.4;animation:track linear both;animation-timeline:scroll()}
</style><div id=pane><div id=content></div></div>`)
	for _, tc := range [][2]string{
		{"pane.scrollTop = 0", "20px,0"},
		{"pane.scrollTop = 50", "20px,0.5"},
		{"pane.scrollTop = 90", "10px,0.9"},
		{"pane.scrollTop = 100", "0px,1"},
		{"pane.scrollTop = 88", "12px,0.88"},
		{"content.style.height = '50px'", "0px,0.4"},
	} {
		if got := eval(t, p, tc[0]+`; [getComputedStyle(pane).getPropertyValue('--edge'), getComputedStyle(content).opacity].join()`); got != tc[1] {
			t.Errorf("%s: got %q, want %q", tc[0], got, tc[1])
		}
	}
	if got := eval(t, p, `[getComputedStyle(pane).animationRangeStart, getComputedStyle(pane).animationRangeEnd].join()`); got != "calc(100% - 20px),100%" {
		t.Errorf("animation-range: %q", got)
	}
	if got := eval(t, p, `pane.style.animationRange = "25% 100%, entry 10%, normal 75%";
		[getComputedStyle(pane).animationRange, getComputedStyle(pane).animationRangeStart,
		 getComputedStyle(pane).animationRangeEnd].join("|")`); got != "25%, entry 10%, normal 75%|25%, entry 10%, normal|100%, entry, 75%" {
		t.Errorf("animation-range list: %q", got)
	}
}

// The pseudo-element's immediate parent doesn't scroll. Its nearest
// scroller is the same one whose custom properties are animated, with
// implicit starting values and a shorter range.
func TestCSSHorizontalScrollAnimation(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><style>
@property --steps {syntax:"<integer>";inherits:false;initial-value:1}
@keyframes progress {to {--steps:7;--raw:80px}}
@keyframes fade {from {opacity:0} to {opacity:1}}
#pane {width:120px;height:56px;overflow:auto;--raw:20px; animation:progress linear both;animation-timeline:scroll(x self);animation-range:25% 75%}
#inner {width:320px}
#inner::before {display:block;content:"";height:20px;animation:fade linear both;animation-timeline:scroll(inline)}
</style><div id=pane><div id=inner></div></div>`)
	for _, tc := range [][2]string{
		{"0", "1,20px,0"},
		{"70", "2,20px,0.35"},
		{"100", "4,80px,0.5"},
		{"130", "6,80px,0.65"},
		{"200", "7,80px,1"},
		{"0", "1,20px,0"},
	} {
		if got := eval(t, p, "pane.scrollLeft="+tc[0]+`; [getComputedStyle(pane).getPropertyValue('--steps'),
		getComputedStyle(pane).getPropertyValue('--raw'),getComputedStyle(inner,'::before').opacity].join()`); got != tc[1] {
			t.Errorf("scrollLeft %s: got %q, want %q", tc[0], got, tc[1])
		}
	}
}

func TestCSSScrollAnimationZeroDuration(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><style>
@keyframes fade {from {opacity:0} to {opacity:1}}
div {height:100px;overflow:auto;animation:fade linear both;animation-timeline:scroll(self)}
div::before {content:"";display:block;height:200px}
#zero {animation-duration:0s}
</style><div id=auto></div><div id=zero></div>`)
	for _, tc := range [][2]string{{"0", "0,1"}, {"50", "0.5,1"}, {"100", "1,1"}, {"0", "0,1"}} {
		eval(t, p, "auto.scrollTop=zero.scrollTop="+tc[0])
		expect(t, p, `[getComputedStyle(auto).opacity,getComputedStyle(zero).opacity].join()`, tc[1])
	}
}

// A local mask must leave row styles cached. An explicit inherit or a
// variable used to set inherited text size does affect the rows.
func TestCSSScrollAnimationInvalidation(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><style>
@property --size { syntax: "<length>"; inherits: false; initial-value: 0px }
@keyframes change { from { --size: 10px } to { --size: 30px } }
#list { height: 100px; overflow: auto; animation: change linear both; animation-timeline: scroll(self);
        mask-image: linear-gradient(black calc(100% - var(--size)), transparent) }
#row { height: 200px }
</style><div id=list><div id=row></div></div>`)
	p.Do(func(c *Context) {
		c.layoutTree()
		row := findByID(c.doc, "row")
		before := c.cssStyleOf(row, "")
		c.setElementScroll(findByID(c.doc, "list"), 0, 50)
		c.layoutTree()
		if c.cssStyleOf(row, "") != before {
			t.Error("a mask-only change restyled the row")
		}
	})
	for _, tc := range [][2]string{
		{"", "20px,0px,16px"},
		{"row.style.setProperty('--size', 'inherit')", "20px,20px,16px"},
		{"list.scrollTop=100", "30px,30px,16px"},
		{"row.style.removeProperty('--size'); list.style.fontSize = 'var(--size)'", "30px,0px,30px"},
		{"list.scrollTop=0", "10px,0px,10px"},
	} {
		if got := eval(t, p, tc[0]+`; [getComputedStyle(list).getPropertyValue('--size'),
		getComputedStyle(row).getPropertyValue('--size'),getComputedStyle(row).fontSize].join()`); got != tc[1] {
			t.Errorf("%s: got %q, want %q", tc[0], got, tc[1])
		}
	}
}

// A style change that starts no effect can leave the last sample several
// frames behind. A later transition starts on the frame of the change.
func TestCSSTransitionAfterIdle(t *testing.T) {
	_, p := newTestPage(t)
	if err := p.SetContent(t.Context(), `<!doctype html><style>
	header { height: 80px; transition: height 10s linear }
	</style><header id="bar"></header>`); err != nil {
		t.Fatal(err)
	}
	advance := func(d time.Duration) {
		t.Helper()
		if err := p.Do(func(c *Context) { c.timeOrigin = c.timeOrigin.Add(-d) }); err != nil {
			t.Fatal(err)
		}
	}
	advance(time.Second)
	if got := eval(t, p, `getComputedStyle(bar).height; bar.style.color = "red"; getComputedStyle(bar).height`); got != "80px" {
		t.Fatalf("initial height = %s", got)
	}
	advance(time.Minute)
	eval(t, p, `bar.style.height = "64px"; getComputedStyle(bar).height`)
	advance(time.Second)
	if got := eval(t, p, `const h = parseFloat(getComputedStyle(bar).height); h > 64 && h < 80 ? 'running' : h`); got != "running" {
		t.Fatalf("expected a running transition after idle, height = %s", got)
	}
}

// Transitions run without anything reading styles, fire their events once,
// and an infinite animation does not keep the page busy.
func TestCSSTransitionEvents(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	src := `<!DOCTYPE html><style>
.panel { opacity: 0; transition: opacity .1s }
.panel.open { opacity: 1 }
@keyframes spin { to { transform: rotate(360deg) } }
.spin { animation: spin 1s linear infinite }
</style><div class=panel id=p>panel</div><div class=spin></div><script>
window.log = [];
const p = document.getElementById('p');
for (const t of ['transitionrun', 'transitionstart', 'transitionend', 'transitioncancel']) p.addEventListener(t, (e) => log.push(t + ':' + e.propertyName));
setTimeout(() => p.classList.add('open'), 30);
</script>`
	if err := p.SetContent(ctx, src); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for eval(t, p, `log.length`) != "3" && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if got, want := eval(t, p, `log.join()`), "transitionrun:opacity,transitionstart:opacity,transitionend:opacity"; got != want {
		t.Fatalf("events = %q, want %q", got, want)
	}
	// a completed transition does not start again
	if got := eval(t, p, `getComputedStyle(p).opacity`); got != "1" {
		t.Fatalf("opacity after the transition = %q", got)
	}
	time.Sleep(50 * time.Millisecond)
	if got := eval(t, p, `log.length`); got != "3" {
		t.Fatalf("events after the end = %s: %s", got, eval(t, p, `log.join()`))
	}
	idle, cancelIdle := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelIdle()
	if err := p.WaitIdle(idle, 100*time.Millisecond); err != nil {
		t.Fatalf("an infinite animation keeps the page busy: %v", err)
	}
}

// A sheet inserted after an element changed, but before its style was
// computed again, does not lose the transition: the before-change style is
// the one computed before the change. The WPT interpolation tests change
// their CSS Transitions targets, then add the @keyframes of their CSS
// Animations targets and start the Web Animations of others, and only
// then read the styles.
func TestTransitionAcrossSheetChange(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p.SetContent(ctx, `<style>.parent { background-position: 60px 60px } .target { display: inline-block; width: 10px; height: 10px; background-position: 40px 40px }</style><body></body>`)
	got := eval(t, p, `
const cont = document.createElement('div'); document.body.appendChild(cont);
const parent = document.createElement('div'); parent.className = 'parent'; cont.appendChild(parent);
const target = () => { const el = document.createElement('div'); el.className = 'target'; parent.appendChild(el); return el; };
const steps = [];
for (const prop of ['background-position', 'all']) {
  const el = target();
  steps.push([el, () => {
    getComputedStyle(el).getPropertyValue('background-position');
    el.style.transition = prop + ' 100s linear -50s';
    el.style.backgroundPosition = '80px 80px';
  }]);
}
let sheet;
{
  const el = target();
  steps.push([el, () => {
    sheet = sheet || document.body.appendChild(document.createElement('style'));
    sheet.textContent += '@keyframes k { to { background-position: 80px 80px } }';
    el.style.animation = 'k 100s linear -50s';
  }]);
}
{
  const el = target();
  steps.push([el, () => {
    const a = el.animate([{ backgroundPosition: '40px 40px' }, { backgroundPosition: '80px 80px' }], { duration: 100000, fill: 'forwards' });
    a.pause();
    a.currentTime = 50000;
  }]);
}
for (const [, interpolate] of steps) interpolate();
steps.map(([el]) => getComputedStyle(el).backgroundPosition).join(', ')`)
	if want := "60px 60px, 60px 60px, 60px 60px, 60px 60px"; got != want {
		t.Errorf("transitions across a sheet change = %q, want %q", got, want)
	}
}

// Interpolated values stay in their property's range when an easing goes
// past an end, and the values Chrome animates discretely (counters,
// images, degenerate ratios) flip at the middle.
func TestInterpolationRangesAndDiscrete(t *testing.T) {
	_, p := newTestPage(t)
	expectEval(t, p, [][2]string{{`(() => {
  const d = document.createElement('div'); document.body.append(d);
  const at = (prop, from, to, time, easing) => {
    const key = prop.replace(/-([a-z])/g, (_, c) => c.toUpperCase());
    const a = d.animate({ [key]: [from, to] }, { duration: 1000, fill: 'forwards', easing: easing || 'linear' });
    a.pause(); a.currentTime = time;
    const v = getComputedStyle(d).getPropertyValue(prop);
    a.cancel();
    return v;
  };
  const over = 'cubic-bezier(0, 2, 1, 2)'; // 1.625 at the middle
  return [
    at('orphans', '10', '1', 500, over),
    at('shape-image-threshold', '0.5', '1', 500, over),
    at('width', '100px', '0px', 500, over),
    at('counter-increment', 'add 5', 'add 123', 300),
    at('counter-increment', 'add 5', 'add 123', 600),
    at('aspect-ratio', '1 / 2', '2 / 1', 500),
    at('aspect-ratio', '1 / 0', '1 / 1', 300),
    at('background-image', 'linear-gradient(red, blue)', 'linear-gradient(blue, red)', 300),
  ].join(' | ');
})()`, "1 | 1 | 0px | add 5 | add 123 | 1 / 1 | 1 / 0 | linear-gradient(rgb(255, 0, 0), rgb(0, 0, 255))"}})
}

// Values keep every digit of their numbers, as Chrome's doubles do, and
// scripts read them rounded to six significant digits. The WPT
// interpolation tests reach a progress of 1.5 with cubic-bezier(0, 1.8333…,
// 1, 1.8333…): rounded to 1.83333, it gave 1.4999975 and border widths of
// 32.99995px, which floor to 32px.
func TestNumberPrecision(t *testing.T) {
	_, p := newTestPage(t)
	expectEval(t, p, [][2]string{{`(() => {
  const s = document.createElement('style');
  s.textContent = '@keyframes w { from { border-left-width: medium; orphans: 10 } to { border-left-width: 23px; orphans: 1 } }' +
    '@keyframes k { 33.333333333% { left: 0.1234567891px } }';
  document.head.append(s);
  const ease = (y) => 'cubic-bezier(0, ' + (8 * y - 1) / 6 + ', 1, ' + (8 * y - 1) / 6 + ')';
  const at = (y) => {
    const d = document.createElement('div'); document.body.append(d);
    d.style.borderLeftStyle = 'solid';
    d.style.animationName = 'w'; d.style.animationDuration = '100s'; d.style.animationDelay = '-50s';
    d.style.animationTimingFunction = ease(y);
    return d;
  };
  const a = at(1.5), b = at(-0.5), cs = getComputedStyle(a);
  const kf = s.sheet.cssRules[1].cssRules[0];
  const c = document.createElement('div');
  c.style.cssText = 'width: 33.333333333px; --x: 1.23456789';
  return [cs.borderLeftWidth, getComputedStyle(b).orphans, a.style.animationTimingFunction, cs.animationTimingFunction,
    a.getAttribute('style').includes('cubic-bezier(0, 1.83333, 1, 1.83333)'), kf.keyText, kf.cssText,
    c.style.width, c.style.getPropertyValue('--x'), c.getAttribute('style')].join(' | ');
})()`, "33px | 15 | cubic-bezier(0, 1.83333, 1, 1.83333) | cubic-bezier(0, 1.83333, 1, 1.83333) | true | 33.3333% | 33.3333% { left: 0.123457px; } | 33.3333px | 1.23456789 | width: 33.3333px; --x: 1.23456789;"}})
}

// cssRoundNumbers rounds only the numbers scout writes itself (as
// cssNumberString does): strings, URLs, identifiers and numbers kept as
// written stay.
func TestCSSRoundNumbers(t *testing.T) {
	for _, c := range [][2]string{
		{"cubic-bezier(0, 1.8333333333333333, 1, 1.8333333333333333)", "cubic-bezier(0, 1.83333, 1, 1.83333)"},
		{"33.333333333333336% calc(1px + 66.66666666666667%)", "33.3333% calc(1px + 66.6667%)"},
		{"0.0000001px -1234567.891px 1234567", "0px -1234567.891px 1234567"},
		{`url("a1.2345678.png") "1.2345678" a1.2345678 #1234567 1.2345678e`, `url("a1.2345678.png") "1.2345678" a1.2345678 #1234567 1.23457e`},
		{"U+0025-00FF, U+1234567", "U+0025-00FF, U+1234567"},
		{"1.23456789e3 +1.2345678 1.20000000", "1.23456789e3 +1.2345678 1.20000000"},
		// math functions' large and small numbers, with an exponent
		{"calc(1.2345675e+06px + 1.234567e-05%) calc(1e+21px)", "calc(1.23457e+06px + 1.23457e-05%) calc(1e+21px)"},
	} {
		if g := cssRoundNumbers(c[0]); g != c[1] {
			t.Errorf("cssRoundNumbers(%q) = %q, want %q", c[0], g, c[1])
		}
	}
}

// An element that was display: none (or inside such a subtree) has no
// before-change style, so showing it does not transition from its hidden
// values, as in Chrome (a page uses @starting-style for that).
func TestNoTransitionFromDisplayNone(t *testing.T) {
	_, p := newTestPage(t)
	expectEval(t, p, [][2]string{{`(() => {
  const mk = (parent) => { const d = document.createElement('div'); parent.append(d); return d; };
  const a = mk(document.body), wrap = mk(document.body), b = mk(wrap), c = mk(document.body);
  a.style.cssText = 'display: none; opacity: 0; transition: all 100s -50s linear allow-discrete';
  wrap.style.display = 'none';
  b.style.cssText = 'opacity: 0; transition: opacity 100s -50s linear';
  c.style.cssText = 'opacity: 0; transition: opacity 100s -50s linear';
  [a, b, c].forEach(e => getComputedStyle(e).opacity);
  a.style.display = 'block'; a.style.opacity = '1';
  wrap.style.display = ''; b.style.opacity = '1';
  c.style.opacity = '1';
  return [a, b, c].map(e => getComputedStyle(e).display + ' ' + getComputedStyle(e).opacity).join(', ');
})()`, "block 1, block 1, block 0.5"}})
}

// TestTransitionsLikeChrome runs the scripts in testdata/transitions and
// compares what they report with what Chrome does: which transitions start
// when an element's own or inherited values change (inherited.js), which
// ones each name in transition-property is about (shorthands.js), and the
// values a quarter into an animation (midpoints.js).
func TestTransitionsLikeChrome(t *testing.T) {
	dir := filepath.Join("testdata", "transitions")
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(b))
	}
	for _, name := range []string{"inherited", "shorthands", "midpoints"} {
		t.Run(name, func(t *testing.T) {
			_, p := newTestPage(t)
			loadHTML(t, p, read("page.html"))
			eval(t, p, `window.report = ''; `+strings.TrimSuffix(read(name+".js"), ";")+`.then((v) => report = v, (e) => report = 'error: ' + e)`)
			for deadline := time.Now().Add(60 * time.Second); eval(t, p, `report`) == "" && time.Now().Before(deadline); {
				time.Sleep(20 * time.Millisecond)
			}
			got, want := strings.Split(eval(t, p, `report`), "\n"), strings.Split(read(name+".txt"), "\n")
			if len(got) != len(want) {
				t.Fatalf("%d lines, want %d", len(got), len(want))
			}
			for i := range want {
				if strings.TrimSpace(got[i]) != strings.TrimSpace(want[i]) {
					t.Errorf("%s\nChrome: %s", got[i], want[i])
				}
			}
		})
	}
}

// animationend observes the document timeline of the frame that finished
// the animation, even for an effect shorter than one frame.
func TestCSSAnimationEndFrame(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!doctype html><style>
@keyframes fade { from { opacity: 0 } to { opacity: 1 } }
</style><div id=q></div>`); err != nil {
		t.Fatal(err)
	}
	got := await(t, p, `new Promise(resolve => {
		const q = document.getElementById('q');
		q.addEventListener('animationend', () => {
			resolve([q.getAnimations().length, getComputedStyle(q).opacity].join(' '));
		});
		q.style.animation = 'fade 1ms linear';
	})`)
	if got != "0 1" {
		t.Fatalf("at animationend, got %q, want no running animation and opacity 1", got)
	}
}

// The clock is coarser than the frame timestamps. Rounding must neither
// skip a frame at an exact boundary nor dispatch on the preceding frame.
func TestCSSAnimationEventWait(t *testing.T) {
	for _, tc := range []struct {
		frame, ms, now float64
		wait           time.Duration
	}{
		{0, 1, 0, 16700 * time.Microsecond},
		{0, 10, 15, 1700 * time.Microsecond},
		{0, 16.667, 10, 6700 * time.Microsecond},
		{0, 16.668, 5, 28400 * time.Microsecond},
		{16.667, 10, 23, 10400 * time.Microsecond},
		{33.333, 1, 40, 10 * time.Millisecond},
		{0, 50, 80, 0},
		{0, 0, 0, 0},
	} {
		if got := cssAnimWait(tc.frame, tc.ms, tc.now); got != tc.wait {
			t.Errorf("cssAnimWait(%g, %g, %g) = %v, want %v", tc.frame, tc.ms, tc.now, got, tc.wait)
		}
	}
}
