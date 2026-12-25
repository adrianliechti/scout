//go:build (amd64 || arm64) && (linux || darwin || windows)

package masm

import (
	"math"
	"math/rand/v2"
	"slices"
	"testing"
	"unsafe"

	"github.com/adrianliechti/scout/internal/host"
)

// state is what the test's code works on.
type state struct {
	lr   uintptr
	r    [4]uint64 // operands
	f    [4]float64
	out  uint64
	outF float64
	took uint64 // which branches were taken
	mem  [64]uint64
}

const (
	offR    = int32(unsafe.Offsetof(state{}.r))
	offF    = int32(unsafe.Offsetof(state{}.f))
	offOut  = int32(unsafe.Offsetof(state{}.out))
	offOutF = int32(unsafe.Offsetof(state{}.outF))
	offMem  = int32(unsafe.Offsetof(state{}.mem))
)

type runner struct {
	t    *testing.T
	a    Asm
	code []byte
	used int
}

func newRunner(t *testing.T) *runner {
	code, err := host.MapCode(4 << 20)
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { host.UnmapCode(code) })
	return &runner{t: t, code: code}
}

// build assembles gen and returns what runs it.
func (r *runner) build(gen func(a *Asm)) func(s *state) {
	r.a.Reset()
	r.a.Enter(int32(unsafe.Offsetof(state{}.lr)))
	gen(&r.a)
	r.a.Leave(int32(unsafe.Offsetof(state{}.lr)))
	code, err := r.a.Finish()
	if err != nil {
		r.t.Fatal(err)
	}
	at := (r.used + 15) &^ 15
	r.used = at + len(code)
	host.BeginWrite()
	copy(r.code[at:], code)
	host.EndWrite(unsafe.Pointer(&r.code[at]), len(code))
	p := uintptr(unsafe.Pointer(&r.code[at]))
	return func(s *state) { Call(unsafe.Pointer(s), p) }
}

var ints = []uint64{0, 1, 2, 7, 31, 32, 33, 0x7f, 0x80, 0xff, 0x7fffffff, 0x80000000, 0xffffffff, 1 << 32, 1<<63 - 1, 1 << 63, ^uint64(0), ^uint64(0) - 1, 0xffffffff80000000}

func randInt() uint64 {
	if rand.IntN(2) == 0 {
		return ints[rand.IntN(len(ints))]
	}
	return rand.Uint64() >> rand.IntN(64)
}

var floats = []float64{0, math.Copysign(0, -1), 1, -1, 0.5, 1.5, -2.5, math.NaN(), math.Inf(1), math.Inf(-1), 1 << 31, 1 << 32, 1 << 53, 1 << 62, 1 << 63, -(1 << 63), 1e300, 5e-324}

func randFloat() float64 {
	switch rand.IntN(3) {
	case 0:
		return floats[rand.IntN(len(floats))]
	case 1:
		return float64(int32(rand.Uint32()))
	}
	return rand.NormFloat64() * 1e5
}

func allRegs() []R {
	rs := []R{T0, T1, T2, T3}
	for i := range NumP {
		rs = append(rs, P(i))
	}
	for _, r := range Regs {
		if !slices.Contains(rs, r) {
			rs = append(rs, r)
		}
	}
	return rs
}

func allF() []F {
	fs := []F{F0, F1}
	for i := range NumF {
		fs = append(fs, FP(i))
	}
	return fs
}

func pick[T any](s []T) T { return s[rand.IntN(len(s))] }

func pick2(s []R) (R, R) {
	x := pick(s)
	for {
		if y := pick(s); y != x {
			return x, y
		}
	}
}

