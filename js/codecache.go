package js

import (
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

// compileOnce returns the code of the script or module si describes,
// compiled before for another realm or now.
func (r *Runtime) compileOnce(si *sourceInfo, module, strict bool) (*scriptCode, error) {
	k := codeKey{si.file, len(si.src), module, strict, si.lineOff, si.colOff, si.colLine}
	cached := len(si.src) >= codeCacheMin && !si.eval && !si.dynFn && !si.builtin && si.handler == ""
	seen := false
	if cached {
		var sc *scriptCode
		if sc, seen = r.code.find(k, si.src); sc != nil {
			r.code.keep(sc)
			return sc, nil
		}
	}
	prog, err := parser.Parse(si.src, parser.Options{File: si.file, Strict: strict, Module: module})
	if err != nil {
		if se, ok := err.(*parser.SyntaxError); ok && se.Line > 0 {
			c := *se
			c.Line, c.Column = si.inResource(se.Line, se.Column)
			err = &c
		}
		return nil, err
	}
	si.sourceURL = prog.SourceURL
	kind := progScript
	if module {
		kind = progModule
	}
	c := newCompiler(r, prog, si)
	fc, err := r.compiled(c, kind, nil)
	if err != nil {
		return nil, err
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
