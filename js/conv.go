package js

import (
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/js/internal/fdlibm"
	"github.com/adrianliechti/scout/js/parser"
)

// toBoolean implements §7.1.2 ToBoolean.
func toBoolean(v Value) bool {
	switch v.k {
	case KindBool:
		return v.n != 0
	case KindNumber:
		return v.n != 0 && v.n == v.n
	case KindString:
		return v.str().n != 0
	case KindUndefined, KindNull:
		return false
	case KindBigInt:
		return v.big().Sign() != 0
	case KindObject:
		return v.obj().flags&objIsHTMLDDA == 0
	}
	return true
}

// hint values for toPrimitive
const (
	hintDefault = iota
	hintNumber
	hintString
)

// toPrimitive implements §7.1.1 ToPrimitive.
func (r *Runtime) toPrimitive(v Value, hint int) Value {
	if v.k != KindObject {
		return v
	}
	o := v.obj()
	exotic := r.getMethod(v, symToPrimitive)
	if exotic.k != KindUndefined {
		h := "default"
		switch hint {
		case hintNumber:
			h = "number"
		case hintString:
			h = "string"
		}
		res := r.call(exotic, v, StringValue(h))
		if res.k == KindObject {
			panic(r.newTypeError("cannot convert object to primitive value"))
		}
		return res
	}
	if hint == hintDefault {
		hint = hintNumber
	}
	return r.ordinaryToPrimitive(o, hint)
}

// ordinaryToPrimitive implements §7.1.1.1 OrdinaryToPrimitive.
func (r *Runtime) ordinaryToPrimitive(o *Object, hint int) Value {
	methods := [2]Atom{atomValueOf, atomToString}
	if hint == hintString {
		methods = [2]Atom{atomToString, atomValueOf}
	}
	for _, m := range methods {
		f := r.get(o, m, objVal(o))
		if f.isCallable() {
			res := r.call(f, objVal(o))
			if res.k != KindObject {
				return res
			}
		}
	}
	panic(r.newTypeError("cannot convert object to primitive value"))
}

// toNumber implements §7.1.4 ToNumber.
func (r *Runtime) toNumber(v Value) float64 {
	switch v.k {
	case KindNumber:
		return v.n
	case KindUndefined:
		return math.NaN()
	case KindNull:
		return 0
	case KindBool:
		return v.n
	case KindString:
		return stringToNumber(v.str())
	case KindSymbol:
		panic(r.newTypeError("Cannot convert a Symbol value to a number"))
	case KindBigInt:
		panic(r.newTypeError("Cannot convert a BigInt value to a number"))
	case KindObject:
		return r.toNumber(r.toPrimitive(v, hintNumber))
	}
	return math.NaN()
}

// toNumeric implements §7.1.3 ToNumeric: returns a number or bigint value.
func (r *Runtime) toNumeric(v Value) Value {
	switch v.k {
	case KindNumber, KindBigInt:
		return v
	}
	p := r.toPrimitive(v, hintNumber)
	if p.k == KindBigInt {
		return p
	}
	return Number(r.toNumber(p))
}

// stringToNumber implements §7.1.4.1.1 StringToNumber.
func stringToNumber(s *String) float64 {
	t := trimString(s, 3)
	if t.n == 0 {
		return 0
	}
	if !t.isASCII() {
		return math.NaN()
	}
	str := t.ascii()
	if len(str) > 2 && str[0] == '0' {
		base := 0
		switch str[1] {
		case 'x', 'X':
			base = 16
		case 'o', 'O':
			base = 8
		case 'b', 'B':
			base = 2
		}
		if base != 0 {
			return parseIntegerDigits(str[2:], base, true)
		}
	}
	return parseDecimalLiteral(str)
}

// parseIntegerDigits parses all of digits in base; NaN on any bad digit.
func parseIntegerDigits(digits string, base int, strict bool) float64 {
	if digits == "" {
		return math.NaN()
	}
	var v float64
	if len(digits) <= 12 {
		for i := 0; i < len(digits); i++ {
			d := digitVal(digits[i])
			if d >= base {
				if strict {
					return math.NaN()
				}
				break
			}
			v = v*float64(base) + float64(d)
		}
		return v
	}
	b := new(big.Int)
	for i := 0; i < len(digits); i++ {
		d := digitVal(digits[i])
		if d >= base {
			if strict {
				return math.NaN()
			}
			digits = digits[:i]
			break
		}
	}
	b.SetString(digits, base)
	f, _ := new(big.Float).SetInt(b).Float64()
	return f
}

