package js

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/adrianliechti/scout/js/regexp"
)

// RegExp objects (§22.2).

type regexpData struct {
	re     *regexp.Regexp
	source *String
	flags  string
	// parsed flags
	global, sticky, fullUnicode, hasIndices bool
	named                                   bool // it has named groups
	// realm and [[LegacyFeaturesEnabled]] (Annex B legacy RegExp
	// features: created by the realm's own %RegExp%, not a subclass)
	realm  *realm
	legacy bool
}

// legacyRegExp holds the legacy static properties of a realm's %RegExp%
// (RegExp.$1, lastMatch, …): the last successful match of a RegExp of the
// realm, its substrings computed on access.
type legacyRegExp struct {
	input   *String // [[RegExpInput]] (settable)
	s       *String // matched string
	caps    []int
	invalid bool // after a match of a subclass instance: getters throw
}

// legacyUpdate implements UpdateLegacyRegExpStaticProperties and
// InvalidateLegacyRegExpStaticProperties after a successful match.
func (r *Runtime) legacyUpdate(d *regexpData, s *String, caps []int) {
	if d.realm != r.realm {
		return
	}
	l := &r.realm.legacyRE
	if !d.legacy {
		l.invalid = true
		return
	}
	l.invalid = false
	l.input, l.s = s, s
	l.caps = append(l.caps[:0], caps...)
}

// initLegacyRegExp defines the legacy accessors on the RegExp constructor.
func (r *Runtime) initLegacyRegExp(ctor *Object) {
	re := r.realm
	check := func(this Value) *legacyRegExp {
		if !this.IsObject() || this.obj() != re.regexpCtor {
			panic(r.newTypeError("RegExp legacy static property accessed on an incompatible receiver"))
		}
		if re.legacyRE.invalid {
			panic(r.newTypeError("RegExp legacy static properties are not available after a subclass match"))
		}
		return &re.legacyRE
	}
	part := func(l *legacyRegExp, i, j int) Value {
		if l.s == nil || i < 0 {
			return strVal(emptyString)
		}
		return strVal(r.substr(l.s, i, j))
	}
	group := func(l *legacyRegExp, n int) Value {
		if 2*n+1 >= len(l.caps) {
			return strVal(emptyString)
		}
		return part(l, l.caps[2*n], l.caps[2*n+1])
	}
	input := func(r *Runtime, this Value, args []Value) Value {
		l := check(this)
		if l.input == nil {
			return strVal(emptyString)
		}
		return strVal(l.input)
	}
	setInput := func(r *Runtime, this Value, args []Value) Value {
		if !this.IsObject() || this.obj() != re.regexpCtor {
			panic(r.newTypeError("RegExp legacy static property accessed on an incompatible receiver"))
		}
		re.legacyRE.input = r.toString(arg(args, 0))
		return Undefined
	}
	lastMatch := func(r *Runtime, this Value, args []Value) Value { return group(check(this), 0) }
	lastParen := func(r *Runtime, this Value, args []Value) Value {
		l := check(this)
		if n := len(l.caps)/2 - 1; n > 0 {
			return group(l, n)
		}
		return strVal(emptyString)
	}
	left := func(r *Runtime, this Value, args []Value) Value {
		l := check(this)
		if len(l.caps) == 0 {
			return strVal(emptyString)
		}
		return part(l, 0, l.caps[0])
	}
	right := func(r *Runtime, this Value, args []Value) Value {
		l := check(this)
		if len(l.caps) == 0 {
			return strVal(emptyString)
		}
		return part(l, l.caps[1], l.s.Len())
	}
	for _, p := range []struct {
		names    [2]string
		get, set nativeFn
	}{
		{[2]string{"input", "$_"}, input, setInput},
		{[2]string{"lastMatch", "$&"}, lastMatch, nil},
		{[2]string{"lastParen", "$+"}, lastParen, nil},
		{[2]string{"leftContext", "$`"}, left, nil},
		{[2]string{"rightContext", "$'"}, right, nil},
	} {
		for _, name := range p.names {
			r.defineGetter(ctor, r.atoms.internGo(name), name, p.get, p.set)
		}
	}
	for i := 1; i <= 9; i++ {
		n := i
		name := "$" + string(rune('0'+i))
		r.defineGetter(ctor, r.atoms.internGo(name), name, func(r *Runtime, this Value, args []Value) Value {
			return group(check(this), n)
		}, nil)
	}
}

func newRegexpData(re *regexp.Regexp, source *String, flags string) regexpData {
	return regexpData{re: re, source: source, flags: flags, named: re.HasNamedGroups(),
		global:      strings.IndexByte(flags, 'g') >= 0,
		sticky:      strings.IndexByte(flags, 'y') >= 0,
		fullUnicode: strings.ContainsAny(flags, "uv"),
		hasIndices:  strings.IndexByte(flags, 'd') >= 0}
}

// regexpCache holds compiled regular expressions shared by all runtimes
// (a compiled regexp.Regexp is immutable).
var (
	regexpCache      sync.Map // regexpCacheKey -> *regexp.Regexp
	regexpCacheCount atomic.Int32
)

const regexpCacheMax = 4096

type regexpCacheKey struct {
	pattern string // ASCII pattern, or UTF-16 units as little-endian bytes
	wide    bool
	flags   string
}

func makeRegexpCacheKey(pattern *String, flags string) regexpCacheKey {
	pattern.flatten()
	if !pattern.isWide() {
		return regexpCacheKey{pattern: pattern.ascii(), flags: flags}
	}
	b := make([]byte, 2*len(pattern.units()))
	for i, c := range pattern.units() {
		b[2*i], b[2*i+1] = byte(c), byte(c>>8)
	}
	return regexpCacheKey{pattern: string(b), wide: true, flags: flags}
}

func (r *Runtime) compileRegExp(pattern *String, flags string) *regexp.Regexp {
	re, msg := cachedRegExp(pattern, flags)
	if re == nil {
		panic(r.newSyntaxError("%s", msg))
	}
	return re
}

// regexpErrorMessage is V8's message for a pattern syntax error.
func regexpErrorMessage(pattern *String, flags string, err error) string {
	return "Invalid regular expression: /" + pattern.String() + "/" + flags + ": " + err.Error()
}

