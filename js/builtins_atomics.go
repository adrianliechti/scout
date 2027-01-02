// The Atomics object (ECMA-262 §25.4).
//
// Shared buffers may be accessed by several runtimes on different
// goroutines (workers), so operations on them use sync/atomic for 32- and
// 64-bit elements and a process-wide lock for 8- and 16-bit ones.
// Operations on non-shared buffers need no synchronization. Atomics.wait
// blocks only in runtimes allowed to (SetCanBlock, for workers); on a
// browser main thread it throws, as in browsers.

package js

import (
	"encoding/binary"
	"math"
	"math/big"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

// smallAtomicsMu serializes 8- and 16-bit atomic operations on shared
// memory (sync/atomic has no sub-word operations).
var smallAtomicsMu sync.Mutex

// SetCanBlock sets the agent's [[CanBlock]]: whether Atomics.wait may
// block (true for worker runtimes). The default is false, and Atomics.wait
// then throws a TypeError.
func (r *Runtime) SetCanBlock(b bool) { r.canBlock = b }

type atomicsOp int

const (
	atomicsAdd atomicsOp = iota
	atomicsAnd
	atomicsExchange
	atomicsOr
	atomicsSub
	atomicsXor
)

func (op atomicsOp) apply(old, v uint64) uint64 {
	switch op {
	case atomicsAdd:
		return old + v
	case atomicsAnd:
		return old & v
	case atomicsOr:
		return old | v
	case atomicsSub:
		return old - v
	case atomicsXor:
		return old ^ v
	}
	return v // exchange
}

// validateIntegerTA implements §25.4.3.1 ValidateIntegerTypedArray.
func (r *Runtime) validateIntegerTA(v Value, waitable bool) *typedArray {
	var ta *typedArray
	if v.IsObject() {
		ta, _ = v.obj().internal().(*typedArray)
	}
	if ta == nil {
		panic(r.newTypeError("%s is not an integer typed array.", r.noSideEffectsToString(v)))
	}
	if ta.isOutOfBounds(r) {
		panic(r.newTypeError("TypedArray is detached or out of bounds"))
	}
	switch ta.kind {
	case taInt32, taBigInt64:
	case taInt8, taUint8, taInt16, taUint16, taUint32, taBigUint64:
		if !waitable {
			break
		}
		fallthrough
	default:
		if waitable {
			panic(r.newTypeError("Atomics.wait/notify requires an Int32Array or BigInt64Array"))
		}
		panic(r.newTypeError("%s is not an integer typed array.", r.noSideEffectsToString(v)))
	}
	return ta
}

// validateAtomicAccess implements §25.4.3.2 ValidateAtomicAccess and
// returns the element index.
func (r *Runtime) validateAtomicAccess(ta *typedArray, idx Value) int {
	n := ta.length(r) // read before the index is converted
	i := r.toIndex(idx)
	if i >= int64(n) {
		panic(r.newRangeError("Atomics access index out of range"))
	}
	return int(i)
}

// atomicsOperand converts an operand: ToBigInt for BigInt arrays (as 64
// raw bits), else ToIntegerOrInfinity (returned too, for Atomics.store).
func (r *Runtime) atomicsOperand(ta *typedArray, v Value) (uint64, Value) {
	if ta.kind.isBigInt() {
		b := r.toBigInt(v)
		m := new(big.Int).And(b, new(big.Int).SetUint64(math.MaxUint64))
		return m.Uint64(), bigVal(b)
	}
	n := r.toIntegerOrInfinity(v)
	return uint64(toUint32f(n)), Number(n + 0) // +0 normalizes -0
}

// atomicsRevalidate re-checks the buffer after operand conversion (which
// may run user code that detaches or shrinks it).
func (r *Runtime) atomicsRevalidate(ta *typedArray, i int) {
	if ta.isOutOfBounds(r) {
		panic(r.newTypeError("TypedArray is detached or out of bounds"))
	}
	if i >= ta.length(r) {
		panic(r.newRangeError("Atomics access index out of range"))
	}
}

// atomicsValue converts raw element bits to a value.
func atomicsValue(kind taKind, bits uint64) Value {
	switch kind {
	case taInt8:
		return Number(float64(int8(bits)))
	case taUint8:
		return Number(float64(uint8(bits)))
	case taInt16:
		return Number(float64(int16(bits)))
	case taUint16:
		return Number(float64(uint16(bits)))
	case taInt32:
		return Number(float64(int32(bits)))
	case taUint32:
		return Number(float64(uint32(bits)))
	case taBigInt64:
		return bigVal(big.NewInt(int64(bits)))
	}
	return bigVal(new(big.Int).SetUint64(bits))
}

func elemMask(size int) uint64 {
	if size == 8 {
		return math.MaxUint64
	}
	return 1<<(8*size) - 1
}

// loadRaw and storeRaw access an element little-endian without
// synchronization.
func loadRaw(b []byte, size int) uint64 {
	switch size {
	case 1:
		return uint64(b[0])
	case 2:
		return uint64(binary.LittleEndian.Uint16(b))
	case 4:
		return uint64(binary.LittleEndian.Uint32(b))
	}
	return binary.LittleEndian.Uint64(b)
}

func storeRaw(b []byte, size int, v uint64) {
	switch size {
	case 1:
		b[0] = byte(v)
	case 2:
		binary.LittleEndian.PutUint16(b, uint16(v))
	case 4:
		binary.LittleEndian.PutUint32(b, uint32(v))
	default:
		binary.LittleEndian.PutUint64(b, v)
	}
}

// atomicRMW performs an atomic read-modify-write on element i and returns
// the previous raw bits. With cas set, the new value is v only when the old
// value equals expect.
func (r *Runtime) atomicRMW(ta *typedArray, i int, op atomicsOp, v uint64, cas bool, expect uint64) uint64 {
	ab := ta.ab()
	size := taSizes[ta.kind]
	b := ab.data[ta.offset+i*size : ta.offset+(i+1)*size]
	mask := elemMask(size)
	v &= mask
	expect &= mask
	next := func(old uint64) uint64 {
		if cas {
			if old == expect {
				return v
			}
			return old
		}
		return op.apply(old, v) & mask
	}
	if !ab.shared || size < 4 {
		if ab.shared {
			smallAtomicsMu.Lock()
			defer smallAtomicsMu.Unlock()
		}
		old := loadRaw(b, size)
		storeRaw(b, size, next(old))
		return old
	}
	// little-endian hosts only use sync/atomic directly (the element layout
	// is little-endian); others fall back to the lock
	if !hostLittleEndian {
		smallAtomicsMu.Lock()
		defer smallAtomicsMu.Unlock()
		old := loadRaw(b, size)
		storeRaw(b, size, next(old))
		return old
	}
	p := unsafe.Pointer(&b[0])
	if size == 4 {
		a := (*uint32)(p)
		for {
			old := atomic.LoadUint32(a)
			if atomic.CompareAndSwapUint32(a, old, uint32(next(uint64(old)))) {
				return uint64(old)
			}
		}
	}
	a := (*uint64)(p)
	for {
		old := atomic.LoadUint64(a)
		if atomic.CompareAndSwapUint64(a, old, next(old)) {
			return old
		}
	}
}

// atomicLoad reads element i atomically.
func atomicLoad(ta *typedArray, i int) uint64 {
	ab := ta.ab()
	size := taSizes[ta.kind]
	b := ab.data[ta.offset+i*size : ta.offset+(i+1)*size]
	if !ab.shared {
		return loadRaw(b, size)
	}
	if size < 4 || !hostLittleEndian {
		smallAtomicsMu.Lock()
		defer smallAtomicsMu.Unlock()
		return loadRaw(b, size)
	}
	if size == 4 {
		return uint64(atomic.LoadUint32((*uint32)(unsafe.Pointer(&b[0]))))
	}
	return atomic.LoadUint64((*uint64)(unsafe.Pointer(&b[0])))
}

var hostLittleEndian = func() bool {
	x := uint16(1)
	return *(*byte)(unsafe.Pointer(&x)) == 1
}()

// ---------------------------------------------------------------------------
// wait / notify

type waitKey struct {
	data unsafe.Pointer // first byte of the shared block
	off  int            // byte offset of the element
}

// waiter is a blocked Atomics.wait (ch) or a pending Atomics.waitAsync
// (settle, which posts to the waiting runtime).
type waiter struct {
	ch     chan struct{}
	stop   chan struct{} // of ch: Runtime.Interrupt sends to it
	settle func(outcome string)
	timer  *time.Timer
}

// wake resolves the waiter; called with waiters locked.
func (w *waiter) wake() {
	if w.settle != nil {
		if w.timer != nil {
			w.timer.Stop()
		}
		w.settle("ok")
		return
	}
	close(w.ch)
}

var waiters struct {
	sync.Mutex
	m map[waitKey][]*waiter
}

func waitKeyOf(ta *typedArray, i int) waitKey {
	ab := ta.ab()
	var p unsafe.Pointer
	if cap(ab.data) > 0 {
		p = unsafe.Pointer(unsafe.SliceData(ab.data))
	}
	return waitKey{p, ta.offset + i*taSizes[ta.kind]}
}

// atomicsWaitAsync implements DoWait in async mode (Atomics.waitAsync):
// the result is {async, value}, value a string or a promise settled by
// Atomics.notify or the timeout.
func (r *Runtime) atomicsWaitAsync(args []Value) Value {
	ta := r.validateIntegerTA(arg(args, 0), true)
	if !ta.ab().shared {
		panic(r.newTypeError("Atomics.waitAsync requires a shared typed array"))
	}
	i := r.validateAtomicAccess(ta, arg(args, 1))
	expect, _ := r.atomicsOperand(ta, arg(args, 2))
	if ta.kind == taInt32 {
		expect = uint64(uint32(expect))
	}
	timeout := math.Inf(1)
	if t := arg(args, 3); !t.IsUndefined() {
		timeout = r.toNumber(t)
		if math.IsNaN(timeout) {
			timeout = math.Inf(1)
		} else if timeout < 0 {
			timeout = 0
		}
	}
	result := func(async bool, v Value) Value {
		o := r.NewObject()
		r.createDataPropertyOrThrow(o, r.atoms.internGo("async"), Bool(async))
		r.createDataPropertyOrThrow(o, r.atoms.internGo("value"), v)
		return objVal(o)
	}
	key := waitKeyOf(ta, i)
	waiters.Lock()
	defer waiters.Unlock()
	if atomicLoad(ta, i) != expect {
		return result(false, StringValue("not-equal"))
	}
	if timeout == 0 {
		return result(false, StringValue("timed-out"))
	}
	limit := waitLimit(timeout)
	cap := r.newNativeCapability()
	re := r.realm
	w := &waiter{}
	w.settle = func(outcome string) {
		r.post(re, func() { cap.doResolve(r, StringValue(outcome)) })
	}
	if waiters.m == nil {
		waiters.m = map[waitKey][]*waiter{}
	}
	waiters.m[key] = append(waiters.m[key], w)
	if limit >= 0 {
		w.timer = time.AfterFunc(limit, func() {
			waiters.Lock()
			defer waiters.Unlock()
			if removeWaiter(key, w) {
				w.settle("timed-out")
			}
		})
	}
	return result(true, cap.promise)
}

// atomicsWait implements §25.4.3.14 DoWait (synchronous mode).
func (r *Runtime) atomicsWait(args []Value) Value {
	ta := r.validateIntegerTA(arg(args, 0), true)
	if !ta.ab().shared {
		panic(r.newTypeError("Atomics.wait requires a shared typed array"))
	}
	i := r.validateAtomicAccess(ta, arg(args, 1))
	expect, _ := r.atomicsOperand(ta, arg(args, 2))
	if ta.kind == taInt32 {
		expect = uint64(uint32(expect))
	}
	timeout := math.Inf(1)
	if t := arg(args, 3); !t.IsUndefined() {
		timeout = r.toNumber(t)
		if math.IsNaN(timeout) {
			timeout = math.Inf(1)
		} else if timeout < 0 {
			timeout = 0
		}
	}
	if !r.canBlock {
		panic(r.newTypeError("Atomics.wait cannot be called in this context"))
	}
	switch r.block(waitKeyOf(ta, i), func() bool { return atomicLoad(ta, i) == expect }, waitLimit(timeout)) {
	case waitDiffers:
		return StringValue("not-equal")
	case waitTimedOut:
		return StringValue("timed-out")
	case waitStopped:
		r.checkInterrupt()
	}
	return StringValue("ok")
}

// waitLimit is a timeout in milliseconds as a duration, negative for none.
func waitLimit(ms float64) time.Duration {
	if ms >= math.MaxInt64/float64(time.Millisecond) {
		return -1
	}
	return time.Duration(ms * float64(time.Millisecond))
}

const (
	waitWoken = iota
	waitDiffers
	waitTimedOut
	waitStopped // by an interrupt, which is pending
)

// block waits at key, if the value there is the expected one: until a notify,
// for at most limit if that isn't negative.
func (r *Runtime) block(key waitKey, expected func() bool, limit time.Duration) int {
	waiters.Lock()
	if !expected() {
		waiters.Unlock()
		return waitDiffers
	}
	w := &waiter{ch: make(chan struct{}), stop: make(chan struct{}, 1)}
	if waiters.m == nil {
		waiters.m = map[waitKey][]*waiter{}
	}
	waiters.m[key] = append(waiters.m[key], w)
	waiters.Unlock()

	r.blocked.Store(w)
	defer r.blocked.Store(nil)
	var timeout <-chan time.Time
	if limit >= 0 {
		timer := time.NewTimer(limit)
		defer timer.Stop()
		timeout = timer.C
	}
	for {
		how := waitTimedOut
		if r.interrupted.Load() {
			how = waitStopped
		} else {
			select {
			case <-w.ch:
				return waitWoken
			case <-w.stop:
				continue
			case <-timeout:
			}
		}
		waiters.Lock()
		removed := removeWaiter(key, w)
		waiters.Unlock()
		if !removed { // notified at the same time
			return waitWoken
		}
		return how
	}
}

// A SharedWaiter has the code of another language that runs on shared memory
// wait and notify together with Atomics.wait and Atomics.notify
// (wasm.Waiter). It waits for its runtime, whose Interrupt ends that.
type SharedWaiter struct{ r *Runtime }

// SharedWaiter returns the waiter of the runtime.
func (r *Runtime) SharedWaiter() SharedWaiter { return SharedWaiter{r} }

// Wait blocks while the value of size (4 or 8) bytes at offset of mem is
// expected, for at most timeout (forever if it is negative). It returns 0 when
// notified, 1 if the value was another and 2 when the time ran out.
func (s SharedWaiter) Wait(mem []byte, offset uint64, size int, expected uint64, timeout time.Duration) (int, error) {
	p := unsafe.Pointer(&mem[offset])
	how := s.r.block(waitKey{unsafe.Pointer(unsafe.SliceData(mem)), int(offset)}, func() bool {
		var b [8]byte
		if size == 4 {
			binary.NativeEndian.PutUint32(b[:], atomic.LoadUint32((*uint32)(p)))
		} else {
			binary.NativeEndian.PutUint64(b[:], atomic.LoadUint64((*uint64)(p)))
		}
		return binary.LittleEndian.Uint64(b[:]) == expected
	}, timeout)
	if how == waitStopped {
		if err := s.r.CheckInterrupt(); err != nil {
			return 0, err
		}
		how = waitWoken
	}
	return how, nil
}

// Notify wakes at most count waiters at offset of mem, and returns how many it
// woke.
func (SharedWaiter) Notify(mem []byte, offset uint64, count uint32) uint32 {
	return uint32(notify(waitKey{unsafe.Pointer(unsafe.SliceData(mem)), int(offset)}, float64(count)))
}

func removeWaiter(key waitKey, w *waiter) bool {
	ws := waiters.m[key]
	for j, x := range ws {
		if x == w {
			ws = append(ws[:j], ws[j+1:]...)
			if len(ws) == 0 {
				delete(waiters.m, key)
			} else {
				waiters.m[key] = ws
			}
			return true
		}
	}
	return false
}

// atomicsNotify implements §25.4.15 Atomics.notify.
func (r *Runtime) atomicsNotify(args []Value) Value {
	ta := r.validateIntegerTA(arg(args, 0), true)
	i := r.validateAtomicAccess(ta, arg(args, 1))
	count := math.Inf(1)
	if c := arg(args, 2); !c.IsUndefined() {
		count = math.Max(r.toIntegerOrInfinity(c), 0)
	}
	if !ta.ab().shared {
		return Int(0)
	}
	return Int(int64(notify(waitKeyOf(ta, i), count)))
}

// notify wakes at most count waiters at key, the oldest first.
func notify(key waitKey, count float64) int {
	waiters.Lock()
	defer waiters.Unlock()
	ws := waiters.m[key]
	n := 0
	for len(ws) > 0 && float64(n) < count {
		ws[0].wake()
		ws = ws[1:]
		n++
	}
	if len(ws) == 0 {
		delete(waiters.m, key)
	} else {
		waiters.m[key] = ws
	}
	return n
}

// ---------------------------------------------------------------------------

func (r *Runtime) initAtomics() {
	at := r.newObjectProto(r.objectProto, classObject)
	r.defineGlobalBuiltin(r.atoms.internGo("Atomics"), objVal(at))
	r.setOwn(at, symToStringTag, StringValue("Atomics"), propConfigurable)
	rmw := func(name string, op atomicsOp) {
		r.defineFunc(at, name, 3, func(r *Runtime, this Value, args []Value) Value {
			ta := r.validateIntegerTA(arg(args, 0), false)
			ta.store.requireWritable(r)
			i := r.validateAtomicAccess(ta, arg(args, 1))
			v, _ := r.atomicsOperand(ta, arg(args, 2))
			r.atomicsRevalidate(ta, i)
			return atomicsValue(ta.kind, r.atomicRMW(ta, i, op, v, false, 0))
		})
	}
	rmw("add", atomicsAdd)
	rmw("and", atomicsAnd)
	r.defineFunc(at, "compareExchange", 4, func(r *Runtime, this Value, args []Value) Value {
		ta := r.validateIntegerTA(arg(args, 0), false)
		ta.store.requireWritable(r)
		i := r.validateAtomicAccess(ta, arg(args, 1))
		expect, _ := r.atomicsOperand(ta, arg(args, 2))
		repl, _ := r.atomicsOperand(ta, arg(args, 3))
		r.atomicsRevalidate(ta, i)
		return atomicsValue(ta.kind, r.atomicRMW(ta, i, atomicsExchange, repl, true, expect))
	})
	rmw("exchange", atomicsExchange)
	r.defineFunc(at, "isLockFree", 1, func(r *Runtime, this Value, args []Value) Value {
		switch r.toIntegerOrInfinity(arg(args, 0)) {
		case 4, 8:
			return True
		}
		return False
	})
	r.defineFunc(at, "load", 2, func(r *Runtime, this Value, args []Value) Value {
		ta := r.validateIntegerTA(arg(args, 0), false)
		i := r.validateAtomicAccess(ta, arg(args, 1))
		r.atomicsRevalidate(ta, i)
		return atomicsValue(ta.kind, atomicLoad(ta, i))
	})
	rmw("or", atomicsOr)
	r.defineFunc(at, "store", 3, func(r *Runtime, this Value, args []Value) Value {
		ta := r.validateIntegerTA(arg(args, 0), false)
		ta.store.requireWritable(r)
		i := r.validateAtomicAccess(ta, arg(args, 1))
		v, ret := r.atomicsOperand(ta, arg(args, 2))
		r.atomicsRevalidate(ta, i)
		r.atomicRMW(ta, i, atomicsExchange, v, false, 0)
		return ret
	})
	rmw("sub", atomicsSub)
	r.defineFunc(at, "wait", 4, func(r *Runtime, this Value, args []Value) Value {
		return r.atomicsWait(args)
	})
	r.defineFunc(at, "waitAsync", 4, func(r *Runtime, this Value, args []Value) Value {
		return r.atomicsWaitAsync(args)
	})
	r.defineFunc(at, "notify", 3, func(r *Runtime, this Value, args []Value) Value {
		return r.atomicsNotify(args)
	})
	rmw("xor", atomicsXor)
	r.defineFunc(at, "pause", 0, func(r *Runtime, this Value, args []Value) Value {
		if n := arg(args, 0); !n.IsUndefined() && (!n.IsNumber() || n.num() != math.Trunc(n.num()) || math.IsInf(n.num(), 0)) {
			panic(r.newTypeError("Atomics.pause: argument must be an integral number"))
		}
		return Undefined
	})
}
