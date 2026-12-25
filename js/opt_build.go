//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"cmp"
	"math"
	"slices"
)

// # From bytecode to the graph
//
// The builder goes through the bytecode once in the order in which it runs,
// with the values of the variables and operands at hand. Where paths meet
// with different values it makes a phi. It takes the facts along that it
// knows on the way: what a value has turned out to be, and what is in memory.
//
// Of a loop it does not know the end when it gets there. It takes it that
// the loop changes nothing, and notes what it does change after all
// (loopNotes); then it begins again, with the notes, until they are complete.
//
// A loop that begins with a jump to its test has that twice in the graph,
// before the loop and at its end: what the test is in is no loop as long as
// the code has not come by the loop's first instruction.

// An inlineFrame is a call of a function in the graph: the one that is
// compiled, or one in place of a call.
type inlineFrame struct {
	fc    *funcCode
	inst  *codeInst
	sites []feedback
	info  *codeInfo
	up    *inlineFrame
	call  *state // of up, at the call
	// at is where its variables and operands are in the frame, if any have to
	// be there. Before them are its this, and the function.
	at       int
	this, fn *value
	// args are its arguments. They are on the stack of up unless own is set,
	// which has Go make them if the code gives up.
	args []*value
	own  bool
	// object is what the function makes that is in place of a new.
	object *madeObject
	// often is how often it runs each time that the graph's function does.
	often float64
}

// codeInfo is what the optimizer has to know of the bytecode of a function.
type codeInfo struct {
	leader []bool
	depth  []int32
	spans  []*span
	live   [][]uint64
	tries  []*handler // nil if there are none
	// before has for each leader the leader of the block that alone leads
	// there, or -1.
	before []int32
	never  bool
}

// A span is a loop in the bytecode: from its first instruction to the last
// one that jumps back there.
type span struct {
	head, end int32
	writes    []bool // the variables that it assigns to
}

// A region is a place in the graph for the instructions of a span: one time
// that the code gets there from outside.
type region struct {
	up   *region
	span *span
	loop *loop
}

// An edge is a way to get to an instruction.
type edge struct {
	from   *block
	locals []*value
	stack  []*value
	facts  facts
}

type target struct {
	in *region
	pc int32
}

// before says that the graph has a's code before b's.
func (a target) before(b target) bool { return slices.Compare(a.order(nil), b.order(nil)) < 0 }

func (a target) order(o []int32) []int32 {
	if a.in != nil {
		o = target{a.in.up, a.in.span.end}.order(o)
		o[len(o)-1]++
	}
	return append(o, 2*a.pc)
}

// facts are what the builder knows at a place of the graph.
type facts struct {
	better map[*value]*value // other ones that are the same value
	mem    map[memKey2]*value
	home   []*value // what is in the frame
	// fresh has the new objects that nothing else knows.
	fresh freshMap
}

type memKey2 struct {
	place2
	base  *value
	index *value
	off   int64
}

func (f facts) homeAt(i int) *value {
	if i >= len(f.home) {
		return nil
	}
	return f.home[i]
}

func (f facts) clone() facts {
	c := facts{better: make(map[*value]*value, len(f.better)+4), mem: make(map[memKey2]*value, len(f.mem)+4), home: slices.Clone(f.home), fresh: f.fresh}
	for k, v := range f.better {
		c.better[k] = v
	}
	for k, v := range f.mem {
		c.mem[k] = v
	}
	return c
}

// loopNotes is what is known of a loop from building it before.
type loopNotes struct {
	vars  map[int]*loopVar // by the place in the state
	kills kills
	// stores are the places in the frame that it stores to, again those to
	// which it does something else than the value that they had before.
	stores, again map[int]bool
	loseFresh     bool // a loop entry object can escape or change shape
	fields        []loopField
}

type loopVar struct {
	typ   vtype
	level uint8
}

// kills are what changes in memory.
type kills struct {
	all    bool
	shapes map[int64]bool
	slots  map[int64]bool
	kinds  uint32 // of memKind, all of it
}

func (k *kills) has(p place2) bool {
	switch {
	case p.what == memFixed:
		return false
	case k.all || k.kinds&(1<<p.what) != 0:
		return true
	case p.what == memShape:
		return k.shapes[p.key]
	case p.what == memSlot:
		return k.slots[p.key]
	}
	return false
}

// How the optimizer takes the variables of loops, by how often that was
// wrong.
const (
	levelInt32 = iota
	levelInt
	levelFloat
	levelAny
)

// maxLoopInt is how far integers go that a loop adds to.
const maxLoopInt = 1 << 52

type loopKey struct {
	fr   string
	head int32
	up   *loopNotes
}

type pureKey struct {
	op      oop
	cc      uint8
	a, b    *value
	imm     int64
	aux     int64
	f       uint64
	scale   uint8
	rep     rep
	payload uint64
}

type builder struct {
	graph
	job  *optJob
	fr   *inlineFrame
	path string // of the calls that fr is in

	cur    *block // where code goes, or nil where none gets to
	locals []*value
	stack  []*value
	facts  facts
	region *region
	loop   *loop

	pc        int32
	then      []*value // the operands before the instruction
	before    *state
	thenFresh freshMap // then

	pending map[target][]edge
	returns *[]edge

	notes  map[loopKey]*loopNotes
	pures  map[pureKey][]*value
	again  bool // the notes were not complete
	failed string
	size   int
	first  *block
	base   *value
	frame  *value
	state0 *value
	dep    *value // see value.dep, for all loads
}

const (
	optMaxSize   = 6000
	optMaxRounds = 24
)

type optFailure string

// fail gives up on compiling the function.
func (b *builder) fail(why string) { panic(optFailure(why)) }

// buildGraph returns the graph of the job's function, or why there is none.
func buildGraph(j *optJob) (g *graph, why string) {
	defer func() {
		if e := recover(); e != nil {
			f, ok := e.(optFailure)
			if !ok {
				panic(e)
			}
			g, why = nil, string(f)
		}
	}()
	notes := map[loopKey]*loopNotes{}
	for range optMaxRounds {
		b := &builder{job: j, notes: notes}
		if again := b.round(); !again {
			return &b.graph, ""
		}
	}
	return nil, "its loops do not settle"
}

// round builds the graph once. It reports whether that has to be done again.
func (b *builder) round() (again bool) {
	defer func() {
		if e := recover(); e != nil {
			if _, ok := e.(optRestart); !ok {
				panic(e)
			}
			again = true
		}
	}()
	b.build()
	return b.again
}

