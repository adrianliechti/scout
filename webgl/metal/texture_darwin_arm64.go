package metal

import (
	"encoding/binary"
	"fmt"
	"math"
	"math/bits"
	"runtime"
	"unsafe"

	"github.com/adrianliechti/scout/webgl"
	"github.com/adrianliechti/scout/webgl/glsl"
)

// MTLPixelFormat from Metal/MTLPixelFormat.h. On Apple GPUs the 24-bit
// depth formats use float depth. Keep stencil separate so operations on
// either plane leave the other alone.
var pixels = [...]object{
	webgl.R8: 10, webgl.RG8: 30, webgl.RGBA8: 70, webgl.SRGB8A8: 71,
	webgl.R8Snorm: 12, webgl.RG8Snorm: 32, webgl.RGBA8Snorm: 72,
	webgl.RGB10A2: 90, webgl.R16F: 25, webgl.RG16F: 65, webgl.RGBA16F: 115,
	webgl.RG11B10F: 92, webgl.RGB9E5: 93,
	webgl.R32F: 55, webgl.RG32F: 105, webgl.RGBA32F: 125,
	webgl.R8I: 14, webgl.RG8I: 34, webgl.RGBA8I: 74,
	webgl.R8UI: 13, webgl.RG8UI: 33, webgl.RGBA8UI: 73,
	webgl.R16I: 24, webgl.RG16I: 64, webgl.RGBA16I: 114,
	webgl.R16UI: 23, webgl.RG16UI: 63, webgl.RGBA16UI: 113,
	webgl.R32I: 54, webgl.RG32I: 104, webgl.RGBA32I: 124,
	webgl.R32UI: 53, webgl.RG32UI: 103, webgl.RGBA32UI: 123,
	webgl.RGB10A2UI: 91,
	webgl.Depth16:   250, webgl.Depth24: 252, webgl.Depth32F: 252,
	webgl.Depth24Stencil8: 252, webgl.Depth32FStencil8: 252, webgl.Stencil8: 253,
}

const (
	tex2D    = 2
	texArray = 3
	texMS    = 4
	texCube  = 5
	tex3D    = 7
)

type texture struct {
	*resource
	d             *driver
	desc          webgl.TextureDesc
	kind          object
	main, stencil plane
	views         cache[viewKey]
}

type plane struct {
	t          *texture
	id, format object
	size       int      // bytes per pixel
	ready      [][]bool // initialized slices by level
}

func (d *driver) NewTexture(desc webgl.TextureDesc) (webgl.Texture, error) {
	defer pool().drain()
	t, err := d.newTexture(desc)
	if err != nil {
		return nil, err
	}
	return t, nil
}

func (d *driver) newTexture(desc webgl.TextureDesc) (*texture, error) {
	desc.Samples, desc.Levels, desc.D = max(desc.Samples, 1), max(desc.Levels, 1), max(desc.D, 1)
	l := d.info.Limits
	limit, side := l.TextureSize, max(desc.W, desc.H)
	switch desc.Kind {
	case webgl.TextureCube:
		limit = l.CubeSize
	case webgl.Texture3D:
		limit, side = l.Texture3DSize, max(side, desc.D)
	}
	if desc.W < 1 || desc.H < 1 || side > limit || desc.D > l.ArrayLayers ||
		desc.Levels > bits.Len(uint(side)) || desc.Kind > webgl.Texture2DArray || int(desc.Format) >= len(pixels) ||
		desc.Kind == webgl.TextureCube && desc.W != desc.H ||
		desc.Samples > 1 && (desc.Kind != webgl.Texture2D || desc.Levels != 1 || desc.Samples > l.Samples || d.device.send("supportsTextureSampleCount:", object(desc.Samples)) == 0) {
		return nil, fmt.Errorf("metal: invalid texture descriptor %+v", desc)
	}
	t := &texture{d: d, desc: desc, kind: [...]object{tex2D, texCube, tex3D, texArray}[desc.Kind]}
	if desc.Samples > 1 {
		t.kind = texMS
	}
	t.resource = track(d, t)
	cfg := alloc("MTLTextureDescriptor")
	defer cfg.release()
	cfg.send("setTextureType:", t.kind)
	cfg.send("setWidth:", object(desc.W))
	cfg.send("setHeight:", object(desc.H))
	cfg.send("setMipmapLevelCount:", object(desc.Levels))
	cfg.send("setSampleCount:", object(desc.Samples))
	cfg.send("setStorageMode:", 2) // private, transfers use shared buffers
	cfg.send("setUsage:", 1|4)     // shader read and render target (also for initialization)
	switch t.kind {
	case tex3D:
		cfg.send("setDepth:", object(desc.D))
	case texArray:
		cfg.send("setArrayLength:", object(desc.D))
	}
	makePlane := func(p *plane, fmt object, size int) bool {
		cfg.send("setPixelFormat:", fmt)
		id := t.own(d.device.send("newTextureWithDescriptor:", cfg))
		if id == 0 {
			return false
		}
		*p = plane{t: t, id: id, format: fmt, size: size, ready: make([][]bool, desc.Levels)}
		for lev := range desc.Levels {
			p.ready[lev] = make([]bool, t.layers(lev))
		}
		return true
	}
	f := desc.Format
	size := f.Info().Bytes
	if f.Info().Depth && f.Info().Stencil {
		size = 4
	}
	if f != webgl.Stencil8 && !makePlane(&t.main, pixels[f], size) ||
		f.Info().Stencil && !makePlane(&t.stencil, pixels[webgl.Stencil8], 1) {
		t.Free()
		return nil, fmt.Errorf("metal: cannot allocate %dx%dx%d texture, format %d", desc.W, desc.H, desc.D, f)
	}
	return t, nil
}

