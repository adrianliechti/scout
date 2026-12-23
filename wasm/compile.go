package wasm

import (
	"encoding/binary"
	"fmt"
)

// The compiler makes one pass over a function: it validates the code and
// turns it into instructions on the slots of the function's frame
// (ops.go). As roomette's compiler of the kernel does with registers, it
// keeps an operand that is a local or a constant as such until something
// needs it in its slot: local.get costs nothing, i32.add of a local and a
// constant is one instruction that reads the local's slot, and the
// instruction that computes a value for local.set writes the local's slot
// directly. Values go to their slots wherever paths meet: at the start of
// a block, before a branch, a call or the end of a block.

const (
	kSlot  = iota // in its slot
	kLocal        // the value of local src, which has not changed since
	kConst        // the constant c (c2: a v128's high half)
)

// An opnd is an entry of the operand stack at compile time.
type opnd struct {
	t    ValType // 0: unknown, under an unreachable instruction
	k    uint8
	home uint32 // the slot of its position on the stack
	src  uint32
	c    uint64
	c2   uint64
}

const (
	cBlock = iota
	cLoop
	cIf
	cElse
	cTryTable
	cTry
	cCatch
	cFunc
)

const (
	fixIns   = iota // the instruction's imm is the target
	fixTable        // an entry of a branch table
	fixCatch        // a catch clause's target
)

type fixup struct {
	kind int
	i, j int
}

// A ctrl is a block, loop, if, try or the function itself.
type ctrl struct {
	kind            uint8
	params, results []ValType
	height          int    // the stack entries below its parameters
	slot            uint32 // where its parameters, and results, go
	unreachable     bool
	dead            bool // entered where the code was unreachable
	start           int  // a loop's first instruction
	fixes           []fixup
	elseAt          int // if: the jump to the else part, -1 if none
	handler         int // the handler of the code directly in it
	try             int // cTry, cCatch: its handler
	hidden          int // cCatch: its hidden slot, -1 until a rethrow needs it
	catchAll        bool
	set             int // how many of compiler.set there were before it
}

func (f *ctrl) labelTypes() []ValType {
	if f.kind == cLoop {
		return f.params
	}
	return f.results
}

type compiler struct {
	m       *Module
	refs    []bool
	d       decoder
	off     int // of the body in the module
	fn      *funcCode
	locals  []ValType
	localAt []uint32 // each local's slot
	base    uint32   // the first slot of the operand stack
	stack   []opnd
	sh      uint32 // the slots the operand stack takes
	maxSh   uint32
	ctrls   []ctrl
	code    []instr
	prod    int // the last instruction, if it put a value on the stack's top
	bound   int // the last target of branches (bind)
	hidden  int
	retFix  []fixup  // catch clauses that return from the function
	unset   []bool   // the locals without a default value that have none yet; nil if there are none
	set     []uint32 // those that code of the open blocks set, in order
	err     error
}

func (m *Module) compileFunc(i int, refs []bool) (*funcCode, error) {
	body := m.codes[i]
	fidx := uint32(m.importedFuncs + i)
	ft := m.funcType(fidx)
	c := &compiler{m: m, refs: refs, d: decoder{b: body.body, types: m.types}, off: body.offset, prod: -1}
	c.fn = &funcCode{typ: ft, index: fidx, code: i}
	c.locals = append(append([]ValType{}, ft.Params...), body.locals...)
	c.localAt = make([]uint32, len(c.locals))
	slot := uint32(0)
	for j, t := range c.locals {
		c.localAt[j] = slot
		slot += uint32(t.slots())
		if j == len(ft.Params)-1 {
			c.fn.paramSlots = int(slot)
		}
		if j >= len(ft.Params) && !defaultable(t) {
			if c.unset == nil {
				c.unset = make([]bool, len(c.locals))
			}
			c.unset[j] = true
		}
	}
	c.fn.zero = ^uint32(0)
	if len(m.mems) > 0 {
		c.fn.zero = slot
		slot++
	}
	c.base = slot
	c.fn.localSlots = int(slot)
	c.fn.resultSlots = slotCount(ft.Results)
	c.ctrls = append(c.ctrls, ctrl{kind: cFunc, results: ft.Results, slot: c.base, elseAt: -1, handler: -1, try: -1, hidden: -1})
	for c.err == nil && len(c.ctrls) > 0 {
		if c.d.eof() {
			c.fail("function body must end with \"end\" opcode")
			break
		}
		c.instr(c.d.byte())
		if c.d.err != nil && c.err == nil {
			c.err = &CompileError{Msg: c.d.err.Msg, Offset: c.off + c.d.err.Offset}
		}
	}
	if c.err == nil && !c.d.eof() {
		c.fail("operators remaining after end of function")
	}
	if c.err != nil {
		return nil, c.err
	}
	if len(c.retFix) > 0 {
		pc := len(c.code)
		c.code = append(c.code, instr{op: opReturn, b: c.base})
		c.maxSh = max(c.maxSh, uint32(c.fn.resultSlots))
		for _, fx := range c.retFix {
			c.fn.handlers[fx.i].catches[fx.j].target = pc
		}
	}
	c.fn.ins = c.code
	c.fn.hiddenBase = int(c.base + c.maxSh)
	c.fn.frameSize = c.fn.hiddenBase + c.hidden
	return c.fn, nil
}

func (c *compiler) fail(format string, args ...any) {
	if c.err == nil {
		c.err = &CompileError{Msg: fmt.Sprintf(format, args...), Offset: c.off + c.d.p}
	}
	c.d.p = len(c.d.b)
}

func (c *compiler) top() *ctrl { return &c.ctrls[len(c.ctrls)-1] }

func (c *compiler) dead() bool {
	f := c.top()
	return f.unreachable || f.dead
}

func (c *compiler) emit(in instr) int {
	c.prod = -1
	if c.dead() {
		return -1
	}
	c.code = append(c.code, in)
	return len(c.code) - 1
}

// emitProd emits an instruction that puts its result, and only that, on
// the stack's top (its slot a).
func (c *compiler) emitProd(in instr) {
	c.prod = c.emit(in)
}

// bind makes the next instruction a target of branches.
func (c *compiler) bind() int {
	c.prod = -1
	c.bound = len(c.code)
	return c.bound
}

func (c *compiler) setUnreachable() {
	f := c.top()
	c.stack = c.stack[:f.height]
	c.sh = f.slot - c.base
	f.unreachable = true
	c.prod = -1
}

// ---------------------------------------------------------------------------
// The operand stack

func (c *compiler) pushOp(e opnd) opnd {
	e.home = c.base + c.sh
	c.stack = append(c.stack, e)
	n := uint32(1)
	if e.t == V128 {
		n = 2
	}
	c.sh += n
	if c.sh > c.maxSh {
		c.maxSh = c.sh
	}
	return e
}

