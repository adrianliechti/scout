package js

import (
	"strings"
)

// ---------------------------------------------------------------------------
// Symbol (§20.4)

func (r *Runtime) thisSymbolValue(v Value, method string) *Symbol {
	if v.k == KindSymbol {
		return v.sym()
	}
	if v.k == KindObject && v.obj().class == classSymbol {
		if s, ok := v.obj().internal().(Value); ok {
			return s.sym()
		}
	}
	if strings.HasPrefix(method, " ") {
		panic(r.newTypeError("Symbol.prototype%s requires that 'this' be a Symbol", method))
	}
	panic(r.newTypeError("Symbol.prototype.%s requires that 'this' be a Symbol", method))
}

func (r *Runtime) initSymbol() {
	proto := r.newObjectProto(r.objectProto, classObject)
	r.symbolProto = proto
	ctor := r.newNativeCtor("Symbol", 0, func(r *Runtime, this Value, args []Value) Value {
		var desc *String
		if d := arg(args, 0); d.k != KindUndefined {
			desc = r.toString(d)
		}
		return symVal(r.atoms.newSymbol(desc))
	}, func(r *Runtime, args []Value, nt *Object) Value {
		panic(r.newTypeError("Symbol is not a constructor"))
	}, proto)
	ctor.flags &^= objConstructor
	r.symbolCtor = ctor
	r.setOwn(r.global, atomSymbol, objVal(ctor), propHidden)
	wk := []struct {
		name string
		a    Atom
	}{{"asyncIterator", symAsyncIterator}, {"hasInstance", symHasInstance}, {"isConcatSpreadable", symIsConcatSpreadable},
		{"iterator", symIterator}, {"match", symMatch}, {"matchAll", symMatchAll}, {"replace", symReplace},
		{"search", symSearch}, {"species", symSpecies}, {"split", symSplit}, {"toPrimitive", symToPrimitive},
		{"toStringTag", symToStringTag}, {"unscopables", symUnscopables}, {"dispose", symDispose}, {"asyncDispose", symAsyncDispose}}
	for _, w := range wk {
		r.setOwn(ctor, r.atoms.internGo(w.name), r.atoms.toValue(w.a), 0)
	}
	r.defineFunc(ctor, "for", 1, func(r *Runtime, this Value, args []Value) Value {
		key := r.toString(arg(args, 0))
		k := key.WTF8()
		if s, ok := r.symbolRegistry[k]; ok {
			return symVal(s)
		}
		s := r.atoms.newSymbol(key)
		s.key = key
		r.symbolRegistry[k] = s
		return symVal(s)
	})
	r.defineFunc(ctor, "keyFor", 1, func(r *Runtime, this Value, args []Value) Value {
		v := arg(args, 0)
		if v.k != KindSymbol {
			panic(r.newTypeError("%s is not a symbol", r.noSideEffectsToString(v)))
		}
		if v.sym().key != nil {
			return strVal(v.sym().key)
		}
		return Undefined
	})
	r.defineFunc(proto, "toString", 0, func(r *Runtime, this Value, args []Value) Value {
		return StringValue(r.symbolDescriptiveString(r.thisSymbolValue(this, "toString")))
	})
	r.defineFunc(proto, "valueOf", 0, func(r *Runtime, this Value, args []Value) Value {
		return symVal(r.thisSymbolValue(this, "valueOf"))
	})
	r.defineGetter(proto, r.atoms.internGo("description"), "description", func(r *Runtime, this Value, args []Value) Value {
		s := r.thisSymbolValue(this, "description")
		if s.desc == nil {
			return Undefined
		}
		return strVal(s.desc)
	}, nil)
	r.setOwn(proto, symToStringTag, StringValue("Symbol"), propConfigurable)
	tp := r.newNativeFunc("[Symbol.toPrimitive]", 1, func(r *Runtime, this Value, args []Value) Value {
		return symVal(r.thisSymbolValue(this, " [ @@toPrimitive ]"))
	})
	r.setOwn(proto, symToPrimitive, objVal(tp), propConfigurable)
}

// ---------------------------------------------------------------------------
// Boolean (§20.3)

func (r *Runtime) thisBooleanValue(v Value, method string) bool {
	if v.k == KindBool {
		return v.n != 0
	}
	if v.k == KindObject && v.obj().class == classBoolean {
		return v.obj().internal().(Value).n != 0
	}
	panic(r.newTypeError("Boolean.prototype.%s requires that 'this' be a Boolean", method))
}

