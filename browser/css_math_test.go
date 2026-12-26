package browser

import (
	"context"
	"math"
	"testing"
	"time"
)

func TestCSSTransformRelativeScale(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(800, 600)
	if err := p.SetContent(t.Context(), `<!doctype html>
		<div id="box" style="--target:25vh; --base:200px; width:var(--base);
			transform:scale(calc(var(--target) / var(--base)))"></div>`); err != nil {
		t.Fatal(err)
	}
	const measure = `[getComputedStyle(box).transform, box.getBoundingClientRect().width].join('|')`
	if got := eval(t, p, measure); got != "matrix(0.75, 0, 0, 0.75, 0, 0)|150" {
		t.Errorf("initial scale = %s", got)
	}
	p.SetViewport(800, 1000)
	if got := eval(t, p, measure); got != "matrix(1.25, 0, 0, 1.25, 0, 0)|250" {
		t.Errorf("resized scale = %s", got)
	}
}

// TestCSSMathSerialization checks the specified and computed values of math
// functions against Chrome's (font-size 20px, containing block 500px).
func TestCSSMathSerialization(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><div style="width:500px;font-size:20px"><div id=d style="display:none"></div></div>`); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ prop, val, spec, computed string }{
		// folded when parsed: numbers and absolute units
		{"width", "min(10px, 20px)", "calc(10px)", ""},
		{"width", "min(1in, 50px)", "calc(50px)", ""},
		{"width", "min(10px, 2px + 3px)", "calc(5px)", ""},
		{"width", "round(up, 17px, 5px)", "calc(20px)", ""},
		{"width", "mod(17px, 5px)", "calc(2px)", ""},
		{"width", "rem(-17px, 5px)", "calc(-2px)", ""},
		{"width", "hypot(3px, 4px)", "calc(5px)", ""},
		{"width", "calc(10px * sin(30deg))", "calc(5px)", ""},
		{"width", "calc(sqrt(16) * 1em)", "calc(4em)", ""},
		{"width", "calc(1px * pi)", "calc(3.14159px)", ""},
		{"width", "calc(100% / 7)", "calc(14.2857%)", "14.2857%"},
		{"width", "min(50%)", "calc(50%)", "50%"},
		{"width", "calc(10px / 0)", "calc(infinity * 1px)", ""},
		// kept as functions while they depend on relative units or percentages
		{"width", "min(100%, 600px)", "min(100%, 600px)", "min(100%, 600px)"},
		{"text-indent", "min(10%, 2em)", "min(10%, 2em)", "min(10%, 40px)"},
		{"text-indent", "min(10%, 2em + 5px)", "min(10%, 2em + 5px)", "min(10%, 45px)"},
		{"text-indent", "min(1em, 2em)", "min(1em, 2em)", "20px"},
		{"text-indent", "min(5%, 10%)", "min(5%, 10%)", "5%"},
		{"text-indent", "min(10px, 20px, 5%)", "min(10px, 20px, 5%)", "min(10px, 20px, 5%)"},
		{"text-indent", "min(10%, 20px, 1in)", "min(10%, 20px, 96px)", "min(10%, 20px, 96px)"},
		{"text-indent", "calc(min(10%, 2em))", "min(10%, 2em)", "min(10%, 40px)"},
		{"text-indent", "min(calc(50% + 10px), 300px)", "min(50% + 10px, 300px)", "min(50% + 10px, 300px)"},
		{"text-indent", "calc(10px + min(5px, 1em))", "calc(10px + min(5px, 1em))", "15px"},
		{"text-indent", "calc(min(10%, 20px) / 2)", "calc(0.5 * min(10%, 20px))", "calc(0.5 * min(10%, 20px))"},
		{"text-indent", "calc(min(10%, 20px) * 2 + 5px)", "calc(5px + (2 * min(10%, 20px)))", "calc(5px + (2 * min(10%, 20px)))"},
		{"text-indent", "calc(0px - min(10%, 20px))", "calc(0px - min(10%, 20px))", "calc(0px - min(10%, 20px))"},
		{"text-indent", "calc(sign(10%) * 5px)", "calc(5px * sign(10%))", "calc(5px * sign(10%))"},
		{"text-indent", "round(nearest, 50%, 7px)", "round(50%, 7px)", "round(50%, 7px)"},
		{"text-indent", "round(to-zero, 10%, 3px)", "round(to-zero, 10%, 3px)", "round(to-zero, 10%, 3px)"},
		{"text-indent", "clamp(none, 50%, 100px)", "min(50%, 100px)", "min(50%, 100px)"},
		{"text-indent", "calc(100% - 2 * clamp(10px, 5vw, 50px))", "calc(100% - (2 * clamp(10px, 5vw, 50px)))", ""},
		{"text-indent", "min(100vw - 2rem, 1200px)", "min(-2rem + 100vw, 1200px)", ""},
		{"text-indent", "calc(1em + 10px + 5%)", "calc(5% + 1em + 10px)", "calc(5% + 30px)"},
		{"text-indent", "calc(10px - 10px + 5%)", "calc(5% + 0px)", "5%"},
		{"text-indent", "calc(100% / 3 - 2 * 1em)", "calc(33.3333% - 2em)", "calc(33.3333% - 40px)"},
		{"text-indent", "calc(2 * (10% + 5px))", "calc(20% + 10px)", "calc(20% + 10px)"},
		{"background-position-x", "clamp(1em, 10%, 2em)", "clamp(1em, 10%, 2em)", "clamp(20px, 10%, 40px)"},
		{"border-top-left-radius", "min(10%, 20px)", "min(10%, 20px)", "min(10%, 20px)"},
		{"font-size", "max(12px, 1em)", "max(12px, 1em)", "20px"},
		{"font-size", "min(10%, 2em)", "min(10%, 2em)", "2px"},
		// other types
		{"opacity", "calc(sin(30deg))", "calc(0.5)", "0.5"},
		{"z-index", "round(2.6)", "calc(3)", "3"},
		{"line-height", "min(20px, 2em)", "min(20px, 2em)", "20px"},
		{"rotate", "calc(1turn + 10deg)", "calc(370deg)", "370deg"},
		{"rotate", "atan2(1, 1)", "calc(45deg)", "45deg"},
		{"transition-duration", "max(1s, 200ms)", "calc(1s)", "1s"},
		// invalid
		{"width", "calc(1px + 1deg)", "", ""},
		{"width", "min(1, 10px)", "", ""},
		{"width", "calc(10px * 1px)", "", ""},
		{"width", "calc(10px / 2px)", "", ""},
		{"line-height", "max(1.2, 20px)", "", ""},
		{"opacity", "max(10%, 0.2)", "", ""},
		{"width", "round(10px)", "", ""},
		{"width", "clamp(1px, 2px)", "", ""},
	}
	for _, tc := range cases {
		src := `d.style.cssText = 'display:none'; d.style.setProperty('` + tc.prop + `', '` + tc.val + `'); d.style.getPropertyValue('` + tc.prop + `')`
		if got := eval(t, p, src); got != tc.spec {
			t.Errorf("%s: %s specified = %q, want %q", tc.prop, tc.val, got, tc.spec)
		}
		if tc.computed == "" {
			continue
		}
		if got := eval(t, p, `getComputedStyle(d).getPropertyValue('`+tc.prop+`')`); got != tc.computed {
			t.Errorf("%s: %s computed = %q, want %q", tc.prop, tc.val, got, tc.computed)
		}
	}
}

// TestCSSMathLayout checks that layout evaluates math functions of
// percentages with their basis.
func TestCSSMathLayout(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>
		body { margin: 0; font: 16px/1 sans-serif } #c { width: 800px } .b { height: 10px }
		#g { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 200px), 1fr)); gap: 10px }
		#g > div { height: 20px }
	</style><div id=c>
		<div class=b id=w1 style="width: min(100%, 600px)"></div>
		<div class=b id=w2 style="width: min(100%, 600px); max-width: 50%"></div>
		<div class=b id=w3 style="width: calc(100% - min(20px, 5%))"></div>
		<div class=b id=w4 style="width: clamp(10%, 50px, 20%)"></div>
		<div class=b id=w5 style="width: round(33%, 25px)"></div>
		<div class=b id=w6 style="width: calc(2 * min(10%, 20px))"></div>
		<div class=b id=w7 style="width: 100px; margin-left: max(5%, 10px); padding-left: min(10%, 2em)"></div>
		<div id=g><div id=g1></div><div id=g2></div><div id=g3></div><div id=g4></div></div>
		<div style="position: relative; height: 50px"><div id=abs style="position: absolute; left: min(10%, 50px); top: max(10%, 4px); width: abs(10% - 100px); height: 10px"></div></div>
	</div>`); err != nil {
		t.Fatal(err)
	}
	rect := func(id string) string {
		return eval(t, p, `(() => { const r = document.getElementById('`+id+`').getBoundingClientRect(); return [r.x, r.width].join() })()`)
	}
	cases := []struct{ id, want string }{
		{"w1", "0,600"},
		{"w2", "0,400"},
		{"w3", "0,780"},
		{"w4", "0,80"},
		{"w5", "0,275"},
		{"w6", "0,40"},
		{"w7", "40,132"},
		{"g1", "0,260"},
		{"g3", "540,260"},
		{"g4", "0,260"},
		{"abs", "50,20"},
	}
	for _, tc := range cases {
		if got := rect(tc.id); got != tc.want {
			t.Errorf("#%s x,width = %s, want %s", tc.id, got, tc.want)
		}
	}
	for _, tc := range []struct{ src, want string }{
		{`getComputedStyle(w7).marginLeft`, "40px"},
		{`getComputedStyle(w7).paddingLeft`, "32px"},
		{`getComputedStyle(w1).width`, "600px"},
	} {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
}

