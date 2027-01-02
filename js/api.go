package js

import (
	"errors"
	"math"
	"math/big"
	"slices"
	"strconv"
	"time"

	"github.com/adrianliechti/scout/js/parser"
)

// ---------------------------------------------------------------------------
// realms

// Realm is a global environment: a global object plus its own set of
// intrinsics (ECMA-262 §9.3). Realms of one Runtime share the job queue and
// atoms, and their objects can reference each other directly.
type Realm realm

func (re *Realm) in() *realm { return (*realm)(re) }

// Realm returns the main realm.
func (r *Runtime) Realm() *Realm { return (*Realm)(r.main) }

// CurrentRealm returns the realm of the running function (or the main realm
// when no JavaScript is running).
func (r *Runtime) CurrentRealm() *Realm { return (*Realm)(r.realm) }

// NewRealm creates a realm with fresh intrinsics and global object.
func (r *Runtime) NewRealm() *Realm { return (*Realm)(r.newRealm()) }

// Runtime returns the runtime owning the realm.
func (re *Realm) Runtime() *Runtime { return re.rt }

// Global returns the realm's global object.
func (re *Realm) Global() *Object { return re.global }

// SetGlobalThis sets the realm's [[GlobalThisValue]]: the this value of
// top-level scripts and of sloppy functions called without a receiver, and
// the value of the globalThis property (a WindowProxy in browsers). Other
// properties such as window or self are the host's.
func (re *Realm) SetGlobalThis(o *Object) {
	g := re.global
	if i := g.shape.find(atomGlobalThis); i >= 0 && g.shape.entries[i].flags&propAccessor == 0 {
		if v := g.slots[i]; v.IsObject() && (v.obj() == g || v.obj() == re.thisValue) {
			g.slots[i] = objVal(o)
		}
	}
	re.thisValue = o
}

// SetData attaches arbitrary embedder data to the realm (for example the
// browsing context); natives read it back with c.Realm().Data().
func (re *Realm) SetData(v any) { re.hostData = v }

// Data returns the value set with SetData.
func (re *Realm) Data() any { return re.hostData }

// enter runs fn as an embedder call into JavaScript in realm re (nil: the
// current realm). When the call is outermost (no JavaScript on the stack),
// a microtask checkpoint follows.
func (r *Runtime) enter(re *realm, fn func()) error {
	prev := r.realm
	if re != nil {
		r.realm = re
	}
	outer := len(r.frames) == 0 && !r.inJobs
	err := r.try(fn)
	r.realm = prev
	if outer && !r.noAutoJobs && r.jobs.len() > 0 {
		if _, ok := err.(*InterruptedError); !ok {
			if jerr := r.checkpoint(); jerr != nil && err == nil {
				if _, ok := jerr.(*InterruptedError); ok {
					err = jerr
				}
			}
		}
	}
	return err
}

// checkpoint performs a microtask checkpoint; job errors go to the error
// reporter. Only an interrupt is returned.
func (r *Runtime) checkpoint() error {
	return r.runJobs(func(err error) {
		if r.errorReporter != nil {
			r.errorReporter(err)
		}
	})
}

// RunScript runs a classic script in the realm and returns its completion
// value.
func (re *Realm) RunScript(name, src string) (v Value, err error) {
	r := re.rt
	var fc *funcCode
	r.inRealm(re.in(), func() { fc, err = r.compileScript(name, src, false) })
	if err != nil {
		return Undefined, notRun(err)
	}
	err = r.enter(re.in(), func() { v = r.runProgramCode(fc, r.globalThis()) })
	return v, err
}

// RunScriptAt is RunScript for a script that starts at line and col
// (1-based) of the resource named name, such as an inline script of a
// document: positions in stack traces count from the resource, unless a
// //# sourceURL= comment names the script.
func (re *Realm) RunScriptAt(name, src string, line, col int) (v Value, err error) {
	r := re.rt
	var fc *funcCode
	r.inRealm(re.in(), func() { fc, err = r.compileScriptAt(name, src, max(line-1, 0), max(col-1, 0), false) })
	if err != nil {
		return Undefined, notRun(err)
	}
	err = r.enter(re.in(), func() { v = r.runProgramCode(fc, r.globalThis()) })
	return v, err
}

