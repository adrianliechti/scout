//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"fmt"
	"maps"
	"math"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
	"weak"

	"github.com/adrianliechti/scout/js/internal/codemem"
	"github.com/adrianliechti/scout/js/internal/masm"
)

// # When to optimize
//
// Each time that compiled code has used up its fuel (jitFuel) the function
// that it does so in gets warmer: that is most often those that take most of
// the time. A warm one is watched a few times (opt_feedback.go), and then
// compiled by the optimizer aside, once for calls of it, and if it goes on
// looping for the loop that it is in too.
//
// The code gives up where a value is not what it was so far. runJIT puts the
// variables where the interpreter has them then (Runtime.gaveUp), and watches
// for a moment what is different. If that happens a few times the function is
// compiled again.

const (
	optWatch  = 1500 // instructions to watch at a time
	optRewind = 200  // after code gave up
	optFails  = 3    // how often code may do so
	optTries  = 12   // how often a function is compiled

	optEntered = 3 // see fromStart
)

// How warm a function has to be to be watched, and how often it is then.
// (SCOUT_JS_COMPILE changes them.)
var (
	optHeat     = 4
	optSessions = 4
	optFuel     = int32(jitFuel)
	optOff      = false
)

func init() {
	mode, calls, _ := strings.Cut(os.Getenv("SCOUT_JS_COMPILE"), ":")
	switch mode {
	case "opt":
		// Everything is optimized as soon as possible, for tests: after as
		// many calls as there are after the ":".
		jitCalls, jitLoops, jitAside = 1, 0, false
		if n, err := strconv.ParseUint(calls, 10, 16); err == nil && n > 0 {
			jitCalls, jitLoops = uint32(n), uint32(n)-1
		}
		optHeat, optSessions, optFuel = 0, 2, 40
	case "always", "base":
		optOff = true
	}
}

// optInst is what a codeInst has for the optimizer.
type optInst struct {
	id       uint64
	sites    []feedback
	params   []kindSet
	levels   map[loopVarKey]uint8
	refused  map[callSite]string
	heat     int
	sessions int
	started  bool // it was watched from its first instruction on
	wanted   bool // its next call is to be watched
	wait     int
	tries    int
	never    string // why it is not compiled any more
	job      *optJob
	codes    map[int32]*optCode // by the instruction that they begin with
}

type loopVarKey struct {
	head int32
	i    int
}

type callSite struct {
	inst *codeInst
	pc   int32
}

// optimState is what a Runtime has for the optimizer.
type optimState struct {
	last     watched
	watching int // how many more instructions to watch
	// codes has all code by its number, and jobs what is being compiled. The
	// instances of the functions have them: these may be of a page that is
	// gone. Discarded code that frames are in is in gone.
	codes   []weak.Pointer[optCode]
	jobs    []weak.Pointer[optJob]
	gone    []*optCode
	views   []*frame // see inPlace
	viewing int      // how many of them are in use
	// What was in the registers when optimized code left. Those with addresses
	// that the collector does not know from elsewhere are in ptrs too.
	regs   [16]uint64
	ptrs   [16]unsafe.Pointer
	floats [masm.NumF]float64
	keep   uint64
}

// optCode is optimized code of a function, that begins with the instruction
// pc.
type optCode struct {
	number uint32
	fc     *funcCode
	inst   *codeInst
	pc     int32
	entry  uintptr
	base   int // where the slots are in the frame
	total  int // the Values that the frame needs
	exits  []optExit
	tables exitTables
	places []optPlace
	// objects are what its oNews make.
	objects []*madeObject
	fails   int
	// missed counts samples of the function in code that is not optimized.
	missed int
	// entered counts how often a loop went on in it (see fromStart).
	entered int
	ninstr  int
	keep    []any // what the code has the addresses of
	gone    bool
}

