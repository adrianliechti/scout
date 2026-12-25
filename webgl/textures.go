package webgl

import (
	"math/bits"

	"github.com/adrianliechti/scout/webgl/gl"
)

// TextureObject is a WebGLTexture. Its levels are made ready for the
// driver as the page uploads them, and handed over when something needs
// them together: then their number and sizes are known.
type TextureObject struct {
	Object
	target uint32 // 0 until it is bound
	kind   Kind
	images [6][]texImage // by face and level
	SamplerParams
	base, max int
	immutable int // the levels of texStorage

	drv  Texture
	desc TextureDesc

	// A complete set of levels stays usable until an image or the range
	// of levels changes. The sampler can also come from a texture unit.
	sampleGen    uint64
	sampleParams SamplerParams
	sampleState  SamplerState
}

// texImage is a level (of a face).
type texImage struct {
	w, h, d int
	f       *texFormat // nil: not defined
	data    []byte     // in the driver's format, until the driver has it
	stored  bool       // the driver has it; if not and data is nil, it is all zeros
}

// SamplerParams are what textures and samplers have in common.
type SamplerParams struct {
	min, mag            uint32
	wrapS, wrapT, wrapR uint32
	minLod, maxLod      float32
	compare, fn         uint32
	aniso               float32
}

var defaultSampler = SamplerParams{min: gl.NEAREST_MIPMAP_LINEAR, mag: gl.LINEAR, wrapS: gl.REPEAT, wrapT: gl.REPEAT, wrapR: gl.REPEAT, minLod: -1000, maxLod: 1000, compare: gl.NONE, fn: gl.LEQUAL, aniso: 1}

type textureUnit struct {
	tex     [4]*TextureObject // by kind
	sampler *SamplerObject
}

// SamplerObject is a WebGLSampler.
type SamplerObject struct {
	Object
	SamplerParams
}

// Image is a picture a page uploads: rows from the top, four bytes a
// pixel.
type Image struct {
	W, H          int
	Pix           []byte
	Stride        int
	Premultiplied bool
	Opaque        bool
	AsIs          bool // an ImageBitmap: pixelStorei's flags don't count
}

func (c *Context) CreateTexture() *TextureObject {
	return &TextureObject{Object: Object{ctx: c}, SamplerParams: defaultSampler, max: 1000}
}

func (c *Context) IsTexture(t *TextureObject) bool {
	return !c.lost && t != nil && t.ctx == c && !t.deleted && t.target != 0
}

func (c *Context) DeleteTexture(t *TextureObject) {
	if !c.deletable("deleteTexture", t, t == nil) {
		return
	}
	t.deleted = true
	for i := range c.units {
		if t.target != 0 && c.units[i].tex[t.kind] == t {
			c.units[i].tex[t.kind] = nil
		}
	}
	for _, fb := range []*Framebuffer{c.drawFB, c.readFB} {
		if fb != nil {
			fb.detach(func(a *attachment) bool { return a.tex == t })
		}
	}
	// (framebuffers that are not bound go on using it)
}

func (c *Context) kindOf(target uint32) (Kind, bool) {
	switch target {
	case gl.TEXTURE_2D:
		return Texture2D, true
	case gl.TEXTURE_CUBE_MAP:
		return TextureCube, true
	}
	if c.V2 {
		switch target {
		case gl.TEXTURE_3D:
			return Texture3D, true
		case gl.TEXTURE_2D_ARRAY:
			return Texture2DArray, true
		}
	}
	return 0, false
}

func (c *Context) ActiveTexture(u uint32) {
	if c.lost {
		return
	}
	if u < gl.TEXTURE0 || u-gl.TEXTURE0 >= uint32(len(c.units)) {
		c.badEnum("activeTexture", "texture unit")
		return
	}
	c.unit = int(u - gl.TEXTURE0)
}

func (c *Context) BindTexture(target uint32, t *TextureObject) {
	const fn = "bindTexture"
	if c.lost || !c.ownOrNil(fn, t, t == nil) {
		return
	}
	k, ok := c.kindOf(target)
	if !ok {
		c.badEnum(fn, "target")
		return
	}
	if t != nil {
		if t.target != 0 && t.target != target {
			c.fail(gl.INVALID_OPERATION, fn, "textures can not be used with multiple targets")
			return
		}
		t.target, t.kind = target, k
	}
	c.units[c.unit].tex[k] = t
}

// boundTexture returns the active unit's texture for a target, or fails.
func (c *Context) boundTexture(fn string, target uint32) *TextureObject {
	k, ok := c.kindOf(target)
	if !ok {
		c.badEnum(fn, "texture target")
		return nil
	}
	t := c.units[c.unit].tex[k]
	if t == nil {
		c.fail(gl.INVALID_OPERATION, fn, "no texture bound to target")
	}
	return t
}

// imageTarget is boundTexture for the targets of images, where a cube map
// has one for each face.
func (c *Context) imageTarget(fn string, target uint32, three bool) (t *TextureObject, face int) {
	switch {
	case !three && target >= gl.TEXTURE_CUBE_MAP_POSITIVE_X && target <= gl.TEXTURE_CUBE_MAP_NEGATIVE_Z:
		return c.boundTexture(fn, gl.TEXTURE_CUBE_MAP), int(target - gl.TEXTURE_CUBE_MAP_POSITIVE_X)
	case target == gl.TEXTURE_CUBE_MAP, three == (target == gl.TEXTURE_2D):
		c.badEnum(fn, "texture target")
		return nil, 0
	}
	return c.boundTexture(fn, target), 0
}

func (c *Context) TexParameter(target, p uint32, i int32, f float32, isFloat bool) {
	const fn = "texParameter"
	if c.lost {
		return
	}
	t := c.boundTexture(fn, target)
	if t == nil {
		return
	}
	if isFloat {
		i = int32(finite(f))
	} else {
		f = float32(i)
	}
	if c.V2 && (p == gl.TEXTURE_BASE_LEVEL || p == gl.TEXTURE_MAX_LEVEL) {
		if i < 0 {
			c.fail(gl.INVALID_VALUE, fn, "level < 0")
			return
		}
		if p == gl.TEXTURE_BASE_LEVEL {
			t.base = int(i)
		} else {
			t.max = int(i)
		}
		c.changed() // (which levels can be drawn to)
		return
	}
	t.set(c, fn, p, i, f)
}

