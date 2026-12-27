package browser

import (
	"context"
	"slices"
	"testing"
	"time"
)

func BenchmarkCSSShorthand(b *testing.B) {
	for _, tc := range []struct {
		name, css string
		count     int
	}{
		{"Transition", "transition: opacity 150ms ease-in-out", 5},
		{"Transitions", "transition: transform .25s, opacity 150ms linear 30ms", 5},
		{"Animation", "animation: fadeIn 200ms ease-in both", 8},
		{"Animations", "animation: fadeIn 200ms ease-in both, MoveUp 1s cubic-bezier(.2,0,.1,1) infinite", 8},
		{"Border", "border:1px solid #333", 12},
		{"Layout", "padding: 2px 6px; margin: 0 auto; flex: 1 1 auto; border-radius: 5px", 15},
		{"Background", "background: #fff url(icon.svg) 0 50% / cover no-repeat", 8},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				block := cssParseInlineStyle(tc.css, false)
				if block == nil || len(block.longhands()) < tc.count {
					b.Fatalf("failed to expand %s (%d)", tc.css, len(block.longhands()))
				}
			}
		})
	}
}

func TestCSSShorthandValidation(t *testing.T) {
	for _, tc := range []struct{ input, prop, want string }{
		{"border: 2px solid red; border: 3px 4px", "border-top-width", "2px"},
		{"border: 0 SOLID currentColor; border-left: 2px dashed blue", "border-top-style", "solid"},
		{"border-radius: 4px 8px; border-radius: 12px /", "border-top-right-radius", "8px"},
		{"flex: 1 2 3px; flex: 1 2 3px 4px", "flex-basis", "3px"},
		{"border-left-color: blue !important; border: 2px solid red", "border-left-color", "blue"},
		{"background: red; background: url(icon.png) no-repeat", "background-repeat", "no-repeat"},
		{"font: 16px MiXeD", "font-family", "MiXeD"},
	} {
		block := cssParseInlineStyle(tc.input, false)
		if got := block.get(tc.prop); got != tc.want {
			t.Errorf("%s sets %s to %q, want %q", tc.input, tc.prop, got, tc.want)
		}
		for _, d := range block.decls {
			if cssShorthandFromTokens(d.name) {
				if _, ok := cssExpandWholeText(d.name, d.value); !ok {
					t.Errorf("%s normalized to invalid %s: %s", tc.input, d.name, d.value)
				}
			}
		}
	}
}

func TestCSSAnimationShorthands(t *testing.T) {
	block := cssParseInlineStyle("animation-timeline: scroll(); animation-range: entry exit; animation: ease Ease, glide 250ms -1s both; transition: opacity 150ms, --Tint 1s ease-in 50ms allow-discrete", false)
	for prop, want := range map[string]string{
		"animation-name": "Ease, glide", "animation-duration": "auto, 250ms", "animation-delay": "0s, -1s",
		"animation-timeline": "auto", "animation-range": "normal",
		"transition": "opacity 150ms, --Tint 1s ease-in 50ms allow-discrete", "transition-property": "opacity, --Tint",
		"transition-behavior": "normal, allow-discrete",
	} {
		if got := block.get(prop); got != want {
			t.Errorf("%s = %q, want %q", prop, got, want)
		}
	}
	for _, tc := range []struct{ prop, value string }{
		{"transition", "none, opacity"}, {"transition", "1s 2s 3s"}, {"transition", "opacity ease-in width"},
		{"animation", "go 2 3"}, {"animation", "slide -1s -2s"}, {"animation", "Ease steps(2) slide"}, {"animation", "fade, "},
	} {
		if cssBlockSet(block, tc.prop, cssParseComponents(tc.value), false, false) {
			t.Errorf("accepted %s: %s", tc.prop, tc.value)
		}
	}
	for _, prop := range []string{"transition", "animation"} {
		val := block.get(prop)
		b := cssParseInlineStyle(prop+": "+val, false)
		for _, long := range cssBlockExpansion(prop) {
			if got, want := b.get(long), block.get(long); got != want {
				t.Errorf("%s: %s round trip changed %s from %q to %q", prop, val, long, want, got)
			}
		}
	}
	block.remove("animation-delay")
	if block.get("animation") != "" || block.get("animation-name") != "Ease, glide" {
		t.Fatal("removing one longhand changed its siblings")
	}
	block.remove("transition")
	if block.get("transition-property") != "" {
		t.Fatal("removing the shorthand left a property")
	}
}