// CompileHandler creates the function of an event handler content
// attribute, "function fnName(params) {\nbody\n}", whose body starts at
// line and col (1-based) of the resource named name (line 0: unknown). The
// properties of the scope objects, the innermost last, are in its scope.
func (re *Realm) CompileHandler(name, fnName, params, body string, line, col int, scope ...*Object) (v Value, err error) {
	r := re.rt
	pre, post := "(", ")"
	if len(scope) > 0 {
		pre, post = "(function(){", "})"
		for i := range scope {
			pre += "with(arguments[" + strconv.Itoa(i) + "])"
		}
		pre += "return "
	}
	si := &sourceInfo{file: name, src: pre + "function " + fnName + "(" + params + ") {\n" + body + "\n}" + post, handler: fnName}
	if line > 0 {
		si.lineOff, si.colOff, si.colLine = line-2, max(col-1, 0), 2
	}
	var fc *funcCode
	r.inRealm(re.in(), func() { fc, err = r.compileSource(si, false) })
	if err != nil {
		return Undefined, err
	}
	args := make([]Value, len(scope))
	for i, o := range scope {
		args[i] = o.Value()
	}
	err = r.enter(re.in(), func() {
		if v = r.runProgramCode(fc, r.globalThis()); len(scope) > 0 {
			v = r.call(v, Undefined, args...)
		}
	})
	return v, err
}

// RunBuiltin is RunScript for the embedder's own platform code: the
// functions it creates behave as built-ins (see CompileBuiltin).
func (re *Realm) RunBuiltin(name, src string) (v Value, err error) {
	r := re.rt
	var fc *funcCode
	r.inRealm(re.in(), func() { fc, err = r.compileBuiltin(name, src) })
	if err != nil {
		return Undefined, err
	}
	err = r.enter(re.in(), func() { v = r.runProgramCode(fc, r.globalThis()) })
	return v, err
}

// inRealm runs fn with re as the current realm (no checkpoint, no error
// handling: for code that cannot throw JavaScript exceptions).
func (r *Runtime) inRealm(re *realm, fn func()) {
	prev := r.realm
	r.realm = re
	defer func() { r.realm = prev }()
	fn()
}

// Run runs a compiled script in the realm.
func (re *Realm) Run(s *Script) (v Value, err error) {
	r := re.rt
	si, err := re.in().scriptInst(s)
	if err != nil {
		return Undefined, err
	}
	err = r.enter(re.in(), func() { v = r.runProgramInst(si.fc, si.ci, r.globalThis()) })
	return v, err
}

// RunModule parses, links and evaluates a module in the realm and returns
// its namespace object. Top-level await is awaited by running jobs.
func (re *Realm) RunModule(name, src string) (*Object, error) {
	r := re.rt
	prev := r.realm
	r.realm = re.in()
	ns, err := r.RunModule(name, src)
	r.realm = prev
	return ns.Object(), err
}

// RegisterModule defines a synthetic module in the realm's module map.
func (re *Realm) RegisterModule(name string, exports map[string]Value) {
	m := &moduleRecord{name: name, synthetic: map[string]*Cell{}, status: modEvaluated}
	for k, v := range exports {
		m.synthetic[k] = &Cell{v: v}
	}
	re.modules[name] = m
}

// NewObject creates an ordinary object inheriting from the realm's
// Object.prototype.
func (re *Realm) NewObject() *Object {
	return &Object{shape: re.rt.rootShape, proto: re.objectProto, flags: objExtensible}
}

// NewArray creates an array with the given elements.
func (re *Realm) NewArray(vals ...Value) *Object {
	a := make([]Value, len(vals))
	copy(a, vals)
	return re.NewArrayOf(a)
}

// NewArrayOf creates an array taking ownership of vals.
func (re *Realm) NewArrayOf(vals []Value) *Object {
	return new(arrayObject).init(re.rt.rootShape, re.arrayProto, vals)
}

