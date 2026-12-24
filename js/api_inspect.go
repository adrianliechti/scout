package js

// Inspection without side effects, for logs, debuggers and automation
// protocols. None of these runs script: no getter, no Proxy trap, no
// toString or valueOf is called, so a page cannot tell that one of its
// values was looked at (as it could if console.log read its arguments with
// [[Get]]). Host exotic objects answer from Go code, which is fine; a Proxy
// answers nothing.

// IsProxy reports whether o is a Proxy exotic object.
func (o *Object) IsProxy() bool { return o.class == classProxy }

// PeekOwn returns o's own property key without running script. found is
// false when o has no such property or is a Proxy. An accessor property
// is reported with accessor set and v Undefined: its getter is not called.
func (o *Object) PeekOwn(key string) (v Value, accessor, found bool) {
	if o.class == classProxy {
		return Undefined, false, false
	}
	r := o.shape.rt
	_ = r.enter(nil, func() {
		d, ok := r.getOwnProperty(o, r.atoms.internGo(key))
		if !ok {
			return
		}
		found = true
		if d.isAccessor() {
			accessor = true
			return
		}
		v = d.Value
	})
	return v, accessor, found
}

// Peek looks key up along o's prototype chain like PeekOwn, giving up at
// the first Proxy.
func (o *Object) Peek(key string) (v Value, accessor, found bool) {
	for p, n := o, 0; p != nil && n < 1000; p, n = p.proto, n+1 {
		if p.class == classProxy {
			break
		}
		if v, accessor, found = p.PeekOwn(key); found {
			return v, accessor, true
		}
	}
	return Undefined, false, false
}

// PeekProto returns o's prototype; nil for a Proxy, whose prototype only
// its getPrototypeOf trap knows.
func (o *Object) PeekProto() *Object {
	if o.class == classProxy {
		return nil
	}
	return o.proto
}

// PeekKeys returns o's own enumerable string-keyed property names in
// property order without running script; nil for a Proxy.
func (o *Object) PeekKeys() []string {
	if o.class == classProxy {
		return nil
	}
	r := o.shape.rt
	var keys []string
	_ = r.enter(nil, func() {
		for _, k := range r.ownPropertyKeys(o) {
			if r.atoms.isSymbol(k) {
				continue
			}
			if d, ok := r.getOwnProperty(o, k); ok && d.Enumerable {
				keys = append(keys, r.atoms.goString(k))
			}
		}
	})
	return keys
}

// OwnProperty is one of an object's own properties, as PeekOwnProperties
// reads it.
type OwnProperty struct {
	// Name is the property key: a string, or a symbol's descriptive
	// string ("Symbol(desc)") when Symbol is set.
	Name   string
	Symbol bool
	// Value of a data property. An accessor property has Accessor set and
	// its functions in Getter and Setter (Undefined when absent): they are
	// not called.
	Value                              Value
	Accessor                           bool
	Getter, Setter                     Value
	Enumerable, Writable, Configurable bool
}

// PeekOwnProperties returns all of o's own properties, enumerable or not,
// string-keyed then symbol-keyed, in property order, without running
// script (a debugger's property listing); nil for a Proxy.
func (o *Object) PeekOwnProperties() []OwnProperty {
	if o.class == classProxy {
		return nil
	}
	r := o.shape.rt
	var props, syms []OwnProperty
	_ = r.enter(nil, func() {
		for _, k := range r.ownPropertyKeys(o) {
			d, ok := r.getOwnProperty(o, k)
			if !ok {
				continue
			}
			p := OwnProperty{Enumerable: d.Enumerable, Configurable: d.Configurable}
			if d.isAccessor() {
				p.Accessor, p.Getter, p.Setter = true, d.Getter, d.Setter
			} else {
				p.Value, p.Writable = d.Value, d.Writable
			}
			if s := r.atoms.symbol(k); s != nil {
				p.Name, p.Symbol = r.symbolDescriptiveString(s), true
				syms = append(syms, p)
				continue
			}
			p.Name = r.atoms.goString(k)
			props = append(props, p)
		}
	})
	return append(props, syms...)
}

// ProxyTarget returns a Proxy's target and handler (nil once revoked).
func (o *Object) ProxyTarget() (target, handler *Object, ok bool) {
	d, ok := o.internal().(*proxyData)
	if !ok || o.class != classProxy {
		return nil, nil, false
	}
	return d.target, d.handler, true
}

// SetProxyUnchecked exempts o, a Proxy, from the checks of its
// getOwnPropertyDescriptor and defineProperty traps' results against its
// target (ECMA-262 §10.5.5, §10.5.6): for a host object written as a proxy
// whose internal methods violate those invariants, as HTML's WindowProxy
// does, which reports and defines the non-configurable properties of a
// Window its target does not have.
func (o *Object) SetProxyUnchecked() {
	if d, ok := o.internal().(*proxyData); ok && o.class == classProxy {
		d.unchecked = true
	}
}

