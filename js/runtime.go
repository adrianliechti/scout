package js

import (
	"fmt"
	"math"
	"math/rand/v2"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/adrianliechti/scout/internal/side"
	"github.com/adrianliechti/scout/js/regexp"
)

// error kinds (native error constructors)
const (
	errError = iota
	errEval
	errRange
	errReference
	errSyntax
	errType
	errURI
	errAggregate
	errInternal
	errSuppressed
	numErrorKinds
)

var errorNames = [numErrorKinds]string{"Error", "EvalError", "RangeError", "ReferenceError", "SyntaxError",
	"TypeError", "URIError", "AggregateError", "InternalError", "SuppressedError"}

// Exception is a JavaScript exception propagating through Go code (thrown
// with panic inside the engine, returned as an error by the public API).
type Exception struct {
	r     *Runtime
	val   Value
	goErr error // Go error returned by a host function, if any
	unrun bool
}

// NotRun reports whether e is why a script given to RunScript, RunScriptAt or
// RunScriptWithBase did not compile: it says nothing of what one does.
func (e *Exception) NotRun() bool { return e.unrun }

// notRun marks the error of a script that did not compile.
func notRun(err error) error {
	if e, ok := err.(*Exception); ok {
		e.unrun = true
	}
	return err
}

// Value returns the thrown JavaScript value.
func (e *Exception) Value() Value { return e.val }

// Error formats the exception like "TypeError: msg" followed by the stack.
func (e *Exception) Error() (s string) {
	defer func() {
		if recover() != nil {
			s = "exception"
		}
	}()
	if e.r == nil {
		return "exception"
	}
	v := e.val
	msg := ""
	stack := ""
	if v.IsObject() {
		o := v.obj()
		if o.class == classError {
			if i := o.shape.find(atomStack); i >= 0 && o.slots[i].IsString() {
				stack = o.slots[i].str().String()
			}
		}
		msg = e.r.safeToString(v)
	} else {
		msg = e.r.safeToString(v)
	}
	frames := stackFrames(stack)
	if v.IsObject() {
		if loc := e.r.syntaxErrorLocation(v.obj()); loc != "" {
			frames = strings.TrimSuffix("    at "+loc+"\n"+frames, "\n")
		}
	}
	if frames != "" {
		return msg + "\n" + frames
	}
	return msg
}

// syntaxErrorLocation is "file:line:col" for a SyntaxError of a named
// script that did not compile, "" for other values.
func (r *Runtime) syntaxErrorLocation(o *Object) string {
	loc, ok := o.internal().(*syntaxLocation)
	if o.class != classError || !ok || loc.file == "" {
		return ""
	}
	return loc.file + ":" + itoa(loc.line) + ":" + itoa(loc.col)
}

// SyntaxLocation reports where the SyntaxError of a script that did not
// compile is: the script's name ("" if unnamed) and the 1-based line and
// column. ok is false for other exceptions.
func (e *Exception) SyntaxLocation() (file string, line, col int, ok bool) {
	if !e.val.IsObject() {
		return "", 0, 0, false
	}
	o := e.val.obj()
	loc, isLoc := o.internal().(*syntaxLocation)
	if o.class != classError || !isLoc {
		return "", 0, 0, false
	}
	return loc.file, loc.line, loc.col, true
}

// stackFrames returns the "    at ..." lines of a V8-style stack string
// (without the header).
func stackFrames(stack string) string {
	if strings.HasPrefix(stack, "    at ") {
		return strings.TrimRight(stack, "\n")
	}
	if i := strings.Index(stack, "\n    at "); i >= 0 {
		return strings.TrimRight(stack[i+1:], "\n")
	}
	return ""
}

// String is an alias of Error.
func (e *Exception) String() string { return e.Error() }

// InterruptedError is returned when execution was aborted by Interrupt.
type InterruptedError struct {
	v     any
	stack string
}

// Value returns the value passed to Interrupt.
func (e *InterruptedError) Value() any { return e.v }

func (e *InterruptedError) Error() string {
	if e.stack != "" {
		return fmt.Sprint(e.v) + "\n" + e.stack
	}
	return fmt.Sprint(e.v)
}

// String is an alias of Error.
func (e *InterruptedError) String() string { return e.Error() }

// globalLexBinding is a script-level let/const/class binding.
type globalLexBinding struct {
	v       Value
	isConst bool
}

// Runtime is a JavaScript agent: it owns the atom table, the job
// (microtask) queue, the call stack and the interrupt state, and hosts one or
// more realms (see Realm). A Runtime must not be used concurrently from
// several goroutines (except Interrupt and InterruptPending).
type Runtime struct {
	// *realm is the current realm (the realm of the running function, or
	// the realm entered by the embedder). Its fields (intrinsics, global
	// object) are promoted so that r.objectProto etc. refer to the current
	// realm.
	*realm
	main *realm

	atoms *atomTable
	// imageRuntime is for tests (imageAlways)
	imageRuntime *Runtime
	code         codeCache      // compiled scripts and modules (codecache.go)
	evals        codeCache      // compiled code of eval and new Function
	tz           *time.Location // the local time zone of Date, Temporal and Intl (nil: time.Local)
	localZone    *temporalZone  // last Temporal.Now zone
	locale       string         // the default locale of Intl ("": en-US)
	localeFmt    localeCaches   // builtins_intl.go
	rootShape    *Shape
	// exoticRoot and typedRoot are the root shapes of exotic objects that
	// have names as they like, and of typed arrays. No ordinary object has
	// their shapes, so what caches know of those does not concern them.
	exoticRoot, typedRoot *Shape
	// childRoots has the root shapes of childRoot, with the prototypes.
	childRoots side.Map[*Shape]
	// conformBuf is Object.Conform's scratch space.
	conformBuf []conformItem
	// lazyBufs holds cleared code buffers for the next first call.
	lazyBufs []codeBufs
	// spreadArgs is where spreadNative has the arguments.
	spreadArgs []Value
	// spareIter are the records of loops that have ended, for the next ones.
	spareIter *iterRecord
	fnShape2  *Shape
	checkFn   func() // r.checkInterrupt, allocated once
	fnShape3  *Shape

	fnShape3Shared *Shape
	// argumentsShape is that of a mapped arguments object
	argumentsShape *Shape
	// tagStrings are the results of Object.prototype.toString by tag
	tagStrings map[*String]*String

	strUndefined, strNull, strTrue, strFalse               *String
	strObject, strBoolean, strNumber, strString, strSymbol *String
	strBigint, strFunction                                 *String
	smallIntStrings                                        *[smallIntCache]*String
	charStrings                                            [256]*String
	symbolRegistry                                         map[string]*Symbol

	// execution state
	frames      []*frame
	maxDepth    int
	nativeDepth int
	jobs        jobQueue
	inJobs      bool
	interrupted atomic.Bool
	canBlock    bool                   // [[CanBlock]]: Atomics.wait may block (SetCanBlock)
	blocked     atomic.Pointer[waiter] // what it blocks in
	interruptV  atomic.Value
	startTime   time.Time
	apiDepth    int // nesting of embedder calls into JavaScript
	protoEpoch  uint32
	shared      atomic.Pointer[sharedCache]

	// host hooks
	moduleLoader        ModuleLoader
	moduleFetcher       ModuleFetcher
	moduleSourceFetcher ModuleSourceFetcher
	rejectionTracker    func(p *Object, op int)
	importMeta          func(m *moduleRecord, meta *Object)
	codeGeneration      func(re *Realm, src string) error // SetCodeGeneration
	importScheduler     func(re *Realm, cont func())
	errorReporter       func(err error)
	noAutoJobs          bool
	filling             *LazyGroup // being built (lazy_group.go)

	// misc state
	inPrepareStack bool
	// curReaction is the promise reaction whose job is running: stack
	// traces continue from it with async frames, as V8's do
	curReaction    *promiseReaction
	resolvingSlots []Value  // of the functions that resolve promises: length and name
	curPromise     *Object  // that the job settles without a reaction
	jobArg         [1]Value // the argument of the handler that a job calls
	callDepthGo    int
	jsonDepth      int
	joinStack      []*Object
	keptAlive      []*Object
	pendingFin     *pendingFinalizers
	inbox          *runtimeInbox
	callPool       [][]Call
	nativeFrames   [][]frame
	asyncFrames    []*frame   // cleared frames of completed async bodies
	framePool      []*frame   // the frames of ordinary calls, by depth
	jit            jitState   // (jit.go)
	optim          optimState // of the optimizer (opt.go)
	maker          maker
	kinds          kinds
	ropes          ropes
	// recompiled has the builtin scripts the runtime compiled for itself
	// (scriptInst)
	recompiled map[*Script]*funcCode
	reMachine  *regexp.Machine // reused by every regexp match
	lengthSets int             // [[Set]]s of an array's length running (setArrayLengthProp)
	deadlineMu sync.Mutex
	deadline   *time.Timer
}

