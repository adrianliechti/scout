//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"fmt"
	"math"
	"strings"
	"unsafe"
)

// # The optimizer
//
// Functions that run very often are compiled once more, with what is known of
// the values that they had so far (opt_feedback.go). The optimizer builds a
// graph of blocks with instructions in static single assignment form from the
// bytecode, in one pass over it that knows of each value where it comes from
// and what it is (opt_build.go), functions that are called included. It moves
// what loops do not change out of them (opt_loops.go), gives values registers
// (opt_regs.go) and emits the code (opt_emit.go).
//
// The graph expects of values what they have been. Where that does not hold
// the code gives up: it writes the variables and operands to the frame, where
// the code of the other compiler has them always, and that goes on, or the
// interpreter (opt.go).

// A rep says how the code has a value.
type rep uint8

const (
	repNone  rep = iota
	repInt       // an integer, of lo to hi, in a general register
	repFloat     // a float64
	repBool      // 0 or 1
	repPtr       // an address
	repWord      // the n of a Value
	// These have no code and no register.
	repPair   // a Value: args[0], a repWord, is its n, and args[1], a repPtr, its p
	repConst  // the Value con, which has no pointer and is no number or boolean
	repUnmade // in the tables of exits: an object that is to be made, the n-th
)

type oop uint8

const (
	oNone oop = iota
	// constants
	oInt   // imm
	oFloat // f
	oBool  // imm
	oWord  // imm
	oPtr   // imm, an address
	oConst // con
	// values without code of their own
	oPair
	oPhi
	// registers that have the same value everywhere
	oBase
	oFrame
	oState

	// Loads of args[0]+imm, or with a second argument, an integer, of
	// args[0]+args[1]<<scale+imm.
	oLoadPtr
	oLoadWord
	oLoadNum // a Value that is a number (or give up)
	oLoadObj // the p of a Value of the kind cc (or give up)
	oLoadInt // 64 bits
	oLoad8
	oLoad8S
	oLoad16
	oLoad16S
	oLoad32
	oLoad32S
	oLoadF32
	oLoadF64
	// Stores likewise, of the last arguments: two for a pair.
	oStore // a Value
	oStore8
	oStore16
	oStore32
	oStoreF32
	oStoreF64
	oStoreInt // 64 bits
	oStorePtr
	oEndTry
	oScratch // args[0] to jitState.scratch
	oAddSlot // the object args[0] gets the property args[1:], in slot aux, and the shape imm
	oHome    // a Value to its place in the frame, imm

	// Guards give up if what they check does not hold. Those that return
	// something return their first argument, about which they say it, and have
	// no register of their own.
	oGuardKind  // args[0] is the address of a Value of the kind imm, whose word is args[1]
	oGuardNum   // args[0] is the word of a number
	oGuardNot   // args[0] is not the word imm
	oGuardShape // the object args[0] has the shape imm
	oGuardPtr   // args[0] is the address imm
	oGuardMem   // the cc bits at args[0]+imm are aux
	oGuardMask  // the 16 bits at args[0]+imm have the bits aux of those aux>>32
	oGuardRoom  // the 64 bits at args[0]+imm are more than aux
	oGuardIndex // args[0] is at least 0 and less than args[1]
	oGuardRange // args[0] is lo to hi
	oGuardPlain // iterating the object args[0], or any array if that is the oState, is as it is by default (jitStubs.plain)
	oGuardBare  // what has the prototype args[0] inherits no elements
	oGuardBool  // args[0] is the word of a boolean, and the result that as a repBool
	oGiveUp     // always

	// conversions
	oUnbox    // the number whose word is args[0]
	oNumber   // the one that undefined, null, a boolean or number is, by its word
	oBox      // the word of a number or boolean
	oIntFloat // an integer as a float
	oToInt    // a float that is an integer of 32 bits (or give up); -0 is none if cc
	oTrunc    // ToInt32 of a float
	oLow      // the lower 32 bits of an integer, as a signed one
	oBoolInt  // a boolean as an integer

	oAdd
	oSub
	oMul // cc: give up for -0
	oMod // of integers that are not negative, by a positive one
	oNeg // of an integer; 0 gives up if cc
	oAnd
	oOr
	oXor
	oShl
	oSar
	oShr
	oAddF
	oSubF
	oMulF
	oDivF
	oNegF
	oAbsF
	oSqrtF
	oRoundF // cc: how
	oMinF
	oMaxF
	oAbs // of an integer
	oMin
	oMax

	// comparisons, with cc
	oLess       // integers
	oLessF      // floats
	oSame       // words or addresses
	oNot        // of a boolean
	oTruthy     // of a word and an address
	oNoNaN      // a float, of which NaN is the one that values can have
	oSameString // args[0] and args[1] are equal strings (or give up)
	oStringItem // the UTF-16 unit args[1] of the string args[0] (or give up)

	oRoom   // the array args[0] has room for one more element
	oNew    // an object that object says
	oJoin   // the strings args[0] and args[1] together (or give up, if that is too long)
	oList   // the entry that the iterRecord args[0], which has a list, is at, or nil
	oFind   // the entry of the orderedMap args[0] for the key in jitState.scratch, or mapNone; args[1] is its address, if it has one
	oDelete // whether args[0] had that key, which it has no more
	oPut    // args[0] has the value there for that key, or if cc the key; args[1:] are their addresses
	oTry    // a try block begins, whose handler is at imm, with aux operands
	oPoll   // at the end of a loop
	oCall   // the call at pc; imm: the place of its this
	oStep   // the instruction at pc as the other compiler has it, or performed by Go
	oResult // what a call returned: the word, or if imm the address; or if a oStep goes on at the next instruction, for a repBool

	// the ends of blocks
	oJump
	oBranch // to succs[0] if args[0], else to succs[1]; cold: imm
	oReturn
)

