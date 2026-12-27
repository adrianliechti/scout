package soft

import (
	"math"
	"unsafe"

	"github.com/adrianliechti/scout/gpu/shader"
)

// lanes is how many vertices or pixels run at once: groups of four, which
// in a fragment shader are the 2 by 2 pixels derivatives compare.
const (
	lanes  = 64
	groups = lanes / 4
)

// reg holds a value for each lane, as bits.
type reg [groups][4]uint32
type floats [groups][4]float32
type ints [groups][4]int32

func (r *reg) f() *floats { return (*floats)(unsafe.Pointer(r)) }
func (r *reg) i() *ints   { return (*ints)(unsafe.Pointer(r)) }

func addVV(d *reg, a *reg, b *reg, n int) {
	D, A, B := d.f()[:n], a.f()[:n], b.f()[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		p[0] = q[0] + r[0]
		p[1] = q[1] + r[1]
		p[2] = q[2] + r[2]
		p[3] = q[3] + r[3]
	}
}

func addVU(d *reg, a *reg, b float32, n int) {
	D, A := d.f()[:n], a.f()[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		p[0] = q[0] + b
		p[1] = q[1] + b
		p[2] = q[2] + b
		p[3] = q[3] + b
	}
}

func subVV(d *reg, a *reg, b *reg, n int) {
	D, A, B := d.f()[:n], a.f()[:n], b.f()[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		p[0] = q[0] - r[0]
		p[1] = q[1] - r[1]
		p[2] = q[2] - r[2]
		p[3] = q[3] - r[3]
	}
}

func subUV(d *reg, a float32, b *reg, n int) {
	D, B := d.f()[:n], b.f()[:n]
	for i := range D {
		p, r := &D[i], &B[i]
		p[0] = a - r[0]
		p[1] = a - r[1]
		p[2] = a - r[2]
		p[3] = a - r[3]
	}
}

func mulVV(d *reg, a *reg, b *reg, n int) {
	D, A, B := d.f()[:n], a.f()[:n], b.f()[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		p[0] = q[0] * r[0]
		p[1] = q[1] * r[1]
		p[2] = q[2] * r[2]
		p[3] = q[3] * r[3]
	}
}

func mulVU(d *reg, a *reg, b float32, n int) {
	D, A := d.f()[:n], a.f()[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		p[0] = q[0] * b
		p[1] = q[1] * b
		p[2] = q[2] * b
		p[3] = q[3] * b
	}
}

func divVV(d *reg, a *reg, b *reg, n int) {
	D, A, B := d.f()[:n], a.f()[:n], b.f()[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		p[0] = q[0] / r[0]
		p[1] = q[1] / r[1]
		p[2] = q[2] / r[2]
		p[3] = q[3] / r[3]
	}
}

func divVU(d *reg, a *reg, b float32, n int) {
	D, A := d.f()[:n], a.f()[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		p[0] = q[0] / b
		p[1] = q[1] / b
		p[2] = q[2] / b
		p[3] = q[3] / b
	}
}

func divUV(d *reg, a float32, b *reg, n int) {
	D, B := d.f()[:n], b.f()[:n]
	for i := range D {
		p, r := &D[i], &B[i]
		p[0] = a / r[0]
		p[1] = a / r[1]
		p[2] = a / r[2]
		p[3] = a / r[3]
	}
}

func fminVV(d *reg, a *reg, b *reg, n int) {
	D, A, B := d.f()[:n], a.f()[:n], b.f()[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		p[0] = min(q[0], r[0])
		p[1] = min(q[1], r[1])
		p[2] = min(q[2], r[2])
		p[3] = min(q[3], r[3])
	}
}

func fminVU(d *reg, a *reg, b float32, n int) {
	D, A := d.f()[:n], a.f()[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		p[0] = min(q[0], b)
		p[1] = min(q[1], b)
		p[2] = min(q[2], b)
		p[3] = min(q[3], b)
	}
}

