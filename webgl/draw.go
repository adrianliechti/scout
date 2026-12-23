package webgl

import (
	"math"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/adrianliechti/scout/webgl/gl"
	"github.com/adrianliechti/scout/webgl/glsl"
)

// TransformFeedback is a WebGLTransformFeedback.
type TransformFeedback struct {
	Object
	bufs           []indexedBuffer
	active, paused bool
	mode           uint32
	program        *ProgramObject
	vertices       int // written so far
	everBound      bool
}

// Query is a WebGLQuery.
type Query struct {
	Object
	target  uint32
	counter Counter
	turn    int // when it ended; its result comes later
	active  bool
	ended   bool
}

// Sync is a WebGLSync.
type Sync struct {
	Object
	turn int
}

// drawSerials counts the draws of all contexts (see Draw.Serial).
var drawSerials atomic.Uint64

// lastDraw is what DrawAgain compares with: a drawElements, or drawArrays,
// that Context.draw still has everything of.
type lastDraw struct {
	ok       bool
	elements bool
	args     [4]float64
	drew     bool // since Begin
}

// Begin and End are around every function of the page's that may change the
// context's state, other than DrawAgain and SetFloats, for DrawAgain to know
// about it. The functions may be nested, as arguments' conversions can call
// others.
func (c *Context) Begin(fn string) {
	c.Call = fn
	c.last.drew = false
}

func (c *Context) End() {
	// Any function but one that drew last may have changed the state, also
	// after another that it called drew.
	if !c.last.drew {
		c.last.ok = false
	}
	c.last.drew = false
}

// DrawAgain is drawElements, or drawArrays, right after the same with the
// same arguments, but for calls of SetFloats: nothing has to be checked
// again. It reports whether it is that. If not, nothing has changed.
func (c *Context) DrawAgain(elements bool, args [4]float64) bool {
	if l := &c.last; !l.ok || c.lost || l.elements != elements || l.args != args {
		return false
	}
	if c.Call = "drawArrays"; elements {
		c.Call = "drawElements"
	}
	c.touch()
	c.drv.Draw(&c.draw)
	return true
}

// drew notes a draw for DrawAgain.
func (c *Context) drew(elements bool, args [4]float64) {
	if c.draw.Feedback == nil && !c.draw.Discard {
		c.last = lastDraw{ok: true, elements: elements, args: args, drew: true}
	}
}

func (c *Context) DrawArrays(mode uint32, first, count, instances int32, instanced bool) {
	fn := "drawArrays"
	if instanced {
		fn = "drawArraysInstanced"
	}
	if c.lost || !c.drawMode(fn, mode) {
		return
	}
	if first < 0 || count < 0 || instances < 0 {
		c.fail(gl.INVALID_VALUE, fn, "first, count or instances < 0")
		return
	}
	if instanced && !c.instanced(fn) || !c.prepare(fn, mode, count, instances) || count == 0 || instances == 0 {
		return
	}
	if int64(first)+int64(count) > c.inputs.vertices || int64(instances) > c.inputs.instances {
		c.fail(gl.INVALID_OPERATION, fn, "Vertex buffer is not big enough for the draw call")
		return
	}
	d := &c.draw
	d.First, d.Count, d.Instances, d.Index, d.Restart = int(first), int(count), int(instances), nil, false
	if c.submit(fn) && !instanced {
		c.drew(false, [4]float64{float64(mode), float64(first), float64(count)})
	}
}

