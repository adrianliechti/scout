package wasm

import (
	"cmp"
	"runtime"
	"slices"
	"sync"
	"unsafe"
	"weak"
)

// The heap of structs and arrays (the garbage collection proposal). Go's
// collector does not see references: they are numbers, in frames that
// compiled code lays out, in its registers and in memory it writes. So
// objects have a heap of their own, outside of Go's, with a collector of
// its own.
//
// An object begins with its type (typeDef.rtt), four bytes; a struct's
// fields follow it (typeDef.layOut), and an array's length and elements. A
// reference to one is its address, a multiple of eight. The numbers between
// are other references of anyref: one with bit 0 is an i31, whose value the
// upper 31 of the low 32 bits have, and one with bit 1 but not bit 0 is a
// value of the embedder's, by its number among them (Externs). An externref
// is the same number that an anyref of the value is, which makes
// any.convert_extern and extern.convert_any nothing.
//
// The heap is made of blocks of 32 KiB, and those of lines of 128 bytes, as
// in Immix (Blackburn and McKinley, 2008): objects of all sizes are
// allocated one after another in a run of free lines, which compiled code
// does itself by adding to a number (Heap.nat) until the run is full. Then
// Go looks for the next one (nextRun). Memory of a run is zero when it is
// handed out. An object larger than maxSmall has blocks to itself.
//
// The collector marks what can be reached and leaves everything where it
// is: a run is lines that have no marked object. It runs only where all
// code has stopped with its references in memory (Heap.Collect): at an
// allocation or a call of the embedder that leaves compiled code. What is
// in an object it knows from the type; of a word in a frame it knows
// nothing, so that any that would be a reference to an object is taken for
// one, as Boehm's collector does. An object it cannot tell from a number
// is kept, never the other way around.

const (
	objectHeader = 4 // the type
	arrayLength  = 4 // where an array has its length
	arrayData    = 8 // and its elements
	rttShift     = 6

	blockShift  = 15
	blockSize   = 1 << blockShift
	lineShift   = 7
	blockLines  = blockSize >> lineShift
	blockStart  = blockHeadSize // the first object's place
	maxSmall    = 8 << 10
	arenaBlocks = 128 // 4 MiB

	// The most elements an array may have, in bytes.
	maxArrayBytes = 1 << 30
	// A heap that has more than this alive does not grow.
	maxHeap = 4 << 30
	// The least that is allocated between two collections.
	minThreshold = 64 << 20
)

// The references that are not addresses.
const (
	externTag  = 1<<62 | 2
	externMask = 1<<64 - 1 - 0xffffffff<<2
	exnTag     = 1<<61 | 4
	exnMask    = 1<<64 - 1 - 0xffffffff<<3
)

// externRefOf is the externref of the embedder's value n.
func externRefOf(n uint32) uint64 { return externTag | uint64(n)<<2 }

func isExtern(ref uint64) bool { return ref&externMask == externTag }

// IsI31 reports whether an anyref or externref is an i31, and its value.
func IsI31(ref uint64) (int32, bool) { return int32(uint32(ref)) >> 1, ref&1 != 0 }

// I31 is the reference of an i31.
func I31(v int32) uint64 { return uint64(uint32(v)<<1 | 1) }

// IsObject reports whether an anyref or externref is a struct or an array.
func IsObject(ref uint64) bool { return ref != 0 && ref&3 == 0 }

// mem is the memory at an address: one of a heap, which is not Go's.
func mem(at uint64) unsafe.Pointer {
	p := uintptr(at)
	return *(*unsafe.Pointer)(unsafe.Pointer(&p))
}

func load32(at uint64) uint32     { return *(*uint32)(mem(at)) }
func load64(at uint64) uint64     { return *(*uint64)(mem(at)) }
func store32(at uint64, v uint32) { *(*uint32)(mem(at)) = v }
func store64(at uint64, v uint64) { *(*uint64)(mem(at)) = v }

// memBytes is n bytes of a heap.
func memBytes(at, n uint64) []byte { return unsafe.Slice((*byte)(mem(at)), n) }

// objectType is the type of the object at ref.
func objectType(ref uint64) *typeDef { return typeAt(load32(ref) >> rttShift) }

// A blockHead is the beginning of a block's memory: which of its words an
// object starts at that was marked, for this collection and the one
// before, and which lines have marked objects. Between collections the
// former has what the last one marked, and the starts of objects allocated
// since that a collection had to know of (starts).
type blockHead struct {
	marks [2][blockSize / 8 / 64]uint64
	lines [blockLines]uint8
}

