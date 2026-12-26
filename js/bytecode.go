package js

import (
	"fmt"
	"strings"
)

// Op is a bytecode opcode. Instructions carry up to three int32 operands.
type Op uint8

type instr struct {
	op       Op   // original instruction for the JIT and stepOp
	dispatch Op   // instruction runInner executes after fusion
	strict   bool // class expressions may be stricter than their containing code
	a, b, c  int32
}

// headerWord packs the first four bytes of an instruction for a jitExit.
// Both native compilers resume the same instruction in stepOp.
func (in *instr) headerWord() uint32 {
	w := uint32(in.op) | uint32(in.dispatch)<<8
	if in.strict {
		w |= 1 << 16
	}
	return w
}

// Opcodes. Stack effects are documented as (inputs -> outputs).
const (
	OpNop     Op = iota
	OpPop        // a ->
	OpDup        // a -> a a
	OpDup2       // a b -> a b a b
	OpSwap       // a b -> b a
	OpRot3L      // a b c -> b c a
	OpRot3R      // a b c -> c a b
	OpInsert2    // a b -> b a b
	OpInsert3    // a b c -> c a b c
	OpInsert4    // a b c d -> d a b c d

	OpUndef
	OpNull
	OpTrue
	OpFalse
	OpInt   // A: int value
	OpConst // A: constant index
	OpThisRaw
	OpNewTargetRaw
	OpCalleeRaw
	OpHomeRaw
	OpUninit
	OpArgCount // arguments.length
	OpGetArg   // arguments[key], A=1 mapped (the parameters are in their registers): key -> v

	OpGetLoc    // A
	OpPutLoc    // A: v ->
	OpSetLoc    // A: v -> v
	OpGetLocChk // A, B=atom
	OpPutLocChk // A, B=atom: v ->   (TDZ check)
	OpGetCell
	OpPutCell
	OpSetCell
	OpGetCellChk
	OpPutCellChk
	OpNewCell  // A, C=n: fresh cells A to A+n, B=1: undefined, else uninitialized
	OpCopyCell // A: fresh cell holding the current value
	OpGetClo
	OpPutClo
	OpSetClo
	OpGetCloChk
	OpPutCloChk
	OpResolveGlobal   // A=atom: -> reference marker for a strict assignment
	OpCheckGlobal     // A=atom: marker value -> value, throws if unresolved
	OpGetGlobal       // A=atom
	OpGetGlobalTypeof // A=atom
	OpPutGlobal       // A=atom B=strict: v ->
	OpDeleteVar       // A=atom: -> bool
	OpThrowConst      // A=atom
	OpThrowIfInit     // v ->   throws if v is initialized (super() twice)
	OpCheckThisInit   // v -> v throws if uninit
	OpGlobalDecl      // A=global declaration table index

	OpWithGet     // A=atom B=label: obj -> (found: value, jump)
	OpWithGetRef  // obj -> (found: obj value, jump)
	OpWithResolve // obj -> (found: obj, also value if C, jump)
	OpWithPut     // resolved obj val -> (found: jump) | (undefined: val)
	OpWithDelete  // obj -> (found: bool, jump)

	OpGetField    // A=atom B=cache: obj -> v, or C=1 (super.name): this obj -> this v
	OpGetField2   // obj -> obj v
	OpPutField    // A=atom: obj v ->
	OpGetElem     // obj key -> v
	OpGetElem2    // obj key -> obj v
	OpPutElem     // C=1 to define it: obj key v ->
	OpDeleteField // A=atom: obj -> bool
	OpDeleteElem  // obj key -> bool
	OpSuperCtor   // active function -> parent (possibly null)
	OpSuperBase   // A=atom, for errors: this home -> this obj
	OpSuperRef    // this home key -> this base key
	OpGetSuper    // this base key -> v
	OpGetSuper2   // this base key -> this v
	OpPutSuper    // this base key v ->
	OpGetPrivate  // B=cache: obj sym -> v
	OpGetPrivate2 // obj sym -> obj v
	OpPutPrivate  // obj sym v ->
	OpDefPrivate  // A=0 B=cache: obj sym v -> obj, or A=1 (methods): obj sym -> obj
	OpHasPrivate  // sym obj -> bool
	OpPrivateSym  // A=atom: -> sym
	OpToPropKey   // key -> key'
	// OpToPropKeyRef: obj key -> obj key' (a member reference: a null or
	// undefined obj throws before the key is converted)
	OpToPropKeyRef

	OpObject
	OpArray            // A=count: v... -> arr
	OpArrayPush        // arr v -> arr
	OpArrayHole        // arr -> arr
	OpArraySpread      // arr iterable -> arr
	OpDefineField      // A=atom B=cache: obj v -> obj
	OpDefineElem       // obj key v -> obj
	OpDefineMethod     // A=atom B=flags: obj fn -> obj
	OpDefineMethodE    // B=flags: obj key fn -> obj
	OpSetProto         // obj proto -> obj
	OpCopyDataProps    // A=nexcluded: target src excl... -> target
	OpSetFuncName      // B=prefix: key fn -> key fn
	OpSetHome          // home fn -> fn
	OpSetPrivateMethod // B=kind: fn sym ->
	OpDefineVarObj     // A=atom: obj ->  (define undefined if absent)

	OpClosure      // A=function index
	OpClass        // A=ctor function index, B=has heritage: [heritage] -> ctor proto
	OpSetFieldInit // ctor fn -> ctor
	OpFieldInit    // A=label: this func -> this init | (it has no fields: jump)
	OpCall         // A=argc, C<0 for private exec results: this fn args... -> v
	OpNew          // A=argc: fn args... -> v
	OpApply        // A=mode: this fn arr -> v  (mode 1: fn newTarget arr; 2: super; 3: eval; 4: fn apply thisArg)
	OpSuperCall    // A=argc: parent newTarget args... -> this  (B=1: the function's own arguments)
	OpCallSpread   // A=n B=atom C=spread*: this fn v1..vn iterable -> v, with the elements as arguments too
	OpEval         // A=argc B=eval scope: this fn args... -> v
	OpReturn
	OpReturnUndef
	OpDerivedReturn // v this ->

	OpJmp
	OpJmpFalse
	OpJmpTrue
	OpJmpFalseKeep
	OpJmpTrueKeep
	OpJmpNotNullishKeep
	OpJmpNullish // A=label B=extra pops: v -> (nullish: pop B+1, jump)
	OpTry        // A=catch label
	OpEndTry
	OpThrow
	OpGosub // A=label B=return-address local
	OpRet   // B=local
	OpThrowError

	OpForInStart
	OpForInNext      // A=loc B=label: -> key | jump
	OpGetIter        // A=0 sync 1 async; C=1 for a loop's OpIterNext: obj -> iter
	OpIterNext       // A=loc B=label; C=1 if OpUnpack gets v: -> v | jump
	OpListNext       // A=loc B=label: -> value key | jump; for builtins in JavaScript
	OpUnpack         // A=n B=label; C=1 with the rest: array -> (rest) vn..v1 | jump with it
	OpUnpackable     // A=n B=label: v1..vn -> v1..vn | jump with an array of them
	OpIterNextR      // A=loc: -> result (raw, for await)
	OpIterResult     // B=label: result -> v | jump
	OpIterStep       // A=loc: -> v
	OpIterRest       // A=loc: -> arr
	OpIterClose      // A=loc
	OpIterCloseQ     // A=loc (ignore errors)
	OpAsyncIterClose // A=loc B=label: -> result | jump
	OpCheckObject

	OpInitialYield
	OpYield           // v -> received
	OpResume          // A=return label: received -> received
	OpAwait           // v -> result
	OpYieldStar       // A=iter loc B=return label C=async: received -> innerResult | (jump B: received)
	OpYieldRaw        // A=async: v -> received (sync: v is a raw iterator result)
	OpYieldStarResult // A=done label B=return label: innerResult -> value

	OpTypeof
	OpNot
	OpNeg
	OpPlus
	OpBitNot
	OpInc
	OpDec
	OpToNumeric
	OpAdd
	OpSub
	OpMul
	OpDiv
	OpMod
	OpPow
	OpShl
	OpSar
	OpShr
	OpBitAnd
	OpBitOr
	OpBitXor
	OpEq
	OpNe
	OpStrictEq
	OpStrictNe
	OpLt
	OpLe
	OpGt
	OpGe
	OpInstanceof
	OpIn
	OpToString
	OpTemplateObject // A=const index
	OpRegExp         // A=pattern const B=flags const
	OpImportMeta
	OpImportCall
	OpRequireObjectCoercible
	OpToObject
	OpArguments // A=1 mapped
	OpRestArgs  // A=start index
	OpDebugger
	OpUsing              // A=kind (0 sync, 1 async) B=stack loc: v -> v
	OpDispose            // A=stack loc: (runs disposal; rethrows)
	OpDisposeAsync       // A=stack loc B=prior throw on stack C=value to await; pushes whether to await
	OpCreateDisposeStack // A=loc
	OpObjectLit          // A=n B=literal key list C=cache: v1..vn -> obj

	// for script_builtins.js
	OpToLength // v -> n
	OpCallable // throws if v is no function: v -> v
	OpBuiltin  // A=index in builtinHelpers B=argc: args... -> v

	// Common neighbours in one interpreter step. The first instruction
	// reads the operands of those after it and skips them. The JIT and
	// jumps into the sequence still see the individual instructions.
	OpGetLocGetLoc
	OpGetLocInt
	OpGetLocConst
	OpGetLocField
	OpGetLocField2
	OpGetLocElem
	OpPutLocGetLoc
	OpUninitPutLoc
	OpIncLoc // OpGetLoc(Chk), OpInc, OpPutLoc(Chk) of one variable
	OpDecLoc
	OpEqJmp // a comparison and OpJmpFalse or OpJmpTrue, in the comparisons' order
	OpNeJmp
	OpStrictEqJmp
	OpStrictNeJmp
	OpLtJmp
	OpLeJmp
	OpGtJmp
	OpGeJmp
	OpLast
)

