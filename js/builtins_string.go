package js

import (
	"math"
	"strings"
	"unicode/utf16"

	"github.com/adrianliechti/scout/internal/uni"
)

// String builtins (§22.1) and String exotic objects (§10.4.3).

type stringExotic struct{ baseExotic }

func (r *Runtime) newStringObject(s *String, proto *Object) *Object {
	o := newExtObject(Object{shape: r.exoticRoot, proto: proto, class: classString, flags: objExtensible}, objExt{internal: strVal(s), exotic: stringExotic{}})
	r.addProp(o, atomLength, Number(float64(s.Len())), 0)
	return o
}

func stringOf(o *Object) *String { return o.internal().(Value).str() }

func (stringExotic) getOwnProperty(r *Runtime, o *Object, key Atom) (PropertyDescriptor, bool) {
	if key.isIndex() {
		s := stringOf(o)
		if i := int(key.index()); i < s.Len() {
			return dataDesc(strVal(r.charString(s.At(i))), propEnumerable), true
		}
	}
	return r.ordinaryGetOwnProperty(o, key)
}

func (e stringExotic) defineOwnProperty(r *Runtime, o *Object, key Atom, d *PropertyDescriptor) bool {
	if key.isIndex() {
		s := stringOf(o)
		if i := int(key.index()); i < s.Len() {
			cur := dataDesc(strVal(r.charString(s.At(i))), propEnumerable)
			return r.validateAndApplyPropertyDescriptor(nil, key, false, d, cur, true)
		}
	}
	return r.ordinaryDefineOwnProperty(o, key, d)
}

func (e stringExotic) hasProperty(r *Runtime, o *Object, key Atom) bool {
	if key.isIndex() && int(key.index()) < stringOf(o).Len() {
		return true
	}
	return r.ordinaryHasProperty(o, key)
}

func (e stringExotic) get(r *Runtime, o *Object, key Atom, receiver Value) Value {
	if key.isIndex() {
		s := stringOf(o)
		if i := int(key.index()); i < s.Len() {
			return strVal(r.charString(s.At(i)))
		}
	}
	return r.ordinaryGet(o, key, receiver)
}

func (e stringExotic) set(r *Runtime, o *Object, key Atom, v, receiver Value) bool {
	if key.isIndex() && int(key.index()) < stringOf(o).Len() {
		return false
	}
	return r.ordinarySet(o, key, v, receiver)
}

func (e stringExotic) deleteProperty(r *Runtime, o *Object, key Atom) bool {
	if key.isIndex() && int(key.index()) < stringOf(o).Len() {
		return false
	}
	return r.ordinaryDelete(o, key)
}

func (e stringExotic) ownKeys(r *Runtime, o *Object) []Atom {
	n := stringOf(o).Len()
	keys := make([]Atom, 0, n+len(o.shape.entries))
	for i := 0; i < n; i++ {
		keys = append(keys, indexAtom(uint32(i)))
	}
	for _, k := range r.ordinaryOwnPropertyKeys(o) {
		if k.isIndex() && int(k.index()) < n {
			continue
		}
		keys = append(keys, k)
	}
	return keys
}

// thisStringValue / ToString(RequireObjectCoercible(this)).
func (r *Runtime) thisStr(this Value, method string) *String {
	if this.IsString() {
		return this.str()
	}
	if this.IsNullish() {
		panic(r.newTypeError("String.prototype.%s called on null or undefined", method))
	}
	return r.toString(this)
}

func (r *Runtime) thisStringValue(v Value) *String {
	if v.IsString() {
		return v.str()
	}
	if v.IsObject() && v.obj().class == classString {
		return stringOf(v.obj())
	}
	panic(r.newTypeError("not a string"))
}

func isRegExp(r *Runtime, v Value) bool {
	if !v.IsObject() {
		return false
	}
	m := r.get(v.obj(), symMatch, v)
	if !m.IsUndefined() {
		return toBoolean(m)
	}
	return v.obj().class == classRegExp
}