const blockHeadSize = uint32(unsafe.Sizeof(blockHead{}))

type blockState uint8

const (
	blockFree  blockState = iota
	blockSmall            // of small objects
	blockLarge            // an object's first
	blockRest             // another of a large object's
)

// A span is a run, memory of a block that was handed out for objects since
// the last collection. Those are one after another from at on, up to end or
// where there is no type.
type span struct {
	at, end uint32
	known   bool // its objects' starts are in the block's marks
}

type block struct {
	state blockState
	clean bool   // its memory is zero, but for the head
	whole bool   // it was handed out as one run since the last collection
	large uint32 // how many blocks a large object has
	runs  []span
}

// An arena is blocks that follow each other.
type arena struct {
	base   uint64
	blocks []block
	free   int // how many are free
	raw    []byte
}

func (a *arena) addr(i int) uint64 { return a.base + uint64(i)<<blockShift }

func (a *arena) end() uint64 { return a.addr(len(a.blocks)) }

func headOf(ref uint64) *blockHead { return (*blockHead)(mem(ref &^ (blockSize - 1))) }

// arenaList is a heap's memory, apart from it for its cleanup.
type arenaList struct{ list []*arena } // by address

// A Heap has the structs and arrays of the instances that share it, with
// the references to them and to the embedder's values (Externs). An
// instance has the heap of the thread that it was instantiated on
// (Heap.NewThread), and only threads of that heap run code that has such
// references. A heap is not safe for concurrent use, nor are its threads
// together.
type Heap struct {
	// What compiled code allocates from: the next object's address, and the
	// end of the run.
	nat    [2]uint64
	span   *span // the run, in its block
	spanAt uint64
	arenas *arenaList
	lo, hi uint64

	// The scan for free lines goes on at line of block at of arena
	// scanArena.
	scanArena, scanBlock, scanLine int
	// Objects larger than a line that the run has no room for go to a block
	// of their own, so that the rest of the run is not lost.
	over     [2]uint64
	overSpan *span
	overAt   uint64

	allocated uint64 // since the last collection
	threshold uint64
	least     uint64 // minThreshold, but for tests
	live      uint64 // the bytes that the last collection marked
	want      bool   // collect at the next chance
	epoch     int    // which marks are of this collection
	grey      []uint64
	types     []*typeDef
	funcsToo  bool // mark functions, to let go of those of closed instances
	collects  int

	externs externTable
	exns    exnTable
	objects objectTable

	mu        sync.Mutex // of what instantiating may change on any goroutine
	tables    weakList[Table]
	globals   weakList[Global]
	instances weakList[Instance]
	threads   weakList[Thread]
	thrown    weakList[Exception]    // those whose values have references
	insts     map[*Instance]struct{} // the instances with functions that references may be of
	hostFuncs map[*Func]struct{}
}

// NewHeap makes a heap.
func NewHeap() *Heap {
	h := &Heap{threshold: minThreshold, least: minThreshold, arenas: &arenaList{}}
	runtime.AddCleanup(h, func(l *arenaList) {
		for _, a := range l.list {
			unmapArena(a.raw)
		}
	}, h.arenas)
	return h
}

// NewThread makes a thread that runs code of the heap's instances.
func (h *Heap) NewThread() *Thread {
	t := &Thread{heap: h}
	t.join(h)
	return t
}

// join makes h look at the thread's frames.
func (t *Thread) join(h *Heap) {
	if h == nil || slices.Contains(t.joined, h) {
		return
	}
	t.joined = append(t.joined, h)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.threads.add(t)
}

// Live is how many bytes of objects the last collection left.
func (h *Heap) Live() uint64 { return h.live }

// Mapped is how many bytes of memory the heap has.
func (h *Heap) Mapped() uint64 {
	n := uint64(0)
	for _, a := range h.arenas.list {
		n += uint64(len(a.blocks)) << blockShift
	}
	return n
}

// Collections is how often the heap was collected.
func (h *Heap) Collections() int { return h.collects }

// ---------------------------------------------------------------------------
// Allocation

