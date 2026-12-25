package js

import (
	"math"
	"math/rand"
	"testing"
	"time"
)

// The parts of a date are those that Go finds, from the first to the last
// that a Date can have.
func TestCivil(t *testing.T) {
	check := func(ms float64) {
		y, m, d := civil(ms)
		u := time.UnixMilli(int64(ms)).UTC()
		if int(y) != u.Year() || int(m) != int(u.Month())-1 || int(d) != u.Day() {
			t.Fatalf("civil(%v) = %v %v %v, not %v", ms, y, m, d, u)
		}
	}
	for day := -200 * 366.0; day < 200*366; day++ {
		check(day * msPerDay)
		check(day*msPerDay - 1)
	}
	rnd := rand.New(rand.NewSource(1))
	for range 200000 {
		check(math.Floor((rnd.Float64()*2 - 1) * maxTimeMs))
	}
	check(maxTimeMs)
	check(-maxTimeMs)
}

// ToInt32 is the integer modulo 2^32, whatever the size of the number.
func TestToInt32OfAny(t *testing.T) {
	slow := func(f float64) int32 {
		if f != f || math.IsInf(f, 0) {
			return 0
		}
		m := math.Mod(math.Trunc(f), 1<<32)
		if m < 0 {
			m += 1 << 32
		}
		return int32(uint32(m))
	}
	rnd := rand.New(rand.NewSource(1))
	for i := range 500000 {
		f := math.Float64frombits(rnd.Uint64())
		if i%2 == 0 { // around where the low bits are gone
			f = math.Ldexp(rnd.Float64()*2-1, rnd.Intn(100))
		}
		if got, want := toInt32f(f), slow(f); got != want {
			t.Fatalf("toInt32f(%v) = %d, want %d", f, got, want)
		}
	}
}

// Compiled code does the same.
func TestCompiledToInt32OfAny(t *testing.T) {
	r := New()
	f, err := r.RunScript("f.js", "(function f(x) { return x | 0 })")
	if err != nil {
		t.Fatal(err)
	}
	call := func(x float64) int32 {
		v, err := r.Call(f, Undefined, Number(x))
		if err != nil {
			t.Fatal(err)
		}
		return int32(v.Float())
	}
	rnd := rand.New(rand.NewSource(2))
	for i := range 100000 {
		x := math.Float64frombits(rnd.Uint64())
		if i%2 == 0 {
			x = math.Ldexp(rnd.Float64()*2-1, rnd.Intn(100))
		}
		if x != x {
			x = math.Inf(1 - i%4)
		}
		if got, want := call(x), toInt32f(x); got != want {
			t.Fatalf("%v | 0 = %d, want %d", x, got, want)
		}
	}
	if got := call(math.NaN()); got != 0 {
		t.Fatalf("NaN | 0 = %d", got)
	}
}

func TestLegacyDateParsing(t *testing.T) {
	for _, s := range []string{"1997-3-8T11:19:20", "1997-03-8t11:19", "+001997-3-08T11:19", "1997-03-08T1:19", "1997-3-8 1 11:19:20"} {
		if got := parseDate(time.UTC, s); !math.IsNaN(got) {
			t.Errorf("parseDate(%q) = %v, wanted NaN", s, got)
		}
	}
	want := float64(time.Date(1997, 3, 8, 11, 19, 20, 0, time.UTC).UnixMilli())
	for _, s := range []string{"1997-03-08T11:19:20", "1997-3-8 11:19:20", "Sat, 08 MaR 1997 11:19:20 GMT", "8\u00a0March\u202f1997 6:19:20 am Est", "sATURDAY March 08 1997 12:19:20 GMT+0100 (Zürich)"} {
		if got := parseDate(time.UTC, s); got != want {
			t.Errorf("parseDate(%q) = %v, want %v", s, got, want)
		}
	}
}
