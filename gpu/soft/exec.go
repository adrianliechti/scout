package soft

import (
	"encoding/binary"
	"math"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/gpu/shader"
)

// kernel is what runs one instruction in all lanes. Where the next ones
// are named by a letter, they take an operand from the draw's values: U the
// last, S the first.
type kernel uint8

const (
	kAdd kernel = iota
	kAddU
	kMul
	kMulU
	kMin
	kMinU
	kMax
	kMaxU
	kFEq
	kFEqU
	kFNe
	kFNeU
	kIAdd
	kIAddU
	kIMul
	kIMulU
	kAnd
	kAndU
	kOr
	kOrU
	kXor
	kXorU
	kSub
	kSubU
	kSubS
	kDiv
	kDivU
	kDivS
	kFLt
	kFLtU
	kFLtS
	kFLe
	kFLeU
	kFLeS
	kPow
	kPowU
	kPowS
	kMad // a*b + c
	kMadU
	kMadS
	kMadSU
	kMsb // a*b - c
	kNma // c - a*b
	kNmaU
	kSelect
	kSelectU
	kSelectS
	kSelectSU
	kPick
	kMove // in the lanes of c
	kMoveU
	kCopy
	kCopyU
	kLoop
	kLoopEnd
	kLoopEndU
	kJumpNo
	kJumpNoU
	kJumpAll
	kJumpAllU
	kJumpDead
	kJumpDeadU
	kNeg
	kAbs
	kFloor
	kFract
	kSqrt
	kRsq
	kExp2
	kLog2
	kSin
	kCos
	kAtan2
	kF2I
	kF2U
	kI2F
	kU2F
	kISub
	kILt
	kILe
	kULt
	kULe
	kIEq
	kINe
	kShl
	kShr
	kUShr
	kDFdx
	kDFdy
	kGather
	kTex
	kUniDyn
	kBlockDyn
	kBlockHalf
	kStoreHalf
	kStore
	kAtomic
	kImageStore
	kBarrier
	kFunc
	kScalar
)

// maxLoops ends loops that never would: a shader can't stop the page.
const maxLoops = 1 << 18

// env is what a draw gives its shaders.
type env struct {
	parallel bool // independent compute waves can run concurrently
	uniforms []uint32
	blocks   [][]byte
	textures []sampled
}

// worker runs shaders on one goroutine.
type worker struct {
	interrupted func() bool
	*env
	r []reg
	u []uint32
	// covered are the lanes that count: others only help derivatives.
	covered reg
	tex     texScratch
	raster  rasterScratch
}

// prepare computes the values a draw's lanes share.
func (c *code) prepare(e *env, u []uint32) []uint32 {
	if cap(u) < c.nu {
		u = make([]uint32, c.nu)
	}
	u = u[:c.nu]
	copy(u, c.consts)
	get := func(i int32) uint32 {
		if i < 0 {
			return 0
		}
		return u[i]
	}
	for i := range c.pre {
		p := &c.pre[i]
		var v uint32
		switch p.op {
		case opUniform:
			v = e.uniforms[p.imm]
		case opUniDyn:
			if k := int64(p.imm) + int64(int32(u[p.a])); k >= 0 && k < int64(len(e.uniforms)) {
				v = e.uniforms[k]
			}
		case opBlockHalf:
			v = blockHalf(e.blocks[p.b], int64(p.imm)+int64(int32(get(p.a))))
		case opBlock:
			v = blockWord(e.blocks[p.b], int64(p.imm)+int64(int32(get(p.a))))
		case opGather:
			v = u[p.list[min(u[p.a], uint32(len(p.list)-1))]]
		default:
			v = scalar(p.op, get(p.a), get(p.b), get(p.c), p.imm)
		}
		u[p.d] = v
	}
	return u
}

func blockHalf(b []byte, at int64) uint32 {
	if at < 0 || at+2 > int64(len(b)) {
		return 0
	}
	return fbits(shader.FloatFromHalf(binary.LittleEndian.Uint16(b[at:])))
}

func blockWord(b []byte, at int64) uint32 {
	if at < 0 || at+4 > int64(len(b)) {
		return 0
	}
	return binary.LittleEndian.Uint32(b[at:])
}

