package js

import (
	"fmt"
	"math"
	"os"
	"slices"
	"sync"

	"github.com/adrianliechti/scout/js/parser"
)

// # Functions compiled when they are first called
//
// A page calls few of the functions that its scripts have. Those of some size
// are parsed when the script is, for their errors and for the variables of the
// functions around them that they use, and dropped again (dropper). What is
// left is a funcCode without the code: enough to make closures. The first call
// parses the function once more and compiles it (Runtime.compileLazy).
//
// The code of shared scripts (Compile) is complete from the beginning: it is of
// no runtime, and does not change.

// lazyMin is the length of the text from which on functions are compiled when
// they are called (shorter ones are as fast to compile as to describe), and
// lazyScriptMin the least length of a script in which any are.
//
// SCOUT_JS_LAZY changes them, for tests and measurements: "always" is for all
// functions that can be, "never" for none.
var lazyMin, lazyScriptMin = lazyLimits(os.Getenv("SCOUT_JS_LAZY"))

func lazyLimits(mode string) (function, script int) {
	switch mode {
	case "always":
		parser.ClearDropped = true
		return 0, 0
	case "never":
		return math.MaxInt, math.MaxInt
	}
	return 200, 1 << 10
}

// droppedInfo is what the compiler needs to know of a function that was
// dropped (parser.Dropped.Info).
type droppedInfo struct {
	free      []string // the names it uses that are not its own
	private   []privateRef
	nparams   int
	length    int
	templates bool // it has a tagged template
}

// lazyCode is how to compile a function.
type lazyCode struct {
	f      *parser.Func
	module *moduleInfo
	vars   []lazyVar // that it captures, in the order of funcCode.captures
}

// lazyVar is a variable of the functions around one, as it was where the
// function is created.
type lazyVar struct {
	name         string
	kind         varKind
	tdz, isConst bool
}

// dropper decides which functions of a script are left for later.
type dropper struct {
	c     *compiler
	rs    resolver
	outer *scope
}

// dropFrom returns the parser's option Drop for the ordinary script, module or
// indirect eval si.
func dropFrom(si *sourceInfo) func(*parser.Func) (*parser.Dropped, error) {
	if len(si.src) < lazyScriptMin {
		return nil
	}
	return newDropper(si).drop
}

func newDropper(si *sourceInfo) *dropper {
	d := &dropper{c: newCompiler(nil, nil, si)}
	d.rs.c, d.rs.free = d.c, &droppedInfo{}
	d.outer = newScope(scEvalOuter, nil, d.c.dummyParent())
	d.c.pool = &scopePool{}
	return d
}

// drop is parser.Options.Drop.
func (d *dropper) drop(f *parser.Func) (dropped *parser.Dropped, err error) {
	if f.End-f.Start < lazyMin {
		return nil, nil
	}
	defer func() {
		if rec := recover(); rec != nil {
			ce, ok := rec.(compileError)
			if !ok {
				panic(rec)
			}
			err = ce.err
		}
	}()
	rs := &d.rs
	rs.free.free, rs.free.private = rs.free.free[:0], rs.free.private[:0]
	clear(rs.freeSeen)
	info := &droppedInfo{}
	info.nparams, info.length = countParams(f)
	rs.walkFunc(f, d.outer)
	rs.resolve()
	info.free, info.private, info.templates = slices.Clone(rs.free.free), slices.Clone(rs.free.private), rs.templates
	slices.SortFunc(rs.dropped, func(a, b *parser.Func) int { return a.Start - b.Start })
	inner := slices.Clone(rs.dropped)
	rs.dropped, rs.private, rs.templates = rs.dropped[:0], rs.private[:0], false
	d.c.forget()
	return &parser.Dropped{Info: info, Inner: inner}, nil
}