func (r *Runtime) initBoolean() {
	proto := r.newObjectProto(r.objectProto, classBoolean)
	proto.extend().internal = False
	r.booleanProto = proto
	ctor := r.newNativeCtor("Boolean", 1, func(r *Runtime, this Value, args []Value) Value {
		return Bool(toBoolean(arg(args, 0)))
	}, func(r *Runtime, args []Value, nt *Object) Value {
		o := r.ordinaryCreateFromConstructor(nt, r.booleanProto, classBoolean)
		o.extend().internal = Bool(toBoolean(arg(args, 0)))
		return objVal(o)
	}, proto)
	r.setOwn(r.global, atomBoolean, objVal(ctor), propHidden)
	r.defineFunc(proto, "toString", 0, func(r *Runtime, this Value, args []Value) Value {
		if r.thisBooleanValue(this, "toString") {
			return strVal(r.strTrue)
		}
		return strVal(r.strFalse)
	})
	r.defineFunc(proto, "valueOf", 0, func(r *Runtime, this Value, args []Value) Value {
		return Bool(r.thisBooleanValue(this, "valueOf"))
	})
}

// ---------------------------------------------------------------------------
// Errors (§20.5)

func (r *Runtime) initErrors() {
	for kind := 0; kind < numErrorKinds; kind++ {
		kind := kind
		name := errorNames[kind]
		var proto *Object
		if kind == errError {
			proto = r.newObjectProto(r.objectProto, classObject)
			r.errorProto = proto
		} else {
			proto = r.newObjectProto(r.errorProto, classObject)
		}
		r.errorProtos[kind] = proto
		length := 1
		switch kind {
		case errAggregate:
			length = 2
		case errSuppressed:
			length = 3
		}
		construct := func(r *Runtime, args []Value, nt *Object) Value {
			if nt == nil {
				nt = r.errorCtors[kind]
			}
			o := r.ordinaryCreateFromConstructor(nt, r.errorProtos[kind], classError)
			r.addProp(o, atomStack, Undefined, propHidden) // V8's first own property
			msgIdx := 0
			switch kind {
			case errAggregate:
				msgIdx = 1
			case errSuppressed:
				msgIdx = 2
			}
			if kind == errSuppressed {
				r.addProp(o, atomError2, arg(args, 0), propHidden)
				r.addProp(o, atomSuppressed, arg(args, 1), propHidden)
			}
			if m := arg(args, msgIdx); m.k != KindUndefined {
				msg := r.toString(m)
				if kind == errType {
					msg = r.illegalConstructorMessage(msg)
				}
				r.addProp(o, atomMessage, strVal(msg), propHidden)
			}
			if opts := arg(args, msgIdx+1); opts.k == KindObject && r.hasProperty(opts.obj(), atomCause) {
				r.addProp(o, atomCause, r.get(opts.obj(), atomCause, opts), propHidden)
			}
			if kind == errAggregate {
				errs := r.iterateToSlice(arg(args, 0))
				if errs == nil {
					errs = []Value{}
				}
				r.addProp(o, atomErrors, objVal(r.newArrayFrom(errs)), propHidden)
			}
			r.captureErrorStack(o, nt)
			return objVal(o)
		}
		ctor := r.newNativeCtor(name, length, func(r *Runtime, this Value, args []Value) Value {
			return construct(r, args, nil)
		}, construct, proto)
		if kind != errError {
			ctor.proto = r.errorCtors[errError]
		}
		r.errorCtors[kind] = ctor
		r.setOwn(proto, atomName, StringValue(name), propHidden)
		r.setOwn(proto, atomMessage, StringValue(""), propHidden)
		if kind != errInternal { // the engine's own errors: V8 has no such global
			r.setOwn(r.global, r.atoms.internGo(name), objVal(ctor), propHidden)
		}
	}
	ep := r.errorProto
	r.errorProtoToString = r.defineFunc(ep, "toString", 0, func(r *Runtime, this Value, args []Value) Value {
		if this.k != KindObject {
			panic(r.newTypeError("Error.prototype.toString called on non-object"))
		}
		o := this.obj()
		name := r.get(o, atomName, this)
		ns := asciiString("Error")
		if name.k != KindUndefined {
			ns = r.toString(name)
		}
		msg := r.get(o, atomMessage, this)
		ms := emptyString
		if msg.k != KindUndefined {
			ms = r.toString(msg)
		}
		if ns.Len() == 0 {
			return strVal(ms)
		}
		if ms.Len() == 0 {
			return strVal(ns)
		}
		return strVal(r.concat(r.concat(ns, asciiString(": ")), ms))
	})
	ec := r.errorCtors[errError]
	r.setOwn(ec, atomStackTraceLimit, Int(10), propDefault)
	r.defineFunc(ec, "captureStackTrace", 2, func(r *Runtime, this Value, args []Value) Value {
		o := arg(args, 0)
		if o.k != KindObject {
			panic(r.newTypeError("Error.captureStackTrace: argument is not an object"))
		}
		var filter *Object
		if f := arg(args, 1); f.k == KindObject && f.obj().flags&objCallable != 0 {
			filter = f.obj()
		}
		// skip captureStackTrace itself
		top := r.frames[len(r.frames)-1]
		if filter == nil {
			filter = top.fnObj
		}
		r.captureStack(o.obj(), filter)
		return Undefined
	})
	r.defineFunc(ec, "isError", 1, func(r *Runtime, this Value, args []Value) Value {
		v := arg(args, 0)
		return Bool(v.k == KindObject && v.obj().class == classError)
	})
	r.initCallSite()
}