const (
	offOptRegs   = int32(unsafe.Offsetof(Runtime{}.optim) + unsafe.Offsetof(optimState{}.regs))
	offOptPtrs   = int32(unsafe.Offsetof(Runtime{}.optim) + unsafe.Offsetof(optimState{}.ptrs))
	offOptFloats = int32(unsafe.Offsetof(Runtime{}.optim) + unsafe.Offsetof(optimState{}.floats))
	offOptKeep   = int32(unsafe.Offsetof(Runtime{}.optim) + unsafe.Offsetof(optimState{}.keep))
	offInstID    = int32(unsafe.Offsetof(codeInst{}.optID))
	offFrameOpt  = int32(unsafe.Offsetof(frame{}.opt))
	offFrameInl  = int32(unsafe.Offsetof(frame{}.inl))
	offCodeBase  = int32(unsafe.Offsetof(funcCode{}.jitted) + unsafe.Offsetof(jitted{}.jitBase))
)

var optIDs atomic.Uint64

func (ci *codeInst) optimizing() *optInst {
	if ci.opt == nil {
		ci.optID = optIDs.Add(1)
		ci.opt = &optInst{id: ci.optID, codes: map[int32]*optCode{}}
	}
	return ci.opt
}

// optJob is a function to optimize, with all that has to be known of the
// runtime: the page goes on meanwhile.
type optJob struct {
	fc    *funcCode
	inst  *codeInst
	id    uint64
	realm *realm
	pc    int32
	// start has what the variables have been where the code begins, and at the
	// end this.
	start     []kindSet
	sites     map[*codeInst][]feedback
	seen      map[*codeInst][]uint8 // see jitJob
	ninstr    int32
	took      time.Duration
	levels    map[*codeInst]map[loopVarKey]uint8
	refused   map[callSite]string
	global    *Object
	typeNames map[string]Value
	number    uint32

	code *optCode
	why  string // there is none
	done atomic.Bool
}

// optPrint has the optimizer say what it does: "jobs", or "graphs" for all of
// it, perhaps with ":" and the name of the function.
var optPrint = os.Getenv("SCOUT_JS_OPT")

// optLose has optimized code give up at about every n-th place where it may,
// for no reason: what a program does must not depend on it. (SCOUT_JS_LOSE
// sets it.)
var optLose = func() int32 {
	n, _ := strconv.Atoi(os.Getenv("SCOUT_JS_LOSE"))
	return int32(n)
}()

func (j *optJob) name() string { return fmt.Sprintf("%s@%d", perfName(j.fc), j.pc) }

// sample is called when compiled code of fr has used up its fuel: at the start
// of a loop, or if called at the start of the function. It returns where to go
// on in optimized code, or 0.
func (r *Runtime) sample(fr *frame, called bool) uintptr {
	r.installOptimized()
	if optOff || r.jit.off || Trace != nil || fr.opt != 0 || fr.gen != nil || len(fr.code.code) > jitMaxCode {
		return 0
	}
	if fr.code.jitBase.Load() == 0 { // (it is what calls of other instances run)
		return 0
	}
	x := fr.inst.optimizing()
	if x.never != "" {
		return 0
	}
	if !called {
		if c := x.codes[int32(fr.pc)]; c != nil {
			if x.codes[0] == nil && x.job == nil {
				r.fromStart(fr, c)
			}
			return r.growFrame(fr, c.total, c.entry)
		}
	}
	if c := x.codes[0]; c != nil && c.fails > 0 {
		c.missed++
	}
	if x.heat++; x.heat < optHeat || x.job != nil {
		return 0
	}
	if x.sessions < optSessions {
		x.sessions++
		if called {
			x.started = true
		}
		r.optim.watching = optWatch
		return 0
	}
	switch {
	case called:
		if x.codes[0] == nil {
			x.started = true
			r.optimize(fr, 0)
		}
	case x.started && x.codes[0] == nil:
		r.optimize(fr, 0)
	case !x.started && !x.wanted:
		x.wanted, x.wait = true, 2
		fr.code.jitAt.Store(0)
	case x.wait > 0:
		x.wait--
	default:
		r.optimize(fr, int32(fr.pc))
	}
	return 0
}