// plainIteration notes that iterating the arrays, maps or sets of a realm is
// what it was from the start (Runtime.plainly), for as long as these are the
// shapes of their prototype and that of their iterators, and the functions are
// in their slots values and next.
type plainIteration struct {
	proto, iter  *Shape
	values, next int
}

// The indexes in realm.plain.
const (
	plainArray = iota
	plainMap
	plainSet
)

// realm holds the per-realm state (ECMA-262 §9.3 Realm Records): the
// intrinsics, the global object and the module map.
type realm struct {
	plain     [3]plainIteration
	rt        *Runtime
	global    *Object
	thisValue *Object // [[GlobalThisValue]] (nil: the global object)
	globalLex map[Atom]*globalLexBinding
	randState uint64 // Math.random has a distinct sequence in each realm
	// globalSites is where recent globals were found (lookupGlobal)
	globalSites [256]globalSite
	// made are objects for the literals of compiled code (jit_ahead.go)
	made        madeObjects
	globalVar   map[Atom]bool
	modules     map[string]*moduleRecord
	moduleOrder int
	// jobsDisabled drops the realm's jobs (SetJobsEnabled)
	jobsDisabled bool
	// callbacksDisabled drops promise reactions and microtasks whose
	// callback is a script function of the realm (SetCallbacksEnabled)
	callbacksDisabled     bool
	dynamicImportDisabled bool
	// legacyRE holds the legacy RegExp static properties (RegExp.$1, …)
	legacyRE       legacyRegExp
	regexpLiterals [64]regexpLiteral
	regexpCalls    [regexpCallCount]regexpCall
	promiseIntact  promiseIntact
	// moduleAliases maps (referrer, specifier) to loaded modules;
	// moduleFetches holds in-flight fetches (api_module.go).
	moduleAliases map[modKey]*moduleRecord
	moduleFetches map[modKey]*modFetch
	classes       map[*Class]*classRealm
	templates     map[*templateSite]*Object
	scripts       map[*Script]*scriptInstance // the compiled scripts that ran in it
	lazyDone      [numLazyGroups]bool
	protoShape1   *Shape
	realizing     int
	builtins      map[Atom]Value // what lazy groups defined on the global object (Realm.Builtin)
	hostData      any

	// intrinsics
	objectProto, functionProto, arrayProto, stringProto, numberProto *Object
	booleanProto, symbolProto, bigintProto, errorProto               *Object
	errorCtors                                                       [numErrorKinds]*Object
	errorProtos                                                      [numErrorKinds]*Object
	iteratorProto, arrayIteratorProto, stringIteratorProto           *Object
	mapIteratorProto, setIteratorProto, regexpStringIteratorProto    *Object
	iteratorHelperProto, wrapForValidIteratorProto                   *Object
	generatorProto, asyncGeneratorProto                              *Object
	generatorNext, iteratorSelf                                      *Object // %GeneratorPrototype%.next, %IteratorPrototype%[Symbol.iterator]
	generatorFunctionProto, asyncFunctionProto                       *Object
	asyncGeneratorFunctionProto                                      *Object
	asyncIteratorProto, asyncFromSyncIteratorProto                   *Object
	promiseProto, promiseCtor                                        *Object
	temporalProto                                                    [numTemporalKinds]*Object
	regexpProto, regexpCtor, dateProto                               *Object
	regexpInstShape, regexpProtoShape, regexpCtorShape               *Shape
	regexpResultShape                                                *Shape // of what exec returns
	regexpProtoSlots, regexpCtorSlots                                []Value
	regexpExecSlot                                                   int // of RegExp.prototype.exec
	mapProto, setProto, weakMapProto, weakSetProto                   *Object
	weakRefProto, finRegProto                                        *Object
	arrayBufferProto, sharedArrayBufferProto, dataViewProto          *Object
	typedArrayProto, typedArrayCtor                                  *Object
	typedArrayProtos                                                 [numTypedArrayKinds]*Object
	typedArrayCtors                                                  [numTypedArrayKinds]*Object
	objectCtor, functionCtor, arrayCtor, symbolCtor                  *Object
	arrayBufferCtor, sharedArrayBufferCtor                           *Object
	disposableStackProto, asyncDisposableStackProto                  *Object
	callSiteProto, domExceptionProto, domExceptionCtor               *Object
	domExceptionClasses                                              map[string]*Object // SetDOMExceptionClass
	evalFn                                                           *Object
	throwTypeErrorFn                                                 *Object
	objectProtoToString, errorProtoToString                          *Object // for noSideEffectsToString
	arrayProtoValues, arrayIterNext, arraySpecies                    *Object
	mapEntries, mapIterNextFn, setValues, setIterNextFn              *Object
	inJS                                                             map[string]*Object // see callJS
	hasInstance                                                      *Object            // Function.prototype[Symbol.hasInstance]
	promiseResolveFn, promiseThenFn                                  *Object
	setAdd                                                           *Object
	regexpExecFn                                                     *Object
	iterResultShape                                                  *Shape
	intl                                                             *intlRealm
}

const smallIntCache = 1024

// New creates a new Runtime with all standard builtins installed.
func New() *Runtime {
	r := &Runtime{
		atoms:          newAtomTable(),
		symbolRegistry: map[string]*Symbol{},
		maxDepth:       2000,
		startTime:      time.Now(),
		pendingFin:     &pendingFinalizers{},
		inbox:          &runtimeInbox{},
	}
	r.rootShape = &Shape{rt: r}
	r.exoticRoot, r.typedRoot = &Shape{rt: r}, &Shape{rt: r}
	r.checkFn = r.checkInterrupt
	r.smallIntStrings = &sharedSmallInts
	r.strUndefined = sharedStrUndefined
	r.strNull = sharedStrNull
	r.strTrue = sharedStrTrue
	r.strFalse = sharedStrFalse
	r.strObject = sharedStrObject
	r.strBoolean = sharedStrBoolean
	r.strNumber = sharedStrNumber
	r.strString = sharedStrString
	r.strSymbol = sharedStrSymbol
	r.strBigint = sharedStrBigint
	r.strFunction = sharedStrFunction
	for k := KindUndefined; k < KindObject; k++ {
		r.jit.types[k] = r.typeOf(Value{n: uint64(k)})
	}
	r.jit.types[KindObject], r.jit.types[KindObject+1] = strVal(r.strObject), strVal(r.strFunction)
	r.jit.longest = uint32(maxStringLength)
	r.main = r.newRealm()
	r.realm = r.main
	return r
}

// newRealm creates a realm with fresh intrinsics (§9.3.1 CreateRealm,
// §9.3.3 SetDefaultGlobalBindings).
func (r *Runtime) newRealm() *realm {
	re := &realm{
		rt:        r,
		globalLex: map[Atom]*globalLexBinding{},
		globalVar: map[Atom]bool{},
		modules:   map[string]*moduleRecord{},
	}
	prev := r.realm
	r.realm = re
	r.atoms.builtins++
	defer func() { r.realm = prev; r.atoms.builtins-- }()
	r.initBuiltins()
	return re
}

// SetMaxCallStackSize limits the depth of nested JavaScript calls.
func (r *Runtime) SetMaxCallStackSize(n int) {
	if n < 10 {
		n = 10
	}
	r.maxDepth = n
	r.framePool = r.framePool[:min(n, len(r.framePool))]
}

// charString returns a cached one-unit string.
func (r *Runtime) charString(c uint16) *String {
	if c < 256 {
		s := r.charStrings[c]
		if s == nil {
			if c < 128 {
				s = asciiString(string(rune(c)))
			} else {
				s = newStringU16([]uint16{c})
			}
			r.charStrings[c] = s
		}
		return s
	}
	return newStringU16([]uint16{c})
}

// safeToString converts a value to a Go string without throwing.
func (r *Runtime) safeToString(v Value) (s string) {
	defer func() {
		if rec := recover(); rec != nil {
			if _, ok := rec.(*Exception); ok {
				s = "[exception]"
				return
			}
			panic(rec)
		}
	}()
	if v.IsSymbol() {
		return r.symbolDescriptiveString(v.sym())
	}
	if v.IsObject() && v.obj().class == classError {
		o := v.obj()
		name := r.get(o, atomName, v)
		msg := r.get(o, atomMessage, v)
		ns := "Error"
		if !name.IsUndefined() {
			ns = r.toString(name).String()
		}
		ms := ""
		if !msg.IsUndefined() {
			ms = r.toString(msg).String()
		}
		if ns == "" {
			return ms
		}
		if ms == "" {
			return ns
		}
		return ns + ": " + ms
	}
	return r.toString(v).String()
}

