package browser

import (
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/webgl/gl"
)

// glExtensionShapes are the objects getExtension returns: the interface
// (which has no constructor), its constants, and the functions of
// glExtensionFunctions it has.
var glExtensionShapes = map[string]struct{ iface, constants, functions string }{
	"ANGLE_instanced_arrays":         {"ANGLEInstancedArrays", "VERTEX_ATTRIB_ARRAY_DIVISOR_ANGLE:35070", "drawArraysInstancedANGLE drawElementsInstancedANGLE vertexAttribDivisorANGLE"},
	"EXT_blend_minmax":               {"EXTBlendMinMax", "MIN_EXT:32775 MAX_EXT:32776", ""},
	"EXT_color_buffer_float":         {"EXTColorBufferFloat", "", ""},
	"EXT_color_buffer_half_float":    {"EXTColorBufferHalfFloat", "RGBA16F_EXT:34842 RGB16F_EXT:34843 FRAMEBUFFER_ATTACHMENT_COMPONENT_TYPE_EXT:33297 UNSIGNED_NORMALIZED_EXT:35863", ""},
	"EXT_float_blend":                {"EXTFloatBlend", "", ""},
	"EXT_frag_depth":                 {"EXTFragDepth", "", ""},
	"EXT_sRGB":                       {"EXTsRGB", "SRGB_EXT:35904 SRGB_ALPHA_EXT:35906 SRGB8_ALPHA8_EXT:35907 FRAMEBUFFER_ATTACHMENT_COLOR_ENCODING_EXT:33296", ""},
	"EXT_shader_texture_lod":         {"EXTShaderTextureLOD", "", ""},
	"EXT_texture_filter_anisotropic": {"EXTTextureFilterAnisotropic", "TEXTURE_MAX_ANISOTROPY_EXT:34046 MAX_TEXTURE_MAX_ANISOTROPY_EXT:34047", ""},
	"KHR_parallel_shader_compile":    {"KHRParallelShaderCompile", "COMPLETION_STATUS_KHR:37297", ""},
	"OES_draw_buffers_indexed":       {"OESDrawBuffersIndexed", "", "blendEquationSeparateiOES blendEquationiOES blendFuncSeparateiOES blendFunciOES colorMaskiOES disableiOES enableiOES"},
	"OES_element_index_uint":         {"OESElementIndexUint", "", ""},
	"OES_fbo_render_mipmap":          {"OESFboRenderMipmap", "", ""},
	"OES_standard_derivatives":       {"OESStandardDerivatives", "FRAGMENT_SHADER_DERIVATIVE_HINT_OES:35723", ""},
	"OES_texture_float":              {"OESTextureFloat", "", ""},
	"OES_texture_float_linear":       {"OESTextureFloatLinear", "", ""},
	"OES_texture_half_float":         {"OESTextureHalfFloat", "HALF_FLOAT_OES:36193", ""},
	"OES_texture_half_float_linear":  {"OESTextureHalfFloatLinear", "", ""},
	"OES_vertex_array_object":        {"OESVertexArrayObject", "VERTEX_ARRAY_BINDING_OES:34229", "bindVertexArrayOES createVertexArrayOES deleteVertexArrayOES isVertexArrayOES"},
	"WEBGL_color_buffer_float":       {"WebGLColorBufferFloat", "RGBA32F_EXT:34836 FRAMEBUFFER_ATTACHMENT_COMPONENT_TYPE_EXT:33297 UNSIGNED_NORMALIZED_EXT:35863", ""},
	"WEBGL_debug_renderer_info":      {"WebGLDebugRendererInfo", "UNMASKED_VENDOR_WEBGL:37445 UNMASKED_RENDERER_WEBGL:37446", ""},
	"WEBGL_debug_shaders":            {"WebGLDebugShaders", "", "getTranslatedShaderSource"},
	"WEBGL_depth_texture":            {"WebGLDepthTexture", "UNSIGNED_INT_24_8_WEBGL:34042", ""},
	"WEBGL_draw_buffers":             {"WebGLDrawBuffers", drawBuffersConstants(), "drawBuffersWEBGL"},
	"WEBGL_lose_context":             {"WebGLLoseContext", "", "loseContext restoreContext"},
	"WEBGL_multi_draw":               {"WebGLMultiDraw", "", "multiDrawArraysInstancedWEBGL multiDrawArraysWEBGL multiDrawElementsInstancedWEBGL multiDrawElementsWEBGL"},
}

