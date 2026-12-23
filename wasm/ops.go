package wasm

// The instructions of compiled code. A function's frame is a run of 64-bit
// slots: its locals (parameters first), then one slot for each position of
// its operand stack, two for a v128. An instruction names the slots it
// reads and writes by their index in the frame: a is the slot it writes, b
// and c the slots it reads, and imm an immediate (a constant, a memory
// offset, the target of a branch, an index).
type instr struct {
	op      uint16
	a, b, c uint32
	imm     uint64
}

const (
	opUnreachable        uint16 = iota
	opJmp                       // pc = imm
	opBrIf                      // if r[b] != 0 (i32): pc = imm
	opBrIfNot                   // if r[b] == 0 (i32): pc = imm
	opBrIfZero64                // if r[b] == 0 (i64): pc = imm
	opBrIfNonZero64             // if r[b] != 0 (i64): pc = imm
	opBrTable                   // pc = brTables[imm][min(r[b], len-1)]
	opCheck                     // the head of a loop: an interrupt may stop the code here
	opReturn                    // the results are at b on: copy them to the frame's start and return
	opCall                      // call function imm, its arguments at a on
	opCallIndirect              // call table c's function r[b], of type imm, its arguments at a on
	opReturnCall                // tail call function imm, its arguments at a on
	opReturnCallIndirect        // tail call table c's function r[b] of type imm
	opThrow                     // throw tag imm with the values at a on
	opThrowRef                  // throw the exception r[b]
	opRethrow                   // throw the exception that the catch block's hidden slot imm has
	opConst                     // r[a] = imm
	opConst128                  // r[a], r[a+1] = consts[imm], consts[imm+1]
	opCopy                      // r[a] = r[b]
	opCopy2                     // r[a], r[a+1] = r[b], r[b+1]
	opSelect                    // r[a] = r[imm] != 0 ? r[b] : r[c]
	opSelect2                   // the same for v128
	opGlobalGet                 // r[a] = global imm
	opGlobalSet                 // global imm = r[b]
	opGlobalGet2
	opGlobalSet2
	opRefIsNull // r[a] = r[b] == 0
	opRefFunc   // r[a] = the reference of function imm
	opTableGet  // r[a] = table imm [r[b]]
	opTableSet  // table imm [r[b]] = r[c]
	opTableSize // r[a] = size of table imm
	opTableGrow // r[a] = grow table imm by r[c] elements of r[b]
	opTableFill // fill table imm [r[a] : r[a]+r[c]] with r[b]
	opTableCopy // copy table imm&0xffffffff [r[b]:+r[c]] to table imm>>32 [r[a]:]
	opTableInit // copy element segment imm&0xffffffff [r[b]:+r[c]] to table imm>>32 [r[a]:]
	opElemDrop  // drop element segment imm
	opMemoryInit
	opDataDrop
	opMemoryCopy    // copy [r[b]:+r[c]] to r[a]
	opMemoryFill    // fill [r[a]:+r[c]] with byte r[b]
	opWrap          // r[a] = uint32(r[b])
	opCallRef       // call the function r[b], of type imm, its arguments at a on
	opReturnCallRef // tail call it
	opLast
)

// Fused compare and branch: if r[b] <op> r[c] (opBrCmp) or r[b] <op> c
// (opBrCmpI), as i32, pc = imm; the op is that of the comparison at
// opBrCmp + (wasm opcode - 0x46): eq, ne, lt_s, lt_u, gt_s, gt_u, le_s,
// le_u, ge_s, ge_u.
//
// opBrCmp64 and opBrCmp64I are the same of i64 (at the opcode - 0x51), c
// sign-extended.
const (
	opBrCmp    uint16 = 0x40
	opBrCmpI   uint16 = 0x50
	opBrCmp64  uint16 = 0x60
	opBrCmp64I uint16 = 0x70
)

// Fused tests of bits: at opBrTest + tst*, if r[b] & r[c] is not zero, or
// with tstZero if it is, pc = imm.
const (
	opBrTest uint16 = 0x80

	tstZero = 1 // branch if it is zero
	tstImm  = 2 // the second operand is c, sign-extended
	tst64   = 4 // of i64
)

// isBranch says whether op is a jump to imm.
func isBranch(op uint16) bool {
	return op >= opJmp && op <= opBrIfNonZero64 || op >= opBrCmp && op < opBrCmp64I+10 && op&0xf < 10 ||
		op >= opBrTest && op < opBrTest+8 || op == opBrOnCast || op == opBrOnCastFail
}