// ---------------------------------------------------------------------------
// errors

func (r *Runtime) exception(v Value) *Exception { return &Exception{r: r, val: v} }

func sprintf(format string, args []any) string {
	if len(args) == 0 {
		return format
	}
	return fmt.Sprintf(format, args...)
}

// newError creates an error object of the given kind with stack trace.
func (r *Runtime) newError(kind int, msg string) *Object {
	o := r.newObjectProto(r.errorProtos[kind], classError)
	r.addProp(o, atomStack, Undefined, propHidden) // V8's first own property
	if msg != "" || kind == errError {
		r.addProp(o, atomMessage, StringValue(msg), propHidden)
	}
	r.captureStack(o, nil)
	return o
}

func (r *Runtime) newErrorException(kind int, format string, args []any) *Exception {
	return r.exception(objVal(r.newError(kind, sprintf(format, args))))
}

func (r *Runtime) newTypeError(format string, args ...any) *Exception {
	return r.newErrorException(errType, format, args)
}

func (r *Runtime) newRangeError(format string, args ...any) *Exception {
	return r.newErrorException(errRange, format, args)
}

func (r *Runtime) newReferenceError(format string, args ...any) *Exception {
	return r.newErrorException(errReference, format, args)
}

func (r *Runtime) newSyntaxError(format string, args ...any) *Exception {
	return r.newErrorException(errSyntax, format, args)
}

// ---------------------------------------------------------------------------
// stack traces

type callSiteInfo struct {
	fn     *Object
	code   *funcCode
	pc     int
	native bool
	isCtor bool
	this   Value
	// async frames: an async function awaiting the code above, or a
	// Promise.all (combinator) waiting for its element index
	async      bool
	combinator string
	index      int
}

func (cs *callSiteInfo) funcName(r *Runtime) string {
	if cs.code != nil {
		if cs.code.isProgram {
			return "" // top-level code has no function name
		}
		if cs.fn != nil {
			if n := r.functionNameOf(cs.fn); n != "" {
				return n
			}
		}
		return cs.code.debugName()
	}
	if cs.fn != nil {
		return r.functionNameOf(cs.fn)
	}
	return ""
}

func (cs *callSiteInfo) lineCol() (int, int) {
	if cs.code == nil {
		return -1, -1
	}
	return cs.code.position(cs.pc)
}

// functionNameOf returns the "name" of a function without side effects.
func (r *Runtime) functionNameOf(f *Object) string {
	if i := f.shape.find(atomName); i >= 0 {
		if v := f.slots[i]; v.IsString() {
			return v.str().String()
		}
	}
	switch fi := f.internal().(type) {
	case *closure:
		return fi.code.name
	case *nativeFunc:
		return fi.name
	}
	return ""
}

func (r *Runtime) collectStack(skipUntil *Object, limit int) []callSiteInfo {
	var sites []callSiteInfo
	frames := r.allFrames()
	start := len(frames) - 1
	if skipUntil != nil {
		for i := start; i >= 0; i-- {
			if frames[i].fnObj == skipUntil {
				start = i - 1
				break
			}
		}
	}
	for i := start; i >= 0 && len(sites) < limit; i-- {
		fr := frames[i]
		cs := callSiteInfo{fn: fr.fnObj, code: fr.code, pc: fr.pc, this: fr.this,
			isCtor: fr.newTarget.IsObject()}
		if fr.code == nil {
			if isHostFunction(fr.fnObj) {
				continue // Web API frames are not shown, as in browsers
			}
			if fr.fnObj != nil {
				if nf, ok := fr.fnObj.internal().(*nativeFunc); ok {
					if nf.frame == frameHidden || nf.frame == frameUnderNative && i > 0 && frames[i-1].code == nil {
						continue // V8 shows neither trampolines nor inner builtins
					}
				}
			}
			cs.native = true
		} else if fr.code.ofEngine() && fr.code.name[0] != '$' {
			cs.code, cs.native = nil, true
		} else if fr.code.source != nil && fr.code.source.builtin {
			continue // nor are those of Web APIs written in JavaScript
		}
		sites = append(sites, cs)
	}
	return r.appendAsyncSites(sites, limit)
}

// appendAsyncSites adds V8's async frames: when a promise job is running,
// the async functions (and Promise.all calls) waiting for its outcome,
// found by following the chain of promises with a single reaction.
func (r *Runtime) appendAsyncSites(sites []callSiteInfo, limit int) []callSiteInfo {
	if len(sites) >= limit {
		return sites
	}
	p := r.curPromise
	if r.curReaction != nil {
		p = r.curReaction.promise()
	}
	for steps := 0; p != nil && len(sites) < limit && steps < 1000; steps++ {
		pd := promiseOf(p)
		if pd == nil || pd.state != promisePending || pd.reactions == nil || pd.reactions.next != nil {
			break
		}
		next := pd.reactions
		p = next.promise()
		if gs := next.awaiter(); gs != nil {
			fr := gs.fr
			if fr == nil || fr.code == nil {
				return sites
			}
			sites = append(sites, callSiteInfo{fn: fr.fnObj, code: fr.code, pc: fr.pc - 1, this: fr.this, async: true})
		} else if next.kind == reactElement {
			c := (*combinator)(next.a)
			if p = nil; combNames[c.kind] != "" {
				sites = append(sites, callSiteInfo{native: true, async: true, combinator: combNames[c.kind], index: int(next.index)})
				p = c.cap.native
			}
		} else if h := next.handler(jobFulfilled); h != nil {
			if c := combElemOf(h); c != nil {
				p = nil
				sites = append(sites, callSiteInfo{native: true, async: true, combinator: c.name, index: c.index})
				if c.cap != nil && c.cap.promise.IsObject() {
					p = c.cap.promise.obj()
				}
			}
		}
	}
	return sites
}

func combElemOf(f *Object) *combElem {
	if nf, ok := f.internal().(*nativeFunc); ok {
		return nf.comb
	}
	return nil
}

func (r *Runtime) stackTraceLimit() int {
	if r.errorCtors[errError] == nil {
		return 10
	}
	i := r.errorCtors[errError].shape.find(atomStackTraceLimit)
	if i < 0 {
		return 0
	}
	v := r.errorCtors[errError].slots[i]
	if !v.IsNumber() || math.IsNaN(v.num()) || v.num() < 0 {
		return 0
	}
	if v.num() > 64 {
		return 64
	}
	return int(v.num())
}

// formatStack formats call sites like V8 ("    at f (url:1:2)" lines).
func (r *Runtime) formatStack(sites []callSiteInfo) string {
	var b strings.Builder
	for i := range sites {
		b.WriteString("    at ")
		r.writeCallSite(&b, &sites[i])
		b.WriteByte('\n')
	}
	return b.String()
}

// writeCallSite writes a V8 call site description: "f (url:1:2)",
// "new C (url:1:2)", "Type.method (url:1:2)", "JSON.parse (<anonymous>)",
// "eval (eval at f (url:1:2), <anonymous>:1:7)", or just "url:1:2" for
// top-level code and anonymous functions.
func (r *Runtime) writeCallSite(b *strings.Builder, cs *callSiteInfo) {
	if cs.async {
		b.WriteString("async ")
		if cs.combinator != "" {
			b.WriteString(cs.combinator + " (index " + itoa(cs.index) + ")")
			return
		}
	}
	desc := ""
	switch name := r.frameFuncName(cs); {
	case cs.code != nil && cs.code.isProgram:
		desc = name
	case cs.isCtor:
		if name == "" {
			name = "<anonymous>"
		}
		desc = "new " + name
	case strings.ContainsAny(name, ". "):
		desc = name // V8 shows "get x" and "a.b" as they are
	case !(cs.code != nil && cs.code.isArrow) && !r.isTopLevelReceiver(cs.this):
		typ := r.receiverTypeName(cs.this)
		method := r.methodName(cs)
		if name == "" {
			name, method = method, ""
			if name == "" {
				name = "<anonymous>"
			}
		}
		if typ != "" {
			name = typ + "." + name
		}
		if method != "" && !strings.HasSuffix(name, "."+method) {
			name += " [as " + method + "]"
		}
		desc = name
	default:
		desc = name
	}
	loc := "<anonymous>"
	if !cs.native {
		l, col := cs.lineCol()
		file := ""
		if si := cs.code.source; si != nil {
			if si.eval && si.sourceURL == "" {
				file = si.origin + ", "
			}
			file += si.name()
			if si.name() == "" {
				file += "<anonymous>"
			}
		}
		loc = file + ":" + itoa(l) + ":" + itoa(col)
	}
	if desc == "" {
		b.WriteString(loc)
		return
	}
	b.WriteString(desc)
	b.WriteString(" (")
	b.WriteString(loc)
	b.WriteByte(')')
}

