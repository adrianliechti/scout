package webgl

import (
	"fmt"
	"math"
	"slices"

	"github.com/adrianliechti/scout/webgl/gl"
	"github.com/adrianliechti/scout/webgl/glsl"
)

// Attributes are what getContext was asked for, and then what the context
// has.
type Attributes struct {
	Alpha, Depth, Stencil, Antialias bool
	PremultipliedAlpha               bool
	PreserveDrawingBuffer            bool
	PowerPreference                  string
	FailIfMajorPerformanceCaveat     bool
	Desynchronized, XRCompatible     bool
	AntialiasSamples                 int
}

// DefaultAttributes are those of getContext without any.
var DefaultAttributes = Attributes{Alpha: true, Depth: true, Antialias: true, PremultipliedAlpha: true, PowerPreference: "default"}

// Object is what the objects of a context have in common.
type Object struct {
	ctx     *Context
	deleted bool
	// JS is for the binding: the object's wrapper.
	JS any
}

func (o *Object) object() *Object { return o }

// anyObject is a pointer to an object, maybe nil.
type anyObject interface{ object() *Object }

const maxDrawBuffers = 8

// Context is a WebGL context. Its methods are WebGL's, with the same
// arguments; they check them and set GetError's answer.
type Context struct {
	V2    bool
	Attrs Attributes
	// Report is told about errors, for the console.
	Report func(message string)
	// Call is the function the page called, for messages.
	Call string
	// Changed is told when there is something new to show since EndFrame.
	Changed func()
	// Hung is told when a draw was so large that the context got lost.
	Hung func()
	// Keep is told before what EndFrame showed is erased, if Present didn't
	// read it yet: the last chance.
	Keep func()
	// Later runs f in another turn of the page's event loop: results of
	// queries and syncs aren't there before. Without it they are at once.
	Later func(f func())

	drv     Driver
	info    Info
	limits  glsl.Limits
	errors  []uint32
	reports int
	lost    bool
	exts    map[string]bool // enabled by getExtension

	screen drawingBuffer

	// bindings
	arrayBuffer *BufferObject
	copyRead    *BufferObject
	copyWrite   *BufferObject
	packBuffer  *BufferObject
	unpackBuf   *BufferObject
	uniformBuf  *BufferObject
	feedbackBuf *BufferObject
	uniformBufs []indexedBuffer
	vao, vao0   *VertexArray
	values      [16]attribValue
	unit        int
	units       []textureUnit
	renderbuf   *Renderbuffer
	drawFB      *Framebuffer
	readFB      *Framebuffer
	program     *ProgramObject
	feedback    *TransformFeedback
	feedback0   *TransformFeedback
	capturers   []*TransformFeedback // that are active
	queries     map[uint32]*Query

	// state
	caps         capabilities
	blend        [maxDrawBuffers]blendState
	blends       []BlendState // what the driver gets of it
	blendColor   [4]float32
	clearColor   [4]float32
	clearDepth   float32
	clearStencil int32
	depthMask    bool
	depthFunc    uint32
	depthRange   [2]float32
	cullFace     uint32
	frontFace    uint32
	lineWidth    float32
	offset       [2]float32
	coverage     float32
	invert       bool
	front, back  stencilSide
	viewport     Rect
	scissor      Rect
	mipHint      uint32
	derivHint    uint32
	pack, unpack pixelStore
	flipY        bool
	premultiply  bool
	convert      uint32

	// scratch for draws
	draw     Draw
	last     lastDraw
	inputs   vertexInputs
	textures []TextureUse
	blocks   []BufferRange
	formats  []*texFormat
	turn     int
	empty    Buffer
	gen      uint64 // of the images that may be attached somewhere
}

type indexedBuffer struct {
	buf      *BufferObject
	at, size int // size 0: to the end
}

type blendState struct {
	on         bool
	src, dst   uint32
	srcA, dstA uint32
	eq, eqA    uint32
	r, g, b, a bool
}

type stencilSide struct {
	fn              uint32
	ref             int32
	read, write     uint32
	fail, zfail, ok uint32
}

