package ax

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
func jsDescribe(v js.Value) string             { return jsport.Describe(v) }
func throwErr(err error)                       { jsport.ThrowErr(err) }
func throwValue(v js.Value)                    { jsport.ThrowValue(v) }
func throwPanic(x any)                         { jsport.ThrowPanic(x) }
func guardFn(f js.Func) js.Func                { return jsport.GuardFn(f) }
func must[T any](v T, err error) T             { return jsport.Must[T](v, err) }
func toStr(v js.Value) string                  { return jsport.ToStr(v) }
func toNum(v js.Value) float64                 { return jsport.ToNum(v) }
func kindName(k js.Kind) string                { return jsport.KindName(k) }
func toInt(v js.Value) int64                   { return jsport.ToInt(v) }
func toObj(v js.Value) *js.Object              { return jsport.ToObj(v) }
func isJSWhite(r rune) bool                    { return jsport.IsJSWhite(r) }
func stringToNumber(s string) float64          { return jsport.StringToNumber(s) }
func jsGet(o *js.Object, name string) js.Value { return jsport.Get(o, name) }
func jsGetv(v js.Value, name string) js.Value  { return jsport.Getv(v, name) }
func protoOf(o *js.Object) *js.Object          { return jsport.ProtoOf(o) }
func keysOf(o *js.Object) []string             { return jsport.KeysOf(o) }
func propFlags(writable, configurable, enumerable bool) js.PropFlags {
	return jsport.PropFlags(writable, configurable, enumerable)
}
func defineData(o *js.Object, name string, v js.Value, writable, configurable, enumerable bool) error {
	return jsport.DefineData(o, name, v, writable, configurable, enumerable)
}
func defineDataAtom(o *js.Object, key js.Atom, v js.Value, writable, configurable, enumerable bool) error {
	return jsport.DefineDataAtom(o, key, v, writable, configurable, enumerable)
}
func defineAccessorProp(o *js.Object, name string, getter, setter js.Value, configurable, enumerable bool) error {
	return jsport.DefineAccessorProp(o, name, getter, setter, configurable, enumerable)
}
func sameObj(v js.Value, o *js.Object) bool               { return jsport.SameObj(v, o) }
func isNullish(v js.Value) bool                           { return jsport.IsNullish(v) }
func newFn(re *js.Realm, name string, f js.Func) js.Value { return jsport.NewFn(re, name, f) }
func newArray(re *js.Realm, vals []js.Value) *js.Object   { return jsport.NewArray(re, vals) }
func strArray(re *js.Realm, items []string) *js.Object    { return jsport.StrArray(re, items) }
func toValue(re *js.Realm, x any) js.Value                { return jsport.ToValue(re, x) }
func sortedKeys[V any](m map[string]V) []string           { return jsport.SortedKeys[V](m) }
func exportValue(v js.Value) any                          { return jsport.ExportValue(v) }
func exportStrings(v js.Value) []string                   { return jsport.ExportStrings(v) }
func asObj(v js.Value) (*js.Object, bool)                 { return jsport.AsObj(v) }
func newTypeError(re *js.Realm, format string, args ...any) *js.Object {
	return jsport.NewTypeError(re, format, args...)
}
func promiseState(p *js.Object) js.PromiseState          { return jsport.PromiseState(p) }
func promiseResult(p *js.Object) js.Value                { return jsport.PromiseResult(p) }
func exportTo(v js.Value, dst any) error                 { return jsport.ExportTo(v, dst) }
func arrayBufferBytes(v js.Value) ([]byte, bool)         { return jsport.ArrayBufferBytes(v) }
func objValue(o *js.Object, err error) (js.Value, error) { return jsport.ObjValue(o, err) }