func drawBuffersConstants() string {
	var b strings.Builder
	for i, base := range []int{gl.COLOR_ATTACHMENT0, gl.DRAW_BUFFER0} {
		for n := range 16 {
			b.WriteString([]string{"COLOR_ATTACHMENT", "DRAW_BUFFER"}[i] + strconv.Itoa(n) + "_WEBGL:" + strconv.Itoa(base+n) + " ")
		}
	}
	return b.String() + "MAX_COLOR_ATTACHMENTS_WEBGL:36063 MAX_DRAW_BUFFERS_WEBGL:34852"
}

// extension enables an extension and returns its object.
func (k *glCall) extension(name string) any {
	if k.Lost() {
		return glNull{}
	}
	name, ok := k.EnableExtension(name)
	if !ok {
		return glNull{}
	}
	if o := k.exts[name]; o != nil {
		return o.Value()
	}
	s := glExtensionShapes[name]
	o := k.c.realm().NewInstance(glExtensionClass, &glExtension{k.glContext, s.iface})
	_ = o.SetPrototype(k.c.glExtensionPrototype(name))
	if k.exts == nil {
		k.exts = map[string]*js.Object{}
	}
	k.exts[name] = o
	return o.Value()
}

// glExtensionPrototype makes the prototype of an extension's object.
func (c *Context) glExtensionPrototype(name string) *js.Object {
	s := glExtensionShapes[name]
	if o := c.gl.exts[s.iface]; o != nil {
		return o
	}
	o := c.glPrototype(s.iface, nil)
	vm := c.realm()
	constantsOf(s.constants, func(name, value string) {
		n, _ := strconv.Atoi(value)
		_ = o.DefineValue(vm.Runtime().Atom(name), js.Int(int64(n)), js.Enumerable)
	})
	for name := range strings.FieldsSeq(s.functions) {
		f := glExtensionFunctions()[name]
		_ = o.Set(name, vm.NewFunction(name, f.args, func(call *js.Call) (js.Value, error) {
			x, err := js.This[*glExtension](call, glExtensionClass)
			if err == nil && x.name != s.iface {
				err = js.TypeError("Illegal invocation")
			}
			if err != nil {
				return js.Undefined, err
			}
			return x.gl.run(call, name, s.iface, &f)
		}).Value())
	}
	return o
}