// TestCalcPrecision checks that a simplified math function keeps every
// digit of its numbers and reads back rounded as in Chrome: calc(100% / 3)
// was stored as calc(33.3333%) and laid out at 299.9997px of 900px. A
// division divides, as in Chrome: 100% times 1/3 is 33.33333333333333%,
// not the 33.333333333333336% a written percentage gives.
func TestCalcPrecision(t *testing.T) {
	_, p := newTestPage(t)
	expectEval(t, p, [][2]string{{`(() => {
  const w = document.createElement('div'); w.style.width = '900px'; document.body.append(w);
  const mk = (width) => { const d = document.createElement('div'); d.style.cssText = 'height: 1px; width: ' + width; w.append(d); return d; };
  const a = mk('calc(100% / 3)'), b = mk('calc(100% / 6 + 100% / 6)'), c = mk('33.333333333333336%'), d = mk('calc(100% / 3 - 10px)');
  const width = (e) => e.getBoundingClientRect().width;
  const e = mk('calc(1234567.5px + 1%)');
  e.style.textIndent = 'calc(0.0000123456789px * 1)';
  return [width(a) === width(c), width(b) === width(c), width(d) === width(c) - 10, a.style.width, getComputedStyle(a).width,
    d.style.width, getComputedStyle(d).width, e.style.width, e.style.textIndent, a.getAttribute('style')].join(' | ');
})()`, "true | true | true | calc(33.3333%) | 300px | calc(33.3333% - 10px) | 290px | calc(1% + 1.23457e+06px) | calc(1.23457e-05px) | height: 1px; width: calc(33.3333%);"}})
}

