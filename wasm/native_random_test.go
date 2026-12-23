//go:build (amd64 || arm64) && (linux || darwin || windows)

package wasm

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"math/bits"
	"math/rand/v2"
	"testing"
	"time"
)

// TestNativeRandom runs random functions, with more integers than there
// are registers, loops, branches that carry values and calls, compiled
// and interpreted, and compares their results and their memory.
func TestNativeRandom(t *testing.T) {
	n := 300
	if testing.Short() {
		n = 50
	}
	checkRandom(t, n)
}

func checkRandom(t *testing.T, n int) { checkRandomFrom(t, 0, n) }

func checkRandomFrom(t *testing.T, from uint64, n int) {
	for seed := from; seed < from+uint64(n); seed++ {
		mod := randomModule(seed)
		run := func(interp bool) ([]uint64, []byte) {
			saved := Interpret
			Interpret = interp
			defer func() { Interpret = saved }()
			m, err := Compile(mod)
			if err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
			th := NewThread()
			th.heap.least, th.heap.threshold = 1<<10, 1<<10 // collect often
			in, err := m.Instantiate(nil, th)
			if err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
			f := in.Export("main").(*Func)
			if !interp && f.native == 0 {
				t.Fatalf("seed %d: main is not compiled", seed)
			}
			deadline := time.Now().Add(5 * time.Second)
			th.Interrupt = func() error {
				if time.Now().After(deadline) {
					return errors.New("too long")
				}
				return nil
			}
			r, err := th.Call(f, 0x12345678, 0xfffffff0, 7, 0x0123456789abcdef)
			var tr *Trap
			if seed%8 == 7 && errors.As(err, &tr) && (tr.Code == TrapMemoryOutOfBounds || tr.Code == TrapUnalignedAtomic) {
				r, err = []uint64{1<<63 + uint64(tr.Code)}, nil
			}
			if err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
			return r, bytes.Clone(in.Export("mem").(*Memory).Bytes())
		}
		got, gotMem := run(false)
		want, wantMem := run(true)
		if got[0] != want[0] || !bytes.Equal(gotMem, wantMem) {
			t.Errorf("seed %d: compiled %#x, interpreted %#x (memory the same: %v)", seed, got[0], want[0], bytes.Equal(gotMem, wantMem))
		}
	}
}

// A function's locals: 0-2 i32 and 3 i64 parameters, then rI32 i32s,
// rI64 i64s, the loops' counters, rF64 f64s and rF32 f32s. Floats reach
// the results only through saturating truncations, which make any NaN 0:
// a NaN's bits may differ.
const (
	rParams  = 4
	rI32     = 8
	rI64     = 5
	rLoops   = 3
	rCounter = rParams + rI32 + rI64
	rF64     = 4
	rF32     = 3
	rFloats  = rCounter + rLoops
	rLocals  = rFloats + rF64 + rF32
	// main's references: eqrefs, then one (ref null T) for each of the
	// types rBase on, an i32 for an index, and v128s
	rRefs   = rLocals
	rEq     = 5
	rTyped  = rRefs + rEq
	rIndex  = rTyped + rTypes
	rVecs   = rIndex + 1
	rVec    = 5
	rPtr    = rVecs + rVec // i32s, addresses below 4 KiB mostly
	rPtrs   = 3
	rBase   = 2 // (sub (struct (mut i32) (mut i64) (mut i8) (mut i16)))
	rTypes  = 6
	rDerive = 3 // (sub rBase (struct ... (mut f64) (mut f32) (mut (ref null rBase))))
	rBytes  = 4 // (array (mut i8)), and arrays of i64, eqref and f32

	rHelpers = 4
)

// randomTypes is the types from rBase on.
var randomTypes = []byte{
	0x50, 0, 0x5f, 4, 0x7f, 1, 0x7e, 1, 0x78, 1, 0x77, 1,
	0x50, 1, rBase, 0x5f, 7, 0x7f, 1, 0x7e, 1, 0x78, 1, 0x77, 1, 0x7c, 1, 0x7d, 1, 0x63, rBase, 1,
	0x5e, 0x78, 1, 0x5e, 0x7e, 1, 0x5e, 0x6d, 1, 0x5e, 0x7d, 1,
}

// elem puts a value for an element of array type ty on the stack.
func (g *randGen) elem(ty uint32, d int) {
	switch ty {
	case rBytes, rBytes + 1:
		g.expr(ty != rBytes, d)
	case rBytes + 2:
		g.ref(d)
	default:
		g.fexpr(false, d)
	}
}

