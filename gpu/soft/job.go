package soft

import (
	"encoding/binary"
	"math"
	"sync/atomic"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/gpu/shader"
)

// job is a draw or a clear whose pixels wait to be drawn.
type job struct {
	firstPrimitive uint32
	target         *target
	clear          *gpu.Clear
	d              gpu.Draw
	fs             *code
	env            env
	u              []uint32
	// verts are the vertices' positions in clip space and varyings, each
	// stride floats long.
	verts   []float32
	stride  int
	buffers []*buffer
	// early: depth and stencil can be tested before the shader runs
	early      bool
	covers     bool // the shader runs even where nothing is written
	x0, y0     int  // the pixels that may be drawn
	x1, y1     int
	depth      bool // tested or written
	bias       bool
	blend      [8]blendKind
	counter    *gpu.Counter
	passed     atomic.Int64
	flat       []bool
	sampleMask uint32
}

func (d *Driver) Clear(c *gpu.Clear) {
	d.aim(c.Target)
	j := d.newJob()
	k := *c
	k.Color = append([]bool(nil), c.Color...)
	j.clear = &k
	r := c.Scissor
	j.x0, j.y0, j.x1, j.y1 = max(r.X, 0), max(r.Y, 0), min(r.X+r.W, d.target.w), min(r.Y+r.H, d.target.h)
	if j.x0 >= j.x1 || j.y0 >= j.y1 {
		return
	}
	d.jobs = append(d.jobs, j)
	n := ^int32(len(d.jobs) - 1)
	for ty := j.y0 >> tileBits; ty <= (j.y1-1)>>tileBits; ty++ {
		for tx := j.x0 >> tileBits; tx <= (j.x1-1)>>tileBits; tx++ {
			t := &d.tiles[ty*d.tilesW+tx]
			*t = append(*t, n)
		}
	}
}

// Draw implements gpu.Driver. Very large draws go in parts.
func (d *Driver) Draw(c *gpu.Draw) {
	if c.Count <= 0 || c.Instances <= 0 || !c.Program.(*program).ready() {
		return
	}
	const most = 1 << 20
	if c.Count <= most/c.Instances || c.Feedback != nil {
		d.draw(c, 0, false, 0)
		return
	}
	part := *c
	if c.Instances > 1 {
		for at, n := 0, max(1, most/c.Count); at < c.Instances; at += n {
			part.Instances = min(n, c.Instances-at)
			d.draw(&part, at, false, 0)
		}
		return
	}
	per := map[gpu.Primitive]int{gpu.Points: 1, gpu.Lines: 2, gpu.Triangles: 3}[c.Mode]
	if per == 0 || c.Restart && c.Index != nil { // no telling where a part may start
		d.draw(c, 0, false, 0)
		return
	}
	size := 1
	if c.Index != nil {
		size = c.IndexType.Size()
	}
	for at, n := 0, most/per*per; at < c.Count; at += n {
		part.First, part.Count = c.First+at*size, min(n, c.Count-at)
		d.draw(&part, 0, true, uint32(at/per))
	}
}