type pixelStore struct{ align, rowLength, imageHeight, skipPixels, skipRows, skipImages int }

// New makes a context with a drawing buffer of a size.
func New(d Driver, v2 bool, a Attributes, w, h int) *Context {
	c := &Context{V2: v2, Attrs: a, drv: d, info: d.Info(), exts: map[string]bool{}, queries: map[uint32]*Query{}}
	c.limits = c.info.Limits.Shaders
	if !v2 {
		c.limits.VaryingVectors = min(c.limits.VaryingVectors, 30)
	}
	c.reset()
	c.screen.init(c, w, h)
	c.viewport = Rect{W: c.screen.w, H: c.screen.h}
	c.scissor = c.viewport
	return c
}

func (c *Context) reset() {
	c.inputs = vertexInputs{}
	c.vao0 = &VertexArray{Object: Object{ctx: c}}
	c.vao = c.vao0
	c.feedback0 = &TransformFeedback{Object: Object{ctx: c}}
	c.feedback = c.feedback0
	c.feedback0.bufs = make([]indexedBuffer, 4)
	c.uniformBufs = make([]indexedBuffer, 24)
	c.units = make([]textureUnit, c.limits.CombinedTextures)
	for i := range c.values {
		c.values[i] = attribValue{v: [4]uint32{0, 0, 0, math.Float32bits(1)}, kind: gl.FLOAT}
	}
	c.caps = capabilities{dither: true}
	for i := range c.blend {
		c.blend[i] = blendState{src: gl.ONE, dst: gl.ZERO, srcA: gl.ONE, dstA: gl.ZERO, eq: gl.FUNC_ADD, eqA: gl.FUNC_ADD, r: true, g: true, b: true, a: true}
	}
	c.clearDepth, c.depthMask, c.depthFunc, c.depthRange = 1, true, gl.LESS, [2]float32{0, 1}
	c.cullFace, c.frontFace, c.lineWidth, c.coverage = gl.BACK, gl.CCW, 1, 1
	c.front = stencilSide{fn: gl.ALWAYS, read: math.MaxUint32, write: math.MaxUint32, fail: gl.KEEP, zfail: gl.KEEP, ok: gl.KEEP}
	c.back = c.front
	c.mipHint, c.derivHint = gl.DONT_CARE, gl.DONT_CARE
	c.pack, c.unpack = pixelStore{align: 4}, pixelStore{align: 4}
	c.convert = gl.BROWSER_DEFAULT_WEBGL
}

// Driver returns what the context draws with.
func (c *Context) Driver() Driver { return c.drv }

// ---- errors

// Fail sets an error for GetError to return, about the function Call.
func (c *Context) Fail(code uint32, text string) {
	if !c.lost {
		c.fail(code, c.Call, "%s", text)
	}
}

func (c *Context) fail(code uint32, fn, format string, args ...any) {
	if c.Call != "" {
		fn = c.Call
	}
	if c.Report != nil {
		if c.reports++; c.reports < 256 {
			c.Report("WebGL: " + errorName(code) + ": " + fn + ": " + fmt.Sprintf(format, args...))
		} else if c.reports == 256 {
			c.Report("WebGL: too many errors, no more errors will be reported to the console for this context.")
		}
	}
	if !slices.Contains(c.errors, code) {
		c.errors = append(c.errors, code)
	}
}

func errorName(code uint32) string {
	switch code {
	case gl.INVALID_ENUM:
		return "INVALID_ENUM"
	case gl.INVALID_VALUE:
		return "INVALID_VALUE"
	case gl.INVALID_OPERATION:
		return "INVALID_OPERATION"
	case gl.INVALID_FRAMEBUFFER_OPERATION:
		return "INVALID_FRAMEBUFFER_OPERATION"
	case gl.OUT_OF_MEMORY:
		return "OUT_OF_MEMORY"
	case gl.CONTEXT_LOST_WEBGL:
		return "CONTEXT_LOST_WEBGL"
	}
	return "error"
}

func (c *Context) badEnum(fn, what string) { c.fail(gl.INVALID_ENUM, fn, "invalid %s", what) }