// invert makes the comparison of integers that computed the stack's top, if
// it was the last instruction, its opposite: i32.eqz of it.
func (c *compiler) invert() bool {
	n := len(c.stack)
	if n <= c.top().height || c.stack[n-1].t != I32 || c.stack[n-1].k != kSlot || c.prod < 0 || c.prod != len(c.code)-1 || c.code[c.prod].a != c.stack[n-1].home {
		return false
	}
	p := &c.code[c.prod]
	base := p.op & 0xff00
	switch k := p.op & 0xff; {
	case base != opNum && base != opImm:
		return false
	case k >= 0x46 && k <= 0x4f:
		p.op = base + 0x46 + invertCmp[k-0x46]
	case k >= 0x51 && k <= 0x5a:
		p.op = base + 0x51 + invertCmp[k-0x51]
	default:
		return false
	}
	return true
}

// constTop says whether the stack's top is a constant.
func (c *compiler) constTop() bool {
	n := len(c.stack)
	return n > c.top().height && c.stack[n-1].k == kConst
}

func (c *compiler) push(t ValType) opnd { return c.pushOp(opnd{t: t, k: kSlot}) }

func (c *compiler) pop(want ValType) opnd {
	f := c.top()
	if len(c.stack) == f.height {
		if !f.unreachable {
			if want == 0 {
				c.fail("type mismatch: expected a value, but nothing on stack")
			} else {
				c.fail("type mismatch: expected %s, but nothing on stack", want)
			}
		}
		return opnd{t: want, k: kSlot, home: c.base + c.sh}
	}
	e := c.stack[len(c.stack)-1]
	if want != 0 && e.t != 0 && e.t != want && !matches(e.t, want) {
		c.fail("type mismatch: expected %s, found %s", want, e.t)
	}
	c.stack = c.stack[:len(c.stack)-1]
	if e.t == V128 {
		c.sh -= 2
	} else {
		c.sh--
	}
	if e.t == 0 {
		e.t = want
	}
	return e
}

func (c *compiler) popVals(types []ValType) []opnd {
	vals := make([]opnd, len(types))
	for i := len(types) - 1; i >= 0; i-- {
		vals[i] = c.pop(types[i])
	}
	return vals
}

// use is the slot to read an operand from, putting a constant in its slot.
func (c *compiler) use(e opnd) uint32 {
	switch e.k {
	case kLocal:
		return e.src
	case kConst:
		c.emitConst(e.home, e)
	}
	return e.home
}

func (c *compiler) emitConst(dst uint32, e opnd) {
	if e.t == V128 {
		i := len(c.fn.consts)
		c.fn.consts = append(c.fn.consts, e.c, e.c2)
		c.emit(instr{op: opConst128, a: dst, imm: uint64(i)})
		return
	}
	c.emit(instr{op: opConst, a: dst, imm: e.c})
}

func (c *compiler) emitCopy(dst, src uint32, t ValType) {
	if dst == src {
		return
	}
	op := opCopy
	if t == V128 {
		op = opCopy2
	}
	c.emit(instr{op: op, a: dst, b: src})
}

// moveTo emits what puts e's value in slot dst.
func (c *compiler) moveTo(dst uint32, e opnd) {
	switch e.k {
	case kConst:
		c.emitConst(dst, e)
	case kLocal:
		c.emitCopy(dst, e.src, e.t)
	default:
		c.emitCopy(dst, e.home, e.t)
	}
}

// settleBefore is settle ahead of the last instruction, if that computed a
// condition from above the entry, so that it can become part of the jump
// (condJump).
func (c *compiler) settleBefore(i int) {
	prod := c.prod
	if c.stack[i].k == kSlot || prod < 0 || prod != len(c.code)-1 || c.code[prod].a < c.base+c.sh {
		c.settle(i)
		return
	}
	last := c.code[prod]
	c.code = c.code[:prod]
	c.settle(i)
	c.prod = c.emit(last)
}

// useBefore is use of an operand below cond, ahead of the instruction that
// computed cond if it is the last, so that the two stay together.
func (c *compiler) useBefore(e opnd, cond *opnd) uint32 {
	prod := c.prod
	if e.k != kConst || cond.k != kSlot || prod < 0 || prod != len(c.code)-1 || c.code[prod].a != cond.home || cond.home == e.home {
		return c.use(e)
	}
	last := c.code[prod]
	c.code = c.code[:prod]
	s := c.use(e)
	c.prod = c.emit(last)
	return s
}

// settle puts entry i of the stack in its slot.
func (c *compiler) settle(i int) {
	e := &c.stack[i]
	if e.k == kSlot {
		return
	}
	c.moveTo(e.home, *e)
	e.k = kSlot
}

// settleLocal puts the entries that are the value of the local at slot in
// their slots, before the local changes.
func (c *compiler) settleLocal(slot uint32) {
	for i := range c.stack {
		if c.stack[i].k == kLocal && c.stack[i].src == slot {
			c.settle(i)
		}
	}
}

func (c *compiler) hasLocal(slot uint32) bool {
	for i := range c.stack {
		if c.stack[i].k == kLocal && c.stack[i].src == slot {
			return true
		}
	}
	return false
}

// place puts popped values in their slots, which follow each other.
func (c *compiler) place(vals []opnd) uint32 {
	for _, v := range vals {
		c.moveTo(v.home, v)
	}
	if len(vals) > 0 {
		return vals[0].home
	}
	return c.base + c.sh
}

// transfer copies values to the slots of label f.
func (c *compiler) transfer(f *ctrl, vals []opnd) {
	dst := f.slot
	for _, v := range vals {
		c.moveTo(dst, v)
		dst += uint32(v.t.slots())
	}
}

// ---------------------------------------------------------------------------
// Immediates

func (c *compiler) u32() uint32 { return c.d.u32() }

func (c *compiler) blockType() (params, results []ValType) {
	if c.d.eof() {
		c.fail("unexpected end")
		return
	}
	switch b := c.d.b[c.d.p]; {
	case b == 0x40:
		c.d.p++
		return nil, nil
	case b > 0x40 && b < 0x80: // a value type
		return nil, []ValType{c.d.valType()}
	}
	idx := c.d.sleb(33)
	if idx < 0 || idx >= int64(len(c.m.types)) || c.m.types[idx].kind != defFunc {
		c.fail("unknown type %d", idx)
		return
	}
	t := &c.m.types[idx].fn
	return t.Params, t.Results
}

func (c *compiler) label(l uint32) *ctrl {
	if int(l) >= len(c.ctrls) {
		c.fail("unknown label %d", l)
		return nil
	}
	return &c.ctrls[len(c.ctrls)-1-int(l)]
}