// forget makes c ready for another function.
func (c *compiler) forget() {
	c.pool.states.reset()
	c.pool.scopes.reset()
	c.pool.vars.reset()
	clear(c.annexB)
	clear(c.classInit)
	clear(c.defCtors)
	clear(c.ctorClass)
	c.argReads = nil
}

// A scopePool holds the temporary records of a compiler or a dropper.
type scopePool struct {
	states pool[funcState]
	scopes pool[scope]
	vars   pool[variable]
}

type pool[T any] struct {
	blocks []*[poolBlock]T
	n      int // values in use
}

const poolBlock = 64

// next returns a value, which still is what it was used for last.
func (p *pool[T]) next() *T {
	if p.n == len(p.blocks)*poolBlock {
		p.blocks = append(p.blocks, new([poolBlock]T))
	}
	x := &p.blocks[p.n/poolBlock][p.n%poolBlock]
	p.n++
	return x
}

func (p *pool[T]) reset() {
	if parser.ClearDropped {
		for _, b := range p.blocks {
			clear(b[:])
		}
	}
	p.n = 0
}

// A compiler owns these records only until it finishes emitting code.
// Keep at most 512 of each (280 KiB in total on 64-bit systems).
const keepScopeBlocks = 8

var compilerScopes = sync.Pool{New: func() any { return new(scopePool) }}

// Unlike reset between functions in the same parse, release must drop
// every reference to the source, runtime, syntax tree and values.
func (p *pool[T]) release() {
	if len(p.blocks) > keepScopeBlocks {
		p.blocks = slices.Clone(p.blocks[:keepScopeBlocks])
	}
	for i, block := range p.blocks {
		n := p.n - i*poolBlock
		if n <= 0 {
			break
		}
		clear(block[:min(n, poolBlock)])
	}
	p.n = 0
}

func (c *compiler) releaseScopes() {
	p := c.pool
	c.pool, c.scopes, c.funcStates = nil, nil, nil
	p.states.release()
	p.scopes.release()
	p.vars.release()
	compilerScopes.Put(p)
}

// addFree notes a name that no scope of the function has.
func (rs *resolver) addFree(name string) {
	l := rs.free.free
	if len(l) < 16 {
		if slices.Contains(l, name) {
			return
		}
	} else {
		if len(rs.freeSeen) == 0 {
			if rs.freeSeen == nil {
				rs.freeSeen = map[string]bool{}
			}
			for _, x := range l {
				rs.freeSeen[x] = true
			}
		}
		if rs.freeSeen[name] {
			return
		}
		rs.freeSeen[name] = true
	}
	rs.free.free = append(l, name)
}

// walkDropped is walkFunc for a function that was dropped.
func (rs *resolver) walkDropped(f *parser.Func, outer *scope) *funcState {
	fs := rs.c.newFuncState(f, outer.fn)
	rs.setState(f, fs)
	fs.scope = newScope(scFunc, outer, fs)
	rs.setScope(f, fs.scope)
	info := f.Dropped.Info.(*droppedInfo)
	for _, name := range info.free {
		rs.addRef(name, fs.scope)
	}
	for _, p := range info.private {
		rs.private = append(rs.private, privateRef{ref{p.name, fs.scope}, p.pos, slices.Clone(rs.heritage)})
	}
	rs.dropped = append(rs.dropped, f)
	rs.templates = rs.templates || info.templates
	return fs
}

// countParams returns how many parameters f has registers for, and its length.
func countParams(f *parser.Func) (nparams, length int) {
	nparams = len(f.Params)
	if nparams > 0 {
		if _, ok := f.Params[nparams-1].(*parser.RestElement); ok {
			nparams--
		}
	}
	for _, p := range f.Params {
		switch p.(type) {
		case *parser.AssignPattern, *parser.RestElement:
			return nparams, length
		}
		length++
	}
	return nparams, length
}

