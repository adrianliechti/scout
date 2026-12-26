package js

import (
	"slices"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/js/parser"
)

// closure is the internal data of a bytecode function object.
type closure struct {
	realm     *realm
	code      *funcCode
	inst      *codeInst
	cells     []*Cell
	home      *Object // [[HomeObject]]
	fieldInit *Object // class constructors: instance field initializer
}

// nativeFn is the signature of builtin / host functions.
type nativeFn func(r *Runtime, this Value, args []Value) Value

// nativeCtor implements [[Construct]] for builtin constructors.
type nativeCtor func(r *Runtime, args []Value, newTarget *Object) Value

// nativeFunc is the internal data of a native function object.
type nativeFunc struct {
	fn    nativeFn
	name  string
	realm *realm
	// host functions (embedding API)
	host Func     // [[Call]]
	fast FastFunc // what is tried before host (SetFast)
	// machine is what compiled code calls instead (SetMachineCode)
	machine *machineFunc
	*nativeRare
	// frame says whether V8 shows the builtin's frame in stack traces
	frame nativeFrame
	intr  intrinsic // which one the compiler knows it as
	// direct says that a call from compiled code is one of fn, and that there
	// is nothing to learn from it (callDirect). It is not set with machine.
	direct bool
}

// nativeRare is what few builtins have. The others share noRare.
type nativeRare struct {
	ctor  nativeCtor
	hctor Func      // [[Construct]] of a host function
	hcls  *Class    // class constructed by hctor
	comb  *combElem // a Promise.all element function
	step  stepFn    // the next method of a builtin iterator (iterStep)
}

var noRare nativeRare

// rare returns the nativeRare of nf, to set something of it.
func (nf *nativeFunc) rare() *nativeRare {
	if nf.nativeRare == &noRare {
		nf.nativeRare = &nativeRare{}
	}
	return nf.nativeRare
}

// nativeFrame says when a builtin's frame appears in stack traces.
type nativeFrame uint8

const (
	frameShown       nativeFrame = iota
	frameHidden                  // a trampoline: call, apply, Reflect.apply
	frameUnderNative             // hidden when a builtin calls it (RegExp's @@replace from String's replace)
)

// hideFrame sets when the frame of builtin f shows in stack traces.
func hideFrame(f *Object, how nativeFrame) *Object {
	if nf, ok := f.internal().(*nativeFunc); ok {
		nf.frame = how
	}
	return f
}

// boundFunc is the internal data of a bound function exotic object (§10.4.1).
type boundFunc struct {
	target *Object
	this   Value
	args   []Value
}

func isConstructorCode(fc *funcCode) bool {
	return fc.kind == parser.FuncNormal && !fc.isArrow && !fc.isAsync && !fc.isGen
}

// newClosure creates a function object for compiled code (§10.2.3
// OrdinaryFunctionCreate + MakeConstructor where applicable).
func (r *Runtime) newClosure(fc *funcCode, inst *codeInst, cells []*Cell) *Object {
	co := &closureObject{}
	co.closure.cells = cells
	return r.initClosure(co, fc, inst)
}

// newClosureObject allocates a function object with room for n cells, in
// one piece for up to 8.
func newClosureObject(n int) *closureObject {
	switch {
	case n == 0:
		return &closureObject{}
	case n == 1:
		p := &closure1{}
		p.closure.cells = p.buf[:]
		return &p.closureObject
	case n == 2:
		p := &closure2{}
		p.closure.cells = p.buf[:]
		return &p.closureObject
	case n <= 4:
		p := &closure4{}
		p.closure.cells = p.buf[:n:n]
		return &p.closureObject
	case n <= 6:
		p := &closure6{}
		p.closure.cells = p.buf[:n:n]
		return &p.closureObject
	case n <= 8:
		p := &closure8{}
		p.closure.cells = p.buf[:n:n]
		return &p.closureObject
	}
	co := &closureObject{}
	co.closure.cells = make([]*Cell, n)
	return co
}

