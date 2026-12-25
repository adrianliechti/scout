package soft

import (
	"slices"

	"github.com/adrianliechti/scout/gpu/shader"
)

// code is a shader ready to run.
type code struct {
	imageWrites, pixelLocal bool
	// u are the values that are the same for a draw: first the constants,
	// then what pre computes.
	consts []uint32
	pre    []preOp
	nu     int

	ins       []ins
	nregs     int
	inputs    []place2 // what to put in registers before a run
	splats    []place2 // and values of u, before a draw
	tex       []texIns
	lists     [][]operand
	out       outputs
	loops     bool
	perSample bool
	writes    bool // writes storage outside the render target
}

// place2 says that a value goes in a register.
type place2 struct{ from, reg int32 }

// operand is a register, or below 0 the complement of an index into u.
type operand int32

type outputs struct {
	colors     [8][4]operand
	written    uint8 // which colors are
	depth      operand
	sampleMask operand
	killed     operand
	position   [4]operand
	pointSize  operand
	varyings   []operand
}

const noOperand operand = 1 << 30

type preOp struct {
	op      op
	d       int32
	a, b, c int32
	imm     uint32
	list    []int32
}

type ins struct {
	op         kernel
	d, a, b, c int32
	x          int32 // a jump's target, or an index
}

type texIns struct {
	op           *texOp
	slot         operand
	coord        [4]int32
	ref, lod     int32
	dx, dy       [3]int32
	dst          [4]int32
	size         bool
	coords, dims int
}

func (n *node) uses(f func(v val)) {
	for _, v := range [...]val{n.a, n.b, n.c} {
		if v >= 0 {
			f(v)
		}
	}
	if n.tex != nil {
		t := n.tex
		for _, v := range [...]val{t.slot, t.coord[0], t.coord[1], t.coord[2], t.coord[3], t.ref, t.lod, t.dx[0], t.dx[1], t.dx[2], t.dy[0], t.dy[1], t.dy[2]} {
			if v >= 0 {
				f(v)
			}
		}
		return
	}
	for _, v := range n.list {
		f(v)
	}
}

// operands calls f for the values a node reads (a block's index isn't one,
// and a move's register is written).
func (b *builder) operands(v val, f func(val)) {
	n := b.nodes[v]
	switch n.op {
	case opBlock, opBlockHalf:
		n.b = none
	case opMove:
		n.a = none
	case opLoopEnd:
		n.b = none
	}
	n.uses(f)
}