// canonicalRegExpFlags orders flags as the RegExp constructor's errors
// show them.
func canonicalRegExpFlags(flags string) string {
	var b []byte
	for _, c := range "dgimsuvy" {
		if strings.ContainsRune(flags, c) {
			b = append(b, byte(c))
		}
	}
	return string(b)
}

// cachedRegExp compiles a regular expression through the process-wide
// cache; on error it returns nil and the SyntaxError message. The compiler
// uses it for the early errors of regular expression literals.
func cachedRegExp(pattern *String, flags string) (*regexp.Regexp, string) {
	key := makeRegexpCacheKey(pattern, flags)
	if re, ok := regexpCache.Load(key); ok {
		return re.(*regexp.Regexp), ""
	}
	re, err := regexp.Compile(pattern.U16(), flags)
	if err != nil {
		if _, ferr := regexp.ParseFlags(flags); ferr != nil {
			return nil, "Invalid flags supplied to RegExp constructor '" + flags + "'"
		}
		return nil, regexpErrorMessage(pattern, canonicalRegExpFlags(flags), err)
	}
	if regexpCacheCount.Load() < regexpCacheMax {
		if _, loaded := regexpCache.LoadOrStore(key, re); !loaded {
			regexpCacheCount.Add(1)
		}
	}
	return re, ""
}

// regexpAlloc / regexpInitialize implement §22.2.3.1-2.
func (r *Runtime) regexpAlloc(nt *Object) *Object {
	o := r.ordinaryCreateFromConstructor(nt, r.regexpProto, classRegExp)
	r.addProp(o, atomLastIndex, Number(0), propWritable)
	o.extend().internal = &regexpData{realm: r.realm, legacy: nt == r.regexpCtor}
	return o
}

func (r *Runtime) regexpInitialize(o *Object, pattern, flags Value) *Object {
	p := emptyString
	if !pattern.IsUndefined() {
		p = r.toString(pattern)
	}
	f := ""
	if !flags.IsUndefined() {
		f = r.toString(flags).String()
	}
	re := r.compileRegExp(p, f)
	nd := newRegexpData(re, p, f)
	if od, ok := o.internal().(*regexpData); ok {
		nd.realm, nd.legacy = od.realm, od.legacy
	}
	o.extend().internal = &nd
	if !r.set(o, atomLastIndex, Number(0), objVal(o)) {
		r.throwReadOnly(o, atomLastIndex)
	}
	return o
}

// regexpCreate implements §22.2.3.3 RegExpCreate.
func (r *Runtime) regexpCreate(p, f Value) *Object {
	r.need(lazyRegExp)
	return r.regexpInitialize(r.regexpAlloc(r.regexpCtor), p, f)
}

// The builtins that optimized code calls with a regular expression that no
// program gets hold of (regexp_calls.go).
const (
	regexpExec = iota
	regexpTest
	regexpMatch
	regexpReplace
	regexpSearch
	regexpSplit
	regexpCallCount
)

// A regexpCall is one of these builtins of a realm.
type regexpCall struct {
	fn       *Object
	borrowed *Object // what is called in place of it, once needed
}

// regexpLiteral is what newRegExpFromLiteral has made of a pattern of the
// code before.
type regexpLiteral struct {
	pattern, flags *String
	ext            *objExt
}

func (r *Runtime) newRegExpFromLiteral(pattern, flags *String) *Object {
	return r.newRegExpOf(r.regexpLiteralExt(pattern, flags))
}

func (r *Runtime) regexpLiteralExt(pattern, flags *String) *objExt {
	r.need(lazyRegExp)
	l := &r.realm.regexpLiterals[uintptr(unsafe.Pointer(pattern))>>5%uintptr(len(realm{}.regexpLiterals))]
	if l.pattern != pattern || l.flags != flags {
		re := r.compileRegExp(pattern, flags.String())
		shared := &struct {
			x    objExt
			data regexpData
		}{data: newRegexpData(re, pattern, flags.String())}
		shared.data.realm, shared.data.legacy = r.realm, true
		shared.x.internal = &shared.data
		*l = regexpLiteral{pattern, flags, &shared.x}
	}
	return l.ext
}

// Each evaluation has its own identity and lastIndex. The compiled
// expression can live longer than its entry in regexpLiterals.
func (r *Runtime) newRegExpOf(ext *objExt) *Object {
	p := &withValues[Object, [1]Value]{}
	p.buf[0] = Number(0)
	p.head = Object{shape: r.regexpInstShape, proto: r.regexpProto, class: classRegExp, flags: objExtensible,
		slots: p.buf[:], ext: ext, sharedExt: true}
	return &p.head
}

func (r *Runtime) thisRegExp(v Value, method string) (*Object, *regexpData) {
	if v.IsObject() {
		if d, ok := v.obj().internal().(*regexpData); ok {
			return v.obj(), d
		}
	}
	panic(r.newTypeError("Method RegExp.prototype.%s called on incompatible receiver %s", method, r.noSideEffectsToString(v)))
}

