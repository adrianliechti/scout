package webgl

import (
	"math"
	"math/bits"

	"github.com/adrianliechti/scout/webgl/gl"
)

// Renderbuffer is a WebGLRenderbuffer.
type Renderbuffer struct {
	Object
	drv       Texture
	f         *texFormat
	internal  uint32 // as the page named it
	w, h      int
	samples   int
	everBound bool
}

// Framebuffer is a WebGLFramebuffer.
type Framebuffer struct {
	Object
	colors      [maxDrawBuffers]attachment
	depth       attachment
	stencil     attachment
	both        attachment // WebGL 1's DEPTH_STENCIL_ATTACHMENT
	drawBuffers []uint32
	readBuffer  uint32
	everBound   bool

	// what follows from the attachments, until ctx.gen moves on
	gen    uint64
	status uint32
	target Target
}

// attachment is an image of a texture, or a renderbuffer.
type attachment struct {
	tex         *TextureObject
	rb          *Renderbuffer
	level       int
	layer, face int
}

func (a *attachment) none() bool { return a.tex == nil && a.rb == nil }

// changed is called when an image that may be attached becomes another.
func (c *Context) changed() { c.gen++ }

func (c *Context) CreateRenderbuffer() *Renderbuffer {
	return &Renderbuffer{Object: Object{ctx: c}, internal: gl.RGBA4}
}

func (c *Context) IsRenderbuffer(r *Renderbuffer) bool {
	return !c.lost && r != nil && r.ctx == c && !r.deleted && r.everBound
}

func (c *Context) DeleteRenderbuffer(r *Renderbuffer) {
	if !c.deletable("deleteRenderbuffer", r, r == nil) {
		return
	}
	r.deleted = true
	if c.renderbuf == r {
		c.renderbuf = nil
	}
	for _, fb := range []*Framebuffer{c.drawFB, c.readFB} {
		if fb != nil {
			fb.detach(func(a *attachment) bool { return a.rb == r })
		}
	}
}

func (c *Context) BindRenderbuffer(target uint32, r *Renderbuffer) {
	const fn = "bindRenderbuffer"
	if c.lost || !c.ownOrNil(fn, r, r == nil) {
		return
	}
	if target != gl.RENDERBUFFER {
		c.badEnum(fn, "target")
		return
	}
	if r != nil {
		r.everBound = true
	}
	c.renderbuf = r
}

// renderFormat is the format of a renderbuffer.
func (c *Context) renderFormat(internal uint32) *texFormat {
	if !c.V2 {
		switch internal {
		case gl.RGBA4, gl.RGB565, gl.RGB5_A1, gl.DEPTH_COMPONENT16, gl.STENCIL_INDEX8:
		case gl.DEPTH_STENCIL:
			return sized[gl.DEPTH24_STENCIL8]
		case gl.RGBA32F:
			if !c.exts["WEBGL_color_buffer_float"] {
				return nil
			}
		case gl.RGBA16F, gl.RGB16F:
			if !c.exts["EXT_color_buffer_half_float"] {
				return nil
			}
		case gl.SRGB8_ALPHA8:
			if !c.exts["EXT_sRGB"] {
				return nil
			}
		default:
			return nil
		}
		return sized[internal]
	}
	if internal == gl.DEPTH_STENCIL {
		return sized[gl.DEPTH24_STENCIL8]
	}
	f := sized[internal]
	if f == nil || !f.color && !c.renderable(f) {
		return nil
	}
	return f
}

// renderable tells whether a format can be drawn to.
func (c *Context) renderable(f *texFormat) bool {
	if f.color {
		return !f.isDepth()
	}
	switch f.drv {
	case R16F, RG16F, RGBA16F:
		if c.V2 {
			return f.base != gl.RGB && (c.exts["EXT_color_buffer_float"] || c.exts["EXT_color_buffer_half_float"])
		}
		return c.exts["EXT_color_buffer_half_float"] && (f.base == gl.RGBA || f.base == gl.RGB)
	case R32F, RG32F, RGBA32F:
		if c.V2 {
			return f.base != gl.RGB && c.exts["EXT_color_buffer_float"]
		}
		return c.exts["WEBGL_color_buffer_float"] && (f.base == gl.RGBA || f.base == gl.RGB)
	case RG11B10F:
		return c.V2 && c.exts["EXT_color_buffer_float"]
	}
	return false
}

func (c *Context) RenderbufferStorage(target uint32, samples int32, internal uint32, w, h int32, multi bool) {
	fn := "renderbufferStorage"
	if multi {
		fn = "renderbufferStorageMultisample"
	}
	if c.lost {
		return
	}
	r := c.renderbuf
	most := int32(c.info.Limits.RenderbufferSize)
	f := c.renderFormat(internal)
	switch {
	case target != gl.RENDERBUFFER:
		c.badEnum(fn, "target")
		return
	case r == nil:
		c.fail(gl.INVALID_OPERATION, fn, "no bound renderbuffer")
		return
	case f == nil:
		c.badEnum(fn, "internalformat")
		return
	case w < 0 || h < 0 || w > most || h > most || samples < 0:
		c.fail(gl.INVALID_VALUE, fn, "invalid size or samples")
		return
	case samples > 0 && internal == gl.DEPTH_STENCIL:
		c.fail(gl.INVALID_OPERATION, fn, "internalformat invalid for samples > 0")
		return
	case int(samples) > c.info.Limits.Samples || samples > 0 && f.ints():
		c.fail(gl.INVALID_OPERATION, fn, "samples out of range")
		return
	}
	if r.drv != nil {
		r.drv.Free()
		r.drv = nil
	}
	r.f, r.internal, r.w, r.h, r.samples = f, internal, int(w), int(h), 0
	n := 1
	if samples > 0 {
		n = c.info.Limits.Samples
		r.samples = n
	}
	c.changed()
	if w == 0 || h == 0 {
		return
	}
	t, err := c.drv.NewTexture(TextureDesc{Kind: Texture2D, Format: f.drv, W: r.w, H: r.h, D: 1, Levels: 1, Samples: n, Swizzle: NoSwizzle, Target: true})
	if err != nil {
		c.fail(gl.OUT_OF_MEMORY, fn, "%v", err)
		return
	}
	r.drv = t
	switch {
	case f.opaque:
		c.fillAlpha(t, r.w, r.h)
	case f.drv.Info().Depth:
		c.drv.Clear(&Clear{Target: &Target{Depth: Surface{Texture: t}, W: r.w, H: r.h}, Scissor: Rect{W: r.w, H: r.h}, Depth: true, DepthValue: 1})
	}
}