func (t *texture) layers(level int) int {
	switch t.kind {
	case texCube:
		return 6
	case texArray:
		return t.desc.D
	case tex3D:
		return max(t.desc.D>>level, 1)
	}
	return 1
}

func (t *texture) size(level int) (int, int) {
	return max(t.desc.W>>level, 1), max(t.desc.H>>level, 1)
}

// An image is one addressable surface of one Metal texture.
type image struct {
	p            *plane
	level, layer int
}

func surface(s webgl.Surface, stencil bool) image {
	t, _ := s.Texture.(*texture)
	if t == nil {
		return image{}
	}
	p := &t.main
	if stencil {
		p = &t.stencil
	}
	if p.id == 0 || s.Level < 0 || s.Level >= len(p.ready) || s.Layer < 0 || s.Layer >= len(p.ready[s.Level]) {
		return image{}
	}
	return image{p, s.Level, s.Layer}
}

func (a image) slice() (slice, z object) {
	if a.p.t.kind == tex3D {
		return 0, object(a.layer)
	}
	return object(a.layer), 0
}

// mark returns whether a prior command initialized this image.
func (a image) mark() bool {
	ready := a.p.ready[a.level]
	old := ready[a.layer]
	ready[a.layer] = true
	return old
}

// Empty texImage/texStorage allocations must read as zero. Defer clearing
// until first use to avoid a second write on full uploads and render clears.
func (a image) ensure() {
	if a.p != nil && !a.p.ready[a.level][a.layer] {
		a.p.t.d.initialize(a)
	}
}

// MTLOrigin and MTLSize have the same layout.
type triple struct{ x, y, z object }

func (a image) write(b webgl.Box, src []byte) {
	w, h := a.p.t.size(a.level)
	if b.W != w || b.H != h {
		a.ensure()
	}
	a.mark()
	d := a.p.t.d
	row := b.W * a.p.size
	n := row * b.H
	d.transient += n
	buf := d.device.buffer(n)
	defer buf.release()
	copy(buf.bytes(n), src[:n])
	slice, z := a.slice()
	origin, size := triple{object(b.X), object(b.Y), z}, triple{object(b.W), object(b.H), 1}
	d.transfer().send("copyFromBuffer:sourceOffset:sourceBytesPerRow:sourceBytesPerImage:sourceSize:toTexture:destinationSlice:destinationLevel:destinationOrigin:",
		buf, 0, object(row), 0, object(unsafe.Pointer(&size)), a.p.id, slice, object(a.level), object(unsafe.Pointer(&origin)))
	d.batch()
}

func (t *texture) Free() { t.d.drainDraws(); t.resource.Free() }

