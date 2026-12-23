package browser

import (
	"math"
	"strconv"
	"sync"

	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/webgl"
	"github.com/adrianliechti/scout/webgl/gl"
)

// glFunction is a function of the contexts: how many arguments it needs,
// and what it does with them. What run returns goes through
// glContext.value; nil is undefined, glNull null.
type glFunction struct {
	args int
	run  func(k *glCall) any
}

// orNull returns a function's any result, whose nil is null.
func orNull(v any) any {
	if v == nil {
		return glNull{}
	}
	return v
}

// glFunctions are the functions of both contexts, by name: gpu.js picks
// those an interface has. glExtensionFunctions are those of the extensions'
// objects. (They are made when first used.)
var glFunctions, glExtensionFunctions func() map[string]glFunction

func init() {
	glFunctions = sync.OnceValue(contextFunctions)
	glExtensionFunctions = sync.OnceValue(extensionFunctions)
}

func contextFunctions() map[string]glFunction {
	do := func(f func(k *glCall)) func(k *glCall) any { return func(k *glCall) any { f(k); return nil } }
	fs := map[string]glFunction{
		// ---- the context
		"getContextAttributes": {0, func(k *glCall) any {
			if k.Lost() {
				return glNull{}
			}
			a := &k.Attrs
			o := k.c.realm().NewObject()
			for _, m := range []struct {
				name string
				v    js.Value
			}{
				{"alpha", js.Bool(a.Alpha)}, {"antialias", js.Bool(a.Antialias)}, {"depth", js.Bool(a.Depth)}, {"desynchronized", js.Bool(a.Desynchronized)},
				{"failIfMajorPerformanceCaveat", js.Bool(a.FailIfMajorPerformanceCaveat)}, {"powerPreference", js.Str(a.PowerPreference)},
				{"premultipliedAlpha", js.Bool(a.PremultipliedAlpha)}, {"preserveDrawingBuffer", js.Bool(a.PreserveDrawingBuffer)},
				{"stencil", js.Bool(a.Stencil)}, {"xrCompatible", js.Bool(a.XRCompatible)},
			} {
				_ = o.Set(m.name, m.v)
			}
			return o.Value()
		}},
		"isContextLost": {0, func(k *glCall) any { return k.Lost() }},
		"getSupportedExtensions": {0, func(k *glCall) any {
			if k.Lost() {
				return glNull{}
			}
			return k.SupportedExtensions()
		}},
		"getExtension": {1, func(k *glCall) any { return k.extension(k.s(0)) }},
		"getError":     {0, func(k *glCall) any { return k.GetError() }},
		"getParameter": {1, func(k *glCall) any { return orNull(k.GetParameter(k.u(0))) }},
		"flush":        {0, do(func(k *glCall) { k.use(); k.Flush() })},
		"finish":       {0, do(func(k *glCall) { k.Finish() })},
		"drawingBufferStorage": {3, do(func(k *glCall) {
			f, w, h := k.u(0), k.i(1), k.i(2)
			switch {
			case f != gl.RGBA8:
				k.Fail(gl.INVALID_ENUM, "invalid sizedformat")
			case w < 0 || h < 0:
				k.Fail(gl.INVALID_VALUE, "size < 0")
			default:
				k.Resize(int(w), int(h))
			}
		})},

		// ---- state
		"enable":                {1, do(func(k *glCall) { k.Enable(k.u(0)) })},
		"disable":               {1, do(func(k *glCall) { k.Disable(k.u(0)) })},
		"isEnabled":             {1, func(k *glCall) any { return k.IsEnabled(k.u(0)) }},
		"blendColor":            {4, do(func(k *glCall) { k.BlendColor(k.f(0), k.f(1), k.f(2), k.f(3)) })},
		"blendEquation":         {1, do(func(k *glCall) { m := k.u(0); k.BlendEquation(-1, m, m) })},
		"blendEquationSeparate": {2, do(func(k *glCall) { k.BlendEquation(-1, k.u(0), k.u(1)) })},
		"blendFunc":             {2, do(func(k *glCall) { s, d := k.u(0), k.u(1); k.BlendFunc(-1, s, d, s, d) })},
		"blendFuncSeparate":     {4, do(func(k *glCall) { k.BlendFunc(-1, k.u(0), k.u(1), k.u(2), k.u(3)) })},
		"clearColor":            {4, do(func(k *glCall) { k.ClearColor(k.f(0), k.f(1), k.f(2), k.f(3)) })},
		"clearDepth":            {1, do(func(k *glCall) { k.ClearDepth(k.f(0)) })},
		"clearStencil":          {1, do(func(k *glCall) { k.ClearStencil(k.i(0)) })},
		"colorMask":             {4, do(func(k *glCall) { k.ColorMask(-1, k.b(0), k.b(1), k.b(2), k.b(3)) })},
		"cullFace":              {1, do(func(k *glCall) { k.CullFace(k.u(0)) })},
		"depthFunc":             {1, do(func(k *glCall) { k.DepthFunc(k.u(0)) })},
		"depthMask":             {1, do(func(k *glCall) { k.DepthMask(k.b(0)) })},
		"depthRange":            {2, do(func(k *glCall) { k.DepthRange(k.f(0), k.f(1)) })},
		"frontFace":             {1, do(func(k *glCall) { k.FrontFace(k.u(0)) })},
		"hint":                  {2, do(func(k *glCall) { k.Hint(k.u(0), k.u(1)) })},
		"lineWidth":             {1, do(func(k *glCall) { k.LineWidth(k.f(0)) })},
		"pixelStorei":           {2, do(func(k *glCall) { k.PixelStorei(k.u(0), k.i(1)) })},
		"polygonOffset":         {2, do(func(k *glCall) { k.PolygonOffset(k.f(0), k.f(1)) })},
		"sampleCoverage":        {2, do(func(k *glCall) { k.SampleCoverage(k.f(0), k.b(1)) })},
		"scissor":               {4, do(func(k *glCall) { k.Scissor(k.i(0), k.i(1), k.i(2), k.i(3)) })},
		"viewport":              {4, do(func(k *glCall) { k.Viewport(k.i(0), k.i(1), k.i(2), k.i(3)) })},
		"stencilFunc":           {3, do(func(k *glCall) { k.StencilFunc(gl.FRONT_AND_BACK, k.u(0), k.i(1), k.u(2)) })},
		"stencilFuncSeparate":   {4, do(func(k *glCall) { k.StencilFunc(k.u(0), k.u(1), k.i(2), k.u(3)) })},
		"stencilMask":           {1, do(func(k *glCall) { k.StencilMask(gl.FRONT_AND_BACK, k.u(0)) })},
		"stencilMaskSeparate":   {2, do(func(k *glCall) { k.StencilMask(k.u(0), k.u(1)) })},
		"stencilOp":             {3, do(func(k *glCall) { k.StencilOp(gl.FRONT_AND_BACK, k.u(0), k.u(1), k.u(2)) })},
		"stencilOpSeparate":     {4, do(func(k *glCall) { k.StencilOp(k.u(0), k.u(1), k.u(2), k.u(3)) })},
		"getIndexedParameter":   {2, func(k *glCall) any { return orNull(k.GetIndexedParameter(k.u(0), k.u(1))) }},

		// ---- buffers
		"createBuffer":  {0, func(k *glCall) any { return k.CreateBuffer() }},
		"deleteBuffer":  {1, do(func(k *glCall) { k.DeleteBuffer(k.buffer(0)) })},
		"isBuffer":      {1, func(k *glCall) any { return k.IsBuffer(k.buffer(0)) }},
		"bindBuffer":    {2, do(func(k *glCall) { k.BindBuffer(k.u(0), k.buffer(1)) })},
		"bufferData":    {3, do((*glCall).bufferData)},
		"bufferSubData": {3, do((*glCall).bufferSubData)},
		"getBufferSubData": {3, do(func(k *glCall) {
			target, at, to := k.u(0), k.n(1), k.view(2)
			b, ok := part(to, k.u(3), k.u(4))
			if !ok {
				k.Fail(gl.INVALID_VALUE, "dstOffset or length out of range")
				return
			}
			k.GetBufferSubData(target, at, b)
		})},
		"copyBufferSubData":  {5, do(func(k *glCall) { k.CopyBufferSubData(k.u(0), k.u(1), k.n(2), k.n(3), k.n(4)) })},
		"getBufferParameter": {2, func(k *glCall) any { return orNull(k.GetBufferParameter(k.u(0), k.u(1))) }},
		"bindBufferBase":     {3, do(func(k *glCall) { k.BindBufferRange(k.u(0), k.u(1), k.buffer(2), 0, 0, true) })},
		"bindBufferRange":    {5, do(func(k *glCall) { k.BindBufferRange(k.u(0), k.u(1), k.buffer(2), k.n(3), k.n(4), false) })},

		// ---- vertices
		"createVertexArray":        {0, func(k *glCall) any { return k.CreateVertexArray() }},
		"deleteVertexArray":        {1, do(func(k *glCall) { k.DeleteVertexArray(k.vertexArray(0)) })},
		"isVertexArray":            {1, func(k *glCall) any { return k.IsVertexArray(k.vertexArray(0)) }},
		"bindVertexArray":          {1, do(func(k *glCall) { k.BindVertexArray(k.vertexArray(0)) })},
		"enableVertexAttribArray":  {1, do(func(k *glCall) { k.EnableVertexAttribArray(k.u(0)) })},
		"disableVertexAttribArray": {1, do(func(k *glCall) { k.DisableVertexAttribArray(k.u(0)) })},
		"vertexAttribPointer": {6, do(func(k *glCall) {
			k.VertexAttribPointer(k.u(0), k.i(1), k.u(2), k.b(3), false, k.i(4), k.n(5))
		})},
		"vertexAttribIPointer": {5, do(func(k *glCall) {
			k.VertexAttribPointer(k.u(0), k.i(1), k.u(2), false, true, k.i(3), k.n(4))
		})},
		"vertexAttribDivisor":   {2, do(func(k *glCall) { k.VertexAttribDivisor(k.u(0), k.u(1)) })},
		"getVertexAttrib":       {2, func(k *glCall) any { return orNull(k.GetVertexAttrib(k.u(0), k.u(1))) }},
		"getVertexAttribOffset": {2, func(k *glCall) any { return k.GetVertexAttribOffset(k.u(0), k.u(1)) }},
		"vertexAttribI4i": {5, do(func(k *glCall) {
			k.VertexAttrib(k.u(0), gl.INT, [4]uint32{uint32(k.i(1)), uint32(k.i(2)), uint32(k.i(3)), uint32(k.i(4))})
		})},
		"vertexAttribI4ui": {5, do(func(k *glCall) {
			k.VertexAttrib(k.u(0), gl.UNSIGNED_INT, [4]uint32{k.u(1), k.u(2), k.u(3), k.u(4)})
		})},
		"vertexAttribI4iv":  {2, do(func(k *glCall) { k.vertexAttribs(gl.INT, 4) })},
		"vertexAttribI4uiv": {2, do(func(k *glCall) { k.vertexAttribs(gl.UNSIGNED_INT, 4) })},

		// ---- textures
		"createTexture":   {0, func(k *glCall) any { return k.CreateTexture() }},
		"deleteTexture":   {1, do(func(k *glCall) { k.DeleteTexture(k.texture(0)) })},
		"isTexture":       {1, func(k *glCall) any { return k.IsTexture(k.texture(0)) }},
		"activeTexture":   {1, do(func(k *glCall) { k.ActiveTexture(k.u(0)) })},
		"bindTexture":     {2, do(func(k *glCall) { k.BindTexture(k.u(0), k.texture(1)) })},
		"texParameteri":   {3, do(func(k *glCall) { k.TexParameter(k.u(0), k.u(1), k.i(2), 0, false) })},
		"texParameterf":   {3, do(func(k *glCall) { k.TexParameter(k.u(0), k.u(1), 0, k.f(2), true) })},
		"getTexParameter": {2, func(k *glCall) any { return orNull(k.GetTexParameter(k.u(0), k.u(1))) }},
		"generateMipmap":  {1, do(func(k *glCall) { k.GenerateMipmap(k.u(0)) })},
		"texImage2D":      {6, do(func(k *glCall) { k.texImage(false, false) })},
		"texImage3D":      {10, do(func(k *glCall) { k.texImage(false, true) })},
		"texSubImage2D":   {7, do(func(k *glCall) { k.texImage(true, false) })},
		"texSubImage3D":   {11, do(func(k *glCall) { k.texImage(true, true) })},
		"texStorage2D": {5, do(func(k *glCall) {
			k.TexStorage(k.fn, k.u(0), k.i(1), k.u(2), k.i(3), k.i(4), 1, false)
		})},
		"texStorage3D": {6, do(func(k *glCall) {
			k.TexStorage(k.fn, k.u(0), k.i(1), k.u(2), k.i(3), k.i(4), k.i(5), true)
		})},
		"copyTexImage2D": {8, do(func(k *glCall) {
			k.CopyTexImage(k.u(0), k.i(1), k.u(2), k.i(3), k.i(4), k.i(5), k.i(6), k.i(7))
		})},
		"copyTexSubImage2D": {8, do(func(k *glCall) {
			k.CopyTexSubImage(k.fn, k.u(0), k.i(1), k.i(2), k.i(3), 0, k.i(4), k.i(5), k.i(6), k.i(7), false)
		})},
		"copyTexSubImage3D": {9, do(func(k *glCall) {
			k.CopyTexSubImage(k.fn, k.u(0), k.i(1), k.i(2), k.i(3), k.i(4), k.i(5), k.i(6), k.i(7), k.i(8), true)
		})},
		"compressedTexImage2D":    {7, do(func(k *glCall) { k.compressed(6) })},
		"compressedTexSubImage2D": {8, do(func(k *glCall) { k.compressed(7) })},
		"compressedTexImage3D":    {8, do(func(k *glCall) { k.compressed(7) })},
		"compressedTexSubImage3D": {10, do(func(k *glCall) { k.compressed(9) })},
		"createSampler":           {0, func(k *glCall) any { return k.CreateSampler() }},
		"deleteSampler": {1, do(func(k *glCall) {
			k.DeleteSampler(glOpt[*webgl.SamplerObject](k, 0, "WebGLSampler"))
		})},
		"isSampler":           {1, func(k *glCall) any { return k.IsSampler(glOpt[*webgl.SamplerObject](k, 0, "WebGLSampler")) }},
		"bindSampler":         {2, do(func(k *glCall) { k.BindSampler(k.u(0), glOpt[*webgl.SamplerObject](k, 1, "WebGLSampler")) })},
		"samplerParameteri":   {3, do(func(k *glCall) { k.SamplerParameter(k.sampler(0), k.u(1), k.i(2), 0, false) })},
		"samplerParameterf":   {3, do(func(k *glCall) { k.SamplerParameter(k.sampler(0), k.u(1), 0, k.f(2), true) })},
		"getSamplerParameter": {2, func(k *glCall) any { return orNull(k.GetSamplerParameter(k.sampler(0), k.u(1))) }},

		// ---- framebuffers
		"createRenderbuffer": {0, func(k *glCall) any { return k.CreateRenderbuffer() }},
		"deleteRenderbuffer": {1, do(func(k *glCall) { k.DeleteRenderbuffer(k.renderbuffer(0)) })},
		"isRenderbuffer":     {1, func(k *glCall) any { return k.IsRenderbuffer(k.renderbuffer(0)) }},
		"bindRenderbuffer":   {2, do(func(k *glCall) { k.BindRenderbuffer(k.u(0), k.renderbuffer(1)) })},
		"renderbufferStorage": {4, do(func(k *glCall) {
			k.RenderbufferStorage(k.u(0), 0, k.u(1), k.i(2), k.i(3), false)
		})},
		"renderbufferStorageMultisample": {5, do(func(k *glCall) {
			k.RenderbufferStorage(k.u(0), k.i(1), k.u(2), k.i(3), k.i(4), true)
		})},
		"getRenderbufferParameter": {2, func(k *glCall) any { return orNull(k.GetRenderbufferParameter(k.u(0), k.u(1))) }},
		"createFramebuffer":        {0, func(k *glCall) any { return k.CreateFramebuffer() }},
		"deleteFramebuffer":        {1, do(func(k *glCall) { k.DeleteFramebuffer(k.framebuffer(0)) })},
		"isFramebuffer":            {1, func(k *glCall) any { return k.IsFramebuffer(k.framebuffer(0)) }},
		"bindFramebuffer":          {2, do(func(k *glCall) { k.BindFramebuffer(k.u(0), k.framebuffer(1)) })},
		"checkFramebufferStatus":   {1, func(k *glCall) any { return k.CheckFramebufferStatus(k.u(0)) }},
		"framebufferRenderbuffer": {4, do(func(k *glCall) {
			k.FramebufferRenderbuffer(k.u(0), k.u(1), k.u(2), k.renderbuffer(3))
		})},
		"framebufferTexture2D": {5, do(func(k *glCall) {
			k.FramebufferTexture2D(k.u(0), k.u(1), k.u(2), k.texture(3), k.i(4))
		})},
		"framebufferTextureLayer": {5, do(func(k *glCall) {
			k.FramebufferTextureLayer(k.u(0), k.u(1), k.texture(2), k.i(3), k.i(4))
		})},
		"getFramebufferAttachmentParameter": {3, func(k *glCall) any {
			return orNull(k.GetFramebufferAttachmentParameter(k.u(0), k.u(1), k.u(2)))
		}},
		"getInternalformatParameter": {3, func(k *glCall) any {
			return orNull(k.GetInternalformatParameter(k.u(0), k.u(1), k.u(2)))
		}},
		"drawBuffers": {1, do(func(k *glCall) { k.DrawBuffers(k.list(0, gl.UNSIGNED_INT)) })},
		"readBuffer":  {1, do(func(k *glCall) { k.ReadBuffer(k.u(0)) })},
		"blitFramebuffer": {10, do(func(k *glCall) {
			k.BlitFramebuffer(k.i(0), k.i(1), k.i(2), k.i(3), k.i(4), k.i(5), k.i(6), k.i(7), k.u(8), k.u(9))
		})},
		"invalidateFramebuffer": {2, do(func(k *glCall) {
			k.InvalidateFramebuffer(k.u(0), k.list(1, gl.UNSIGNED_INT), 0, 0)
		})},
		"invalidateSubFramebuffer": {6, do(func(k *glCall) {
			k.InvalidateFramebuffer(k.u(0), k.list(1, gl.UNSIGNED_INT), k.i(4), k.i(5))
		})},
		"readPixels": {7, do((*glCall).readPixels)},
		"clear":      {1, do(func(k *glCall) { k.Clear(k.u(0)) })},
		"clearBufferfi": {4, do(func(k *glCall) {
			k.ClearBufferfi(k.u(0), k.i(1), k.f(2), k.i(3))
		})},
		"clearBufferfv":  {3, do(func(k *glCall) { k.clearBuffer(gl.FLOAT) })},
		"clearBufferiv":  {3, do(func(k *glCall) { k.clearBuffer(gl.INT) })},
		"clearBufferuiv": {3, do(func(k *glCall) { k.clearBuffer(gl.UNSIGNED_INT) })},

		// ---- shaders and programs
		"createShader":     {1, func(k *glCall) any { return k.CreateShader(k.u(0)) }},
		"deleteShader":     {1, do(func(k *glCall) { k.DeleteShader(glOpt[*webgl.ShaderObject](k, 0, "WebGLShader")) })},
		"isShader":         {1, func(k *glCall) any { return k.IsShader(glOpt[*webgl.ShaderObject](k, 0, "WebGLShader")) }},
		"shaderSource":     {2, do(func(k *glCall) { k.ShaderSource(k.shader(0), k.s(1)) })},
		"compileShader":    {1, do(func(k *glCall) { k.CompileShader(k.shader(0)) })},
		"getShaderSource":  {1, func(k *glCall) any { return orNull(k.GetShaderSource(k.shader(0))) }},
		"getShaderInfoLog": {1, func(k *glCall) any { return orNull(k.GetShaderInfoLog(k.shader(0))) }},
		"getShaderParameter": {2, func(k *glCall) any {
			return orNull(k.GetShaderParameter(k.shader(0), k.u(1)))
		}},
		"getShaderPrecisionFormat": {2, func(k *glCall) any { return k.GetShaderPrecisionFormat(k.u(0), k.u(1)) }},
		"createProgram":            {0, func(k *glCall) any { return k.CreateProgram() }},
		"deleteProgram":            {1, do(func(k *glCall) { k.DeleteProgram(k.programOrNone(0)) })},
		"isProgram":                {1, func(k *glCall) any { return k.IsProgram(k.programOrNone(0)) }},
		"attachShader":             {2, do(func(k *glCall) { k.AttachShader(k.program(0), k.shader(1)) })},
		"detachShader":             {2, do(func(k *glCall) { k.DetachShader(k.program(0), k.shader(1)) })},
		"getAttachedShaders": {1, func(k *glCall) any {
			l, ok := k.GetAttachedShaders(k.program(0))
			if !ok {
				return glNull{}
			}
			return l
		}},
		"bindAttribLocation": {3, do(func(k *glCall) { k.BindAttribLocation(k.program(0), k.u(1), k.s(2)) })},
		"linkProgram":        {1, do(func(k *glCall) { k.LinkProgram(k.program(0)) })},
		"validateProgram":    {1, do(func(k *glCall) { k.ValidateProgram(k.program(0)) })},
		"useProgram":         {1, do(func(k *glCall) { k.UseProgram(k.programOrNone(0)) })},
		"getProgramInfoLog":  {1, func(k *glCall) any { return orNull(k.GetProgramInfoLog(k.program(0))) }},
		"getProgramParameter": {2, func(k *glCall) any {
			return orNull(k.GetProgramParameter(k.program(0), k.u(1)))
		}},
		"getActiveAttrib":     {2, func(k *glCall) any { return k.GetActive("getActiveAttrib", k.program(0), k.u(1), false) }},
		"getActiveUniform":    {2, func(k *glCall) any { return k.GetActive("getActiveUniform", k.program(0), k.u(1), true) }},
		"getAttribLocation":   {2, func(k *glCall) any { return k.GetAttribLocation(k.program(0), k.s(1)) }},
		"getFragDataLocation": {2, func(k *glCall) any { return k.GetFragDataLocation(k.program(0), k.s(1)) }},
		"getUniformLocation":  {2, func(k *glCall) any { return k.GetUniformLocation(k.program(0), k.s(1)) }},
		"getUniform": {2, func(k *glCall) any {
			return orNull(k.GetUniform(k.program(0), glArg[*webgl.UniformLocation](k, 1, "WebGLUniformLocation")))
		}},
		"getUniformIndices": {2, func(k *glCall) any {
			l, ok := k.GetUniformIndices(k.program(0), k.strings(1))
			if !ok {
				return glNull{}
			}
			out := make([]int64, len(l))
			for i, v := range l {
				out[i] = int64(v)
			}
			return out
		}},
		"getActiveUniforms": {3, func(k *glCall) any {
			return orNull(k.GetActiveUniforms(k.program(0), k.list(1, gl.UNSIGNED_INT), k.u(2)))
		}},
		"getUniformBlockIndex": {2, func(k *glCall) any { return k.GetUniformBlockIndex(k.program(0), k.s(1)) }},
		"getActiveUniformBlockParameter": {3, func(k *glCall) any {
			return orNull(k.GetActiveUniformBlockParameter(k.program(0), k.u(1), k.u(2)))
		}},
		"getActiveUniformBlockName": {2, func(k *glCall) any { return orNull(k.GetActiveUniformBlockName(k.program(0), k.u(1))) }},
		"uniformBlockBinding":       {3, do(func(k *glCall) { k.UniformBlockBinding(k.program(0), k.u(1), k.u(2)) })},

		// ---- drawing
		"drawArrays":          {3, do(func(k *glCall) { k.DrawArrays(k.u(0), k.i(1), k.i(2), 1, false) })},
		"drawArraysInstanced": {4, do(func(k *glCall) { k.DrawArrays(k.u(0), k.i(1), k.i(2), k.i(3), true) })},
		"drawElements":        {4, do(func(k *glCall) { k.DrawElements(k.u(0), k.i(1), k.u(2), k.n(3), 1, k.fn) })},
		"drawElementsInstanced": {5, do(func(k *glCall) {
			k.DrawElements(k.u(0), k.i(1), k.u(2), k.n(3), k.i(4), k.fn)
		})},
		"drawRangeElements": {6, do(func(k *glCall) {
			k.DrawRangeElements(k.u(0), k.u(1), k.u(2), k.i(3), k.u(4), k.n(5))
		})},

		// ---- transform feedback, queries, syncs
		"createTransformFeedback": {0, func(k *glCall) any { return k.CreateTransformFeedback() }},
		"deleteTransformFeedback": {1, do(func(k *glCall) { k.DeleteTransformFeedback(k.feedbacks(0)) })},
		"isTransformFeedback":     {1, func(k *glCall) any { return k.IsTransformFeedback(k.feedbacks(0)) }},
		"bindTransformFeedback":   {2, do(func(k *glCall) { k.BindTransformFeedback(k.u(0), k.feedbacks(1)) })},
		"beginTransformFeedback":  {1, do(func(k *glCall) { k.BeginTransformFeedback(k.u(0)) })},
		"endTransformFeedback":    {0, do(func(k *glCall) { k.EndTransformFeedback() })},
		"pauseTransformFeedback":  {0, do(func(k *glCall) { k.PauseTransformFeedback(true) })},
		"resumeTransformFeedback": {0, do(func(k *glCall) { k.PauseTransformFeedback(false) })},
		"transformFeedbackVaryings": {3, do(func(k *glCall) {
			k.TransformFeedbackVaryings(k.program(0), k.strings(1), k.u(2))
		})},
		"getTransformFeedbackVarying": {2, func(k *glCall) any { return k.GetTransformFeedbackVarying(k.program(0), k.u(1)) }},
		"createQuery":                 {0, func(k *glCall) any { return k.CreateQuery() }},
		"deleteQuery":                 {1, do(func(k *glCall) { k.DeleteQuery(glOpt[*webgl.Query](k, 0, "WebGLQuery")) })},
		"isQuery":                     {1, func(k *glCall) any { return k.IsQuery(glOpt[*webgl.Query](k, 0, "WebGLQuery")) }},
		"beginQuery":                  {2, do(func(k *glCall) { k.BeginQuery(k.u(0), glArg[*webgl.Query](k, 1, "WebGLQuery")) })},
		"endQuery":                    {1, do(func(k *glCall) { k.EndQuery(k.u(0)) })},
		"getQuery":                    {2, func(k *glCall) any { return orNull(k.GetQuery(k.u(0), k.u(1))) }},
		"getQueryParameter": {2, func(k *glCall) any {
			return orNull(k.GetQueryParameter(glArg[*webgl.Query](k, 0, "WebGLQuery"), k.u(1)))
		}},
		"fenceSync":  {2, func(k *glCall) any { return k.FenceSync(k.u(0), k.u(1)) }},
		"deleteSync": {1, do(func(k *glCall) { k.DeleteSync(glOpt[*webgl.Sync](k, 0, "WebGLSync")) })},
		"isSync":     {1, func(k *glCall) any { return k.IsSync(glOpt[*webgl.Sync](k, 0, "WebGLSync")) }},
		"clientWaitSync": {3, func(k *glCall) any {
			return k.ClientWaitSync(glArg[*webgl.Sync](k, 0, "WebGLSync"), k.u(1), k.n(2))
		}},
		"waitSync": {3, do(func(k *glCall) { k.WaitSync(glArg[*webgl.Sync](k, 0, "WebGLSync"), k.u(1), k.n(2)) })},
		"getSyncParameter": {2, func(k *glCall) any {
			return orNull(k.GetSyncParameter(glArg[*webgl.Sync](k, 0, "WebGLSync"), k.u(1)))
		}},
	}
	// uniform1f to uniform4uiv, vertexAttrib1f to 4fv, and the matrices
	for n := 1; n <= 4; n++ {
		d := strconv.Itoa(n)
		for _, t := range []struct {
			name string
			kind uint32
		}{{"f", gl.FLOAT}, {"i", gl.INT}, {"ui", gl.UNSIGNED_INT}} {
			fs["uniform"+d+t.name] = glFunction{n + 1, do(func(k *glCall) {
				l := k.location(0)
				var v [4]uint32
				for i := range n {
					switch t.kind {
					case gl.FLOAT:
						v[i] = k.bits(1 + i)
					case gl.INT:
						v[i] = uint32(k.i(1 + i))
					default:
						v[i] = k.u(1 + i)
					}
				}
				k.Uniform(l, t.kind, n, v[:n], false)
			})}
			fs["uniform"+d+t.name+"v"] = glFunction{2, do(func(k *glCall) {
				l := k.location(0)
				if v, ok := k.sub(k.list(1, t.kind), 2); ok {
					k.Uniform(l, t.kind, n, v, true)
				}
			})}
		}
		fs["vertexAttrib"+d+"f"] = glFunction{n + 1, do(func(k *glCall) {
			i := k.u(0)
			v := [4]uint32{3: math.Float32bits(1)}
			for j := range n {
				v[j] = k.bits(1 + j)
			}
			k.VertexAttrib(i, gl.FLOAT, v)
		})}
		fs["vertexAttrib"+d+"fv"] = glFunction{2, do(func(k *glCall) { k.vertexAttribs(gl.FLOAT, n) })}
		for r := 2; r <= 4 && n >= 2; r++ {
			name := "uniformMatrix" + d + "x" + strconv.Itoa(r) + "fv"
			if r == n {
				name = "uniformMatrix" + d + "fv"
			}
			fs[name] = glFunction{3, do(func(k *glCall) {
				l, t := k.location(0), k.b(1)
				if v, ok := k.sub(k.list(2, gl.FLOAT), 3); ok {
					k.UniformMatrix(l, n, r, t, v)
				}
			})}
		}
	}
	return fs
}