func digitVal(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'z':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'Z':
		return int(c-'A') + 10
	}
	return 99
}

// parseDecimalLiteral parses StrDecimalLiteral (with optional sign and
// Infinity); returns NaN when invalid.
func parseDecimalLiteral(s string) float64 {
	i := 0
	sign := 1.0
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		if s[i] == '-' {
			sign = -1
		}
		i++
	}
	rest := s[i:]
	if rest == "Infinity" {
		return sign * math.Inf(1)
	}
	// validate: digits [. digits] [e[+-]digits]
	j := 0
	nd := 0
	for j < len(rest) && rest[j] >= '0' && rest[j] <= '9' {
		j++
		nd++
	}
	if j < len(rest) && rest[j] == '.' {
		j++
		for j < len(rest) && rest[j] >= '0' && rest[j] <= '9' {
			j++
			nd++
		}
	}
	if nd == 0 {
		return math.NaN()
	}
	if j < len(rest) && (rest[j] == 'e' || rest[j] == 'E') {
		j++
		if j < len(rest) && (rest[j] == '+' || rest[j] == '-') {
			j++
		}
		ne := 0
		for j < len(rest) && rest[j] >= '0' && rest[j] <= '9' {
			j++
			ne++
		}
		if ne == 0 {
			return math.NaN()
		}
	}
	if j != len(rest) {
		return math.NaN()
	}
	f, err := strconv.ParseFloat(rest, 64)
	if err != nil {
		if ne, ok := err.(*strconv.NumError); !ok || ne.Err != strconv.ErrRange {
			return math.NaN()
		}
	}
	return sign * f
}

// toIntegerOrInfinity implements §7.1.5.
func (r *Runtime) toIntegerOrInfinity(v Value) float64 {
	var f float64
	if v.k == KindNumber {
		f = v.n
	} else {
		f = r.toNumber(v)
	}
	if f != f || f == 0 {
		return 0
	}
	if math.IsInf(f, 0) {
		return f
	}
	return math.Trunc(f)
}

// toInt32 implements §7.1.6 ToInt32.
func (r *Runtime) toInt32(v Value) int32 {
	if v.k == KindNumber {
		return toInt32f(v.n)
	}
	return toInt32f(r.toNumber(v))
}

func toInt32f(f float64) int32 {
	if i := int32(f); float64(i) == f {
		return i
	}
	if f > -1<<63 && f < 1<<63 {
		return int32(int64(f)) // the truncated value modulo 2^32
	}
	if f != f || math.IsInf(f, 0) {
		return 0
	}
	f = math.Trunc(f)
	f = math.Mod(f, 4294967296)
	if f < 0 {
		f += 4294967296
	}
	return int32(uint32(f))
}

// toUint32 implements §7.1.7 ToUint32.
func (r *Runtime) toUint32(v Value) uint32 {
	return uint32(r.toInt32(v))
}

func toUint32f(f float64) uint32 { return uint32(toInt32f(f)) }

// toUint16 implements §7.1.9.
func (r *Runtime) toUint16(v Value) uint16 { return uint16(r.toInt32(v)) }

// toLength implements §7.1.20 ToLength.
func (r *Runtime) toLength(v Value) int64 {
	f := r.toIntegerOrInfinity(v)
	if f <= 0 {
		return 0
	}
	if f > 9007199254740991 {
		return 9007199254740991
	}
	return int64(f)
}

// toIndex implements §7.1.22 ToIndex.
func (r *Runtime) toIndex(v Value) int64 {
	return r.toIndexMsg(v, "Invalid value: not (convertible to) a safe integer")
}

// toIndexMsg is ToIndex throwing a RangeError with msg, where %s stands for
// the value (V8 names the failing index by its use).
func (r *Runtime) toIndexMsg(v Value, msg string) int64 {
	f := r.toIntegerOrInfinity(v)
	if f < 0 || f > 9007199254740991 {
		if strings.Contains(msg, "%s") {
			panic(r.newRangeError(msg, r.numberToString(f)))
		}
		panic(r.newRangeError("%s", msg))
	}
	return int64(f)
}

// toString implements §7.1.17 ToString.
func (r *Runtime) toString(v Value) *String {
	switch v.k {
	case KindString:
		return v.str()
	case KindNumber:
		return r.numberToString(v.n)
	case KindUndefined:
		return r.strUndefined
	case KindNull:
		return r.strNull
	case KindBool:
		if v.n != 0 {
			return r.strTrue
		}
		return r.strFalse
	case KindBigInt:
		return asciiString(v.big().String())
	case KindSymbol:
		panic(r.newTypeError("Cannot convert a Symbol value to a string"))
	case KindObject:
		return r.toString(r.toPrimitive(v, hintString))
	}
	return emptyString
}

