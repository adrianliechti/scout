package js

import (
	"math"
	"math/big"
	"unsafe"
)

// Kind is the type tag of a Value.
type Kind uint8

// Value kinds. The first eight correspond to ECMAScript language types.
const (
	KindUndefined Kind = iota
	KindNull
	KindBool
	KindNumber
	KindString
	KindSymbol
	KindBigInt
	KindObject

	// internal kinds; never visible to scripts
	kindEmpty    // array hole / absent value
	kindUninit   // binding in its temporal dead zone
	kindAccessor // property slot holding an *accessor
	kindInternal // p holds an internal Go pointer (iterRecord, ...)
	kindLazy     // global placeholder of a lazily built builtin (see lazy.go)
)

// Value is a JavaScript value. It is a small tagged struct (16 bytes) that is
// passed by value; numbers, booleans, undefined and null do not allocate.
//
// n is the kind of the value, or for a number its bits and numberBias, which
// puts them all after the kinds: like the NaN boxing of other engines, but for
// the pointer, which Go's collector has to find. One comparison of n tells
// whether the value is of a kind, and the zero Value is undefined.
type Value struct {
	p unsafe.Pointer
	n uint64
}

const (
	numberBias = 32
	// kindTrue is n for true, that of false is KindBool.
	kindTrue = uint64(KindBool) | 16
	kindMask = 15
)

var (
	Undefined = Value{}
	Null      = Value{n: uint64(KindNull)}
	True      = Value{n: kindTrue}
	False     = Value{n: uint64(KindBool)}
	empty     = Value{n: uint64(kindEmpty)}
	uninit    = Value{n: uint64(kindUninit)}
	nanValue  = Value{n: numberBits(math.NaN())}
)

// numberBits returns n for a number that is no NaN of somebody else's: some
// of those would be taken for a kind.
func numberBits(f float64) uint64 { return math.Float64bits(f) + numberBias }

// Number returns a number value.
func Number(f float64) Value {
	if f != f {
		return nanValue
	}
	return Value{n: numberBits(f)}
}

// Int returns a number value for an integer.
func Int(i int64) Value { return Value{n: numberBits(float64(i))} }

// setNum makes *v, a number, the result f of an operation on numbers.
func (v *Value) setNum(f float64) { v.n = numberBits(f) }

// Bool returns a boolean value.
func Bool(b bool) Value {
	if b {
		return True
	}
	return False
}

// StringValue returns a string value from a Go (UTF-8 or WTF-8) string.
func StringValue(s string) Value { return strVal(NewString(s)) }

func strVal(s *String) Value        { return Value{n: uint64(KindString), p: unsafe.Pointer(s)} }
func symVal(s *Symbol) Value        { return Value{n: uint64(KindSymbol), p: unsafe.Pointer(s)} }
func bigVal(b *big.Int) Value       { return Value{n: uint64(KindBigInt), p: unsafe.Pointer(b)} }
func accessorVal(a *accessor) Value { return Value{n: uint64(kindAccessor), p: unsafe.Pointer(a)} }

// ObjectValue wraps an object pointer (nil yields null).
func ObjectValue(o *Object) Value {
	if o == nil {
		return Null
	}
	return Value{n: uint64(KindObject), p: unsafe.Pointer(o)}
}

func objVal(o *Object) Value { return Value{n: uint64(KindObject), p: unsafe.Pointer(o)} }

// Kind returns the value's type tag.
func (v Value) Kind() Kind {
	if v.n >= numberBias {
		return KindNumber
	}
	return Kind(v.n & kindMask)
}

func (v Value) IsUndefined() bool { return v.n == uint64(KindUndefined) }
func (v Value) IsNull() bool      { return v.n == uint64(KindNull) }
func (v Value) IsNullish() bool   { return v.n <= uint64(KindNull) }
func (v Value) IsObject() bool    { return v.n == uint64(KindObject) }
func (v Value) IsString() bool    { return v.n == uint64(KindString) }
func (v Value) IsNumber() bool    { return v.n >= numberBias }
func (v Value) IsBool() bool      { return v.n&^16 == uint64(KindBool) }
func (v Value) IsSymbol() bool    { return v.n == uint64(KindSymbol) }
func (v Value) IsBigInt() bool    { return v.n == uint64(KindBigInt) }
func (v Value) isEmpty() bool     { return v.n == uint64(kindEmpty) }
func (v Value) isUninit() bool    { return v.n == uint64(kindUninit) }
func (v Value) isAccessor() bool  { return v.n == uint64(kindAccessor) }
func (v Value) isLazy() bool      { return v.n == uint64(kindLazy) }

