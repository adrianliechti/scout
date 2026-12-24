package js

import "unsafe"

// # Closures and variables for compiled code
//
// Compiled code can't allocate memory. What closures need (the function
// object, and a Cell for each variable that one captures) is made ahead
// instead: it takes them from lists, and only leaves for Go when one is
// empty. Each is an allocation of its own, as it lives as long as it likes.

// aheadMax is how many of a kind are made at once.
const aheadMax = 32

// cellGroups is up to how many variables of a scope, which are allocated
// together, are made ahead.
const cellGroups = 4

// madeClosures are functions of the code of an instance that nobody has yet.
// Only their cells are missing. They are taken from the end, n are left.
type madeClosures struct {
	list []*closureObject
	n    int
}

// madeCells are as many Cells together as the index in jitState.cells and one:
// these are the first of each, with undefined.
type madeCells struct {
	list []*Cell
	n    int
}

// madeSlots is for up to how many properties or elements objects are made
// ahead.
const madeSlots = 8

// madeObjects are ordinary objects that have undefined for as many properties
// as the index in realm.made, or from madeSlots+1 on arrays of so many
// elements. All that the former need is their shape and the values.
type madeObjects struct {
	list []*Object
	n    int
}

// objectsAhead makes objects or arrays with n values.
func (r *Runtime) objectsAhead(n int, arrays bool) {
	if n > madeSlots {
		return
	}
	m := &r.realm.made[n]
	if arrays {
		m = &r.realm.made[madeSlots+1+n]
	}
	if m.n > 0 {
		return
	}
	if size := min(2*len(m.list)+1, aheadMax); size != len(m.list) {
		m.list = make([]*Object, size)
	}
	var vals [madeSlots]Value
	for i := range m.list {
		switch {
		case arrays:
			m.list[i] = r.newArrayOf(vals[:n])
		case n > 0:
			m.list[i] = r.newLiteralObject(r.rootShape, vals[:n])
		default:
			m.list[i] = r.NewObject()
		}
	}
	m.n = len(m.list)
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
		inst.made = &madeClosures{}
	}
	m := inst.made
	if m.n > 0 {
		return // it left for another reason
	}
	if size := min(2*len(m.list)+1, aheadMax); size != len(m.list) {
		m.list = make([]*closureObject, size)
	}
	for i := range m.list {
		m.list[i] = newClosureObject(len(fc.captures))
		r.initClosure(m.list[i], fc, inst)
	}
	m.n = len(m.list)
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
	if m.list == nil {
		m.list = make([]*Cell, aheadMax)
	}
	for i := range m.list {
		switch n {
		case 1:
			m.list[i] = &Cell{}
		case 2:
			m.list[i] = &new([2]Cell)[0]
		case 3:
			m.list[i] = &new([3]Cell)[0]
		default:
			m.list[i] = &new([cellGroups]Cell)[0]
		}
	}
	m.n = len(m.list)
}

const (
	offInstMade     = int32(unsafe.Offsetof(codeInst{}.made))
	offInstChildren = int32(unsafe.Offsetof(codeInst{}.children))
	offMadeList     = int32(unsafe.Offsetof(madeClosures{}.list))
	offMadeN        = int32(unsafe.Offsetof(madeClosures{}.n))
	offCellsList    = int32(unsafe.Offsetof(madeCells{}.list))
	offCellsN       = int32(unsafe.Offsetof(madeCells{}.n))
	madeCellsSize   = int32(unsafe.Sizeof(madeCells{}))
	offRealmMade    = int32(unsafe.Offsetof(realm{}.made))
	offObjectsList  = int32(unsafe.Offsetof(madeObjects{}.list))
	offObjectsN     = int32(unsafe.Offsetof(madeObjects{}.n))
	madeObjectsSize = int32(unsafe.Sizeof(madeObjects{}))
	objectSize      = int32(unsafe.Offsetof(object1{}.buf)) // (that of the others too)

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

// (newArray finds the list for a number by adding it twice, times 16)
var _ = [1]struct{}{}[madeObjectsSize-32]
