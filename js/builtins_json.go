package js

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf16"
)

// JSON object (§25.5).

func (r *Runtime) initJSON() {
	j := r.newObjectProto(r.objectProto, classObject)
	r.setOwn(r.global, r.atoms.internGo("JSON"), objVal(j), propHidden)
	r.setOwn(j, symToStringTag, StringValue("JSON"), propConfigurable)
	r.defineFunc(j, "parse", 2, func(r *Runtime, this Value, args []Value) Value {
		text := r.toString(arg(args, 0))
		p := &jsonParser{r: r, s: text.U16()}
		p.skipWS()
		v := p.parseValue()
		p.skipWS()
		if p.i < len(p.s) {
			p.failWhere("Unexpected non-whitespace character after JSON")
		}
		reviver := arg(args, 1)
		if reviver.isCallable() {
			root := r.NewObject()
			r.createDataPropertyOrThrow(root, r.atoms.internGo(""), v)
			return r.internalizeJSONProperty(root, r.atoms.internGo(""), reviver)
		}
		return v
	})
	r.defineFunc(j, "stringify", 3, func(r *Runtime, this Value, args []Value) Value {
		s, ok := r.jsonStringify(arg(args, 0), arg(args, 1), arg(args, 2))
		if !ok {
			return Undefined
		}
		return strVal(s)
	})
	r.defineFunc(j, "isRawJSON", 1, func(r *Runtime, this Value, args []Value) Value {
		v := arg(args, 0)
		return Bool(v.k == KindObject && v.obj().internal() == rawJSONTag)
	})
	r.defineFunc(j, "rawJSON", 1, func(r *Runtime, this Value, args []Value) Value {
		// V8's JsonParser::ParseRawJson: one primitive, no whitespace
		s := r.toString(arg(args, 0))
		if s.Len() == 0 {
			panic(r.newSyntaxError("Invalid value for JSON.rawJSON"))
		}
		p := &jsonParser{r: r, s: s.U16()}
		switch c := p.s[0]; {
		case c == '"', c == '-', c >= '0' && c <= '9', c == 't', c == 'f', c == 'n':
			p.parseValue()
		default:
			p.fail()
		}
		if p.i < len(p.s) {
			panic(r.newSyntaxError("Invalid value for JSON.rawJSON"))
		}
		o := r.newObjectProto(nil, classObject)
		o.extend().internal = rawJSONTag
		r.createDataPropertyOrThrow(o, r.atoms.internGo("rawJSON"), strVal(s))
		r.setIntegrityLevel(o, true)
		return objVal(o)
	})
}

type rawJSONMarker struct{}

var rawJSONTag = &rawJSONMarker{}

type jsonParser struct {
	r     *Runtime
	s     []uint16
	i     int
	depth int
}

// The parser's errors are V8's (JsonParser::ReportUnexpectedToken): fail
// reports the character at p.i as an unexpected token, failAt gives a
// specific message with the position, line and column.

func (p *jsonParser) fail() {
	if p.i >= len(p.s) {
		panic(p.r.newSyntaxError("Unexpected end of JSON input"))
	}
	c := p.s[p.i]
	if c == '"' {
		p.failAt("Unexpected string")
	}
	if c >= '0' && c <= '9' || c == '-' {
		p.failAt("Unexpected number")
	}
	src := string(utf16.Decode(p.s))
	switch src {
	case "[object Object]", "undefined", "Infinity", "NaN":
		panic(p.r.newSyntaxError("\"%s\" is not valid JSON", src))
	}
	// the source, or the ten characters on either side of the token
	const context = 10
	tok := string(rune(c))
	n := len(p.s)
	switch {
	case n <= 2*context+1:
		panic(p.r.newSyntaxError("Unexpected token '%s', \"%s\" is not valid JSON", tok, src))
	case p.i < context:
		panic(p.r.newSyntaxError("Unexpected token '%s', \"%s\"... is not valid JSON", tok, string(utf16.Decode(p.s[:p.i+context]))))
	case p.i < n-context:
		panic(p.r.newSyntaxError("Unexpected token '%s', ...\"%s\"... is not valid JSON", tok, string(utf16.Decode(p.s[p.i-context:p.i+context]))))
	}
	panic(p.r.newSyntaxError("Unexpected token '%s', ...\"%s\" is not valid JSON", tok, string(utf16.Decode(p.s[p.i-context:]))))
}

func (p *jsonParser) failAt(msg string) { p.failWhere(msg + " in JSON") }