func fmaxVV(d *reg, a *reg, b *reg, n int) {
	D, A, B := d.f()[:n], a.f()[:n], b.f()[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		p[0] = max(q[0], r[0])
		p[1] = max(q[1], r[1])
		p[2] = max(q[2], r[2])
		p[3] = max(q[3], r[3])
	}
}

func fmaxVU(d *reg, a *reg, b float32, n int) {
	D, A := d.f()[:n], a.f()[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		p[0] = max(q[0], b)
		p[1] = max(q[1], b)
		p[2] = max(q[2], b)
		p[3] = max(q[3], b)
	}
}

func fltVV(d *reg, a *reg, b *reg, n int) {
	D, A, B := d[:n], a.f()[:n], b.f()[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		p[0] = b2u(q[0] < r[0])
		p[1] = b2u(q[1] < r[1])
		p[2] = b2u(q[2] < r[2])
		p[3] = b2u(q[3] < r[3])
	}
}

func fltVU(d *reg, a *reg, b float32, n int) {
	D, A := d[:n], a.f()[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		p[0] = b2u(q[0] < b)
		p[1] = b2u(q[1] < b)
		p[2] = b2u(q[2] < b)
		p[3] = b2u(q[3] < b)
	}
}

func fltUV(d *reg, a float32, b *reg, n int) {
	D, B := d[:n], b.f()[:n]
	for i := range D {
		p, r := &D[i], &B[i]
		p[0] = b2u(a < r[0])
		p[1] = b2u(a < r[1])
		p[2] = b2u(a < r[2])
		p[3] = b2u(a < r[3])
	}
}

func fleVV(d *reg, a *reg, b *reg, n int) {
	D, A, B := d[:n], a.f()[:n], b.f()[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		p[0] = b2u(q[0] <= r[0])
		p[1] = b2u(q[1] <= r[1])
		p[2] = b2u(q[2] <= r[2])
		p[3] = b2u(q[3] <= r[3])
	}
}

func fleVU(d *reg, a *reg, b float32, n int) {
	D, A := d[:n], a.f()[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		p[0] = b2u(q[0] <= b)
		p[1] = b2u(q[1] <= b)
		p[2] = b2u(q[2] <= b)
		p[3] = b2u(q[3] <= b)
	}
}

func fleUV(d *reg, a float32, b *reg, n int) {
	D, B := d[:n], b.f()[:n]
	for i := range D {
		p, r := &D[i], &B[i]
		p[0] = b2u(a <= r[0])
		p[1] = b2u(a <= r[1])
		p[2] = b2u(a <= r[2])
		p[3] = b2u(a <= r[3])
	}
}

func feqVV(d *reg, a *reg, b *reg, n int) {
	D, A, B := d[:n], a.f()[:n], b.f()[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		p[0] = b2u(q[0] == r[0])
		p[1] = b2u(q[1] == r[1])
		p[2] = b2u(q[2] == r[2])
		p[3] = b2u(q[3] == r[3])
	}
}

func feqVU(d *reg, a *reg, b float32, n int) {
	D, A := d[:n], a.f()[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		p[0] = b2u(q[0] == b)
		p[1] = b2u(q[1] == b)
		p[2] = b2u(q[2] == b)
		p[3] = b2u(q[3] == b)
	}
}

func fneVV(d *reg, a *reg, b *reg, n int) {
	D, A, B := d[:n], a.f()[:n], b.f()[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		p[0] = b2u(q[0] != r[0])
		p[1] = b2u(q[1] != r[1])
		p[2] = b2u(q[2] != r[2])
		p[3] = b2u(q[3] != r[3])
	}
}

func fneVU(d *reg, a *reg, b float32, n int) {
	D, A := d[:n], a.f()[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		p[0] = b2u(q[0] != b)
		p[1] = b2u(q[1] != b)
		p[2] = b2u(q[2] != b)
		p[3] = b2u(q[3] != b)
	}
}