func (r *Runtime) initString() {
	proto := r.newStringObject(emptyString, r.objectProto)
	r.stringProto = proto
	ctor := r.newNativeCtor("String", 1, func(r *Runtime, this Value, args []Value) Value {
		if len(args) == 0 {
			return strVal(emptyString)
		}
		if args[0].IsSymbol() {
			return StringValue(r.symbolDescriptiveString(args[0].sym()))
		}
		return strVal(r.toString(args[0]))
	}, func(r *Runtime, args []Value, nt *Object) Value {
		s := emptyString
		if len(args) > 0 {
			s = r.toString(args[0])
		}
		return objVal(r.newStringObject(s, r.getPrototypeFromConstructor(nt, r.stringProto)))
	}, proto)
	r.setOwn(r.global, atomString, objVal(ctor), propHidden)

	intrinsicFunc(r.defineFunc(ctor, "fromCharCode", 1, func(r *Runtime, this Value, args []Value) Value {
		if len(args) == 1 {
			return strVal(r.charString(r.toUint16(args[0])))
		}
		u := make([]uint16, len(args))
		for i, a := range args {
			u[i] = r.toUint16(a)
		}
		return strVal(newStringU16(u))
	}), intrFromCharCode)
	r.defineFunc(ctor, "fromCodePoint", 1, func(r *Runtime, this Value, args []Value) Value {
		var b stringBuilder
		for _, a := range args {
			n := r.toNumber(a)
			if n != math.Trunc(n) || n < 0 || n > 0x10ffff || math.IsNaN(n) {
				panic(r.newRangeError("Invalid code point %s", r.noSideEffectsToString(a)))
			}
			b.writeRune(rune(n))
		}
		return strVal(b.String())
	})
	r.defineFunc(ctor, "raw", 1, func(r *Runtime, this Value, args []Value) Value {
		cooked := r.toObject(arg(args, 0))
		raw := r.toObject(r.get(cooked, atomRaw, objVal(cooked)))
		n := r.lengthOf(raw)
		var b stringBuilder
		for i := int64(0); i < n; i++ {
			b.writeString(r.toString(r.getIdx(raw, i)))
			if i+1 < n && int(i+1) < len(args) {
				b.writeString(r.toString(args[i+1]))
			}
		}
		return strVal(b.String())
	})

	def := func(name string, length int, fn func(s *String, args []Value) Value) {
		f := r.defineFunc(proto, name, length, func(r *Runtime, this Value, args []Value) Value {
			return fn(r.thisStr(this, name), args)
		})
		switch name {
		case "charCodeAt":
			intrinsicFunc(f, intrCharCodeAt)
		case "codePointAt":
			intrinsicFunc(f, intrCodePointAt)
		}
	}
	r.defineFunc(proto, "toString", 0, func(r *Runtime, this Value, args []Value) Value {
		return strVal(r.thisStringValue(this))
	})
	r.defineFunc(proto, "valueOf", 0, func(r *Runtime, this Value, args []Value) Value {
		return strVal(r.thisStringValue(this))
	})
	r.defineJS(proto, "String.at", 1)
	r.defineJS(proto, "String.charAt", 1)
	def("charCodeAt", 1, func(s *String, args []Value) Value {
		p := r.toIntegerOrInfinity(arg(args, 0))
		if p < 0 || p >= float64(s.Len()) {
			return nanValue
		}
		return Number(float64(s.At(int(p))))
	})
	def("codePointAt", 1, func(s *String, args []Value) Value {
		p := r.toIntegerOrInfinity(arg(args, 0))
		if p < 0 || p >= float64(s.Len()) {
			return Undefined
		}
		c, _ := s.codePointAt(int(p))
		return Number(float64(c))
	})
	def("concat", 1, func(s *String, args []Value) Value {
		for _, a := range args {
			s = r.concat(s, r.toString(a))
		}
		return strVal(s)
	})
	def("endsWith", 1, func(s *String, args []Value) Value {
		if isRegExp(r, arg(args, 0)) {
			panic(r.newTypeError("first argument must not be a regular expression"))
		}
		search := r.toString(arg(args, 0))
		end := s.Len()
		if e := arg(args, 1); !e.IsUndefined() {
			end = int(math.Max(0, math.Min(r.toIntegerOrInfinity(e), float64(s.Len()))))
		}
		start := end - search.Len()
		if start < 0 {
			return False
		}
		return Bool(s.Substring(start, end).Equals(search))
	})
	def("startsWith", 1, func(s *String, args []Value) Value {
		if isRegExp(r, arg(args, 0)) {
			panic(r.newTypeError("first argument must not be a regular expression"))
		}
		search := r.toString(arg(args, 0))
		start := int(math.Max(0, math.Min(r.toIntegerOrInfinity(arg(args, 1)), float64(s.Len()))))
		if start+search.Len() > s.Len() {
			return False
		}
		return Bool(s.Substring(start, start+search.Len()).Equals(search))
	})
	def("includes", 1, func(s *String, args []Value) Value {
		if isRegExp(r, arg(args, 0)) {
			panic(r.newTypeError("first argument must not be a regular expression"))
		}
		search := r.toString(arg(args, 0))
		start := int(math.Max(0, math.Min(r.toIntegerOrInfinity(arg(args, 1)), float64(s.Len()))))
		return Bool(s.IndexOf(search, start) >= 0)
	})
	def("indexOf", 1, func(s *String, args []Value) Value {
		search := r.toString(arg(args, 0))
		start := int(math.Max(0, math.Min(r.toIntegerOrInfinity(arg(args, 1)), float64(s.Len()))))
		return Int(int64(s.IndexOf(search, start)))
	})
	def("lastIndexOf", 1, func(s *String, args []Value) Value {
		search := r.toString(arg(args, 0))
		pos := math.Inf(1)
		if n := r.toNumber(arg(args, 1)); !math.IsNaN(n) {
			pos = r.toIntegerOrInfinity(Number(n))
		}
		start := int(math.Max(0, math.Min(pos, float64(s.Len()))))
		return Int(int64(s.LastIndexOf(search, start)))
	})
	def("isWellFormed", 0, func(s *String, args []Value) Value {
		return Bool(wellFormedU16(s.U16()))
	})
	def("toWellFormed", 0, func(s *String, args []Value) Value {
		if s.isASCII() || wellFormedU16(s.U16()) {
			return strVal(s)
		}
		u := append([]uint16(nil), s.U16()...)
		for i := 0; i < len(u); i++ {
			c := u[i]
			if c >= 0xd800 && c <= 0xdbff {
				if i+1 < len(u) && u[i+1] >= 0xdc00 && u[i+1] <= 0xdfff {
					i++
					continue
				}
				u[i] = 0xfffd
			} else if c >= 0xdc00 && c <= 0xdfff {
				u[i] = 0xfffd
			}
		}
		return strVal(newStringU16(u))
	})
	def("localeCompare", 1, func(s *String, args []Value) Value {
		t := r.toString(arg(args, 0))
		return Int(int64(r.localeCompareIntl(normalizeString(s, "NFC").String(), normalizeString(t, "NFC").String(), arg(args, 1), arg(args, 2))))
	})
	def("normalize", 0, func(s *String, args []Value) Value {
		f := "NFC"
		if a := arg(args, 0); !a.IsUndefined() {
			f = r.toString(a).String()
		}
		switch f {
		case "NFC", "NFD", "NFKC", "NFKD":
		default:
			panic(r.newRangeError("The normalization form should be one of NFC, NFD, NFKC, NFKD."))
		}
		return strVal(normalizeString(s, f))
	})
	pad := func(atStart bool) func(s *String, args []Value) Value {
		return func(s *String, args []Value) Value {
			maxLen := r.toLength(arg(args, 0))
			if maxLen <= int64(s.Len()) {
				return strVal(s)
			}
			filler := asciiString(" ")
			if f := arg(args, 1); !f.IsUndefined() {
				filler = r.toString(f)
			}
			if filler.Len() == 0 {
				return strVal(s)
			}
			fillLen := int(maxLen) - s.Len()
			if maxLen > int64(maxStringLength) {
				panic(r.newRangeError("Invalid string length"))
			}
			var b stringBuilder
			for b.len() < fillLen {
				b.writeString(filler)
			}
			fill := b.String().Substring(0, fillLen)
			if atStart {
				return strVal(concatStrings(fill, s))
			}
			return strVal(concatStrings(s, fill))
		}
	}
	def("padStart", 1, pad(true))
	def("padEnd", 1, pad(false))
	def("repeat", 1, func(s *String, args []Value) Value {
		n := r.toIntegerOrInfinity(arg(args, 0))
		if n < 0 || math.IsInf(n, 1) {
			panic(r.newRangeError("Invalid count value: %s", r.numberToString(n)))
		}
		if n == 0 || s.Len() == 0 {
			return strVal(emptyString)
		}
		if float64(s.Len())*n > float64(maxStringLength) {
			panic(r.newRangeError("Invalid string length"))
		}
		s.flatten()
		if !s.isWide() {
			return strVal(asciiString(strings.Repeat(s.ascii(), int(n))))
		}
		u := make([]uint16, 0, s.Len()*int(n))
		for i := 0; i < int(n); i++ {
			u = append(u, s.units()...)
		}
		return strVal(newStringU16(u))
	})
	def("slice", 2, func(s *String, args []Value) Value {
		n := int64(s.Len())
		from := relIndex(r, arg(args, 0), n, 0)
		to := relIndex(r, arg(args, 1), n, n)
		if from >= to {
			return strVal(emptyString)
		}
		return strVal(s.Substring(int(from), int(to)))
	})
	def("substring", 2, func(s *String, args []Value) Value {
		n := float64(s.Len())
		start := math.Max(0, math.Min(r.toIntegerOrInfinity(arg(args, 0)), n))
		end := n
		if e := arg(args, 1); !e.IsUndefined() {
			end = math.Max(0, math.Min(r.toIntegerOrInfinity(e), n))
		}
		if start > end {
			start, end = end, start
		}
		return strVal(s.Substring(int(start), int(end)))
	})
	def("substr", 2, func(s *String, args []Value) Value {
		n := int64(s.Len())
		start := relIndex(r, arg(args, 0), n, 0)
		l := n - start
		if e := arg(args, 1); !e.IsUndefined() {
			l = int64(math.Max(0, math.Min(r.toIntegerOrInfinity(e), float64(n-start))))
		}
		if l <= 0 {
			return strVal(emptyString)
		}
		return strVal(s.Substring(int(start), int(start+l)))
	})
	def("toLowerCase", 0, func(s *String, args []Value) Value { return strVal(r.caseConvert(s, false)) })
	def("toUpperCase", 0, func(s *String, args []Value) Value { return strVal(r.caseConvert(s, true)) })
	def("toLocaleLowerCase", 0, func(s *String, args []Value) Value { return strVal(r.localeCase(s, arg(args, 0), false)) })
	def("toLocaleUpperCase", 0, func(s *String, args []Value) Value { return strVal(r.localeCase(s, arg(args, 0), true)) })
	def("trim", 0, func(s *String, args []Value) Value { return strVal(trimString(s, 3)) })
	ts := r.defineFunc(proto, "trimStart", 0, func(r *Runtime, this Value, args []Value) Value {
		return strVal(trimString(r.thisStr(this, "trimStart"), 1))
	})
	te := r.defineFunc(proto, "trimEnd", 0, func(r *Runtime, this Value, args []Value) Value {
		return strVal(trimString(r.thisStr(this, "trimEnd"), 2))
	})
	r.setOwn(proto, r.atoms.internGo("trimLeft"), objVal(ts), propHidden)
	r.setOwn(proto, r.atoms.internGo("trimRight"), objVal(te), propHidden)
	// split/replace/match/search dispatch to Symbol methods
	r.realm.regexpCalls[regexpSplit].fn = r.defineFunc(proto, "split", 2, func(r *Runtime, this Value, args []Value) Value {
		r.requireObjectCoercible(this)
		sep, limit := arg(args, 0), arg(args, 1)
		if sep.IsObject() { // only objects are asked for Symbol.split
			if m := r.getMethod(sep, symSplit); !m.IsUndefined() {
				return r.call(m, sep, this, limit)
			}
		}
		s := r.toString(this)
		lim := uint32(math.MaxUint32)
		if !limit.IsUndefined() {
			lim = r.toUint32(limit)
		}
		sepStr := r.toString(sep)
		if lim == 0 {
			return objVal(r.newArrayFrom([]Value{}))
		}
		if sep.IsUndefined() {
			return objVal(r.newArrayFrom([]Value{strVal(s)}))
		}
		n := s.Len()
		if sepStr.Len() == 0 {
			cnt := n
			if uint32(cnt) > lim {
				cnt = int(lim)
			}
			vals := make([]Value, cnt)
			for i := 0; i < cnt; i++ {
				vals[i] = strVal(r.charString(s.At(i)))
			}
			return objVal(r.newArrayFrom(vals))
		}
		p, q := 0, s.IndexOf(sepStr, 0)
		if q < 0 {
			return objVal(r.newArrayOf([]Value{strVal(s)}))
		}
		vals := gathered{units: n}
		for ; q >= 0; q = s.IndexOf(sepStr, p) {
			if vals.add(strVal(r.substr(s, p, q)), q) == lim {
				return objVal(vals.array(r))
			}
			p = q + sepStr.Len()
		}
		vals.add(strVal(r.substr(s, p, n)), n)
		return objVal(vals.array(r))
	})
	r.realm.regexpCalls[regexpReplace].fn = r.defineFunc(proto, "replace", 2, func(r *Runtime, this Value, args []Value) Value {
		r.requireObjectCoercible(this)
		sv, rv := arg(args, 0), arg(args, 1)
		if sv.IsObject() {
			if this.IsString() {
				if d := r.fastRegExp(sv.obj()); d != nil {
					return strVal(r.regexpReplace(sv.obj(), d, this.str(), rv))
				}
			}
			if m := r.getMethod(sv, symReplace); !m.IsUndefined() {
				return r.call(m, sv, this, rv)
			}
		}
		s := r.toString(this)
		search := r.toString(sv)
		functional := rv.isCallable()
		var replStr *String
		if !functional {
			replStr = r.toString(rv)
		}
		pos := s.IndexOf(search, 0)
		if pos < 0 {
			return strVal(s)
		}
		var repl *String
		if functional {
			repl = r.toString(r.call(rv, Undefined, strVal(search), Number(float64(pos)), strVal(s)))
		} else {
			repl = r.getSubstitution(search, s, pos, nil, Undefined, replStr)
		}
		return strVal(r.concat(r.concat(s.Substring(0, pos), repl), s.Substring(pos+search.Len(), s.Len())))
	})
	r.defineFunc(proto, "replaceAll", 2, func(r *Runtime, this Value, args []Value) Value {
		r.requireObjectCoercible(this)
		sv, rv := arg(args, 0), arg(args, 1)
		if sv.IsObject() {
			if isRegExp(r, sv) {
				flags := r.get(sv.obj(), atomFlags, sv)
				r.requireObjectCoercible(flags)
				if !strings.Contains(r.toString(flags).String(), "g") {
					panic(r.newTypeError("replaceAll must be called with a global RegExp"))
				}
			}
			if m := r.getMethod(sv, symReplace); !m.IsUndefined() {
				return r.call(m, sv, this, rv)
			}
		}
		s := r.toString(this)
		search := r.toString(sv)
		functional := rv.isCallable()
		var replStr *String
		if !functional {
			replStr = r.toString(rv)
		}
		adv := max(1, search.Len())
		var positions []int
		pos := s.IndexOf(search, 0)
		for pos >= 0 {
			positions = append(positions, pos)
			if pos+adv > s.Len() {
				break
			}
			pos = s.IndexOf(search, pos+adv)
		}
		end := 0
		var b stringBuilder
		for _, p := range positions {
			var repl *String
			if functional {
				repl = r.toString(r.call(rv, Undefined, strVal(search), Number(float64(p)), strVal(s)))
			} else {
				repl = r.getSubstitution(search, s, p, nil, Undefined, replStr)
			}
			r.room(&b, p-end+repl.Len())
			b.writeString(s.Substring(end, p))
			b.writeString(repl)
			end = p + search.Len()
		}
		if end < s.Len() {
			r.room(&b, s.Len()-end)
			b.writeString(s.Substring(end, s.Len()))
		}
		return strVal(b.String())
	})
	regexpDispatch := func(name string, sym Atom, flags string) *Object {
		return r.defineFunc(proto, name, 1, func(r *Runtime, this Value, args []Value) Value {
			r.requireObjectCoercible(this)
			rx := arg(args, 0)
			if name == "match" && rx.IsObject() && this.IsString() {
				if d := r.fastRegExp(rx.obj()); d != nil {
					return r.matchFast(rx.obj(), d, this.str())
				}
			}
			if rx.IsObject() {
				if name == "matchAll" && isRegExp(r, rx) {
					fl := r.get(rx.obj(), atomFlags, rx)
					r.requireObjectCoercible(fl)
					if !strings.Contains(r.toString(fl).String(), "g") {
						panic(r.newTypeError("matchAll must be called with a global RegExp"))
					}
				}
				if m := r.getMethod(rx, sym); !m.IsUndefined() {
					return r.call(m, rx, this)
				}
			}
			s := r.toString(this)
			var pat Value = rx
			if rx.IsUndefined() {
				pat = Undefined
			}
			re := r.regexpCreate(pat, StringValue(flags))
			return r.invoke(objVal(re), sym, strVal(s))
		})
	}
	r.realm.regexpCalls[regexpMatch].fn = regexpDispatch("match", symMatch, "")
	regexpDispatch("matchAll", symMatchAll, "g")
	r.realm.regexpCalls[regexpSearch].fn = regexpDispatch("search", symSearch, "")

	// String.prototype[Symbol.iterator]
	sip := r.newObjectProto(r.iteratorProto, classObject)
	r.stringIteratorProto = sip
	type strIter struct {
		s    *String
		pos  int
		done bool
	}
	r.defineNext(sip, 0, func(r *Runtime, this, _ Value) (Value, stepKind) {
		var it *strIter
		if this.IsObject() {
			it, _ = this.obj().internal().(*strIter)
		}
		if it == nil {
			panic(r.newTypeError("not a String Iterator"))
		}
		if it.done || it.pos >= it.s.Len() {
			it.done = true
			return Undefined, stepDone
		}
		_, n := it.s.codePointAt(it.pos)
		pos := it.pos
		it.pos += n
		if n == 1 {
			return strVal(r.charString(it.s.At(pos))), stepValue
		}
		return strVal(it.s.Substring(pos, pos+n)), stepValue
	})
	r.setOwn(sip, symToStringTag, StringValue("String Iterator"), propConfigurable)
	r.defineFuncSym(proto, symIterator, "[Symbol.iterator]", 0, func(r *Runtime, this Value, args []Value) Value {
		s := r.thisStr(this, "[Symbol.iterator]")
		o := r.newObjectProto(sip, classIterator)
		o.extend().internal = &strIter{s: s}
		return objVal(o)
	})
	// Annex B HTML methods
	html := func(name, tag, attr string) {
		n := 0
		if attr != "" {
			n = 1
		}
		r.defineFunc(proto, name, n, func(r *Runtime, this Value, args []Value) Value {
			s := r.thisStr(this, name)
			var b stringBuilder
			b.writeASCII("<" + tag)
			if attr != "" {
				v := r.toString(arg(args, 0))
				b.writeASCII(" " + attr + "=\"")
				b.writeString(NewString(strings.ReplaceAll(v.WTF8(), "\"", "&quot;")))
				b.writeASCII("\"")
			}
			b.writeASCII(">")
			b.writeString(s)
			b.writeASCII("</" + tag + ">")
			return strVal(b.String())
		})
	}
	html("anchor", "a", "name")
	html("big", "big", "")
	html("blink", "blink", "")
	html("bold", "b", "")
	html("fixed", "tt", "")
	html("fontcolor", "font", "color")
	html("fontsize", "font", "size")
	html("italics", "i", "")
	html("link", "a", "href")
	html("small", "small", "")
	html("strike", "strike", "")
	html("sub", "sub", "")
	html("sup", "sup", "")
}

