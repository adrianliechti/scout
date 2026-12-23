package wasm

// The instructions on references of the typed function references and
// garbage collection proposals. A check that a reference is not null, or of
// a type, changes only what the compiler knows of the operand, which stays
// where it is.

// popRef pops a reference of any type.
func (c *compiler) popRef() opnd {
	e := c.pop(0)
	if e.t == 0 {
		e.t = bottomRef | nonNull
	} else if !e.t.IsRef() {
		c.fail("type mismatch: expected a reference, found %s", e.t)
	}
	return e
}

// nullable is accNull if e may be null.
func nullable(e opnd) uint64 {
	if e.t.Nullable() {
		return accNull
	}
	return 0
}

// checkNull traps if e is null.
func (c *compiler) checkNull(e opnd) {
	if nullable(e) != 0 {
		c.emit(instr{op: opNullCheck, b: c.use(e)})
	}
}

// nullJump emits a jump that is taken if e is null, or if it is not.
func (c *compiler) nullJump(e opnd, ifNull bool) int {
	op := opBrIfNonZero64
	if ifNull {
		op = opBrIfZero64
	}
	return c.emit(instr{op: op, b: c.use(e)})
}

// typeDef is type x of the module, which is to be of kind.
func (c *compiler) typeDef(x uint32, kind defKind) *typeDef {
	if int(x) >= len(c.m.types) {
		c.fail("unknown type %d", x)
		return nil
	}
	if t := c.m.types[x]; t.kind == kind {
		return t
	}
	c.fail("unknown type: type %d is not %s", x, [...]string{"a function type", "a struct type", "an array type"}[kind])
	return nil
}

func (c *compiler) funcType(x uint32) *typeDef { return c.typeDef(x, defFunc) }

// array reads an array type.
func (c *compiler) array() (*typeDef, *field) {
	t := c.typeDef(c.u32(), defArray)
	if t == nil {
		return nil, nil
	}
	return t, &t.fields[0]
}

// fieldKind is how an access reads or writes f.
func fieldKind(f *field, signed bool) uint64 {
	k := uint64(fk64)
	switch f.typ {
	case packedI8:
		k = fk8u
	case packedI16:
		k = fk16u
	case I32:
		k = fk32
	case F32:
		k = fkF32
	case F64:
		k = fkF64
	case V128:
		k = fkV128
	}
	if signed {
		k--
	}
	return k
}

// args is where operands are in funcCode.args.
func (c *compiler) args(vals []opnd) uint32 {
	at := uint32(len(c.fn.args))
	if c.dead() {
		return at
	}
	for _, v := range vals {
		if v.k == kConst {
			c.fn.args = append(c.fn.args, gcArg{isConst: true, c: v.c, c2: v.c2})
		} else {
			c.fn.args = append(c.fn.args, gcArg{slot: c.use(v)})
		}
	}
	return at
}