func madVVV(d, a *reg, b *reg, c *reg, n int) {
	D, A, B, C := d.f()[:n], a.f()[:n], b.f()[:n], c.f()[:n]
	for i := range D {
		p, q, r, s := &D[i], &A[i], &B[i], &C[i]
		p[0] = q[0]*r[0] + s[0]
		p[1] = q[1]*r[1] + s[1]
		p[2] = q[2]*r[2] + s[2]
		p[3] = q[3]*r[3] + s[3]
	}
}

func madVVU(d, a *reg, b *reg, c float32, n int) {
	D, A, B := d.f()[:n], a.f()[:n], b.f()[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		p[0] = q[0]*r[0] + c
		p[1] = q[1]*r[1] + c
		p[2] = q[2]*r[2] + c
		p[3] = q[3]*r[3] + c
	}
}

func madVUV(d, a *reg, b float32, c *reg, n int) {
	D, A, C := d.f()[:n], a.f()[:n], c.f()[:n]
	for i := range D {
		p, q, s := &D[i], &A[i], &C[i]
		p[0] = q[0]*b + s[0]
		p[1] = q[1]*b + s[1]
		p[2] = q[2]*b + s[2]
		p[3] = q[3]*b + s[3]
	}
}

func madVUU(d, a *reg, b float32, c float32, n int) {
	D, A := d.f()[:n], a.f()[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		p[0] = q[0]*b + c
		p[1] = q[1]*b + c
		p[2] = q[2]*b + c
		p[3] = q[3]*b + c
	}
}

func msbVVV(d, a *reg, b *reg, c *reg, n int) {
	D, A, B, C := d.f()[:n], a.f()[:n], b.f()[:n], c.f()[:n]
	for i := range D {
		p, q, r, s := &D[i], &A[i], &B[i], &C[i]
		p[0] = q[0]*r[0] - s[0]
		p[1] = q[1]*r[1] - s[1]
		p[2] = q[2]*r[2] - s[2]
		p[3] = q[3]*r[3] - s[3]
	}
}

func nmaVVV(d, a *reg, b *reg, c *reg, n int) {
	D, A, B, C := d.f()[:n], a.f()[:n], b.f()[:n], c.f()[:n]
	for i := range D {
		p, q, r, s := &D[i], &A[i], &B[i], &C[i]
		p[0] = s[0] - q[0]*r[0]
		p[1] = s[1] - q[1]*r[1]
		p[2] = s[2] - q[2]*r[2]
		p[3] = s[3] - q[3]*r[3]
	}
}

func nmaVVU(d, a *reg, b *reg, c float32, n int) {
	D, A, B := d.f()[:n], a.f()[:n], b.f()[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		p[0] = c - q[0]*r[0]
		p[1] = c - q[1]*r[1]
		p[2] = c - q[2]*r[2]
		p[3] = c - q[3]*r[3]
	}
}

func iaddVV(d, a *reg, b *reg, n int) {
	D, A, B := d[:n], a[:n], b[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		p[0] = q[0] + r[0]
		p[1] = q[1] + r[1]
		p[2] = q[2] + r[2]
		p[3] = q[3] + r[3]
	}
}

func iaddVU(d, a *reg, b uint32, n int) {
	D, A := d[:n], a[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		p[0] = q[0] + b
		p[1] = q[1] + b
		p[2] = q[2] + b
		p[3] = q[3] + b
	}
}

func imulVV(d, a *reg, b *reg, n int) {
	D, A, B := d[:n], a[:n], b[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		p[0] = q[0] * r[0]
		p[1] = q[1] * r[1]
		p[2] = q[2] * r[2]
		p[3] = q[3] * r[3]
	}
}

func imulVU(d, a *reg, b uint32, n int) {
	D, A := d[:n], a[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		p[0] = q[0] * b
		p[1] = q[1] * b
		p[2] = q[2] * b
		p[3] = q[3] * b
	}
}

func andVV(d, a *reg, b *reg, n int) {
	D, A, B := d[:n], a[:n], b[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		p[0] = q[0] & r[0]
		p[1] = q[1] & r[1]
		p[2] = q[2] & r[2]
		p[3] = q[3] & r[3]
	}
}