// object puts a new object of type ty on the stack.
func (g *randGen) object(ty uint32, d int) {
	switch {
	case g.r.IntN(5) == 0: // by default
		if ty >= rBytes {
			g.emit(0x41, byte(g.r.IntN(40)), 0xfb, 7)
		} else {
			g.emit(0xfb, 1)
		}
	case ty < rBytes:
		g.expr(false, d-1)
		g.expr(true, d-1)
		g.expr(false, d-1)
		g.expr(false, d-1)
		if ty == rDerive {
			g.fexpr(true, d-1)
			g.fexpr(false, d-1)
			g.emit(0x20)
			g.uleb(rTyped + uint32(g.r.IntN(2)))
		}
		g.emit(0xfb, 0)
	case g.r.IntN(2) == 0:
		g.elem(ty, d-1)
		n := g.r.IntN(60)
		if g.r.IntN(20) == 0 {
			n = 3000 + g.r.IntN(9000)
		}
		g.emit(0x41)
		g.sleb(int64(n))
		g.emit(0xfb, 6)
	default:
		n := 1 + g.r.IntN(5)
		for range n {
			g.elem(ty, d-1)
		}
		g.emit(0xfb, 8)
		g.uleb(ty)
		g.uleb(uint32(n))
		return
	}
	g.uleb(ty)
}

// ref puts an eqref on the stack.
func (g *randGen) ref(d int) {
	k := g.r.IntN(9)
	if d <= 0 {
		k %= 3
	}
	switch k {
	case 0:
		if g.r.IntN(3) == 0 {
			g.emit(0xd0, 0x6d) // ref.null eq
			return
		}
		fallthrough
	case 1, 2:
		g.emit(0x20)
		if g.r.IntN(3) == 0 {
			g.uleb(rTyped + uint32(g.r.IntN(rTypes)))
		} else {
			g.uleb(rRefs + uint32(g.r.IntN(rEq)))
		}
	case 3:
		g.expr(false, d-1)
		g.emit(0xfb, 28) // ref.i31
	case 4, 5:
		g.object(rBase+uint32(g.r.IntN(rTypes)), d)
	case 6: // select
		g.ref(d - 1)
		g.ref(d - 1)
		g.expr(false, d-1)
		g.emit(0x1c, 1, 0x6d)
	case 7: // an element, null if there is none
		g.element(rBytes+2, d)
	case 8: // one that is not null, or an i31
		g.emit(0x02, 0x6d, 0x02, 0x40)
		g.ref(d - 1)
		g.emit(0xd5, 0)       // br_on_null
		g.emit(0x0c, 1, 0x0b) // br 1, end
		g.emit(0x41, 5, 0xfb, 28, 0x0b)
	}
}

// element puts an element of the array in the local of type ty on the
// stack, or a value if the array has none there.
func (g *randGen) element(ty uint32, d int) {
	bt := map[uint32]byte{rBytes: 0x7f, rBytes + 1: 0x7e, rBytes + 2: 0x6d, rBytes + 3: 0x7d}[ty]
	l := byte(rTyped + ty - rBase)
	g.expr(false, d-1)
	g.emit(0x21, rIndex)
	g.emit(0x02, bt, 0x02, 0x40)
	g.emit(0x20, l, 0xd1, 0x0d, 0)                         // br_if 0 if it is null
	g.emit(0x20, rIndex, 0x20, l, 0xfb, 15, 0x4f, 0x0d, 0) // or shorter
	g.emit(0x20, l, 0x20, rIndex, 0xfb)
	if ty == rBytes {
		g.emit(12 + byte(g.r.IntN(2)))
	} else {
		g.emit(11)
	}
	g.uleb(ty)
	g.emit(0x0c, 1, 0x0b)
	g.elem(ty, 0)
	g.emit(0x0b)
}

// setElement sets elements of the array in the local of type ty.
func (g *randGen) setElement(ty uint32, d int) {
	l := byte(rTyped + ty - rBase)
	g.emit(0x02, 0x40)
	g.emit(0x20, l, 0xd1, 0x0d, 0)
	g.expr(false, d-1)
	g.emit(0x41, 15, 0x71, 0x22, rIndex, 0x41, 4, 0x6a, 0x20, l, 0xfb, 15, 0x4b, 0x0d, 0) // the index & 15, br_if 0 if 4 more is too much
	g.emit(0x20, l, 0x20, rIndex)
	switch g.r.IntN(4) {
	case 0: // array.copy
		g.emit(0x20, l, 0x41, 0, 0x41, 4, 0xfb, 17, byte(ty), byte(ty))
	case 1: // array.fill
		g.elem(ty, 0)
		g.emit(0x41, 4, 0xfb, 16, byte(ty))
	default:
		g.elem(ty, 0)
		g.emit(0xfb, 14, byte(ty))
	}
	g.emit(0x0b)
}

// field puts field f of a struct of type ty, that the reference on the
// stack is cast to, on the stack as an i64 (wide) or an i32: a constant if
// it is none.
func (g *randGen) field(ty uint32, f int, wide bool) {
	// block (result t) block (result eqref) [ref] br_on_cast_fail 0 ... br 1 end drop const end
	g.emit(0xfb, 25, 1, 0, 0x6d, byte(ty)) // br_on_cast_fail 0 eqref (ref ty)
	switch f {
	case 0, 1:
		g.emit(0xfb, 2, byte(ty), byte(f))
	case 2, 3:
		g.emit(0xfb, 3+byte(g.r.IntN(2)), byte(ty), byte(f))
	case 4, 5:
		g.emit(0xfb, 2, byte(ty), byte(f), 0xfc, 2-2*byte(f-4)) // truncated
	case 6:
		g.emit(0xfb, 2, byte(ty), byte(f), 0xd1)
	}
	if f == 1 && !wide {
		g.emit(0xa7)
	} else if f != 1 && wide {
		g.emit(0xad)
	}
}