func (c *Context) set2(p uint32) bool {
	switch p {
	case gl.TEXTURE_WRAP_R, gl.TEXTURE_MIN_LOD, gl.TEXTURE_MAX_LOD, gl.TEXTURE_COMPARE_MODE, gl.TEXTURE_COMPARE_FUNC:
		return c.V2
	case gl.TEXTURE_MAX_ANISOTROPY_EXT:
		return c.exts["EXT_texture_filter_anisotropic"]
	case gl.TEXTURE_MIN_FILTER, gl.TEXTURE_MAG_FILTER, gl.TEXTURE_WRAP_S, gl.TEXTURE_WRAP_T:
		return true
	}
	return false
}

func (s *SamplerParams) set(c *Context, fn string, p uint32, i int32, f float32) {
	if !c.set2(p) {
		c.badEnum(fn, "parameter name")
		return
	}
	u := uint32(i)
	ok := true
	switch p {
	case gl.TEXTURE_MIN_FILTER:
		if ok = u == gl.NEAREST || u == gl.LINEAR || u >= gl.NEAREST_MIPMAP_NEAREST && u <= gl.LINEAR_MIPMAP_LINEAR; ok {
			s.min = u
		}
	case gl.TEXTURE_MAG_FILTER:
		if ok = u == gl.NEAREST || u == gl.LINEAR; ok {
			s.mag = u
		}
	case gl.TEXTURE_WRAP_S, gl.TEXTURE_WRAP_T, gl.TEXTURE_WRAP_R:
		if ok = u == gl.REPEAT || u == gl.CLAMP_TO_EDGE || u == gl.MIRRORED_REPEAT; ok {
			*map[uint32]*uint32{gl.TEXTURE_WRAP_S: &s.wrapS, gl.TEXTURE_WRAP_T: &s.wrapT, gl.TEXTURE_WRAP_R: &s.wrapR}[p] = u
		}
	case gl.TEXTURE_COMPARE_MODE:
		if ok = u == gl.NONE || u == gl.COMPARE_REF_TO_TEXTURE; ok {
			s.compare = u
		}
	case gl.TEXTURE_COMPARE_FUNC:
		if ok = isFunc(u); ok {
			s.fn = u
		}
	case gl.TEXTURE_MIN_LOD:
		s.minLod = f
	case gl.TEXTURE_MAX_LOD:
		s.maxLod = f
	case gl.TEXTURE_MAX_ANISOTROPY_EXT:
		if !(f >= 1) {
			c.fail(gl.INVALID_VALUE, fn, "anisotropy < 1")
			return
		}
		s.aniso = min(f, float32(c.info.Limits.Anisotropy))
	}
	if !ok {
		c.badEnum(fn, "parameter")
	}
}

func (s *SamplerParams) get(p uint32) any {
	switch p {
	case gl.TEXTURE_MIN_FILTER:
		return int64(s.min)
	case gl.TEXTURE_MAG_FILTER:
		return int64(s.mag)
	case gl.TEXTURE_WRAP_S:
		return int64(s.wrapS)
	case gl.TEXTURE_WRAP_T:
		return int64(s.wrapT)
	case gl.TEXTURE_WRAP_R:
		return int64(s.wrapR)
	case gl.TEXTURE_COMPARE_MODE:
		return int64(s.compare)
	case gl.TEXTURE_COMPARE_FUNC:
		return int64(s.fn)
	case gl.TEXTURE_MIN_LOD:
		return float64(s.minLod)
	case gl.TEXTURE_MAX_LOD:
		return float64(s.maxLod)
	case gl.TEXTURE_MAX_ANISOTROPY_EXT:
		return float64(s.aniso)
	}
	return nil
}

func (c *Context) GetTexParameter(target, p uint32) any {
	const fn = "getTexParameter"
	if c.lost {
		return nil
	}
	t := c.boundTexture(fn, target)
	if t == nil {
		return nil
	}
	if c.V2 {
		switch p {
		case gl.TEXTURE_BASE_LEVEL:
			return int64(t.base)
		case gl.TEXTURE_MAX_LEVEL:
			return int64(t.max)
		case gl.TEXTURE_IMMUTABLE_FORMAT:
			return t.immutable > 0
		case gl.TEXTURE_IMMUTABLE_LEVELS:
			return int64(t.immutable)
		}
	}
	if !c.set2(p) {
		c.badEnum(fn, "parameter name")
		return nil
	}
	return t.get(p)
}

// ---- samplers

func (c *Context) CreateSampler() *SamplerObject {
	return &SamplerObject{Object: Object{ctx: c}, SamplerParams: defaultSampler}
}

func (c *Context) IsSampler(s *SamplerObject) bool {
	return !c.lost && s != nil && s.ctx == c && !s.deleted
}

func (c *Context) DeleteSampler(s *SamplerObject) {
	if c.deletable("deleteSampler", s, s == nil) {
		s.deleted = true
		for i := range c.units {
			if c.units[i].sampler == s {
				c.units[i].sampler = nil
			}
		}
	}
}

func (c *Context) BindSampler(unit uint32, s *SamplerObject) {
	if c.lost || !c.ownOrNil("bindSampler", s, s == nil) {
		return
	}
	if unit >= uint32(len(c.units)) {
		c.fail(gl.INVALID_VALUE, "bindSampler", "texture unit out of range")
		return
	}
	c.units[unit].sampler = s
}

func (c *Context) SamplerParameter(s *SamplerObject, p uint32, i int32, f float32, isFloat bool) {
	const fn = "samplerParameter"
	if c.lost || !c.own(fn, s, s == nil) {
		return
	}
	if isFloat {
		i = int32(finite(f))
	} else {
		f = float32(i)
	}
	s.set(c, fn, p, i, f)
}

func (c *Context) GetSamplerParameter(s *SamplerObject, p uint32) any {
	const fn = "getSamplerParameter"
	if c.lost || !c.own(fn, s, s == nil) {
		return nil
	}
	if !c.set2(p) {
		c.badEnum(fn, "parameter name")
		return nil
	}
	return s.get(p)
}

// ---- formats