// fillAlpha gives an image without an alpha channel one that is 1.
func (c *Context) fillAlpha(t Texture, w, h int) {
	one := math.Float32bits(1)
	c.drv.Clear(&Clear{Target: &Target{Colors: []Surface{{Texture: t}}, W: w, H: h}, Scissor: Rect{W: w, H: h}, Color: []bool{true}, Value: [4]uint32{0, 0, 0, one}, Write: [4]bool{true, true, true, true}})
}

func (c *Context) GetRenderbufferParameter(target, p uint32) any {
	const fn = "getRenderbufferParameter"
	if c.lost {
		return nil
	}
	if target != gl.RENDERBUFFER {
		c.badEnum(fn, "target")
		return nil
	}
	r := c.renderbuf
	if r == nil {
		c.fail(gl.INVALID_OPERATION, fn, "no renderbuffer bound")
		return nil
	}
	var b [6]uint8
	if r.f != nil {
		b = r.f.bits
	}
	switch p {
	case gl.RENDERBUFFER_WIDTH:
		return int64(r.w)
	case gl.RENDERBUFFER_HEIGHT:
		return int64(r.h)
	case gl.RENDERBUFFER_INTERNAL_FORMAT:
		return int64(r.internal)
	case gl.RENDERBUFFER_RED_SIZE, gl.RENDERBUFFER_GREEN_SIZE, gl.RENDERBUFFER_BLUE_SIZE, gl.RENDERBUFFER_ALPHA_SIZE, gl.RENDERBUFFER_DEPTH_SIZE, gl.RENDERBUFFER_STENCIL_SIZE:
		return int64(b[p-gl.RENDERBUFFER_RED_SIZE])
	case gl.RENDERBUFFER_SAMPLES:
		if c.V2 {
			return int64(r.samples)
		}
	}
	c.badEnum(fn, "parameter name")
	return nil
}

// ---- framebuffers

func (c *Context) CreateFramebuffer() *Framebuffer {
	return &Framebuffer{Object: Object{ctx: c}, drawBuffers: []uint32{gl.COLOR_ATTACHMENT0}, readBuffer: gl.COLOR_ATTACHMENT0}
}

func (c *Context) IsFramebuffer(f *Framebuffer) bool {
	return !c.lost && f != nil && f.ctx == c && !f.deleted && f.everBound
}

func (c *Context) DeleteFramebuffer(f *Framebuffer) {
	if !c.deletable("deleteFramebuffer", f, f == nil) {
		return
	}
	f.deleted = true
	if c.drawFB == f {
		c.drawFB = nil
	}
	if c.readFB == f {
		c.readFB = nil
	}
}

func (c *Context) BindFramebuffer(target uint32, f *Framebuffer) {
	const fn = "bindFramebuffer"
	if c.lost || !c.ownOrNil(fn, f, f == nil) {
		return
	}
	switch {
	case target == gl.FRAMEBUFFER:
		c.drawFB, c.readFB = f, f
	case target == gl.DRAW_FRAMEBUFFER && c.V2:
		c.drawFB = f
	case target == gl.READ_FRAMEBUFFER && c.V2:
		c.readFB = f
	default:
		c.badEnum(fn, "target")
		return
	}
	if f != nil {
		f.everBound = true
	}
}

func (f *Framebuffer) each(do func(a *attachment)) {
	for i := range f.colors {
		do(&f.colors[i])
	}
	do(&f.depth)
	do(&f.stencil)
	do(&f.both)
}

func (f *Framebuffer) detach(which func(a *attachment) bool) {
	f.each(func(a *attachment) {
		if which(a) {
			*a = attachment{}
			f.ctx.changed()
		}
	})
}

// boundFB returns the framebuffer a target names; ok is false after a
// failure, and the framebuffer nil for the drawing buffer.
func (c *Context) boundFB(fn string, target uint32) (f *Framebuffer, ok bool) {
	switch {
	case target == gl.FRAMEBUFFER || target == gl.DRAW_FRAMEBUFFER && c.V2:
		return c.drawFB, true
	case target == gl.READ_FRAMEBUFFER && c.V2:
		return c.readFB, true
	}
	c.badEnum(fn, "target")
	return nil, false
}

func (c *Context) maxColors() int {
	if c.V2 || c.exts["WEBGL_draw_buffers"] {
		return c.limits.DrawBuffers
	}
	return 1
}

// points are the attachments a name stands for.
func (c *Context) points(f *Framebuffer, name uint32) []*attachment {
	switch {
	case name >= gl.COLOR_ATTACHMENT0 && name < gl.COLOR_ATTACHMENT0+uint32(c.maxColors()):
		return []*attachment{&f.colors[name-gl.COLOR_ATTACHMENT0]}
	case name == gl.DEPTH_ATTACHMENT:
		return []*attachment{&f.depth}
	case name == gl.STENCIL_ATTACHMENT:
		return []*attachment{&f.stencil}
	case name == gl.DEPTH_STENCIL_ATTACHMENT && c.V2:
		return []*attachment{&f.depth, &f.stencil}
	case name == gl.DEPTH_STENCIL_ATTACHMENT:
		return []*attachment{&f.both}
	}
	return nil
}

func (c *Context) attach(fn string, target, point uint32, a attachment) {
	f, ok := c.boundFB(fn, target)
	if !ok {
		return
	}
	if f == nil {
		c.fail(gl.INVALID_OPERATION, fn, "no framebuffer bound")
		return
	}
	to := c.points(f, point)
	if to == nil {
		c.badEnum(fn, "attachment")
		return
	}
	for _, p := range to {
		*p = a
	}
	c.changed()
}

func (c *Context) FramebufferRenderbuffer(target, point, rbTarget uint32, r *Renderbuffer) {
	const fn = "framebufferRenderbuffer"
	if c.lost || !c.ownOrNil(fn, r, r == nil) {
		return
	}
	if rbTarget != gl.RENDERBUFFER {
		c.badEnum(fn, "renderbuffer target")
		return
	}
	if r != nil && !r.everBound {
		c.fail(gl.INVALID_OPERATION, fn, "renderbuffer has never been bound")
		return
	}
	c.attach(fn, target, point, attachment{rb: r})
}

