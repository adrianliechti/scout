package js

import (
	"math"
	"math/rand/v2"
	"testing"
)

// TestMod compares % with math.Mod, which subtracts bit by bit.
func TestMod(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 2))
	number := func() float64 {
		switch rnd.IntN(6) {
		case 0:
			return math.Float64frombits(rnd.Uint64())
		case 1:
			return float64(rnd.IntN(100)) / float64(1+rnd.IntN(16))
		case 2:
			return math.Ldexp(rnd.Float64(), rnd.IntN(120)-60)
		case 3:
			return math.Float64frombits(rnd.Uint64() >> (10 + rnd.IntN(50))) // tiny
		case 4:
			return math.Pi * float64(1+rnd.IntN(1000))
		}
		return -rnd.Float64() * 1000
	}
	check := func(x, y float64) {
		got, want := jsMod(x, y), math.Mod(x, y)
		if math.Float64bits(got) != math.Float64bits(want) && !(got != got && want != want) {
			t.Fatalf("%v %% %v = %v, want %v", x, y, got, want)
		}
	}
	for range 100_000 {
		x, y := number(), number()
		check(x, y)
		// near a multiple, where the quotient gets rounded
		m := float64(float64(rnd.Uint64()>>(11+rnd.IntN(53))) * y)
		check(m, y)
		check(math.Nextafter(m, math.Inf(1)), y)
		check(math.Nextafter(m, 0), y)
	}
}