// formatFor finds the format of an upload, or fails as GL does.
func (c *Context) formatFor(fn string, internal, format, kind uint32) *texFormat {
	if !c.knownFormat(format) {
		c.badEnum(fn, "format")
		return nil
	}
	if !c.knownKind(kind) {
		c.badEnum(fn, "type")
		return nil
	}
	if f := unsized[[2]uint32{internal, kind}]; f != nil && c.hasUnsized(internal, kind) {
		if f.pairs[0][0] == format {
			return f
		}
		c.fail(gl.INVALID_OPERATION, fn, "format does not match internalformat")
		return nil
	}
	if c.V2 {
		f := sized[internal]
		if f != nil && f.base != gl.STENCIL_INDEX8 {
			for _, p := range f.pairs {
				if p == [2]uint32{format, kind} {
					return f
				}
			}
			c.fail(gl.INVALID_OPERATION, fn, "invalid format or type for the internalformat")
			return nil
		}
	}
	switch internal {
	case gl.RGBA, gl.RGB, gl.ALPHA, gl.LUMINANCE, gl.LUMINANCE_ALPHA, gl.DEPTH_COMPONENT, gl.DEPTH_STENCIL:
		c.fail(gl.INVALID_OPERATION, fn, "invalid internalformat, format and type combination")
	default:
		if c.V2 {
			c.fail(gl.INVALID_VALUE, fn, "invalid internalformat")
		} else {
			c.badEnum(fn, "internalformat")
		}
	}
	return nil
}

func (c *Context) knownFormat(f uint32) bool {
	switch f {
	case gl.RGBA, gl.RGB, gl.ALPHA, gl.LUMINANCE, gl.LUMINANCE_ALPHA:
		return true
	case gl.DEPTH_COMPONENT, gl.DEPTH_STENCIL:
		return c.V2 || c.exts["WEBGL_depth_texture"]
	case gl.SRGB_EXT, gl.SRGB_ALPHA_EXT:
		return c.exts["EXT_sRGB"]
	case gl.RED, gl.RG, gl.RED_INTEGER, gl.RG_INTEGER, gl.RGB_INTEGER, gl.RGBA_INTEGER:
		return c.V2
	}
	return false
}

func (c *Context) knownKind(k uint32) bool {
	switch k {
	case tUB, t4444, t5551, t565:
		return true
	case tF:
		return c.V2 || c.exts["OES_texture_float"]
	case tHO:
		return c.exts["OES_texture_half_float"]
	case tUS, tUI, gl.UNSIGNED_INT_24_8:
		return c.V2 || c.exts["WEBGL_depth_texture"]
	case tB, tS, tI, tH, t1010, gl.UNSIGNED_INT_10F_11F_11F_REV, gl.UNSIGNED_INT_5_9_9_9_REV, gl.FLOAT_32_UNSIGNED_INT_24_8_REV:
		return c.V2
	}
	return false
}

func (c *Context) hasUnsized(internal, kind uint32) bool {
	switch internal {
	case gl.DEPTH_COMPONENT, gl.DEPTH_STENCIL:
		return !c.V2
	case gl.SRGB_EXT, gl.SRGB_ALPHA_EXT:
		return !c.V2
	}
	return kind != tF && kind != tHO || !c.V2
}

func (c *Context) maxSize(k Kind) int {
	switch k {
	case TextureCube:
		return c.info.Limits.CubeSize
	case Texture3D:
		return c.info.Limits.Texture3DSize
	}
	return c.info.Limits.TextureSize
}

// checkSize checks a level and the size of an image for it.
func (c *Context) checkSize(fn string, t *TextureObject, level, w, h, d int) bool {
	most := c.maxSize(t.kind)
	switch {
	case level < 0 || level >= bits.Len(uint(most)):
		c.fail(gl.INVALID_VALUE, fn, "level out of range")
	case w < 0 || h < 0 || d < 0:
		c.fail(gl.INVALID_VALUE, fn, "width, height or depth < 0")
	case w > most>>level || h > most>>level || t.kind == Texture3D && d > most>>level || t.kind == Texture2DArray && d > c.info.Limits.ArrayLayers:
		c.fail(gl.INVALID_VALUE, fn, "width, height or depth out of range")
	case t.kind == TextureCube && w != h:
		c.fail(gl.INVALID_VALUE, fn, "width != height for cube map")
	case !c.V2 && level > 0 && (w&(w-1) != 0 || h&(h-1) != 0):
		c.fail(gl.INVALID_VALUE, fn, "level > 0 not power of 2")
	default:
		return true
	}
	return false
}

func (t *TextureObject) image(face, level int) *texImage {
	if level < 0 || level >= len(t.images[face]) {
		return nil
	}
	if m := &t.images[face][level]; m.f != nil {
		return m
	}
	return nil
}

// define gives a level a size and a format.
func (t *TextureObject) define(face, level int, m texImage) *texImage {
	for len(t.images[face]) <= level {
		t.images[face] = append(t.images[face], texImage{})
	}
	old := &t.images[face][level]
	same := old.f == m.f && old.w == m.w && old.h == m.h && old.d == m.d
	if same && old.stored { // the driver's stays
		m.stored = true
	} else {
		t.ctx.changed()
	}
	*old = m
	return old
}

// ---- uploads

// Upload is a call of the texImage and texSubImage functions.
type Upload struct {
	Fn             string
	Target         uint32
	Level          int32
	Internal       uint32 // of texImage
	X, Y, Z        int32  // of texSubImage
	W, H, D        int32
	Border         int32
	Format, Kind   uint32
	Sub, Three     bool
	Data           []byte // what the page hands over, from the view's offset on
	ViewKind       uint32 // the type its elements stand for
	Image          *Image
	FromBuffer     bool // from PIXEL_UNPACK_BUFFER, at At
	At             int64
	NoData, Cancel bool
}

