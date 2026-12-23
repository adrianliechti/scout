package wasm

import (
	"runtime"
	"testing"
	"weak"
)

// heapBytes is
//
//	(module
//	  (type $node (struct (field $next (mut (ref null $node))) (field $x (mut externref)) (field $n i32)))
//	  (type $bytes (array (mut i8)))
//	  (global $list (mut (ref null $node)) (ref.null $node))
//	  (func (export "push") (param $x externref) (param $n i32)
//	    (global.set $list (struct.new $node (global.get $list) (local.get $x) (local.get $n))))
//	  (func (export "pop") (result externref)
//	    (local $l (ref $node))
//	    (local.set $l (ref.as_non_null (global.get $list)))
//	    (global.set $list (struct.get $node $next (local.get $l)))
//	    (struct.get $node $x (local.get $l)))
//	  (func (export "sum") (result i32)
//	    (local $l (ref null $node)) (local $s i32)
//	    (local.set $l (global.get $list))
//	    (block $end (loop $on
//	      (br_if $end (ref.is_null (local.get $l)))
//	      (local.set $s (i32.add (local.get $s) (struct.get $node $n (local.get $l))))
//	      (local.set $l (struct.get $node $next (local.get $l)))
//	      (br $on)))
//	    (local.get $s))
//	  (func (export "churn") (param $times i32) (param $len i32) (result i32)
//	    (local $s i32) (local $a (ref null $bytes))
//	    (loop $on
//	      (local.set $a (array.new $bytes (i32.const 1) (local.get $len)))
//	      (local.set $s (i32.add (local.get $s) (array.get_u $bytes (local.get $a) (i32.sub (local.get $len) (i32.const 1)))))
//	      (br_if $on (local.tee $times (i32.sub (local.get $times) (i32.const 1)))))
//	    (local.get $s))
//	  (func (export "make") (param $n i32) (result (ref null $node))
//	    (struct.new $node (ref.null $node) (ref.null extern) (local.get $n)))
//	  (func (export "link") (param $a (ref null $node)) (param $b (ref null $node))
//	    (struct.set $node $next (local.get $a) (local.get $b)))
//	  (func (export "keep") (param $a (ref null $node)) (global.set $list (local.get $a))))
var heapBytes = []byte{0, 97, 115, 109, 1, 0, 0, 0, 1, 50, 9, 95, 3, 99, 0, 1, 111, 1, 127, 0, 94, 120, 1, 96, 2, 111, 127, 0, 96, 0, 1, 111, 96, 0, 1, 127, 96, 2, 127, 127, 1, 127, 96, 1, 127, 1, 99, 0, 96, 2, 99, 0, 99, 0, 0, 96, 1, 99, 0, 0, 3, 8, 7, 2, 3, 4, 5, 6, 7, 8, 6, 7, 1, 99, 0, 1, 208, 0, 11, 7, 49, 7, 4, 112, 117, 115, 104, 0, 0, 3, 112, 111, 112, 0, 1, 3, 115, 117, 109, 0, 2, 5, 99, 104, 117, 114, 110, 0, 3, 4, 109, 97, 107, 101, 0, 4, 4, 108, 105, 110, 107, 0, 5, 4, 107, 101, 101, 112, 0, 6, 10, 162, 1, 7, 13, 0, 35, 0, 32, 0, 32, 1, 251, 0, 0, 36, 0, 11, 24, 1, 1, 100, 0, 35, 0, 212, 33, 0, 32, 0, 251, 2, 0, 0, 36, 0, 32, 0, 251, 2, 0, 1, 11, 45, 2, 1, 99, 0, 1, 127, 35, 0, 33, 0, 2, 64, 3, 64, 32, 0, 209, 13, 1, 32, 1, 32, 0, 251, 2, 0, 2, 106, 33, 1, 32, 0, 251, 2, 0, 0, 33, 0, 12, 0, 11, 11, 32, 1, 11, 45, 2, 1, 127, 1, 99, 1, 3, 64, 65, 1, 32, 1, 251, 6, 1, 33, 3, 32, 2, 32, 3, 32, 1, 65, 1, 107, 251, 13, 1, 106, 33, 2, 32, 0, 65, 1, 107, 34, 0, 13, 0, 11, 32, 2, 11, 11, 0, 208, 0, 208, 111, 32, 0, 251, 0, 0, 11, 10, 0, 32, 0, 32, 1, 251, 5, 0, 0, 11, 6, 0, 32, 0, 36, 0, 11, 0, 129, 1, 4, 110, 97, 109, 101, 2, 60, 7, 0, 2, 0, 1, 120, 1, 1, 110, 1, 1, 0, 1, 108, 2, 2, 0, 1, 108, 1, 1, 115, 3, 4, 0, 5, 116, 105, 109, 101, 115, 1, 3, 108, 101, 110, 2, 1, 115, 3, 1, 97, 4, 1, 0, 1, 110, 5, 2, 0, 1, 97, 1, 1, 98, 6, 1, 0, 1, 97, 3, 18, 2, 2, 2, 0, 3, 101, 110, 100, 1, 2, 111, 110, 3, 1, 0, 2, 111, 110, 4, 14, 2, 0, 4, 110, 111, 100, 101, 1, 5, 98, 121, 116, 101, 115, 7, 7, 1, 0, 4, 108, 105, 115, 116, 10, 15, 1, 0, 3, 0, 4, 110, 101, 120, 116, 1, 1, 120, 2, 1, 110}