func (k *glCall) vertexArray(i int) *webgl.VertexArray {
	return glOpt[*webgl.VertexArray](k, i, k.vertexArrays())
}
func (k *glCall) renderbuffer(i int) *webgl.Renderbuffer {
	return glOpt[*webgl.Renderbuffer](k, i, "WebGLRenderbuffer")
}
func (k *glCall) framebuffer(i int) *webgl.Framebuffer {
	return glOpt[*webgl.Framebuffer](k, i, "WebGLFramebuffer")
}
func (k *glCall) programOrNone(i int) *webgl.ProgramObject {
	return glOpt[*webgl.ProgramObject](k, i, "WebGLProgram")
}
func (k *glCall) feedbacks(i int) *webgl.TransformFeedback {
	return glOpt[*webgl.TransformFeedback](k, i, "WebGLTransformFeedback")
}

func (k *glCall) vertexAttribs(kind uint32, n int) {
	i, l := k.u(0), k.list(1, kind)
	if len(l) < n {
		k.Fail(gl.INVALID_VALUE, "invalid array")
		return
	}
	v := [4]uint32{3: 1}
	if kind == gl.FLOAT {
		v[3] = math.Float32bits(1)
	}
	copy(v[:n], l)
	k.VertexAttrib(i, kind, v)
}