// look puts an integer that depends on a reference on the stack.
func (g *randGen) look(wide bool, d int, ref func()) {
	k := g.r.IntN(5)
	if k < 3 {
		g.emit(0x02, vt(wide), 0x02, 0x6d)
		ref()
	}
	switch k {
	case 0:
		g.field(rBase, g.r.IntN(4), wide)
	case 1:
		g.field(rDerive, g.r.IntN(7), wide)
	case 2: // an array's length, or an i31
		if g.r.IntN(2) == 0 {
			g.emit(0xfb, 25, 1, 0, 0x6d, 0x6a, 0xfb, 15)
		} else {
			g.emit(0xfb, 25, 1, 0, 0x6d, 0x6c, 0xfb, 29+byte(g.r.IntN(2)))
		}
		if wide {
			g.emit(0xad)
		}
	case 3: // a test
		ref()
		g.emit(0xfb, 20+byte(g.r.IntN(2)), []byte{rBase, rDerive, rBytes, rBytes + 2, 0x6d, 0x6c, 0x6b, 0x6a, 0x71}[g.r.IntN(9)])
		if wide {
			g.emit(0xad)
		}
	default: // a comparison
		ref()
		g.ref(d - 1)
		g.emit(0xd3)
		if wide {
			g.emit(0xad)
		}
	}
	if k < 3 {
		g.emit(0x0c, 1, 0x0b, 0x1a)
		g.constant(wide)
		g.emit(0x0b)
	}
}

// vop is a random vector instruction of a kind (sUnary, ...).
func (g *randGen) vop(kind uint8) uint32 {
	for {
		if sub := uint32(g.r.IntN(len(simdShapes))); simdShapes[sub].kind == kind {
			return sub
		}
	}
}

// vexpr puts a v128 on the stack. As with the scalars, floats become
// integers before they go anywhere else.
func (g *randGen) vexpr(d int) {
	k := g.r.IntN(17)
	if d <= 0 {
		k %= 3
	}
	simd := func(sub uint32, b ...byte) {
		g.emit(0xfd)
		g.uleb(sub)
		g.emit(b...)
		sh := &simdShapes[sub]
		switch {
		case sub >= 0xe0 && sub <= 0xeb || sub >= 0x67 && sub <= 0x6a || sub == 0x5e || sh.kind != sExtract && sh.t == F32:
			g.emit(0xfd, 0xf8, 1) // i32x4.trunc_sat_f32x4_s
		case sub >= 0xec && sub <= 0xf7 || sub == 0x74 || sub == 0x75 || sub == 0x7a || sub == 0x94 || sub == 0x5f || sh.kind != sExtract && sh.t == F64:
			g.emit(0xfd, 0xfc, 1) // i32x4.trunc_sat_f64x2_s_zero
		}
	}
	scalar := func(t ValType) {
		switch t {
		case I32, I64:
			g.expr(t == I64, d-1)
		default:
			g.fexpr(t == F64, d-1)
		}
	}
	switch k {
	case 0:
		g.emit(0xfd, 0x0c)
		n, x := g.r.IntN(4), byte(g.r.Uint32())
		for i := range byte(16) {
			switch n {
			case 0:
				x = 0
			case 1:
				x = byte(g.r.Uint32())
			case 2:
				x = i
			}
			g.emit(x)
		}
	case 1, 2:
		g.emit(0x20)
		g.uleb(rVecs + uint32(g.r.IntN(rVec)))
	case 3, 4, 5, 6:
		op := g.vop(sBinary)
		g.vexpr(d - 1)
		g.vexpr(d - 1)
		simd(op)
	case 7, 8:
		op := g.vop(sUnary)
		g.vexpr(d - 1)
		simd(op)
	case 9:
		op := g.vop(sShift)
		g.vexpr(d - 1)
		g.expr(false, d-1)
		simd(op)
	case 10: // bitselect
		g.vexpr(d - 1)
		g.vexpr(d - 1)
		g.vexpr(d - 1)
		simd(g.vop(sTernary))
	case 11: // a shuffle, often one that a single instruction does
		g.vexpr(d - 1)
		g.vexpr(d - 1)
		lanes := make([]byte, 16)
		size := 1 << g.r.IntN(5)
		n := g.r.IntN(32)
		for i := 0; i < 16; i += size {
			switch {
			case n < 16: // any
				n0 := size * g.r.IntN(32/size)
				for j := range size {
					lanes[i+j] = byte(n0 + j)
				}
			case n < 24: // consecutive bytes
				for j := range size {
					lanes[i+j] = byte(i+j+2*(n-16)) & 31
				}
			default: // interleaved
				for j := range size {
					lanes[i+j] = byte(i/2 + j + (n-24)&1*8 + i/size&1*16)
					if i/size&1 == 1 {
						lanes[i+j] -= byte(size / 2)
					}
					lanes[i+j] &= 31
				}
			}
		}
		simd(0x0d, lanes...)
	case 12:
		op := g.vop(sSplat)
		scalar(simdShapes[op].t)
		simd(op)
	case 13:
		op := g.vop(sReplace)
		g.vexpr(d - 1)
		scalar(simdShapes[op].t)
		simd(op, byte(g.r.IntN(int(simdShapes[op].lanes))))
	case 14:
		op := g.vop(sLoad)
		g.addr(d)
		simd(op, 0, byte(g.r.IntN(16)))
	case 15:
		op := g.vop(sLoadLane)
		g.addr(d)
		g.vexpr(d - 1)
		simd(op, 0, byte(g.r.IntN(16)), byte(g.r.IntN(int(simdShapes[op].lanes))))
	case 16: // select, or local.tee
		g.vexpr(d - 1)
		if g.r.IntN(2) == 0 {
			g.vexpr(d - 1)
			g.expr(false, d-1)
			g.emit(0x1b)
		} else {
			g.emit(0x22)
			g.uleb(rVecs + uint32(g.r.IntN(rVec)))
		}
	}
}