func (c *Context) DrawElements(mode uint32, count int32, kind uint32, at int64, instances int32, fn string) {
	if c.lost || !c.drawMode(fn, mode) {
		return
	}
	var t ComponentType
	switch kind {
	case gl.UNSIGNED_BYTE:
		t = UnsignedByte
	case gl.UNSIGNED_SHORT:
		t = UnsignedShort
	case gl.UNSIGNED_INT:
		if !c.V2 && !c.exts["OES_element_index_uint"] {
			c.badEnum(fn, "type")
			return
		}
		t = UnsignedInt
	default:
		c.badEnum(fn, "type")
		return
	}
	switch {
	case count < 0 || instances < 0 || at < 0:
		c.fail(gl.INVALID_VALUE, fn, "count, instances or offset < 0")
		return
	case at&int64(t.Size()-1) != 0:
		c.fail(gl.INVALID_OPERATION, fn, "offset not a multiple of the type's size")
		return
	}
	if strings.HasPrefix(fn, "drawElementsInstanced") && !c.instanced(fn) {
		return
	}
	if !c.prepare(fn, mode, count, instances) {
		return
	}
	if c.feedback.active && !c.feedback.paused {
		c.fail(gl.INVALID_OPERATION, fn, "transform feedback is active and not paused")
		return
	}
	b := c.vao.index
	if b == nil || b.drv == nil {
		if count > 0 || b == nil {
			c.fail(gl.INVALID_OPERATION, fn, "no ELEMENT_ARRAY_BUFFER bound")
		}
		return
	}
	if count == 0 || instances == 0 {
		return
	}
	if at > int64(b.size)-int64(count)*int64(t.Size()) {
		c.fail(gl.INVALID_OPERATION, fn, "Insufficient buffer size")
		return
	}
	r := b.vertices(indexUse{int(at), int(count), t, c.V2})
	if r.min > r.max {
		return
	}
	if int64(r.max)+1 > c.inputs.vertices || int64(instances) > c.inputs.instances {
		c.fail(gl.INVALID_OPERATION, fn, "Vertex buffer is not big enough for the draw call")
		return
	}
	d := &c.draw
	d.First, d.Count, d.Instances, d.Index, d.IndexType, d.Restart = int(at), int(count), int(instances), b.drv, t, c.V2
	d.IndexMin, d.IndexMax = r.min, r.max
	if c.submit(fn) && fn == "drawElements" {
		c.drew(true, [4]float64{float64(mode), float64(count), float64(kind), float64(at)})
	}
}

// DrawRangeElements is drawElements with a promise about the indices.
func (c *Context) DrawRangeElements(mode, start, end uint32, count int32, kind uint32, at int64) {
	const fn = "drawRangeElements"
	if !c.lost && end < start {
		c.fail(gl.INVALID_VALUE, fn, "end < start")
		return
	}
	c.DrawElements(mode, count, kind, at, 1, fn)
}

// instanced checks what only ANGLE_instanced_arrays asks for.
func (c *Context) instanced(fn string) bool {
	if c.V2 || c.program == nil {
		return true
	}
	for _, a := range c.program.linked.Attribs {
		if a.Location >= 0 && c.vao.attribs[a.Location].divisor == 0 {
			return true
		}
	}
	c.fail(gl.INVALID_OPERATION, fn, "At least one enabled attribute must have a divisor of 0.")
	return false
}

func (c *Context) drawMode(fn string, mode uint32) bool {
	if mode > gl.TRIANGLE_FAN {
		c.badEnum(fn, "draw mode")
		return false
	}
	return true
}

// prepare checks the state a draw needs, and gathers it for the driver.
func (c *Context) prepare(fn string, mode uint32, count, instances int32) bool {
	c.last.ok = false
	p := c.program
	if p == nil || !p.ok {
		c.fail(gl.INVALID_OPERATION, fn, "no valid shader program in use")
		return false
	}
	if !c.ready(fn) {
		return false
	}
	if c.caps.stencilTest {
		f, b := &c.front, &c.back
		if (f.write&0xff != b.write&0xff || f.read&0xff != b.read&0xff || stencilRef(f.ref) != stencilRef(b.ref)) && c.drawBits(gl.STENCIL_BITS) > 0 {
			c.fail(gl.INVALID_OPERATION, fn, "Stencil reference and mask values must be the same for front facing and back facing triangles.")
			return false
		}
	}
	if f := c.feedback; f.active && !f.paused {
		if f.program != p {
			c.fail(gl.INVALID_OPERATION, fn, "the program changed during transform feedback")
			return false
		}
		if mode != f.mode {
			c.fail(gl.INVALID_OPERATION, fn, "mode does not match the transform feedback's")
			return false
		}
	}
	d := &c.draw
	d.Program, d.Mode = p.drv, Primitive(mode)
	if !c.useAttribs(fn, p) || !c.useBlocks(fn, p) || !c.useTextures(fn, p) || !c.useOutputs(fn, p) || c.overwrites(fn, p) {
		return false
	}
	d.Uniforms = p.values
	if at := p.linked.DepthRange; at >= 0 {
		copy(p.values[at:], bitsOf(c.depthRange[0], c.depthRange[1], c.depthRange[1]-c.depthRange[0]))
	}
	return true
}

