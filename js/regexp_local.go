package js

// A call to the intrinsic RegExp.prototype.exec can avoid allocating its
// result if the only uses are boolean tests and reads of a few captures.
// Negative C operands of OpCall are reserved for this. The actual method
// and receiver are still checked on every call.
const (
	execTestOnly       int32 = -1
	execLocalCandidate int32 = -2 // during emission only
)

// noteExecLocal is called just before a store to a source-level binding.
// Hidden temporaries and captured or dynamically visible bindings do not
// qualify, even if their visible bytecode reads look like capture reads.
func (fs *funcState) noteExecLocal(v *variable) {
	if len(fs.insts) == 0 {
		return
	}
	call := &fs.insts[len(fs.insts)-1]
	if call.op != OpCall || call.c != execTestOnly || fs.hasEval || fs.program || v == nil || v.sc.fn != fs || v.captured || v.isCell {
		return
	}
	switch v.kind {
	case vkVar, vkLet, vkConst:
		call.c = execLocalCandidate
	}
}

func testsMatch(op Op) bool {
	switch op {
	case OpJmpTrue, OpJmpFalse, OpNot, OpPop:
		return true
	}
	return false
}

// planMatches visits only functions containing an exec call. Each local
// gets its own hidden register, retained across yields and never shared by
// simultaneous invocations. An assignment kills the old definition, so
// successive matches in one variable need not have the same capture count.
func (fs *funcState) planMatches(handlers bool) {
	code := fs.insts
	walk := matchWalk{code: code, budget: 8 * len(code)}
	slots := make(map[int32]int)
	for pc := 0; pc < len(code); pc++ {
		call := &code[pc]
		if call.op != OpCall || call.c >= 0 {
			continue
		}
		local := call.c == execLocalCandidate
		call.c = 0
		if pc+1 >= len(code) {
			continue
		}
		store := code[pc+1]
		if testsMatch(store.op) {
			call.c = execTestOnly
			continue
		}
		// A catch or finally can read a previous value on an exceptional
		// edge. The walk considers ordinary branches and resumes only.
		if !local || handlers {
			continue
		}
		if store.op != OpPutLoc && !(store.op == OpSetLoc && pc+2 < len(code) && testsMatch(code[pc+2].op)) {
			continue
		}
		needed := walk.captures(pc, store.a)
		if needed < 0 {
			continue
		}
		if needed == 0 {
			call.c = execTestOnly
			continue
		}
		slot, ok := slots[store.a]
		if !ok {
			slot = fs.newReg()
			slots[store.a] = slot
		}
		// slot comes after the source local, so this cannot be -1.
		call.c = ^int32(slot<<2 | (needed - 1))
	}
}

// Bound total compile work even when many definitions reach the same code.
type matchWalk struct {
	code    []instr
	seen    []int32
	pending []int
	budget  int
}

// captures returns the number of leading captures read (including match[0]),
// or -1 if the result might escape. Only a literal index read consumes the
// array without also keeping it as a receiver, as GetElem2 does.
func (w *matchWalk) captures(pc int, local int32) int {
	code := w.code
	if w.seen == nil {
		w.seen = make([]int32, len(code))
	}
	stamp := int32(pc + 1)
	w.pending = append(w.pending[:0], pc+2)
	needed := 0
	for len(w.pending) > 0 {
		last := len(w.pending) - 1
		i := w.pending[last]
		w.pending = w.pending[:last]
		for i >= 0 && i < len(code) && w.seen[i] != stamp {
			w.budget--
			if w.budget < 0 {
				return -1
			}
			w.seen[i] = stamp
			in := &code[i]
			if in.a == local {
				if in.op == OpPutLoc || in.op == OpSetLoc || in.op == OpPutLocChk {
					break
				}
				if in.op == OpGetLoc || in.op == OpGetLocChk {
					if i+1 >= len(code) {
						return -1
					}
					next := code[i+1]
					if !testsMatch(next.op) {
						if next.op != OpInt || uint32(next.a) >= 4 || i+2 >= len(code) || code[i+2].op != OpGetElem {
							return -1
						}
						needed = max(needed, int(next.a)+1)
					}
				}
			}
			a, b, next := jumps(in)
			if a {
				w.pending = append(w.pending, int(in.a))
			}
			if b {
				w.pending = append(w.pending, int(in.b))
			}
			if !next {
				break
			}
			i++
		}
	}
	return needed
}

// Only buffers created here are reusable. An array returned by user code
// (including an overridden exec) must never be treated as scratch storage.
var matchBufferTag objExt

// localExec is entered with a native frame for the original intrinsic.
// Coercion, non-standard receivers and inlined frames use ordinary exec.
// Inlined frames share storage with the surrounding code.
func (r *Runtime) localExec(fr *frame, hint int32, this Value, args []Value) Value {
	if !this.IsObject() || len(args) != 1 || !args[0].IsString() || fr.inPlace || fr.inl != 0 {
		return r.regexpExecFn.native().fn(r, this, args)
	}
	rx := this.obj()
	d := r.plainRegExp(rx)
	if d == nil {
		return r.regexpExecFn.native().fn(r, this, args)
	}
	s := args[0].str()
	return r.localExecResult(fr, hint, d, s, r.fastExec(rx, d, s))
}