func TestIntegerOps(t *testing.T) {
	r := newRunner(t)
	type op struct {
		name string
		gen  func(a *Asm, d, x, y R)
		want func(x, y uint64) uint64
	}
	imm := int32(rand.Uint32())
	small := int32(rand.IntN(8000) - 4000)
	n := uint8(rand.IntN(32))
	ops := []op{
		{"mov", func(a *Asm, d, x, y R) { a.Mov(d, x) }, func(x, y uint64) uint64 { return x }},
		{"mov32", func(a *Asm, d, x, y R) { a.Mov32(d, x) }, func(x, y uint64) uint64 { return uint64(uint32(x)) }},
		{"add", func(a *Asm, d, x, y R) { a.Add(d, x, y) }, func(x, y uint64) uint64 { return x + y }},
		{"addimm", func(a *Asm, d, x, y R) { a.AddImm(d, x, small) }, func(x, y uint64) uint64 { return x + uint64(int64(small)) }},
		{"addimm32", func(a *Asm, d, x, y R) { a.AddImm(d, x, imm) }, func(x, y uint64) uint64 { return x + uint64(int64(imm)) }},
		{"addmul8", func(a *Asm, d, x, y R) { a.AddMul8(d, x, y) }, func(x, y uint64) uint64 { return x + 8*y }},
		{"addmul16", func(a *Asm, d, x, y R) { a.AddMul16(d, x, y) }, func(x, y uint64) uint64 { return x + 16*y }},
		{"addmul24", func(a *Asm, d, x, y R) { a.AddMul24(d, x, y) }, func(x, y uint64) uint64 { return x + 24*y }},
		{"and", func(a *Asm, d, x, y R) { a.And32(d, x, y) }, func(x, y uint64) uint64 { return uint64(uint32(x & y)) }},
		{"or", func(a *Asm, d, x, y R) { a.Or32(d, x, y) }, func(x, y uint64) uint64 { return uint64(uint32(x | y)) }},
		{"xor", func(a *Asm, d, x, y R) { a.Xor32(d, x, y) }, func(x, y uint64) uint64 { return uint64(uint32(x ^ y)) }},
		{"shl", func(a *Asm, d, x, y R) { a.Shift32(Shl, d, x, y) }, func(x, y uint64) uint64 { return uint64(uint32(x) << (y & 31)) }},
		{"shr", func(a *Asm, d, x, y R) { a.Shift32(Shr, d, x, y) }, func(x, y uint64) uint64 { return uint64(uint32(x) >> (y & 31)) }},
		{"sub", func(a *Asm, d, x, y R) { a.Sub(d, x, y) }, func(x, y uint64) uint64 { return x - y }},
		{"mul", func(a *Asm, d, x, y R) { a.Mul(d, x, y) }, func(x, y uint64) uint64 { return x * y }},
		{"square", func(a *Asm, d, x, y R) { a.Mul(d, y, y) }, func(x, y uint64) uint64 { return y * y }},
		{"add32", func(a *Asm, d, x, y R) { a.Add32(d, x, y) }, func(x, y uint64) uint64 { return uint64(uint32(x + y)) }},
		{"sub32", func(a *Asm, d, x, y R) { a.Sub32(d, x, y) }, func(x, y uint64) uint64 { return uint64(uint32(x - y)) }},
		{"mul32", func(a *Asm, d, x, y R) { a.Mul32(d, x, y) }, func(x, y uint64) uint64 { return uint64(uint32(x * y)) }},
		{"add32imm", func(a *Asm, d, x, y R) { a.Add32Imm(d, x, small) }, func(x, y uint64) uint64 { return uint64(uint32(x) + uint32(small)) }},
		{"add32imm32", func(a *Asm, d, x, y R) { a.Add32Imm(d, x, imm) }, func(x, y uint64) uint64 { return uint64(uint32(x) + uint32(imm)) }},
		{"ext32", func(a *Asm, d, x, y R) { a.Ext32(d, x) }, func(x, y uint64) uint64 { return uint64(int64(int32(x))) }},
		{"sar", func(a *Asm, d, x, y R) { a.Shift32(Sar, d, x, y) }, func(x, y uint64) uint64 { return uint64(uint32(int32(x) >> (y & 31))) }},
	}
	for _, n := range []uint8{0, 1, 31, n} {
		ops = append(ops,
			op{"shlimm", func(a *Asm, d, x, y R) { a.Shift32Imm(Shl, d, x, n) }, func(x, y uint64) uint64 { return uint64(uint32(x) << n) }},
			op{"shrimm", func(a *Asm, d, x, y R) { a.Shift32Imm(Shr, d, x, n) }, func(x, y uint64) uint64 { return uint64(uint32(x) >> n) }},
			op{"sarimm", func(a *Asm, d, x, y R) { a.Shift32Imm(Sar, d, x, n) }, func(x, y uint64) uint64 { return uint64(uint32(int32(x) >> n)) }})
	}
	for _, v := range []int32{imm, small, 1, 0xff, 0xf0, -1, 0, math.MinInt32, 0x7ffffffe} {
		ops = append(ops,
			op{"mulimm", func(a *Asm, d, x, y R) { a.Mul32Imm(d, x, v) }, func(x, y uint64) uint64 { return uint64(uint32(x) * uint32(v)) }},
			op{"andimm", func(a *Asm, d, x, y R) { a.And32Imm(d, x, v) }, func(x, y uint64) uint64 { return uint64(uint32(x) & uint32(v)) }},
			op{"orimm", func(a *Asm, d, x, y R) { a.Or32Imm(d, x, v) }, func(x, y uint64) uint64 { return uint64(uint32(x) | uint32(v)) }},
			op{"xorimm", func(a *Asm, d, x, y R) { a.Xor32Imm(d, x, v) }, func(x, y uint64) uint64 { return uint64(uint32(x) ^ uint32(v)) }})
	}
	for _, o := range ops {
		for range 40 {
			x, y := pick2(allRegs())
			d := pick(allRegs())
			run := r.build(func(a *Asm) {
				a.Ld64(x, State, offR)
				a.Ld64(y, State, offR+8)
				o.gen(a, d, x, y)
				a.St64(State, offOut, d)
				// (what is not an operand of the result stays)
				if x != d {
					a.St64(State, offMem, x)
				}
				if y != d {
					a.St64(State, offMem+8, y)
				}
			})
			for range 20 {
				s := &state{r: [4]uint64{randInt(), randInt()}}
				s.mem[0], s.mem[1] = s.r[0], s.r[1]
				in := s.r
				run(s)
				want := o.want(in[0], in[1])
				got := s.out
				if o.name == "and" || o.name == "or" {
					want, got = uint64(uint32(want)), uint64(uint32(got))
				}
				if got != want || x != d && s.mem[0] != in[0] || y != d && s.mem[1] != in[1] {
					t.Fatalf("%s d=%d x=%d y=%d imm %d %d %d: %#x %#x: got %#x want %#x (%#x %#x)", o.name, d, x, y, imm, small, n, in[0], in[1], got, want, s.mem[0], s.mem[1])
				}
			}
		}
	}
}