// draw draws instances from the base'th on. Of a part of the indices the
// range isn't known.
func (d *Driver) draw(c *gpu.Draw, base int, part bool, firstPrimitive uint32) {
	p := c.Program.(*program)
	d.aim(c.Target)
	j := d.newJob()
	j.d, j.fs = *c, p.fs
	j.firstPrimitive = firstPrimitive
	j.env.uniforms = append(j.env.uniforms, c.Uniforms...)
	for _, b := range c.Blocks {
		x, _ := b.Buffer.(*buffer)
		var data []byte
		if x != nil {
			data = x.b[min(b.At, len(x.b)):min(b.At+b.Bytes, len(x.b))]
			x.busy = true
			j.buffers = append(j.buffers, x)
		}
		j.env.blocks = append(j.env.blocks, data)
	}
	for _, t := range c.Textures {
		if x, _ := t.Texture.(*texture); x != nil {
			if d.drawsTo(x) { // earlier draws made what this one reads
				d.Flush()
				d.aim(c.Target)
			}
		}
		j.env.textures = append(j.env.textures, newSampled(t))
	}
	settle := func() {
		for _, b := range j.buffers {
			b.busy = false
		}
	}

	v := d.vertices(c, p, j, base, part)
	if c.Feedback != nil {
		v.feedback(c, p.p)
	}
	t := &d.target
	r, s := c.Viewport, c.Scissor
	j.x0, j.y0 = max(r.X, s.X, 0), max(r.Y, s.Y, 0)
	j.x1, j.y1 = min(r.X+r.W, s.X+s.W, t.w), min(r.Y+r.H, s.Y+s.H, t.h)
	if c.Mode == gpu.Points || c.Mode >= gpu.Lines && c.Mode <= gpu.LineStrip { // these may stick out of the viewport
		j.x0, j.y0, j.x1, j.y1 = max(s.X, 0), max(s.Y, 0), min(s.X+s.W, t.w), min(s.Y+s.H, t.h)
	}
	if c.Discard || j.x0 >= j.x1 || j.y0 >= j.y1 || c.Mode >= gpu.Triangles && c.Cull == gpu.CullBoth {
		settle()
		return
	}
	j.plan(p)
	j.u = p.fs.prepare(&j.env, j.u)
	from := len(d.tris)
	d.jobs = append(d.jobs, j)
	d.assemble(v, int32(len(d.jobs)-1))
	if len(d.tris) == from {
		d.jobs[len(d.jobs)-1] = nil
		d.jobs = d.jobs[:len(d.jobs)-1]
		settle()
		return
	}
	for i := range j.env.textures {
		if x := j.env.textures[i].source; x != nil {
			x.busy = true
		}
	}
	d.verts += len(j.verts)
	d.bin(from)
	if len(d.tris) > 1<<17 || d.verts > 1<<23 || len(d.jobs) > 1<<12 {
		d.Flush()
	}
}

// plan works out what drawing the job's pixels takes.
func (j *job) plan(p *program) {
	c, t := &j.d, j.target
	o := &p.fs.out
	if t.depth.t == nil {
		c.DepthTest, c.DepthWrite = false, false
	}
	if t.stencil.t == nil {
		c.Stencil = false
	}
	c.DepthWrite = c.DepthWrite && c.DepthTest
	j.depth = c.DepthTest
	late := j.fs.writes || o.sampleMask != noOperand || o.killed != noOperand || o.depth != noOperand || c.AlphaToCoverage && t.samples > 1
	j.early = !late
	j.counter = c.Samples
	for i := range t.n {
		b := gpu.BlendState{Write: [4]bool{true, true, true, true}}
		if i < len(c.Blend) {
			b = c.Blend[i]
		}
		j.blend[i] = blendNone
		if t.colors[i].t == nil || o.written>>i&1 == 0 || b.Write == [4]bool{} {
			j.blend[i] = blendSkip
			continue
		}
		j.blend[i] = kindOf(b, t.colors[i].t)
	}
	j.bias = c.PolygonOffset != [2]float32{}
	j.sampleMask = (1<<t.samples - 1) &^ c.MaskOut
	if c.SampleCoverage && t.samples > 1 {
		n := int(clampLane(c.CoverageValue, 0, 1)*float32(t.samples) + 0.5)
		m := uint32(1)<<n - 1
		if c.CoverageInvert {
			m = ^m
		}
		j.sampleMask &= m
	}
}

// vertexRun is what the vertex shader made of a draw.
type vertexRun struct {
	j      *job
	verts  []float32 // stride floats each: the position, the varyings, and the point size in the last
	stride int
	point  bool
	// index lists the vertices of an instance (nil: in order), as numbers
	// in verts, whose instances follow each other after per vertices
	index []uint32
	count int
	per   int
	inst  int
	base  int32 // the first instance's number
}

const noVertex = math.MaxUint32

