package js

import (
	"hash/maphash"
	"sync/atomic"
	"weak"

	"github.com/adrianliechti/scout/js/parser"
)

// A page's frames often load the same scripts: twenty embedded players are
// twenty documents that each run the player's megabyte of code. Compiled
// code is immutable and what a realm makes of it is kept apart (codeInst,
// moduleRecord.cells), so the runtime compiles a source once and all its
// realms run the same code.
//
// The cache doesn't keep code alive: modules are as long as their records,
// a script until it has run (functions keep only their own code). Scripts
// seen a second time are kept for the frames that follow, up to a limit.

// scriptCode is a compiled script or module.
type scriptCode struct {
	key    codeKey
	fc     *funcCode
	module *moduleInfo // nil for a script
}

// codeKey is what compiling depends on, but for the text itself.
type codeKey struct {
	file                     string
	size                     int
	module, strict           bool
	lineOff, colOff, colLine int
	eval                     evalKey
}

// evalKey is what the code of eval and the Function constructor depends on
// besides: where it is called, for stack traces and import(), and the scope
// of a direct eval. Many texts have the same place and length, so it has a
// hash of the text.
type evalKey struct {
	hash             uint64
	origin, referrer string
	scope            *evalScope
	dynParams        int // the length of the parameters of new Function, plus 1
}

type codeCache struct {
	m map[codeKey]weak.Pointer[scriptCode]
	// kept are the scripts seen more than once, the last used last, and
	// size the length of their texts
	kept []*scriptCode
	size int
}

const (
	codeCacheMin     = 1 << 10 // smaller scripts are as fast to compile
	codeCacheKept    = 4 << 20 // text of the scripts kept
	codeCacheEntries = 512
)

// find returns the code compiled for src, if it is still there. seen reports
// whether a script of this key was compiled before.
func (cc *codeCache) find(k codeKey, src string) (sc *scriptCode, seen bool) {
	w, seen := cc.m[k]
	if !seen {
		return nil, false
	}
	if sc = w.Value(); sc == nil || sc.fc.source.src != src {
		return nil, true
	}
	return sc, true
}

func (cc *codeCache) add(sc *scriptCode) {
	if len(cc.m) >= codeCacheEntries {
		for k, w := range cc.m {
			if w.Value() == nil {
				delete(cc.m, k)
			}
		}
		if len(cc.m) >= codeCacheEntries {
			clear(cc.m)
		}
	}
	if cc.m == nil {
		cc.m = map[codeKey]weak.Pointer[scriptCode]{}
	}
	cc.m[sc.key] = weak.Make(sc)
}

// keep holds on to a script that was seen before: the realms made next are
// likely to run it too.
func (cc *codeCache) keep(sc *scriptCode) {
	if sc.module != nil || sc.key.size > codeCacheKept {
		return
	}
	for i, o := range cc.kept {
		if o == sc {
			copy(cc.kept[i:], cc.kept[i+1:])
			cc.kept[len(cc.kept)-1] = sc
			return
		}
	}
	cc.kept = append(cc.kept, sc)
	cc.size += sc.key.size
	n := 0
	for cc.size > codeCacheKept {
		cc.size -= cc.kept[n].key.size
		cc.kept[n] = nil
		n++
	}
	cc.kept = cc.kept[n:]
}

var evalSeed = maphash.MakeSeed()

// compileEval returns the code for the source of eval (in ev, if direct) or
// the Function constructor (with parameters of the length dynParams, else
// -1) called in caller. Scripts that eval a text often do it again; the
// code is there as long as one of its functions.
func (r *Runtime) compileEval(src string, caller *frame, ev *evalContext, dynParams int, parse func(*sourceInfo) (*parser.Program, error)) (*funcCode, error) {
	if r.codeGeneration != nil {
		if err := r.codeGeneration((*Realm)(r.realm), src); err != nil {
			r.throwGoError(err)
		}
	}
	si := r.evalSource(src, caller, dynParams >= 0)
	k := codeKey{size: len(src), eval: evalKey{maphash.String(evalSeed, src), si.origin, si.referrer, nil, dynParams + 1}}
	if ev != nil {
		k.eval.scope = ev.scope
	}
	if sc, _ := r.evals.find(k, src); sc != nil {
		return sc.fc, nil
	}
	prog, err := parse(si)
	if err != nil {
		return nil, err
	}
	si.sourceURL = prog.SourceURL
	c := newCompiler(r, prog, si)
	fc, err := r.compiled(c, progEval, ev)
	if err != nil {
		return nil, err
	}
	if !c.templates { // (each time it is evaluated they have other objects)
		si.code = &scriptCode{key: k, fc: fc}
		r.evals.add(si.code)
	}
	return fc, nil
}

// compileOnce returns the code of the script or module si describes,
// compiled before for another realm or now.
func (r *Runtime) compileOnce(si *sourceInfo, module, strict bool) (*scriptCode, error) {
	return r.compileParsed(si, module, strict, nil)
}

