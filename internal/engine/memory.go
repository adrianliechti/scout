package engine

import (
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
)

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
	p := gcPercent(heapMetric("/gc/heap/live:bytes"))
	m.mu.Lock()
	defer m.mu.Unlock()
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
