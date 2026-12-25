package js

import (
	"math"
	"strings"
	"unsafe"
)

var (
	posInf = math.Inf(1)
	negInf = math.Inf(-1)
)

// initBuiltins creates the intrinsics and the global object.
func (r *Runtime) initBuiltins() {
	// internal marks the realm's Object.prototype (see objectRealm)
	r.objectProto = newExtObject(Object{shape: r.rootShape, flags: objExtensible}, objExt{internal: r.realm})
	r.functionProto = newExtObject(Object{shape: r.rootShape, proto: r.objectProto, class: classFunction, flags: objExtensible | objCallable},
		objExt{internal: &nativeFunc{fn: func(r *Runtime, this Value, args []Value) Value { return Undefined }, nativeRare: &noRare}})
	r.global = r.newObjectProto(r.objectProto, classObject)
	r.iterResultShape = r.rootShape.withProp(atomValue, propDefault).withProp(atomDone, propDefault)

	r.initFunction()
	r.initObject()
	r.initGlobals()
	r.initSymbol()
	r.initErrors()
	r.initDOMException() // after initErrors: DOMException.prototype inherits Error.prototype
	r.initIterators()
	r.initArray()
	r.initString()
	r.initNumber()
	r.initBoolean()
	r.registerLazy(lazyMath)
	r.initBigInt()
	r.initJSON()
	r.initGenerators()
	r.initPromise()
	r.registerLazy(lazyCollections)
	r.registerLazy(lazyReflectProxy)
	r.registerLazy(lazyRegExp)
	r.registerLazy(lazyDate)
	r.registerLazy(lazyTyped)
	r.registerLazy(lazyDisposable)
	r.registerLazy(lazyIntl)
	r.registerLazy(lazyTemporal)
	r.initIteratorHelpers()
	r.orderBuiltins(-1) // v8order.go
}

// ---------------------------------------------------------------------------
// global functions

func (r *Runtime) initGlobals() {
	g := r.global
	r.setOwn(g, atomGlobalThis, objVal(g), propHidden)
	r.setOwn(g, atomNaN, Number(math.NaN()), 0)
	r.setOwn(g, atomInfinity, Number(posInf), 0)
	r.setOwn(g, atomUndefined, Undefined, 0)
	r.evalFn = r.defineFunc(g, "eval", 1, func(r *Runtime, this Value, args []Value) Value {
		return r.indirectEval(arg(args, 0))
	})
	intrinsicFunc(r.defineFunc(g, "isNaN", 1, func(r *Runtime, this Value, args []Value) Value {
		return Bool(math.IsNaN(r.toNumber(arg(args, 0))))
	}), intrIsNaN)
	intrinsicFunc(r.defineFunc(g, "isFinite", 1, func(r *Runtime, this Value, args []Value) Value {
		f := r.toNumber(arg(args, 0))
		return Bool(!math.IsNaN(f) && !math.IsInf(f, 0))
	}), intrIsFinite)
	r.defineJS(g, "parseInt", 2)
	r.defineFunc(g, "parseFloat", 1, func(r *Runtime, this Value, args []Value) Value {
		return Number(parseFloatString(r.toString(arg(args, 0))))
	})
	r.defineFunc(g, "queueMicrotask", 1, func(r *Runtime, this Value, args []Value) Value {
		cb := arg(args, 0)
		if !cb.isCallable() {
			panic(r.newTypeError("queueMicrotask: callback is not a function"))
		}
		r.enqueueJob(func() {
			if !callbacksDisabled(cb.obj()) {
				r.call(cb, Undefined)
			}
		})
		return Undefined
	})
	r.initURIFunctions()
}

// decimal returns the number that s has if it is nothing but a few digits.
func (s *String) decimal() (int64, bool) {
	if s.form != stringASCII || s.size == 0 || s.size > 15 {
		return 0, false
	}
	n := int64(0)
	for _, c := range unsafe.Slice((*byte)(s.p), s.size) {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int64(c-'0')
	}
	return n, true
}