// use readies a worker for a shader and the draw's values.
func (w *worker) use(c *code, e *env, u []uint32) {
	w.env, w.u = e, u
	w.raster.job = nil
	if len(w.r) < c.nregs {
		w.r = make([]reg, c.nregs+8)
	}
	for _, s := range c.splats {
		fill(&w.r[s.reg], u[s.from], groups)
	}
}

// at returns an operand's lanes; one of the draw's fills scratch.
func (w *worker) at(o operand, scratch *reg, n int) *reg {
	if o >= 0 {
		return &w.r[o]
	}
	fill(scratch, w.u[^o], n)
	return scratch
}

// run runs a shader for n groups of lanes.
func (w *worker) run(c *code, n int) {
	w.runFrom(c, n, 0, 0)
}

// runFrom yields at a compute barrier. The caller resumes the workgroup
// after every wave of lanes has completed its preceding operations.
func (w *worker) runFrom(c *code, n, pc, loops int) (int, int) {
	if w.interrupted != nil && w.interrupted() {
		panic(gpu.ErrInterrupted)
	}
	r, u := w.r, w.u
	ins := c.ins
	for ; pc < len(ins); pc++ {
		i := &ins[pc]
		switch i.op {
		case kAdd:
			addVV(&r[i.d], &r[i.a], &r[i.b], n)
		case kAddU:
			addVU(&r[i.d], &r[i.a], funbits(u[i.b]), n)
		case kMul:
			mulVV(&r[i.d], &r[i.a], &r[i.b], n)
		case kMulU:
			mulVU(&r[i.d], &r[i.a], funbits(u[i.b]), n)
		case kMad:
			madVVV(&r[i.d], &r[i.a], &r[i.b], &r[i.c], n)
		case kMadU:
			madVVU(&r[i.d], &r[i.a], &r[i.b], funbits(u[i.c]), n)
		case kMadS:
			madVUV(&r[i.d], &r[i.a], funbits(u[i.b]), &r[i.c], n)
		case kMadSU:
			madVUU(&r[i.d], &r[i.a], funbits(u[i.b]), funbits(u[i.c]), n)
		case kMsb:
			msbVVV(&r[i.d], &r[i.a], &r[i.b], &r[i.c], n)
		case kNma:
			nmaVVV(&r[i.d], &r[i.a], &r[i.b], &r[i.c], n)
		case kNmaU:
			nmaVVU(&r[i.d], &r[i.a], &r[i.b], funbits(u[i.c]), n)
		case kSub:
			subVV(&r[i.d], &r[i.a], &r[i.b], n)
		case kSubU:
			addVU(&r[i.d], &r[i.a], -funbits(u[i.b]), n)
		case kSubS:
			subUV(&r[i.d], funbits(u[i.a]), &r[i.b], n)
		case kDiv:
			divVV(&r[i.d], &r[i.a], &r[i.b], n)
		case kDivU:
			divVU(&r[i.d], &r[i.a], funbits(u[i.b]), n)
		case kDivS:
			divUV(&r[i.d], funbits(u[i.a]), &r[i.b], n)
		case kMin:
			fminVV(&r[i.d], &r[i.a], &r[i.b], n)
		case kMinU:
			fminVU(&r[i.d], &r[i.a], funbits(u[i.b]), n)
		case kMax:
			fmaxVV(&r[i.d], &r[i.a], &r[i.b], n)
		case kMaxU:
			fmaxVU(&r[i.d], &r[i.a], funbits(u[i.b]), n)
		case kFLt:
			fltVV(&r[i.d], &r[i.a], &r[i.b], n)
		case kFLtU:
			fltVU(&r[i.d], &r[i.a], funbits(u[i.b]), n)
		case kFLtS:
			fltUV(&r[i.d], funbits(u[i.a]), &r[i.b], n)
		case kFLe:
			fleVV(&r[i.d], &r[i.a], &r[i.b], n)
		case kFLeU:
			fleVU(&r[i.d], &r[i.a], funbits(u[i.b]), n)
		case kFLeS:
			fleUV(&r[i.d], funbits(u[i.a]), &r[i.b], n)
		case kFEq:
			feqVV(&r[i.d], &r[i.a], &r[i.b], n)
		case kFEqU:
			feqVU(&r[i.d], &r[i.a], funbits(u[i.b]), n)
		case kFNe:
			fneVV(&r[i.d], &r[i.a], &r[i.b], n)
		case kFNeU:
			fneVU(&r[i.d], &r[i.a], funbits(u[i.b]), n)
		case kPow:
			powVV(&r[i.d], &r[i.a], &r[i.b], n)
		case kPowU:
			powVU(&r[i.d], &r[i.a], funbits(u[i.b]), n)
		case kPowS:
			powUV(&r[i.d], funbits(u[i.a]), &r[i.b], n)
		case kIAdd:
			iaddVV(&r[i.d], &r[i.a], &r[i.b], n)
		case kIAddU:
			iaddVU(&r[i.d], &r[i.a], u[i.b], n)
		case kIMul:
			imulVV(&r[i.d], &r[i.a], &r[i.b], n)
		case kIMulU:
			imulVU(&r[i.d], &r[i.a], u[i.b], n)
		case kAnd:
			andVV(&r[i.d], &r[i.a], &r[i.b], n)
		case kAndU:
			andVU(&r[i.d], &r[i.a], u[i.b], n)
		case kOr:
			orVV(&r[i.d], &r[i.a], &r[i.b], n)
		case kOrU:
			orVU(&r[i.d], &r[i.a], u[i.b], n)
		case kXor:
			xorVV(&r[i.d], &r[i.a], &r[i.b], n)
		case kXorU:
			xorVU(&r[i.d], &r[i.a], u[i.b], n)
		case kSelect:
			selectVV(&r[i.d], &r[i.a], &r[i.b], &r[i.c], n)
		case kSelectU:
			selectVU(&r[i.d], &r[i.a], &r[i.b], u[i.c], n)
		case kSelectS:
			selectUV(&r[i.d], &r[i.a], u[i.b], &r[i.c], n)
		case kSelectSU:
			selectUU(&r[i.d], &r[i.a], u[i.b], u[i.c], n)
		case kPick:
			o := c.lists[i.x][b2u(u[i.a] == 0)]
			if o >= 0 {
				*(*reg)(r[i.d][:]) = *(*reg)(r[o][:])
			} else {
				fill(&r[i.d], u[^o], n)
			}
		case kMove:
			selectVV(&r[i.d], &r[i.c], &r[i.a], &r[i.d], n)
		case kMoveU:
			selectUV(&r[i.d], &r[i.c], u[i.a], &r[i.d], n)
		case kCopy:
			copy(r[i.d][:n], r[i.a][:n])
		case kCopyU:
			fill(&r[i.d], u[i.a], n)
		case kLoop:
		case kLoopEnd, kLoopEndU:
			if i.op == kLoopEndU {
				fill(&r[i.b], u[i.a], n)
			} else {
				copy(r[i.b][:n], r[i.a][:n])
			}
			if loops++; loops < maxLoops && anyLane(&r[i.b], n) {
				if loops&255 == 0 && w.interrupted != nil && w.interrupted() {
					panic(gpu.ErrInterrupted)
				}
				pc = int(i.x) - 1
			}
		case kJumpNo:
			if !anyLane(&r[i.a], n) {
				pc = int(i.x) - 1
			}
		case kJumpNoU:
			if u[i.a] == 0 {
				pc = int(i.x) - 1
			}
		case kJumpAll:
			if allLanes(&r[i.a], n) {
				pc = int(i.x) - 1
			}
		case kJumpAllU, kJumpDeadU:
			if u[i.a] != 0 {
				pc = int(i.x) - 1
			}
		case kJumpDead:
			x := uint32(0)
			for k := range r[i.a][:n] {
				p, q := &r[i.a][k], &w.covered[k]
				x |= q[0]&^p[0] | q[1]&^p[1] | q[2]&^p[2] | q[3]&^p[3]
			}
			if x == 0 {
				pc = int(i.x) - 1
			}
		case kNeg:
			kNegate(&r[i.d], &r[i.a], n)
		case kAbs:
			kAbsolute(&r[i.d], &r[i.a], n)
		case kFloor:
			kFloorV(&r[i.d], &r[i.a], n)
		case kFract:
			kFractV(&r[i.d], &r[i.a], n)
		case kSqrt:
			kSqrtV(&r[i.d], &r[i.a], n)
		case kRsq:
			kRsqV(&r[i.d], &r[i.a], n)
		case kExp2:
			kExp2V(&r[i.d], &r[i.a], n)
		case kLog2:
			kLog2V(&r[i.d], &r[i.a], n)
		case kSin:
			kSinV(&r[i.d], &r[i.a], n)
		case kCos:
			kCosV(&r[i.d], &r[i.a], n)
		case kAtan2:
			atan2V(&r[i.d], &r[i.a], &r[i.b], n)
		case kF2I:
			f2i(&r[i.d], &r[i.a], n)
		case kF2U:
			f2u(&r[i.d], &r[i.a], n)
		case kI2F:
			kI2FV(&r[i.d], &r[i.a], n)
		case kU2F:
			kU2FV(&r[i.d], &r[i.a], n)
		case kISub:
			isubVV(&r[i.d], &r[i.a], &r[i.b], n)
		case kILt:
			iltVV(&r[i.d], &r[i.a], &r[i.b], n)
		case kILe:
			ileVV(&r[i.d], &r[i.a], &r[i.b], n)
		case kULt:
			ultVV(&r[i.d], &r[i.a], &r[i.b], n)
		case kULe:
			uleVV(&r[i.d], &r[i.a], &r[i.b], n)
		case kIEq:
			ieqVV(&r[i.d], &r[i.a], &r[i.b], n)
		case kINe:
			ineVV(&r[i.d], &r[i.a], &r[i.b], n)
		case kShl:
			shlVV(&r[i.d], &r[i.a], &r[i.b], n)
		case kShr:
			shrVV(&r[i.d], &r[i.a], &r[i.b], n)
		case kUShr:
			ushrVV(&r[i.d], &r[i.a], &r[i.b], n)
		case kDFdx:
			dfdx(&r[i.d], &r[i.a], n)
		case kDFdy:
			dfdy(&r[i.d], &r[i.a], n)
		case kGather:
			w.gather(c.lists[i.x], &r[i.d], n)
		case kTex:
			w.sample(&c.tex[i.x], n)
		case kUniDyn:
			D, A := r[i.d][:n], r[i.a][:n]
			for g := range D {
				for k := range D[g] {
					D[g][k] = 0
					if at := int64(i.x) + int64(int32(A[g][k])); at >= 0 && at < int64(len(w.uniforms)) {
						D[g][k] = w.uniforms[at]
					}
				}
			}
		case kBarrier:
			return pc + 1, loops
		case kStore, kStoreHalf, kAtomic:
			w.store(i, n)
		case kImageStore:
			w.imageStore(int(i.a), c.lists[i.x], n)
		case kBlockHalf:
			D, A, b := r[i.d][:n], r[i.a][:n], w.blocks[i.b]
			for g := range D {
				for k := range D[g] {
					D[g][k] = blockHalf(b, int64(i.x)+int64(int32(A[g][k])))
				}
			}
		case kBlockDyn:
			D, A, b := r[i.d][:n], r[i.a][:n], w.blocks[i.b]
			for g := range D {
				for k := range D[g] {
					D[g][k] = blockWord(b, int64(i.x)+int64(int32(A[g][k])))
				}
			}
		case kFunc:
			f := functions[i.x]
			D, A := r[i.d].f()[:n], r[i.a].f()[:n]
			for g := range D {
				for k := range D[g] {
					D[g][k] = f(A[g][k])
				}
			}
		case kScalar:
			o, imm := op(i.x&0xff), uint32(i.x)>>8
			D, A := r[i.d][:n], r[i.a][:n]
			for g := range D {
				for k := range D[g] {
					var b, c uint32
					if i.b >= 0 {
						b = r[i.b][g][k]
					}
					if i.c >= 0 {
						c = r[i.c][g][k]
					}
					D[g][k] = scalar(o, A[g][k], b, c, imm)
				}
			}
		}
	}
	return -1, loops
}

func (w *worker) gather(list []operand, d *reg, n int) {
	var scratch reg
	at := w.at(list[0], &scratch, n)
	list = list[1:]
	for g := range d[:n] {
		for k := range d[g] {
			o := list[min(at[g][k], uint32(len(list)-1))]
			if o >= 0 {
				d[g][k] = w.r[o][g][k]
			} else {
				d[g][k] = w.u[^o]
			}
		}
	}
}

func isNaN32(f float32) bool { return f != f }

func clampLane(x, lo, hi float32) float32 {
	if !(x > lo) { // (NaN too)
		return lo
	}
	if x > hi {
		return hi
	}
	return x
}

var inf32 = float32(math.Inf(1))