// emit allocates registers for a program's values and picks the kernels
// that compute them. It leaves out what no output needs.
func emit(b *builder, o output) *code {
	outs := []val{o.depth, o.killed, o.pointSize, o.sampleMask}
	outs = append(outs, o.position...)
	outs = append(outs, o.varyings...)
	for _, c := range o.colors {
		outs = append(outs, c[:]...)
	}

	// what is needed
	live := make([]bool, len(b.nodes))
	moves := map[val][]val{}
	where := make(map[uint32]int) // labels
	for i, v := range b.code {
		switch n := &b.nodes[v]; n.op {
		case opMove:
			moves[n.a] = append(moves[n.a], v)
		case opLabel:
			where[n.imm] = i
		}
	}
	var stack []val
	need := func(v val) {
		if v >= 0 && !live[v] {
			live[v] = true
			stack = append(stack, v)
		}
	}
	drain := func() {
		for len(stack) > 0 {
			v := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			n := &b.nodes[v]
			if n.op == opTex { // its results count one by one
				n.tex.each(need)
				continue
			}
			b.operands(v, need)
			if n.op == opPhi {
				for _, m := range moves[v] {
					need(m)
				}
			}
			if n.op == opLoopEnd {
				need(n.b)
			}
		}
	}
	for _, v := range outs {
		need(v)
	}
	loops := false
	type region struct{ from, to int }
	var jumps []region
	for i, v := range b.code {
		switch n := &b.nodes[v]; n.op {
		case opStore, opStoreHalf, opImageStore, opAtomic, opBarrier:
			need(v)
		case opLoop, opLoopEnd, opLabel:
			loops = loops || n.op == opLoop
			need(v)
		case opJumpNo, opJumpAll, opJumpDead:
			to := where[n.imm]
			if at := b.nodes[b.code[max(to-1, 0)]]; at.op == opLoopEnd { // leaves a loop
				need(v)
				continue
			}
			jumps = append(jumps, region{i, to})
		}
	}
	drain()
	for again := true; again; { // a jump counts when it skips something
		again = false
		for k, j := range jumps {
			if j.from < 0 {
				continue
			}
			for _, v := range b.code[j.from+1 : j.to] {
				if live[v] && b.nodes[v].op != opLabel {
					need(b.code[j.from])
					drain()
					jumps[k].from = -1
					again = true
					break
				}
			}
		}
	}
	list := make([]val, 0, len(b.code))
	for _, v := range b.code {
		if live[v] {
			list = append(list, v)
		}
	}

	// a multiplication whose only use is an addition is part of it
	uses := make([]int32, len(b.nodes))
	loopOf := make([]int32, len(b.nodes))
	in, loopStack := int32(0), []int32(nil)
	for i, v := range list {
		b.operands(v, func(x val) { uses[x]++ })
		switch b.nodes[v].op {
		case opLoop:
			loopStack = append(loopStack, in)
			in = int32(i + 1)
		case opLoopEnd:
			in = loopStack[len(loopStack)-1]
			loopStack = loopStack[:len(loopStack)-1]
		}
		loopOf[v] = in
	}
	for _, v := range outs {
		if v >= 0 {
			uses[v]++
		}
	}
	fused := func(v, by val) bool {
		n := &b.nodes[v]
		return n.op == opFMul && n.class == varying && uses[v] == 1 && loopOf[v] == loopOf[by]
	}
	kept := list[:0]
	for _, v := range list {
		n := &b.nodes[v]
		if n.op == opFAdd || n.op == opFSub {
			var m, other val = none, none
			o := opFMad
			switch {
			case fused(n.b, v) && b.classOf(n.b) == varying:
				if m, other = n.b, n.a; n.op == opFSub {
					o = opFNma
				}
			case fused(n.a, v):
				if m, other = n.a, n.b; n.op == opFSub {
					o = opFMsb
				}
			}
			if m != none {
				n.op, n.a, n.b, n.c = o, b.nodes[m].a, b.nodes[m].b, other
				if b.classOf(n.a) != varying {
					n.a, n.b = n.b, n.a
				}
				uses[m] = 0
			}
		}
		kept = append(kept, v)
	}
	list = slices.DeleteFunc(kept, func(v val) bool { return b.nodes[v].op == opFMul && uses[v] == 0 })

	e := &emitter{builder: b, code: &code{loops: loops}, reg: make([]int32, len(b.nodes)), slot: make([]int32, len(b.nodes))}
	for i := range e.reg {
		e.reg[i], e.slot[i] = -1, -1
	}
	e.uniforms(live)
	e.allocate(list, outs)
	e.instructions(list)
	e.outputs(o)
	return e.code
}

func (t *texOp) each(f func(val)) {
	n := node{a: none, b: none, c: none, tex: t}
	n.uses(f)
}

type emitter struct {
	*builder
	*code
	reg    []int32 // of the lanes' values, or of the draw's when a kernel wants them there
	slot   []int32 // in u, of the draw's
	splat  map[val]int32
	labels map[uint32]int32
}