// TestCalcSimplify checks the calculation tree outside the cascade.
func TestCalcSimplify(t *testing.T) {
	parse := func(s string) *cssCalc {
		vals := cssTrimWS(cssParseComponents(s))
		if len(vals) != 1 {
			t.Fatalf("%s: %d values", s, len(vals))
		}
		c, ok := cssParseCalc(&vals[0])
		if !ok {
			return nil
		}
		return c
	}
	for _, tc := range []struct {
		src  string
		base float64
		want float64
	}{
		{"min(100%, 600px)", 800, 600},
		{"min(100%, 600px)", 300, 300},
		{"clamp(10%, 50px, 20%)", 1000, 100},
		{"calc(100% - min(20px, 5%))", 200, 190},
		{"round(down, 55%, 25px)", 100, 50},
		{"mod(100%, 30px)", 100, 10},
		{"calc(10px * sign(10% - 5px))", 100, 10},
		{"calc(10px * sign(10% - 5px))", 10, -10},
		{"hypot(30%, 40px)", 100, 50},
	} {
		c := parse(tc.src)
		if c == nil {
			t.Errorf("%s: invalid", tc.src)
			continue
		}
		got, ok := c.eval(func(v float64, u string) (float64, bool) {
			if u == "%" {
				return v * tc.base / 100, true
			}
			return 0, false
		})
		if !ok || got != tc.want {
			t.Errorf("%s with basis %v = %v (%v), want %v", tc.src, tc.base, got, ok, tc.want)
		}
	}
	for _, tc := range []struct{ src, kind string }{
		{"min(10%, 20px)", "length-percentage"},
		{"calc(1px + 1%)", "length-percentage"},
		{"min(1deg, 2turn)", "angle"},
		{"calc(10px / 2px)", "number"},
		{"calc(10% / 5%)", "number"},
		{"sign(10%)", "number"},
		{"atan2(1px, 2%)", "angle"},
		{"calc(1s + 10ms)", "time"},
		{"calc(10% * 2)", "percentage"},
	} {
		c := parse(tc.src)
		if c == nil {
			t.Errorf("%s: invalid", tc.src)
			continue
		}
		if k := c.kind(); k != tc.kind {
			t.Errorf("%s kind = %s, want %s", tc.src, k, tc.kind)
		}
	}
	for _, src := range []string{"calc(1px + 1)", "min(1px, 1s)", "sin(1px)", "pow(2px, 2)", "calc()", "min()", "calc(1px +2px)", "calc(1px * 1px)"} {
		if c := parse(src); c != nil && c.kind() != "invalid" {
			t.Errorf("%s: valid (%s), want invalid", src, c.kind())
		}
	}
}

