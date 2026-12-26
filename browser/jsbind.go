package browser

import (
	"github.com/adrianliechti/scout/internal/jsport"
	"github.com/adrianliechti/scout/js"
)

// Helpers emitted by tools/gojaport (implemented in internal/jsport).

type (
	callable  = jsport.Callable
	hostThrow = jsport.HostThrow
)

// catchThrow is deferred by binding boundaries: it converts a *hostThrow
// panic into the error result (it must call recover itself).
func catchThrow(err *error) {
	if r := recover(); r != nil {
		if t, ok := r.(*hostThrow); ok {
			*err = t.Unwrap()
			return
		}
		panic(r)
	}
}

func assertFunction(v js.Value) (callable, bool) { return jsport.AssertFunction(v) }
func assertConstructor(v js.Value) (func(args ...js.Value) (*js.Object, error), bool) {
	return jsport.AssertConstructor(v)
}
func jsConstruct(ctor js.Value, args ...js.Value) (*js.Object, error) {
	return jsport.Construct(ctor, args...)
}
func throwErr(err error)                       { jsport.ThrowErr(err) }
func throwValue(v js.Value)                    { jsport.ThrowValue(v) }
func must[T any](v T, err error) T             { return jsport.Must[T](v, err) }
func toStr(v js.Value) string                  { return jsport.ToStr(v) }
func toNum(v js.Value) float64                 { return jsport.ToNum(v) }
func toInt(v js.Value) int64                   { return jsport.ToInt(v) }
func toObj(v js.Value) *js.Object              { return jsport.ToObj(v) }
func jsGet(o *js.Object, name string) js.Value { return jsport.Get(o, name) }
func jsGetv(v js.Value, name string) js.Value  { return jsport.Getv(v, name) }
func protoOf(o *js.Object) *js.Object          { return jsport.ProtoOf(o) }
func keysOf(o *js.Object) []string             { return jsport.KeysOf(o) }
func defineData(o *js.Object, name string, v js.Value, writable, configurable, enumerable bool) error {
	return jsport.DefineData(o, name, v, writable, configurable, enumerable)
}
func defineDataAtom(o *js.Object, key js.Atom, v js.Value, writable, configurable, enumerable bool) error {
	return jsport.DefineDataAtom(o, key, v, writable, configurable, enumerable)
}

// defineAccessorProp defines an accessor property. Anonymous accessor
// functions take WebIDL's names ("get x", "set x"), and a setter its one
// argument.
func defineAccessorProp(o *js.Object, name string, getter, setter js.Value, configurable, enumerable bool) error {
	idlAccessorFn(getter, "get "+name, 0)
	idlAccessorFn(setter, "set "+name, 1)
	return jsport.DefineAccessorProp(o, name, getter, setter, configurable, enumerable)
}

// idlAccessorFn names an anonymous accessor function name and raises a
// length of 0 to length.
func idlAccessorFn(v js.Value, name string, length int) {
	f := v.Object()
	if f == nil || !f.IsFunction() {
		return
	}
	rt := f.Runtime()
	if n, ok := f.OwnData("name"); ok && n.IsString() && n.String() == "" {
		_ = f.DefineValue(rt.Atom("name"), js.Str(name), js.Configurable)
	}
	if l, ok := f.OwnData("length"); ok && length > 0 && l.IsNumber() && l.Float() == 0 {
		_ = f.DefineValue(rt.Atom("length"), js.Int(int64(length)), js.Configurable)
	}
}

// newFnN is newFn with the function's length.
func newFnN(re *js.Realm, name string, length int, f js.Func) js.Value {
	v := newFn(re, name, f)
	_ = v.Object().DefineValue(re.Runtime().Atom("length"), js.Int(int64(length)), js.Configurable)
	return v
}
func isNullish(v js.Value) bool { return jsport.IsNullish(v) }
func newFn(re *js.Realm, name string, f js.Func) js.Value {
	return jsport.NewFn(re, name, func(call *js.Call) (js.Value, error) {
		v, err := f(call)
		if o := v.Object(); o != nil && err == nil {
			v = mapWindow(re, call, o, v)
		}
		return v, err
	})
}
func newArray(re *js.Realm, vals []js.Value) *js.Object { return jsport.NewArray(re, vals) }
func strArray(re *js.Realm, items []string) *js.Object  { return jsport.StrArray(re, items) }
func toValue(re *js.Realm, x any) js.Value              { return jsport.ToValue(re, x) }
func sortedKeys[V any](m map[string]V) []string         { return jsport.SortedKeys[V](m) }
func exportValue(v js.Value) any                        { return jsport.ExportValue(v) }

// stringOf returns v if it is a string (without exporting an object, which
// may be large or cyclic).
func stringOf(v js.Value) (string, bool) {
	if v.Kind() != js.KindString {
		return "", false
	}
	s, _ := v.AsString()
	return s, true
}

// arrayLen returns the length of an array object.
func arrayLen(o *js.Object) (int, bool) {
	if o == nil || !o.IsArray() {
		return 0, false
	}
	return int(toInt(jsGet(o, "length"))), true
}
func exportStrings(v js.Value) []string   { return jsport.ExportStrings(v) }
func asObj(v js.Value) (*js.Object, bool) { return jsport.AsObj(v) }
func newTypeError(re *js.Realm, format string, args ...any) *js.Object {
	return jsport.NewTypeError(re, format, args...)
}
func promiseResult(p *js.Object) js.Value                { return jsport.PromiseResult(p) }
func exportTo(v js.Value, dst any) error                 { return jsport.ExportTo(v, dst) }
func arrayBufferBytes(v js.Value) ([]byte, bool)         { return jsport.ArrayBufferBytes(v) }
func objValue(o *js.Object, err error) (js.Value, error) { return jsport.ObjValue(o, err) }