func TestImmediates(t *testing.T) {
	r := newRunner(t)
	for range 300 {
		v := randInt()
		d := pick(allRegs())
		f, off := pick(allF()), int32(rand.IntN(63))*8
		run := r.build(func(a *Asm) {
			a.MovImm(d, v)
			a.St64(State, offOut, d)
			a.MovFImm(f, math.Float64frombits(v))
			a.StF(State, offMem+off, f)
			a.St64Imm(State, offMem+off+8, int32(v))
		})
		s := &state{}
		run(s)
		if s.out != v || s.mem[off/8] != v || s.mem[off/8+1] != uint64(int64(int32(v))) {
			t.Fatalf("%#x: %#x %#x %#x", v, s.out, s.mem[off/8], s.mem[off/8+1])
		}
	}
}

func TestMemory(t *testing.T) {
	r := newRunner(t)
	buf := make([]uint64, 20000)
	for i := range buf {
		buf[i] = rand.Uint64()
	}
	at := func(off int32) unsafe.Pointer { return unsafe.Add(unsafe.Pointer(&buf[10000]), off) }
	for range 400 {
		b, d := pick2(allRegs())
		off := int32(rand.IntN(140000) - 70000)
		if rand.IntN(2) == 0 {
			off = int32(rand.IntN(1200) - 600)
		}
		f := pick(allF())
		al := off &^ 7
		run := r.build(func(a *Asm) {
			a.Ld64(b, State, offR)
			a.Ld64(d, b, al)
			a.St64(State, offMem, d)
			a.Ld32(d, b, off&^3)
			a.St64(State, offMem+8, d)
			a.Ld32S(d, b, off&^3)
			a.St64(State, offMem+16, d)
			a.Ld16(d, b, off&^1)
			a.St64(State, offMem+24, d)
			a.Ld8(d, b, off)
			a.St64(State, offMem+32, d)
			a.LdF(f, b, al)
			a.StF(State, offMem+40, f)
			a.Ld128(f, b, al)
			a.St128(State, offMem+48, f)
			// and back: swap two words, clear some
			a.Ld64(d, State, offMem+48)
			a.St64(b, al+8, d)
			a.St32(b, al+16, d)
			a.St32Imm(b, al+20, 77)
			a.Clear(b, al+24, 5)
			a.St64Imm(b, al+64, -3)
			a.SetBias(32)
			a.LdNum(f, State, offR+8)
			a.StF(State, offMem+64, f)
			a.StNum(State, offMem+72, f)
			a.StF(State, offMem+80, f)
		})
		num := randInt()
		s := &state{r: [4]uint64{uint64(uintptr(at(0))), num}}
		p := uint32At(at, off&^3)
		want := []uint64{*(*uint64)(at(al)), uint64(p), uint64(int64(int32(p))), uint64(*(*uint16)(at(off &^ 1))), uint64(*(*uint8)(at(off))),
			*(*uint64)(at(al)), *(*uint64)(at(al)), *(*uint64)(at(al + 8)), num - 32, num, num - 32}
		next := *(*uint64)(at(al + 72))
		run(s)
		for i, w := range want {
			if s.mem[i] != w {
				t.Fatalf("load %d at %d: %#x, want %#x", i, off, s.mem[i], w)
			}
		}
		v := want[0]
		after := []uint64{v, v, uint64(uint32(v)) | 77<<32, 0, 0, 0, 0, 0, ^uint64(2), next}
		for i, w := range after {
			if g := *(*uint64)(at(al + int32(8*i))); g != w {
				t.Fatalf("store %d at %d: %#x, want %#x", i, off, g, w)
			}
		}
	}
}