func (r *Runtime) initRegExp() {
	proto := r.newObjectProto(r.objectProto, classObject)
	r.regexpProto = proto
	ctor := r.newNativeCtor("RegExp", 2, func(r *Runtime, this Value, args []Value) Value {
		return r.regexpConstruct(args, nil)
	}, func(r *Runtime, args []Value, nt *Object) Value {
		return r.regexpConstruct(args, nt)
	}, proto)
	r.regexpCtor = ctor
	r.defineGlobalBuiltin(r.atoms.internGo("RegExp"), objVal(ctor))
	r.defineSpecies(ctor)
	r.initLegacyRegExp(ctor)
	r.defineFunc(ctor, "escape", 1, func(r *Runtime, this Value, args []Value) Value {
		v := arg(args, 0)
		if !v.IsString() {
			panic(r.newTypeError("RegExp.escape requires a string"))
		}
		return strVal(regexpEscape(v.str()))
	})

	r.regexpExecFn = r.defineFunc(proto, "exec", 1, func(r *Runtime, this Value, args []Value) Value {
		o, d := r.thisRegExp(this, "exec")
		s := r.toString(arg(args, 0))
		if o.shape == r.regexpInstShape && o.slots[0].IsNumber() && o.internal() == d {
			return r.fastMatch(o, d, s)
		}
		return r.regexpBuiltinExec(o, s)
	})
	r.realm.regexpCalls[regexpExec].fn = r.regexpExecFn
	r.realm.regexpCalls[regexpTest].fn = r.defineFunc(proto, "test", 1, func(r *Runtime, this Value, args []Value) Value {
		if !this.IsObject() {
			panic(r.newTypeError("Method RegExp.prototype.test called on incompatible receiver %s", r.noSideEffectsToString(this)))
		}
		s := r.toString(arg(args, 0))
		if d := r.plainRegExp(this.obj()); d != nil {
			return Bool(r.fastExec(this.obj(), d, s) != nil)
		}
		res := r.regexpExec(this.obj(), s)
		return Bool(!res.IsNull())
	})
	r.defineFunc(proto, "toString", 0, func(r *Runtime, this Value, args []Value) Value {
		if !this.IsObject() {
			panic(r.newTypeError("Method RegExp.prototype.toString called on incompatible receiver %s", r.noSideEffectsToString(this)))
		}
		o := this.obj()
		src := r.toString(r.get(o, atomSource, this))
		fl := r.toString(r.get(o, atomFlags, this))
		var b stringBuilder
		b.writeUnit('/')
		b.writeString(src)
		b.writeUnit('/')
		b.writeString(fl)
		return strVal(b.String())
	})
	r.defineFunc(proto, "compile", 2, func(r *Runtime, this Value, args []Value) Value {
		o, od := r.thisRegExp(this, "compile")
		if od.realm != r.realm || !od.legacy {
			panic(r.newTypeError("RegExp.prototype.compile called on a RegExp of another realm or a subclass"))
		}
		p, f := arg(args, 0), arg(args, 1)
		if p.IsObject() {
			if pd, ok := p.obj().internal().(*regexpData); ok {
				if !f.IsUndefined() {
					panic(r.newTypeError("flags must be undefined when pattern is a RegExp"))
				}
				p = strVal(pd.source)
				f = StringValue(pd.flags)
			}
		}
		r.regexpInitialize(o, p, f)
		return this
	})
	flagGetter := func(name string, ch byte) {
		r.defineGetter(proto, r.atoms.internGo(name), name, func(r *Runtime, this Value, args []Value) Value {
			if !this.IsObject() {
				panic(r.newTypeError("RegExp.prototype.%s getter called on non-object", name))
			}
			d, ok := this.obj().internal().(*regexpData)
			if !ok {
				if this.obj() == r.regexpProto {
					return Undefined
				}
				panic(r.newTypeError("RegExp.prototype.%s getter called on incompatible receiver", name))
			}
			return Bool(strings.IndexByte(d.flags, ch) >= 0)
		}, nil)
	}
	flagGetter("dotAll", 's')
	flagGetter("global", 'g')
	flagGetter("hasIndices", 'd')
	flagGetter("ignoreCase", 'i')
	flagGetter("multiline", 'm')
	flagGetter("sticky", 'y')
	flagGetter("unicode", 'u')
	flagGetter("unicodeSets", 'v')
	r.defineGetter(proto, atomFlags, "flags", func(r *Runtime, this Value, args []Value) Value {
		if !this.IsObject() {
			panic(r.newTypeError("RegExp.prototype.flags getter called on non-object"))
		}
		o := this.obj()
		var b []byte
		for _, f := range []struct {
			name string
			ch   byte
		}{{"hasIndices", 'd'}, {"global", 'g'}, {"ignoreCase", 'i'}, {"multiline", 'm'}, {"dotAll", 's'}, {"unicode", 'u'}, {"unicodeSets", 'v'}, {"sticky", 'y'}} {
			if toBoolean(r.get(o, r.atoms.internGo(f.name), this)) {
				b = append(b, f.ch)
			}
		}
		return StringValue(string(b))
	}, nil)
	r.defineGetter(proto, atomSource, "source", func(r *Runtime, this Value, args []Value) Value {
		if !this.IsObject() {
			panic(r.newTypeError("RegExp.prototype.source getter called on non-object"))
		}
		d, ok := this.obj().internal().(*regexpData)
		if !ok {
			if this.obj() == r.regexpProto {
				return StringValue("(?:)")
			}
			panic(r.newTypeError("RegExp.prototype.source getter called on incompatible receiver"))
		}
		return strVal(escapeRegExpPattern(d.source))
	}, nil)

	r.defineFuncSym(proto, symMatch, "[Symbol.match]", 1, func(r *Runtime, this Value, args []Value) Value {
		if !this.IsObject() {
			panic(r.newTypeError("RegExp.prototype[Symbol.match] called on non-object"))
		}
		rx := this.obj()
		s := r.toString(arg(args, 0))
		if d := r.fastRegExp(rx); d != nil {
			return r.matchFast(rx, d, s)
		}
		flags := r.toString(r.get(rx, atomFlags, this)).String()
		if !strings.Contains(flags, "g") {
			return r.regexpExec(rx, s)
		}
		fullUnicode := strings.ContainsAny(flags, "uv")
		r.setLastIndex(rx, 0)
		var vals []Value
		for {
			res := r.regexpExec(rx, s)
			if res.IsNull() {
				if len(vals) == 0 {
					return Null
				}
				return objVal(r.newArrayFrom(vals))
			}
			m := r.toString(r.getIdx(res.obj(), 0))
			vals = append(vals, strVal(m))
			if m.Len() == 0 {
				li := r.toLength(r.get(rx, atomLastIndex, this))
				r.setLastIndex(rx, advanceStringIndex(s, li, fullUnicode))
			}
		}
	})
	r.defineFuncSym(proto, symMatchAll, "[Symbol.matchAll]", 1, func(r *Runtime, this Value, args []Value) Value {
		if !this.IsObject() {
			panic(r.newTypeError("RegExp.prototype[Symbol.matchAll] called on non-object"))
		}
		rx := this.obj()
		s := r.toString(arg(args, 0))
		c := r.speciesConstructor(rx, r.regexpCtor)
		flags := r.toString(r.get(rx, atomFlags, this))
		matcher := r.construct(c, []Value{this, strVal(flags)}, nil).obj()
		li := r.toLength(r.get(rx, atomLastIndex, this))
		r.setLastIndex(matcher, li)
		fs := flags.String()
		it := r.newObjectProto(r.regexpStringIteratorProto, classIterator)
		it.extend().internal = &regexpStringIter{rx: matcher, s: s, global: strings.Contains(fs, "g"), unicode: strings.ContainsAny(fs, "uv")}
		return objVal(it)
	})
	rsip := r.newObjectProto(r.iteratorProto, classObject)
	r.regexpStringIteratorProto = rsip
	r.setOwn(rsip, symToStringTag, StringValue("RegExp String Iterator"), propConfigurable)
	r.defineNext(rsip, 0, func(r *Runtime, this, _ Value) (Value, stepKind) {
		var it *regexpStringIter
		if this.IsObject() {
			it, _ = this.obj().internal().(*regexpStringIter)
		}
		if it == nil {
			panic(r.newTypeError("not a RegExp String Iterator"))
		}
		if it.done {
			return Undefined, stepDone
		}
		res := r.regexpExec(it.rx, it.s)
		if res.IsNull() {
			it.done = true
			return Undefined, stepDone
		}
		if !it.global {
			it.done = true
			return res, stepValue
		}
		m := r.toString(r.getIdx(res.obj(), 0))
		if m.Len() == 0 {
			li := r.toLength(r.get(it.rx, atomLastIndex, objVal(it.rx)))
			r.setLastIndex(it.rx, advanceStringIndex(it.s, li, it.unicode))
		}
		return res, stepValue
	})
	r.defineFuncSym(proto, symReplace, "[Symbol.replace]", 2, func(r *Runtime, this Value, args []Value) Value {
		if !this.IsObject() {
			panic(r.newTypeError("RegExp.prototype[Symbol.replace] called on non-object"))
		}
		s := r.toString(arg(args, 0))
		return strVal(r.regexpReplace(this.obj(), r.fastRegExp(this.obj()), s, arg(args, 1)))
	})
	r.defineFuncSym(proto, symSearch, "[Symbol.search]", 1, func(r *Runtime, this Value, args []Value) Value {
		if !this.IsObject() {
			panic(r.newTypeError("RegExp.prototype[Symbol.search] called on non-object"))
		}
		rx := this.obj()
		s := r.toString(arg(args, 0))
		prev := r.get(rx, atomLastIndex, this)
		if !sameValue(prev, Number(0)) {
			r.setLastIndexValue(rx, Number(0))
		}
		res := r.regexpExec(rx, s)
		cur := r.get(rx, atomLastIndex, this)
		if !sameValue(cur, prev) {
			r.setLastIndexValue(rx, prev)
		}
		if res.IsNull() {
			return Int(-1)
		}
		return r.get(res.obj(), atomIndex, res)
	})
	r.defineFuncSym(proto, symSplit, "[Symbol.split]", 2, func(r *Runtime, this Value, args []Value) Value {
		if !this.IsObject() {
			panic(r.newTypeError("RegExp.prototype[Symbol.split] called on non-object"))
		}
		return r.regexpSplit(this.obj(), r.toString(arg(args, 0)), arg(args, 1))
	})
	// V8 shows String.prototype.replace, not the @@replace it calls.
	for _, sym := range []Atom{symMatch, symMatchAll, symReplace, symSearch, symSplit} {
		if i := proto.shape.find(sym); i >= 0 && proto.slots[i].IsObject() {
			hideFrame(proto.slots[i].obj(), frameUnderNative)
		}
	}
	r.snapshotRegExp()
}

