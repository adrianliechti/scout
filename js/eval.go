package js

import (
	"fmt"
	"os"

	"github.com/adrianliechti/scout/js/parser"
)

// compile compiles a parsed program for this runtime.
func (r *Runtime) compile(prog *parser.Program, src *sourceInfo, kind int, ev *evalContext) (*funcCode, error) {
	c := newCompiler(r, prog, src)
	fc, err := c.compileProgram(kind, ev)
	if err == nil && debugDisassemble {
		fmt.Fprintln(os.Stderr, fc.disassemble())
	}
	return fc, err
}

// runProgramCode runs compiled top-level code with the given this value.
func (r *Runtime) runProgramCode(fc *funcCode, this Value) Value {
	return r.runProgramWithCells(fc, this, nil)
}

func (r *Runtime) runProgramInst(fc *funcCode, ci *codeInst, this Value) Value {
	fnObj := r.newClosure(fc, ci, nil)
	c := fnObj.internal.(*closure)
	fr := r.newFrame(fnObj, c, this, nil, nil)
	v, _ := r.exec(fr)
	return v
}

func (r *Runtime) runProgramWithCells(fc *funcCode, this Value, cells []*Cell) Value {
	fnObj := r.newClosure(fc, newCodeInst(fc), cells)
	c := fnObj.internal.(*closure)
	fr := r.newFrame(fnObj, c, this, nil, nil)
	v, _ := r.exec(fr)
	return v
}

// evalCall implements a call through an identifier named eval: a direct
// eval when the callee is %eval% (§19.2.1.1 PerformEval), an ordinary call
// otherwise.
func (r *Runtime) evalCall(fr *frame, this, fn Value, args []Value, scopeIdx int) Value {
	if fn.k != KindObject || fn.obj() != r.evalFn {
		if fn.k != KindObject || fn.obj().flags&objCallable == 0 {
			panic(r.newTypeError("eval is not a function"))
		}
		return r.callObj(fn.obj(), this, args)
	}
	x := r.evalCode(arg(args, 0))
	if x.k != KindString {
		return x
	}
	es := fr.code.evalScopes[scopeIdx]
	cells := make([]*Cell, len(es.vars))
	for i, ev := range es.vars {
		if ev.cap.fromCell {
			c := fr.cells[ev.cap.idx]
			if c == nil {
				c = &Cell{v: uninit}
				fr.cells[ev.cap.idx] = c
			}
			cells[i] = c
		} else {
			cells[i] = fr.clo.cells[ev.cap.idx]
		}
	}
	src := x.str().WTF8()
	prog, err := parser.Parse(src, parser.Options{
		File:               "",
		Strict:             es.strict,
		AllowNewTarget:     es.allowNewTarget,
		AllowSuperProperty: es.allowSuperProp,
		AllowSuperCall:     es.allowSuperCall,
		InClassFieldInit:   es.inClassField,
	})
	if err != nil {
		panic(r.syntaxErrorFrom(err))
	}
	ctx := &evalContext{scope: es, cells: cells, direct: true}
	fc, err := r.compile(prog, r.evalSource(src, prog, fr, false), progEval, ctx)
	if err != nil {
		panic(r.syntaxErrorFrom(err))
	}
	thisv := fr.this
	if fr.code.isArrow || thisv.k == kindUninit {
		thisv = Undefined
	}
	return r.runProgramWithCells(fc, thisv, cells)
}

// evalCode is the source eval compiles for x: a code-like object
// (SetCodeLike) stands for its string value (HostGetCodeForEval of the
// Dynamic Code Brand Checks proposal); any other value is returned as is.
func (r *Runtime) evalCode(x Value) Value {
	if x.k == KindObject && x.obj().flags&objCodeLike != 0 {
		return strVal(r.toString(x))
	}
	return x
}