func uint32At(at func(int32) unsafe.Pointer, off int32) uint32 { return *(*uint32)(at(off)) }

func condHolds(cc Cond, x, y uint64, bits uint) bool {
	if bits < 64 {
		x, y = x<<(64-bits), y<<(64-bits)
	}
	switch cc {
	case EQ:
		return x == y
	case NE:
		return x != y
	case LT:
		return int64(x) < int64(y)
	case GE:
		return int64(x) >= int64(y)
	case LE:
		return int64(x) <= int64(y)
	case GT:
		return int64(x) > int64(y)
	case LO:
		return x < y
	case HS:
		return x >= y
	case LS:
		return x <= y
	}
	return x > y
}

func TestBranches(t *testing.T) {
	r := newRunner(t)
	for cc := EQ; cc <= HI; cc++ {
		for range 40 {
			x, y := pick2(allRegs())
			v := int32(randInt())
			mask := uint32(randInt()) | 1<<rand.IntN(32)
			run := r.build(func(a *Asm) {
				bit := uint64(0)
				branch := func(br func(l Label)) {
					l := a.NewLabel()
					a.Ld64(x, State, offR)
					a.Ld64(y, State, offR+8)
					br(l)
					a.St64Imm(State, offMem+int32(8*bit), 1)
					a.Bind(l)
					bit++
				}
				branch(func(l Label) { a.Br64(cc, x, y, l) })
				branch(func(l Label) { a.Br32(cc, x, y, l) })
				branch(func(l Label) { a.Br64Imm(cc, x, v, l) })
				branch(func(l Label) { a.Br32Imm(cc, x, v, l) })
				branch(func(l Label) { a.Br64Mem(cc, x, State, offR+8, l) })
				branch(func(l Label) { a.BrMem32Imm(cc, State, offR, v, l) })
				branch(func(l Label) { a.BrMem64Imm(cc, State, offR, v, l) })
				branch(func(l Label) { a.BrMem8Imm(cc&1, State, offR, v&0x7f, l) })
				branch(func(l Label) { a.BrBits(cc&1, x, mask, l) })
				branch(func(l Label) { a.Br32Mem(cc, x, State, offR+8, l) })
				branch(func(l Label) {
					a.Ld8(T0, State, offR)
					a.Br8Mem(cc&1, T0, State, offR+8, l)
				})
				branch(func(l Label) { a.DecMem32(State, offR+16, l) })
			})
			for range 30 {
				s := &state{r: [4]uint64{randInt(), randInt(), uint64(uint32(randInt()))}}
				switch rand.IntN(4) {
				case 0:
					s.r[1] = s.r[0]
				case 1:
					s.r[0] = uint64(int64(v))
				}
				in := s.r
				run(s)
				a, b, iv := in[0], in[1], uint64(int64(v))
				want := []bool{condHolds(cc, a, b, 64), condHolds(cc, a, b, 32), condHolds(cc, a, iv, 64), condHolds(cc, a, iv, 32), condHolds(cc, a, b, 64),
					condHolds(cc, a, iv, 32), condHolds(cc, a, iv, 64), (a&0xff == iv&0x7f) == (cc&1 == EQ), (uint32(a)&mask == 0) == (cc&1 == EQ),
					condHolds(cc, a, b, 32), (a&0xff == b&0xff) == (cc&1 == EQ),
					int32(uint32(in[2])-1) < 0}
				for i, w := range want {
					if (s.mem[i] == 0) != w {
						t.Fatalf("cc %d branch %d of %#x %#x, %d, %#x: taken %v", cc, i, a, b, v, mask, !w)
					}
				}
				if s.r[2] != uint64(uint32(in[2]-1)) {
					t.Fatalf("decrement of %#x: %#x", in[2], s.r[2])
				}
			}
		}
	}
}