func (p *jsonParser) failWhere(msg string) {
	line, lineStart := 1, 0
	for j := 0; j < p.i; j++ {
		c := p.s[j]
		if c == '\r' && j < p.i-1 && p.s[j+1] == '\n' {
			j++
			c = '\n'
		}
		if c == '\r' || c == '\n' {
			line++
			lineStart = j + 1
		}
	}
	panic(p.r.newSyntaxError("%s at position %d (line %d column %d)", msg, p.i, line, p.i-lineStart+1))
}

func (p *jsonParser) peekIs(c uint16) bool { return p.i < len(p.s) && p.s[p.i] == c }

func (p *jsonParser) skipWS() {
	for p.i < len(p.s) {
		switch p.s[p.i] {
		case ' ', '\t', '\n', '\r':
			p.i++
		default:
			return
		}
	}
}

func (p *jsonParser) parseValue() Value {
	if p.i >= len(p.s) {
		p.fail()
	}
	switch c := p.s[p.i]; {
	case c == '{':
		p.depth++
		if p.depth > 1000 {
			panic(p.r.newRangeError("Maximum call stack size exceeded"))
		}
		p.i++
		o := p.r.NewObject()
		p.skipWS()
		if p.peekIs('}') {
			p.i++
			p.depth--
			return objVal(o)
		}
		if !p.peekIs('"') {
			p.failAt("Expected property name or '}'")
		}
		for {
			k := p.parseString()
			p.skipWS()
			if !p.peekIs(':') {
				p.failAt("Expected ':' after property name")
			}
			p.i++
			p.skipWS()
			v := p.parseValue()
			p.r.createDataProperty(o, p.r.atoms.intern(k), v)
			p.skipWS()
			if p.peekIs(',') {
				p.i++
				p.skipWS()
				if !p.peekIs('"') {
					p.failAt("Expected double-quoted property name")
				}
				continue
			}
			if p.peekIs('}') {
				p.i++
				p.depth--
				return objVal(o)
			}
			p.failAt("Expected ',' or '}' after property value")
		}
	case c == '[':
		p.depth++
		if p.depth > 1000 {
			panic(p.r.newRangeError("Maximum call stack size exceeded"))
		}
		p.i++
		var vals []Value
		p.skipWS()
		if p.peekIs(']') {
			p.i++
			p.depth--
			return objVal(p.r.newArrayFrom([]Value{}))
		}
		for {
			p.skipWS()
			vals = append(vals, p.parseValue())
			p.skipWS()
			if p.peekIs(',') {
				p.i++
				continue
			}
			if p.peekIs(']') {
				p.i++
				p.depth--
				return objVal(p.r.newArrayFrom(vals))
			}
			p.failAt("Expected ',' or ']' after array element")
		}
	case c == '"':
		return strVal(p.parseString())
	case c == '-' || (c >= '0' && c <= '9'):
		return p.parseNumber()
	case c == 't':
		p.literal("true")
		return True
	case c == 'f':
		p.literal("false")
		return False
	case c == 'n':
		p.literal("null")
		return Null
	}
	p.fail()
	return Undefined
}

// literal consumes w or reports the first character that differs.
func (p *jsonParser) literal(w string) {
	for j := 1; j < len(w); j++ {
		if p.i+j >= len(p.s) || p.s[p.i+j] != uint16(w[j]) {
			p.i += j
			p.fail()
		}
	}
	p.i += len(w)
}

func (p *jsonParser) parseNumber() Value {
	start := p.i
	if p.s[p.i] == '-' {
		p.i++
	}
	digits := func() int {
		n := 0
		for p.i < len(p.s) && p.s[p.i] >= '0' && p.s[p.i] <= '9' {
			p.i++
			n++
		}
		return n
	}
	if p.peekIs('0') {
		p.i++
		if p.i < len(p.s) && p.s[p.i] >= '0' && p.s[p.i] <= '9' {
			p.failAt("Unexpected number")
		}
	} else if digits() == 0 {
		p.failAt("No number after minus sign")
	}
	if p.peekIs('.') {
		p.i++
		if digits() == 0 {
			p.failAt("Unterminated fractional number")
		}
	}
	if p.peekIs('e') || p.peekIs('E') {
		p.i++
		if p.peekIs('+') || p.peekIs('-') {
			p.i++
		}
		if digits() == 0 {
			p.failAt("Exponent part is missing a number")
		}
	}
	b := make([]byte, p.i-start)
	for j := range b {
		b[j] = byte(p.s[start+j])
	}
	f, err := strconv.ParseFloat(string(b), 64)
	if err != nil {
		if ne, ok := err.(*strconv.NumError); !ok || ne.Err != strconv.ErrRange {
			p.fail()
		}
	}
	return Number(f)
}