// NewFunction creates a native function object.
func (re *Realm) NewFunction(name string, length int, fn Func) *Object {
	r := re.rt
	prev := r.realm
	r.realm = re.in()
	f := r.newHostFunc(name, length, fn)
	r.realm = prev
	return f
}

// NewError creates an error object (with a stack trace of the current
// JavaScript stack).
func (re *Realm) NewError(kind ErrorKind, msg string) *Object {
	r := re.rt
	prev := r.realm
	r.realm = re.in()
	o := r.newError(int(kind), msg)
	r.realm = prev
	return o
}

// NewSymbol creates a new unique symbol.
func (re *Realm) NewSymbol(desc string) Value {
	return symVal(re.rt.atoms.newSymbol(NewString(desc)))
}

// NewHiddenSymbol creates a symbol for the host's own properties, like
// V8's private symbols: properties keyed by it are found on an object and
// its prototype chain as usual, but no [[OwnPropertyKeys]] lists them
// (Reflect.ownKeys, Object.getOwnPropertySymbols) and a proxy reached by
// a lookup with it answers that it has no such property without calling
// its handler, so script can neither see the symbol nor learn that it was
// used.
func (re *Realm) NewHiddenSymbol(desc string) Value {
	s := re.rt.atoms.newSymbol(NewString(desc))
	s.hidden = true
	return symVal(s)
}

// NewPromise creates a pending promise and its resolving functions. Calling
// resolve or reject more than once has no effect. resolve follows thenables
// (the adoption runs as a job).
func (re *Realm) NewPromise() (p *Object, resolve, reject func(Value)) {
	r := re.rt
	prev := r.realm
	r.realm = re.in()
	cap := r.newNativeCapability()
	r.realm = prev
	resolve = func(v Value) {
		r.enter(re.in(), func() { cap.doResolve(r, v) })
	}
	reject = func(v Value) {
		r.enter(re.in(), func() { cap.doReject(r, v) })
	}
	return cap.native, resolve, reject
}

// NewDate creates a Date with time value t (milliseconds since the epoch;
// NaN: an invalid date).
func (re *Realm) NewDate(t float64) *Object {
	if !re.lazyDone[lazyDate] {
		re.rt.realizeLazy(re.in(), lazyDate)
	}
	return newExtObject(Object{shape: re.rt.rootShape, proto: re.dateProto, class: classDate, flags: objExtensible}, objExt{internal: Number(timeClip(t))})
}

// NewArrayBuffer creates an ArrayBuffer backed by data (no copy).
func (re *Realm) NewArrayBuffer(data []byte) *Object {
	if !re.lazyDone[lazyTyped] {
		re.rt.realizeLazy(re.in(), lazyTyped)
	}
	o := &Object{shape: re.rt.rootShape, proto: re.arrayBufferProto, class: classArrayBuffer, flags: objExtensible}
	o.extend().internal = &arrayBuffer{data: data}
	return o
}

// NewSharedArrayBuffer creates a SharedArrayBuffer over data (no copy).
// Passing the Bytes of a SharedArrayBuffer of another runtime shares the
// memory between them (postMessage to a worker); Atomics then synchronize
// across goroutines.
func (re *Realm) NewSharedArrayBuffer(data []byte) *Object {
	if !re.lazyDone[lazyTyped] {
		re.rt.realizeLazy(re.in(), lazyTyped)
	}
	o := &Object{shape: re.rt.rootShape, proto: re.sharedArrayBufferProto, class: classSharedArrayBuffer, flags: objExtensible}
	o.extend().internal = &arrayBuffer{data: data, shared: true}
	return o
}

// NewUint8Array creates a Uint8Array over a new ArrayBuffer backed by data
// (no copy).
func (re *Realm) NewUint8Array(data []byte) *Object { return re.newTypedArray(taUint8, data) }

