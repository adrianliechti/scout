//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

// # Regular expressions that nobody sees
//
// A literal makes a new object each time, most often for one call: /x/.test(s),
// s.replace(/x/g, ""). For a function that does no more with it than that the
// optimizer leaves the object out (opt_objects.go) and has the builtin called
// with one that is always the same, which no program can get hold of: another
// builtin does that, which looks first whether everything of RegExp is as it
// was, so that no function of the program is called with it.

// madeRegExp is what optimized code needs of a literal.
type madeRegExp struct {
	d     *regexpData
	lent  *Object // for the calls
	calls [regexpCallCount]regexpCall
}

// madeRegExp returns what the literal of pattern and flags makes.
func (r *Runtime) madeRegExp(pattern, flags *String) *madeObject {
	o := r.newRegExpFromLiteral(pattern, flags)
	d := o.internal().(*regexpData)
	for i := range r.realm.regexpCalls {
		if c := &r.realm.regexpCalls[i]; c.borrowed == nil {
			c.borrowed = r.borrowRegExp(i, c.fn)
		}
	}
	return &madeObject{proto: r.regexpProto, root: r.regexpInstShape, regexp: &madeRegExp{d, o, r.realm.regexpCalls}}
}

// borrowRegExp returns the function that is called for fn with an object that
// is lent.
func (r *Runtime) borrowRegExp(call int, fn *Object) *Object {
	nf := fn.native()
	var borrowed *Object
	borrowed = r.newNativeFunc(nf.name, 1, func(r *Runtime, this Value, args []Value) Value {
		of, s := &this, arg(args, 0)
		if call >= regexpMatch {
			of, s = &args[0], this
		}
		o := of.obj()
		o.slots[0] = Number(0)
		plain := !s.IsObject() && r.fastRegExp(o) != nil
		switch call {
		case regexpReplace: // (a function may be called while the object is in use)
			plain = plain && !arg(args, 1).IsObject()
		case regexpSplit:
			limit := arg(args, 1)
			plain = plain && r.plainRegExpCtor() && (limit.IsUndefined() || limit.IsNumber())
		}
		if plain {
			return nf.fn(r, this, args)
		}
		*of = objVal(r.newRegExpOf(o.internal().(*regexpData)))
		r.popFrame() // (it is not to be seen in stack traces)
		v := r.call(objVal(fn), this, args...)
		r.pushNativeFrame(borrowed, this, nil)
		return v
	})
	return borrowed
}