func (b *builder) build() {
	j := b.job
	b.pures = map[pureKey][]*value{}
	b.pending = map[target][]edge{}
	fr := &inlineFrame{fc: j.fc, inst: j.inst, sites: j.sites[j.inst], info: infoOf(j.fc), often: 1}
	if fr.info == nil {
		b.fail("bytecode")
	}
	b.fr = fr
	b.cur = b.newBlock()
	b.first = b.cur
	b.base = b.add(&value{op: oBase, rep: repPtr})
	b.frame = b.add(&value{op: oFrame, rep: repPtr})
	b.state0 = b.add(&value{op: oState, rep: repPtr})
	b.facts = facts{home: make([]*value, j.fc.nlocals+j.fc.maxStack)}
	b.facts = b.facts.clone()
	b.locals = make([]*value, j.fc.nlocals)
	b.pc = j.pc
	for i := range b.locals {
		if j.pc == 0 && i >= int(j.fc.nparams) {
			b.locals[i] = b.constant(Undefined)
			b.facts.home[i] = b.locals[i]
			continue
		}
		if !fr.info.isLive(j.pc, i) {
			continue
		}
		b.locals[i] = b.fromHome(i, j.start[i])
	}
	for i := range fr.info.depth[j.pc] {
		b.stack = append(b.stack, b.fromHome(int(j.fc.nlocals)+int(i), 0))
	}
	var rets []edge
	b.run(&rets, j.pc)
}

// fromHome returns the variable or operand i, which has been hint so far.
func (b *builder) fromHome(i int, hint kindSet) *value {
	v := b.loadPair(b.base, nil, 0, int64(i)*int64(valSize), hint)
	b.setHome(i, v)
	return v
}

// ---------------------------------------------------------------------------
// the bytecode

// infoOf returns the codeInfo of fc, or nil if the optimizer cannot do it.
func infoOf(fc *funcCode) *codeInfo {
	in := fc.info.Load()
	if in == nil {
		if in = newInfo(fc); in == nil {
			in = &codeInfo{never: true}
		}
		fc.info.Store(in)
	}
	if in.never {
		return nil
	}
	return in
}

func newInfo(fc *funcCode) *codeInfo {
	c := &jitCompiler{jitFunc: jitFunc{fc: fc}}
	if !c.analyzeStack() {
		return nil
	}
	in := &codeInfo{leader: c.leader, depth: c.depth}
	ends := map[int32]int32{}
	for pc := range fc.code {
		if c.depth[pc] < 0 {
			continue
		}
		op := &fc.code[pc]
		a, bb, _ := jumps(op)
		if a && op.a <= int32(pc) {
			ends[op.a] = max(ends[op.a], int32(pc))
		}
		if bb && op.b <= int32(pc) {
			ends[op.b] = max(ends[op.b], int32(pc))
		}
	}
	for h, e := range ends {
		s := &span{head: h, end: e, writes: make([]bool, fc.nlocals)}
		for pc := h; pc <= e; pc++ {
			switch op := &fc.code[pc]; op.op {
			case OpPutLoc, OpPutLocChk, OpSetLoc:
				s.writes[op.a] = true
			}
		}
		in.spans = append(in.spans, s)
	}
	slices.SortFunc(in.spans, func(a, b *span) int {
		return cmp.Or(cmp.Compare(a.head, b.head), cmp.Compare(b.end, a.end))
	})
	for i, a := range in.spans {
		for _, b := range in.spans[i+1:] {
			if b.head <= a.end && b.end > a.end { // (not one in the other)
				return nil
			}
		}
	}
	if !in.findTries(fc) {
		return nil
	}
	in.findLive(fc)
	in.before = make([]int32, len(fc.code))
	for pc := range in.before {
		in.before[pc] = -2 // (none so far)
	}
	first := int32(0)
	leads := func(to int32) {
		if in.before[to] == -2 {
			in.before[to] = first
		} else {
			in.before[to] = -1
		}
	}
	for pc := range fc.code {
		if c.depth[pc] < 0 {
			continue
		}
		if in.leader[pc] {
			first = int32(pc)
		}
		op := &fc.code[pc]
		a, bb, next := jumps(op)
		if a {
			leads(op.a)
		}
		if bb {
			leads(op.b)
		}
		if next && pc+1 < len(fc.code) && in.leader[pc+1] {
			leads(int32(pc + 1))
		}
	}
	return in
}

// A handler is where an exception goes, and the one around it.
type handler struct {
	pc int32
	up *handler
}

// findTries finds the innermost handler of each instruction. It reports false
// if an instruction can have several.
func (in *codeInfo) findTries(fc *funcCode) bool {
	if !slices.ContainsFunc(fc.code, func(op instr) bool { return op.op == OpTry }) {
		return true
	}
	in.tries = make([]*handler, len(fc.code))
	seen := make([]bool, len(fc.code))
	ok := true
	todo := []int32{0}
	reach := func(pc int32, h *handler) {
		if seen[pc] {
			ok = ok && in.tries[pc] == h
			return
		}
		seen[pc], in.tries[pc] = true, h
		todo = append(todo, pc)
	}
	seen[0] = true
	for len(todo) > 0 && ok {
		pc := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		op, h := &fc.code[pc], in.tries[pc]
		a, b, next := jumps(op)
		if a {
			reach(op.a, h)
		}
		if b {
			reach(op.b, h)
		}
		switch op.op {
		case OpTry:
			h = &handler{op.a, h}
		case OpEndTry:
			if h == nil {
				return false
			}
			h = h.up
		}
		if next {
			reach(pc+1, h)
		}
	}
	return ok
}

// findLive finds the variables whose values are used, by instruction.
func (in *codeInfo) findLive(fc *funcCode) {
	n, w := len(fc.code), (int(fc.nlocals)+63)/64
	in.live = make([][]uint64, n+1)
	all := make([]uint64, (n+1)*w)
	for i := range in.live {
		in.live[i] = all[i*w : (i+1)*w]
	}
	for again := true; again; {
		again = false
		for pc := n - 1; pc >= 0; pc-- {
			op := &fc.code[pc]
			l := in.live[pc]
			or := func(x []uint64) {
				for i := range l {
					if l[i]|x[i] != l[i] {
						l[i] |= x[i]
						again = true
					}
				}
			}
			var out [8]uint64
			next := out[:0]
			next = append(next, make([]uint64, w)...)
			a, bb, follows := jumps(op)
			if follows {
				copy(next, in.live[pc+1])
			}
			each := func(x []uint64) {
				for i := range next {
					next[i] |= x[i]
				}
			}
			if a {
				each(in.live[op.a])
			}
			if bb {
				each(in.live[op.b])
			}
			set := func(i int32) { next[i/64] |= 1 << (i % 64) }
			switch op.op {
			case OpPutLoc, OpSetLoc:
				next[op.a/64] &^= 1 << (op.a % 64)
			case OpGetLoc, OpGetLocChk, OpPutLocChk:
				set(op.a)
			case OpForInNext, OpIterNext, OpListNext, OpIterNextR, OpIterStep, OpIterRest, OpIterClose, OpIterCloseQ, OpAsyncIterClose,
				OpYieldStar, OpRet, OpDispose, OpDisposeAsync, OpCreateDisposeStack:
				set(op.a)
				if op.op == OpRet {
					set(op.b)
				}
			case OpUsing:
				set(op.b)
			case OpArguments, OpGetArg, OpEval:
				for i := range fc.nlocals {
					set(int32(i))
				}
			}
			if in.tries != nil && in.tries[pc] != nil {
				each(in.live[in.tries[pc].pc]) // (it may throw)
			}
			or(next)
		}
	}
}

