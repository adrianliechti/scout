package engine

import (
	"math"
	"os"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"sync"
	"time"
)

// Memory of a browser that a person uses: pages allocate in bursts (loading,
// scrolling), and rest most of the time. Go's collector lets the heap
// double between collections, whatever happens. ManageMemory has it
// collect less often while pages are busy and the heap is small, and when
// they come to rest, collects and returns what is free to the system.

const (
	// quietAfter is how long no collection means that pages are at rest.
	quietAfter = 10 * time.Second
	// trimEvery is the least time from one trim to the next, and trimMin
	// what must have been allocated in it: pages that tick along are left
	// alone.
	trimEvery = time.Minute
	trimMin   = 32 << 20
	// growth is the most the heap grows beyond its size on account of
	// being small.
	growth = 256 << 20
	// room is the least that the heap can grow under a memory limit.
	room = 128 << 20
)

// memoryLimit returns the memory limit for a heap of which live bytes are
// in use, and other memory of Go's: limit, unless that leaves the heap less
// than half its size to grow. Go would collect all the time to stay below a
// limit that a page does not fit in, on half of all processors, and free
// nothing.
func memoryLimit(limit int64, live, other uint64) int64 {
	return max(limit, int64(live+max(live/2, room)+other))
}

// gcPercent returns how much the heap may grow before the next collection,
// in percent of what the last one left: twice its size up to growth, and
// from there its size, as Go has it.
func gcPercent(live uint64) int {
	if live == 0 {
		return 200
	}
	return int(min(max(growth*100/live, 100), 200))
}

type memoryManager struct {
	mu        sync.Mutex
	percent   int
	limit     int64 // the memory limit asked for, 0: none
	limited   int64 // the one set
	trimming  bool
	quiet     *time.Timer
	trimmed   time.Time
	allocated uint64 // when it was trimmed
}

var manageMemory sync.Once

// ManageMemory adapts the garbage collector to a browser window, for the
// rest of the process. It leaves one set up with GOGC alone.
func ManageMemory() {
	if os.Getenv("GOGC") != "" {
		return
	}
	manageMemory.Do(func() {
		m := &memoryManager{percent: 100}
		if l := debug.SetMemoryLimit(-1); l != math.MaxInt64 {
			m.limit, m.limited = l, l
		}
		m.quiet = time.AfterFunc(quietAfter, m.rest)
		m.collected()
		m.watch()
	})
}

// watch calls collected after each collection.
func (m *memoryManager) watch() {
	type token struct{ _ [16]byte }
	runtime.SetFinalizer(new(token), func(*token) {
		m.collected()
		m.watch()
	})
}

func heapMetric(name string) uint64 {
	s := []metrics.Sample{{Name: name}}
	metrics.Read(s)
	if s[0].Value.Kind() != metrics.KindUint64 {
		return 0
	}
	return s[0].Value.Uint64()
}

// collected sets how far the heap grows to the next collection.
func (m *memoryManager) collected() {
	live := heapMetric("/gc/heap/live:bytes")
	p := gcPercent(live)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.limit > 0 {
		other := heapMetric("/memory/classes/total:bytes")
		for _, name := range []string{"/memory/classes/heap/released:bytes", "/memory/classes/heap/objects:bytes", "/memory/classes/heap/free:bytes"} {
			other -= min(other, heapMetric(name))
		}
		if l := memoryLimit(m.limit, live, other); l != m.limited && (l == m.limit || max(l-m.limited, m.limited-l) > 16<<20) {
			debug.SetMemoryLimit(l)
			m.limited = l
		}
	}
	if d := p - m.percent; d > 10 || d < -10 {
		debug.SetGCPercent(p)
		m.percent = p
	}
	if !m.trimming {
		m.quiet.Reset(quietAfter)
	}
}

// rest runs when nothing was collected for a while.
func (m *memoryManager) rest() {
	n := heapMetric("/gc/heap/allocs:bytes")
	m.mu.Lock()
	if n-m.allocated < trimMin {
		m.mu.Unlock()
		return // (the next collection sets the timer again)
	}
	if d := trimEvery - time.Since(m.trimmed); d > 0 {
		m.quiet.Reset(d)
		m.mu.Unlock()
		return
	}
	m.trimming = true
	m.trimmed, m.allocated = time.Now(), n
	m.mu.Unlock()
	debug.FreeOSMemory()
	m.mu.Lock()
	m.trimming = false
	m.mu.Unlock()
}