func (c *Context) GetError() uint32 {
	if len(c.errors) == 0 {
		return gl.NO_ERROR
	}
	e := c.errors[0]
	c.errors = c.errors[1:]
	return e
}

// Lose loses the context, as WEBGL_lose_context does; Restore starts it
// anew.
func (c *Context) Lose() {
	c.last = lastDraw{}
	if !c.lost {
		c.lost = true
		c.errors = append(c.errors[:0], gl.CONTEXT_LOST_WEBGL)
	}
}

func (c *Context) Lost() bool { return c.lost }

func (c *Context) Restore() {
	c.last = lastDraw{}
	c.lost = false
	c.errors = nil
	c.exts = map[string]bool{}
	c.changed() // extensions can affect texture completeness and renderability
	c.arrayBuffer, c.copyRead, c.copyWrite, c.packBuffer, c.unpackBuf, c.uniformBuf, c.feedbackBuf = nil, nil, nil, nil, nil, nil, nil
	c.renderbuf, c.drawFB, c.readFB, c.program, c.unit = nil, nil, nil, nil, 0
	c.queries = map[uint32]*Query{}
	c.flipY, c.premultiply = false, false
	c.front.ref, c.clearStencil, c.clearColor, c.blendColor, c.offset, c.invert = 0, 0, [4]float32{}, [4]float32{}, [2]float32{}, false
	c.reset()
	c.blends = nil
	w, h := c.screen.w, c.screen.h
	c.screen = drawingBuffer{}
	c.screen.init(c, w, h)
	c.viewport = Rect{W: w, H: h}
	c.scissor = c.viewport
}

// Close gives back what the driver holds.
func (c *Context) Close() { c.last, c.lost = lastDraw{}, true; c.drv.Close() }

// own checks an object an operation needs: not nil, of this context and
// not deleted.
func (c *Context) own(fn string, o anyObject, isNil bool) bool {
	switch {
	case isNil:
		c.fail(gl.INVALID_VALUE, fn, "no object")
		return false
	case o.object().ctx != c:
		c.fail(gl.INVALID_OPERATION, fn, "object does not belong to this context")
		return false
	case o.object().deleted:
		c.fail(gl.INVALID_OPERATION, fn, "attempt to use a deleted object")
		return false
	}
	return true
}

// ownOrNil is own for an argument that may be null.
func (c *Context) ownOrNil(fn string, o anyObject, isNil bool) bool {
	return isNil || c.own(fn, o, false)
}

// deletable is what the delete functions check: null and what was deleted
// before do nothing.
func (c *Context) deletable(fn string, o anyObject, isNil bool) bool {
	if c.lost || isNil {
		return false
	}
	if o.object().ctx != c {
		c.fail(gl.INVALID_OPERATION, fn, "object does not belong to this context")
		return false
	}
	return !o.object().deleted
}

// ---- extensions

// extension is one a context can have: from which driver features, and
// what turns on with it.
type extension struct {
	name   string
	v1, v2 bool
	shader string // the name shaders enable it by
}

var extensions = []extension{
	{name: "ANGLE_instanced_arrays", v1: true},
	{name: "EXT_blend_minmax", v1: true},
	{name: "EXT_color_buffer_float", v2: true},
	{name: "EXT_color_buffer_half_float", v1: true, v2: true},
	{name: "EXT_float_blend", v1: true, v2: true},
	{name: "EXT_frag_depth", v1: true, shader: "GL_EXT_frag_depth"},
	{name: "EXT_sRGB", v1: true},
	{name: "EXT_shader_texture_lod", v1: true, shader: "GL_EXT_shader_texture_lod"},
	{name: "EXT_texture_filter_anisotropic", v1: true, v2: true},
	{name: "KHR_parallel_shader_compile", v1: true, v2: true},
	{name: "OES_draw_buffers_indexed", v2: true},
	{name: "OES_element_index_uint", v1: true},
	{name: "OES_fbo_render_mipmap", v1: true},
	{name: "OES_standard_derivatives", v1: true, shader: "GL_OES_standard_derivatives"},
	{name: "OES_texture_float", v1: true},
	{name: "OES_texture_float_linear", v1: true, v2: true},
	{name: "OES_texture_half_float", v1: true},
	{name: "OES_texture_half_float_linear", v1: true},
	{name: "OES_vertex_array_object", v1: true},
	{name: "WEBGL_color_buffer_float", v1: true},
	{name: "WEBGL_debug_renderer_info", v1: true, v2: true},
	{name: "WEBGL_debug_shaders", v1: true, v2: true},
	{name: "WEBGL_depth_texture", v1: true},
	{name: "WEBGL_draw_buffers", v1: true, shader: "GL_EXT_draw_buffers"},
	{name: "WEBGL_lose_context", v1: true, v2: true},
	{name: "WEBGL_multi_draw", v1: true, v2: true},
}