// memarg reads an alignment and an offset, and checks the alignment
// against natural (as log2): not above, or with exact, equal to it.
func (c *compiler) memarg(natural uint32, exact bool) uint64 {
	align := c.u32()
	if align&0x40 != 0 {
		align &^= 0x40
		if mem := c.u32(); mem != 0 || len(c.m.mems) == 0 {
			c.fail("unknown memory %d", mem)
		}
	}
	offset := c.u32()
	if len(c.m.mems) == 0 {
		c.fail("unknown memory 0")
	}
	if exact && align != natural {
		c.fail("invalid alignment; expected %d, found %d", natural, align)
	} else if align > natural {
		c.fail("alignment must not be larger than natural")
	}
	return uint64(offset)
}

// memIndex reads the memory of an instruction, a zero byte.
func (c *compiler) memIndex() {
	if b := c.d.byte(); b != 0 {
		c.fail("zero byte expected")
	} else if len(c.m.mems) == 0 {
		c.fail("unknown memory 0")
	}
}

func (c *compiler) table(x uint32) *TableType {
	if int(x) >= len(c.m.tables) {
		c.fail("unknown table %d", x)
		return &TableType{Elem: FuncRef}
	}
	return &c.m.tables[x].TableType
}

func (c *compiler) needDataCount(x uint32) {
	if !c.m.hasDataCount {
		c.fail("data count section required")
	} else if x >= c.m.dataCount {
		c.fail("unknown data segment %d", x)
	}
}

// ---------------------------------------------------------------------------
// Blocks

// enter starts a block whose parameters are on the stack.
func (c *compiler) enter(kind uint8, params, results []ValType) *ctrl {
	vals := c.popVals(params)
	// below the block the stack keeps no locals: the block may change them
	for i := range c.stack {
		if c.stack[i].k == kLocal {
			c.settle(i)
		}
	}
	height := len(c.stack)
	slot := c.base + c.sh
	for i, v := range vals {
		v.t = params[i]
		c.pushOp(v)
	}
	for i := height; i < len(c.stack); i++ {
		c.settle(i)
	}
	outer := c.top()
	c.ctrls = append(c.ctrls, ctrl{kind: kind, params: params, results: results, height: height, slot: slot,
		dead: outer.unreachable || outer.dead, elseAt: -1, handler: outer.handler, try: -1, hidden: -1, set: len(c.set)})
	return c.top()
}

// endBody checks the results of a block's body and puts them in their
// slots, which are those of the block's results.
func (c *compiler) endBody() {
	f := c.top()
	for _, x := range c.set[f.set:] {
		c.unset[x] = true // what the body set, other ways out of the block may not have
	}
	c.set = c.set[:f.set]
	vals := c.popVals(f.results)
	if len(c.stack) != f.height {
		c.fail("type mismatch: values remaining on stack at end of block")
	}
	if len(c.stack) != f.height {
		c.stack = c.stack[:f.height]
		c.sh = f.slot - c.base
	}
	c.place(vals)
}

// resolve points the branches to block f at pc.
func (c *compiler) resolve(f *ctrl, pc int) {
	for _, fx := range f.fixes {
		switch fx.kind {
		case fixIns:
			c.code[fx.i].imm = uint64(pc)
		case fixTable:
			c.fn.brTables[fx.i][fx.j] = uint32(pc)
		case fixCatch:
			c.fn.handlers[fx.i].catches[fx.j].target = pc
		}
	}
	f.fixes = nil
}

// fixTo makes instruction i a branch to block f.
func (c *compiler) fixTo(f *ctrl, i int) {
	if i < 0 {
		return
	}
	if f.kind == cLoop {
		c.code[i].imm = uint64(f.start)
		return
	}
	f.fixes = append(f.fixes, fixup{kind: fixIns, i: i})
}

// leave ends the top block and pushes its results.
func (c *compiler) leave() {
	f := c.top()
	pc := c.bind()
	c.resolve(f, pc)
	results := f.results
	c.ctrls = c.ctrls[:len(c.ctrls)-1]
	for _, t := range results {
		c.push(t)
	}
}

// invertCmp is the opposite of each comparison (intOps).
var invertCmp = [10]uint16{1, 0, 8, 9, 6, 7, 4, 5, 2, 3}

// testOp is the fused test and branch for in, an i32.and, or 0.
func testOp(in *instr) uint16 {
	switch in.op {
	case opNum + 0x71:
		return opBrTest
	case opImm + 0x71:
		return opBrTest + tstImm
	case opNum + 0x83:
		return opBrTest + tst64
	case opImm + 0x83:
		if int64(in.imm) == int64(int32(in.imm)) {
			return opBrTest + tst64 + tstImm
		}
	}
	return 0
}

// zeroTest removes the last instruction, an eqz, if it is of an and that a
// test can stand for.
func (c *compiler) zeroTest() bool {
	n := len(c.code) - 2
	if n < 0 || c.bound > n {
		return false
	}
	and, eqz := &c.code[n], &c.code[n+1]
	if and.a != eqz.b || eqz.a != eqz.b || testOp(and) == 0 {
		return false
	}
	c.code = c.code[:n+1]
	return true
}

// test makes the last instruction, an and, the fused test op.
func (c *compiler) test(op uint16, invert bool) int {
	p := &c.code[len(c.code)-1]
	p.op = op
	if op&tstImm != 0 {
		p.c = uint32(p.imm)
	}
	if invert {
		p.op |= tstZero
	}
	return len(c.code) - 1
}

// condJump pops nothing: it emits a jump, to be fixed, taken when cond is
// not zero, or with invert when it is. The instruction that computed cond,
// if it is the last, becomes part of the jump.
func (c *compiler) condJump(cond opnd, invert bool) int {
	if cond.k == kSlot && c.prod >= 0 && c.prod == len(c.code)-1 && c.code[c.prod].a == cond.home {
		p := &c.code[c.prod]
		c.prod = -1
		pick := func(op, inverted uint16) int {
			p.op = op
			if invert {
				p.op = inverted
			}
			return len(c.code) - 1
		}
		compare := func(base, k uint16) int { return pick(base+k, base+invertCmp[k]) }
		if t := testOp(p); t != 0 {
			return c.test(t, invert)
		}
		switch op := p.op; {
		case op == opNum+0x45: // i32.eqz
			if c.zeroTest() {
				return c.test(testOp(&c.code[len(c.code)-1]), !invert)
			}
			return pick(opBrIfNot, opBrIf)
		case op == opNum+0x50, op == opRefIsNull: // i64.eqz
			if op != opRefIsNull && c.zeroTest() {
				return c.test(testOp(&c.code[len(c.code)-1]), !invert)
			}
			return pick(opBrIfZero64, opBrIfNonZero64)
		case op >= opNum+0x46 && op <= opNum+0x4f:
			return compare(opBrCmp, op-(opNum+0x46))
		case op >= opImm+0x46 && op <= opImm+0x4f:
			p.c = uint32(p.imm)
			return compare(opBrCmpI, op-(opImm+0x46))
		case op >= opNum+0x51 && op <= opNum+0x5a:
			return compare(opBrCmp64, op-(opNum+0x51))
		case op >= opImm+0x51 && op <= opImm+0x5a && int64(p.imm) == int64(int32(p.imm)):
			p.c = uint32(p.imm)
			return compare(opBrCmp64I, op-(opImm+0x51))
		case op == opRefTest && !deepCast(ValType(p.imm)):
			p.c = uint32(p.imm)
			return pick(opBrOnCast, opBrOnCastFail)
		}
	}
	s := c.use(cond)
	op := opBrIf
	if invert {
		op = opBrIfNot
	}
	return c.emit(instr{op: op, b: s})
}

