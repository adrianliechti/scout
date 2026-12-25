package js

import (
	"math"
	"math/bits"
	"strconv"
	"strings"
	"unicode/utf16"
	"unsafe"
)

// JSON object (§25.5).

func (r *Runtime) initJSON() {
	j := r.newObjectProto(r.objectProto, classObject)
	r.setOwn(r.global, r.atoms.internGo("JSON"), objVal(j), propHidden)
	r.setOwn(j, symToStringTag, StringValue("JSON"), propConfigurable)
	r.defineFunc(j, "parse", 2, func(r *Runtime, this Value, args []Value) Value {
		text, reviver := r.toString(arg(args, 0)), arg(args, 1)
		if !reviver.isCallable() {
			return r.parseJSON(text)
		}
		w := jsonWalk{r: r, text: text, reviver: reviver, records: make(jsonRecords)}
		v := r.parseJSONRecords(text, w.records)
		root := r.NewObject()
		r.createDataPropertyOrThrow(root, atomEmpty, v)
		return w.property(root, atomEmpty, jsonRoot, 0)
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
		return Bool(v.IsObject() && v.obj().internal() == rawJSONTag)
	})
	r.defineFunc(j, "rawJSON", 1, func(r *Runtime, this Value, args []Value) Value {
		s := r.toString(arg(args, 0))
		s.flatten()
		if s.Len() == 0 {
			panic(r.newSyntaxError("Invalid value for JSON.rawJSON"))
		}
		if s.isWide() {
			(&jsonParser[uint16]{r: r, s: s.units()}).checkRaw()
		} else {
			(&jsonParser[byte]{r: r, s: asciiBytes(s)}).checkRaw()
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

// jsonUnit is a character of the text: a byte if all of it is ASCII.
type jsonUnit interface{ byte | uint16 }

type jsonParser[C jsonUnit] struct {
	r     *Runtime
	s     []C
	i     int
	depth int
	// vals are the values that the objects and arrays around p.i have so far
	vals    []Value
	records jsonRecords // only for JSON.parse with a callable reviver
}

// parseJSON parses text, which is one value.
func (r *Runtime) parseJSON(text *String) Value {
	return r.parseJSONRecords(text, nil)
}

func (r *Runtime) parseJSONRecords(text *String, records jsonRecords) Value {
	text.flatten()
	if text.isWide() {
		return (&jsonParser[uint16]{r: r, s: text.units(), records: records}).parse()
	}
	return (&jsonParser[byte]{r: r, s: asciiBytes(text), records: records}).parse()
}

func (p *jsonParser[C]) parse() Value {
	p.skipWS()
	var v Value
	if p.records == nil {
		v = p.parseValue()
	} else {
		v = p.recordValue(jsonRoot, atomEmpty)
	}
	p.skipWS()
	if p.i < len(p.s) {
		p.failWhere("Unexpected non-whitespace character after JSON")
	}
	return v
}

// checkRaw checks the text of JSON.rawJSON (V8's JsonParser::ParseRawJson):
// one primitive, no whitespace.
func (p *jsonParser[C]) checkRaw() {
	switch c := p.s[0]; {
	case c == '"', c == '-', c >= '0' && c <= '9', c == 't', c == 'f', c == 'n':
		p.parseValue()
	default:
		p.fail()
	}
	if p.i < len(p.s) {
		panic(p.r.newSyntaxError("Invalid value for JSON.rawJSON"))
	}
}

// The parser's errors are V8's (JsonParser::ReportUnexpectedToken): fail
// reports the character at p.i as an unexpected token, failAt gives a
// specific message with the position, line and column.

func (p *jsonParser[C]) fail() {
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
	text := func(s []C) string {
		u := make([]uint16, len(s))
		for i, c := range s {
			u[i] = uint16(c)
		}
		return string(utf16.Decode(u))
	}
	src := text(p.s)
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
		panic(p.r.newSyntaxError("Unexpected token '%s', \"%s\"... is not valid JSON", tok, text(p.s[:p.i+context])))
	case p.i < n-context:
		panic(p.r.newSyntaxError("Unexpected token '%s', ...\"%s\"... is not valid JSON", tok, text(p.s[p.i-context:p.i+context])))
	}
	panic(p.r.newSyntaxError("Unexpected token '%s', ...\"%s\" is not valid JSON", tok, text(p.s[p.i-context:])))
}

func (p *jsonParser[C]) failAt(msg string) { p.failWhere(msg + " in JSON") }

func (p *jsonParser[C]) failWhere(msg string) {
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

func (p *jsonParser[C]) peekIs(c C) bool { return p.i < len(p.s) && p.s[p.i] == c }

func (p *jsonParser[C]) skipWS() {
	for p.i < len(p.s) {
		switch p.s[p.i] {
		case ' ', '\t', '\n', '\r':
			p.i++
		default:
			return
		}
	}
}

// enter begins an object or array.
func (p *jsonParser[C]) enter() {
	p.depth++
	if p.depth > 1000 {
		panic(p.r.newRangeError("Maximum call stack size exceeded"))
	}
	p.i++
	p.skipWS()
}

func (p *jsonParser[C]) parseValue() Value {
	if p.i >= len(p.s) {
		p.fail()
	}
	switch c := p.s[p.i]; {
	case c == '{':
		return objVal(p.parseObject())
	case c == '[':
		parent := p.i
		p.enter()
		base := len(p.vals)
		if p.peekIs(']') {
			p.i++
			p.depth--
			return objVal(p.r.newArrayFrom([]Value{}))
		}
		for {
			p.skipWS()
			var v Value
			if p.records == nil {
				v = p.parseValue()
			} else {
				v = p.recordValue(uint32(parent), indexAtom(uint32(len(p.vals)-base)))
			}
			p.vals = append(p.vals, v)
			p.skipWS()
			if p.peekIs(',') {
				p.i++
				continue
			}
			if p.peekIs(']') {
				p.i++
				p.depth--
				vals := make([]Value, len(p.vals)-base)
				copy(vals, p.vals[base:])
				p.vals = p.vals[:base]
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

// parseObject parses an object. It is made when all its values are there,
// for the shape that the keys lead to. Objects of a text tend to have the
// same keys in the same order: the shape says which one will be next.
func (p *jsonParser[C]) parseObject() *Object {
	r := p.r
	parent := p.i
	p.enter()
	if p.peekIs('}') {
		p.i++
		p.depth--
		return r.NewObject()
	}
	if !p.peekIs('"') {
		p.failAt("Expected property name or '}'")
	}
	base, shape := len(p.vals), r.rootShape
	var o *Object // unless there is no such shape
	for {
		var next *Shape
		var key Atom
		if o == nil {
			next = p.expected(shape)
		}
		if next == nil {
			key = p.parseKey()
		}
		p.skipWS()
		if !p.peekIs(':') {
			p.failAt("Expected ':' after property name")
		}
		p.i++
		p.skipWS()
		var v Value
		if p.records == nil {
			v = p.parseValue()
		} else {
			if next != nil {
				key = shape.trans1Key.key
			}
			v = p.recordValue(uint32(parent), key)
		}
		if next == nil && o == nil {
			if len(shape.entries) < shapeMaxShared && shape.find(key) < 0 {
				next = shape.withProp(key, propDefault)
			} else {
				o = r.newLiteralObject(shape, p.vals[base:])
				p.vals = p.vals[:base]
			}
		}
		if o == nil {
			shape = next
			p.vals = append(p.vals, v)
		} else {
			r.createDataProperty(o, key, v)
		}
		p.skipWS()
		if p.peekIs(',') {
			p.i++
			p.skipWS()
			if !p.peekIs('"') {
				p.failAt("Expected double-quoted property name")
			}
			continue
		}
		if !p.peekIs('}') {
			p.failAt("Expected ',' or '}' after property value")
		}
		p.i++
		p.depth--
		if o == nil {
			o = r.newLiteralObject(shape, p.vals[base:])
			p.vals = p.vals[:base]
		}
		return o
	}
}

// expected skips the key that objects of the shape got next before, if it is
// at p.i, and returns the shape with it.
func (p *jsonParser[C]) expected(s *Shape) *Shape {
	next := s.trans1
	if next == nil || s.trans1Key.flags != propDefault || s.trans1Key.key.isIndex() {
		return nil
	}
	k := p.r.atoms.entry(s.trans1Key.key).str
	if k == nil || k.isWide() || p.i+1+k.Len() >= len(p.s) || p.s[p.i+1+k.Len()] != '"' {
		return nil
	}
	at := p.s[p.i+1 : p.i+1+k.Len()]
	if b, ok := any(at).([]byte); ok {
		if string(b) != k.ascii() {
			return nil
		}
	} else {
		for i, c := range []byte(k.ascii()) {
			if at[i] != C(c) {
				return nil
			}
		}
	}
	// (a name with one of these is not written like this)
	if !k.plainJSON() {
		return nil
	}
	p.i += k.Len() + 2
	return next
}

// parseKey parses the name of a property.
func (p *jsonParser[C]) parseKey() Atom {
	if s, ok := any(p.s[p.i+1:]).([]byte); ok {
		text := unsafe.String(unsafe.SliceData(s), len(s))
		if n := plainJSON(text); n < len(s) && s[n] == '"' {
			key := text[:n]
			if idx, ok := isArrayIndexString(key); ok && idx < uint32(atomIndexBit) {
				p.i += n + 2
				return Atom(idx) | atomIndexBit
			}
			if a, ok := p.r.atoms.find(key); ok {
				p.i += n + 2
				return a
			}
		}
	}
	return p.r.atoms.intern(p.parseString())
}

// literal consumes w or reports the first character that differs.
func (p *jsonParser[C]) literal(w string) {
	for j := 1; j < len(w); j++ {
		if p.i+j >= len(p.s) || p.s[p.i+j] != C(w[j]) {
			p.i += j
			p.fail()
		}
	}
	p.i += len(w)
}

// tens has the powers of ten that are exact.
var tens = [...]float64{1, 1e1, 1e2, 1e3, 1e4, 1e5, 1e6, 1e7, 1e8, 1e9, 1e10, 1e11, 1e12, 1e13, 1e14, 1e15, 1e16, 1e17, 1e18, 1e19, 1e20, 1e21, 1e22}

func (p *jsonParser[C]) parseNumber() Value {
	start := p.i
	if p.s[p.i] == '-' {
		p.i++
	}
	first := p.i
	var m uint64 // the digits, if there are not many
	digits := func() int {
		from := p.i
		for p.i < len(p.s) && p.s[p.i] >= '0' && p.s[p.i] <= '9' {
			m = m*10 + uint64(p.s[p.i]-'0')
			p.i++
		}
		return p.i - from
	}
	if p.peekIs('0') {
		p.i++
		if p.i < len(p.s) && p.s[p.i] >= '0' && p.s[p.i] <= '9' {
			p.failAt("Unexpected number")
		}
	} else if digits() == 0 {
		p.failAt("No number after minus sign")
	}
	fraction, exponent := 0, false
	if p.peekIs('.') {
		p.i++
		if fraction = digits(); fraction == 0 {
			p.failAt("Unterminated fractional number")
		}
	}
	if p.peekIs('e') || p.peekIs('E') {
		exponent = true
		p.i++
		if p.peekIs('+') || p.peekIs('-') {
			p.i++
		}
		if digits() == 0 {
			p.failAt("Exponent part is missing a number")
		}
	}
	if !exponent && p.i-first <= 16 && m < 1<<53 {
		f := float64(m) / tens[fraction] // (both are exact: this rounds once)
		if first > start {
			f = -f
		}
		return Number(f)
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

// asciiBytes returns the characters of an ASCII string.
func asciiBytes(s *String) []byte { return unsafe.Slice((*byte)(s.p), s.Len()) }

// plainJSON returns how many bytes s begins with that a JSON string has as
// they are.
func plainJSON(s string) int {
	const ones, high = 0x0101010101010101, 0x8080808080808080
	i := 0
	for ; i+8 <= len(s); i += 8 {
		x := *(*uint64)(unsafe.Add(unsafe.Pointer(unsafe.StringData(s)), i))
		// (a carry into a byte above the first that counts does no harm, but
		// that would come from one: the least bit that is set is right)
		q, e := x^ones*'"', x^ones*'\\'
		if m := ((x-ones*0x20)&^x | (q-ones)&^q | (e-ones)&^e) & high; m != 0 {
			return i + bits.TrailingZeros64(m)/8
		}
	}
	for ; i < len(s); i++ {
		if c := s[i]; c < 0x20 || c == '"' || c == '\\' {
			break
		}
	}
	return i
}

// plainJSON says that the ASCII string s needs no escapes.
func (s *String) plainJSON() bool { return plainJSON(s.ascii()) == s.Len() }

func (p *jsonParser[C]) parseString() *String {
	p.i++ // opening quote
	start := p.i
	// fast path: no escapes
	if s, ok := any(p.s[start:]).([]byte); ok {
		n := plainJSON(unsafe.String(unsafe.SliceData(s), len(s)))
		p.i += n
		if n < len(s) && s[n] == '"' {
			p.i++
			return copyASCII(s[:n])
		}
	} else {
		for p.i < len(p.s) {
			if c := p.s[p.i]; c == '\\' || c < 0x20 || c == '"' {
				break
			}
			p.i++
		}
	}
	u := make([]uint16, p.i-start, p.i-start+16)
	for i, c := range p.s[start:p.i] {
		u[i] = uint16(c)
	}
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
			if p.i >= len(p.s) || uint16(p.s[p.i]) > 0xff {
				p.fail() // V8 reports these as tokens
			}
			e := p.s[p.i]
			p.i++
			switch e {
			case '"', '\\', '/':
				u = append(u, uint16(e))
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
			u = append(u, uint16(c))
			p.i++
		}
	}
}

// internalizeJSONProperty implements §25.5.1.1 InternalizeJSONProperty.
// A record belongs to one occurrence of a container in the source.
// Indexing by its opening token and key retains the last duplicate key,
// handles reordered integer keys, and lets revivers replace a whole subtree.
type jsonPosition struct {
	parent uint32
	name   Atom
}

type jsonRecord struct {
	value      Value
	start, end uint32
}

type jsonRecords map[jsonPosition]jsonRecord

// Both are outside the range of string offsets.
const (
	jsonRoot     = ^uint32(0)
	jsonDetached = jsonRoot - 1
)

func (p *jsonParser[C]) recordValue(parent uint32, name Atom) Value {
	start := p.i
	v := p.parseValue()
	p.records[jsonPosition{parent, name}] = jsonRecord{v, uint32(start), uint32(p.i)}
	return v
}

type jsonWalk struct {
	r       *Runtime
	text    *String
	reviver Value
	records jsonRecords
}

// property implements InternalizeJSONProperty. Re-read each property when
// visited because earlier calls may have replaced, deleted or added values.
func (w *jsonWalk) property(holder *Object, name Atom, parent uint32, depth int) Value {
	r := w.r
	if depth > 1000 {
		// A reviver can introduce cycles that the parser never saw.
		panic(r.newRangeError("Maximum call stack size exceeded"))
	}
	val := r.get(holder, name, objVal(holder))
	ctx := r.NewObject()
	children := jsonDetached
	if rec, ok := w.records[jsonPosition{parent, name}]; ok && sameValue(rec.value, val) {
		if val.IsObject() {
			children = rec.start
		} else {
			r.createDataPropertyOrThrow(ctx, atomSource, strVal(r.substr(w.text, int(rec.start), int(rec.end))))
		}
	}
	if val.IsObject() {
		o := val.obj()
		visit := func(k Atom) {
			nv := w.property(o, k, children, depth+1)
			if nv.IsUndefined() {
				r.deleteProperty(o, k)
			} else {
				r.createDataProperty(o, k, nv)
			}
		}
		if r.isArray(val) {
			n := r.lengthOf(o)
			for i := int64(0); i < n; i++ {
				visit(r.keyOf(i))
			}
		} else {
			for _, k := range r.enumerableOwnKeys(o) {
				visit(k)
			}
		}
	}
	return r.call(w.reviver, objVal(holder), r.atoms.toValue(name), val, objVal(ctx))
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
	toJSON   propCache // of the last object's
}

// jsonKey is an enumerable property of the objects of a shape: how its key
// is written, with the colon, and where its value is.
type jsonKey struct {
	quoted *String
	key    Atom
	slot   int32
}

// jsonKeys returns the properties that JSON.stringify visits of o, if its
// shape tells.
func (r *Runtime) jsonKeys(o *Object) ([]jsonKey, bool) {
	s := o.shape
	if s.json != nil {
		return s.json, true
	}
	if s.dict || s.hasIndex || o.isExotic() || o.class != classObject || r.filling != nil {
		return nil, false
	}
	keys := make([]jsonKey, 0, len(s.entries))
	for i, e := range s.entries {
		ent := r.atoms.entry(e.key)
		if ent.hasIndex {
			return nil, false
		}
		if ent.sym == nil && e.flags&propEnumerable != 0 {
			var b stringBuilder
			quoteJSONString(&b, ent.str)
			b.writeUnit(':')
			keys = append(keys, jsonKey{b.String(), e.key, int32(i)})
		}
	}
	s.json = keys
	return keys, true
}

// jsonStringify implements §25.5.2 JSON.stringify.
func (r *Runtime) jsonStringify(value, replacer, space Value) (*String, bool) {
	st := &jsonState{gap: emptyString, indent: emptyString}
	if replacer.IsObject() {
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
				switch v.Kind() {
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
	if space.IsObject() {
		switch space.obj().class {
		case classNumber:
			space = Number(r.toNumber(space))
		case classString:
			space = strVal(r.toString(space))
		}
	}
	switch space.Kind() {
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
	return st.b.take(), true
}

// serializeJSONProperty implements §25.5.2.2 SerializeJSONProperty; it
// returns false when the value is undefined (not serializable).
func (r *Runtime) serializeJSONProperty(st *jsonState, key Atom, holder *Object) bool {
	value := r.get(holder, key, objVal(holder))
	return r.serializeJSONValue(st, key, holder, value)
}

func (r *Runtime) serializeJSONValue(st *jsonState, key Atom, holder *Object, value Value) bool {
	if value.IsObject() || value.IsBigInt() {
		var toJSON Value
		if value.IsBigInt() {
			toJSON = r.getV(value, r.atoms.internGo("toJSON"))
		} else if o, c := value.obj(), &st.toJSON; c.shape == nil || o.shape != c.shape || c.holder != absent || o.proto != c.proto || c.epoch != r.protoEpoch {
			toJSON = r.getFieldCached(o, r.atoms.internGo("toJSON"), objVal(o), c)
		}
		if toJSON.isCallable() {
			value = r.call(toJSON, value, r.atoms.toValue(key))
		}
	}
	if !st.replacer.IsUndefined() {
		value = r.call(st.replacer, objVal(holder), r.atoms.toValue(key), value)
	}
	if value.IsObject() {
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
	switch value.Kind() {
	case KindNull:
		st.b.writeASCII("null")
		return true
	case KindBool:
		if value.n == kindTrue {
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
		if math.IsNaN(value.num()) || math.IsInf(value.num(), 0) {
			st.b.writeASCII("null")
		} else if f := value.num(); !st.b.wide && f == math.Trunc(f) && math.Abs(f) < 1<<53 {
			st.b.a = strconv.AppendInt(st.b.a, int64(f), 10)
		} else {
			st.b.writeString(r.numberToString(f))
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

// quoteJSONString writes s as a JSON string.
func quoteJSONString(b *stringBuilder, s *String) {
	s.flatten()
	if s.isWide() {
		quoteWideJSON(b, s.units())
		return
	}
	b.writeUnit('"')
	for t := s.ascii(); ; {
		n := plainJSON(t)
		b.writeASCII(t[:n])
		if n == len(t) {
			break
		}
		escapeJSON(b, uint16(t[n]))
		t = t[n+1:]
	}
	b.writeUnit('"')
}

func quoteWideJSON(b *stringBuilder, u []uint16) {
	b.toWide()
	b.u = append(b.u, '"')
	from := 0 // what is before is written
	for i := 0; i < len(u); i++ {
		c := u[i]
		if c >= 0x20 && c != '"' && c != '\\' && (c < 0xd800 || c > 0xdfff) {
			continue
		}
		if c >= 0xd800 && c <= 0xdbff && i+1 < len(u) && u[i+1] >= 0xdc00 && u[i+1] <= 0xdfff {
			i++
			continue
		}
		b.u = append(b.u, u[from:i]...)
		escapeJSON(b, c) // (lone surrogates too)
		from = i + 1
	}
	b.u = append(append(b.u, u[from:]...), '"')
}

// escapeJSON writes the escape sequence for c.
func escapeJSON(b *stringBuilder, c uint16) {
	const hex = "0123456789abcdef"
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
		b.writeASCII("\\u")
		for sh := 12; sh >= 0; sh -= 4 {
			b.writeUnit(uint16(hex[(c>>sh)&15]))
		}
	}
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
		if c, ok := r.dataPropNoSideEffects(o, atomConstructor); ok && c.IsObject() && c.obj().flags&objCallable != 0 {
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
	if !st.hasList && st.gap.Len() == 0 {
		if keys, ok := r.jsonKeys(o); ok {
			r.serializeJSONKeys(st, o, keys)
			return
		}
	}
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

// serializeJSONKeys is serializeJSONObject for the properties of o's shape.
func (r *Runtime) serializeJSONKeys(st *jsonState, o *Object, keys []jsonKey) {
	s, first := o.shape, true
	st.b.writeUnit('{')
	for i := range keys {
		k := &keys[i]
		mark := st.b.len()
		if !first {
			st.b.writeUnit(',')
		}
		st.b.writeString(k.quoted)
		st.keys[len(st.keys)-1] = k.key
		var v Value
		if o.shape == s { // (what is called meanwhile may change it)
			v = o.slots[k.slot]
		}
		if o.shape != s || v.isAccessor() || v.isLazy() {
			v = r.get(o, k.key, objVal(o))
		}
		if !r.serializeJSONValue(st, k.key, o, v) {
			st.b.truncate(mark)
			continue
		}
		first = false
	}
	st.b.writeUnit('}')
	st.stack = st.stack[:len(st.stack)-1]
	st.keys = st.keys[:len(st.keys)-1]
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
		var v Value
		if a := o.dense(); a != nil && !o.isExotic() && i < int64(len(a.arr)) && !a.arr[i].isEmpty() {
			v = a.arr[i]
		} else {
			v = r.get(o, k, objVal(o))
		}
		if !r.serializeJSONValue(st, k, o, v) {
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