// NewTypedArray creates a typed array of the kind a constructor name says
// ("Float32Array"), over a new ArrayBuffer backed by data (no copy). It
// returns nil for other names.
func (re *Realm) NewTypedArray(name string, data []byte) *Object {
	k := slices.Index(taNames[:], name)
	if k < 0 {
		return nil
	}
	return re.newTypedArray(taKind(k), data)
}

func (re *Realm) newTypedArray(k taKind, data []byte) *Object {
	r := re.rt
	prev := r.realm
	r.realm = re.in()
	defer func() { r.realm = prev }()
	r.need(lazyTyped)
	buf := re.NewArrayBuffer(data)
	return r.newTypedArrayObject(k, r.typedArrayProtos[k], buf, 0, len(data)/taSizes[k], false)
}

// Constructor returns the constructor of a host class in this realm.
func (re *Realm) Constructor(cls *Class) *Object { return re.classRealm(cls).ctor }

// Prototype returns the prototype object of a host class in this realm.
func (re *Realm) Prototype(cls *Class) *Object { return re.classRealm(cls).proto }

func (re *Realm) classRealm(cls *Class) *classRealm {
	if cr := re.classes[cls]; cr != nil {
		return cr
	}
	r := re.rt
	prev := r.realm
	r.realm = re.in()
	defer func() { r.realm = prev }()
	return r.classRealm(cls)
}

// Install defines the constructors of the given classes as global
// properties (writable, configurable, not enumerable).
func (re *Realm) Install(classes ...*Class) {
	r := re.rt
	for _, cls := range classes {
		cr := re.classRealm(cls)
		r.setOwn(re.global, r.atoms.internGo(cls.spec.Name), objVal(cr.ctor), propHidden)
	}
}

// NewInstance creates an instance of a host class with the given host slot.
func (re *Realm) NewInstance(cls *Class, host any) *Object {
	return re.rt.newHostObject(cls, re.classRealm(cls).proto, host)
}

// SetGlobalClass turns the realm's global object into an instance of cls
// (for example Window) with the given host slot.
func (re *Realm) SetGlobalClass(cls *Class, host any) {
	g := re.global
	g.proto = re.classRealm(cls).proto
	g.extend().hclass = cls
	g.extend().internal = host
	g.class = classHost
	if cls.exotic != nil {
		g.extend().exotic = cls.exotic
		g.flags |= objExotic
		if !g.shape.dict { // (see exoticRoot)
			g.shape = g.shape.cloneDict()
		}
	}
	re.rt.protoEpoch++
}

// ---------------------------------------------------------------------------
// runtime-level API

// Global returns the main realm's global object.
func (r *Runtime) Global() *Object { return r.main.global }

// Atom interns a property name. Atoms are valid for the lifetime of the
// runtime and shared by its realms.
func (r *Runtime) Atom(name string) Atom { return r.atoms.internGo(name) }

// AtomString returns the name of an atom (symbol atoms return their
// description).
func (r *Runtime) AtomString(a Atom) string { return r.atoms.goString(a) }

// SymbolAtom returns the atom of a symbol value (0 if v is not a symbol).
func (r *Runtime) SymbolAtom(v Value) Atom {
	if !v.IsSymbol() {
		return 0
	}
	return v.sym().atom
}

// Well-known symbols as atoms (valid in every runtime).
const (
	SymbolAsyncIterator      Atom = symAsyncIterator
	SymbolHasInstance        Atom = symHasInstance
	SymbolIsConcatSpreadable Atom = symIsConcatSpreadable
	SymbolIterator           Atom = symIterator
	SymbolMatch              Atom = symMatch
	SymbolMatchAll           Atom = symMatchAll
	SymbolReplace            Atom = symReplace
	SymbolSearch             Atom = symSearch
	SymbolSpecies            Atom = symSpecies
	SymbolSplit              Atom = symSplit
	SymbolToPrimitive        Atom = symToPrimitive
	SymbolToStringTag        Atom = symToStringTag
	SymbolUnscopables        Atom = symUnscopables
	SymbolDispose            Atom = symDispose
	SymbolAsyncDispose       Atom = symAsyncDispose
)