func (k *glCall) clearBuffer(kind uint32) {
	buffer, i, v := k.u(0), k.i(1), k.list(2, kind)
	if at := k.u(3); at > 0 {
		if uint64(at) > uint64(len(v)) {
			k.Fail(gl.INVALID_VALUE, "invalid srcOffset")
			return
		}
		v = v[at:]
	}
	k.ClearBuffer(kind, buffer, i, v)
}

func (k *glCall) bufferData() {
	target := k.u(0)
	if k.V2 && k.call.Len() > 3 { // (srcData, usage, srcOffset, length)
		b, ok := part(k.view(1), k.u(3), k.u(4))
		if !ok {
			k.Fail(gl.INVALID_VALUE, "srcOffset is out of bounds")
			return
		}
		k.BufferData(target, 0, given(b), k.u(2))
		return
	}
	v := k.call.Arg(1)
	if isNullish(v) {
		k.Fail(gl.INVALID_VALUE, "no data")
		return
	}
	if o := v.Object(); o != nil {
		if b, ok := o.Bytes(); ok {
			k.BufferData(target, 0, given(b), k.u(2))
			return
		}
	}
	k.BufferData(target, k.n(1), nil, k.u(2))
}

// given is b, not nil for an empty view.
func given(b []byte) []byte {
	if b == nil {
		return []byte{}
	}
	return b
}

