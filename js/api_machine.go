package js

import "unsafe"

// MachineType is the type of an argument or the result of a MachineFunc.
type MachineType uint8

const (
	MachineNone MachineType = iota // no result: undefined
	MachineInt32
	MachineFloat32
	MachineFloat64
)

// A MachineFunc is machine code that does what a host function does, for
// arguments that are numbers. Compiled JavaScript calls it without leaving
// for Go, which takes a small fraction of the time.
//
// The arguments, converted, are in eight bytes each at the address that Args
// points to; if that is 0 the host function is called. Code is called with
// Data in RAX (X0). It keeps RBX, RBP and R12 to R15 (X19 to X22, X28 and
// X29), may use 256 bytes of the stack, and returns 0 in RAX if it is done:
// the result is then where the first argument was. Otherwise Finish is
// called, as the host function would be, to do the rest.
type MachineFunc struct {
	Params []MachineType
	Result MachineType
	Args   *uint64
	Code   uintptr
	Data   unsafe.Pointer
	Finish Func
}

type machineFunc struct {
	MachineFunc
	entry uintptr // the code for the signature
}

// SetMachineCode lets compiled code use m for f, which NewFunction made.
func (f *Object) SetMachineCode(m *MachineFunc) {
	nf, ok := f.internal().(*nativeFunc)
	if !ok || nf.host == nil || Trace != nil {
		return
	}
	if entry := machineEntry(m); entry != 0 {
		nf.machine, nf.direct = &machineFunc{*m, entry}, false
	}
}