// overwrites refuses a draw that reads buffers bound for transform
// feedback, or that writes buffers bound for something else.
func (c *Context) overwrites(fn string, p *ProgramObject) bool {
	f := c.feedback
	if f.bufs[0].buf == nil && f.bufs[1].buf == nil && f.bufs[2].buf == nil && f.bufs[3].buf == nil {
		return false
	}
	for i := range p.linked.Attribs {
		a := &p.linked.Attribs[i]
		if a.Location < 0 {
			continue
		}
		for k := range a.Type.Cols {
			if v := &c.vao.attribs[a.Location+k]; v.on && c.torn(v.buf) {
				c.fail(gl.INVALID_OPERATION, fn, "It is undefined behavior to use a vertex buffer that is bound for transform feedback.")
				return true
			}
		}
	}
	for i := range p.linked.Blocks {
		if c.torn(c.uniformBufs[p.bindings[i]].buf) {
			c.fail(gl.INVALID_OPERATION, fn, "It is undefined behavior to use an uniform buffer that is bound for transform feedback.")
			return true
		}
	}
	if f.active && !f.paused {
		for i := range f.bufs {
			if c.torn(f.bufs[i].buf) {
				c.fail(gl.INVALID_OPERATION, fn, "A transform feedback buffer that would be written to is also bound to a non-transform-feedback target, which would cause undefined behavior.")
				return true
			}
		}
	}
	return false
}

func stencilRef(r int32) int32 { return max(0, min(r, 255)) }

// The driver attributes and their bounds are valid for one linked program
// until the vertex array, constant attributes or buffer sizes change.
type vertexInputs struct {
	program             *glsl.Program
	vertices, instances int64
}

func (c *Context) useAttribs(fn string, p *ProgramObject) bool {
	if c.inputs.program == p.linked {
		return true
	}
	// A failed validation may have already overwritten some attributes.
	c.inputs.program = nil
	limits := vertexInputs{program: p.linked, vertices: math.MaxInt64, instances: math.MaxInt64}
	d := &c.draw
	if d.Attribs == nil {
		d.Attribs = make([]Attrib, 16)
	}
	for i := range c.vao.attribs { // also of attributes the program doesn't use
		if v := &c.vao.attribs[i]; v.on && v.buf == nil {
			c.fail(gl.INVALID_OPERATION, fn, "no buffer is bound to enabled attribute")
			return false
		}
	}
	for i := range p.linked.Attribs {
		a := &p.linked.Attribs[i]
		want := uint32(gl.FLOAT)
		switch a.Type.Basic {
		case glsl.Int:
			want = gl.INT
		case glsl.Uint:
			want = gl.UNSIGNED_INT
		}
		if a.Location < 0 {
			continue // gl_VertexID, gl_InstanceID
		}
		for k := range a.Type.Cols {
			at := a.Location + k
			v := &c.vao.attribs[at]
			out := &d.Attribs[at]
			if !v.on {
				if c.values[at].kind != want {
					c.fail(gl.INVALID_OPERATION, fn, "Vertex shader input type does not match the type of the bound vertex attribute")
					return false
				}
				*out = Attrib{Value: c.values[at].v}
				continue
			}
			have := uint32(gl.FLOAT)
			if v.integer {
				if have = gl.INT; v.kind == gl.UNSIGNED_BYTE || v.kind == gl.UNSIGNED_SHORT || v.kind == gl.UNSIGNED_INT {
					have = gl.UNSIGNED_INT
				}
			}
			if have != want {
				c.fail(gl.INVALID_OPERATION, fn, "Vertex shader input type does not match the type of the bound vertex attribute")
				return false
			}
			t := componentTypes[v.kind]
			*out = Attrib{Buffer: v.buf.drv, Offset: int(v.offset), Stride: v.stride, Size: v.size, Type: t, Normalized: v.normalized, Integer: v.integer, Divisor: v.divisor}
			if out.Buffer == nil { // it has no data
				out.Buffer = c.nothing()
			}
			size := t.Size()
			if t != Int2101010 && t != UnsignedInt2101010 {
				size *= v.size
			}
			if out.Stride == 0 {
				out.Stride = size
			}
			// Count complete elements, including a final one with no
			// trailing padding. A divisor repeats each for that many instances.
			var n int64
			if remaining := int64(v.buf.size) - v.offset; remaining >= int64(size) {
				n = 1 + (remaining-int64(size))/int64(out.Stride)
			}
			if v.divisor == 0 {
				limits.vertices = min(limits.vertices, n)
			} else {
				limits.instances = min(limits.instances, n*int64(v.divisor))
			}
		}
	}
	c.inputs = limits
	return true
}