type (
	closure1 struct {
		closureObject
		buf [1]*Cell
	}
	closure2 struct {
		closureObject
		buf [2]*Cell
	}
	closure4 struct {
		closureObject
		buf [4]*Cell
	}
	closure6 struct {
		closureObject
		buf [6]*Cell
	}
	closure8 struct {
		closureObject
		buf [8]*Cell
	}
)

// initClosure makes co, which has its cells, a function of fc.
func (r *Runtime) initClosure(co *closureObject, fc *funcCode, inst *codeInst) *Object {
	proto := r.functionProto
	switch {
	case fc.isGen && fc.isAsync:
		proto = r.asyncGeneratorFunctionProto
	case fc.isGen:
		proto = r.generatorFunctionProto
	case fc.isAsync:
		proto = r.asyncFunctionProto
	}
	if inst.fnSlots == nil {
		// The prototype object is created on first access (see lazy.go).
		inst.fnSlots = []Value{Number(float64(fc.length)), strVal(r.codeName(fc)), lazyVal(lazyFuncProto, nil)}
	}
	co.closure.code, co.closure.inst, co.closure.realm = fc, inst, r.realm
	o := &co.Object
	*o = Object{proto: proto, class: classFunction, flags: objExtensible | objCallable | objClosure | objSharedSlots}
	if isConstructorCode(fc) {
		o.flags |= objConstructor
		o.shape = r.fnShapeShared()
		o.slots = inst.fnSlots[:3:3]
	} else if fc.isGen {
		gp := r.generatorProto
		if fc.isAsync {
			gp = r.asyncGeneratorProto
		}
		o.shape = r.fnShapeProto()
		o.slots = []Value{inst.fnSlots[0], inst.fnSlots[1], objVal(r.newObjectProto(gp, classObject))}
		o.flags &^= objSharedSlots
	} else {
		o.shape = r.fnShape()
		o.slots = inst.fnSlots[:2:2]
	}
	return o
}

// closureObject packs a bytecode function object with its closure record.
type closureObject struct {
	Object
	closure closure
}

// own gives o slots of its own before one of them changes: the functions
// made of the same code begin with the same.
func (o *Object) own() {
	if o.flags&objSharedSlots == 0 {
		return
	}
	o.flags &^= objSharedSlots
	o.slots = slices.Clone(o.slots)
	if r := o.shape.rt; o.shape == r.fnShape3Shared {
		o.shape = r.fnShapeProto()
	}
}

// fnShape is the shape {length, name} of function objects.
func (r *Runtime) fnShape() *Shape {
	if r.fnShape2 == nil {
		r.fnShape2 = r.rootShape.withProp(atomLength, propConfigurable).withProp(atomName, propConfigurable)
	}
	return r.fnShape2
}

// fnShapeProto is the shape {length, name, prototype} of constructors.
func (r *Runtime) fnShapeProto() *Shape {
	if r.fnShape3 == nil {
		r.fnShape3 = r.fnShape().withProp(atomPrototype, propWritable)
	}
	return r.fnShape3
}

// fnShapeShared is fnShapeProto for functions with shared slots. They have
// another one so that no inline cache for assignments knows it.
func (r *Runtime) fnShapeShared() *Shape {
	if r.fnShape3Shared == nil {
		s := r.fnShapeProto()
		r.fnShape3Shared = &Shape{rt: r, entries: slices.Clone(s.entries)}
	}
	return r.fnShape3Shared
}

func (r *Runtime) codeName(fc *funcCode) *String {
	if fc.nameStr == nil {
		fc.nameStr = NewString(fc.name)
	}
	return fc.nameStr
}

// newNativeFunc creates a builtin function object.
func (r *Runtime) newNativeFunc(name string, length int, fn nativeFn) *Object {
	no := &nativeSlots{}
	no.fn = nativeFunc{fn: fn, name: name, realm: r.realm, nativeRare: &noRare, direct: fn != nil}
	no.slotBuf[0] = Number(float64(length))
	no.slotBuf[1] = strVal(sharedName(name))
	o := &no.Object
	*o = Object{shape: r.fnShape(), slots: no.slotBuf[:2:2], proto: r.functionProto, class: classFunction,
		flags: objExtensible | objCallable | objNative}
	return o
}