// Object returns the object pointer, or nil if v is not an object.
func (v Value) Object() *Object {
	if !v.IsObject() {
		return nil
	}
	return (*Object)(v.p)
}

func (v Value) obj() *Object  { return (*Object)(v.p) }
func (v Value) str() *String  { return (*String)(v.p) }
func (v Value) sym() *Symbol  { return (*Symbol)(v.p) }
func (v Value) big() *big.Int { return (*big.Int)(v.p) }
func (v Value) accessor() *accessor {
	a := (*accessor)(v.p)
	if a != nil && a.lazy != nil {
		a.lazy.resolveAccessor(a)
	}
	return a
}

// rawAccessor is accessor for code that must not build a LazyGroup.
func (v Value) rawAccessor() *accessor { return (*accessor)(v.p) }

// num returns the number that v is.
func (v Value) num() float64 { return math.Float64frombits(v.n - numberBias) }

// Float returns the number payload (only meaningful for numbers).
func (v Value) Float() float64 {
	if v.IsNumber() {
		return v.num()
	}
	return 0
}

// BoolValue returns the boolean payload (only meaningful for booleans).
func (v Value) BoolValue() bool { return v.n == kindTrue }

// StringPtr returns the *String payload, or nil.
func (v Value) StringPtr() *String {
	if !v.IsString() {
		return nil
	}
	return v.str()
}

// isCallable reports whether v is a callable object (§7.2.3 IsCallable).
func (v Value) isCallable() bool {
	return v.IsObject() && v.obj().flags&objCallable != 0
}

// isConstructor implements §7.2.4 IsConstructor.
func (v Value) isConstructor() bool {
	return v.IsObject() && v.obj().flags&objConstructor != 0
}

// sameValue implements §7.2.10 SameValue.
func sameValue(a, b Value) bool {
	if a.IsNumber() && b.IsNumber() {
		return a.n == b.n || a.num() != a.num() && b.num() != b.num()
	}
	return sameValueNonNumber(a, b)
}

// sameValueZero implements §7.2.11 SameValueZero.
func sameValueZero(a, b Value) bool {
	if a.IsNumber() && b.IsNumber() {
		return a.num() == b.num() || a.num() != a.num() && b.num() != b.num()
	}
	return sameValueNonNumber(a, b)
}

// sameValueNonNumber compares two values of which one is not a number.
func sameValueNonNumber(a, b Value) bool {
	if a.n != b.n {
		return false
	}
	if a.p == b.p {
		return true
	}
	switch a.n {
	case uint64(KindString):
		return a.str().Equals(b.str())
	case uint64(KindBigInt):
		return a.big().Cmp(b.big()) == 0
	}
	return false
}

// strictEquals implements §7.2.15 IsStrictlyEqual.
func strictEquals(a, b Value) bool {
	if a.IsNumber() && b.IsNumber() {
		return a.num() == b.num()
	}
	return sameValueNonNumber(a, b)
}

// indexValue returns the index of the first of the values that is x (as
// strictEquals has it) or missing, or how many there are.
func indexValue(vals []Value, x Value) int {
	switch {
	case x.IsNumber():
		f := x.num()
		for i := range vals {
			if v := vals[i]; v.IsNumber() && v.num() == f || v.isEmpty() {
				return i
			}
		}
	case x.IsString() || x.IsBigInt():
		for i := range vals {
			if v := vals[i]; v.n == x.n && sameValueNonNumber(v, x) || v.isEmpty() {
				return i
			}
		}
	default:
		for i := range vals {
			if v := vals[i]; v == x || v.isEmpty() {
				return i
			}
		}
	}
	return len(vals)
}

// accessor is the value stored in a property slot for accessor properties.
type accessor struct {
	get *Object
	set *Object
	// lazy makes get and set when one is first needed (nil: they are made).
	lazy  lazyAccessor
	reads uint8 // see getterReads
}

// A lazyAccessor is a *LazyGroup or a *hostAccessor.
type lazyAccessor interface{ resolveAccessor(a *accessor) }

func (a *accessor) getterValue() Value {
	if a.get == nil {
		return Undefined
	}
	return objVal(a.get)
}

func (a *accessor) setterValue() Value {
	if a.set == nil {
		return Undefined
	}
	return objVal(a.set)
}

// Cell holds a captured variable (closure variable).
type Cell struct {
	v Value
}

func internalVal(p unsafe.Pointer) Value { return Value{n: uint64(kindInternal), p: p} }