// snapshotRegExp records the pristine RegExp.prototype and constructor
// for the fast paths (fastRegExp).
func (r *Runtime) snapshotRegExp() {
	proto, ctor := r.regexpProto, r.regexpCtor
	r.regexpInstShape = r.rootShape.withProp(atomLastIndex, propWritable)
	r.regexpResultShape = r.rootShape.withProp(atomIndex, propDefault).withProp(atomInput, propDefault).withProp(atomGroups, propDefault)
	r.regexpProtoShape = proto.shape
	r.regexpProtoSlots = append([]Value(nil), proto.slots...)
	r.regexpExecSlot = slices.IndexFunc(r.regexpProtoSlots, func(v Value) bool { return v.IsObject() && v.obj() == r.regexpExecFn })
	r.regexpCtorShape = ctor.shape
	r.regexpCtorSlots = append([]Value(nil), ctor.slots...)
}

// plainRegExp returns the data of rx if it is an unmodified RegExp instance
// of the current realm (only a numeric lastIndex) whose exec method is the
// original one: what test does depends on no more.
func (r *Runtime) plainRegExp(rx *Object) *regexpData {
	if rx.shape != r.regexpInstShape || rx.proto != r.regexpProto || !rx.slots[0].IsNumber() {
		return nil
	}
	if p, i := r.regexpProto, r.regexpExecSlot; p.shape != r.regexpProtoShape || p.slots[i] != r.regexpProtoSlots[i] {
		return nil
	}
	d, _ := rx.internal().(*regexpData)
	return d
}

// fastRegExp returns the data of rx when the observable steps of the
// RegExp algorithms cannot run user code: it is a plainRegExp and
// RegExp.prototype is unmodified. The callers then skip property lookups,
// the flags getters and result arrays.
func (r *Runtime) fastRegExp(rx *Object) *regexpData {
	d := r.plainRegExp(rx)
	if d == nil || !sameSlots(r.regexpProto.slots, r.regexpProtoSlots) {
		return nil
	}
	return d
}

// plainRegExpCtor says that the RegExp constructor is unmodified, which
// matters to what makes another RegExp of the same species.
func (r *Runtime) plainRegExpCtor() bool {
	c := r.regexpCtor
	return c.shape == r.regexpCtorShape && sameSlots(c.slots, r.regexpCtorSlots)
}

func sameSlots(a, b []Value) bool {
	bytes := func(v []Value) string {
		return unsafe.String((*byte)(unsafe.Pointer(unsafe.SliceData(v))), len(v)*int(unsafe.Sizeof(Undefined)))
	}
	return bytes(a) == bytes(b) // (this is much faster than one by one)
}

