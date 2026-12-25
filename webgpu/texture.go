package webgpu

import (
	"errors"
	"fmt"
	"math/bits"
	"runtime"
	"slices"
	"strings"

	"github.com/adrianliechti/scout/gpu"
)

// Texture usage flags.
const (
	TextureCopySrc = 1 << iota
	TextureCopyDst
	TextureBinding
	StorageBinding
	RenderAttachment
)

var formats = map[string]gpu.Format{
	"r8unorm": gpu.R8, "r8snorm": gpu.R8Snorm, "r8uint": gpu.R8UI, "r8sint": gpu.R8I,
	"r16uint": gpu.R16UI, "r16sint": gpu.R16I, "r16float": gpu.R16F,
	"rg8unorm": gpu.RG8, "rg8snorm": gpu.RG8Snorm, "rg8uint": gpu.RG8UI, "rg8sint": gpu.RG8I,
	"r32uint": gpu.R32UI, "r32sint": gpu.R32I, "r32float": gpu.R32F,
	"rg16uint": gpu.RG16UI, "rg16sint": gpu.RG16I, "rg16float": gpu.RG16F,
	"rgba8unorm": gpu.RGBA8, "rgba8unorm-srgb": gpu.SRGB8A8, "rgba8snorm": gpu.RGBA8Snorm,
	"rgba8uint": gpu.RGBA8UI, "rgba8sint": gpu.RGBA8I,
	"bgra8unorm": gpu.RGBA8, "bgra8unorm-srgb": gpu.SRGB8A8,
	"rgb9e5ufloat": gpu.RGB9E5, "rgb10a2uint": gpu.RGB10A2UI, "rgb10a2unorm": gpu.RGB10A2, "rg11b10ufloat": gpu.RG11B10F,
	"rg32uint": gpu.RG32UI, "rg32sint": gpu.RG32I, "rg32float": gpu.RG32F,
	"rgba16uint": gpu.RGBA16UI, "rgba16sint": gpu.RGBA16I, "rgba16float": gpu.RGBA16F,
	"rgba32uint": gpu.RGBA32UI, "rgba32sint": gpu.RGBA32I, "rgba32float": gpu.RGBA32F,
	"stencil8": gpu.Stencil8, "depth16unorm": gpu.Depth16, "depth24plus": gpu.Depth24,
	"depth24plus-stencil8": gpu.Depth24Stencil8, "depth32float": gpu.Depth32F, "depth32float-stencil8": gpu.Depth32FStencil8,
}

// Format returns the storage format used internally. BGRA rows are
// converted at the API boundary, keeping both renderers in RGBA order.
func Format(name string) (gpu.Format, bool) { f, ok := formats[name]; return f, ok }

func (d *Device) storageFormat(name string) bool {
	switch name {
	case "bgra8unorm":
		return d.BGRA8Storage
	case "rgba8unorm", "rgba8snorm", "rgba8uint", "rgba8sint",
		"rgba16uint", "rgba16sint", "rgba16float",
		"r32uint", "r32sint", "r32float", "rg32uint", "rg32sint", "rg32float",
		"rgba32uint", "rgba32sint", "rgba32float":
		return true
	}
	return false
}

// Renderability and multisampling are independent of whether a format
// can be uploaded and sampled. Keep render passes and pipelines in sync.
func (d *Device) renderable(f gpu.Format, samples int) bool {
	switch f {
	case gpu.R8Snorm, gpu.RG8Snorm, gpu.RGBA8Snorm, gpu.RGB9E5:
		return false
	case gpu.RG11B10F:
		return d.RG11B10Renderable
	case gpu.R32I, gpu.R32UI, gpu.RG32I, gpu.RG32UI, gpu.RGBA32I, gpu.RGBA32UI, gpu.RG32F, gpu.RGBA32F:
		return samples == 1
	}
	return true
}

// In the core format table the blendable formats also support resolves.
func blendable(f gpu.Format) bool {
	return f.Info().Class == gpu.ClassFloat && f != gpu.R32F && f != gpu.RG32F && f != gpu.RGBA32F
}