// ---------------------------------------------------------------------------
// CallSite objects (V8-style API used by Error.prepareStackTrace)

func (r *Runtime) initCallSite() {
	p := r.newObjectProto(r.objectProto, classObject)
	r.callSiteProto = p
	get := func(name string, fn func(cs *callSiteInfo) Value) {
		r.defineFunc(p, name, 0, func(r *Runtime, this Value, args []Value) Value {
			if this.k == KindObject {
				if cs, ok := this.obj().internal().(*callSiteInfo); ok {
					return fn(cs)
				}
			}
			panic(r.newTypeError("not a CallSite"))
		})
	}
	get("getFunctionName", func(cs *callSiteInfo) Value {
		n := r.frameFuncName(cs)
		if cs.combinator != "" {
			n = cs.combinator
		}
		if n == "" {
			return Null
		}
		return StringValue(n)
	})
	get("getFunction", func(cs *callSiteInfo) Value {
		if cs.fn != nil && (cs.code == nil || !cs.code.strict) {
			return objVal(cs.fn)
		}
		return Undefined
	})
	get("getFileName", func(cs *callSiteInfo) Value {
		if cs.native || cs.code.source == nil || cs.code.source.eval {
			return Undefined
		}
		return StringValue(cs.code.source.file)
	})
	get("getLineNumber", func(cs *callSiteInfo) Value {
		if cs.native {
			return Null
		}
		l, _ := cs.lineCol()
		return Int(int64(l))
	})
	get("getColumnNumber", func(cs *callSiteInfo) Value {
		if cs.native {
			return Null
		}
		_, c := cs.lineCol()
		return Int(int64(c))
	})
	get("isNative", func(cs *callSiteInfo) Value { return Bool(cs.native) })
	get("isToplevel", func(cs *callSiteInfo) Value {
		return Bool(cs.code != nil && cs.code.isProgram || !cs.isCtor && r.isTopLevelReceiver(cs.this))
	})
	get("isEval", func(cs *callSiteInfo) Value {
		return Bool(cs.code != nil && cs.code.source != nil && cs.code.source.eval)
	})
	get("isConstructor", func(cs *callSiteInfo) Value { return Bool(cs.isCtor) })
	get("isAsync", func(cs *callSiteInfo) Value { return Bool(cs.async) })
	get("isPromiseAll", func(cs *callSiteInfo) Value { return Bool(cs.combinator == "Promise.all") })
	get("getThis", func(cs *callSiteInfo) Value { return Undefined })
	get("getTypeName", func(cs *callSiteInfo) Value {
		if cs.code != nil && cs.code.isProgram || r.isTopLevelReceiver(cs.this) {
			return Null
		}
		return StringValue(r.receiverTypeName(cs.this))
	})
	get("getMethodName", func(cs *callSiteInfo) Value {
		if m := r.methodName(cs); m != "" && !(cs.code != nil && cs.code.isProgram) && !r.isTopLevelReceiver(cs.this) {
			return StringValue(m)
		}
		return Null
	})
	get("getEvalOrigin", func(cs *callSiteInfo) Value {
		if cs.code != nil && cs.code.source != nil && cs.code.source.eval {
			return StringValue(cs.code.source.evalOrigin())
		}
		return Undefined
	})
	get("getPromiseIndex", func(cs *callSiteInfo) Value {
		if cs.combinator != "" {
			return Int(int64(cs.index))
		}
		return Null
	})
	get("toString", func(cs *callSiteInfo) Value {
		s := r.formatStack([]callSiteInfo{*cs})
		return StringValue(strings.TrimSuffix(strings.TrimPrefix(s, "    at "), "\n"))
	})
}

func (r *Runtime) newCallSite(cs callSiteInfo) *Object {
	o := r.newObjectProto(r.callSiteProto, classObject)
	c := cs
	o.extend().internal = &c
	return o
}

// illegalConstructorMessage gives the TypeError "Illegal constructor" that
// the embedder's JavaScript throws Chrome's message, "Failed to construct
// 'X': Illegal constructor", X being the built-in class constructed: the
// outermost of the built-in class constructors running (a subclass's, not
// its base's). The errors of a page's own code keep their message.
func (r *Runtime) illegalConstructorMessage(msg *String) *String {
	const illegal = "Illegal constructor"
	if msg.Len() != len(illegal) || msg.String() != illegal {
		return msg
	}
	name := ""
	for i := len(r.frames) - 1; i >= 0; i-- {
		fr := r.frames[i]
		if fr.code == nil {
			continue // a native, such as this constructor
		}
		builtin := fr.code.source != nil && fr.code.source.builtin
		if builtin && fr.code.isClassCtor && fr.fnObj != nil {
			if n := r.functionNameOf(fr.fnObj); n != "" {
				name = n
			}
			continue
		}
		if !builtin || name != "" {
			break // the page's code, or the built-in code that constructed
		}
	}
	if name == "" {
		return msg
	}
	return goStringToJS("Failed to construct '" + name + "': " + illegal)
}