// uniforms lays out u.
func (e *emitter) uniforms(live []bool) {
	for v := range e.nodes {
		if n := &e.nodes[v]; live[v] && n.op == opConst {
			e.slot[v] = int32(len(e.consts))
			e.consts = append(e.consts, n.imm)
		}
	}
	e.nu = len(e.consts)
	for _, v := range e.builder.pre {
		if !live[v] {
			continue
		}
		n := &e.nodes[v]
		e.slot[v] = int32(e.nu)
		e.nu++
		at := func(x val) int32 {
			if x < 0 {
				return -1
			}
			return e.slot[x]
		}
		p := preOp{op: n.op, d: e.slot[v], a: at(n.a), c: at(n.c), imm: n.imm}
		if n.op == opBlock || n.op == opBlockHalf {
			p.b = int32(n.b)
		} else {
			p.b = at(n.b)
		}
		for _, x := range n.list {
			p.list = append(p.list, at(x))
		}
		e.code.pre = append(e.code.pre, p)
	}
}

// inRegister lists the operands of a node that its kernels only read from
// registers.
func (e *emitter) inRegister(v val, f func(val)) {
	n := &e.nodes[v]
	vary := func(x val) bool { return e.classOf(x) == varying }
	switch n.op {
	case opFAdd, opFMul, opFSub, opFDiv, opFMin, opFMax, opFLt, opFLe, opFEq, opFNe, opFPow, opIAdd, opIMul, opAnd, opOr, opXor, opSelect,
		opMove, opCopy, opJumpNo, opJumpAll, opJumpDead, opLoopEnd, opGather, opLabel, opLoop:
		return
	case opFMad:
		if !vary(n.b) && !vary(n.a) {
			f(n.a)
		}
		return
	case opFNma:
		if !vary(n.b) && !vary(n.a) {
			f(n.a)
		}
		if !vary(n.b) {
			f(n.b)
		}
		return
	case opTex:
		t := *n.tex
		t.slot = none
		t.each(f)
		return
	}
	e.operands(v, f)
}

// allocate gives the lanes' values registers, for as long as each is
// needed.
func (e *emitter) allocate(list []val, outs []val) {
	last := make([]int32, len(e.nodes))
	def := make([]int32, len(e.nodes))
	for i := range last {
		last[i], def[i] = -2, -1
	}
	type span struct{ from, to int32 }
	var loops []span // around a position, the outer first
	ends := map[uint32]int32{}
	for i, v := range list {
		if n := &e.nodes[v]; n.op == opLoopEnd {
			ends[n.imm] = int32(i)
		}
	}
	end := int32(len(list))
	use := func(v val, at int32) {
		if e.classOf(v) != varying {
			return
		}
		for _, l := range loops {
			if def[v] < l.from { // made before the loop, so needed in all its runs
				at = max(at, l.to)
				break
			}
		}
		last[v] = max(last[v], at)
	}
	e.splat = map[val]int32{}
	for i, v := range list {
		p := int32(i)
		n := &e.nodes[v]
		for len(loops) > 0 && loops[len(loops)-1].to < p {
			loops = loops[:len(loops)-1]
		}
		e.operands(v, func(x val) { use(x, p) })
		e.inRegister(v, func(x val) {
			if e.classOf(x) != varying {
				e.splat[x] = -1
			}
		})
		switch n.op {
		case opLoop:
			loops = append(loops, span{p, ends[n.imm]})
		case opMove:
			if def[n.a] < 0 {
				def[n.a] = p
			}
			use(n.a, p)
		case opLoopEnd:
			use(n.b, p)
		case opTex:
			for _, x := range n.list {
				def[x] = p
			}
		default:
			def[v] = p
		}
	}
	loops = nil
	for _, v := range outs {
		if v >= 0 {
			use(v, end)
		}
	}
	var free []int32
	take := func() int32 {
		if n := len(free); n > 0 {
			r := free[n-1]
			free = free[:n-1]
			return r
		}
		e.nregs++
		return int32(e.nregs - 1)
	}
	var splats []val
	for x := range e.splat {
		splats = append(splats, x)
	}
	slices.Sort(splats)
	for _, x := range splats {
		r := take()
		e.splat[x] = r
		e.splats = append(e.splats, place2{e.slot[x], r})
	}
	freeAt := make([][]val, len(list)+1)
	for v := range e.nodes {
		if last[v] >= 0 && last[v] < end {
			freeAt[last[v]] = append(freeAt[last[v]], val(v))
		}
		if n := &e.nodes[v]; n.op == opInput && last[v] >= 0 {
			e.reg[v] = take()
			e.inputs = append(e.inputs, place2{int32(n.imm), e.reg[v]})
		}
	}
	give := func(p int32) {
		for _, v := range freeAt[p] {
			if e.reg[v] >= 0 {
				free = append(free, e.reg[v])
			}
		}
	}
	for i, v := range list {
		n := &e.nodes[v]
		switch n.op {
		case opMove:
			if e.reg[n.a] < 0 {
				e.reg[n.a] = take()
			}
			give(int32(i))
		case opTex:
			for _, x := range n.list {
				if last[x] >= 0 {
					e.reg[x] = take()
				}
			}
			give(int32(i))
		case opDFdx, opDFdy, opGather:
			e.reg[v] = take()
			give(int32(i))
		case opJumpNo, opJumpAll, opJumpDead, opLabel, opLoop, opLoopEnd, opStore, opStoreHalf, opImageStore, opBarrier:
			give(int32(i))
		default:
			give(int32(i)) // a kernel may write where it reads
			e.reg[v] = take()
			if last[v] < 0 {
				free = append(free, e.reg[v])
			}
		}
	}
}

