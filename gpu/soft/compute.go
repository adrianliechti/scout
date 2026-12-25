package soft

import (
	"encoding/binary"
	"fmt"
	"math/bits"
	"sync/atomic"
	"unsafe"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/gpu/shader"
)

var _ gpu.ComputeDriver = (*Driver)(nil)

type computeProgram struct {
	p                 *shader.Program
	c                 *code
	separate, ordered bool
}

func (*computeProgram) Free() {}

func (d *Driver) NewComputeProgram(p *shader.Program) (gpu.Program, error) {
	c, fail := compile(p, p.Compute)
	if fail != "" {
		return nil, fmt.Errorf("compute shader: %s", fail)
	}
	prog := &computeProgram{p: p, c: c}
	for _, b := range p.Compute.Blocks {
		prog.separate = prog.separate || b.Shared
	}
	for _, i := range c.ins {
		switch i.op {
		case kBarrier:
			prog.separate = true
		case kAtomic:
			prog.ordered = true
		case kBlockDyn, kBlockHalf:
			// A load from a writable block can observe another wave.
			prog.ordered = prog.ordered || p.Compute.Blocks[i.b].Writable
		}
	}
	for _, s := range p.Samplers {
		prog.ordered = prog.ordered || s.Type.ImageAccess == "read_write"
	}
	return prog, nil
}

// Writes to one binding must not race reads through another binding.
// The WebGPU layer validates usage scopes, but callers of gpu.Driver
// can also submit commands directly.
func (p *computeProgram) aliases(g *gpu.Dispatch) bool {
	for i, b := range p.p.Compute.Blocks {
		if b.Writable {
			if g.Blocks[i].At%4 != 0 {
				return true
			}
			for j, r := range g.Blocks {
				if i != j && r.Buffer == g.Blocks[i].Buffer {
					return true
				}
			}
		}
	}
	for i, s := range p.p.Samplers {
		if s.Type.ImageAccess == "write" {
			for j, r := range g.Textures {
				if i != j && r.Texture == g.Textures[i].Texture {
					return true
				}
			}
		}
	}
	return false
}

// Dispatch uses the same instruction set as draws. Independent workgroups
// can share a wave. Larger groups with shared state retain their registers
// across each barrier, including barriers inside loops.
func (d *Driver) Dispatch(grid *gpu.Dispatch) {
	d.Finish()
	prog := grid.Program.(*computeProgram)
	c, s := prog.c, prog.p.Compute
	size, g := s.WorkgroupSize, grid.Groups
	count := size[0] * size[1] * size[2]
	total := g[0] * g[1] * g[2]
	if count <= 0 || total <= 0 {
		return
	}
	e := &env{uniforms: grid.Uniforms, blocks: make([][]byte, len(s.Blocks))}
	var shared [][]byte
	for i, b := range s.Blocks {
		if b.Shared {
			e.blocks[i] = make([]byte, b.Size)
			shared = append(shared, e.blocks[i])
		} else {
			r := grid.Blocks[i]
			e.blocks[i] = r.Buffer.Bytes()[r.At : r.At+r.Bytes]
		}
	}
	for _, u := range grid.Textures {
		e.textures = append(e.textures, newSampled(u))
	}
	u := c.prepare(e, nil)
	if !prog.separate && !prog.ordered && count*total >= 8192 && len(d.workers) > 1 &&
		(!c.imageWrites || c.pixelLocal && g[2]*size[2] == 1) && !prog.aliases(grid) {
		// No invocation reads the output of another. Image stores are
		// restricted to a distinct pixel for each global invocation.
		e.parallel = true
		waves := (count*total + lanes - 1) / lanes
		d.parallel(waves, 16, func(w *worker, i int) {
			if w.env != e {
				w.use(c, e, u)
			}
			start := i * lanes
			n := min(lanes, total*count-start)
			w.computeInputs(c, size, g, start, n)
			w.run(c, (n+3)/4)
		})
		for _, w := range d.workers {
			w.env, w.u = nil, nil
		}
		return
	}
	type wave struct {
		w            *worker
		n, pc, loops int
	}
	var batch []wave
	step := 1
	if !prog.separate {
		step = max(1, lanes/count)
	}
	for i := 0; i < count; i += lanes {
		w := &worker{interrupted: d.workers[0].interrupted}
		if len(batch) < len(d.workers) {
			w = d.workers[len(batch)]
		}
		w.use(c, e, u)
		batch = append(batch, wave{w: w})
	}
	for at := 0; at < total; at += step {
		for _, b := range shared {
			clear(b)
		}
		n := min(step, total-at) * count
		for i := range batch {
			b := &batch[i]
			m := min(lanes, n-i*lanes)
			b.n, b.pc, b.loops = (m+3)/4, 0, 0
			b.w.computeInputs(c, size, g, at*count+i*lanes, m)
		}
		for {
			done := true
			for i := range batch {
				b := &batch[i]
				if b.pc >= 0 {
					b.pc, b.loops = b.w.runFrom(c, b.n, b.pc, b.loops)
					done = done && b.pc < 0
				}
			}
			if done {
				break
			}
		}
	}
	for _, b := range batch {
		b.w.env = nil
		b.w.u = nil
	}
}

