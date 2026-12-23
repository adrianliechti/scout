package wasm

import (
	"encoding/binary"
	"unsafe"
)

// The instructions on structs, arrays and other references, for the
// interpreter and for what compiled code leaves to the host.

// loadField reads a field of kind k at an address (and a v128's high half).
func loadField(at uint64, k uint64) (uint64, uint64) {
	p := mem(at)
	switch k {
	case fk8s:
		return uint64(uint32(int32(*(*int8)(p)))), 0
	case fk8u:
		return uint64(*(*uint8)(p)), 0
	case fk16s:
		return uint64(uint32(int32(*(*int16)(p)))), 0
	case fk16u:
		return uint64(*(*uint16)(p)), 0
	case fk32, fkF32:
		return uint64(*(*uint32)(p)), 0
	case fkV128:
		return *(*uint64)(p), load64(at + 8)
	}
	return *(*uint64)(p), 0
}

// storeField writes a field of kind k at an address.
func storeField(at uint64, k uint64, v, hi uint64) {
	p := mem(at)
	switch k {
	case fk8s, fk8u:
		*(*uint8)(p) = uint8(v)
	case fk16s, fk16u:
		*(*uint16)(p) = uint16(v)
	case fk32, fkF32:
		*(*uint32)(p) = uint32(v)
	case fkV128:
		*(*uint64)(p) = v
		store64(at+8, hi)
	default:
		*(*uint64)(p) = v
	}
}

// kindShift is the size of a field of kind k, as a power of two.
func kindShift(k uint64) uint8 {
	switch k {
	case fk8s, fk8u:
		return 0
	case fk16s, fk16u:
		return 1
	case fk32, fkF32:
		return 2
	case fkV128:
		return 4
	}
	return 3
}

// newArray is an array of n elements, zero; without a collection.
func (h *Heap) newArray(d *typeDef, n uint64) (uint64, TrapCode) {
	size := n * uint64(d.fields[0].size())
	if size > maxArrayBytes {
		return 0, TrapArrayTooLarge
	}
	ref := h.alloc(d, arrayData+size)
	if ref == 0 {
		return 0, TrapOutOfMemory
	}
	store32(ref+arrayLength, uint32(n))
	return ref, noTrap
}

// room collects the heap if it is time to, ahead of an allocation of size
// bytes.
func (h *Heap) room(size uint64) {
	if (size > maxSmall || h.nat[0]+size > h.nat[1]) && h.full(size) {
		h.Collect()
	}
}

// arrayBytes is the bytes of elements [i, i+n) of an array, false if they
// are not all in it.
func arrayBytes(ref uint64, size, i, n uint64) ([]byte, bool) {
	if i+n > uint64(load32(ref+arrayLength)) {
		return nil, false
	}
	return memBytes(ref+arrayData+i*size, n*size), true
}

// fillArray sets elements [i, i+n) of an array to a value.
func fillArray(ref uint64, f *field, i, n, v, hi uint64) {
	at, size := ref+arrayData+i*uint64(f.size()), uint64(f.size())
	switch size {
	case 1:
		b := memBytes(at, n)
		for j := range b {
			b[j] = byte(v)
		}
	case 2:
		b := unsafe.Slice((*uint16)(mem(at)), n)
		for j := range b {
			b[j] = uint16(v)
		}
	case 4:
		b := unsafe.Slice((*uint32)(mem(at)), n)
		for j := range b {
			b[j] = uint32(v)
		}
	case 8:
		b := unsafe.Slice((*uint64)(mem(at)), n)
		for j := range b {
			b[j] = v
		}
	default:
		for ; n > 0; n-- {
			storeField(at, fkV128, v, hi)
			at += size
		}
	}
}

// refIs says whether the reference v is of type t (a castSpec).
func refIs(v uint64, t ValType) bool {
	t &= castMask
	if v == 0 {
		return t.Nullable()
	}
	switch t & refCode {
	case AnyRef, ExternRef, FuncRef, ExnRef:
		return true
	case EqRef:
		return v&1 != 0 || v&2 == 0
	case I31Ref:
		return v&1 != 0
	case StructRef:
		return v&3 == 0 && objectType(v).kind == defStruct
	case ArrayRef:
		return v&3 == 0 && objectType(v).kind == defArray
	case concreteRef:
		id := uint32(t >> refIDShift)
		if typeAt(id).kind == defFunc {
			return isSub(FuncOf(v).tid, id)
		}
		return v&3 == 0 && isSub(load32(v)>>rttShift, id)
	}
	return false
}

