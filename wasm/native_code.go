//go:build (amd64 || arm64) && (linux || darwin || windows)

package wasm

import (
	"encoding/binary"
	"fmt"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/adrianliechti/scout/internal/host"
)

// Where compiled code is. A function is compiled when it is first called, as
// in V8: a program uses a fraction of the functions of a large module, and
// waits for the module before it can do anything at all.
//
// So a function has an entry, whose address is known from the start: it
// jumps to where the function's slot says. That is to the entry's rest at
// first, which leaves for the host with the function's number
// (exitCompile); once there is code, it is the code. What is compiled later
// calls the code itself, and so do the instance's references (Func.native).
//
// The code of a module is in regions, of one of which it is most often all:
// the entries are at its beginning, after what the code needs of its own
// (genHead). Only a region that turns out too small gets a successor, with
// entries for every function too, so that a region's code reaches all it
// needs with the offsets of a call.

// nativeCode is a module's compiled code.
type nativeCode struct {
	fns   []atomic.Pointer[funcCode] // the functions that are compiled, as they are then
	sizes []int                      // for the inliner
	calls []int32

	sync.Mutex // for the rest, and to compile
	regions    []*codeRegion
	left       int // about how much code the other functions will have
}

type codeRegion struct {
	code  []byte
	base  uintptr
	used  int
	head  codeHead
	funcs []*funcCode // in the order of their code
}

// A codeHead says where things are at the beginning of a region.
type codeHead struct {
	entries int // the functions' entries, entryStep each
	slots   int // and where they jump to, slotStep each
	traps   [len(trapMessages)]int
	pool    int // poolValues
}

// maxRegion is how much code a region may have but for one function: ARM64
// calls reach 128 MiB.
const maxRegion = 64 << 20

// The regions of all modules, by address, to find where a return address
// is.
var regions struct {
	sync.RWMutex
	list []*codeRegion
}

func pageRound(n int) int { return (n + 1<<16 - 1) &^ (1<<16 - 1) }

// codeEstimate is about how many bytes of code a function takes: a slot
// instruction becomes about twenty.
func codeEstimate(fc *funcCode) int { return 24*len(fc.ins) + 128 }

// compileNative prepares the module's functions to be compiled to machine
// code, unless Interpret is set or the system gives no memory for code: the
// module is then interpreted.
func (m *Module) compileNative() {
	if Interpret || len(m.code) == 0 || !initStubs() {
		return
	}
	nc := &nativeCode{fns: make([]atomic.Pointer[funcCode], len(m.code))}
	nc.sizes, nc.calls = inlineSizes(m)
	for _, fc := range m.code {
		nc.left += codeEstimate(fc)
	}
	if _, err := nc.grow(0); err != nil {
		return
	}
	m.nc = nc
	runtime.AddCleanup(m, func(nc *nativeCode) { nc.free() }, nc)
}

// free forgets the code, which nothing runs any more.
func (nc *nativeCode) free() {
	regions.Lock()
	for _, r := range nc.regions {
		for i, o := range regions.list {
			if r == o {
				regions.list = append(regions.list[:i], regions.list[i+1:]...)
				break
			}
		}
	}
	regions.Unlock()
	for _, r := range nc.regions {
		host.UnmapCode(r.code)
	}
}

// grow adds a region with room for need bytes of code at least.
func (nc *nativeCode) grow(need int) (*codeRegion, error) {
	b, head := genHead(len(nc.fns), stubs.exit)
	code, err := host.MapCode(pageRound(len(b) + 16 + max(need, min(max(nc.left, 1<<16), maxRegion))))
	if err != nil {
		return nil, err
	}
	r := &codeRegion{code: code, base: uintptr(unsafe.Pointer(&code[0])), used: len(b), head: head}
	for i := range nc.fns {
		to := r.entry(i) + entryRest
		if fn := nc.fns[i].Load(); fn != nil {
			to = fn.native
		}
		binary.LittleEndian.PutUint64(b[head.slots+slotStep*i:], uint64(to))
	}
	r.write(0, b)
	nc.regions = append(nc.regions, r)
	regions.Lock()
	defer regions.Unlock()
	i := sort.Search(len(regions.list), func(i int) bool { return regions.list[i].base > r.base })
	regions.list = append(regions.list, nil)
	copy(regions.list[i+1:], regions.list[i:])
	regions.list[i] = r
	return r, nil
}