// alloc is memory for an object of type d, of size bytes: 0 if there is
// none. It is zero but for the object's type.
func (h *Heap) alloc(d *typeDef, size uint64) uint64 {
	size = (size + 7) &^ 7
	var at uint64
	switch {
	case size > maxSmall:
		at = h.allocLarge(size)
	case h.nat[0]+size <= h.nat[1]:
		at = h.nat[0]
		h.nat[0] += size
	default:
		at = h.allocSmall(size)
	}
	if at != 0 {
		store32(at, d.rtt())
	}
	return at
}

// allocSmall is alloc for a small object that the run has no room for.
func (h *Heap) allocSmall(size uint64) uint64 {
	if size > 1<<lineShift {
		if h.over[0]+size > h.over[1] {
			a, i := h.freeBlocks(1)
			if a == nil {
				return 0
			}
			h.closeRun(h.overSpan, h.overAt, h.over[0])
			h.overSpan, h.overAt = h.openRun(a, i, blockStart, blockSize)
			h.over = [2]uint64{h.overAt + uint64(blockStart), h.overAt + blockSize}
		}
		at := h.over[0]
		h.over[0] += size
		return at
	}
	if !h.nextRun() { // any run has room for it
		return 0
	}
	at := h.nat[0]
	h.nat[0] += size
	return at
}

// openRun hands out bytes [from, to) of block i of a: it is the block's
// address and the run.
func (h *Heap) openRun(a *arena, i int, from, to uint32) (*span, uint64) {
	b := &a.blocks[i]
	at := a.addr(i)
	if !b.clean {
		clear(memBytes(at+uint64(from), uint64(to-from)))
	}
	b.clean = false
	b.runs = append(b.runs, span{at: from, end: to})
	h.allocated += uint64(to - from)
	return &b.runs[len(b.runs)-1], at
}

// closeRun ends a run of the block at at, whose objects end at end.
func (h *Heap) closeRun(r *span, at, end uint64) {
	if r != nil {
		r.end = uint32(end - at)
	}
}

// nextRun finds the next free lines to allocate from: false if there are
// none, nor memory for more.
func (h *Heap) nextRun() bool {
	h.closeRun(h.span, h.spanAt, h.nat[0])
	h.span, h.nat = nil, [2]uint64{}
	for ; h.scanArena < len(h.arenas.list); h.scanArena, h.scanBlock, h.scanLine = h.scanArena+1, 0, 0 {
		a := h.arenas.list[h.scanArena]
		for ; h.scanBlock < len(a.blocks); h.scanBlock, h.scanLine = h.scanBlock+1, 0 {
			b := &a.blocks[h.scanBlock]
			if b.state != blockSmall || b.whole {
				continue
			}
			if h.scanLine == 0 {
				h.scanLine = int(blockStart >> lineShift)
			}
			lines := &headOf(a.addr(h.scanBlock)).lines
			from := h.scanLine
			for from < blockLines && lines[from] != 0 {
				from++
			}
			if from == blockLines {
				continue
			}
			to := from + 1
			for to < blockLines && lines[to] == 0 {
				to++
			}
			h.scanLine = to
			h.take(a, h.scanBlock, uint32(from)<<lineShift, uint32(to)<<lineShift)
			return true
		}
	}
	a, i := h.freeBlocks(1)
	if a == nil {
		return false
	}
	h.take(a, i, blockStart, blockSize)
	return true
}

// take makes bytes [from, to) of block i of a the run.
func (h *Heap) take(a *arena, i int, from, to uint32) {
	h.span, h.spanAt = h.openRun(a, i, from, to)
	h.nat = [2]uint64{h.spanAt + uint64(from), h.spanAt + uint64(to)}
}

// freeBlocks takes n free blocks that follow each other, for small objects
// (n 1) or a large one: nil if there are none, nor memory for more. Their
// heads are clear.
func (h *Heap) freeBlocks(n int) (*arena, int) {
	take := func(a *arena, i int) (*arena, int) {
		a.free -= n
		for j := i; j < i+n; j++ {
			a.blocks[j].state = blockRest
		}
		a.blocks[i].state, a.blocks[i].whole = blockSmall, true
		*headOf(a.addr(i)) = blockHead{}
		return a, i
	}
	for _, a := range h.arenas.list {
		if a.free < n {
			continue
		}
		for i := 0; i+n <= len(a.blocks); i++ {
			j := i
			for j < i+n && a.blocks[j].state == blockFree {
				j++
			}
			if j == i+n {
				return take(a, i)
			}
			i = j
		}
	}
	if h.live+h.allocated > maxHeap {
		return nil, 0
	}
	blocks := max(n, arenaBlocks)
	raw := mapArena((blocks + 1) << blockShift)
	if raw == nil {
		return nil, 0
	}
	base := uint64(uintptr(unsafe.Pointer(&raw[0])))
	a := &arena{base: (base + blockSize - 1) &^ (blockSize - 1), raw: raw, blocks: make([]block, blocks), free: blocks}
	for i := range a.blocks {
		a.blocks[i].clean = true
	}
	at, _ := slices.BinarySearchFunc(h.arenas.list, a, func(x, y *arena) int { return cmp.Compare(x.base, y.base) })
	h.arenas.list = slices.Insert(h.arenas.list, at, a)
	if at <= h.scanArena { // the scan has been in all before that, if it is done in all
		h.scanArena++
	}
	h.bounds()
	return take(a, 0)
}