// lane puts an integer that depends on a vector on the stack.
func (g *randGen) lane(wide bool, d int) {
	g.vexpr(d)
	if op := g.vop(sTest); g.r.IntN(2) == 0 {
		g.emit(0xfd)
		g.uleb(op)
		if wide {
			g.emit(0xad)
		}
		return
	}
	for {
		op := g.vop(sExtract)
		sh := &simdShapes[op]
		if sh.t == I64 && !wide {
			continue
		}
		g.emit(0xfd, byte(op), byte(g.r.IntN(int(sh.lanes))))
		conv := map[ValType][]byte{I32: {0xad}, F32: {0xfc, 4}, F64: {0xfc, 6}}
		if !wide {
			conv = map[ValType][]byte{F32: {0xfc, 0}, F64: {0xfc, 2}}
		}
		g.emit(conv[sh.t]...)
		return
	}
}

type randGen struct {
	r     *rand.Rand
	b     []byte
	depth int // of loops
	main  bool
	wild  bool // it may trap
	// how many of the helpers it may call
	helpers int
}

func (g *randGen) emit(b ...byte) { g.b = append(g.b, b...) }

func (g *randGen) sleb(v int64) {
	for {
		c := byte(v & 0x7f)
		v >>= 7
		if v == 0 && c&0x40 == 0 || v == -1 && c&0x40 != 0 {
			g.b = append(g.b, c)
			return
		}
		g.b = append(g.b, c|0x80)
	}
}

func (g *randGen) uleb(v uint32) { g.b = append(g.b, leb(v)...) }

// local is a random local of type i64 (wide) or i32.
func (g *randGen) local(wide bool) uint32 {
	if !g.main { // the helper's: (i32, i64), and an i64
		if wide {
			return 1 + uint32(g.r.IntN(2))
		}
		return 0
	}
	if wide {
		if g.r.IntN(4) == 0 {
			return 3
		}
		return rParams + rI32 + uint32(g.r.IntN(rI64))
	}
	if g.r.IntN(4) == 0 {
		return uint32(g.r.IntN(3))
	}
	return rParams + uint32(g.r.IntN(rI32))
}

// flocal is a random local of type f64 (double) or f32.
func (g *randGen) flocal(double bool) uint32 {
	if double {
		return rFloats + uint32(g.r.IntN(rF64))
	}
	return rFloats + rF64 + uint32(g.r.IntN(rF32))
}

// fexpr puts a value of type f64 (double) or f32 on the stack.
func (g *randGen) fexpr(double bool, d int) {
	k := g.r.IntN(11)
	if d <= 0 || !g.main {
		k %= 2
	}
	base := byte(0x8b) // the f32 operations; f64's follow 14 later
	if double {
		base = 0x99
	}
	switch k {
	case 0:
		vals := []float64{0, -0.5, 1, 2.5, -3, 1e10, -1e-3, 65536.25, 1e300}
		v := vals[g.r.IntN(len(vals))]
		if double {
			g.emit(0x44)
			g.b = binary.LittleEndian.AppendUint64(g.b, math.Float64bits(v))
		} else {
			g.emit(0x43)
			g.b = binary.LittleEndian.AppendUint32(g.b, math.Float32bits(float32(v)))
		}
	case 1:
		if !g.main {
			g.fexpr(double, 0)
			return
		}
		g.emit(0x20)
		g.uleb(g.flocal(double))
	case 2, 3, 4: // add sub mul div min max
		g.fexpr(double, d-1)
		g.fexpr(double, d-1)
		g.emit(base + 7 + byte(g.r.IntN(6)))
	case 5: // abs neg ceil floor trunc nearest sqrt
		g.fexpr(double, d-1)
		g.emit(base + byte(g.r.IntN(7)))
	case 6: // from an integer, or the other float
		switch g.r.IntN(3) {
		case 0:
			g.expr(false, d-1)
			if double {
				g.emit(0xb7 + byte(g.r.IntN(2)))
			} else {
				g.emit(0xb2 + byte(g.r.IntN(2)))
			}
		case 1:
			g.expr(true, d-1)
			if double {
				g.emit(0xb9 + byte(g.r.IntN(2)))
			} else {
				g.emit(0xb4 + byte(g.r.IntN(2)))
			}
		default:
			g.fexpr(!double, d-1)
			if double {
				g.emit(0xbb)
			} else {
				g.emit(0xb6)
			}
		}
	case 7: // a load
		g.addr(d)
		if double {
			g.emit(0x2b, 3, 0)
		} else {
			g.emit(0x2a, 2, 8)
		}
	case 8: // select
		g.fexpr(double, d-1)
		g.fexpr(double, d-1)
		g.expr(false, d-1)
		g.emit(0x1b)
	case 9: // local.tee
		g.fexpr(double, d-1)
		g.emit(0x22)
		g.uleb(g.flocal(double))
	case 10: // if with a result
		g.expr(false, d-1)
		g.emit(0x04, ft(double))
		g.fexpr(double, d-1)
		g.emit(0x05)
		g.fexpr(double, d-1)
		g.emit(0x0b)
	}
}

