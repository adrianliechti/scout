package js

import (
	"os"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// # Objects from another core
//
// Engines with a heap of their own make an object with a few instructions. For
// Go it is a call of mallocgc, some 30 ns and more, and in programs that make
// many small objects that was up to half of the time. Go's allocator cannot be
// made faster from here, but it works on all cores at once, while JavaScript
// has only one. So there is another goroutine, the maker: for each kind of
// object that a program makes a lot of it keeps a shelf full of new ones. It
// allocates, clears and sets them up and pays the collector for them; compiled
// code takes one after the other.
//
// The two never wait for each other. The program notes how much it has taken
// and looks how much there is; if that is nothing it makes a few objects
// itself. It does not wake the maker either, since that takes a system call and
// as long as making a hundred objects: the maker looks at the shelves again and
// again, with ever longer naps when nothing was taken. A shelf that nobody took
// from for a while is cleared away, and with the last one the maker ends, so
// that all this only takes memory and time while there is a use for it.

const (
	// aheadMax is how many of a kind the program makes at once itself.
	aheadMax = 32
	// shelfSize is how many objects there is room for on a shelf (a power of
	// two), and shelfDepth how many it has at first: if they are used up before
	// there are new ones it gets more.
	shelfSize  = 1024
	shelfDepth = 256
	// shelfStep is how many the maker puts there at a time, and shelfTake how
	// many the program takes at most.
	shelfStep = 64
	shelfTake = 256
	// A kind gets a shelf if the program has made shelfAfter lists of aheadMax
	// objects, each shelfAfter of them in shelfPace. If the kind changes, as for
	// a class that is in a function and so another one each time, it takes twice
	// as many again, up to shelfDoubts times.
	shelfAfter  = 8
	shelfPace   = time.Millisecond
	shelfDoubts = 5
	// makerShelves is how many shelves there are at most: with small objects
	// they take 3 MB.
	makerShelves = 24
	// makerNap is how long the maker naps when the shelves are full, at least.
	// It gets longer, up to makerNaps times that, as long as they are more than
	// half full still when it wakes up, and shorter if one is almost empty. If
	// it can't be shorter, it does not nap before nothing was taken for
	// makerIdle.
	makerNap  = 50 * time.Microsecond
	makerNaps = 32
	makerIdle = 20 * time.Microsecond
	// shelfIdle is after what time an unused shelf is cleared away.
	shelfIdle = 10 * time.Millisecond
)

// useMaker says that there is another core. (SCOUT_JS_MAKER=never is for tests
// and measurements.)
var useMaker = runtime.GOMAXPROCS(0) > 1 && os.Getenv("SCOUT_JS_MAKER") != "never"

// A stock has objects of a kind that nobody has yet. Compiled code takes them
// from the end of list; n are left.
type stock[T any] struct {
	list []*T
	n    int
}

// A supply fills a stock.
type supply[T any] struct {
	to *stock[T]
	// fill makes the objects. It runs on the maker's goroutine too, so it only
	// has what never changes.
	fill func([]*T)
	own  []*T // the list that the program fills
	// shelf is where the maker puts them. Who changes what is there other than
	// by adding to it takes it away meanwhile.
	shelf atomic.Pointer[shelf[T]]
	taken int // how much of the shelf the stock has now

	count  int // the lists that the program has filled
	since  time.Time
	fast   int // of the last lists as many times shelfAfter were made in time
	doubts int // how often the kind has changed
	skip   int // how many objects get does not look for a shelf
}

// A shelf is a ring of objects: the maker has put made of them there, and the
// program has used up used.
type shelf[T any] struct {
	home  *atomic.Pointer[shelf[T]]
	fill  func([]*T)
	slots [shelfSize]*T

	_      [64]byte // (each writes to a cache line of its own)
	used   atomic.Int64
	depth  atomic.Int64
	closed atomic.Bool
	_      [64]byte
	made   atomic.Int64

	// of the maker: when used was seen to change
	last  int64
	moved time.Time
}

// refill gives an empty stock new objects.
func (p *supply[T]) refill(m *maker) {
	if p.restock() {
		return
	}
	if size := min(2*len(p.own)+1, aheadMax); size != len(p.own) {
		p.own = make([]*T, size)
	}
	p.fill(p.own)
	p.to.list, p.to.n = p.own, len(p.own)
	if p.count++; p.count%shelfAfter == 0 {
		p.open(m)
	}
}

// getSkip is how many objects get leaves to its caller before it looks again
// whether there are any.
const getSkip = 16

// get returns an object for Go code, which makes it itself if that is nil.
func (p *supply[T]) get(m *maker) *T {
	s := p.to
	if s.n == 0 {
		if p.skip > 0 {
			p.skip--
			return nil
		}
		if !p.restock() {
			p.skip = getSkip - 1
			if p.count++; p.count%(shelfAfter*aheadMax/getSkip) == 0 {
				p.open(m)
			}
			return nil
		}
	}
	s.n--
	o := s.list[s.n]
	s.list[s.n] = nil
	return o
}

// restock fills the empty stock from the shelf, if there is one with something.
func (p *supply[T]) restock() bool {
	s := p.shelf.Swap(nil)
	if s == nil {
		return false
	}
	some := p.take(s)
	p.shelf.Store(s)
	return some
}

// open gets a shelf, if the last objects were made fast enough.
func (p *supply[T]) open(m *maker) {
	if !useMaker || p.shelf.Load() != nil {
		return
	}
	now := time.Now()
	if p.fast++; now.Sub(p.since) >= shelfPace {
		p.fast = 0
	}
	if p.since = now; p.fast < 1<<p.doubts {
		return
	}
	s := &shelf[T]{home: &p.shelf, fill: p.fill, moved: now}
	s.depth.Store(shelfDepth)
	if m.add(s) {
		p.fast, p.taken = 0, 0
		p.shelf.Store(s)
	}
}

// take fills the stock from the shelf, if there is something.
func (p *supply[T]) take(s *shelf[T]) bool {
	used, taken := s.used.Load()+int64(p.taken), p.taken
	s.used.Store(used)
	p.taken = 0
	n := int(s.made.Load() - used)
	if n == 0 {
		if d := s.depth.Load(); taken > 0 && d < shelfSize {
			s.depth.Store(2 * d)
		}
		return false
	}
	at := int(used % shelfSize)
	n = min(n, shelfTake, shelfSize-at)
	p.to.list, p.to.n, p.taken = s.slots[at:at+n:at+n], n, n
	return true
}

// drop lets go of the objects that there are, before fill changes.
func (p *supply[T]) drop() {
	if s := p.shelf.Swap(nil); s != nil {
		s.closed.Store(true)
	}
	*p.to = stock[T]{}
	p.own, p.taken = nil, 0
	p.since, p.fast = time.Time{}, 0
	if p.count > 0 {
		p.doubts = min(p.doubts+1, shelfDoubts)
	}
}

// left returns how many quarters of the shelf are full.
func (s *shelf[T]) left() int {
	return int((s.made.Load() - s.used.Load()) * 4 / s.depth.Load())
}

// tend puts some objects on the shelf, if there is room.
func (s *shelf[T]) tend() bool {
	made := s.made.Load()
	if made+shelfStep > s.used.Load()+s.depth.Load() {
		return false
	}
	at := made % shelfSize
	s.fill(s.slots[at : at+shelfStep])
	s.made.Store(made + shelfStep)
	return true
}

// idle reports whether the shelf is of no use any more, and clears it away then.
func (s *shelf[T]) idle(now time.Time) bool {
	if s.closed.Load() {
		return true
	}
	if used := s.used.Load(); used != s.last {
		s.last, s.moved = used, now
		return false
	}
	if now.Sub(s.moved) < shelfIdle || !s.home.CompareAndSwap(s, nil) {
		return false
	}
	// (what the program took last may be there still, and keeps the shelf)
	made := s.made.Load()
	for i := s.used.Load() + shelfTake; i < made; i++ {
		s.slots[i%shelfSize] = nil
	}
	return true
}

// A maker fills shelves. Its goroutine only exists while there are any.
type maker struct {
	n       atomic.Int32 // the shelves there are
	mu      sync.Mutex
	added   []tended // since the maker looked last
	some    atomic.Bool
	running bool
}

type tended interface {
	left() int
	tend() bool
	idle(now time.Time) bool
}

// add has the maker take care of s, if it does not have too many.
func (m *maker) add(s tended) bool {
	if m.n.Load() >= makerShelves {
		return false
	}
	m.n.Add(1)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.added = append(m.added, s)
	m.some.Store(true)
	if !m.running {
		m.running = true
		go m.run()
	}
	return true
}

func (m *maker) run() {
	var shelves []tended
	var worked, looked time.Time // when it did
	nap, hurry := makerNap, true
	for {
		if m.some.Load() {
			m.mu.Lock()
			shelves = append(shelves, m.added...)
			clear(m.added)
			m.added = m.added[:0]
			m.some.Store(false)
			m.mu.Unlock()
			hurry = true
		}
		busy := false
		for range 16 {
			for _, s := range shelves {
				busy = s.tend() || busy
			}
		}
		now := time.Now()
		if now.Sub(looked) > shelfIdle/8 {
			looked = now
			n := len(shelves)
			shelves = slices.DeleteFunc(shelves, func(s tended) bool { return s.idle(now) })
			m.n.Add(int32(len(shelves) - n))
			if len(shelves) == 0 && m.end() {
				return
			}
		}
		if busy {
			worked = now
			continue
		}
		if hurry && now.Sub(worked) < makerIdle {
			continue
		}
		sleep(nap)
		least := 4
		for _, s := range shelves {
			least = min(least, s.left())
		}
		switch hurry = false; {
		case least >= 2:
			nap = min(2*nap, makerNaps*makerNap)
		case least == 0:
			hurry = nap == makerNap
			nap = max(nap/2, makerNap)
		}
	}
}

// end reports whether nothing was added meanwhile, so that the maker ends.
func (m *maker) end() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.running = len(m.added) > 0
	return !m.running
}