func (r *codeRegion) write(at int, b []byte) {
	host.BeginWrite()
	copy(r.code[at:], b)
	host.EndWrite(unsafe.Pointer(&r.code[at]), len(b))
}

func (r *codeRegion) entry(i int) uintptr { return r.base + uintptr(r.head.entries+entryStep*i) }

// compiled is where the code of function i is in the region; false if it is
// not in it.
func (r *codeRegion) compiled(nc *nativeCode, i int) (int, bool) {
	fn := nc.fns[i].Load()
	if fn == nil || fn.native < r.base || fn.native >= r.base+uintptr(len(r.code)) {
		return 0, false
	}
	return int(fn.native - r.base), true
}

// address is where function i of the module's code begins: its code, or
// its entry.
func (m *Module) address(i int) uintptr {
	if m.nc == nil {
		return 0
	}
	if fn := m.nc.fns[i].Load(); fn != nil {
		return fn.native
	}
	return m.nc.regions[0].entry(i)
}

// The generators, for one function after another.
var gens = sync.Pool{New: func() any { return newGen() }}

// compileNow compiles function i of the module's code, which is called, and
// returns where it begins.
func (m *Module) compileNow(i int) (at uintptr, err error) {
	nc := m.nc
	nc.Lock()
	defer nc.Unlock()
	if fn := nc.fns[i].Load(); fn != nil { // another thread did
		return fn.native, nil
	}
	defer func() {
		if r := recover(); r != nil {
			at, err = 0, fmt.Errorf("wasm: compile: %v", r)
		}
	}()
	fn := new(funcCode)
	*fn = *m.code[i] // which the interpreter and the inliner go on with
	(&inliner{m: m, sizes: nc.sizes, calls: nc.calls}).function(fn)
	g := gens.Get().(*gen)
	defer gens.Put(g)
	g.generate(m, fn)
	if err := nc.add(g, i, fn); err != nil {
		return 0, err
	}
	return fn.native, nil
}

// add gives the code that g made for function i, fn now, its place, and has
// all calls of the function find it.
func (nc *nativeCode) add(g *gen, i int, fn *funcCode) (err error) {
	r := nc.regions[len(nc.regions)-1]
	at := (r.used + 15) &^ 15
	if n := g.size(); at+n > len(r.code) {
		if r, err = nc.grow(n + n/4); err != nil {
			return err
		}
		at = (r.used + 15) &^ 15
	}
	code := g.place(nc, r, i, at)
	r.write(at, code)
	r.used = at + len(code)
	nc.left -= codeEstimate(fn)
	fn.start, fn.native = uint32(at), r.base+uintptr(at)
	regions.Lock()
	r.funcs = append(r.funcs, fn)
	regions.Unlock()
	nc.fns[i].Store(fn)
	for _, r := range nc.regions {
		slot := unsafe.Pointer(&r.code[r.head.slots+slotStep*i])
		host.BeginWrite()
		atomic.StoreUint64((*uint64)(slot), uint64(fn.native))
		host.EndWrite(slot, 8)
	}
	return nil
}

// siteOf is the function and the instruction of a return address in
// compiled code.
func siteOf(ret uint64) (*funcCode, int, bool) {
	regions.RLock()
	defer regions.RUnlock()
	i := sort.Search(len(regions.list), func(i int) bool { return uint64(regions.list[i].base) > ret }) - 1
	if i < 0 {
		return nil, 0, false
	}
	r := regions.list[i]
	off := uint32(ret - uint64(r.base))
	j := sort.Search(len(r.funcs), func(j int) bool { return r.funcs[j].start > off }) - 1
	if j < 0 {
		return nil, 0, false
	}
	fn := r.funcs[j]
	off -= fn.start
	k := sort.Search(len(fn.sites), func(k int) bool { return fn.sites[k].off >= off })
	if k == len(fn.sites) || fn.sites[k].off != off {
		return nil, 0, false
	}
	return fn, int(fn.sites[k].pc), true
}
