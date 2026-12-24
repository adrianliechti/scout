//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"math"
	"strings"
	"sync"
	"unsafe"
	// for go:linkname

	"github.com/adrianliechti/scout/js/internal/codemem"
	"github.com/adrianliechti/scout/js/internal/masm"
)

// Go's write barrier. (Both are symbols that the runtime lets others refer
// to, for compilers like this one.)

//go:linkname runtimeWriteBarrier runtime.writeBarrier
var runtimeWriteBarrier struct {
	enabled bool
	_       [3]byte
	_       uint64
}

//go:linkname gcWriteBarrier2 runtime.gcWriteBarrier2
func gcWriteBarrier2()

// jitStubs is the code that all compiled code shares.
var jitStubs struct {
	once sync.Once
	ok   bool
	// enter begins to run jitState.frame at jitState.target.
	enter uintptr
	// call calls a function: the values from T1 on are this, the function
	// and its T0 arguments. The caller has stored its pc, sp and ret. The
	// result is in T0 (p) and T1 (n) then.
	call uintptr
	// construct calls the constructor T2 for the new.target P1 with the T0
	// arguments from T1 on, and leaves the new object at T3.
	construct uintptr
	// shade is the write barrier for T2 about to be stored at T3. It
	// changes both. shadeF is shade that keeps the floating-point
	// registers.
	shade, shadeF uintptr
	// get and put look for the object T0 and the key T3 (as sharedEntry has
	// it) in the sharedCache. T0 is then where the value (or accessor) is,
	// or where it is to be stored, or 0. They change T0 to T3.
	get, put uintptr
	// bare tells whether arrays with the prototype T0 inherit no elements:
	// it is Array.prototype as it was made in this respect. T0 is 0 if not.
	// It changes T0, T2 and T3.
	bare uintptr
	// plain sets T0 to 0 unless iterating the object T0 is iterating a fast
	// array as it is by default. plainAll does unless that is what it is for
	// any array without methods of its own. They change T0 to T3.
	plain, plainAll uintptr
	// listNext takes the next step of the iterRecord T0, which has a list: T0
	// is the entry then, 0 at the end, or 1 if Go is to do it. It changes T0
	// to T3.
	listNext uintptr
	// listStart sets T0 to an iterRecord for a loop over the object T0, if that
	// is a map or set, or to 0 if Go is to do it (listIteration). listOf is for
	// what is one, and for iterations of the kind T1. They change T0 to T3.
	listStart, listOf uintptr
	// mapFind sets T0 to the entry of the orderedMap T0 for the key that is at
	// T1, to mapNone, or 1 if Go is to do it. mapSet has the map have the value
	// at T2 for it, and setAdd the key itself; T0 is 1 if Go is to do it. They
	// change T0 to T3. mapDelete deletes the key at T1: T0 is 0 if it was not
	// there, 2 if it was, or 1.
	mapFind, mapSet, setAdd, mapDelete uintptr
	// same compares the strings T0 and T1, which have the same length T2.
	// T0 is 0 then if they are equal, 1 if not, and 2 if Go is to find out.
	// It changes T0 to T3.
	same uintptr
	// sin and cos compute what fdlibm.Sin and Cos do, of F0, to the last bit.
	// T0 is 0 then, or 1 for the few numbers that Go is to do. They change T0
	// to T3 and all floating-point registers.
	sin, cos uintptr
	// shadeKeep, giveUp and returned are for the optimizer: genShadeKeep,
	// genGiveUp and genReturned.
	shadeKeep, giveUp, returned uintptr
}

func initJITStubs() bool {
	s := &jitStubs
	s.once.Do(func() {
		if !masm.Supported || jitOff {
			return
		}
		a := &masm.Asm{}
		enter, call, shade, shadeF := a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel()
		construct, get, put, bare, same := a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel()
		a.Bind(enter)
		genEnterStub(a)
		a.Bind(call)
		genCallStub(a, false)
		a.Bind(construct)
		genCallStub(a, true)
		a.Bind(shade)
		genShadeStub(a, false)
		a.Bind(shadeF)
		genShadeStub(a, true)
		a.Bind(get)
		genLookup(a, false)
		a.Bind(put)
		genLookup(a, true)
		a.Bind(bare)
		genBareStub(a)
		a.Bind(same)
		genSameStub(a)
		plain, plainAll, listNext := a.NewLabel(), a.NewLabel(), a.NewLabel()
		a.Bind(plain)
		genPlainStub(a, plainAll)
		a.Bind(listNext)
		genListStub(a)
		listStart, listOf := a.NewLabel(), a.NewLabel()
		a.Bind(listStart)
		genListStart(a, listOf)
		mapFind, mapSet, setAdd, mapDelete := a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel()
		a.Bind(mapFind)
		genMapFindStub(a)
		a.Bind(mapSet)
		genMapSetStub(a, false)
		a.Bind(setAdd)
		genMapSetStub(a, true)
		a.Bind(mapDelete)
		genMapDeleteStub(a)
		sin, cos := a.NewLabel(), a.NewLabel()
		a.Bind(sin)
		genTrigStub(a, false)
		a.Bind(cos)
		genTrigStub(a, true)
		shadeKeep, giveUp, returned := a.NewLabel(), a.NewLabel(), a.NewLabel()
		a.Bind(shadeKeep)
		genShadeKeep(a)
		a.Bind(giveUp)
		genGiveUp(a)
		a.Bind(returned)
		genReturned(a)
		code, err := a.Finish()
		if err != nil {
			panic(err)
		}
		base, _ := codemem.Alloc(code)
		if base == 0 {
			return
		}
		at := func(l masm.Label) uintptr { return base + uintptr(a.Offset(l)) }
		if jitPerf != "" {
			var marks []perfMark
			for i, l := range []masm.Label{enter, call, construct, shade, shadeF, get, put, bare, same, plain, plainAll, listNext, listStart, listOf, mapFind, mapSet, setAdd, mapDelete, sin, cos, shadeKeep, giveUp, returned} {
				marks = append(marks, perfMark{a.Offset(l), "stub:" + strings.Fields("enter call construct shade shadeF get put bare same plain plainAll listNext listStart listOf mapFind mapSet setAdd mapDelete sin cos shadeKeep giveUp returned")[i]})
			}
			writePerf(base, len(code), "stub", marks)
		}
		s.construct, s.bare, s.same = at(construct), at(bare), at(same)
		s.plain, s.plainAll, s.listNext, s.listStart, s.listOf = at(plain), at(plainAll), at(listNext), at(listStart), at(listOf)
		s.mapFind, s.mapSet, s.setAdd, s.mapDelete = at(mapFind), at(mapSet), at(setAdd), at(mapDelete)
		s.sin, s.cos = at(sin), at(cos)
		s.shadeKeep, s.giveUp, s.returned = at(shadeKeep), at(giveUp), at(returned)
		s.enter, s.call, s.shade, s.shadeF, s.get, s.put, s.ok = at(enter), at(call), at(shade), at(shadeF), at(get), at(put), true
	})
	return s.ok
}

