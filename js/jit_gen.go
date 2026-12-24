//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

// Generators that compiled code steps, in a loop, with yield* or by calling
// next, do not need a runJIT of their own: as for a call, their frame goes on
// top of that with the instruction (above the one of next, for stack traces),
// and what they yield is the result of the instruction.

// stepInto has the instruction at fr.pc resume the generator that it steps.
// It returns false if that is something else, for stepOp to do.
func (r *Runtime) stepInto(fr *frame, in *instr) bool {
	entered := false
	for {
		var next, iter, v Value
		switch in.op {
		case OpIterNext, OpYieldStar:
			it := (*iterRecord)(fr.regs[in.a].p)
			if it.iter == nil || it.arr != nil || it.list != nil {
				return entered
			}
			next, iter = it.next, objVal(it.iter)
			if in.op == OpYieldStar {
				if in.c != 0 || fr.resumeMode != resumeNext {
					return entered
				}
				v = fr.stack[fr.sp-1]
			}
		case OpCall:
			base := fr.sp - int(in.a) - 2
			next, iter = fr.stack[base+1], fr.stack[base]
			if in.a > 0 {
				v = fr.stack[base+2]
			}
		}
		if next != objVal(r.generatorNext) || !iter.IsObject() || iter.obj().class != classGenerator || Trace != nil {
			return entered
		}
		gs, _ := iter.obj().internal().(*genState)
		if gs == nil || gs.state != genSuspendedStart && gs.state != genSuspendedYield || gs.fr.clo.realm != r.realm {
			return entered
		}
		if in.op == OpYieldStar {
			fr.ysMode = resumeNext
		}
		r.pushNativeFrame(next.obj(), iter, nil)
		g := gs.fr
		r.jitPush(g)
		r.resumeFrame(g, resumeNext, v)
		gs.state = genExecuting
		if g.suspendOp != OpYieldRaw {
			return true
		}
		// it goes on with the generator that it delegates to, at once
		code := g.code.code
		if code[g.pc].op != OpJmp || code[code[g.pc].a].op != OpYieldStar {
			return true
		}
		g.pc = int(code[g.pc].a)
		fr, in, entered = g, &code[g.pc], true
	}
}

// yielded tells what the generator of fr, which is suspended, yields.
func yielded(fr *frame) stepKind {
	if fr.suspendOp == OpYieldRaw {
		return stepResult
	}
	return stepValue
}

// stepOut takes the generator on top off the frames, which yields v or is
// done with it, and gives that to the instruction that stepped it. If that
// was yield*, the generator with it yields v too. It returns true if that is
// the one that runJIT was called for.
func (r *Runtime) stepOut(base int, v Value, k stepKind) (Value, bool) {
	for {
		top := len(r.frames) - 1
		gs := r.frames[top].gen
		if k == stepDone {
			gs.state, gs.fr = genCompleted, nil
		} else {
			gs.state = genSuspendedYield
		}
		r.frames = r.frames[:top-1]
		fr := r.frames[top-2]
		in := &fr.code.code[fr.pc]
		switch in.op {
		case OpIterNext:
			it := (*iterRecord)(fr.regs[in.a].p)
			if k == stepResult {
				var ok bool
				if v, ok = r.iterResult(it, v); !ok {
					k = stepDone
				}
			}
			if k == stepDone {
				it.done = true
				fr.pc = int(in.b)
				return Undefined, false
			}
			fr.stack[fr.sp] = v
			fr.sp++
			fr.pc++
			return Undefined, false
		case OpCall:
			v = r.stepped(v, k)
			at := fr.sp - int(in.a) - 2
			clear(fr.stack[at+1 : fr.sp])
			fr.stack[at] = v
			fr.sp = at + 1
			fr.pc++
			return Undefined, false
		}
		// OpYieldStar, and after it OpYieldStarResult and OpYieldRaw
		fr.stack[fr.sp-1] = v
		switch k {
		case stepDone:
			fr.pc = int(fr.code.code[fr.pc+1].a)
			return Undefined, false
		case stepResult:
			fr.pc++
			return Undefined, false
		}
		fr.sp--
		fr.pc += 3
		fr.suspendOp = OpYieldRaw
		if top-2 == base {
			fr.gen.yields = true
			return v, true
		}
	}
}