// A kind is one of the zero values of a type that Go code makes a lot of.
type kind[T any] struct {
	stock  stock[T]
	supply supply[T]
}

// zero is new(T).
func (k *kind[T]) zero(r *Runtime) *T {
	k.init()
	if o := k.supply.get(&r.maker); o != nil {
		return o
	}
	return new(T)
}

// refill fills the empty stock for compiled code.
func (k *kind[T]) refill(r *Runtime) {
	k.init()
	k.supply.refill(&r.maker)
}

func (k *kind[T]) init() {
	if k.supply.to == nil {
		k.supply.to, k.supply.fill = &k.stock, fillZero[T]
	}
}

func fillZero[T any](list []*T) {
	for i := range list {
		list[i] = new(T)
	}
}

// kinds are what the shelves for Go code are for.
type kinds struct {
	match1         kind[matchObject[[1]Value]]
	match2         kind[matchObject[[2]Value]]
	match4         kind[matchObject[[4]Value]]
	asyncFunction  kind[asyncState]
	asyncGenerator kind[asyncGeneratorState]
	coroutine6     kind[coroutineWith[[6]Value]]
	coroutine10    kind[coroutineWith[[10]Value]]
	coroutine14    kind[coroutineWith[[14]Value]]
	coroutine22    kind[coroutineWith[[22]Value]]
	extended       kind[extObject]
	promise        kind[promiseObject]
	iter           kind[iterRecord]
	rope           kind[String]
}
