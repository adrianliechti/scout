package js

// What the WebAssembly runtime needs of strings and of the objects that stand
// for its structs and arrays.

import "slices"

// StringU16 returns a string value with a copy of the UTF-16 code units.
func StringU16(u []uint16) Value {
	if len(u) == 0 {
		return strVal(emptyString)
	}
	var or uint16
	for _, c := range u {
		or |= c
	}
	if or >= 0x80 {
		return strVal(wideString(slices.Clone(u)))
	}
	s, b := newASCII(len(u))
	for i, c := range u {
		b[i] = byte(c)
	}
	return strVal(s)
}

// StringOf returns s as a value.
func StringOf(s *String) Value { return strVal(s) }

// Concat returns a and b as one string; ok is false if that would be longer
// than a string can be.
func Concat(a, b *String) (v Value, ok bool) {
	if a.Len()+b.Len() > maxStringLength {
		return Undefined, false
	}
	return strVal(concatStrings(a, b)), true
}

// AppendU16 appends s's UTF-16 code units to u.
func (s *String) AppendU16(u []uint16) []uint16 { return appendU16(u, s) }

// opaque is the behavior of an object that stands for one of WebAssembly's:
// it has no prototype and no properties, and takes none.
type opaque struct{ baseExotic }

func (opaque) refuse(r *Runtime) bool {
	panic(r.newTypeError("WebAssembly objects are opaque"))
}

func (x opaque) defineOwnProperty(r *Runtime, _ *Object, _ Atom, _ *PropertyDescriptor) bool {
	return x.refuse(r)
}
func (x opaque) set(r *Runtime, _ *Object, _ Atom, _, _ Value) bool   { return x.refuse(r) }
func (x opaque) deleteProperty(r *Runtime, _ *Object, _ Atom) bool    { return x.refuse(r) }
func (x opaque) setPrototypeOf(r *Runtime, _ *Object, _ *Object) bool { return x.refuse(r) }
func (opaque) getPrototypeOf(*Runtime, *Object) *Object               { return nil }
func (opaque) isExtensible(*Runtime, *Object) bool                    { return false }
func (opaque) preventExtensions(*Runtime, *Object) bool               { return true }

// NewOpaque creates an object of WebAssembly's. weakly is called before a
// WeakRef, a FinalizationRegistry or a weak collection's key first refers
// to it: until then nobody can tell whether it is gone.
func (r *Runtime) NewOpaque(weakly func(*Object)) *Object {
	return newExtObject(Object{shape: r.exoticRoot}, objExt{internal: weakly, exotic: opaque{}})
}

// heldWeakly tells the host that o is held weakly, if it is to know.
func (o *Object) heldWeakly() {
	if !o.isExotic() {
		return
	}
	if tell, ok := o.internal().(func(*Object)); ok {
		o.ext.internal = nil
		tell(o)
	}
}
