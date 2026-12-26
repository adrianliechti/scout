package js

import (
	"math"
	"slices"
	"sync"
	"weak"

	"github.com/adrianliechti/scout/js/parser"
)

// sourceInfo is shared by all functions compiled from one source text.
type sourceInfo struct {
	mu    sync.Mutex // guards lines (shared compiled code)
	file  string     // the script's name: its URL, "" for unnamed scripts and eval code
	src   string
	lines parser.LineIndex
	// builtin marks the embedder's own platform code (CompileBuiltin): its
	// functions read as native and its frames stay out of stack traces.
	builtin bool
	// native marks the engine's own (script_builtins.js) among these: V8 shows such
	// frames.
	native bool
	// sourceURL is the name a //# sourceURL= comment gives the script; it
	// stands for file in stack traces.
	sourceURL string
	// lineOff and colOff place the text in its resource, such as an
	// inline script in its document: line l of the text is line l+lineOff
	// there, and line colLine (1-based; 0 for none) also starts colOff
	// columns in. With a sourceURL, positions are the text's own (as in V8).
	lineOff, colOff, colLine int
	// eval is set for code from eval and the Function constructor (dynFn):
	// origin is V8's "eval at f (url:1:2)" note of where it came from, and
	// referrer the calling script's name, for import().
	eval  bool
	dynFn bool
	// handler is the name of the function of an event handler attribute
	// (CompileHandler), which has no binding of its name
	handler  string
	origin   string
	referrer string
	// code is the whole code compiled from an eval's text, which is there
	// for the next eval of it as long as one of its functions
	code *scriptCode
}

// position is the line and column of off as stack traces give them.
func (si *sourceInfo) position(off int) (int, int) {
	l, c := si.ownPosition(off)
	if si.sourceURL != "" {
		return l, c
	}
	return si.inResource(l, c)
}

// inResource converts a position in the text into one in its resource.
func (si *sourceInfo) inResource(l, c int) (int, int) {
	if l == si.colLine {
		c += si.colOff
	}
	return l + si.lineOff, c
}

// ownPosition is the position of off in the text itself (V8's "no offset"
// positions, as eval origins give them).
func (si *sourceInfo) ownPosition(off int) (int, int) {
	si.mu.Lock()
	defer si.mu.Unlock()
	return parserPosition(si.src, &si.lines, off)
}

// name is what stack traces call the script: its sourceURL, else its name.
func (si *sourceInfo) name() string {
	if si.sourceURL != "" {
		return si.sourceURL
	}
	return si.file
}

// evalOrigin describes the code for the eval origins of code it evals.
func (si *sourceInfo) evalOrigin() string {
	if si.sourceURL != "" {
		return si.sourceURL
	}
	return si.origin
}

// importReferrer is the name import() resolves against.
func (si *sourceInfo) importReferrer() string {
	if si.eval || si.referrer != "" {
		return si.referrer
	}
	return si.file
}

// capture describes how a closure obtains one captured cell from the frame
// that creates it.
type capture struct {
	fromCell bool  // parent's own cell (else parent's closure slot)
	idx      int32 // same width as the bytecode slot operand
}

// evalVar describes one binding visible at a direct eval call site.
type evalVar struct {
	name       string
	kind       varKind
	tdz        bool
	isConst    bool
	inVarScope bool
	withObj    bool // with-object scope marker
	varObj     bool // eval variable object marker
	cap        capture
	scopeDepth int // index of the lexical scope this var belongs to
}

// evalScope is the compile-time snapshot of the scope chain at a direct eval
// call site.
type evalScope struct {
	vars           []evalVar
	strict         bool
	allowNewTarget bool
	allowSuperProp bool
	allowSuperCall bool
	inClassField   bool
	inParams       bool // eval in a parameter list
	hasVarObj      bool
	funcScopeDepth int // depth of the caller's variable scope (-1 = global)
}

type globalDecl struct {
	vars      []Atom // var names
	annexB    []Atom // conditional var bindings for block-level functions
	annexBase int    // first register holding the corresponding decisions
	funcs     []Atom // function names (values assigned by code)
	lexical   []Atom
	consts    []bool
	isEval    bool
}

// funcCode is a compiled function template (QuickJS "function bytecode").
type funcCode struct {
	codeHead
	codeBody
	// lazy is how to compile it, if that waits until it is called: until then
	// there is no code (lazy_code.go).
	lazy *lazyCode
	// img is its image for other runtimes, if there is to be one (code_image.go).
	img    *codeImage
	jitted // (jit.go)
}

// codeHead is fixed before the enclosing function runs. Its compiler may
// read the captures and generator flag of an OpClosure in the background
// while the first call of this function compiles or installs its body.
type codeHead struct {
	captures []capture
	source   *sourceInfo
	kind     parser.FuncKind
	strict   bool
	isArrow  bool
	isAsync  bool
	isGen    bool
}

// codeBody is what the compiler makes of a function. Pages have tens of
// thousands of them, and call few: it is small, and extra has what most
// functions have nothing of.
type codeBody struct {
	name     string
	inferred string // the name V8 would infer for an anonymous function
	code     []instr
	pos      []int32
	consts   []Value
	funcs    []*funcCode
	nameStr  *String
	extra    *codeExtra

	start, end int32
	funcPos    int32
	length     int32 // the "length" property
	nparams    int32 // parameter registers
	nlocals    int32
	ncells     int32
	maxStack   int32
	ncache     int32

	awaits     bool // it is async and has an await
	readsArgs  bool // it can see arguments beyond its parameters
	isProgram  bool
	isModule   bool
	isEvalCode bool // direct or indirect eval code
	usesThis   bool
	mappedArgs bool
	// class info
	isClassCtor bool
	isDerived   bool
	hasFields   bool
	// needsHome reports whether the function uses super
	needsHome bool
}

type codeExtra struct {
	litKeys     [][]Atom // property keys of OpObjectLit literals
	evalScopes  []*evalScope
	globalDecls []*globalDecl
	// srcText is the text of the function if it isn't what is from start to
	// end (that of a default class constructor)
	srcText string
	// paramCells maps parameter index -> cell index for mapped arguments
	paramCells []int
}

// more returns the extra of a function that is being compiled.
func (b *codeBody) more() *codeExtra {
	if b.extra == nil {
		b.extra = &codeExtra{}
	}
	return b.extra
}

// ofEngine reports whether fc is of a builtin in script_builtins.js.
func (fc *funcCode) ofEngine() bool { return fc.source != nil && fc.source.native }

// codeInst holds the per-runtime state of a funcCode: its inline caches and
// the instances of nested functions. Compiled code itself is immutable once
// built and may be shared by several runtimes (see Compile).
type codeInst struct {
	caches   []propCache
	children []*codeInst
	// calls and loops count what makes the code worth compiling to machine
	// code, seen has what the compiler should know of each instruction.
	calls, loops uint32
	seen         []uint8
	targets      map[int]callTarget // the functions that calls called (noteClosure)
	news         bool               // seen has calls that the machine code does not know
	fresh        freshObjects
	fnSlots      []Value       // the first slots of its functions
	made         *madeClosures // some of its functions, for compiled code
	opt          *optInst      // what the optimizer knows (opt.go)
	optID        uint64        // that tells its code of which instance the closure is
}

// freshObjects are for the instances that a constructor makes.
type freshObjects struct {
	// slots is how many properties the instances were seen to have: they
	// get room for as many.
	slots int
	// stock has objects with the prototype proto for compiled code.
	stock  stock[Object]
	proto  *Object
	supply *freshSupply
}

// A freshSupply makes objects for a constructor.
type freshSupply struct {
	supply[Object]
	slots int // that the objects have room for
	// sample is the first object that was taken of some of the lists there were.
	sample  weak.Pointer[Object]
	sampled bool // sample was not looked at
}

// newCodeInst creates an instance; its caches are allocated when the code
// first runs (see exec), since many functions are created but never called.
func newCodeInst(fc *funcCode) *codeInst {
	return &codeInst{}
}

// child returns the instance of the nested function fc.funcs[i].
func (ci *codeInst) child(fc *funcCode, i int) *codeInst {
	if ci.children == nil {
		ci.children = make([]*codeInst, len(fc.funcs))
	}
	c := ci.children[i]
	if c == nil {
		c = newCodeInst(fc.funcs[i])
		ci.children[i] = c
	}
	return c
}

func (fc *funcCode) sourceText() string {
	if fc.extra != nil && fc.extra.srcText != "" {
		return fc.extra.srcText
	}
	if fc.source == nil || fc.end <= fc.start || int(fc.end) > len(fc.source.src) {
		return ""
	}
	return fc.source.src[fc.start:fc.end]
}

// offset returns the source offset for a pc.
func (fc *funcCode) offset(pc int) int {
	if pc >= len(fc.pos) {
		pc = len(fc.pos) - 1
	}
	if pc < 0 {
		return int(fc.funcPos)
	}
	return int(fc.pos[pc])
}

// position returns the line and column for a pc.
func (fc *funcCode) position(pc int) (int, int) {
	if fc.source == nil {
		return 0, 0
	}
	if pc >= len(fc.pos) {
		pc = len(fc.pos) - 1
	}
	if pc < 0 {
		return fc.source.position(int(fc.funcPos))
	}
	return fc.source.position(int(fc.pos[pc]))
}

type label struct {
	pos   int
	refs  []int
	depth int
}

type ctrlKind uint8

const (
	ctrlLoop ctrlKind = iota
	ctrlSwitch
	ctrlLabel
	ctrlTry
	ctrlFinally
	ctrlIter
	ctrlDispose
)

type ctrlEntry struct {
	kind       ctrlKind
	labels     []string
	breakL     *label
	continueL  *label
	iterLoc    int
	async      bool
	finallyL   *label
	retLoc     int
	disposeLoc int
	loop       *ctrlEntry // for ctrlIter: the owning loop
	parent     *ctrlEntry
}

// funcState holds per-function compilation state.
type funcState struct {
	c        *compiler
	parent   *funcState
	f        *parser.Func
	scope    *scope
	strict   bool
	isArrow  bool
	hasEval  bool
	dummy    bool             // eval-outer dummy parent
	inParams bool             // emitting non-simple parameter initializers
	forward  *parser.CallExpr // final f.apply(receiver, arguments) without other uses
	// body is the scope of what the body declares, if it isn't in scope
	body    *scope
	kind    parser.FuncKind
	isAsync bool
	isGen   bool
	program bool
	isEval  bool
	module  bool

	code          *funcCode
	insts         []instr
	pos           []int32
	consts        []Value
	constStr      map[string]int
	constNum      map[uint64]int
	nregs         int
	ncells        int
	depth         int
	maxDepth      int
	bound         int // where a label was bound last
	captures      []capture
	captured      []*variable       // of captures
	firstCaptured [2]*variable      // initial storage for captured, local to compilation
	captureIdx    map[*variable]int // the place in them if they are many
	ctrl          *ctrlEntry
	curPos        int
	ncache        int
	litKeys       [][]Atom
	chainL        *label
	// completionReg holds the result of a script or eval, -1 elsewhere.
	completionReg int
	// evalVarDefs lists var/function names declared by a sloppy direct eval
	evalVarDefs []string

	// patSrc is the expression whose value an array pattern destructures,
	// for V8's "x is not iterable" (emitArrayPattern takes it once)
	patSrc parser.Expr
}