func (t *texture) Write(level int, b webgl.Box, src []byte) {
	t.d.drainDraws()
	defer runtime.KeepAlive(t)
	if level < 0 || level >= t.desc.Levels || b.W <= 0 || b.H <= 0 || b.D <= 0 {
		return
	}
	w, h := t.size(level)
	if b.X < 0 || b.Y < 0 || b.Z < 0 || b.W > w-b.X || b.H > h-b.Y || b.D > t.layers(level)-b.Z || t.desc.Samples > 1 {
		return
	}
	defer pool().drain()
	f := t.desc.Format
	n := b.W * b.H
	for z := range b.D {
		data := src[z*n*f.Info().Bytes:]
		a, s := image{&t.main, level, b.Z + z}, image{&t.stencil, level, b.Z + z}
		switch f {
		case webgl.Stencil8:
			s.write(b, data)
		case webgl.Depth24, webgl.Depth24Stencil8, webgl.Depth32F, webgl.Depth32FStencil8:
			depth, stencil := unpackDepth(f, n, data)
			a.write(b, depth)
			if stencil != nil {
				s.write(b, stencil)
			}
		default:
			a.write(b, data)
		}
	}
}

func unpackDepth(f webgl.Format, n int, src []byte) ([]byte, []byte) {
	le := binary.LittleEndian
	depth := make([]byte, 4*n)
	var stencil []byte
	if f.Info().Stencil {
		stencil = make([]byte, n)
	}
	for i := range n {
		p := src[i*f.Info().Bytes:]
		v := le.Uint32(p)
		var z float32
		switch f {
		case webgl.Depth24Stencil8:
			stencil[i] = byte(v)
			v >>= 8
			fallthrough
		case webgl.Depth24:
			z = float32(float64(v&0xffffff) / 0xffffff)
		default:
			if stencil != nil {
				stencil[i] = p[4]
			}
			z = min(max(math.Float32frombits(v), 0), 1)
		}
		le.PutUint32(depth[4*i:], math.Float32bits(z))
	}
	return depth, stencil
}

func (a image) read(r webgl.Rect) staging {
	a.ensure()
	d := a.p.t.d
	row := r.W * a.p.size
	buf := d.stage(row * r.H)
	slice, z := a.slice()
	origin, size := triple{object(r.X), object(r.Y), z}, triple{object(r.W), object(r.H), 1}
	d.transfer().send("copyFromTexture:sourceSlice:sourceLevel:sourceOrigin:sourceSize:toBuffer:destinationOffset:destinationBytesPerRow:destinationBytesPerImage:",
		a.p.id, slice, object(a.level), object(unsafe.Pointer(&origin)), object(unsafe.Pointer(&size)), buf.object, 0, object(row), 0)
	return buf
}

func (d *driver) Read(from webgl.Surface, r webgl.Rect, to []byte) {
	d.drainDraws()
	defer runtime.KeepAlive(from)
	t, _ := from.Texture.(*texture)
	if t == nil || r.W <= 0 || r.H <= 0 {
		return
	}
	defer pool().drain()
	f := t.desc.Format
	a := surface(from, f == webgl.Stencil8)
	if a.p == nil {
		return
	}
	w, h := t.size(a.level)
	if r.X < 0 || r.Y < 0 || r.W > w-r.X || r.H > h-r.Y {
		return
	}
	if t.desc.Samples > 1 {
		resolved := d.resolved(from)
		defer resolved.Texture.Free()
		d.Read(resolved, r, to)
		return
	}
	n := r.W * r.H
	buf := a.read(r)
	defer d.recycle(buf)
	var stencil staging
	if f.Info().Depth && f.Info().Stencil {
		stencil = surface(from, true).read(r)
		defer d.recycle(stencil)
	}
	d.finish()
	data := buf.bytes(n * a.p.size)
	if f != webgl.Depth24 && stencil.object == 0 {
		copy(to, data)
		return
	}
	var s []byte
	if stencil.object != 0 {
		s = stencil.bytes(n)
	}
	le := binary.LittleEndian
	for i := range n {
		p := to[i*f.Info().Bytes:]
		v := le.Uint32(data[i*4:])
		if f == webgl.Depth32FStencil8 {
			le.PutUint32(p[4:], uint32(s[i]))
		} else {
			v = uint32(float64(math.Float32frombits(v))*0xffffff + .5)
			if s != nil {
				v = v<<8 | uint32(s[i])
			}
		}
		le.PutUint32(p, v)
	}
}