// fromStart is for when a loop of fr goes on in c. If that happens again and
// again, the function is called often, and is to have code for all of it.
func (r *Runtime) fromStart(fr *frame, c *optCode) {
	x := fr.inst.opt
	switch {
	case x.started:
		r.optimize(fr, 0)
	case x.wanted:
	default:
		if c.entered++; c.entered > optEntered {
			x.wanted = true
			fr.code.jitAt.Store(0)
		}
	}
}

// calledOptimizing is for a call that Go has made the frame fr for.
func (r *Runtime) calledOptimizing(fr *frame) {
	if base := fr.code.jitBase.Load(); base != 0 && fr.code.jitAt.Load() == 0 {
		fr.code.jitAt.CompareAndSwap(0, base)
	}
	if x := fr.inst.opt; x != nil && x.wanted {
		x.wanted, x.started = false, true
		r.optim.watching = optWatch
	}
}

// An optPlace is an instruction of a function that was compiled in place of
// its call, for which others need to know where its variables and operands
// are: from at on, as in a frame. In front of these are its this, and the
// function.
type optPlace struct {
	code *funcCode
	inst *codeInst
	at   int32
	pc   int32
	up   int32 // the place of the call, if that is in such a function too
	// framePC is where the frame's own function is, if not.
	framePC int32
	new     bool // it is one of a new
}

// pcAt returns where the function that c is for is at the place.
func (c *optCode) pcAt(place int32) int {
	for c.places[place-1].up != 0 {
		place = c.places[place-1].up
	}
	return int(c.places[place-1].framePC)
}

// inPlace returns a view of the function that runs in place of a call in fr,
// at the instruction that it is at, as if it had a frame. It is there until
// runJIT goes on.
func (r *Runtime) inPlace(fr *frame) *frame {
	o := &r.optim
	if o.viewing == len(o.views) {
		o.views = append(o.views, &frame{inPlace: true})
	}
	v := o.views[o.viewing]
	o.viewing++
	r.viewPlace(v, fr, fr.inl)
	return v
}

func (r *Runtime) viewPlace(v, fr *frame, place int32) (up int32) {
	p := &r.optimized(fr).places[place-1]
	at, nl := int(p.at), int(p.code.nlocals)
	all := at + nl + int(p.code.maxStack)
	fn := fr.buf[at-1].obj()
	v.code, v.inst, v.fnObj, v.clo, v.this = p.code, p.inst, fn, fn.closure(), fr.buf[at-2]
	v.buf, v.regs, v.stack = fr.buf[at:all:all], fr.buf[at:at+nl:at+nl], fr.buf[at+nl:all:all]
	v.pc, v.sp, v.newTarget = int(p.pc), fr.sp, Undefined
	if p.new {
		v.newTarget = objVal(fn)
	}
	return p.up
}

// appendPlaces adds views of what runs in place of calls in fr to frames.
func (r *Runtime) appendPlaces(frames []*frame, fr *frame, place int32) []*frame {
	n := len(frames)
	for place != 0 {
		v := &frame{inPlace: true}
		place = r.viewPlace(v, fr, place)
		frames = append(frames, v)
	}
	slices.Reverse(frames[n:])
	return frames
}

// notOptimized has fr go on in other code, with what is in the frame.
func (fr *frame) notOptimized() {
	if fr.opt != 0 {
		clear(fr.buf[fr.code.frameSize:])
		fr.buf = fr.buf[:fr.code.frameSize]
		fr.opt, fr.inl = 0, 0
	}
}

// growFrame makes room for n Values in fr. It returns to.
func (r *Runtime) growFrame(fr *frame, n int, to uintptr) uintptr {
	if cap(fr.buf) < n {
		buf := make([]Value, n, n+8)
		copy(buf, fr.buf)
		nl, all := fr.code.nlocals, fr.code.nlocals+fr.code.maxStack
		fr.buf, fr.regs, fr.stack = buf, buf[:nl:nl], buf[nl:all:all]
	}
	return to
}