// operand is where a value is, for kernels that take either.
func (e *emitter) operand(v val) operand {
	if v < 0 {
		return noOperand
	}
	if e.classOf(v) == varying {
		return operand(e.reg[v])
	}
	return ^operand(e.slot[v])
}

func (e *emitter) outputs(o output) {
	c := &e.code.out
	for i := range o.colors {
		for k, v := range o.colors[i] {
			c.colors[i][k] = e.operand(v)
			if v >= 0 {
				c.written |= 1 << i
			}
		}
	}
	c.sampleMask = e.operand(o.sampleMask)
	c.depth, c.killed, c.pointSize = e.operand(o.depth), e.operand(o.killed), e.operand(o.pointSize)
	for i, v := range o.position {
		c.position[i] = e.operand(v)
	}
	for _, v := range o.varyings {
		c.varyings = append(c.varyings, e.operand(v))
	}
}

func (e *emitter) instructions(list []val) {
	e.labels = map[uint32]int32{}
	type patch struct {
		at    int
		label uint32
	}
	var patches []patch
	add := func(i ins) { e.ins = append(e.ins, i) }
	vary := func(x val) bool { return e.classOf(x) == varying }
	// either is an operand a kernel takes in both forms; the kernels come
	// with the register's form first
	either := func(x val, k *kernel, step kernel) int32 {
		if vary(x) {
			return e.reg[x]
		}
		*k += step
		return e.slot[x]
	}
	must := func(x val) int32 {
		if x < 0 {
			return -1
		}
		if vary(x) {
			return e.reg[x]
		}
		if r, ok := e.splat[x]; ok {
			return r
		}
		panic("webgl: an operand without a register")
	}
	for _, v := range list {
		n := &e.nodes[v]
		i := ins{d: e.reg[v]}
		switch n.op {
		case opNop:
			continue
		case opLabel:
			e.labels[n.imm] = int32(len(e.ins))
			continue
		case opLoop:
			e.labels[n.imm] = int32(len(e.ins)) + 1
			i.op = kLoop
		case opLoopEnd:
			i.op = kLoopEnd
			i.a = either(n.a, &i.op, 1)
			i.b = e.reg[n.b]
			i.x = e.labels[n.imm]
		case opJumpNo, opJumpAll, opJumpDead:
			i.op = map[op]kernel{opJumpNo: kJumpNo, opJumpAll: kJumpAll, opJumpDead: kJumpDead}[n.op]
			i.a = either(n.a, &i.op, 1)
			patches = append(patches, patch{len(e.ins), n.imm})
		case opMove:
			i.d = e.reg[n.a]
			i.op = kCopy
			if n.c >= 0 {
				if c, ok := e.isConst(n.c); !ok || c == 0 {
					i.op = kMove
					i.c = must2(e, n.c)
				}
			}
			i.a = either(n.b, &i.op, 1)
			if i.op == kCopy && i.a == i.d {
				continue
			}
		case opCopy:
			i.op = kCopy
			i.a = either(n.a, &i.op, 1)
		case opFAdd, opFMul, opFMin, opFMax, opFEq, opFNe, opIAdd, opIMul, opAnd, opOr, opXor: // an operand may be the draw's
			i.op = map[op]kernel{opFAdd: kAdd, opFMul: kMul, opFMin: kMin, opFMax: kMax, opFEq: kFEq, opFNe: kFNe, opIAdd: kIAdd, opIMul: kIMul, opAnd: kAnd, opOr: kOr, opXor: kXor}[n.op]
			x, y := n.a, n.b
			if !vary(x) {
				x, y = y, x
			}
			i.a = e.reg[x]
			i.b = either(y, &i.op, 1)
		case opFSub, opFDiv, opFLt, opFLe, opFPow:
			i.op = map[op]kernel{opFSub: kSub, opFDiv: kDiv, opFLt: kFLt, opFLe: kFLe, opFPow: kPow}[n.op]
			if !vary(n.a) {
				i.op += 2
				i.a, i.b = e.slot[n.a], e.reg[n.b]
			} else {
				i.a = e.reg[n.a]
				i.b = either(n.b, &i.op, 1)
			}
		case opFMad:
			i.op = kMad
			x, y := n.a, n.b
			if !vary(x) && vary(y) {
				x, y = y, x
			}
			i.a = must(x)
			i.b = either(y, &i.op, 2)
			i.c = either(n.c, &i.op, 1)
		case opFMsb:
			i.op, i.a, i.b, i.c = kMsb, must(n.a), must(n.b), must(n.c)
		case opFNma:
			i.op, i.a, i.b = kNma, must(n.a), must(n.b)
			i.c = either(n.c, &i.op, 1)
		case opSelect:
			if !vary(n.a) { // all lanes from one side
				i.op, i.a = kPick, e.slot[n.a]
				i.x = int32(len(e.lists))
				e.lists = append(e.lists, []operand{e.operand(n.b), e.operand(n.c)})
				break
			}
			i.op, i.a = kSelect, e.reg[n.a]
			i.b = either(n.b, &i.op, 2)
			i.c = either(n.c, &i.op, 1)
		case opGather:
			i.op = kGather
			l := []operand{e.operand(n.a)}
			for _, x := range n.list {
				l = append(l, e.operand(x))
			}
			i.x = int32(len(e.lists))
			e.lists = append(e.lists, l)
		case opTex:
			t := texIns{op: n.tex, slot: e.operand(n.tex.slot), dst: [4]int32{-1, -1, -1, -1}}
			for k := range 3 {
				t.coord[k], t.dx[k], t.dy[k] = must(n.tex.coord[k]), must(n.tex.dx[k]), must(n.tex.dy[k])
			}
			t.coord[3] = must(n.tex.coord[3])
			t.ref, t.lod = must(n.tex.ref), must(n.tex.lod)
			any := false
			for k, x := range n.list {
				t.dst[k] = e.reg[x]
				any = any || e.reg[x] >= 0
			}
			if !any {
				continue
			}
			i.op, i.x = kTex, int32(len(e.tex))
			e.tex = append(e.tex, t)
		case opUniDyn:
			i.op, i.a, i.x = kUniDyn, must(n.a), int32(n.imm)
		case opStore, opStoreHalf, opAtomic:
			i.op, i.a, i.b, i.c, i.x = kStore, must(n.a), must(n.b), must(n.c), int32(n.imm)
			if n.op == opStoreHalf {
				i.op = kStoreHalf
			}
			if n.op == opAtomic {
				i.op = kAtomic
				if len(n.list) > 0 {
					// The high half of x holds the replacement register
					// for compare exchange. The low bytes hold block and op.
					i.x |= must(n.list[0]) << 16
				}
			}
		case opBarrier:
			i.op = kBarrier
		case opImageStore:
			var regs []operand
			for _, v := range n.list {
				regs = append(regs, operand(must(v)))
			}
			i.op, i.a, i.x = kImageStore, int32(n.imm), int32(len(e.lists))
			e.lists = append(e.lists, regs)
		case opBlock, opBlockHalf:
			i.op, i.a, i.b, i.x = kBlockDyn, must(n.a), int32(n.b), int32(n.imm)
			if n.op == opBlockHalf {
				i.op = kBlockHalf
			}
		case opFunc:
			i.op, i.a, i.x = kFunc, must(n.a), int32(n.imm)
		default:
			k, ok := plain[n.op]
			if !ok { // rare ones go lane by lane
				k, i.c, i.x = kScalar, must(n.c), int32(n.op)|int32(n.imm)<<8
			}
			i.op, i.a, i.b = k, must(n.a), must(n.b)
		}
		add(i)
	}
	for _, p := range patches {
		e.ins[p.at].x = e.labels[p.label]
	}
}