func genEnterStub(a *masm.Asm) {
	a.Enter(offJitLR)
	a.SetBias(numberBias)
	// (from here on the collector cannot begin or end to mark)
	a.Ld64(masm.T0, masm.State, offJitFlag)
	a.Ld32(masm.T0, masm.T0, 0)
	a.St32(masm.State, offJitBarrier, masm.T0)
	a.Ld64(masm.Frame, masm.State, offJitFrame)
	genLoadFrame(a, masm.T0)
	a.JmpMem(masm.State, offJitTarget)
}

// genLoadFrame sets Base and Caches for Frame.
func genLoadFrame(a *masm.Asm, scratch masm.R) {
	a.Ld64(masm.Base, masm.Frame, offFrameBuf)
	a.Ld64(scratch, masm.Frame, offFrameInst)
	a.Ld64(masm.Caches, scratch, offInstCaches)
}

func genShadeStub(a *masm.Asm, floats bool) {
	const T2, T3, State = masm.T2, masm.T3, masm.State
	a.Enter(offJitLR2)
	each := func(do func(f masm.F, off int32)) {
		if !floats {
			return
		}
		do(masm.F0, offJitFloats)
		do(masm.F1, offJitFloats+8)
		for i := range masm.NumF {
			do(masm.FP(i), offJitFloats+16+int32(8*i))
		}
	}
	each(func(f masm.F, off int32) { a.StF(State, off, f) })
	a.CallMem(State, offJitShade)
	a.St64(masm.BarrierResult, 0, T2)
	a.Ld64(T2, T3, 0)
	a.St64(masm.BarrierResult, 8, T2)
	a.SetBias(numberBias)
	each(func(f masm.F, off int32) { a.LdF(f, State, off) })
	a.Leave(offJitLR2)
}

func genBareStub(a *masm.Asm) {
	const T0, T2, T3, State = masm.T0, masm.T2, masm.T3, masm.State
	no := a.NewLabel()
	a.Ld64(T2, State, offRealm)
	a.Br64Mem(masm.NE, T0, T2, offRealmArrayProto, no)
	a.BrMem64Imm(masm.NE, T0, offObjArr+ptrSize, 0, no)
	a.Ld64(T3, T0, offObjShape)
	a.BrMem8Imm(masm.NE, T3, offShapeHasIndex, 0, no)
	a.Ld64(T0, T0, offObjProto)
	a.Br64Mem(masm.NE, T0, T2, offRealmObjectProto, no)
	a.Ld64(T3, T0, offObjShape)
	a.BrMem8Imm(masm.NE, T3, offShapeHasIndex, 0, no)
	a.Ret() // (Object.prototype inherits nothing)
	a.Bind(no)
	a.MovImm(T0, 0)
	a.Ret()
}

func genPlainStub(a *masm.Asm, all masm.Label) {
	const T0, T1, T2, T3, State = masm.T0, masm.T1, masm.T2, masm.T3, masm.State
	no := a.NewLabel()
	a.Ld16(T1, T0, offObjFlags)
	a.BrBits(masm.EQ, T1, uint32(objFastArray), no)
	a.BrBits(masm.NE, T1, uint32(objExotic), no)
	a.BrMem8Imm(masm.NE, T0, offObjClass, int32(classArray), no)
	a.Ld64(T1, T0, offObjShape)
	a.BrMem8Imm(masm.NE, T1, offShapeHasIter, 0, no)
	a.Ld64(T2, State, offRealm)
	a.Ld64(T1, T0, offObjProto)
	a.Br64Mem(masm.NE, T1, T2, offRealmArrayProto, no)
	a.Bind(all)
	a.Ld64(T2, State, offRealm)
	genPlainly(a, plainArray, offRealmArrayProto, offRealmArrayIter, offRealmValues, offRealmNext, no)
	a.Ret()
	a.Bind(no)
	a.MovImm(T0, 0)
	a.Ret()
}