// SupportedExtensions lists what GetExtension enables.
func (c *Context) SupportedExtensions() (names []string) {
	for _, e := range extensions {
		if c.V2 && e.v2 || !c.V2 && e.v1 {
			names = append(names, e.name)
		}
	}
	return names
}

// EnableExtension turns an extension on, and tells whether there is one.
// Names count without their case; the real one is returned.
func (c *Context) EnableExtension(name string) (string, bool) {
	for _, e := range extensions {
		if (c.V2 && e.v2 || !c.V2 && e.v1) && equalFold(e.name, name) {
			c.exts[e.name] = true
			switch e.name { // some imply others
			case "OES_texture_float":
				c.exts["WEBGL_color_buffer_float"], c.exts["EXT_float_blend"] = true, true
			case "OES_texture_half_float":
				c.exts["EXT_color_buffer_half_float"] = true
			case "WEBGL_color_buffer_float", "EXT_color_buffer_float":
				c.exts["EXT_float_blend"] = true
			}
			return e.name, true
		}
	}
	return "", false
}

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		x, y := a[i], b[i]
		if 'A' <= x && x <= 'Z' {
			x += 32
		}
		if 'A' <= y && y <= 'Z' {
			y += 32
		}
		if x != y {
			return false
		}
	}
	return true
}

// ---- simple state

type capabilities struct {
	cullFace, depthTest, dither, polygonOffsetFill            bool
	alphaToCoverage, sampleCoverage, scissorTest, stencilTest bool
	discard                                                   bool
}

func (c *Context) capability(fn string, k uint32) *bool {
	switch k {
	case gl.BLEND:
		return &c.blend[0].on
	case gl.CULL_FACE:
		return &c.caps.cullFace
	case gl.DEPTH_TEST:
		return &c.caps.depthTest
	case gl.DITHER:
		return &c.caps.dither
	case gl.POLYGON_OFFSET_FILL:
		return &c.caps.polygonOffsetFill
	case gl.SAMPLE_ALPHA_TO_COVERAGE:
		return &c.caps.alphaToCoverage
	case gl.SAMPLE_COVERAGE:
		return &c.caps.sampleCoverage
	case gl.SCISSOR_TEST:
		return &c.caps.scissorTest
	case gl.STENCIL_TEST:
		return &c.caps.stencilTest
	case gl.RASTERIZER_DISCARD:
		if c.V2 {
			return &c.caps.discard
		}
	}
	c.badEnum(fn, "capability")
	return nil
}

func (c *Context) enable(fn string, k uint32, on bool) {
	if c.lost {
		return
	}
	if k == gl.BLEND {
		for i := range c.blend {
			c.blend[i].on = on
		}
		c.blends = nil
	} else if v := c.capability(fn, k); v != nil {
		*v = on
	}
}

func (c *Context) Enable(k uint32)  { c.enable("enable", k, true) }
func (c *Context) Disable(k uint32) { c.enable("disable", k, false) }

func (c *Context) IsEnabled(k uint32) bool {
	if c.lost {
		return false
	}
	v := c.capability("isEnabled", k)
	return v != nil && *v
}