func TestCSSComputedTimes(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!doctype html>
 <style>
 #outer {width:100px;container-type:inline-size}
 #target {font-size:16px; transition-property:opacity;
   animation-delay:calc(sign(2cqw - 10px) * 3s), -500ms;
   animation-duration:calc(sign(2cqw - 10px) * 3s), auto;
   transition-delay:calc(sign(1em - 20px) * 2s);
   transition-duration:calc(sign(1em - 20px) * 2s)}
 </style>
 <div id="outer"><div id="target"></div></div>`); err != nil {
		t.Fatal(err)
	}
	got := eval(t, p, `(() => {
   const s=getComputedStyle(target);
   const read=()=>[s.animationDelay,s.animationDuration,s.transitionDelay,s.transitionDuration].join("/");
   const before=read();
   outer.style.width="750px";
   target.style.fontSize="24px";
   const after=read();
   target.style.animationTimeline="scroll()";
   const timeline=s.animationDuration;
   return [before,after,timeline,CSS.supports("animation-duration","-1ms"),CSS.supports("transition-duration","auto")].join("|")
 })()`)
	if got != "-3s, -0.5s/0s, 0s/-2s/0s|3s, -0.5s/3s, 0s/2s/2s|3s, auto|false|false" {
		t.Fatal(got)
	}
}

func TestCSSTimeLimits(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!doctype html><div id="target" style="animation-delay:calc(-infinity * 1s),calc(infinity * 1s),calc(NaN * 1s)"></div>`); err != nil {
		t.Fatal(err)
	}
	want := cssNum(cssMaxSeconds) + "s"
	if got := eval(t, p, "getComputedStyle(target).animationDelay"); got != "-"+want+", "+want+", 0s" {
		t.Fatal(got)
	}
	if cssTimerDelay(math.Inf(1)) != math.MaxInt64 || cssTimerDelay(cssMaxSeconds*2000) != math.MaxInt64 || cssTimerDelay(1.5) != 1500*time.Microsecond || cssTimerDelay(math.NaN()) != 0 {
		t.Fatal("invalid delay for CSS animation timer")
	}
}
