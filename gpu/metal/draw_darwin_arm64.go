package metal

import (
	"fmt"
	"math"
	"runtime"
	"unsafe"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/gpu/shader"
)

type program struct {
	d *driver
	*resource
	linked                           *shader.Program
	locations                        []int // active attribute locations, including matrix columns
	vertex, fragment, capture, lines object
	pipelines                        cache[pipelineKey]
	flat                             bool
}

func (d *driver) NewProgram(linked *shader.Program) (gpu.Program, error) {
	return d.NewRenderProgram(linked, nil)
}

func (d *driver) NewRenderProgram(linked *shader.Program, state *gpu.PipelineState) (gpu.Program, error) {
	source, err := compileSource(linked, state)
	if err != nil {
		return nil, err
	}
	defer pool().drain()
	lib, err := d.device.library(source)
	if err != nil {
		return nil, err
	}
	defer lib.release()
	p := &program{d: d, linked: linked}
	p.resource = track(d, p)
	p.vertex = p.own(lib.send("newFunctionWithName:", nsString("vertexMain")))
	p.lines = p.own(lib.send("newFunctionWithName:", nsString("vertexLines")))
	p.fragment = p.own(lib.send("newFunctionWithName:", nsString("fragmentMain")))
	if p.vertex == 0 || p.lines == 0 || p.fragment == 0 {
		p.Free()
		return nil, fmt.Errorf("metal: missing shader entry point")
	}
	for _, v := range linked.Varyings[:linked.Interpolated] {
		p.flat = p.flat || v.Flat
	}
	for _, a := range linked.Attribs {
		if a.Location >= 0 {
			for col := range a.Type.Cols {
				p.locations = append(p.locations, a.Location+col)
			}
		}
	}
	if len(linked.Feedback) > 0 {
		fn := lib.send("newFunctionWithName:", nsString("capture"))
		defer fn.release()
		var e object
		p.capture = p.own(d.device.send("newComputePipelineStateWithFunction:error:", fn, object(unsafe.Pointer(&e))))
		if p.capture == 0 {
			p.Free()
			return nil, metalError("transform feedback", e)
		}
	}
	return p, nil
}

// drawData matches Draw in prelude.metal. The same vertex code is used by
// the render and transform feedback entry points.
type drawData struct {
	first, count, capture, stride uint32
	attr                          [16]struct {
		offset, stride, divisor, code uint32
		value                         [4]uint32
	}
	width, height, complete uint32
	_                       uint32
}

type bindings struct {
	data               drawData
	attrs              [16]*buffer
	textures, samplers [32]object
	words              staging // for uniforms too large for setBytes
}

func (d *driver) bindings(c *gpu.Draw, p *program) *bindings {
	b := &bindings{}
	for _, loc := range p.locations {
		a := c.Attribs[loc]
		v := &b.data.attr[loc]
		if a.Buffer == nil {
			v.value = a.Value
			continue
		}
		b.attrs[loc] = a.Buffer.(*buffer)
		v.offset, v.stride, v.divisor = uint32(a.Offset), uint32(a.Stride), uint32(a.Divisor)
		v.code = attributeCode(a)
	}
	for i, s := range p.linked.Samplers {
		b.textures[i], b.samplers[i] = d.sample(c.Textures[i], s.Type)
		if c.Textures[i].Texture != nil {
			b.data.complete |= 1 << i
		}
	}
	if n := 4 * len(c.Uniforms); n > 4096 {
		d.transient += n
		b.words = d.stage(n)
		copy(b.words.bytes(n), unsafe.Slice((*byte)(unsafe.Pointer(&c.Uniforms[0])), n))
	}
	return b
}

// Metal's compute, vertex and fragment encoders use the same argument
// layouts with different selector names.
type stage struct {
	buffer, bytes, texture, sampler string
}