func TestCSSAnimationSubstitution(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!doctype html><div id="target" style="--spec: 3s linear Name; animation: var(--spec); transition: color var(--duration, 500ms)"></div>`); err != nil {
		t.Fatal(err)
	}
	got := eval(t, p, `(()=>{
 const s=target.style, c=getComputedStyle(target);
 const out=[s.animation, s.animationName, c.animationName, c.animationDuration, c.transitionDuration];
 s.setProperty("--spec", "2s steps(4) Updated");
 s.setProperty("--duration", "2s");
 s.animationDelay="1s";
 out.push(c.animationName,c.animationDuration,c.animationDelay,c.transitionDuration);
 return out.join("|");
 })()`)
	if got != "var(--spec)||Name|3s|0.5s|Updated|2s|1s|2s" {
		t.Fatal(got)
	}
}

func TestCSSAnimationNames(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!doctype html><style>
 @keyframes "A, B" {from{opacity:.3} to{opacity:.8}}
 @keyframes "none" {from{color:red} to{color:blue}}
 #target {animation: "A, B" 10s paused both, "none" 20s paused both}
 </style><div id=target></div>`); err != nil {
		t.Fatal(err)
	}
	got := eval(t, p, `(()=>{
 const s=target.style,c=getComputedStyle(target),out=[c.animationName,c.opacity];
 out.push(...target.getAnimations().map(a=>a.animationName));
 s.animationName="First, Second"; s.animationName="first, initial";
 s.transitionProperty="opacity, --Tint"; s.transitionProperty="top, none";
 out.push(s.animationName,s.transitionProperty);
 return out.join("|");
 })()`)
	if got != `A\,\ B, "none"|0.3|A, B|none|First, Second|opacity, --Tint` {
		t.Fatal(got)
	}
}