func (r *Runtime) compileParsed(si *sourceInfo, module, strict bool, prog *parser.Program) (*scriptCode, error) {
	k := codeKey{file: si.file, size: len(si.src), module: module, strict: strict, lineOff: si.lineOff, colOff: si.colOff, colLine: si.colLine}
	k.eval.referrer = si.referrer
	ordinary := !si.eval && !si.dynFn && !si.builtin && si.handler == ""
	cached := ordinary && len(si.src) >= codeCacheMin
	seen := false
	var (
		image imageKey
		again bool // to make an image
	)
	if cached {
		var sc *scriptCode
		if sc, seen = r.code.find(k, si.src); sc != nil {
			r.code.keep(sc)
			return sc, nil
		}
		image = imageKey{k, maphash.String(imageSeed, si.src)}
		var x *scriptImage
		if x, again = images.find(image, si.src); x != nil {
			sc = &scriptCode{key: k, fc: r.fromImage(x.top), module: x.module}
			r.code.add(sc)
			if seen {
				r.code.keep(sc)
			}
			return sc, nil
		}
	}
	if prog == nil {
		opts := parser.Options{File: si.file, Strict: strict, Module: module}
		if ordinary {
			opts.Drop = dropFrom(si)
		}
		var err error
		prog, err = parser.Parse(si.src, opts)
		if err != nil {
			if se, ok := err.(*parser.SyntaxError); ok && se.Line > 0 {
				c := *se
				c.Line, c.Column = si.inResource(se.Line, se.Column)
				err = &c
			}
			return nil, err
		}
	}
	si.sourceURL = prog.SourceURL
	kind := progScript
	if module {
		kind = progModule
	}
	cr := r
	if ordinary {
		cr = r.compileRuntime()
	}
	c := newCompiler(cr, prog, si)
	fc, err := r.compiled(c, kind, nil)
	if err != nil {
		return nil, err
	}
	if again || cr != r {
		x := imageOf(fc, cr.atoms)
		if again {
			images.add(&scriptImage{key: image, src: si.src, top: x, module: c.module})
		}
		if cr != r {
			fc = r.fromImage(x)
		}
	}
	sc := &scriptCode{key: k, fc: fc, module: c.module}
	if cached {
		r.code.add(sc)
		if seen {
			r.code.keep(sc)
		}
	}
	return sc, nil
}

// PreparedScript is a classic script parsed on a loading thread. Only
// one compilation consumes its tree, so the compiler may change it.
type PreparedScript struct {
	name, src string
	program   atomic.Pointer[parser.Program]
}

// PrepareScript parses a classic script without entering a runtime.
// Returns nil if compiled code is already available or parsing fails.
// RunScript handles both of those cases when the time comes.
func PrepareScript(name, src string) *PreparedScript {
	return PrepareScriptWithBase(name, src, name)
}

// PrepareScriptWithBase is PrepareScript with the import base that
// RunScriptWithBase will use. The base is only a hint to avoid parsing
// an already compiled script. Execution checks the actual base again.
func PrepareScriptWithBase(name, src, base string) *PreparedScript {
	return prepareSource(name, src, base, false)
}

// ModuleSource is the response URL and text of a module. A loader may
// parse it off the runtime's goroutine via PrepareModule.
type ModuleSource struct {
	Name, Source string
	// Default is the default export of a host-defined module such as
	// a browser's constructed CSSStyleSheet. Only read for CSS modules.
	Default  *Value
	prepared *PreparedScript
}

// PrepareModule parses a JavaScript module without creating a realm or
// executing any code. On a cache hit or syntax error the runtime handles
// the source normally. The parse tree is consumed at most once.
func PrepareModule(name, src string) ModuleSource {
	return ModuleSource{Name: name, Source: src, prepared: prepareSource(name, src, name, true)}
}

func prepareSource(name, src, base string, module bool) *PreparedScript {
	k := codeKey{file: name, size: len(src), module: module}
	if !module {
		k.colLine = 1
		if base != name {
			k.eval.referrer = base
		}
	}
	key := imageKey{k, maphash.String(imageSeed, src)}
	images.mu.Lock()
	cached := images.m[key] != nil
	images.mu.Unlock()
	if cached {
		return nil
	}
	si := &sourceInfo{file: name, src: src, colLine: k.colLine}
	prog, err := parser.Parse(src, parser.Options{File: name, Module: module, Drop: dropFrom(si)})
	if err != nil {
		return nil
	}
	s := &PreparedScript{name: name, src: src}
	s.program.Store(prog)
	return s
}

// RunPreparedScript runs a script prepared with PrepareScript.
func (re *Realm) RunPreparedScript(s *PreparedScript) (v Value, err error) {
	return re.RunScriptWithBase(s.name, s.src, "", 0, 0, s)
}

// RunScriptWithBase is RunScriptAt with a separate base for import().
// For example an opaque classic script has its real filename in stack
// traces, but resolves imports against about:blank. An empty base uses
// name. A matching script from PrepareScript avoids parsing it here.
func (re *Realm) RunScriptWithBase(name, src, base string, line, col int, prepared *PreparedScript) (v Value, err error) {
	r := re.rt
	si := &sourceInfo{file: name, src: src, lineOff: max(line-1, 0), colOff: max(col-1, 0), colLine: 1}
	if base != name {
		si.referrer = base
	}
	var prog *parser.Program
	if prepared != nil && prepared.name == name && prepared.src == src {
		prog = prepared.program.Swap(nil)
	}
	var sc *scriptCode
	r.inRealm(re.in(), func() {
		sc, err = r.compileParsed(si, false, false, prog)
		if err != nil {
			err = r.syntaxError(err, true)
		}
	})
	if err != nil {
		return Undefined, notRun(err)
	}
	err = r.enter(re.in(), func() { v = r.runProgramCode(sc.fc, r.globalThis()) })
	return v, err
}