func (c *compiler) ret(vals []opnd) {
	c.emit(instr{op: opReturn, b: c.place(vals)})
}

func (c *compiler) br(l uint32) {
	f := c.label(l)
	if f == nil {
		return
	}
	vals := c.popVals(f.labelTypes())
	if f.kind == cFunc {
		c.ret(vals)
	} else {
		c.transfer(f, vals)
		c.fixTo(f, c.emit(instr{op: opJmp}))
	}
	c.setUnreachable()
}

func (c *compiler) brIf(l uint32) {
	cond := c.pop(I32)
	c.branchIf(l, func(invert bool) int { return c.condJump(cond, invert) })
}

// branchIf branches to label l, with its values from the stack, where they
// stay, by the jump that jump emits: one that is taken if the branch is, or
// with invert if it is not.
func (c *compiler) branchIf(l uint32, jump func(invert bool) int) {
	f := c.label(l)
	if f == nil {
		return
	}
	types := f.labelTypes()
	vals := c.popVals(types)
	for i, v := range vals {
		v.t = types[i]
		c.pushOp(v)
	}
	n := len(vals)
	if f.kind != cFunc && (n == 0 || c.stack[len(c.stack)-n].home == f.slot) {
		for i := len(c.stack) - n; i < len(c.stack); i++ {
			c.settleBefore(i)
		}
		c.fixTo(f, jump(false))
		return
	}
	skip := jump(true)
	vals = append(vals[:0], c.stack[len(c.stack)-n:]...)
	if f.kind == cFunc {
		c.ret(vals)
	} else {
		c.transfer(f, vals)
		c.fixTo(f, c.emit(instr{op: opJmp}))
	}
	if skip >= 0 {
		c.code[skip].imm = uint64(c.bind())
	}
}

func (c *compiler) brTable() {
	n := c.d.count(1)
	labels := make([]uint32, n+1)
	for i := range labels {
		labels[i] = c.u32()
	}
	idx := c.pop(I32)
	if c.err != nil {
		return
	}
	def := c.label(labels[n])
	if def == nil {
		return
	}
	arity := len(def.labelTypes())
	f := c.top()
	for _, l := range labels {
		t := c.label(l)
		if t == nil {
			return
		}
		types := t.labelTypes()
		if len(types) != arity {
			c.fail("type mismatch: br_table targets have different arities")
			return
		}
		for i, ty := range types {
			j := len(c.stack) - arity + i
			if j < f.height {
				if !f.unreachable {
					c.fail("type mismatch: br_table expected %s, but nothing on stack", ty)
				}
				continue
			}
			if e := c.stack[j].t; e != 0 && !matches(e, ty) {
				c.fail("type mismatch: br_table expected %s, found %s", ty, e)
			}
		}
	}
	vals := c.popVals(def.labelTypes())
	for i := range vals {
		c.moveTo(vals[i].home, vals[i])
		vals[i].k = kSlot
	}
	s := c.use(idx)
	ti := len(c.fn.brTables)
	c.fn.brTables = append(c.fn.brTables, make([]uint32, len(labels)))
	if c.emit(instr{op: opBrTable, b: s, imm: uint64(ti)}) >= 0 {
		stubs := map[uint32]int{}
		for j, l := range labels {
			t := c.label(l)
			if t.kind != cFunc && (arity == 0 || vals[0].home == t.slot) {
				if t.kind == cLoop {
					c.fn.brTables[ti][j] = uint32(t.start)
				} else {
					t.fixes = append(t.fixes, fixup{kind: fixTable, i: ti, j: j})
				}
				continue
			}
			if pc, ok := stubs[l]; ok {
				c.fn.brTables[ti][j] = uint32(pc)
				continue
			}
			pc := c.bind()
			stubs[l] = pc
			c.fn.brTables[ti][j] = uint32(pc)
			if t.kind == cFunc {
				c.ret(vals)
			} else {
				c.transfer(t, vals)
				c.fixTo(t, c.emit(instr{op: opJmp}))
			}
		}
	}
	c.setUnreachable()
}

// ---------------------------------------------------------------------------
// Instructions

func (c *compiler) localIdx() (uint32, bool) {
	x := c.u32()
	if int(x) >= len(c.locals) {
		c.fail("unknown local %d", x)
		return 0, false
	}
	return x, true
}

func (c *compiler) setLocal(x uint32, tee bool) {
	t := c.locals[x]
	slot := c.localAt[x]
	e := c.pop(t)
	if c.unset != nil && c.unset[x] {
		c.unset[x] = false
		c.set = append(c.set, x)
	}
	if e.k == kSlot && c.prod >= 0 && c.prod == len(c.code)-1 && c.code[c.prod].a == e.home && !c.hasLocal(slot) {
		c.code[c.prod].a = slot
		c.prod = -1
	} else {
		c.settleLocal(slot)
		c.moveTo(slot, e)
	}
	if tee {
		if e.k == kConst {
			e.t = t
			c.pushOp(e)
		} else {
			c.pushOp(opnd{t: t, k: kLocal, src: slot})
		}
	}
}

func (c *compiler) call(t *FuncType, op uint16, imm uint64, idx *opnd, table uint32) {
	var is uint32
	if idx != nil {
		// the index's slot is above the arguments
		is = c.use(*idx)
	}
	vals := c.popVals(t.Params)
	a := c.place(vals)
	c.emit(instr{op: op, a: a, b: is, c: table, imm: imm})
	if op == opReturnCall || op == opReturnCallIndirect || op == opReturnCallRef {
		c.setUnreachable()
		return
	}
	for _, r := range t.Results {
		c.push(r)
	}
}

func (c *compiler) tailCallType(t *FuncType) {
	if !matchAll(t.Results, c.fn.typ.Results) {
		c.fail("type mismatch: tail call's results differ from the function's")
	}
}

func (c *compiler) unary(op uint16, in, out ValType) {
	x := c.pop(in)
	s := c.use(x)
	r := c.push(out)
	c.emitProd(instr{op: op, a: r.home, b: s})
}