func (c *Context) FramebufferTexture2D(target, point, texTarget uint32, t *TextureObject, level int32) {
	const fn = "framebufferTexture2D"
	if c.lost || !c.ownOrNil(fn, t, t == nil) {
		return
	}
	a := attachment{tex: t, level: int(level)}
	want := uint32(gl.TEXTURE_2D)
	switch {
	case texTarget == gl.TEXTURE_2D:
	case texTarget >= gl.TEXTURE_CUBE_MAP_POSITIVE_X && texTarget <= gl.TEXTURE_CUBE_MAP_NEGATIVE_Z:
		a.face, want = int(texTarget-gl.TEXTURE_CUBE_MAP_POSITIVE_X), gl.TEXTURE_CUBE_MAP
	default:
		c.badEnum(fn, "texture target")
		return
	}
	if t == nil {
		a = attachment{}
	} else {
		if t.target != want {
			c.fail(gl.INVALID_OPERATION, fn, "the texture's target does not match")
			return
		}
		if level != 0 && !c.V2 && !c.exts["OES_fbo_render_mipmap"] {
			c.fail(gl.INVALID_VALUE, fn, "Mipmap level must be 0 when attaching a texture.")
			return
		}
		if level < 0 || int(level) >= bits.Len(uint(c.maxSize(t.kind))) {
			c.fail(gl.INVALID_VALUE, fn, "Level of detail outside of range.")
			return
		}
	}
	c.attach(fn, target, point, a)
}

func (c *Context) FramebufferTextureLayer(target, point uint32, t *TextureObject, level, layer int32) {
	const fn = "framebufferTextureLayer"
	if c.lost || !c.ownOrNil(fn, t, t == nil) {
		return
	}
	a := attachment{tex: t, level: int(level), layer: int(layer)}
	if t == nil {
		a = attachment{}
	} else {
		if t.target != gl.TEXTURE_3D && t.target != gl.TEXTURE_2D_ARRAY {
			c.fail(gl.INVALID_OPERATION, fn, "invalid texture type")
			return
		}
		layers := c.info.Limits.ArrayLayers
		if t.kind == Texture3D {
			layers = c.maxSize(t.kind)
		}
		if level < 0 || int(level) >= bits.Len(uint(c.maxSize(t.kind))) {
			c.fail(gl.INVALID_VALUE, fn, "level out of range")
			return
		}
		if layer < 0 || int(layer) >= layers {
			c.fail(gl.INVALID_VALUE, fn, "layer out of range")
			return
		}
	}
	c.attach(fn, target, point, a)
}

// format and size of what is attached; nil if there is no image.
func (a *attachment) image() (f *texFormat, w, h, samples int) {
	if a.rb != nil {
		return a.rb.f, a.rb.w, a.rb.h, a.rb.samples
	}
	if a.tex == nil {
		return nil, 0, 0, 0
	}
	m := a.tex.image(a.face, a.level)
	if m == nil || a.layer >= m.d {
		return nil, 0, 0, 0
	}
	return m.f, m.w, m.h, 0
}

// surface is the driver's image, made ready.
func (a *attachment) surface() Surface {
	if a.rb != nil {
		return Surface{Texture: a.rb.drv}
	}
	if a.tex == nil {
		return Surface{}
	}
	d := a.tex.realize()
	if d == nil {
		return Surface{}
	}
	return Surface{Texture: d, Level: a.level, Layer: a.layer + a.face}
}

// depths are the attachments that depth and stencil use.
func (f *Framebuffer) depths() (d, s *attachment) {
	if !f.both.none() {
		return &f.both, &f.both
	}
	return &f.depth, &f.stencil
}

// check works out the framebuffer's status and target.
func (f *Framebuffer) check() uint32 {
	c := f.ctx
	if f.gen == c.gen && f.status != 0 {
		return f.status
	}
	f.status = f.examine()
	if f.status == gl.FRAMEBUFFER_COMPLETE {
		t := &f.target
		t.Colors = t.Colors[:0]
		for i, b := range f.drawBuffers {
			s := Surface{}
			if b != gl.NONE && i < len(f.colors) {
				s = f.colors[i].surface()
			}
			t.Colors = append(t.Colors, s)
		}
		t.Depth, t.Stencil = Surface{}, Surface{}
		d, s := f.depths()
		if m, _, _, _ := d.image(); m != nil && m.drv.Info().Depth {
			t.Depth = d.surface()
		}
		if m, _, _, _ := s.image(); m != nil && m.drv.Info().Stencil {
			t.Stencil = s.surface()
		}
	}
	f.gen = c.gen // (surfaces may have changed it)
	return f.status
}

func (f *Framebuffer) examine() uint32 {
	c := f.ctx
	if !c.V2 {
		n := 0
		for _, a := range []*attachment{&f.depth, &f.stencil, &f.both} {
			if !a.none() {
				n++
			}
		}
		if n > 1 {
			return gl.FRAMEBUFFER_UNSUPPORTED
		}
	}
	any := false
	w, h, samples := -1, -1, 0
	status := uint32(0)
	see := func(a *attachment, fits func(m *texFormat) bool) {
		if a.none() || status != 0 {
			return
		}
		m, iw, ih, n := a.image()
		if m == nil || iw == 0 || ih == 0 || !fits(m) || a.tex != nil && !f.attachable(a) {
			status = gl.FRAMEBUFFER_INCOMPLETE_ATTACHMENT
			return
		}
		if any {
			if iw != w || ih != h {
				status = gl.FRAMEBUFFER_INCOMPLETE_DIMENSIONS
				return
			}
			if n != samples {
				status = gl.FRAMEBUFFER_INCOMPLETE_MULTISAMPLE
				return
			}
		}
		any, w, h, samples = true, iw, ih, n
	}
	for i := range f.colors {
		see(&f.colors[i], c.renderable)
	}
	isDepth := func(m *texFormat) bool { return m.drv.Info().Depth }
	isStencil := func(m *texFormat) bool { return m.drv.Info().Stencil }
	if c.V2 {
		see(&f.depth, isDepth)
		see(&f.stencil, isStencil)
	} else {
		see(&f.depth, func(m *texFormat) bool { return m.base == gl.DEPTH_COMPONENT })
		see(&f.stencil, func(m *texFormat) bool { return m.base == gl.STENCIL_INDEX8 })
		see(&f.both, func(m *texFormat) bool { return m.base == gl.DEPTH_STENCIL })
	}
	switch {
	case status != 0:
		return status
	case !any:
		return gl.FRAMEBUFFER_INCOMPLETE_MISSING_ATTACHMENT
	case c.V2 && !f.depth.none() && !f.stencil.none() && f.depth != f.stencil:
		return gl.FRAMEBUFFER_UNSUPPORTED
	}
	for i := range f.colors {
		for k := range i {
			if !f.colors[i].none() && f.colors[i] == f.colors[k] { // an image can't get two outputs
				return gl.FRAMEBUFFER_UNSUPPORTED
			}
		}
	}
	f.target.W, f.target.H = w, h
	return gl.FRAMEBUFFER_COMPLETE
}

