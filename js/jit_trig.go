//go:build (amd64 || arm64) && (linux || darwin || windows)

package js

import (
	"math"

	"github.com/adrianliechti/scout/js/internal/masm"
)

// constants are the numbers that a stub loads, relative to a register.
type constants struct {
	a    *masm.Asm
	at   masm.R
	l    masm.Label
	list []float64
}

// newConstants sets at to where the numbers will be.
func newConstants(a *masm.Asm, at masm.R) *constants {
	k := &constants{a: a, at: at, l: a.NewLabel()}
	a.LeaLabel(at, k.l)
	return k
}

func (k *constants) load(f masm.F, v float64) {
	for i, w := range k.list {
		if w == v {
			k.a.LdF(f, k.at, int32(8*i))
			return
		}
	}
	k.a.LdF(f, k.at, int32(8*len(k.list)))
	k.list = append(k.list, v)
}

// emit puts the numbers here, where no code gets to.
func (k *constants) emit() {
	k.a.Bind(k.l)
	for _, v := range k.list {
		b := math.Float64bits(v)
		k.a.Word(uint32(b))
		k.a.Word(uint32(b >> 32))
	}
}

// genTrigStub generates jitStubs.sin or cos. The steps are those of package
// fdlibm (see there), whose results have to be the same to the last bit: no
// product is fused with a sum, and nothing is reordered. What compares the
// high half of a number there compares numbers here.
//
// As sin(-x) = -sin(x) and cos(-x) = cos(x) in each of these steps too, it
// goes on with |x|. T0 is the quadrant of a sine then: the cosine is that of
// one more, and that of -x is two away.
func genTrigStub(a *masm.Asm, cos bool) {
	const T0, T1, T2, T3 = masm.T0, masm.T1, masm.T2, masm.T3
	const x, t = masm.F0, masm.F1 // the number, y0 after it was reduced, and the result
	y, z, v, r, w := masm.FP(0), masm.FP(1), masm.FP(2), masm.FP(3), masm.FP(4)
	n, abs, u := masm.FP(5), masm.FP(6), masm.FP(7)
	high := func(hi uint32) float64 { return math.Float64frombits(uint64(hi) << 32) }
	k := newConstants(a, T3)
	// horner sets d = c[0] + z*(c[1] + z*(c[2] + ...))
	horner := func(d masm.F, c ...float64) {
		k.load(d, c[len(c)-1])
		for i := len(c) - 2; i >= 0; i-- {
			a.MulF(d, z, d)
			k.load(t, c[i])
			a.AddF(d, t, d)
		}
	}
	small, reduced, cancelled, unknown := a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel()
	cosine, finish, done := a.NewLabel(), a.NewLabel(), a.NewLabel()

	a.AbsF(abs, x)
	k.load(t, high(0x3fe921fc)) // about pi/4
	a.BrF(masm.FLT, abs, t, small)
	k.load(t, high(0x413921fc)) // about 2**19*(pi/2)
	a.BrF(masm.FNLT, abs, t, unknown)

	// remPio2
	k.load(t, 6.36619772367581382433e-01)
	a.MulF(n, abs, t)
	k.load(t, 0.5)
	a.AddF(n, n, t)
	a.TruncF(T0, n, unknown)
	a.CvtF(n, T0)
	if cos {
		a.AddImm(T0, T0, 1)
	} else {
		a.HighF(T1, x)
		a.Shift32Imm(masm.Shr, T1, T1, 30)
		a.And32Imm(T1, T1, 2)
		a.Add(T0, T0, T1)
	}
	k.load(t, 1.57079632673412561417e+00)
	a.MulF(t, n, t)
	a.SubF(r, abs, t)
	k.load(t, 6.07710050650619224932e-11)
	a.MulF(w, n, t)
	a.SubF(x, r, w)
	// lost branches if more than bits have cancelled. T1 is the exponent of
	// the number.
	lost := func(bits int32, l masm.Label) {
		a.HighF(T2, x)
		a.Shift32Imm(masm.Shr, T2, T2, 20)
		a.And32Imm(T2, T2, 0x7ff)
		a.AddImm(T2, T2, bits)
		a.Br32(masm.GT, T1, T2, l)
	}
	a.HighF(T1, abs)
	a.Shift32Imm(masm.Shr, T1, T1, 20)
	lost(16, cancelled)
	a.Bind(reduced)
	a.SubF(y, r, x)
	a.SubF(y, y, w)
	a.BrBits(masm.NE, T0, 1, cosine)

	// kernelSin, with a tail
	a.AbsF(u, x)
	k.load(t, high(0x3e400000))
	a.BrF(masm.FLT, u, t, finish)
	sine := func() {
		a.MulF(z, x, x)
		a.MulF(v, z, x)
		horner(r, 8.33333333332248946124e-03, -1.98412698298579493134e-04, 2.75573137070700676789e-06, -2.50507602534068634195e-08, 1.58969099521155010221e-10)
	}
	const s1 = -1.66666666666666324348e-01
	sine()
	k.load(t, 0.5)
	a.MulF(t, t, y)
	a.MulF(u, v, r)
	a.SubF(t, t, u)
	a.MulF(t, z, t)
	a.SubF(t, t, y)
	k.load(u, s1)
	a.MulF(u, v, u)
	a.SubF(t, t, u)
	a.SubF(x, x, t)
	a.Bind(finish)
	a.BrBits(masm.EQ, T0, 2, done)
	a.NegF(x, x)
	a.Bind(done)
	a.MovImm(T0, 0)
	a.Ret()

	// kernelCos
	one, near, far, quarter := a.NewLabel(), a.NewLabel(), a.NewLabel(), a.NewLabel()
	a.Bind(cosine)
	a.AbsF(u, x)
	k.load(t, high(0x3e400000))
	a.BrF(masm.FLT, u, t, one)
	a.MulF(z, x, x)
	horner(r, 4.16666666666666019037e-02, -1.38888888888741095749e-03, 2.48015872894767294178e-05, -2.75573143513906633035e-07, 2.08757232129817482790e-09, -1.13596475577881948265e-11)
	a.MulF(r, z, r)
	a.MulF(r, z, r)
	a.MulF(v, x, y)
	a.SubF(r, r, v) // z*r - x*y
	k.load(t, 0.5)
	a.MulF(z, t, z)
	k.load(x, 1)
	k.load(t, high(0x3fd33333)) // about 0.3
	a.BrF(masm.FNLT, u, t, far)
	a.Bind(near)
	a.SubF(z, z, r)
	a.SubF(x, x, z)
	a.Jmp(finish)
	a.Bind(far)
	k.load(t, high(0x3fe90001)) // about 0.78125
	k.load(w, 0.28125)
	a.BrF(masm.FNLT, u, t, quarter)
	a.HighF(T1, u)
	a.AddImm(T1, T1, -0x00200000)
	a.SetHighF(w, T1)
	a.Bind(quarter)
	a.SubF(z, z, w)
	a.SubF(x, x, w)
	a.Jmp(near)
	a.Bind(one)
	k.load(x, 1)
	a.Jmp(finish)

	a.Bind(small)
	if cos {
		a.MovImm(T0, 0)
		a.MovFImm(y, 0)
		a.Jmp(cosine)
	} else {
		k.load(t, high(0x3e400000))
		a.BrF(masm.FLT, abs, t, done)
		sine()
		a.MulF(r, z, r)
		k.load(t, s1)
		a.AddF(r, t, r)
		a.MulF(r, v, r)
		a.AddF(x, x, r)
		a.Jmp(done)
	}

	// The second step of remPio2. Go does the first quadrants, where that
	// depends on more, and the third step.
	a.Bind(cancelled)
	k.load(t, 32)
	a.BrF(masm.FLT, n, t, unknown)
	a.MovF(y, r)
	k.load(t, 6.07710050630396597660e-11)
	a.MulF(w, n, t)
	a.SubF(r, y, w)
	a.SubF(y, y, r)
	a.SubF(y, y, w)
	k.load(t, 2.02226624879595063154e-21)
	a.MulF(w, n, t)
	a.SubF(w, w, y)
	a.SubF(x, r, w)
	lost(49, unknown)
	a.Jmp(reduced)

	a.Bind(unknown)
	a.MovImm(T0, 1)
	a.Ret()
	k.emit()
}