// drawBufferIndex checks OES_draw_buffers_indexed's index.
func (c *Context) drawBufferIndex(fn string, i uint32) bool {
	if i >= uint32(c.limits.DrawBuffers) {
		c.fail(gl.INVALID_VALUE, fn, "index out of range")
		return false
	}
	return !c.lost
}

// EnableIndexed is OES_draw_buffers_indexed's enableiOES and disableiOES.
func (c *Context) EnableIndexed(k, i uint32, on bool) {
	if k != gl.BLEND {
		c.badEnum("enableiOES", "target")
		return
	}
	if c.drawBufferIndex("enableiOES", i) {
		c.blend[i].on = on
		c.blends = nil
	}
}

func (c *Context) blendEq(fn string, m uint32) bool {
	switch m {
	case gl.FUNC_ADD, gl.FUNC_SUBTRACT, gl.FUNC_REVERSE_SUBTRACT:
		return true
	case gl.MIN, gl.MAX:
		if c.V2 || c.exts["EXT_blend_minmax"] {
			return true
		}
	}
	c.badEnum(fn, "mode")
	return false
}

// each sets the blending of one draw buffer, or with -1 of all.
func (c *Context) each(i int, f func(b *blendState)) {
	c.blends = nil
	if i >= 0 {
		f(&c.blend[i])
		return
	}
	for k := range c.blend {
		f(&c.blend[k])
	}
}

// BlendEquation, BlendFunc and ColorMask take the draw buffer they are
// for, or -1 for all.
func (c *Context) BlendEquation(i int, rgb, a uint32) {
	const fn = "blendEquation"
	if c.lost || i >= 0 && !c.drawBufferIndex(fn, uint32(i)) || !c.blendEq(fn, rgb) || !c.blendEq(fn, a) {
		return
	}
	c.each(i, func(b *blendState) { b.eq, b.eqA = rgb, a })
}

var factors = map[uint32]Factor{
	gl.ZERO: FactorZero, gl.ONE: FactorOne, gl.SRC_COLOR: SrcColor, gl.ONE_MINUS_SRC_COLOR: OneMinusSrcColor, gl.SRC_ALPHA: SrcAlpha,
	gl.ONE_MINUS_SRC_ALPHA: OneMinusSrcAlpha, gl.DST_COLOR: DstColor, gl.ONE_MINUS_DST_COLOR: OneMinusDstColor, gl.DST_ALPHA: DstAlpha,
	gl.ONE_MINUS_DST_ALPHA: OneMinusDstAlpha, gl.SRC_ALPHA_SATURATE: SrcAlphaSaturate, gl.CONSTANT_COLOR: ConstColor,
	gl.ONE_MINUS_CONSTANT_COLOR: OneMinusConstColor, gl.CONSTANT_ALPHA: ConstAlpha, gl.ONE_MINUS_CONSTANT_ALPHA: OneMinusConstAlpha,
}

func (c *Context) BlendFunc(i int, src, dst, srcA, dstA uint32) {
	const fn = "blendFunc"
	if c.lost || i >= 0 && !c.drawBufferIndex(fn, uint32(i)) {
		return
	}
	for k, f := range [4]uint32{src, dst, srcA, dstA} {
		if _, ok := factors[f]; !ok || f == gl.SRC_ALPHA_SATURATE && k%2 == 1 && !c.V2 {
			c.badEnum(fn, "factor")
			return
		}
	}
	constants := func(f uint32) (color, alpha bool) {
		return f == gl.CONSTANT_COLOR || f == gl.ONE_MINUS_CONSTANT_COLOR, f == gl.CONSTANT_ALPHA || f == gl.ONE_MINUS_CONSTANT_ALPHA
	}
	sc, sa := constants(src)
	dc, da := constants(dst)
	if sc && da || sa && dc {
		c.fail(gl.INVALID_OPERATION, fn, "incompatible src and dst")
		return
	}
	c.each(i, func(b *blendState) { b.src, b.dst, b.srcA, b.dstA = src, dst, srcA, dstA })
}