// commutes says what a comparison becomes with its operands swapped.
var commutes = map[byte]byte{
	0x46: 0x46, 0x47: 0x47, 0x48: 0x4a, 0x49: 0x4b, 0x4a: 0x48, 0x4b: 0x49, 0x4c: 0x4e, 0x4d: 0x4f, 0x4e: 0x4c, 0x4f: 0x4d,
	0x51: 0x51, 0x52: 0x52, 0x53: 0x55, 0x54: 0x56, 0x55: 0x53, 0x56: 0x54, 0x57: 0x59, 0x58: 0x5a, 0x59: 0x57, 0x5a: 0x58,
	0x6a: 0x6a, 0x6c: 0x6c, 0x71: 0x71, 0x72: 0x72, 0x73: 0x73,
	0x7c: 0x7c, 0x7e: 0x7e, 0x83: 0x83, 0x84: 0x84, 0x85: 0x85,
}

func (c *compiler) binary(wop byte, in, out ValType) {
	y := c.pop(in)
	x := c.pop(in)
	switch {
	case wop == 0x6b && y.k == kConst: // i32.sub of a constant: add its negation
		wop, y.c = 0x6a, uint64(uint32(-int32(uint32(y.c))))
	case wop == 0x7d && y.k == kConst:
		wop, y.c = 0x7c, uint64(-int64(y.c))
	}
	if x.k == kConst && y.k != kConst && hasImm[wop] {
		if w, ok := commutes[wop]; ok {
			wop, x, y = w, y, x
		}
	}
	if y.k == kConst && hasImm[wop] {
		s := c.use(x)
		r := c.push(out)
		c.emitProd(instr{op: opImm + uint16(wop), a: r.home, b: s, imm: y.c})
		return
	}
	sx := c.use(x)
	sy := c.use(y)
	r := c.push(out)
	c.emitProd(instr{op: opNum + uint16(wop), a: r.home, b: sx, c: sy})
}

// numSig is the signature of each numeric instruction 0x45 to 0xc4: its
// operands and its result (in2 0 for one operand).
var numSig [256]struct{ in1, in2, out ValType }

func init() {
	set := func(from, to byte, in1, in2, out ValType) {
		for op := int(from); op <= int(to); op++ {
			numSig[op].in1, numSig[op].in2, numSig[op].out = in1, in2, out
		}
	}
	set(0x45, 0x45, I32, 0, I32)
	set(0x46, 0x4f, I32, I32, I32)
	set(0x50, 0x50, I64, 0, I32)
	set(0x51, 0x5a, I64, I64, I32)
	set(0x5b, 0x60, F32, F32, I32)
	set(0x61, 0x66, F64, F64, I32)
	set(0x67, 0x69, I32, 0, I32)
	set(0x6a, 0x78, I32, I32, I32)
	set(0x79, 0x7b, I64, 0, I64)
	set(0x7c, 0x8a, I64, I64, I64)
	set(0x8b, 0x91, F32, 0, F32)
	set(0x92, 0x98, F32, F32, F32)
	set(0x99, 0x9f, F64, 0, F64)
	set(0xa0, 0xa6, F64, F64, F64)
	set(0xa7, 0xa7, I64, 0, I32)
	set(0xa8, 0xa9, F32, 0, I32)
	set(0xaa, 0xab, F64, 0, I32)
	set(0xac, 0xad, I32, 0, I64)
	set(0xae, 0xaf, F32, 0, I64)
	set(0xb0, 0xb1, F64, 0, I64)
	set(0xb2, 0xb3, I32, 0, F32)
	set(0xb4, 0xb5, I64, 0, F32)
	set(0xb6, 0xb6, F64, 0, F32)
	set(0xb7, 0xb8, I32, 0, F64)
	set(0xb9, 0xba, I64, 0, F64)
	set(0xbb, 0xbb, F32, 0, F64)
	set(0xbc, 0xbc, F32, 0, I32)
	set(0xbd, 0xbd, F64, 0, I64)
	set(0xbe, 0xbe, I32, 0, F32)
	set(0xbf, 0xbf, I64, 0, F64)
	set(0xc0, 0xc1, I32, 0, I32)
	set(0xc2, 0xc4, I64, 0, I64)
}

// The loads and stores: the type of the value and its natural alignment.
var memOps = [...]struct {
	t     ValType
	align uint32
}{
	0x28 - 0x28: {I32, 2}, 0x29 - 0x28: {I64, 3}, 0x2a - 0x28: {F32, 2}, 0x2b - 0x28: {F64, 3},
	0x2c - 0x28: {I32, 0}, 0x2d - 0x28: {I32, 0}, 0x2e - 0x28: {I32, 1}, 0x2f - 0x28: {I32, 1},
	0x30 - 0x28: {I64, 0}, 0x31 - 0x28: {I64, 0}, 0x32 - 0x28: {I64, 1}, 0x33 - 0x28: {I64, 1}, 0x34 - 0x28: {I64, 2}, 0x35 - 0x28: {I64, 2},
	0x36 - 0x28: {I32, 2}, 0x37 - 0x28: {I64, 3}, 0x38 - 0x28: {F32, 2}, 0x39 - 0x28: {F64, 3},
	0x3a - 0x28: {I32, 0}, 0x3b - 0x28: {I32, 1}, 0x3c - 0x28: {I64, 0}, 0x3d - 0x28: {I64, 1}, 0x3e - 0x28: {I64, 2},
}