// genPlainly is Runtime.plainly for the realm T2. It changes T1 and T3.
func genPlainly(a *masm.Asm, i int32, proto, iter, values, next int32, no masm.Label) {
	const T1, T2, T3 = masm.T1, masm.T2, masm.T3
	at := offRealmPlain + i*int32(unsafe.Sizeof(plainIteration{}))
	for _, x := range [2][4]int32{{proto, at + offPlainProto, at + offPlainValues, values}, {iter, at + offPlainIter, at + offPlainNext, next}} {
		a.Ld64(T1, T2, x[0])
		a.Ld64(T3, T1, offObjShape)
		a.Br64Mem(masm.NE, T3, T2, x[1], no)
		a.Ld64(T1, T1, offObjSlots)
		a.Ld64(T3, T2, x[2])
		a.AddMul16(T1, T1, T3)
		a.Ld64(T3, T1, offP)
		a.Br64Mem(masm.NE, T3, T2, x[3], no)
	}
}

// genListStart generates jitStubs.listStart, and listOf at of.
func genListStart(a *masm.Asm, of masm.Label) {
	const T0, T1, T2, T3, State = masm.T0, masm.T1, masm.T2, masm.T3, masm.State
	no, set := a.NewLabel(), a.NewLabel()
	a.Ld64(T2, State, offRealm)
	a.Ld64(T1, T0, offObjShape)
	a.Br64Mem(masm.NE, T1, State, offRootShape, no)
	a.Ld16(T1, T0, offObjFlags)
	a.BrBits(masm.NE, T1, uint32(objExotic), no)
	a.Ld64(T1, T0, offObjProto)
	a.BrMem8Imm(masm.NE, T0, offObjClass, int32(classMap), set)
	a.Br64Mem(masm.NE, T1, T2, offRealmMapProto, no)
	genPlainly(a, plainMap, offRealmMapProto, offRealmMapIter, offRealmMapEntries, offRealmMapNext, no)
	a.MovImm(T1, iterKindEntries)
	a.Jmp(of)
	a.Bind(set)
	a.BrMem8Imm(masm.NE, T0, offObjClass, int32(classSet), no)
	a.Br64Mem(masm.NE, T1, T2, offRealmSetProto, no)
	genPlainly(a, plainSet, offRealmSetProto, offRealmSetIter, offRealmSetValues, offRealmSetNext, no)
	a.MovImm(T1, iterKindValues)

	a.Bind(of) // (see listRecord)
	a.BrMem32Imm(masm.NE, State, offJitBarrier, 0, no)
	a.Ld64(T3, State, offSpareIter)
	a.Br64Imm(masm.EQ, T3, 0, no)
	a.St64(T3, offIterKind, T1)
	a.Ld64(T1, T3, offIterSpare)
	a.St64(State, offSpareIter, T1)
	a.Ld64(T0, T0, offObjExt)
	a.Ld64(T0, T0, offExtData)
	a.St64(T3, offIterOwn+offCursorMap, T0)
	a.Ld64(T1, T0, offMapEntries)
	a.St64(T3, offIterOwn+offCursorOf, T1)
	a.Ld32(T1, T0, offMapFirst)
	a.St64(T3, offIterOwn+offCursorAt, T1)
	a.AddImm(T0, T3, offIterOwn)
	a.St64(T3, offIterList, T0)
	a.Mov(T0, T3)
	a.Ret()
	a.Bind(no)
	a.MovImm(T0, 0)
	a.Ret()
}

func genListStub(a *masm.Asm) {
	const T0, T1, T2, T3, State = masm.T0, masm.T1, masm.T2, masm.T3, masm.State
	next, there, leave, end, moved := a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel()
	a.Ld64(T1, T0, offIterList)
	a.Bind(next)
	a.Ld64(T2, T1, offCursorMap)
	a.Ld64(T3, T1, offCursorOf)
	a.Br64Mem(masm.NE, T3, T2, offMapEntries, moved)
	a.Ld64(T3, T1, offCursorAt)
	a.Ld32(T0, T2, offMapFirst)
	a.Br64(masm.HS, T3, T0, there) // (also mapOver)
	a.Mov(T3, T0)
	a.Bind(there)
	a.Br64Mem(masm.HS, T3, T2, offMapEntries+ptrSize, end)
	a.Ld64(T0, T2, offMapEntries)
	entryAt(a, T0, T0, T3, T2)
	a.AddImm(T3, T3, 1)
	a.St64(T1, offCursorAt, T3)
	a.BrMem64Imm(masm.EQ, T0, offN, int32(kindEmpty), next)
	a.Ret()
	a.Bind(end)
	a.St64Imm(T1, offCursorAt, mapOver)
	a.MovImm(T0, 0)
	a.Ret()
	// (as in mapCursor.follow, if no entries were left out)
	a.Bind(moved)
	a.BrMem64Imm(masm.LT, T1, offCursorAt, 0, end)
	a.BrMem32Imm(masm.NE, State, offJitBarrier, 0, leave)
	a.Br64Imm(masm.EQ, T3, 0, leave)
	a.BrMem64Imm(masm.NE, T3, offN, mapMoved, leave)
	a.Ld64(T3, T3, offP)
	a.St64(T1, offCursorOf, T3)
	a.Jmp(next)
	a.Bind(leave)
	a.MovImm(T0, 1)
	a.Ret()
}

// entryAt sets d to the address of the entry i of those from base on. It
// changes t.
func entryAt(a *masm.Asm, d, base, i, t masm.R) {
	a.AddShl(t, i, i, 2)
	a.AddMul8(d, base, t)
}