func (w *worker) computeInputs(c *code, size, g [3]int, first, n int) {
	if size[1] == 1 && size[2] == 1 && g[1] == 1 && g[2] == 1 {
		w.linearInputs(c, size[0], g[0], first, n)
		return
	}
	for i := 0; i < (n+3)&^3; i++ {
		q, k := i/4, i%4
		w.covered[q][k] = b2u(i < n)
		// Replicate the last active invocation into unused lanes so that
		// their control flow cannot keep an otherwise finished loop alive.
		j := first + min(i, n-1)
		idx := j % (size[0] * size[1] * size[2])
		x, y, z := idx%size[0], idx/size[0]%size[1], idx/(size[0]*size[1])
		j /= size[0] * size[1] * size[2]
		a, b, d := j%g[0], j/g[0]%g[1], j/(g[0]*g[1])
		values := [...]int{a*size[0] + x, b*size[1] + y, d*size[2] + z, x, y, z, a, b, d, g[0], g[1], g[2], idx}
		for _, input := range c.inputs {
			w.r[input.reg][q][k] = uint32(values[input.from-inGlobalX])
		}
	}
}

// Linear dispatches are common for storage-buffer operations. Fill
// registers directly, without reconstructing all three axes per lane.
func (w *worker) linearInputs(c *code, width, groupsX, first, n int) {
	q := (n + 3) / 4
	fill(&w.covered, 1, q)
	for i := n; i < 4*q; i++ {
		w.covered[i/4][i%4] = 0
	}
	for _, input := range c.inputs {
		d := &w.r[input.reg]
		switch input.from {
		case inNumX:
			fill(d, uint32(groupsX), q)
		case inNumY, inNumZ:
			fill(d, 1, q)
		case inGlobalX:
			for i := range q {
				x := uint32(first + i*4)
				d[i] = [4]uint32{x, x + 1, x + 2, x + 3}
			}
			for i := n; i < 4*q; i++ {
				d[i/4][i%4] = uint32(first + n - 1)
			}
		case inLocalX, inLocalIndex, inWorkX:
			for i := range 4 * q {
				j := first + min(i, n-1)
				if input.from == inWorkX {
					d[i/4][i%4] = uint32(j / width)
				} else {
					d[i/4][i%4] = uint32(j % width)
				}
			}
		default:
			fill(d, 0, q)
		}
	}
}

const (
	atomicLoad uint32 = iota
	atomicStore
	atomicAdd
	atomicSub
	atomicAnd
	atomicOr
	atomicXor
	atomicMin
	atomicMax
	atomicMinSigned
	atomicMaxSigned
	atomicCompareExchange
)

var atomicOps = map[string]uint32{
	"atomicLoad": atomicLoad, "atomicStore": atomicStore, "atomicExchange": atomicStore,
	"atomicAdd": atomicAdd, "atomicSub": atomicSub, "atomicAnd": atomicAnd, "atomicOr": atomicOr,
	"atomicXor": atomicXor, "atomicMin": atomicMin, "atomicMax": atomicMax,
	"atomicCompareExchangeWeak": atomicCompareExchange,
}

func (w *worker) store(i *ins, n int) {
	slot, op := i.x, atomicStore
	if i.op == kAtomic {
		slot, op = (slot>>8)&255, uint32(i.x&255)
	}
	b := w.blocks[slot]
	r := w.r
	for q := range n {
		for k := range 4 {
			at, v, enabled := int(r[i.a][q][k]), r[i.b][q][k], r[i.c][q][k]&w.covered[q][k]
			if i.op == kStoreHalf {
				if enabled != 0 && at >= 0 && at+2 <= len(b) {
					binary.LittleEndian.PutUint16(b[at:], shader.HalfFromFloat(funbits(v)))
				}
				continue
			}
			if enabled == 0 || at+4 > len(b) {
				if i.op == kAtomic {
					r[i.d][q][k] = 0
				}
				continue
			}
			if i.op == kAtomic {
				old := binary.LittleEndian.Uint32(b[at:])
				if op == atomicCompareExchange {
					if old == v {
						v = r[i.x>>16][q][k]
					} else {
						v = old
					}
				}
				r[i.d][q][k] = old
				switch op {
				case atomicLoad:
					continue
				case atomicAdd:
					v = old + v
				case atomicSub:
					v = old - v
				case atomicAnd:
					v = old & v
				case atomicOr:
					v = old | v
				case atomicXor:
					v = old ^ v
				case atomicMin:
					v = min(old, v)
				case atomicMax:
					v = max(old, v)
				case atomicMinSigned:
					v = uint32(min(int32(old), int32(v)))
				case atomicMaxSigned:
					v = uint32(max(int32(old), int32(v)))
				}
			}
			if w.parallel {
				// Two writes to the same word have unspecified ordering
				// in WGSL but may never race in Go. WGSL word offsets and
				// the binding base are aligned, including the last word.
				if binary.NativeEndian.Uint16([]byte{0, 1}) == 1 {
					v = bits.ReverseBytes32(v)
				}
				atomic.StoreUint32((*uint32)(unsafe.Pointer(&b[at])), v)
			} else {
				binary.LittleEndian.PutUint32(b[at:], v)
			}
		}
	}
}

func (w *worker) imageStore(slot int, args []operand, n int) {
	s := w.textures[slot]
	if s.t == nil {
		return
	}
	t := s.t
	m := &t.levels[s.first]
	for q := range n {
		for k := range 4 {
			arg := func(i int) uint32 { return w.r[args[i]][q][k] }
			if w.covered[q][k]&arg(7) == 0 {
				continue
			}
			x, y, z := int(arg(0)), int(arg(1)), int(arg(2))
			if x >= m.w || y >= m.h || z >= m.d {
				continue
			}
			at := (z*m.h+y)*m.w + x
			if t.store == storeInt {
				for i := range t.comps {
					m.i[at*t.comps+i] = t.narrow(arg(3+i), i)
				}
			} else {
				t.setTexel(m, at, [4]float32{funbits(arg(3)), funbits(arg(4)), funbits(arg(5)), funbits(arg(6))})
			}
		}
	}
}
