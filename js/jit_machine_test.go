//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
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