// newMatch allocates the array for a match with n substrings.
func (r *Runtime) newMatch(n int) (*Object, []Value) {
	switch {
	case n == 1:
		m := r.kinds.match1.zero(r)
		return m.init(m.vals[:])
	case n == 2:
		m := r.kinds.match2.zero(r)
		return m.init(m.vals[:])
	case n <= 4:
		m := r.kinds.match4.zero(r)
		return m.init(m.vals[:n:n])
	}
	return new(matchObject[[0]Value]).init(make([]Value, n))
}

type matchObject[B any] struct {
	arrayObject
	slotBuf [3]Value
	vals    B
}

func (m *matchObject[B]) init(vals []Value) (*Object, []Value) {
	m.slots, m.arr = m.slotBuf[:], vals
	return &m.Object, vals
}

// fastMatch is RegExpExec for fastRegExp objects.
func (r *Runtime) fastMatch(rx *Object, d *regexpData, s *String) Value {
	caps := r.fastExec(rx, d, s)
	if caps == nil {
		return Null
	}
	return objVal(r.matchResult(d, s, caps))
}

// matchFast is RegExp.prototype[@@match] for fastRegExp objects.
func (r *Runtime) matchFast(rx *Object, d *regexpData, s *String) Value {
	if !d.global {
		return r.fastMatch(rx, d, s)
	}
	rx.slots[0] = Number(0)
	var vals []Value
	for {
		caps := r.fastExec(rx, d, s)
		if caps == nil {
			break
		}
		vals = append(vals, strVal(r.substr(s, caps[0], caps[1])))
		if caps[0] == caps[1] {
			rx.slots[0] = Number(float64(advanceStringIndex(s, int64(caps[1]), d.fullUnicode)))
		}
	}
	if len(vals) == 0 {
		return Null
	}
	return objVal(r.newArrayFrom(vals))
}

// fastExec is RegExpBuiltinExec for fastRegExp objects, returning the
// capture array (valid until the next match) instead of a result object.
func (r *Runtime) fastExec(rx *Object, d *regexpData, s *String) []int {
	li := 0
	if d.global || d.sticky {
		f := rx.slots[0].num()
		switch {
		case f >= float64(s.Len())+1:
			rx.slots[0] = Number(0)
			return nil
		case f > 0:
			li = int(f)
		}
	}
	caps := r.regexpMatch(d, s, li, d.sticky)
	if d.global || d.sticky {
		if caps == nil {
			rx.slots[0] = Number(0)
		} else {
			rx.slots[0] = Number(float64(caps[1]))
		}
	}
	if caps != nil {
		r.legacyUpdate(d, s, caps)
	}
	return caps
}

type regexpStringIter struct {
	rx      *Object
	s       *String
	global  bool
	unicode bool
	done    bool
}

func (r *Runtime) regexpConstruct(args []Value, nt *Object) Value {
	pattern, flags := arg(args, 0), arg(args, 1)
	patternIsRegExp := isRegExp(r, pattern)
	if nt == nil {
		nt = r.regexpCtor
		if patternIsRegExp && flags.IsUndefined() {
			pc := r.get(pattern.obj(), atomConstructor, pattern)
			if pc.IsObject() && pc.obj() == nt {
				return pattern
			}
		}
	}
	var p, f Value
	if pattern.IsObject() {
		if pd, ok := pattern.obj().internal().(*regexpData); ok {
			p = strVal(pd.source)
			if flags.IsUndefined() {
				f = StringValue(pd.flags)
			} else {
				f = flags
			}
			return objVal(r.regexpInitialize(r.regexpAlloc(nt), p, f))
		}
	}
	if patternIsRegExp {
		p = r.get(pattern.obj(), atomSource, pattern)
		if flags.IsUndefined() {
			f = r.get(pattern.obj(), atomFlags, pattern)
		} else {
			f = flags
		}
	} else {
		p, f = pattern, flags
	}
	return objVal(r.regexpInitialize(r.regexpAlloc(nt), p, f))
}

func (r *Runtime) setLastIndex(o *Object, n int64) {
	r.setLastIndexValue(o, Number(float64(n)))
}

func (r *Runtime) setLastIndexValue(o *Object, v Value) {
	if !r.set(o, atomLastIndex, v, objVal(o)) {
		panic(r.newTypeError("cannot assign to read only property 'lastIndex'"))
	}
}

// advanceStringIndex implements §22.2.7.3 AdvanceStringIndex.
func advanceStringIndex(s *String, i int64, unicode bool) int64 {
	if !unicode || i+1 >= int64(s.Len()) {
		return i + 1
	}
	_, n := s.codePointAt(int(i))
	return i + int64(n)
}

// regexpExec implements §22.2.7.1 RegExpExec.
func (r *Runtime) regexpExec(rx *Object, s *String) Value {
	exec := r.get(rx, atomExec, objVal(rx))
	if exec.isCallable() {
		if exec.IsObject() && exec.obj() == r.regexpExecFn {
			if _, ok := rx.internal().(*regexpData); ok {
				return r.regexpBuiltinExec(rx, s)
			}
		}
		res := r.call(exec, objVal(rx), strVal(s))
		if !res.IsObject() && !res.IsNull() {
			panic(r.newTypeError("exec result must be an object or null"))
		}
		return res
	}
	if _, ok := rx.internal().(*regexpData); !ok {
		panic(r.newTypeError("RegExp exec method called on incompatible receiver"))
	}
	return r.regexpBuiltinExec(rx, s)
}

// regexpBuiltinExec implements §22.2.7.2 RegExpBuiltinExec.
func (r *Runtime) regexpBuiltinExec(rx *Object, s *String) Value {
	li := r.toLength(r.get(rx, atomLastIndex, objVal(rx)))
	// Converting lastIndex can call compile and replace both pattern and flags.
	d := rx.internal().(*regexpData)
	global, sticky := d.global, d.sticky
	if !global && !sticky {
		li = 0
	}
	if li > int64(s.Len()) {
		if global || sticky {
			r.setLastIndex(rx, 0)
		}
		return Null
	}
	caps := r.regexpMatch(d, s, int(li), sticky)
	if caps == nil {
		if global || sticky {
			r.setLastIndex(rx, 0)
		}
		return Null
	}
	if global || sticky {
		r.setLastIndex(rx, int64(caps[1]))
	}
	r.legacyUpdate(d, s, caps)
	return objVal(r.matchResult(d, s, caps))
}