// parseInt implements §19.2.5.
func (r *Runtime) parseInt(s *String, radix Value) float64 {
	s = trimString(s, 1)
	str := s.String()
	sign := 1.0
	if len(str) > 0 && (str[0] == '+' || str[0] == '-') {
		if str[0] == '-' {
			sign = -1
		}
		str = str[1:]
	}
	R := int(r.toInt32(radix))
	stripPrefix := true
	if R != 0 {
		if R < 2 || R > 36 {
			return math.NaN()
		}
		if R != 16 {
			stripPrefix = false
		}
	} else {
		R = 10
	}
	if stripPrefix && len(str) >= 2 && str[0] == '0' && (str[1] == 'x' || str[1] == 'X') {
		str = str[2:]
		R = 16
	}
	end := 0
	for end < len(str) {
		d := digitVal(str[end])
		if d < 0 || d >= R {
			break
		}
		end++
	}
	if end == 0 {
		return math.NaN()
	}
	return sign * parseIntegerDigits(str[:end], R, false)
}

// parseFloatString implements §19.2.4 parseFloat.
func parseFloatString(s *String) float64 {
	s = trimString(s, 1)
	str := s.String()
	i := 0
	if i < len(str) && (str[i] == '+' || str[i] == '-') {
		i++
	}
	if strings.HasPrefix(str[i:], "Infinity") {
		if str[0] == '-' {
			return negInf
		}
		return posInf
	}
	start := i
	digits := false
	for i < len(str) && str[i] >= '0' && str[i] <= '9' {
		i++
		digits = true
	}
	if i < len(str) && str[i] == '.' {
		i++
		for i < len(str) && str[i] >= '0' && str[i] <= '9' {
			i++
			digits = true
		}
	}
	if !digits {
		return math.NaN()
	}
	if i < len(str) && (str[i] == 'e' || str[i] == 'E') {
		j := i + 1
		if j < len(str) && (str[j] == '+' || str[j] == '-') {
			j++
		}
		if j < len(str) && str[j] >= '0' && str[j] <= '9' {
			for j < len(str) && str[j] >= '0' && str[j] <= '9' {
				j++
			}
			i = j
		}
	}
	_ = start
	f := parseDecimalLiteral(str[:i])
	return f
}

// ---------------------------------------------------------------------------
// Object