// frameFuncName is V8's GetFunctionName for a frame: "" for top-level
// code, "eval" for eval code and the anonymous functions it defines.
func (r *Runtime) frameFuncName(cs *callSiteInfo) string {
	if cs.code != nil && cs.code.isProgram {
		if cs.code.isEvalCode {
			return "eval"
		}
		return ""
	}
	name := cs.funcName(r)
	if cs.code == nil || cs.code.source == nil || !cs.code.source.eval {
		return name
	}
	if name == "anonymous" && cs.code.source.dynFn && cs.code.name == "anonymous" {
		name = "" // a Function constructor's function
	}
	if name == "" {
		name = "eval"
	}
	return name
}

// methodName finds the property under which a method call found its
// function, like V8's GetMethodName ("Type.f [as m]" when the names
// differ): the function's own name if the receiver holds it there, else
// the one enumerable key of the receiver or its prototypes that holds it.
// Only data properties and accessor slots are read; no code runs.
func (r *Runtime) methodName(cs *callSiteInfo) string {
	if !cs.this.IsObject() || cs.fn == nil || cs.code == nil {
		return ""
	}
	recv, fn := cs.this.obj(), cs.fn
	holds := func(v Value, flags propFlags) bool {
		if flags&propAccessor != 0 {
			if !v.isAccessor() {
				return false
			}
			a := v.rawAccessor()
			return a != nil && (a.get == fn || a.set == fn)
		}
		return v.IsObject() && v.obj() == fn
	}
	name := strings.TrimPrefix(strings.TrimPrefix(cs.code.name, "get "), "set ")
	if name != "" {
		if key, ok := r.atoms.lookup(NewString(name)); ok {
			for o, depth := recv, 0; o != nil && depth < 100; o, depth = o.proto, depth+1 {
				if o.isExotic() && o.class == classProxy {
					break
				}
				if i := o.shape.find(key); i >= 0 {
					if holds(o.slots[i], o.shape.entries[i].flags) {
						return name
					}
					break
				}
			}
		}
	}
	found := ""
	scanned := 0
	for o, depth := recv, 0; o != nil && depth < 100; o, depth = o.proto, depth+1 {
		if o.isExotic() && o.class == classProxy {
			break
		}
		for i := range o.shape.entries {
			if scanned++; scanned > 10000 {
				return "" // V8 would look on; a stack trace is not worth it
			}
			e := o.shape.entries[i]
			if e.flags&propEnumerable == 0 || e.key.isIndex() || r.atoms.isSymbol(e.key) || !holds(o.slots[i], e.flags) {
				continue
			}
			if found != "" {
				return "" // ambiguous
			}
			found = r.atoms.toString(e.key).String()
		}
	}
	return found
}

// isHostFunction reports whether f is implemented by the embedder (a
// Func), as opposed to a builtin.
func isHostFunction(f *Object) bool {
	if f == nil {
		return false
	}
	if nf, ok := f.internal().(*nativeFunc); ok {
		return nf.host != nil || nf.hctor != nil
	}
	return f.hclass() != nil // callable host instance
}

// isTopLevelReceiver reports whether a call's this value makes it a plain
// function call in stack traces (V8's IsToplevel).
func (r *Runtime) isTopLevelReceiver(this Value) bool {
	if this.IsUndefined() || this.IsNull() {
		return true
	}
	if !this.IsObject() {
		return false
	}
	o := this.obj()
	return o == r.realm.global || o == r.realm.thisValue || o == r.main.global || o == r.main.thisValue
}

// receiverTypeName names the type of a receiver like V8's
// GetConstructorName, without running user code: the host class, a string
// @@toStringTag data property, or the name of a "constructor" data
// property found on the prototype chain.
func (r *Runtime) receiverTypeName(this Value) string {
	switch this.Kind() {
	case KindObject:
	case KindString:
		return "String"
	case KindNumber:
		return "Number"
	case KindBool:
		return "Boolean"
	case KindSymbol:
		return "Symbol"
	case KindBigInt:
		return "BigInt"
	default:
		return ""
	}
	o := this.obj()
	if o.hclass() != nil && !o.hclass().spec.NoToStringTag {
		// (a class without a tag of its own, such as one shared by
		// several interfaces, is named by its prototype's)
		return o.hclass().spec.Name
	}
	if o.flags&objCallable != 0 {
		if n := r.functionNameOf(o); n != "" {
			return n // a static method's class
		}
	}
	if gs, ok := o.internal().(*genState); ok {
		f := gs.completedFn
		if gs.fr != nil {
			f = gs.fr.fnObj
		}
		if f != nil {
			if n := r.functionNameOf(f); n != "" {
				return n // (V8 takes the function for its constructor)
			}
		}
	}
	dataProp := func(key Atom) (Value, bool) { return r.dataPropNoSideEffects(o, key) }
	if v, ok := dataProp(symToStringTag); ok && v.IsString() {
		return v.str().String()
	}
	if v, ok := dataProp(atomConstructor); ok && v.IsObject() {
		if n := r.functionNameOf(v.obj()); n != "" {
			return n
		}
	}
	return "Object"
}

// dataPropNoSideEffects finds key as a data property of o or its
// prototype chain, running no script: it gives up at an accessor, a proxy
// or a builtin not built yet.
func (r *Runtime) dataPropNoSideEffects(o *Object, key Atom) (Value, bool) {
	for p, depth := o, 0; p != nil && depth < 100; p, depth = p.proto, depth+1 {
		if p.isExotic() && p.class == classProxy {
			return Undefined, false
		}
		if i := p.shape.find(key); i >= 0 {
			if p.shape.entries[i].flags&propAccessor != 0 {
				return Undefined, false
			}
			v := p.slots[i]
			if v.isLazy() {
				return Undefined, false
			}
			return v, true
		}
	}
	return Undefined, false
}

// noSideEffectsToString renders v for an error message the way V8's
// Object::NoSideEffectsToString does, running no script: a primitive as
// itself, a function as its source, an error as "TypeError: message", an
// object whose toString is Object.prototype's as "#<Constructor>", others
// as "[object Tag]".
func (r *Runtime) noSideEffectsToString(v Value) string {
	switch v.Kind() {
	case KindObject:
	case KindSymbol:
		return r.symbolDescriptiveString(v.sym())
	default:
		return r.toString(v).String()
	}
	o := v.obj()
	if o.flags&objCallable != 0 {
		return r.functionToString(o)
	}
	str := func(key Atom) (string, bool) {
		if s, ok := r.dataPropNoSideEffects(o, key); ok && s.IsString() {
			return s.str().String(), true
		}
		return "", false
	}
	ts, _ := r.dataPropNoSideEffects(o, atomToString)
	if o.class == classError || ts.IsObject() && ts.obj() == r.errorProtoToString {
		name, ok := str(atomName)
		if !ok {
			name = "Error"
		}
		msg, _ := str(atomMessage)
		switch {
		case name == "":
			return msg
		case msg == "":
			return name
		}
		return name + ": " + msg
	}
	if ts.IsObject() && ts.obj() == r.objectProtoToString {
		if c, ok := r.dataPropNoSideEffects(o, atomConstructor); ok && c.IsObject() && c.obj().flags&objCallable != 0 {
			if n := r.functionNameOf(c.obj()); n != "" {
				return "#<" + n + ">"
			}
		}
	}
	tag := "Object" // V8's class_name
	switch o.class {
	case classArray:
		tag = "Array"
	case classDate:
		tag = "Date"
	case classRegExp:
		tag = "RegExp"
	case classBoolean:
		tag = "Boolean"
	case classNumber:
		tag = "Number"
	case classString:
		tag = "String"
	case classArguments:
		tag = "Arguments"
	case classTypedArray:
		if ta, ok := o.internal().(*typedArray); ok {
			tag = taNames[ta.kind]
		}
	}
	if t, ok := str(symToStringTag); ok {
		tag = t
	}
	return "[object " + tag + "]"
}