func (c *compiler) instr(op byte) {
	switch {
	case op >= 0x45 && op <= 0xc4:
		sig := numSig[op]
		switch {
		case op == 0xad || op >= 0xbc && op <= 0xbf && c.constTop():
			// i64.extend_i32_u changes nothing of the bits, as an i32 is
			// kept zero-extended, nor does the reinterpretation of a
			// constant; that of another value is a copy, which may be from
			// one kind of register to another
			e := c.pop(sig.in1)
			e.t = sig.out
			c.pushOp(e)
		case op == 0x45 && c.invert():
		case op == 0xa7:
			c.unary(opWrap, I64, I32)
		case sig.in2 == 0:
			c.unary(opNum+uint16(op), sig.in1, sig.out)
		default:
			c.binary(op, sig.in1, sig.out)
		}
		return
	case op >= 0x28 && op <= 0x35:
		mo := memOps[op-0x28]
		off := c.memarg(mo.align, false)
		c.load(opNum+uint16(op), mo.t, off)
		return
	case op >= 0x36 && op <= 0x3e:
		mo := memOps[op-0x28]
		off := c.memarg(mo.align, false)
		v := c.pop(mo.t)
		sx, off := c.address(off)
		c.emit(instr{op: opNum + uint16(op), b: sx, c: c.use(v), imm: off})
		return
	}
	switch op {
	case 0x00: // unreachable
		c.emit(instr{op: opUnreachable})
		c.setUnreachable()
	case 0x01: // nop
	case 0x02: // block
		p, r := c.blockType()
		c.enter(cBlock, p, r)
	case 0x03: // loop
		p, r := c.blockType()
		f := c.enter(cLoop, p, r)
		f.start = c.bind()
		c.emit(instr{op: opCheck})
	case 0x04: // if
		p, r := c.blockType()
		cond := c.pop(I32)
		vals := c.popVals(p)
		// both paths need the stack below in its slots
		for i := range c.stack {
			if c.stack[i].k == kLocal {
				c.settle(i)
			}
		}
		for _, v := range vals {
			c.pushOp(v)
		}
		for i := len(c.stack) - len(vals); i < len(c.stack); i++ {
			c.settle(i)
		}
		at := c.condJump(cond, true)
		f := c.enter(cIf, p, r)
		f.elseAt = at
	case 0x05: // else
		f := c.top()
		if f.kind != cIf {
			c.fail("else does not match an if")
			return
		}
		c.endBody()
		c.fixTo(f, c.emit(instr{op: opJmp}))
		pc := c.bind()
		if f.elseAt >= 0 {
			c.code[f.elseAt].imm = uint64(pc)
		}
		f.elseAt = -1
		f.kind = cElse
		f.unreachable = false
		for _, t := range f.params {
			c.push(t)
		}
	case 0x06: // try (legacy exception handling)
		p, r := c.blockType()
		f := c.enter(cTry, p, r)
		c.startHandler(f)
	case 0x07, 0x19: // catch, catch_all
		f := c.top()
		if f.kind != cTry && f.kind != cCatch {
			c.fail("catch does not match a try")
			return
		}
		tag := -1
		var params []ValType
		if op == 0x07 {
			x := c.u32()
			if int(x) >= len(c.m.tags) {
				c.fail("unknown tag %d", x)
				return
			}
			tag, params = int(x), c.m.tagType(int(x)).Params
		}
		if f.catchAll {
			c.fail("catch after catch_all")
			return
		}
		f.catchAll = op == 0x19
		c.endBody()
		c.fixTo(f, c.emit(instr{op: opJmp}))
		h := &c.fn.handlers[f.try]
		if f.kind == cTry {
			h.end = len(c.code)
		}
		h.catches = append(h.catches, catchClause{tag: tag, target: c.bind(), dst: f.slot})
		f.kind = cCatch
		f.unreachable = false
		f.handler = h.parent
		for _, t := range params {
			c.push(t)
		}
	case 0x18: // delegate
		f := c.top()
		if f.kind != cTry {
			c.fail("delegate does not match a try")
			return
		}
		l := c.u32()
		if int(l) >= len(c.ctrls)-1 {
			c.fail("unknown label %d", l)
			return
		}
		c.endBody()
		h := &c.fn.handlers[f.try]
		h.end = len(c.code)
		h.delegate = true
		h.next = c.ctrls[len(c.ctrls)-2-int(l)].handler
		c.leave()
	case 0x09: // rethrow
		f := c.label(c.u32())
		if f == nil {
			return
		}
		if f.kind != cCatch {
			c.fail("rethrow does not refer to a catch block")
			return
		}
		if f.hidden < 0 {
			f.hidden = c.hidden
			c.hidden++
			c.fn.handlers[f.try].hidden = f.hidden
		}
		c.emit(instr{op: opRethrow, imm: uint64(f.hidden)})
		c.setUnreachable()
	case 0x08: // throw
		x := c.u32()
		if int(x) >= len(c.m.tags) {
			c.fail("unknown tag %d", x)
			return
		}
		vals := c.popVals(c.m.tagType(int(x)).Params)
		c.emit(instr{op: opThrow, a: c.place(vals), imm: uint64(x)})
		c.setUnreachable()
	case 0x0a: // throw_ref
		e := c.pop(ExnRef)
		c.emit(instr{op: opThrowRef, b: c.use(e)})
		c.setUnreachable()
	case 0x1f: // try_table
		c.tryTable()
	case 0x0b: // end
		f := c.top()
		switch f.kind {
		case cIf:
			if !matchAll(f.params, f.results) {
				c.fail("type mismatch: if without else must have equal parameters and results")
				return
			}
		case cTryTable, cTry:
			c.fn.handlers[f.try].end = len(c.code)
		case cFunc:
			vals := c.popVals(f.results)
			if len(c.stack) != 0 {
				c.fail("type mismatch: values remaining on stack at end of function")
				return
			}
			c.ret(vals)
			c.ctrls = c.ctrls[:0]
			return
		}
		c.endBody()
		if f.kind == cIf && f.elseAt >= 0 {
			// without else: the else part is the parameters, already in place
			f.fixes = append(f.fixes, fixup{kind: fixIns, i: f.elseAt})
		}
		c.leave()
	case 0x0c: // br
		c.br(c.u32())
	case 0x0d: // br_if
		c.brIf(c.u32())
	case 0x0e: // br_table
		c.brTable()
	case 0x0f: // return
		vals := c.popVals(c.fn.typ.Results)
		c.ret(vals)
		c.setUnreachable()
	case 0x10, 0x12: // call, return_call
		x := c.u32()
		if int(x) >= len(c.m.funcs) {
			c.fail("unknown function %d", x)
			return
		}
		t := c.m.funcType(x)
		o := opCall
		if op == 0x12 {
			c.tailCallType(t)
			o = opReturnCall
		}
		c.call(t, o, uint64(x), nil, 0)
	case 0x11, 0x13: // call_indirect, return_call_indirect
		ti := c.u32()
		table := c.u32()
		t := c.funcType(ti)
		if t == nil {
			return
		}
		if tt := c.table(table); !matches(tt.Elem, FuncRef) {
			c.fail("type mismatch: call_indirect on a table of %s", tt.Elem)
			return
		}
		o := opCallIndirect
		if op == 0x13 {
			c.tailCallType(&t.fn)
			o = opReturnCallIndirect
		}
		idx := c.pop(I32)
		c.call(&t.fn, o, uint64(t.id), &idx, table)
	case 0x14, 0x15: // call_ref, return_call_ref
		t := c.funcType(c.u32())
		if t == nil {
			return
		}
		o := opCallRef
		if op == 0x15 {
			c.tailCallType(&t.fn)
			o = opReturnCallRef
		}
		f := c.pop(t.ref(true))
		c.call(&t.fn, o, uint64(t.id), &f, 0)
	case 0x1a: // drop
		c.pop(0)
	case 0x1b, 0x1c: // select
		var t ValType
		if op == 0x1c {
			if n := c.u32(); n != 1 {
				c.fail("invalid result arity of select")
				return
			}
			t = c.d.valType()
		}
		cond := c.pop(I32)
		y := c.pop(t)
		x := c.pop(t)
		if op == 0x1b {
			if x.t.IsRef() || y.t.IsRef() {
				c.fail("type mismatch: select without a type on references")
				return
			}
			if x.t != 0 && y.t != 0 && x.t != y.t {
				c.fail("type mismatch: select of %s and %s", x.t, y.t)
				return
			}
			t = x.t
			if t == 0 {
				t = y.t
			}
		}
		sx, sy := c.useBefore(x, &cond), c.useBefore(y, &cond)
		sc := c.use(cond)
		r := c.push(t)
		o := opSelect
		if t == V128 {
			o = opSelect2
		}
		c.emitProd(instr{op: o, a: r.home, b: sx, c: sy, imm: uint64(sc)})
	case 0x20: // local.get
		if x, ok := c.localIdx(); ok {
			if c.unset != nil && c.unset[x] {
				c.fail("uninitialized non-defaultable local: %d", x)
				return
			}
			c.pushOp(opnd{t: c.locals[x], k: kLocal, src: c.localAt[x]})
		}
	case 0x21, 0x22: // local.set, local.tee
		if x, ok := c.localIdx(); ok {
			c.setLocal(x, op == 0x22)
		}
	case 0x23: // global.get
		x := c.u32()
		if int(x) >= len(c.m.globals) {
			c.fail("unknown global %d", x)
			return
		}
		t := c.m.globals[x].Type
		r := c.push(t)
		o := opGlobalGet
		if t == V128 {
			o = opGlobalGet2
		}
		c.emitProd(instr{op: o, a: r.home, imm: uint64(x)})
	case 0x24: // global.set
		x := c.u32()
		if int(x) >= len(c.m.globals) {
			c.fail("unknown global %d", x)
			return
		}
		g := c.m.globals[x]
		if !g.Mutable {
			c.fail("global is immutable")
			return
		}
		e := c.pop(g.Type)
		o := opGlobalSet
		if g.Type == V128 {
			o = opGlobalSet2
		}
		c.emit(instr{op: o, b: c.use(e), imm: uint64(x)})
	case 0x25: // table.get
		x := c.u32()
		t := c.table(x)
		c.unaryImm(opTableGet, I32, t.Elem, uint64(x))
	case 0x26: // table.set
		x := c.u32()
		t := c.table(x)
		v := c.pop(t.Elem)
		i := c.pop(I32)
		si := c.use(i)
		c.emit(instr{op: opTableSet, b: si, c: c.use(v), imm: uint64(x)})
	case 0x3f: // memory.size
		c.memIndex()
		r := c.push(I32)
		c.emitProd(instr{op: opNum + 0x3f, a: r.home})
	case 0x40: // memory.grow
		c.memIndex()
		c.unary(opNum+0x40, I32, I32)
	case 0x41:
		c.pushOp(opnd{t: I32, k: kConst, c: uint64(uint32(c.d.sleb(32)))})
	case 0x42:
		c.pushOp(opnd{t: I64, k: kConst, c: uint64(c.d.sleb(64))})
	case 0x43:
		if b := c.d.bytes(4); b != nil {
			c.pushOp(opnd{t: F32, k: kConst, c: uint64(binary.LittleEndian.Uint32(b))})
		}
	case 0x44:
		if b := c.d.bytes(8); b != nil {
			c.pushOp(opnd{t: F64, k: kConst, c: binary.LittleEndian.Uint64(b)})
		}
	case 0xd0: // ref.null
		t := c.d.heapType()
		c.pushOp(opnd{t: t, k: kConst})
	case 0xd1: // ref.is_null
		s := c.use(c.popRef())
		r := c.push(I32)
		c.emitProd(instr{op: opRefIsNull, a: r.home, b: s})
	case 0xd2: // ref.func
		x := c.u32()
		if int(x) >= len(c.m.funcs) {
			c.fail("unknown function %d", x)
			return
		}
		if !c.refs[x] {
			c.fail("undeclared function reference")
			return
		}
		r := c.push(c.m.types[c.m.funcs[x]].ref(false))
		c.emitProd(instr{op: opRefFunc, a: r.home, imm: uint64(x)})
	case 0xd3: // ref.eq
		c.binary(0x51, EqRef, I32)
	case 0xd4: // ref.as_non_null
		e := c.popRef()
		c.checkNull(e)
		e.t = e.t.NonNull()
		c.pushOp(e)
	case 0xd5: // br_on_null
		l := c.u32()
		e := c.popRef()
		c.branchIf(l, func(invert bool) int { return c.nullJump(e, !invert) })
		e.t = e.t.NonNull()
		c.pushOp(e)
	case 0xd6: // br_on_non_null
		l := c.u32()
		e := c.popRef()
		t := e.t
		e.t = e.t.NonNull()
		c.pushOp(e)
		c.branchIf(l, func(invert bool) int {
			e := c.stack[len(c.stack)-1]
			e.t = t
			return c.nullJump(e, invert)
		})
		c.pop(0)
	case 0xfb:
		c.prefixFB(c.u32())
	case 0xfc:
		c.prefixFC(c.u32())
	case 0xfd:
		c.simd(c.u32())
	case 0xfe:
		c.atomic(c.u32())
	default:
		c.d.p--
		c.fail("invalid opcode 0x%x", op)
	}
}