func ft(double bool) byte {
	if double {
		return 0x7c
	}
	return 0x7d
}

// trunc puts a float, truncated with saturation, on the stack: an i64
// (wide) or an i32.
func (g *randGen) trunc(wide bool, d int) {
	double := g.r.IntN(2) == 0
	g.fexpr(double, d)
	op := byte(g.r.IntN(2)) // signed, unsigned
	if double {
		op += 2
	}
	if wide {
		op += 4
	}
	g.emit(0xfc, op)
}

func (g *randGen) constant(wide bool) {
	vals := []int64{0, 1, -1, 2, 7, 31, 63, 64, 255, 1 << 31, -1 << 31, 1<<32 + 5, int64(g.r.Uint64())}
	v := vals[g.r.IntN(len(vals))]
	if wide {
		g.emit(0x42)
		g.sleb(v)
	} else {
		g.emit(0x41)
		g.sleb(int64(int32(v)))
	}
}

// expr puts a value of type i64 (wide) or i32 on the stack.
func (g *randGen) expr(wide bool, d int) {
	k := g.r.IntN(22)
	if d <= 0 {
		k %= 2
	} else if !g.main {
		k %= 17
	}
	switch k {
	case 0:
		g.constant(wide)
	case 1:
		g.emit(0x20)
		g.uleb(g.local(wide))
	case 2, 3, 4: // binary
		ops32 := []byte{0x6a, 0x6b, 0x6c, 0x71, 0x72, 0x73, 0x74, 0x75, 0x76, 0x77, 0x78}
		ops64 := []byte{0x7c, 0x7d, 0x7e, 0x83, 0x84, 0x85, 0x86, 0x87, 0x88, 0x89, 0x8a}
		g.expr(wide, d-1)
		g.expr(wide, d-1)
		if wide {
			g.emit(ops64[g.r.IntN(len(ops64))])
		} else {
			g.emit(ops32[g.r.IntN(len(ops32))])
		}
	case 5: // div_u or rem_u by a divisor that is not 0
		g.expr(wide, d-1)
		g.expr(wide, d-1)
		if wide {
			g.emit(0x42, 1, 0x84, []byte{0x80, 0x82}[g.r.IntN(2)])
		} else {
			g.emit(0x41, 1, 0x72, []byte{0x6e, 0x70}[g.r.IntN(2)])
		}
	case 6: // a comparison, extended
		cw := g.r.IntN(2) == 0
		g.expr(cw, d-1)
		if g.r.IntN(5) == 0 {
			if cw {
				g.emit(0x50)
			} else {
				g.emit(0x45)
			}
		} else {
			g.expr(cw, d-1)
			if cw {
				g.emit(0x51 + byte(g.r.IntN(10)))
			} else {
				g.emit(0x46 + byte(g.r.IntN(10)))
			}
		}
		if wide {
			g.emit(0xad)
		}
	case 7: // conversions, counts
		if wide {
			g.expr(false, d-1)
			g.emit([]byte{0xac, 0xad}[g.r.IntN(2)])
			if g.r.IntN(2) == 0 {
				g.emit([]byte{0x79, 0x7a, 0x7b}[g.r.IntN(3)])
			}
		} else {
			g.expr(true, d-1)
			g.emit(0xa7)
			if g.r.IntN(2) == 0 {
				g.emit([]byte{0x67, 0x68, 0x69}[g.r.IntN(3)])
			}
		}
	case 8: // a load
		g.addr(d)
		if wide {
			if g.r.IntN(2) == 0 {
				g.emit(0x29, 3, 0)
			} else {
				g.emit(0x34, 2, 4)
			}
		} else if g.r.IntN(2) == 0 {
			g.emit(0x28, 2, 0)
		} else {
			g.emit(0x2d, 0, 3)
		}
	case 9: // select
		g.expr(wide, d-1)
		g.expr(wide, d-1)
		g.expr(false, d-1)
		g.emit(0x1b)
	case 10: // local.tee
		g.expr(wide, d-1)
		g.emit(0x22)
		g.uleb(g.local(wide))
	case 11: // if with a result
		g.expr(false, d-1)
		g.emit(0x04, vt(wide))
		g.expr(wide, d-1)
		g.emit(0x05)
		g.expr(wide, d-1)
		g.emit(0x0b)
	case 12: // a block left early with its value
		g.emit(0x02, vt(wide))
		g.expr(wide, d-1)
		g.expr(false, d-1)
		g.emit(0x0d, 0) // br_if 0
		g.emit(0x1a)    // drop
		g.expr(wide, d-1)
		g.emit(0x0b)
	case 13: // a call, or the global
		if g.helpers > 0 && (g.main || g.r.IntN(2) == 0) {
			g.expr(false, d-1)
			g.expr(true, d-1)
			g.emit(0x10, byte(g.r.IntN(g.helpers)))
		} else {
			g.emit(0x23, 0)
		}
		if !wide {
			g.emit(0xa7)
		}
	case 14: // a float, truncated
		g.trunc(wide, d-1)
	case 16: // an atomic access
		g.atomic(wide, d-1)
	case 20: // two results
		g.emit(0x20, rTyped+byte(g.r.IntN(2)))
		g.expr(false, d-1)
		g.emit(0x10, rHelpers, 0xad, 0x85)
		if !wide {
			g.emit(0xa7)
		}
	case 21:
		g.look(wide, d, func() { g.ref(d - 1) })
	case 17: // an element
		if wide {
			g.element(rBytes+1, d)
		} else {
			g.element(rBytes, d)
		}
	case 18:
		g.lane(wide, d-1)
	case 19: // the bits of a float, that are those of an integer
		g.expr(wide, d-1)
		if wide {
			g.emit(0xbf)
			if g.r.IntN(2) == 0 {
				g.emit(0x22)
				g.uleb(g.flocal(true))
			}
			g.emit(0xbd)
		} else {
			g.emit(0xbe)
			if g.r.IntN(2) == 0 {
				g.emit(0x22)
				g.uleb(g.flocal(false))
			}
			g.emit(0xbc)
		}
	case 15: // floats compared
		double := g.r.IntN(2) == 0
		g.fexpr(double, d-1)
		g.fexpr(double, d-1)
		if double {
			g.emit(0x61 + byte(g.r.IntN(6)))
		} else {
			g.emit(0x5b + byte(g.r.IntN(6)))
		}
		if wide {
			g.emit(0xad)
		}
	}
}