func (d *Device) sampleType(f gpu.Format) string {
	if (f == gpu.R32F || f == gpu.RG32F || f == gpu.RGBA32F) && !d.Float32Filterable {
		return "unfilterable-float"
	}
	info := f.Info()
	if info.Depth {
		return "depth"
	}
	return [...]string{"float", "sint", "uint"}[info.Class]
}

type Extent struct{ Width, Height, Depth int }
type Origin struct{ X, Y, Z int }

type TextureDescriptor struct {
	Size                              Extent
	Dimension, Format                 string
	MipLevelCount, SampleCount, Usage int
	ViewFormats                       []string
}

type Texture struct {
	Dirty bool // pending changes to a presentation texture
	TextureDescriptor
	device *Device
	format gpu.Format
	tex    gpu.Texture
	memory *allocation
	shown  *CanvasImage
}

func (t *Texture) extent(level int) Extent {
	s := t.Size
	s.Width = max(1, s.Width>>level)
	s.Height = max(1, s.Height>>level)
	if t.Dimension == "3d" {
		s.Depth = max(1, s.Depth>>level)
	}
	return s
}

func (d *Device) CreateTexture(desc TextureDescriptor) (*Texture, error) {
	f, ok := formats[desc.Format]
	if !ok || f == gpu.Depth32FStencil8 && !d.Depth32FloatStencil8 {
		return nil, fmt.Errorf("unsupported texture format %q", desc.Format)
	}
	t := &Texture{TextureDescriptor: desc, device: d, format: f}
	if t.MipLevelCount == 0 || t.SampleCount != 1 && t.SampleCount != 4 || t.Usage <= 0 || t.Usage >= RenderAttachment*2 {
		return nil, errors.New("invalid texture usage, mip level count or sample count")
	}
	s := t.Size
	kind, limit, layers := gpu.Texture2D, 8192, 256
	side := max(s.Width, s.Height)
	switch t.Dimension {
	case "1d":
		if s.Height != 1 || s.Depth != 1 || t.MipLevelCount != 1 || t.Usage&RenderAttachment != 0 {
			return nil, errors.New("invalid 1D texture")
		}
	case "2d":
		if s.Depth > 1 {
			kind = gpu.Texture2DArray
		}
	case "3d":
		kind, limit, layers = gpu.Texture3D, 2048, 2048
		side = max(side, s.Depth)
	default:
		return nil, errors.New("invalid texture dimension")
	}
	if min(s.Width, s.Height, s.Depth) < 1 || side > limit || s.Depth > layers || t.MipLevelCount < 1 || t.MipLevelCount > bits.Len(uint(side)) {
		return nil, errors.New("texture dimensions or mip level count out of range")
	}
	info := f.Info()
	if (info.Depth || info.Stencil) && t.Dimension != "2d" || t.Usage&StorageBinding != 0 && !d.storageFormat(t.Format) {
		return nil, errors.New("unsupported format for texture usage")
	}
	if t.Usage&RenderAttachment != 0 && !d.renderable(f, t.SampleCount) {
		return nil, errors.New("format cannot be rendered at this sample count")
	}
	if t.SampleCount > 1 && (t.Dimension != "2d" || s.Depth != 1 || t.MipLevelCount != 1 || t.Usage&RenderAttachment == 0 || t.Usage&StorageBinding != 0) {
		return nil, errors.New("invalid multisample texture")
	}
	for _, v := range t.ViewFormats {
		if _, ok := formats[v]; !ok || strings.TrimSuffix(v, "-srgb") != strings.TrimSuffix(t.Format, "-srgb") {
			return nil, errors.New("incompatible view format")
		}
	}
	// Budget the larger of the driver and wire representations. Software
	// stores packed RGB with a fourth channel, and tracks mixed samples.
	n := info.Bytes
	switch {
	case info.Depth && info.Stencil:
		n = max(n, 5)
	case info.Comps == 3:
		n = 16
	case f > gpu.SRGB8A8 && !info.Stencil:
		n = max(n, 4*info.Comps)
	}
	n *= t.SampleCount
	if t.SampleCount > 1 && !info.Depth && !info.Stencil {
		n++
	}
	var size int64
	for l := range t.MipLevelCount {
		x := t.extent(l)
		size += int64(n) * int64(x.Width) * int64(x.Height) * int64(x.Depth)
	}
	a, err := d.reserve(size)
	if err != nil {
		return nil, err
	}
	t.memory = a
	runtime.AddCleanup(t, (*allocation).release, a)
	t.tex, err = d.driver.NewTexture(gpu.TextureDesc{Kind: kind, W: s.Width, H: s.Height, D: s.Depth, Format: f, Levels: t.MipLevelCount, Samples: t.SampleCount, Target: t.Usage&RenderAttachment != 0, Storage: t.Usage&StorageBinding != 0, Swizzle: gpu.NoSwizzle})
	if err != nil {
		a.release()
		return nil, err
	}
	return t, nil
}