// address pops the address of an access and gives its slot and the offset:
// one that is constant is all in the offset.
func (c *compiler) address(off uint64) (slot uint32, offset uint64) {
	x := c.pop(I32)
	if x.k == kConst {
		return c.fn.zero, off + uint64(uint32(x.c))
	}
	return c.use(x), off
}

// load emits a load of a value of type t.
func (c *compiler) load(op uint16, t ValType, off uint64) {
	s, off := c.address(off)
	r := c.push(t)
	c.emitProd(instr{op: op, a: r.home, b: s, imm: off})
}

func (c *compiler) unaryImm(op uint16, in, out ValType, imm uint64) {
	x := c.pop(in)
	s := c.use(x)
	r := c.push(out)
	c.emitProd(instr{op: op, a: r.home, b: s, imm: imm})
}

func (c *compiler) startHandler(f *ctrl) {
	hi := len(c.fn.handlers)
	c.fn.handlers = append(c.fn.handlers, handler{start: c.bind(), parent: f.handler, next: -1, hidden: -1})
	f.try = hi
	f.handler = hi
}

func (c *compiler) tryTable() {
	p, r := c.blockType()
	n := c.d.count(2)
	type clause struct {
		kind byte
		tag  int
		l    uint32
	}
	clauses := make([]clause, n)
	for i := range clauses {
		cl := &clauses[i]
		cl.kind = c.d.byte()
		cl.tag = -1
		if cl.kind > 3 {
			c.fail("invalid catch kind %d", cl.kind)
			return
		}
		if cl.kind <= 1 {
			x := c.u32()
			if int(x) >= len(c.m.tags) {
				c.fail("unknown tag %d", x)
				return
			}
			cl.tag = int(x)
		}
		cl.l = c.u32()
		f := c.label(cl.l)
		if f == nil {
			return
		}
		var want []ValType
		if cl.tag >= 0 {
			want = append(want, c.m.tagType(cl.tag).Params...)
		}
		if cl.kind == 1 || cl.kind == 3 {
			want = append(want, ExnRef.NonNull())
		}
		if !matchAll(want, f.labelTypes()) {
			c.fail("type mismatch: catch's values do not match its label")
			return
		}
	}
	if c.err != nil {
		return
	}
	depth := len(c.ctrls)
	f := c.enter(cTryTable, p, r)
	c.startHandler(f)
	hi := f.try
	for _, cl := range clauses {
		t := &c.ctrls[depth-1-int(cl.l)]
		cc := catchClause{tag: cl.tag, ref: cl.kind == 1 || cl.kind == 3, dst: t.slot}
		j := len(c.fn.handlers[hi].catches)
		c.fn.handlers[hi].catches = append(c.fn.handlers[hi].catches, cc)
		switch t.kind {
		case cLoop:
			c.fn.handlers[hi].catches[j].target = t.start
		case cFunc:
			c.retFix = append(c.retFix, fixup{kind: fixCatch, i: hi, j: j})
		default:
			t.fixes = append(t.fixes, fixup{kind: fixCatch, i: hi, j: j})
		}
	}
}