func intString(i int64) *String {
	var b [20]byte
	return copyASCII(strconv.AppendInt(b[:0], i, 10))
}

func (r *Runtime) numberToString(f float64) *String {
	if i := int64(f); float64(i) == f && -1<<53 < i && i < 1<<53 {
		if 0 <= i && i < smallIntCache {
			return r.smallIntStrings[i]
		}
		return intString(i)
	}
	return asciiString(parser.NumberToString(f))
}

// toObject implements §7.1.18 ToObject.
func (r *Runtime) toObject(v Value) *Object {
	switch v.k {
	case KindObject:
		return v.obj()
	case KindUndefined, KindNull:
		panic(r.newTypeError("Cannot convert undefined or null to object"))
	}
	return r.wrapPrimitive(v)
}

func (r *Runtime) wrapPrimitive(v Value) *Object {
	switch v.k {
	case KindBool:
		o := r.newObjectProto(r.booleanProto, classBoolean)
		o.extend().internal = v
		return o
	case KindNumber:
		o := r.newObjectProto(r.numberProto, classNumber)
		o.extend().internal = v
		return o
	case KindString:
		return r.newStringObject(v.str(), r.stringProto)
	case KindSymbol:
		o := r.newObjectProto(r.symbolProto, classSymbol)
		o.extend().internal = v
		return o
	case KindBigInt:
		o := r.newObjectProto(r.bigintProto, classBigInt)
		o.extend().internal = v
		return o
	}
	return r.toObject(v)
}

// toPropertyKey implements §7.1.19 ToPropertyKey, returning an atom.
func (r *Runtime) toPropertyKey(v Value) Atom {
	switch v.k {
	case KindString:
		return r.atoms.intern(v.str())
	case KindNumber:
		if i := uint32(v.n); float64(i) == v.n && i < uint32(atomIndexBit) {
			if i != 0 || !math.Signbit(v.n) {
				return indexAtom(i)
			}
			return indexAtom(0)
		}
		return r.atoms.intern(r.numberToString(v.n))
	case KindSymbol:
		return v.sym().atom
	case KindObject:
		return r.toPropertyKey(r.toPrimitive(v, hintString))
	}
	return r.atoms.intern(r.toString(v))
}

// typeofString returns the typeof result for v (as a Go string).
func (r *Runtime) typeofString(v Value) string {
	switch v.k {
	case KindUndefined:
		return "undefined"
	case KindNull:
		return "null"
	case KindBool:
		return "boolean"
	case KindNumber:
		return "number"
	case KindString:
		return "string"
	case KindSymbol:
		return "symbol"
	case KindBigInt:
		return "bigint"
	case KindObject:
		if v.obj().flags&objIsHTMLDDA != 0 {
			return "undefined"
		}
		if v.obj().flags&objCallable != 0 {
			return "function"
		}
		return "object"
	}
	return "undefined"
}

func (r *Runtime) typeOf(v Value) Value {
	switch v.k {
	case KindUndefined:
		return strVal(r.strUndefined)
	case KindNull:
		return strVal(r.strObject)
	case KindBool:
		return strVal(r.strBoolean)
	case KindNumber:
		return strVal(r.strNumber)
	case KindString:
		return strVal(r.strString)
	case KindSymbol:
		return strVal(r.strSymbol)
	case KindBigInt:
		return strVal(r.strBigint)
	case KindObject:
		if v.obj().flags&objIsHTMLDDA != 0 {
			return strVal(r.strUndefined)
		}
		if v.obj().flags&objCallable != 0 {
			return strVal(r.strFunction)
		}
		return strVal(r.strObject)
	}
	return strVal(r.strUndefined)
}

// requireObjectCoercible implements §7.2.1.
func (r *Runtime) requireObjectCoercible(v Value) {
	if v.k == KindUndefined || v.k == KindNull {
		panic(r.newTypeError("Cannot convert undefined or null to object"))
	}
}

// ---------------------------------------------------------------------------
// operators

