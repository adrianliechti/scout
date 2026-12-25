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
	caps := r.fastExec(rx, d, s)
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
