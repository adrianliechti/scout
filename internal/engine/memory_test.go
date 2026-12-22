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