// isLooselyEqual implements §7.2.14 IsLooselyEqual.
func (r *Runtime) isLooselyEqual(x, y Value) bool {
	for {
		if x.k == y.k {
			return strictEquals(x, y)
		}
		if x.IsNullish() && y.IsNullish() {
			return true
		}
		if x.k == KindObject && x.obj().flags&objIsHTMLDDA != 0 && y.IsNullish() ||
			y.k == KindObject && y.obj().flags&objIsHTMLDDA != 0 && x.IsNullish() {
			return true
		}
		switch {
		case x.k == KindNumber && y.k == KindString:
			return x.n == stringToNumber(y.str())
		case x.k == KindString && y.k == KindNumber:
			return stringToNumber(x.str()) == y.n
		case x.k == KindBigInt && y.k == KindString:
			b, ok := stringToBigInt(y.str())
			if !ok {
				return false
			}
			return x.big().Cmp(b) == 0
		case x.k == KindString && y.k == KindBigInt:
			x, y = y, x
			continue
		case x.k == KindBool:
			x = Number(x.n)
			continue
		case y.k == KindBool:
			y = Number(y.n)
			continue
		case (x.k == KindString || x.k == KindNumber || x.k == KindBigInt || x.k == KindSymbol) && y.k == KindObject:
			y = r.toPrimitive(y, hintDefault)
			continue
		case x.k == KindObject && (y.k == KindString || y.k == KindNumber || y.k == KindBigInt || y.k == KindSymbol):
			x = r.toPrimitive(x, hintDefault)
			continue
		case x.k == KindBigInt && y.k == KindNumber:
			return bigEqualsNumber(x.big(), y.n)
		case x.k == KindNumber && y.k == KindBigInt:
			return bigEqualsNumber(y.big(), x.n)
		}
		return false
	}
}

func bigEqualsNumber(b *big.Int, f float64) bool {
	if f != f || math.IsInf(f, 0) || f != math.Trunc(f) {
		return false
	}
	bf := new(big.Float).SetInt(b)
	return bf.Cmp(big.NewFloat(f)) == 0
}

// compareBigNumber returns -1/0/1 comparing bigint b with number f; ok=false
// if f is NaN.
func compareBigNumber(b *big.Int, f float64) (int, bool) {
	if f != f {
		return 0, false
	}
	if math.IsInf(f, 1) {
		return -1, true
	}
	if math.IsInf(f, -1) {
		return 1, true
	}
	bf := new(big.Float).SetInt(b)
	return bf.Cmp(big.NewFloat(f)), true
}

// isLessThan implements §7.2.13 IsLessThan. Returns (result, defined).
func (r *Runtime) isLessThan(x, y Value, leftFirst bool) (bool, bool) {
	var px, py Value
	if leftFirst {
		px = r.toPrimitive(x, hintNumber)
		py = r.toPrimitive(y, hintNumber)
	} else {
		py = r.toPrimitive(y, hintNumber)
		px = r.toPrimitive(x, hintNumber)
	}
	if px.k == KindString && py.k == KindString {
		return px.str().Compare(py.str()) < 0, true
	}
	if px.k == KindBigInt && py.k == KindString {
		ny, ok := stringToBigInt(py.str())
		if !ok {
			return false, false
		}
		return px.big().Cmp(ny) < 0, true
	}
	if px.k == KindString && py.k == KindBigInt {
		nx, ok := stringToBigInt(px.str())
		if !ok {
			return false, false
		}
		return nx.Cmp(py.big()) < 0, true
	}
	nx := r.toNumeric(px)
	ny := r.toNumeric(py)
	if nx.k == KindNumber && ny.k == KindNumber {
		if nx.n != nx.n || ny.n != ny.n {
			return false, false
		}
		return nx.n < ny.n, true
	}
	if nx.k == KindBigInt && ny.k == KindBigInt {
		return nx.big().Cmp(ny.big()) < 0, true
	}
	if nx.k == KindBigInt {
		c, ok := compareBigNumber(nx.big(), ny.n)
		return c < 0, ok
	}
	c, ok := compareBigNumber(ny.big(), nx.n)
	return c > 0, ok
}

// addValues implements the + operator (§13.15.3 ApplyStringOrNumericBinaryOperator).
func (r *Runtime) addValues(a, b Value) Value {
	if a.k == KindNumber && b.k == KindNumber {
		return Number(a.n + b.n)
	}
	if a.k == KindString && b.k == KindString {
		return strVal(r.concat(a.str(), b.str()))
	}
	pa := r.toPrimitive(a, hintDefault)
	pb := r.toPrimitive(b, hintDefault)
	if pa.k == KindString || pb.k == KindString {
		return strVal(r.concat(r.toString(pa), r.toString(pb)))
	}
	na := r.toNumeric(pa)
	nb := r.toNumeric(pb)
	if na.k == KindNumber && nb.k == KindNumber {
		return Number(na.n + nb.n)
	}
	if na.k == KindBigInt && nb.k == KindBigInt {
		return bigVal(new(big.Int).Add(na.big(), nb.big()))
	}
	panic(r.newTypeError("Cannot mix BigInt and other types, use explicit conversions"))
}