func (h *Heap) bounds() {
	h.lo, h.hi = 0, 0
	if l := h.arenas.list; len(l) > 0 {
		h.lo, h.hi = l[0].base, l[len(l)-1].end()
	}
}

func (h *Heap) allocLarge(size uint64) uint64 {
	n := int((size + uint64(blockStart) + blockSize - 1) >> blockShift)
	a, i := h.freeBlocks(n)
	if a == nil {
		return 0
	}
	b := &a.blocks[i]
	b.state, b.large = blockLarge, uint32(n)
	at := a.addr(i) + uint64(blockStart)
	for j := i; j < i+n; j++ {
		if a.blocks[j].clean {
			continue
		}
		from := a.addr(j)
		if j == i {
			from = at
		}
		clear(memBytes(from, a.addr(j+1)-from))
	}
	for j := i; j < i+n; j++ {
		a.blocks[j].clean = false
	}
	// an object the last collection did not see: as if it had marked it
	w := blockStart >> 3
	headOf(at).marks[h.epoch][w>>6] |= 1 << (w & 63)
	h.allocated += uint64(n) << blockShift
	return at
}

// full reports whether it is time to collect before allocating size bytes
// more.
func (h *Heap) full(size uint64) bool { return h.want || h.allocated+size > h.threshold }

// ---------------------------------------------------------------------------
// Collection

// Collect frees the objects that nothing refers to. No code of the heap's
// instances may be running but for what called a function of the
// embedder's.
func (h *Heap) Collect() {
	h.collects++
	h.types = *typeDefs.list.Load()
	h.closeRun(h.span, h.spanAt, h.nat[0])
	h.closeRun(h.overSpan, h.overAt, h.over[0])
	h.span, h.nat = nil, [2]uint64{}
	h.overSpan, h.over = nil, [2]uint64{}
	h.epoch ^= 1
	h.live = 0
	for _, a := range h.arenas.list {
		for i := range a.blocks {
			if s := a.blocks[i].state; s == blockSmall || s == blockLarge {
				b := headOf(a.addr(i))
				b.marks[h.epoch] = [blockSize / 8 / 64]uint64{}
				if s == blockSmall {
					b.lines = [blockLines]uint8{}
				}
			}
		}
	}
	h.markRoots()
	h.drain()
	if h.objects != nil {
		h.objects.mark()
	}
	h.sweep()
	h.want = false
	h.allocated = 0
	h.threshold = max(h.least, h.live+min(h.live, 256<<20))
}

func (h *Heap) markRoots() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.tables.each(func(t *Table) {
		if t.funcs != nil {
			if h.funcsToo {
				for _, f := range t.funcs {
					h.markFunc(f)
				}
			}
			return
		}
		h.markAll(t.typ.Elem, t.elems)
	})
	h.globals.each(func(g *Global) { h.markValue(g.typ.Type, g.val) })
	h.instances.each(func(in *Instance) {
		for i, refs := range in.elems {
			h.markAll(in.Module.elems[i].typ, refs)
		}
	})
	h.threads.each(func(t *Thread) {
		n := t.sp
		if t.susp != nil {
			n = t.susp.end
		}
		for _, w := range t.stack[:n] {
			h.markWord(w)
		}
	})
	h.thrown.each(h.markPayload)
}

// markPayload marks what an exception's values refer to.
func (h *Heap) markPayload(e *Exception) {
	i := 0
	for _, t := range e.Tag.typ.Params {
		if i < len(e.Payload) {
			h.markValue(t, e.Payload[i])
		}
		i += t.slots()
	}
}