// atomic puts the result of an atomic access on the stack.
func (g *randGen) atomic(wide bool, d int) {
	sub := byte(0x10 + g.r.IntN(0x4f-0x10-7))
	if sub >= 0x17 { // the stores have none
		sub += 7
	}
	sizes := atomicSizes[(sub-0x10)%7:]
	if sub >= 0x1e {
		sizes = atomicSizes[(sub-0x1e)%7:]
	}
	is64 := 7-len(sizes) == 1 || 7-len(sizes) >= 4
	g.aligned(d)
	if sub >= 0x1e {
		g.expr(is64, d-1)
	}
	if sub >= 0x48 { // cmpxchg, half of them of what is there
		g.expr(is64, d-1)
	}
	g.emit(0xfe, sub, byte(bits.TrailingZeros64(sizes[0])), 8*byte(g.r.IntN(2)))
	if is64 && !wide {
		g.emit(0xa7)
	} else if !is64 && wide {
		g.emit(0xad)
	}
}

// aligned puts an address for an atomic access on the stack.
func (g *randGen) aligned(d int) {
	g.addr(d)
	if !g.wild || g.r.IntN(100) > 0 {
		g.emit(0x41, 0x78, 0x71) // & -8
	}
}

func vt(wide bool) byte {
	if wide {
		return 0x7e
	}
	return 0x7f
}

// addr puts an address in the first 4 KiB on the stack; in a wild function,
// now and then one near the memory's end or beyond.
func (g *randGen) addr(d int) {
	switch k := g.r.IntN(8); {
	case g.wild && g.r.IntN(200) == 0:
		g.emit(0x41)
		g.sleb(int64(0x10000 - g.r.IntN(20)))
		return
	case k == 0:
		g.emit(0x41)
		g.sleb(int64(g.r.IntN(0xff0)))
		return
	case k < 4 && g.main:
		g.emit(0x20)
		g.uleb(rPtr + uint32(g.r.IntN(rPtrs)))
		return
	}
	g.expr(false, d-1)
	g.emit(0x41)
	g.sleb(0xff0)
	g.emit(0x71)
}

func (g *randGen) stmts(n, d int) {
	for range n {
		g.stmt(d)
	}
}