// vertices runs the vertex shader, once for each vertex the draw names.
func (d *Driver) vertices(c *gpu.Draw, p *program, j *job, base int, part bool) *vertexRun {
	v := &vertexRun{j: j, count: c.Count, inst: c.Instances, base: int32(base), point: c.Mode == gpu.Points}
	first, n := c.First, c.Count
	var list []uint32 // the vertices to shade, if not a range
	if c.Index != nil {
		v.index = readIndices(c)
		lo, hi := c.IndexMin, c.IndexMax
		if part {
			lo, hi = noVertex, 0
			for _, i := range v.index {
				if i != noVertex {
					lo, hi = min(lo, i), max(hi, i)
				}
			}
		}
		if lo > hi {
			v.count = 0
			return v
		}
		first, n = int(lo), int(hi-lo)+1
		if n > 2*len(v.index)+64 { // few of many
			at := make(map[uint32]uint32, len(v.index))
			for k, i := range v.index {
				if i == noVertex {
					continue
				}
				x, ok := at[i]
				if !ok {
					x = uint32(len(list))
					at[i] = x
					list = append(list, i)
				}
				v.index[k] = x
			}
			n = len(list)
		} else {
			for k, i := range v.index {
				if i != noVertex {
					v.index[k] = i - lo
				}
			}
		}
	}
	v.per = n
	nv := len(p.p.Varyings)
	v.stride = 4 + nv
	if v.point {
		v.stride++
	}
	j.stride = v.stride
	total := n * c.Instances
	if cap(j.verts) < total*v.stride {
		j.verts = make([]float32, total*v.stride)
	}
	j.verts = j.verts[:total*v.stride]
	v.verts = j.verts
	vs := p.vs
	u := vs.prepare(&j.env, nil)
	batches := (total + lanes - 1) / lanes
	step := max(1, 512/lanes)
	ran := make([]bool, len(d.workers))
	index := map[*worker]int{}
	for i, w := range d.workers {
		index[w] = i
	}
	d.parallel(batches, step, func(w *worker, b int) {
		if i := index[w]; !ran[i] {
			ran[i] = true
			w.use(vs, &j.env, u)
		}
		w.vertexBatch(c, vs, v, first, list, b*lanes, min(lanes, total-b*lanes))
	})
	return v
}

func readIndices(c *gpu.Draw) []uint32 {
	b := c.Index.Bytes()
	out := make([]uint32, c.Count)
	size := c.IndexType.Size()
	b = b[min(c.First, len(b)):]
	n := min(c.Count, len(b)/size)
	switch c.IndexType {
	case gpu.UnsignedByte:
		for i := range out[:n] {
			if out[i] = uint32(b[i]); c.Restart && b[i] == 0xff {
				out[i] = noVertex
			}
		}
	case gpu.UnsignedShort:
		for i := range out[:n] {
			x := binary.LittleEndian.Uint16(b[2*i:])
			if out[i] = uint32(x); c.Restart && x == 0xffff {
				out[i] = noVertex
			}
		}
	default:
		for i := range out[:n] {
			out[i] = binary.LittleEndian.Uint32(b[4*i:])
		}
	}
	return out
}

// vertexBatch shades n vertices from the at'th on: of every instance those
// of a range, or of list.
func (w *worker) vertexBatch(c *gpu.Draw, vs *code, v *vertexRun, first int, list []uint32, at, n int) {
	g := (n + 3) / 4
	var vertex, instance [lanes]int32
	for i := range n {
		k := at + i
		vertex[i], instance[i] = int32(k%v.per), int32(k/v.per)+v.base
		if list != nil {
			vertex[i] = int32(list[vertex[i]])
		} else {
			vertex[i] += int32(first)
		}
	}
	for i := n; i < 4*g; i++ {
		vertex[i], instance[i] = vertex[n-1], instance[n-1]
	}
	for _, in := range vs.inputs {
		r := &w.r[in.reg]
		switch in.from {
		case inVertexID:
			for i := range 4 * g {
				r[i/4][i%4] = uint32(vertex[i])
			}
			continue
		case inInstanceID:
			for i := range 4 * g {
				r[i/4][i%4] = uint32(instance[i])
			}
			continue
		}
		fetchAttrib(&c.Attribs[in.from/4], int(in.from%4), r, vertex[:4*g], instance[:4*g])
	}
	w.run(vs, g)
	o := &vs.out
	put := func(o operand, k int) {
		if o == noOperand {
			return
		}
		out := v.verts[at*v.stride+k:]
		if o < 0 {
			x := funbits(w.u[^o])
			for i := range n {
				out[i*v.stride] = x
			}
			return
		}
		r := w.r[o].f()
		for i := range n {
			out[i*v.stride] = r[i/4][i%4]
		}
	}
	for k, x := range o.position {
		put(x, k)
	}
	for k, x := range o.varyings {
		put(x, 4+k)
	}
	if v.point {
		put(o.pointSize, v.stride-1)
	}
}