func (fs *funcState) isDerivedCtor() bool {
	for f := fs; f != nil; f = f.parent {
		if !f.isArrow {
			return f.kind == parser.FuncDerivedConstructor
		}
	}
	return false
}

func (fs *funcState) needsArgumentsForParams() bool { return false }

type compileError struct{ err *parser.SyntaxError }

type compiler struct {
	r          *Runtime
	src        *sourceInfo
	prog       *parser.Program
	scopes     map[any]*scope
	funcStates map[*parser.Func]*funcState
	classInit  map[*parser.ClassDef][2]*parser.Func
	defCtors   map[*parser.ClassDef]*parser.Func
	ctorClass  map[*parser.Func]*parser.ClassDef // of the constructors
	lines      parser.LineIndex
	evalOuter  *evalScope
	module     *moduleInfo
	handler    bool // the function of sourceInfo.handler was seen
	// annexB: block-level function declarations hoisted to a var binding
	// (Annex B.3.2). -1 for local vars. Global entries are the register
	// plus one that says whether the extra binding was allowed.
	annexB map[*parser.FuncDecl]int
	// argReads are the reads of arguments.length and arguments[i] that need
	// no object
	argReads map[*parser.MemberExpr]bool
	// gnames collects the dynamic global atoms of shareable code (r == nil)
	gnames    map[Atom]bool
	templates bool // there is a tagged template
	// bufs are the buffers of the functions finished, for further ones
	bufs []codeBufs
	// decls is a buffer of checkRedeclarations
	decls []bodyDecl
	// pool holds temporary records for scope analysis and compilation.
	pool *scopePool
}

// codeBufs is what a function's code is assembled in.
type codeBufs struct {
	insts    []instr
	pos      []int32
	consts   []Value
	constStr map[string]int
	constNum map[uint64]int
}

func newCompiler(r *Runtime, prog *parser.Program, src *sourceInfo) *compiler {
	return &compiler{
		r: r, prog: prog, src: src,
		scopes:     map[any]*scope{},
		annexB:     map[*parser.FuncDecl]int{},
		funcStates: map[*parser.Func]*funcState{},
		classInit:  map[*parser.ClassDef][2]*parser.Func{},
		defCtors:   map[*parser.ClassDef]*parser.Func{},
	}
}

// dotBefore is the offset of the '.' (or '?.') before the property name
// at off, or off.
func (c *compiler) dotBefore(off int) int {
	src := c.src.src
	for i := off - 1; i >= 0; i-- {
		switch src[i] {
		case ' ', '\t', '\n', '\r':
			continue
		case '.':
			if i > 0 && src[i-1] == '?' {
				return i - 1
			}
			return i
		}
		break
	}
	return off
}

func (c *compiler) syntaxErrorAt(off int, msg string) {
	line, col := c.src.position(off)
	panic(compileError{&parser.SyntaxError{Msg: msg, Offset: off, Line: line, Column: col, File: c.src.file}})
}

func (c *compiler) dummyParent() *funcState {
	fs := c.newFuncState(nil, nil)
	fs.dummy = true
	return fs
}

func (c *compiler) newFuncState(f *parser.Func, parent *funcState) *funcState {
	var fs *funcState
	if c.pool != nil {
		fs = c.pool.states.next()
	} else {
		fs = new(funcState)
	}
	*fs = funcState{c: c, parent: parent, f: f, completionReg: -1}
	if f != nil {
		fs.strict = f.Strict
		fs.isArrow = f.Kind == parser.FuncArrow
		fs.kind = f.Kind
		fs.isAsync = f.IsAsync
		fs.isGen = f.IsGenerator
		if f.Kind == parser.FuncClassFieldInit || f.Kind == parser.FuncStaticBlock || f.Kind == parser.FuncClassConstructor || f.Kind == parser.FuncDerivedConstructor {
			fs.strict = true
		}
	}
	return fs
}

// defaultConstructor synthesizes the implicit class constructor.
func (c *compiler) defaultConstructor(cd *parser.ClassDef) *parser.Func {
	if f, ok := c.defCtors[cd]; ok {
		return f
	}
	kind := parser.FuncClassConstructor
	if cd.Super != nil {
		kind = parser.FuncDerivedConstructor
	}
	f := &parser.Func{Kind: kind, Strict: true, SimpleParams: true, Start: cd.Start, End: cd.End, Class: cd}
	c.defCtors[cd] = f
	return f
}

// classInitFuncs returns synthetic functions for instance and static
// initialization of a class (nil when not needed).
func (c *compiler) classInitFuncs(cd *parser.ClassDef) (*parser.Func, *parser.Func) {
	if fs, ok := c.classInit[cd]; ok {
		return fs[0], fs[1]
	}
	var inst, stat *parser.Func
	for _, m := range cd.Members {
		switch m.Kind {
		case parser.ClassField, parser.ClassAccessor:
			if m.Static {
				if stat == nil {
					stat = &parser.Func{Kind: parser.FuncClassFieldInit, Strict: true, SimpleParams: true, Class: cd, Start: cd.Start, End: cd.Start}
				}
			} else if inst == nil {
				inst = &parser.Func{Kind: parser.FuncClassFieldInit, Strict: true, SimpleParams: true, Class: cd, Start: cd.Start, End: cd.Start}
			}
		case parser.ClassStaticBlock:
			if stat == nil {
				stat = &parser.Func{Kind: parser.FuncClassFieldInit, Strict: true, SimpleParams: true, Class: cd, Start: cd.Start, End: cd.Start}
			}
		case parser.ClassMethod, parser.ClassGetter, parser.ClassSetter:
			if m.Private && !m.Static && inst == nil {
				inst = &parser.Func{Kind: parser.FuncClassFieldInit, Strict: true, SimpleParams: true, Class: cd, Start: cd.Start, End: cd.Start}
			}
		}
	}
	c.classInit[cd] = [2]*parser.Func{inst, stat}
	return inst, stat
}

// ---------------------------------------------------------------------------
// emission helpers

func (fs *funcState) emit(op Op, a, b int32) int {
	return fs.emit3(op, a, b, 0)
}

func (fs *funcState) emit3(op Op, a, b, c int32) int {
	if n := len(fs.insts); op == OpPutLoc && n > 0 && fs.insts[n-1].op == OpDup && fs.bound != n {
		fs.insts[n-1] = instr{op: OpSetLoc, a: a}
		fs.adjust(-1)
		return n - 1
	}
	if n := len(fs.insts); op == OpNewCell && n > 0 && fs.bound != n {
		if l := &fs.insts[n-1]; l.op == OpNewCell && l.b == b && l.a+l.c+1 == a {
			l.c++
			return n - 1
		}
	}
	// These slices are scratch. Grow both together, avoiding repeated
	// copies of long instruction streams. For exceptionally large
	// functions let append use its more conservative growth rate.
	if n := len(fs.insts); n == cap(fs.insts) && n >= 512 && n < 1<<18 {
		fs.insts = append(make([]instr, 0, 2*n), fs.insts...)
		fs.pos = append(make([]int32, 0, 2*n), fs.pos...)
	}
	fs.insts = append(fs.insts, instr{op: op, strict: fs.strict, a: a, b: b, c: c})
	fs.pos = append(fs.pos, int32(fs.curPos))
	switch op {
	case OpArray:
		fs.adjust(1 - int(a))
	case OpCall:
		fs.adjust(-int(a) - 1)
	case OpEval:
		fs.adjust(-int(a) - 1)
	case OpNew:
		fs.adjust(-int(a))
	case OpObjectLit:
		fs.adjust(1 - int(a))
	case OpBuiltin:
		fs.adjust(1 - int(b))
	case OpUnpack:
		fs.adjust(int(a) + int(c) - 1)
	case OpListNext:
		fs.adjust(2)
	case OpUnpackable:
	case OpRestArgs: // (in place of a call the optimizer has the values there first)
		fs.maxDepth = max(fs.maxDepth, fs.depth+madeSlots)
		fs.adjust(1)
	case OpSuperCall:
		if b != 0 {
			fs.maxDepth = max(fs.maxDepth, fs.depth+spreadRoom)
		}
		fs.adjust(-int(a) - 1)
	case OpCallSpread:
		// (compiled code puts the arguments in front of the new frame)
		fs.maxDepth = max(fs.maxDepth, fs.depth+int(a)+2+spreadRoom)
		fs.adjust(-int(a) - 2)
	case OpCopyDataProps:
		fs.adjust(-int(a) - 1)
	case OpDispose:
		if b == 1 {
			fs.adjust(-1)
		}
	case OpDisposeAsync:
		if b == 0 {
			fs.adjust(1)
		}
	case OpDefPrivate:
		if a == 1 {
			fs.adjust(-1)
		} else {
			fs.adjust(-2)
		}
	case OpClass:
		if b&1 != 0 {
			fs.adjust(1)
		} else {
			fs.adjust(2)
		}
	default:
		fs.adjust(int(opStack[op][1]) - int(opStack[op][0]))
	}
	return len(fs.insts) - 1
}

func (fs *funcState) op(op Op) int { return fs.emit(op, 0, 0) }

func (fs *funcState) adjust(d int) {
	fs.depth += d
	if fs.depth > fs.maxDepth {
		fs.maxDepth = fs.depth
	}
	if fs.depth < 0 {
		fs.depth = 0
	}
}

func (fs *funcState) newLabel() *label { return &label{pos: -1, depth: -1} }

// jump emits a jump-like instruction to l. depthAtTarget is the operand
// depth when the jump is taken.
func (fs *funcState) jump(op Op, l *label, b int32) {
	i := fs.emit(op, 0, b)
	var target int
	switch op {
	case OpJmp:
		target = fs.depth
	case OpJmpFalse, OpJmpTrue:
		target = fs.depth
	case OpJmpFalseKeep, OpJmpTrueKeep, OpJmpNotNullishKeep:
		target = fs.depth
		fs.adjust(-1)
	case OpJmpNullish:
		target = fs.depth - 1 - int(b)
	case OpFieldInit:
		target = fs.depth - 2
	case OpWithGet, OpWithGetRef, OpWithResolve, OpWithPut, OpWithDelete:
		// handled by caller
		target = -1
	default:
		target = -1
	}
	if target >= 0 && l.depth < 0 {
		l.depth = target
	}
	if l.pos >= 0 {
		fs.insts[i].a = int32(l.pos)
	} else {
		l.refs = append(l.refs, i)
	}
}

// jumpRef records a reference to l from instruction i operand A (or B/C).
func (fs *funcState) labelRef(i int, l *label, field int) {
	if l.pos >= 0 {
		fs.setOperand(i, field, l.pos)
		return
	}
	l.refs = append(l.refs, i|field<<28)
}

func (fs *funcState) setOperand(i, field, v int) {
	switch field {
	case 0:
		fs.insts[i].a = int32(v)
	case 1:
		fs.insts[i].b = int32(v)
	case 2:
		fs.insts[i].c = int32(v)
	}
}