var (
	vertexStage   = stage{"setVertexBuffer:offset:atIndex:", "setVertexBytes:length:atIndex:", "setVertexTexture:atIndex:", "setVertexSamplerState:atIndex:"}
	fragmentStage = stage{"setFragmentBuffer:offset:atIndex:", "setFragmentBytes:length:atIndex:", "setFragmentTexture:atIndex:", "setFragmentSamplerState:atIndex:"}
	computeStage  = stage{"setBuffer:offset:atIndex:", "setBytes:length:atIndex:", "setTexture:atIndex:", "setSamplerState:atIndex:"}
)

func (b *bindings) bind(enc object, s stage, c *gpu.Draw, p *program) {
	frag := s == fragmentStage
	if !frag {
		enc.send(s.bytes, object(unsafe.Pointer(&b.data)), object(unsafe.Sizeof(b.data)), drawSlot)
		for _, loc := range p.locations {
			if buf := b.attrs[loc]; buf != nil {
				enc.send(s.buffer, buf.use(), 0, object(loc))
			} else {
				// Constant attributes still need a valid buffer binding.
				enc.send(s.bytes, object(unsafe.Pointer(&b.data.attr[loc].value)), 16, object(loc))
			}
		}
	}
	if b.words.object != 0 {
		enc.send(s.buffer, b.words.object, 0, uniformSlot)
	} else if len(c.Uniforms) > 0 {
		enc.send(s.bytes, object(unsafe.Pointer(&c.Uniforms[0])), object(len(c.Uniforms)*4), uniformSlot)
	}
	slot := object(blockSlot)
	for i, block := range p.linked.Blocks {
		if active(frag, block.Vertex, block.Fragment) {
			r := c.Blocks[i]
			buf := r.Buffer.(*buffer)
			enc.send(s.buffer, buf.use(), object(r.At), slot)
			if block.Writable {
				buf.written = buf.d.serial
			}
			slot++
		}
	}
	slot = 0
	for i, t := range p.linked.Samplers {
		if active(frag, t.Vertex, t.Fragment) {
			enc.send(s.texture, b.textures[i], slot)
			enc.send(s.sampler, b.samplers[i], slot)
			slot++
		}
	}
}

// Transform feedback operates on complete primitives, before clipping or
// the transform from GL to Metal clip space. With separate outputs use a
// dispatch per output, keeping the full set of vertex/UBO slots available.
func (d *driver) capture(c *gpu.Draw, p *program, b *bindings) {
	per := map[gpu.Primitive]int{gpu.Points: 1, gpu.Lines: 2, gpu.Triangles: 3}[c.Mode]
	if per == 0 || c.Count < per || p.capture == 0 {
		return
	}
	count := c.Count / per * per
	b.data.first, b.data.count = uint32(c.First), uint32(count)
	grid, group := triple{object(count * c.Instances), 1, 1}, triple{64, 1, 1}
	d.end()
	enc := d.commands().send("computeCommandEncoder")
	enc.send("setComputePipelineState:", p.capture)
	for i, r := range c.Feedback.Buffers {
		if len(c.Feedback.Buffers) > 1 {
			b.data.capture = uint32(i + 1)
		}
		b.bind(enc, computeStage, c, p)
		buf := r.Buffer.(*buffer)
		buf.written = d.serial
		enc.send("setBuffer:offset:atIndex:", buf.id, object(r.At), feedbackSlot)
		enc.send("dispatchThreads:threadsPerThreadgroup:", object(unsafe.Pointer(&grid)), object(unsafe.Pointer(&group)))
	}
	enc.send("endEncoding")
}

func (p *program) Free() { p.d.drainDraws(); p.resource.Free() }

