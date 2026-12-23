//go:build (amd64 || arm64) && (linux || darwin || windows)

package wasm

import (
	"errors"
	"testing"
)

func init() {
	compileAll = func(m *Module) error {
		if m.nc == nil {
			return nil
		}
		for i := range m.code {
			if _, err := m.compileNow(i); err != nil {
				return err
			}
		}
		return nil
	}
}

// pageModule makes a module with a memory of a page and functions of types
// (i32, i32) -> i32, exported as "a", "b" and so on; a body begins with its
// locals.
func pageModule(bodies ...[]byte) []byte {
	var mod []byte
	section := func(id byte, b ...byte) {
		mod = append(mod, id)
		mod = append(mod, leb(uint32(len(b)))...)
		mod = append(mod, b...)
	}
	mod = append(mod, 0, 'a', 's', 'm', 1, 0, 0, 0)
	section(1, 1, 0x60, 2, 0x7f, 0x7f, 1, 0x7f)
	n := byte(len(bodies))
	section(3, append([]byte{n}, make([]byte, n)...)...)
	section(5, 1, 0, 1)
	exports := []byte{n + 1, 3, 'm', 'e', 'm', 2, 0}
	code := []byte{n}
	for i, b := range bodies {
		exports = append(exports, 1, 'a'+byte(i), 0, byte(i))
		code = append(append(code, leb(uint32(len(b)))...), b...)
	}
	section(7, exports...)
	section(10, code...)
	return mod
}

// TestNativeChecks accesses the memory at its end and beyond, where compiled
// code knows of some of the accesses before.
func TestNativeChecks(t *testing.T) {
	m, err := Compile(pageModule(
		// a(p, n): the sum of the words from p on while p < n
		[]byte{1, 1, 0x7f,
			0x20, 0, 0x28, 2, 0, 0x1a, // drop(load p)
			0x03, 0x40, // loop
			0x20, 2, 0x20, 0, 0x28, 2, 0, 0x6a, 0x21, 2, // s += load p
			0x20, 0, 0x41, 4, 0x6a, 0x22, 0, 0x20, 1, 0x49, 0x0d, 0, // br_if (p += 4) < n
			0x0b, 0x20, 2, 0x0b},
		// b: load 65532
		[]byte{0, 0x41, 0xfc, 0xff, 3, 0x28, 2, 0, 0x0b},
		// c: load 65530 + 4
		[]byte{0, 0x41, 0xfa, 0xff, 3, 0x28, 2, 4, 0x0b},
		// d(p, n): load p or load p+8, and load p+4
		[]byte{0, 0x20, 1, 0x04, 0x40, 0x20, 0, 0x28, 2, 8, 0x1a, 0x05, 0x20, 0, 0x28, 2, 0, 0x1a, 0x0b,
			0x20, 0, 0x28, 2, 4, 0x0b},
		// e(p, n): load p, load p+4 as another local plus 4
		[]byte{1, 1, 0x7f, 0x20, 0, 0x28, 2, 0, 0x1a, 0x20, 0, 0x41, 4, 0x6a, 0x22, 2, 0x28, 2, 0, 0x0b},
	))
	if err != nil {
		t.Fatal(err)
	}
	in, err := m.Instantiate(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	mem := in.Export("mem").(*Memory)
	th := NewThread()
	check := func(f string, x, y uint64, ok bool) {
		t.Helper()
		_, err := th.Call(in.Export(f).(*Func), x, y)
		var tr *Trap
		if ok != (err == nil) || !ok && (!errors.As(err, &tr) || tr.Code != TrapMemoryOutOfBounds) {
			t.Errorf("%s(%d, %d): %v", f, x, y, err)
		}
	}
	for size := uint64(65536); size <= 2*65536; size += 65536 {
		check("a", size-256, size, true)
		check("a", size-256, size+4, false)
		check("a", size-3, 0, false)
		check("b", 0, 0, true)
		check("c", 0, 0, size > 65536)
		check("d", size-8, 0, true)
		check("d", size-7, 0, false)
		check("d", size-12, 1, true)
		check("d", size-8, 1, false)
		check("e", size-8, 0, true)
		check("e", size-7, 0, false)
		check("e", 0xfffffffc, 0, false)
		if size == 65536 {
			if _, ok := mem.Grow(1); !ok {
				t.Fatal("the memory does not grow")
			}
		}
	}
}
