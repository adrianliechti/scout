package browser

import "testing"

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