func (t *Texture) Destroy() {
	if t.tex != nil {
		if t.shown == nil {
			t.release(t.tex)
		}
		t.tex = nil
	}
}

func (t *Texture) release(tex gpu.Texture) {
	if !t.device.closed {
		tex.Free()
	}
	t.memory.release()
}

func (t *Texture) check(d *Device, usage int) error {
	if d.closed {
		return ErrDestroyed
	}
	if t == nil || t.tex == nil || t.device != d || t.Usage&usage != usage {
		return errors.New("texture is destroyed, belongs to another device, or has incompatible usage")
	}
	return nil
}

type ViewDescriptor struct {
	Format, Dimension, Aspect                                           string
	BaseMipLevel, MipLevelCount, BaseArrayLayer, ArrayLayerCount, Usage int
}

type TextureView struct {
	ViewDescriptor
	Texture *Texture
}

// aspectFormat returns the effective format for a view or copy of
// one aspect of a depth/stencil image.
func (t *Texture) aspectFormat(aspect string) (string, bool) {
	switch aspect {
	case "", "all":
		return t.Format, true
	case "stencil-only":
		return "stencil8", t.format.Info().Stencil
	case "depth-only":
		return strings.TrimSuffix(t.Format, "-stencil8"), t.format.Info().Depth
	}
	return "", false
}

func (t *Texture) CreateView(desc ViewDescriptor) (*TextureView, error) {
	if err := t.check(t.device, 0); err != nil {
		return nil, err
	}
	v := &TextureView{ViewDescriptor: desc, Texture: t}
	name, ok := t.aspectFormat(v.Aspect)
	if !ok {
		return nil, errors.New("invalid texture aspect")
	}
	if v.Format == "" {
		v.Format = name
	}
	if v.Format != name && (name != t.Format || !slices.Contains(t.ViewFormats, v.Format)) {
		return nil, errors.New("texture view format not enabled")
	}
	if v.Dimension == "" {
		v.Dimension = t.Dimension
		if t.Dimension == "2d" && t.Size.Depth > 1 {
			v.Dimension = "2d-array"
		}
	}
	if v.Usage == 0 {
		v.Usage = t.Usage
	}
	if v.Usage & ^t.Usage != 0 || v.Usage&StorageBinding != 0 && !t.device.storageFormat(v.Format) {
		return nil, errors.New("incompatible texture view usage")
	}
	if v.Aspect == "" {
		v.Aspect = "all"
	}
	layers := 1
	if t.Dimension == "2d" {
		layers = t.Size.Depth
	}
	if v.MipLevelCount == 0 {
		v.MipLevelCount = t.MipLevelCount - v.BaseMipLevel
	}
	if v.ArrayLayerCount == 0 {
		switch v.Dimension {
		case "2d-array", "cube-array":
			v.ArrayLayerCount = layers - v.BaseArrayLayer
		case "cube":
			v.ArrayLayerCount = 6
		default:
			v.ArrayLayerCount = 1
		}
	}
	if !contains(t.MipLevelCount, v.BaseMipLevel, v.MipLevelCount) || !contains(layers, v.BaseArrayLayer, v.ArrayLayerCount) || min(v.ArrayLayerCount, v.MipLevelCount) < 1 {
		return nil, errors.New("texture view range out of bounds")
	}
	if t.SampleCount > 1 && v.Dimension != "2d" {
		return nil, errors.New("invalid multisampled texture view")
	}
	switch v.Dimension {
	case "1d", "2d", "3d":
		if v.Dimension != t.Dimension || v.ArrayLayerCount != 1 {
			return nil, errors.New("invalid texture view dimension")
		}
	case "2d-array", "cube", "cube-array":
		cube := v.Dimension != "2d-array"
		if t.Dimension != "2d" || cube && (v.ArrayLayerCount%6 != 0 || t.Size.Width != t.Size.Height) || v.Dimension == "cube" && v.ArrayLayerCount != 6 {
			return nil, errors.New("invalid texture array view")
		}
	default:
		return nil, errors.New("unsupported texture view dimension")
	}
	return v, nil
}

