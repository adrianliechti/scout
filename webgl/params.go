package webgl

import (
	"math"

	"github.com/adrianliechti/scout/webgl/gl"
)

func bitsOf(v ...float32) []uint32 {
	r := make([]uint32, len(v))
	for i, f := range v {
		r[i] = math.Float32bits(f)
	}
	return r
}

// GetParameter returns int64s, float64s, bools, strings, slices of them
// (or of int32, uint32 and float32 for typed arrays), objects and nil.
func (c *Context) GetParameter(p uint32) any {
	const fn = "getParameter"
	if c.lost {
		return nil
	}
	l := &c.info.Limits
	num := func(v int) any { return int64(v) }
	s := &c.screen
	switch p {
	case gl.ACTIVE_TEXTURE:
		return num(gl.TEXTURE0 + c.unit)
	case gl.ALIASED_LINE_WIDTH_RANGE:
		return []float32{1, l.LineWidth}
	case gl.ALIASED_POINT_SIZE_RANGE:
		return []float32{1, l.PointSize}
	case gl.RED_BITS, gl.GREEN_BITS, gl.BLUE_BITS, gl.ALPHA_BITS, gl.DEPTH_BITS, gl.STENCIL_BITS:
		if c.drawFB != nil && c.drawFB.check() != gl.FRAMEBUFFER_COMPLETE {
			c.fail(gl.INVALID_FRAMEBUFFER_OPERATION, fn, "framebuffer is incomplete")
			return nil
		}
		return int64(c.drawBits(p))
	case gl.ARRAY_BUFFER_BINDING:
		return c.arrayBuffer
	case gl.ELEMENT_ARRAY_BUFFER_BINDING:
		return c.vao.index
	case gl.BLEND, gl.CULL_FACE, gl.DEPTH_TEST, gl.DITHER, gl.POLYGON_OFFSET_FILL, gl.SCISSOR_TEST, gl.STENCIL_TEST, gl.SAMPLE_ALPHA_TO_COVERAGE, gl.SAMPLE_COVERAGE:
		return c.IsEnabled(p)
	case gl.BLEND_COLOR:
		return append([]float32(nil), c.blendColor[:]...)
	case gl.BLEND_SRC_RGB, gl.BLEND_SRC_ALPHA, gl.BLEND_DST_RGB, gl.BLEND_DST_ALPHA, gl.BLEND_EQUATION_RGB, gl.BLEND_EQUATION_ALPHA, gl.COLOR_WRITEMASK:
		return c.blendParameter(p, 0)
	case gl.COLOR_CLEAR_VALUE:
		return append([]float32(nil), c.clearColor[:]...)
	case gl.COMPRESSED_TEXTURE_FORMATS:
		return []uint32{}
	case gl.CULL_FACE_MODE:
		return num(int(c.cullFace))
	case gl.FRONT_FACE:
		return num(int(c.frontFace))
	case gl.CURRENT_PROGRAM:
		return c.program
	case gl.DEPTH_CLEAR_VALUE:
		return float64(c.clearDepth)
	case gl.DEPTH_FUNC:
		return num(int(c.depthFunc))
	case gl.DEPTH_RANGE:
		return append([]float32(nil), c.depthRange[:]...)
	case gl.DEPTH_WRITEMASK:
		return c.depthMask
	case gl.FRAMEBUFFER_BINDING:
		return c.drawFB
	case gl.RENDERBUFFER_BINDING:
		return c.renderbuf
	case gl.GENERATE_MIPMAP_HINT:
		return num(int(c.mipHint))
	case gl.IMPLEMENTATION_COLOR_READ_FORMAT, gl.IMPLEMENTATION_COLOR_READ_TYPE:
		from := c.readSource(fn, false)
		if from == nil {
			return nil
		}
		a, b := c.readPair(from.f)
		if p == gl.IMPLEMENTATION_COLOR_READ_TYPE {
			a = b
		}
		return num(int(a))
	case gl.LINE_WIDTH:
		return float64(c.lineWidth)
	case gl.MAX_COMBINED_TEXTURE_IMAGE_UNITS:
		return num(c.limits.CombinedTextures)
	case gl.MAX_CUBE_MAP_TEXTURE_SIZE:
		return num(l.CubeSize)
	case gl.MAX_FRAGMENT_UNIFORM_VECTORS:
		return num(c.limits.FragmentUniformVectors)
	case gl.MAX_RENDERBUFFER_SIZE:
		return num(l.RenderbufferSize)
	case gl.MAX_TEXTURE_IMAGE_UNITS:
		return num(c.limits.FragmentTextures)
	case gl.MAX_TEXTURE_SIZE:
		return num(l.TextureSize)
	case gl.MAX_VARYING_VECTORS:
		return num(c.limits.VaryingVectors)
	case gl.MAX_VERTEX_ATTRIBS:
		return num(c.limits.VertexAttribs)
	case gl.MAX_VERTEX_TEXTURE_IMAGE_UNITS:
		return num(c.limits.VertexTextures)
	case gl.MAX_VERTEX_UNIFORM_VECTORS:
		return num(c.limits.VertexUniformVectors)
	case gl.MAX_VIEWPORT_DIMS:
		return []int32{int32(l.Viewport), int32(l.Viewport)}
	case gl.PACK_ALIGNMENT:
		return num(c.pack.align)
	case gl.UNPACK_ALIGNMENT:
		return num(c.unpack.align)
	case gl.UNPACK_FLIP_Y_WEBGL:
		return c.flipY
	case gl.UNPACK_PREMULTIPLY_ALPHA_WEBGL:
		return c.premultiply
	case gl.UNPACK_COLORSPACE_CONVERSION_WEBGL:
		return num(int(c.convert))
	case gl.POLYGON_OFFSET_FACTOR:
		return float64(c.offset[0])
	case gl.POLYGON_OFFSET_UNITS:
		return float64(c.offset[1])
	case gl.RENDERER:
		return "WebKit WebGL"
	case gl.VENDOR:
		return "WebKit"
	case gl.VERSION:
		if c.V2 {
			return "WebGL 2.0 (OpenGL ES 3.0 Chromium)"
		}
		return "WebGL 1.0 (OpenGL ES 2.0 Chromium)"
	case gl.SHADING_LANGUAGE_VERSION:
		if c.V2 {
			return "WebGL GLSL ES 3.00 (OpenGL ES GLSL ES 3.0 Chromium)"
		}
		return "WebGL GLSL ES 1.0 (OpenGL ES GLSL ES 1.0 Chromium)"
	case gl.SAMPLE_BUFFERS, gl.SAMPLES:
		n := s.samples
		if f := c.drawFB; f != nil {
			if f.check() != gl.FRAMEBUFFER_COMPLETE {
				c.fail(gl.INVALID_FRAMEBUFFER_OPERATION, fn, "framebuffer is incomplete")
				return nil
			}
			n = 1
			f.each(func(a *attachment) {
				if _, _, _, k := a.image(); k > 0 {
					n = k
				}
			})
		}
		if n < 2 {
			return num(0)
		}
		if p == gl.SAMPLE_BUFFERS {
			return num(1)
		}
		return num(n)
	case gl.SAMPLE_COVERAGE_VALUE:
		return float64(c.coverage)
	case gl.SAMPLE_COVERAGE_INVERT:
		return c.invert
	case gl.SCISSOR_BOX:
		return []int32{int32(c.scissor.X), int32(c.scissor.Y), int32(c.scissor.W), int32(c.scissor.H)}
	case gl.VIEWPORT:
		return []int32{int32(c.viewport.X), int32(c.viewport.Y), int32(c.viewport.W), int32(c.viewport.H)}
	case gl.STENCIL_CLEAR_VALUE:
		return num(int(c.clearStencil))
	case gl.STENCIL_FUNC:
		return num(int(c.front.fn))
	case gl.STENCIL_REF:
		return num(int(c.front.ref))
	case gl.STENCIL_VALUE_MASK:
		return num(int(c.front.read))
	case gl.STENCIL_WRITEMASK:
		return num(int(c.front.write))
	case gl.STENCIL_FAIL:
		return num(int(c.front.fail))
	case gl.STENCIL_PASS_DEPTH_FAIL:
		return num(int(c.front.zfail))
	case gl.STENCIL_PASS_DEPTH_PASS:
		return num(int(c.front.ok))
	case gl.STENCIL_BACK_FUNC:
		return num(int(c.back.fn))
	case gl.STENCIL_BACK_REF:
		return num(int(c.back.ref))
	case gl.STENCIL_BACK_VALUE_MASK:
		return num(int(c.back.read))
	case gl.STENCIL_BACK_WRITEMASK:
		return num(int(c.back.write))
	case gl.STENCIL_BACK_FAIL:
		return num(int(c.back.fail))
	case gl.STENCIL_BACK_PASS_DEPTH_FAIL:
		return num(int(c.back.zfail))
	case gl.STENCIL_BACK_PASS_DEPTH_PASS:
		return num(int(c.back.ok))
	case gl.SUBPIXEL_BITS:
		return num(l.SubpixelBits)
	case gl.TEXTURE_BINDING_2D:
		return c.units[c.unit].tex[Texture2D]
	case gl.TEXTURE_BINDING_CUBE_MAP:
		return c.units[c.unit].tex[TextureCube]
	}
	// extensions
	switch p {
	case gl.FRAGMENT_SHADER_DERIVATIVE_HINT:
		if c.V2 || c.exts["OES_standard_derivatives"] {
			return num(int(c.derivHint))
		}
	case gl.UNMASKED_RENDERER_WEBGL, gl.UNMASKED_VENDOR_WEBGL:
		if c.exts["WEBGL_debug_renderer_info"] {
			if p == gl.UNMASKED_VENDOR_WEBGL {
				return c.info.Vendor
			}
			return c.info.Name
		}
	case gl.VERTEX_ARRAY_BINDING:
		if c.V2 || c.exts["OES_vertex_array_object"] {
			if c.vao == c.vao0 {
				return nil
			}
			return c.vao
		}
	case gl.MAX_TEXTURE_MAX_ANISOTROPY_EXT:
		if c.exts["EXT_texture_filter_anisotropic"] {
			return num(l.Anisotropy)
		}
	case gl.MAX_COLOR_ATTACHMENTS, gl.MAX_DRAW_BUFFERS:
		if c.V2 || c.exts["WEBGL_draw_buffers"] {
			return num(c.limits.DrawBuffers)
		}
	}
	if p >= gl.DRAW_BUFFER0 && p < gl.DRAW_BUFFER0+uint32(c.limits.DrawBuffers) && (c.V2 || c.exts["WEBGL_draw_buffers"]) {
		i := int(p - gl.DRAW_BUFFER0)
		if f := c.drawFB; f != nil {
			if i < len(f.drawBuffers) {
				return num(int(f.drawBuffers[i]))
			}
			return num(gl.NONE)
		}
		if i == 0 && !s.off {
			return num(gl.BACK)
		}
		return num(gl.NONE)
	}
	if c.V2 {
		if v, ok := c.parameter2(p); ok {
			return v
		}
	}
	c.badEnum(fn, "parameter name")
	return nil
}

