package js

import (
	_ "embed"
	"strings"
	"sync"
)

// The builtins list their own properties in V8's order, which scripts
// that fingerprint the engine compare (Object.getOwnPropertyNames(
// Array.prototype)). v8order.txt, generated from Chrome by
// tools/chromesurface, has the order of every builtin object: a path (a
// global's name and properties, or an intrinsic's %name%) and its keys.
// Each builtin is sorted by it once built (eagerly with the realm, or
// with its lazy group).

//go:embed v8order.txt
var v8OrderText string

// v8Entry is an object of v8order.txt: its path, split, the lazy group
// that builds it (-1: the realm's eager builtins) and its keys' ranks.
type v8Entry struct {
	path  string
	parts []string
	group lazyGroup
	rank  map[string]int
}

var v8Order = sync.OnceValue(func() []v8Entry {
	lazy := map[string]lazyGroup{}
	for lg, names := range lazyGroupKeys {
		for _, n := range names {
			lazy[n] = lazyGroup(lg)
		}
	}
	var out []v8Entry
	for line := range strings.SplitSeq(v8OrderText, "\n") {
		if line == "" || line[0] == '#' {
			continue
		}
		f := strings.Fields(line)
		e := v8Entry{path: f[0], group: -1, rank: make(map[string]int, len(f)-1)}
		for i, k := range f[1:] {
			if _, dup := e.rank[k]; !dup {
				e.rank[k] = i
			}
		}
		switch {
		case strings.HasPrefix(e.path, "%"):
			if g, ok := intrinsicGroup[e.path]; ok {
				e.group = g
			}
		case e.path != "globalThis":
			e.parts = strings.Split(e.path, ".")
			if g, ok := lazy[e.parts[0]]; ok {
				e.group = g
			}
		}
		out = append(out, e)
	}
	return out
})

// intrinsicGroup tells which lazy group builds an intrinsic (-1: the
// realm's eager builtins).
var intrinsicGroup = map[string]lazyGroup{
	"%TypedArray%":                    lazyTyped,
	"%TypedArray.prototype%":          lazyTyped,
	"%MapIteratorPrototype%":          lazyCollections,
	"%SetIteratorPrototype%":          lazyCollections,
	"%RegExpStringIteratorPrototype%": lazyRegExp,
}

// intrinsic returns the realm's intrinsic named like the spec's %name%.
func (r *Runtime) intrinsic(name string) *Object {
	ctor := func(p *Object) *Object {
		if p == nil {
			return nil
		}
		return r.ownDataObject(p, atomConstructor)
	}
	switch name {
	case "%TypedArray%":
		return r.typedArrayCtor
	case "%TypedArray.prototype%":
		return r.typedArrayProto
	case "%GeneratorFunction%":
		return ctor(r.generatorFunctionProto)
	case "%GeneratorFunction.prototype%":
		return r.generatorFunctionProto
	case "%GeneratorPrototype%":
		return r.generatorProto
	case "%AsyncGeneratorFunction%":
		return ctor(r.asyncGeneratorFunctionProto)
	case "%AsyncGeneratorFunction.prototype%":
		return r.asyncGeneratorFunctionProto
	case "%AsyncGeneratorPrototype%":
		return r.asyncGeneratorProto
	case "%AsyncFunction%":
		return ctor(r.asyncFunctionProto)
	case "%AsyncFunction.prototype%":
		return r.asyncFunctionProto
	case "%AsyncIteratorPrototype%":
		return r.asyncIteratorProto
	case "%ArrayIteratorPrototype%":
		return r.arrayIteratorProto
	case "%MapIteratorPrototype%":
		return r.mapIteratorProto
	case "%SetIteratorPrototype%":
		return r.setIteratorProto
	case "%StringIteratorPrototype%":
		return r.stringIteratorProto
	case "%RegExpStringIteratorPrototype%":
		return r.regexpStringIteratorProto
	case "%IteratorHelperPrototype%":
		return r.iteratorHelperProto
	case "%WrapForValidIteratorPrototype%":
		return r.wrapForValidIteratorProto
	}
	return nil
}

// ownDataObject returns the object value of o's own data property key,
// nil if there is none (it runs no getter and builds no lazy builtin).
func (r *Runtime) ownDataObject(o *Object, key Atom) *Object {
	i := o.shape.find(key)
	if i < 0 || o.shape.entries[i].flags&propAccessor != 0 {
		return nil
	}
	if v := o.slots[i]; v.IsObject() {
		return v.obj()
	}
	return nil
}

// orderBuiltins sorts the builtins of the current realm that group g
// built (-1: the eager ones, and the global object) into V8's order.
func (r *Runtime) orderBuiltins(g lazyGroup) {
	for i := range v8Order() {
		e := &v8Order()[i]
		if e.group != g {
			continue
		}
		var o *Object
		switch {
		case e.parts != nil:
			o = r.global
			for _, p := range e.parts {
				if o = r.ownDataObject(o, r.atoms.internGo(p)); o == nil {
					break
				}
			}
		case e.path == "globalThis":
			o = r.global
		default:
			o = r.intrinsic(e.path)
		}
		if o != nil {
			sortByRank(o, e.rank)
		}
	}
	switch g { // the fast paths compare the sorted shapes
	case -1:
		r.snapshotPromise()
	case lazyRegExp:
		r.snapshotRegExp()
	}
}

// sortByRank sorts o's own keys by rank; keys it lacks keep their order
// after the ranked ones.
func sortByRank(o *Object, rank map[string]int) {
	n, pos := len(rank), 0
	o.SortOwn(func(key string) int {
		pos++
		if i, ok := rank[key]; ok {
			return i
		}
		return n + pos
	})
}