// mapKeys are 0 and NaN, for what is looked up as -0 or another NaN (mapKey).
var mapKeys = [2]Value{Number(0), nanValue}

// genMapFind looks for the key at T1 in the orderedMap T0 (see lookup). At hit
// T3 is the end of the entry; at none T2 is the hash, and T1 may be another
// place that has the key as it is to be in a new entry. It changes P0, and
// jitState.saved from the fourth on.
func genMapFind(a *masm.Asm, hit, none, leave masm.Label) {
	const T0, T1, T2, T3, State = masm.T0, masm.T1, masm.T2, masm.T3, masm.State
	P0 := masm.P(0)
	str, zero, nan, mix, hashed := a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel()
	loop, next, other := a.NewLabel(), a.NewLabel(), a.NewLabel()
	a.Ld64(T2, T1, offN)
	a.Br64Imm(masm.EQ, T2, int32(KindString), str)
	a.Br64Imm(masm.EQ, T2, int32(KindBigInt), leave)
	a.Ld32(T3, T1, offN+4)
	a.Br32Imm(masm.EQ, T3, math.MinInt32, zero)
	a.And32Imm(P0, T3, 0x7ff80000)
	a.Br32Imm(masm.EQ, P0, 0x7ff80000, nan)
	a.Bind(mix) // (see mapHash)
	a.Ld32(P0, T1, offP)
	a.Xor32(T2, T2, P0)
	a.Ld32(P0, T1, offP+4)
	a.Xor32(T3, T3, P0)
	a.Mul32Imm(T2, T2, mapHash1)
	a.Mul32Imm(T3, T3, mapHash2)
	a.Add32(T2, T2, T3)
	a.Shift32Imm(masm.Shr, T3, T2, 15)
	a.Xor32(T2, T2, T3)
	a.Bind(hashed)
	a.Ld64(T3, T0, offMapBuckets+ptrSize)
	a.AddImm(T3, T3, -1)
	a.And32(T3, T3, T2)
	a.Ld64(P0, T0, offMapBuckets)
	a.AddShl(P0, P0, T3, 2)
	a.Ld32(T3, P0, 0)
	a.Ld64(T0, T0, offMapEntries)
	a.Br32Imm(masm.EQ, T3, 0, none)
	a.Bind(loop)
	entryAt(a, T3, T0, T3, T3)
	a.Br32Mem(masm.NE, T2, T3, offEntryHash-mapEntrySize, next)
	a.Ld64(P0, T3, offP-mapEntrySize)
	a.Br64Mem(masm.NE, P0, T1, offP, other)
	a.Ld64(P0, T3, offN-mapEntrySize)
	a.Br64Mem(masm.EQ, P0, T1, offN, hit)
	a.Bind(next)
	a.Ld32(T3, T3, offEntryChain-mapEntrySize)
	a.Br32Imm(masm.NE, T3, 0, loop)
	a.Jmp(none)

	a.Bind(str)
	a.Ld64(T3, T1, offP)
	a.Ld32(T2, T3, offStringHash)
	a.Br32Imm(masm.NE, T2, 0, hashed)
	a.Jmp(leave) // (which finds it out)

	a.Bind(zero)
	a.Br32Imm(masm.NE, T2, numberBias, mix)
	a.MovImm(T1, uint64(uintptr(unsafe.Pointer(&mapKeys[0]))))
	a.MovImm(T3, 0)
	a.Jmp(mix)
	a.Bind(nan)
	a.MovImm(T1, uint64(uintptr(unsafe.Pointer(&mapKeys[1]))))
	a.Ld32(T2, T1, offN)
	a.Ld32(T3, T1, offN+4)
	a.Jmp(mix)

	// another string, perhaps with the same content
	a.Bind(other)
	a.BrMem64Imm(masm.NE, T1, offN, int32(KindString), next)
	a.BrMem64Imm(masm.NE, T3, offN-mapEntrySize, int32(KindString), next)
	all := []masm.R{T0, T1, T2, T3}
	for i, r := range all {
		a.St64(State, offJitSaved+8*int32(3+i), r)
	}
	restore := func() {
		for i, r := range all {
			a.Ld64(r, State, offJitSaved+8*int32(3+i))
		}
	}
	equal, differ := a.NewLabel(), a.NewLabel()
	a.Mov(T0, P0)
	a.Ld64(T1, T1, offP)
	a.Ld32(T2, T0, offStringN)
	a.Br32Mem(masm.NE, T2, T1, offStringN, differ)
	genSame(a, equal, differ, leave)
	a.Bind(equal)
	restore()
	a.Jmp(hit)
	a.Bind(differ)
	restore()
	a.Jmp(next)
}

func genMapFindStub(a *masm.Asm) {
	const T0, T3, State = masm.T0, masm.T3, masm.State
	hit, none, leave := a.NewLabel(), a.NewLabel(), a.NewLabel()
	a.St64(State, offJitSaved, masm.P(0))
	genMapFind(a, hit, none, leave)
	end := func(l masm.Label, set func()) {
		a.Bind(l)
		set()
		a.Ld64(masm.P(0), State, offJitSaved)
		a.Ret()
	}
	end(hit, func() { a.AddImm(T0, T3, -mapEntrySize) })
	end(none, func() { a.MovImm(T0, uint64(uintptr(unsafe.Pointer(&mapNone)))) })
	end(leave, func() { a.MovImm(T0, 1) })
}