// typeWithArticle is typeof v as V8's messages phrase it ("a number",
// "an object", "null").
func (r *Runtime) typeWithArticle(v Value) string {
	switch v.Kind() {
	case KindNull:
		return "null"
	case KindObject:
		if v.obj().flags&objCallable != 0 {
			return "a function"
		}
		return "an object"
	}
	return "a " + r.typeofString(v)
}

// captureStack stores the current stack trace in o.stack.
// captureErrorStack captures the stack for an object created by an error
// constructor, omitting the constructor like V8: frames up to and including
// new.target (so subclass constructors are hidden too), or just the
// constructor's own native frame when it was called as a function.
func (r *Runtime) captureErrorStack(o, newTarget *Object) {
	var skip *Object
	if n := len(r.frames); n > 0 && r.frames[n-1].code == nil {
		skip = r.frames[n-1].fnObj
	}
	if newTarget != nil {
		frames := r.allFrames()
		for i := len(frames) - 1; i >= 0; i-- {
			if frames[i].fnObj == newTarget {
				skip = newTarget
				break
			}
		}
	}
	r.captureStack(o, skip)
}

func (r *Runtime) captureStack(o *Object, skipUntil *Object) {
	limit := r.stackTraceLimit()
	sites := r.collectStack(skipUntil, limit)
	header := r.errorHeader(o)
	var stack Value
	var prepare Value
	if ec := r.errorCtors[errError]; ec != nil {
		if i := ec.shape.find(atomPrepareStackTrace); i >= 0 {
			prepare = ec.slots[i]
		}
	}
	if prepare.isCallable() && !r.inPrepareStack { // not while it runs, as in V8
		arr := make([]Value, len(sites))
		for i := range sites {
			arr[i] = objVal(r.newCallSite(sites[i]))
		}
		r.inPrepareStack = true
		func() {
			defer func() {
				r.inPrepareStack = false
				if rec := recover(); rec != nil {
					if _, ok := rec.(*Exception); ok {
						stack = Undefined
						return
					}
					panic(rec)
				}
			}()
			stack = r.call(prepare, objVal(r.errorCtors[errError]), objVal(o), objVal(r.newArrayFrom(arr)))
		}()
	} else {
		frames := r.formatStack(sites)
		stack = StringValue(header + "\n" + strings.TrimSuffix(frames, "\n"))
		if frames == "" {
			stack = StringValue(header)
		}
	}
	r.setOwn(o, atomStack, stack, propHidden)
}

// errorHeader is the first line of a V8 stack: Error.prototype.toString
// of the object, computed from data properties only (no user code runs).
func (r *Runtime) errorHeader(o *Object) string {
	if d, ok := o.internal().(*domExceptionData); ok { // name/message are getters
		if d.message.Len() == 0 {
			return d.name.String()
		}
		return d.name.String() + ": " + d.message.String()
	}
	str := func(key Atom) (string, bool) {
		for p, depth := o, 0; p != nil && depth < 100; p, depth = p.proto, depth+1 {
			if p.class == classProxy {
				return "", false
			}
			if i := p.shape.find(key); i >= 0 {
				if p.shape.entries[i].flags&propAccessor != 0 {
					return "", false
				}
				switch v := p.slots[i]; v.Kind() {
				case KindString:
					return v.str().String(), true
				case KindUndefined:
					return "", false
				case KindNumber, KindBool:
					return r.safeToString(v), true
				}
				return "", false
			}
		}
		return "", false
	}
	name, ok := str(atomName)
	if !ok {
		name = "Error"
	}
	msg, _ := str(atomMessage)
	switch {
	case msg == "":
		return name
	case name == "":
		return msg
	}
	return name + ": " + msg
}

// ---------------------------------------------------------------------------
// frames & calls

type tryEntry struct {
	pc int
	sp int
}

// frame is the activation record of a bytecode function (or a native
// function, for stack traces).
type frame struct {
	fnObj     *Object
	clo       *closure
	code      *funcCode
	inst      *codeInst
	pc        int
	regs      []Value
	cells     []*Cell
	stack     []Value
	sp        int
	this      Value
	newTarget Value
	args      []Value
	tries     []tryEntry
	// generator / async state
	gen        *genState
	resumeMode int
	pendingExc *Exception
	module     *moduleRecord
	// buf is regs and stack. Pooled frames keep their buffers for reuse.
	buf     []Value
	cellBuf []*Cell
	// ret is where compiled code goes on when the call it makes returns
	ret uintptr
	// opt says that ret is in optimized code, and in which: that is where
	// the frame has to go on.
	opt uint32
	// inl is which function runs in place of a call in that code while other
	// code runs that it has called, or Go performs an instruction of it (see
	// optPlace). 0: none, it is the frame's own.
	inl int32
	// inPlace says that the frame is only a view of such a function.
	inPlace   bool
	pooled    bool
	ysMode    uint8
	suspendOp Op
}

const (
	resumeNext = iota
	resumeThrow
	resumeReturn
)

func (r *Runtime) pushFrame(fr *frame) {
	if len(r.frames) >= r.maxDepth {
		panic(r.newRangeError("Maximum call stack size exceeded"))
	}
	r.frames = append(r.frames, fr)
}

func (r *Runtime) popFrame() {
	n := len(r.frames) - 1
	r.frames[n] = nil
	r.frames = r.frames[:n]
}

// checkInterrupt aborts execution when Interrupt has been called.
func (r *Runtime) checkInterrupt() {
	if r.interrupted.Load() && r.filling == nil {
		r.interrupted.Store(false)
		v := r.interruptV.Load()
		var iv any
		if b, ok := v.(interruptBox); ok {
			iv = b.v
		}
		panic(&InterruptedError{v: iv, stack: r.formatStack(r.collectStack(nil, 10))})
	}
}

type interruptBox struct{ v any }

// Interrupt aborts the currently running JavaScript code (safe to call from
// another goroutine). The running code fails with an *InterruptedError.
func (r *Runtime) Interrupt(v any) {
	r.interruptV.Store(interruptBox{v})
	r.interrupted.Store(true)
	if w := r.blocked.Load(); w != nil {
		select {
		case w.stop <- struct{}{}:
		default:
		}
	}
}

// InterruptPending reports whether an interrupt has been requested. Workers
// may poll it concurrently, leaving CheckInterrupt to the runtime's goroutine.
func (r *Runtime) InterruptPending() bool { return r.interrupted.Load() }

// ClearInterrupt resets a pending interrupt.
func (r *Runtime) ClearInterrupt() {
	r.interrupted.Store(false)
}

// CheckInterrupt takes a pending interrupt: an *InterruptedError, which a
// host function returns to abort the script, or nil. Host code that runs
// long without JavaScript (WebAssembly) polls it.
func (r *Runtime) CheckInterrupt() error {
	if !r.interrupted.Load() {
		return nil
	}
	r.interrupted.Store(false)
	var iv any
	if b, ok := r.interruptV.Load().(interruptBox); ok {
		iv = b.v
	}
	return &InterruptedError{v: iv, stack: r.formatStack(r.collectStack(nil, 10))}
}

// call implements Call(F, V, args) (§7.3.14).
func (r *Runtime) call(f Value, this Value, args ...Value) Value {
	if !f.IsObject() || f.obj().flags&objCallable == 0 {
		panic(r.newTypeError("%s is not a function", r.valueDesc(f)))
	}
	return r.callObj(f.obj(), this, args)
}

// valueDesc describes a value for error messages.
func (r *Runtime) valueDesc(v Value) string {
	switch v.Kind() {
	case KindUndefined:
		return "undefined"
	case KindNull:
		return "null"
	case KindString:
		s := v.str().String()
		if len(s) > 32 {
			s = s[:32] + "..."
		}
		return "\"" + s + "\""
	case KindSymbol:
		return r.symbolDescriptiveString(v.sym())
	case KindObject:
		if v.obj().flags&objCallable != 0 {
			return "function"
		}
		return "object"
	}
	return r.safeToString(v)
}

func (r *Runtime) callObj(f *Object, this Value, args []Value) Value {
	if f.flags&(objWebCtor|objIllegalCtor) != 0 {
		panic(r.interfaceCallError(f))
	}
	switch fi := f.internal().(type) {
	case *closure:
		if f.flags&objClassCtor != 0 {
			// [[Call]] enters the class's realm before the class check.
			r.inRealm(fi.realm, func() {
				panic(r.newTypeError("Class constructor %s cannot be invoked without 'new'", fi.code.name))
			})
		}
		return r.callClosure(f, fi, this, args, nil)
	case *nativeFunc:
		return r.callNative(f, fi, this, args)
	case *boundFunc:
		if len(fi.args) == 0 {
			return r.callObj(fi.target, fi.this, args)
		}
		a := make([]Value, 0, len(fi.args)+len(args))
		a = append(a, fi.args...)
		a = append(a, args...)
		return r.callObj(fi.target, fi.this, a)
	case *proxyData:
		return r.proxyCall(f, fi, this, args)
	}
	if f.hclass() != nil && f.hclass().instCall != nil {
		return r.callHostInstance(f, this, args)
	}
	panic(r.newTypeError("not a function"))
}