func TestFloatOps(t *testing.T) {
	r := newRunner(t)
	type op struct {
		name string
		gen  func(a *Asm, d, x, y F)
		want func(x, y float64) float64
	}
	ops := []op{
		{"mov", func(a *Asm, d, x, y F) { a.MovF(d, y) }, func(x, y float64) float64 { return y }},
		{"add", func(a *Asm, d, x, y F) { a.AddF(d, x, y) }, func(x, y float64) float64 { return x + y }},
		{"sub", func(a *Asm, d, x, y F) { a.SubF(d, x, y) }, func(x, y float64) float64 { return x - y }},
		{"mul", func(a *Asm, d, x, y F) { a.MulF(d, x, y) }, func(x, y float64) float64 { return x * y }},
		{"div", func(a *Asm, d, x, y F) { a.DivF(d, x, y) }, func(x, y float64) float64 { return x / y }},
		{"neg", func(a *Asm, d, x, y F) { a.NegF(d, x) }, func(x, y float64) float64 { return -x }},
		{"abs", func(a *Asm, d, x, y F) { a.AbsF(d, x) }, func(x, y float64) float64 { return math.Abs(x) }},
		{"sqrt", func(a *Asm, d, x, y F) { a.SqrtF(d, x) }, func(x, y float64) float64 { return math.Sqrt(x) }},
	}
	if CanRound {
		ops = append(ops, []op{
			{"floor", func(a *Asm, d, x, y F) { a.RoundF(d, x, Floor) }, func(x, y float64) float64 { return math.Floor(x) }},
			{"ceil", func(a *Asm, d, x, y F) { a.RoundF(d, x, Ceil) }, func(x, y float64) float64 { return math.Ceil(x) }},
			{"trunc", func(a *Asm, d, x, y F) { a.RoundF(d, x, Truncate) }, func(x, y float64) float64 { return math.Trunc(x) }},
		}...)
	}
	ops = append(ops, op{"high halves", func(a *Asm, d, x, y F) {
		a.HighF(T1, y)
		a.HighF(P(1), x)
		a.Xor32(T1, T1, P(1))
		a.Xor32(T1, T1, P(1))
		a.SetHighF(d, T1)
	}, func(x, y float64) float64 { return math.Float64frombits(math.Float64bits(y) >> 32 << 32) }})
	if CanFuse {
		ops = append(ops,
			op{"mulsub", func(a *Asm, d, x, y F) { a.MulSubF(d, x, y, y) }, func(x, y float64) float64 { return math.FMA(-y, y, x) }},
			op{"mulsub of a product", func(a *Asm, d, x, y F) { a.MulSubF(d, y, x, y) }, func(x, y float64) float64 { return math.FMA(-x, y, y) }})
	}
	same := func(a, b float64) bool {
		return a != a && b != b || math.Float64bits(a) == math.Float64bits(b)
	}
	for _, o := range ops {
		for range 40 {
			x, y, d := pick(allF()), pick(allF()), pick(allF())
			if x == y {
				continue
			}
			run := r.build(func(a *Asm) {
				a.LdF(x, State, offF)
				a.LdF(y, State, offF+8)
				o.gen(a, d, x, y)
				a.StF(State, offOutF, d)
				if x != d {
					a.StF(State, offMem, x)
				}
			})
			for range 30 {
				s := &state{f: [4]float64{randFloat(), randFloat()}}
				s.mem[0] = math.Float64bits(s.f[0])
				run(s)
				if w := o.want(s.f[0], s.f[1]); !same(s.outF, w) || !same(math.Float64frombits(s.mem[0]), s.f[0]) {
					t.Fatalf("%s d=%d x=%d y=%d: %v %v: got %v want %v", o.name, d, x, y, s.f[0], s.f[1], s.outF, w)
				}
			}
		}
	}
	for cc := FEQ; cc <= FNGE; cc++ {
		run := r.build(func(a *Asm) {
			l := a.NewLabel()
			a.LdF(F0, State, offF)
			a.LdF(F1, State, offF+8)
			a.BrF(cc, F0, F1, l)
			a.St64Imm(State, offOut, 1)
			a.Bind(l)
		})
		for range 400 {
			s := &state{f: [4]float64{randFloat(), randFloat()}}
			if rand.IntN(4) == 0 {
				s.f[1] = s.f[0]
			}
			x, y := s.f[0], s.f[1]
			run(s)
			w := [...]bool{x == y, x != y, x < y, !(x < y), x <= y, !(x <= y), x > y, !(x > y), x >= y, !(x >= y)}[cc]
			if (s.out == 0) != w {
				t.Fatalf("cc %d of %v %v: taken %v", cc, x, y, !w)
			}
		}
	}
}