// TexImage uploads to a texture.
func (c *Context) TexImage(u *Upload) {
	if c.lost {
		return
	}
	fn := u.Fn
	switch {
	case u.FromBuffer:
		if c.unpackBuf == nil {
			c.fail(gl.INVALID_OPERATION, fn, "no bound PIXEL_UNPACK_BUFFER")
			return
		}
		if c.flipY || c.premultiply {
			c.fail(gl.INVALID_OPERATION, fn, "FLIP_Y or PREMULTIPLY_ALPHA isn't allowed while uploading from PBO")
			return
		}
		if u.At < 0 {
			c.fail(gl.INVALID_VALUE, fn, "offset < 0")
			return
		}
	case c.unpackBuf != nil:
		c.fail(gl.INVALID_OPERATION, fn, "a buffer is bound to PIXEL_UNPACK_BUFFER")
		return
	}
	t, face := c.imageTarget(fn, u.Target, u.Three)
	if t == nil || u.Image != nil && c.V2 && !c.fromPicture(u) {
		return
	}
	if u.Image != nil && !u.Sub && u.W < 0 {
		u.W, u.H = int32(u.Image.W), int32(u.Image.H)
	}
	level, w, h, d := int(u.Level), int(u.W), int(u.H), int(u.D)
	if !u.Three {
		d = 1
	}
	var f *texFormat
	var m *texImage
	if u.Sub {
		if level < 0 || level >= bits.Len(uint(c.maxSize(t.kind))) {
			c.fail(gl.INVALID_VALUE, fn, "level out of range")
			return
		}
		if !c.knownFormat(u.Format) {
			c.badEnum(fn, "format")
			return
		}
		if !c.knownKind(u.Kind) {
			c.badEnum(fn, "type")
			return
		}
		if m = t.image(face, level); m == nil {
			c.fail(gl.INVALID_OPERATION, fn, "no previously defined texture image")
			return
		}
		x, y, z := int(u.X), int(u.Y), int(u.Z)
		if w < 0 || h < 0 || d < 0 || x < 0 || y < 0 || z < 0 || x+w > m.w || y+h > m.h || z+d > m.d {
			c.fail(gl.INVALID_VALUE, fn, "offset or size out of range")
			return
		}
		f = m.f
		if f.isDepth() && !c.V2 {
			c.fail(gl.INVALID_OPERATION, fn, "can not update a depth texture")
			return
		}
		ok := false
		for _, p := range f.pairs {
			ok = ok || p == [2]uint32{u.Format, u.Kind}
		}
		if !ok {
			c.fail(gl.INVALID_OPERATION, fn, "type and format do not match texture")
			return
		}
	} else {
		if t.immutable > 0 {
			c.fail(gl.INVALID_OPERATION, fn, "attempted to modify immutable texture")
			return
		}
		if f = c.formatFor(fn, u.Internal, u.Format, u.Kind); f == nil {
			return
		}
		if !c.checkSize(fn, t, level, w, h, d) {
			return
		}
		if u.Border != 0 {
			c.fail(gl.INVALID_VALUE, fn, "border != 0")
			return
		}
		if f.isDepth() && (t.kind == Texture3D || !c.V2 && (t.kind != Texture2D || level != 0 || !u.NoData)) {
			c.fail(gl.INVALID_OPERATION, fn, "invalid target, level or data for a depth texture")
			return
		}
	}
	l, ok := layoutOf(u.Format, u.Kind)
	if !ok {
		c.fail(gl.INVALID_OPERATION, fn, "invalid format and type combination")
		return
	}
	var data []byte
	if !u.NoData {
		if u.Three && (c.flipY || c.premultiply) && u.Image == nil && !u.FromBuffer {
			c.fail(gl.INVALID_OPERATION, fn, "FLIP_Y or PREMULTIPLY_ALPHA isn't allowed for uploading 3D textures")
			return
		}
		src, stride, slice, fine := c.source(u, &l, w, h, d)
		if !fine {
			return
		}
		data = c.convertImage(f, l, src, stride, slice, w, h, d, u)
	}
	if u.Sub {
		if data != nil && len(data) > 0 {
			t.write(m, face, level, Box{X: int(u.X), Y: int(u.Y), Z: int(u.Z), W: w, H: h, D: d}, data)
		}
		return
	}
	m = t.define(face, level, texImage{w: w, h: h, d: d, f: f})
	switch {
	case !m.stored:
		m.data = data
	default:
		if data == nil {
			data = f.blank(w * h * d)
		}
		t.write(m, face, level, Box{W: w, H: h, D: d}, data)
	}
}

// filled tells whether texels without data are not all 0: depths are 1, and
// so is the alpha an image doesn't have.
func (f *texFormat) filled() bool { return f.opaque || f.isDepth() }

// blank is n texels without data.
func (f *texFormat) blank(n int) []byte {
	size := f.drv.Info().Bytes
	out := make([]byte, n*size)
	if f.filled() && n > 0 {
		if f.isDepth() {
			f.drv.Encode(out, [4]float32{1})
		} else {
			f.drv.Encode(out, [4]float32{3: 1})
		}
		for at := size; at < len(out); at *= 2 {
			copy(out[at:], out[:at])
		}
	}
	return out
}

// fromPicture tells whether a WebGL 2 texture of an internal format can get
// a picture's pixels as the type.
func (c *Context) fromPicture(u *Upload) bool {
	integer := false
	if !u.Sub {
		switch u.Internal {
		case gl.R8, gl.R16F, gl.R32F, gl.RG8, gl.RG16F, gl.RG32F, gl.RGB8, gl.SRGB8, gl.RGB565, gl.R11F_G11F_B10F, gl.RGB9_E5,
			gl.RGB16F, gl.RGB32F, gl.RGBA8, gl.SRGB8_ALPHA8, gl.RGB5_A1, gl.RGBA4, gl.RGBA16F, gl.RGBA32F, gl.RGB10_A2,
			gl.RGB, gl.RGBA, gl.LUMINANCE_ALPHA, gl.LUMINANCE, gl.ALPHA:
		case gl.R8UI, gl.RG8UI, gl.RGB8UI, gl.RGBA8UI:
			integer = true
		default:
			c.fail(gl.INVALID_VALUE, u.Fn, "invalid internalformat")
			return false
		}
	}
	switch u.Kind {
	case tUB, t565, t4444, t5551, t1010:
	case tH, tHO, tF, gl.UNSIGNED_INT_10F_11F_11F_REV:
		if integer {
			c.fail(gl.INVALID_VALUE, u.Fn, "packImage error")
			return false
		}
		if u.Kind == gl.UNSIGNED_INT_10F_11F_11F_REV {
			u.Kind = tF // (as Chrome does)
		}
	default:
		c.badEnum(u.Fn, "type")
		return false
	}
	return true
}