func (g *randGen) stmt(d int) {
	k := g.r.IntN(23)
	if d <= 0 {
		k %= 3
	} else if !g.main {
		k %= 12
	}
	switch k {
	case 17, 18, 19: // a vector local
		g.vexpr(4)
		g.emit(0x21)
		g.uleb(rVecs + uint32(g.r.IntN(rVec)))
	case 21, 22: // an address
		p := rPtr + uint32(g.r.IntN(rPtrs))
		switch g.r.IntN(4) {
		case 0: // the next
			g.emit(0x20)
			g.uleb(p)
			g.emit(0x41, byte(g.r.IntN(12)), 0x6a)
		case 1: // another's
			g.emit(0x20)
			g.uleb(rPtr + uint32(g.r.IntN(rPtrs)))
		default:
			g.expr(false, 3)
			g.emit(0x41)
			g.sleb(0xff0)
			g.emit(0x71)
			if g.wild {
				g.emit(0x41)
				g.sleb(int64(0xf000 + g.r.IntN(24)))
				g.emit(0x6a)
			}
		}
		g.emit(0x21)
		g.uleb(p)
	case 20: // a vector, or a lane of it, stored
		g.addr(2)
		g.vexpr(3)
		if g.r.IntN(2) == 0 {
			g.emit(0xfd, 0x0b, 0, byte(g.r.IntN(16)))
		} else {
			op := g.vop(sStoreLane)
			g.emit(0xfd, byte(op), 0, byte(g.r.IntN(16)), byte(g.r.IntN(int(simdShapes[op].lanes))))
		}
	case 12: // an eqref
		g.ref(3)
		g.emit(0x21)
		g.uleb(rRefs + uint32(g.r.IntN(rEq)))
	case 13, 14: // a typed reference
		ty := uint32(g.r.IntN(rTypes))
		g.object(rBase+ty, 3)
		g.emit(0x21)
		g.uleb(rTyped + ty)
	case 15: // elements
		g.setElement(rBytes+uint32(g.r.IntN(4)), 3)
	case 16: // a field
		ty := uint32(rBase + g.r.IntN(2))
		l := byte(rTyped + ty - rBase)
		f := g.r.IntN(4)
		if ty == rDerive {
			f = g.r.IntN(7)
		}
		g.emit(0x02, 0x40, 0x20, l, 0xd1, 0x0d, 0, 0x20, l)
		switch f {
		case 0, 1, 2, 3:
			g.expr(f == 1, 2)
		case 4, 5:
			g.fexpr(f == 4, 2)
		case 6:
			g.emit(0x20)
			g.uleb(rTyped + uint32(g.r.IntN(2)))
		}
		g.emit(0xfb, 5, byte(ty), byte(f), 0x0b)
	case 10, 11: // a float local
		double := g.r.IntN(2) == 0
		g.fexpr(double, 3)
		g.emit(0x21)
		g.uleb(g.flocal(double))
	case 0, 1: // local.set
		wide := g.r.IntN(2) == 0
		g.expr(wide, 3)
		g.emit(0x21)
		g.uleb(g.local(wide))
	case 2: // a store
		wide := g.r.IntN(2) == 0
		g.addr(2)
		g.expr(wide, 3)
		switch {
		case g.r.IntN(5) == 0:
			// to the aligned address, again
			g.emit(0x1a, 0x1a)
			g.aligned(2)
			g.expr(wide, 2)
			if wide {
				g.emit(0xfe, []byte{0x18, 0x1b, 0x1c, 0x1d}[g.r.IntN(4)])
				g.emit(map[byte]byte{0x18: 3, 0x1b: 0, 0x1c: 1, 0x1d: 2}[g.b[len(g.b)-1]], 0)
			} else {
				g.emit(0xfe, []byte{0x17, 0x19, 0x1a}[g.r.IntN(3)])
				g.emit(map[byte]byte{0x17: 2, 0x19: 0, 0x1a: 1}[g.b[len(g.b)-1]], 0)
			}
		case wide:
			g.emit(0x37, 3, 0)
		case g.r.IntN(2) == 0:
			g.emit(0x36, 2, 0)
		default:
			g.emit(0x3a, 0, 5)
		}
	case 3, 4: // if, else
		g.expr(false, 2)
		g.emit(0x04, 0x40)
		g.stmts(1+g.r.IntN(3), d-1)
		if g.r.IntN(2) == 0 {
			g.emit(0x05)
			g.stmts(1+g.r.IntN(3), d-1)
		}
		g.emit(0x0b)
	case 5, 6: // a loop, counted
		if g.depth >= rLoops {
			return
		}
		c := uint32(rCounter + g.depth)
		g.depth++
		g.emit(0x41, 0, 0x21)
		g.uleb(c)
		g.emit(0x02, 0x40, 0x03, 0x40) // block, loop
		g.emit(0x20)
		g.uleb(c)
		g.emit(0x41, byte(1+g.r.IntN(6)), 0x4f, 0x0d, 1) // br_if 1 if c >= n
		g.stmts(1+g.r.IntN(4), d-1)
		g.emit(0x20)
		g.uleb(c)
		g.emit(0x41, 1, 0x6a, 0x21)
		g.uleb(c)
		g.emit(0x0c, 0, 0x0b, 0x0b) // br 0, end, end
		g.depth--
	case 7: // a block left early
		g.emit(0x02, 0x40)
		g.stmts(1+g.r.IntN(2), d-1)
		g.expr(false, 2)
		g.emit(0x0d, 0)
		g.stmts(1+g.r.IntN(2), d-1)
		g.emit(0x0b)
	case 8: // the global
		g.expr(true, 3)
		g.emit(0x24, 0)
	case 9: // a call for its side effects
		if g.main {
			g.expr(false, 2)
			g.expr(true, 2)
			g.emit(0x10, byte(g.r.IntN(g.helpers)), 0x1a)
		}
	}
}