func (c *compiler) prefixFC(sub uint32) {
	switch {
	case sub <= 7: // trunc_sat
		in := [...]ValType{F32, F32, F64, F64, F32, F32, F64, F64}[sub]
		out := I32
		if sub >= 4 {
			out = I64
		}
		c.unary(opFC+uint16(sub), in, out)
		return
	}
	switch sub {
	case 8: // memory.init
		x := c.u32()
		c.needDataCount(x)
		c.memIndex()
		c.three(opMemoryInit, I32, I32, I32, uint64(x))
	case 9: // data.drop
		x := c.u32()
		c.needDataCount(x)
		c.emit(instr{op: opDataDrop, imm: uint64(x)})
	case 10: // memory.copy
		c.memIndex()
		c.memIndex()
		c.three(opMemoryCopy, I32, I32, I32, 0)
	case 11: // memory.fill
		c.memIndex()
		c.three(opMemoryFill, I32, I32, I32, 0)
	case 12: // table.init
		e := c.u32()
		x := c.u32()
		if int(e) >= len(c.m.elems) {
			c.fail("unknown element segment %d", e)
			return
		}
		if t := c.table(x); !matches(c.m.elems[e].typ, t.Elem) {
			c.fail("type mismatch: element segment of %s in a table of %s", c.m.elems[e].typ, t.Elem)
			return
		}
		c.three(opTableInit, I32, I32, I32, uint64(x)<<32|uint64(e))
	case 13: // elem.drop
		e := c.u32()
		if int(e) >= len(c.m.elems) {
			c.fail("unknown element segment %d", e)
			return
		}
		c.emit(instr{op: opElemDrop, imm: uint64(e)})
	case 14: // table.copy
		dst, src := c.u32(), c.u32()
		td, ts := c.table(dst), c.table(src)
		if !matches(ts.Elem, td.Elem) {
			c.fail("type mismatch: table.copy from %s to %s", ts.Elem, td.Elem)
			return
		}
		c.three(opTableCopy, I32, I32, I32, uint64(dst)<<32|uint64(src))
	case 15: // table.grow
		x := c.u32()
		t := c.table(x)
		n := c.pop(I32)
		v := c.pop(t.Elem)
		sv := c.use(v)
		sn := c.use(n)
		r := c.push(I32)
		c.emitProd(instr{op: opTableGrow, a: r.home, b: sv, c: sn, imm: uint64(x)})
	case 16: // table.size
		x := c.u32()
		c.table(x)
		r := c.push(I32)
		c.emitProd(instr{op: opTableSize, a: r.home, imm: uint64(x)})
	case 17: // table.fill
		x := c.u32()
		t := c.table(x)
		c.three(opTableFill, I32, t.Elem, I32, uint64(x))
	default:
		c.fail("invalid opcode 0xfc %d", sub)
	}
}

// three emits an instruction of three operands and no result.
func (c *compiler) three(op uint16, ta, tb, tc ValType, imm uint64) {
	z := c.pop(tc)
	y := c.pop(tb)
	x := c.pop(ta)
	sx := c.use(x)
	sy := c.use(y)
	c.emit(instr{op: op, a: sx, b: sy, c: c.use(z), imm: imm})
}

// The atomic instructions of prefix 0xfe: the type of their value and
// their natural alignment, by sub-opcode.
func atomicShape(sub uint32) (t ValType, align uint32, ok bool) {
	switch {
	case sub == 0 || sub == 1:
		return I32, 2, true
	case sub == 2:
		return I64, 3, true
	case sub >= 0x10 && sub <= 0x4e:
		v := (sub - 0x10) % 7
		if sub >= 0x1e {
			v = (sub - 0x1e) % 7
		}
		return [...]ValType{I32, I64, I32, I32, I64, I64, I64}[v], [...]uint32{2, 3, 0, 1, 0, 1, 2}[v], true
	}
	return 0, 0, false
}

func (c *compiler) atomic(sub uint32) {
	if sub == 3 { // atomic.fence
		if c.d.byte() != 0 {
			c.fail("invalid atomic.fence")
		}
		return
	}
	t, align, ok := atomicShape(sub)
	if !ok || sub > 0x02 && sub < 0x10 {
		c.fail("invalid opcode 0xfe %d", sub)
		return
	}
	off := c.memarg(align, true)
	o := opAtomic + uint16(sub)
	switch {
	case sub == 0: // memory.atomic.notify
		n := c.pop(I32)
		x := c.pop(I32)
		sx := c.use(x)
		sn := c.use(n)
		r := c.push(I32)
		c.emitProd(instr{op: o, a: r.home, b: sx, c: sn, imm: off})
	case sub == 1 || sub == 2: // memory.atomic.wait32, wait64
		vals := c.popVals([]ValType{I32, t, I64})
		at := c.place(vals)
		r := c.push(I32)
		c.emitProd(instr{op: o, a: r.home, b: at, imm: off})
	case sub <= 0x16: // loads
		c.unaryImm(o, I32, t, off)
	case sub <= 0x1d: // stores
		v := c.pop(t)
		x := c.pop(I32)
		sx := c.use(x)
		c.emit(instr{op: o, b: sx, c: c.use(v), imm: off})
	case sub <= 0x47: // read-modify-write
		v := c.pop(t)
		x := c.pop(I32)
		sx := c.use(x)
		sv := c.use(v)
		r := c.push(t)
		c.emitProd(instr{op: o, a: r.home, b: sx, c: sv, imm: off})
	default: // cmpxchg
		vals := c.popVals([]ValType{I32, t, t})
		at := c.place(vals)
		r := c.push(t)
		c.emitProd(instr{op: o, a: r.home, b: at, imm: off})
	}
}
