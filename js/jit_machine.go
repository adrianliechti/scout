//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"runtime"
	"sync"
	"unsafe"

	"github.com/adrianliechti/scout/js/internal/codemem"
	"github.com/adrianliechti/scout/js/internal/masm"
)

// Host functions that are machine code (SetMachineCode). For each signature
// there is code that jitStubs.call jumps to: it converts the arguments, calls
// the function's code and converts the result.

const (
	offNativeRealm   = int32(unsafe.Offsetof(nativeFunc{}.realm))
	offNativeMachine = int32(unsafe.Offsetof(nativeFunc{}.machine))
	offMachineEntry  = int32(unsafe.Offsetof(machineFunc{}.entry))
	offMachineCode   = int32(unsafe.Offsetof(machineFunc{}.Code))
	offMachineData   = int32(unsafe.Offsetof(machineFunc{}.Data))
	offMachineArgs   = int32(unsafe.Offsetof(machineFunc{}.Args))
)

var machineEntries struct {
	sync.Mutex
	m map[string]uintptr // by the parameters and the result
}

// machineEntry returns the address of the code for m's signature (0: there
// is none).
func machineEntry(m *MachineFunc) uintptr {
	if !initJITStubs() {
		return 0
	}
	key := make([]byte, 0, 16)
	for _, t := range m.Params {
		key = append(key, byte(t))
	}
	key = append(key, byte(m.Result))
	e := &machineEntries
	e.Lock()
	defer e.Unlock()
	at, ok := e.m[string(key)]
	if !ok {
		a := &masm.Asm{}
		genMachineEntry(a, m.Params, m.Result)
		if code, err := a.Finish(); err == nil {
			at, _ = codemem.Alloc(code)
		}
		if e.m == nil {
			e.m = map[string]uintptr{}
		}
		e.m[string(key)] = at
	}
	return at
}

// genMachineCall is genCallStub's part for a function T2 that is no closure:
// P2 has its flags.
func genMachineCall(a *masm.Asm, slow masm.Label) {
	const T2 = masm.T2
	P0, P1, P2 := masm.P(0), masm.P(1), masm.P(2)
	a.BrBits(masm.EQ, P2, uint32(objNative), slow)
	a.AddImm(P0, T2, offObjNative)
	a.Ld64(P1, P0, offNativeMachine)
	a.Br64Imm(masm.EQ, P1, 0, slow)
	a.JmpMem(P1, offMachineEntry)
}

// genMachineEntry generates the code for a signature. As in genCallStub, the
// values from T1 on are this, the function and its T0 arguments; P0 is the
// nativeFunc and P1 its machineFunc.
func genMachineEntry(a *masm.Asm, params []MachineType, result MachineType) {
	const T0, T1, T2, T3, State = masm.T0, masm.T1, masm.T2, masm.T3, masm.State
	P0, P1, P2 := masm.P(0), masm.P(1), masm.P(2)
	slow, left := a.NewLabel(), a.NewLabel()

	a.Ld64(P2, P0, offNativeRealm)
	a.Br64Mem(masm.NE, P2, State, offRealm, slow)
	a.Br64Imm(masm.LT, T0, int32(len(params)), slow)
	a.Ld64(P2, P1, offMachineArgs)
	a.Ld64(P2, P2, 0)
	a.Br64Imm(masm.EQ, P2, 0, slow)
	for i, t := range params {
		at, to := int32(2+i)*valSize, int32(8*i)
		a.BrMem64Imm(masm.LO, T1, at+offN, numberBias, slow)
		switch t {
		case MachineFloat64:
			a.Ld64(T3, T1, at+offN)
			a.AddImm(T3, T3, -numberBias)
			a.St64(P2, to, T3)
			continue
		case MachineFloat32:
			a.MovImm(T3, 0)
			a.St64(P2, to, T3)
			a.LdNum(masm.F0, T1, at+offN)
			a.StF32(P2, to, masm.F0)
			continue
		}
		a.LdNum(masm.F0, T1, at+offN)
		a.TruncF(T3, masm.F0, slow)
		a.Mov32(T3, T3)
		a.St64(P2, to, T3)
	}
	a.Ld64(T0, P1, offMachineData)
	a.Ld64(T1, P1, offMachineArgs)
	a.St64(State, offJitTarget, T1)
	a.CallMem(P1, offMachineCode)
	a.Br64Imm(masm.NE, T0, 0, left)
	a.SetBias(numberBias) // the function may have used the register
	if result == MachineNone {
		a.MovImm(T1, uint64(KindUndefined))
	} else {
		a.Ld64(T1, State, offJitTarget)
		a.Ld64(T1, T1, 0)
		switch result {
		case MachineInt32:
			a.Ld32S(T3, T1, 0)
			a.CvtF(masm.F0, T3)
		case MachineFloat32:
			a.LdF32(masm.F0, T1, 0)
		default:
			a.LdF(masm.F0, T1, 0)
		}
		a.MovRF(T1, masm.F0)
		a.AddImm(T1, T1, numberBias)
		a.MovImm(T0, 0)
		if result != MachineInt32 {
			nan, number := a.NewLabel(), a.NewLabel()
			a.BrF(masm.FNE, masm.F0, masm.F0, nan)
			a.Bind(number)
			defer func() { // (see numberBits)
				a.Bind(nan)
				a.MovImm(T1, nanValue.n)
				a.Jmp(number)
			}()
		}
	}
	a.JmpMem(masm.Frame, offFrameRet)

	a.Bind(left)
	a.St32Imm(State, offJitReason, exitMachine)
	a.Leave(offJitLR)
	a.Bind(slow)
	genLeaveCall(a, exitOp)
}

// finishMachine performs the rest of the call at fr.pc, whose function's
// machine code left (exitMachine).
func (r *Runtime) finishMachine(fr *frame) {
	base := fr.sp - int(fr.code.code[fr.pc].a) - 2
	f := fr.stack[base+1].obj()
	nf := f.internal().(*nativeFunc)
	v := r.callHost(f, nf, nf.machine.Finish, fr.stack[base], fr.stack[base+2:fr.sp], nil)
	runtime.KeepAlive(nf)
	clear(fr.stack[base+1 : fr.sp])
	fr.stack[base] = v
	fr.sp = base + 1
	fr.pc++
}