var oopNames = [...]string{"none", "int", "float", "bool", "word", "ptr", "const", "pair", "phi", "base", "frame", "state",
	"loadptr", "loadword", "loadnum", "loadobj", "loadint", "load8", "load8s", "load16", "load16s", "load32", "load32s", "loadf32", "loadf64",
	"store", "store8", "store16", "store32", "storef32", "storef64", "storeint", "storeptr", "endtry", "scratch", "addslot", "home",
	"guardkind", "guardnum", "guardnot", "guardshape", "guardptr", "guardmem", "guardmask", "guardroom", "guardindex", "guardrange", "guardplain", "guardbare", "guardbool", "giveup",
	"unbox", "number", "box", "intfloat", "toint", "trunc", "low", "boolint",
	"add", "sub", "mul", "mod", "neg", "and", "or", "xor", "shl", "sar", "shr", "addf", "subf", "mulf", "divf", "negf", "absf", "sqrtf", "roundf",
	"minf", "maxf", "abs", "min", "max", "less", "lessf", "same", "not", "truthy", "nonan", "samestring", "stringitem",
	"room", "new", "join", "list", "find", "delete", "put", "try", "poll", "call", "step", "result", "jump", "branch", "return"}

// returnsArg says that the result is the first argument.
func (op oop) returnsArg() bool { return op >= oGuardKind && op <= oGuardBare }

func (op oop) isConst() bool { return op >= oInt && op <= oConst }
func (op oop) isLoad() bool  { return op >= oLoadPtr && op <= oLoadF64 }
func (op oop) isStore() bool { return op >= oStore && op <= oHome }
func (op oop) isGuard() bool { return op >= oGuardKind && op <= oGiveUp }

// leaves says that Go or other code runs meanwhile: no register keeps its
// value.
func (op oop) leaves() bool { return op == oCall || op == oStep }

// helps says that Go may do something meanwhile, after which all registers
// are as they were.
func (op oop) helps() bool {
	return op >= oRoom && op <= oPoll || op == oSameString || op == oStringItem
}