func (c *compiler) prefixFB(sub uint32) {
	switch sub {
	case 0, 1: // struct.new, struct.new_default
		t := c.typeDef(c.u32(), defStruct)
		if t == nil {
			return
		}
		if sub == 1 {
			for i := range t.fields {
				if !defaultable(t.fields[i].typ) {
					c.fail("type mismatch: struct.new_default: field %d of type %s has no default value", i, t.fields[i].typ)
					return
				}
			}
			r := c.push(t.ref(false))
			c.emitProd(instr{op: opStructNewDef, a: r.home, imm: uint64(t.id)})
			return
		}
		vals := make([]opnd, len(t.fields))
		zero := true
		for i := len(vals) - 1; i >= 0; i-- {
			vals[i] = c.pop(t.fields[i].val())
			zero = zero && vals[i].k == kConst && vals[i].c == 0 && vals[i].c2 == 0
		}
		in := instr{op: opStructNewDef, imm: uint64(t.id)}
		if !zero {
			in = instr{op: opStructNew, b: c.args(vals), c: uint32(len(vals)), imm: uint64(t.id)}
		}
		in.a = c.push(t.ref(false)).home
		c.emitProd(in)
	case 2, 3, 4, 5: // struct.get, struct.get_s, struct.get_u, struct.set
		t := c.typeDef(c.u32(), defStruct)
		x := c.u32()
		if t == nil {
			return
		}
		if int(x) >= len(t.fields) {
			c.fail("unknown field %d", x)
			return
		}
		f := &t.fields[x]
		if sub == 5 {
			if !f.mutable {
				c.fail("immutable field: struct.set of field %d", x)
				return
			}
			v := c.pop(f.val())
			o := c.pop(t.ref(true))
			so := c.use(o)
			c.emit(instr{op: opStructSet, b: so, c: c.use(v), imm: fieldKind(f, false) | nullable(o) | uint64(f.off)<<accOffset})
			return
		}
		if f.packed() != (sub != 2) {
			c.fail("type mismatch: field %d is of type %s", x, f.typ)
			return
		}
		o := c.pop(t.ref(true))
		so := c.use(o)
		r := c.push(f.val())
		c.emitProd(instr{op: opStructGet, a: r.home, b: so, imm: fieldKind(f, sub == 3) | nullable(o) | uint64(f.off)<<accOffset})
	case 6, 7: // array.new, array.new_default
		t, f := c.array()
		if t == nil {
			return
		}
		n := c.pop(I32)
		in := instr{op: opArrayNewDef, imm: uint64(t.id)}
		if sub == 6 {
			v := c.pop(f.val())
			if v.k != kConst || v.c != 0 || v.c2 != 0 {
				in.op, in.c = opArrayNew, c.use(v)
			}
		} else if !defaultable(f.typ) {
			c.fail("type mismatch: array.new_default: elements of type %s have no default value", f.typ)
			return
		}
		in.b = c.use(n)
		in.a = c.push(t.ref(false)).home
		c.emitProd(in)
	case 8: // array.new_fixed
		t, f := c.array()
		n := c.u32()
		if t == nil {
			return
		}
		if n > maxFixedArray {
			c.fail("array.new_fixed length %d exceeds the limit of %d", n, maxFixedArray)
			return
		}
		vals := make([]opnd, n)
		for i := len(vals) - 1; i >= 0; i-- {
			vals[i] = c.pop(f.val())
		}
		at := c.args(vals)
		r := c.push(t.ref(false))
		c.emitProd(instr{op: opArrayNewFixed, a: r.home, b: at, c: n, imm: uint64(t.id)})
	case 9, 10: // array.new_data, array.new_elem
		t, f := c.array()
		x := c.u32()
		if t == nil || !c.segment(f, x, sub == 10) {
			return
		}
		at := c.place(c.popVals([]ValType{I32, I32}))
		r := c.push(t.ref(false))
		c.emitProd(instr{op: opArrayNewData + uint16(sub-9), a: r.home, b: at, c: x, imm: uint64(t.id)})
	case 11, 12, 13: // array.get, array.get_s, array.get_u
		t, f := c.array()
		if t == nil {
			return
		}
		if f.packed() != (sub != 11) {
			c.fail("type mismatch: elements are of type %s", f.typ)
			return
		}
		i := c.pop(I32)
		o := c.pop(t.ref(true))
		so := c.use(o)
		si := c.use(i)
		r := c.push(f.val())
		c.emitProd(instr{op: opArrayGet, a: r.home, b: so, c: si, imm: fieldKind(f, sub == 12) | nullable(o)})
	case 14: // array.set
		t, f := c.mutableArray()
		if t == nil {
			return
		}
		v := c.pop(f.val())
		i := c.pop(I32)
		o := c.pop(t.ref(true))
		so := c.use(o)
		si := c.use(i)
		c.emit(instr{op: opArraySet, a: so, b: si, c: c.use(v), imm: fieldKind(f, false) | nullable(o)})
	case 15: // array.len
		o := c.pop(ArrayRef)
		s := c.use(o)
		r := c.push(I32)
		c.emitProd(instr{op: opArrayLen, a: r.home, b: s, imm: nullable(o)})
	case 16: // array.fill
		t, f := c.mutableArray()
		if t == nil {
			return
		}
		n := c.pop(I32)
		sn := c.use(n)
		at := c.place(c.popVals([]ValType{t.ref(true), I32, f.val()}))
		c.emit(instr{op: opArrayFill, b: at, c: sn, imm: uint64(t.id)})
	case 17: // array.copy
		t, f := c.mutableArray()
		src, sf := c.array()
		if t == nil || src == nil {
			return
		}
		if f.packed() || sf.packed() {
			if f.typ != sf.typ {
				c.fail("type mismatch: array types do not match")
				return
			}
		} else if !matches(sf.typ, f.typ) {
			c.fail("type mismatch: array types do not match")
			return
		}
		at := c.place(c.popVals([]ValType{t.ref(true), I32, src.ref(true), I32, I32}))
		c.emit(instr{op: opArrayCopy, b: at, imm: uint64(t.id)})
	case 18, 19: // array.init_data, array.init_elem
		t, f := c.mutableArray()
		x := c.u32()
		if t == nil || !c.segment(f, x, sub == 19) {
			return
		}
		at := c.place(c.popVals([]ValType{t.ref(true), I32, I32, I32}))
		c.emit(instr{op: opArrayInitData + uint16(sub-18), b: at, c: x, imm: uint64(t.id)})
	case 20, 21, 22, 23: // ref.test, ref.test null, ref.cast, ref.cast null
		t := c.d.heapType()
		if sub&1 == 0 {
			t = t.NonNull()
		}
		e := c.pop(t.Top())
		if c.err != nil {
			return
		}
		spec := castSpec(e.t, t)
		if sub <= 21 {
			s := c.use(e)
			r := c.push(I32)
			c.emitProd(instr{op: opRefTest, a: r.home, b: s, imm: spec})
			return
		}
		if !matches(e.t, t) {
			c.emit(instr{op: opRefCast, b: c.use(e), imm: spec})
		}
		e.t = t
		c.pushOp(e)
	case 24, 25: // br_on_cast, br_on_cast_fail
		c.brOnCast(sub == 25)
	case 26: // any.convert_extern: they are the same
		e := c.pop(ExternRef)
		e.t = AnyRef | e.t&nonNull
		c.pushOp(e)
	case 27: // extern.convert_any
		e := c.pop(AnyRef)
		e.t = ExternRef | e.t&nonNull
		c.pushOp(e)
	case 28: // ref.i31
		e := c.pop(I32)
		if e.k == kConst {
			c.pushOp(opnd{t: I31Ref.NonNull(), k: kConst, c: I31(int32(uint32(e.c)))})
			return
		}
		c.unaryOf(opRefI31, e, I31Ref.NonNull(), 0)
	case 29, 30: // i31.get_s, i31.get_u
		e := c.pop(I31Ref)
		c.unaryOf(opI31GetS+uint16(sub-29), e, I32, nullable(e))
	default:
		c.fail("invalid opcode 0xfb %d", sub)
	}
}