// fetchAttrib reads component k of an attribute for each lane.
func fetchAttrib(a *gpu.Attrib, k int, r *reg, vertex, instance []int32) {
	if a.Buffer == nil {
		fill(r, a.Value[k], (len(vertex)+3)/4)
		return
	}
	b := a.Buffer.(*buffer).b
	missing := uint32(0)
	if k == 3 {
		if missing = 1; !a.Integer {
			missing = fbits(1)
		}
	}
	size := a.Type.Size()
	packed := a.Type >= gpu.Int2101010
	if k >= a.Size {
		fill(r, missing, (len(vertex)+3)/4)
		return
	}
	at := a.Offset
	if !packed {
		at += k * size
	}
	le := binary.LittleEndian
	if a.Type == gpu.Float && a.Divisor == 0 {
		for i, x := range vertex {
			p := at + int(x)*a.Stride
			v := uint32(0)
			if p >= 0 && p+4 <= len(b) {
				v = le.Uint32(b[p:])
			}
			r[i/4%groups][i%4] = v
		}
		return
	}
	for i, x := range vertex {
		if a.Divisor > 0 {
			x = instance[i] / int32(a.Divisor)
		}
		p := at + int(x)*a.Stride
		v := uint32(0)
		if p >= 0 && p+size <= len(b) {
			v = component(a, b[p:], k)
		}
		r[i/4][i%4] = v
	}
}

func component(a *gpu.Attrib, b []byte, k int) uint32 {
	le := binary.LittleEndian
	var i int64
	var most float32
	signed := false
	switch a.Type {
	case gpu.Float:
		return le.Uint32(b)
	case gpu.HalfFloat:
		return fbits(shader.FloatFromHalf(le.Uint16(b)))
	case gpu.Byte:
		i, most, signed = int64(int8(b[0])), 127, true
	case gpu.UnsignedByte:
		i, most = int64(b[0]), 255
	case gpu.Short:
		i, most, signed = int64(int16(le.Uint16(b))), 32767, true
	case gpu.UnsignedShort:
		i, most = int64(le.Uint16(b)), 65535
	case gpu.Int:
		i, most, signed = int64(int32(le.Uint32(b))), 1<<31, true
	case gpu.UnsignedInt:
		i, most = int64(le.Uint32(b)), 1<<32
	default:
		v := le.Uint32(b) >> (10 * k)
		bits := 10
		if k == 3 {
			bits = 2
		}
		v &= 1<<bits - 1
		i, most = int64(v), float32(int(1)<<bits-1)
		if a.Type == gpu.Int2101010 {
			i = int64(int32(v<<(32-bits)) >> (32 - bits))
			most, signed = float32(int(1)<<(bits-1)-1), true
		}
	}
	if a.Integer {
		return uint32(i)
	}
	f := float32(i)
	if a.Normalized {
		if f /= most; signed {
			f = max(f, -1)
		}
	}
	return fbits(f)
}

// feedback writes the varyings of each primitive's vertices to buffers.
func (v *vertexRun) feedback(c *gpu.Draw, p *shader.Program) {
	per := map[gpu.Primitive]int{gpu.Points: 1, gpu.Lines: 2, gpu.Triangles: 3}[c.Mode]
	if per == 0 || v.index != nil {
		return
	}
	n := v.count / per * per * v.inst
	at := make([]int, len(c.Feedback.Buffers))
	interleaved := len(c.Feedback.Buffers) == 1
	for i := range n {
		inst, k := i/(v.count/per*per), i%(v.count/per*per)
		x := v.verts[(inst*v.per+k)*v.stride:]
		for f, out := range p.Feedback {
			b := f
			if interleaved {
				b = 0
			}
			r := c.Feedback.Buffers[b]
			data := r.Buffer.(*buffer).b
			for s := range out.Size * out.Type.Size() {
				val := float32(1)
				switch {
				case out.Special == "gl_Position":
					val = x[s]
				case out.Special != "":
					if v.point {
						val = x[v.stride-1]
					}
				default:
					val = x[4+out.Base+s]
				}
				if at[b]+4 <= r.Bytes && r.At+at[b]+4 <= len(data) {
					binary.LittleEndian.PutUint32(data[r.At+at[b]:], fbits(val))
				}
				at[b] += 4
			}
		}
	}
}