func TestConversions(t *testing.T) {
	r := newRunner(t)
	for range 30 {
		f, d, d2 := pick(allF()), pick(allRegs()), pick(allF())
		run := r.build(func(a *Asm) {
			l := a.NewLabel()
			a.Ld64(d, State, offR)
			a.CvtF(d2, d)
			a.StF(State, offMem, d2)
			a.CvtF32(d2, d)
			a.StF(State, offMem+8, d2)
			a.MovFR(d2, d)
			a.StF(State, offMem+16, d2)
			a.LdF(f, State, offF)
			a.MovRF(d, f)
			a.St64(State, offMem+24, d)
			a.St64Imm(State, offOut, 1)
			a.TruncF(d, f, l)
			a.St64Imm(State, offOut, 0)
			a.St64(State, offMem+32, d)
			a.Bind(l)
		})
		for range 100 {
			s := &state{r: [4]uint64{randInt()}, f: [4]float64{randFloat()}}
			i, x := s.r[0], s.f[0]
			run(s)
			if s.mem[0] != math.Float64bits(float64(int64(i))) || s.mem[1] != math.Float64bits(float64(int32(i))) || s.mem[2] != i || s.mem[3] != math.Float64bits(x) {
				t.Fatalf("conversions of %#x, %v: %x", i, x, s.mem[:4])
			}
			fits := x > -(1<<63) && x < 1<<63
			if x == x && fits != (s.out == 0) || fits && int64(s.mem[4]) != int64(x) || x != x && s.out == 0 && s.mem[4] != 0 {
				t.Fatalf("%v truncated: %d, %#x", x, s.out, s.mem[4])
			}
		}
	}
	for range 30 { // of integers
		f, d := pick(allF()), pick(allRegs())
		run := r.build(func(a *Asm) {
			l := a.NewLabel()
			a.LdF(f, State, offF)
			a.Trunc32(d, f)
			a.St64(State, offMem, d)
			a.St64Imm(State, offOut, 1)
			a.TruncWhole(d, f, l)
			a.St64Imm(State, offOut, 0)
			a.St64(State, offMem+8, d)
			a.Bind(l)
		})
		for _, x := range []float64{0, math.Copysign(0, -1), 1, -1, math.MaxInt32, math.MinInt32, 1 << 53, -1 << 53, 1 << 62, 1 << 63, -1 << 63, 1e300, -1e300,
			math.Inf(1), math.Inf(-1), math.NaN(), float64(int32(randInt())), float64(int32(randInt()))} {
			s := &state{f: [4]float64{x}}
			run(s)
			if x == float64(int32(x)) && s.mem[0] != uint64(uint32(int32(x))) {
				t.Fatalf("%v as an int32: %#x", x, s.mem[0])
			}
			if i := int64(s.mem[1]); math.Abs(x) < 1<<63 {
				if s.out != 0 || i != int64(x) {
					t.Fatalf("%v as an integer: %d, %#x", x, s.out, i)
				}
			} else if s.out == 0 && i >= 0 && i != math.MaxInt64 {
				t.Fatalf("%v as an integer: %#x", x, i)
			}
		}
	}
	for range 40 {
		y := pick(allRegs()[3:])
		run := r.build(func(a *Asm) {
			a.Ld32(T0, State, offR)
			a.Ld32(y, State, offR+8)
			a.Rem32(y)
			a.St64(State, offOut, T2)
		})
		for range 50 {
			s := &state{r: [4]uint64{randInt(), randInt() | 1}}
			run(s)
			if w := uint32(s.r[0]) % uint32(s.r[1]); s.out != uint64(w) {
				t.Fatalf("%d %% %d = %d, want %d", uint32(s.r[0]), uint32(s.r[1]), s.out, w)
			}
		}
		run = r.build(func(a *Asm) {
			a.Ld64(T0, State, offR)
			a.Ld64(y, State, offR+8)
			a.Rem64(y)
			a.St64(State, offOut, T2)
		})
		for range 50 {
			s := &state{r: [4]uint64{randInt(), randInt() | 1}}
			run(s)
			if w := s.r[0] % s.r[1]; s.out != w {
				t.Fatalf("%d %% %d = %d, want %d", s.r[0], s.r[1], s.out, w)
			}
		}
	}
}