// EnqueueJob queues a microtask implemented in Go that runs in the realm
// (CurrentRealm() during fn). A returned error is reported like an
// exception thrown by a job.
func (re *Realm) EnqueueJob(fn func() error) {
	r := re.rt
	r.enqueueJobIn(re.in(), func() {
		if re.callbacksDisabled {
			return
		}
		if err := fn(); err != nil {
			r.throwGoError(err)
		}
	})
}

// EnqueueJob adds a microtask implemented in Go, running in the current
// realm. A returned error is reported like an exception thrown by a job.
func (r *Runtime) EnqueueJob(fn func() error) {
	r.enqueueJob(func() {
		if err := fn(); err != nil {
			r.throwGoError(err)
		}
	})
}

// SetAutoRunJobs controls the automatic microtask checkpoint performed when
// the outermost call from Go into JavaScript returns (default on).
func (r *Runtime) SetAutoRunJobs(on bool) { r.noAutoJobs = !on }

// SetErrorReporter installs the callback receiving exceptions thrown by jobs
// (microtasks). Without one, RunJobs returns the first such error and
// automatic checkpoints drop them.
func (r *Runtime) SetErrorReporter(fn func(err error)) { r.errorReporter = fn }

// RejectionOp is the operation reported to a promise rejection tracker
// (HTML HostPromiseRejectionTracker).
type RejectionOp int

const (
	// RejectionReject: a promise was rejected without a handler.
	RejectionReject RejectionOp = rejectionReject
	// RejectionHandle: a handler was added to a rejected promise.
	RejectionHandle RejectionOp = rejectionHandle
)

// SetPromiseRejectionTracker installs the HostPromiseRejectionTracker hook.
func (r *Runtime) SetPromiseRejectionTracker(fn func(p *Object, op RejectionOp)) {
	if fn == nil {
		r.rejectionTracker = nil
		return
	}
	r.rejectionTracker = func(p *Object, op int) { fn(p, RejectionOp(op)) }
}

// SetImportMeta installs a hook that populates import.meta for a module
// (the engine pre-sets "url" to the module name).
func (r *Runtime) SetImportMeta(fn func(module string, meta *Object)) {
	if fn == nil {
		r.importMeta = nil
		return
	}
	r.importMeta = func(m *moduleRecord, meta *Object) { fn(m.name, meta) }
}

// SetCodeGeneration installs the HostEnsureCanCompileStrings hook: it is
// asked before eval or a Function constructor of realm re compiles src, and
// an error it returns is thrown instead.
func (r *Runtime) SetCodeGeneration(fn func(re *Realm, src string) error) { r.codeGeneration = fn }

// ErrTimeout is the interrupt value used by SetDeadline.
var ErrTimeout = errors.New("js: execution deadline exceeded")

// SetDeadline interrupts running JavaScript at time t with ErrTimeout. A
// zero time cancels the deadline.
func (r *Runtime) SetDeadline(t time.Time) {
	r.deadlineMu.Lock()
	defer r.deadlineMu.Unlock()
	if r.deadline != nil {
		r.deadline.Stop()
		r.deadline = nil
	}
	if t.IsZero() {
		return
	}
	r.deadline = time.AfterFunc(time.Until(t), func() { r.Interrupt(ErrTimeout) })
}

// ToString converts v with ToString.
func (r *Runtime) ToString(v Value) (s string, err error) {
	if v.IsString() {
		return v.str().String(), nil
	}
	err = r.enter(nil, func() { s = r.toString(v).String() })
	return
}

// ToNumber converts v with ToNumber.
func (r *Runtime) ToNumber(v Value) (f float64, err error) {
	if v.IsNumber() {
		return v.num(), nil
	}
	err = r.enter(nil, func() { f = r.toNumber(v) })
	return
}

// ToBigInt64 converts v with ToBigInt64 (ECMA-262 §7.1.15).
func (r *Runtime) ToBigInt64(v Value) (n int64, err error) {
	if v.IsBigInt() {
		return bigToInt64(v.big()), nil
	}
	err = r.enter(nil, func() { n = bigToInt64(r.toBigInt(v)) })
	return
}