// ReadLater is Read of colors without samples. The function that it returns
// uses nothing of the driver but returned: it has its own references to the
// command buffer and the storage, both of which Metal allows to be used on any
// thread.
func (d *driver) ReadLater(from webgl.Surface, r webgl.Rect) func(use func(pix []byte)) error {
	d.drainDraws()
	defer runtime.KeepAlive(from)
	t, _ := from.Texture.(*texture)
	if t == nil || r.W <= 0 || r.H <= 0 || t.desc.Samples > 1 {
		return nil
	}
	if f := t.desc.Format; f.Info().Depth || f.Info().Stencil {
		return nil
	}
	defer pool().drain()
	a := surface(from, false)
	if a.p == nil {
		return nil
	}
	if w, h := t.size(a.level); r.X < 0 || r.Y < 0 || r.W > w-r.X || r.H > h-r.Y {
		return nil
	}
	n := r.W * r.H * a.p.size
	buf := a.read(r)
	cmd := d.command.retain()
	d.flush()
	return func(use func(pix []byte)) error {
		defer pool().drain()
		cmd.send("waitUntilCompleted")
		e := cmd.send("error")
		defer cmd.release()
		defer d.returned.add(buf)
		if e != 0 {
			return metalError("command buffer", e)
		}
		use(buf.bytes(n))
		return nil
	}
}

func (d *driver) Copy(to webgl.Surface, x, y int, from webgl.Surface, r webgl.Rect) {
	d.drainDraws()
	defer pool().drain()
	defer runtime.KeepAlive(from)
	defer runtime.KeepAlive(to)
	if r.W <= 0 || r.H <= 0 {
		return
	}
	for _, s := range []bool{false, true} {
		a, b := surface(from, s), surface(to, s)
		if a.p != nil && b.p != nil {
			d.copy(b, x, y, a, r)
		}
	}
	d.batch()
}

func (d *driver) copy(dst image, x, y int, src image, r webgl.Rect) {
	src.ensure()
	w, h := dst.p.t.size(dst.level)
	if r.W != w || r.H != h {
		dst.ensure()
	}
	dst.mark()
	si, sz := src.slice()
	di, dz := dst.slice()
	so, size, do := triple{object(r.X), object(r.Y), sz}, triple{object(r.W), object(r.H), 1}, triple{object(x), object(y), dz}
	d.transfer().send("copyFromTexture:sourceSlice:sourceLevel:sourceOrigin:sourceSize:toTexture:destinationSlice:destinationLevel:destinationOrigin:",
		src.p.id, si, object(src.level), object(unsafe.Pointer(&so)), object(unsafe.Pointer(&size)),
		dst.p.id, di, object(dst.level), object(unsafe.Pointer(&do)))
}

type viewKey struct {
	base, last int
	swizzle    [4]uint8
}

func (t *texture) view(base, last int, swizzle [4]uint8) object {
	if base == 0 && last == t.desc.Levels-1 && swizzle == webgl.NoSwizzle {
		return t.main.id
	}
	k := viewKey{base, last, swizzle}
	if id := t.views[k]; id != 0 {
		return id
	}
	slices := 1
	if t.kind == texArray || t.kind == texCube {
		slices = t.layers(0)
	}
	var channels object
	for i, v := range swizzle {
		channels |= object((v+2)%6) << (8 * i)
	}
	// NSRange is two machine words. MTLTextureSwizzleChannels is four bytes.
	id := t.main.id.send("newTextureViewWithPixelFormat:textureType:levels:slices:swizzle:", t.main.format, t.kind, object(base), object(last-base+1), 0, object(slices), channels)
	if id == 0 {
		panic("metal: cannot create texture view")
	}
	return t.views.put(t.resource, k, id)
}