func must2(e *emitter, v val) int32 {
	if e.classOf(v) != varying {
		panic("webgl: a move's lanes need a register")
	}
	return e.reg[v]
}

// plain are the operations with one kernel, that reads registers.
var plain = map[op]kernel{
	opFNeg: kNeg, opFAbs: kAbs, opFFloor: kFloor, opFFract: kFract, opFSqrt: kSqrt, opFRsq: kRsq, opFExp2: kExp2, opFLog2: kLog2,
	opFSin: kSin, opFCos: kCos, opFAtan2: kAtan2, opF2I: kF2I, opF2U: kF2U, opI2F: kI2F, opU2F: kU2F, opISub: kISub,
	opILt: kILt, opILe: kILe, opULt: kULt, opULe: kULe, opIEq: kIEq, opINe: kINe, opShl: kShl, opShr: kShr, opUShr: kUShr, opDFdx: kDFdx, opDFdy: kDFdy,
}

// compile makes a program's shader ready to run.
func compile(p *shader.Program, s *shader.Shader) (c *code, fail string) {
	defer func() {
		if x := recover(); x != nil {
			if _, ok := x.(complexityLimit); !ok {
				panic(x)
			}
			c, fail = nil, "shader is too complex"
		}
	}()
	b, o, fail := lowerShader(p, s)
	if fail != "" {
		return nil, fail
	}
	c = emit(b, o)
	if s.Fragment {
		c.perSample = s.Special("gl_SampleID") != nil
		for _, v := range p.Varyings[:p.Interpolated] {
			c.perSample = c.perSample || v.Sample
		}
	}
	c.pixelLocal = true
	for _, v := range b.code {
		n := &b.nodes[v]
		switch n.op {
		case opStore, opStoreHalf, opAtomic:
			c.writes = true
		case opImageStore:
			c.writes, c.imageWrites = true, true
			// Casts between signed and unsigned integers preserve the
			// input. A computed x or y requires ordered execution.
			for k, src := range []uint32{inGlobalX, inGlobalY} {
				coord := b.nodes[n.list[k]]
				c.pixelLocal = c.pixelLocal && coord.op == opInput && coord.imm == src
			}
		}
	}
	if c.nregs > 1<<14 {
		return nil, "too many shader registers"
	}
	return c, ""
}
