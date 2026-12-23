//go:build (amd64 || arm64) && (linux || darwin || windows)

package wasm

import (
	"bytes"
	"errors"
	"math/rand/v2"
	"testing"
)

// moveModule has the functions copy and fill (memory.copy and fill), and
// for the arrays of i8, i16, i32, i64 and v128 one that makes an array and
// one that copies between two: new0, copy0 and so on.
func moveModule() []byte {
	elems := []byte{0x78, 0x77, 0x7f, 0x7e, 0x7b}
	n := byte(len(elems))
	types := []byte{1 + 3*n, 0x60, 3, 0x7f, 0x7f, 0x7f, 0}
	funcs := []byte{2 + 2*n, 0, 0}
	exports := []byte{2 + 2*n + 1, 3, 'm', 'e', 'm', 2, 0, 4, 'c', 'o', 'p', 'y', 0, 0, 4, 'f', 'i', 'l', 'l', 0, 1}
	code := []byte{2 + 2*n,
		12, 0, 0x20, 0, 0x20, 1, 0x20, 2, 0xfc, 10, 0, 0, 0x0b,
		11, 0, 0x20, 0, 0x20, 1, 0x20, 2, 0xfc, 11, 0, 0x0b}
	for i, e := range elems {
		i := byte(i)
		a := 1 + 3*i
		types = append(types, 0x5e, e, 1,
			0x60, 1, 0x7f, 1, 0x63, a,
			0x60, 5, 0x63, a, 0x7f, 0x63, a, 0x7f, 0x7f, 0)
		funcs = append(funcs, a+1, a+2)
		exports = append(exports, 4, 'n', 'e', 'w', '0'+i, 0, 2+2*i, 5, 'c', 'o', 'p', 'y', '0'+i, 0, 3+2*i)
		code = append(code, 7, 0, 0x20, 0, 0xfb, 7, a, 0x0b,
			16, 0, 0x20, 0, 0x20, 1, 0x20, 2, 0x20, 3, 0x20, 4, 0xfb, 17, a, a, 0x0b)
	}
	mod := []byte{0, 'a', 's', 'm', 1, 0, 0, 0}
	for _, s := range []struct {
		id byte
		b  []byte
	}{{1, types}, {3, funcs}, {5, []byte{1, 0, 1}}, {7, exports}, {10, code}} {
		mod = append(append(append(mod, s.id), leb(uint32(len(s.b)))...), s.b...)
	}
	return mod
}

// TestNativeMove copies and sets bytes of all numbers that the routines for
// it make a difference of, with overlaps and at the end.
func TestNativeMove(t *testing.T) {
	m, err := Compile(moveModule())
	if err != nil {
		t.Fatal(err)
	}
	in, err := m.Instantiate(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	th := NewThread()
	call := func(f string, args ...uint64) (uint64, error) {
		r, err := th.Call(in.Export(f).(*Func), args...)
		if len(r) == 0 {
			return 0, err
		}
		return r[0], err
	}
	mem := in.Export("mem").(*Memory).Bytes()
	rnd := rand.New(rand.NewPCG(1, 2))
	for i := range mem {
		mem[i] = byte(rnd.Uint32())
	}
	want := bytes.Clone(mem)
	sizes := []int{2047, 2048, 2049, 2100, 5000, 20000}
	for n := range 140 {
		sizes = append(sizes, n)
	}
	for _, n := range sizes {
		for _, d := range []int{0, 1, 3, 8, 15, 16, 17, 31, 32, 33, 47, 63, 64, 65, n - 1, n, n + 1, 5000} {
			for _, back := range []bool{false, true} {
				from := 9000
				to := from + d
				if back {
					to = from - d
				}
				if d < 0 || to < 0 || to+n > len(mem) {
					continue
				}
				copy(want[to:to+n], want[from:from+n])
				if _, err := call("copy", uint64(to), uint64(from), uint64(n)); err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(mem, want) {
					t.Fatalf("copy of %d bytes from %d to %d", n, from, to)
				}
			}
		}
		at := rnd.IntN(len(mem) - n)
		for i := range n {
			want[at+i] = byte(n)
		}
		if _, err := call("fill", uint64(at), uint64(n|0xabcd00), uint64(n)); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(mem, want) {
			t.Fatalf("fill of %d bytes", n)
		}
		for i := at; i < at+n; i++ {
			mem[i] = byte(rnd.Uint32())
			want[i] = mem[i]
		}
	}
	size := uint64(len(mem))
	traps := func(code TrapCode, f string, args ...uint64) {
		t.Helper()
		var tr *Trap
		if _, err := call(f, args...); !errors.As(err, &tr) || tr.Code != code {
			t.Errorf("%s%v: %v", f, args, err)
		}
	}
	for _, a := range [][3]uint64{{size, 0, 0}, {0, size, 0}, {size - 5, 0, 5}, {0, size - 5, 5}} {
		if _, err := call("copy", a[0], a[1], a[2]); err != nil {
			t.Errorf("copy%v: %v", a, err)
		}
	}
	for _, a := range [][3]uint64{{size + 1, 0, 0}, {0, size + 1, 0}, {size - 5, 0, 6}, {0, size - 5, 6}, {0, 1, 0xffffffff}, {0xffffffff, 0, 1}} {
		traps(TrapMemoryOutOfBounds, "copy", a[0], a[1], a[2])
		if a[1] != size+1 && a[1] != size-5 {
			traps(TrapMemoryOutOfBounds, "fill", a[0], a[1], a[2])
		}
	}
	for i, size := range []uint64{1, 2, 4, 8, 16} {
		f, s := "copy"+string(rune('0'+i)), "new"+string(rune('0'+i))
		const length = 100
		var refs [2]uint64
		var bufs [2][]byte
		for j := range refs {
			if refs[j], err = call(s, length); err != nil {
				t.Fatal(err)
			}
			bufs[j] = memBytes(refs[j]+arrayData, length*size)
			for k := range bufs[j] {
				bufs[j][k] = byte(rnd.Uint32())
			}
		}
		for range 2000 {
			a, b := rnd.IntN(2), rnd.IntN(2)
			n := rnd.Uint64N(length + 1)
			x, y := rnd.Uint64N(length-n+1), rnd.Uint64N(length-n+1)
			want := bytes.Clone(bufs[a])
			copy(want[x*size:], bufs[b][y*size:(y+n)*size])
			if _, err := call(f, refs[a], x, refs[b], y, n); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(bufs[a], want) {
				t.Fatalf("%s of %d elements from %d to %d", f, n, y, x)
			}
		}
		traps(TrapArrayOutOfBounds, f, refs[0], 1, refs[1], 0, length)
		traps(TrapArrayOutOfBounds, f, refs[0], 0, refs[1], 1, length)
		traps(TrapArrayOutOfBounds, f, refs[0], 0, refs[1], 0xffffffff, 1)
		traps(TrapNullReference, f, 0, 0, refs[1], 0, 0)
		traps(TrapNullReference, f, refs[0], 0, 0, 0, 0)
	}
}