func (p *jsonParser) parseString() *String {
	p.i++ // opening quote
	start := p.i
	// fast path: no escapes
	for p.i < len(p.s) {
		c := p.s[p.i]
		if c == '"' {
			s := newStringU16(append([]uint16(nil), p.s[start:p.i]...))
			p.i++
			return s
		}
		if c == '\\' || c < 0x20 {
			break
		}
		p.i++
	}
	u := append([]uint16(nil), p.s[start:p.i]...)
	for {
		if p.i >= len(p.s) {
			p.failAt("Unterminated string")
		}
		c := p.s[p.i]
		switch {
		case c == '"':
			p.i++
			return newStringU16(u)
		case c < 0x20:
			p.failAt("Bad control character in string literal")
		case c == '\\':
			p.i++
			if p.i >= len(p.s) || p.s[p.i] > 0xff {
				p.fail() // V8 reports these as tokens
			}
			e := p.s[p.i]
			p.i++
			switch e {
			case '"', '\\', '/':
				u = append(u, e)
			case 'b':
				u = append(u, 8)
			case 'f':
				u = append(u, 12)
			case 'n':
				u = append(u, 10)
			case 'r':
				u = append(u, 13)
			case 't':
				u = append(u, 9)
			case 'u':
				var v uint16
				for j := 0; j < 4; j++ {
					d := 99
					if p.i+j < len(p.s) && p.s[p.i+j] < 128 {
						d = digitVal(byte(p.s[p.i+j]))
					}
					if d >= 16 {
						p.i += j
						p.failAt("Bad Unicode escape")
					}
					v = v<<4 | uint16(d)
				}
				p.i += 4
				u = append(u, v)
			default:
				p.i--
				p.failAt("Bad escaped character")
			}
		default:
			u = append(u, c)
			p.i++
		}
	}
}

// internalizeJSONProperty implements §25.5.1.1 InternalizeJSONProperty.
func (r *Runtime) internalizeJSONProperty(holder *Object, name Atom, reviver Value) Value {
	val := r.get(holder, name, objVal(holder))
	if val.k == KindObject {
		o := val.obj()
		if r.isArray(val) {
			n := r.lengthOf(o)
			for i := int64(0); i < n; i++ {
				k := r.keyOf(i)
				nv := r.internalizeJSONProperty(o, k, reviver)
				if nv.k == KindUndefined {
					r.deleteProperty(o, k)
				} else {
					r.createDataProperty(o, k, nv)
				}
			}
		} else {
			for _, k := range r.enumerableOwnKeys(o) {
				nv := r.internalizeJSONProperty(o, k, reviver)
				if nv.k == KindUndefined {
					r.deleteProperty(o, k)
				} else {
					r.createDataProperty(o, k, nv)
				}
			}
		}
	}
	return r.call(reviver, objVal(holder), r.atoms.toValue(name), val)
}

// enumerableOwnKeys returns the enumerable own string keys of o.
func (r *Runtime) enumerableOwnKeys(o *Object) []Atom {
	var res []Atom
	for _, k := range r.ownPropertyKeys(o) {
		if r.atoms.isSymbol(k) {
			continue
		}
		d, ok := r.getOwnProperty(o, k)
		if ok && d.Enumerable {
			res = append(res, k)
		}
	}
	return res
}

type jsonState struct {
	replacer Value
	propList []Atom
	hasList  bool
	gap      *String
	indent   *String
	stack    []*Object
	keys     []Atom // keys[i]: the key of stack[i] being serialized
	b        stringBuilder
}

