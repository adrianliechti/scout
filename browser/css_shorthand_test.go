package browser

import (
	"context"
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