// nativeObject packs a builtin function object with its data.
type nativeObject struct {
	Object
	fn nativeFunc
}

// nativeSlots is a nativeObject with the slots of length and name.
type nativeSlots struct {
	nativeObject
	slotBuf [2]Value
}

// newNativeCtor creates a builtin constructor with a prototype object.
func (r *Runtime) newNativeCtor(name string, length int, fn nativeFn, ctor nativeCtor, proto *Object) *Object {
	o := r.newNativeFunc(name, length, fn)
	o.flags |= objConstructor
	o.native().rare().ctor = ctor
	if proto != nil {
		r.addProp(o, atomPrototype, objVal(proto), 0)
		r.setOwn(proto, atomConstructor, objVal(o), propHidden)
	}
	return o
}

// defineFunc adds a builtin method to obj.
func (r *Runtime) defineFunc(obj *Object, name string, length int, fn nativeFn) *Object {
	f := r.newNativeFunc(name, length, fn)
	r.setOwn(obj, r.atoms.internGo(name), objVal(f), propHidden)
	return f
}

// defineFuncSym adds a builtin method keyed by a symbol.
func (r *Runtime) defineFuncSym(obj *Object, sym Atom, name string, length int, fn nativeFn) *Object {
	f := r.newNativeFunc(name, length, fn)
	r.setOwn(obj, sym, objVal(f), propHidden)
	return f
}

// defineGetter adds a builtin accessor property.
func (r *Runtime) defineGetter(obj *Object, key Atom, name string, get nativeFn, set nativeFn) {
	var g, s *Object
	if get != nil {
		g = r.newNativeFunc("get "+name, 0, get)
	}
	if set != nil {
		s = r.newNativeFunc("set "+name, 1, set)
	}
	r.setOwnAccessor(obj, key, g, s, propConfigurable)
}

// defineValue adds a non-enumerable data property.
func (r *Runtime) defineValue(obj *Object, name string, v Value) {
	r.setOwn(obj, r.atoms.internGo(name), v, propHidden)
}

// setFunctionName implements §10.2.9 SetFunctionName.
func (r *Runtime) setFunctionName(fn *Object, key Atom, prefix string) {
	var name *String
	if s := r.atoms.symbol(key); s != nil {
		if s.desc == nil {
			name = emptyString
		} else {
			name = concatStrings(concatStrings(asciiString("["), s.desc), asciiString("]"))
		}
	} else {
		name = r.atoms.toString(key)
	}
	if prefix != "" {
		name = concatStrings(asciiString(prefix+" "), name)
	}
	r.setOwn(fn, atomName, strVal(name), propConfigurable)
}

// setFunctionNameIfAnon names an anonymous function/class value (computed
// keys in literals and fields).
func (r *Runtime) setFunctionNameIfAnon(fn *Object, key Atom) {
	if fn.flags&objCallable == 0 {
		return
	}
	i := fn.shape.find(atomName)
	if i >= 0 {
		v := fn.slots[i]
		if !v.IsString() || v.str().Len() != 0 {
			return
		}
		if fn.shape.entries[i].flags&propAccessor != 0 {
			return
		}
	}
	r.setFunctionName(fn, key, "")
}

// ---------------------------------------------------------------------------
// Function.prototype

