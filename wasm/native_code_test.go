//go:build (amd64 || arm64) && (linux || darwin || windows)

package wasm

import (
	"sync"
	"testing"
)

// hopModule makes a module of n functions f(k): of x and y, y if x is 0, or
// else what function (7k+1) % n makes of x-1 and y*3+k.
func hopModule(n int) []byte {
	var bodies [][]byte
	for k := range n {
		bodies = append(bodies, []byte{0,
			0x20, 0, 0x45, 0x04, 0x40, 0x20, 1, 0x0f, 0x0b, // if (!x) return y
			0x20, 0, 0x41, 1, 0x6b, 0x20, 1, 0x41, 3, 0x6c, 0x41, byte(k), 0x6a, 0x10, byte((7*k + 1) % n), // call
			0x41, 1, 0x77, 0x41, 1, 0x78, 0x0b}) // rotated to the left and back, so that it is no tail call
	}
	return pageModule(bodies...)
}

func hop(n, k int, x, y uint32) uint32 {
	for ; x > 0; x-- {
		y = y*3 + uint32(k)
		k = (7*k + 1) % n
	}
	return y
}

// TestNativeRegions compiles functions that call each other to regions that
// each have room for one or two of them.
func TestNativeRegions(t *testing.T) {
	const n = 26
	m, err := Compile(hopModule(n))
	if err != nil {
		t.Fatal(err)
	}
	if m.nc == nil {
		t.Skip("interpreted")
	}
	in, err := m.Instantiate(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	th := NewThread()
	for x := range uint32(40) {
		for k := range n {
			r := m.nc.regions[len(m.nc.regions)-1]
			r.used = max(r.used, len(r.code)-400)
			got, err := th.Call(in.funcs[k], uint64(x), 5)
			if want := hop(n, k, x, 5); err != nil || uint32(got[0]) != want {
				t.Fatalf("function %d of %d = %v, %v, want %d", k, x, got, err, want)
			}
		}
	}
	if len(m.nc.regions) < 3 {
		t.Errorf("%d regions", len(m.nc.regions))
	}
}

// TestNativeThreads has threads that call the functions of a module for the
// first time at once.
func TestNativeThreads(t *testing.T) {
	const n = 26
	for range 20 {
		m, err := Compile(hopModule(n))
		if err != nil {
			t.Fatal(err)
		}
		shared, err := m.Instantiate(nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for w := range 6 {
			wg.Go(func() {
				in := shared
				if w%2 == 0 {
					var err error
					if in, err = m.Instantiate(nil, nil); err != nil {
						t.Error(err)
						return
					}
				}
				th := NewThread()
				for k := range n {
					got, err := th.Call(in.funcs[(k*5+w)%n], 30, uint64(k))
					if want := hop(n, (k*5+w)%n, 30, uint32(k)); err != nil || uint32(got[0]) != want {
						t.Errorf("function %d = %v, %v, want %d", (k*5+w)%n, got, err, want)
					}
				}
			})
		}
		wg.Wait()
	}
}