// optimize has the optimizer compile fr's function to begin at pc.
func (r *Runtime) optimize(fr *frame, pc int32) {
	x := fr.inst.opt
	if x.tries++; x.tries > optTries {
		x.never = "it was compiled too often"
		return
	}
	j := &optJob{fc: fr.code, inst: fr.inst, id: x.id, realm: r.realm, pc: pc, sites: map[*codeInst][]feedback{},
		levels: map[*codeInst]map[loopVarKey]uint8{}, refused: maps.Clone(x.refused), global: r.realm.global}
	if j.refused == nil {
		j.refused = map[callSite]string{}
	}
	if v := r.realm.thisValue; v != nil {
		j.global = v
	}
	for c := range uint16(len(r.charStrings)) {
		r.charString(c) // (compiled code goes by all being there)
	}
	j.typeNames = map[string]Value{"number": r.jit.types[KindNumber], "string": r.jit.types[KindString], "boolean": r.jit.types[KindBool], "object": r.jit.types[KindNull]}
	j.seen = map[*codeInst][]uint8{}
	j.collect(r, fr.inst, fr.code, 0)
	if j.sites[fr.inst] == nil {
		return
	}
	j.start = make([]kindSet, fr.code.nlocals+1)
	if pc == 0 {
		if x.params != nil {
			copy(j.start, x.params[1:])
			j.start[fr.code.nlocals] = x.params[0]
		}
	} else {
		for i, v := range fr.regs {
			j.start[i] = kindOf(v)
		}
		j.start[fr.code.nlocals] = kindOf(fr.this)
	}
	r.optim.codes = append(r.optim.codes, weak.Pointer[optCode]{})
	j.number = uint32(len(r.optim.codes))
	x.job = j
	r.optim.jobs = append(r.optim.jobs, weak.Make(j))
	if jitAside {
		optimizeAside(j)
		return
	}
	j.compile(false)
	r.installOptimized()
}

// collect copies the feedback of ci's function, and of those that it calls.
func (j *optJob) collect(r *Runtime, ci *codeInst, fc *funcCode, depth int) {
	if ci.opt == nil || ci.opt.sites == nil || j.sites[ci] != nil || depth > optInlineDepth || len(j.sites) > 60 {
		return
	}
	if ci.caches == nil {
		ci.caches = make([]propCache, max(1, fc.ncache))
	}
	j.seen[ci] = ci.seenIn(j.realm, fc)
	sites := slices.Clone(ci.opt.sites)
	j.sites[ci] = sites
	j.levels[ci] = maps.Clone(ci.opt.levels)
	for i := range sites {
		sites[i].hold()
	}
	ci.fillIn(r, fc, sites)
	for i := range sites {
		s := &sites[i]
		if s.clo != nil && !s.other {
			j.collect(r, s.clo.inst, s.clo.code, depth+1)
		}
		switch in := &fc.code[i]; in.op {
		case OpNew:
			s.object = r.madeBy(s)
		case OpObject:
			if in.a == 0 { // direct eval has a different kind of variable object
				s.object = &madeObject{proto: r.objectProto, root: r.rootShape}
			}
		case OpObjectLit:
			if shape := ci.caches[in.c].next; shape != nil {
				s.object = &madeObject{proto: r.objectProto, root: shape, n: int(in.a)}
			}
		case OpRegExp:
			if s.n > 0 {
				s.object = r.madeRegExp(fc.consts[in.a].str(), fc.consts[in.b].str())
			}
		}
		if s.via != nil {
			t := *s.via
			t.hold()
			if s.via = &t; t.clo != nil && !t.other {
				j.collect(r, t.clo.inst, t.clo.code, depth+1)
			}
		}
		for k := range s.accesses {
			if at := &s.accesses[k]; at.getter == aGetter && at.holder != nil {
				if at.calls = at.call(j.realm, &fc.code[i]); at.calls != nil {
					j.collect(r, at.calls.clo.inst, at.calls.clo.code, depth+1)
				}
			}
		}
	}
}