// drawBits is how many bits what is drawn to has for RED_BITS, DEPTH_BITS
// and so on.
func (c *Context) drawBits(p uint32) uint8 {
	d, s := c.depthFormats(c.drawFB)
	switch {
	case p == gl.DEPTH_BITS && d != nil:
		return d.bits[4]
	case p == gl.STENCIL_BITS && s != nil:
		return s.bits[5]
	case p >= gl.RED_BITS && p <= gl.ALPHA_BITS:
		if f := c.drawFormats(); len(f) > 0 && f[0] != nil {
			return f[0].bits[p-gl.RED_BITS]
		}
	}
	return 0
}

func (c *Context) blendParameter(p uint32, i int) any {
	b := &c.blend[i]
	switch p {
	case gl.BLEND_SRC_RGB:
		return int64(b.src)
	case gl.BLEND_SRC_ALPHA:
		return int64(b.srcA)
	case gl.BLEND_DST_RGB:
		return int64(b.dst)
	case gl.BLEND_DST_ALPHA:
		return int64(b.dstA)
	case gl.BLEND_EQUATION_RGB:
		return int64(b.eq)
	case gl.BLEND_EQUATION_ALPHA:
		return int64(b.eqA)
	}
	return []bool{b.r, b.g, b.b, b.a}
}