// gcOp runs an instruction of opStructNew on. The thread's frames have all
// that the code still needs, below t.sp.
func (t *Thread) gcOp(in *instr, r []uint64, inst *Instance, fn *funcCode) TrapCode {
	h := inst.heap
	switch in.op {
	case opStructNew, opStructNewDef:
		d := typeAt(uint32(in.imm))
		h.room(uint64(d.size))
		ref := h.alloc(d, uint64(d.size))
		if ref == 0 {
			return TrapOutOfMemory
		}
		if in.op == opStructNew {
			for i, a := range fn.args[in.b : in.b+in.c] {
				f := &d.fields[i]
				v, hi := a.value(r, f)
				storeField(ref+uint64(f.off), fieldKind(f, false), v, hi)
			}
		}
		r[in.a] = ref
	case opStructGet, opStructSet:
		ref := r[in.b]
		if ref == 0 {
			return TrapNullReference
		}
		at, k := ref+in.imm>>accOffset, in.imm&accKind
		if in.op == opStructSet {
			storeField(at, k, r[in.c], wide(r, in.c, k))
			break
		}
		v, hi := loadField(at, k)
		if r[in.a] = v; k == fkV128 {
			r[in.a+1] = hi
		}
	case opArrayNew, opArrayNewDef, opArrayNewFixed:
		d := typeAt(uint32(in.imm))
		f := &d.fields[0]
		n := uint64(in.c)
		if in.op != opArrayNewFixed {
			n = uint64(uint32(r[in.b]))
		}
		size := uint64(f.size())
		h.room(arrayData + n*size)
		ref, tc := h.newArray(d, n)
		if tc != noTrap {
			return tc
		}
		switch k := fieldKind(f, false); in.op {
		case opArrayNew:
			fillArray(ref, f, 0, n, r[in.c], wide(r, in.c, k))
		case opArrayNewFixed:
			at := ref + arrayData
			for _, a := range fn.args[in.b : in.b+in.c] {
				v, hi := a.value(r, f)
				storeField(at, k, v, hi)
				at += size
			}
		}
		r[in.a] = ref
	case opArrayNewData, opArrayNewElem:
		d := typeAt(uint32(in.imm))
		size := uint64(d.fields[0].size())
		off, n := uint64(uint32(r[in.b])), uint64(uint32(r[in.b+1]))
		if n*size > maxArrayBytes {
			return TrapArrayTooLarge
		}
		if in.op == opArrayNewData {
			if off+n*size > uint64(len(inst.datas[in.c])) {
				return TrapDataSegmentOutOfBounds
			}
		} else if off+n > uint64(len(inst.elems[in.c])) {
			return TrapElemSegmentOutOfBounds
		}
		h.room(arrayData + n*size)
		ref, tc := h.newArray(d, n)
		if tc != noTrap {
			return tc
		}
		if in.op == opArrayNewData {
			copyData(memBytes(ref+arrayData, n*size), inst.datas[in.c][off:], size)
		} else {
			copy(unsafe.Slice((*uint64)(mem(ref+arrayData)), n), inst.elems[in.c][off:])
		}
		r[in.a] = ref
	case opArrayLen:
		if r[in.b] == 0 {
			return TrapNullReference
		}
		r[in.a] = uint64(load32(r[in.b] + arrayLength))
	case opArrayGet, opArraySet:
		ref, i := r[in.b], uint64(uint32(r[in.c]))
		if in.op == opArraySet {
			ref, i = r[in.a], uint64(uint32(r[in.b]))
		}
		if ref == 0 {
			return TrapNullReference
		}
		if i >= uint64(load32(ref+arrayLength)) {
			return TrapArrayOutOfBounds
		}
		k := in.imm & accKind
		at := ref + arrayData + i<<kindShift(k)
		if in.op == opArraySet {
			storeField(at, k, r[in.c], wide(r, in.c, k))
			break
		}
		v, hi := loadField(at, k)
		if r[in.a] = v; k == fkV128 {
			r[in.a+1] = hi
		}
	case opArrayFill:
		ref, i, n := r[in.b], uint64(uint32(r[in.b+1])), uint64(uint32(r[in.c]))
		if ref == 0 {
			return TrapNullReference
		}
		if i+n > uint64(load32(ref+arrayLength)) {
			return TrapArrayOutOfBounds
		}
		f := &typeAt(uint32(in.imm)).fields[0]
		fillArray(ref, f, i, n, r[in.b+2], wide(r, in.b+2, fieldKind(f, false)))
	case opArrayCopy:
		dst, src := r[in.b], r[in.b+2]
		if dst == 0 || src == 0 {
			return TrapNullReference
		}
		size, n := uint64(typeAt(uint32(in.imm)).fields[0].size()), uint64(uint32(r[in.b+4]))
		to, ok1 := arrayBytes(dst, size, uint64(uint32(r[in.b+1])), n)
		from, ok2 := arrayBytes(src, size, uint64(uint32(r[in.b+3])), n)
		if !ok1 || !ok2 {
			return TrapArrayOutOfBounds
		}
		copy(to, from)
	case opArrayInitData, opArrayInitElem:
		ref, off, n := r[in.b], uint64(uint32(r[in.b+2])), uint64(uint32(r[in.b+3]))
		if ref == 0 {
			return TrapNullReference
		}
		size := uint64(typeAt(uint32(in.imm)).fields[0].size())
		to, ok := arrayBytes(ref, size, uint64(uint32(r[in.b+1])), n)
		if !ok {
			return TrapArrayOutOfBounds
		}
		if in.op == opArrayInitData {
			if off+n*size > uint64(len(inst.datas[in.c])) {
				return TrapDataSegmentOutOfBounds
			}
			copyData(to, inst.datas[in.c][off:], size)
			break
		}
		if off+n > uint64(len(inst.elems[in.c])) {
			return TrapElemSegmentOutOfBounds
		}
		if n > 0 {
			copy(unsafe.Slice((*uint64)(unsafe.Pointer(&to[0])), n), inst.elems[in.c][off:])
		}
	case opRefTest:
		r[in.a] = b2u(refIs(r[in.b], ValType(in.imm)))
	case opRefCast:
		if !refIs(r[in.b], ValType(in.imm)) {
			return TrapIllegalCast
		}
	case opNullCheck:
		if r[in.b] == 0 {
			return TrapNullReference
		}
	case opRefI31:
		r[in.a] = I31(int32(uint32(r[in.b])))
	case opI31GetS, opI31GetU:
		if r[in.b] == 0 {
			return TrapNullReference
		}
		v, _ := IsI31(r[in.b])
		if in.op == opI31GetU {
			v &= 0x7fffffff
		}
		r[in.a] = uint64(uint32(v))
	}
	return noTrap
}

// value is the operand's value (and a v128's high half).
func (a *gcArg) value(r []uint64, f *field) (uint64, uint64) {
	if a.isConst {
		return a.c, a.c2
	}
	if f.typ == V128 {
		return r[a.slot], r[a.slot+1]
	}
	return r[a.slot], 0
}

// wide is the high half of a v128 in slot s, for a field of kind k.
func wide(r []uint64, s uint32, k uint64) uint64 {
	if k == fkV128 {
		return r[s+1]
	}
	return 0
}

// copyData copies the little-endian elements of a data segment to an
// array.
func copyData(to, from []byte, size uint64) {
	n := copy(to, from)
	if littleEndian || size == 1 {
		return
	}
	for i := uint64(0); i < uint64(n); i += size {
		switch b := to[i:]; size {
		case 2:
			binary.NativeEndian.PutUint16(b, binary.LittleEndian.Uint16(b))
		case 4:
			binary.NativeEndian.PutUint32(b, binary.LittleEndian.Uint32(b))
		default:
			binary.NativeEndian.PutUint64(b, binary.LittleEndian.Uint64(b))
			if size == 16 {
				binary.NativeEndian.PutUint64(b[8:], binary.LittleEndian.Uint64(b[8:]))
			}
		}
	}
}