func andVU(d, a *reg, b uint32, n int) {
	D, A := d[:n], a[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		p[0] = q[0] & b
		p[1] = q[1] & b
		p[2] = q[2] & b
		p[3] = q[3] & b
	}
}

func orVV(d, a *reg, b *reg, n int) {
	D, A, B := d[:n], a[:n], b[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		p[0] = q[0] | r[0]
		p[1] = q[1] | r[1]
		p[2] = q[2] | r[2]
		p[3] = q[3] | r[3]
	}
}

func orVU(d, a *reg, b uint32, n int) {
	D, A := d[:n], a[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		p[0] = q[0] | b
		p[1] = q[1] | b
		p[2] = q[2] | b
		p[3] = q[3] | b
	}
}

func xorVV(d, a *reg, b *reg, n int) {
	D, A, B := d[:n], a[:n], b[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		p[0] = q[0] ^ r[0]
		p[1] = q[1] ^ r[1]
		p[2] = q[2] ^ r[2]
		p[3] = q[3] ^ r[3]
	}
}

func xorVU(d, a *reg, b uint32, n int) {
	D, A := d[:n], a[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		p[0] = q[0] ^ b
		p[1] = q[1] ^ b
		p[2] = q[2] ^ b
		p[3] = q[3] ^ b
	}
}

func isubVV(d, a *reg, b *reg, n int) {
	D, A, B := d[:n], a[:n], b[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		p[0] = q[0] - r[0]
		p[1] = q[1] - r[1]
		p[2] = q[2] - r[2]
		p[3] = q[3] - r[3]
	}
}

func iltVV(d, a *reg, b *reg, n int) {
	D, A, B := d[:n], a.i()[:n], b.i()[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		p[0] = b2u(q[0] < r[0])
		p[1] = b2u(q[1] < r[1])
		p[2] = b2u(q[2] < r[2])
		p[3] = b2u(q[3] < r[3])
	}
}

func ileVV(d, a *reg, b *reg, n int) {
	D, A, B := d[:n], a.i()[:n], b.i()[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		p[0] = b2u(q[0] <= r[0])
		p[1] = b2u(q[1] <= r[1])
		p[2] = b2u(q[2] <= r[2])
		p[3] = b2u(q[3] <= r[3])
	}
}

func ultVV(d, a *reg, b *reg, n int) {
	D, A, B := d[:n], a[:n], b[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		p[0] = b2u(q[0] < r[0])
		p[1] = b2u(q[1] < r[1])
		p[2] = b2u(q[2] < r[2])
		p[3] = b2u(q[3] < r[3])
	}
}

func uleVV(d, a *reg, b *reg, n int) {
	D, A, B := d[:n], a[:n], b[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		p[0] = b2u(q[0] <= r[0])
		p[1] = b2u(q[1] <= r[1])
		p[2] = b2u(q[2] <= r[2])
		p[3] = b2u(q[3] <= r[3])
	}
}

func ieqVV(d, a *reg, b *reg, n int) {
	D, A, B := d[:n], a[:n], b[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		p[0] = b2u(q[0] == r[0])
		p[1] = b2u(q[1] == r[1])
		p[2] = b2u(q[2] == r[2])
		p[3] = b2u(q[3] == r[3])
	}
}

func ineVV(d, a *reg, b *reg, n int) {
	D, A, B := d[:n], a[:n], b[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		p[0] = b2u(q[0] != r[0])
		p[1] = b2u(q[1] != r[1])
		p[2] = b2u(q[2] != r[2])
		p[3] = b2u(q[3] != r[3])
	}
}

func shlVV(d, a *reg, b *reg, n int) {
	D, A, B := d[:n], a[:n], b[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		p[0] = q[0] << (r[0] & 31)
		p[1] = q[1] << (r[1] & 31)
		p[2] = q[2] << (r[2] & 31)
		p[3] = q[3] << (r[3] & 31)
	}
}

func ushrVV(d, a *reg, b *reg, n int) {
	D, A, B := d[:n], a[:n], b[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		p[0] = q[0] >> (r[0] & 31)
		p[1] = q[1] >> (r[1] & 31)
		p[2] = q[2] >> (r[2] & 31)
		p[3] = q[3] >> (r[3] & 31)
	}
}