// bigToInt64 is b modulo 2^64, as a signed number.
func bigToInt64(b *big.Int) int64 {
	if b.IsInt64() {
		return b.Int64()
	}
	m := new(big.Int).And(b, new(big.Int).SetUint64(math.MaxUint64))
	return int64(m.Uint64())
}

// BigInt64 is the BigInt of n.
func BigInt64(n int64) Value { return bigVal(big.NewInt(n)) }

// ToObject converts v with ToObject.
func (r *Runtime) ToObject(v Value) (o *Object, err error) {
	if v.IsObject() {
		return v.obj(), nil
	}
	err = r.enter(nil, func() { o = r.toObject(v) })
	return
}

// ToPropertyKey converts v to a property key atom.
func (r *Runtime) ToPropertyKey(v Value) (a Atom, err error) {
	err = r.enter(nil, func() { a = r.toPropertyKey(v) })
	return
}

// Call calls a function value.
func (r *Runtime) Call(fn Value, this Value, args ...Value) (Value, error) {
	if !fn.isCallable() {
		return Undefined, &Exception{r: r, val: objVal(r.newError(errType, "not a function"))}
	}
	return fn.obj().Call(this, args...)
}

// ---------------------------------------------------------------------------
// compiled scripts

// Script is a compiled classic script. Its bytecode is immutable and shared
// by every runtime and realm that runs it (names it uses are interned in
// the process-global atom table, so compile only code that is reused, such
// as the host's own polyfills).
type Script struct {
	name string
	fc   *funcCode
	// names are the global atoms the code uses beyond the predefined ones
	names []Atom
}

// Compile parses and compiles a classic script.
func Compile(name, src string) (s *Script, err error) {
	return compileShared(name, src, false)
}

// ShareNames makes the identifiers of src, and its string literals that may
// be the names of properties, the same for all runtimes made from now on, as
// compiling it does. An embedder that compiles a script on
// first use calls it early: a runtime that met the names before the script
// was compiled would have to compile it again for itself.
func ShareNames(src string) {
	ident := func(c byte) bool {
		return c|0x20 >= 'a' && c|0x20 <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '$'
	}
	seen := map[string]bool{}
	for i := 0; i < len(src); {
		if q := src[i]; q == '\'' || q == '"' {
			// a literal without escapes, on one line and with no blanks (an
			// apostrophe in a comment may look like the start of one)
			j := i + 1
			for j < len(src) && j-i <= 40 && src[j] > ' ' && src[j] < 0x7f && src[j] != q && src[j] != '\\' {
				j++
			}
			if j < len(src) && src[j] == q {
				if name := src[i+1 : j]; name != "" && !seen[name] {
					seen[name] = true
					gatoms.intern(name)
				}
				i = j + 1
				continue
			}
		}
		if !ident(src[i]) {
			i++
			continue
		}
		j := i + 1
		for j < len(src) && ident(src[j]) {
			j++
		}
		if name := src[i:j]; name[0] > '9' && !seen[name] {
			seen[name] = true
			gatoms.intern(name)
		}
		i = j
	}
}

// CompileBuiltin compiles a classic script that implements part of the
// platform, such as a Web API written in JavaScript. Its functions behave
// like the engine's own: Function.prototype.toString gives
// "function name() { [native code] }" instead of their source, and their
// frames are left out of stack traces, as embedder frames are.
func CompileBuiltin(name, src string) (s *Script, err error) {
	return compileShared(name, src, true)
}

func compileShared(name, src string, builtin bool) (s *Script, err error) {
	prog, err := parser.Parse(src, parser.Options{File: name})
	if err != nil {
		return nil, err
	}
	c := newCompiler(nil, prog, &sourceInfo{file: name, src: src, builtin: builtin, sourceURL: prog.SourceURL})
	fc, err := c.compileProgram(progScript, nil)
	if err != nil {
		if ce, ok := err.(*parser.SyntaxError); ok {
			return nil, ce
		}
		return nil, err
	}
	markShared(c, fc)
	s = &Script{name: name, fc: fc}
	for a := range c.gnames {
		s.names = append(s.names, a)
	}
	return s, nil
}