func (fs *funcState) bind(l *label) {
	if l.pos >= 0 {
		panic("compiler: label bound twice")
	}
	l.pos = len(fs.insts)
	fs.bound = l.pos
	for _, ref := range l.refs {
		field := ref >> 28
		i := ref & (1<<28 - 1)
		fs.setOperand(i, field, l.pos)
	}
	l.refs = nil
	if l.depth >= 0 {
		fs.depth = l.depth
	}
}

// bindAt binds l and forces the operand depth.
func (fs *funcState) bindDepth(l *label, depth int) {
	fs.bind(l)
	fs.depth = depth
}

// stringIdx looks up the parser's WTF-8 bytes before making a JS
// string. This also avoids encoding a wide literal back to WTF-8.
func (fs *funcState) stringIdx(s string) int32 {
	if i, ok := fs.constStr[s]; ok {
		return int32(i)
	}
	if fs.constStr == nil {
		fs.constStr = map[string]int{}
	}
	fs.constStr[s] = len(fs.consts)
	return fs.addConst(StringValue(s))
}

func (fs *funcState) numberIdx(v Value) int32 {
	bits := math.Float64bits(v.num())
	if i, ok := fs.constNum[bits]; ok {
		return int32(i)
	}
	if fs.constNum == nil {
		fs.constNum = map[uint64]int{}
	}
	fs.constNum[bits] = len(fs.consts)
	return fs.addConst(v)
}

func (fs *funcState) addConst(v Value) int32 {
	fs.consts = append(fs.consts, v)
	return int32(len(fs.consts) - 1)
}

func (fs *funcState) emitString(s string) {
	fs.emit(OpConst, fs.stringIdx(s), 0)
}

func (fs *funcState) emitNumber(f float64) {
	if i := int32(f); float64(i) == f && !(f == 0 && math.Signbit(f)) {
		fs.emit(OpInt, i, 0)
		return
	}
	fs.emit(OpConst, fs.numberIdx(Number(f)), 0)
}

func (fs *funcState) atom(name string) int32 {
	if fs.c.r == nil {
		return int32(fs.c.globalAtom(name))
	}
	return int32(fs.c.r.atoms.internGo(name))
}

// globalAtom interns a name of shareable code in the global table and
// records it (Script.names).
func (c *compiler) globalAtom(name string) Atom {
	a := gatoms.intern(name)
	if a >= atomFirstDynamic && !a.isIndex() {
		if c.gnames == nil {
			c.gnames = map[Atom]bool{}
		}
		c.gnames[a] = true
	}
	return a
}

// markShared prepares code compiled without a runtime for sharing: every
// string reachable from it is flagged shared (so no runtime caches a local
// atom in it) and short string constants get their global atom, if any.
func markShared(c *compiler, fc *funcCode) {
	markStr := func(s *String) {
		if s == nil || s.shared {
			return
		}
		s.flatten()
		if !s.isWide() && s.Len() <= 32 && s.atom == 0 {
			// (only one there is: a text that is no name, such as ")", would
			// clash with the local atom of a runtime that met it before)
			if a, ok := gatoms.lookup(s.ascii()); ok && !a.isIndex() {
				s.atom = c.globalAtom(s.ascii())
			}
		}
		s.shared = true
	}
	for i, v := range fc.consts {
		switch v.Kind() {
		case KindString:
			markStr(v.str())
		case kindInternal:
			if site := (*templateSite)(v.p); site != nil {
				for _, x := range site.cooked {
					if x.IsString() {
						markStr(x.str())
					}
				}
				for _, x := range site.raw {
					if x.IsString() {
						markStr(x.str())
					}
				}
			}
		}
		_ = i
	}
	if fc.nameStr == nil {
		fc.nameStr = NewString(fc.name)
	}
	markStr(fc.nameStr)
	for _, f := range fc.funcs {
		markShared(c, f)
	}
}

func (fs *funcState) newReg() int {
	fs.nregs++
	return fs.nregs - 1
}

func (fs *funcState) newCache() int32 {
	fs.ncache++
	return int32(fs.ncache - 1)
}

func (fs *funcState) setPos(n parser.Node) {
	switch x := n.(type) {
	case nil:
	case *parser.CallExpr:
		fs.curPos = x.At // where V8 places calls and accesses
	case *parser.MemberExpr:
		fs.curPos = x.At
	case *parser.TaggedTemplate:
		fs.curPos = x.Quasi.Pos()
	default:
		fs.curPos = n.Pos()
	}
}

// ---------------------------------------------------------------------------
// variable storage

func (fs *funcState) allocVar(v *variable) {
	if v.allocated {
		return
	}
	v.allocated = true
	if v.cloIdx >= 0 {
		return
	}
	if v.captured {
		v.isCell = true
		v.idx = fs.ncells
		fs.ncells++
	} else {
		v.idx = fs.newReg()
	}
}

// captureIndex returns the closure slot index through which fs accesses v.
func (fs *funcState) captureIndex(v *variable) int {
	// A synthetic outer scope (first call or direct eval) already
	// describes this closure in slot order. A nested function must
	// still capture through its own parent first.
	if v.sc.fn == fs.parent && v.sc.kind == scEvalOuter {
		return v.idx
	}
	if fs.captureIdx != nil {
		if i, ok := fs.captureIdx[v]; ok {
			return i
		}
	} else if i := slices.Index(fs.captured, v); i >= 0 {
		return i
	}
	var cp capture
	if v.sc.fn == fs.parent {
		if v.cloIdx >= 0 {
			cp = capture{fromCell: false, idx: int32(v.cloIdx)}
		} else {
			if !v.isCell {
				// should not happen: captured variables are cells
				v.isCell = true
			}
			cp = capture{fromCell: true, idx: int32(v.idx)}
		}
	} else {
		cp = capture{fromCell: false, idx: int32(fs.parent.captureIndex(v))}
	}
	fs.addCapture(v, cp)
	return len(fs.captures) - 1
}

func (fs *funcState) addCapture(v *variable, cp capture) {
	fs.captures = append(fs.captures, cp)
	if fs.captured == nil {
		fs.captured = fs.firstCaptured[:0]
	}
	fs.captured = append(fs.captured, v)
	if fs.captureIdx != nil {
		fs.captureIdx[v] = len(fs.captures) - 1
	} else if len(fs.captured) > 16 {
		fs.captureIdx = make(map[*variable]int, len(fs.captured))
		for i, v := range fs.captured {
			fs.captureIdx[v] = i
		}
	}
}

// varAccess returns the op family and index to access v from fs.
// kind: 0 = register, 1 = own cell, 2 = closure
func (fs *funcState) varAccess(v *variable) (int, int32) {
	if v.sc.fn == fs {
		if v.cloIdx >= 0 {
			return 2, int32(v.cloIdx)
		}
		if !v.allocated {
			fs.allocVar(v)
		}
		if v.isCell {
			return 1, int32(v.idx)
		}
		return 0, int32(v.idx)
	}
	return 2, int32(fs.captureIndex(v))
}

var getOps = [3][2]Op{{OpGetLoc, OpGetLocChk}, {OpGetCell, OpGetCellChk}, {OpGetClo, OpGetCloChk}}
var putOps = [3][2]Op{{OpPutLoc, OpPutLocChk}, {OpPutCell, OpPutCellChk}, {OpPutClo, OpPutCloChk}}

// emitGetVar loads a variable (with TDZ check when needed).
func (fs *funcState) emitGetVar(v *variable) {
	k, idx := fs.varAccess(v)
	if v.tdz && !(v.ready && k != 2) {
		fs.emit(getOps[k][1], idx, fs.atom(v.name))
	} else {
		fs.emit(getOps[k][0], idx, 0)
	}
}

// emitGetVarRaw loads a variable without TDZ check.
func (fs *funcState) emitGetVarRaw(v *variable) {
	k, idx := fs.varAccess(v)
	fs.emit(getOps[k][0], idx, 0)
}

// emitInitVar stores into a variable without checks (declaration).
func (fs *funcState) emitInitVar(v *variable) {
	k, idx := fs.varAccess(v)
	fs.emit(putOps[k][0], idx, 0)
}

// emitPutVar assigns to a variable (value on stack is consumed).
func (fs *funcState) emitPutVar(v *variable) {
	if v.kind == vkFuncName {
		if fs.strict {
			fs.op(OpPop)
			fs.emit(OpThrowConst, fs.atom(v.name), 0)
		} else {
			fs.op(OpPop)
		}
		return
	}
	if v.isConst {
		if v.tdz {
			fs.emitGetVar(v)
			fs.op(OpPop)
		}
		fs.op(OpPop)
		fs.emit(OpThrowConst, fs.atom(v.name), 0)
		return
	}
	k, idx := fs.varAccess(v)
	if v.tdz && !(v.ready && k != 2) {
		fs.emit(putOps[k][1], idx, fs.atom(v.name))
	} else {
		fs.emit(putOps[k][0], idx, 0)
	}
}

// resolution of an identifier: dynamic scopes (with objects / eval var
// objects) to probe, then a static variable or global.
type resolution struct {
	dyn         []*variable
	v           *variable
	checkGlobal bool
}

func (fs *funcState) resolve(name string, sc *scope) resolution {
	var res resolution
	for s := sc; s != nil; s = s.parent {
		if s.withVar != nil {
			res.dyn = append(res.dyn, s.withVar)
		}
		v := s.get(name)
		if s.varObj != nil && (v == nil || v.kind == vkFuncName) { // (its name is outside of the function)
			res.dyn = append(res.dyn, s.varObj)
		}
		if v != nil {
			res.v = v
			return res
		}
	}
	return res
}

// emitGetName loads the value of identifier name.
func (fs *funcState) emitGetName(name string, sc *scope, typeofMode bool) {
	res := fs.resolve(name, sc)
	var end *label
	if len(res.dyn) > 0 {
		end = fs.newLabel()
		for _, d := range res.dyn {
			fs.emitGetVarRaw(d)
			i := fs.emit(OpWithGet, fs.atom(name), 0)
			fs.labelRef(i, end, 1)
		}
	}
	if res.v != nil {
		if res.v.kind == vkArguments && !res.v.used {
			panic("js: arguments is used where the resolver did not see it")
		}
		fs.emitGetVar(res.v)
	} else if typeofMode {
		fs.emit(OpGetGlobalTypeof, fs.atom(name), 0)
	} else {
		fs.emit(OpGetGlobal, fs.atom(name), 0)
	}
	if end != nil {
		fs.bind(end)
	}
}

// emitGetNameRef pushes (this, value) for a call to identifier name.
func (fs *funcState) emitGetNameRef(name string, sc *scope) {
	res := fs.resolve(name, sc)
	var end *label
	if len(res.dyn) > 0 {
		end = fs.newLabel()
		for _, d := range res.dyn {
			fs.emitGetVarRaw(d)
			i := fs.emit(OpWithGetRef, fs.atom(name), 0)
			fs.labelRef(i, end, 1)
		}
	}
	fs.op(OpUndef)
	if res.v != nil {
		fs.emitGetVar(res.v)
	} else {
		fs.emit(OpGetGlobal, fs.atom(name), 0)
	}
	if end != nil {
		fs.bind(end)
	}
}

type nameUse uint8

const (
	nameStore  nameUse = iota // declaration or value already evaluated
	nameAssign                // simple or destructuring assignment
	nameUpdate                // read before writing
)

