//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"math"
	"math/rand/v2"
	"testing"
	"unsafe"

	"github.com/adrianliechti/scout/js/internal/codemem"
	"github.com/adrianliechti/scout/js/internal/fdlibm"
	"github.com/adrianliechti/scout/js/internal/masm"
)

// callStub returns what calls a stub that computes a number.
func callStub(t testing.TB, stub uintptr) func(x float64) (y float64, ok bool) {
	a := &masm.Asm{}
	a.Enter(offJitLR)
	a.LdF(masm.F0, masm.State, offJitX)
	a.CallAbs(stub)
	a.StF(masm.State, offJitX, masm.F0)
	a.St32(masm.State, offJitMath, masm.T0)
	a.Leave(offJitLR)
	code, err := a.Finish()
	if err != nil {
		t.Fatal(err)
	}
	at, _ := codemem.Alloc(code)
	if at == 0 {
		t.Skip("no memory for code")
	}
	r := New()
	return func(x float64) (float64, bool) {
		r.jit.x = x
		masm.Call(unsafe.Pointer(r), at)
		return r.jit.x, r.jit.math == 0
	}
}

// TestTrigStubs compares the compiled functions with those of package fdlibm,
// bit by bit.
func TestTrigStubs(t *testing.T) {
	if !initJITStubs() {
		t.Skip("nothing is compiled here")
	}
	for _, f := range []struct {
		name string
		stub uintptr
		want func(float64) float64
	}{{"sin", jitStubs.sin, fdlibm.Sin}, {"cos", jitStubs.cos, fdlibm.Cos}} {
		call := callStub(t, f.stub)
		check := func(x float64) (ok bool) {
			got, ok := call(x)
			if want := f.want(x); ok && math.Float64bits(got) != math.Float64bits(want) {
				t.Fatalf("%s(%v, %#x) = %v, want %v", f.name, x, math.Float64bits(x), got, want)
			}
			return ok
		}
		// what branches compare with, and where quadrants begin
		var edges []float64
		for _, hi := range []uint64{0, 1, 0x3e400000, 0x3fd33333, 0x3fd33334, 0x3fe90000, 0x3fe90001, 0x3fe921fb, 0x3fe921fc, 0x4002d97c, 0x413921fb, 0x413921fc, 0x7fefffff, 0x7ff00000, 0x7ff80000} {
			edges = append(edges, math.Float64frombits(hi<<32), math.Float64frombits(hi<<32|0xffffffff))
		}
		for n := 1; n < 1<<20; n += 1 + n/40 {
			edges = append(edges, float64(n)*math.Pi/4)
		}
		for _, x := range edges {
			for d := range 9 {
				y := math.Float64frombits(math.Float64bits(x) + uint64(d) - 4)
				check(y)
				check(-y)
			}
		}
		// Go is for few numbers other than large ones.
		for _, most := range []float64{0.7, 3, 50, 1000, 800000} {
			const n = 200000
			left := 0
			for range n {
				if !check((rand.Float64()*2 - 1) * most) {
					left++
				}
			}
			if left > n/500 {
				t.Errorf("%s of numbers up to %v: %d of %d left to Go", f.name, most, left, n)
			}
		}
		for range 200000 {
			check(math.Float64frombits(rand.Uint64()))
		}
	}
}

func BenchmarkSin(b *testing.B) {
	if !initJITStubs() {
		b.Skip("nothing is compiled here")
	}
	r := New()
	for _, loop := range []struct{ name, src string }{
		{"sin", "Math.sin(i * 0.37)"}, {"mod", "(i * 0.37) % 6.283185307179586"},
	} {
		b.Run(loop.name, func(b *testing.B) {
			f, err := r.RunScript("bench.js", "(function (n) { let s = 0; for (let i = 0; i < n; i++) s += "+loop.src+"; return s })")
			if err != nil {
				b.Fatal(err)
			}
			fn := f.obj()
			for b.Loop() {
				if _, err := fn.Call(Undefined, Number(1000)); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