// attachable: the level has to be one the driver's texture gets.
func (f *Framebuffer) attachable(a *attachment) bool {
	t := a.tex
	if b := t.baseLevel(); f.ctx.V2 && t.immutable == 0 && a.level != b {
		if a.level < b || a.level > t.last() {
			return false
		}
		for l := b; l <= t.last(); l++ {
			if !t.fits(l) {
				return false
			}
		}
		return true
	}
	for l := min(t.baseLevel(), a.level); l <= a.level; l++ {
		if l >= t.baseLevel() && !t.fits(l) {
			return a.level == 0 && t.kind == TextureCube // (see realize)
		}
	}
	return t.fits(a.level)
}

func (c *Context) CheckFramebufferStatus(target uint32) uint32 {
	if c.lost {
		return gl.FRAMEBUFFER_UNSUPPORTED
	}
	f, ok := c.boundFB("checkFramebufferStatus", target)
	if !ok {
		return 0
	}
	if f == nil {
		return gl.FRAMEBUFFER_COMPLETE
	}
	return f.check()
}

func (c *Context) GetFramebufferAttachmentParameter(target, point, p uint32) any {
	const fn = "getFramebufferAttachmentParameter"
	if c.lost {
		return nil
	}
	f, ok := c.boundFB(fn, target)
	if !ok {
		return nil
	}
	var a attachment
	var m *texFormat
	component := point
	if f == nil {
		if !c.V2 {
			c.fail(gl.INVALID_OPERATION, fn, "no framebuffer bound")
			return nil
		}
		has := true
		switch point {
		case gl.BACK:
			if m = sized[gl.RGBA8]; !c.Attrs.Alpha {
				m = sized[gl.RGB8]
			}
		case gl.DEPTH:
			m, has = sized[gl.DEPTH24_STENCIL8], c.Attrs.Depth
		case gl.STENCIL:
			m, has = sized[gl.DEPTH24_STENCIL8], c.Attrs.Stencil
		default:
			c.badEnum(fn, "attachment")
			return nil
		}
		if p == gl.FRAMEBUFFER_ATTACHMENT_OBJECT_TYPE {
			if !has {
				return int64(gl.NONE)
			}
			return int64(gl.FRAMEBUFFER_DEFAULT)
		}
		if !has {
			c.fail(gl.INVALID_OPERATION, fn, "no such buffer")
			return nil
		}
	} else {
		to := c.points(f, point)
		if to == nil {
			c.badEnum(fn, "attachment")
			return nil
		}
		if len(to) == 2 && (to[0].tex != to[1].tex || to[0].rb != to[1].rb) {
			c.fail(gl.INVALID_OPERATION, fn, "different objects are bound to the depth and stencil attachment points")
			return nil
		}
		a = *to[0]
		m, _, _, _ = a.image()
		if a.none() {
			switch {
			case p == gl.FRAMEBUFFER_ATTACHMENT_OBJECT_TYPE:
				return int64(gl.NONE)
			case p == gl.FRAMEBUFFER_ATTACHMENT_OBJECT_NAME && c.V2:
				return nil
			}
			if c.V2 {
				c.fail(gl.INVALID_OPERATION, fn, "nothing attached")
			} else {
				c.badEnum(fn, "parameter name")
			}
			return nil
		}
		switch p {
		case gl.FRAMEBUFFER_ATTACHMENT_OBJECT_TYPE:
			if a.rb != nil {
				return int64(gl.RENDERBUFFER)
			}
			return int64(gl.TEXTURE)
		case gl.FRAMEBUFFER_ATTACHMENT_OBJECT_NAME:
			if a.rb != nil {
				return a.rb
			}
			return a.tex
		case gl.FRAMEBUFFER_ATTACHMENT_TEXTURE_LEVEL:
			if a.tex != nil {
				return int64(a.level)
			}
		case gl.FRAMEBUFFER_ATTACHMENT_TEXTURE_CUBE_MAP_FACE:
			if a.tex != nil {
				if a.tex.kind != TextureCube {
					return int64(0)
				}
				return int64(gl.TEXTURE_CUBE_MAP_POSITIVE_X + a.face)
			}
		case gl.FRAMEBUFFER_ATTACHMENT_TEXTURE_LAYER:
			if a.tex != nil && c.V2 {
				return int64(a.layer)
			}
		}
	}
	if c.V2 || c.exts["EXT_sRGB"] && p == gl.FRAMEBUFFER_ATTACHMENT_COLOR_ENCODING_EXT || c.exts["WEBGL_color_buffer_float"] && p == gl.FRAMEBUFFER_ATTACHMENT_COMPONENT_TYPE_EXT {
		var b [6]uint8
		if m != nil {
			b = m.bits
		}
		switch p {
		case gl.FRAMEBUFFER_ATTACHMENT_RED_SIZE:
			return int64(b[0])
		case gl.FRAMEBUFFER_ATTACHMENT_GREEN_SIZE:
			return int64(b[1])
		case gl.FRAMEBUFFER_ATTACHMENT_BLUE_SIZE:
			return int64(b[2])
		case gl.FRAMEBUFFER_ATTACHMENT_ALPHA_SIZE:
			return int64(b[3])
		case gl.FRAMEBUFFER_ATTACHMENT_DEPTH_SIZE:
			return int64(b[4])
		case gl.FRAMEBUFFER_ATTACHMENT_STENCIL_SIZE:
			return int64(b[5])
		case gl.FRAMEBUFFER_ATTACHMENT_COLOR_ENCODING:
			if m != nil && m.drv == SRGB8A8 {
				return int64(gl.SRGB)
			}
			return int64(gl.LINEAR)
		case gl.FRAMEBUFFER_ATTACHMENT_COMPONENT_TYPE:
			if component == gl.DEPTH_STENCIL_ATTACHMENT {
				c.fail(gl.INVALID_OPERATION, fn, "component type cannot be queried for DEPTH_STENCIL_ATTACHMENT")
				return nil
			}
			if m == nil {
				return int64(gl.NONE)
			}
			return int64(componentKind(m, component))
		}
	}
	c.badEnum(fn, "parameter name")
	return nil
}

func componentKind(m *texFormat, point uint32) uint32 {
	switch m.drv {
	case R8Snorm, RG8Snorm, RGBA8Snorm:
		return gl.SIGNED_NORMALIZED
	case Depth32F, Depth32FStencil8:
		if point == gl.STENCIL_ATTACHMENT {
			return gl.UNSIGNED_INT
		}
		return gl.FLOAT
	case Depth24Stencil8, Stencil8:
		if point == gl.STENCIL_ATTACHMENT || point == gl.STENCIL {
			return gl.UNSIGNED_INT
		}
	}
	switch {
	case isFloatFormat(m.drv):
		return gl.FLOAT
	case m.drv.Info().Class == ClassInt:
		return gl.INT
	case m.drv.Info().Class == ClassUint:
		return gl.UNSIGNED_INT
	}
	return gl.UNSIGNED_NORMALIZED
}

