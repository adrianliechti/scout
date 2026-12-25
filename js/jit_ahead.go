package js

import "unsafe"

// # Closures and variables for compiled code
//
// Compiled code can't allocate memory. What closures need (the function
// object, and a Cell for each variable that one captures) is made ahead
// instead: it takes them from lists, and only leaves for Go when one is
// empty. Each is an allocation of its own, as it lives as long as it likes.

// cellGroups is up to how many variables of a scope, which are allocated
// together, are made ahead.
const cellGroups = 4

// madeClosures are functions of the code of an instance. Only their cells are
// missing.
type madeClosures struct {
	stock[closureObject]
	supply supply[closureObject]
}

// madeCells are as many Cells together as the index in jitState.cells and one:
// these are the first of each, with undefined.
type madeCells struct {
	stock[Cell]
	supply *supply[Cell]
}

// madeSlots is for up to how many properties or elements objects are made
// ahead.
const madeSlots = 12

// madeObjects are ordinary objects that have undefined for as many properties
// as the index in realm.made, or from madeSlots+1 on arrays of so many
// elements. All that the former need is their shape and the values.
type madeObjects struct {
	stocks   [2 * (madeSlots + 1)]stock[Object]
	supplies [2 * (madeSlots + 1)]*supply[Object]
}

// objectsAhead makes objects or arrays with n values.
func (r *Runtime) objectsAhead(n int, arrays bool) {
	if n <= madeSlots {
		if p := r.madeSupply(n, arrays); p.to.n == 0 {
			p.refill(&r.maker)
		}
	}
}

// madeObject returns an object or array with n values for Go code, which makes
// it itself if that is nil.
func (r *Runtime) madeObject(n int, arrays bool) *Object {
	if n > madeSlots {
		return nil
	}
	return r.madeSupply(n, arrays).get(&r.maker)
}

func (r *Runtime) madeSupply(n int, arrays bool) *supply[Object] {
	i := n
	if arrays {
		i += madeSlots + 1
	}
	s, p := &r.realm.made.stocks[i], r.realm.made.supplies[i]
	if p == nil {
		p = &supply[Object]{to: s}
		root := r.rootShape
		if arrays {
			proto := r.arrayProto
			p.fill = func(list []*Object) {
				for i := range list {
					a, vals := objectWith[arrayObject](n)
					list[i] = a.init(root, proto, vals)
				}
			}
		} else {
			proto := r.objectProto
			p.fill = func(list []*Object) {
				for i := range list {
					o, vals := objectWith[Object](n)
					o.shape, o.slots, o.proto, o.flags = root, vals, proto, objExtensible
					list[i] = o
				}
			}
		}
		r.realm.made.supplies[i] = p
	}
	return p
}

// closuresAhead makes functions like the one that compiled code left for,
// ever more of them.
func (r *Runtime) closuresAhead(fr *frame, idx int) {
	fc := fr.code.funcs[idx]
	if fc.isGen { // (they have a prototype object of their own)
		return
	}
	inst := fr.inst.child(fr.code, idx)
	if inst.made == nil {
		m := &madeClosures{}
		like, n := &closureObject{}, len(fc.captures)
		r.initClosure(like, fc, inst)
		m.supply = supply[closureObject]{to: &m.stock, fill: func(list []*closureObject) {
			for i := range list {
				co := newClosureObject(n)
				co.Object = like.Object
				co.closure.code, co.closure.inst, co.closure.realm = like.closure.code, like.closure.inst, like.closure.realm
				list[i] = co
			}
		}}
		inst.made = m
	}
	if inst.made.n > 0 {
		return // it left for another reason
	}
	inst.made.supply.refill(&r.maker)
}

// cellsAhead makes groups of n Cells.
func (r *Runtime) cellsAhead(n int) {
	if n > cellGroups {
		return
	}
	m := &r.jit.cells[n-1]
	if m.n > 0 {
		return
	}
	if m.supply == nil {
		m.supply = &supply[Cell]{to: &m.stock, fill: func(list []*Cell) {
			for i := range list {
				switch n {
				case 1:
					list[i] = &Cell{}
				case 2:
					list[i] = &new([2]Cell)[0]
				case 3:
					list[i] = &new([3]Cell)[0]
				default:
					list[i] = &new([cellGroups]Cell)[0]
				}
			}
		}}
	}
	m.supply.refill(&r.maker)
}