func (r *Runtime) initFunction() {
	fp := r.functionProto
	r.addProp(fp, atomLength, Number(0), propConfigurable)
	r.addProp(fp, atomName, StringValue(""), propConfigurable)
	intrinsicFunc(hideFrame(r.defineFunc(fp, "call", 1, func(r *Runtime, this Value, args []Value) Value {
		if !this.isCallable() {
			panic(r.newTypeError("not a function"))
		}
		var rest []Value
		if len(args) > 1 {
			rest = args[1:]
		}
		return r.callObj(this.obj(), arg(args, 0), rest)
	}), frameHidden), intrCall)
	intrinsicFunc(hideFrame(r.defineFunc(fp, "apply", 2, func(r *Runtime, this Value, args []Value) Value {
		if !this.isCallable() {
			panic(r.newTypeError("not a function"))
		}
		a := arg(args, 1)
		if a.IsNullish() {
			return r.callObj(this.obj(), arg(args, 0), nil)
		}
		return r.callObj(this.obj(), arg(args, 0), r.createListFromArrayLike(a))
	}), frameHidden), intrApply)
	r.defineFunc(fp, "bind", 1, func(r *Runtime, this Value, args []Value) Value {
		if !this.isCallable() {
			panic(r.newTypeError("bind: not a function"))
		}
		target := this.obj()
		var bargs []Value
		if len(args) > 1 {
			bargs = append([]Value(nil), args[1:]...)
		}
		return objVal(r.boundFunctionCreate(target, arg(args, 0), bargs))
	})
	r.defineFunc(fp, "toString", 0, func(r *Runtime, this Value, args []Value) Value {
		if !this.isCallable() {
			panic(r.newTypeError("Function.prototype.toString requires that 'this' be a Function"))
		}
		return StringValue(r.functionToString(this.obj()))
	})
	f := r.newNativeFunc("[Symbol.hasInstance]", 1, func(r *Runtime, this Value, args []Value) Value {
		return Bool(r.ordinaryHasInstance(this, arg(args, 0)))
	})
	r.setOwn(fp, symHasInstance, objVal(f), 0)
	r.hasInstance = f
	// %ThrowTypeError%
	throwRestricted := func(r *Runtime, this Value, args []Value) Value {
		panic(r.newTypeError("'caller', 'callee', and 'arguments' properties may not be accessed on strict mode functions or the arguments objects for calls to them"))
	}
	tte := r.newNativeFunc("", 0, throwRestricted)
	r.preventExtensions(tte)
	tte.shape = r.rootShape
	tte.slots = nil
	r.addProp(tte, atomLength, Number(0), 0)
	r.addProp(tte, atomName, StringValue(""), 0)
	r.throwTypeErrorFn = tte
	// caller and arguments: V8's accessors, which answer for sloppy
	// functions (a permitted extension, §17.1) and throw for the others.
	for _, key := range []Atom{atomArguments, atomCaller} {
		name := r.atoms.goString(key)
		get := r.newNativeFunc("get "+name, 0, func(r *Runtime, this Value, args []Value) Value {
			if f := legacyFunction(this); f != nil {
				return r.sloppyFuncProp(f, key)
			}
			return throwRestricted(r, this, args)
		})
		set := r.newNativeFunc("set "+name, 1, func(r *Runtime, this Value, args []Value) Value {
			if legacyFunction(this) == nil {
				return throwRestricted(r, this, args)
			}
			return Undefined
		})
		r.setOwnAccessor(fp, key, get, set, propConfigurable)
	}

	r.functionCtor = r.newNativeCtor("Function", 1, func(r *Runtime, this Value, args []Value) Value {
		return r.createDynamicFunction(args, "normal", nil)
	}, func(r *Runtime, args []Value, nt *Object) Value {
		return r.createDynamicFunction(args, "normal", nt)
	}, fp)
	r.setOwn(r.global, atomFunction, objVal(r.functionCtor), propHidden)
}

// boundFunctionCreate implements §10.4.1.3 BoundFunctionCreate plus the
// name/length setup of Function.prototype.bind.
func (r *Runtime) boundFunctionCreate(target *Object, this Value, args []Value) *Object {
	o := newExtObject(Object{shape: r.rootShape, proto: r.getPrototypeOf(target), class: classBoundFunction,
		flags: objExtensible | objCallable | (target.flags & objConstructor)},
		objExt{internal: &boundFunc{target: target, this: this, args: args}})
	l := 0.0
	if r.hasOwnProperty(target, atomLength) {
		tl := r.get(target, atomLength, objVal(target))
		if tl.IsNumber() {
			if tl.num() == posInf {
				l = posInf
			} else if tl.num() != negInf {
				l = r.toIntegerOrInfinity(tl) - float64(len(args))
				if l <= 0 {
					l = 0 // also -0
				}
			}
		}
	}
	r.addProp(o, atomLength, Number(l), propConfigurable)
	name := r.get(target, atomName, objVal(target))
	ns := emptyString
	if name.IsString() {
		ns = name.str()
	}
	r.addProp(o, atomName, strVal(concatStrings(asciiString("bound "), ns)), propConfigurable)
	return o
}

