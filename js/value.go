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

// Value is a JavaScript value. It is a small tagged struct (24 bytes) that is
// passed by value; numbers, booleans, undefined and null do not allocate.
type Value struct {
	p unsafe.Pointer
	n float64
	k Kind
}

var (
	Undefined = Value{}
	Null      = Value{k: KindNull}
	True      = Value{k: KindBool, n: 1}
	False     = Value{k: KindBool, n: 0}
	empty     = Value{k: kindEmpty}
	uninit    = Value{k: kindUninit}
	nanValue  = Value{k: KindNumber, n: math.NaN()}
)

// Number returns a number value.
func Number(f float64) Value { return Value{k: KindNumber, n: f} }

// Int returns a number value for an integer.
func Int(i int64) Value { return Value{k: KindNumber, n: float64(i)} }

// Bool returns a boolean value.
func Bool(b bool) Value {
	if b {
		return True
	}
	return False
}

// StringValue returns a string value from a Go (UTF-8 or WTF-8) string.
func StringValue(s string) Value { return strVal(NewString(s)) }

func strVal(s *String) Value        { return Value{k: KindString, p: unsafe.Pointer(s)} }
func symVal(s *Symbol) Value        { return Value{k: KindSymbol, p: unsafe.Pointer(s)} }
func bigVal(b *big.Int) Value       { return Value{k: KindBigInt, p: unsafe.Pointer(b)} }
func accessorVal(a *accessor) Value { return Value{k: kindAccessor, p: unsafe.Pointer(a)} }

// ObjectValue wraps an object pointer (nil yields null).
func ObjectValue(o *Object) Value {
	if o == nil {
		return Null
	}
	return Value{k: KindObject, p: unsafe.Pointer(o)}
}

func objVal(o *Object) Value { return Value{k: KindObject, p: unsafe.Pointer(o)} }

// Kind returns the value's type tag.
func (v Value) Kind() Kind { return v.k }

func (v Value) IsUndefined() bool { return v.k == KindUndefined }
func (v Value) IsNull() bool      { return v.k == KindNull }
func (v Value) IsNullish() bool   { return v.k == KindUndefined || v.k == KindNull }
func (v Value) IsObject() bool    { return v.k == KindObject }
func (v Value) IsString() bool    { return v.k == KindString }
func (v Value) IsNumber() bool    { return v.k == KindNumber }
func (v Value) IsBool() bool      { return v.k == KindBool }
func (v Value) IsSymbol() bool    { return v.k == KindSymbol }
func (v Value) IsBigInt() bool    { return v.k == KindBigInt }

// Object returns the object pointer, or nil if v is not an object.
func (v Value) Object() *Object {
	if v.k != KindObject {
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
		a.lazy.resolve()
	}
	return a
}

// rawAccessor is accessor for code that must not build a LazyGroup.
func (v Value) rawAccessor() *accessor { return (*accessor)(v.p) }

// Float returns the number payload (only meaningful for numbers).
func (v Value) Float() float64 { return v.n }

// BoolValue returns the boolean payload (only meaningful for booleans).
func (v Value) BoolValue() bool { return v.n != 0 }

// StringPtr returns the *String payload, or nil.
func (v Value) StringPtr() *String {
	if v.k != KindString {
		return nil
	}
	return v.str()
}

// isCallable reports whether v is a callable object (§7.2.3 IsCallable).
func (v Value) isCallable() bool {
	return v.k == KindObject && v.obj().flags&objCallable != 0
}

// isConstructor implements §7.2.4 IsConstructor.
func (v Value) isConstructor() bool {
	return v.k == KindObject && v.obj().flags&objConstructor != 0
}

// sameValue implements §7.2.10 SameValue.
func sameValue(a, b Value) bool {
	if a.k != b.k {
		return false
	}
	if a.k == KindNumber {
		if a.n != a.n && b.n != b.n {
			return true
		}
		if a.n == 0 && b.n == 0 {
			return math.Signbit(a.n) == math.Signbit(b.n)
		}
		return a.n == b.n
	}
	return sameValueNonNumber(a, b)
}

// sameValueZero implements §7.2.11 SameValueZero.
func sameValueZero(a, b Value) bool {
	if a.k == KindNumber && b.k == KindNumber {
		if a.n != a.n && b.n != b.n {
			return true
		}
		return a.n == b.n
	}
	if a.k != b.k {
		return false
	}
	return sameValueNonNumber(a, b)
}

func sameValueNonNumber(a, b Value) bool {
	switch a.k {
	case KindUndefined, KindNull:
		return true
	case KindBool:
		return a.n == b.n
	case KindString:
		return a.p == b.p || a.str().Equals(b.str())
	case KindBigInt:
		return a.big().Cmp(b.big()) == 0
	default:
		return a.p == b.p
	}
}

// strictEquals implements §7.2.15 IsStrictlyEqual.
func strictEquals(a, b Value) bool {
	if a.k == KindNumber && b.k == KindNumber {
		return a.n == b.n
	}
	if a.k != b.k {
		return false
	}
	return sameValueNonNumber(a, b)
}

// accessor is the value stored in a property slot for accessor properties.
type accessor struct {
	get *Object
	set *Object
	// lazy builds get and set when one is first needed (lazy_group.go).
	lazy *LazyGroup
}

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

func internalVal(p unsafe.Pointer) Value { return Value{k: kindInternal, p: p} }
