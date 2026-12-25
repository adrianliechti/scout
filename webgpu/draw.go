package webgpu

import (
	"encoding/binary"
	"math"

	"github.com/adrianliechti/scout/gpu"
)

func (p *Pass) SetVertexBuffer(slot int, b BufferBinding) {
	if !p.active() {
		return
	}
	if slot < 0 || slot >= len(p.vertices) {
		p.e.fail("vertex buffer slot out of range")
		return
	}
	if b.Buffer != nil {
		if !p.useBuffer(b.Buffer, Vertex, false) {
			return
		}
		if b.Offset%4 != 0 || !contains(b.Buffer.Size, b.Offset, b.Size) {
			p.e.fail("invalid vertex buffer range")
			return
		}
	}
	p.vertices[slot] = b
}

func (p *Pass) SetIndexBuffer(b BufferBinding, format string) {
	if !p.active() || !p.useBuffer(b.Buffer, Index, false) {
		return
	}
	if format != "uint16" && format != "uint32" || b.Offset%2 != 0 || format == "uint32" && b.Offset%4 != 0 || !contains(b.Buffer.Size, b.Offset, b.Size) {
		p.e.fail("invalid index buffer format or range")
		return
	}
	p.index, p.indexFormat = b, format
}
func (p *Pass) SetViewport(r gpu.Rect, near, far float32) {
	if !p.active() {
		return
	}
	t := p.state.target
	if t == nil || !contains(t.W, r.X, r.W) || !contains(t.H, r.Y, r.H) || near < 0 || near > 1 || far < 0 || far > 1 || near > far {
		p.e.fail("invalid viewport")
		return
	}
	p.state.viewport, p.state.depth = r, [2]float32{near, far}
}
func (p *Pass) SetScissorRect(r gpu.Rect) {
	if !p.active() {
		return
	}
	t := p.state.target
	if t == nil || !contains(t.W, r.X, r.W) || !contains(t.H, r.Y, r.H) {
		p.e.fail("invalid scissor rect")
		return
	}
	p.state.scissor = r
}
func (p *Pass) SetBlendConstant(color [4]float32) {
	if p.active() {
		p.state.blend = color
	}
}
func (p *Pass) SetStencilReference(ref int) {
	if p.active() {
		p.state.stencil = uint8(ref)
	}
}

type DrawArgs struct {
	Indexed                                            bool
	Count, Instances, First, BaseVertex, FirstInstance int
	Indirect                                           *Buffer
	Offset                                             int
}

// draw captures all the immutable state the driver will use. Indirect
// counts and index values are checked on the queue timeline, before they
// can contribute to a native vertex fetch address.
type draw struct {
	args      DrawArgs
	pipeline  *Pipeline
	bindings  *gpu.Dispatch
	vertices  [MaxVertexBuffers]BufferBinding
	index     BufferBinding
	indexType gpu.ComponentType
}

func (p *Pass) Draw(args DrawArgs) {
	if p.compute {
		p.e.fail("draw requires a render pass")
		return
	}
	r := p.bindings()
	if r == nil {
		return
	}
	x := &draw{args: args, pipeline: p.pipeline, bindings: r, vertices: p.vertices, index: p.index, indexType: gpu.UnsignedShort}
	if p.indexFormat == "uint32" {
		x.indexType = gpu.UnsignedInt
	}
	if args.Indexed {
		if x.index.Buffer == nil {
			p.e.fail("drawIndexed requires an index buffer")
			return
		}
		desc := x.pipeline.render
		if (desc.Topology == gpu.LineStrip || desc.Topology == gpu.TriangleStrip) && desc.StripIndexFormat != p.indexFormat {
			p.e.fail("index format does not match stripIndexFormat")
			return
		}
	}
	for _, a := range x.pipeline.attrs {
		if x.vertices[a.slot].Buffer == nil {
			p.e.fail("missing vertex buffer")
			return
		}
	}
	if args.Indirect != nil {
		n := 4
		if args.Indexed {
			n++
		}
		if !p.indirect(args.Indirect, args.Offset, n) {
			return
		}
	} else if !x.valid(args) {
		p.e.fail("invalid draw count or buffer range")
		return
	}
	if p.bundle != nil {
		p.bundle.draws = append(p.bundle.draws, x.run)
	} else {
		state := p.state
		p.e.add(func() { x.run(state) })
	}
}