// arith applies a numeric binary operator (other than +).
func (r *Runtime) arith(op int, a, b Value) Value {
	na := r.toNumeric(a)
	nb := r.toNumeric(b)
	if na.k == KindNumber && nb.k == KindNumber {
		return Number(numberOp(op, na.n, nb.n))
	}
	if na.k == KindBigInt && nb.k == KindBigInt {
		return bigVal(r.bigintOp(op, na.big(), nb.big()))
	}
	panic(r.newTypeError("Cannot mix BigInt and other types, use explicit conversions"))
}

const (
	opSub = iota
	opMul
	opDiv
	opMod
	opPow
	opShl
	opSar
	opShr
	opAnd
	opOr
	opXor
)

func numberOp(op int, x, y float64) float64 {
	switch op {
	case opSub:
		return x - y
	case opMul:
		return x * y
	case opDiv:
		return x / y
	case opMod:
		return jsMod(x, y)
	case opPow:
		return jsPow(x, y)
	case opShl:
		return float64(toInt32f(x) << (toUint32f(y) & 31))
	case opSar:
		return float64(toInt32f(x) >> (toUint32f(y) & 31))
	case opShr:
		return float64(toUint32f(x) >> (toUint32f(y) & 31))
	case opAnd:
		return float64(toInt32f(x) & toInt32f(y))
	case opOr:
		return float64(toInt32f(x) | toInt32f(y))
	case opXor:
		return float64(toInt32f(x) ^ toInt32f(y))
	}
	return math.NaN()
}

func jsMod(x, y float64) float64 {
	if y == 0 || math.IsInf(x, 0) || x != x || y != y {
		return math.NaN()
	}
	if math.IsInf(y, 0) {
		return x
	}
	ax, ay := math.Abs(x), math.Abs(y)
	if ax < ay {
		return x
	}
	// (a number from 2^53 on is an integer: what products of integers are
	// rounded to has an exact remainder too)
	if ax < 1<<63 && ay < 1<<53 && ax == math.Trunc(ax) && ay == math.Trunc(ay) {
		return math.Copysign(float64(int64(ax)%int64(ay)), x)
	}
	return math.Mod(x, y)
}

// jsPow implements Number::exponentiate (§6.1.6.1.3), with V8's results.
func jsPow(x, y float64) float64 { return fdlibm.Pow(x, y) }

// instanceofOperator implements §13.10.2 InstanceofOperator.
func (r *Runtime) instanceofOperator(v, target Value) bool {
	if target.k != KindObject {
		panic(r.newTypeError("Right-hand side of 'instanceof' is not an object"))
	}
	h := r.getMethod(target, symHasInstance)
	if h.k != KindUndefined {
		return toBoolean(r.call(h, target, v))
	}
	if !target.isCallable() {
		panic(r.newTypeError("Right-hand side of 'instanceof' is not callable"))
	}
	return r.ordinaryHasInstance(target, v)
}

// ordinaryHasInstance implements §7.3.21 OrdinaryHasInstance.
func (r *Runtime) ordinaryHasInstance(c, o Value) bool {
	if !c.isCallable() {
		return false
	}
	if bf, ok := c.obj().internal().(*boundFunc); ok {
		return r.instanceofOperator(o, objVal(bf.target))
	}
	if o.k != KindObject {
		return false
	}
	p := r.get(c.obj(), atomPrototype, c)
	if p.k != KindObject {
		shown := ""
		if p.k == KindSymbol {
			shown = r.symbolDescriptiveString(p.sym())
		} else {
			shown = r.toString(p).String()
		}
		panic(r.newTypeError("Function has non-object prototype '%s' in instanceof check", shown))
	}
	proto := p.obj()
	for ob := r.getPrototypeOf(o.obj()); ob != nil; ob = r.getPrototypeOf(ob) {
		if ob == proto {
			return true
		}
	}
	return false
}

// getMethod implements §7.3.11 GetMethod.
func (r *Runtime) getMethod(v Value, key Atom) Value {
	f := r.getV(v, key)
	if f.IsNullish() {
		return Undefined
	}
	if !f.isCallable() {
		panic(r.newTypeError("%s is not a function", r.atoms.goString(key)))
	}
	return f
}

