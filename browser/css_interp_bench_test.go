package browser

import (
	"strconv"
	"strings"
	"testing"
)

func BenchmarkCSSLinearEasing(b *testing.B) {
	for _, n := range []int{2, 16, 128} {
		args := make([]string, n)
		for i := range args {
			args[i] = strconv.Itoa(i) + " " + strconv.Itoa(i*100/(n-1)) + "%"
		}
		s := "linear(" + strings.Join(args, ", ") + ")"
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				e := cssParseCurve(s)
				if e == nil || len(e.pts) != n {
					b.Fatal("invalid easing")
				}
			}
		})
	}
}

func BenchmarkCSSRepeatedEasing(b *testing.B) {
	for _, s := range []string{"ease", "cubic-bezier(0.4, 0, 0.2, 1)", "steps(4, start)", "linear(0, 0.5 25% 75%, 1)"} {
		b.Run(s, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, ok := cssParseEasing(s); !ok {
					b.Fatal(s)
				}
			}
		})
	}
}