// emitNameTarget resolves an assignment before evaluating its right hand
// side. Keep the selected with or eval object below the value on the stack,
// or undefined if the reference reached the static binding. In particular,
// a getter may delete the property while it is being read.
func (fs *funcState) emitNameTarget(name string, sc *scope, use nameUse) resolution {
	read := use == nameUpdate
	res := fs.resolve(name, sc)
	// An unresolvable strict reference throws on PutValue, even if the
	// right hand side created the property. A read already checks the name.
	res.checkGlobal = use == nameAssign && fs.strict && res.v == nil
	var found *label
	if len(res.dyn) != 0 {
		found = fs.newLabel()
		var load int32
		if read {
			load = 1
		}
		for _, d := range res.dyn {
			fs.emitGetVarRaw(d)
			i := fs.emit3(OpWithResolve, fs.atom(name), 0, load)
			fs.labelRef(i, found, 1)
		}
	}
	if res.checkGlobal {
		fs.emit(OpResolveGlobal, fs.atom(name), 0)
	} else if found != nil {
		fs.op(OpUndef)
	}
	if read {
		if res.v != nil {
			fs.emitGetVar(res.v)
		} else {
			fs.emit(OpGetGlobal, fs.atom(name), 0)
		}
	}
	if found != nil {
		fs.bind(found)
	}
	return res
}

// emitPutName assigns a value already on the stack.
func (fs *funcState) emitPutName(name string, sc *scope) {
	res := fs.emitNameTarget(name, sc, nameStore)
	if len(res.dyn) != 0 {
		fs.op(OpSwap)
	}
	fs.emitTargetPut(name, res, false)
}

// keepNameValue leaves a copy of the value below the reference.
func (fs *funcState) keepNameValue(res resolution) {
	if len(res.dyn) != 0 {
		fs.op(OpInsert2)
	} else {
		fs.op(OpDup)
	}
}

func (fs *funcState) emitTargetPut(name string, res resolution, keep bool) {
	if len(res.dyn) == 0 {
		fs.noteExecLocal(res.v)
	}
	if res.checkGlobal && len(res.dyn) == 0 {
		fs.emit(OpCheckGlobal, fs.atom(name), 0)
	}
	if keep {
		fs.keepNameValue(res)
	}
	var end *label
	if len(res.dyn) != 0 {
		end = fs.newLabel()
		i := fs.emit(OpWithPut, fs.atom(name), 0)
		fs.labelRef(i, end, 1)
	}
	if res.v != nil {
		fs.emitPutVar(res.v)
	} else {
		strict := int32(0)
		if fs.strict {
			strict = 1
		}
		fs.emit(OpPutGlobal, fs.atom(name), strict)
	}
	if end != nil {
		fs.bind(end)
	}
}

// emitInitName initializes a declared binding (let/const/var declarations).
func (fs *funcState) emitInitName(name string, sc *scope) {
	res := fs.resolve(name, sc)
	if len(res.dyn) > 0 && (res.v == nil || res.v.sc.kind == scEvalOuter || res.v.kind == vkVar) {
		fs.emitPutName(name, sc)
		return
	}
	fs.emitInitBinding(name, res.v)
}

func (fs *funcState) emitInitBinding(name string, v *variable) {
	if v == nil {
		if fs.program && !fs.isEval && !fs.module {
			fs.emit(OpPutGlobal, fs.atom(name), 2)
		} else {
			fs.emitTargetPut(name, resolution{}, false)
		}
		return
	}
	fs.noteExecLocal(v)
	fs.emitInitVar(v)
	switch v.kind {
	case vkLet, vkConst, vkClass:
		v.ready = !v.sc.isSwitch
	}
}

// ---------------------------------------------------------------------------
// compilation entry points

// program kinds
const (
	progScript = iota
	progEval   // direct or indirect eval
	progModule
)

// A bodyDecl is a declaration at the top level of a body.
type bodyDecl struct {
	pos  int
	name string
	lex  bool
}

// redeclared reports whether a lexical declaration has the name of another one.
func redeclared(ds []bodyDecl) bool {
	for i, d := range ds {
		for _, e := range ds[:i] {
			if (d.lex || e.lex) && d.name == e.name {
				return true
			}
		}
	}
	return false
}

// checkRedeclarations reports a name a script, eval code or function body
// declares lexically and declares again (§16.1.1, §15.2.1), at the later
// declaration as V8 does, before declaration instantiation can create any
// binding.
func (c *compiler) checkRedeclarations(body []parser.Stmt) {
	// (without lexical declarations there is nothing to find)
	ds := c.decls[:0]
	for _, st := range body {
		switch n := st.(type) {
		case *parser.VarDecl:
			if n.Kind != parser.DeclVar {
				for _, d := range n.List {
					parser.WalkPatternNames(d.Target, func(id *parser.Identifier) { ds = append(ds, bodyDecl{id.Pos(), id.Name, true}) })
				}
			}
		case *parser.ClassDecl:
			if n.C.Name != nil {
				ds = append(ds, bodyDecl{n.C.Name.Pos(), n.C.Name.Name, true})
			}
		}
	}
	if len(ds) == 0 {
		return
	}
	collectVarNames(body, func(id *parser.Identifier) { ds = append(ds, bodyDecl{id.Pos(), id.Name, false}) }, nil)
	for _, st := range body {
		st = unlabelledStatement(st)
		if n, ok := st.(*parser.FuncDecl); ok {
			ds = append(ds, bodyDecl{n.Pos(), n.F.Name.Name, false})
		}
	}
	c.decls = ds
	if len(ds) <= 16 && !redeclared(ds) {
		return
	}
	slices.SortStableFunc(ds, func(a, b bodyDecl) int { return a.pos - b.pos })
	lex, vars := map[string]bool{}, map[string]bool{}
	for _, d := range ds {
		if lex[d.name] || d.lex && vars[d.name] {
			c.syntaxErrorAt(d.pos, "Identifier '"+d.name+"' has already been declared")
		}
		if d.lex {
			lex[d.name] = true
		} else {
			vars[d.name] = true
		}
	}
}

// compileProgram compiles a script, eval code or module body.
func (c *compiler) compileProgram(kind int, ev *evalContext) (fc *funcCode, err error) {
	c.pool = compilerScopes.Get().(*scopePool)
	defer c.releaseScopes()
	defer func() {
		if rec := recover(); rec != nil {
			if ce, ok := rec.(compileError); ok {
				fc = nil
				err = ce.err
				return
			}
			panic(rec)
		}
	}()
	prog := c.prog
	fs := c.newFuncState(nil, nil)
	fs.program = true
	fs.strict = prog.Strict
	fs.module = kind == progModule
	fs.isEval = kind == progEval
	fs.isAsync = prog.HasTopLevelAwait && fs.module
	sc := newScope(scFunc, nil, fs)
	fs.scope = sc
	rs := &resolver{c: c}
	if ev != nil {
		c.setupEvalScopes(fs, ev)
	}
	top := fs.scope
	if fs.resolve("this", top).v == nil {
		top.declare("this", vkHidden)
	}
	gd := &globalDecl{isEval: fs.isEval}
	declareStrictLocal := func() {
		collectVarNames(prog.Body, func(id *parser.Identifier) { top.declare(id.Name, vkVar) }, nil)
		for _, st := range prog.Body {
			st = unlabelledStatement(st)
			if fd, ok := st.(*parser.FuncDecl); ok {
				top.declare(fd.F.Name.Name, vkFunc)
				top.funcDecls = append(top.funcDecls, fd)
			}
		}
		rs.declareLexical(prog.Body, top, true)
	}
	if !fs.module {
		c.checkRedeclarations(prog.Body)
	}
	switch {
	case fs.module:
		c.declareModuleScope(fs, rs)
	case fs.isEval && fs.strict:
		// strict eval: everything is local to the eval
		declareStrictLocal()
	case fs.isEval && ev != nil && ev.scope != nil && ev.scope.funcScopeDepth >= 0:
		// sloppy direct eval inside a function: vars go to the caller's
		// variable environment
		c.declareEvalVars(fs, ev, rs)
	default:
		// global code: var/function declarations become global properties
		collectVarNames(prog.Body, func(id *parser.Identifier) {
			gd.vars = append(gd.vars, Atom(fs.atom(id.Name)))
		}, func(fd *parser.FuncDecl) {
			if !fs.strict && !fd.F.IsAsync && !fd.F.IsGenerator {
				if len(gd.annexB) == 0 {
					gd.annexBase = fs.nregs
				}
				gd.annexB = append(gd.annexB, Atom(fs.atom(fd.F.Name.Name)))
				c.annexB[fd] = fs.newReg() + 1
			}
		})
		for _, st := range prog.Body {
			st = unlabelledStatement(st)
			if fd, ok := st.(*parser.FuncDecl); ok {
				gd.funcs = append(gd.funcs, Atom(fs.atom(fd.F.Name.Name)))
				top.funcDecls = append(top.funcDecls, fd)
			}
		}
		if !fs.isEval {
			// script lexical declarations are global lexical bindings
			for _, st := range prog.Body {
				switch n := st.(type) {
				case *parser.VarDecl:
					if n.Kind != parser.DeclVar {
						for _, d := range n.List {
							parser.WalkPatternNames(d.Target, func(id *parser.Identifier) {
								gd.lexical = append(gd.lexical, Atom(fs.atom(id.Name)))
								gd.consts = append(gd.consts, n.Kind != parser.DeclLet)
							})
						}
					}
				case *parser.ClassDecl:
					if n.C.Name != nil {
						gd.lexical = append(gd.lexical, Atom(fs.atom(n.C.Name.Name)))
						gd.consts = append(gd.consts, false)
					}
				}
			}
		} else {
			rs.declareLexical(prog.Body, top, true)
		}
	}
	rs.walkStmts(prog.Body, top)
	c.finishAnalysis(rs)
	// code generation
	fs.curPos = 0
	fc = fs.newCode()
	fc.isProgram = true
	fc.isModule = fs.module
	fc.isEvalCode = fs.isEval
	fc.isAsync = fs.isAsync
	if len(gd.vars)+len(gd.funcs)+len(gd.lexical)+len(gd.annexB) > 0 {
		x := fc.more()
		x.globalDecls = append(x.globalDecls, gd)
		fs.emit(OpGlobalDecl, 0, 0)
	}
	fs.emitEvalVarDefs()
	fs.programPrologue(top)
	resultReg := -1
	if !fs.module {
		resultReg = fs.newReg()
		fs.completionReg = resultReg
	}
	ds := fs.beginDispose(top)
	fs.emitStatements(prog.Body, top)
	fs.endDispose(ds)
	if resultReg >= 0 {
		fs.emit(OpGetLoc, int32(resultReg), 0)
		fs.op(OpReturn)
	} else {
		fs.op(OpReturnUndef)
	}
	fs.finish(fc)
	return fc, nil
}

func (c *compiler) finishAnalysis(rs *resolver) {
	// create eval var objects for sloppy functions with direct eval
	rs.resolve()
}