type heapEnv struct {
	*testing.T
	in *Instance
	th *Thread
}

func newHeapEnv(t *testing.T) *heapEnv {
	t.Helper()
	m, err := Compile(heapBytes)
	if err != nil {
		t.Fatal(err)
	}
	th := NewThread()
	th.heap.least, th.heap.threshold = 1<<16, 1<<16 // collect often
	in, err := m.Instantiate(nil, th)
	if err != nil {
		t.Fatal(err)
	}
	return &heapEnv{t, in, th}
}

func (e *heapEnv) call(name string, args ...uint64) uint64 {
	e.Helper()
	r, err := e.th.Call(e.in.Export(name).(*Func), args...)
	if err != nil {
		e.Fatalf("%s: %v", name, err)
	}
	return append(r, 0)[0]
}

// TestHeap keeps a list in a global while code makes garbage of all sizes:
// the list and the values that it has stay, the heap does not grow, and
// values are let go of when it is gone.
func TestHeap(t *testing.T) {
	e := newHeapEnv(t)
	h := e.th.heap
	x := NewExterns[int](h)
	const n = 5000
	for i := range n {
		e.call("push", x.Ref(i), uint64(i))
		if i%100 == 0 {
			e.call("churn", 50, uint64(1+i))
		}
	}
	for _, size := range []uint64{1, 100, 5000, 9000, 40000, 5 << 20} {
		if got := e.call("churn", 100, size); got != 100 {
			t.Errorf("churn of %d bytes: %d", size, got)
		}
	}
	if h.Collections() < 100 {
		t.Errorf("%d collections", h.Collections())
	}
	if m := h.Mapped(); m > 64<<20 {
		t.Errorf("the heap has %d MiB", m>>20)
	}
	if got := e.call("sum"); got != n*(n-1)/2 {
		t.Errorf("sum = %d", got)
	}
	for i := n - 1; i >= 0; i-- {
		if v, ok := x.Value(e.call("pop")); !ok || v != i {
			t.Fatalf("value %d is %d, %v", i, v, ok)
		}
	}
	h.Collect()
	h.Collect()
	if x.Len() != 0 || h.Live() != 0 {
		t.Errorf("%d values and %d bytes are left", x.Len(), h.Live())
	}
	if m := h.Mapped(); m > 40<<20 {
		t.Errorf("the empty heap has %d MiB", m>>20)
	}
}

type heapObject struct {
	ref    uint64
	others []*heapObject
}

// TestHeapObjects follows the lives of the embedder's objects of structs.
func TestHeapObjects(t *testing.T) {
	e := newHeapEnv(t)
	h := e.th.heap
	x := NewObjects(h, func(o *heapObject, others []*heapObject) { o.others = others })
	object := func(ref uint64, observe bool) *heapObject {
		o := x.Get(ref)
		if o == nil {
			o = &heapObject{ref: ref}
			x.Add(ref, o)
		}
		if observe {
			x.Observe(ref)
		}
		return o
	}
	collect := func() {
		for range 3 {
			h.Collect()
			runtime.GC()
		}
		h.Collect()
	}
	size := func(want uint64) {
		t.Helper()
		if h.Live() != want*24 {
			t.Errorf("%d bytes live, want %d structs", h.Live(), want)
		}
	}

	// a struct lives as long as its object
	a := object(e.call("make", 1), false)
	collect()
	size(1)
	if x.Get(a.ref) != a {
		t.Error("the object is another one")
	}
	runtime.KeepAlive(a)
	a = nil
	collect()
	size(0)

	// an object that is observed as long as its struct
	a = object(e.call("make", 2), true)
	wa, ref := weak.Make(a), a.ref
	e.call("keep", ref)
	a = nil
	collect()
	size(1)
	if wa.Value() == nil || x.Get(ref) != wa.Value() {
		t.Error("the object of a struct that code has is gone")
	}
	e.call("keep", 0)
	collect()
	size(0)
	if wa.Value() != nil {
		t.Error("the object of a struct that is gone stays")
	}

	// two that refer to each other, of which the embedder has one
	a, b := object(e.call("make", 3), true), object(e.call("make", 4), true)
	e.call("link", a.ref, b.ref)
	e.call("link", b.ref, a.ref)
	wa, wb := weak.Make(a), weak.Make(b)
	b = nil
	collect()
	size(2)
	if wb.Value() == nil {
		t.Error("the object that a struct of an object refers to is gone")
	}
	runtime.KeepAlive(a)
	a = nil
	collect()
	size(0)
	if wa.Value() != nil || wb.Value() != nil || x.Len() != 0 {
		t.Error("objects that refer to each other stay")
	}
}