// Integers are exact up to maxSafe, as float64s are.
const maxSafe = 1 << 53

// A value is an instruction and what it results in.
type value struct {
	op     oop
	rep    rep
	cc     uint8
	scale  uint8
	hintI  bool // a float that has been an integer of 32 bits so far
	narrow bool // of an integer that goes beyond 32 bits only the lower half matters
	id     int32
	args   []*value
	imm    int64
	aux    int64
	slot   int32 // of a guard where a loop begins: the variable that it is about, plus 1
	f      float64
	lo, hi int64
	con    Value
	at     place2 // of a load or store: what it accesses
	state  *state // of what may give up
	block  *block
	loop   *loop // of a phi: that it belongs to
	pc     int32
	fr     *inlineFrame // whose pc it is
	object *madeObject  // of an oNew
	unmade bool         // it is none that is needed (findUnmade)
	note   uint8        // what giving up says of the instruction at pc
	hint   kindSet      // of a pair: what it has been
	// of is the value that this is a better version of.
	of *value
	// dep is a guard that this may not come before, though it does not use it.
	dep     *value
	hoisted bool // a guard that is at the start of a loop which it was in
	// as is the instruction that an oStep performs in place of the one at pc.
	as *instr

	keep  bool // it is needed (dropUnused)
	exact bool // see fits32
	regs  regInfo
}

// is reports whether v is a constant integer, and which.
func (v *value) isInt(n int64) bool { return v.op == oInt && v.imm == n }

// kind returns the kind that v has, or false.
func (v *value) kind() (Kind, bool) {
	switch v.rep {
	case repInt, repFloat:
		return KindNumber, true
	case repBool:
		return KindBool, true
	case repConst:
		return v.con.Kind(), true
	case repPair:
		if w := v.args[0]; w.op == oWord {
			return Kind(w.imm), true
		}
	}
	return 0, false
}

func (v *value) isKind(k Kind) bool {
	is, ok := v.kind()
	return ok && is == k
}

func (v *value) isNum() bool { return v.rep == repInt || v.rep == repFloat }

// fits32 says that v is an integer of 32 bits. Such a one has its sign in the
// upper half of its register only if exact, and else perhaps zeros.
func (v *value) fits32() bool { return v.lo >= math.MinInt32 && v.hi <= math.MaxInt32 }

// root returns the value without what is known of it.
func (v *value) root() *value {
	for v.of != nil {
		v = v.of
	}
	return v
}

// plain returns the instruction whose result v is.
func (v *value) plain() *value {
	for v.op.returnsArg() {
		v = v.args[0]
	}
	return v
}

// A place2 is what a load or store accesses, for what may change it.
type place2 struct {
	what memKind
	key  int64
}

type memKind uint8

const (
	memFixed memKind = iota // nothing changes it
	memShape                // of an object; key: which
	memProto
	memEpoch
	memSlots      // the address of an object's properties
	memSlot       // a property; key: its place
	memArray      // address and length of the elements
	memArrayFlags // density, extensibility and writable length survive push/pop
	memItem       // an element of an array
	memBare       // whether arrays inherit any
	memPlain      // whether arrays are iterated as by default
	memTyped      // one of a typed array
	memData       // where a typed array has them
	memCell       // a variable of a closure
	memLex        // a global one
	memOwn        // the cells of the frame
	memIter       // of an iteration; key: which
	memMap        // of the entries of a map or set; key: which
	memFrame      // its variables and operands, which other code leaves results in
)

// A block is a sequence of instructions, the last of which says where the
// code goes on.
type block struct {
	id    int32
	ins   []*value
	preds []*block
	succs []*block
	idom  *block
	depth int32 // in the tree of dominators
	loop  *loop
	cold  bool

	regs blockRegs // (opt_regs.go)
}

func (b *block) end() *value {
	if len(b.ins) == 0 {
		return nil
	}
	return b.ins[len(b.ins)-1]
}