func (c *Context) ColorMask(i int, r, g, b, a bool) {
	if c.lost || i >= 0 && !c.drawBufferIndex("colorMask", uint32(i)) {
		return
	}
	c.each(i, func(s *blendState) { s.r, s.g, s.b, s.a = r, g, b, a })
}

func clamp01(v float32) float32 {
	if !(v > 0) {
		return 0
	}
	return min(v, 1)
}

func finite(v float32) float32 {
	if v != v {
		return 0
	}
	return v
}

func (c *Context) BlendColor(r, g, b, a float32) {
	if !c.lost {
		c.blendColor = [4]float32{finite(r), finite(g), finite(b), finite(a)}
	}
}

func (c *Context) ClearColor(r, g, b, a float32) {
	if !c.lost {
		c.clearColor = [4]float32{finite(r), finite(g), finite(b), finite(a)}
	}
}

func (c *Context) ClearDepth(d float32) {
	if !c.lost {
		c.clearDepth = clamp01(d)
	}
}

func (c *Context) ClearStencil(s int32) {
	if !c.lost {
		c.clearStencil = s
	}
}

func (c *Context) DepthMask(on bool) {
	if !c.lost {
		c.depthMask = on
	}
}

func isFunc(f uint32) bool { return f >= gl.NEVER && f <= gl.ALWAYS }

func (c *Context) DepthFunc(f uint32) {
	if c.lost {
		return
	}
	if !isFunc(f) {
		c.badEnum("depthFunc", "function")
		return
	}
	c.depthFunc = f
}

func (c *Context) DepthRange(n, f float32) {
	if c.lost {
		return
	}
	if n > f {
		c.fail(gl.INVALID_OPERATION, "depthRange", "zNear > zFar")
		return
	}
	c.depthRange = [2]float32{clamp01(n), clamp01(f)}
}

func (c *Context) CullFace(m uint32) {
	if c.lost {
		return
	}
	if m != gl.FRONT && m != gl.BACK && m != gl.FRONT_AND_BACK {
		c.badEnum("cullFace", "mode")
		return
	}
	c.cullFace = m
}

func (c *Context) FrontFace(m uint32) {
	if c.lost {
		return
	}
	if m != gl.CW && m != gl.CCW {
		c.badEnum("frontFace", "mode")
		return
	}
	c.frontFace = m
}

func (c *Context) LineWidth(w float32) {
	if c.lost {
		return
	}
	if !(w > 0) {
		c.fail(gl.INVALID_VALUE, "lineWidth", "width out of range")
		return
	}
	c.lineWidth = w
}

func (c *Context) PolygonOffset(factor, units float32) {
	if !c.lost {
		c.offset = [2]float32{finite(factor), finite(units)}
	}
}

func (c *Context) SampleCoverage(v float32, invert bool) {
	if !c.lost {
		c.coverage, c.invert = clamp01(v), invert
	}
}

func (c *Context) Hint(target, mode uint32) {
	if c.lost {
		return
	}
	switch {
	case mode != gl.FASTEST && mode != gl.NICEST && mode != gl.DONT_CARE:
		c.badEnum("hint", "mode")
	case target == gl.GENERATE_MIPMAP_HINT:
		c.mipHint = mode
	case target == gl.FRAGMENT_SHADER_DERIVATIVE_HINT && (c.V2 || c.exts["OES_standard_derivatives"]):
		c.derivHint = mode
	default:
		c.badEnum("hint", "target")
	}
}

func (c *Context) Viewport(x, y, w, h int32) {
	if c.lost {
		return
	}
	if w < 0 || h < 0 {
		c.fail(gl.INVALID_VALUE, "viewport", "negative size")
		return
	}
	m := int32(c.info.Limits.Viewport)
	c.viewport = Rect{X: int(x), Y: int(y), W: int(min(w, m)), H: int(min(h, m))}
}

func (c *Context) Scissor(x, y, w, h int32) {
	if c.lost {
		return
	}
	if w < 0 || h < 0 {
		c.fail(gl.INVALID_VALUE, "scissor", "negative size")
		return
	}
	c.scissor = Rect{X: int(x), Y: int(y), W: int(w), H: int(h)}
}

