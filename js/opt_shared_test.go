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
	if optOff || jitOff {
		t.Skip("nothing is optimized here")
	}
	aside := jitAside
	defer func() { jitAside = aside }()
	jitAside = false // (how much code there is would depend on the time)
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

// TestOptimizedAfterBase checks that no function is optimized before there is
// other code of it, for calls that the optimized code is not for.
func TestOptimizedAfterBase(t *testing.T) {
	calls, loops, aside := jitCalls, jitLoops, jitAside
	defer func() { jitCalls, jitLoops, jitAside = calls, loops, aside }()
	jitCalls, jitLoops, jitAside = 1<<30, 1, false
	script, err := Compile("a.js", `
let made = 0; function add(o, i) { o.n = o['n'] + i; if (i % 50 === 0) made += [i].length; return o.n; }
let s = 0; for (let k = 0; k < 100; k++) { const o = { n: 0 }; for (let i = 0; i < 4000; i++) s = (s + add(o, i)) % 1000003; }
s + made;`)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		v, err := New().RunCompiled(script)
		if err != nil {
			t.Fatal(err)
		}
		s := 0
		for range 100 {
			n := 0
			for i := range 4000 {
				n += i
				s = (s + n) % 1000003
			}
		}
		if want := float64(s + 8000); v.Float() != want {
			t.Errorf("%v, not %v", v.Float(), want)
		}
	}
}

// Host callbacks don't go through the JIT's call stub. Each runtime still
// needs to collect feedback from the start and to use its own compilation.
func TestOptimizedHostCalls(t *testing.T) {
	if optOff || jitOff {
		t.Skip("optimization disabled")
	}
	aside := jitAside
	defer func() { jitAside = aside }()
	jitAside = false
	script, err := Compile("host.js", `
		function callback(x) {
			let sum = x + bias;
			for (let i=0; i<1000; i++) sum += i;
			return sum;
		}
		callback`)
	if err != nil {
		t.Fatal(err)
	}
	var funcs []*Object
	for bias := 1; bias <= 2; bias++ {
		r := New()
		if _, err := r.RunScript("setup.js", fmt.Sprintf("const bias = %d;", bias)); err != nil {
			t.Fatal(err)
		}
		v, err := r.RunCompiled(script)
		if err != nil {
			t.Fatal(err)
		}
		funcs = append(funcs, v.Object())
	}
	for n := 0; n < 180; n++ {
		for j, fn := range funcs {
			v, err := fn.Call(Undefined, Int(int64(n)))
			if err != nil || v.Float() != float64(499500+n+j+1) {
				t.Fatalf("call %d, instance %d: %v, %v", n, j, v, err)
			}
		}
	}
	for _, f := range funcs {
		x := f.closure().inst.opt
		if x == nil || x.codes[0] == nil {
			t.Fatalf("host calls did not reach full-function compilation: %+v", x)
		}
	}
	if funcs[0].closure().inst.opt.codes[0] == funcs[1].closure().inst.opt.codes[0] {
		t.Fatal("shared optimized instance")
	}
}