// PeekLength returns the length of an Array or typed array, the size of a
// Map or Set, or the byte length of an ArrayBuffer, from internal state.
func (o *Object) PeekLength() (int, bool) {
	if o.class == classArray {
		return int(arrayLen(o)), true
	}
	switch d := o.internal().(type) {
	case *orderedMap:
		return int(d.size), true
	case *typedArray:
		return d.length(o.shape.rt), true
	case *arrayBuffer:
		return len(d.data), true
	}
	return 0, false
}

// PeekEntries returns the entries of a Map (keys and values) or a Set
// (keys only) in insertion order, without calling an iterator.
func (o *Object) PeekEntries() (keys, values []Value, ok bool) {
	m, ok := o.internal().(*orderedMap)
	if !ok || (o.class != classMap && o.class != classSet) {
		return nil, nil, false
	}
	for i := range m.entries {
		e := &m.entries[i]
		if e.key.isEmpty() {
			continue
		}
		keys = append(keys, e.key)
		if o.class == classMap {
			values = append(values, e.value)
		}
	}
	return keys, values, true
}

// IsGenerator reports whether o is a generator object (sync or async).
func (o *Object) IsGenerator() bool {
	return o.class == classGenerator || o.class == classAsyncGenerator
}

// ConstructorName returns the name V8 shows for an object's class: the
// name of the constructor its prototype chain names, read from data
// properties only, or ClassName.
func (o *Object) ConstructorName() string {
	if o.class == classProxy {
		return "Object"
	}
	if p := o.proto; p != nil {
		if c, acc, ok := p.Peek("constructor"); ok && !acc && c.IsObject() {
			if n, acc, ok := c.obj().PeekOwn("name"); ok && !acc && n.IsString() && n.str().Len() > 0 {
				return n.str().String()
			}
		}
	}
	return o.ClassName()
}

// RegExpSource returns the pattern and flags a RegExp object was created
// with, whatever its source and flags getters now say.
func (o *Object) RegExpSource() (source, flags string, ok bool) {
	d, ok := o.internal().(*regexpData)
	if !ok {
		return "", "", false
	}
	return d.source.String(), d.flags, true
}

// ErrorDescription describes an Error object as V8's inspector does: its
// stack when that is a string data property, otherwise "name: message"
// read from data properties.
func (o *Object) ErrorDescription() string {
	if v, acc, ok := o.PeekOwn("stack"); ok && !acc && v.IsString() {
		return v.str().String()
	}
	return o.shape.rt.errorHeader(o)
}

// DateString formats a time value as Date.prototype.toString does, in the
// runtime's time zone.
func (r *Runtime) DateString(t float64) string { return dateToString(r.zone(), t, 0) }

// The constructors below build values the way the built-ins would, without
// calling anything a page can replace (Map.prototype.set, iterators,
// Object.prototype setters): automation protocols use them to turn wire
// values into script values invisibly.

// NewMap creates a Map with the given entries.
func (re *Realm) NewMap(keys, vals []Value) *Object {
	if !re.lazyDone[lazyCollections] {
		re.rt.realizeLazy(re.in(), lazyCollections)
	}
	m := newOrderedMap()
	for i, k := range keys {
		m.set(k, vals[i])
	}
	return newExtObject(Object{shape: re.rt.rootShape, proto: re.mapProto, class: classMap, flags: objExtensible}, objExt{internal: m})
}

// NewSet creates a Set with the given values.
func (re *Realm) NewSet(vals []Value) *Object {
	if !re.lazyDone[lazyCollections] {
		re.rt.realizeLazy(re.in(), lazyCollections)
	}
	m := newOrderedMap()
	for _, v := range vals {
		m.add(v)
	}
	return newExtObject(Object{shape: re.rt.rootShape, proto: re.setProto, class: classSet, flags: objExtensible}, objExt{internal: m})
}

// NewRegExp creates a RegExp; a bad pattern or flags is a SyntaxError.
func (re *Realm) NewRegExp(pattern, flags string) (o *Object, err error) {
	r := re.rt
	err = r.enter(re.in(), func() { o = r.regexpCreate(StringValue(pattern), StringValue(flags)) })
	return o, err
}

// CreateDataProperty defines an own enumerable, writable, configurable
// data property (§7.3.5): no setter runs, unlike Set.
func (o *Object) CreateDataProperty(key string, v Value) error {
	r := o.shape.rt
	return r.enter(nil, func() { r.createDataPropertyOrThrow(o, r.atoms.internGo(key), v) })
}

// ParseDate parses a date string as Date.parse does (NaN when invalid).
func (r *Runtime) ParseDate(s string) float64 { return parseDate(r.zone(), s) }

// ParseBigInt converts a string to a BigInt as BigInt(string) does.
func ParseBigInt(s string) (Value, bool) {
	b, ok := stringToBigInt(NewString(s))
	if !ok {
		return Undefined, false
	}
	return bigVal(b), true
}