// matchResult makes the array that exec returns for a match.
func (r *Runtime) matchResult(d *regexpData, s *String, caps []int) *Object {
	n := d.re.NumGroups()
	a, vals := r.newMatch(n + 1)
	for i := range vals {
		if caps[2*i] >= 0 {
			vals[i] = strVal(r.substr(s, caps[2*i], caps[2*i+1]))
		}
	}
	a.shape, a.proto, a.class, a.flags = r.regexpResultShape, r.arrayProto, classArray, objExtensible|objFastArray
	a.slots[0], a.slots[1] = Number(float64(caps[0])), strVal(s)
	if !d.named && !d.hasIndices {
		return a
	}
	names := d.re.GroupNames()
	groups := Undefined
	if d.re.HasNamedGroups() {
		g := r.newObjectProto(nil, classObject)
		for i := 1; i <= n; i++ {
			if names[i] == "" {
				continue
			}
			k := r.atoms.internGo(names[i])
			if vals[i].IsUndefined() {
				if _, has := r.getOwnProperty(g, k); has {
					continue // duplicate named group that did not participate
				}
			}
			r.createDataProperty(g, k, vals[i])
		}
		groups = objVal(g)
	}
	a.slots[2] = groups
	if d.hasIndices {
		ind := make([]Value, n+1)
		var gi *Object
		if d.re.HasNamedGroups() {
			gi = r.newObjectProto(nil, classObject)
		}
		for i := 0; i <= n; i++ {
			if caps[2*i] >= 0 {
				ind[i] = objVal(r.newArrayFrom([]Value{Number(float64(caps[2*i])), Number(float64(caps[2*i+1]))}))
			}
			if gi != nil && i > 0 && names[i] != "" {
				k := r.atoms.internGo(names[i])
				if ind[i].IsUndefined() {
					if _, has := r.getOwnProperty(gi, k); has {
						continue
					}
				}
				r.createDataProperty(gi, k, ind[i])
			}
		}
		ia := r.newArrayFrom(ind)
		if gi != nil {
			r.createDataProperty(ia, atomGroups, objVal(gi))
		} else {
			r.createDataProperty(ia, atomGroups, Undefined)
		}
		r.createDataProperty(a, r.atoms.internGo("indices"), objVal(ia))
	}
	return a
}

// regexpReplace implements §22.2.6.11 RegExp.prototype[@@replace]. d is what
// fastRegExp returned for rx.
func (r *Runtime) regexpReplace(rx *Object, d *regexpData, s *String, replaceValue Value) *String {
	n := s.Len()
	functional := replaceValue.isCallable()
	var replStr *String
	if !functional {
		if replaceValue.IsObject() && d != nil {
			// (converting it may modify anything)
			replStr = r.toString(replaceValue)
			d = r.fastRegExp(rx)
		} else {
			replStr = r.toString(replaceValue)
		}
	}
	if d != nil {
		return r.fastReplace(rx, d, s, replaceValue, replStr)
	}
	flags := r.toString(r.get(rx, atomFlags, objVal(rx))).String()
	global := strings.Contains(flags, "g")
	fullUnicode := false
	if global {
		fullUnicode = strings.ContainsAny(flags, "uv")
		r.setLastIndex(rx, 0)
	}
	var results []*Object
	for {
		res := r.regexpExec(rx, s)
		if res.IsNull() {
			break
		}
		results = append(results, res.obj())
		if !global {
			break
		}
		m := r.toString(r.getIdx(res.obj(), 0))
		if m.Len() == 0 {
			li := r.toLength(r.get(rx, atomLastIndex, objVal(rx)))
			r.setLastIndex(rx, advanceStringIndex(s, li, fullUnicode))
		}
	}
	var b stringBuilder
	nextPos := 0
	for _, res := range results {
		nCaps := r.lengthOf(res) - 1
		if nCaps < 0 {
			nCaps = 0
		}
		matched := r.toString(r.getIdx(res, 0))
		pos := int(max(min(r.toIntegerOrInfinity(r.get(res, atomIndex, objVal(res))), float64(n)), 0))
		caps := make([]Value, nCaps)
		for i := int64(1); i <= nCaps; i++ {
			c := r.getIdx(res, i)
			if !c.IsUndefined() {
				c = strVal(r.toString(c))
			}
			caps[i-1] = c
		}
		named := r.get(res, atomGroups, objVal(res))
		var repl *String
		if functional {
			cargs := make([]Value, 0, len(caps)+4)
			cargs = append(cargs, strVal(matched))
			cargs = append(cargs, caps...)
			cargs = append(cargs, Number(float64(pos)), strVal(s))
			if !named.IsUndefined() {
				cargs = append(cargs, named)
			}
			repl = r.toString(r.call(replaceValue, Undefined, cargs...))
		} else {
			if !named.IsUndefined() {
				named = objVal(r.toObject(named))
			}
			repl = r.getSubstitution(matched, s, pos, caps, named, replStr)
		}
		if pos >= nextPos {
			r.room(&b, pos-nextPos+repl.Len())
			b.writeRange(s, nextPos, pos)
			b.writeString(repl)
			nextPos = pos + matched.Len()
		}
	}
	r.room(&b, n-nextPos)
	b.writeRange(s, nextPos, n)
	return b.String()
}