func (r *Runtime) initObject() {
	op := r.objectProto
	ctor := r.newNativeCtor("Object", 1, func(r *Runtime, this Value, args []Value) Value {
		v := arg(args, 0)
		if v.IsNullish() {
			return objVal(r.NewObject())
		}
		return objVal(r.toObject(v))
	}, func(r *Runtime, args []Value, nt *Object) Value {
		if nt != nil && nt != r.objectCtor {
			return objVal(r.ordinaryCreateFromConstructor(nt, r.objectProto, classObject))
		}
		v := arg(args, 0)
		if v.IsNullish() {
			return objVal(r.NewObject())
		}
		return objVal(r.toObject(v))
	}, op)
	r.objectCtor = ctor
	r.setOwn(r.global, atomObject, objVal(ctor), propHidden)

	// Object.prototype
	r.defineFunc(op, "hasOwnProperty", 1, func(r *Runtime, this Value, args []Value) Value {
		k := r.toPropertyKey(arg(args, 0))
		return Bool(r.hasOwnProperty(r.toObject(this), k))
	})
	r.defineFunc(op, "isPrototypeOf", 1, func(r *Runtime, this Value, args []Value) Value {
		v := arg(args, 0)
		if !v.IsObject() {
			return False
		}
		o := r.toObject(this)
		for p := r.getPrototypeOf(v.obj()); p != nil; p = r.getPrototypeOf(p) {
			if p == o {
				return True
			}
		}
		return False
	})
	r.defineFunc(op, "propertyIsEnumerable", 1, func(r *Runtime, this Value, args []Value) Value {
		k := r.toPropertyKey(arg(args, 0))
		d, ok := r.getOwnProperty(r.toObject(this), k)
		return Bool(ok && d.Enumerable)
	})
	r.objectProtoToString = r.defineFunc(op, "toString", 0, func(r *Runtime, this Value, args []Value) Value {
		return strVal(r.objectToString(this))
	})
	r.defineFunc(op, "toLocaleString", 0, func(r *Runtime, this Value, args []Value) Value {
		return r.invoke(this, atomToString)
	})
	r.defineFunc(op, "valueOf", 0, func(r *Runtime, this Value, args []Value) Value {
		return objVal(r.toObject(this))
	})
	r.defineFunc(op, "__defineGetter__", 2, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		g := arg(args, 1)
		if !g.isCallable() {
			panic(r.newTypeError("getter is not a function"))
		}
		d := PropertyDescriptor{Getter: g, HasGet: true, Enumerable: true, HasEnumerable: true, Configurable: true, HasConfigurable: true}
		r.definePropertyOrThrow(o, r.toPropertyKey(arg(args, 0)), &d)
		return Undefined
	})
	r.defineFunc(op, "__defineSetter__", 2, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		s := arg(args, 1)
		if !s.isCallable() {
			panic(r.newTypeError("setter is not a function"))
		}
		d := PropertyDescriptor{Setter: s, HasSet: true, Enumerable: true, HasEnumerable: true, Configurable: true, HasConfigurable: true}
		r.definePropertyOrThrow(o, r.toPropertyKey(arg(args, 0)), &d)
		return Undefined
	})
	lookup := func(setter bool) nativeFn {
		return func(r *Runtime, this Value, args []Value) Value {
			o := r.toObject(this)
			k := r.toPropertyKey(arg(args, 0))
			for o != nil {
				if d, ok := r.getOwnProperty(o, k); ok {
					if d.isAccessor() {
						if setter {
							return d.Setter
						}
						return d.Getter
					}
					return Undefined
				}
				o = r.getPrototypeOf(o)
			}
			return Undefined
		}
	}
	r.defineFunc(op, "__lookupGetter__", 1, lookup(false))
	r.defineFunc(op, "__lookupSetter__", 1, lookup(true))
	r.defineGetter(op, atomProto, "__proto__", func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		if p := r.getPrototypeOf(o); p != nil {
			return objVal(p)
		}
		return Null
	}, func(r *Runtime, this Value, args []Value) Value {
		r.requireObjectCoercible(this)
		p := arg(args, 0)
		if !this.IsObject() || (!p.IsObject() && !p.IsNull()) {
			return Undefined
		}
		var po *Object
		if p.IsObject() {
			po = p.obj()
		}
		if !r.setPrototypeOf(this.obj(), po) {
			panic(r.newTypeError("cannot set prototype"))
		}
		return Undefined
	})

	// Object.*
	r.defineFunc(ctor, "getPrototypeOf", 1, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(arg(args, 0))
		if p := r.getPrototypeOf(o); p != nil {
			return objVal(p)
		}
		return Null
	})
	r.defineFunc(ctor, "setPrototypeOf", 2, func(r *Runtime, this Value, args []Value) Value {
		o := arg(args, 0)
		r.requireObjectCoercible(o)
		p := arg(args, 1)
		if !p.IsObject() && !p.IsNull() {
			panic(r.newTypeError("Object prototype may only be an Object or null: %s", r.noSideEffectsToString(p)))
		}
		if !o.IsObject() {
			return o
		}
		var po *Object
		if p.IsObject() {
			po = p.obj()
		}
		if !r.setPrototypeOf(o.obj(), po) {
			panic(r.newTypeError("cannot set prototype"))
		}
		return o
	})
	r.defineFunc(ctor, "create", 2, func(r *Runtime, this Value, args []Value) Value {
		p := arg(args, 0)
		if !p.IsObject() && !p.IsNull() {
			panic(r.newTypeError("Object prototype may only be an Object or null: %s", r.noSideEffectsToString(p)))
		}
		var po *Object
		if p.IsObject() {
			po = p.obj()
		}
		o := r.newObjectProto(po, classObject)
		if po != nil && po.flags&objIsProto != 0 { // (others may have but this heir)
			o.shape = r.childRoot(po)
		}
		if props := arg(args, 1); !props.IsUndefined() {
			r.objectDefineProperties(o, props)
		}
		return objVal(o)
	})
	r.defineFunc(ctor, "defineProperty", 3, func(r *Runtime, this Value, args []Value) Value {
		o := arg(args, 0)
		if !o.IsObject() {
			panic(r.newTypeError("Object.defineProperty called on non-object"))
		}
		k := r.toPropertyKey(arg(args, 1))
		d := r.toPropertyDescriptor(arg(args, 2))
		r.definePropertyOrThrow(o.obj(), k, &d)
		return o
	})
	r.defineFunc(ctor, "defineProperties", 2, func(r *Runtime, this Value, args []Value) Value {
		o := arg(args, 0)
		if !o.IsObject() {
			panic(r.newTypeError("Object.defineProperties called on non-object"))
		}
		r.objectDefineProperties(o.obj(), arg(args, 1))
		return o
	})
	r.defineFunc(ctor, "getOwnPropertyDescriptor", 2, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(arg(args, 0))
		k := r.toPropertyKey(arg(args, 1))
		d, ok := r.getOwnProperty(o, k)
		if !ok {
			return Undefined
		}
		return objVal(r.fromPropertyDescriptor(d))
	})
	r.defineFunc(ctor, "getOwnPropertyDescriptors", 1, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(arg(args, 0))
		res := r.NewObject()
		for _, k := range r.ownPropertyKeys(o) {
			if d, ok := r.getOwnProperty(o, k); ok {
				r.createDataProperty(res, k, objVal(r.fromPropertyDescriptor(d)))
			}
		}
		return objVal(res)
	})
	r.defineFunc(ctor, "getOwnPropertyNames", 1, func(r *Runtime, this Value, args []Value) Value {
		return objVal(r.ownKeysArray(r.toObject(arg(args, 0)), true, false))
	})
	r.defineFunc(ctor, "getOwnPropertySymbols", 1, func(r *Runtime, this Value, args []Value) Value {
		return objVal(r.ownKeysArray(r.toObject(arg(args, 0)), false, true))
	})
	r.defineFunc(ctor, "keys", 1, func(r *Runtime, this Value, args []Value) Value {
		return objVal(r.enumerableOwn(r.toObject(arg(args, 0)), 0))
	})
	r.defineFunc(ctor, "values", 1, func(r *Runtime, this Value, args []Value) Value {
		return objVal(r.enumerableOwn(r.toObject(arg(args, 0)), 1))
	})
	r.defineFunc(ctor, "entries", 1, func(r *Runtime, this Value, args []Value) Value {
		return objVal(r.enumerableOwn(r.toObject(arg(args, 0)), 2))
	})
	r.defineFunc(ctor, "fromEntries", 1, func(r *Runtime, this Value, args []Value) Value {
		it := arg(args, 0)
		if it.IsUndefined() || it.IsNull() {
			panic(r.newTypeError("%s is not iterable", r.safeToString(it)))
		}
		o := r.NewObject()
		r.forEachIter(r.getIterator(it, false), func(e Value) {
			if !e.IsObject() {
				panic(r.newTypeError("Iterator value %s is not an entry object", r.noSideEffectsToString(e)))
			}
			k := r.get(e.obj(), indexAtom(0), e)
			v := r.get(e.obj(), indexAtom(1), e)
			r.createDataProperty(o, r.toPropertyKey(k), v)
		})
		return objVal(o)
	})
	r.defineFunc(ctor, "assign", 2, func(r *Runtime, this Value, args []Value) Value {
		to := r.toObject(arg(args, 0))
		for _, src := range args[min(1, len(args)):] {
			if src.IsNullish() {
				continue
			}
			from := r.toObject(src)
			if s := from.shape; !s.dict && from.hasPlainData() && !r.hasSymbolKey(s) {
				for i, e := range s.entries {
					if from.shape != s { // a setter of to changed it
						r.assignProp(to, from, e.key)
					} else if e.flags&propEnumerable != 0 && !r.set(to, e.key, from.slots[i], objVal(to)) {
						r.throwReadOnly(to, e.key)
					}
				}
				continue
			}
			for _, k := range r.ownPropertyKeys(from) {
				r.assignProp(to, from, k)
			}
		}
		return objVal(to)
	})
	r.defineFunc(ctor, "is", 2, func(r *Runtime, this Value, args []Value) Value {
		return Bool(sameValue(arg(args, 0), arg(args, 1)))
	})
	r.defineFunc(ctor, "preventExtensions", 1, func(r *Runtime, this Value, args []Value) Value {
		o := arg(args, 0)
		if o.IsObject() && !r.preventExtensions(o.obj()) {
			panic(r.newTypeError("cannot prevent extensions"))
		}
		return o
	})
	r.defineFunc(ctor, "isExtensible", 1, func(r *Runtime, this Value, args []Value) Value {
		o := arg(args, 0)
		return Bool(o.IsObject() && r.isExtensible(o.obj()))
	})
	r.defineFunc(ctor, "freeze", 1, func(r *Runtime, this Value, args []Value) Value {
		o := arg(args, 0)
		if o.IsObject() && !r.setIntegrityLevel(o.obj(), true) {
			panic(r.newTypeError("cannot freeze object"))
		}
		return o
	})
	r.defineFunc(ctor, "seal", 1, func(r *Runtime, this Value, args []Value) Value {
		o := arg(args, 0)
		if o.IsObject() && !r.setIntegrityLevel(o.obj(), false) {
			panic(r.newTypeError("cannot seal object"))
		}
		return o
	})
	r.defineFunc(ctor, "isFrozen", 1, func(r *Runtime, this Value, args []Value) Value {
		o := arg(args, 0)
		return Bool(!o.IsObject() || r.testIntegrityLevel(o.obj(), true))
	})
	r.defineFunc(ctor, "isSealed", 1, func(r *Runtime, this Value, args []Value) Value {
		o := arg(args, 0)
		return Bool(!o.IsObject() || r.testIntegrityLevel(o.obj(), false))
	})
	r.defineFunc(ctor, "groupBy", 2, func(r *Runtime, this Value, args []Value) Value {
		keys, groups := r.groupBy(arg(args, 0), arg(args, 1), true)
		o := r.newObjectProto(nil, classObject)
		for i, k := range keys {
			r.createDataProperty(o, r.toPropertyKey(k), objVal(r.newArrayFrom(groups[i])))
		}
		return objVal(o)
	})
	r.defineFunc(ctor, "hasOwn", 2, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(arg(args, 0))
		return Bool(r.hasOwnProperty(o, r.toPropertyKey(arg(args, 1))))
	})
}