// lazyFunction makes fc the code of a function that was dropped.
func (fs *funcState) lazyFunction(fc *funcCode) {
	f := fs.f
	info := f.Dropped.Info.(*droppedInfo)
	l := &lazyCode{f: f, module: fs.c.module}
	add := func(name string) {
		res := fs.resolve(name, fs.scope)
		if len(res.dyn) > 0 {
			panic("js: a dropped function is in a with statement or a function with eval")
		}
		v := res.v
		if v == nil {
			return
		}
		if fs.captureIndex(v) == len(l.vars) {
			l.vars = append(l.vars, lazyVar{name, v.kind, v.tdz, v.isConst})
		}
	}
	for _, name := range info.free {
		add(name)
	}
	for _, p := range info.private {
		add(p.name)
	}
	fc.captures = fs.captures
	fc.nparams, fc.length = int32(info.nparams), int32(info.length)
	fc.bindThis = !fc.strict && !fc.isArrow
	fc.special = fc.bindThis || fc.isClassCtor
	fc.lazy = l
	fs.c.templates = fs.c.templates || info.templates
}

// compileLazy compiles the function fc, which is about to be called.
func (r *Runtime) compileLazy(fc *funcCode) {
	l := fc.lazy
	if fc.img != nil {
		if x := fc.img.full.Load(); x != nil {
			r.fillFrom(fc, x)
			return
		}
	}
	f, err := parser.ParseDropped(fc.source.src, l.f, parser.Options{File: fc.source.file, Module: l.module != nil})
	if err != nil {
		panic(err)
	}
	cr := r
	if fc.img != nil {
		cr = r.compileRuntime()
	}
	c := newCompiler(cr, nil, fc.source)
	c.module = l.module
	c.pool = compilerScopes.Get().(*scopePool)
	defer c.releaseScopes()
	outer := newScope(scEvalOuter, nil, c.dummyParent())
	rs := &resolver{c: c}
	vars := l.vars
	if len(vars) > len(outer.first) {
		outer.order = make([]*variable, 0, len(vars))
		if len(vars) > linearScopeLimit {
			outer.vars = make(map[string]*variable, len(vars))
		}
	}
	for i, x := range vars {
		v := outer.outerVariable(i, x.name, x.kind, x.tdz, x.isConst)
		outer.add(v)
	}
	fs := rs.walkFunc(f, outer)
	rs.resolve()
	fs.code = fc
	fs.curPos = f.Pos()
	// A first call creates its own compiler. Reuse the same temporary
	// instruction and position buffers as functions compiled together.
	c.bufs, r.lazyBufs = r.lazyBufs, nil
	fs.takeBuffers()
	fs.functionBody(f)
	fs.finish(fc)
	r.lazyBufs = keepLazyBuffers(c.bufs)
	// The enclosing compiler fixed the captures. Resolving against
	// that synthetic scope must never discover additional slots.
	if len(fs.captures) != 0 || len(fc.captures) != len(vars) {
		panic("js: a function captures other variables than when it was dropped")
	}
	fc.lazy = nil
	if fc.img != nil {
		addToImage(fc, cr.atoms)
		if cr != r {
			r.fillFrom(fc, fc.img.full.Load())
		}
	}
	if debugDisassemble {
		fmt.Fprintln(os.Stderr, fc.disassemble())
	}
}

// finish has copied the code and cleared the constants and map keys.
// Reuse buffers for nested functions within the same budget as a single
// first call. The outermost function finished last and is needed first.
func keepLazyBuffers(bufs []codeBufs) []codeBufs {
	if cap(bufs) > 8 {
		return nil
	}
	insts, consts := 4096, 512
	i := len(bufs)
	for i > 0 {
		buf := &bufs[i-1]
		insts -= cap(buf.insts)
		consts -= cap(buf.consts)
		if insts < 0 || consts < 0 {
			break
		}
		i--
	}
	n := copy(bufs, bufs[i:])
	clear(bufs[n:cap(bufs)])
	return bufs[:n]
}