// indirectEval implements the global eval function (§19.2.1).
func (r *Runtime) indirectEval(x Value) Value {
	x = r.evalCode(x)
	if x.k != KindString {
		return x
	}
	src := x.str().WTF8()
	prog, err := parser.Parse(src, parser.Options{})
	if err != nil {
		panic(r.syntaxErrorFrom(err))
	}
	fc, err := r.compile(prog, r.evalSource(src, prog, r.scriptFrame(), false), progEval, nil)
	if err != nil {
		panic(r.syntaxErrorFrom(err))
	}
	return r.runProgramCode(fc, r.globalThis())
}

// scriptFrame returns the innermost frame running script code (not a
// builtin's), the one V8 credits with an indirect eval or a Function
// constructor call.
func (r *Runtime) scriptFrame() *frame {
	for i := len(r.frames) - 1; i >= 0; i-- {
		if fr := r.frames[i]; fr.code != nil && fr.code.source != nil && !fr.code.source.builtin {
			return fr
		}
	}
	return nil
}

// evalSource describes code that the script running in caller compiles
// with eval or the Function constructor: V8 names it by its sourceURL, or
// else by where it came from, as in "eval at f (url:1:2)".
func (r *Runtime) evalSource(src string, prog *parser.Program, caller *frame, dynFn bool) *sourceInfo {
	si := &sourceInfo{src: src, eval: true, dynFn: dynFn, sourceURL: prog.SourceURL}
	if caller == nil {
		si.origin = "eval at <anonymous>"
		return si
	}
	cs := caller.code.source
	si.referrer = cs.importReferrer()
	name := ""
	if !caller.code.isProgram {
		name = caller.code.debugName()
	}
	if name == "" {
		name = "<anonymous>"
	}
	where := cs.evalOrigin()
	if !cs.eval {
		l, c := cs.ownPosition(caller.code.offset(caller.pc))
		where = cs.file + ":" + itoa(l) + ":" + itoa(c)
	}
	si.origin = "eval at " + name + " (" + where + ")"
	return si
}

// compileScript parses and compiles a script.
func (r *Runtime) compileScript(name, src string, strict bool) (*funcCode, error) {
	return r.compileSource(&sourceInfo{file: name, src: src}, strict)
}

// compileBuiltin is compileScript for the embedder's code (CompileBuiltin).
func (r *Runtime) compileBuiltin(name, src string) (*funcCode, error) {
	return r.compileSource(&sourceInfo{file: name, src: src, builtin: true}, false)
}

// compileScriptAt compiles a script that starts lineOff lines and colOff
// columns into its resource.
func (r *Runtime) compileScriptAt(name, src string, lineOff, colOff int, strict bool) (*funcCode, error) {
	si := &sourceInfo{file: name, src: src, lineOff: lineOff, colOff: colOff, colLine: 1}
	return r.compileSource(si, strict)
}

// compileSource compiles the script si describes.
func (r *Runtime) compileSource(si *sourceInfo, strict bool) (*funcCode, error) {
	prog, err := parser.Parse(si.src, parser.Options{File: si.file, Strict: strict})
	if err != nil {
		if se, ok := err.(*parser.SyntaxError); ok && se.Line > 0 {
			c := *se
			c.Line, c.Column = si.inResource(se.Line, se.Column)
			err = &c
		}
		return nil, r.syntaxError(err, true)
	}
	si.sourceURL = prog.SourceURL
	fc, err := r.compile(prog, si, progScript, nil)
	if err != nil {
		return nil, r.syntaxError(err, true)
	}
	return fc, nil
}

// RunScript compiles and runs a script in the main realm, returning its
// completion value.
func (r *Runtime) RunScript(name, src string) (v Value, err error) {
	return r.Realm().RunScript(name, src)
}

// Eval runs src as a script and then drains the job queue.
func (r *Runtime) Eval(name, src string) (Value, error) {
	v, err := r.RunScript(name, src)
	if err != nil {
		return v, err
	}
	return v, r.RunJobs()
}