// markWord marks what a word of a frame may refer to.
func (h *Heap) markWord(w uint64) {
	switch {
	case w >= h.lo && w < h.hi && w&7 == 0:
		if h.isObject(w) {
			h.markObject(w)
		}
	case isExtern(w):
		h.markExtern(w)
	case w&exnMask == exnTag:
		h.markExn(w)
	}
}

// isObject says whether an object starts at address w, which is within the
// arenas' bounds and a multiple of 8.
func (h *Heap) isObject(w uint64) bool {
	l := h.arenas.list
	i, ok := slices.BinarySearchFunc(l, w, func(a *arena, w uint64) int { return cmp.Compare(a.base, w) })
	if !ok {
		i--
	}
	if i < 0 || w >= l[i].end() {
		return false
	}
	b := &l[i].blocks[(w-l[i].base)>>blockShift]
	off := uint32(w & (blockSize - 1))
	if off < blockStart || b.state != blockSmall && b.state != blockLarge {
		return false
	}
	starts := &headOf(w).marks[h.epoch^1]
	bit := uint64(1) << (off >> 3 & 63)
	if starts[off>>9]&bit != 0 {
		return true
	}
	for i := range b.runs {
		r := &b.runs[i]
		if off < r.at || off >= r.end || r.known {
			continue
		}
		r.known = true
		base := w &^ (blockSize - 1)
		for at := r.at; at < r.end; {
			rtt := load32(base + uint64(at))
			if rtt == 0 {
				break
			}
			starts[at>>9] |= 1 << (at >> 3 & 63)
			at += uint32(objectSize(h.types[rtt>>rttShift], base+uint64(at)))
		}
		return starts[off>>9]&bit != 0
	}
	return false
}

// objectSize is the bytes that the object of type d at ref takes.
func objectSize(d *typeDef, ref uint64) uint64 {
	if d.kind == defStruct {
		return uint64(d.size)
	}
	return (arrayData + uint64(load32(ref+arrayLength))*uint64(d.fields[0].size()) + 7) &^ 7
}

// markValue marks what a value of type t refers to.
func (h *Heap) markValue(t ValType, v uint64) {
	if !t.IsRef() || v == 0 {
		return
	}
	switch t.Top() {
	case FuncRef:
		if h.funcsToo {
			h.markFunc(FuncOf(v))
		}
	case ExnRef:
		h.markExn(v)
	default:
		h.markRef(v)
	}
}

func (h *Heap) markAll(t ValType, vs []uint64) {
	if !t.IsRef() {
		return
	}
	for _, v := range vs {
		h.markValue(t, v)
	}
}

// markRef marks what an anyref or externref refers to.
func (h *Heap) markRef(v uint64) {
	switch {
	case v == 0 || v&1 != 0:
	case v&2 != 0:
		h.markExtern(v)
	default:
		h.markObject(v)
	}
}

func (h *Heap) markExtern(v uint64) {
	if h.externs != nil {
		h.externs.mark(uint32(v >> 2))
	}
}

func (h *Heap) markFunc(f *Func) {
	if f != nil {
		f.marked = h.collects
	}
}

// markObject marks an object, and has drain mark what it refers to.
func (h *Heap) markObject(ref uint64) {
	if h.setMark(ref) {
		h.push(ref)
	}
}

// marked reports whether the running collection has marked an object.
func (h *Heap) marked(ref uint64) bool {
	off := uint32(ref & (blockSize - 1))
	return headOf(ref).marks[h.epoch][off>>9]&(1<<(off>>3&63)) != 0
}

// setMark marks an object alone: false if it was.
func (h *Heap) setMark(ref uint64) bool {
	b := headOf(ref)
	off := uint32(ref & (blockSize - 1))
	word, bit := &b.marks[h.epoch][off>>9], uint64(1)<<(off>>3&63)
	if *word&bit != 0 {
		return false
	}
	*word |= bit
	d := h.types[load32(ref)>>rttShift]
	size := objectSize(d, ref)
	h.live += size
	if size <= maxSmall {
		for l := off >> lineShift; l <= (off+uint32(size)-1)>>lineShift; l++ {
			b.lines[l] = 1
		}
	}
	return true
}

// push makes an object grey, if it may refer to anything.
func (h *Heap) push(ref uint64) {
	d := h.types[load32(ref)>>rttShift]
	if d.refs != nil || d.exnRefs != nil || h.funcsToo && d.funcRefs != nil {
		h.grey = append(h.grey, ref)
	}
}