var optJobs struct {
	sync.Mutex
	list    []*optJob
	running bool
}

func optimizeAside(j *optJob) {
	q := &optJobs
	q.Lock()
	defer q.Unlock()
	q.list = append(q.list, j)
	if q.running {
		return
	}
	q.running = true
	go func() {
		for {
			q.Lock()
			if len(q.list) == 0 {
				q.list, q.running = nil, false
				q.Unlock()
				return
			}
			j := q.list[0]
			q.list = slices.Delete(q.list, 0, 1)
			q.Unlock()
			j.compile(true)
		}
	}()
}

// compile makes the code, which installOptimized puts to use.
func (j *optJob) compile(background bool) {
	defer j.done.Store(true)
	if background {
		defer recoverCompilation(j.fc, j)
	}
	start := time.Now()
	defer func() { j.took = time.Since(start).Round(time.Microsecond) }()
	g, why := buildGraph(j)
	if g == nil {
		j.why = why
		return
	}
	defer func() {
		if e := recover(); e != nil {
			f, ok := e.(optFailure)
			if !ok {
				panic(e)
			}
			j.why = string(f)
		}
	}()
	g.improve()
	j.ninstr = g.nvals
	if optPrints("graphs", j) {
		fmt.Fprintf(os.Stderr, "== %s\n%v", j.name(), g)
	}
	al := g.allocate(j)
	a := jitAsms.Get().(*masm.Asm)
	defer jitAsms.Put(a)
	a.Reset()
	e := &optEmitter{a: a, al: al, job: j}
	e.emit(j.number, g.homes)
	e.tables.consts = al.tables.consts
	code, err := a.Finish()
	if err != nil {
		j.why = err.Error()
		return
	}
	base, mem := codemem.Alloc(code)
	if base == 0 {
		j.why = "no memory for code"
		return
	}
	if jitPerf != "" {
		writePerf(base, len(code), "opt:"+perfName(j.fc), e.marks)
	}
	j.code = &optCode{number: j.number, ninstr: int(j.ninstr), fc: j.fc, inst: j.inst, pc: j.pc, entry: base, base: int(e.base), total: int(e.total), exits: e.exits, tables: e.tables, places: e.places, objects: e.objects, keep: g.keep}
	type region struct {
		fc    weak.Pointer[funcCode]
		entry uintptr
		code  *jitCode
	}
	runtime.AddCleanup(j.code, func(r region) {
		// The page may be gone while others go on with the function, whose
		// calls have come through here. One might be on its way right now,
		// but not any more when there has been another collection.
		if fc := r.fc.Value(); fc != nil {
			fc.jitAt.CompareAndSwap(r.entry, fc.jitBase.Load())
		}
		codemem.FreeWith(r.code, r.code.mem)
	}, region{weak.Make(j.fc), base, &jitCode{size: len(code), mem: mem}})
}

func optPrints(what string, j *optJob) bool {
	if optPrint == "" {
		return false
	}
	have, name := optPrint, ""
	for i := range have {
		if have[i] == ':' {
			have, name = have[:i], have[i+1:]
			break
		}
	}
	return (have == what || have == "graphs") && (name == "" || name == j.fc.name)
}