// nothing is an empty buffer.
func (c *Context) nothing() Buffer {
	if c.empty == nil {
		c.empty = c.drv.NewBuffer()
		c.empty.Resize(0)
	}
	return c.empty
}

func (c *Context) useBlocks(fn string, p *ProgramObject) bool {
	c.blocks = c.blocks[:0]
	for i := range p.linked.Blocks {
		b := c.uniformBufs[p.bindings[i]].span()
		if b.Buffer == nil {
			c.fail(gl.INVALID_OPERATION, fn, "It is undefined behaviour to use a uniform buffer that is too small.")
			return false
		}
		if b.Bytes < p.linked.Blocks[i].Size {
			c.fail(gl.INVALID_OPERATION, fn, "It is undefined behaviour to use a uniform buffer that is too small.")
			return false
		}
		c.blocks = append(c.blocks, b)
	}
	c.draw.Blocks = c.blocks
	return true
}

func kindOfSampler(d glsl.Dim) Kind {
	switch d {
	case glsl.DimCube:
		return TextureCube
	case glsl.Dim3D:
		return Texture3D
	case glsl.Dim2DArray:
		return Texture2DArray
	}
	return Texture2D
}

func shaderType(f *texFormat) glsl.Basic {
	return [...]glsl.Basic{ClassFloat: glsl.Float, ClassInt: glsl.Int, ClassUint: glsl.Uint}[f.drv.Info().Class]
}

func (c *Context) useTextures(fn string, p *ProgramObject) bool {
	l := p.linked
	if p.dirty { // two samplers of different types can't read one unit
		p.dirty, p.conflict = false, false
		seen := map[uint32]*glsl.Type{}
		for _, s := range l.Samplers {
			u := p.values[s.Word]
			if t := seen[u]; t != nil && t != s.Type {
				p.conflict = true
			}
			seen[u] = s.Type
		}
	}
	if p.conflict {
		c.fail(gl.INVALID_OPERATION, fn, "Two textures of different types use the same sampler location.")
		return false
	}
	c.textures = c.textures[:0]
	for _, s := range l.Samplers {
		u := &c.units[p.values[s.Word]]
		t := u.tex[kindOfSampler(s.Type.Dim)]
		if t == nil {
			c.textures = append(c.textures, TextureUse{})
			continue
		}
		params := &t.SamplerParams
		if u.sampler != nil {
			params = &u.sampler.SamplerParams
		}
		use := t.use(params)
		if use.Texture != nil {
			if c.attached(t) {
				c.fail(gl.INVALID_OPERATION, fn, "Feedback loop formed between Framebuffer and active Texture.")
				return false
			}
			if c.V2 && (shaderType(t.image(0, t.baseLevel()).f) != s.Type.Of || s.Type.Shadow != use.Sampler.Compare) {
				c.fail(gl.INVALID_OPERATION, fn, "Mismatch between texture format and sampler type (signed/unsigned/float/shadow).")
				return false
			}
		}
		c.textures = append(c.textures, use)
	}
	c.draw.Textures = c.textures
	return true
}

// attached tells whether the framebuffer has a texture's level that can be
// sampled.
func (c *Context) attached(t *TextureObject) bool {
	f := c.drawFB
	if f == nil {
		return false
	}
	in := func(a *attachment) bool {
		return a.tex == t && a.level >= t.baseLevel() && a.level <= t.last()
	}
	for i, b := range f.drawBuffers {
		if b != gl.NONE && i < len(f.colors) && in(&f.colors[i]) {
			return true
		}
	}
	d, s := f.depths()
	return in(d) && (c.caps.depthTest && c.depthMask || !c.V2) || in(s) && (c.caps.stencilTest || !c.V2)
}