// groupBy implements §7.3.35 GroupBy.
func (r *Runtime) groupBy(items, cb Value, propertyKeys bool) ([]Value, [][]Value) {
	r.requireObjectCoercible(items)
	if !cb.isCallable() {
		panic(r.newTypeError("callback is not a function"))
	}
	var keys []Value
	var groups [][]Value
	k := 0
	r.forEachIter(r.getIterator(items, false), func(v Value) {
		key := r.call(cb, Undefined, v, Number(float64(k)))
		k++
		if propertyKeys {
			key = r.toPropertyKeyValue(key)
		} else if key.IsNumber() && key.num() == 0 {
			key = Number(0)
		}
		for i, ek := range keys {
			if sameValue(ek, key) {
				groups[i] = append(groups[i], v)
				return
			}
		}
		keys = append(keys, key)
		groups = append(groups, []Value{v})
	})
	return keys, groups
}

// The results of Object.prototype.toString for the builtin tags.
var (
	tagArguments = sharedString("[object Arguments]")
	tagArray     = sharedString("[object Array]")
	tagBoolean   = sharedString("[object Boolean]")
	tagDate      = sharedString("[object Date]")
	tagError     = sharedString("[object Error]")
	tagFunction  = sharedString("[object Function]")
	tagNull      = sharedString("[object Null]")
	tagNumber    = sharedString("[object Number]")
	tagObject    = sharedString("[object Object]")
	tagRegExp    = sharedString("[object RegExp]")
	tagString    = sharedString("[object String]")
	tagUndefined = sharedString("[object Undefined]")
)