func shrVV(d, a *reg, b *reg, n int) {
	D, A, B := d.i()[:n], a.i()[:n], b[:n]
	for i := range D {
		p, q, r := &D[i], &A[i], &B[i]
		for k := range p {
			p[k] = q[k] >> (r[k] & 31)
		}
	}
}

func kNegate(d, a *reg, n int) {
	D, A := d[:n], a[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		p[0] = q[0] ^ 1<<31
		p[1] = q[1] ^ 1<<31
		p[2] = q[2] ^ 1<<31
		p[3] = q[3] ^ 1<<31
	}
}

func kAbsolute(d, a *reg, n int) {
	D, A := d[:n], a[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		p[0] = q[0] &^ (1 << 31)
		p[1] = q[1] &^ (1 << 31)
		p[2] = q[2] &^ (1 << 31)
		p[3] = q[3] &^ (1 << 31)
	}
}

func kSqrtV(d, a *reg, n int) {
	D, A := d.f()[:n], a.f()[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		p[0] = float32(math.Sqrt(float64(q[0])))
		p[1] = float32(math.Sqrt(float64(q[1])))
		p[2] = float32(math.Sqrt(float64(q[2])))
		p[3] = float32(math.Sqrt(float64(q[3])))
	}
}

func kRsqV(d, a *reg, n int) {
	D, A := d.f()[:n], a.f()[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		p[0] = 1 / float32(math.Sqrt(float64(q[0])))
		p[1] = 1 / float32(math.Sqrt(float64(q[1])))
		p[2] = 1 / float32(math.Sqrt(float64(q[2])))
		p[3] = 1 / float32(math.Sqrt(float64(q[3])))
	}
}

func kI2FV(d, a *reg, n int) {
	D, A := d.f()[:n], a.i()[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		p[0] = float32(q[0])
		p[1] = float32(q[1])
		p[2] = float32(q[2])
		p[3] = float32(q[3])
	}
}

func kU2FV(d, a *reg, n int) {
	D, A := d.f()[:n], a[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		p[0] = float32(q[0])
		p[1] = float32(q[1])
		p[2] = float32(q[2])
		p[3] = float32(q[3])
	}
}

func kFloorV(d, a *reg, n int) {
	D, A := d.f()[:n], a.f()[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		for k := range p {
			p[k] = fastFloor(q[k])
		}
	}
}

func kFractV(d, a *reg, n int) {
	D, A := d.f()[:n], a.f()[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		for k := range p {
			p[k] = q[k] - fastFloor(q[k])
		}
	}
}

func kExp2V(d, a *reg, n int) {
	D, A := d.f()[:n], a.f()[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		for k := range p {
			p[k] = exp2(q[k])
		}
	}
}

func kLog2V(d, a *reg, n int) {
	D, A := d.f()[:n], a.f()[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		for k := range p {
			p[k] = log2(q[k])
		}
	}
}

func kSinV(d, a *reg, n int) {
	D, A := d.f()[:n], a.f()[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		for k := range p {
			p[k] = sin(q[k])
		}
	}
}

func kCosV(d, a *reg, n int) {
	D, A := d.f()[:n], a.f()[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		for k := range p {
			p[k] = cos(q[k])
		}
	}
}

// fastFloor is math.Floor, for the values an int32 holds without a call.
func fastFloor(x float32) float32 {
	if x > -1<<30 && x < 1<<30 {
		f := float32(int32(x))
		if f > x {
			f--
		}
		return f
	}
	return floor32(x)
}

func f2i(d, a *reg, n int) {
	D, A := d[:n], a.f()[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		for k := range p {
			p[k] = uint32(shader.FloatToInt(q[k]))
		}
	}
}

func f2u(d, a *reg, n int) {
	D, A := d[:n], a.f()[:n]
	for i := range D {
		p, q := &D[i], &A[i]
		for k := range p {
			p[k] = shader.FloatToUint(q[k])
		}
	}
}