// source finds the pixels of an upload: where they start, and the bytes
// from a row and from a slice to the next.
func (c *Context) source(u *Upload, l *layout, w, h, d int) (src []byte, stride, slice int, ok bool) {
	fn := u.Fn
	if u.Image != nil {
		p := &c.unpack
		im := u.Image
		x, y := p.skipPixels, p.skipRows
		rows := h
		if u.Three {
			rows = h
			if p.imageHeight > 0 {
				rows = p.imageHeight
			}
		}
		if x+w > im.W || y+rows*max(d-1, 0)+h > im.H && h > 0 && d > 0 {
			c.fail(gl.INVALID_VALUE, fn, "source sub-rectangle specified via pixel unpack parameters is invalid")
			return nil, 0, 0, false
		}
		if w == 0 || h == 0 || d == 0 {
			return nil, 0, 0, true
		}
		return im.Pix[y*im.Stride+4*x:], im.Stride, rows * im.Stride, true
	}
	if !u.FromBuffer && u.ViewKind != 0 {
		good := u.ViewKind == u.Kind
		switch u.Kind {
		case t565, t4444, t5551, tH, tHO:
			good = u.ViewKind == tUS
		case gl.UNSIGNED_INT_24_8, t1010, gl.UNSIGNED_INT_10F_11F_11F_REV, gl.UNSIGNED_INT_5_9_9_9_REV:
			good = u.ViewKind == tUI
		case gl.FLOAT_32_UNSIGNED_INT_24_8_REV:
			good = false
		}
		if !good {
			c.fail(gl.INVALID_OPERATION, fn, "ArrayBufferView not of the type")
			return nil, 0, 0, false
		}
	}
	src = u.Data
	if u.FromBuffer {
		b := c.unpackBuf
		if u.At%int64(l.size) != 0 {
			c.fail(gl.INVALID_OPERATION, fn, "offset not aligned to the type")
			return nil, 0, 0, false
		}
		if c.torn(b) {
			c.fail(gl.INVALID_OPERATION, fn, "It is undefined behavior to use a pixel unpack buffer that is bound for transform feedback.")
			return nil, 0, 0, false
		}
		src = nil
		if b.drv != nil && u.At <= int64(b.size) {
			src = b.drv.Bytes()[u.At:]
		}
	}
	p := c.unpack
	if !u.Three {
		p.imageHeight, p.skipImages = 0, 0
	}
	first, stride, slice, need := p.span(l, w, h, d)
	if first+need > len(src) {
		c.fail(gl.INVALID_OPERATION, fn, "ArrayBufferView not big enough for request")
		return nil, 0, 0, false
	}
	if !p.rowFits(w) || u.Three && !p.columnFits(h) {
		c.fail(gl.INVALID_OPERATION, fn, "invalid unpack params combination")
		return nil, 0, 0, false
	}
	return src[first:], stride, slice, true
}

// rowFits tells whether what is skipped and a width fit in a row.
func (p *pixelStore) rowFits(w int) bool {
	return p.skipPixels+w <= p.rowLength || p.rowLength == 0 && p.skipPixels == 0
}

func (p *pixelStore) columnFits(h int) bool {
	return p.skipRows+h <= p.imageHeight || p.imageHeight == 0 && p.skipRows == 0
}

// span tells how pixels lie in a page's memory: where they start, the
// bytes from row to row and from slice to slice, and those they take.
func (p *pixelStore) span(l *layout, w, h, d int) (first, stride, slice, need int) {
	row := w
	if p.rowLength > 0 {
		row = p.rowLength
	}
	stride = (row*l.bytes + p.align - 1) / p.align * p.align
	rows := h
	if p.imageHeight > 0 {
		rows = p.imageHeight
	}
	slice = rows * stride
	first = p.skipImages*slice + p.skipRows*stride + p.skipPixels*l.bytes
	if w > 0 && h > 0 && d > 0 {
		need = (d-1)*slice + (h-1)*stride + w*l.bytes
	}
	return
}

// convertImage makes the driver's texels of an upload's pixels.
func (c *Context) convertImage(f *texFormat, l layout, src []byte, stride, slice, w, h, d int, u *Upload) []byte {
	size := f.drv.Info().Bytes
	out := make([]byte, w*h*d*size)
	if len(out) == 0 {
		return out
	}
	var row func(dst, src []byte, n int)
	flip := c.flipY && !u.Three && (u.Image == nil || !u.Image.AsIs)
	if im := u.Image; im != nil {
		// a picture first becomes what it would be as bytes
		var tmp []byte
		from := layout{format: gl.RGBA, kind: tUB, comps: 4, size: 1, bytes: 4}
		pre := c.premultiply && !im.Premultiplied && !im.Opaque && !im.AsIs
		un := !c.premultiply && im.Premultiplied && !im.Opaque && !im.AsIs
		conv := f.converter(from, pre && !un)
		if f.ints() {
			conv = func(dst, src []byte, n int) {
				for i := range n {
					s := src[4*i:]
					f.drv.EncodeInts(dst[i*size:], [4]uint32{uint32(s[0]), uint32(s[1]), uint32(s[2]), uint32(s[3])})
				}
			}
		} else if l.packed && l.size == 2 {
			// (with the bits the type has, as Chrome does)
			tmp = make([]byte, 4*w)
			whole := conv
			keep := map[uint32][4]uint8{t565: {0xf8, 0xfc, 0xf8, 0xff}, t4444: {0xf0, 0xf0, 0xf0, 0xf0}, t5551: {0xf8, 0xf8, 0xf8, 0x80}}[l.kind]
			by := map[uint32][4]uint8{t565: {5, 6, 5, 8}, t4444: {4, 4, 4, 4}, t5551: {5, 5, 5, 1}}[l.kind]
			conv = func(dst, src []byte, n int) {
				for i := range 4 * n {
					v := src[i] & keep[i%4]
					if by[i%4] == 1 {
						v = uint8(int8(v) >> 7)
					} else {
						v |= v >> by[i%4]
					}
					tmp[i] = v
				}
				whole(dst, tmp, n)
			}
		}
		if row = conv; un {
			plain := make([]byte, 4*w)
			row = func(dst, src []byte, n int) {
				Unpremultiply(plain, src[:4*n])
				conv(dst, plain, n)
			}
		}
	} else {
		row = f.converter(l, c.premultiply)
	}
	for z := range d {
		for y := range h {
			to := y
			if flip {
				to = h - 1 - y
			}
			row(out[(z*h+to)*w*size:], src[z*slice+y*stride:], w)
		}
	}
	return out
}

// RawColors tells whether images keep their own color space's values
// (UNPACK_COLORSPACE_CONVERSION_WEBGL is NONE).
func (c *Context) RawColors() bool { return c.convert == gl.NONE }

// Unpremultiply divides colors by their alpha.
func Unpremultiply(dst, src []byte) {
	for i := 0; i+4 <= len(src); i += 4 {
		d, s := dst[i:i+4], src[i:i+4]
		switch a := uint32(s[3]); a {
		case 255:
			copy(d, s)
		case 0:
			d[0], d[1], d[2], d[3] = 0, 0, 0, 0
		default:
			d[0] = uint8(min((uint32(s[0])*255+a/2)/a, 255))
			d[1] = uint8(min((uint32(s[1])*255+a/2)/a, 255))
			d[2] = uint8(min((uint32(s[2])*255+a/2)/a, 255))
			d[3] = s[3]
		}
	}
}

