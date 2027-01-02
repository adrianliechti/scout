package js

import (
	"errors"
	"fmt"
)

// ErrorKind selects a native error constructor.
type ErrorKind int

// Native error kinds.
const (
	KindError          ErrorKind = errError
	KindEvalError      ErrorKind = errEval
	KindRangeError     ErrorKind = errRange
	KindReferenceError ErrorKind = errReference
	KindSyntaxError    ErrorKind = errSyntax
	KindTypeError      ErrorKind = errType
	KindURIError       ErrorKind = errURI
)

// Error is a native JavaScript error to be thrown by a host function. It is
// materialized as an error object of the current realm when thrown.
type Error struct {
	Kind    ErrorKind
	Message string
}

func (e *Error) Error() string { return errorNames[e.Kind] + ": " + e.Message }

// JSValue implements Throwable.
func (e *Error) JSValue(re *Realm) Value {
	r := re.rt
	return objVal(r.newError(int(e.Kind), e.Message))
}

func newErr(kind ErrorKind, format string, args []any) error {
	msg := format
	if len(args) > 0 {
		msg = fmt.Sprintf(format, args...)
	}
	return &Error{Kind: kind, Message: msg}
}

// TypeError returns an error that throws a TypeError.
func TypeError(format string, args ...any) error { return newErr(KindTypeError, format, args) }

// RangeError returns an error that throws a RangeError.
func RangeError(format string, args ...any) error { return newErr(KindRangeError, format, args) }

// SyntaxError returns an error that throws a SyntaxError.
func SyntaxError(format string, args ...any) error { return newErr(KindSyntaxError, format, args) }

// ReferenceError returns an error that throws a ReferenceError.
func ReferenceError(format string, args ...any) error {
	return newErr(KindReferenceError, format, args)
}

// EvalError returns an error that throws an EvalError.
func EvalError(format string, args ...any) error { return newErr(KindEvalError, format, args) }

// Errorf returns an error that throws a plain Error.
func Errorf(format string, args ...any) error { return newErr(KindError, format, args) }

// Throwable is implemented by errors that know which JavaScript value to
// throw. JSValue is called in the realm that throws.
type Throwable interface {
	error
	JSValue(re *Realm) Value
}

type thrownValue struct{ v Value }

func (t *thrownValue) Error() string           { return "thrown value" }
func (t *thrownValue) JSValue(re *Realm) Value { return t.v }

// Throw returns an error that throws v.
func Throw(v Value) error { return &thrownValue{v} }

// DOMExceptionError throws a DOMException of the current realm.
type DOMExceptionError struct {
	Name    string
	Message string
}

func (e *DOMExceptionError) Error() string { return e.Name + ": " + e.Message }

// JSValue implements Throwable.
func (e *DOMExceptionError) JSValue(re *Realm) Value {
	return re.rt.newDOMException(e.Message, e.Name).val
}

// DOMException returns an error that throws a DOMException with the given
// name ("NotFoundError", "SyntaxError", ...) and message.
func DOMException(name, message string) error {
	return &DOMExceptionError{Name: name, Message: message}
}

// goErrorData is stored on Error objects created from arbitrary Go errors.
type goErrorData struct{ err error }

// throwGoError throws err as a JavaScript exception (see the package
// documentation for the mapping).
func (r *Runtime) throwGoError(err error) {
	panic(r.exceptionFromGo(err))
}

func (r *Runtime) exceptionFromGo(err error) any {
	var exc *Exception
	if errors.As(err, &exc) && exc.r == r {
		if exc.unrun { // (the one that the host was given: the script that called it runs)
			return &Exception{r: r, val: exc.val, goErr: exc.goErr}
		}
		return exc
	}
	var ie *InterruptedError
	if errors.As(err, &ie) {
		return ie
	}
	var t Throwable
	if errors.As(err, &t) {
		return &Exception{r: r, val: t.JSValue((*Realm)(r.realm)), goErr: err}
	}
	o := r.newError(errError, err.Error())
	o.extend().internal = &goErrorData{err}
	return &Exception{r: r, val: objVal(o), goErr: err}
}

// Unwrap returns the Go error a host function returned, when the
// exception originates from one.
func (e *Exception) Unwrap() error {
	if e.goErr != nil {
		return e.goErr
	}
	if e.val.IsObject() {
		if d, ok := e.val.obj().internal().(*goErrorData); ok {
			return d.err
		}
	}
	return nil
}

// SetDOMExceptionClass has the realm make the exceptions of DOMException with
// this name with ctor, a class derived from it that is given the message:
// some names have become classes, such as QuotaExceededError.
func (re *Realm) SetDOMExceptionClass(name string, ctor *Object) {
	if re.domExceptionClasses == nil {
		re.domExceptionClasses = map[string]*Object{}
	}
	re.domExceptionClasses[name] = ctor
}