func (c *Context) DrawBuffers(list []uint32) {
	const fn = "drawBuffers"
	if c.lost {
		return
	}
	f := c.drawFB
	if f == nil {
		switch {
		case len(list) != 1:
			c.fail(gl.INVALID_OPERATION, fn, "the number of buffers is not 1")
		case list[0] != gl.BACK && list[0] != gl.NONE:
			c.fail(gl.INVALID_OPERATION, fn, "BACK or NONE")
		default:
			c.screen.off = list[0] == gl.NONE
		}
		return
	}
	if len(list) > c.limits.DrawBuffers {
		c.fail(gl.INVALID_VALUE, fn, "more than max draw buffers")
		return
	}
	for i, b := range list {
		if b != gl.NONE && b != gl.COLOR_ATTACHMENT0+uint32(i) {
			if b == gl.BACK || b >= gl.COLOR_ATTACHMENT0 && b < gl.COLOR_ATTACHMENT0+32 {
				c.fail(gl.INVALID_OPERATION, fn, "COLOR_ATTACHMENTi_EXT or NONE")
			} else {
				c.badEnum(fn, "buffer")
			}
			return
		}
	}
	f.drawBuffers = append([]uint32(nil), list...)
	c.changed()
}

func (c *Context) ReadBuffer(b uint32) {
	const fn = "readBuffer"
	if c.lost {
		return
	}
	switch {
	case b != gl.BACK && b != gl.NONE && !(b >= gl.COLOR_ATTACHMENT0 && b < gl.COLOR_ATTACHMENT0+32):
		c.badEnum(fn, "read buffer")
	case c.readFB == nil && b >= gl.COLOR_ATTACHMENT0, c.readFB != nil && (b == gl.BACK || b >= gl.COLOR_ATTACHMENT0+uint32(c.limits.DrawBuffers)):
		c.fail(gl.INVALID_OPERATION, fn, "invalid read buffer")
	case c.readFB == nil:
		c.screen.noRead = b == gl.NONE
	default:
		c.readFB.readBuffer = b
	}
}

// readFrom is what reading the framebuffer reads.
type readFrom struct {
	surface Surface
	f       *texFormat
	w, h    int
}

// readSource is the color image to read from; single: it can't have
// several samples.
func (c *Context) readSource(fn string, single bool) *readFrom {
	f := c.readFB
	if f == nil {
		if c.screen.noRead {
			c.fail(gl.INVALID_OPERATION, fn, "no image to read from")
			return nil
		}
		return c.screen.source()
	}
	if f.check() != gl.FRAMEBUFFER_COMPLETE {
		c.fail(gl.INVALID_FRAMEBUFFER_OPERATION, fn, "framebuffer is incomplete")
		return nil
	}
	if f.readBuffer == gl.NONE {
		c.fail(gl.INVALID_OPERATION, fn, "no image to read from")
		return nil
	}
	a := &f.colors[f.readBuffer-gl.COLOR_ATTACHMENT0]
	m, w, h, samples := a.image()
	if m == nil {
		c.fail(gl.INVALID_OPERATION, fn, "no image to read from")
		return nil
	}
	if single && samples > 0 {
		c.fail(gl.INVALID_OPERATION, fn, "cannot read from a multisample framebuffer")
		return nil
	}
	return &readFrom{a.surface(), m, w, h}
}

// readPair is the format and type besides RGBA's that readPixels takes.
func (c *Context) readPair(f *texFormat) (format, kind uint32) {
	i := f.drv.Info()
	format = map[uint32]uint32{gl.RED: gl.RED, gl.RG: gl.RG, gl.RGB: gl.RGB, gl.RGBA: gl.RGBA}[f.base]
	if i.Class != ClassFloat {
		format = map[uint32]uint32{gl.RED: gl.RED_INTEGER, gl.RG: gl.RG_INTEGER, gl.RGB: gl.RGB_INTEGER, gl.RGBA: gl.RGBA_INTEGER}[f.base]
	}
	switch f.drv {
	case R16F, RG16F, RGBA16F:
		if kind = tH; !c.V2 {
			kind = tHO
		}
	case R32F, RG32F, RGBA32F:
		kind = tF
	case RG11B10F:
		kind = gl.UNSIGNED_INT_10F_11F_11F_REV
	case RGB10A2, RGB10A2UI:
		kind = t1010
	case R8I, RG8I, RGBA8I:
		kind = tB
	case R16I, RG16I, RGBA16I:
		kind = tS
	case R16UI, RG16UI, RGBA16UI:
		kind = tUS
	case R32I, RG32I, RGBA32I:
		kind = tI
	case R32UI, RG32UI, RGBA32UI:
		kind = tUI
	default:
		kind = tUB
	}
	switch f.name {
	case gl.RGB565:
		kind = t565
	case gl.RGBA4:
		kind = t4444
	case gl.RGB5_A1:
		kind = t5551
	}
	return format, kind
}