func (c *Context) useOutputs(fn string, p *ProgramObject) bool {
	if c.caps.discard {
		return true
	}
	for i, f := range c.drawFormats() {
		if f == nil {
			continue
		}
		switch have := p.outputs[i]; {
		case have == glsl.Void:
			if b := &c.blend[i]; b.r || b.g || b.b || b.a {
				if c.V2 {
					c.fail(gl.INVALID_OPERATION, fn, "Active draw buffers with missing fragment shader outputs.")
					return false
				}
			}
		case have != shaderType(f):
			c.fail(gl.INVALID_OPERATION, fn, "Fragment shader output type does not match the bound framebuffer attachment type.")
			return false
		}
		if c.blend[i].on && (f.drv == R32F || f.drv == RG32F || f.drv == RGBA32F) && !c.exts["EXT_float_blend"] {
			c.fail(gl.INVALID_OPERATION, fn, "GL_EXT_float_blend extension not enabled.")
			return false
		}
	}
	return true
}

// blending makes the driver's state of all draw buffers'.
func (c *Context) blending(forms []*texFormat) []BlendState {
	if c.blends == nil {
		c.blends = make([]BlendState, maxDrawBuffers)
		ops := map[uint32]BlendOp{gl.FUNC_ADD: BlendAdd, gl.FUNC_SUBTRACT: BlendSubtract, gl.FUNC_REVERSE_SUBTRACT: BlendReverseSubtract, gl.MIN: BlendMin, gl.MAX: BlendMax}
		for i := range c.blends {
			b := &c.blend[i]
			c.blends[i] = BlendState{Enabled: b.on, Src: factors[b.src], Dst: factors[b.dst], SrcA: factors[b.srcA], DstA: factors[b.dstA], Op: ops[b.eq], OpA: ops[b.eqA], Write: [4]bool{b.r, b.g, b.b, b.a}}
		}
	}
	for i, f := range forms {
		if f == nil {
			continue
		}
		b := &c.blends[i]
		b.Write[3] = c.blend[i].a && !f.opaque
		if f.ints() {
			b.Enabled = false
		} else {
			b.Enabled = c.blend[i].on
		}
	}
	return c.blends[:len(forms)]
}

func (c *Context) side(s *stencilSide) StencilState {
	return StencilState{Func: Func(s.fn - gl.NEVER), Ref: uint8(stencilRef(s.ref)), ReadMask: uint8(s.read), WriteMask: uint8(s.write),
		Fail: stencilOps[s.fail], DepthFail: stencilOps[s.zfail], Pass: stencilOps[s.ok]}
}

// watchdog is how many vertices a draw may have. More would keep the page
// from doing anything else for long, and a browser's watchdog over the GPU
// takes the context away.
const watchdog = 1 << 28

// submit draws what prepare gathered. It reports whether it did.
func (c *Context) submit(fn string) bool {
	d := &c.draw
	d.Serial = drawSerials.Add(1)
	t := c.drawTarget()
	d.Target = t
	d.Viewport, d.DepthRange = c.viewport, c.depthRange
	d.Scissor = c.clearScissor(t)
	d.Cull = CullNone
	if c.caps.cullFace {
		switch c.cullFace {
		case gl.FRONT:
			d.Cull = CullFront
		case gl.BACK:
			d.Cull = CullBack
		case gl.FRONT_AND_BACK:
			d.Cull = CullBoth
		}
	}
	d.FrontCW, d.LineWidth = c.frontFace == gl.CW, min(c.lineWidth, max(c.info.Limits.LineWidth, 1))
	d.PolygonOffset = [2]float32{}
	if c.caps.polygonOffsetFill {
		d.PolygonOffset = c.offset
	}
	d.DepthTest, d.DepthFunc, d.DepthWrite = c.caps.depthTest && t.Depth.Texture != nil, Func(c.depthFunc-gl.NEVER), c.depthMask
	d.Stencil = c.caps.stencilTest && t.Stencil.Texture != nil
	if d.Stencil {
		d.Front, d.Back = c.side(&c.front), c.side(&c.back)
	}
	d.Blend, d.BlendColor = c.blending(c.drawFormats()), c.blendColor
	d.AlphaToCoverage, d.SampleCoverage = c.caps.alphaToCoverage, c.caps.sampleCoverage
	d.CoverageValue, d.CoverageInvert = c.coverage, c.invert
	d.Discard = c.caps.discard
	d.Samples = nil
	if q := c.queries[gl.ANY_SAMPLES_PASSED]; q != nil {
		d.Samples = &q.counter
	}
	d.Feedback = nil
	if f := c.feedback; f.active && !f.paused {
		if !c.capture(fn, f) {
			return false
		}
	}
	if !d.Discard {
		c.touch()
	}
	if d.Count > watchdog/d.Instances {
		c.Lose()
		if c.Hung != nil {
			c.Hung()
		}
		return false
	}
	c.drv.Draw(d)
	return true
}