// genMapSetStub generates jitStubs.mapSet or setAdd.
func genMapSetStub(a *masm.Asm, add bool) {
	const T0, T1, T2, T3, State = masm.T0, masm.T1, masm.T2, masm.T3, masm.State
	P0, P1, P2 := masm.P(0), masm.P(1), masm.P(2) // the last two are the map and where the value is
	hit, none, leave, out := a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel()
	a.BrMem32Imm(masm.NE, State, offJitBarrier, 0, out)
	a.St64(State, offJitSaved, P0)
	a.St64(State, offJitSaved+8, P1)
	a.St64(State, offJitSaved+16, P2)
	end := func(result uint64) {
		a.Ld64(P0, State, offJitSaved)
		a.Ld64(P1, State, offJitSaved+8)
		a.Ld64(P2, State, offJitSaved+16)
		a.MovImm(T0, result)
		a.Ret()
	}
	copyValue := func(to int32, from masm.R) {
		a.Ld64(T0, from, offN)
		a.St64(T3, to+offN-mapEntrySize, T0)
		a.Ld64(T0, from, offP)
		a.St64(T3, to+offP-mapEntrySize, T0)
	}
	a.Mov(P1, T0)
	if !add {
		a.Mov(P2, T2)
	}
	genMapFind(a, hit, none, leave)
	a.Bind(hit)
	if !add {
		copyValue(offEntryValue, P2)
	}
	end(0)

	// a new entry, if there is room for it (see set)
	a.Bind(none)
	a.Ld64(T3, P1, offMapEntries+ptrSize)
	a.Br64Mem(masm.GE, T3, P1, offMapEntries+2*ptrSize, leave)
	if add {
		a.Mov(P2, T1)
	}
	a.AddImm(T3, T3, 1)
	a.St64(P1, offMapEntries+ptrSize, T3)
	a.Ld64(T0, P1, offMapBuckets+ptrSize)
	a.AddImm(T0, T0, -1)
	a.And32(T0, T0, T2)
	a.Ld64(P0, P1, offMapBuckets)
	a.AddShl(P0, P0, T0, 2)
	a.Ld32(T0, P0, 0)
	a.St32(P0, 0, T3)
	a.Ld64(P0, P1, offMapEntries)
	entryAt(a, T3, P0, T3, T3)
	a.St32(T3, offEntryChain-mapEntrySize, T0)
	a.St32(T3, offEntryHash-mapEntrySize, T2)
	copyValue(0, T1)
	copyValue(offEntryValue, P2)
	a.Ld32(T0, P1, offMapSize)
	a.AddImm(T0, T0, 1)
	a.St32(P1, offMapSize, T0)
	end(0)
	a.Bind(leave)
	end(1)
	a.Bind(out)
	a.MovImm(T0, 1)
	a.Ret()
}

func genMapDeleteStub(a *masm.Asm) {
	const T0, T1, T2, T3, State = masm.T0, masm.T1, masm.T2, masm.T3, masm.State
	P0, P1 := masm.P(0), masm.P(1) // the last is the map
	hit, none, leave, out := a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel()
	a.BrMem32Imm(masm.NE, State, offJitBarrier, 0, out)
	a.St64(State, offJitSaved, P0)
	a.St64(State, offJitSaved+8, P1)
	end := func(result uint64) {
		a.Ld64(P0, State, offJitSaved)
		a.Ld64(P1, State, offJitSaved+8)
		a.MovImm(T0, result)
		a.Ret()
	}
	a.Mov(P1, T0)
	genMapFind(a, hit, none, leave)
	a.Bind(hit)
	room, first, next, done := a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel()
	a.Ld32(T2, P1, offMapSize)
	a.AddImm(T2, T2, -1)
	a.Ld64(T1, P1, offMapEntries+2*ptrSize)
	a.Br64Imm(masm.LE, T1, int32(4*mapSmall), room)
	a.AddShl(T0, T2, T2, 1)
	a.AddImm(T0, T0, 4)
	a.Br64(masm.LT, T0, T1, leave) // (see remove)
	a.Bind(room)
	a.St32(P1, offMapSize, T2)
	a.St64Imm(T3, offN-mapEntrySize, int32(kindEmpty))
	a.St64Imm(T3, offP-mapEntrySize, 0)
	a.St64Imm(T3, offEntryValue+offN-mapEntrySize, int32(KindUndefined))
	a.St64Imm(T3, offEntryValue+offP-mapEntrySize, 0)
	a.Ld32(T1, P1, offMapFirst)
	a.Ld64(P0, P1, offMapEntries)
	a.Jmp(first)
	a.Bind(next)
	a.AddImm(T1, T1, 1)
	a.Bind(first)
	a.Br64Mem(masm.GE, T1, P1, offMapEntries+ptrSize, done)
	entryAt(a, T3, P0, T1, T3)
	a.BrMem64Imm(masm.EQ, T3, offN, int32(kindEmpty), next)
	a.Bind(done)
	a.St32(P1, offMapFirst, T1)
	end(2)
	a.Bind(none)
	end(0)
	a.Bind(leave)
	end(1)
	a.Bind(out)
	a.MovImm(T0, 1)
	a.Ret()
}

func genSameStub(a *masm.Asm) {
	equal, differ, unknown := a.NewLabel(), a.NewLabel(), a.NewLabel()
	genSame(a, equal, differ, unknown)
	for i, l := range []masm.Label{equal, differ, unknown} {
		a.Bind(l)
		a.MovImm(masm.T0, uint64(i))
		a.Ret()
	}
}

