//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"fmt"
	"runtime"
	"sync"
	"testing"
	"weak"
)

// TestSharedOptimizedCode has runtimes come and go that run the same scripts,
// each of which optimizes their functions for itself: calls from the others
// have to get past that code, also when it is freed.
func TestSharedOptimizedCode(t *testing.T) {
	script, err := Compile("shared.js", `
function add(o, i) { return o.a + i; }
function sum(o, n) { let s = 0; for (let i = 0; i < n; i++) s = (s + add(o, i)) | 0; return s; }
function shape(k) { const o = {}; o['x' + k % 5] = 1; o.a = k; return o; }
let r = 0;
for (let k = 0, rounds = this.rounds; k < rounds; k++) r = (r + sum(shape(k >> 6), 40) + [k].map((x) => sum({ a: x }, 3))[0]) | 0;
r;`)
	if err != nil {
		t.Fatal(err)
	}
	run := func(rounds int) float64 {
		r := New()
		if _, err := r.RunScript("rounds.js", fmt.Sprintf("this.rounds = %d", rounds)); err != nil {
			t.Error(err)
		}
		v, err := r.RunCompiled(script)
		if err != nil {
			t.Error(err)
			return 0
		}
		return v.Float()
	}
	want := map[int]float64{100: run(100), 3000: run(3000)}
	n := 40
	if testing.Short() {
		n = 10
	}
	var wg sync.WaitGroup
	for g := range 4 {
		wg.Go(func() {
			for i := range n {
				rounds := 3000
				if (g+i)%3 == 0 {
					rounds = 100
				}
				if got := run(rounds); got != want[rounds] {
					t.Errorf("%v, not %v", got, want[rounds])
				}
				if g == 0 {
					runtime.GC()
				}
			}
		})
	}
	wg.Wait()
}

// TestOptimizedCodeFreed checks that code goes when it was replaced, and with
// the page that it is of.
func TestOptimizedCodeFreed(t *testing.T) {
	if optOff {
		t.Skip()
	}
	r := New()
	live := func() (n int) {
		for range 3 {
			runtime.GC()
		}
		r.installOptimized()
		for _, c := range r.optim.codes {
			if c.Value() != nil {
				n++
			}
		}
		return n
	}
	re := r.NewRealm()
	page := weak.Make(re)
	if _, err := re.RunScript("a.js", `
function sum(o, n) { let s = 0; for (let i = 0; i < n; i++) s = (s + o.a) | 0; return s; }
var big = { a: 1 };
for (let k = 0; k < 40; k++) { const o = {}; o['x' + k] = 1; o.a = k; for (let i = 0; i < 2000; i++) sum(o, 20) + sum(big, 3); }`); err != nil {
		t.Fatal(err)
	}
	if all, n := len(r.optim.codes), live(); all < 3 || n > 3 {
		t.Errorf("%d of %d pieces of code are left", n, all)
	}
	re = nil
	if err := r.RunJobs(); err != nil { // (clears the stacks)
		t.Fatal(err)
	}
	if n := live(); n > 0 || page.Value() != nil {
		t.Errorf("%d pieces of code are left of a page that is gone, or it is: %v", n, page.Value() != nil)
	}
}