// objectToString implements Object.prototype.toString (§20.1.3.6).
func (r *Runtime) objectToString(this Value) *String {
	switch this.Kind() {
	case KindUndefined:
		return tagUndefined
	case KindNull:
		return tagNull
	}
	o := r.toObject(this)
	builtinTag := tagObject
	if r.isArray(objVal(o)) {
		builtinTag = tagArray
	} else {
		switch o.class {
		case classArguments:
			builtinTag = tagArguments
		case classFunction, classBoundFunction:
			builtinTag = tagFunction
		case classError:
			builtinTag = tagError
		case classBoolean:
			builtinTag = tagBoolean
		case classNumber:
			builtinTag = tagNumber
		case classString:
			builtinTag = tagString
		case classDate:
			builtinTag = tagDate
		case classRegExp:
			builtinTag = tagRegExp
		case classProxy:
			if o.flags&objCallable != 0 {
				builtinTag = tagFunction
			}
		}
	}
	tag := r.get(o, symToStringTag, objVal(o))
	if tag.IsString() {
		// (a class has the one string for all its instances)
		t := tag.str()
		s := r.tagStrings[t]
		if s == nil {
			if s = concatStrings(concatStrings(asciiString("[object "), t), asciiString("]")); r.tagStrings == nil || len(r.tagStrings) >= 256 {
				r.tagStrings = map[*String]*String{}
			}
			r.tagStrings[t] = s
		}
		return s
	}
	return builtinTag
}