// installOptimized puts the code of jobs that are done to use.
func (r *Runtime) installOptimized() {
	r.dropDiscarded()
	if len(r.optim.jobs) == 0 {
		return
	}
	r.optim.jobs = slices.DeleteFunc(r.optim.jobs, func(p weak.Pointer[optJob]) bool {
		j := p.Value()
		if j == nil || !j.done.Load() {
			return j == nil
		}
		x := j.inst.opt
		x.job = nil
		for s, why := range j.refused {
			if x.refused == nil {
				x.refused = map[callSite]string{}
			}
			x.refused[s] = why
		}
		if optPrints("jobs", j) {
			why := j.why
			if why == "" {
				why = fmt.Sprintf("ok, %d exits, %d instructions, %v", len(j.code.exits), j.ninstr, j.took)
			}
			fmt.Fprintf(os.Stderr, "opt %s try %d: %s\n", j.name(), x.tries, why)
		}
		if j.code == nil {
			x.never = j.why
			return true
		}
		r.optim.codes[j.number-1] = weak.Make(j.code)
		if old := x.codes[j.pc]; old != nil {
			r.discard(old)
		}
		x.codes[j.pc] = j.code
		if j.pc == 0 {
			j.fc.jitAt.Store(j.code.entry)
		}
		return true
	})
}

// failsOften says that c, which has given up at e, should be replaced. To make
// better code takes a while too, all the more if there is much of it.
func (c *optCode) failsOften(e *optExit) bool {
	if c.ninstr < 1000 && (e.hoisted || e.note == noteLoop) {
		return true // (it would in each iteration, or not get to the loop)
	}
	tries := c.inst.opt.tries
	few := optFails + max(0, c.ninstr-500)*tries/100
	if tries >= optTries {
		few *= 100 // (there will be none after it)
	}
	return c.fails >= few || c.missed > few/3
}

// dropDiscarded forgets the discarded code that no frame is in.
func (r *Runtime) dropDiscarded() {
	if len(r.optim.gone) == 0 {
		return
	}
	in := map[uint32]bool{}
	for _, fr := range r.frames {
		in[fr.opt] = true
	}
	r.optim.gone = slices.DeleteFunc(r.optim.gone, func(c *optCode) bool { return !in[c.number] })
}

// discard has code c not be used any more. Frames may still be in it.
func (r *Runtime) discard(c *optCode) {
	if c.gone {
		return
	}
	c.gone = true
	r.optim.gone = append(r.optim.gone, c)
	x := c.inst.opt
	if x.codes[c.pc] == c {
		delete(x.codes, c.pc)
	}
	c.fc.jitAt.CompareAndSwap(c.entry, c.fc.jitBase.Load())
	x.heat = 0
}

// optimized returns the code that fr is in.
func (r *Runtime) optimized(fr *frame) *optCode { return r.optim.codes[fr.opt-1].Value() }

// wipe clears what refers to a page that may be gone, when nothing runs.
func (o *optimState) wipe() {
	o.last, o.gone = watched{}, nil
	clear(o.ptrs[:])
	for _, v := range o.views {
		*v = frame{inPlace: true}
	}
}