// callHostInstance calls a host object with a legacy caller
// (ClassSpec.CallInstance) in the object's realm.
func (r *Runtime) callHostInstance(f *Object, this Value, args []Value) Value {
	if re := r.objectRealm(f); re != r.realm {
		prev := r.realm
		r.realm = re
		defer func() { r.realm = prev }()
	}
	return r.callHost(f, nil, f.hclass().instCall, this, args, nil)
}

func (r *Runtime) callNative(f *Object, nf *nativeFunc, this Value, args []Value) Value {
	if nf.realm != r.realm && nf.realm != nil {
		return r.callNativeInRealm(f, nf, this, args)
	}
	if nf.host != nil {
		if Trace != nil {
			v := r.callHost(f, nf, nf.host, this, args, nil)
			r.traceNative(f, this, args, v)
			return v
		}
		if r.callFast(nf, this, args) {
			return Undefined
		}
		return r.callHost(f, nf, nf.host, this, args, nil)
	}
	if nf.fn == nil {
		if nf.name == "Promise" {
			panic(r.newTypeError("Promise constructor cannot be invoked without 'new'"))
		}
		panic(r.newTypeError("Constructor %s requires 'new'", nf.name))
	}
	r.pushNativeFrame(f, this, nil)
	v := nf.fn(r, this, args)
	r.popFrame()
	if Trace != nil {
		r.traceNative(f, this, args, v)
	}
	return v
}

// interfaceCallError is the TypeError Blink throws for a call of an
// interface object (SetInterfaceCall) without new.
func (r *Runtime) interfaceCallError(f *Object) *Exception {
	if f.flags&objIllegalCtor != 0 {
		return r.newTypeError("Illegal constructor")
	}
	return r.newTypeError("Failed to construct '%s': Please use the 'new' operator, this DOM object constructor cannot be called as a function.", r.functionNameOf(f))
}

func (r *Runtime) callNativeInRealm(f *Object, nf *nativeFunc, this Value, args []Value) Value {
	prev := r.realm
	r.realm = nf.realm
	defer func() { r.realm = prev }()
	return r.callNative(f, nf, this, args)
}

// pushNativeFrame pushes a frame for a builtin / host function call. Native
// frames are recycled (they never outlive the call).
func (r *Runtime) pushNativeFrame(f *Object, this Value, newTarget *Object) {
	n := len(r.frames)
	if n >= r.maxDepth {
		panic(r.newRangeError("Maximum call stack size exceeded"))
	}
	blk := n >> 6
	for blk >= len(r.nativeFrames) {
		r.nativeFrames = append(r.nativeFrames, make([]frame, 64))
	}
	fr := &r.nativeFrames[blk][n&63]
	fr.fnObj = f
	fr.this = this // for stack traces (receiver type, "new")
	fr.newTarget = Undefined
	if newTarget != nil {
		fr.newTarget = objVal(newTarget)
	}
	r.frames = append(r.frames, fr)
}

// construct implements Construct(F, args, newTarget) (§7.3.15).
func (r *Runtime) construct(f *Object, args []Value, newTarget *Object) Value {
	if newTarget == nil {
		newTarget = f
	}
	switch fi := f.internal().(type) {
	case *closure:
		return r.constructClosure(f, fi, args, newTarget)
	case *nativeFunc:
		if fi.realm != r.realm && fi.realm != nil {
			prev := r.realm
			r.realm = fi.realm
			defer func() { r.realm = prev }()
		}
		if fi.hctor != nil {
			return r.callHost(f, fi, fi.hctor, Undefined, args, newTarget)
		}
		if fi.ctor == nil {
			panic(r.newTypeError("%s is not a constructor", r.functionNameOrDesc(f)))
		}
		r.pushNativeFrame(f, Undefined, newTarget)
		v := fi.ctor(r, args, newTarget)
		r.popFrame()
		return v
	case *boundFunc:
		a := make([]Value, 0, len(fi.args)+len(args))
		a = append(a, fi.args...)
		a = append(a, args...)
		if newTarget == f {
			newTarget = fi.target
		}
		return r.construct(fi.target, a, newTarget)
	case *proxyData:
		return r.proxyConstruct(f, fi, args, newTarget)
	}
	panic(r.newTypeError("not a constructor"))
}

func (r *Runtime) functionNameOrDesc(f *Object) string {
	if n := r.functionNameOf(f); n != "" {
		return n
	}
	return "function"
}

// ordinaryCreateFromConstructor implements §10.1.13: the prototype is taken
// from newTarget.prototype, falling back to the intrinsic default.
func (r *Runtime) ordinaryCreateFromConstructor(newTarget *Object, def *Object, class classID) *Object {
	return r.newObjectProto(r.getPrototypeFromConstructor(newTarget, def), class)
}

// getPrototypeFromConstructor implements §10.1.14.
func (r *Runtime) getPrototypeFromConstructor(newTarget *Object, def *Object) *Object {
	if newTarget == nil {
		return def
	}
	p := r.get(newTarget, atomPrototype, objVal(newTarget))
	if p.IsObject() {
		return p.obj()
	}
	// Reading prototype can revoke the new target, even through a bound function.
	re, revoked := functionRealm(newTarget)
	if revoked {
		panic(r.newTypeError("cannot perform operation on a revoked proxy"))
	}
	if re != nil && re != r.realm && def != nil {
		if o := r.intrinsicIn(re, def); o != nil {
			return o // the default of the constructor's realm
		}
	}
	return def
}

// intrinsicIn returns re's counterpart of an intrinsic of the current
// realm (nil if def is not one). Only cross-realm construction with a
// non-object newTarget.prototype gets here.
func (r *Runtime) intrinsicIn(re *realm, def *Object) *Object {
	for g := range lazyGroup(numLazyGroups) {
		r.need(g)
		r.realizeLazy(re, g)
	}
	cur, other := reflect.ValueOf(r.realm).Elem(), reflect.ValueOf(re).Elem()
	objType := reflect.TypeFor[*Object]()
	for i := range cur.NumField() {
		f := cur.Field(i)
		switch {
		case f.Type() == objType:
			if (*Object)(f.UnsafePointer()) == def && f.UnsafePointer() != nil {
				return (*Object)(other.Field(i).UnsafePointer())
			}
		case f.Kind() == reflect.Array && f.Type().Elem() == objType:
			for j := range f.Len() {
				if (*Object)(f.Index(j).UnsafePointer()) == def {
					return (*Object)(other.Field(i).Index(j).UnsafePointer())
				}
			}
		case f.Type() == reflect.TypeFor[*intlRealm]() && !f.IsNil() && !other.Field(i).IsNil():
			ci, oi := f.Elem(), other.Field(i).Elem()
			for j := range ci.NumField() {
				if ci.Field(j).Type() == objType && (*Object)(ci.Field(j).UnsafePointer()) == def {
					return (*Object)(oi.Field(j).UnsafePointer())
				}
			}
		}
	}
	return nil
}

func (r *Runtime) constructClosure(f *Object, c *closure, args []Value, newTarget *Object) Value {
	code := c.code
	if code.isDerived {
		// [[Construct]] validates the return value after restoring the caller.
		res := r.callClosure(f, c, uninit, args, newTarget)
		r.checkDerivedResult(res)
		return res
	}
	this := r.createThis(newTarget)
	res := r.callClosure(f, c, objVal(this), args, newTarget)
	if nt := newTarget.closure(); nt != nil {
		nt.inst.fresh.slots = max(nt.inst.fresh.slots, len(this.slots))
	}
	if res.IsObject() {
		return res
	}
	return objVal(this)
}

// newFrame allocates a frame for a closure call.
func (r *Runtime) newFrame(f *Object, c *closure, this Value, args []Value) *frame {
	fr := &frame{}
	if c.code.lazy != nil {
		r.compileLazy(c.code)
	}
	r.initFrame(fr, f, c, this, args, make([]Value, c.code.nlocals+c.code.maxStack))
	return fr
}

