package wasm

import (
	"math/bits"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

// The atomic instructions (prefix 0xfe). On a shared memory, which other
// goroutines may use at once, 32- and 64-bit accesses use sync/atomic, and
// 8- and 16-bit ones a compare-and-swap loop on their aligned word.

var littleEndian = func() bool {
	x := uint16(1)
	return *(*byte)(unsafe.Pointer(&x)) == 1
}()

func p32(mem []byte, ea uint64) *uint32 { return (*uint32)(unsafe.Pointer(&mem[ea])) }
func p64(mem []byte, ea uint64) *uint64 { return (*uint64)(unsafe.Pointer(&mem[ea])) }

// The host's words hold the memory's little-endian bytes.
func le32(x uint32) uint32 {
	if littleEndian {
		return x
	}
	return bits.ReverseBytes32(x)
}

func le64(x uint64) uint64 {
	if littleEndian {
		return x
	}
	return bits.ReverseBytes64(x)
}

func atomicLoad(mem []byte, ea uint64, size uint64) uint64 {
	switch size {
	case 8:
		return le64(atomic.LoadUint64(p64(mem, ea)))
	case 4:
		return uint64(le32(atomic.LoadUint32(p32(mem, ea))))
	}
	w := le32(atomic.LoadUint32(p32(mem, ea&^3)))
	return uint64(w>>((ea&3)*8)) & (1<<(size*8) - 1)
}

// atomicRMW applies f to the value at ea and returns the old value.
func atomicRMW(mem []byte, ea uint64, size uint64, f func(old uint64) uint64) uint64 {
	switch size {
	case 8:
		p := p64(mem, ea)
		for {
			o := atomic.LoadUint64(p)
			if atomic.CompareAndSwapUint64(p, o, le64(f(le64(o)))) {
				return le64(o)
			}
		}
	case 4:
		p := p32(mem, ea)
		for {
			o := atomic.LoadUint32(p)
			if atomic.CompareAndSwapUint32(p, o, le32(uint32(f(uint64(le32(o)))))) {
				return uint64(le32(o))
			}
		}
	}
	p := p32(mem, ea&^3)
	shift := (ea & 3) * 8
	mask := uint32(1<<(size*8)-1) << shift
	for {
		o := atomic.LoadUint32(p)
		w := le32(o)
		old := uint64((w & mask) >> shift)
		nw := w&^mask | uint32(f(old))<<shift&mask
		if atomic.CompareAndSwapUint32(p, o, le32(nw)) {
			return old
		}
	}
}

// atomicSizes are the access sizes of the loads, stores and each group of
// read-modify-write instructions, in their order.
var atomicSizes = [7]uint64{4, 8, 1, 2, 1, 2, 4}

// atomicSize is how many bytes instruction sub accesses, 0 for those that
// wait and notify.
func atomicSize(sub uint16) uint64 {
	switch {
	case sub < 0x10:
		return 0
	case sub <= 0x1d:
		return atomicSizes[(sub-0x10)%7]
	}
	return atomicSizes[(sub-0x1e)%7]
}

func (t *Thread) atomic(in *instr, r []uint64, mem []byte, inst *Instance) (TrapCode, error) {
	sub := in.op - opAtomic
	size := atomicSize(sub)
	if size == 0 {
		size = 4
		if sub == 2 {
			size = 8
		}
	}
	ea := uint64(uint32(r[in.b])) + in.imm
	if ea+size > uint64(len(mem)) {
		return TrapMemoryOutOfBounds, nil
	}
	if ea&(size-1) != 0 {
		return TrapUnalignedAtomic, nil
	}
	mask := uint64(1)<<(size*8) - 1
	if size == 8 {
		mask = ^uint64(0)
	}
	switch {
	case sub == 0: // memory.atomic.notify
		n := uint32(r[in.c])
		r[in.a] = uint64(t.waiter().Notify(mem, ea, n))
	case sub == 1 || sub == 2: // memory.atomic.wait32, wait64
		args := r[in.b : in.b+3]
		if inst.mem == nil || inst.mem.all == nil {
			return TrapExpectedSharedMemory, nil
		}
		if !t.CanBlock {
			return TrapWaitNotAllowed, nil
		}
		timeout := time.Duration(int64(args[2]))
		expected := args[1] & mask
		how, err := t.waiter().Wait(mem, ea, int(size), expected, timeout)
		if err != nil {
			return noTrap, err
		}
		r[in.a] = uint64(how)
	case sub <= 0x16: // loads
		r[in.a] = atomicLoad(mem, ea, size)
	case sub <= 0x1d: // stores
		v := r[in.c] & mask
		switch size {
		case 8:
			atomic.StoreUint64(p64(mem, ea), le64(v))
		case 4:
			atomic.StoreUint32(p32(mem, ea), le32(uint32(v)))
		default:
			atomicRMW(mem, ea, size, func(uint64) uint64 { return v })
		}
	case sub <= 0x47: // read-modify-write
		v := r[in.c] & mask
		var f func(uint64) uint64
		switch (sub - 0x1e) / 7 {
		case 0:
			f = func(o uint64) uint64 { return o + v }
		case 1:
			f = func(o uint64) uint64 { return o - v }
		case 2:
			f = func(o uint64) uint64 { return o & v }
		case 3:
			f = func(o uint64) uint64 { return o | v }
		case 4:
			f = func(o uint64) uint64 { return o ^ v }
		default:
			f = func(uint64) uint64 { return v }
		}
		r[in.a] = atomicRMW(mem, ea, size, f) & mask
	default: // cmpxchg
		args := r[in.b : in.b+3]
		expected, repl := args[1]&mask, args[2]&mask
		r[in.a] = atomicRMW(mem, ea, size, func(o uint64) uint64 {
			if o&mask == expected {
				return repl
			}
			return o
		}) & mask
	}
	return noTrap, nil
}

// A Waiter implements memory.atomic.wait and notify on shared memories.
// Wait blocks while the value of size bytes at offset is expected, for at
// most timeout (forever if it is negative): it returns 0 when notified, 1
// if the value was another and 2 when the time ran out. An error, which ends
// the code, is one of what interrupted it. Notify wakes at most count waiters
// at offset, and returns how many it woke.
//
// The threads of a memory must have waiters that know of each other.
type Waiter interface {
	Wait(mem []byte, offset uint64, size int, expected uint64, timeout time.Duration) (int, error)
	Notify(mem []byte, offset uint64, count uint32) uint32
}

var defaultWaiter = &waitList{}

func (t *Thread) waiter() Waiter {
	if t.Waiter != nil {
		return t.Waiter
	}
	return defaultWaiter
}

type waitKey struct {
	base   *byte
	offset uint64
}

type waitList struct {
	mu sync.Mutex
	m  map[waitKey][]chan struct{}
}

func (l *waitList) Wait(mem []byte, offset uint64, size int, expected uint64, timeout time.Duration) (int, error) {
	key := waitKey{unsafe.SliceData(mem), offset}
	l.mu.Lock()
	if atomicLoad(mem, offset, uint64(size)) != expected {
		l.mu.Unlock()
		return 1, nil
	}
	ch := make(chan struct{})
	if l.m == nil {
		l.m = map[waitKey][]chan struct{}{}
	}
	l.m[key] = append(l.m[key], ch)
	l.mu.Unlock()
	if timeout < 0 {
		<-ch
		return 0, nil
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ch:
		return 0, nil
	case <-timer.C:
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	ws := l.m[key]
	for i, w := range ws {
		if w == ch {
			l.m[key] = append(ws[:i:i], ws[i+1:]...)
			if len(l.m[key]) == 0 {
				delete(l.m, key)
			}
			return 2, nil
		}
	}
	return 0, nil // woken as the time ran out
}

func (l *waitList) Notify(mem []byte, offset uint64, count uint32) uint32 {
	key := waitKey{unsafe.SliceData(mem), offset}
	l.mu.Lock()
	defer l.mu.Unlock()
	ws := l.m[key]
	n := uint32(0)
	for len(ws) > 0 && n < count {
		close(ws[0])
		ws = ws[1:]
		n++
	}
	if len(ws) == 0 {
		delete(l.m, key)
	} else {
		l.m[key] = ws
	}
	return n
}