// write puts texels in the driver's format in a defined level.
func (t *TextureObject) write(m *texImage, face, level int, b Box, data []byte) {
	if m.stored {
		if t.kind == TextureCube {
			b.Z = face
		}
		t.drv.Write(level, b, data)
		return
	}
	size := m.f.drv.Info().Bytes
	if b.W == m.w && b.H == m.h && b.D == m.d {
		m.data = data
		return
	}
	if m.data == nil {
		m.data = m.f.blank(m.w * m.h * m.d)
	}
	for z := range b.D {
		for y := range b.H {
			copy(m.data[((b.Z+z)*m.h+b.Y+y)*m.w*size+b.X*size:], data[(z*b.H+y)*b.W*size:][:b.W*size])
		}
	}
}

// TexStorage defines all levels at once.
func (c *Context) TexStorage(fn string, target uint32, levels int32, internal uint32, w, h, d int32, three bool) {
	if c.lost {
		return
	}
	k, ok := c.kindOf(target)
	if !ok || three != (k == Texture3D || k == Texture2DArray) {
		c.badEnum(fn, "target")
		return
	}
	t := c.boundTexture(fn, target)
	if t == nil {
		return
	}
	f := sized[internal]
	if f == nil || f.base == gl.STENCIL_INDEX8 {
		c.badEnum(fn, "internalformat")
		return
	}
	if !three {
		d = 1
	}
	if levels < 1 || w < 1 || h < 1 || d < 1 {
		c.fail(gl.INVALID_VALUE, fn, "invalid levels or size")
		return
	}
	if !c.checkSize(fn, t, 0, int(w), int(h), int(d)) {
		return
	}
	most := max(w, h)
	if k == Texture3D {
		most = max(most, d)
	}
	if int(levels) > bits.Len32(uint32(most)) || t.immutable > 0 || f.isDepth() && k == Texture3D {
		c.fail(gl.INVALID_OPERATION, fn, "too many levels, or the texture is immutable")
		return
	}
	faces := 1
	if k == TextureCube {
		faces = 6
	}
	for i := range faces {
		t.images[i] = nil
		for l := range int(levels) {
			m := texImage{w: max(int(w)>>l, 1), h: max(int(h)>>l, 1), d: int(d), f: f}
			if k == Texture3D {
				m.d = max(int(d)>>l, 1)
			}
			t.define(i, l, m)
		}
	}
	if t.drv != nil {
		t.drv.Free()
		t.drv = nil
	}
	t.immutable = int(levels)
	c.changed()
}

// ---- levels

func (t *TextureObject) faces() int {
	if t.kind == TextureCube {
		return 6
	}
	return 1
}

// baseLevel is the level others are measured by.
func (t *TextureObject) baseLevel() int {
	if t.immutable > 0 {
		return min(t.base, t.immutable-1)
	}
	return t.base
}

// fits tells whether a level continues the base level's.
func (t *TextureObject) fits(l int) bool {
	b := t.baseLevel()
	m := t.image(0, b)
	if m == nil || m.w == 0 || m.h == 0 || m.d == 0 {
		return false
	}
	w, h, d := m.w, m.h, m.d
	if l >= b {
		w, h = max(w>>(l-b), 1), max(h>>(l-b), 1)
		if t.kind == Texture3D {
			d = max(d>>(l-b), 1)
		}
	} else {
		w, h = t.zero()
		w, h = max(w>>l, 1), max(h>>l, 1)
	}
	for i := range t.faces() {
		n := t.image(i, l)
		if n == nil || n.f != m.f || n.w != w || n.h != h || n.d != d {
			return false
		}
	}
	return true
}

// zero is the size of level 0, that the base level's asks for.
func (t *TextureObject) zero() (w, h int) {
	b := t.baseLevel()
	if m := t.image(0, 0); m != nil && b > 0 {
		if n := t.image(0, b); n != nil && max(m.w>>b, 1) == n.w && max(m.h>>b, 1) == n.h {
			return m.w, m.h
		}
	}
	m := t.image(0, b)
	return m.w << b, m.h << b
}

// last is the smallest level a complete chain has.
func (t *TextureObject) last() int {
	b := t.baseLevel()
	m := t.image(0, b)
	if m == nil {
		return b
	}
	most := max(m.w, m.h)
	if t.kind == Texture3D {
		most = max(most, m.d)
	}
	q := b + bits.Len(uint(most)) - 1
	if t.immutable > 0 {
		q = min(q, t.immutable-1)
	}
	return max(min(q, t.max), b)
}

// realize hands the driver the levels that fit together, and returns its
// texture; nil if there is none yet.
func (t *TextureObject) realize() Texture {
	b := t.baseLevel()
	if !t.fits(b) {
		return nil
	}
	n := b + 1
	for n < 16 && t.fits(n) {
		n++
	}
	m := t.image(0, b)
	w, h := t.zero()
	desc := TextureDesc{Kind: t.kind, Format: m.f.drv, W: w, H: h, D: m.d, Levels: n, Samples: 1, Swizzle: m.f.swizzle, Target: m.f.color || m.f.drv >= R16F && m.f.drv <= RGBA32F}
	if t.kind == Texture3D {
		desc.D = m.d << b
	}
	if t.drv != nil {
		old := t.desc
		if old.Levels >= n {
			desc.Levels = old.Levels
		}
		if old != desc {
			t.unload()
		}
	}
	fresh := t.drv == nil
	if fresh {
		d, err := t.ctx.drv.NewTexture(desc)
		if err != nil {
			t.ctx.fail(gl.OUT_OF_MEMORY, "texImage", "%v", err)
			return nil
		}
		t.drv, t.desc = d, desc
		t.ctx.changed()
	}
	for l := range n {
		if !t.fits(l) {
			continue
		}
		for i := range t.faces() {
			if m := t.image(i, l); !m.stored {
				if m.data == nil && (!fresh || m.f.filled()) {
					m.data = m.f.blank(m.w * m.h * m.d)
				}
				if m.data != nil {
					t.drv.Write(l, Box{Z: i, W: m.w, H: m.h, D: m.d}, m.data)
				}
				m.data, m.stored = nil, true
			}
		}
	}
	return t.drv
}