// capture says where transform feedback puts a draw's vertices.
func (c *Context) capture(fn string, f *TransformFeedback) bool {
	d := &c.draw
	per := map[uint32]int{gl.POINTS: 1, gl.LINES: 2, gl.TRIANGLES: 3}[f.mode]
	n := d.Count / per * per * d.Instances
	l := f.program.linked
	sizes := []int{0}
	if f.program.separate {
		sizes = make([]int, len(l.Feedback))
	}
	for i, v := range l.Feedback {
		if !f.program.separate {
			i = 0
		}
		sizes[i] += 4 * v.Size * v.Type.Size()
	}
	out := &Feedback{}
	for i, s := range sizes {
		b := f.bufs[i].span()
		at := f.vertices * s
		if b.Buffer == nil || at+n*s > b.Bytes {
			c.fail(gl.INVALID_OPERATION, fn, "Not enough space in bound transform feedback buffers.")
			return false
		}
		b.At, b.Bytes = b.At+at, b.Bytes-at
		out.Buffers = append(out.Buffers, b)
	}
	f.vertices += n
	if q := c.queries[gl.TRANSFORM_FEEDBACK_PRIMITIVES_WRITTEN]; q != nil {
		q.counter.N += int64(n / per)
	}
	d.Feedback = out
	return true
}

// ---- transform feedback

func (c *Context) CreateTransformFeedback() *TransformFeedback {
	return &TransformFeedback{Object: Object{ctx: c}, bufs: make([]indexedBuffer, 4)}
}

func (c *Context) IsTransformFeedback(f *TransformFeedback) bool {
	return !c.lost && f != nil && f.ctx == c && !f.deleted && f.everBound
}

func (c *Context) DeleteTransformFeedback(f *TransformFeedback) {
	if !c.deletable("deleteTransformFeedback", f, f == nil) {
		return
	}
	if f.active {
		c.fail(gl.INVALID_OPERATION, "deleteTransformFeedback", "attempt to delete an active transform feedback object")
		return
	}
	f.deleted = true
	if c.feedback == f {
		c.feedback = c.feedback0
	}
}

func (c *Context) BindTransformFeedback(target uint32, f *TransformFeedback) {
	const fn = "bindTransformFeedback"
	if c.lost || !c.ownOrNil(fn, f, f == nil) {
		return
	}
	switch {
	case target != gl.TRANSFORM_FEEDBACK:
		c.badEnum(fn, "target")
		return
	case c.feedback.active && !c.feedback.paused:
		c.fail(gl.INVALID_OPERATION, fn, "transform feedback is active and not paused")
		return
	}
	if f == nil {
		f = c.feedback0
	}
	f.everBound = true
	c.feedback = f
}

func (c *Context) BeginTransformFeedback(mode uint32) {
	const fn = "beginTransformFeedback"
	if c.lost {
		return
	}
	f, p := c.feedback, c.program
	switch {
	case mode != gl.POINTS && mode != gl.LINES && mode != gl.TRIANGLES:
		c.badEnum(fn, "transform feedback primitive mode")
		return
	case f.active:
		c.fail(gl.INVALID_OPERATION, fn, "transform feedback is already active")
		return
	case p == nil:
		c.fail(gl.INVALID_OPERATION, fn, "no program object is active")
		return
	case len(p.linked.Feedback) == 0:
		c.fail(gl.INVALID_OPERATION, fn, "no program with varyings to capture")
		return
	}
	n := 1
	if p.separate {
		n = len(p.linked.Feedback)
	}
	for i := range n {
		if f.bufs[i].buf == nil {
			c.fail(gl.INVALID_OPERATION, fn, "not enough transform feedback buffers bound")
			return
		}
	}
	for i := range n {
		for k := range f.bufs {
			if k != i && f.bufs[k].buf == f.bufs[i].buf {
				c.fail(gl.INVALID_OPERATION, fn, "Transform feedback has a buffer bound to multiple outputs.")
				return
			}
		}
	}
	f.active, f.paused, f.mode, f.program, f.vertices = true, false, mode, p, 0
	c.capturers = append(c.capturers, f)
}

