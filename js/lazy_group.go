package js

import "unsafe"

// A LazyGroup is a set of properties, of the global object and others, that
// the embedder builds together when one of them is first used. Until then
// they are there with their attributes: scripts that list, test or replace
// them build nothing.
//
// The build function finds the objects as they were before Add, and defines
// the properties. Those that a script replaced or deleted meanwhile stay as
// the script left them, and the attributes stay those given to Add.
type LazyGroup struct {
	r     *Runtime
	realm *realm
	build func()
	state lazyState
	// props are the group's properties, each with the one it took the place
	// of (kindEmpty: none). While the group is built they are the ones not
	// defined yet.
	props map[lazyProp]lazyBase
	// globals are the values defined on the global object.
	globals map[Atom]Value
}

type lazyProp struct {
	o   *Object
	key Atom
}

type lazyBase struct {
	v     Value
	flags propFlags
}

type lazyState uint8

const (
	lazyWaiting lazyState = iota
	lazyBuilding
	lazyBuilt
)

// NewLazyGroup returns a group of the realm without properties. build runs
// at most once, on the first use of one, with the realm as the current one:
// microtasks and interrupts wait for its end.
func (re *Realm) NewLazyGroup(build func()) *LazyGroup {
	return &LazyGroup{r: re.rt, realm: re.in(), build: build, props: map[lazyProp]lazyBase{}}
}

// Add gives o the property key, which the group builds: an accessor, or
// data property. It takes the place of a property o has.
func (g *LazyGroup) Add(o *Object, key Atom, isAccessor bool, flags PropFlags) {
	v := lazyVal(lazyHost, unsafe.Pointer(g))
	f := propFlags(flags) & propDefault
	if isAccessor {
		v = accessorVal(&accessor{lazy: g})
		f = f&^propWritable | propAccessor
	}
	base := lazyBase{v: empty}
	if i := o.shape.find(key); i >= 0 {
		base = lazyBase{o.slots[i], o.shape.entries[i].flags}
	}
	g.props[lazyProp{o, key}] = base
	g.r.setOwn(o, key, v, f)
}

// ShareAccessor gives o the accessor that from has as its property key, with
// its attributes. One that a group builds stays so, and is built for both.
// It returns false if from has none.
func (o *Object) ShareAccessor(from *Object, key Atom) bool {
	i := from.shape.find(key)
	if i < 0 || !from.slots[i].isAccessor() {
		return false
	}
	v := from.slots[i]
	if a := v.rawAccessor(); a.lazy == nil {
		v = accessorVal(&accessor{get: a.get, set: a.set})
	}
	o.shape.rt.setOwn(o, key, v, from.shape.entries[i].flags)
	return true
}

// Global returns the value the group defined for a name on the global
// object, whatever scripts did to it since; it builds the group.
func (g *LazyGroup) Global(name string) Value {
	g.resolve()
	return g.globals[g.r.atoms.internGo(name)]
}

// Built reports whether the group was built.
func (g *LazyGroup) Built() bool { return g.state == lazyBuilt }

func (g *LazyGroup) resolveAccessor(*accessor) { g.resolve() }

func (g *LazyGroup) resolve() {
	if g.state != lazyWaiting {
		return
	}
	g.state = lazyBuilding
	r := g.r
	filling, realm, noJobs := r.filling, r.realm, r.noAutoJobs
	r.filling, r.realm, r.noAutoJobs = g, g.realm, true
	r.maxDepth += lazyDepth // a script may be about to overflow the stack
	defer func() {
		r.filling, r.realm, r.noAutoJobs = filling, realm, noJobs
		r.maxDepth -= lazyDepth
		g.state = lazyBuilt
		for p := range g.props { // not defined after all
			if i, ok := g.at(p); ok && p.o.slots[i].isLazy() {
				p.o.slots[i] = Undefined
			} else if ok {
				p.o.slots[i].rawAccessor().lazy = nil
			}
		}
		g.props, g.build = nil, nil
	}()
	g.build()
}

const lazyDepth = 200

// at finds the property p if it is still the group's.
func (g *LazyGroup) at(p lazyProp) (int, bool) {
	i := p.o.shape.find(p.key)
	if i < 0 {
		return 0, false
	}
	switch v := p.o.slots[i]; v.Kind() {
	case kindLazy:
		return i, v.lazy().host() == g
	case kindAccessor:
		return i, v.rawAccessor().lazy == lazyAccessor(g)
	}
	return 0, false
}

// base returns what the group being built finds as o's property key, if it
// has yet to define it: the property from before Add. ok is false for
// others.
func (r *Runtime) base(o *Object, key Atom) (b lazyBase, ok bool) {
	if r.filling != nil {
		b, ok = r.filling.props[lazyProp{o, key}]
	}
	return b, ok
}

// fill defines a property of the group as v, a data property's value or an
// accessor. It returns false for others, and for those defined before.
func (g *LazyGroup) fill(o *Object, key Atom, v Value) bool {
	p := lazyProp{o, key}
	if _, ok := g.props[p]; !ok {
		return false
	}
	delete(g.props, p)
	if o == g.r.global {
		if g.globals == nil {
			g.globals = map[Atom]Value{}
		}
		g.globals[key] = v
	}
	i, ok := g.at(p)
	switch {
	case !ok: // a script's now
	case o.slots[i].isLazy() && !v.isAccessor():
		o.slots[i] = v
	case o.slots[i].isAccessor() && v.isAccessor():
		a, b := o.slots[i].rawAccessor(), v.rawAccessor()
		a.get, a.set, a.lazy = b.get, b.set, b.lazy
	default:
		panic("js: a LazyGroup defines " + g.r.atoms.goString(key) + " as the other kind of property")
	}
	return true
}

// define is fill for a property descriptor.
func (g *LazyGroup) define(o *Object, key Atom, d *PropertyDescriptor) bool {
	base, ok := g.props[lazyProp{o, key}]
	if !ok {
		return false
	}
	if d.isAccessor() {
		a := &accessor{get: d.Getter.Object(), set: d.Setter.Object()}
		if base.v.isAccessor() { // redefined in part
			if !d.HasGet {
				a.get = base.v.accessor().get
			}
			if !d.HasSet {
				a.set = base.v.accessor().set
			}
		}
		return g.fill(o, key, accessorVal(a))
	}
	return g.fill(o, key, d.Value)
}