const applyForward = 4 // OpApply with the current frame's own arguments

// what OpCallSpread does with the arguments
const (
	spreadCall  = iota
	spreadNew   // construct: fn newTarget ...
	spreadSuper // super(): parent newTarget ...

	// spreadRoom is how many elements there is room for above its operands.
	spreadRoom = 8
)

var opNames = [...]string{
	"nop", "pop", "dup", "dup2", "swap", "rot3l", "rot3r", "insert2", "insert3", "insert4",
	"undef", "null", "true", "false", "int", "const", "this_raw", "new_target_raw", "callee_raw", "home_raw", "uninit", "arg_count", "get_arg",
	"get_loc", "put_loc", "set_loc", "get_loc_chk", "put_loc_chk",
	"get_cell", "put_cell", "set_cell", "get_cell_chk", "put_cell_chk", "new_cell", "copy_cell",
	"get_clo", "put_clo", "set_clo", "get_clo_chk", "put_clo_chk",
	"resolve_global", "check_global", "get_global", "get_global_typeof", "put_global", "delete_var", "throw_const", "throw_if_init", "check_this_init", "global_decl",
	"with_get", "with_get_ref", "with_resolve", "with_put", "with_delete",
	"get_field", "get_field2", "put_field", "get_elem", "get_elem2", "put_elem", "delete_field", "delete_elem",
	"super_ctor", "super_base", "super_ref", "get_super", "get_super2", "put_super", "get_private", "get_private2", "put_private", "def_private", "has_private", "private_sym", "to_prop_key", "to_prop_key_ref",
	"object", "array", "array_push", "array_hole", "array_spread", "define_field", "define_elem", "define_method", "define_method_e",
	"set_proto", "copy_data_props", "set_func_name", "set_home", "set_private_method", "define_var_obj",
	"closure", "class", "set_field_init", "init_fields", "call", "new", "apply", "super_call", "call_spread", "eval", "return", "return_undef", "derived_return",
	"jmp", "jmp_false", "jmp_true", "jmp_false_keep", "jmp_true_keep", "jmp_not_nullish_keep", "jmp_nullish",
	"try", "end_try", "throw", "gosub", "ret", "throw_error",
	"for_in_start", "for_in_next", "get_iter", "iter_next", "list_next", "unpack", "unpackable", "iter_next_raw", "iter_result", "iter_step", "iter_rest", "iter_close", "iter_close_quiet", "async_iter_close", "check_object",
	"initial_yield", "yield", "resume", "await", "yield_star", "yield_raw", "yield_star_result",
	"typeof", "not", "neg", "plus", "bit_not", "inc", "dec", "to_numeric",
	"add", "sub", "mul", "div", "mod", "pow", "shl", "sar", "shr", "bit_and", "bit_or", "bit_xor",
	"eq", "ne", "strict_eq", "strict_ne", "lt", "le", "gt", "ge", "instanceof", "in",
	"to_string", "template_object", "regexp", "import_meta", "import_call", "require_object_coercible", "to_object",
	"arguments", "rest_args", "debugger", "using", "dispose", "dispose_async", "create_dispose_stack",
	"object_lit", "to_length", "callable", "builtin",
	"get_loc+get_loc", "get_loc+int", "get_loc+const", "get_loc+get_field", "get_loc+get_field2", "get_loc+get_elem", "put_loc+get_loc",
	"uninit+put_loc", "inc_loc", "dec_loc",
	"eq+jmp", "ne+jmp", "strict_eq+jmp", "strict_ne+jmp", "lt+jmp", "le+jmp", "gt+jmp", "ge+jmp",
}