// drain marks what the grey objects refer to, until there are none.
func (h *Heap) drain() {
	for len(h.grey) > 0 {
		ref := h.grey[len(h.grey)-1]
		h.grey = h.grey[:len(h.grey)-1]
		d := h.types[load32(ref)>>rttShift]
		if d.kind == defArray {
			n := uint64(load32(ref + arrayLength))
			elems := unsafe.Slice((*uint64)(mem(ref+arrayData)), n)
			if d.refs != nil {
				for _, v := range elems {
					h.markRef(v)
				}
				continue
			}
			h.markAll(d.fields[0].typ, elems)
			continue
		}
		for _, off := range d.refs {
			h.markRef(load64(ref + uint64(off)))
		}
		for _, off := range d.exnRefs {
			if v := load64(ref + uint64(off)); v != 0 {
				h.markExn(v)
			}
		}
		if h.funcsToo {
			for _, off := range d.funcRefs {
				h.markFunc(FuncOf(load64(ref + uint64(off))))
			}
		}
	}
	if cap(h.grey) > 1<<20 {
		h.grey = nil
	}
}

// sweep frees the blocks without marked objects, and lets the memory of
// arenas go that are free, but for a few.
func (h *Heap) sweep() {
	spare := h.live/4 + minThreshold
	kept := h.arenas.list[:0]
	for _, a := range h.arenas.list {
		for i := range a.blocks {
			b := &a.blocks[i]
			b.runs = b.runs[:0]
			switch b.state {
			case blockSmall:
				b.whole = false
				if headOf(a.addr(i)).lines == [blockLines]uint8{} {
					b.state = blockFree
					a.free++
				}
			case blockLarge:
				w := blockStart >> 3
				if headOf(a.addr(i)).marks[h.epoch][w>>6]&(1<<(w&63)) == 0 {
					for j := i; j < i+int(b.large); j++ {
						a.blocks[j].state = blockFree
						a.free++
					}
				}
			}
		}
		if a.free == len(a.blocks) {
			size := uint64(a.free) << blockShift
			if a.free > arenaBlocks || size > spare {
				unmapArena(a.raw)
				continue
			}
			spare -= size
		}
		kept = append(kept, a)
	}
	clear(h.arenas.list[len(kept):])
	h.arenas.list = kept
	h.bounds()
	h.scanArena, h.scanBlock, h.scanLine = 0, 0, 0
	if h.externs != nil {
		h.externs.sweep()
	}
	h.exns.sweep()
}

// ---------------------------------------------------------------------------
// What the heap knows of

// A weakList is objects that a heap looks at while they live.
type weakList[T any] struct {
	list  []weak.Pointer[T]
	limit int
}

func (l *weakList[T]) add(p *T) {
	if len(l.list) >= max(l.limit, 32) {
		l.each(func(*T) {})
		l.limit = 2 * len(l.list)
	}
	l.list = append(l.list, weak.Make(p))
}

// each calls f for those that live, and forgets the others.
func (l *weakList[T]) each(f func(*T)) {
	kept := l.list[:0]
	for _, w := range l.list {
		if p := w.Value(); p != nil {
			kept = append(kept, w)
			f(p)
		}
	}
	clear(l.list[len(kept):])
	l.list = kept
}

// AddTable and AddGlobal make the heap look at a table or a global that the
// embedder made: one with references to its objects or values. Those that
// are imported it knows of.
func (h *Heap) AddTable(t *Table) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if t.heap != h {
		t.heap = h
		h.tables.add(t)
	}
}