const (
	offInstMade     = int32(unsafe.Offsetof(codeInst{}.made))
	offInstChildren = int32(unsafe.Offsetof(codeInst{}.children))
	offMadeList     = int32(unsafe.Offsetof(madeClosures{}.stock) + unsafe.Offsetof(stock[closureObject]{}.list))
	offMadeN        = int32(unsafe.Offsetof(madeClosures{}.stock) + unsafe.Offsetof(stock[closureObject]{}.n))
	offCellsList    = int32(unsafe.Offsetof(madeCells{}.stock) + unsafe.Offsetof(stock[Cell]{}.list))
	offCellsN       = int32(unsafe.Offsetof(madeCells{}.stock) + unsafe.Offsetof(stock[Cell]{}.n))
	madeCellsSize   = int32(unsafe.Sizeof(madeCells{}))
	offRealmMade    = int32(unsafe.Offsetof(realm{}.made) + unsafe.Offsetof(madeObjects{}.stocks))
	offObjectsList  = int32(unsafe.Offsetof(stock[Object]{}.list))
	offObjectsN     = int32(unsafe.Offsetof(stock[Object]{}.n))
	madeObjectsSize = int32(unsafe.Sizeof(stock[Object]{}))
	objectSize      = int32(unsafe.Offsetof(withValues[Object, [1]Value]{}.buf))
	arraySize       = int32(unsafe.Offsetof(withValues[arrayObject, [1]Value]{}.buf))

	offIterIter  = int32(unsafe.Offsetof(iterRecord{}.iter))
	offIterDone  = int32(unsafe.Offsetof(iterRecord{}.done))
	offIterArr   = int32(unsafe.Offsetof(iterRecord{}.arr))
	offIterIndex = int32(unsafe.Offsetof(iterRecord{}.index))
	offIterList  = int32(unsafe.Offsetof(iterRecord{}.list))
	offIterKind  = int32(unsafe.Offsetof(iterRecord{}.iterEntries) + unsafe.Offsetof(iterEntries{}.kind))
	offIterReuse = int32(unsafe.Offsetof(iterRecord{}.iterEntries) + unsafe.Offsetof(iterEntries{}.reuse))
	offIterPair  = int32(unsafe.Offsetof(iterRecord{}.iterEntries) + unsafe.Offsetof(iterEntries{}.pair))
	offIterOwn   = int32(unsafe.Offsetof(iterRecord{}.own))

	offIterSpare = int32(unsafe.Offsetof(iterRecord{}.spare))
	offSpareIter = int32(unsafe.Offsetof(Runtime{}.spareIter))
	offRootShape = int32(unsafe.Offsetof(Runtime{}.rootShape))

	offCursorMap  = int32(unsafe.Offsetof(mapCursor{}.m))
	offCursorOf   = int32(unsafe.Offsetof(mapCursor{}.of))
	offCursorAt   = int32(unsafe.Offsetof(mapCursor{}.at))
	offMapEntries = int32(unsafe.Offsetof(orderedMap{}.entries))
	offMapBuckets = int32(unsafe.Offsetof(orderedMap{}.buckets))
	offMapSize    = int32(unsafe.Offsetof(orderedMap{}.size))
	offMapFirst   = int32(unsafe.Offsetof(orderedMap{}.first))
	offEntryValue = int32(unsafe.Offsetof(mapEntry{}.value))
	offEntryHash  = int32(unsafe.Offsetof(mapEntry{}.hash))
	offEntryChain = int32(unsafe.Offsetof(mapEntry{}.chain))
	mapEntrySize  = int32(unsafe.Sizeof(mapEntry{}))
	offObjExt     = int32(unsafe.Offsetof(Object{}.ext))
	offExtData    = int32(unsafe.Offsetof(objExt{}.internal)) + ptrSize // what the interface has a pointer to
)

// (what iterNext relies on)
var _ = [1]struct{}{}[unsafe.Offsetof(mapEntry{}.key)+iterKindKeys]
var _ = [1]struct{}{}[unsafe.Offsetof(mapEntry{}.value)-iterKindValues*unsafe.Sizeof(Value{})]

// (what entryAt relies on)
var _ = [1]struct{}{}[mapEntrySize-40]

// (the values of the objects made ahead come right after them)
var _ = [1]struct{}{}[int32(unsafe.Offsetof(withValues[Object, [madeSlots]Value]{}.buf))-objectSize]
var _ = [1]struct{}{}[int32(unsafe.Offsetof(withValues[arrayObject, [madeSlots]Value]{}.buf))-arraySize]

// (newArray finds the list for a number by adding it twice, times 16)
var _ = [1]struct{}{}[madeObjectsSize-32]
