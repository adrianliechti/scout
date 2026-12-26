// Package jsport holds the helpers between Go code ported from goja and the
// scout/js engine (see browser/ENGINE.md). Packages use them through the
// unexported wrappers tools/gojaport emits (browser/jsbind.go, cdp/jsport.go...).
package jsport

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/js"
)

// Helpers between the browser and the JavaScript engine (scout/js). See
// ENGINE.md for the design. Most of them keep the shape the bindings had on
// the previous engine, so that tools/gojaport can translate code
// mechanically.

// Callable is a JavaScript function seen from Go.
type Callable func(this js.Value, args ...js.Value) (js.Value, error)

// AssertFunction returns v as a Callable when it is a function.
func AssertFunction(v js.Value) (Callable, bool) {
	o := v.Object()
	if o == nil || !o.IsCallable() {
		return nil, false
	}
	return o.Call, true
}

// AssertConstructor returns a function constructing v when it is a
// constructor.
func AssertConstructor(v js.Value) (func(args ...js.Value) (*js.Object, error), bool) {
	o := v.Object()
	if o == nil || !o.IsConstructor() {
		return nil, false
	}
	return o.Construct, true
}

// construct implements `new ctor(...args)`.
func Construct(ctor js.Value, args ...js.Value) (*js.Object, error) {
	o := ctor.Object()
	if o == nil || !o.IsConstructor() {
		return nil, js.TypeError("%s is not a constructor", Describe(ctor))
	}
	return o.Construct(args...)
}

func Describe(v js.Value) string {
	if s, ok := v.AsString(); ok {
		return strconv.Quote(s)
	}
	return v.String()
}

// ---------------------------------------------------------------------------
// Throwing from deep inside a binding
//
// Natives return errors. Helpers that detect an error deep in the call tree
// of a native (thisNode, validateName, a property read that throws, ...)
// may instead panic with a *HostThrow; the binding boundary (CatchThrow,
// installed by the class layer and NewFn) turns it into the native's error
// result. Never let a *HostThrow escape a binding: Exotic hooks and Go code
// that runs outside JavaScript Must use the error-returning APIs.

type HostThrow struct{ err error }

func (t *HostThrow) Error() string { return t.err.Error() }
func (t *HostThrow) Unwrap() error { return t.err }

// ThrowErr throws err (a js.TypeError, js.DOMException, *js.Exception, ...).
func ThrowErr(err error) { panic(&HostThrow{err}) }

// ThrowValue throws a JavaScript value.
func ThrowValue(v js.Value) { panic(&HostThrow{js.Throw(v)}) }

// CatchThrow is deferred by binding boundaries: it converts a *HostThrow
// panic into the error result. Other panics (the engine's exceptions, Go
// bugs) continue unchanged.
func CatchThrow(err *error) {
	if r := recover(); r != nil {
		if t, ok := r.(*HostThrow); ok {
			*err = t.err
			return
		}
		panic(r)
	}
}

// GuardFn installs the binding boundary around a native function.
func GuardFn(f js.Func) js.Func {
	return func(call *js.Call) (v js.Value, err error) {
		defer CatchThrow(&err)
		return f(call)
	}
}

// Must returns v, throwing err from the enclosing binding.
func Must[T any](v T, err error) T {
	if err != nil {
		ThrowErr(err)
	}
	return v
}

// ---------------------------------------------------------------------------
// Conversions (WebIDL / ECMAScript; object conversions may run user code and
// throw from the enclosing binding)

// ToStr implements ToString.
func ToStr(v js.Value) string {
	if s, ok := v.AsString(); ok {
		return s
	}
	if o := v.Object(); o != nil {
		return Must(o.Runtime().ToString(v))
	}
	return v.String()
}

// ToNum implements ToNumber.
func ToNum(v js.Value) float64 {
	switch v.Kind() {
	case js.KindNumber:
		return v.Float()
	case js.KindUndefined:
		return math.NaN()
	case js.KindNull:
		return 0
	case js.KindBool:
		if v.BoolValue() {
			return 1
		}
		return 0
	case js.KindString:
		s, _ := v.AsString()
		return StringToNumber(s)
	case js.KindObject:
		o := v.Object()
		return Must(o.Runtime().ToNumber(v))
	}
	ThrowErr(js.TypeError("Cannot convert a %s value to a number", strings.ToLower(KindName(v.Kind()))))
	return 0
}