// regexpSplit implements §22.2.6.14 RegExp.prototype[@@split].
func (r *Runtime) regexpSplit(rx *Object, s *String, limit Value) Value {
	if d := r.fastRegExp(rx); d != nil && r.plainRegExpCtor() && (limit.IsUndefined() || limit.IsNumber()) {
		lim := uint32(0xffffffff)
		if !limit.IsUndefined() {
			lim = r.toUint32(limit)
		}
		if lim == 0 {
			return objVal(r.newArrayFrom([]Value{}))
		}
		return r.fastSplit(d, s, lim)
	}
	c := r.speciesConstructor(rx, r.regexpCtor)
	flags := r.toString(r.get(rx, atomFlags, objVal(rx))).String()
	unicodeMatching := strings.ContainsAny(flags, "uv")
	newFlags := flags
	if !strings.Contains(flags, "y") {
		newFlags += "y"
	}
	splitter := r.construct(c, []Value{objVal(rx), StringValue(newFlags)}, nil).obj()
	var vals []Value
	lim := uint32(0xffffffff)
	if !limit.IsUndefined() {
		lim = r.toUint32(limit)
	}
	if lim == 0 {
		return objVal(r.newArrayFrom([]Value{}))
	}
	size := s.Len()
	if size == 0 {
		z := r.regexpExec(splitter, s)
		if !z.IsNull() {
			return objVal(r.newArrayFrom([]Value{}))
		}
		return objVal(r.newArrayFrom([]Value{strVal(s)}))
	}
	// fast path for builtin exec: use the matcher directly
	p := 0
	q := p
	for q < size {
		r.setLastIndex(splitter, int64(q))
		z := r.regexpExec(splitter, s)
		if z.IsNull() {
			q = int(advanceStringIndex(s, int64(q), unicodeMatching))
			continue
		}
		e := int(min(r.toLength(r.get(splitter, atomLastIndex, objVal(splitter))), int64(size)))
		if e == p {
			q = int(advanceStringIndex(s, int64(q), unicodeMatching))
			continue
		}
		vals = append(vals, strVal(s.Substring(p, q)))
		if uint32(len(vals)) == lim {
			return objVal(r.newArrayFrom(vals))
		}
		p = e
		zo := z.obj()
		nCaps := r.lengthOf(zo) - 1
		for i := int64(1); i <= nCaps; i++ {
			vals = append(vals, r.getIdx(zo, i))
			if uint32(len(vals)) == lim {
				return objVal(r.newArrayFrom(vals))
			}
		}
		q = p
	}
	vals = append(vals, strVal(r.substr(s, p, size)))
	return objVal(r.newArrayFrom(vals))
}

// escapeRegExpPattern implements §22.2.6.13.1 EscapeRegExpPattern.
func escapeRegExpPattern(src *String) *String {
	if src.Len() == 0 {
		return asciiString("(?:)")
	}
	var b stringBuilder
	inClass := false
	n := src.Len()
	first := 0
	for i := 0; i < n; i++ {
		at, c := i, src.At(i)
		if c == '\\' && i+1 < n {
			i++
			c = src.At(i)
			if c != '\n' && c != '\r' && c != 0x2028 && c != 0x2029 {
				continue
			}
		}
		var escaped string
		switch c {
		case '[':
			inClass = true
		case ']':
			inClass = false
		case '/':
			if !inClass {
				escaped = "\\/"
			}
		case '\n':
			escaped = "\\n"
		case '\r':
			escaped = "\\r"
		case 0x2028:
			escaped = "\\u2028"
		case 0x2029:
			escaped = "\\u2029"
		}
		if escaped != "" {
			b.writeRange(src, first, at)
			b.writeASCII(escaped)
			first = i + 1
		}
	}
	if first == 0 {
		return src
	}
	b.writeRange(src, first, n)
	return b.String()
}

// regexpEscape implements RegExp.escape (ES2025 §22.2.5.1).
func regexpEscape(s *String) *String {
	var b stringBuilder
	n := s.Len()
	for i := 0; i < n; i++ {
		c, w := s.codePointAt(i)
		if i == 0 && (c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			b.writeASCII("\\x")
			b.writeASCII(strings.ToLower(hex2(int(c))))
			continue
		}
		switch {
		case strings.ContainsRune("^$\\.*+?()[]{}|/", c):
			b.writeUnit('\\')
			b.writeRune(c)
		case strings.ContainsRune(",-=<>#&!%:;@~'`\"", c):
			b.writeASCII("\\x")
			b.writeASCII(hex2(int(c)))
		case c == '\t':
			b.writeASCII("\\t")
		case c == '\n':
			b.writeASCII("\\n")
		case c == '\v':
			b.writeASCII("\\v")
		case c == '\f':
			b.writeASCII("\\f")
		case c == '\r':
			b.writeASCII("\\r")
		case c == ' ' || c == 0xa0 || c == 0x1680 || (c >= 0x2000 && c <= 0x200a) || c == 0x2028 || c == 0x2029 || c == 0x202f || c == 0x205f || c == 0x3000 || c == 0xfeff:
			if c <= 0xff {
				b.writeASCII("\\x")
				b.writeASCII(hex2(int(c)))
			} else {
				b.writeASCII("\\u")
				b.writeASCII(hex4(int(c)))
			}
		case c >= 0xd800 && c <= 0xdfff:
			b.writeASCII("\\u")
			b.writeASCII(hex4(int(c)))
		default:
			b.writeRune(c)
		}
		i += w - 1
	}
	return b.String()
}

func hex2(v int) string {
	const h = "0123456789abcdef"
	return string([]byte{h[v>>4&15], h[v&15]})
}

func hex4(v int) string { return hex2(v>>8) + hex2(v&0xff) }

// regexpMatch runs re on s from index start with the runtime's machine.
// The capture array is only valid until the next match.
func (r *Runtime) regexpMatch(d *regexpData, s *String, start int, sticky bool) []int {
	if r.reMachine == nil {
		r.reMachine = &regexp.Machine{Interpret: r.jit.off}
	}
	s.flatten()
	if !s.isWide() {
		return r.reMachine.Exec(d.re, s.ascii(), nil, start, sticky, r.checkFn)
	}
	// The Unicode matcher starts at a code point boundary even if the
	// requested UTF-16 offset is in the middle of a surrogate pair.
	if d.fullUnicode && start > 0 && start < s.Len() {
		if _, width := s.codePointAt(start - 1); width == 2 {
			start--
		}
	}
	return r.reMachine.Exec(d.re, "", s.units(), start, sticky, r.checkFn)
}