func extensionFunctions() map[string]glFunction {
	fs := glFunctions()
	do := func(f func(k *glCall)) func(k *glCall) any { return func(k *glCall) any { f(k); return nil } }
	return map[string]glFunction{
		"drawArraysInstancedANGLE":   fs["drawArraysInstanced"],
		"drawElementsInstancedANGLE": fs["drawElementsInstanced"],
		"vertexAttribDivisorANGLE":   fs["vertexAttribDivisor"],
		"createVertexArrayOES":       {0, fs["createVertexArray"].run},
		"deleteVertexArrayOES":       {0, fs["deleteVertexArray"].run},
		"isVertexArrayOES":           {0, fs["isVertexArray"].run},
		"bindVertexArrayOES":         {0, fs["bindVertexArray"].run},
		"drawBuffersWEBGL":           fs["drawBuffers"],
		"enableiOES":                 {2, do(func(k *glCall) { k.EnableIndexed(k.u(0), k.u(1), true) })},
		"disableiOES":                {2, do(func(k *glCall) { k.EnableIndexed(k.u(0), k.u(1), false) })},
		"blendEquationiOES":          {2, do(func(k *glCall) { m := k.u(1); k.BlendEquation(k.index(0), m, m) })},
		"blendEquationSeparateiOES":  {3, do(func(k *glCall) { k.BlendEquation(k.index(0), k.u(1), k.u(2)) })},
		"blendFunciOES":              {3, do(func(k *glCall) { s, d := k.u(1), k.u(2); k.BlendFunc(k.index(0), s, d, s, d) })},
		"blendFuncSeparateiOES":      {5, do(func(k *glCall) { k.BlendFunc(k.index(0), k.u(1), k.u(2), k.u(3), k.u(4)) })},
		"colorMaskiOES":              {5, do(func(k *glCall) { k.ColorMask(k.index(0), k.b(1), k.b(2), k.b(3), k.b(4)) })},
		"getTranslatedShaderSource": {1, func(k *glCall) any {
			return k.GetTranslatedShaderSource(k.shader(0))
		}},
		"loseContext": {0, do(func(k *glCall) {
			if k.Lost() {
				k.Fail(gl.INVALID_OPERATION, "context already lost")
				return
			}
			k.Lose()
			k.lostNow(false)
		})},
		"restoreContext": {0, do(func(k *glCall) {
			switch {
			case !k.Lost():
				k.Fail(gl.INVALID_OPERATION, "context not lost")
			case !k.restorable:
				k.Fail(gl.INVALID_OPERATION, "context restoration not allowed")
			default:
				k.restore()
			}
		})},
		"multiDrawArraysWEBGL": {6, do(func(k *glCall) {
			mode, count := k.u(0), k.i(5)
			if l := k.multi(count, 1, 3); l != nil {
				for i := range int(count) {
					k.DrawArrays(mode, int32(l[0][i]), int32(l[1][i]), 1, false)
				}
			}
		})},
		"multiDrawElementsWEBGL": {7, do(func(k *glCall) {
			mode, kind, count := k.u(0), k.u(3), k.i(6)
			if l := k.multi(count, 1, 4); l != nil {
				for i := range int(count) {
					k.DrawElements(mode, int32(l[0][i]), kind, int64(int32(l[1][i])), 1, k.fn)
				}
			}
		})},
		"multiDrawArraysInstancedWEBGL": {8, do(func(k *glCall) {
			mode, count := k.u(0), k.i(7)
			if l := k.multi(count, 1, 3, 5); l != nil {
				for i := range int(count) {
					k.DrawArrays(mode, int32(l[0][i]), int32(l[1][i]), int32(l[2][i]), true)
				}
			}
		})},
		"multiDrawElementsInstancedWEBGL": {9, do(func(k *glCall) {
			mode, kind, count := k.u(0), k.u(3), k.i(8)
			if l := k.multi(count, 1, 4, 6); l != nil {
				for i := range int(count) {
					k.DrawElements(mode, int32(l[0][i]), kind, int64(int32(l[1][i])), int32(l[2][i]), k.fn)
				}
			}
		})},
	}
}

// index is argument i, a draw buffer's.
func (k *glCall) index(i int) int { return int(min(k.u(i), 1<<20)) }

// multi reads the lists of a multi-draw: arguments at each hold a list and
// the next one where it starts; nil when one is too short for count draws.
func (k *glCall) multi(count int32, at ...int) [][]uint32 {
	if count < 0 {
		k.Fail(gl.INVALID_VALUE, "negative drawcount")
		return nil
	}
	out := make([][]uint32, len(at))
	for j, i := range at {
		l, from := k.list(i, gl.INT), k.u(i+1)
		if uint64(from)+uint64(count) > uint64(len(l)) {
			k.Fail(gl.INVALID_OPERATION, "drawcount out of bounds")
			return nil
		}
		out[j] = l[from:]
	}
	return out
}