func (c *Context) EndTransformFeedback() {
	if c.lost {
		return
	}
	if !c.feedback.active {
		c.fail(gl.INVALID_OPERATION, "endTransformFeedback", "transform feedback is not active")
		return
	}
	c.feedback.active, c.feedback.paused, c.feedback.program = false, false, nil
	c.capturers = slices.DeleteFunc(c.capturers, func(f *TransformFeedback) bool { return f == c.feedback })
}

func (c *Context) PauseTransformFeedback(pause bool) {
	fn := "resumeTransformFeedback"
	if pause {
		fn = "pauseTransformFeedback"
	}
	f := c.feedback
	if c.lost {
		return
	}
	switch {
	case !pause && (f.program == nil || f.program != c.program):
		c.fail(gl.INVALID_OPERATION, fn, "the current program is not the same as when beginTransformFeedback was called")
		return
	case !pause && !f.paused:
		c.fail(gl.INVALID_OPERATION, fn, "transform feedback is not active or not paused")
		return
	case pause && !f.active:
		c.fail(gl.INVALID_OPERATION, fn, "transform feedback is not active")
		return
	case pause && f.paused:
		c.fail(gl.INVALID_OPERATION, fn, "transform feedback is already paused")
		return
	}
	f.paused = pause
}

// ---- queries and syncs

func (c *Context) CreateQuery() *Query { return &Query{Object: Object{ctx: c}} }

func (c *Context) IsQuery(q *Query) bool {
	return !c.lost && q != nil && q.ctx == c && !q.deleted && q.target != 0
}

func (c *Context) DeleteQuery(q *Query) {
	if c.deletable("deleteQuery", q, q == nil) {
		q.deleted = true
		for k, x := range c.queries {
			if x == q {
				delete(c.queries, k)
			}
		}
	}
}

func (c *Context) queryTarget(fn string, t uint32) (slot uint32, ok bool) {
	switch t {
	case gl.ANY_SAMPLES_PASSED, gl.ANY_SAMPLES_PASSED_CONSERVATIVE:
		return gl.ANY_SAMPLES_PASSED, true
	case gl.TRANSFORM_FEEDBACK_PRIMITIVES_WRITTEN:
		return t, true
	}
	c.badEnum(fn, "target")
	return 0, false
}

func (c *Context) BeginQuery(target uint32, q *Query) {
	const fn = "beginQuery"
	if c.lost || !c.own(fn, q, q == nil) {
		return
	}
	slot, ok := c.queryTarget(fn, target)
	if !ok {
		return
	}
	switch {
	case c.queries[slot] != nil:
		c.fail(gl.INVALID_OPERATION, fn, "a query is already active for target")
	case q.target != 0 && q.target != target:
		c.fail(gl.INVALID_OPERATION, fn, "query type does not match target")
	default:
		c.drv.Finish() // (what counts to it from before)
		q.target, q.counter, q.active = target, Counter{}, true
		c.queries[slot] = q
	}
}

func (c *Context) EndQuery(target uint32) {
	const fn = "endQuery"
	if c.lost {
		return
	}
	slot, ok := c.queryTarget(fn, target)
	if !ok {
		return
	}
	q := c.queries[slot]
	if q == nil || q.target != target {
		c.fail(gl.INVALID_OPERATION, fn, "target query is not active")
		return
	}
	q.active, q.ended, q.turn = false, true, c.turn
	c.nextTurn()
	delete(c.queries, slot)
}

func (c *Context) nextTurn() {
	if c.Later == nil {
		c.turn++
		return
	}
	at := c.turn
	c.Later(func() {
		if c.turn == at {
			c.turn++
		}
	})
}