// fastReplace is RegExp.prototype[@@replace] for fastRegExp objects: all
// matches are found first (as the specification requires), then the
// replacements are computed without result objects.
func (r *Runtime) fastReplace(rx *Object, d *regexpData, s *String, replaceValue Value, replStr *String) *String {
	ng := d.re.NumGroups()
	stride := 2 * (ng + 1)
	var local [64]int
	buf := local[:0]
	if d.global {
		rx.slots[0] = Number(0)
	}
	for {
		caps := r.fastExec(rx, d, s)
		if caps == nil {
			break
		}
		buf = append(buf, caps...)
		if !d.global {
			break
		}
		if caps[0] == caps[1] {
			rx.slots[0] = Number(float64(advanceStringIndex(s, int64(caps[1]), d.fullUnicode)))
		}
	}
	if len(buf) == 0 {
		return s
	}
	n := s.Len()
	hasNamed := d.named
	simple := replStr != nil && replStr.IndexOf(dollarString, 0) < 0
	// an ordinary function cannot retain its argument slice (arguments
	// objects and rest parameters copy it)
	reusableArgs := false
	if replStr == nil {
		if cl := replaceValue.obj().closure(); cl != nil && !cl.code.isGen && !cl.code.isAsync {
			reusableArgs = true
		}
	}
	var args []Value
	if !simple {
		args = make([]Value, 0, ng+4)
	}
	var b stringBuilder
	if simple {
		b.grow(min(n+(len(buf)/stride)*replStr.Len(), maxStringLength))
	} else {
		b.grow(n + n/4)
	}
	nextPos := 0
	for k := 0; k+stride <= len(buf); k += stride {
		c := buf[k : k+stride]
		pos := c[0]
		var repl *String
		if simple {
			repl = replStr
		} else {
			matched := r.substr(s, c[0], c[1])
			args = append(args[:0], strVal(matched))
			for i := 1; i <= ng; i++ {
				if c[2*i] >= 0 {
					args = append(args, strVal(r.substr(s, c[2*i], c[2*i+1])))
				} else {
					args = append(args, Undefined)
				}
			}
			named := Undefined
			if hasNamed {
				named = r.namedGroups(d, args)
			}
			if replStr == nil {
				args = append(args, Number(float64(pos)), strVal(s))
				if hasNamed {
					args = append(args, named)
				}
				cargs := args
				if !reusableArgs {
					args = make([]Value, 0, ng+4) // the callee may keep its arguments
				}
				repl = r.toString(r.call(replaceValue, Undefined, cargs...))
			} else {
				repl = r.getSubstitution(matched, s, pos, args[1:1+ng], named, replStr)
			}
		}
		if pos >= nextPos {
			r.room(&b, pos-nextPos+repl.Len())
			b.writeRange(s, nextPos, pos)
			b.writeString(repl)
			nextPos = c[1]
		}
	}
	r.room(&b, n-nextPos)
	b.writeRange(s, nextPos, n)
	return b.String()
}

var dollarString = sharedString("$")

// namedGroups builds the groups object of a match from its capture
// values (vals[i] is group i).
func (r *Runtime) namedGroups(d *regexpData, vals []Value) Value {
	names := d.re.GroupNames()
	g := r.newObjectProto(nil, classObject)
	for i := 1; i < len(names) && i < len(vals); i++ {
		if names[i] == "" {
			continue
		}
		k := r.atoms.internGo(names[i])
		if vals[i].IsUndefined() {
			if _, has := r.getOwnProperty(g, k); has {
				continue // duplicate named group that did not participate
			}
		}
		r.createDataProperty(g, k, vals[i])
	}
	return objVal(g)
}

// fastSplit is RegExp.prototype[@@split] for fastRegExp objects: instead
// of a sticky splitter tried at every index, the matcher searches.
func (r *Runtime) fastSplit(d *regexpData, s *String, lim uint32) Value {
	size := s.Len()
	if size == 0 {
		if caps := r.regexpMatch(d, s, 0, true); caps != nil {
			r.legacyUpdate(d, s, caps)
			return objVal(r.newArrayFrom([]Value{}))
		}
		return objVal(r.newArrayOf([]Value{strVal(s)}))
	}
	ng := d.re.NumGroups()
	p, q := 0, 0
	vals := gathered{units: size}
	for q < size {
		caps := r.regexpMatch(d, s, q, false)
		if caps == nil || caps[0] >= size {
			break
		}
		r.legacyUpdate(d, s, caps)
		q = caps[0]
		e := min(caps[1], size)
		if e == p {
			q = int(advanceStringIndex(s, int64(q), d.fullUnicode))
			continue
		}
		if vals.add(strVal(r.substr(s, p, q)), q) == lim {
			return objVal(vals.array(r))
		}
		for i := 1; i <= ng; i++ {
			v := Undefined
			if caps[2*i] >= 0 {
				v = strVal(r.substr(s, caps[2*i], caps[2*i+1]))
			}
			if vals.add(v, q) == lim {
				return objVal(vals.array(r))
			}
		}
		p = e
		q = p
	}
	vals.add(strVal(r.substr(s, p, size)), size)
	return objVal(vals.array(r))
}

// gathered are the values that a string of so many units is split into: an
// array of them is a single allocation if there are few.
type gathered struct {
	units int
	n     int
	few   [16]Value
	many  []Value
}

// add adds v, where the string is split up to at, and returns how many there
// are.
func (g *gathered) add(v Value, at int) uint32 {
	if g.n < len(g.few) {
		g.few[g.n] = v
	} else {
		g.addMany(v, at)
	}
	g.n++
	return uint32(g.n)
}

func (g *gathered) addMany(v Value, at int) {
	was := g.many
	if was == nil {
		was = g.few[:]
	}
	if n := len(was); g.many == nil || n == cap(was) {
		// as many as there will be if the rest is like what was before
		more := make([]Value, n, min(max(int(float64(n)*float64(g.units)/float64(max(at, 1))), n)+n/8+2, 4*n))
		copy(more, was)
		g.many = more
	}
	g.many = append(g.many, v)
}

func (g *gathered) array(r *Runtime) *Object {
	if g.n > len(g.few) {
		return r.newArrayFrom(g.many)
	}
	return r.newArrayOf(g.few[:g.n])
}

// substr is s.Substring that reuses the cached one-unit strings.
func (r *Runtime) substr(s *String, i, j int) *String {
	if j-i == 1 {
		return r.charString(s.At(i))
	}
	return s.Substring(i, j)
}