// functionToString implements Function.prototype.toString. Built-in
// functions use V8's NativeFunction form, "function name() { [native code] }",
// on one line: pages compare it against that string. Functions of the
// embedder's JavaScript (CompileBuiltin) read the same, named as their
// "name" property says ("get x" for a getter).
func (r *Runtime) functionToString(f *Object) string {
	switch fi := f.internal().(type) {
	case *closure:
		if fi.code.source != nil && fi.code.source.builtin {
			return nativeFunctionString(r.functionNameOf(f))
		}
		if s := fi.code.sourceText(); s != "" {
			return s
		}
		return nativeFunctionString(fi.code.name)
	case *nativeFunc:
		return nativeFunctionString(fi.name)
	}
	return nativeFunctionString("")
}

func nativeFunctionString(name string) string {
	// The optional name in NativeFunction must be a PropertyName. For
	// non-identifiers (e.g. RegExp's legacy $& getter), use a computed
	// string key without changing the function's observable name.
	key := name
	if strings.HasPrefix(name, "get ") || strings.HasPrefix(name, "set ") {
		key = name[4:]
	}
	if key != "" && !nativePropertyName(key) {
		name = name[:len(name)-len(key)] + "[" + strconv.Quote(key) + "]"
	}
	return "function " + name + "() { [native code] }"
}

func nativePropertyName(s string) bool {
	// Keep the well-known symbol names supplied by the builtins.
	if strings.HasPrefix(s, "[Symbol.") && strings.HasSuffix(s, "]") {
		s = s[len("[Symbol.") : len(s)-1]
	}
	for i, c := range s {
		if i == 0 && !parser.IsIDStart(c) || i != 0 && !parser.IsIDPart(c) {
			return false
		}
	}
	return s != ""
}

// canForward reports whether f.apply(receiver, arguments) may borrow the
// caller's argument slice. The method has already been read, so an own
// property, getter or replaced prototype method is respected on every call.
func (r *Runtime) canForward(f, method Value, args []Value) bool {
	if !method.isCallable() || !f.isCallable() || Trace != nil || len(args) > 1<<24 {
		return false
	}
	if n := method.obj().native(); n == nil || n.intr != intrApply || n.realm != r.realm {
		return false
	}
	c := f.obj().closure()
	return c != nil && c.realm == r.realm && !c.code.isAsync && !c.code.isGen
}

// createListFromArrayLike implements §7.3.19.
func (r *Runtime) createListFromArrayLike(v Value) []Value {
	if !v.IsObject() {
		panic(r.newTypeError("CreateListFromArrayLike called on non-object"))
	}
	o := v.obj()
	if !o.isExotic() && o.flags&objFastArray != 0 && o.class == classArray {
		elems := o.elements()
		out := make([]Value, len(elems))
		for i, x := range elems {
			if x.isEmpty() {
				x = r.get(o, indexAtom(uint32(i)), v)
			}
			out[i] = x
		}
		return out
	}
	n := r.toLength(r.get(o, atomLength, v))
	if n > 1<<24 {
		panic(r.newRangeError("too many arguments"))
	}
	out := make([]Value, n)
	// f.apply(this, arguments) can copy the dense elements directly.
	// A mapped parameter is read from its cell. A hole can invoke a
	// prototype getter and change later elements, so resume ordinary
	// property reads there, without reading length again.
	start := 0
	if o.class == classArguments && o.flags&objFastArray != 0 {
		elems := o.elements()
		var cells []*Cell
		if d, ok := o.internal().(*argumentsData); ok {
			cells = d.cells
		}
		for start < len(out) && start < len(elems) && !elems[start].isEmpty() {
			x := elems[start]
			if start < len(cells) && cells[start] != nil {
				x = cells[start].v
			}
			out[start] = x
			start++
		}
	}
	for i := int64(start); i < n; i++ {
		out[i] = r.get(o, r.indexKey(uint32(i)), v)
	}
	return out
}

