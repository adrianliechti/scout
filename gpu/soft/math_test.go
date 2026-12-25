package soft

import (
	"math"
	"testing"
)

// The fast functions stay close to package math's.
func TestMath(t *testing.T) {
	check := func(name string, x, got float32, want, abs float64) {
		t.Helper()
		w := float32(want)
		if got == w || got != got && w != w {
			return
		}
		if d := math.Abs(float64(got) - want); d > abs && d > 4e-7*math.Abs(want) {
			t.Fatalf("%s(%g) = %g, want %g", name, x, got, w)
		}
	}
	for i := range 400000 {
		x := (float32(i) - 200000) * 0.00093
		check("sin", x, sin(x), math.Sin(float64(x)), 3e-7)
		check("cos", x, cos(x), math.Cos(float64(x)), 3e-7)
		if x > -125 && x < 127 {
			check("exp2", x, exp2(x), math.Exp2(float64(x)), 0)
		}
		p := float32(i)*0.0137 + 1e-6
		check("log2", p, log2(p), math.Log2(float64(p)), 3e-7)
		check("log2", 1/p, log2(1/p), math.Log2(float64(1/p)), 3e-7)
	}
	inf := float32(math.Inf(1))
	for _, c := range []struct{ got, want float32 }{
		{exp2(200), inf}, {exp2(-200), 0}, {exp2(-inf), 0}, {log2(0), -inf}, {log2(inf), inf}, {pow(0, 2), 0}, {pow(3, 0), 1}, {exp2(127.75), float32(math.Exp2(127.75))},
	} {
		if c.got != c.want && math.Abs(float64(c.got/c.want-1)) > 1e-6 {
			t.Errorf("got %g, want %g", c.got, c.want)
		}
	}
	if v := pow(-1, 2); v == v {
		t.Errorf("pow(-1, 2) = %g", v)
	}
	for x := float32(0.01); x < 4; x += 0.013 {
		if g, w := pow(x, 2.2), math.Pow(float64(x), 2.2); math.Abs(float64(g)/w-1) > 1e-6 {
			t.Errorf("pow(%g, 2.2) = %g, want %g", x, g, w)
		}
	}
}