func (d *driver) Mipmaps(tex webgl.Texture, base, last int) {
	d.drainDraws()
	defer runtime.KeepAlive(tex)
	t := tex.(*texture)
	last = min(t.desc.Levels-1, last)
	if base < 0 || base >= last {
		return
	}
	defer pool().drain()
	for z := range t.layers(base) {
		image{&t.main, base, z}.ensure()
	}
	d.transfer().send("generateMipmapsForTexture:", t.view(base, last, webgl.NoSwizzle))
	for level := base + 1; level <= last; level++ {
		for z := range t.layers(level) {
			image{&t.main, level, z}.mark()
		}
	}
	d.batch()
}

func (d *driver) sampler(s webgl.SamplerState) object {
	s.BaseLevel, s.MaxLevel = 0, 0 // applied to the texture view
	// Normalize before looking in the cache. NaNs are not reflexive map
	// keys and would defeat eviction as well as Metal's LOD checks.
	if !(s.MinLod > 0) {
		s.MinLod = 0
	}
	if !(s.MaxLod >= s.MinLod) {
		s.MaxLod = s.MinLod
	}
	if !(s.Anisotropy > 1) {
		s.Anisotropy = 1
	}
	s.Anisotropy = min(s.Anisotropy, 16)
	if id := d.samplers[s]; id != 0 {
		return id
	}
	cfg := alloc("MTLSamplerDescriptor")
	defer cfg.release()
	cfg.send("setMinFilter:", object(s.Min))
	cfg.send("setMagFilter:", object(s.Mag))
	cfg.send("setMipFilter:", object(s.Mip))
	wrap := [...]object{2, 0, 3}
	cfg.send("setSAddressMode:", wrap[s.WrapS])
	cfg.send("setTAddressMode:", wrap[s.WrapT])
	cfg.send("setRAddressMode:", wrap[s.WrapR])
	cfg.send("setMaxAnisotropy:", object(s.Anisotropy))
	cfg.floats("setLodMinClamp:", s.MinLod)
	cfg.floats("setLodMaxClamp:", s.MaxLod)
	if s.Compare {
		cfg.send("setCompareFunction:", object(s.CompareFunc))
	}
	id := d.device.send("newSamplerStateWithDescriptor:", cfg)
	if id == 0 {
		panic("metal: cannot create sampler")
	}
	return d.samplers.put(d.states, s, id)
}

func (d *driver) sample(use webgl.TextureUse, typ *glsl.Type) (object, object) {
	t, _ := use.Texture.(*texture)
	s := use.Sampler
	if t == nil {
		// An incomplete texture returns opaque black. It must still match
		// the shader's texture dimension and component type.
		t = d.black[typ]
		if t == nil {
			f := webgl.R8
			switch {
			case typ.Shadow:
				f = webgl.Depth32F
			case typ.Of == glsl.Uint:
				f = webgl.R8UI
			case typ.Of == glsl.Int:
				f = webgl.R8I
			}
			kind := [...]webgl.Kind{webgl.Texture2D, webgl.TextureCube, webgl.Texture3D, webgl.Texture2DArray, webgl.Texture2D}[typ.Dim]
			var err error
			t, err = d.newTexture(webgl.TextureDesc{Kind: kind, W: 1, H: 1, D: 1, Format: f, Swizzle: webgl.NoSwizzle})
			if err != nil {
				panic(err)
			}
			d.black[typ] = t
		}
		s = webgl.SamplerState{Compare: typ.Shadow, CompareFunc: webgl.Never}
	}
	s.BaseLevel = max(0, min(s.BaseLevel, t.desc.Levels-1))
	last := max(s.BaseLevel, min(s.MaxLevel, t.desc.Levels-1))
	for level := s.BaseLevel; level <= last; level++ {
		for z := range t.layers(level) {
			image{&t.main, level, z}.ensure()
		}
	}
	swizzle := t.desc.Swizzle
	if t.desc.Format.Info().Depth {
		// A regular texture sample of an MTL depth texture replicates
		// depth into RGB. GL supplies (depth, 0, 0, 1) before swizzling.
		if typ.Shadow {
			swizzle = webgl.NoSwizzle
		} else {
			for i, c := range swizzle {
				switch c {
				case 1, 2:
					swizzle[i] = webgl.SwizzleZero
				case 3:
					swizzle[i] = webgl.SwizzleOne
				}
			}
		}
	}
	return t.view(s.BaseLevel, last, swizzle), d.sampler(s)
}