func (h *Heap) AddGlobal(g *Global) {
	if !g.typ.Type.IsRef() {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if g.heap != h {
		g.heap = h
		h.globals.add(g)
	}
}

// FuncRef is the reference of f. The heap holds on to f from then on (to a
// function of an instance: with the instance), until Release finds that
// nothing refers to it.
func (h *Heap) FuncRef(f *Func) uint64 {
	if f == nil {
		return 0
	}
	if f.inst != nil {
		if f.inst.heap != h || !f.inst.pinned {
			f.inst.heap.pin(f.inst)
		}
		return f.addr()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.hostFuncs == nil {
		h.hostFuncs = map[*Func]struct{}{}
	}
	h.hostFuncs[f] = struct{}{}
	return f.addr()
}

// pin holds on to the instance, of whose functions there may be
// references.
func (h *Heap) pin(in *Instance) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.insts == nil {
		h.insts = map[*Instance]struct{}{}
	}
	h.insts[in] = struct{}{}
	in.pinned = true
}

// Release lets go of the functions of closed instances (Instance.Close)
// and of the embedder's that nothing refers to. It does nothing while code
// runs.
func (h *Heap) Release() {
	busy := false
	h.mu.Lock()
	h.threads.each(func(t *Thread) { busy = busy || len(t.runs) > 0 })
	h.mu.Unlock()
	if busy {
		return
	}
	h.funcsToo = true
	h.Collect()
	h.funcsToo = false
	for in := range h.insts {
		if in.closed && !slices.ContainsFunc(in.funcs, func(f *Func) bool { return f.marked == h.collects }) {
			delete(h.insts, in)
			in.pinned = false
		}
	}
	for f := range h.hostFuncs {
		if f.marked != h.collects {
			delete(h.hostFuncs, f)
		}
	}
}

// ---------------------------------------------------------------------------
// The embedder's values and the exceptions

type externTable interface {
	mark(n uint32)
	sweep()
}

// The states of an entry of Externs and of the exceptions, with entryMarked
// for one that the running collection found.
const (
	entryFree = iota
	entryNew  // made since the last collection, which it survives: the embedder may still have it in its hands
	entryOld
	entryMarked = 0x80
)

// entries is which numbers of a table are in use.
type entries struct {
	state []uint8
	free  []uint32
	used  int
	limit int
}

// take is a free number, len(state) for a new one that is to be added.
func (e *entries) take() uint32 {
	e.used++
	if n := len(e.free); n > 0 {
		i := e.free[n-1]
		e.free = e.free[:n-1]
		e.state[i] = entryNew
		return i
	}
	e.state = append(e.state, entryNew)
	return uint32(len(e.state) - 1)
}

func (e *entries) mark(n uint32) bool {
	if int(n) >= len(e.state) || e.state[n]&entryMarked != 0 || e.state[n] == entryFree {
		return false
	}
	e.state[n] |= entryMarked
	return true
}

// sweep calls free with the numbers that nothing refers to.
func (e *entries) sweep(free func(n uint32)) {
	for i, s := range e.state {
		switch {
		case s == entryFree:
		case s == entryOld:
			e.state[i] = entryFree
			e.free = append(e.free, uint32(i))
			e.used--
			free(uint32(i))
		default:
			e.state[i] = entryOld
		}
	}
	e.limit = max(1<<16, 2*e.used)
}

// full reports whether there are many more in use than after the last
// collection.
func (e *entries) full() bool { return e.used >= max(e.limit, 1<<16) }

// Externs has the values of an embedder that code has references to. A
// value has a reference until a collection finds none of it, and may have
// several: references of values are never compared.
type Externs[T any] struct {
	entries
	h    *Heap
	vals []T
}

// NewExterns makes the table of a heap's values of the embedder.
func NewExterns[T any](h *Heap) *Externs[T] {
	x := &Externs[T]{h: h}
	h.externs = x
	return x
}

// Ref is a new reference to v.
func (x *Externs[T]) Ref(v T) uint64 {
	n := x.take()
	if int(n) == len(x.vals) {
		x.vals = append(x.vals, v)
	} else {
		x.vals[n] = v
	}
	if x.full() {
		x.h.want = true
	}
	return externRefOf(n)
}

// Value is the value that an externref or anyref refers to; false for one
// that is none (null, an i31 or an object).
func (x *Externs[T]) Value(ref uint64) (v T, ok bool) {
	if !isExtern(ref) || int(uint32(ref>>2)) >= len(x.vals) {
		return v, false
	}
	return x.vals[uint32(ref>>2)], true
}

// Len is how many references there are.
func (x *Externs[T]) Len() int { return x.used }

func (x *Externs[T]) mark(n uint32) { x.entries.mark(n) }

func (x *Externs[T]) sweep() {
	x.entries.sweep(func(n uint32) {
		var zero T
		x.vals[n] = zero
	})
}

// exnTable has the exceptions that code has references to.
type exnTable struct {
	entries
	list []*Exception
}

// exnRef is the reference of an exception.
func (h *Heap) exnRef(e *Exception) uint64 {
	if e.heap == h {
		return e.ref
	}
	x := &h.exns
	n := x.take()
	if int(n) == len(x.list) {
		x.list = append(x.list, e)
	} else {
		x.list[n] = e
	}
	if x.full() {
		h.want = true
	}
	e.heap, e.ref = h, exnTag|uint64(n)<<3
	return e.ref
}

// exception is the exception of a reference, nil for null.
func (h *Heap) exception(ref uint64) *Exception {
	if ref&exnMask != exnTag || int(uint32(ref>>3)) >= len(h.exns.list) {
		return nil
	}
	return h.exns.list[uint32(ref>>3)]
}

func (h *Heap) markExn(ref uint64) {
	n := uint32(ref >> 3)
	if ref&exnMask != exnTag || !h.exns.mark(n) {
		return
	}
	h.markPayload(h.exns.list[n])
}

func (x *exnTable) sweep() {
	x.entries.sweep(func(n uint32) {
		x.list[n].heap = nil
		x.list[n] = nil
	})
}

type objectTable interface{ mark() }

// Objects has the embedder's objects that stand for structs and arrays, one
// for each at a time. The two are to live and die as one: the struct as long
// as its object, which the embedder may have, and the object, as far as that
// can be seen, as long as its struct, which code may have.
//
// An object lives in Go's memory, whose collector does not know of the
// heap's. So a collection holds on to the objects of the structs that code
// can reach, and to the others weakly: if there still is such an object, the
// embedder has it, and its struct is a root of the heap. Among those the
// objects need to keep each other as their structs do, which Go's collector
// is told by what it can follow (keep). Only objects that are observed are
// held on to at all: another one is made anew when it is gone, and nobody
// can tell.
type Objects[T any] struct {
	h       *Heap
	at      map[uint64]int32 // the entry of each reference
	entries []objectEntry[T]
	keep    func(o *T, others []*T)
}

type objectEntry[T any] struct {
	ref      uint64
	weak     weak.Pointer[T]
	strong   *T
	observed bool
}

// NewObjects makes the table of a heap's objects. keep is to make o keep
// others alive until it is called again.
func NewObjects[T any](h *Heap, keep func(o *T, others []*T)) *Objects[T] {
	x := &Objects[T]{h: h, at: map[uint64]int32{}, keep: keep}
	h.objects = x
	return x
}

// Get is the object of ref, nil if there is none.
func (x *Objects[T]) Get(ref uint64) *T {
	if i, ok := x.at[ref]; ok {
		return x.entries[i].weak.Value()
	}
	return nil
}

// Add makes o the object of ref.
func (x *Objects[T]) Add(ref uint64, o *T) {
	e := objectEntry[T]{ref: ref, weak: weak.Make(o)}
	if i, ok := x.at[ref]; ok { // its object is gone
		x.entries[i] = e
		return
	}
	x.at[ref] = int32(len(x.entries))
	x.entries = append(x.entries, e)
}

// Observe says that it can be seen from now on when the object of ref is
// gone, while the embedder has it.
func (x *Objects[T]) Observe(ref uint64) {
	if i, ok := x.at[ref]; ok {
		e := &x.entries[i]
		e.observed, e.strong = true, e.weak.Value()
	}
}

// Len is how many objects there are.
func (x *Objects[T]) Len() int { return len(x.entries) }

// mark marks the structs whose objects the embedder has, after what code can
// reach was marked.
func (x *Objects[T]) mark() {
	h := x.h
	var watched, only []int32 // the entries that are observed, and those that only the embedder has
	for i := 0; i < len(x.entries); {
		e := &x.entries[i]
		o := e.weak.Value()
		if o == nil { // the last takes its place
			delete(x.at, e.ref)
			n := len(x.entries) - 1
			if i != n {
				*e = x.entries[n]
				x.at[e.ref] = int32(i)
			}
			x.entries[n] = objectEntry[T]{}
			x.entries = x.entries[:n]
			continue
		}
		if e.observed {
			e.strong = o
			watched = append(watched, int32(i))
		} else {
			h.markObject(e.ref)
		}
		i++
	}
	h.drain()
	for _, i := range watched {
		if !h.marked(x.entries[i].ref) {
			only = append(only, i)
		}
	}
	// What those refer to: a struct that is marked then is one that another
	// one's object keeps the object of.
	for _, i := range only {
		h.push(x.entries[i].ref)
	}
	h.drain()
	var others []*T
	for _, i := range only {
		if e := &x.entries[i]; h.marked(e.ref) {
			others = append(others, e.strong)
		}
	}
	for _, i := range only {
		e := &x.entries[i]
		h.setMark(e.ref)
		x.keep(e.strong, others)
		e.strong = nil
	}
}