func (c *Context) parameter2(p uint32) (any, bool) {
	l := &c.info.Limits
	num := func(v int) (any, bool) { return int64(v), true }
	if to := c.storeOf(p); to != nil {
		return num(*to)
	}
	s := &c.limits
	switch p {
	case gl.COPY_READ_BUFFER_BINDING:
		return c.copyRead, true
	case gl.COPY_WRITE_BUFFER_BINDING:
		return c.copyWrite, true
	case gl.PIXEL_PACK_BUFFER_BINDING:
		return c.packBuffer, true
	case gl.PIXEL_UNPACK_BUFFER_BINDING:
		return c.unpackBuf, true
	case gl.UNIFORM_BUFFER_BINDING:
		return c.uniformBuf, true
	case gl.TRANSFORM_FEEDBACK_BUFFER_BINDING:
		return c.feedbackBuf, true
	case gl.READ_FRAMEBUFFER_BINDING:
		return c.readFB, true
	case gl.SAMPLER_BINDING:
		return c.units[c.unit].sampler, true
	case gl.TEXTURE_BINDING_3D:
		return c.units[c.unit].tex[Texture3D], true
	case gl.TEXTURE_BINDING_2D_ARRAY:
		return c.units[c.unit].tex[Texture2DArray], true
	case gl.TRANSFORM_FEEDBACK_BINDING:
		if c.feedback == c.feedback0 {
			return nil, true
		}
		return c.feedback, true
	case gl.TRANSFORM_FEEDBACK_ACTIVE:
		return c.feedback.active, true
	case gl.TRANSFORM_FEEDBACK_PAUSED:
		return c.feedback.paused, true
	case gl.RASTERIZER_DISCARD:
		return c.caps.discard, true
	case gl.READ_BUFFER:
		if f := c.readFB; f != nil {
			return num(int(f.readBuffer))
		}
		if c.screen.noRead {
			return num(gl.NONE)
		}
		return num(gl.BACK)
	case gl.MAX_3D_TEXTURE_SIZE:
		return num(l.Texture3DSize)
	case gl.MAX_ARRAY_TEXTURE_LAYERS:
		return num(l.ArrayLayers)
	case gl.MAX_CLIENT_WAIT_TIMEOUT_WEBGL:
		return num(0)
	case gl.MAX_COMBINED_FRAGMENT_UNIFORM_COMPONENTS:
		return num(s.FragmentBlocks*s.BlockSize/4 + 4*s.FragmentUniformVectors)
	case gl.MAX_COMBINED_VERTEX_UNIFORM_COMPONENTS:
		return num(s.VertexBlocks*s.BlockSize/4 + 4*s.VertexUniformVectors)
	case gl.MAX_COMBINED_UNIFORM_BLOCKS:
		return num(s.CombinedBlocks)
	case gl.MAX_ELEMENT_INDEX:
		return num(math.MaxUint32 - 1)
	case gl.MAX_ELEMENTS_INDICES, gl.MAX_ELEMENTS_VERTICES:
		return num(math.MaxInt32)
	case gl.MAX_FRAGMENT_INPUT_COMPONENTS, gl.MAX_VERTEX_OUTPUT_COMPONENTS:
		return num(4*s.VaryingVectors + 4)
	case gl.MAX_FRAGMENT_UNIFORM_BLOCKS:
		return num(s.FragmentBlocks)
	case gl.MAX_VERTEX_UNIFORM_BLOCKS:
		return num(s.VertexBlocks)
	case gl.MAX_FRAGMENT_UNIFORM_COMPONENTS:
		return num(4 * s.FragmentUniformVectors)
	case gl.MAX_VERTEX_UNIFORM_COMPONENTS:
		return num(4 * s.VertexUniformVectors)
	case gl.MAX_PROGRAM_TEXEL_OFFSET:
		return num(s.MaxOffset)
	case gl.MIN_PROGRAM_TEXEL_OFFSET:
		return num(s.MinOffset)
	case gl.MAX_SAMPLES:
		return num(l.Samples)
	case gl.MAX_SERVER_WAIT_TIMEOUT:
		return num(0)
	case gl.MAX_TEXTURE_LOD_BIAS:
		return float64(16), true
	case gl.MAX_TRANSFORM_FEEDBACK_INTERLEAVED_COMPONENTS:
		return num(120)
	case gl.MAX_TRANSFORM_FEEDBACK_SEPARATE_ATTRIBS, gl.MAX_TRANSFORM_FEEDBACK_SEPARATE_COMPONENTS:
		return num(4)
	case gl.MAX_UNIFORM_BLOCK_SIZE:
		return num(s.BlockSize)
	case gl.MAX_UNIFORM_BUFFER_BINDINGS:
		return num(len(c.uniformBufs))
	case gl.MAX_VARYING_COMPONENTS:
		return num(4 * s.VaryingVectors)
	case gl.UNIFORM_BUFFER_OFFSET_ALIGNMENT:
		return num(256)
	}
	return nil, false
}