// unload takes the levels back from the driver, to give them to another
// texture of its.
func (t *TextureObject) unload() {
	for i := range t.faces() {
		for l := range t.images[i] {
			m := &t.images[i][l]
			if !m.stored {
				continue
			}
			m.stored = false
			size := m.w * m.h * m.f.drv.Info().Bytes
			if m.f != nil && m.f.drv == t.desc.Format && l < t.desc.Levels {
				m.data = make([]byte, size*m.d)
				for z := range m.d {
					t.ctx.drv.Read(Surface{Texture: t.drv, Level: l, Layer: i + z}, Rect{W: m.w, H: m.h}, m.data[z*size:])
				}
			}
		}
	}
	t.drv.Free()
	t.drv = nil
}

func powerOf2(n int) bool { return n > 0 && n&(n-1) == 0 }

// complete tells whether a texture can be sampled with some parameters.
func (t *TextureObject) complete(s *SamplerParams) bool {
	c := t.ctx
	b := t.baseLevel()
	if t.base > t.max || !t.fits(b) {
		return false
	}
	m := t.image(0, b)
	mips := s.min != gl.NEAREST && s.min != gl.LINEAR
	if !c.V2 && (!powerOf2(m.w) || !powerOf2(m.h)) && (mips || s.wrapS != gl.CLAMP_TO_EDGE || s.wrapT != gl.CLAMP_TO_EDGE) {
		return false
	}
	if mips {
		for l := b; l <= t.last(); l++ {
			if !t.fits(l) {
				return false
			}
		}
	}
	if s.mag != gl.NEAREST || s.min != gl.NEAREST && s.min != gl.NEAREST_MIPMAP_NEAREST {
		if !c.filterable(m.f) && !(m.f.isDepth() && (s.compare != gl.NONE || !c.V2)) {
			return false
		}
	}
	return true
}

func (c *Context) filterable(f *texFormat) bool {
	switch f.drv {
	case R32F, RG32F, RGBA32F:
		return c.exts["OES_texture_float_linear"]
	case R16F, RG16F, RGBA16F:
		return c.V2 || c.exts["OES_texture_half_float_linear"]
	}
	return f.filter
}

// use is how a draw reads the texture with some parameters.
func (t *TextureObject) use(s *SamplerParams) TextureUse {
	if t.drv != nil && t.sampleGen == t.ctx.gen && t.sampleParams == *s {
		return TextureUse{Texture: t.drv, Sampler: t.sampleState}
	}
	if !t.complete(s) {
		return TextureUse{}
	}
	d := t.realize()
	if d == nil {
		return TextureUse{}
	}
	wrap := func(w uint32) Wrap {
		switch w {
		case gl.CLAMP_TO_EDGE:
			return ClampToEdge
		case gl.MIRRORED_REPEAT:
			return MirroredRepeat
		}
		return Repeat
	}
	filter := func(f uint32) Filter {
		if f == gl.LINEAR || f == gl.LINEAR_MIPMAP_NEAREST || f == gl.LINEAR_MIPMAP_LINEAR {
			return Linear
		}
		return Nearest
	}
	u := TextureUse{Texture: d, Sampler: SamplerState{
		Min: filter(s.min), Mag: filter(s.mag), WrapS: wrap(s.wrapS), WrapT: wrap(s.wrapT), WrapR: wrap(s.wrapR),
		MinLod: s.minLod, MaxLod: s.maxLod, BaseLevel: t.baseLevel(), MaxLevel: t.last(), Anisotropy: s.aniso,
		Compare: s.compare != gl.NONE && t.image(0, t.baseLevel()).f.isDepth(), CompareFunc: Func(s.fn - gl.NEVER),
	}}
	switch s.min {
	case gl.NEAREST_MIPMAP_NEAREST, gl.LINEAR_MIPMAP_NEAREST:
		u.Sampler.Mip = NearestMip
	case gl.NEAREST_MIPMAP_LINEAR, gl.LINEAR_MIPMAP_LINEAR:
		u.Sampler.Mip = LinearMip
	}
	t.sampleGen, t.sampleParams, t.sampleState = t.ctx.gen, *s, u.Sampler
	return u
}

func (c *Context) GenerateMipmap(target uint32) {
	const fn = "generateMipmap"
	if c.lost {
		return
	}
	t := c.boundTexture(fn, target)
	if t == nil {
		return
	}
	b := t.baseLevel()
	m := t.image(0, b)
	switch {
	case m == nil || t.kind == TextureCube && !t.fits(b):
		c.fail(gl.INVALID_OPERATION, fn, "no level zero, or an incomplete cube map")
		return
	case m.w == 0 || m.h == 0 || m.d == 0:
		c.fail(gl.INVALID_OPERATION, fn, "Cannot generate mipmaps for a zero-size texture in a WebGL context.")
		return
	case !c.V2 && (!powerOf2(m.w) || !powerOf2(m.h)):
		c.fail(gl.INVALID_OPERATION, fn, "level 0 not power of 2")
		return
	case m.f.isDepth() || !c.V2 && (m.f.name == gl.SRGB_EXT || m.f.name == gl.SRGB_ALPHA_EXT) ||
		c.V2 && !m.f.unsized && (!c.filterable(m.f) || !c.renderable(m.f)) || m.f.drv >= R32F && m.f.drv <= RGBA32F && !c.filterable(m.f):
		c.fail(gl.INVALID_OPERATION, fn, "the texture's format can't have generated levels")
		return
	}
	last := t.last()
	for i := range t.faces() {
		for l := b + 1; l <= last; l++ {
			n := texImage{w: max(m.w>>(l-b), 1), h: max(m.h>>(l-b), 1), d: m.d, f: m.f}
			if t.kind == Texture3D {
				n.d = max(m.d>>(l-b), 1)
			}
			t.define(i, l, n)
			m = t.image(0, b) // (define may have moved it)
		}
	}
	if d := t.realize(); d != nil {
		c.drv.Mipmaps(d, b, last)
	}
}

// ---- copies of the framebuffer