func (d *driver) encode(c *gpu.Draw, stride uint32, args *buffer, offset int) {
	defer runtime.KeepAlive(c)
	defer pool().drain()
	defer d.batch()
	p := c.Program.(*program)
	b := d.bindings(c, p)
	b.data.stride = stride
	if b.words.object != 0 {
		defer d.recycle(b.words)
	}
	if c.Feedback != nil {
		d.capture(c, p, b)
	}
	if c.Discard || c.Cull == gpu.CullBoth && c.Mode >= gpu.Triangles {
		return
	}
	t := target(c.Target)
	s := clip(c.Scissor, t.w, t.h)
	v := c.Viewport
	if s.W == 0 || s.H == 0 || v.W <= 0 || v.H <= 0 {
		return
	}
	// A viewport may be arbitrarily far offscreen. Only point primitives
	// can extend more than a pixel past its edges.
	if v.X+v.W < -512 || v.Y+v.H < -512 || v.X > t.w+512 || v.Y > t.h+512 {
		return
	}
	lines := t.samples > 1 && c.Mode >= gpu.Lines && c.Mode <= gpu.LineStrip
	var g geometry
	if args == nil {
		g = d.geometry(c, p.flat && !lines && !c.FirstProvoking, lines)
		if g.temporary != 0 {
			defer g.temporary.release()
		}
		if g.count == 0 {
			return
		}
	}
	key := pipelineKey{formats: t.formats(), lines: lines}
	vertex := p.vertex
	if lines {
		vertex = p.lines
		b.data.width, b.data.height = uint32(v.W), uint32(v.H)
		b.data.count = uint32(g.count / 2)
	}
	for i, a := range t.color {
		if a.p == nil {
			continue
		}
		key.blend[i].Write = allChannels
		if i < len(c.Blend) {
			key.blend[i] = c.Blend[i]
		}
	}
	pipeline := p.pipelines[key]
	if pipeline == 0 {
		pipeline = p.pipelines.put(p.resource, key, d.pipeline(key, vertex, p.fragment))
	}
	enc := d.pass(t, nil, c.Samples)
	enc.send("setRenderPipelineState:", pipeline)
	b.bind(enc, vertexStage, c, p)
	b.bind(enc, fragmentStage, c, p)
	mask := uint32(math.MaxUint32)
	if c.SampleCoverage && t.samples > 1 {
		n := int(min(max(c.CoverageValue, 0), 1)*float32(t.samples) + .5)
		mask = 1<<n - 1
		if c.CoverageInvert {
			mask = ^mask
		}
	}
	coverage := [4]uint32{mask &^ c.MaskOut, 0, b.data.complete}
	if c.AlphaToCoverage && t.samples > 1 {
		coverage[1] = uint32(t.samples + 1)
	}
	enc.send("setFragmentBytes:length:atIndex:", object(unsafe.Pointer(&coverage)), object(unsafe.Sizeof(coverage)), drawSlot)
	enc.region(v, c.DepthRange, s)
	// Y is reflected in the vertex shader, reversing the winding.
	enc.send("setFrontFacingWinding:", flag(c.FrontCW))
	cull := c.Cull
	off := c.PolygonOffset
	if c.Mode < gpu.Triangles {
		cull = gpu.CullNone
		off = [2]float32{}
	}
	enc.send("setCullMode:", object(cull))
	enc.floats("setDepthBias:slopeScale:clamp:", off[1], off[0], 0)
	enc.floats("setBlendColorRed:green:blue:alpha:", c.BlendColor[:]...)
	k := depthStencil{compare: gpu.Always}
	if c.DepthTest && t.depth.p != nil {
		k.compare, k.write = c.DepthFunc, c.DepthWrite
	}
	if c.Stencil && t.stencil.p != nil {
		k.stencil, k.front, k.back = true, c.Front, c.Back
	}
	d.test(enc, k)
	if args != nil {
		enc.send("drawIndexedPrimitives:indexType:indexBuffer:indexBufferOffset:indirectBuffer:indirectBufferOffset:",
			3, flag(c.IndexType == gpu.UnsignedInt), c.Index.(*buffer).use(), object(c.First), args.use(), object(offset))
	} else if lines {
		enc.send("setFrontFacingWinding:", 1)
		enc.send("setVertexBuffer:offset:atIndex:", g.temporary, 0, feedbackSlot)
		enc.send("drawPrimitives:vertexStart:vertexCount:instanceCount:", 4, 0, 4, object(c.Instances)*g.count/2)
	} else {
		g.draw(enc, c.Instances)
	}
	// pass counted one draw. Count the other WebGL draws in this group
	// too, so the GPU can start while the page builds the next group.
	if stride != 0 {
		d.work += c.Instances - 1
	}
	if c.Samples != nil {
		d.end()
	}
}