// getSubstitution implements §22.1.3.19.1 GetSubstitution.
func (r *Runtime) getSubstitution(matched, str *String, position int, captures []Value, namedCaptures Value, replacement *String) *String {
	if replacement.IndexOf(asciiString("$"), 0) < 0 {
		return replacement
	}
	var b stringBuilder
	m := len(captures)
	n := replacement.Len()
	tailPos := position + matched.Len()
	for i := 0; i < n; i++ {
		c := replacement.At(i)
		if c != '$' || i+1 >= n {
			b.writeUnit(c)
			continue
		}
		d := replacement.At(i + 1)
		switch {
		case d == '$':
			b.writeUnit('$')
			i++
		case d == '&':
			r.room(&b, matched.Len())
			b.writeString(matched)
			i++
		case d == '`':
			r.room(&b, position)
			b.writeString(str.Substring(0, position))
			i++
		case d == '\'':
			if tailPos < str.Len() {
				r.room(&b, str.Len()-tailPos)
				b.writeString(str.Substring(tailPos, str.Len()))
			}
			i++
		case d >= '0' && d <= '9':
			digits := int(d - '0')
			consumed := 1
			if i+2 < n {
				d2 := replacement.At(i + 2)
				if d2 >= '0' && d2 <= '9' {
					two := digits*10 + int(d2-'0')
					if two >= 1 && two <= m {
						digits = two
						consumed = 2
					}
				}
			}
			if digits >= 1 && digits <= m {
				if v := captures[digits-1]; !v.IsUndefined() {
					t := r.toString(v)
					r.room(&b, t.Len())
					b.writeString(t)
				}
				i += consumed
			} else {
				b.writeUnit('$')
			}
		case d == '<':
			if namedCaptures.IsUndefined() {
				b.writeUnit('$')
				continue
			}
			end := -1
			for j := i + 2; j < n; j++ {
				if replacement.At(j) == '>' {
					end = j
					break
				}
			}
			if end < 0 {
				b.writeUnit('$')
				continue
			}
			name := replacement.Substring(i+2, end)
			v := r.get(r.toObject(namedCaptures), r.atoms.intern(name), namedCaptures)
			if !v.IsUndefined() {
				t := r.toString(v)
				r.room(&b, t.Len())
				b.writeString(t)
			}
			i = end
		default:
			b.writeUnit('$')
		}
	}
	return b.String()
}