func TestJumps(t *testing.T) {
	r := newRunner(t)
	run := r.build(func(a *Asm) {
		l1, l2, end := a.NewLabel(), a.NewLabel(), a.NewLabel()
		a.LeaLabel(T0, l1)
		a.St64(State, offMem, T0)
		a.JmpMem(State, offMem)
		a.St64Imm(State, offOut, 1)
		a.Bind(l1)
		a.LeaLabel(P(1), l2)
		a.JmpReg(P(1))
		a.St64Imm(State, offOut, 2)
		a.Jmp(end)
		a.Bind(l2)
		a.St64Imm(State, offOut, 3)
		a.Bind(end)
	})
	s := &state{}
	run(s)
	if s.out != 3 {
		t.Fatal(s.out)
	}
}

// TestSmallValues has loads and stores of less than 64 bits, and scaled
// addresses.
func TestSmallValues(t *testing.T) {
	r := newRunner(t)
	for range 300 {
		b, d := pick2(allRegs())
		f, n := pick(allF()), uint8(rand.IntN(4))
		off := int32(rand.IntN(200))
		if rand.IntN(3) == 0 {
			off += 40000
		}
		run := r.build(func(a *Asm) {
			at := offMem + 8*20 + off&7
			a.Ld64(d, State, offR)
			a.AddImm(b, State, -(off &^ 7))
			a.St8(b, at+off&^7, d)
			a.St16(b, at+off&^7+8, d)
			a.LdF(f, State, offF)
			a.StF32(b, at+off&^7+16, f)
			a.Ld8S(d, b, at+off&^7)
			a.St64(State, offMem, d)
			a.Ld16S(d, b, at+off&^7+8)
			a.St64(State, offMem+8, d)
			a.LdF32(f, b, at+off&^7+16)
			a.StF(State, offMem+16, f)
			a.LdF(f, State, offF)
			a.Ld64(b, State, offR+8)
			a.Ld64(d, State, offR)
			a.AddShl(d, b, d, n)
			a.St64(State, offMem+24, d)
			a.NearF(d, f)
			a.St64(State, offMem+32, d)
		})
		for range 10 {
			s := &state{r: [4]uint64{randInt(), randInt()}, f: [4]float64{randFloat()}}
			for i := range s.mem {
				s.mem[i] = 0x5555555555555555
			}
			run(s)
			x, y, v := s.r[0], s.r[1], s.f[0]
			// (only as many bytes as there are)
			bytes := unsafe.Slice((*byte)(unsafe.Pointer(&s.mem[20])), 64)
			for i, c := range bytes {
				j := int32(i) - off&7
				if j == 0 || j == 8 || j == 9 || j >= 16 && j < 20 {
					continue
				}
				if c != 0x55 {
					t.Fatalf("byte %d of %d was changed", i, off&7)
				}
			}
			if w := uint64(uint32(int32(int8(x)))); s.mem[0] != w {
				t.Fatalf("int8 of %#x: %#x", x, s.mem[0])
			}
			if w := uint64(uint32(int32(int16(x)))); s.mem[1] != w {
				t.Fatalf("int16 of %#x: %#x", x, s.mem[1])
			}
			if got, w := math.Float64frombits(s.mem[2]), float64(float32(v)); got != w && (got == got || w == w) {
				t.Fatalf("float32 of %v: %v", v, got)
			}
			if s.mem[3] != y+x<<n {
				t.Fatalf("%#x + %#x << %d: %#x", y, x, n, s.mem[3])
			}
			if math.Abs(v) < 1<<53 && int64(s.mem[4]) != int64(math.RoundToEven(v)) {
				t.Fatalf("the integer nearest to %v: %d", v, int64(s.mem[4]))
			}
		}
	}
}