func (c *Context) GetQuery(target, p uint32) any {
	const fn = "getQuery"
	if c.lost {
		return nil
	}
	if p != gl.CURRENT_QUERY {
		c.badEnum(fn, "parameter name")
		return nil
	}
	slot, ok := c.queryTarget(fn, target)
	if !ok {
		return nil
	}
	if q := c.queries[slot]; q != nil && q.target == target {
		return q
	}
	return nil
}

func (c *Context) GetQueryParameter(q *Query, p uint32) any {
	const fn = "getQueryParameter"
	if c.lost || !c.own(fn, q, q == nil) {
		return nil
	}
	if q.target == 0 || q.active {
		c.fail(gl.INVALID_OPERATION, fn, "query is currently active, or never was")
		return nil
	}
	there := q.turn < c.turn
	switch p {
	case gl.QUERY_RESULT_AVAILABLE:
		return there
	case gl.QUERY_RESULT:
		if !there {
			return int64(0)
		}
		c.drv.Finish()
		if q.target == gl.TRANSFORM_FEEDBACK_PRIMITIVES_WRITTEN {
			return q.counter.N
		}
		return int64(min(q.counter.N, 1))
	}
	c.badEnum(fn, "parameter name")
	return nil
}

func (c *Context) FenceSync(condition, flags uint32) *Sync {
	const fn = "fenceSync"
	switch {
	case c.lost:
		return nil
	case condition != gl.SYNC_GPU_COMMANDS_COMPLETE:
		c.badEnum(fn, "condition")
		return nil
	case flags != 0:
		c.fail(gl.INVALID_VALUE, fn, "invalid flags")
		return nil
	}
	c.nextTurn()
	return &Sync{Object: Object{ctx: c}, turn: c.turn}
}

func (c *Context) IsSync(s *Sync) bool { return !c.lost && s != nil && s.ctx == c && !s.deleted }

func (c *Context) DeleteSync(s *Sync) {
	if c.deletable("deleteSync", s, s == nil) {
		s.deleted = true
	}
}

func (c *Context) ClientWaitSync(s *Sync, flags uint32, timeout int64) uint32 {
	const fn = "clientWaitSync"
	if c.lost || !c.own(fn, s, s == nil) {
		return gl.WAIT_FAILED
	}
	switch {
	case flags&^gl.SYNC_FLUSH_COMMANDS_BIT != 0:
		c.fail(gl.INVALID_VALUE, fn, "invalid flags")
		return gl.WAIT_FAILED
	case timeout < 0:
		c.fail(gl.INVALID_VALUE, fn, "timeout < 0")
		return gl.WAIT_FAILED
	case timeout > 0:
		c.fail(gl.INVALID_OPERATION, fn, "timeout > MAX_CLIENT_WAIT_TIMEOUT_WEBGL")
		return gl.WAIT_FAILED
	case s.turn < c.turn:
		return gl.ALREADY_SIGNALED
	}
	return gl.TIMEOUT_EXPIRED
}

func (c *Context) WaitSync(s *Sync, flags uint32, timeout int64) {
	const fn = "waitSync"
	if c.lost || !c.own(fn, s, s == nil) {
		return
	}
	switch {
	case flags != 0:
		c.fail(gl.INVALID_VALUE, fn, "invalid flags")
	case timeout != gl.TIMEOUT_IGNORED:
		c.fail(gl.INVALID_VALUE, fn, "invalid timeout")
	}
}

func (c *Context) GetSyncParameter(s *Sync, p uint32) any {
	const fn = "getSyncParameter"
	if c.lost || !c.own(fn, s, s == nil) {
		return nil
	}
	switch p {
	case gl.OBJECT_TYPE:
		return int64(gl.SYNC_FENCE)
	case gl.SYNC_STATUS:
		if s.turn < c.turn {
			return int64(gl.SIGNALED)
		}
		return int64(gl.UNSIGNALED)
	case gl.SYNC_CONDITION:
		return int64(gl.SYNC_GPU_COMMANDS_COMPLETE)
	case gl.SYNC_FLAGS:
		return int64(0)
	}
	c.badEnum(fn, "parameter name")
	return nil
}