// toStringForConcat is ToString used by template literals.
func (r *Runtime) valueToGoString(v Value) string {
	switch v.k {
	case KindSymbol:
		return r.symbolDescriptiveString(v.sym())
	case KindObject:
		defer func() { recover() }()
	}
	return r.toString(v).String()
}

func (r *Runtime) symbolDescriptiveString(s *Symbol) string {
	if s.desc == nil {
		return "Symbol()"
	}
	return "Symbol(" + s.desc.String() + ")"
}

// stringToBigInt implements §7.1.14 StringToBigInt.
func stringToBigInt(s *String) (*big.Int, bool) {
	t := trimString(s, 3)
	if !t.isASCII() {
		return nil, false
	}
	str := t.ascii()
	if str == "" {
		return new(big.Int), true
	}
	base := 10
	if len(str) > 2 && str[0] == '0' {
		switch str[1] {
		case 'x', 'X':
			base = 16
		case 'o', 'O':
			base = 8
		case 'b', 'B':
			base = 2
		}
		if base != 10 {
			str = str[2:]
		}
	}
	neg := false
	if base == 10 && (str[0] == '+' || str[0] == '-') {
		neg = str[0] == '-'
		str = str[1:]
	}
	if str == "" {
		return nil, false
	}
	for i := 0; i < len(str); i++ {
		if digitVal(str[i]) >= base {
			return nil, false
		}
	}
	b, ok := new(big.Int).SetString(str, base)
	if !ok {
		return nil, false
	}
	if neg {
		b.Neg(b)
	}
	return b, true
}

func (r *Runtime) bigintOp(op int, x, y *big.Int) *big.Int {
	z := new(big.Int)
	switch op {
	case opSub:
		return z.Sub(x, y)
	case opMul:
		return z.Mul(x, y)
	case opDiv:
		if y.Sign() == 0 {
			panic(r.newRangeError("Division by zero"))
		}
		return z.Quo(x, y)
	case opMod:
		if y.Sign() == 0 {
			panic(r.newRangeError("Division by zero"))
		}
		return z.Rem(x, y)
	case opPow:
		if y.Sign() < 0 {
			panic(r.newRangeError("negative exponent"))
		}
		if y.BitLen() > 32 {
			panic(r.newRangeError("BigInt is too large"))
		}
		return z.Exp(x, y, nil)
	case opShl, opSar:
		n := y
		left := op == opShl
		if n.Sign() < 0 {
			n = new(big.Int).Neg(n)
			left = !left
		}
		if !n.IsInt64() || n.Int64() > 1<<30 {
			if left && x.Sign() != 0 {
				panic(r.newRangeError("BigInt is too large"))
			}
			if x.Sign() < 0 {
				return big.NewInt(-1)
			}
			return z
		}
		if left {
			return z.Lsh(x, uint(n.Int64()))
		}
		return z.Rsh(x, uint(n.Int64()))
	case opShr:
		panic(r.newTypeError("BigInts have no unsigned right shift, use >> instead"))
	case opAnd:
		return z.And(x, y)
	case opOr:
		return z.Or(x, y)
	case opXor:
		return z.Xor(x, y)
	}
	return z
}

// canonicalNumericIndexString implements §7.1.21.
func (r *Runtime) namesNumber(key Atom) bool {
	_, ok := r.canonicalNumericIndexString(key)
	return ok
}

func (r *Runtime) canonicalNumericIndexString(key Atom) (float64, bool) {
	if key.isIndex() {
		return float64(key.index()), true
	}
	if r.atoms.isSymbol(key) {
		return 0, false
	}
	s := r.atoms.toString(key)
	if s.n == 0 {
		return 0, false
	}
	// ToString of a Number starts with a digit, '-', 'I' (Infinity) or 'N'
	// (NaN): other keys ("length", "set", …) are not canonical numeric
	// strings, without the round trip below
	if c := s.At(0); (c < '0' || c > '9') && c != '-' && c != 'I' && c != 'N' {
		return 0, false
	}
	if s.n == 2 && s.At(0) == '-' && s.At(1) == '0' {
		return math.Copysign(0, -1), true
	}
	n := stringToNumber(s)
	if s.n == 0 || !r.toString(Number(n)).Equals(s) {
		return 0, false
	}
	return n, true
}

func isASCIIDigits(s string) bool {
	return strings.IndexFunc(s, func(c rune) bool { return c < '0' || c > '9' }) < 0
}