// createDynamicFunction implements §20.2.1.1.1 CreateDynamicFunction.
func (r *Runtime) createDynamicFunction(args []Value, kind string, newTarget *Object) Value {
	var params []string
	body := ""
	if len(args) > 0 {
		for _, a := range args[:len(args)-1] {
			params = append(params, r.toString(a).WTF8())
		}
		body = r.toString(args[len(args)-1]).WTF8()
	}
	p := strings.Join(params, ",")
	fc, err := r.compileEval(parser.FunctionSource(p, body, kind), r.scriptFrame(), nil, len(p), func(*sourceInfo) (*parser.Program, error) {
		return parser.ParseFunctionParts(p, body, kind)
	})
	if err != nil {
		panic(r.syntaxErrorFrom(err))
	}
	// the program's completion value is the function
	fn := r.runProgramCode(fc, r.globalThis())
	if newTarget != nil && fn.IsObject() {
		var def *Object
		switch kind {
		case "generator":
			def = r.generatorFunctionProto
		case "async":
			def = r.asyncFunctionProto
		case "asyncGenerator":
			def = r.asyncGeneratorFunctionProto
		default:
			def = r.functionProto
		}
		fn.obj().proto = r.getPrototypeFromConstructor(newTarget, def)
	}
	return fn
}

// syntaxErrorFrom converts a parser error to a SyntaxError exception.
func (r *Runtime) syntaxErrorFrom(err error) *Exception { return r.syntaxError(err, false) }

// syntaxLocation is where the SyntaxError of code that did not compile is.
// The error keeps it internally (V8's errors have no such properties): the
// embedder reads it with Exception.SyntaxLocation, and the stack, as in V8,
// holds just the frames that compiled the code.
type syntaxLocation struct {
	file      string
	line, col int
}

// syntaxError converts a parse or compile error into a SyntaxError
// exception. It records where the error is for a named resource, or for
// any script when script is set (a script's error event reports it).
func (r *Runtime) syntaxError(err error, script bool) *Exception {
	if se, ok := err.(*parser.SyntaxError); ok {
		o := r.newError(errSyntax, se.Msg)
		if (se.File != "" || script) && se.Line > 0 {
			o.extend().internal = &syntaxLocation{se.File, se.Line, se.Column}
		}
		return r.exception(objVal(o))
	}
	if e, ok := err.(*Exception); ok {
		return e
	}
	return r.newSyntaxError("%s", err.Error())
}

// addSourcePositions gives Function.prototype QuickJS's lineNumber,
// columnNumber and fileName getters (its test suite reads them; V8 has
// none).
func (r *Runtime) addSourcePositions() {
	fp := r.functionProto
	r.defineGetter(fp, r.atoms.internGo("lineNumber"), "lineNumber", func(r *Runtime, this Value, args []Value) Value {
		if this.IsObject() {
			if c := this.obj().closure(); c != nil {
				l, _ := c.code.source.position(int(c.code.funcPos))
				return Int(int64(l))
			}
		}
		return Undefined
	}, nil)
	r.defineGetter(fp, r.atoms.internGo("columnNumber"), "columnNumber", func(r *Runtime, this Value, args []Value) Value {
		if this.IsObject() {
			if c := this.obj().closure(); c != nil {
				_, col := c.code.source.position(int(c.code.funcPos))
				return Int(int64(col))
			}
		}
		return Undefined
	}, nil)
	r.defineGetter(fp, r.atoms.internGo("fileName"), "fileName", func(r *Runtime, this Value, args []Value) Value {
		if this.IsObject() {
			if c := this.obj().closure(); c != nil {
				return StringValue(c.code.source.file)
			}
		}
		return Undefined
	}, nil)
}