func (c *Context) CopyTexImage(target uint32, level int32, internal uint32, x, y, w, h, border int32) {
	const fn = "copyTexImage2D"
	if c.lost {
		return
	}
	t, face := c.imageTarget(fn, target, false)
	if t == nil {
		return
	}
	if t.immutable > 0 {
		c.fail(gl.INVALID_OPERATION, fn, "attempted to modify immutable texture")
		return
	}
	from := c.readSource(fn, true)
	if from == nil {
		return
	}
	var f *texFormat
	switch internal {
	case gl.RGBA, gl.RGB, gl.ALPHA, gl.LUMINANCE, gl.LUMINANCE_ALPHA:
		kind := uint32(tUB)
		switch from.f.drv {
		case R16F, RG16F, RGBA16F, RG11B10F:
			kind = tHO
		case R32F, RG32F, RGBA32F:
			kind = tF
		}
		f = unsized[[2]uint32{internal, kind}]
	default:
		if c.V2 {
			f = sized[internal]
		}
		if f == nil || f.base == gl.STENCIL_INDEX8 || f.drv == R8Snorm || f.drv == RG8Snorm || f.drv == RGBA8Snorm || f.drv == RGB9E5 {
			c.badEnum(fn, "internalformat")
			return
		}
	}
	if border != 0 {
		c.fail(gl.INVALID_VALUE, fn, "border != 0")
		return
	}
	if !c.checkSize(fn, t, int(level), int(w), int(h), 1) || !c.copyable(fn, from.f, f) || c.loops(fn, t, face, int(level), from) {
		return
	}
	m := t.define(face, int(level), texImage{w: int(w), h: int(h), d: 1, f: f})
	if !m.stored {
		m.data = nil
	}
	c.copyIn(t, face, int(level), 0, 0, 0, from, int(x), int(y), int(w), int(h), true)
}

func (c *Context) CopyTexSubImage(fn string, target uint32, level, dx, dy, dz, x, y, w, h int32, three bool) {
	if c.lost {
		return
	}
	t, face := c.imageTarget(fn, target, three)
	if t == nil {
		return
	}
	from := c.readSource(fn, true)
	if from == nil {
		return
	}
	m := t.image(face, int(level))
	switch {
	case level < 0:
		c.fail(gl.INVALID_VALUE, fn, "level out of range")
	case m == nil:
		c.fail(gl.INVALID_OPERATION, fn, "no previously defined texture image")
	case w < 0 || h < 0 || dx < 0 || dy < 0 || dz < 0 || int(dx)+int(w) > m.w || int(dy)+int(h) > m.h || int(dz) >= m.d:
		c.fail(gl.INVALID_VALUE, fn, "offset or size out of range")
	case t.kind != Texture3D && t.kind != Texture2DArray && c.loops(fn, t, face, int(level), from):
	case (t.kind == Texture3D || t.kind == Texture2DArray) && c.loops(fn, t, int(dz), int(level), from):
	case c.copyable(fn, from.f, m.f):
		c.copyIn(t, face, int(level), int(dx), int(dy), int(dz), from, int(x), int(y), int(w), int(h), false)
	}
}

// loops refuses to copy an image to itself.
func (c *Context) loops(fn string, t *TextureObject, layer, level int, from *readFrom) bool {
	if t.drv == nil || from.surface != (Surface{Texture: t.drv, Level: level, Layer: layer}) {
		return false
	}
	c.fail(gl.INVALID_OPERATION, fn, "Feedback loop formed between Framebuffer and active Texture.")
	return true
}

// copyable checks that the framebuffer has the components a texture needs.
func (c *Context) copyable(fn string, from, to *texFormat) bool {
	has := func(f *texFormat) (n int) {
		switch f.base {
		case gl.RED:
			return 1
		case gl.RG:
			return 3
		case gl.RGB:
			return 7
		}
		return 15
	}
	need := map[uint32]int{gl.RED: 1, gl.RG: 3, gl.RGB: 7, gl.RGBA: 15, gl.ALPHA: 8, gl.LUMINANCE: 1, gl.LUMINANCE_ALPHA: 9}[to.base]
	a, b := from.drv.Info(), to.drv.Info()
	srgb := (from.drv == SRGB8A8) != (to.drv == SRGB8A8) && c.V2
	bits := false // a sized format wants its components' sizes
	for i, n := range to.bits[:4] {
		bits = bits || !to.unsized && !from.unsized && n != 0 && n != from.bits[i]
	}
	if need == 0 || has(from)&need != need || a.Class != b.Class || srgb || bits || isFloatFormat(from.drv) != isFloatFormat(to.drv) {
		c.fail(gl.INVALID_OPERATION, fn, "Invalid copy texture format combination.")
		return false
	}
	return true
}

func isFloatFormat(f Format) bool { return f >= R16F && f <= RGBA16F || f >= RG11B10F && f <= RGBA32F }

// copyIn copies a part of the framebuffer to a level; what is outside is
// left, or zero.
func (c *Context) copyIn(t *TextureObject, face, level, dx, dy, dz int, from *readFrom, x, y, w, h int, whole bool) {
	m := t.image(face, level)
	x0, y0, x1, y1 := max(x, 0), max(y, 0), min(x+w, from.w), min(y+h, from.h)
	f := m.f
	if whole && (x0 > x || y0 > y || x1 < x+w || y1 < y+h) && m.stored {
		t.write(m, face, level, Box{W: w, H: h, D: 1}, f.blank(w*h))
	}
	if x0 >= x1 || y0 >= y1 {
		return
	}
	r := Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
	dx, dy = dx+x0-x, dy+y0-y
	same := from.f.drv == f.drv && (from.f.opaque == f.opaque || !f.opaque)
	if same && !m.stored {
		t.realize()
		m = t.image(face, level)
	}
	z := dz
	if t.kind == TextureCube {
		z = face
	}
	if same && m.stored && t.drv != from.surface.Texture {
		c.drv.Copy(Surface{Texture: t.drv, Level: level, Layer: z}, dx, dy, from.surface, r)
		return
	}
	src := make([]byte, r.W*r.H*from.f.drv.Info().Bytes)
	c.drv.Read(from.surface, r, src)
	if !same {
		src = f.fromFormat(from.f, src, r.W*r.H)
	}
	t.write(m, face, level, Box{X: dx, Y: dy, Z: dz, W: r.W, H: r.H, D: 1}, src)
}

// fromFormat converts n texels of another format's.
func (f *texFormat) fromFormat(g *texFormat, src []byte, n int) []byte {
	a, b := g.drv.Info().Bytes, f.drv.Info().Bytes
	out := make([]byte, n*b)
	for i := range n {
		if f.ints() {
			f.drv.EncodeInts(out[i*b:], g.drv.DecodeInts(src[i*a:]))
			continue
		}
		f.drv.Encode(out[i*b:], f.store(g.drv.Decode(src[i*a:])))
	}
	return out
}
