package js

// propFlags are property attributes stored in shapes.
type propFlags uint8

const (
	propWritable propFlags = 1 << iota
	propEnumerable
	propConfigurable
	propAccessor // slot holds an *accessor (kindAccessor value)

	propDefault = propWritable | propEnumerable | propConfigurable
	// propHidden: writable+configurable, not enumerable (builtin methods)
	propHidden = propWritable | propConfigurable
)

type shapeEntry struct {
	key   Atom
	flags propFlags
}

type transKey struct {
	key   Atom
	flags propFlags
}

// Shape describes the layout (keys, attributes and slot order) of an
// object's own properties. Shapes are shared between objects that were built
// by the same sequence of property additions ("hidden classes"). An object
// in dictionary mode owns an unshared shape that is mutated in place.
type Shape struct {
	rt      *Runtime
	entries []shapeEntry
	index   map[Atom]int32
	trans   map[transKey]*Shape
	// first transition (most shapes have exactly one)
	trans1Key transKey
	trans1    *Shape
	dict      bool
	// hasIndex is set when some key is an array index.
	hasIndex bool
	// holes counts the entries of deleted properties in a large dictionary,
	// whose key is atomInvalid (removeSlot): what lists entries skips them.
	holes int
	// enumerable has the names of the enumerable properties, once for-in has
	// visited an object of this shape (Runtime.enumerated).
	enumerable []Value
	// json has the properties that JSON.stringify visits (Runtime.jsonKeys).
	json []jsonKey
	// ownCached and missCached say that inline caches rely on where this
	// dictionary has a property, or on that it does not have one. moves
	// counts how often they were wrong (dictChanged).
	ownCached, missCached bool
	moves                 uint8
}

const (
	shapeLinearMax = 24 // linear search up to this many entries
	shapeMaxShared = 32 // switch to dictionary mode beyond this
	shapeMaxMoves  = 50 // changes after which a dictionary is not cached any more
)

func (s *Shape) find(key Atom) int {
	if s.index != nil {
		if i, ok := s.index[key]; ok {
			return int(i)
		}
		return -1
	}
	e := s.entries
	if len(e) <= shapeLinearMax {
		for i := range e {
			if e[i].key == key {
				return i
			}
		}
		return -1
	}
	s.buildIndex()
	if i, ok := s.index[key]; ok {
		return int(i)
	}
	return -1
}

func (s *Shape) buildIndex() {
	s.index = make(map[Atom]int32, len(s.entries))
	for i, e := range s.entries {
		if e.key != atomInvalid {
			s.index[e.key] = int32(i)
		}
	}
}

// dictChanged is called before o's dictionary changes in a way that inline
// caches do not stand: o gets another shape, which they do not know.
func (o *Object) dictChanged() {
	if s := o.shape; s.ownCached || s.missCached {
		if r := s.rt; r != nil && r.realm != nil && r.global == o {
			clear(r.globalSites[:]) // (they are found again with the new shape)
		}
		n := *s
		n.ownCached, n.missCached = false, false
		n.moves++
		o.shape = &n
		*s = Shape{rt: s.rt, dict: true} // (what it had is not to be kept by caches)
	}
}

// cacheable says that inline caches may refer to s: it is not a dictionary
// that keeps changing, as one that is used as a map does.
func (s *Shape) cacheable() bool { return (!s.dict || s.moves < shapeMaxMoves) && !noCaches }

// noCaches is for tests: every property is looked up.
var noCaches bool

// compact closes the holes deleted properties left in o.
func (o *Object) compact() {
	if o.shape.holes == 0 {
		return
	}
	o.dictChanged()
	s := o.shape
	entries, slots := s.entries[:0], o.slots[:0]
	if n := len(s.entries) - s.holes; 4*n < cap(s.entries) { // (a cache that was emptied)
		entries, slots = make([]shapeEntry, 0, 2*n), make([]Value, 0, 2*n)
	}
	for i, e := range s.entries {
		if e.key != atomInvalid {
			entries, slots = append(entries, e), append(slots, o.slots[i])
		}
	}
	clear(o.slots[min(len(slots), len(o.slots)):])
	s.entries, o.slots, s.holes, s.index = entries, slots, 0, nil
	if len(entries) > shapeLinearMax {
		s.buildIndex()
	}
}

// withProp returns the shape obtained by appending key (shared transition).
func (s *Shape) withProp(key Atom, flags propFlags) *Shape {
	tk := transKey{key, flags}
	if s.trans1 != nil {
		if s.trans1Key == tk {
			return s.trans1
		}
		if s.trans != nil {
			if c, ok := s.trans[tk]; ok {
				return c
			}
		}
	}
	// The first child of a shape extends the parent's backing array in place
	// (the parent's view is unaffected); later siblings copy. Transition
	// chains are mostly linear, so building an n-property object costs O(n)
	// entries instead of O(n²).
	ln := len(s.entries)
	var entries []shapeEntry
	if s.trans1 == nil && ln < cap(s.entries) {
		entries = s.entries[:ln+1]
	} else {
		nc := 4
		if ln >= 4 {
			nc = ln * 2
		}
		entries = make([]shapeEntry, ln+1, nc)
		copy(entries, s.entries)
	}
	entries[ln] = shapeEntry{key, flags}
	n := &Shape{rt: s.rt, entries: entries, hasIndex: s.hasIndex || key.isIndex()}
	if s.trans1 == nil {
		s.trans1Key, s.trans1 = tk, n
	} else {
		if s.trans == nil {
			s.trans = make(map[transKey]*Shape, 2)
		}
		s.trans[tk] = n
	}
	return n
}

// cloneDict returns an unshared dictionary copy of s.
func (s *Shape) cloneDict() *Shape {
	n := &Shape{rt: s.rt, entries: make([]shapeEntry, len(s.entries), len(s.entries)+4), dict: true, hasIndex: s.hasIndex}
	copy(n.entries, s.entries)
	if len(n.entries) > shapeLinearMax {
		n.buildIndex()
	}
	return n
}