// Snapshot returns a copy of o, a builtin function or namespace, that keeps
// the properties o has now whatever scripts do to o later.
func (o *Object) Snapshot() *Object {
	x := objExt{internal: o.internal()}
	if o.ext != nil {
		x.exotic, x.hclass, x.side = o.ext.exotic, o.ext.hclass, o.ext.side
	}
	var c *Object
	if o.class == classArray || o.class == classArguments {
		a := &arrayObject{arr: slices.Clone(o.elements())}
		c = &a.Object
	} else {
		c = new(Object)
	}
	*c = *o
	c.ext, c.sharedExt = &x, false
	c.flags &^= objClosure | objNative // (c is without the data that follows o)
	if c.class == classPromise {
		c.class = classObject
	}
	c.slots = slices.Clone(o.slots)
	if c.shape.dict {
		c.shape = c.shape.cloneDict()
	}
	return c
}

// IsLazy reports whether o's own property name is one that a LazyGroup or
// the engine has yet to build.
func (o *Object) IsLazy(name string) bool {
	i := o.shape.find(o.shape.rt.atoms.internGo(name))
	if i < 0 {
		return false
	}
	switch v := o.slots[i]; v.Kind() {
	case kindLazy:
		return true
	case kindAccessor:
		_, ok := v.rawAccessor().lazy.(*LazyGroup)
		return ok
	}
	return false
}

// Globals returns the names of the global variables the script reads.
func (s *Script) Globals() []string {
	seen := map[Atom]bool{}
	var names []string
	var walk func(fc *funcCode)
	walk = func(fc *funcCode) {
		for _, in := range fc.code {
			if a := Atom(in.a); (in.op == OpGetGlobal || in.op == OpGetGlobalTypeof) && !seen[a] {
				seen[a] = true
				names = append(names, gatoms.entry(a).str.String())
			}
		}
		for _, f := range fc.funcs {
			walk(f)
		}
	}
	walk(s.fc)
	slices.Sort(names)
	return names
}

// Name returns the script name.
func (s *Script) Name() string { return s.name }

// scriptInstance is a realm's instance of a compiled script.
type scriptInstance struct {
	fc *funcCode
	ci *codeInst
}

// scriptInst returns the realm's instance of s: what it caches refers to
// objects of the realm. A runtime that created a local atom for a
// name before Compile made the name global cannot run the shared bytecode
// (its objects are keyed by the local atom): it gets its own compilation of
// the source.
func (re *realm) scriptInst(s *Script) (*scriptInstance, error) {
	if si := re.scripts[s]; si != nil {
		return si, nil
	}
	r := re.rt
	fc := r.recompiled[s]
	if fc == nil {
		fc = s.fc
		for _, a := range s.names {
			if la, ok := r.atoms.m[gatoms.entry(a).key()]; ok && la != a {
				compile := r.compileBuiltin
				if !s.fc.source.builtin {
					compile = func(name, src string) (*funcCode, error) { return r.compileScript(name, src, false) }
				}
				var err error
				if fc, err = compile(s.name, s.fc.source.src); err != nil {
					return nil, err
				}
				if s.fc.source.builtin {
					if r.recompiled == nil {
						r.recompiled = map[*Script]*funcCode{}
					}
					r.recompiled[s] = fc
				}
				break
			}
		}
	}
	si := &scriptInstance{fc: fc, ci: newCodeInst(fc)}
	if re.scripts == nil {
		re.scripts = map[*Script]*scriptInstance{}
	}
	re.scripts[s] = si
	return si, nil
}

// RunCompiled runs a compiled script in the main realm.
func (r *Runtime) RunCompiled(s *Script) (Value, error) { return r.Realm().Run(s) }

// ---------------------------------------------------------------------------
// values

// Str returns a string value (alias of StringValue). ASCII strings are not
// copied.
func Str(s string) Value { return strVal(NewString(s)) }