// toPropertyDescriptor implements §6.2.6.5.
func (r *Runtime) toPropertyDescriptor(v Value) PropertyDescriptor {
	if !v.IsObject() {
		panic(r.newTypeError("property descriptor must be an object"))
	}
	o := v.obj()
	var d PropertyDescriptor
	if r.hasProperty(o, atomEnumerable) {
		d.HasEnumerable = true
		d.Enumerable = toBoolean(r.get(o, atomEnumerable, v))
	}
	if r.hasProperty(o, atomConfigurable) {
		d.HasConfigurable = true
		d.Configurable = toBoolean(r.get(o, atomConfigurable, v))
	}
	if r.hasProperty(o, atomValue) {
		d.HasValue = true
		d.Value = r.get(o, atomValue, v)
	}
	if r.hasProperty(o, atomWritable) {
		d.HasWritable = true
		d.Writable = toBoolean(r.get(o, atomWritable, v))
	}
	if r.hasProperty(o, atomGet) {
		g := r.get(o, atomGet, v)
		if !g.IsUndefined() && !g.isCallable() {
			panic(r.newTypeError("getter must be a function"))
		}
		d.HasGet = true
		d.Getter = g
	}
	if r.hasProperty(o, atomSet) {
		s := r.get(o, atomSet, v)
		if !s.IsUndefined() && !s.isCallable() {
			panic(r.newTypeError("setter must be a function"))
		}
		d.HasSet = true
		d.Setter = s
	}
	if (d.HasGet || d.HasSet) && (d.HasValue || d.HasWritable) {
		panic(r.newTypeError("invalid property descriptor: cannot both specify accessors and a value or writable attribute"))
	}
	return d
}

// fromPropertyDescriptor implements §6.2.6.4.
func (r *Runtime) fromPropertyDescriptor(d PropertyDescriptor) *Object {
	o := r.NewObject()
	if d.HasValue {
		r.addProp(o, atomValue, d.Value, propDefault)
	}
	if d.HasWritable {
		r.addProp(o, atomWritable, Bool(d.Writable), propDefault)
	}
	if d.HasGet {
		r.addProp(o, atomGet, d.Getter, propDefault)
	}
	if d.HasSet {
		r.addProp(o, atomSet, d.Setter, propDefault)
	}
	if d.HasEnumerable {
		r.addProp(o, atomEnumerable, Bool(d.Enumerable), propDefault)
	}
	if d.HasConfigurable {
		r.addProp(o, atomConfigurable, Bool(d.Configurable), propDefault)
	}
	return o
}

// objectDefineProperties implements §20.1.2.3.1.
func (r *Runtime) objectDefineProperties(o *Object, props Value) {
	p := r.toObject(props)
	type kd struct {
		k Atom
		d PropertyDescriptor
	}
	keys := r.ownPropertyKeys(p)
	list := make([]kd, 0, len(keys))
	for _, k := range keys {
		pd, ok := r.getOwnProperty(p, k)
		if ok && pd.Enumerable {
			list = append(list, kd{k, r.toPropertyDescriptor(r.get(p, k, objVal(p)))})
		}
	}
	for i := range list {
		r.definePropertyOrThrow(o, list[i].k, &list[i].d)
	}
}