func (k *glCall) bufferSubData() {
	target, at := k.u(0), k.n(1)
	if k.V2 && k.call.Len() > 3 {
		b, ok := part(k.view(2), k.u(3), k.u(4))
		if !ok {
			k.Fail(gl.INVALID_VALUE, "srcOffset is out of bounds")
			return
		}
		k.BufferSubData(target, at, b)
		return
	}
	if o := k.call.Object(2); o != nil {
		if b, ok := o.Bytes(); ok {
			k.BufferSubData(target, at, b)
			return
		}
	}
	k.notOf(2, "ArrayBuffer")
}

// texImage reads the arguments of texImage2D, texImage3D, texSubImage2D and
// texSubImage3D: (target, level, internalformat, width, height, [depth,]
// border, format, type, pixels), with offsets instead of internalformat and
// no border for a part, and in the plane also without the size, for an
// image.
func (k *glCall) texImage(part2, three bool) {
	u := webgl.Upload{Fn: k.fn, Target: k.u(0), Level: k.i(1), D: 1, Sub: part2, Three: three}
	n := k.call.Len()
	i := 2
	if part2 {
		u.X, u.Y = k.i(2), k.i(3)
		if i = 4; three {
			u.Z, i = k.i(4), 5
		}
	} else {
		u.Internal, i = k.u(2), 3
	}
	full := i + 5 // arguments up to the pixels
	if !part2 {
		full++
	}
	if three {
		full++
	}
	if !three && n < full { // (…, format, type, image)
		im, found := k.image(i + 2)
		if !found {
			k.throw("Overload resolution failed.")
		}
		if im == nil {
			return
		}
		u.W, u.H, u.Format, u.Kind, u.Image = -1, -1, k.u(i), k.u(i+1), im
		if part2 {
			u.W, u.H = int32(im.W), int32(im.H)
		}
		k.TexImage(&u)
		return
	}
	u.W, u.H = k.i(i), k.i(i+1)
	if i += 2; three {
		u.D = k.i(i)
		i++
	}
	if !part2 {
		u.Border = k.i(i)
		i++
	}
	u.Format, u.Kind = k.u(i), k.u(i+1)
	i += 2
	if k.V2 && n > i+1 { // (…, srcData, srcOffset)
		o := k.view(i)
		b, ok := part(o, k.u(i+1), 0)
		if !ok {
			k.Fail(gl.INVALID_OPERATION, "srcOffset is out of bounds")
			return
		}
		u.Data, u.ViewKind = b, viewKind(o)
		k.TexImage(&u)
		return
	}
	v := k.call.Arg(i)
	o := v.Object()
	switch {
	case isNullish(v):
		u.NoData = true
	case o != nil && o.IsArrayBufferView():
		u.Data, _ = o.Bytes()
		u.ViewKind = viewKind(o)
	case !k.V2:
		k.notOf(i, "ArrayBufferView")
	default:
		im, found := k.image(i)
		if !found {
			u.FromBuffer, u.At = true, k.n(i)
			break
		}
		if im == nil {
			return
		}
		u.Image = im
	}
	k.TexImage(&u)
}

