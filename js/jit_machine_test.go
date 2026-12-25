//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"errors"
	"runtime"
	"runtime/debug"
	"testing"
	"unsafe"

	"github.com/adrianliechti/scout/js/internal/codemem"
	"github.com/adrianliechti/scout/js/internal/masm"
)

// TestMachineCode checks that compiled code calls a function with machine code
// itself, whatever else there is for calls of builtin functions.
func TestMachineCode(t *testing.T) {
	if jitOff {
		t.Skip("nothing is compiled")
	}
	// (the code has to be there soon, and calls go to Go while the collector runs)
	aside, percent := jitAside, debug.SetGCPercent(-1)
	defer func() { jitAside = aside; debug.SetGCPercent(percent) }()
	jitAside = false
	runtime.GC()
	r := New()
	// The function returns its argument, which is where the result has to be.
	a := &masm.Asm{}
	a.MovImm(masm.T0, 0)
	a.Ret()
	code, err := a.Finish()
	if err != nil {
		t.Fatal(err)
	}
	at, _ := codemem.Alloc(code)
	calls, args := 0, new(uint64)
	top := uint64(uintptr(unsafe.Pointer(args)))
	f := r.Realm().NewFunction("same", 1, func(c *Call) (Value, error) {
		calls++
		return c.Arg(0), nil
	})
	f.SetMachineCode(&MachineFunc{Params: []MachineType{MachineFloat64}, Result: MachineFloat64, Args: &top, Code: at})
	r.Global().Set("same", f.Value())
	v, err := r.RunScript("", `(function () {
		let sum = 0;
		for (let i = 0; i < 100000; i++) sum += same(i + 0.5);
		return sum;
	})()`)
	if err != nil || v.Float() != 5e9 {
		t.Fatalf("got %v, %v", v, err)
	}
	runtime.KeepAlive(args)
	if calls > 10000 {
		t.Errorf("Go was called %d times of 100000", calls)
	}
}

// A machine function may need Go to finish a call, e.g. a WebAssembly
// trap. A spread call puts its expanded arguments above the operands of
// the bytecode instruction. Also try those calls from a getter and setter.
func TestMachineCodeFinish(t *testing.T) {
	if jitOff {
		t.Skip("nothing is compiled")
	}
	compileAtOnce(t)
	percent := debug.SetGCPercent(-1)
	defer debug.SetGCPercent(percent)
	runtime.GC()
	a := &masm.Asm{}
	a.MovImm(masm.T0, 1) // leave for Finish
	a.Ret()
	code, err := a.Finish()
	if err != nil {
		t.Fatal(err)
	}
	at, _ := codemem.Alloc(code)
	if at == 0 {
		t.Skip("machine code unavailable")
	}
	args := new(uint64)
	top := uint64(uintptr(unsafe.Pointer(args)))
	defer runtime.KeepAlive(args)

	for _, tc := range []struct {
		name, expr string
		want       float64
	}{
		{"call", "o.f(1, 2, 3)", 123},
		{"spread", "o.f(...values)", 123},
		{"prefix", "o.f(1, ...tail)", 123},
		{"empty", "o.f(...none)", 0},
		{"get", "o.x", 123},
		{"set", "(o.x = 7)", 7},
		{"throw", "o.f(...fail)", 42},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := New()
			finishes, called := 0, 0
			perform := func(c *Call) (Value, error) {
				if !c.This().IsObject() {
					return Undefined, errors.New("lost receiver")
				}
				called++
				n := 0.0
				for _, arg := range c.Args() {
					n = 10*n + arg.Float()
				}
				if n < 0 {
					return Undefined, errors.New("negative")
				}
				return Number(n), nil
			}
			f := r.Realm().NewFunction("f", 0, perform)
			f.SetMachineCode(&MachineFunc{Result: MachineFloat64, Args: &top, Code: at, Finish: func(c *Call) (Value, error) {
				finishes++
				return perform(c)
			}})
			r.Global().Set("f", f.Value())
			v, err := r.RunScript("finish.js", `(function () {
				const o = {f}, values = [1, 2, 3], tail = [2, 3], none = [], fail = [-1];
				Object.defineProperty(o, "x", {
					get() { return this.f(...values) },
					set(v) { this.f(v, ...none) }
				});
				let n = 0;
				for (let i = 0; i < 2000; i++) {
					try { n += 1 + (`+tc.expr+`); }
					catch (e) {
						if (!String(e).includes("negative")) throw e;
						n += 43;
					}
				}
				return n;
			})()`)
			if err != nil || v.Float() != 2000*(tc.want+1) || called != 2000 {
				t.Fatalf("got %v (%v) in %d calls", v, err, called)
			}
			if finishes == 0 {
				t.Error("machine code never left for Finish")
			}
		})
	}
}