func (r *Runtime) ownKeysArray(o *Object, strings, symbols bool) *Object {
	keys := r.ownPropertyKeys(o)
	vals := make([]Value, 0, len(keys))
	for _, k := range keys {
		isSym := r.atoms.isSymbol(k)
		if isSym && symbols || !isSym && strings {
			vals = append(vals, r.atoms.toValue(k))
		}
	}
	return r.newArrayFrom(vals)
}

// enumerableOwn implements §7.3.23 EnumerableOwnProperties (kind 0 keys, 1
// values, 2 entries).
func (r *Runtime) enumerableOwn(o *Object, kind int) *Object {
	keys := r.ownPropertyKeys(o)
	vals := make([]Value, 0, len(keys))
	for _, k := range keys {
		if r.atoms.isSymbol(k) {
			continue
		}
		var enum bool
		if !o.isExotic() {
			if o.flags&objFastArray != 0 && k.isIndex() {
				enum = true
			} else if i := o.shape.find(k); i >= 0 {
				enum = o.shape.entries[i].flags&propEnumerable != 0
			} else {
				d, ok := r.getOwnProperty(o, k)
				enum = ok && d.Enumerable
			}
		} else {
			d, ok := r.getOwnProperty(o, k)
			enum = ok && d.Enumerable
		}
		if !enum {
			continue
		}
		switch kind {
		case 0:
			vals = append(vals, r.atoms.toValue(k))
		case 1:
			vals = append(vals, r.get(o, k, objVal(o)))
		default:
			v := r.get(o, k, objVal(o))
			vals = append(vals, objVal(r.newArrayFrom([]Value{r.atoms.toValue(k), v})))
		}
	}
	return r.newArrayFrom(vals)
}

// setIntegrityLevel implements §7.3.16 (frozen=true: "frozen", else
// "sealed").
func (r *Runtime) setIntegrityLevel(o *Object, frozen bool) bool {
	if !r.preventExtensions(o) {
		return false
	}
	if !o.isExotic() {
		if o.flags&objFastArray != 0 {
			r.arrayToSlow(o)
		}
		r.makeDict(o)
		for i := range o.shape.entries {
			e := &o.shape.entries[i]
			e.flags &^= propConfigurable
			if frozen && e.flags&propAccessor == 0 {
				e.flags &^= propWritable
			}
		}
		if frozen && o.class == classArray {
			o.flags |= objLengthReadonly
		}
		if o.class == classTypedArray && frozen {
			if ta, ok := o.internal().(*typedArray); ok && ta.length(r) > 0 {
				panic(r.newTypeError("cannot freeze array buffer views with elements"))
			}
		}
		return true
	}
	for _, k := range r.ownPropertyKeys(o) {
		var d PropertyDescriptor
		if frozen {
			cur, ok := r.getOwnProperty(o, k)
			if !ok {
				continue
			}
			if cur.isAccessor() {
				d = PropertyDescriptor{Configurable: false, HasConfigurable: true}
			} else {
				d = PropertyDescriptor{Configurable: false, HasConfigurable: true, Writable: false, HasWritable: true}
			}
		} else {
			d = PropertyDescriptor{Configurable: false, HasConfigurable: true}
		}
		r.definePropertyOrThrow(o, k, &d)
	}
	return true
}

// testIntegrityLevel implements §7.3.17.
func (r *Runtime) testIntegrityLevel(o *Object, frozen bool) bool {
	if r.isExtensible(o) {
		return false
	}
	for _, k := range r.ownPropertyKeys(o) {
		d, ok := r.getOwnProperty(o, k)
		if !ok {
			continue
		}
		if d.Configurable {
			return false
		}
		if frozen && d.isData() && d.Writable {
			return false
		}
	}
	return true
}

// isArray implements §7.2.2 IsArray (iterative for proxy chains).
func (r *Runtime) isArray(v Value) bool {
	if !v.IsObject() {
		return false
	}
	o := v.obj()
	for {
		if o.class == classArray {
			return true
		}
		if pd, ok := o.internal().(*proxyData); ok {
			if pd.handler == nil {
				panic(r.newTypeError("revoked proxy"))
			}
			o = pd.target
			continue
		}
		return false
	}
}