// ReadPixels reads the framebuffer to a page's memory, or with fromBuffer
// to PIXEL_PACK_BUFFER at an offset. viewKind is the type of the view's
// elements.
func (c *Context) ReadPixels(x, y, w, h int32, format, kind uint32, to []byte, viewKind uint32, toBuffer bool, at int64) {
	const fn = "readPixels"
	if c.lost {
		return
	}
	switch format {
	case gl.ALPHA, gl.RGB, gl.RGBA:
	case gl.RED, gl.RG, gl.RED_INTEGER, gl.RG_INTEGER, gl.RGB_INTEGER, gl.RGBA_INTEGER:
		if !c.V2 {
			c.badEnum(fn, "format")
			return
		}
	default:
		c.badEnum(fn, "format")
		return
	}
	if kind == gl.UNSIGNED_INT_24_8 || kind == gl.FLOAT_32_UNSIGNED_INT_24_8_REV {
		c.badEnum(fn, "type")
		return
	}
	l, ok := layoutOf(format, kind)
	if !ok && c.V2 && c.knownKind(kind) {
		c.fail(gl.INVALID_OPERATION, fn, "invalid format and type combination")
		return
	}
	if !ok || !c.V2 && kind != tUB && kind != t565 && kind != t4444 && kind != t5551 && kind != tF && kind != tHO {
		c.badEnum(fn, "type")
		return
	}
	if w < 0 || h < 0 {
		c.fail(gl.INVALID_VALUE, fn, "invalid dimensions")
		return
	}
	if toBuffer && at < 0 {
		c.fail(gl.INVALID_VALUE, fn, "offset < 0")
		return
	}
	from := c.readSource(fn, true)
	if from == nil {
		return
	}
	f := from.f
	info := f.drv.Info()
	good := false
	switch {
	case info.Class == ClassInt:
		good = format == gl.RGBA_INTEGER && kind == tI
	case info.Class == ClassUint:
		good = format == gl.RGBA_INTEGER && kind == tUI
	case isFloatFormat(f.drv):
		good = format == gl.RGBA && kind == tF
	default:
		good = format == gl.RGBA && (kind == tUB || f.drv == RGB10A2 && kind == t1010)
	}
	if !good {
		a, b := c.readPair(f)
		good = a == format && b == kind
	}
	if !good {
		c.fail(gl.INVALID_OPERATION, fn, "format and type incompatible with the current read framebuffer")
		return
	}
	if toBuffer {
		b := c.packBuffer
		if b == nil {
			c.fail(gl.INVALID_OPERATION, fn, "no PIXEL_PACK buffer bound")
			return
		}
		if at%int64(l.size) != 0 {
			c.fail(gl.INVALID_OPERATION, fn, "invalid offset")
			return
		}
		if c.torn(b) {
			c.fail(gl.INVALID_OPERATION, fn, "It is undefined behavior to use a pixel pack buffer that is bound for transform feedback.")
			return
		}
		to = nil
		if b.drv != nil && at <= int64(b.size) {
			to = append([]byte(nil), b.drv.Bytes()[at:]...)
		}
	} else {
		if c.packBuffer != nil {
			c.fail(gl.INVALID_OPERATION, fn, "PIXEL_PACK buffer should not be bound")
			return
		}
		fits := viewKind == kind
		switch kind {
		case t565, t4444, t5551, tH, tHO:
			fits = viewKind == tUS
		case t1010, gl.UNSIGNED_INT_10F_11F_11F_REV, gl.UNSIGNED_INT_5_9_9_9_REV:
			fits = viewKind == tUI
		}
		if !fits {
			c.fail(gl.INVALID_OPERATION, fn, "type of the view does not match")
			return
		}
	}
	first, stride, _, need := c.pack.span(&l, int(w), int(h), 1)
	if first+need > len(to) {
		c.fail(gl.INVALID_OPERATION, fn, "buffer is not large enough for dimensions")
		return
	}
	if !c.pack.rowFits(int(w)) {
		c.fail(gl.INVALID_OPERATION, fn, "invalid pack params combination")
		return
	}
	x0, y0, x1, y1 := max(int(x), 0), max(int(y), 0), min(int(x)+int(w), from.w), min(int(y)+int(h), from.h)
	if x0 >= x1 || y0 >= y1 {
		return
	}
	n := x1 - x0
	src := make([]byte, n*(y1-y0)*info.Bytes)
	c.drv.Read(from.surface, Rect{X: x0, Y: y0, W: n, H: y1 - y0}, src)
	for r := range y1 - y0 {
		s := src[r*n*info.Bytes:][:n*info.Bytes]
		d := to[first+(r+y0-int(y))*stride+(x0-int(x))*l.bytes:]
		switch {
		case f.drv == RGBA8 && format == gl.RGBA && kind == tUB:
			copy(d, s)
		case f.ints():
			for i := range n {
				v := f.drv.DecodeInts(s[i*info.Bytes:])
				l.putInts(d[i*l.bytes:], v)
			}
		default:
			for i := range n {
				v := f.drv.Decode(s[i*info.Bytes:])
				l.put(d[i*l.bytes:], v)
			}
		}
	}
	if toBuffer {
		c.packBuffer.drv.Write(int(at), to)
	}
}