// initFrame makes fr, which is zero, the frame of a call.
func (r *Runtime) initFrame(fr *frame, f *Object, c *closure, this Value, args, buf []Value) {
	code := c.code
	fr.fnObj, fr.clo, fr.code, fr.inst = f, c, code, c.inst
	fr.buf, fr.regs, fr.stack = buf, buf[:code.nlocals:code.nlocals], buf[code.nlocals:]
	fr.this, fr.args = this, args
	if int(code.ncells) > cap(fr.cells) {
		fr.cells = make([]*Cell, code.ncells)
	} else {
		fr.cells = fr.cells[:code.ncells]
	}
	copy(fr.regs, args[:min(int(code.nparams), len(args))])
}

// callClosure implements [[Call]] / [[Construct]] for bytecode functions.
func (r *Runtime) callClosure(f *Object, c *closure, this Value, args []Value, newTarget *Object) Value {
	if c.realm != r.realm && c.realm != nil {
		prev := r.realm
		r.realm = c.realm
		defer func() { r.realm = prev }()
	}
	code := c.code
	if !this.isUninit() {
		this = r.callThis(c, this)
	}
	if code.isGen {
		return r.startCoroutine(r.newCoroutine(f, c, this, args))
	}
	if code.isAsync {
		return r.callAsync(f, c, this, args)
	}
	v, _ := r.exec(r.newPooledFrame(f, c, this, args, newTarget))
	return v
}

// callThis is the this of a call of the function c with this
// (OrdinaryCallBindThis, §10.2.1.2).
func (r *Runtime) callThis(c *closure, this Value) Value {
	if !c.code.strict && !c.code.isArrow && !this.IsObject() {
		if this.IsNullish() {
			return r.globalThis()
		}
		return objVal(r.toObject(this))
	}
	return this
}

// newPooledFrame is newFrame for frames that cannot outlive the call
// (ordinary functions): there is one for each depth of the stack, whose
// buffers are reused. A frame that is not in use has no values, and is set
// up for the function that it was last used by. The caller pushes it.
func (r *Runtime) newPooledFrame(f *Object, c *closure, this Value, args []Value, newTarget *Object) *frame {
	depth := len(r.frames)
	if depth >= len(r.framePool) {
		r.growFramePool(depth)
	}
	fr := r.framePool[depth]
	code := c.code
	if fr.fnObj != f || fr.inst != c.inst {
		if code.lazy != nil {
			r.compileLazy(code)
		}
		need := int(code.nlocals) + int(code.maxStack)
		buf := fr.buf
		if cap(buf) < need {
			buf = make([]Value, need, need+8)
		} else {
			buf = buf[:need]
		}
		fr.fnObj, fr.clo, fr.code, fr.inst = f, c, code, c.inst
		fr.buf, fr.regs, fr.stack = buf, buf[:code.nlocals:code.nlocals], buf[code.nlocals:need:need]
		if int(code.ncells) > cap(fr.cellBuf) {
			fr.cellBuf = make([]*Cell, code.ncells)
		}
		fr.cellBuf = fr.cellBuf[:code.ncells]
		fr.cells = fr.cellBuf
	}
	fr.this, fr.args = this, args
	fr.pc, fr.sp, fr.tries, fr.opt, fr.inl = 0, 0, fr.tries[:0], 0, 0
	copy(fr.regs, args[:min(int(code.nparams), len(args))])
	if newTarget != nil {
		fr.newTarget = objVal(newTarget)
	}
	return fr
}

// growFramePool makes frames for calls at depth and some more.
func (r *Runtime) growFramePool(depth int) {
	if depth >= r.maxDepth {
		panic(r.newRangeError("Maximum call stack size exceeded"))
	}
	n := min(max(16, 2*depth), r.maxDepth)
	frames := make([]frame, n-len(r.framePool))
	for i := range frames {
		frames[i].pooled = true
		r.framePool = append(r.framePool, &frames[i])
	}
	// (compiled code pushes frames without growing r.frames)
	r.frames = slices.Grow(r.frames, n+1-len(r.frames))
}

// releaseFrame gives back a pooled frame that has finished.
func (r *Runtime) releaseFrame(fr *frame) {
	clear(fr.buf)
	clear(fr.cellBuf)
	fr.this, fr.newTarget, fr.args = Undefined, Undefined, nil
	fr.tries, fr.opt, fr.inl = fr.tries[:0], 0, 0
}

// allFrames returns the frames, with those that functions would have that
// have been compiled in place of their calls.
func (r *Runtime) allFrames() []*frame {
	for i, fr := range r.frames {
		if fr.inl != 0 {
			all := slices.Clone(r.frames[:i])
			for _, fr := range r.frames[i:] {
				all = append(all, fr)
				if fr.inl != 0 {
					all = r.appendPlaces(all, fr, fr.inl)
				}
			}
			return all
		}
	}
	return r.frames
}

// ---------------------------------------------------------------------------
// jobs (microtasks)

// job is a microtask and the realm it runs in (HostEnqueuePromiseJob's
// realm argument).
// job is a microtask. What what is depends on the kind.
type job struct {
	what  unsafe.Pointer
	arg   Value
	realm *realm
	kind  jobKind
	index uint32 // input number for jobElement
}

type jobKind uint8

const (
	jobFunc      jobKind = iota // what is a *func()
	jobFulfilled                // what is a reaction of a promise fulfilled with arg
	jobRejected                 // ... rejected with arg
	jobElement                  // what is a *combinator with a fulfilled input
	// what is a promise:
	jobFollow           // it becomes what the promise arg does
	jobFollowed         // it is resolved with arg
	jobFollowedRejected // it is rejected with arg
)

// funcJob is a job that calls fn, in realm re.
func funcJob(re *realm, fn func()) job { return job{what: unsafe.Pointer(&fn), realm: re} }

// jobQueue has the jobs in buf from head on.
type jobQueue struct {
	buf  []job
	head int
}

func (q *jobQueue) len() int { return len(q.buf) - q.head }

func (q *jobQueue) push(j job) {
	if len(q.buf) == cap(q.buf) && q.head > len(q.buf)/2 {
		n := copy(q.buf, q.buf[q.head:])
		clear(q.buf[n:])
		q.buf, q.head = q.buf[:n], 0
	}
	q.buf = append(q.buf, j)
}

func (q *jobQueue) pop() job {
	j := q.buf[q.head]
	q.buf[q.head] = job{}
	if q.head++; q.head == len(q.buf) {
		q.buf, q.head = q.buf[:0], 0
	}
	return j
}

// runtimeInbox holds work posted from other goroutines (Atomics.waitAsync
// notifications and timeouts); the job loop moves it to the job queue.
type runtimeInbox struct {
	mu   sync.Mutex
	fns  []job
	wake func()
}

// SetWake has the runtime call fn when Atomics.waitAsync settles a promise
// from another goroutine: jobs are pending then, and the embedder should run
// them soon (RunJobs). fn runs on that goroutine and must not wait for
// anything.
func (r *Runtime) SetWake(fn func()) {
	r.inbox.mu.Lock()
	r.inbox.wake = fn
	r.inbox.mu.Unlock()
}

// post queues fn as a job of realm re; safe from any goroutine.
func (r *Runtime) post(re *realm, fn func()) {
	r.inbox.mu.Lock()
	r.inbox.fns = append(r.inbox.fns, funcJob(re, fn))
	wake := r.inbox.wake
	r.inbox.mu.Unlock()
	if wake != nil {
		wake()
	}
}

func (r *Runtime) inboxPending() bool {
	r.inbox.mu.Lock()
	defer r.inbox.mu.Unlock()
	return len(r.inbox.fns) > 0
}

func (r *Runtime) drainInbox() {
	r.inbox.mu.Lock()
	fns := r.inbox.fns
	r.inbox.fns = nil
	r.inbox.mu.Unlock()
	for _, j := range fns {
		r.jobs.push(j)
	}
}

// enqueueJob queues a job that runs in the current realm.
func (r *Runtime) enqueueJob(fn func()) {
	r.jobs.push(funcJob(r.realm, fn))
}

// enqueueJobIn queues a job that runs in realm re (nil: the current realm).
func (r *Runtime) enqueueJobIn(re *realm, fn func()) {
	if re == nil {
		re = r.realm
	}
	r.jobs.push(funcJob(re, fn))
}

// objectRealm returns the realm an object was created in, as far as it can
// be told: GetFunctionRealm for functions, else the realm whose
// Object.prototype ends the object's prototype chain, else the current
// realm.
func (r *Runtime) objectRealm(o *Object) *realm {
	if re := realmOf(o); re != nil {
		return re
	}
	for depth := 0; o != nil && depth < 10000; depth++ {
		if re, ok := o.internal().(*realm); ok {
			return re
		}
		o = o.proto
	}
	return r.realm
}