func atan2V(d, a, b *reg, n int) {
	D, A, B := d.f()[:n], a.f()[:n], b.f()[:n]
	for i := range D {
		for k := range D[i] {
			D[i][k] = float32(math.Atan2(float64(A[i][k]), float64(B[i][k])))
		}
	}
}

func powVV(d, a, b *reg, n int) {
	D, A, B := d.f()[:n], a.f()[:n], b.f()[:n]
	for i := range D {
		for k := range D[i] {
			D[i][k] = pow(A[i][k], B[i][k])
		}
	}
}

func powVU(d, a *reg, b float32, n int) {
	D, A := d.f()[:n], a.f()[:n]
	for i := range D {
		for k := range D[i] {
			D[i][k] = pow(A[i][k], b)
		}
	}
}

func powUV(d *reg, a float32, b *reg, n int) {
	D, B := d.f()[:n], b.f()[:n]
	for i := range D {
		for k := range D[i] {
			D[i][k] = pow(a, B[i][k])
		}
	}
}

// As on GPUs, the first pixel's derivatives are those of all four.
func dfdx(d, a *reg, n int) {
	D, A := d.f()[:n], a.f()[:n]
	for i := range D {
		x := A[i][1] - A[i][0]
		D[i] = [4]float32{x, x, x, x}
	}
}

func dfdy(d, a *reg, n int) {
	D, A := d.f()[:n], a.f()[:n]
	for i := range D {
		y := A[i][2] - A[i][0]
		D[i] = [4]float32{y, y, y, y}
	}
}

func fill(d *reg, u uint32, n int) {
	D := d[:n]
	for i := range D {
		D[i] = [4]uint32{u, u, u, u}
	}
}

func selectVV(d, m *reg, a *reg, b *reg, n int) {
	D, M, A, B := d[:n], m[:n], a[:n], b[:n]
	for i := range D {
		p, q, r, s := &D[i], &M[i], &A[i], &B[i]
		p[0] = pick(q[0], r[0], s[0])
		p[1] = pick(q[1], r[1], s[1])
		p[2] = pick(q[2], r[2], s[2])
		p[3] = pick(q[3], r[3], s[3])
	}
}

func selectVU(d, m *reg, a *reg, b uint32, n int) {
	D, M, A := d[:n], m[:n], a[:n]
	for i := range D {
		p, q, r := &D[i], &M[i], &A[i]
		p[0] = pick(q[0], r[0], b)
		p[1] = pick(q[1], r[1], b)
		p[2] = pick(q[2], r[2], b)
		p[3] = pick(q[3], r[3], b)
	}
}

func selectUV(d, m *reg, a uint32, b *reg, n int) {
	D, M, B := d[:n], m[:n], b[:n]
	for i := range D {
		p, q, s := &D[i], &M[i], &B[i]
		p[0] = pick(q[0], a, s[0])
		p[1] = pick(q[1], a, s[1])
		p[2] = pick(q[2], a, s[2])
		p[3] = pick(q[3], a, s[3])
	}
}

func selectUU(d, m *reg, a uint32, b uint32, n int) {
	D, M := d[:n], m[:n]
	for i := range D {
		p, q := &D[i], &M[i]
		p[0] = pick(q[0], a, b)
		p[1] = pick(q[1], a, b)
		p[2] = pick(q[2], a, b)
		p[3] = pick(q[3], a, b)
	}
}

func pick(m, a, b uint32) uint32 {
	if m != 0 {
		b = a
	}
	return b
}

// anyLane and allLanes test the lanes of a bool.
func anyLane(a *reg, n int) bool {
	x := uint32(0)
	for i := range a[:n] {
		q := &a[i]
		x |= q[0] | q[1] | q[2] | q[3]
	}
	return x != 0
}

func allLanes(a *reg, n int) bool {
	x := uint32(1)
	for i := range a[:n] {
		q := &a[i]
		x &= q[0] & q[1] & q[2] & q[3]
	}
	return x != 0
}