func (c *Context) BlitFramebuffer(sx0, sy0, sx1, sy1, dx0, dy0, dx1, dy1 int32, mask, filter uint32) {
	const fn = "blitFramebuffer"
	if c.lost {
		return
	}
	if mask&^(gl.COLOR_BUFFER_BIT|gl.DEPTH_BUFFER_BIT|gl.STENCIL_BUFFER_BIT) != 0 {
		c.fail(gl.INVALID_VALUE, fn, "invalid mask")
		return
	}
	if filter != gl.NEAREST && filter != gl.LINEAR {
		c.badEnum(fn, "filter")
		return
	}
	if mask&(gl.DEPTH_BUFFER_BIT|gl.STENCIL_BUFFER_BIT) != 0 && filter != gl.NEAREST {
		c.fail(gl.INVALID_OPERATION, fn, "depth and stencil need NEAREST")
		return
	}
	long := func(a, b int32) bool { return max(int64(a)-int64(b), int64(b)-int64(a)) > math.MaxInt32 }
	if long(sx0, sx1) || long(sy0, sy1) || long(dx0, dx1) || long(dy0, dy1) {
		c.fail(gl.INVALID_VALUE, fn, "BlitFramebuffer dimensions out of 32-bit integer range.")
		return
	}
	for _, f := range []*Framebuffer{c.readFB, c.drawFB} {
		if f != nil && f.check() != gl.FRAMEBUFFER_COMPLETE {
			c.fail(gl.INVALID_FRAMEBUFFER_OPERATION, fn, "framebuffer is incomplete")
			return
		}
	}
	if c.readFB == c.drawFB {
		c.fail(gl.INVALID_OPERATION, fn, "Blit feedback loop: the read and draw framebuffers are the same.")
		return
	}
	samples := func(f *Framebuffer) int {
		if f == nil {
			return c.screen.samples - 1
		}
		n := 0
		f.each(func(a *attachment) {
			if _, _, _, s := a.image(); s > 0 {
				n = s
			}
		})
		return n
	}
	src, dst := samples(c.readFB), samples(c.drawFB)
	if dst > 0 || src > 0 && (abs(sx1-sx0) != abs(dx1-dx0) || abs(sy1-sy0) != abs(dy1-dy0) || c.readFB != nil && (sx0 != dx0 || sy0 != dy0 || sx1 != dx1 || sy1 != dy1)) {
		c.fail(gl.INVALID_OPERATION, fn, "invalid multisampled blit")
		return
	}
	b := Blit{Src: Rect{X: int(sx0), Y: int(sy0), W: int(sx1 - sx0), H: int(sy1 - sy0)}, Dst: Rect{X: int(dx0), Y: int(dy0), W: int(dx1 - dx0), H: int(dy1 - dy0)}, Linear: filter == gl.LINEAR}
	if b.Dst.W < 0 { // (the destination is always upright)
		b.Dst.X, b.Dst.W, b.Src.X, b.Src.W = b.Dst.X+b.Dst.W, -b.Dst.W, b.Src.X+b.Src.W, -b.Src.W
	}
	if b.Dst.H < 0 {
		b.Dst.Y, b.Dst.H, b.Src.Y, b.Src.H = b.Dst.Y+b.Dst.H, -b.Dst.H, b.Src.Y+b.Src.H, -b.Src.H
	}
	to := c.drawTarget()
	opaque := false
	from := &Target{W: c.screen.w, H: c.screen.h}
	if f := c.readFB; f != nil {
		from.W, from.H = f.target.W, f.target.H
		from.Depth, from.Stencil = f.target.Depth, f.target.Stencil
	} else {
		from.Depth, from.Stencil = c.screen.target.Depth, c.screen.target.Stencil
	}
	if mask&gl.COLOR_BUFFER_BIT != 0 {
		var s Surface
		var sf *texFormat
		if f := c.readFB; f == nil {
			if !c.screen.noRead {
				r := c.screen.source()
				s, sf = r.surface, r.f
			}
		} else if f.readBuffer != gl.NONE {
			a := &f.colors[f.readBuffer-gl.COLOR_ATTACHMENT0]
			if sf, _, _, _ = a.image(); sf != nil {
				s = a.surface()
			}
		}
		for i, df := range c.drawFormats() {
			if df == nil {
				continue
			}
			if sf == nil {
				c.fail(gl.INVALID_OPERATION, fn, "Attempt to read from a missing color attachment of a complete framebuffer.")
				return
			}
			if c.readFB != nil && c.drawFB != nil && c.readFB.colors[c.readFB.readBuffer-gl.COLOR_ATTACHMENT0] == c.drawFB.colors[i] {
				c.fail(gl.INVALID_OPERATION, fn, "Read and write color attachments cannot be the same image.")
				return
			}
			a, d := sf.drv.Info(), df.drv.Info()
			if a.Class != d.Class || a.Class != ClassFloat && filter == gl.LINEAR {
				c.fail(gl.INVALID_OPERATION, fn, "incompatible color formats")
				return
			}
			if src > 0 && (sf.drv != df.drv || sf.bits != df.bits) {
				c.fail(gl.INVALID_OPERATION, fn, "Attempt to blit from a multisampled framebuffer and the bounds or format of the color buffer don't match with the draw framebuffer.")
				return
			}
			opaque = opaque || df.opaque && !sf.opaque
			from.Colors, b.Color = []Surface{s}, true
		}
	}
	rd, rs := c.depthFormats(c.readFB)
	dd, ds := c.depthFormats(c.drawFB)
	for i, k := range []struct {
		bit      uint32
		on       *bool
		from, to *texFormat
	}{{gl.DEPTH_BUFFER_BIT, &b.Depth, rd, dd}, {gl.STENCIL_BUFFER_BIT, &b.Stencil, rs, ds}} {
		if mask&k.bit == 0 || k.to == nil {
			continue
		}
		if k.from == nil {
			c.fail(gl.INVALID_OPERATION, fn, "Attempt to read from a missing depth/stencil attachment of a complete framebuffer.")
			return
		}
		if k.from.drv != k.to.drv {
			c.fail(gl.INVALID_OPERATION, fn, "Depth/stencil buffer format combination not allowed for blit.")
			return
		}
		if c.readFB != nil && c.drawFB != nil {
			same := c.readFB.depth == c.drawFB.depth
			if i == 1 {
				same = c.readFB.stencil == c.drawFB.stencil
			}
			if same {
				c.fail(gl.INVALID_OPERATION, fn, "Read and write depth stencil attachments cannot be the same image.")
				return
			}
		}
		*k.on = true
	}
	b.From, b.To, b.Scissor = from, to, Rect{W: to.W, H: to.H}
	if c.caps.scissorTest {
		b.Scissor = intersect(b.Scissor, c.scissor)
	}
	if b.Color || b.Depth || b.Stencil {
		c.touch()
		c.drv.Blit(&b)
		if b.Color && opaque { // an image without alpha got some
			one := Clear{Target: to, Scissor: intersect(b.Scissor, b.Dst), Value: [4]uint32{3: math.Float32bits(1)}, Write: [4]bool{3: true}}
			for _, df := range c.drawFormats() {
				one.Color = append(one.Color, df != nil && df.opaque)
			}
			c.clear(&one)
		}
	}
}

func abs(v int32) int32 { return max(v, -v) }

// depthFormats are the formats of a framebuffer's depth and of its stencil
// buffer, nil if there is none.
func (c *Context) depthFormats(f *Framebuffer) (d, s *texFormat) {
	if f == nil {
		if c.Attrs.Depth {
			d = sized[gl.DEPTH24_STENCIL8]
		}
		if c.Attrs.Stencil {
			s = sized[gl.DEPTH24_STENCIL8]
		}
		return d, s
	}
	da, sa := f.depths()
	if m, _, _, _ := da.image(); m != nil && m.drv.Info().Depth {
		d = m
	}
	if m, _, _, _ := sa.image(); m != nil && m.drv.Info().Stencil {
		s = m
	}
	return d, s
}

// drawFormats are the formats of what is drawn to, by draw buffer.
func (c *Context) drawFormats() []*texFormat {
	f := c.drawFB
	c.formats = c.formats[:0]
	if f == nil {
		m := c.screen.f
		if c.screen.off {
			m = nil
		}
		c.formats = append(c.formats, m)
		return c.formats
	}
	for i, b := range f.drawBuffers {
		var m *texFormat
		if b != gl.NONE && i < len(f.colors) {
			m, _, _, _ = f.colors[i].image()
		}
		c.formats = append(c.formats, m)
	}
	return c.formats
}

func intersect(a, b Rect) Rect {
	x0, y0, x1, y1 := max(a.X, b.X), max(a.Y, b.Y), min(a.X+a.W, b.X+b.W), min(a.Y+a.H, b.Y+b.H)
	return Rect{X: x0, Y: y0, W: max(x1-x0, 0), H: max(y1-y0, 0)}
}

func (c *Context) InvalidateFramebuffer(target uint32, list []uint32, w, h int32) {
	const fn = "invalidateFramebuffer"
	if c.lost {
		return
	}
	f, ok := c.boundFB(fn, target)
	if !ok {
		return
	}
	if w < 0 || h < 0 {
		c.fail(gl.INVALID_VALUE, fn, "negative size")
		return
	}
	for _, a := range list {
		if f == nil && a != gl.COLOR && a != gl.DEPTH && a != gl.STENCIL || f != nil && c.points(f, a) == nil {
			c.badEnum(fn, "attachment")
			return
		}
	}
	// (the contents may stay)
}

// ---- clearing

// clearScissor is the part a clear reaches.
func (c *Context) clearScissor(t *Target) Rect {
	r := Rect{W: t.W, H: t.H}
	if c.caps.scissorTest {
		r = intersect(r, c.scissor)
	}
	return r
}