// compressed stands for the functions of compressed textures, of which
// there are none; the data is argument i.
func (k *glCall) compressed(i int) {
	if o := k.call.Object(i); o == nil || !o.IsArrayBufferView() {
		if !k.V2 || k.call.Len() <= i+1 {
			k.notOf(i, "ArrayBufferView")
		}
	}
	if o := k.call.Object(i); o == nil && !k.Bound(gl.PIXEL_UNPACK_BUFFER) {
		k.Fail(gl.INVALID_OPERATION, "no bound PIXEL_UNPACK_BUFFER")
		return
	}
	k.Fail(gl.INVALID_ENUM, "invalid format")
}

func (k *glCall) readPixels() {
	x, y, w, h, format, kind := k.i(0), k.i(1), k.i(2), k.i(3), k.u(4), k.u(5)
	v := k.call.Arg(6)
	if k.V2 && k.call.Len() > 7 {
		o := k.view(6)
		b, ok := part(o, k.u(7), 0)
		if !ok {
			k.Fail(gl.INVALID_VALUE, "dstOffset is out of bounds")
			return
		}
		k.ReadPixels(x, y, w, h, format, kind, given(b), viewKind(o), false, 0)
		return
	}
	if o := v.Object(); o != nil && o.IsArrayBufferView() {
		b, _ := o.Bytes()
		k.ReadPixels(x, y, w, h, format, kind, given(b), viewKind(o), false, 0)
		return
	}
	if isNullish(v) {
		k.Fail(gl.INVALID_VALUE, "no destination ArrayBufferView")
		return
	}
	if !k.V2 {
		k.notOf(6, "ArrayBufferView")
	}
	k.ReadPixels(x, y, w, h, format, kind, nil, 0, true, k.n(6))
}