func (b *block) dominates(x *block) bool {
	for x != nil && x.depth > b.depth {
		x = x.idom
	}
	return x == b
}

// A loop of the graph.
type loop struct {
	parent *loop
	depth  int
	before *block // ends where the loop begins
	head   *block
	latch  *block // jumps back
	state  *state // when it begins
	phis   []*value
	notes  *loopNotes
	span   *span
	blocks []*block
	calls  bool
	facts  facts // where it begins
}

func (l *loop) within(outer *loop) bool {
	for ; l != nil; l = l.parent {
		if l == outer {
			return true
		}
	}
	return outer == nil
}

// A state is what the variables and operands of a function are before the
// instruction at pc.
type state struct {
	fr   *inlineFrame
	pc   int32
	vals []*value // nil: it does not matter
	// home says which are in their place in the frame already.
	home []bool
	up   *state // of the function that this one is compiled in, at the call
	// fresh has what is in the new objects that nothing else knows.
	fresh freshMap
}

// graph is what the optimizer makes of a function.
type graph struct {
	blocks []*block
	loops  []*loop
	nvals  int32
	// homes is how many Values of the frame, behind its own, functions in
	// place have (see optPlace).
	homes int
	keep  []any // what the code has the addresses of
}

func (v *value) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "v%d", v.id)
	switch v.rep {
	case repInt:
		fmt.Fprintf(&b, ":i[%d,%d]", v.lo, v.hi)
	case repFloat, repBool, repPtr, repWord, repPair, repConst:
		b.WriteString([]string{":f", ":b", ":p", ":w", ":v", ":c"}[v.rep-repFloat])
	}
	fmt.Fprintf(&b, " = %s", oopNames[v.op])
	switch v.op {
	case oConst:
		fmt.Fprintf(&b, " %v", v.con.Kind())
	case oFloat:
		fmt.Fprintf(&b, " %v", v.f)
	}
	if v.cc != 0 {
		fmt.Fprintf(&b, " cc%d", v.cc)
	}
	if v.imm != 0 || v.op == oInt {
		fmt.Fprintf(&b, " #%d", v.imm)
	}
	for _, a := range v.args {
		if a == nil {
			b.WriteString(" nil")
			continue
		}
		if a.op == oInt {
			fmt.Fprintf(&b, " %d", a.imm)
			continue
		}
		fmt.Fprintf(&b, " v%d", a.id)
	}
	if v.narrow {
		b.WriteString(" narrow")
	}
	if v.fr != nil {
		fmt.Fprintf(&b, "  ; %s:%d", v.fr.fc.name, v.pc)
	}
	return b.String()
}

func (g *graph) String() string {
	var b strings.Builder
	for _, bl := range g.blocks {
		fmt.Fprintf(&b, "b%d:", bl.id)
		if bl.loop != nil {
			fmt.Fprintf(&b, " loop b%d", bl.loop.head.id)
		}
		for _, p := range bl.preds {
			fmt.Fprintf(&b, " <b%d", p.id)
		}
		if bl.cold {
			b.WriteString(" cold")
		}
		b.WriteByte('\n')
		for _, v := range bl.ins {
			fmt.Fprintf(&b, "\t%v", v)
			if v.state != nil {
				fmt.Fprintf(&b, " {%d:", v.state.pc)
				for i, x := range v.state.vals {
					if x != nil {
						fmt.Fprintf(&b, " %d=v%d", i, x.id)
						if i < len(v.state.home) && v.state.home[i] {
							b.WriteByte('*')
						}
					}
				}
				b.WriteByte('}')
			}
			b.WriteByte('\n')
		}
		for _, s := range bl.succs {
			fmt.Fprintf(&b, "\t-> b%d\n", s.id)
		}
	}
	return b.String()
}

func addressOf[T any](p *T) int64 { return int64(uintptr(unsafe.Pointer(p))) }
