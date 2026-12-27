package browser

import (
	"strings"
	"testing"
)

func TestCSSOwnedLargeFunction(t *testing.T) {
	s := "linear(" + strings.Repeat("1 40%, ", 192) + "0)"
	vals := cssParseOwned(s)
	if len(vals) != 1 || !vals[0].fn || len(vals[0].children) < 500 {
		t.Fatal("lost values in long function")
	}
	if cap(vals) > 4 {
		t.Fatalf("one value retained space for %d top-level values", cap(vals))
	}
	for range 3 {
		cssParseOwned(strings.Repeat("red solid ", 512))
		cssParseOwned(s)
	}
	if got := cssSerializeValues(vals); got != s {
		t.Fatal("parsing another declaration changed an owned function")
	}
}

func BenchmarkCSSOwned(b *testing.B) {
	for _, tc := range []struct{ name, text string }{
		{"Tiny", "rgb(0, 1, 2)"},
		{"Gradient", "linear-gradient(" + strings.Repeat("red 40%, ", 48) + "blue)"},
		{"Curve", "linear(" + strings.Repeat("1 40%, ", 128) + "0)"},
		{"Keys", strings.Repeat("10px 20px 30px ", 128)},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if len(cssParseOwned(tc.text)) == 0 {
					b.Fatal("empty")
				}
			}
		})
	}
}

func TestCSSSplitSequence(t *testing.T) {
	for _, tc := range []struct {
		text string
		sep  cssTT
		want string
	}{
		{"", tkComma, "[]"}, {"", tkWhitespace, ""},
		{",a,,f(1, 2),", tkComma, "[][a][][f(1, 2)][]"},
		{"  red   f(1, 2)  blue  ", tkWhitespace, "[red][f(1, 2)][blue]"},
	} {
		var got string
		n := 0
		for i, p := range cssSplitSeq(cssParseComponents(tc.text), tc.sep) {
			if i != n || cap(p) != len(p) {
				t.Fatalf("part %d of %q", i, tc.text)
			}
			got += "[" + cssSerializeValues(p) + "]"
			n++
		}
		if got != tc.want {
			t.Errorf("got %q, want %q for %q", got, tc.want, tc.text)
		}
	}
}