func TestCSSAnimationNumericFunctions(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!doctype html><div id="target" style="font-size:10px; animation-iteration-count:calc(5 + 2 * sign(1em - 20px)); animation-timing-function:steps(sibling-index(),jump-none),steps(calc(4 * sign(1em - 20px)),start); transition-property:opacity"></div>`); err != nil {
		t.Fatal(err)
	}
	got := eval(t, p, `(()=>{
 const s=target.style,c=getComputedStyle(target);
 const read=()=>c.animationIterationCount+":"+c.animationTimingFunction;
 const a=read();s.fontSize="30px";
 target.before(document.createElement("span"),document.createElement("span"));
 const b=read();
 s.transitionTimingFunction="step-end, steps(3, end)";
 s.transitionTimingFunction="steps(1, jump-none)";
 s.animationIterationCount="2, infinite";
 s.animationIterationCount="2, -1";
 return [a,b,s.transitionTimingFunction,s.animationIterationCount].join("|")
 })()`)
	if got != "3:steps(2, jump-none), steps(1, start)|7:steps(3, jump-none), steps(4, start)|steps(1), steps(3)|2, infinite" {
		t.Fatal(got)
	}
}

func TestCSSAnimationRanges(t *testing.T) {
	b := cssParseInlineStyle("animation-range: entry 0% exit 0%, cover 0% cover 100%, normal exit 0px", false)
	const want = "entry exit 0%, cover, normal exit 0px"
	if got := b.get("animation-range"); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if !cssBlockSet(b, "animation-range", cssParseComponents(want), false, false) || b.get("animation-range-end") != "exit 0%, cover, exit 0px" {
		t.Fatal("lost end offset on round trip")
	}
	if cssBlockSet(b, "animation-range-start", cssParseComponents("normal 10px"), false, false) {
		t.Fatal("accepted extra offset")
	}
}

func TestCSSAnimationRules(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!doctype html><style id=sheet>
 @starting-style div {color:blue}
 @keyframes "" {from{color:red}}
 @keyframes motion {from{ animation-timing-function:linear; animation-duration:1s; animation: other 2s;
 animation-composition:add; background:red !important; margin-top:5px;}}
 </style>`); err != nil {
		t.Fatal(err)
	}
	got := eval(t, p, `(()=>{
 const rules=sheet.sheet.cssRules, s=rules[0].cssRules[0].style;
 s.animationName="other";
 return [rules.length,s.length,s.animationTimingFunction,s.animationComposition,s.marginTop,s.animationName].join("|")
 })()`)
	if got != "1|3|linear|add|5px|" {
		t.Fatal(got)
	}
}
func TestCSSLinearEasingPoints(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  [][2]float64
	}{
		{"linear(1,2,3,4,5)", [][2]float64{{0, 1}, {.25, 2}, {.5, 3}, {.75, 4}, {1, 5}}},
		{"linear(-25% 0, 1 25% 50%, 2 0%, 3, 4)", [][2]float64{{-.25, 0}, {.25, 1}, {.5, 1}, {.5, 2}, {.75, 3}, {1, 4}}},
		{"linear(0 175%, 1, 2)", [][2]float64{{1.75, 0}, {1.75, 1}, {1.75, 2}}},
		{"linear(0 calc(5% + 20%), calc(2 / 4) 75%)", [][2]float64{{.25, 0}, {.75, .5}}},
	} {
		e, ok := cssParseEasing(tc.input)
		if !ok || !slices.Equal(e.pts, tc.want) {
			t.Errorf("%s = %+v (ok=%t), want %v", tc.input, e, ok, tc.want)
		}
	}
	for _, invalid := range []string{"linear(1 10% 60%)", "linear(0% 1 50%, 2)", "linear(1 10px, 0)", "cubic-bezier(2, 0, 0, 1)", "steps(1, jump-none)", "steps(3.5)"} {
		if _, ok := cssParseEasing(invalid); ok {
			t.Errorf("accepted %s", invalid)
		}
	}
}

func TestCSSAnimationComputedEasing(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><div id=x style="font-size:12px;transition-property:opacity;animation-timing-function:cubic-bezier(calc(-1),sign(1em - 20px),calc(2),0),linear(0,25% 1,0)"></div>`); err != nil {
		t.Fatal(err)
	}
	got := eval(t, p, `(()=>{
 const c=getComputedStyle(x), first=c.animationTimingFunction;
 x.style.fontSize='24px';
 return first+'|'+c.animationTimingFunction;
 })()`)
	const stops = ", linear(0 0%, 1 25%, 0 100%)"
	if got != "cubic-bezier(0, -1, 1, 0)"+stops+"|cubic-bezier(0, 1, 1, 0)"+stops {
		t.Fatal(got)
	}
}

func TestCSSTransitionInitialTime(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!doctype html><body>`); err != nil {
		t.Fatal(err)
	}
	got := eval(t, p, `(()=>{
 const divs=Array.from({length:12},(_,i)=>{
  const d=document.createElement("div");
  d.style.cssText="margin-left:10px;transition:margin-left 100s linear "+(i+1)+"00s";
  document.body.appendChild(d);return d;
 });
 for(const d of divs)getComputedStyle(d).marginLeft;
 for(const d of divs)d.style.marginLeft="15px";
 return divs.every(d=>Object.is(d.getAnimations()[0].currentTime,0))+"";
 })()`)
	if got != "true" {
		t.Fatal(got)
	}
}
