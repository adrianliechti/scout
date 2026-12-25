package js

import (
	_ "embed"
	"slices"
	"strings"
	"sync"

	"github.com/adrianliechti/scout/js/parser"
)

// # Builtins in JavaScript
//
// A builtin in Go is a call that leaves compiled code, which takes longer than
// what the small ones do, as charAt.
//
// One that calls a function of a script for each element (forEach) would
// have to go from compiled code to Go for it, and from there to compiled code
// each time. Written in JavaScript it is compiled as scripts are, and the
// optimizer has both it and the function that it calls in place of its call.
// The optimizer keeps what it learns of these builtins for each call of one
// apart (Runtime.ownFeedback): all of a page's code shares them.
//
// Scripts see them as they see the others: they are no constructors, and
// toString and stack traces show them as native code.

//go:embed script_builtins.js
var builtinsJS string

// builtinCode has the code of the functions in script_builtins.js by their names.
var builtinCode = sync.OnceValue(func() map[string]*funcCode {
	prog, err := parser.Parse(builtinsJS, parser.Options{File: "script_builtins.js"})
	if err != nil {
		panic(err)
	}
	c := newCompiler(nil, prog, &sourceInfo{file: "script_builtins.js", src: builtinsJS, builtin: true, native: true})
	fc, err := c.compileProgram(progScript, nil)
	if err != nil {
		panic(err)
	}
	markShared(c, fc)
	m := map[string]*funcCode{}
	for _, f := range fc.funcs {
		m[f.name] = f
		if _, name, ok := strings.Cut(f.name, "."); ok {
			f.name = name
		}
	}
	return m
})

// callJS calls the function name of script_builtins.js, which scripts do not
// know.
func (r *Runtime) callJS(name string, args ...Value) Value {
	f := r.inJS[name]
	if f == nil {
		fc := builtinCode()[name]
		f = r.newClosure(fc, newCodeInst(fc), nil)
		if r.inJS == nil {
			r.inJS = map[string]*Object{}
		}
		r.inJS[name] = f
	}
	return r.call(objVal(f), Undefined, args...)
}

// defineJS adds the function name of script_builtins.js to obj, with that length.
func (r *Runtime) defineJS(obj *Object, name string, length int) *Object {
	fc := builtinCode()[name]
	inst := newCodeInst(fc)
	inst.fnSlots = []Value{Int(int64(length)), strVal(sharedName(fc.name))}
	f := r.newClosure(fc, inst, nil)
	r.setOwn(obj, r.atoms.internGo(fc.name), objVal(f), propHidden)
	return f
}

// emitForList compiles for (const [k, v] of ...) in script_builtins.js, which is
// for $map and $set.
func (fs *funcState) emitForList(n *parser.ForOfStmt, sc *scope) {
	inner := fs.enterBlock(n, sc)
	fs.emitExpr(n.Right, inner)
	iter := fs.newReg()
	fs.emit(OpPutLoc, int32(iter), 0)
	e := fs.loopEntry(nil)
	fs.bind(e.continueL)
	fs.freshLoopCells(inner)
	fs.labelRef(fs.emit(OpListNext, int32(iter), 0), e.breakL, 1)
	for _, x := range n.Left.(*parser.VarDecl).List[0].Target.(*parser.ArrayPattern).Elems {
		fs.emitBindingInit(x, inner, true)
	}
	fs.emitStmt(n.Body, inner)
	fs.jump(OpJmp, e.continueL, 0)
	fs.popCtrl()
	fs.bind(e.breakL)
	fs.leaveBlock(inner, sc)
}

// builtinHelpers are the names, without the $, of the functions in Go that
// script_builtins.js calls (OpBuiltin).
var builtinHelpers = []string{"species", "flatten", "copy", "emptyReduce", "map", "set", "indexOf", "includes", "at", "stringAt", "charAt", "parseInt"}

func (r *Runtime) builtinHelper(i int32, args []Value) Value {
	switch builtinHelpers[i] {
	case "species": // ArraySpeciesCreate
		return objVal(r.arraySpeciesCreate(args[0].obj(), int64(args[1].num())))
	case "flatten":
		// adds a value, or its elements if it is an array, to an array from an
		// index on, and returns the next one
		a, v, to := args[0].obj(), args[1], int64(args[2].num())
		if !r.isArray(v) {
			r.createDataPropertyOrThrow(a, r.keyOf(to), v)
			return Number(float64(to + 1))
		}
		return Number(float64(r.flatten(a, v.obj(), r.lengthOf(v.obj()), to, 0)))
	case "copy":
		return objVal(r.newArrayFrom(slices.Clone(args[0].obj().elements())))
	case "map", "set": // an iteration of the Map or Set args[0] for the callback args[1]
		class := classMap
		if builtinHelpers[i] == "set" {
			class = classSet
		}
		m := r.thisMap(args[0], class, "forEach")
		r.callbackArg(args[1:], "")
		return ptrVal(r.listRecord(m, iterKindEntries))
	case "indexOf":
		return r.arrayIndexOf(args[0].obj(), int64(args[1].num()), args[2], args[3])
	case "includes":
		return r.arrayIncludes(args[0].obj(), int64(args[1].num()), args[2], args[3])
	case "at":
		return r.arrayAt(args[0].obj(), int64(args[1].num()), args[2])
	case "stringAt":
		return r.stringAt(r.thisStr(args[0], "at"), args[1])
	case "charAt":
		return r.charAt(r.thisStr(args[0], "charAt"), args[1])
	case "parseInt":
		if args[0].Kind() == KindString && (args[1].IsUndefined() || args[1] == Int(10)) {
			if n, ok := args[0].str().decimal(); ok {
				return Number(float64(n))
			}
		}
		return Number(r.parseInt(r.toString(args[0]), args[1]))
	case "emptyReduce":
		panic(r.newTypeError("Reduce of empty array with no initial value"))
	}
	return Undefined
}

// emitHelper compiles a call in script_builtins.js of what the engine has for it,
// $name(...).
func (fs *funcState) emitHelper(name string, n *parser.CallExpr, sc *scope) {
	args := n.Args
	if name == "call" {
		fs.emitExpr(args[1], sc)
		fs.emitExpr(args[0], sc)
		args = args[2:]
	}
	for _, a := range args {
		fs.emitExpr(a, sc)
	}
	fs.setPos(n)
	switch name {
	case "object":
		fs.op(OpToObject)
	case "length":
		fs.emit(OpGetField, int32(atomLength), fs.newCache())
		fs.op(OpToLength)
	case "callable":
		fs.op(OpCallable)
	case "call":
		fs.emit(OpCall, int32(len(args)), 0)
	case "define":
		fs.emit3(OpPutElem, 0, 0, 1)
		fs.op(OpUndef)
	default:
		i := slices.Index(builtinHelpers, name)
		if i < 0 {
			panic("js: there is no $" + name)
		}
		fs.emit(OpBuiltin, int32(i), int32(len(args)))
	}
}
