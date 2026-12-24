//go:build (amd64 || arm64) && (linux || darwin || windows)

package codemem

import (
	"runtime"
	"sync"
	"unsafe"

	"github.com/adrianliechti/scout/internal/host"
)

const arenaSize = 1 << 20

var arenas struct {
	sync.Mutex
	cur    *arena
	failed bool
}

// Alloc makes code runnable and returns where it is (0: it could not).
func Alloc(code []byte) (uintptr, Code) {
	m := &arenas
	m.Lock()
	defer m.Unlock()
	if m.failed {
		return 0, Code{}
	}
	n := (len(code) + 63) &^ 63
	if m.cur == nil || m.cur.used+n > len(m.cur.mem) {
		mem, err := host.MapCode(max(arenaSize, (n+1<<16-1)&^(1<<16-1)))
		if err != nil {
			m.failed = true // a policy forbids it: all is interpreted
			return 0, Code{}
		}
		old := m.cur
		m.cur = &arena{mem: mem}
		if old != nil && old.live == 0 {
			host.UnmapCode(old.mem)
		}
	}
	c := m.cur
	at := c.mem[c.used : c.used+len(code)]
	c.used += n
	c.live += n
	host.BeginWrite()
	copy(at, code)
	host.EndWrite(unsafe.Pointer(&at[0]), len(code))
	return uintptr(unsafe.Pointer(&at[0])), Code{c, n}
}

// Free gives back code that nothing runs any more.
func (c Code) Free() {
	m := &arenas
	m.Lock()
	defer m.Unlock()
	a := c.arena
	a.live -= c.size
	if a.live > 0 {
		return
	}
	if a == m.cur {
		a.used = 0
	} else {
		host.UnmapCode(a.mem)
	}
}

// FreeWith frees the code when of is garbage.
func FreeWith[T any](of *T, c Code) { runtime.AddCleanup(of, Code.Free, c) }