// realmOf is the non-throwing form of GetFunctionRealm, used by jobs
// and the host API. A revoked proxy has no available realm there.
func realmOf(o *Object) *realm {
	if o != nil {
		if c := o.closure(); c != nil {
			return c.realm
		}
	}
	re, _ := functionRealm(o)
	return re
}

// functionRealm also reports revocation for operations that propagate
// the abrupt completion of GetFunctionRealm (§7.3.24).
func functionRealm(o *Object) (re *realm, revoked bool) {
	for depth := 0; o != nil && depth < 10000; depth++ {
		switch d := o.internal().(type) {
		case *closure:
			return d.realm, false
		case *nativeFunc:
			return d.realm, false
		case *boundFunc:
			o = d.target
			continue
		case *proxyData:
			if d.handler == nil {
				return nil, true
			}
			o = d.target
			continue
		}
		return nil, false
	}
	return nil, false
}

// RunJobs runs pending microtasks until the queue is empty. Exceptions
// thrown by jobs are returned (the remaining jobs keep running).
func (r *Runtime) RunJobs() (err error) {
	return r.runJobs(func(e error) {
		if r.errorReporter != nil {
			r.errorReporter(e)
		} else if err == nil {
			err = e
		}
	})
}

// runJobs drains the job queue, passing exceptions to report. An interrupt
// stops the loop and is returned.
func (r *Runtime) runJobs(report func(error)) (err error) {
	if r.inJobs {
		return nil
	}
	r.inJobs = true
	defer func() { r.inJobs = false }()
	r.runFinalizers()
	r.drainInbox()
	for r.HasPendingJobs() {
		if r.jobs.len() == 0 {
			r.drainInbox()
			continue
		}
		prev := r.realm
		e := r.try(func() {
			for r.jobs.len() > 0 {
				r.runJob(r.jobs.pop())
				r.realm, r.curReaction, r.curPromise = prev, nil, nil
			}
		})
		if e != nil {
			r.realm, r.curReaction, r.curPromise, r.jobArg[0] = prev, nil, nil, Undefined
			if _, ok := e.(*InterruptedError); ok {
				return e
			}
			report(e)
		}
	}
	if cap(r.jobs.buf) > 1024 {
		r.jobs = jobQueue{}
	}
	r.keptAlive = nil
	if len(r.frames) == 0 {
		r.wipeStacks()
	}
	return nil
}

// runJob runs j, in its realm.
func (r *Runtime) runJob(j job) {
	if j.realm != nil {
		if j.realm.jobsDisabled {
			return // the realm's document is gone (SetJobsEnabled)
		}
		r.realm = j.realm
	}
	switch j.kind {
	case jobFunc:
		(*(*func())(j.what))()
	case jobElement:
		(*combinator)(j.what).settled(r, int(j.index), j.arg, true)
	case jobFollow:
		r.follow((*Object)(j.what), j.arg.obj())
	case jobFollowed, jobFollowedRejected:
		r.curPromise = (*Object)(j.what)
		r.settlePromise(r.curPromise, j.arg, j.kind == jobFollowedRejected)
	default:
		r.promiseReactionJob((*promiseReaction)(j.what), j.kind, j.arg)
	}
}

// EndTask is for the end of a task without pending jobs: what the last calls
// worked with is not referred to any more.
func (r *Runtime) EndTask() {
	if len(r.frames) > 0 || len(r.framePool) < 2 {
		return
	}
	// (the first is not used if it was a script that called the others)
	if r.framePool[0].fnObj != nil || r.framePool[1].fnObj != nil {
		r.wipeStacks()
	}
}

// wipeStacks clears what the stacks, empty now, still refer to: what the
// last calls worked with may be all that keeps a document that is gone.
func (r *Runtime) wipeStacks() {
	const blocks = 4 // (most tasks use one)
	if len(r.nativeFrames) > blocks {
		r.nativeFrames = slices.Delete(r.nativeFrames, blocks, len(r.nativeFrames))
	}
	for _, b := range r.nativeFrames {
		clear(b)
	}
	if len(r.callPool) > 2*blocks {
		r.callPool = slices.Delete(r.callPool, 2*blocks, len(r.callPool))
	}
	for _, b := range r.callPool {
		clear(b)
	}
	// A single pointer move through a deep component tree can make
	// hundreds of nested calls. Keep the empty frames for the next
	// event, bounding both their count and their reusable buffers.
	if len(r.framePool) > 2048 {
		r.frames, r.framePool = nil, nil
	}
	clear(r.frames[:cap(r.frames)])
	r.jit.frame = nil // (the last one entered)
	r.optim.wipe()
	slots := 128 << 10 // at most 2 MiB of Values and cell pointers
	for _, fr := range r.framePool {
		n := cap(fr.buf) + cap(fr.cellBuf)
		if n > slots {
			*fr = frame{pooled: true}
			continue
		}
		slots -= n
		if fr.fnObj != nil {
			fr.fnObj, fr.clo, fr.code, fr.inst = nil, nil, nil, nil
			fr.this, fr.args = Undefined, nil
		}
	}
}

// HasPendingJobs reports whether microtasks are queued (including
// Atomics.waitAsync settlements posted from timers or other agents).
func (r *Runtime) HasPendingJobs() bool { return r.jobs.len() > 0 || r.inboxPending() }

// try runs fn, converting JavaScript exceptions and interrupts into errors.
func (r *Runtime) try(fn func()) (err error) {
	nframes := len(r.frames)
	defer func() {
		if rec := recover(); rec != nil {
			r.truncFrames(nframes)
			switch e := rec.(type) {
			case *Exception:
				err = e
			case *InterruptedError:
				err = e
			default:
				panic(wrapPanic(rec))
			}
		}
	}()
	fn()
	return nil
}

// tryCall runs fn and returns the thrown exception (nil when none).
// Interrupts are propagated.
func (r *Runtime) tryCall(fn func()) (exc *Exception) {
	nframes := len(r.frames)
	defer func() {
		if rec := recover(); rec != nil {
			if e, ok := rec.(*Exception); ok {
				r.truncFrames(nframes)
				exc = e
				return
			}
			panic(wrapPanic(rec))
		}
	}()
	fn()
	return nil
}

// ---------------------------------------------------------------------------
// misc helpers

func arg(args []Value, i int) Value {
	if i < len(args) {
		return args[i]
	}
	return Undefined
}

func ptrVal[T any](p *T) Value { return internalVal(unsafe.Pointer(p)) }

// GoPanic carries a Go panic raised inside the engine or a host function,
// together with the stack trace of the original panic.
type GoPanic struct {
	Value any
	Stack []byte
}

func (p *GoPanic) Error() string { return fmt.Sprintf("panic: %v\n%s", p.Value, p.Stack) }

func wrapPanic(rec any) any {
	switch rec.(type) {
	case *Exception, *InterruptedError, *GoPanic:
		return rec
	}
	return &GoPanic{Value: rec, Stack: debug.Stack()}
}

// globalThis returns the current realm's [[GlobalThisValue]].
func (r *Runtime) globalThis() Value {
	if r.thisValue != nil {
		return objVal(r.thisValue)
	}
	return objVal(r.global)
}

var (
	sharedSmallInts = func() (a [smallIntCache]*String) {
		for i := range a {
			a[i] = sharedString(uitoa(uint64(i)))
		}
		return
	}()
	sharedStrUndefined = sharedString("undefined")
	sharedStrNull      = sharedString("null")
	sharedStrTrue      = sharedString("true")
	sharedStrFalse     = sharedString("false")
	sharedStrObject    = sharedString("object")
	sharedStrBoolean   = sharedString("boolean")
	sharedStrNumber    = sharedString("number")
	sharedStrString    = sharedString("string")
	sharedStrSymbol    = sharedString("symbol")
	sharedStrBigint    = sharedString("bigint")
	sharedStrFunction  = sharedString("function")
)

// random returns a pseudo-random float64 in [0, 1) (xorshift64*).
func (r *Runtime) random() float64 {
	// Simultaneously created pages can share the same wall clock tick.
	// xorshift64* requires a nonzero seed.
	for r.randState == 0 {
		r.randState = rand.Uint64()
	}
	x := r.randState
	x ^= x >> 12
	x ^= x << 25
	x ^= x >> 27
	r.randState = x
	return float64((x*2685821657736338717)>>11) / (1 << 53)
}

// sharedName returns a process-wide immutable string for a builtin name.
func sharedName(name string) *String {
	a := gatoms.intern(name)
	if a.isIndex() {
		return sharedString(name)
	}
	return gatoms.entry(a).str
}