func (c *compiler) unaryOf(op uint16, e opnd, out ValType, imm uint64) {
	s := c.use(e)
	r := c.push(out)
	c.emitProd(instr{op: op, a: r.home, b: s, imm: imm})
}

// mutableArray reads an array type that is to be mutable.
func (c *compiler) mutableArray() (*typeDef, *field) {
	t, f := c.array()
	if t != nil && !f.mutable {
		c.fail("immutable array")
		return nil, nil
	}
	return t, f
}

// segment checks data or element segment x as a source of elements f.
func (c *compiler) segment(f *field, x uint32, elem bool) bool {
	switch {
	case !elem:
		c.needDataCount(x)
		if f.typ.IsRef() {
			c.fail("type mismatch: array of %s from a data segment", f.typ)
		}
	case int(x) >= len(c.m.elems):
		c.fail("unknown element segment %d", x)
	case !matches(c.m.elems[x].typ, f.typ):
		c.fail("type mismatch: array of %s from an element segment of %s", f.typ, c.m.elems[x].typ)
	}
	return c.err == nil && c.d.err == nil
}

// castSpec is what a cast of a value of type from to type to has to look
// at.
func castSpec(from, to ValType) uint64 {
	spec := uint64(to)
	if !from.Nullable() {
		spec |= castNonNull
	}
	switch from & refCode {
	case StructRef, ArrayRef, concreteRef, NullRef:
		spec |= castObject
	}
	return spec
}

// maxDepth is how many supertypes a type may have for compiled code to
// tell it from others by itself; that takes a type's place among an
// object's type's supertypes, of which it can see that many (native.go).
const maxDepth = 14

// deepCast says whether the host has to do a cast to t.
func deepCast(t ValType) bool {
	d := (t & castMask).def()
	return d != nil && len(d.above)-1 > maxDepth
}

func (c *compiler) brOnCast(fail bool) {
	flags := c.d.byte()
	l := c.u32()
	from, to := c.d.heapType(), c.d.heapType()
	if flags > 3 {
		c.fail("invalid br_on_cast flags %d", flags)
		return
	}
	if flags&1 == 0 {
		from = from.NonNull()
	}
	if flags&2 == 0 {
		to = to.NonNull()
	}
	if c.d.err != nil {
		return
	}
	if !matches(to, from) {
		c.fail("type mismatch: br_on_cast from %s to %s", from, to)
		return
	}
	f := c.label(l)
	if f == nil {
		return
	}
	rest := from // what it is if the cast fails
	if to.Nullable() {
		rest = from.NonNull()
	}
	taken, stays := to, rest
	if fail {
		taken, stays = rest, to
	}
	types := f.labelTypes()
	if len(types) == 0 || !matches(taken, types[len(types)-1]) {
		c.fail("type mismatch: br_on_cast's label does not take %s", taken)
		return
	}
	e := c.pop(from)
	if e.t == 0 {
		e.t = from
	}
	spec := uint32(castSpec(e.t, to))
	e.t = taken
	c.pushOp(e)
	c.branchIf(l, func(invert bool) int {
		if deepCast(to) {
			s := c.use(c.stack[len(c.stack)-1])
			home := c.base + c.sh
			c.maxSh = max(c.maxSh, c.sh+1)
			c.mark(home, I32)
			c.emit(instr{op: opRefTest, a: home, b: s, imm: uint64(spec)})
			return c.condJump(opnd{t: I32, k: kLocal, src: home}, invert != fail)
		}
		op := opBrOnCast
		if invert != fail {
			op = opBrOnCastFail
		}
		return c.emit(instr{op: op, b: c.use(c.stack[len(c.stack)-1]), c: spec})
	})
	e = c.pop(0)
	if e.t != 0 {
		e.t = stays
	}
	c.pushOp(e)
}