func (in *codeInfo) isLive(pc int32, i int) bool { return in.live[pc][i/64]&(1<<(i%64)) != 0 }

// inner returns the span that begins at pc, if it is in the one of r.
func (in *codeInfo) spanAt(pc int32) *span {
	for _, s := range in.spans {
		if s.head == pc {
			return s
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// blocks

func (b *builder) newBlock(preds ...*block) *block {
	n := &block{id: int32(len(b.blocks)), preds: preds, loop: b.loop}
	b.blocks = append(b.blocks, n)
	for i, p := range preds {
		if i == 0 {
			n.idom = p
		} else {
			x, y := n.idom, p
			for x != y {
				if x.depth >= y.depth {
					x = x.idom
				} else {
					y = y.idom
				}
			}
			n.idom = x
		}
	}
	if n.idom != nil {
		n.depth = n.idom.depth + 1
		n.cold = n.idom.cold
	}
	return n
}

func (b *builder) edge() edge { return edge{b.cur, b.locals, b.stack, b.facts} }

func (b *builder) enter(e edge) {
	b.cur, b.locals, b.stack, b.facts = e.from, e.locals, e.stack, e.facts
}

// jumpTo ends the block with a jump to n, and has n know it.
func (b *builder) jumpTo(n *block) {
	b.add(&value{op: oJump})
	b.cur.succs = append(b.cur.succs, n)
	b.cur = nil
}

// goTo has the code go on at the instruction pc.
func (b *builder) goTo(pc int32) {
	b.pend(pc, b.edge())
	b.cur = nil
}

// pend notes that e goes on at pc.
func (b *builder) pend(pc int32, e edge) {
	r := b.region
	for r != nil && (pc < r.span.head || pc > r.span.end) {
		r = r.up
	}
	t := target{r, pc}
	if r == nil || pc != r.span.head {
		if s := b.fr.info.spanAt(pc); s != nil {
			// (one region for all ways to it)
			for k := range b.pending {
				if k.in != nil && k.in.up == r && k.in.span == s && k.in.loop == nil {
					b.pending[k] = append(b.pending[k], e)
					return
				}
			}
			t.in = &region{up: r, span: s}
		}
	}
	b.pending[t] = append(b.pending[t], e)
}

// run builds the function b.fr from pc on. The ways out of it are in rets.
func (b *builder) run(rets *[]edge, pc int32) {
	pending, returns, reg := b.pending, b.returns, b.region
	b.pending, b.returns, b.region = map[target][]edge{}, rets, nil
	b.goTo(pc)
	for {
		var t target
		found := false
		for k := range b.pending {
			if k.in != nil && k.in.loop != nil && k.pc == k.in.span.head {
				continue // back to the start of a loop
			}
			if !found || k.before(t) {
				t, found = k, true
			}
		}
		// the loops that this is not in are complete
		for r := b.region; r != nil; r = b.region {
			in := false
			for x := t.in; found && x != nil; x = x.up {
				in = in || x == r
			}
			if in {
				break
			}
			b.closeLoop(r)
			b.region = r.up
		}
		if !found {
			break
		}
		edges := b.pending[t]
		delete(b.pending, t)
		b.pc = t.pc
		for r := t.in; r != nil && r != b.region; r = r.up {
			if r.loop == nil && (t.pc != r.span.head || r.up != b.region) {
				b.fail("a loop with two entries")
			}
		}
		b.enter(b.merge(edges, t.pc))
		if t.in != b.region {
			b.openLoop(t.in)
			b.region = t.in
		}
		b.straight(t.pc)
	}
	b.pending, b.returns, b.region = pending, returns, reg
}

// straight builds the instructions from pc on up to where others get to.
func (b *builder) straight(pc int32) {
	code := b.fr.fc.code
	for first := true; b.cur != nil; first = false {
		if !first && b.fr.info.leader[pc] {
			b.goTo(pc)
			return
		}
		b.begin(pc)
		if b.size++; b.size > optMaxSize {
			b.fail("too long")
		}
		b.instr(&code[pc])
		pc = b.pc + 1
	}
}

// begin makes pc the instruction that is being built.
func (b *builder) begin(pc int32) {
	b.pc = pc
	b.then, b.before, b.thenFresh = b.stack, nil, b.facts.fresh
}

func (b *builder) site() *feedback { return &b.fr.sites[b.pc] }

// ---------------------------------------------------------------------------
// where paths meet

// A vtype is what a value may be.
type vtype struct {
	rep    rep
	lo, hi int64
	kind   Kind // of a pair, if known
	known  bool
	con    Value
	hint   kindSet
	hintI  bool
}

func typeOf(v *value) vtype {
	t := vtype{rep: v.rep, lo: v.lo, hi: v.hi, hint: v.hint, hintI: v.hintI, con: v.con}
	if v.rep == repPair {
		t.kind, t.known = v.kind()
	}
	return t
}

func (a vtype) kindOf() (Kind, bool) {
	switch a.rep {
	case repConst:
		return a.con.Kind(), true
	case repPair:
		return a.kind, a.known
	case repBool:
		return KindBool, true
	}
	return KindNumber, true
}

// join returns what a value is that is one of a or b.
func (a vtype) join(b vtype) vtype {
	switch {
	case a.rep == repNone:
		return b
	case a.rep == repInt && b.rep == repInt:
		return vtype{rep: repInt, lo: min(a.lo, b.lo), hi: max(a.hi, b.hi)}
	case (a.rep == repInt || a.rep == repFloat) && (b.rep == repInt || b.rep == repFloat):
		return vtype{rep: repFloat, hintI: (a.rep == repInt || a.hintI) && (b.rep == repInt || b.hintI)}
	case a.rep == repBool && b.rep == repBool:
		return a
	case a.rep == repConst && b.rep == repConst && a.con == b.con:
		return a
	}
	t := vtype{rep: repPair, hint: a.hintOf() | b.hintOf()}
	if a.hintOf() == 0 || b.hintOf() == 0 {
		t.hint = 0
	}
	ka, oka := a.kindOf()
	kb, okb := b.kindOf()
	if oka && okb && ka == kb && (ka == KindObject || ka == KindString) {
		t.kind, t.known = ka, true
	}
	return t
}

func (a vtype) hintOf() kindSet {
	switch a.rep {
	case repInt:
		return sawInt
	case repFloat:
		if a.hintI {
			return sawInt
		}
		return sawFloat
	case repBool:
		return sawBool
	case repConst:
		return sawUndefined
	}
	if a.known && a.kind == KindObject {
		return sawObject
	}
	if a.known && a.kind == KindString {
		return sawString
	}
	return a.hint
}

// mayBeNumber says that coerce can have v checked for being a number.
func (v *value) mayBeNumber() bool {
	if v.rep == repPair {
		_, known := v.kind()
		return !known
	}
	return v.isNum()
}

// coerce returns v as a value of type t, which it is or may be expected to
// be: note is for when it is not.
func (b *builder) coerce(v *value, t vtype, note uint8) *value {
	v = b.best(v)
	switch t.rep {
	case repInt:
		if v.rep != repInt {
			v = b.toInt(b.number(v, note), true, note)
		}
		if v.lo < t.lo || v.hi > t.hi {
			v = b.inRange(v, t.lo, t.hi, note)
		}
		return v
	case repFloat:
		return b.float(b.number(v, note))
	case repPair:
		if v.rep == repPair && !t.known {
			return v
		}
		w := b.word(v)
		if t.known && w.op != oWord {
			b.fail("a value of another kind")
		}
		return b.pair(w, b.ptr(v), t.hint)
	}
	return v
}

// phi makes the value that is one of vs, in the block that has the edges'
// blocks as its predecessors, of type t.
func (b *builder) phi(t vtype, vs []*value) *value {
	switch t.rep {
	case repConst:
		return b.constant(t.con)
	case repPair:
		w, p := make([]*value, len(vs)), make([]*value, len(vs))
		for i, v := range vs {
			w[i], p[i] = v.args[0], v.args[1]
		}
		word := b.wordConst(int64(t.kind))
		if !t.known {
			word = b.onePhi(repWord, w)
		}
		return b.pair(word, b.onePhi(repPtr, p), t.hint)
	}
	v := b.onePhi(t.rep, vs)
	v.lo, v.hi, v.hintI = t.lo, t.hi, t.hintI
	return v
}

func (b *builder) onePhi(r rep, vs []*value) *value {
	same := true
	for _, v := range vs {
		same = same && v == vs[0]
	}
	if same && b.loop == b.cur.loop && len(vs) > 1 && r != repInt {
		return vs[0]
	}
	v := &value{op: oPhi, rep: r, args: slices.Clone(vs)}
	b.nvals++
	v.id, v.block, v.fr, v.pc = b.nvals, b.cur, b.fr, b.pc
	at := 0
	for at < len(b.cur.ins) && b.cur.ins[at].op == oPhi {
		at++
	}
	b.cur.ins = slices.Insert(b.cur.ins, at, v)
	return v
}

// common returns the best value that all of vs are versions of, if any.
func common(vs []*value) *value {
	for v := vs[0]; v != nil; v = v.of {
		all := true
		for _, x := range vs[1:] {
			for x != nil && x != v {
				x = x.of
			}
			all = all && x != nil
		}
		if all {
			return v
		}
	}
	return nil
}

// merge returns the one way that the edges to pc become.
func (b *builder) merge(edges []edge, pc int32) edge {
	if len(edges) == 1 {
		// (what comes after a loop is not in it, though only it leads there)
		e := edges[0]
		if x := e.from; x.loop != b.loop {
			if len(x.ins) == 0 {
				x.loop = b.loop
			} else {
				b.enter(e)
				n := b.newBlock(x)
				b.jumpTo(n)
				e.from = n
			}
		}
		return e
	}
	e := edge{locals: make([]*value, len(edges[0].locals)), stack: make([]*value, len(edges[0].stack))}
	vs := make([]*value, len(edges))
	type meeting struct {
		to *(*value)
		t  vtype
		vs []*value
	}
	var meet []meeting
	one := func(to **value, get func(e *edge) *value) {
		for i := range edges {
			vs[i] = edges[i].best(get(&edges[i]))
			if vs[i] == nil {
				return
			}
		}
		if *to = common(vs); *to != nil {
			return
		}
		var t vtype
		for _, v := range vs {
			t = t.join(typeOf(v))
		}
		meet = append(meet, meeting{to, t, slices.Clone(vs)})
	}
	for i := range e.locals {
		if b.fr.info.isLive(pc, i) {
			one(&e.locals[i], func(e *edge) *value { return e.locals[i] })
		}
	}
	for i := range e.stack {
		one(&e.stack[i], func(e *edge) *value { return e.stack[i] })
	}
	fresh := joinFresh(edges, one)
	froms := make([]*block, len(edges))
	cold := true
	for i := range edges {
		b.enter(edges[i])
		b.begin(pc)
		for _, m := range meet {
			m.vs[i] = b.coerce(m.vs[i], m.t, 0)
		}
		froms[i] = b.cur
		cold = cold && b.cur.cold
	}
	n := b.newBlock(froms...)
	n.cold = cold
	for i := range froms {
		b.cur = froms[i]
		b.jumpTo(n)
	}
	b.cur = n
	for _, m := range meet {
		*m.to = b.phi(m.t, m.vs)
	}
	e.from = n
	f := edges[0].facts.clone()
	for _, x := range edges[1:] {
		for k, v := range f.better {
			if x.facts.better[k] != v {
				delete(f.better, k)
			}
		}
		for k, v := range f.mem {
			if x.facts.mem[k] != v {
				delete(f.mem, k)
			}
		}
		for i, v := range f.home {
			if x.facts.homeAt(i) != v {
				f.home[i] = nil
			}
		}
	}
	f.fresh = fresh
	for _, m := range meet {
		for _, v := range m.vs {
			f.leak(v)
		}
	}
	// A discarded object can still make its contents visible. In
	// particular, a field may have been added on only one branch.
	if len(f.fresh) > 0 {
		for i := range edges {
			for o, x := range edges[i].facts.fresh {
				if f.fresh[o] == nil {
					for _, v := range x.vals {
						f.leak(v)
					}
				}
			}
		}
	}
	e.facts = f
	return e
}

func (e *edge) best(v *value) *value {
	for v != nil {
		x := e.facts.better[v]
		if x == nil {
			return v
		}
		v = x
	}
	return v
}

func (b *builder) best(v *value) *value {
	e := edge{facts: b.facts}
	return e.best(v)
}

// refine remembers that v is x.
func (b *builder) refine(v, x *value) {
	if v != x {
		if x.of == nil && x != v.root() {
			x.of = v
		}
		b.facts.better[v] = x
	}
}

// ---------------------------------------------------------------------------
// loops

// level says what variable i of the loop at head is to be taken for.
func (b *builder) level(head int32, i int) uint8 {
	return b.job.levels[b.fr.inst][loopVarKey{head, i}]
}

func (b *builder) openLoop(r *region) {
	var up *loopNotes
	if b.loop != nil {
		up = b.loop.notes
	}
	key := loopKey{b.path, r.span.head, up}
	notes := b.notes[key]
	if notes == nil {
		notes = &loopNotes{vars: map[int]*loopVar{}, stores: map[int]bool{}, again: map[int]bool{},
			kills: kills{shapes: map[int64]bool{}, slots: map[int64]bool{}}}
		for i, w := range r.span.writes {
			if w {
				notes.vars[i] = &loopVar{level: b.level(r.span.head, i)}
			}
		}
		b.notes[key] = notes
	}
	head := r.span.head
	b.facts = b.facts.clone()
	// what the loop stores each time without need is stored before
	for i := range notes.stores {
		if v := b.homeValue(i); v != nil && !notes.again[i] && notes.vars[i] == nil {
			b.storeHome(i, v)
		}
	}
	b.begin(head)
	l := &loop{parent: b.loop, notes: notes, span: r.span, state: b.stateNow()}
	n := len(b.locals)
	types := map[int]vtype{}
	entry := map[int]*value{}
	set := func(i int, v *value) {
		if i < n {
			b.locals = slices.Clone(b.locals)
			b.locals[i] = v
		} else {
			b.stack = slices.Clone(b.stack)
			b.stack[i-n] = v
		}
	}
	get := func(i int) *value {
		if i < n {
			return b.locals[i]
		}
		return b.stack[i-n]
	}
	for i := range n + len(b.stack) {
		if i < n && !b.fr.info.isLive(head, i) {
			set(i, nil)
			continue
		}
		x := notes.vars[i]
		v := get(i)
		if x == nil || v == nil {
			continue
		}
		v = b.best(v)
		t := x.typ
		if t.rep == repNone {
			t = expected(typeOf(v), x.level)
		} else if number := t.rep == repInt || t.rep == repFloat; !number || !v.mayBeNumber() {
			// (it may have been found when what is around the loop was known less)
			t = t.join(typeOf(v))
		}
		x.typ = t
		types[i], entry[i] = t, b.coerceLoop(v, t, i)
	}
	initial := b.enterObjects(l, entry)
	h := b.cur
	l.before = h
	b.loop = l
	if l.parent != nil {
		l.depth = l.parent.depth + 1
	} else {
		l.depth = 1
	}
	b.graph.loops = append(b.graph.loops, l)
	l.head = b.newBlock(h)
	b.jumpTo(l.head)
	b.cur = l.head
	for i := range n + len(b.stack) {
		if t := types[i]; t.rep != repNone {
			first := len(l.head.ins)
			set(i, b.phi(t, []*value{entry[i]}))
			for _, p := range l.head.ins[first:] {
				p.loop = l
			}
		}
	}
	l.phis = slices.Clone(l.head.ins)
	for i, v := range initial {
		k := notes.fields[i]
		o := k.object(l)
		x := *b.facts.fresh[o]
		x.vals = slices.Clone(x.vals)
		p := b.onePhi(repFloat, []*value{v})
		p.loop = l
		x.vals[k.slot] = p
		b.setFresh(o, &x)
	}
	f := b.facts.clone()
	for k := range f.mem {
		if notes.kills.has(k.place2) && (k.what == memSlot || f.fresh[k.base.owner()] == nil) {
			delete(f.mem, k)
		}
	}
	for i := range f.home {
		if notes.again[i] || notes.vars[i] != nil && notes.stores[i] {
			f.home[i] = nil
		}
	}
	b.facts = f
	l.facts, r.loop = f.clone(), l
}

// homeValue returns the variable or operand i, if it is one of the function
// that the code is for.
func (b *builder) homeValue(i int) *value {
	if b.fr.up != nil {
		return nil
	}
	if i < len(b.locals) {
		if b.locals[i] == nil {
			return nil
		}
		return b.best(b.locals[i])
	}
	if i -= len(b.locals); i < len(b.stack) && b.stack[i] != nil {
		return b.best(b.stack[i])
	}
	return nil
}

// expected returns what a variable is taken to be in a loop that begins
// with it as t.
func expected(t vtype, level uint8) vtype {
	number := t.rep == repInt || t.rep == repFloat || t.rep == repPair && !t.known && t.hint.only(sawNumber)
	if !number || level == levelAny {
		return t
	}
	whole := t.rep == repInt || t.rep == repFloat && t.hintI || t.rep == repPair && t.hint == sawInt
	switch {
	case !whole || level == levelFloat:
		return vtype{rep: repFloat, hintI: whole}
	case t.rep == repInt:
		return t
	case level == levelInt:
		return vtype{rep: repInt, lo: -maxLoopInt, hi: maxLoopInt}
	}
	return vtype{rep: repInt, lo: math.MinInt32, hi: math.MaxInt32}
}

// coerceLoop is coerce for variable i of a loop.
func (b *builder) coerceLoop(v *value, t vtype, i int) *value {
	from := int(b.nvals)
	at := b.cur
	first := len(at.ins)
	v = b.coerce(v, t, noteLoop)
	for _, x := range at.ins[first:] {
		if int(x.id) > from && x.note == noteLoop {
			x.slot = int32(i) + 1
		}
	}
	return v
}

// closeLoop ends the loop of r: the code gets to its end no more.
func (b *builder) closeLoop(r *region) {
	l := r.loop
	back := b.pending[target{r, r.span.head}]
	delete(b.pending, target{r, r.span.head})
	defer func() { b.loop, b.cur = l.parent, nil }()
	if len(back) == 0 {
		return
	}
	head := r.span.head
	b.enter(b.merge(back, head))
	b.begin(head)
	notes := l.notes
	n := len(b.locals)
	k := 0
	for i := range n + len(b.stack) {
		if i < n && !b.fr.info.isLive(head, i) {
			continue
		}
		v := b.at(i)
		x := notes.vars[i]
		if x == nil {
			was := l.stateValue(i)
			if v == nil || was == nil || v.root() != was.root() {
				notes.vars[i] = &loopVar{level: b.level(head, i)}
				b.again = true
			}
			continue
		}
		if x.typ.rep == repNone || x.typ.rep == repConst && v.rep == repConst && v.con == x.typ.con {
			continue
		}
		v = b.best(v)
		if t := x.widen(typeOf(v)); t != x.typ {
			x.typ, b.again = t, true
			continue
		}
		if b.again || x.typ.rep == repConst {
			continue
		}
		v = b.coerceLoop(v, x.typ, i)
		if x.typ.rep == repPair {
			if !x.typ.known {
				l.phis[k].args = append(l.phis[k].args, v.args[0])
				k++
			}
			v = v.args[1]
		}
		l.phis[k].args = append(l.phis[k].args, v)
		k++
	}
	if len(l.facts.fresh) > 0 && !b.closeObjects(l) {
		notes.loseFresh, b.again = true, true
	}
	b.add(&value{op: oPoll})
	l.latch = b.cur
	b.jumpTo(l.head)
	l.head.preds = append(l.head.preds, l.latch)
}

// stateValue returns the value that variable or operand i had when the loop
// began.
func (l *loop) stateValue(i int) *value { return l.state.vals[i] }

func (b *builder) at(i int) *value {
	if i < len(b.locals) {
		return b.locals[i]
	}
	return b.stack[i-len(b.locals)]
}

// widen returns what x is if it is also a t at the end of the loop.
func (x *loopVar) widen(t vtype) vtype {
	was := x.typ
	if was.rep == repInt && t.rep == repInt {
		if t.lo >= was.lo && t.hi <= was.hi {
			return was
		}
		if x.level >= levelFloat {
			return vtype{rep: repFloat, hintI: true}
		}
		lo, hi := int64(math.MinInt32), int64(math.MaxInt32)
		if x.level == levelInt {
			lo, hi = -maxLoopInt, maxLoopInt
		}
		w := was
		if t.lo < was.lo {
			w.lo = min(lo, was.lo)
		}
		if t.hi > was.hi {
			w.hi = max(hi, was.hi)
		}
		return w
	}
	if was.rep == repFloat && (t.rep == repInt || t.rep == repFloat) {
		was.hintI = was.hintI && (t.rep == repInt || t.hintI)
		return was
	}
	j := was.join(t)
	if j.rep == repPair && was.rep == repPair {
		if was.hint == j.hint && was.known == j.known {
			return was
		}
	}
	return j
}

// kill has the facts forget what k changes, and the loops around know that.
// except is what has just been stored.
func (b *builder) kill(k kills, except func(k memKey2) bool) {
	for m := range b.facts.mem {
		if k.has(m.place2) && (except == nil || !except(m)) && b.facts.fresh[m.base.owner()] == nil {
			delete(b.facts.mem, m)
		}
	}
	for l := b.loop; l != nil; l = l.parent {
		n := &l.notes.kills
		for m := range l.facts.mem {
			if k.has(m.place2) && !n.has(m.place2) {
				b.again = true
			}
		}
		n.all = n.all || k.all
		n.kinds |= k.kinds
		for s := range k.shapes {
			n.shapes[s] = true
		}
		for s := range k.slots {
			n.slots[s] = true
		}
	}
}

func killKinds(ks ...memKind) kills {
	var k kills
	for _, x := range ks {
		k.kinds |= 1 << x
	}
	return k
}

// storeHome stores v as the variable or operand i of the frame.
func (b *builder) storeHome(i int, v *value) {
	h := b.facts.homeAt(i)
	if h != nil && h.root() == v.root() {
		return
	}
	x := &value{op: oHome, imm: int64(i), args: b.parts(v)}
	if h != nil && h.rep != repPair {
		x.aux = 1 // (there is no address to clear)
	}
	b.add(x)
	b.setHome(i, v)
}

func (b *builder) setHome(i int, v *value) {
	for len(b.facts.home) <= i {
		b.facts.home = append(b.facts.home, nil)
	}
	b.facts.home[i] = v
	for l := b.loop; l != nil; l = l.parent {
		h := l.facts.homeAt(i)
		l.notes.stores[i] = true
		if h != nil && (v == nil || h.root() != v.root()) {
			l.notes.again[i], b.again = true, true
		}
	}
}

// parts returns the values that make up v for a store: a word and an address
// for a pair, or else v.
func (b *builder) parts(v *value) []*value {
	if v.rep == repPair {
		return []*value{v.args[0], v.args[1]}
	}
	return []*value{v}
}

// ---------------------------------------------------------------------------
// states

// stateNow is the state before the instruction, or after what it did if
// begin was called since.
func (b *builder) stateNow() *state {
	if b.before != nil {
		return b.before
	}
	s := &state{fr: b.fr, pc: b.pc, up: b.fr.call, fresh: b.thenFresh}
	s.vals = make([]*value, len(b.locals)+len(b.then))
	for i, v := range b.locals {
		if v != nil && b.fr.info.isLive(b.pc, i) {
			s.vals[i] = b.best(v)
		}
	}
	for i, v := range b.then {
		s.vals[len(b.locals)+i] = b.best(v)
		// Compiled code that goes on there may know that the operand is what a
		// variable has, and take it from that: even if it is the last use.
		for k, x := range b.locals {
			if x != nil && s.vals[k] == nil && x.root() == v.root() {
				s.vals[k] = s.vals[len(b.locals)+i]
			}
		}
	}
	s.home = make([]bool, len(s.vals))
	for i, v := range s.vals {
		h := b.facts.homeAt(b.fr.at + i)
		s.home[i] = v != nil && h != nil && h.root() == v.root()
	}
	b.before = s
	return s
}

// gone reports whether i is a variable that is not used any more.
func (s *state) gone(i int) bool {
	return i < int(s.fr.fc.nlocals) && !s.fr.info.isLive(s.pc, i)
}

// materialize stores the variables and operands to the frame, for others to
// see them there. Of a function in place these are its operands, and what
// stack traces show; and for exceptions the variables of the function that has
// the handler.
func (b *builder) materialize(call bool) {
	s := b.stateNow()
	first := 0
	if b.fr.up != nil {
		first = len(b.locals)
		for f := b.fr; f.up != nil; f = f.up {
			b.storeHome(f.at-2, f.this)
			b.storeHome(f.at-1, b.objectValue(f.fn))
			b.homes = max(b.homes, f.at+int(f.fc.nlocals)+int(f.fc.maxStack)-int(b.job.fc.frameSize))
		}
		up := s.up
		for up.up != nil {
			up = up.up
		}
		if t := up.fr.info.tries; t != nil && t[up.pc] != nil {
			for i, v := range up.vals {
				if v != nil && !up.gone(i) {
					b.storeHome(i, v)
				}
			}
		}
	}
	// An ordinary call returns to this code. A local, unshared
	// object is invisible to the callee unless passed as an operand.
	// An exception handler can resume in the interpreter, however.
	if t := b.fr.info.tries; t != nil && t[b.pc] != nil {
		call = false
	}
	for i := first; i < len(s.vals); i++ {
		if v := s.vals[i]; v != nil && !s.gone(i) {
			if call && i >= int(b.fr.fc.nparams) && i < len(b.locals) && b.facts.fresh[v.made()] != nil {
				continue
			}
			b.storeHome(b.fr.at+i, v)
		}
	}
}

// ---------------------------------------------------------------------------
// values

// add appends v to the block.
func (b *builder) add(v *value) *value {
	b.nvals++
	v.id, v.block, v.fr, v.pc = b.nvals, b.cur, b.fr, b.pc
	b.cur.ins = append(b.cur.ins, v)
	if len(b.facts.fresh) > 0 {
		b.leaks(v)
	}
	return v
}

// pure returns a value that depends on its operands only: one that there is
// already if the code gets here from it.
func (b *builder) pure(v *value) *value {
	k := pureKey{op: v.op, cc: v.cc, imm: v.imm, aux: v.aux, f: math.Float64bits(v.f), scale: v.scale, rep: v.rep}
	if v.op == oConst {
		k.payload = v.con.n
	}
	if len(v.args) > 0 {
		k.a = v.args[0]
	}
	if len(v.args) > 1 {
		k.b = v.args[1]
	}
	for _, x := range b.pures[k] {
		if x.block.dominates(b.cur) {
			return x
		}
	}
	if v.op.isConst() {
		// (they are at the start, where no code is needed for them)
		b.nvals++
		v.id, v.block, v.fr, v.pc = b.nvals, b.first, b.fr, b.pc
	} else {
		b.add(v)
	}
	b.pures[k] = append(b.pures[k], v)
	return v
}

func (b *builder) int(n int64) *value {
	return b.pure(&value{op: oInt, rep: repInt, imm: n, lo: n, hi: n})
}
func (b *builder) floatConst(f float64) *value {
	return b.pure(&value{op: oFloat, rep: repFloat, f: f})
}
func (b *builder) wordConst(n int64) *value { return b.pure(&value{op: oWord, rep: repWord, imm: n}) }

// address is the constant address of something, which keep keeps.
func (b *builder) address(at int64, keep any) *value {
	if keep != nil {
		b.keep = append(b.keep, keep)
	}
	return b.pure(&value{op: oPtr, rep: repPtr, imm: at})
}

func (b *builder) null() *value { return b.address(0, nil) }

func (b *builder) boolean(is bool) *value {
	n := int64(0)
	if is {
		n = 1
	}
	return b.pure(&value{op: oBool, rep: repBool, imm: n})
}

// constant returns the value that always is v.
func (b *builder) constant(v Value) *value {
	switch v.Kind() {
	case KindNumber:
		if n := v.num(); n == float64(int64(n)) && math.Abs(n) < 1<<53 && (n != 0 || !math.Signbit(n)) {
			return b.int(int64(n))
		}
		return b.floatConst(v.num())
	case KindBool:
		return b.boolean(v == True)
	}
	if v.p != nil {
		return b.pair(b.wordConst(int64(v.n)), b.address(int64(uintptr(v.p)), v), kindOf(v))
	}
	return b.pure(&value{op: oConst, rep: repConst, con: v})
}

func (b *builder) pair(w, p *value, hint kindSet) *value {
	v := b.pure(&value{op: oPair, rep: repPair, args: []*value{w, p}})
	v.hint |= hint
	return v
}

func (b *builder) objectValue(p *value) *value {
	return b.pair(b.wordConst(int64(KindObject)), p, sawObject)
}

// word returns the n of v.
func (b *builder) word(v *value) *value {
	switch v.rep {
	case repPair:
		return v.args[0]
	case repConst:
		return b.wordConst(int64(v.con.n))
	case repBool:
		if v.op == oBool {
			w := int64(KindBool)
			if v.imm != 0 {
				w = int64(kindTrue)
			}
			return b.wordConst(w)
		}
	}
	return b.pure(&value{op: oBox, rep: repWord, args: []*value{v}})
}

// ptr returns the p of v.
func (b *builder) ptr(v *value) *value {
	if v.rep == repPair {
		return v.args[1]
	}
	return b.null()
}

// guard adds a guard, which note is for if it does not hold.
func (b *builder) guard(v *value, note uint8) *value {
	v.state, v.note = b.stateNow(), note
	if v.op.returnsArg() {
		v.rep, v.lo, v.hi, v.hintI = v.args[0].rep, v.args[0].lo, v.args[0].hi, v.args[0].hintI
	}
	return b.pure(v)
}

// giveUp ends the code here.
func (b *builder) giveUp(note uint8) {
	b.add(&value{op: oGiveUp, state: b.stateNow(), note: note})
	b.cur.cold = true
	b.cur = nil
}

// number returns v as an integer or float, or nil if it is known not to be
// any.
func (b *builder) number(v *value, note uint8) *value {
	v = b.best(v)
	switch v.rep {
	case repBool:
		if v.op == oBool {
			return b.int(v.imm)
		}
		return b.pure(&value{op: oBoolInt, rep: repInt, args: []*value{v}, hi: 1})
	case repConst:
		switch v.con.Kind() {
		case KindUndefined:
			return b.floatConst(math.NaN())
		case KindNull:
			return b.int(0)
		}
		return nil
	case repPair:
		if _, ok := v.kind(); ok || v.hint&sawNumber == 0 && v.hint != 0 {
			return nil
		}
		w := b.guard(&value{op: oGuardNum, args: []*value{v.args[0]}}, note)
		f := b.pure(&value{op: oUnbox, rep: repFloat, args: []*value{w}, hintI: v.hint == sawInt})
		b.refine(v, f)
		return f
	}
	return v
}

// toNumber is number for where the language converts: undefined, null and
// booleans too if there were any.
func (b *builder) toNumber(v *value) *value {
	v = b.best(v)
	const others = sawUndefined | sawBool
	if _, ok := v.kind(); ok || v.rep != repPair || v.hint&(sawNumber|others) == 0 && v.hint != 0 ||
		v.hint&others == 0 && b.site().notes&noteKind == 0 {
		return b.number(v, noteKind)
	}
	x := &value{op: oNumber, rep: repFloat, args: []*value{v.args[0]}, state: b.stateNow(), note: noteKind}
	return b.pure(x)
}

// float returns the number v as a float.
func (b *builder) float(v *value) *value {
	if v.rep == repInt {
		if v.op == oInt {
			return b.floatConst(float64(v.imm))
		}
		if v.op == oToInt && v.cc != 0 { // (or it may have been -0)
			return v.args[0]
		}
		return b.pure(&value{op: oIntFloat, rep: repFloat, args: []*value{v}, hintI: v.fits32()})
	}
	return v
}

// toInt returns the number v as an integer, which it is expected to be. With
// sign -0 is none.
func (b *builder) toInt(v *value, sign bool, note uint8) *value {
	if v.rep == repInt {
		return v
	}
	if v.op == oIntFloat {
		return v.args[0]
	}
	cc := uint8(0)
	if sign {
		cc = 1
	}
	x := &value{op: oToInt, rep: repInt, cc: cc, args: []*value{v}, lo: math.MinInt32, hi: math.MaxInt32}
	x.state, x.note = b.stateNow(), note
	return b.pure(x)
}

// inRange returns v, which is expected to be lo to hi.
func (b *builder) inRange(v *value, lo, hi int64, note uint8) *value {
	if v.lo >= lo && v.hi <= hi {
		return v
	}
	x := b.guard(&value{op: oGuardRange, args: []*value{v}, imm: lo, aux: hi}, note)
	x.lo, x.hi = max(lo, v.lo), min(hi, v.hi)
	return x
}

// int32Of returns ToInt32 of v, or nil.
func (b *builder) int32Of(v *value) *value {
	v = b.toNumber(v)
	switch {
	case v == nil:
		return nil
	case v.op == oInt:
		return b.int(int64(int32(v.imm)))
	case v.op == oFloat:
		return b.int(int64(toInt32f(v.f)))
	case v.rep == repInt && v.fits32():
		return v
	case v.rep == repInt:
		return b.pure(&value{op: oLow, rep: repInt, args: []*value{v}, lo: math.MinInt32, hi: math.MaxInt32})
	case v.op == oIntFloat:
		return b.int32Of(v.args[0])
	}
	return b.pure(&value{op: oTrunc, rep: repInt, args: []*value{v}, lo: math.MinInt32, hi: math.MaxInt32})
}

// ---------------------------------------------------------------------------
// memory

// load returns what is at base+off, or base+index<<scale+off: what is known
// to be there, or what v loads.
func (b *builder) load(v *value, base, index *value, scale uint8, off int64, at place2) *value {
	k := memKey2{at, base.plain(), nil, off}
	if index != nil {
		k.index = index.plain()
	}
	if x := b.facts.mem[k]; x != nil {
		// A memory guard returns its base. The value it established
		// (e.g. the prototype after a method lookup) is in aux.
		if x.op != oGuardMem {
			return b.best(x)
		}
		if x.cc == 64 && v.op == oLoadPtr {
			return b.address(x.aux, nil)
		}
	}
	b.loadTo(v, base, index, scale, off, at)
	b.add(v)
	b.remember(k, v)
	return v
}

func (b *builder) loadTo(v *value, base, index *value, scale uint8, off int64, at place2) {
	v.args = []*value{base}
	if index != nil {
		v.args = append(v.args, index)
		v.scale = scale
	}
	v.imm, v.at = off, at
	if v.dep == nil {
		v.dep = b.dep
	}
}

func (b *builder) remember(k memKey2, v *value) { b.facts.mem[k] = v }

// loadPair is load for a Value, without any check of it.
func (b *builder) loadPair(base, index *value, scale uint8, off int64, hint kindSet) *value {
	w, p := &value{op: oLoadWord, rep: repWord}, &value{op: oLoadPtr, rep: repPtr}
	b.loadTo(w, base, index, scale, off+int64(offN), place2{what: memFrame})
	b.loadTo(p, base, index, scale, off+int64(offP), place2{what: memFrame})
	b.add(w)
	b.add(p)
	return b.pair(w, p, hint)
}

// loadValue is load for a Value that has been hint so far, and is expected
// to be again, if that says much.
func (b *builder) loadValue(base, index *value, scale uint8, off int64, at place2, hint kindSet) *value {
	k := memKey2{at, base.plain(), nil, off}
	if index != nil {
		k.index = index.plain()
	}
	if x := b.facts.mem[k]; x != nil {
		return b.best(x)
	}
	// A field can be known even if its stores were in distinct blocks.
	if at.what == memSlot {
		if obj := b.facts.fresh[base.owner()]; obj != nil && uint64(at.key) < uint64(len(obj.vals)) {
			return b.best(obj.vals[at.key])
		}
	}
	wrong := b.site().notes&noteKind != 0 && b.site().n < 3
	var v *value
	switch {
	case hint.only(sawNumber) && !wrong:
		v = &value{op: oLoadNum, rep: repFloat, hintI: hint == sawInt}
	case (hint == sawObject || hint == sawString) && !wrong:
		kind := KindObject
		if hint == sawString {
			kind = KindString
		}
		v = &value{op: oLoadObj, rep: repPtr, cc: uint8(kind)}
	default:
		w, p := &value{op: oLoadWord, rep: repWord}, &value{op: oLoadPtr, rep: repPtr}
		b.loadTo(w, base, index, scale, off+int64(offN), at)
		b.loadTo(p, base, index, scale, off+int64(offP), at)
		b.add(w)
		b.add(p)
		v = b.pair(w, p, hint)
		b.remember(k, v)
		return v
	}
	b.loadTo(v, base, index, scale, off, at)
	v.state, v.note = b.stateNow(), noteKind
	b.add(v)
	if v.op == oLoadObj {
		v = b.pair(b.wordConst(int64(v.cc)), v, hint)
	}
	b.remember(k, v)
	return v
}

// storeValue stores v where loadValue gets it from.
func (b *builder) storeValue(base, index *value, scale uint8, off int64, at place2, v *value) {
	s := &value{op: oStore}
	b.loadTo(s, base, index, scale, off, at)
	s.cc = uint8(len(s.args)) // where what it stores begins
	s.args = append(s.args, b.parts(v)...)
	key := memKey2{at, base.plain(), nil, off}
	if index != nil {
		key.index = index.plain()
	}
	if x := b.facts.mem[key]; x != nil && x.rep != repPair {
		s.aux = 1
	}
	b.add(s)
	k := kills{kinds: 1 << at.what}
	if at.what == memSlot {
		k = kills{slots: map[int64]bool{at.key: true}}
	}
	b.kill(k, nil)
	b.remember(key, v)
	if o := base.owner(); o != nil && at.what == memSlot && b.facts.fresh[o] != nil {
		f := *b.facts.fresh[o]
		f.vals = slices.Clone(f.vals)
		f.vals[at.key] = v
		b.setFresh(o, &f)
	}
}

// object returns the address of v, which is expected to be an object, or nil
// if it is known not to be one.
func (b *builder) object(v *value) *value { return b.ofKind(v, KindObject) }

func (b *builder) ofKind(v *value, kind Kind) *value {
	v = b.best(v)
	if v.rep != repPair {
		return nil
	}
	if k, ok := v.kind(); ok {
		if k != kind {
			return nil
		}
		return v.args[1]
	}
	p := b.guard(&value{op: oGuardKind, args: []*value{v.args[1], v.args[0]}, imm: int64(kind)}, noteKind)
	b.refine(v, b.pair(b.wordConst(int64(kind)), p, kindSetOf(kind)))
	return p
}

func kindSetOf(k Kind) kindSet {
	switch k {
	case KindString:
		return sawString
	case KindObject:
		return sawObject
	}
	return sawOther
}

// shaped returns the object o, whose shape is expected to be s.
func (b *builder) shaped(o *value, s *Shape) *value {
	at := place2{memShape, addressOf(s)}
	k := memKey2{at, o.plain(), nil, 0}
	if x := b.facts.mem[k]; x != nil {
		return x
	}
	b.keep = append(b.keep, s)
	v := &value{op: oGuardShape, args: []*value{o}, imm: addressOf(s), rep: repPtr, at: at, state: b.stateNow(), note: noteShape}
	b.add(v)
	b.remember(k, v)
	return v
}

// memIs has the code go on only if the bits at base+off are is.
func (b *builder) memIs(base *value, off int32, size uint8, is int64, at place2, note uint8) *value {
	k := memKey2{at, base.plain(), nil, int64(off)}
	if x := b.facts.mem[k]; x != nil && x.op == oGuardMem && x.cc == size && x.aux == is {
		return x
	}
	v := &value{op: oGuardMem, args: []*value{base}, imm: int64(off), aux: is, cc: size, rep: repPtr, at: at, state: b.stateNow(), note: note}
	b.add(v)
	b.remember(k, v)
	return v
}