// AsString returns the Go string (UTF-8; lone surrogates become U+FFFD) when
// v is a string.
func (v Value) AsString() (string, bool) {
	if !v.IsString() {
		return "", false
	}
	return v.str().String(), true
}

// WTF8 returns the string, losslessly (lone surrogates included), as WTF-8
// when v is a string; StringValue turns it back.
func (v Value) WTF8() (string, bool) {
	if !v.IsString() {
		return "", false
	}
	return v.str().WTF8(), true
}

// Truthy implements ToBoolean.
func (v Value) Truthy() bool { return toBoolean(v) }

// IsCallable reports whether v is a function.
func (v Value) IsCallable() bool { return v.isCallable() }

// StrictEquals implements ===.
func (v Value) StrictEquals(w Value) bool { return strictEquals(v, w) }

// SameValue implements Object.is.
func (v Value) SameValue(w Value) bool { return sameValue(v, w) }

// Int returns the number payload truncated to an int64 (0 for NaN and
// non-numbers, saturating at the int64 range).
func (v Value) Int() int64 {
	if !v.IsNumber() || v.num() != v.num() {
		return 0
	}
	if v.num() >= math.MaxInt64 {
		return math.MaxInt64
	}
	if v.num() <= math.MinInt64 {
		return math.MinInt64
	}
	return int64(v.num())
}

// WellFormed reports whether v is not a string, or a string without lone
// surrogates (which String turns into U+FFFD).
func (v Value) WellFormed() bool {
	return !v.IsString() || wellFormedU16(v.str().U16())
}

// wellFormedU16 reports whether u has no lone surrogates.
func wellFormedU16(u []uint16) bool {
	for i := 0; i < len(u); i++ {
		c := u[i]
		if c >= 0xd800 && c <= 0xdbff {
			if i+1 < len(u) && u[i+1] >= 0xdc00 && u[i+1] <= 0xdfff {
				i++
				continue
			}
			return false
		}
		if c >= 0xdc00 && c <= 0xdfff {
			return false
		}
	}
	return true
}

// String returns a printable form of v without running user code: strings
// are returned verbatim, other primitives as by ToString, objects as
// "[object Class]".
func (v Value) String() string {
	switch v.Kind() {
	case KindUndefined:
		return "undefined"
	case KindNull:
		return "null"
	case KindBool:
		if v.n == kindTrue {
			return "true"
		}
		return "false"
	case KindNumber:
		return numberToGoString(v.num())
	case KindString:
		return v.str().String()
	case KindSymbol:
		if d := v.sym().desc; d != nil {
			return "Symbol(" + d.String() + ")"
		}
		return "Symbol()"
	case KindBigInt:
		return v.big().String()
	case KindObject:
		return "[object " + v.obj().ClassName() + "]"
	}
	return ""
}

// Export converts a primitive to the corresponding Go value: nil
// (undefined/null), bool, float64, string, *big.Int, *Object.
func (v Value) Export() any {
	switch v.Kind() {
	case KindBool:
		return v.n == kindTrue
	case KindNumber:
		return v.num()
	case KindString:
		return v.str().String()
	case KindBigInt:
		return v.big()
	case KindObject:
		return v.obj()
	case KindSymbol:
		return v.sym()
	}
	return nil
}

// ToValue converts common Go values: nil, Value, *Object, bool, string,
// integers, floats, Func, []Value. Other types yield undefined.
func ToValue(x any) Value {
	switch v := x.(type) {
	case nil:
		return Null
	case Value:
		return v
	case *Object:
		return ObjectValue(v)
	case bool:
		return Bool(v)
	case string:
		return Str(v)
	case int:
		return Number(float64(v))
	case int8:
		return Number(float64(v))
	case int16:
		return Number(float64(v))
	case int32:
		return Number(float64(v))
	case int64:
		return Number(float64(v))
	case uint:
		return Number(float64(v))
	case uint8:
		return Number(float64(v))
	case uint16:
		return Number(float64(v))
	case uint32:
		return Number(float64(v))
	case uint64:
		return Number(float64(v))
	case float32:
		return Number(float64(v))
	case float64:
		return Number(v)
	}
	return Undefined
}