func KindName(k js.Kind) string {
	switch k {
	case js.KindSymbol:
		return "Symbol"
	case js.KindBigInt:
		return "BigInt"
	}
	return "value"
}

// ToInt converts like the old engine's ToInteger: ToNumber, truncated,
// NaN as 0, saturating at the int64 range.
func ToInt(v js.Value) int64 {
	f := ToNum(v)
	switch {
	case f != f:
		return 0
	case f >= math.MaxInt64:
		return math.MaxInt64
	case f <= math.MinInt64:
		return math.MinInt64
	}
	return int64(f)
}

// ToObj implements ToObject.
func ToObj(v js.Value) *js.Object {
	if o := v.Object(); o != nil {
		return o
	}
	ThrowErr(js.TypeError("Cannot convert undefined or null to object"))
	return nil
}

// IsJSWhite reports ECMAScript WhiteSpace and LineTerminator characters.
func IsJSWhite(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// StringToNumber implements StringToNumber (ECMA-262 §7.1.4.1.1).
func StringToNumber(s string) float64 {
	s = strings.TrimFunc(s, IsJSWhite)
	if s == "" {
		return 0
	}
	if len(s) > 2 && s[0] == '0' {
		base := 0
		switch s[1] {
		case 'x', 'X':
			base = 16
		case 'o', 'O':
			base = 8
		case 'b', 'B':
			base = 2
		}
		if base != 0 {
			f := 0.0
			for _, ch := range s[2:] {
				d := digitVal(ch)
				if d < 0 || d >= base {
					return math.NaN()
				}
				f = f*float64(base) + float64(d)
			}
			return f
		}
	}
	body := s
	if body[0] == '+' || body[0] == '-' {
		body = body[1:]
	}
	if body == "Infinity" {
		if s[0] == '-' {
			return math.Inf(-1)
		}
		return math.Inf(1)
	}
	for _, ch := range body {
		if !(ch >= '0' && ch <= '9' || ch == '.' || ch == 'e' || ch == 'E' || ch == '+' || ch == '-') {
			return math.NaN()
		}
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		if ne, ok := err.(*strconv.NumError); ok && ne.Err == strconv.ErrRange {
			return f
		}
		return math.NaN()
	}
	return f
}

func digitVal(ch rune) int {
	switch {
	case ch >= '0' && ch <= '9':
		return int(ch - '0')
	case ch >= 'a' && ch <= 'z':
		return int(ch-'a') + 10
	case ch >= 'A' && ch <= 'Z':
		return int(ch-'A') + 10
	}
	return -1
}

// ---------------------------------------------------------------------------
// Objects

// Get reads o[name]; an exception thrown by a getter is thrown from the
// enclosing binding. A nil object reads as undefined.
func Get(o *js.Object, name string) js.Value {
	if o == nil {
		return js.Undefined
	}
	return Must(o.Get(name))
}

// Getv reads v[name] for an object value (undefined otherwise).
func Getv(v js.Value, name string) js.Value { return Get(v.Object(), name) }

// ProtoOf returns [[GetPrototypeOf]]() (nil for null).
func ProtoOf(o *js.Object) *js.Object { return Must(o.Prototype()) }

// KeysOf returns Object.keys(o).
func KeysOf(o *js.Object) []string { return Must(o.Keys()) }

func PropFlags(writable, configurable, enumerable bool) js.PropFlags {
	var f js.PropFlags
	if writable {
		f |= js.Writable
	}
	if configurable {
		f |= js.Configurable
	}
	if enumerable {
		f |= js.Enumerable
	}
	return f
}

// DefineData defines an own data property.
func DefineData(o *js.Object, name string, v js.Value, writable, configurable, enumerable bool) error {
	return o.DefineValue(o.Runtime().Atom(name), v, PropFlags(writable, configurable, enumerable))
}

// DefineDataAtom defines an own data property with an atom (symbol) key.
func DefineDataAtom(o *js.Object, key js.Atom, v js.Value, writable, configurable, enumerable bool) error {
	return o.DefineValue(key, v, PropFlags(writable, configurable, enumerable))
}

// DefineAccessorProp defines an own accessor property from function values
// (undefined/null: absent).
func DefineAccessorProp(o *js.Object, name string, getter, setter js.Value, configurable, enumerable bool) error {
	return o.DefineAccessor(o.Runtime().Atom(name), getter.Object(), setter.Object(), PropFlags(false, configurable, enumerable))
}

// IsNullish reports undefined or null.
func IsNullish(v js.Value) bool { return v.IsNullish() }

// ---------------------------------------------------------------------------
// Creating values

// NewFn creates a native function in realm re; *HostThrow panics inside f
// become exceptions.
func NewFn(re *js.Realm, name string, f js.Func) js.Value {
	return re.NewFunction(name, 0, GuardFn(f)).Value()
}

// NewArray creates an array of values.
func NewArray(re *js.Realm, vals []js.Value) *js.Object { return re.NewArray(vals...) }

// StrArray creates an array of strings.
func StrArray(re *js.Realm, items []string) *js.Object {
	vals := make([]js.Value, len(items))
	for i, s := range items {
		vals[i] = js.Str(s)
	}
	return re.NewArrayOf(vals)
}

// ToValue converts a Go value: primitives, values, objects, native
// functions, slices and string-keyed maps of those (recursively). Other
// types panic, so that a missed conversion fails loudly.
func ToValue(re *js.Realm, x any) js.Value {
	switch v := x.(type) {
	case nil:
		return js.Null
	case js.Value:
		return v
	case *js.Object:
		return js.ObjectValue(v)
	case string:
		return js.Str(v)
	case bool:
		return js.Bool(v)
	case int:
		return js.Int(int64(v))
	case int32:
		return js.Int(int64(v))
	case int64:
		return js.Int(v)
	case uint32:
		return js.Int(int64(v))
	case uint64:
		return js.Number(float64(v))
	case float32:
		return js.Number(float64(v))
	case float64:
		return js.Number(v)
	case js.Func:
		return NewFn(re, "", v)
	case func(*js.Call) (js.Value, error):
		return NewFn(re, "", v)
	case []js.Value:
		return re.NewArray(v...).Value()
	case []string:
		return StrArray(re, v).Value()
	case []int:
		vals := make([]js.Value, len(v))
		for i, n := range v {
			vals[i] = js.Int(int64(n))
		}
		return re.NewArrayOf(vals).Value()
	case []float64:
		vals := make([]js.Value, len(v))
		for i, n := range v {
			vals[i] = js.Number(n)
		}
		return re.NewArrayOf(vals).Value()
	case []any:
		vals := make([]js.Value, len(v))
		for i, e := range v {
			vals[i] = ToValue(re, e)
		}
		return re.NewArrayOf(vals).Value()
	case []map[string]any:
		vals := make([]js.Value, len(v))
		for i, e := range v {
			vals[i] = ToValue(re, e)
		}
		return re.NewArrayOf(vals).Value()
	case map[string]any:
		o := re.NewObject()
		for _, k := range SortedKeys(v) {
			_ = o.Set(k, ToValue(re, v[k]))
		}
		return o.Value()
	case map[string]string:
		o := re.NewObject()
		for _, k := range SortedKeys(v) {
			_ = o.Set(k, js.Str(v[k]))
		}
		return o.Value()
	case error:
		return re.NewError(js.KindError, v.Error()).Value()
	}
	// Any other Go value becomes an opaque object that exports it (goja's
	// ToValue wrapped Go values the same way).
	return re.NewInstance(goValueClass, x).Value()
}

// goValueClass is the class of the opaque objects wrapping Go values.
var goValueClass = js.NewClass(js.ClassSpec{Name: "Object", NoToStringTag: true})

func SortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	// insertion order is lost in Go maps; sort for determinism
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}