// fuse selects the interpreter's dispatch without changing the bytecode
// the JIT uses to compute stack heights and resume individual instructions.
func fuse(code []instr) {
	for i := range code {
		op := code[i].op
		code[i].dispatch = op
		if i+1 == len(code) {
			break
		}
		next := code[i+1].op
		switch op {
		case OpGetLoc, OpGetLocChk:
			if i+2 < len(code) && (next == OpInc || next == OpDec) && code[i+2].a == code[i].a &&
				(code[i+2].op == OpPutLoc || code[i+2].op == OpPutLocChk) {
				code[i].dispatch = OpIncLoc
				if next == OpDec {
					code[i].dispatch = OpDecLoc
				}
				continue
			}
			if op == OpGetLocChk {
				continue
			}
			switch next {
			case OpGetLoc:
				code[i].dispatch = OpGetLocGetLoc
			case OpInt:
				code[i].dispatch = OpGetLocInt
			case OpConst:
				code[i].dispatch = OpGetLocConst
			case OpGetField:
				code[i].dispatch = OpGetLocField
			case OpGetField2:
				code[i].dispatch = OpGetLocField2
			case OpGetElem:
				code[i].dispatch = OpGetLocElem
			}
		case OpPutLoc:
			if next == OpGetLoc {
				code[i].dispatch = OpPutLocGetLoc
			}
		case OpUninit:
			if next == OpPutLoc {
				code[i].dispatch = OpUninitPutLoc
			}
		case OpEq, OpNe, OpStrictEq, OpStrictNe, OpLt, OpLe, OpGt, OpGe:
			if next == OpJmpFalse || next == OpJmpTrue {
				code[i].dispatch = op - OpEq + OpEqJmp
			}
		}
	}
}