// caseConvert implements toLowerCase / toUpperCase with full Unicode case
// mappings for the common special cases.
func (r *Runtime) caseConvert(s *String, upper bool) *String {
	s.flatten()
	if !s.isWide() && s.Len() == 1 {
		ch := s.ascii()[0]
		if upper && ch >= 'a' && ch <= 'z' || !upper && ch >= 'A' && ch <= 'Z' {
			return r.charString(uint16(ch ^ 0x20))
		}
		return s
	}
	if !s.isWide() {
		var t string
		if upper {
			t = strings.ToUpper(s.ascii())
		} else {
			t = strings.ToLower(s.ascii())
		}
		switch {
		case t == s.ascii():
			return s
		case len(t) == 1:
			return r.charString(uint16(t[0]))
		}
		return asciiString(t)
	}
	runes := u16Runes(s.units())
	if upper {
		runes = uni.ToUpper(runes)
	} else {
		runes = uni.ToLower(runes)
	}
	var b stringBuilder
	for _, c := range runes {
		b.writeRune(c)
	}
	return b.String()
}

// u16Runes decodes UTF-16, keeping lone surrogates as code points.
func u16Runes(u []uint16) []rune {
	out := make([]rune, 0, len(u))
	for i := 0; i < len(u); i++ {
		c := rune(u[i])
		if c >= 0xd800 && c <= 0xdbff && i+1 < len(u) && u[i+1] >= 0xdc00 && u[i+1] <= 0xdfff {
			c = 0x10000 + (c-0xd800)<<10 + rune(u[i+1]-0xdc00)
			i++
		}
		out = append(out, c)
	}
	return out
}