// takeBuffers gives fs the buffers of a function that is finished, if there
// are any.
func (fs *funcState) takeBuffers() {
	if b := fs.c.bufs; len(b) > 0 && fs.insts == nil && fs.consts == nil {
		last := b[len(b)-1]
		fs.c.bufs = b[:len(b)-1]
		fs.insts, fs.pos, fs.consts = last.insts, last.pos, last.consts
		fs.constStr, fs.constNum = last.constStr, last.constNum
	}
	if fs.insts == nil {
		// The first few instructions and positions share one allocation.
		b := new(struct {
			insts [8]instr
			pos   [8]int32
		})
		fs.insts, fs.pos = b.insts[:0], b.pos[:0]
	}
}

// newCode creates the funcCode for fs.
func (fs *funcState) newCode() *funcCode {
	// A dropped body has no instructions until its first call. Leave
	// the buffers for siblings that need them now.
	if fs.f == nil || fs.f.Dropped == nil {
		fs.takeBuffers()
	}
	fc := &funcCode{codeHead: codeHead{source: fs.c.src, strict: fs.strict, isArrow: fs.isArrow, isAsync: fs.isAsync, isGen: fs.isGen, kind: fs.kind}}
	fs.code = fc
	if fs.f != nil {
		fc.start, fc.end = int32(fs.f.Start), int32(fs.f.End)
		fc.funcPos = int32(fs.f.Pos())
		if fs.f.Name != nil {
			fc.name = fs.f.Name.Name
		}
		fc.inferred = fs.f.InferredName
		fc.isClassCtor = fs.kind == parser.FuncClassConstructor || fs.kind == parser.FuncDerivedConstructor
		fc.isDerived = fs.kind == parser.FuncDerivedConstructor
	}
	return fc
}

func (fs *funcState) finish(fc *funcCode) {
	var matches, handlers bool
	for i := range fs.insts {
		switch fs.insts[i].op {
		case OpCall:
			matches = matches || fs.insts[i].c < 0
		case OpTry, OpGosub, OpRet:
			handlers = true
		case OpAwait:
			fc.awaits = true
		case OpArguments, OpRestArgs, OpArgCount, OpGetArg, OpEval:
			fc.readsArgs = true
		}
	}
	if matches {
		fs.planMatches(handlers)
	}
	// (the code outlives the compiler: it is kept without the slack the
	// slices grew by, and they are the next function's)
	fc.code = slices.Clone(fs.insts)
	fuse(fc.code)
	fc.pos = slices.Clone(fs.pos)
	fc.consts = slices.Clone(fs.consts)
	clear(fs.consts)
	if len(fs.constStr)+len(fs.constNum) > 256 { // (large maps are slow to clear)
		fs.constStr, fs.constNum = nil, nil
	}
	clear(fs.constStr)
	clear(fs.constNum)
	fs.c.bufs = append(fs.c.bufs, codeBufs{fs.insts[:0], fs.pos[:0], fs.consts[:0], fs.constStr, fs.constNum})
	fs.insts, fs.pos, fs.consts, fs.constStr, fs.constNum = nil, nil, nil, nil, nil
	fc.nlocals = int32(fs.nregs)
	fc.ncells = int32(fs.ncells)
	fc.maxStack = int32(fs.maxDepth + 4)
	fc.frameSize = fc.nlocals + fc.maxStack
	fc.bindThis = !fc.strict && !fc.isArrow
	fc.special = fc.bindThis || fc.isClassCtor
	if fc.lazy == nil {
		fc.captures = fs.captures
	}
	fc.ncache = int32(fs.ncache)
	if fs.litKeys != nil {
		fc.more().litKeys = fs.litKeys
	}
}

// programPrologue initializes top-level bindings of a program.
func (fs *funcState) programPrologue(top *scope) {
	fs.enterScopeVars(top, true)
	if v := top.get("this"); v != nil && v.used {
		fs.allocVar(v)
		fs.op(OpThisRaw)
		fs.emitInitVar(v)
	}
	if top.varObj != nil && top.varObj.used {
		fs.allocVar(top.varObj)
		fs.emit(OpObject, 1, 0)
		fs.emitInitVar(top.varObj)
	}
	if fs.module {
		// InitializeEnvironment instantiates the function declarations at
		// link time: the module code called with this == true does only
		// that (initModuleEnvironment); the evaluation skips it.
		fs.op(OpThisRaw)
		skip := fs.newLabel()
		fs.jump(OpJmpFalse, skip, 0)
		fs.hoistFunctions(top)
		fs.op(OpReturnUndef)
		fs.bind(skip)
		return
	}
	fs.hoistFunctions(top)
}

// enterScopeVars allocates storage for the variables of sc and initializes
// cells / TDZ markers.
func (fs *funcState) enterScopeVars(sc *scope, isFuncScope bool) {
	mine := func(v *variable) bool {
		switch {
		case v.cloIdx >= 0 || v.kind == vkHidden && !v.used && v.name != "<varobj>",
			v.kind == vkArguments && !v.used,
			v.kind == vkParam && isFuncScope, // params are allocated by the function prologue
			isFuncScope && v.allocated:       // pseudo variables initialized by the prologue
			return false
		}
		return true
	}
	// the cells first, of a kind together: one instruction makes them
	for undef, tdz := range []bool{true, false} {
		for _, v := range sc.order {
			if v.tdz != tdz || !v.captured && !v.isCell || !mine(v) {
				continue
			}
			if fs.allocVar(v); v.isCell {
				v.ready = false
				fs.emit(OpNewCell, int32(v.idx), int32(undef))
			}
		}
	}
	for _, v := range sc.order {
		if v.isCell || !mine(v) {
			continue
		}
		fs.allocVar(v)
		v.ready = false
		if v.tdz {
			fs.op(OpUninit)
			fs.emit(OpPutLoc, int32(v.idx), 0)
		} else if !isFuncScope && (v.kind == vkVar || v.kind == vkFunc) {
			fs.op(OpUndef)
			fs.emit(OpPutLoc, int32(v.idx), 0)
		}
	}
}

// hoistFunctions instantiates the function declarations of sc.
func (fs *funcState) hoistFunctions(sc *scope) {
	for _, fd := range sc.funcDecls {
		if fd.F.Name == nil { // export default function () {}
			fs.emitFunction(fd.F, "default")
			fs.emitInitName(defaultExportName, sc)
			continue
		}
		fs.emitFunction(fd.F, "")
		if fs.program && sc == fs.scope && !fs.isEvalLocal(fd.F.Name.Name) {
			if fs.isEval {
				fs.emitEvalFunctionBinding(fd.F.Name.Name)
			} else {
				fs.emitPutName(fd.F.Name.Name, sc)
			}
		} else {
			fs.emitInitName(fd.F.Name.Name, sc)
		}
	}
}

func (fs *funcState) isEvalLocal(name string) bool {
	v := fs.scope.get(name)
	return v != nil && v.sc == fs.scope && v.cloIdx < 0
}

// compileFunction generates code for a nested function.
func (fs *funcState) compileFunction(f *parser.Func, nameHint string) *funcCode {
	cf := fs.c.funcStates[f]
	if cf == nil {
		panic("function not analyzed")
	}
	fc := cf.newCode()
	if fc.name == "" {
		fc.name = nameHint
	}
	if f.Dropped != nil {
		cf.lazyFunction(fc)
		return fc
	}
	cf.curPos = f.Pos()
	cf.functionBody(f)
	cf.finish(fc)
	return fc
}

// emitFunction emits OpClosure for f.
func (fs *funcState) emitFunction(f *parser.Func, nameHint string) *funcCode {
	saved := fs.curPos
	fc := fs.compileFunction(f, nameHint)
	fs.curPos = saved
	fs.code.funcs = append(fs.code.funcs, fc)
	fs.emit(OpClosure, int32(len(fs.code.funcs)-1), 0)
	return fc
}