// ready checks the framebuffer that is drawn to.
func (c *Context) ready(fn string) bool {
	if f := c.drawFB; f != nil && f.check() != gl.FRAMEBUFFER_COMPLETE {
		c.fail(gl.INVALID_FRAMEBUFFER_OPERATION, fn, "framebuffer is incomplete")
		return false
	}
	return true
}

// drawTarget is what the driver draws to.
func (c *Context) drawTarget() *Target {
	if c.drawFB != nil {
		return &c.drawFB.target
	}
	c.screen.fresh()
	if c.screen.off {
		return &c.screen.noColor
	}
	return &c.screen.target
}

// touch notes that the framebuffer changes.
func (c *Context) touch() {
	if c.drawFB == nil {
		c.screen.touch()
	}
}

func (c *Context) Clear(mask uint32) {
	const fn = "clear"
	if c.lost {
		return
	}
	if mask&^(gl.COLOR_BUFFER_BIT|gl.DEPTH_BUFFER_BIT|gl.STENCIL_BUFFER_BIT) != 0 {
		c.fail(gl.INVALID_VALUE, fn, "invalid mask")
		return
	}
	if !c.ready(fn) || c.caps.discard {
		return
	}
	forms := c.drawFormats()
	if mask&gl.COLOR_BUFFER_BIT != 0 {
		for _, f := range forms {
			if f != nil && f.ints() {
				c.fail(gl.INVALID_OPERATION, fn, "can not clear integer buffers")
				return
			}
		}
	}
	t := c.drawTarget()
	k := Clear{Target: t, Scissor: c.clearScissor(t)}
	if mask&gl.DEPTH_BUFFER_BIT != 0 && c.depthMask && t.Depth.Texture != nil {
		k.Depth, k.DepthValue = true, c.clearDepth
	}
	if mask&gl.STENCIL_BUFFER_BIT != 0 && t.Stencil.Texture != nil {
		k.Stencil, k.StencilValue, k.StencilMask = c.front.write&0xff != 0, uint8(c.clearStencil), uint8(c.front.write)
	}
	c.touch()
	if mask&gl.COLOR_BUFFER_BIT == 0 {
		c.clear(&k)
		return
	}
	for i, v := range c.clearColor {
		k.Value[i] = math.Float32bits(v)
	}
	c.clearColors(&k, forms, -1)
}

func (c *Context) clear(k *Clear) {
	if (k.Depth || k.Stencil || len(k.Color) > 0) && k.Scissor.W > 0 && k.Scissor.H > 0 {
		c.drv.Clear(k)
	}
}

// clearColors clears one draw buffer or all, together where their masks
// and formats allow.
func (c *Context) clearColors(k *Clear, forms []*texFormat, only int) {
	done := make([]bool, len(forms))
	for i, f := range forms {
		if done[i] || f == nil || only >= 0 && i != only {
			continue
		}
		b := &c.blend[i]
		one := *k
		one.Write = [4]bool{b.r, b.g, b.b, b.a}
		one.Color = make([]bool, len(forms))
		if f.opaque {
			one.Value[3], one.Write[3] = math.Float32bits(1), one.Write[3] || one.Write == [4]bool{true, true, true, false}
		}
		for j := i; j < len(forms); j++ {
			o := &c.blend[j]
			if forms[j] != nil && forms[j].opaque == f.opaque && o.r == b.r && o.g == b.g && o.b == b.b && o.a == b.a && (only < 0 || j == only) {
				one.Color[j], done[j] = true, true
			}
		}
		if one.Write == [4]bool{} {
			one.Color = nil
		}
		c.clear(&one)
		k.Depth, k.Stencil = false, false
	}
	k.Color = nil
	c.clear(k)
}

// ClearBuffer is clearBufferfv, iv and uiv: kind says which.
func (c *Context) ClearBuffer(kind, buffer uint32, i int32, v []uint32) {
	const fn = "clearBuffer"
	if c.lost {
		return
	}
	need := 4
	switch {
	case buffer == gl.COLOR:
		if i < 0 || int(i) >= c.limits.DrawBuffers {
			c.fail(gl.INVALID_VALUE, fn, "index out of range")
			return
		}
	case buffer == gl.DEPTH && kind == gl.FLOAT, buffer == gl.STENCIL && kind == gl.INT:
		if need = 1; i != 0 {
			c.fail(gl.INVALID_VALUE, fn, "index out of range")
			return
		}
	default:
		c.badEnum(fn, "buffer")
		return
	}
	if len(v) < need {
		c.fail(gl.INVALID_VALUE, fn, "invalid array size")
		return
	}
	if !c.ready(fn) || c.caps.discard {
		return
	}
	t := c.drawTarget()
	k := Clear{Target: t, Scissor: c.clearScissor(t)}
	switch buffer {
	case gl.DEPTH:
		k.Depth, k.DepthValue = c.depthMask && t.Depth.Texture != nil, clamp01(math.Float32frombits(v[0]))
	case gl.STENCIL:
		k.Stencil, k.StencilValue, k.StencilMask = t.Stencil.Texture != nil, uint8(v[0]), uint8(c.front.write)
	default:
		forms := c.drawFormats()
		if int(i) >= len(forms) || forms[i] == nil {
			return
		}
		want := map[FormatClass]uint32{ClassFloat: gl.FLOAT, ClassInt: gl.INT, ClassUint: gl.UNSIGNED_INT}[forms[i].drv.Info().Class]
		if want != kind {
			c.fail(gl.INVALID_OPERATION, fn, "no defined conversion between clear value and attachment format")
			return
		}
		copy(k.Value[:], v)
		c.touch()
		c.clearColors(&k, forms, int(i))
		return
	}
	c.touch()
	c.clear(&k)
}

// ClearBufferfi clears depth and stencil.
func (c *Context) ClearBufferfi(buffer uint32, i int32, d float32, s int32) {
	const fn = "clearBufferfi"
	if c.lost {
		return
	}
	if buffer != gl.DEPTH_STENCIL {
		c.badEnum(fn, "buffer")
		return
	}
	if i != 0 {
		c.fail(gl.INVALID_VALUE, fn, "index out of range")
		return
	}
	if !c.ready(fn) || c.caps.discard {
		return
	}
	t := c.drawTarget()
	c.touch()
	c.clear(&Clear{Target: t, Scissor: c.clearScissor(t), Depth: c.depthMask && t.Depth.Texture != nil, DepthValue: clamp01(d),
		Stencil: t.Stencil.Texture != nil, StencilValue: uint8(s), StencilMask: uint8(c.front.write)})
}