// genSame compares the strings T0 and T1 of the length T2.
func genSame(a *masm.Asm, equal, differ, unknown masm.Label) {
	const T0, T1, T2, T3 = masm.T0, masm.T1, masm.T2, masm.T3
	wide, compare, loop, small, tiny := a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel()
	next := func(n int32) {
		a.AddImm(T0, T0, n)
		a.AddImm(T1, T1, n)
		a.AddImm(T2, T2, -n)
	}
	a.Ld8(T3, T0, offStringForm)
	a.Br32Imm(masm.EQ, T3, int32(stringRope), unknown)
	a.BrMem8Imm(masm.EQ, T1, offStringForm, int32(stringRope), unknown)
	a.Br8Mem(masm.NE, T3, T1, offStringForm, differ)
	a.Ld64(T0, T0, offStringP)
	a.Ld64(T1, T1, offStringP)
	a.Br32Imm(masm.NE, T3, int32(stringASCII), wide)
	a.Bind(compare)
	a.Br64Imm(masm.GT, T2, 1<<16, unknown) // (that would take long)
	a.Br64Imm(masm.LT, T2, 8, small)
	a.Bind(loop)
	a.Ld64(T3, T0, 0)
	a.Br64Mem(masm.NE, T3, T1, 0, differ)
	next(8)
	a.Br64Imm(masm.GE, T2, 8, loop)
	// the last 8, some of them again
	a.Add(T0, T0, T2)
	a.Add(T1, T1, T2)
	a.Ld64(T3, T0, -8)
	a.Br64Mem(masm.NE, T3, T1, -8, differ)
	a.Jmp(equal)

	a.Bind(small)
	a.Br64Imm(masm.LT, T2, 4, tiny)
	a.Ld32(T3, T0, 0)
	a.Br32Mem(masm.NE, T3, T1, 0, differ)
	a.Add(T0, T0, T2)
	a.Add(T1, T1, T2)
	a.Ld32(T3, T0, -4)
	a.Br32Mem(masm.EQ, T3, T1, -4, equal)
	a.Jmp(differ)
	a.Bind(tiny)
	a.Br64Imm(masm.EQ, T2, 0, equal)
	a.Ld8(T3, T0, 0)
	a.Br8Mem(masm.NE, T3, T1, 0, differ)
	next(1)
	a.Jmp(tiny)

	a.Bind(wide)
	a.Add(T2, T2, T2)
	a.Jmp(compare)
}

// genLookup generates jitStubs.get or put.
func genLookup(a *masm.Asm, put bool) {
	const T0, T1, T2, T3, State = masm.T0, masm.T1, masm.T2, masm.T3, masm.State
	miss, other, second, found := a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel()
	try := func(place int32, no masm.Label) { // (see sharedIndex)
		a.Ld64(T1, T0, offObjShape)
		mix := uint32(sharedMix)
		a.Mul32Imm(T2, T1, int32(mix))
		a.Shift32Imm(masm.Shr, T2, T2, 32-sharedBits)
		a.Xor32(T2, T2, T3)
		a.And32Imm(T2, T2, 1<<sharedBits-1)
		if place != 0 {
			a.Xor32Imm(T2, T2, place)
		}
		a.Add(T2, T2, T2)
		a.Ld64(T1, State, offShared)
		a.Br64Imm(masm.EQ, T1, 0, miss)
		a.AddMul24(T2, T1, T2)
		a.Ld64(T1, T0, offObjShape)
		a.Br64Mem(masm.NE, T1, T2, offCacheShape, no)
		a.Ld64(T1, T2, offSharedKey)
		a.Br64(masm.NE, T1, T3, no)
	}
	try(0, second)
	a.Bind(found)
	epoch := func() { // T3 is the prototype
		a.Ld64(T3, T0, offObjProto)
		a.Br64Mem(masm.NE, T3, T2, offCacheProto, miss)
		a.Ld32(T3, State, offProtoEpoch)
		a.Ld32(T1, T2, offCacheEpoch)
		a.Br32(masm.NE, T3, T1, miss)
	}
	if put {
		a.BrMem64Imm(masm.NE, T2, offCacheNext, 0, other)
	} else {
		a.BrMem64Imm(masm.NE, T2, offCacheHolder, 0, other)
	}
	a.Ld64(T0, T0, offObjSlots)
	a.Ld32S(T1, T2, offCacheIdx)
	a.AddMul16(T0, T0, T1)
	if !put {
		a.BrMem64Imm(masm.EQ, T0, offN, int32(kindLazy), miss)
	}
	a.Ret()

	a.Bind(other)
	if put {
		// (see putField)
		a.BrMem32Imm(masm.NE, State, offJitBarrier, 0, miss)
		epoch()
		a.Ld16(T1, T0, offObjFlags)
		a.BrBits(masm.EQ, T1, uint32(objExtensible), miss)
		a.BrBits(masm.NE, T1, uint32(objIsProto), miss)
		a.Ld64(T1, T0, offObjSlots+ptrSize)
		a.Br64Mem(masm.GE, T1, T0, offObjSlots+2*ptrSize, miss)
		a.Ld64(T3, T2, offCacheNext)
		a.St64(T0, offObjShape, T3)
		a.AddImm(T3, T1, 1)
		a.St64(T0, offObjSlots+ptrSize, T3)
		a.Ld64(T0, T0, offObjSlots)
		a.AddMul16(T0, T0, T1)
	} else {
		epoch()
		a.Ld64(T0, T2, offCacheHolder)
		a.Ld64(T0, T0, offObjSlots)
		a.Ld32S(T1, T2, offCacheIdx)
		a.AddMul16(T0, T0, T1) // (maybe an accessor)
	}
	a.Ret()
	a.Bind(second)
	try(1, miss)
	a.Jmp(found)

	a.Bind(miss)
	a.MovImm(T0, 0)
	a.Ret()
}