// functionBody generates the prologue and body of a function.
func (fs *funcState) functionBody(f *parser.Func) {
	sc := fs.scope
	fc := fs.code
	// parameters occupy the first registers
	nparams := len(f.Params)
	if nparams > 0 {
		if _, ok := f.Params[nparams-1].(*parser.RestElement); ok {
			nparams--
		}
	}
	fc.nparams = int32(nparams)
	fs.nregs = nparams
	length := 0
	for _, p := range f.Params {
		if _, ok := p.(*parser.Identifier); !ok {
			break
		}
		length++
	}
	if !f.SimpleParams {
		length = 0
		for _, p := range f.Params {
			switch p.(type) {
			case *parser.AssignPattern, *parser.RestElement:
			default:
				length++
				continue
			}
			break
		}
	}
	fc.length = int32(length)
	// sloppy functions with simple params and an arguments object use a
	// mapped arguments object: parameters must be cells
	argsVar := sc.find("arguments")
	usesArgs := argsVar != nil && argsVar.kind == vkArguments && argsVar.used
	if usesArgs {
		fs.forward = nil
	}
	mapped := usesArgs && fs.mapsArguments()
	if mapped {
		for _, p := range f.Params {
			if id, ok := p.(*parser.Identifier); ok {
				sc.get(id.Name).captured = true
			}
		}
		fc.mappedArgs = true
	}
	// simple parameters live in their argument registers
	for i, p := range f.Params {
		if id, ok := p.(*parser.Identifier); ok {
			v := sc.get(id.Name)
			if v.kind != vkParam {
				continue
			}
			if v.captured {
				if !v.allocated {
					v.allocated = true
					v.isCell = true
					v.idx = fs.ncells
					fs.ncells++
				}
			} else {
				v.allocated = true
				v.idx = i
			}
		}
	}
	if mapped {
		cells := make([]int, len(f.Params))
		fc.more().paramCells = cells
		seen := map[string]bool{}
		for i := len(f.Params) - 1; i >= 0; i-- {
			cells[i] = -1
			id, ok := f.Params[i].(*parser.Identifier)
			if !ok || seen[id.Name] {
				continue
			}
			seen[id.Name] = true
			if v := sc.get(id.Name); v != nil && v.isCell {
				cells[i] = v.idx
			}
		}
	}
	// pseudo variables
	if !fs.isArrow {
		if v := sc.find("this"); v != nil && v.used {
			fs.allocVar(v)
			if fs.kind == parser.FuncDerivedConstructor {
				v.tdz = true
				if v.isCell {
					fs.emit(OpNewCell, int32(v.idx), 0)
				} else {
					fs.op(OpUninit)
					fs.emitInitVar(v)
				}
			} else {
				if v.isCell {
					fs.emit(OpNewCell, int32(v.idx), 1)
				}
				fs.op(OpThisRaw)
				fs.emitInitVar(v)
			}
			fc.usesThis = true
		}
		if v := sc.find("new.target"); v != nil && v.used {
			fs.allocVar(v)
			if v.isCell {
				fs.emit(OpNewCell, int32(v.idx), 1)
			}
			fs.op(OpNewTargetRaw)
			fs.emitInitVar(v)
		}
		if v := sc.find("<home>"); v != nil && v.used {
			fs.allocVar(v)
			if v.isCell {
				fs.emit(OpNewCell, int32(v.idx), 1)
			}
			fs.op(OpHomeRaw)
			fs.emitInitVar(v)
			fc.needsHome = true
		}
		if v := sc.find("<func>"); v != nil && v.used {
			fs.allocVar(v)
			if v.isCell {
				fs.emit(OpNewCell, int32(v.idx), 1)
			}
			fs.op(OpCalleeRaw)
			fs.emitInitVar(v)
		}
	}
	// copy captured simple params into cells
	for _, op := range []Op{OpNewCell, OpPutCell} {
		for i, p := range f.Params {
			if id, ok := p.(*parser.Identifier); ok {
				v := sc.get(id.Name)
				if v.kind == vkParam && v.isCell && v.cloIdx < 0 {
					// the last duplicate wins
					last := true
					for j := i + 1; j < len(f.Params); j++ {
						if id2, ok := f.Params[j].(*parser.Identifier); ok && id2.Name == id.Name {
							last = false
						}
					}
					if !last {
						continue
					}
					if op == OpNewCell {
						fs.emit(OpNewCell, int32(v.idx), 1)
						continue
					}
					fs.emit(OpGetLoc, int32(i), 0)
					fs.emit(OpPutCell, int32(v.idx), 0)
				}
			}
		}
	}
	// arguments object
	if usesArgs {
		fs.allocVar(argsVar)
		if argsVar.isCell {
			fs.emit(OpNewCell, int32(argsVar.idx), 1)
		}
		m := int32(0)
		if mapped {
			m = 1
		}
		fs.emit(OpArguments, m, 0)
		fs.emitInitVar(argsVar)
	}
	// function name binding
	if f.Name != nil {
		if v := sc.get(f.Name.Name); v != nil && v.kind == vkFuncName && v.used {
			fs.allocVar(v)
			if v.isCell {
				fs.emit(OpNewCell, int32(v.idx), 1)
			}
			fs.op(OpCalleeRaw)
			fs.emitInitVar(v)
		}
	}
	// eval var object
	fs.emitVarObj(sc)
	// other variables of the function scope
	fs.enterScopeVars(sc, true)
	// Base constructors initialize instance elements before parameter
	// defaults or destructuring can observe this. Derived constructors
	// initialize them in emitSuperBind, after super() returns.
	if fs.kind == parser.FuncClassConstructor && fs.classHasFields() {
		fs.emitGetVar(sc.get("this"))
		fs.emitGetVar(sc.get("<func>"))
		fs.emitFieldInitCall()
	}
	// non-simple parameters: defaults and destructuring
	if !f.SimpleParams {
		// parameter bindings start uninitialized (TDZ) until their
		// initializer has run
		fs.inParams = true
		var tdz []*variable
		for i, p := range f.Params {
			if id, ok := p.(*parser.Identifier); ok {
				if v := sc.get(id.Name); v != nil && v.kind == vkParam && v.allocated && !v.isCell && v.idx == i {
					// keep the argument register intact: the binding gets
					// its own (uninitialized) register
					v.idx = fs.newReg()
				}
			}
			parser.WalkPatternNames(p, func(id *parser.Identifier) {
				if v := sc.get(id.Name); v != nil && v.sc == sc && v.kind == vkParam {
					fs.allocVar(v)
					if v.isCell {
						fs.emit(OpNewCell, int32(v.idx), 0)
					} else {
						fs.op(OpUninit)
						fs.emitInitVar(v)
					}
					if !v.tdz {
						// checked while the initializers run (closures
						// created there are compiled now, with the checks)
						v.tdz = true
						tdz = append(tdz, v)
					}
				}
			})
		}
		for i, p := range f.Params {
			switch pn := p.(type) {
			case *parser.Identifier:
				v := sc.get(pn.Name)
				fs.emit(OpGetLoc, int32(i), 0)
				fs.emitInitVar(v)
			case *parser.RestElement:
				fs.emit(OpRestArgs, int32(i), 0)
				fs.emitBindingInit(pn.Target, sc, true)
			default:
				fs.emit(OpGetLoc, int32(i), 0)
				fs.emitBindingInit(p, sc, true)
			}
		}
		for _, v := range tdz {
			v.tdz = false
		}
		fs.inParams = false
	} else if len(f.Params) > 0 {
		if rest, ok := f.Params[len(f.Params)-1].(*parser.RestElement); ok {
			fs.emit(OpRestArgs, int32(len(f.Params)-1), 0)
			fs.emitBindingInit(rest.Target, sc, true)
		}
	}
	if fs.body != nil {
		sc = fs.body
		fs.emitVarObj(sc)
		fs.enterScopeVars(sc, true)
		for _, v := range sc.order {
			if v.outer != nil && v.kind == vkVar {
				fs.emitGetVar(v.outer)
				fs.emitInitVar(v)
			}
		}
	}
	fs.hoistFunctions(sc)
	if fs.isGen {
		fs.op(OpInitialYield)
	}
	if f.ExprBody != nil {
		fs.setPos(f.ExprBody)
		fs.emitExpr(f.ExprBody, sc)
		fs.emitReturn()
		return
	}
	switch fs.kind {
	case parser.FuncClassFieldInit:
		fs.emitFieldInit(f, sc)
		fs.op(OpReturnUndef)
		return
	case parser.FuncDerivedConstructor:
		if fs.f.Class != nil && fs.f.Class.Constructor == nil {
			// default derived constructor: super(...args)
			fs.emitGetVar(sc.get("<func>"))
			fs.op(OpSuperCtor)
			fs.emitGetVar(sc.get("new.target"))
			fs.emit(OpSuperCall, 0, 1)
			fs.emitSuperBind(sc)
			fs.op(OpPop)
		}
	}
	ds := fs.beginDispose(sc)
	fs.emitStatements(f.Body, sc)
	fs.endDispose(ds)
	fs.curPos = f.End - 1
	if fs.kind == parser.FuncDerivedConstructor {
		fs.op(OpUndef)
		fs.emitGetVarRaw(fs.scope.get("this"))
		fs.op(OpDerivedReturn)
	} else {
		fs.op(OpReturnUndef)
	}
}

// emitVarObj makes the object for the variables that evals declare in sc.
func (fs *funcState) emitVarObj(sc *scope) {
	if sc.varObj == nil || !sc.varObj.used {
		return
	}
	fs.allocVar(sc.varObj)
	if sc.varObj.isCell {
		fs.emit(OpNewCell, int32(sc.varObj.idx), 1)
	}
	fs.emit(OpObject, 1, 0)
	fs.emitInitVar(sc.varObj)
}

// classHasFields says whether the instances of the class whose constructor
// this is, or an arrow function in it, get fields (or it cannot tell).
func (fs *funcState) classHasFields() bool {
	for fs.isArrow && fs.parent != nil {
		fs = fs.parent
	}
	cd := fs.c.ctorClass[fs.f]
	if cd == nil {
		return true
	}
	inst, _ := fs.c.classInitFuncs(cd)
	return inst != nil
}

// emitFieldInitCall emits the call of the field initializer of the
// constructor on the stack, for the object below it. It takes both.
func (fs *funcState) emitFieldInitCall() {
	none := fs.newLabel()
	fs.jump(OpFieldInit, none, 0)
	fs.emit(OpCall, 0, 0)
	fs.op(OpPop)
	fs.bind(none)
}

// emitReturn emits a return of the value on the stack, running enclosing
// finally blocks and closing iterators.
func (fs *funcState) emitReturn() {
	needCleanup := false
	for e := fs.ctrl; e != nil; e = e.parent {
		if e.kind == ctrlTry || e.kind == ctrlFinally || e.kind == ctrlIter || e.kind == ctrlDispose {
			needCleanup = true
		}
	}
	if needCleanup {
		tmp := fs.newReg()
		fs.emit(OpPutLoc, int32(tmp), 0)
		fs.emitUnwind(nil)
		fs.emit(OpGetLoc, int32(tmp), 0)
	}
	if fs.isDerivedCtorBody() {
		fs.emitGetVarRaw(fs.scope.get("this"))
		fs.op(OpDerivedReturn)
		return
	}
	fs.op(OpReturn)
}

func (fs *funcState) isDerivedCtorBody() bool {
	return fs.kind == parser.FuncDerivedConstructor
}

// emitUnwind emits cleanup code for control entries from the top down to
// (but excluding) target; nil target means everything (return).
func (fs *funcState) emitUnwind(target *ctrlEntry) {
	fs.emitUnwindMode(target, false)
}

func (fs *funcState) emitUnwindMode(target *ctrlEntry, isContinue bool) {
	for e := fs.ctrl; e != nil && e != target; e = e.parent {
		if isContinue && e.kind == ctrlIter && e.loop == target {
			continue
		}
		switch e.kind {
		case ctrlTry:
			fs.op(OpEndTry)
		case ctrlFinally:
			fs.emit(OpGosub, 0, int32(e.retLoc))
			fs.labelRef(len(fs.insts)-1, e.finallyL, 0)
		case ctrlIter:
			if e.async {
				skip := fs.newLabel()
				i := fs.emit(OpAsyncIterClose, int32(e.iterLoc), 0)
				fs.labelRef(i, skip, 1)
				fs.op(OpAwait)
				fs.op(OpCheckObject)
				fs.op(OpPop)
				fs.bindDepth(skip, fs.depth)
			} else {
				fs.emit(OpIterClose, int32(e.iterLoc), 0)
			}
		case ctrlDispose:
			fs.emitDisposeCall(e)
		}
	}
}

func (fs *funcState) pushCtrl(e *ctrlEntry) *ctrlEntry {
	e.parent = fs.ctrl
	fs.ctrl = e
	return e
}

func (fs *funcState) popCtrl() { fs.ctrl = fs.ctrl.parent }

// ---------------------------------------------------------------------------
// statements

func (fs *funcState) emitStatements(stmts []parser.Stmt, sc *scope) {
	for _, s := range stmts {
		fs.emitStmt(s, sc)
	}
}

// enterBlock sets up a block scope (if the node created one).
func (fs *funcState) enterBlock(node any, sc *scope) *scope {
	inner := fs.c.scopeOf(node)
	if inner == nil || inner == sc {
		return sc
	}
	fs.enterScopeVars(inner, false)
	fs.hoistFunctions(inner)
	if _, isForOf := node.(*parser.ForOfStmt); !isForOf {
		// for-of heads with using declarations get a per-iteration region
		inner.dispose = fs.beginDispose(inner)
	}
	return inner
}

// leaveBlock closes the disposal region of a scope entered by enterBlock.
func (fs *funcState) leaveBlock(inner, outer *scope) {
	if inner != outer {
		fs.exitBlockDispose(inner)
	}
}

// resetCompletion starts a statement whose empty result becomes undefined
// (UpdateEmpty). Blocks and declarations can instead leave the preceding
// value intact. A loop resets once, before the first iteration.
func (fs *funcState) resetCompletion() {
	if fs.completionReg >= 0 {
		fs.op(OpUndef)
		fs.emit(OpPutLoc, int32(fs.completionReg), 0)
	}
}