func TestWords(t *testing.T) {
	r := newRunner(t)
	run := r.build(func(a *Asm) {
		at, before, after := a.NewLabel(), a.NewLabel(), a.NewLabel()
		a.Bind(before)
		a.LeaLabel(T0, at)
		a.St64(State, offMem, T0)
		a.LeaLabel(T0, before)
		a.St64(State, offMem+8, T0)
		a.Jmp(after)
		a.Bind(at)
		a.Word(0x12345678)
		a.WordTo(before)
		a.WordTo(after)
		a.Bind(after)
		a.LeaLabel(T0, after)
		a.St64(State, offMem+16, T0)
	})
	s := &state{}
	run(s)
	at := s.mem[0]
	word := func(i uint64) int32 { return **(**int32)(unsafe.Pointer(&[]uint64{at + 4*i}[0])) }
	if word(0) != 0x12345678 {
		t.Errorf("the word is %#x", word(0))
	}
	for i, want := range s.mem[1:3] {
		if got := at + 4*uint64(i+1) + uint64(int64(word(uint64(i+1)))); got != want {
			t.Errorf("word %d is for %#x, want %#x", i+1, got, want)
		}
	}
}

func TestResetFor(t *testing.T) {
	emit := func(a *Asm) []byte {
		label := a.NewLabel()
		a.Jmp(label)
		a.Word(123)
		a.Bind(label)
		code, err := a.Finish()
		if err != nil {
			t.Fatal(err)
		}
		return code
	}
	want := emit(new(Asm))
	a := new(Asm)
	a.Jmp(a.NewLabel()) // An abandoned compilation with an unbound branch.
	for i := range 3 {
		a.ResetFor(1024>>i, 64>>i, 48>>i)
		if a.Pos() != 0 || len(a.labels) != 0 || len(a.fixups) != 0 || cap(a.b) < 1024 || cap(a.labels) < 64 || cap(a.fixups) < 48 {
			t.Fatal("lost the reserved capacity or kept previous code")
		}
		if got := emit(a); !slices.Equal(got, want) {
			t.Fatalf("reset changed the code to %x, want %x", got, want)
		}
	}
}