func (c *Context) GetIndexedParameter(p, i uint32) any {
	const fn = "getIndexedParameter"
	if c.lost {
		return nil
	}
	list := c.uniformBufs
	switch p {
	case gl.TRANSFORM_FEEDBACK_BUFFER_BINDING, gl.TRANSFORM_FEEDBACK_BUFFER_START, gl.TRANSFORM_FEEDBACK_BUFFER_SIZE:
		list = c.feedback.bufs
	case gl.UNIFORM_BUFFER_BINDING, gl.UNIFORM_BUFFER_START, gl.UNIFORM_BUFFER_SIZE:
	case gl.BLEND_SRC_RGB, gl.BLEND_SRC_ALPHA, gl.BLEND_DST_RGB, gl.BLEND_DST_ALPHA, gl.BLEND_EQUATION_RGB, gl.BLEND_EQUATION_ALPHA, gl.COLOR_WRITEMASK:
		if c.exts["OES_draw_buffers_indexed"] {
			if !c.drawBufferIndex(fn, i) {
				return nil
			}
			return c.blendParameter(p, int(i))
		}
		fallthrough
	default:
		c.badEnum(fn, "parameter name")
		return nil
	}
	if i >= uint32(len(list)) {
		c.fail(gl.INVALID_VALUE, fn, "index out of range")
		return nil
	}
	switch p {
	case gl.TRANSFORM_FEEDBACK_BUFFER_BINDING, gl.UNIFORM_BUFFER_BINDING:
		return list[i].buf
	case gl.TRANSFORM_FEEDBACK_BUFFER_START, gl.UNIFORM_BUFFER_START:
		return int64(list[i].at)
	}
	return int64(list[i].size)
}

func (c *Context) GetInternalformatParameter(target, internal, p uint32) any {
	const fn = "getInternalformatParameter"
	if c.lost {
		return nil
	}
	f := c.renderFormat(internal)
	switch {
	case target != gl.RENDERBUFFER:
		c.badEnum(fn, "target")
	case f == nil:
		c.badEnum(fn, "internalformat")
	case p != gl.SAMPLES:
		c.badEnum(fn, "parameter name")
	case f.ints():
		return []int32{}
	default:
		return []int32{int32(c.info.Limits.Samples)}
	}
	return nil
}