// randomModule makes a module of rHelpers helpers (i32, i64) -> i64, most of
// them small enough to go into what calls them, one that has two results,
// and main (i32, i32, i32, i64) -> i64, a memory and a global.
func randomModule(seed uint64) []byte {
	r := rand.New(rand.NewPCG(seed, 99))
	var funcs []*randGen
	for i := range rHelpers {
		helper := &randGen{r: r, helpers: i}
		helper.emit(1, 1, 0x7e) // locals: one i64
		if i == 0 {
			helper.expr(true, 4)
		} else {
			switch r.IntN(4) {
			case 0:
				helper.stmt(0)
			case 1: // x &= 3; do y = y*5 + x while (--x > 0)
				helper.emit(0x20, 0, 0x41, 3, 0x71, 0x21, 0, 0x03, 0x40, 0x20, 1, 0x42, 5, 0x7e, 0x20, 0, 0xad, 0x7c, 0x21, 1,
					0x20, 0, 0x41, 1, 0x6b, 0x22, 0, 0x41, 0, 0x4a, 0x0d, 0, 0x0b)
			}
			helper.expr(true, 1+r.IntN(2))
		}
		helper.emit(0x20, 1, 0x7c, 0x0b) // + y
		funcs = append(funcs, helper)
	}
	// (7, y) if the struct x is null, or else (x.1, x.0 + y)
	funcs = append(funcs, &randGen{b: []byte{0, 0x20, 0, 0xd1, 0x04, 0x40, 0x42, 7, 0x20, 1, 0x0f, 0x0b,
		0x20, 0, 0xfb, 2, rBase, 1, 0x20, 0, 0xfb, 2, rBase, 0, 0x20, 1, 0x6a, 0x0b}})
	main := &randGen{r: r, main: true, helpers: rHelpers}
	funcs = append(funcs, main)
	main.wild = seed%8 == 7
	main.emit(5 + 1 + rTypes + 1 + 1 + 1)
	main.uleb(rI32)
	main.emit(0x7f)
	main.uleb(rI64)
	main.emit(0x7e)
	main.uleb(rLoops)
	main.emit(0x7f)
	main.uleb(rF64)
	main.emit(0x7c)
	main.uleb(rF32)
	main.emit(0x7d)
	main.emit(rEq, 0x6d)
	for i := range byte(rTypes) {
		main.emit(1, 0x63, rBase+i)
	}
	main.emit(1, 0x7f)
	main.emit(rVec, 0x7b)
	main.emit(rPtrs, 0x7f)
	main.stmts(6+r.IntN(14), 3)
	// the result: all the locals and the global, mixed
	main.emit(0x23, 0)
	for l := range uint32(rLocals) {
		if l >= rCounter && l < rFloats {
			continue
		}
		main.emit(0x20)
		main.uleb(l)
		switch {
		case l < 3 || l >= rParams && l < rParams+rI32:
			main.emit(0xad)
		case l >= rFloats+rF64:
			main.emit(0xfc, 4) // i64.trunc_sat_f32_s
		case l >= rFloats:
			main.emit(0xfc, 6) // i64.trunc_sat_f64_s
		}
		main.emit(0x42, 31, 0x89, 0x85) // rotl 31, xor
	}
	for l := range byte(rVec) {
		for i := range byte(2) {
			main.emit(0x20, rVecs+l, 0xfd, 0x1d, i) // i64x2.extract_lane
			main.emit(0x42, 31, 0x89, 0x85)
		}
	}
	for l := range byte(rEq + rTypes) {
		for range 6 {
			main.look(true, 1, func() { main.emit(0x20, rRefs+l) })
			main.emit(0x42, 31, 0x89, 0x85)
		}
	}
	for ty := range uint32(4) {
		for range 4 {
			main.element(rBytes+ty, 1)
			switch ty {
			case 0:
				main.emit(0xad)
			case 2:
				main.emit(0xd1, 0xad)
			case 3:
				main.emit(0xfc, 4)
			}
			main.emit(0x42, 31, 0x89, 0x85)
		}
	}
	main.emit(0x0b)

	var mod []byte
	section := func(id byte, b ...byte) {
		mod = append(mod, id)
		mod = append(mod, leb(uint32(len(b)))...)
		mod = append(mod, b...)
	}
	mod = append(mod, 0, 'a', 's', 'm', 1, 0, 0, 0)
	types := append([]byte{3 + rTypes, 0x60, 2, 0x7f, 0x7e, 1, 0x7e, 0x60, 4, 0x7f, 0x7f, 0x7f, 0x7e, 1, 0x7e}, randomTypes...)
	section(1, append(types, 0x60, 2, 0x63, rBase, 0x7f, 2, 0x7e, 0x7f)...)
	section(3, append(append([]byte{rHelpers + 2}, make([]byte, rHelpers)...), rBase+rTypes, 1)...)
	section(5, 1, 0, 1)
	section(6, 1, 0x7e, 1, 0x42, 5, 0x0b)
	section(7, 2, 4, 'm', 'a', 'i', 'n', 0, rHelpers+1, 3, 'm', 'e', 'm', 2, 0)
	var code []byte
	for _, f := range funcs {
		code = append(code, leb(uint32(len(f.b)))...)
		code = append(code, f.b...)
	}
	section(10, append([]byte{rHelpers + 2}, code...)...)
	return mod
}