// sides calls f for the sides of the stencil a face names.
func (c *Context) sides(fn string, face uint32, f func(s *stencilSide)) {
	if c.lost {
		return
	}
	switch face {
	case gl.FRONT:
		f(&c.front)
	case gl.BACK:
		f(&c.back)
	case gl.FRONT_AND_BACK:
		f(&c.front)
		f(&c.back)
	default:
		c.badEnum(fn, "face")
	}
}

func (c *Context) StencilFunc(face, fn uint32, ref int32, mask uint32) {
	if !c.lost && !isFunc(fn) {
		c.badEnum("stencilFunc", "function")
		return
	}
	c.sides("stencilFunc", face, func(s *stencilSide) { s.fn, s.ref, s.read = fn, ref, mask })
}

func (c *Context) StencilMask(face, mask uint32) {
	c.sides("stencilMask", face, func(s *stencilSide) { s.write = mask })
}

var stencilOps = map[uint32]StencilOp{gl.KEEP: Keep, gl.ZERO: Zero, gl.REPLACE: Replace, gl.INCR: Incr, gl.DECR: Decr, gl.INVERT: Invert, gl.INCR_WRAP: IncrWrap, gl.DECR_WRAP: DecrWrap}

func (c *Context) StencilOp(face, fail, zfail, ok uint32) {
	for _, o := range [3]uint32{fail, zfail, ok} {
		if _, good := stencilOps[o]; !good && !c.lost {
			c.badEnum("stencilOp", "operation")
			return
		}
	}
	c.sides("stencilOp", face, func(s *stencilSide) { s.fail, s.zfail, s.ok = fail, zfail, ok })
}

func (c *Context) PixelStorei(p uint32, v int32) {
	if c.lost {
		return
	}
	const fn = "pixelStorei"
	switch p {
	case gl.UNPACK_FLIP_Y_WEBGL:
		c.flipY = v != 0
		return
	case gl.UNPACK_PREMULTIPLY_ALPHA_WEBGL:
		c.premultiply = v != 0
		return
	case gl.UNPACK_COLORSPACE_CONVERSION_WEBGL:
		if v != gl.BROWSER_DEFAULT_WEBGL && v != gl.NONE {
			c.fail(gl.INVALID_VALUE, fn, "invalid parameter for UNPACK_COLORSPACE_CONVERSION_WEBGL")
			return
		}
		c.convert = uint32(v)
		return
	case gl.PACK_ALIGNMENT, gl.UNPACK_ALIGNMENT:
		if v != 1 && v != 2 && v != 4 && v != 8 {
			c.fail(gl.INVALID_VALUE, fn, "invalid parameter for alignment")
			return
		}
		if p == gl.PACK_ALIGNMENT {
			c.pack.align = int(v)
		} else {
			c.unpack.align = int(v)
		}
		return
	}
	var to *int
	if c.V2 {
		to = c.storeOf(p)
	}
	if to == nil {
		c.badEnum(fn, "parameter name")
		return
	}
	if v < 0 {
		c.fail(gl.INVALID_VALUE, fn, "negative value")
		return
	}
	*to = int(v)
}

func (c *Context) storeOf(p uint32) *int {
	switch p {
	case gl.PACK_ROW_LENGTH:
		return &c.pack.rowLength
	case gl.PACK_SKIP_PIXELS:
		return &c.pack.skipPixels
	case gl.PACK_SKIP_ROWS:
		return &c.pack.skipRows
	case gl.UNPACK_ROW_LENGTH:
		return &c.unpack.rowLength
	case gl.UNPACK_IMAGE_HEIGHT:
		return &c.unpack.imageHeight
	case gl.UNPACK_SKIP_PIXELS:
		return &c.unpack.skipPixels
	case gl.UNPACK_SKIP_ROWS:
		return &c.unpack.skipRows
	case gl.UNPACK_SKIP_IMAGES:
		return &c.unpack.skipImages
	}
	return nil
}

func (c *Context) Flush() { c.drv.Flush() }

func (c *Context) Finish() { c.drv.Finish() }