func (o Op) String() string {
	if int(o) < len(opNames) {
		return opNames[o]
	}
	return fmt.Sprintf("op%d", o)
}

// opStack is the stack effect of the ops with a fixed one (emit3 has the
// others): pops, pushes.
var opStack = [OpLast][2]int8{
	OpNop: {0, 0}, OpPop: {1, 0}, OpDup: {1, 2}, OpDup2: {2, 4}, OpSwap: {2, 2}, OpRot3L: {3, 3}, OpRot3R: {3, 3},
	OpInsert2: {2, 3}, OpInsert3: {3, 4}, OpInsert4: {4, 5},
	OpUndef: {0, 1}, OpNull: {0, 1}, OpTrue: {0, 1}, OpFalse: {0, 1}, OpInt: {0, 1}, OpConst: {0, 1},
	OpThisRaw: {0, 1}, OpNewTargetRaw: {0, 1}, OpCalleeRaw: {0, 1}, OpHomeRaw: {0, 1}, OpUninit: {0, 1}, OpArgCount: {0, 1}, OpGetArg: {1, 1},
	OpGetLoc: {0, 1}, OpPutLoc: {1, 0}, OpSetLoc: {1, 1}, OpGetLocChk: {0, 1}, OpPutLocChk: {1, 0},
	OpGetCell: {0, 1}, OpPutCell: {1, 0}, OpSetCell: {1, 1}, OpGetCellChk: {0, 1}, OpPutCellChk: {1, 0},
	OpNewCell: {0, 0}, OpCopyCell: {0, 0},
	OpGetClo: {0, 1}, OpPutClo: {1, 0}, OpSetClo: {1, 1}, OpGetCloChk: {0, 1}, OpPutCloChk: {1, 0},
	OpResolveGlobal: {0, 1}, OpCheckGlobal: {2, 1}, OpGetGlobal: {0, 1}, OpGetGlobalTypeof: {0, 1}, OpPutGlobal: {1, 0}, OpDeleteVar: {0, 1}, OpThrowConst: {0, 0},
	OpThrowIfInit: {1, 0}, OpCheckThisInit: {1, 1}, OpGlobalDecl: {0, 0},
	OpGetField: {1, 1}, OpGetField2: {1, 2}, OpPutField: {2, 0}, OpGetElem: {2, 1}, OpGetElem2: {2, 2}, OpPutElem: {3, 0},
	OpDeleteField: {1, 1}, OpDeleteElem: {2, 1}, OpSuperCtor: {1, 1}, OpSuperBase: {2, 2}, OpSuperRef: {3, 3}, OpGetSuper: {3, 1}, OpGetSuper2: {3, 2}, OpPutSuper: {4, 0},
	OpGetPrivate: {2, 1}, OpGetPrivate2: {2, 2}, OpPutPrivate: {3, 0}, OpHasPrivate: {2, 1},
	OpWithGet: {1, 0}, OpWithGetRef: {1, 0}, OpWithResolve: {1, 0}, OpWithPut: {1, 0}, OpWithDelete: {1, 0},
	OpSetHome: {2, 1}, OpSetPrivateMethod: {2, 0}, OpDefineVarObj: {1, 0}, OpAsyncIterClose: {0, 1},
	OpPrivateSym: {0, 1}, OpToPropKey: {1, 1}, OpToPropKeyRef: {1, 1},
	OpToLength: {1, 1}, OpCallable: {1, 1}, OpObject: {0, 1}, OpArrayPush: {2, 1}, OpArrayHole: {1, 1}, OpArraySpread: {2, 1}, OpDefineField: {2, 1},
	OpDefineElem: {3, 1}, OpDefineMethod: {2, 1}, OpDefineMethodE: {3, 1}, OpSetProto: {2, 1}, OpSetFuncName: {2, 2},
	OpClosure: {0, 1}, OpSetFieldInit: {2, 1}, OpFieldInit: {2, 2}, OpApply: {3, 1},
	OpReturn: {1, 0}, OpReturnUndef: {0, 0}, OpDerivedReturn: {2, 0},
	OpJmp: {0, 0}, OpJmpFalse: {1, 0}, OpJmpTrue: {1, 0},
	OpTry: {0, 0}, OpEndTry: {0, 0}, OpThrow: {1, 0}, OpGosub: {0, 0}, OpRet: {0, 0}, OpThrowError: {0, 0},
	OpForInStart: {1, 1}, OpGetIter: {1, 1}, OpIterNextR: {0, 1}, OpIterStep: {0, 1}, OpIterRest: {0, 1},
	OpIterClose: {0, 0}, OpIterCloseQ: {0, 0}, OpCheckObject: {1, 1},
	OpInitialYield: {0, 0}, OpYield: {1, 1}, OpResume: {1, 1}, OpAwait: {1, 1}, OpYieldRaw: {1, 1},
	OpTypeof: {1, 1}, OpNot: {1, 1}, OpNeg: {1, 1}, OpPlus: {1, 1}, OpBitNot: {1, 1}, OpInc: {1, 1}, OpDec: {1, 1}, OpToNumeric: {1, 1},
	OpAdd: {2, 1}, OpSub: {2, 1}, OpMul: {2, 1}, OpDiv: {2, 1}, OpMod: {2, 1}, OpPow: {2, 1}, OpShl: {2, 1}, OpSar: {2, 1}, OpShr: {2, 1},
	OpBitAnd: {2, 1}, OpBitOr: {2, 1}, OpBitXor: {2, 1}, OpEq: {2, 1}, OpNe: {2, 1}, OpStrictEq: {2, 1}, OpStrictNe: {2, 1},
	OpLt: {2, 1}, OpLe: {2, 1}, OpGt: {2, 1}, OpGe: {2, 1}, OpInstanceof: {2, 1}, OpIn: {2, 1},
	OpToString: {1, 1}, OpTemplateObject: {0, 1}, OpRegExp: {0, 1}, OpImportMeta: {0, 1}, OpImportCall: {2, 1},
	OpRequireObjectCoercible: {1, 1}, OpToObject: {1, 1}, OpArguments: {0, 1}, OpRestArgs: {0, 1}, OpDebugger: {0, 0},
	OpUsing: {1, 1}, OpCreateDisposeStack: {0, 0}, OpYieldStarResult: {1, 1}, OpYieldStar: {1, 1},
}

