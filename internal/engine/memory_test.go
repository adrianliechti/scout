package engine

import (
	"runtime"
	"runtime/debug"
	"testing"
	"time"
)

func TestGCPercent(t *testing.T) {
	for _, c := range []struct {
		live uint64
		want int
	}{{0, 200}, {10 << 20, 200}, {128 << 20, 200}, {192 << 20, 133}, {256 << 20, 100}, {2 << 30, 100}} {
		if got := gcPercent(c.live); got != c.want {
			t.Errorf("%d MB: %d, want %d", c.live>>20, got, c.want)
		}
	}
}

// A page that does not fit in the memory limit still gets room to allocate
// between collections.
func TestMemoryLimit(t *testing.T) {
	const mb = 1 << 20
	for _, c := range []struct{ limit, live, other, want int64 }{
		{512, 20, 10, 512}, {512, 250, 10, 512}, {512, 420, 20, 650}, {512, 1000, 20, 1520}, {2048, 1000, 20, 2048},
	} {
		if got := memoryLimit(c.limit*mb, uint64(c.live*mb), uint64(c.other*mb)); got != c.want*mb {
			t.Errorf("limit %d MB, %d live: %d, want %d", c.limit, c.live, got/mb, c.want)
		}
	}
	defer debug.SetGCPercent(debug.SetGCPercent(100))
	defer debug.SetMemoryLimit(debug.SetMemoryLimit(64 * mb))
	m := &memoryManager{percent: 100, limit: 64 * mb, limited: 64 * mb}
	m.quiet = time.AfterFunc(time.Hour, func() {})
	defer m.quiet.Stop()
	const size = 100 * mb
	page := make([]byte, size)
	runtime.GC()
	m.collected()
	withPage := debug.SetMemoryLimit(-1)
	if withPage < size+room {
		t.Errorf("limit of %d MB with 100 in use", withPage/mb)
	}
	runtime.KeepAlive(page)
	page = nil
	runtime.GC()
	m.collected()
	// Other tests leave live objects and runtime metadata in this process.
	// Check the decrease attributable to this page, allowing for the
	// manager's 16 MiB threshold for changes to the limit.
	if after := debug.SetMemoryLimit(-1); withPage-after < size-16*mb {
		t.Errorf("limit changed from %d to %d MiB after freeing 100 MiB", withPage/mb, after/mb)
	}
}

// The heap's growth is set after collections, and memory is returned to
// the system when it rests, once.
func TestMemoryManager(t *testing.T) {
	defer debug.SetGCPercent(debug.SetGCPercent(100))
	m := &memoryManager{percent: 100}
	m.quiet = time.AfterFunc(time.Hour, func() {})
	defer m.quiet.Stop()
	m.watch()
	deadline := time.Now().Add(5 * time.Second)
	for {
		runtime.GC()
		m.mu.Lock()
		p := m.percent
		m.mu.Unlock()
		if p == 200 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("percent %d after collections of a small heap", p)
		}
		time.Sleep(time.Millisecond)
	}
	m.rest()
	at := m.trimmed
	if at.IsZero() && heapMetric("/gc/heap/allocs:bytes") >= trimMin {
		t.Error("not trimmed at rest")
	}
	m.rest()
	if m.trimmed != at {
		t.Error("trimmed again at once")
	}
}