// The slot of the property prototype in functions and classes.
const protoSlot = 2

// genLeaveCall leaves for Go to perform the call that the frame has gone
// away for: its jitExit is in front of where the call returns to.
func genLeaveCall(a *masm.Asm, reason int32) {
	a.Ld64(masm.T0, masm.Frame, offFrameRet)
	a.AddImm(masm.T0, masm.T0, -exitSize)
	a.St64(masm.State, offJitExit, masm.T0)
	a.St32Imm(masm.State, offJitReason, reason)
	a.Leave(offJitLR)
}

// genCallStub generates jitStubs.call or construct.
func genCallStub(a *masm.Asm, construct bool) {
	const T0, T1, T2, T3, State, Frame, Base = masm.T0, masm.T1, masm.T2, masm.T3, masm.State, masm.Frame, masm.Base
	P0, P1, P2, P3 := masm.P(0), masm.P(1), masm.P(2), masm.P(3)
	slow, setup, ready, push := a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel()

	if !construct {
		script := a.NewLabel()
		a.BrMem64Imm(masm.NE, T1, valSize+offN, int32(KindObject), slow)
		a.Ld64(T2, T1, valSize+offP)
		a.Ld16(P3, T2, offObjFlags)
		a.BrBits(masm.EQ, P3, uint32(objNative), script)
		a.BrMem8Imm(masm.EQ, T2, offObjDirect, 0, slow)
		a.DecMem32(State, offJitFuel, slow)
		a.St64(State, offJitArgs, T1)
		a.St64(State, offJitArgc, T0)
		genLeaveCall(a, exitNative)
		a.Bind(script)
	}
	a.BrMem32Imm(masm.NE, State, offJitBarrier, 0, slow)
	a.DecMem32(State, offJitFuel, slow) // (recursion may take long too)
	a.Ld64(P2, State, offFrames+ptrSize)
	a.Ld64(P0, State, offFramePool+ptrSize)
	a.Br64(masm.HS, P2, P0, slow)
	a.Ld64(P0, State, offFramePool)
	a.AddMul8(P0, P0, P2)
	a.Ld64(P0, P0, 0) // the new frame
	a.Br64Mem(masm.NE, T2, P0, offFrameFn, setup)

	a.Bind(ready)
	a.Ld64(P2, P0, offFrameClo)
	a.Ld64(P2, P2, offCloRealm)
	a.Br64Mem(masm.NE, P2, State, offRealm, slow)
	a.Ld64(P2, P0, offFrameCode)
	a.BrMem64Imm(masm.EQ, P2, offCodeAt, 0, slow)
	setThis := func(kind Kind) {
		a.St64Imm(P0, offFrameThis+offN, int32(kind))
	}
	if construct {
		derived, made := a.NewLabel(), a.NewLabel()
		a.Ld16(P3, T2, offObjFlags)
		a.BrBits(masm.EQ, P3, uint32(objConstructor), slow)
		a.BrMem8Imm(masm.NE, P2, offCodeDerived, 0, derived)
		// this is one of the objects made for the constructor P1, if its
		// prototype is still the one that they have
		a.Ld16(P3, P1, offObjFlags)
		a.BrBits(masm.EQ, P3, uint32(objClosure), slow)
		a.Ld64(P3, P1, offObjShape)
		a.BrMem64Imm(masm.LE, P3, offShapeEntries+ptrSize, protoSlot, slow)
		a.Ld64(P2, P3, offShapeEntries)
		a.BrMem32Imm(masm.NE, P2, protoSlot*entrySize+offEntryKey, int32(atomPrototype), slow)
		a.Ld64(P3, P1, offObjSlots)
		a.BrMem64Imm(masm.NE, P3, protoSlot*valSize+offN, int32(KindObject), slow)
		a.Ld64(P3, P3, protoSlot*valSize+offP)
		a.Ld64(P2, P1, offObjClosure+offCloInst)
		a.Br64Mem(masm.NE, P3, P2, offFreshProto, slow)
		a.Ld64(P3, P2, offFreshN)
		a.Br64Imm(masm.EQ, P3, 0, slow)
		a.AddImm(P3, P3, -1)
		a.St64(P2, offFreshN, P3)
		a.Ld64(P2, P2, offFreshList)
		a.AddMul8(P2, P2, P3)
		a.Ld64(P3, P2, 0)
		a.St64Imm(P2, 0, 0)
		a.St64(P0, offFrameThis+offP, P3)
		setThis(KindObject)
		a.St64(T3, offP, P3)
		a.St64Imm(T3, offN, int32(KindObject))
		a.Bind(made)
		a.St64(P0, offFrameNewTarget+offP, P1)
		a.St64Imm(P0, offFrameNewTarget+offN, int32(KindObject))
		defer func() {
			a.Bind(derived)
			a.St64Imm(P0, offFrameThis+offP, 0)
			setThis(kindUninit)
			a.Jmp(made)
		}()
	} else {
		bind, bound := a.NewLabel(), a.NewLabel()
		a.Ld64(P3, T1, offP)
		a.BrMem8Imm(masm.NE, P2, offCodeSpecial, 0, bind)
		a.Ld64(P2, T1, offN)
		a.St64(P0, offFrameThis+offN, P2)
		a.Bind(bound)
		a.St64(P0, offFrameThis+offP, P3)
		a.AddImm(T1, T1, 2*valSize)
		defer func() {
			// A sloppy function's this is an object: undefined and null are
			// the global one, stepOp makes objects of other values. Classes
			// cannot be called.
			a.Bind(bind)
			a.BrMem8Imm(masm.EQ, P2, offCodeBind, 0, slow)
			a.Ld64(P2, T1, offN)
			isObj := a.NewLabel()
			a.Br64Imm(masm.EQ, P2, int32(KindObject), isObj)
			a.Br64Imm(masm.HI, P2, int32(KindNull), slow)
			a.Ld64(P2, State, offRealm)
			a.Ld64(P3, P2, offRealmThis)
			a.Br64Imm(masm.NE, P3, 0, isObj)
			a.Ld64(P3, P2, offRealmGlobal)
			a.Bind(isObj)
			setThis(KindObject)
			a.Jmp(bound)
		}()
	}
	a.St64(P0, offFrameArgs, T1)
	a.St64(P0, offFrameArgs+ptrSize, T0)
	a.St64(P0, offFrameArgs+2*ptrSize, T0)
	a.St64Imm(P0, offFramePC, 0)
	a.St64Imm(P0, offFrameSP, 0)
	a.St64Imm(P0, offFrameTries+ptrSize, 0)
	a.Ld64(T3, State, offFrames+ptrSize)
	a.Ld64(P2, State, offFrames)
	a.AddMul8(P2, P2, T3)
	a.St64(P2, 0, P0)
	a.AddImm(T3, T3, 1)
	a.St64(State, offFrames+ptrSize, T3)
	a.Mov(Frame, P0)
	a.Ld64(P1, P0, offFrameCode)
	genLoadFrame(a, T2)
	// the arguments that are parameters
	a.Ld64(P2, P1, offCodeNParams)
	a.Br64(masm.LE, P2, T0, push)
	a.Mov(P2, T0)
	a.Bind(push)
	a.Mov(T3, Base)
	loop, done := a.NewLabel(), a.NewLabel()
	a.Bind(loop)
	a.Br64Imm(masm.EQ, P2, 0, done)
	// (not two words at once: they have just been stored one by one, and a
	// load that spans two stores waits until they are in the cache)
	a.Ld64(T0, T1, offP)
	a.Ld64(P3, T1, offN)
	a.St64(T3, offP, T0)
	a.St64(T3, offN, P3)
	a.AddImm(T1, T1, valSize)
	a.AddImm(T3, T3, valSize)
	a.AddImm(P2, P2, -1)
	a.Jmp(loop)
	a.Bind(done)
	// (another thread may have set it to 0 by now, see Runtime.sample)
	base := a.NewLabel()
	a.Ld64(P2, P1, offCodeAt)
	a.Br64Imm(masm.EQ, P2, 0, base)
	a.JmpReg(P2)
	a.Bind(base)
	a.JmpMem(P1, offCodeBase)

	// The frame was another function's last (newPooledFrame).
	a.Bind(setup)
	a.Ld16(P2, T2, offObjFlags)
	if construct {
		a.BrBits(masm.EQ, P2, uint32(objClosure), slow)
	} else {
		native := a.NewLabel()
		a.BrBits(masm.EQ, P2, uint32(objClosure), native)
		defer func() {
			a.Bind(native)
			genMachineCall(a, slow)
		}()
	}
	if construct {
		// (P1 has the new.target)
		a.St64(State, offJitTarget, P1)
	}
	a.AddImm(P1, T2, offObjClosure)
	a.Ld64(P2, P1, offCloCode)
	a.BrMem64Imm(masm.EQ, P2, offCodeAt, 0, slow)
	a.Ld64(P3, P1, offCloInst)
	a.BrMem64Imm(masm.EQ, P3, offInstCaches, 0, slow)
	a.Ld64(P3, P2, offCodeSize)
	a.Br64Mem(masm.GT, P3, P0, offFrameBuf+2*ptrSize, slow)
	a.Ld64(P3, P2, offCodeNCells)
	a.Br64Mem(masm.GT, P3, P0, offFrameCellBuf+2*ptrSize, slow)
	a.St64(P0, offFrameCellBuf+ptrSize, P3)
	a.St64(P0, offFrameCells+ptrSize, P3)
	a.St64(P0, offFrameCells+2*ptrSize, P3)
	a.Ld64(P3, P2, offCodeSize)
	a.St64(P0, offFrameBuf+ptrSize, P3)
	a.Ld64(P3, P0, offFrameCellBuf)
	a.St64(P0, offFrameCells, P3)
	a.St64(P0, offFrameFn, T2)
	a.St64(P0, offFrameClo, P1)
	a.St64(P0, offFrameCode, P2)
	a.Ld64(P3, P1, offCloInst)
	a.St64(P0, offFrameInst, P3)
	a.Ld64(P1, P0, offFrameBuf)
	a.St64(P0, offFrameRegs, P1)
	a.Ld64(P3, P2, offCodeNLocals)
	a.St64(P0, offFrameRegs+ptrSize, P3)
	a.St64(P0, offFrameRegs+2*ptrSize, P3)
	a.AddMul16(P1, P1, P3)
	a.St64(P0, offFrameStack, P1)
	a.Ld64(P3, P2, offCodeMaxStack)
	a.St64(P0, offFrameStack+ptrSize, P3)
	a.St64(P0, offFrameStack+2*ptrSize, P3)
	if construct {
		a.Ld64(P1, State, offJitTarget)
	}
	a.Jmp(ready)

	a.Bind(slow)
	genLeaveCall(a, exitOp)
}