func (r *Runtime) localExecResult(fr *frame, hint int32, d *regexpData, s *String, caps []int) Value {
	if caps == nil {
		return Null
	}
	if hint == execTestOnly {
		return True
	}
	needed := int(^hint&3) + 1
	// Reading beyond the end could pass the array to an inherited getter.
	// Non-participating captures within the array are own undefined values.
	if d.re.NumGroups()+1 < needed {
		return objVal(r.matchResult(d, s, caps))
	}
	slot := &fr.regs[^hint>>2]
	if !slot.IsObject() || slot.obj().ext != &matchBufferTag {
		a, values := objectWith[arrayObject](4)
		*slot = objVal(a.init(r.rootShape, r.arrayProto, values))
		a.ext, a.sharedExt = &matchBufferTag, true
	}
	values := slot.obj().elements()
	clear(values)
	for i := 0; i < needed; i++ {
		if j := 2 * i; caps[j] >= 0 {
			values[i] = strVal(r.substr(s, caps[j], caps[j+1]))
		}
	}
	return *slot
}

// literalMethod recognizes /.../.test(s) and /.../.exec(s). Only a
// constant or simple binding read can supply the argument directly.
// A string is necessarily initialized. Uninitialized bindings, accessors
// and object conversions use the ordinary path with the right exception PC.
func (r *Runtime) literalMethod(fr *frame, b []instr, ext *objExt) (Value, bool) {
	if len(b) < 3 || b[2].op != OpCall || b[2].a != 1 || b[2].c > 0 {
		return Undefined, false
	}
	var arg Value
	switch b[1].op {
	case OpGetLoc, OpGetLocChk:
		arg = fr.regs[b[1].a]
	case OpGetCell, OpGetCellChk:
		arg = fr.cells[b[1].a].v
	case OpGetClo, OpGetCloChk:
		arg = fr.clo.cells[b[1].a].v
	case OpConst:
		arg = fr.code.consts[b[1].a]
	default:
		return Undefined, false
	}
	if !arg.IsString() || !r.originalRegExpMethods() {
		return Undefined, false
	}
	d := ext.internal.(*regexpData)
	s := arg.str()
	slots := [1]Value{Number(0)}
	rx := &Object{slots: slots[:]}
	key := Atom(b[0].a)
	if key == atomExec {
		if hint := b[2].c; hint < 0 {
			return r.localExecResult(fr, hint, d, s, r.fastExec(rx, d, s)), true
		}
		return r.fastMatch(rx, d, s), true
	}
	if r.atoms.goString(key) == "test" {
		return Bool(r.fastExec(rx, d, s) != nil), true
	}
	return Undefined, false
}

// originalRegExpMethods is the fastRegExp prototype guard for a literal
// whose instance properties have not yet been exposed.
func (r *Runtime) originalRegExpMethods() bool {
	return r.regexpProto.shape == r.regexpProtoShape && sameSlots(r.regexpProto.slots, r.regexpProtoSlots)
}

// matchLiteral consumes the last argument and the following call together.
// The RegExp is never put on a JS stack where a caller could observe it.
// Both the direct call s.match(/.../) and a pure two-argument forwarder
// use the normal match engine, including legacy state and fresh results.
func (r *Runtime) matchLiteral(stack []Value, call instr, ext *objExt) (int, bool) {
	if (call.a != 1 && call.a != 2) || call.c != 0 {
		return 0, false
	}
	base := len(stack) - int(call.a) - 1
	fn := stack[base+1]
	if !fn.IsObject() {
		return 0, false
	}
	match := r.realm.regexpCalls[regexpMatch].fn
	s := stack[base]
	if call.a == 2 {
		s = stack[base+2]
		if !s.IsString() || !r.forwardsMatch(fn.obj(), match) {
			return 0, false
		}
	} else if !s.IsString() || fn.obj() != match {
		return 0, false
	}
	if !r.originalRegExpMethods() {
		return 0, false
	}
	d := ext.internal.(*regexpData)
	slots := [1]Value{Number(0)}
	stack[base] = r.matchFast(&Object{slots: slots[:]}, d, s.str())
	clear(stack[base+1:])
	return base + 1, true
}

// forwardsMatch checks the entire body, not the function's name. Neither
// reading the method nor invoking it may enter user code. In particular,
// accessors, other realms and uncompiled functions take the normal path.
func (r *Runtime) forwardsMatch(fn, match *Object) bool {
	c := fn.closure()
	if c == nil || c.realm != r.realm || fn.flags&(objClassCtor|objWebCtor|objIllegalCtor) != 0 {
		return false
	}
	fc := c.code
	if fc == nil || fc.lazy != nil || fc.isGen || fc.isAsync || fc.nparams != 2 {
		return false
	}
	b := fc.code
	if len(b) != 6 || b[0].op != OpGetLoc || b[0].a != 0 ||
		b[1].op != OpGetField2 || b[2].op != OpGetLoc || b[2].a != 1 ||
		b[3].op != OpCall || b[3].a != 1 || b[4].op != OpReturn || b[5].op != OpReturnUndef {
		return false
	}
	key := Atom(b[1].a)
	if r.atoms.goString(key) != "match" {
		return false
	}
	p := r.stringProto
	i := p.shape.find(key)
	return i >= 0 && p.shape.entries[i].flags&propAccessor == 0 && p.slots[i].IsObject() && p.slots[i].obj() == match
}