// disassemble returns a textual listing of a function's bytecode.
func (fc *funcCode) disassemble() string {
	var b strings.Builder
	fmt.Fprintf(&b, "function %s: params=%d locals=%d cells=%d stack=%d captures=%d\n", fc.name, fc.nparams, fc.nlocals, fc.ncells, fc.maxStack, len(fc.captures))
	for i, in := range fc.code {
		fmt.Fprintf(&b, "%4d  %-22s %d %d %d\n", i, in.dispatch, in.a, in.b, in.c)
	}
	for _, f := range fc.funcs {
		b.WriteString(f.disassemble())
	}
	return b.String()
}

// jumps returns whether an instruction jumps to in.a and in.b, and whether
// the next one follows it.
func jumps(in *instr) (a, b, next bool) {
	switch in.op {
	case OpJmp:
		return true, false, false
	case OpGosub: // (a finally block comes back by OpRet)
		return true, false, true
	case OpJmpFalse, OpJmpTrue, OpJmpFalseKeep, OpJmpTrueKeep, OpJmpNotNullishKeep, OpJmpNullish, OpTry, OpResume, OpFieldInit:
		return true, false, true
	case OpWithGet, OpWithGetRef, OpWithResolve, OpWithPut, OpWithDelete, OpForInNext, OpIterNext, OpListNext, OpUnpack, OpUnpackable, OpIterResult, OpAsyncIterClose, OpYieldStar:
		return false, true, true
	case OpYieldStarResult:
		return true, true, true
	case OpReturn, OpReturnUndef, OpDerivedReturn, OpThrow, OpThrowError, OpThrowConst, OpRet:
		return false, false, false
	}
	return false, false, true
}