// jsonStringify implements §25.5.2 JSON.stringify.
func (r *Runtime) jsonStringify(value, replacer, space Value) (*String, bool) {
	st := &jsonState{gap: emptyString, indent: emptyString}
	if replacer.k == KindObject {
		if replacer.isCallable() {
			st.replacer = replacer
		} else if r.isArray(replacer) {
			st.hasList = true
			seen := map[Atom]bool{}
			ro := replacer.obj()
			n := r.lengthOf(ro)
			for i := int64(0); i < n; i++ {
				v := r.getIdx(ro, i)
				var item *String
				switch v.k {
				case KindString:
					item = v.str()
				case KindNumber:
					item = r.toString(v)
				case KindObject:
					if c := v.obj().class; c == classString || c == classNumber {
						item = r.toString(v)
					}
				}
				if item != nil {
					a := r.atoms.intern(item)
					if !seen[a] {
						seen[a] = true
						st.propList = append(st.propList, a)
					}
				}
			}
		}
	}
	if space.k == KindObject {
		switch space.obj().class {
		case classNumber:
			space = Number(r.toNumber(space))
		case classString:
			space = strVal(r.toString(space))
		}
	}
	switch space.k {
	case KindNumber:
		n := math.Min(10, r.toIntegerOrInfinity(space))
		if n >= 1 {
			st.gap = asciiString("          "[:int(n)])
		}
	case KindString:
		s := space.str()
		if s.Len() > 10 {
			s = s.Substring(0, 10)
		}
		s.flatten()
		st.gap = s
	}
	wrapper := r.NewObject()
	r.createDataPropertyOrThrow(wrapper, r.atoms.internGo(""), value)
	if !r.serializeJSONProperty(st, r.atoms.internGo(""), wrapper) {
		return nil, false
	}
	return st.b.String(), true
}

// serializeJSONProperty implements §25.5.2.2 SerializeJSONProperty; it
// returns false when the value is undefined (not serializable).
func (r *Runtime) serializeJSONProperty(st *jsonState, key Atom, holder *Object) bool {
	value := r.get(holder, key, objVal(holder))
	return r.serializeJSONValue(st, key, holder, value)
}

func (r *Runtime) serializeJSONValue(st *jsonState, key Atom, holder *Object, value Value) bool {
	if value.k == KindObject || value.k == KindBigInt {
		toJSON := r.getV(value, r.atoms.internGo("toJSON"))
		if toJSON.isCallable() {
			value = r.call(toJSON, value, r.atoms.toValue(key))
		}
	}
	if st.replacer.k != KindUndefined {
		value = r.call(st.replacer, objVal(holder), r.atoms.toValue(key), value)
	}
	if value.k == KindObject {
		o := value.obj()
		switch o.class {
		case classNumber:
			value = Number(r.toNumber(value))
		case classString:
			value = strVal(r.toString(value))
		case classBoolean:
			value = o.internal().(Value)
		case classBigInt:
			value = o.internal().(Value)
		}
		if o.internal() == rawJSONTag {
			st.b.writeString(r.toString(r.get(o, r.atoms.internGo("rawJSON"), value)))
			return true
		}
	}
	switch value.k {
	case KindNull:
		st.b.writeASCII("null")
		return true
	case KindBool:
		if value.n != 0 {
			st.b.writeASCII("true")
		} else {
			st.b.writeASCII("false")
		}
		return true
	case KindString:
		r.room(&st.b, value.str().Len())
		quoteJSONString(&st.b, value.str())
		return true
	case KindNumber:
		if math.IsNaN(value.n) || math.IsInf(value.n, 0) {
			st.b.writeASCII("null")
		} else {
			st.b.writeString(r.numberToString(value.n))
		}
		return true
	case KindBigInt:
		panic(r.newTypeError("Do not know how to serialize a BigInt"))
	case KindObject:
		if value.isCallable() {
			return false
		}
		if r.isArray(value) {
			r.serializeJSONArray(st, value.obj())
		} else {
			r.serializeJSONObject(st, value.obj())
		}
		return true
	}
	return false
}

func quoteJSONString(b *stringBuilder, s *String) {
	const hex = "0123456789abcdef"
	b.writeUnit('"')
	n := s.Len()
	s.flatten()
	for i := 0; i < n; i++ {
		c := s.At(i)
		switch c {
		case '"':
			b.writeASCII("\\\"")
		case '\\':
			b.writeASCII("\\\\")
		case '\b':
			b.writeASCII("\\b")
		case '\f':
			b.writeASCII("\\f")
		case '\n':
			b.writeASCII("\\n")
		case '\r':
			b.writeASCII("\\r")
		case '\t':
			b.writeASCII("\\t")
		default:
			if c < 0x20 {
				b.writeASCII("\\u00")
				b.writeUnit(uint16(hex[c>>4]))
				b.writeUnit(uint16(hex[c&15]))
			} else if c >= 0xd800 && c <= 0xdfff {
				// lone surrogates are escaped
				if c <= 0xdbff && i+1 < n && s.At(i+1) >= 0xdc00 && s.At(i+1) <= 0xdfff {
					b.writeUnit(c)
					b.writeUnit(s.At(i + 1))
					i++
				} else {
					b.writeASCII("\\u")
					for sh := 12; sh >= 0; sh -= 4 {
						b.writeUnit(uint16(hex[(c>>sh)&15]))
					}
				}
			} else {
				b.writeUnit(c)
			}
		}
	}
	b.writeUnit('"')
}