// ExportValue converts a value to Go like the old engine's Export: nil,
// bool, int64 (integral numbers), float64, string, []any (arrays),
// map[string]any (other objects, enumerable own properties), or the
// *js.Object for functions.
func ExportValue(v js.Value) any { return exportValue(v, map[*js.Object]bool{}) }

// exportValue exports v; an object already being exported (a cycle) is nil.
func exportValue(v js.Value, path map[*js.Object]bool) any {
	switch v.Kind() {
	case js.KindUndefined, js.KindNull:
		return nil
	case js.KindBool:
		return v.BoolValue()
	case js.KindNumber:
		f := v.Float()
		if f == math.Trunc(f) && math.Abs(f) < 1<<53 && !(f == 0 && math.Signbit(f)) {
			return int64(f)
		}
		return f
	case js.KindString:
		s, _ := v.AsString()
		return s
	case js.KindBigInt:
		return v.Export() // *big.Int
	case js.KindObject:
		o := v.Object()
		if o.IsCallable() || o.IsPromise() {
			return o
		}
		if o.Class() == goValueClass {
			return o.Host()
		}
		if path[o] {
			return nil
		}
		path[o] = true
		defer delete(path, o)
		if o.IsArray() {
			els := Must(o.Elements())
			out := make([]any, len(els))
			for i, e := range els {
				out[i] = exportValue(e, path)
			}
			return out
		}
		m := map[string]any{}
		for _, k := range KeysOf(o) {
			m[k] = exportValue(Get(o, k), path)
		}
		return m
	}
	return v.String()
}