// gaveUp puts fr and the functions that were compiled in place of calls
// where the interpreter goes on, after optimized code of fr left with rec.
func (r *Runtime) gaveUp(fr *frame, rec *optRecord) {
	c := r.optimized(fr)
	e := &c.exits[rec.id]
	base := c.base
	split := func(l uint32) (locKind, int32) { return locKind(l >> optLocShift), int32(l & (1<<optLocShift - 1)) }
	word := func(l uint32) uint64 {
		how, n := split(l)
		switch how {
		case locReg:
			if k := regID(n); k >= firstF {
				return math.Float64bits(r.optim.floats[k-firstF])
			}
			return r.optim.regs[n]
		case locSlot:
			return fr.buf[base+int(n)].n
		case locHome:
			return fr.buf[n].n
		}
		return c.tables.consts[n].n
	}
	pointer := func(l uint32) unsafe.Pointer {
		how, n := split(l)
		switch how {
		case locReg:
			return r.optim.ptrs[n]
		case locSlot:
			return fr.buf[base+int(n)].p
		case locHome:
			return fr.buf[n].p
		}
		return c.tables.consts[n].p
	}
	objs := unmade{r: r, c: c, objs: c.tables.objs[e.objs : e.objs+e.nobjs]}
	value := func(l optLoc) Value {
		switch l.rep {
		case repUnmade:
			return objs.get(l.n)
		case repPair:
			n := word(l.n)
			if n >= numberBias {
				return Value{n: n}
			}
			return Value{p: pointer(l.p), n: n}
		case repInt:
			n := int64(word(l.n))
			if l.fits32 {
				n = int64(int32(n))
			}
			return Number(float64(n))
		case repFloat:
			return Number(math.Float64frombits(word(l.n)))
		case repBool:
			return Bool(word(l.n) != 0)
		case repPtr:
			return objVal((*Object)(pointer(l.n)))
		}
		_, n := split(l.n)
		return c.tables.consts[n]
	}
	objs.at = value
	frames := slices.Clone(c.tables.frames[e.first : e.first+e.n])
	slices.Reverse(frames)
	// (all of them first: the slots are gone then)
	vals := make([][]Value, len(frames))
	fns := make([][2]Value, len(frames))
	args := make([][]Value, len(frames))
	for i, f := range frames {
		vals[i] = make([]Value, f.n)
		for k, l := range c.tables.vals[f.first : f.first+f.n] {
			if l.rep != repNone {
				vals[i][k] = value(l)
			}
		}
		if i > 0 {
			fns[i] = [2]Value{value(f.this), value(f.fn)}
			if f.args >= 0 {
				args[i] = make([]Value, f.nargs)
				for k, l := range c.tables.vals[f.args : f.args+f.nargs] {
					args[i][k] = value(l)
				}
			}
		}
	}
	clear(fr.buf[fr.code.frameSize:])
	fr.buf = fr.buf[:fr.code.frameSize]
	clear(r.optim.ptrs[:])
	fr.opt, fr.inl = 0, 0
	for i, f := range frames {
		if i > 0 {
			up := r.frames[len(r.frames)-1]
			fn := fns[i][1].obj()
			given := args[i]
			if f.args < 0 {
				argc := 0
				switch in := &up.code.code[up.pc]; in.op {
				case OpGetField, OpGetField2, OpCallSpread:
				case OpPutField:
					argc = 1
				default:
					argc = int(in.a)
				}
				given = up.stack[up.sp-argc : up.sp]
			}
			up.ret = jitStubs.returned
			var made *Object
			if f.new { // (see jitCall)
				made = fn
			}
			fr = r.newPooledFrame(fn, fn.closure(), fns[i][0], given, made)
			if f.new {
				up.stack[up.sp-len(given)-1] = fns[i][0]
			}
			r.pushFrame(fr)
			if fr.inst.caches == nil {
				fr.inst.caches = make([]propCache, max(1, fr.code.ncache))
			}
		}
		nl := int(fr.code.nlocals)
		for k, l := range c.tables.vals[f.first : f.first+f.n] {
			switch {
			case l.rep == repNone && (i == 0 || k >= nl):
			case k < nl:
				fr.regs[k] = vals[i][k]
			default:
				fr.stack[k-nl] = vals[i][k]
			}
		}
		fr.pc, fr.sp = int(f.pc), int(f.sp)
	}

	if optLose > 0 {
		j := &r.jit
		j.lost = j.lost*1664525 + 1013904223
		j.lose = int32(j.lost>>16) % (2 * optLose)
		return
	}

	// what is to be different the next time
	inst := e.inst
	x := inst.optimizing()
	if x.sites == nil {
		x.sites = make([]feedback, len(e.fc.code))
	}
	s := &x.sites[e.pc]
	switch {
	case e.hoisted:
		s.notes |= noteHoist
	case e.note == noteLoop && e.slot > 0:
		k := loopVarKey{e.pc, int(e.slot - 1)}
		if x.levels == nil {
			x.levels = map[loopVarKey]uint8{}
		}
		to := uint8(levelAny)
		var v Value
		if k.i < int(fr.code.nlocals) {
			v = fr.regs[k.i]
		} else {
			v = fr.stack[k.i-int(fr.code.nlocals)]
		}
		if v.IsNumber() {
			to = levelFloat
			if n := v.num(); n == math.Trunc(n) && math.Abs(n) < maxLoopInt && (n != 0 || !math.Signbit(n)) {
				to = levelInt
			}
		}
		x.levels[k] = min(levelAny, max(to, x.levels[k]+1))
	default:
		s.notes |= e.note
		if e.note == noteShape && s.gaveUp != c.number {
			// (if again, there may be ever new ones)
			s.odd = s.odd || s.gaveUp != 0
			s.gaveUp = c.number
		}
	}
	if optPrints("jobs", &optJob{fc: c.fc}) {
		in := e.fc.code[e.pc]
		fmt.Fprintf(os.Stderr, "opt %s@%d gave up at %s:%d %v note %d hoisted %v slot %d\n", perfName(c.fc), c.pc, e.fc.name, e.pc, in.op, e.note, e.hoisted, e.slot)
	}
	r.optim.watching = max(r.optim.watching, optRewind)
	if c.fails++; c.failsOften(e) {
		r.discard(c)
	}
}