func (fs *funcState) emitStmt(s parser.Stmt, sc *scope) {
	fs.setPos(s)
	switch n := s.(type) {
	case *parser.ExprStmt:
		if fs.completionReg >= 0 && fs.program {
			fs.emitExpr(n.X, sc)
			fs.emit(OpPutLoc, int32(fs.completionReg), 0)
		} else {
			fs.emitExprDiscard(n.X, sc)
		}
	case *parser.VarDecl:
		fs.emitVarDecl(n, sc)
	case *parser.FuncDecl:
		// hoisted; Annex B: copy block function value to the var binding
		if fs.isAnnexBBlockFunc(n, sc) {
			name := n.F.Name.Name
			if reg := fs.c.annexB[n]; reg > 0 {
				// The block function still exists when the global binding
				// is disallowed. Only the copy to that binding is conditional.
				skip := fs.newLabel()
				fs.emit(OpGetLoc, int32(reg-1), 0)
				fs.jump(OpJmpFalse, skip, 0)
				fs.emitGetName(name, sc, false)
				fs.emit(OpPutGlobal, fs.atom(name), 0)
				fs.bind(skip)
			} else {
				fs.emitGetName(name, sc, false)
				if fs.program && fs.isEval {
					fs.emitEvalFunctionBinding(name)
				} else {
					fs.emitPutName(name, fs.annexBVarScope(n, sc))
				}
			}
		}
	case *parser.ClassDecl:
		fs.emitClass(n.C, sc, "")
		fs.emitInitName(n.C.Name.Name, sc)
	case *parser.BlockStmt:
		inner := fs.enterBlock(n, sc)
		fs.emitStatements(n.Body, inner)
		fs.leaveBlock(inner, sc)
	case *parser.EmptyStmt, *parser.DebuggerStmt:
	case *parser.IfStmt:
		fs.emitIf(n, sc)
	case *parser.ForStmt:
		fs.emitFor(n, sc, nil)
	case *parser.ForInStmt:
		fs.emitForIn(n, sc, nil)
	case *parser.ForOfStmt:
		fs.emitForOf(n, sc, nil)
	case *parser.WhileStmt:
		fs.emitWhile(n, sc, nil)
	case *parser.DoWhileStmt:
		fs.emitDoWhile(n, sc, nil)
	case *parser.BreakStmt:
		fs.emitBreak(n.Label, false, n)
	case *parser.ContinueStmt:
		fs.emitBreak(n.Label, true, n)
	case *parser.ReturnStmt:
		if n.X != nil {
			fs.emitExpr(n.X, sc)
			// A bare return skips the Await of a return expression.
			if fs.isAsync && fs.isGen {
				fs.op(OpAwait)
			}
		} else {
			fs.op(OpUndef)
		}
		fs.emitReturn()
	case *parser.ThrowStmt:
		fs.emitExpr(n.X, sc)
		fs.setPos(n)
		fs.op(OpThrow)
	case *parser.TryStmt:
		fs.emitTry(n, sc)
	case *parser.SwitchStmt:
		fs.emitSwitch(n, sc, nil)
	case *parser.LabeledStmt:
		fs.emitLabeled(n, sc)
	case *parser.WithStmt:
		fs.resetCompletion()
		fs.emitExpr(n.Obj, sc)
		fs.op(OpToObject)
		wsc := fs.c.scopeOf(n)
		wv := wsc.withVar
		fs.allocVar(wv)
		if wv.isCell {
			fs.emit(OpNewCell, int32(wv.idx), 1)
		}
		fs.emitInitVar(wv)
		fs.emitStmt(n.Body, wsc)
	case *parser.ImportDecl, *parser.ExportAll:
	case *parser.ExportNamed:
	case *parser.ExportDecl:
		fs.emitStmt(n.Decl, sc)
	case *parser.ExportDefault:
		fs.emitExportDefault(n, sc)
	default:
		fs.c.syntaxErrorAt(s.Pos(), "unsupported statement")
	}
}

// varScope returns the scope of the variables that the body declares.
func (fs *funcState) varScope() *scope {
	if fs.body != nil {
		return fs.body
	}
	return fs.scope
}

func (fs *funcState) isAnnexBBlockFunc(n *parser.FuncDecl, sc *scope) bool {
	if fs.strict || n.F.IsAsync || n.F.IsGenerator {
		return false
	}
	if sc == fs.varScope() {
		return false
	}
	return fs.c.annexB[n] != 0 && fs.annexBVarScope(n, sc) != nil
}

func (fs *funcState) annexBVarScope(n *parser.FuncDecl, sc *scope) *scope {
	// skip the block scope declaring the function; check for conflicting
	// lexical declarations in between
	name := n.F.Name.Name
	first := true
	for s := sc; s != nil; s = s.parent {
		if s.fn != fs {
			return nil
		}
		if s == fs.varScope() {
			return s
		}
		if !first {
			if v := s.get(name); v != nil && v.kind != vkVar && v.kind != vkCatch {
				return nil
			}
		}
		if v := s.get(name); v != nil && v.kind == vkFunc && first {
			first = false
		}
	}
	return nil
}

func (fs *funcState) emitVarDecl(n *parser.VarDecl, sc *scope) {
	for _, d := range n.List {
		fs.setPos(d)
		if d.Init == nil {
			if n.Kind == parser.DeclVar {
				continue
			}
			// let x; → undefined
			fs.op(OpUndef)
			fs.emitBindingInit(d.Target, sc, true)
			continue
		}
		name := ""
		if id, ok := d.Target.(*parser.Identifier); ok {
			name = id.Name
			if n.Kind == parser.DeclVar {
				fs.emitSimpleAssign(id, d.Init, d.Pos(), sc, false)
				continue
			}
		}
		if fs.emitSwap(d.Target, d.Init, sc, true) {
			continue
		}
		fs.emitExprNamed(d.Init, sc, name)
		if n.Kind == parser.DeclUsing || n.Kind == parser.DeclAwaitUsing {
			fs.emitUsing(n.Kind == parser.DeclAwaitUsing, sc)
		}
		fs.patSrc = d.Init
		fs.emitBindingInit(d.Target, sc, n.Kind != parser.DeclVar)
		fs.patSrc = nil
	}
}

func (fs *funcState) emitIf(n *parser.IfStmt, sc *scope) {
	fs.resetCompletion()
	elseL := fs.newLabel()
	fs.emitJumpIf(n.Test, sc, false, elseL)
	fs.emitStmt(n.Cons, sc)
	if n.Alt != nil {
		end := fs.newLabel()
		fs.jump(OpJmp, end, 0)
		fs.bind(elseL)
		fs.emitStmt(n.Alt, sc)
		fs.bind(end)
	} else {
		fs.bind(elseL)
	}
}

func (fs *funcState) loopEntry(labels []string) *ctrlEntry {
	fs.resetCompletion()
	return fs.pushCtrl(&ctrlEntry{kind: ctrlLoop, labels: labels, breakL: fs.newLabel(), continueL: fs.newLabel()})
}

func (fs *funcState) emitWhile(n *parser.WhileStmt, sc *scope, labels []string) {
	// (the test comes after the body, so that a round takes one jump)
	e := fs.loopEntry(labels)
	top := fs.newLabel()
	fs.jump(OpJmp, e.continueL, 0)
	fs.bind(top)
	fs.emitStmt(n.Body, sc)
	fs.bind(e.continueL)
	fs.setPos(n)
	fs.emitJumpIf(n.Test, sc, true, top)
	fs.popCtrl()
	fs.bind(e.breakL)
}

func (fs *funcState) emitDoWhile(n *parser.DoWhileStmt, sc *scope, labels []string) {
	e := fs.loopEntry(labels)
	top := fs.newLabel()
	fs.bind(top)
	fs.emitStmt(n.Body, sc)
	fs.bind(e.continueL)
	fs.emitJumpIf(n.Test, sc, true, top)
	fs.popCtrl()
	fs.bind(e.breakL)
}

// perIterationCopy emits fresh copies of captured loop-head bindings.
func (fs *funcState) perIterationCopy(sc *scope) {
	for _, v := range sc.order {
		if v.isCell && v.allocated && v.sc.fn == fs {
			fs.emit(OpCopyCell, int32(v.idx), 0)
		}
	}
}

func (fs *funcState) emitFor(n *parser.ForStmt, sc *scope, labels []string) {
	inner := sc
	if d, ok := n.Init.(*parser.VarDecl); ok && d.Kind != parser.DeclVar {
		inner = fs.enterBlock(n, sc)
	}
	switch init := n.Init.(type) {
	case *parser.VarDecl:
		fs.emitVarDecl(init, inner)
	case parser.Expr:
		fs.emitExprDiscard(init, inner)
	}
	if inner != sc {
		fs.perIterationCopy(inner)
	}
	e := fs.loopEntry(labels)
	top, test := fs.newLabel(), fs.newLabel()
	if n.Test != nil {
		fs.jump(OpJmp, test, 0)
	}
	fs.bind(top)
	fs.emitStmt(n.Body, inner)
	fs.bind(e.continueL)
	if inner != sc {
		fs.perIterationCopy(inner)
	}
	if n.Update != nil {
		fs.emitExprDiscard(n.Update, inner)
	}
	if n.Test != nil {
		fs.bind(test)
		fs.emitJumpIf(n.Test, inner, true, top)
	} else {
		fs.jump(OpJmp, top, 0)
	}
	fs.popCtrl()
	fs.bind(e.breakL)
	fs.leaveBlock(inner, sc)
}

// emitForTarget binds the value on the stack to a for-in/of left side.
func (fs *funcState) emitForTarget(left parser.Node, sc *scope) {
	switch l := left.(type) {
	case *parser.VarDecl:
		d := l.List[0]
		if l.Kind == parser.DeclUsing || l.Kind == parser.DeclAwaitUsing {
			fs.emitUsing(l.Kind == parser.DeclAwaitUsing, sc)
		}
		fs.emitBindingInit(d.Target, sc, l.Kind != parser.DeclVar)
	case parser.Expr:
		fs.emitAssignTarget(l, sc)
	}
}

// freshLoopCells creates new cells for the bindings of a for-in/of scope.
func (fs *funcState) freshLoopCells(inner *scope) {
	for _, v := range inner.order {
		if v.allocated && v.isCell && v.sc.fn == fs {
			fs.emit(OpNewCell, int32(v.idx), 0)
		} else if v.allocated && v.tdz {
			fs.op(OpUninit)
			fs.emit(OpPutLoc, int32(v.idx), 0)
		}
	}
}

func (fs *funcState) emitForIn(n *parser.ForInStmt, sc *scope, labels []string) {
	inner := sc
	if d, ok := n.Left.(*parser.VarDecl); ok {
		if d.Kind != parser.DeclVar {
			inner = fs.enterBlock(n, sc)
		} else if d.List[0].Init != nil {
			// Annex B: for (var x = init in obj)
			fs.emitVarDecl(d, sc)
		}
	}
	fs.emitExpr(n.Right, inner)
	fs.op(OpForInStart)
	iter := fs.newReg()
	fs.emit(OpPutLoc, int32(iter), 0)
	e := fs.loopEntry(labels)
	fs.bind(e.continueL)
	if inner != sc {
		fs.freshLoopCells(inner)
	}
	i := fs.emit(OpForInNext, int32(iter), 0)
	fs.labelRef(i, e.breakL, 1)
	fs.adjust(1)
	fs.emitForTarget(n.Left, inner)
	fs.emitStmt(n.Body, inner)
	fs.jump(OpJmp, e.continueL, 0)
	fs.popCtrl()
	fs.bind(e.breakL)
	fs.leaveBlock(inner, sc)
}