// ExportStrings converts an array-like of strings (ToString of each item).
func ExportStrings(v js.Value) []string {
	o := v.Object()
	if o == nil {
		return nil
	}
	els := Must(o.Elements())
	out := make([]string, len(els))
	for i, e := range els {
		out[i] = ToStr(e)
	}
	return out
}

// AsObj returns v as an object (the old `v.(*goja.Object)` with ok).
func AsObj(v js.Value) (*js.Object, bool) {
	o := v.Object()
	return o, o != nil
}

// NewTypeError creates a TypeError object of realm re.
func NewTypeError(re *js.Realm, format string, args ...any) *js.Object {
	msg := format
	if len(args) > 0 {
		msg = fmt.Sprintf(format, args...)
	}
	return re.NewError(js.KindTypeError, msg)
}

// PromiseState returns the state of a promise object.
func PromiseState(p *js.Object) js.PromiseState {
	s, _ := p.PromiseState()
	return s
}

// PromiseResult returns the fulfillment value or rejection reason.
func PromiseResult(p *js.Object) js.Value {
	_, v := p.PromiseState()
	return v
}

// ExportTo converts v like goja's Runtime.ExportTo for the destinations
// the browser uses: *[]string and *[][]string from arrays (or array-likes).
func ExportTo(v js.Value, dst any) error {
	o := v.Object()
	if o == nil {
		return fmt.Errorf("cannot export %s to %T", KindName(v.Kind()), dst)
	}
	elems, err := o.Elements()
	if err != nil {
		return err
	}
	switch d := dst.(type) {
	case *[]string:
		out := make([]string, len(elems))
		for i, e := range elems {
			s, err := o.Runtime().ToString(e)
			if err != nil {
				return err
			}
			out[i] = s
		}
		*d = out
	case *[][]string:
		out := make([][]string, len(elems))
		for i, e := range elems {
			if err := ExportTo(e, &out[i]); err != nil {
				return err
			}
		}
		*d = out
	default:
		panic(fmt.Sprintf("ExportTo: unsupported destination %T", dst))
	}
	return nil
}

// ArrayBufferBytes returns the bytes of an ArrayBuffer (not a view).
func ArrayBufferBytes(v js.Value) ([]byte, bool) {
	o := v.Object()
	if o == nil || o.ClassName() != "ArrayBuffer" {
		return nil, false
	}
	return o.Bytes()
}

// ObjValue adapts an (*Object, error) result to (Value, error).
func ObjValue(o *js.Object, err error) (js.Value, error) {
	if o == nil {
		return js.Undefined, err
	}
	return o.Value(), err
}