func (v *TextureView) surface() gpu.Surface {
	s := gpu.Surface{Texture: v.Texture.tex, Level: v.BaseMipLevel, Layer: v.BaseArrayLayer}
	if v.Format != v.Texture.Format {
		s.ViewFormat = formats[v.Format]
	}
	return s
}

// CanvasImage keeps the last submitted surface alive after its JS texture
// expires. Commands and texture views still see the texture as destroyed.
// Only the canvas may read the image, until Release or device loss.
type CanvasImage struct {
	t   *Texture
	tex gpu.Texture
}

func (t *Texture) Present() *CanvasImage {
	if t.tex == nil || t.device.closed {
		return nil
	}
	t.Dirty = false
	if t.shown == nil {
		t.shown = &CanvasImage{t, t.tex}
	}
	return t.shown
}

func (im *CanvasImage) Release() {
	if im == nil || im.t == nil {
		return
	}
	t := im.t
	if t.tex == nil {
		t.release(im.tex)
	}
	t.shown, im.t, im.tex = nil, nil, nil
}

func (im *CanvasImage) Read(dst []byte) error {
	if im.t == nil || im.t.device.closed {
		return ErrDestroyed
	}
	return im.t.readCanvas(im.tex, dst)
}

// ReadLater schedules the copy while the page draws its next frame.
// The returned function owns the copy and works even after Release.
func (im *CanvasImage) ReadLater() func([]byte) error {
	t := im.t
	if t == nil || t.device.closed || t.format != gpu.RGBA8 || t.SampleCount != 1 {
		return nil
	}
	d, ok := t.device.driver.(gpu.LaterReader)
	if !ok {
		return nil
	}
	wait := d.ReadLater(gpu.Surface{Texture: im.tex}, gpu.Rect{W: t.Size.Width, H: t.Size.Height})
	if wait == nil {
		return nil
	}
	return func(dst []byte) error {
		return wait(func(pix []byte) { copy(dst, pix) })
	}
}

// ReadCanvas reads RGBA pixels in display order. It is reserved for the
// presentation surface and does not require the page to request COPY_SRC.
func (d *Device) ReadCanvas(t *Texture, dst []byte) error {
	if err := t.check(d, 0); err != nil {
		return err
	}
	return t.readCanvas(t.tex, dst)
}

func (t *Texture) readCanvas(tex gpu.Texture, dst []byte) error {
	if t.format != gpu.RGBA8 && t.format != gpu.RGBA16F || t.SampleCount != 1 || len(dst) < t.Size.Width*t.Size.Height*4 {
		return errors.New("invalid canvas texture")
	}
	r := gpu.Rect{W: t.Size.Width, H: t.Size.Height}
	if t.format == gpu.RGBA16F {
		tmp := make([]byte, r.W*r.H*8)
		t.device.driver.Read(gpu.Surface{Texture: tex}, r, tmp)
		for i := range r.W * r.H {
			gpu.RGBA8.Encode(dst[4*i:], gpu.RGBA16F.Decode(tmp[8*i:]))
		}
	} else {
		t.device.driver.Read(gpu.Surface{Texture: tex}, r, dst)
	}
	return nil
}

func (v *TextureView) use(s gpu.SamplerState) gpu.TextureUse {
	t := v.Texture
	view := gpu.TextureView{Layers: v.ArrayLayerCount, Base: v.BaseArrayLayer, Format: formats[v.Format]}
	switch v.Dimension {
	case "3d":
		view.Kind = gpu.Texture3D
	case "2d-array":
		view.Kind = gpu.Texture2DArray
	case "cube":
		view.Kind = gpu.TextureCube
	case "cube-array":
		view.Kind = gpu.TextureCubeArray
	}
	return gpu.TextureUse{Texture: t.tex, Sampler: s, View: view}
}