func localeCompare(a, b string) int {
	ra := utf16.Encode([]rune(a))
	rb := utf16.Encode([]rune(b))
	// simple: compare case-insensitively first, then by code units
	la, lb := strings.ToLower(a), strings.ToLower(b)
	if la != lb {
		if la < lb {
			return -1
		}
		return 1
	}
	for i := 0; i < len(ra) && i < len(rb); i++ {
		if ra[i] != rb[i] {
			// lowercase sorts before uppercase
			if ra[i] > rb[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(ra) < len(rb):
		return -1
	case len(ra) > len(rb):
		return 1
	}
	return 0
}

// normalizeString implements String.prototype.normalize (UAX #15).
func normalizeString(s *String, form string) *String {
	if s.flatten(); !s.isWide() {
		return s
	}
	var b stringBuilder
	for _, c := range uni.Normalize(u16Runes(s.units()), form) {
		b.writeRune(c)
	}
	return b.String()
}

// stringAt is s.at(i).
func (r *Runtime) stringAt(s *String, i Value) Value {
	k := r.toIntegerOrInfinity(i)
	if k < 0 {
		k += float64(s.Len())
	}
	if k < 0 || k >= float64(s.Len()) {
		return Undefined
	}
	return strVal(r.charString(s.At(int(k))))
}

// charAt is s.charAt(i).
func (r *Runtime) charAt(s *String, i Value) Value {
	p := r.toIntegerOrInfinity(i)
	if p < 0 || p >= float64(s.Len()) {
		return strVal(emptyString)
	}
	return strVal(r.charString(s.At(int(p))))
}