func (x *draw) valid(a DrawArgs) bool {
	if min(a.Count, a.Instances, a.First, a.FirstInstance) < 0 || a.Count > 1<<24/max(a.Instances, 1) || a.Instances > 1<<24 || a.First > math.MaxUint32 || a.FirstInstance > math.MaxUint32 {
		return false
	}
	if a.Indexed && !contains(x.index.Size/x.indexType.Size(), a.First, a.Count) {
		return false
	}
	if a.Count == 0 || a.Instances == 0 {
		return true
	}
	for _, v := range x.pipeline.attrs {
		last := a.FirstInstance + a.Instances - 1
		if v.Divisor == 0 {
			if a.Indexed {
				continue
			}
			last = a.First + a.Count - 1
		}
		if !contains(x.vertices[v.slot].Size, v.Offset+v.Stride*last, v.bytes) {
			return false
		}
	}
	return true
}

func (x *draw) run(state drawState) {
	a := x.args
	if a.Indirect != nil {
		b := a.Indirect.buf.Bytes()[a.Offset:]
		word := func(i int) int { return int(binary.LittleEndian.Uint32(b[4*i:])) }
		a.Count, a.Instances, a.First = word(0), word(1), word(2)
		a.FirstInstance = word(3)
		if a.Indexed {
			a.BaseVertex, a.FirstInstance = int(int32(word(3))), word(4)
		}
		if a.FirstInstance != 0 && !x.pipeline.device.IndirectFirstInstance || !x.valid(a) {
			return
		}
	}
	if a.Count == 0 || a.Instances == 0 || state.scissor.W == 0 || state.scissor.H == 0 || state.viewport.W == 0 || state.viewport.H == 0 {
		return
	}
	p := x.pipeline
	d, desc := p.device.driver, p.render
	c := &gpu.Draw{
		Target: state.target, Program: p.program, Mode: desc.Topology, First: a.First, Count: a.Count, Instances: a.Instances,
		Uniforms: x.bindings.Uniforms, Blocks: x.bindings.Blocks, Textures: x.bindings.Textures,
		Viewport: state.viewport, Scissor: state.scissor, DepthRange: state.depth, FrontCW: !desc.FrontCW, Cull: desc.Cull, LineWidth: 1,
		PolygonOffset: desc.DepthBias, DepthTest: state.target.Depth.Texture != nil, DepthFunc: desc.DepthCompare, DepthWrite: desc.DepthWrite,
		Stencil: state.target.Stencil.Texture != nil, Front: desc.StencilFront, Back: desc.StencilBack,
		Blend: desc.Blend, BlendColor: state.blend, AlphaToCoverage: desc.AlphaToCoverage, Samples: state.counter, MaskOut: ^desc.SampleMask,
		FirstProvoking: true,
	}
	c.Front.Ref, c.Back.Ref = state.stencil, state.stencil
	if a.Indexed {
		c.Index, c.IndexType = x.index.Buffer.buf, x.indexType
		c.First = x.index.Offset + a.First*x.indexType.Size()
		c.Restart = desc.StripIndexFormat != ""
		data := c.Index.Bytes()[c.First:]
		var adjusted []byte
		if a.BaseVertex != 0 {
			adjusted = make([]byte, 4*a.Count)
		}
		low, high := uint32(math.MaxUint32), uint32(0)
		for i := range a.Count {
			var k, marker uint32
			if c.IndexType == gpu.UnsignedShort {
				k, marker = uint32(binary.LittleEndian.Uint16(data[2*i:])), math.MaxUint16
			} else {
				k, marker = binary.LittleEndian.Uint32(data[4*i:]), math.MaxUint32
			}
			if c.Restart && k == marker {
				k = math.MaxUint32
			} else {
				n := int(k) + a.BaseVertex
				if n < 0 || n >= math.MaxUint32 {
					return
				}
				k = uint32(n)
				low, high = min(low, k), max(high, k)
			}
			if adjusted != nil {
				binary.LittleEndian.PutUint32(adjusted[4*i:], k)
			}
		}
		if low > high {
			return
		}
		c.IndexMin, c.IndexMax = low, high
		for _, v := range p.attrs {
			if v.Divisor == 0 && !contains(x.vertices[v.slot].Size, v.Offset+int(high)*v.Stride, v.bytes) {
				return
			}
		}
		if adjusted != nil {
			buf := d.NewBuffer()
			defer buf.Free()
			buf.Resize(len(adjusted))
			buf.Write(0, adjusted)
			c.First, c.Index, c.IndexType = 0, buf, gpu.UnsignedInt
		}
	}
	c.Attribs = make([]gpu.Attrib, MaxAttributes)
	for _, v := range p.attrs {
		b := x.vertices[v.slot]
		attr := v.Attrib
		attr.Buffer, attr.Offset = b.Buffer.buf, b.Offset+v.Offset
		if attr.Divisor > 0 {
			attr.Offset += attr.Stride * a.FirstInstance
		}
		c.Attribs[v.location] = attr
	}
	if u := desc.Vertex.FirstInstance; u != nil {
		c.Uniforms[p.linked.Slot(u)] = uint32(a.FirstInstance)
	}
	d.Draw(c)
}