// watchRun has the interpreter perform instructions one by one, and notes what
// they get, until that was enough or the base-th frame returns.
func (r *Runtime) watchRun(base int) (ret Value, done bool) {
	for r.optim.watching > 0 {
		fr := r.frames[len(r.frames)-1]
		if fr.gen != nil || fr.opt != 0 || fr.code.isAsync || fr.code.isGen || r.jit.off || Trace != nil {
			if fr.opt == 0 {
				r.optim.watching = 0
			}
			break
		}
		r.optim.watching--
		in := &fr.code.code[fr.pc]
		switch in.op {
		case OpReturn, OpReturnUndef, OpDerivedReturn:
			v := Undefined
			switch in.op {
			case OpReturn:
				v = fr.stack[fr.sp-1]
			case OpDerivedReturn:
				v = derivedResult(fr.stack[fr.sp-2], fr.stack[fr.sp-1])
			}
			if len(r.frames)-1 == base {
				return v, true
			}
			r.jitReturn(v)
			continue
		}
		r.watch(fr, in)
		if in.op == OpRegExp {
			// Collect feedback for the following call separately. The
			// interpreter can otherwise consume it along with this literal.
			fr.stack[fr.sp] = objVal(r.newRegExpFromLiteral(fr.code.consts[in.a].str(), fr.code.consts[in.b].str()))
			fr.sp++
			fr.pc++
			continue
		}
		if fr.code.jit.Load() != nil {
			switch in.op {
			case OpCall:
				fr.ret = jitStubs.returned
				s := &fr.inst.opt.sites[fr.pc]
				if r.jitCall(fr, in) {
					r.ownFeedback(s)
					if s.via != nil {
						r.ownFeedback(s.via)
					}
					continue
				}
			case OpNew:
				fr.ret = jitStubs.returned
				if r.jitNew(fr, in) {
					continue
				}
			case OpCallSpread:
				fr.ret = jitStubs.returned
				if r.jitSuper(fr, in) {
					continue
				}
			case OpGetField, OpGetField2, OpPutField:
				fr.ret = jitStubs.returned
				if r.pushAccessor(fr, in, true) != nil {
					continue
				}
			case OpJmp:
				if r.interrupted.Load() {
					r.checkInterrupt()
				}
			}
		}
		fr.pc, fr.sp = r.stepOp(fr, in, fr.sp)
		r.watchedStep(fr, in)
	}
	return Undefined, false
}

// genReturned is where compiled functions return to a frame that has none of
// its own: Go goes on there with the result.
func genReturned(a *masm.Asm) {
	// (it needs no write barrier: compiled code returns by itself only if the
	// collector does not mark)
	a.St64(masm.State, offJitRet+offN, masm.T1)
	a.St64(masm.State, offJitRet+offP, masm.T0)
	a.St32Imm(masm.State, offJitReason, exitReturned)
	a.Leave(offJitLR)
}