func (fs *funcState) emitForOf(n *parser.ForOfStmt, sc *scope, labels []string) {
	if fs.c.src.native {
		fs.emitForList(n, sc)
		return
	}
	inner := sc
	if d, ok := n.Left.(*parser.VarDecl); ok && d.Kind != parser.DeclVar {
		inner = fs.enterBlock(n, sc)
	}
	fs.emitExpr(n.Right, inner)
	async := int32(0)
	if n.Await {
		async = 1
	}
	fs.emit3(OpGetIter, async, fs.calleeAtom(n.Right), 1-async)
	iter := fs.newReg()
	fs.emit(OpPutLoc, int32(iter), 0)
	e := fs.loopEntry(labels)
	fs.bind(e.continueL)
	if inner != sc {
		fs.freshLoopCells(inner)
	}
	// V8 places the calls of next, and the await, at the loop's binding
	if d, ok := n.Left.(*parser.VarDecl); ok && len(d.List) > 0 && d.List[0].Target != nil {
		fs.setPos(d.List[0].Target)
	} else {
		fs.setPos(n.Left)
	}
	next := -1
	if n.Await {
		fs.emit(OpIterNextR, int32(iter), 0)
		fs.op(OpAwait)
		i := fs.emit(OpIterResult, int32(iter), 0)
		fs.labelRef(i, e.breakL, 1)
		fs.adjust(0)
	} else {
		next = fs.emit(OpIterNext, int32(iter), 0)
		fs.labelRef(next, e.breakL, 1)
		fs.adjust(1)
	}
	// the body runs inside an implicit try that closes the iterator on
	// abrupt completion
	catchL := fs.newLabel()
	ti := fs.emit(OpTry, 0, 0)
	fs.labelRef(ti, catchL, 0)
	fs.pushCtrl(&ctrlEntry{kind: ctrlIter, iterLoc: iter, async: n.Await, loop: e})
	fs.pushCtrl(&ctrlEntry{kind: ctrlTry})
	var ds *disposeScope
	if d, ok := n.Left.(*parser.VarDecl); ok && (d.Kind == parser.DeclUsing || d.Kind == parser.DeclAwaitUsing) {
		ds = fs.beginDisposeAlways(d.Kind == parser.DeclAwaitUsing)
	}
	fs.emitForTarget(n.Left, inner)
	if next >= 0 && fs.insts[ti+1].op == OpUnpack {
		fs.insts[next].c = 1
	}
	fs.emitStmt(n.Body, inner)
	fs.endDispose(ds)
	fs.popCtrl()
	fs.popCtrl()
	fs.op(OpEndTry)
	fs.jump(OpJmp, e.continueL, 0)
	// exception path
	fs.bindDepth(catchL, 1)
	if n.Await {
		exc := fs.newReg()
		fs.emit(OpPutLoc, int32(exc), 0)
		// async close: call return, await, ignore errors
		skip := fs.newLabel()
		catch2 := fs.newLabel()
		t2 := fs.emit(OpTry, 0, 0)
		fs.labelRef(t2, catch2, 0)
		ai := fs.emit(OpAsyncIterClose, int32(iter), 0)
		fs.labelRef(ai, skip, 1)
		fs.op(OpAwait)
		fs.op(OpPop)
		fs.bindDepth(skip, 0)
		fs.op(OpEndTry)
		end2 := fs.newLabel()
		fs.jump(OpJmp, end2, 0)
		fs.bindDepth(catch2, 1)
		fs.op(OpPop)
		fs.bindDepth(end2, 0)
		fs.emit(OpGetLoc, int32(exc), 0)
		fs.op(OpThrow)
	} else {
		fs.emit(OpIterCloseQ, int32(iter), 0)
		fs.op(OpThrow)
	}
	fs.popCtrl()
	fs.bindDepth(e.breakL, 0)
}

func (fs *funcState) emitBreak(lbl string, isContinue bool, n parser.Node) {
	var target *ctrlEntry
	for e := fs.ctrl; e != nil; e = e.parent {
		if lbl == "" {
			if e.kind == ctrlLoop || (!isContinue && e.kind == ctrlSwitch) {
				target = e
				break
			}
			continue
		}
		for _, l := range e.labels {
			if l == lbl {
				target = e
			}
		}
		if target != nil {
			break
		}
	}
	if target == nil {
		fs.c.syntaxErrorAt(n.Pos(), "invalid break/continue target")
	}
	fs.emitUnwindMode(target, isContinue)
	if isContinue {
		if target.continueL == nil {
			fs.c.syntaxErrorAt(n.Pos(), "invalid continue target")
		}
		fs.jump(OpJmp, target.continueL, 0)
	} else {
		fs.jump(OpJmp, target.breakL, 0)
	}
}

func (fs *funcState) emitLabeled(n *parser.LabeledStmt, sc *scope) {
	labels := []string{n.Label}
	body := n.Body
	for {
		if ls, ok := body.(*parser.LabeledStmt); ok {
			labels = append(labels, ls.Label)
			body = ls.Body
			continue
		}
		break
	}
	switch b := body.(type) {
	case *parser.ForStmt:
		fs.emitFor(b, sc, labels)
	case *parser.ForInStmt:
		fs.emitForIn(b, sc, labels)
	case *parser.ForOfStmt:
		fs.emitForOf(b, sc, labels)
	case *parser.WhileStmt:
		fs.emitWhile(b, sc, labels)
	case *parser.DoWhileStmt:
		fs.emitDoWhile(b, sc, labels)
	case *parser.SwitchStmt:
		fs.emitSwitch(b, sc, labels)
	default:
		e := fs.pushCtrl(&ctrlEntry{kind: ctrlLabel, labels: labels, breakL: fs.newLabel()})
		fs.emitStmt(body, sc)
		fs.popCtrl()
		fs.bind(e.breakL)
	}
}

func (fs *funcState) emitSwitch(n *parser.SwitchStmt, sc *scope, labels []string) {
	fs.resetCompletion()
	fs.emitExpr(n.Disc, sc)
	disc := fs.newReg()
	fs.emit(OpPutLoc, int32(disc), 0)
	inner := fs.enterBlock(n, sc)
	e := fs.pushCtrl(&ctrlEntry{kind: ctrlSwitch, labels: labels, breakL: fs.newLabel()})
	caseLabels := make([]*label, len(n.Cases))
	defaultIdx := -1
	for i, cs := range n.Cases {
		caseLabels[i] = fs.newLabel()
		if cs.Test == nil {
			defaultIdx = i
			continue
		}
		fs.emit(OpGetLoc, int32(disc), 0)
		fs.emitExpr(cs.Test, inner)
		fs.op(OpStrictEq)
		fs.jump(OpJmpTrue, caseLabels[i], 0)
	}
	if defaultIdx >= 0 {
		fs.jump(OpJmp, caseLabels[defaultIdx], 0)
	} else {
		fs.jump(OpJmp, e.breakL, 0)
	}
	for i, cs := range n.Cases {
		fs.bind(caseLabels[i])
		fs.emitStatements(cs.Body, inner)
	}
	fs.popCtrl()
	fs.bind(e.breakL)
	fs.leaveBlock(inner, sc)
}

func (fs *funcState) emitTry(n *parser.TryStmt, sc *scope) {
	fs.resetCompletion()
	var fin *ctrlEntry
	if n.Finalizer != nil {
		fin = &ctrlEntry{kind: ctrlFinally, finallyL: fs.newLabel(), retLoc: fs.newReg()}
		fs.pushCtrl(fin)
	}
	end := fs.newLabel()
	// try block
	catchL := fs.newLabel()
	ti := fs.emit(OpTry, 0, 0)
	fs.labelRef(ti, catchL, 0)
	fs.pushCtrl(&ctrlEntry{kind: ctrlTry})
	inner := fs.enterBlock(n.Block, sc)
	fs.emitStatements(n.Block.Body, inner)
	fs.leaveBlock(inner, sc)
	fs.popCtrl()
	fs.op(OpEndTry)
	afterCatch := fs.newLabel()
	fs.jump(OpJmp, afterCatch, 0)
	var finCatch *label
	if n.Handler != nil {
		fs.bindDepth(catchL, 1)
		fs.resetCompletion()
		csc := fs.c.scopeOf(n)
		bind := n.Param != nil && csc != nil
		if !bind {
			csc = sc
			fs.op(OpPop)
		}
		if fin != nil {
			// (the exception is in a variable meanwhile: what the finally
			// block follows must all have the same height of the stack)
			exc := 0
			if bind {
				exc = fs.newReg()
				fs.emit(OpPutLoc, int32(exc), 0)
			}
			finCatch = fs.newLabel()
			t2 := fs.emit(OpTry, 0, 0)
			fs.labelRef(t2, finCatch, 0)
			fs.pushCtrl(&ctrlEntry{kind: ctrlTry})
			if bind {
				fs.emit(OpGetLoc, int32(exc), 0)
			}
		}
		if bind {
			fs.enterScopeVars(csc, false)
			fs.emitBindingInit(n.Param, csc, true)
		}
		hsc := fs.enterBlock(n.Handler, csc)
		fs.emitStatements(n.Handler.Body, hsc)
		fs.leaveBlock(hsc, csc)
		if fin != nil {
			fs.popCtrl()
			fs.op(OpEndTry)
		}
		fs.bindDepth(afterCatch, 0)
	} else {
		// try/finally without catch: exception path
		finCatch = catchL
	}
	if fin != nil {
		fs.popCtrl()
		if n.Handler == nil {
			// normal completion arrives at afterCatch
			fs.bindDepth(afterCatch, 0)
		}
		fs.emit(OpGosub, 0, int32(fin.retLoc))
		fs.labelRef(len(fs.insts)-1, fin.finallyL, 0)
		fs.jump(OpJmp, end, 0)
		// exception path: run finally then rethrow
		fs.bindDepth(finCatch, 1)
		exc := fs.newReg()
		fs.emit(OpPutLoc, int32(exc), 0)
		fs.emit(OpGosub, 0, int32(fin.retLoc))
		fs.labelRef(len(fs.insts)-1, fin.finallyL, 0)
		fs.emit(OpGetLoc, int32(exc), 0)
		fs.op(OpThrow)
		// finally body as a subroutine
		fs.bindDepth(fin.finallyL, 0)
		// A normal finally preserves the value of try or catch. An abrupt
		// exit from finally bypasses the restore and supplies its own.
		saved := -1
		if fs.completionReg >= 0 {
			saved = fs.newReg()
			fs.emit(OpGetLoc, int32(fs.completionReg), 0)
			fs.emit(OpPutLoc, int32(saved), 0)
			fs.resetCompletion()
		}
		fsc := fs.enterBlock(n.Finalizer, sc)
		fs.emitStatements(n.Finalizer.Body, fsc)
		fs.leaveBlock(fsc, sc)
		if saved >= 0 {
			fs.emit(OpGetLoc, int32(saved), 0)
			fs.emit(OpPutLoc, int32(fs.completionReg), 0)
		}
		fs.emit(OpRet, 0, int32(fin.retLoc))
		fs.bindDepth(end, 0)
	} else {
		fs.bindDepth(end, 0)
	}
}

// parserPosition computes line/column from a byte offset.
func parserPosition(src string, lines *parser.LineIndex, off int) (int, int) {
	return lines.Position(src, off)
}

// debugName is the function's name, else the name inferred for it.
func (fc *funcCode) debugName() string {
	if fc.name != "" {
		return fc.name
	}
	return fc.inferred
}