func (r *Runtime) jsonCheckCycle(st *jsonState, o *Object) {
	for i, x := range st.stack {
		if x == o {
			panic(r.newTypeError("%s", r.jsonCircularMessage(st, i)))
		}
	}
	if len(st.stack) > 1000 || len(r.frames)+len(st.stack) > r.maxDepth {
		panic(r.newRangeError("Maximum call stack size exceeded"))
	}
	st.stack = append(st.stack, o)
	st.keys = append(st.keys, 0)
}

// jsonCircularMessage is V8's message for a cycle that closes back at
// st.stack[start]: the path from there, with long middles elided.
func (r *Runtime) jsonCircularMessage(st *jsonState, start int) string {
	ctor := func(o *Object) string {
		if c, ok := r.dataPropNoSideEffects(o, atomConstructor); ok && c.k == KindObject && c.obj().flags&objCallable != 0 {
			if n := r.functionNameOf(c.obj()); n != "" {
				return "object with constructor '" + n + "'"
			}
		}
		return "Object"
	}
	key := func(o *Object, k Atom) string {
		if o.class == classArray && k.isIndex() {
			return "index " + r.atoms.goString(k)
		}
		return "property '" + r.keyDesc(k) + "'"
	}
	var b strings.Builder
	b.WriteString("Converting circular structure to JSON\n    --> starting at ")
	b.WriteString(ctor(st.stack[start]))
	var mid []string
	for j := start + 1; j < len(st.stack); j++ {
		mid = append(mid, "\n    |     "+key(st.stack[j-1], st.keys[j-1])+" -> "+ctor(st.stack[j]))
	}
	if len(mid) > 3 {
		mid = append(mid[:2:2], "\n    |     ...", mid[len(mid)-1])
	}
	for _, m := range mid {
		b.WriteString(m)
	}
	last := len(st.stack) - 1
	b.WriteString("\n    --- " + key(st.stack[last], st.keys[last]) + " closes the circle")
	return b.String()
}

func (r *Runtime) serializeJSONObject(st *jsonState, o *Object) {
	r.jsonCheckCycle(st, o)
	stepback := st.indent
	st.indent = concatStrings(st.indent, st.gap)
	var keys []Atom
	if st.hasList {
		keys = st.propList
	} else {
		keys = r.enumerableOwnKeys(o)
	}
	st.b.writeUnit('{')
	first := true
	for _, k := range keys {
		mark := st.b.len()
		if !first {
			st.b.writeUnit(',')
		}
		if st.gap.Len() > 0 {
			st.b.writeUnit('\n')
			st.b.writeString(st.indent)
		}
		quoteJSONString(&st.b, r.atoms.toString(k))
		st.b.writeUnit(':')
		if st.gap.Len() > 0 {
			st.b.writeUnit(' ')
		}
		st.keys[len(st.keys)-1] = k
		if !r.serializeJSONProperty(st, k, o) {
			st.b.truncate(mark)
			continue
		}
		first = false
	}
	if !first && st.gap.Len() > 0 {
		st.b.writeUnit('\n')
		st.b.writeString(stepback)
	}
	st.b.writeUnit('}')
	st.stack = st.stack[:len(st.stack)-1]
	st.keys = st.keys[:len(st.keys)-1]
	st.indent = stepback
}

func (r *Runtime) serializeJSONArray(st *jsonState, o *Object) {
	r.jsonCheckCycle(st, o)
	stepback := st.indent
	st.indent = concatStrings(st.indent, st.gap)
	n := r.lengthOf(o)
	st.b.writeUnit('[')
	for i := int64(0); i < n; i++ {
		if i > 0 {
			st.b.writeUnit(',')
		}
		if st.gap.Len() > 0 {
			st.b.writeUnit('\n')
			st.b.writeString(st.indent)
		}
		k := r.keyOf(i)
		st.keys[len(st.keys)-1] = k
		if !r.serializeJSONProperty(st, k, o) {
			st.b.writeASCII("null")
		}
	}
	if n > 0 && st.gap.Len() > 0 {
		st.b.writeUnit('\n')
		st.b.writeString(stepback)
	}
	st.b.writeUnit(']')
	st.stack = st.stack[:len(st.stack)-1]
	st.keys = st.keys[:len(st.keys)-1]
	st.indent = stepback
}