// The instructions on structs, arrays and other references. An access of a
// field or an element has as imm the field's kind (fk*), its offset
// (accOffset), and accNull if the reference may be null.
//
// A cast has the reference type to cast to as its imm or its c, with what is
// known of the operand (cast*).
const (
	opStructNew     uint16 = 0x700 + iota // r[a] = a struct of type imm of the c operands from args[b] on
	opStructNewDef                        // r[a] = a struct of type imm, all zero
	opStructGet                           // r[a] = the field imm of r[b]
	opStructSet                           // the field imm of r[b] = r[c]
	opArrayNew                            // r[a] = an array of type imm of r[b] elements r[c]
	opArrayNewDef                         // r[a] = an array of type imm of r[b] elements, all zero
	opArrayNewFixed                       // r[a] = an array of type imm of the c operands from args[b] on
	opArrayNewData                        // r[a] = an array of type imm from data segment c, r[b+1] elements at r[b]
	opArrayNewElem                        // the same from an element segment
	opArrayLen                            // r[a] = the length of r[b]; imm accNull
	opArrayGet                            // r[a] = r[b][r[c]]
	opArraySet                            // r[a][r[b]] = r[c]
	opArrayFill                           // r[b][r[b+1]:+r[c]] = r[b+2]; imm the array's type
	opArrayCopy                           // r[b][r[b+1]:] = r[b+2][r[b+3]:+r[b+4]]; imm the first's type
	opArrayInitData                       // r[b][r[b+1]:] = data segment c [r[b+2]:+r[b+3]]; imm the array's type
	opArrayInitElem                       // the same from an element segment
	opRefTest                             // r[a] = r[b] is of type imm
	opRefCast                             // trap unless r[b] is of type imm
	opNullCheck                           // trap if r[b] is null
	opBrOnCast                            // if r[b] is of type c: pc = imm
	opBrOnCastFail                        // if r[b] is not of type c: pc = imm
	opRefI31                              // r[a] = the i31 of r[b]
	opI31GetS                             // r[a] = the value of i31 r[b]; imm accNull
	opI31GetU
	opGCLast
)

const (
	fk8s = iota
	fk8u
	fk16s
	fk16u
	fk32
	fk64 // a reference too
	fkF32
	fkF64
	fkV128

	accKind   = 0xff
	accNull   = 1 << 8
	accOffset = 32

	// what is known of a cast's operand, in bits that a type does not use
	castNonNull = 1 << 7  // it is not null
	castObject  = 1 << 31 // it is null, a struct or an array
	castMask    = 1<<32 - 1 - castNonNull - castObject
)

// A gcArg is an operand of an instruction with any number of them: a slot,
// or a constant.
type gcArg struct {
	isConst bool
	slot    uint32
	c, c2   uint64
}

// The numeric instructions, the loads and the stores have the code of
// their opcode in the binary format, after opNum; their operands are slots.
// Those after opImm take their second operand as the constant imm. The
// instructions of prefix 0xfc follow opFC, those of 0xfd opSIMD and those of
// 0xfe opAtomic.
const (
	opNum    uint16 = 0x100
	opImm    uint16 = 0x200
	opFC     uint16 = 0x300
	opSIMD   uint16 = 0x400
	opAtomic uint16 = 0x600
)

// hasImm says which numeric instructions have a form with a constant
// operand.
var hasImm [256]bool

func init() {
	for _, op := range []byte{
		0x46, 0x47, 0x48, 0x49, 0x4a, 0x4b, 0x4c, 0x4d, 0x4e, 0x4f, // i32 comparisons
		0x6a, 0x6c, 0x71, 0x72, 0x73, 0x74, 0x75, 0x76, 0x77, 0x78, // i32 add mul and or xor shl shr_s shr_u rotl rotr
		0x51, 0x52, 0x53, 0x54, 0x55, 0x56, 0x57, 0x58, 0x59, 0x5a, // i64 comparisons
		0x7c, 0x7e, 0x83, 0x84, 0x85, 0x86, 0x87, 0x88, 0x89, 0x8a, // i64
	} {
		hasImm[op] = true
	}
}

// A handler is a try block (try_table, or the legacy try) of a function:
// an exception thrown by an instruction in [start, end) goes to the first of
// its catches that takes it, or on to the handler parent (-1: the caller).
// A delegate handler passes it on to next instead.
type handler struct {
	start, end int
	parent     int
	delegate   bool
	next       int
	catches    []catchClause
	hidden     int // legacy try: the hidden slot for its catch blocks' exception, or -1
}

// A catchClause takes the exceptions of tag (-1: all), puts their values at
// slot dst on, and with ref the exception after them, and goes on at pc.
type catchClause struct {
	tag    int
	ref    bool
	target int
	dst    uint32
}

// funcCode is a compiled function.
type funcCode struct {
	ins         []instr
	consts      []uint64
	brTables    [][]uint32
	args        []gcArg
	handlers    []handler
	typ         *FuncType
	paramSlots  int
	localSlots  int // the parameters and the locals
	frameSize   int // slots
	resultSlots int
	hiddenBase  int
	zero        uint32 // the slot, a local, that is always zero, for the accesses at constant addresses; none if there is no memory
	index       uint32
	// Compiled code (native.go): where it begins, where each instruction's
	// code begins, and the calls and exits of the code.
	native uintptr
	code   int // the function's index among the module's code
	start  uint32
	pcOff  []uint32
	sites  []nsite
}

// An nsite is where compiled code calls a function or the host: the
// offset of the code after the call, in its function's code, and the
// instruction's index.
type nsite struct{ off, pc uint32 }
