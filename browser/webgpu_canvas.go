package browser

import (
	"image"
	"time"
	"weak"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/webgpu"
)

// A submitted texture expires at the frame boundary. Its image can stay
// on the GPU until a painter or a JS snapshot actually needs its pixels.
type gpuCanvas struct {
	canvasBuffers
	front              *webgpu.CanvasImage
	device             *gpuDevice
	desc               webgpu.TextureDescriptor
	alpha, space, tone string
	current            js.Value
	texture            *webgpu.Texture
	queued             bool
}

func (g *gpuCanvas) expire() {
	if g.texture != nil {
		g.texture.Destroy()
		g.texture = nil
	}
	g.current = js.Undefined
}
func (c *Context) endGPUFrame() {
	for _, g := range c.gpu.frame {
		g.expire()
		g.queued = false
	}
	clear(c.gpu.frame)
	c.gpu.frame = c.gpu.frame[:0]
}

func (d *gpuDevice) present() {
	for _, g := range d.c.gpu.frame {
		if g.device != d || g.texture == nil || !g.texture.Dirty {
			continue
		}
		s := g.surface
		if s.w <= 0 || s.h <= 0 || s.w > cvMaxPixels/s.h {
			continue
		}
		g.front.Release()
		g.front = g.texture.Present()
		s.glow = !s.opaque
		s.changed()
	}
}

func (g *gpuCanvas) reset() {
	g.expire()
	g.front.Release()
	g.front = nil
	// A window already waiting for a frame owns its reading. Do not
	// reuse its storage for a resized canvas or a transferred bitmap.
	g.canvasBuffers = canvasBuffers{surface: g.surface}
}

func (g *gpuCanvas) show() {
	g.settle()
	if g.front == nil {
		return
	}
	s := g.surface
	if s.img == nil || s.img == g.lent {
		s.img = g.spare(s.w, s.h)
	}
	if err := g.front.Read(s.img.Pix); err != nil {
		g.device.report(err)
	} else if s.opaque {
		opaquePixels(s.img.Pix)
	}
	g.front.Release()
	g.front = nil
}

func (g *gpuCanvas) showLater() *canvasReading {
	if g.front == nil {
		return nil
	}
	wait := g.front.ReadLater()
	if wait == nil {
		return nil
	}
	g.front.Release()
	g.front = nil
	g.settle()
	s := g.surface
	r := &canvasReading{img: g.spare(s.w, s.h), wait: wait, opaque: s.opaque}
	g.reading, g.lent = r, r.img
	return r
}

// Keep a weak list for explicit device destruction, when any remaining
// images must be preserved before the driver releases its textures.
func (g *gpuCanvas) configure(d *gpuDevice) {
	if g.device == d {
		return
	}
	ref := weak.Make(g)
	if g.device != nil {
		delete(g.device.canvases, ref)
	}
	g.device = d
	if d == nil {
		return
	}
	if d.canvases == nil {
		d.canvases = make(map[weak.Pointer[gpuCanvas]]bool)
	}
	for c := range d.canvases {
		if c.Value() == nil {
			delete(d.canvases, c)
		}
	}
	d.canvases[ref] = true
}

func (k *gpuCall) canvasCall(g *gpuCanvas) js.Value {
	s := g.surface
	switch k.op {
	case "configure":
		if k.Object(0) == nil {
			k.failType("The provided value is not of type 'GPUCanvasConfiguration'.")
		}
		a := k.dict(k.Arg(0))
		v := a.get("device")
		const device = "Failed to read the 'device' property from 'GPUCanvasConfiguration': "
		if v.IsUndefined() {
			k.failType(device + "Required member is undefined.")
		}
		o, ok := js.HostOf[*gpuObject](v, gpuClass)
		if !ok || o.name != "GPUDevice" {
			k.failType(device + "Failed to convert value to 'GPUDevice'.")
		}
		k.d = o.device
		format := toStr(a.required("format"))
		if format != "rgba8unorm" && format != "bgra8unorm" && format != "rgba16float" {
			k.failType("Unsupported canvas format '%s'.", format)
		}
		usage := a.uint("usage", webgpu.RenderAttachment)
		views := k.formats(a.get("viewFormats"))
		alpha := a.str("alphaMode", "opaque")
		space := a.str("colorSpace", "srgb")
		tone := k.dict(a.get("toneMapping")).str("mode", "standard")
		if alpha != "opaque" && alpha != "premultiplied" || space != "srgb" && space != "display-p3" || tone != "standard" && tone != "extended" {
			k.failType("Invalid canvas configuration.")
		}
		if usage == 0 || usage >= webgpu.RenderAttachment*2 {
			k.invalid("invalid canvas texture usage")
		}
		g.configure(k.d)
		g.alpha, g.space, g.tone = alpha, space, tone
		g.desc = webgpu.TextureDescriptor{Format: format, Dimension: "2d", MipLevelCount: 1, SampleCount: 1, Usage: usage, ViewFormats: views}
		s.cs, s.float, s.opaque = predefinedColorSpace(space), false, alpha == "opaque"
		s.resize(s.w, s.h)
	case "unconfigure":
		g.configure(nil)
		s.opaque = false
		s.resize(s.w, s.h)
	case "getConfiguration":
		if g.device == nil {
			return js.Null
		}
		cfg := k.c.realm().NewObject()
		_ = cfg.Set("device", g.device.self)
		_ = cfg.Set("format", js.Str(g.desc.Format))
		_ = cfg.Set("usage", js.Int(int64(g.desc.Usage)))
		_ = cfg.Set("viewFormats", strArray(k.c.realm(), g.desc.ViewFormats).Value())
		_ = cfg.Set("alphaMode", js.Str(g.alpha))
		_ = cfg.Set("colorSpace", js.Str(g.space))
		tone := k.c.realm().NewObject()
		_ = tone.Set("mode", js.Str(g.tone))
		_ = cfg.Set("toneMapping", tone.Value())
		return cfg.Value()
	case "getCurrentTexture":
		if g.device == nil {
			k.c.throwDOM("InvalidStateError", "Failed to execute 'getCurrentTexture' on 'GPUCanvasContext': context is not configured")
		}
		if g.current.Object() != nil {
			return g.current
		}
		k.d = g.device
		g.desc.Size = webgpu.Extent{Width: s.w, Height: s.h, Depth: 1}
		g.current = g.device.texture(g.desc, "")
		o, _ := js.HostOf[*gpuObject](g.current, gpuClass)
		g.texture, _ = o.value.(*webgpu.Texture)
		if !g.queued {
			g.queued = true
			k.c.gpu.frame = append(k.c.gpu.frame, g)
			k.c.queueFrame(time.Time{})
		}
		return g.current
	}
	return js.Undefined
}

func (k *gpuCall) uploadImage() {
	src, dst := k.dict(k.Arg(0)), k.dict(k.Arg(1))
	origin, flip := k.origin(src.get("origin")), src.flag("flipY")
	to, size := k.textureCopy(k.Arg(1)), k.extent(k.Arg(2))
	cs := predefinedColorSpace(dst.str("colorSpace", "srgb"))
	premul := dst.flag("premultipliedAlpha")
	imageSource := src.required("source")
	o := must(k.c.gpu.source(js.Undefined, imageSource)).Object()
	if o == nil {
		k.failType("Unsupported external image source.")
	}
	var pix cvPix
	var straight []byte
	if kind := jsGet(o, "0"); kind.IsString() {
		switch toStr(kind) {
		case "tainted":
			k.c.throwDOM("SecurityError", toStr(jsGet(o, "1")))
		case "data":
			w, h := int(toInt(jsGet(o, "2"))), int(toInt(jsGet(o, "3")))
			sourceSpace := predefinedColorSpace(toStr(jsGet(o, "4")))
			float := jsGet(o, "5").Truthy()
			b := bytesOf(jsGet(o, "1"))
			step := 4
			if float {
				step = 8
			}
			if w <= 0 || h <= 0 || w > cvMaxPixels/h || len(b) < w*h*step {
				k.c.throwDOM("InvalidStateError", "Invalid or detached ImageData.")
			}
			if !float && sameSpace(cs, sourceSpace) {
				pix.w, pix.h, straight = w, h, b
			} else {
				s := &cvSurface{w: w, h: h, cs: cs, float: true}
				s.alloc()
				s.writePixels(b, w, image.Rect(0, 0, w, h), 0, 0, sourceSpace, float)
				pix = s.pix()
			}
		default:
			k.c.throwDOM("InvalidStateError", toStr(kind))
		}
	} else {
		var ci *cvImage
		var ok bool
		pix, ci, ok = k.c.cvSource(kind)
		if !ok {
			k.c.throwDOM("InvalidStateError", "Image is not available.")
		}
		if pix.tainted {
			k.c.throwDOM("SecurityError", "Cannot upload a cross-origin image.")
		}
		if ci != nil && !premul {
			straight = ci.straight(cs)
		}
		if straight == nil {
			pix = srcIn(pix, ci, cs, false)
		}
	}
	if size.Depth != 1 || origin.Z != 0 || size.Width > pix.w-origin.X || size.Height > pix.h-origin.Y {
		k.c.throwDOM("OperationError", "Copy exceeds the external image dimensions.")
	}
	format, _ := webgpu.Format(to.Texture.Format)
	info := format.Info()
	if info.Class != gpu.ClassFloat || info.Depth || info.Stencil || to.Texture.Usage&webgpu.RenderAttachment == 0 {
		k.invalid("invalid external image destination")
	}
	row := size.Width * info.Bytes
	if size.Height == 0 || row == 0 {
		return
	}
	if row > webgpu.MaxBufferSize/size.Height {
		k.invalid("external image copy too large")
	}
	data := make([]byte, row*size.Height)
	bgra := to.Texture.Format == "bgra8unorm" || to.Texture.Format == "bgra8unorm-srgb"
	// Bytes stay as they are in 8-bit textures.
	as8 := straight == nil && pix.img != nil && (bgra || to.Texture.Format == "rgba8unorm") && to.Texture.Format != "bgra8unorm-srgb" &&
		(premul || opaquePix(pix.img, pix.img.Rect))
	for y := range size.Height {
		sy := origin.Y + y
		if flip {
			sy = origin.Y + size.Height - 1 - y
		}
		if as8 {
			out := data[y*row:][:row]
			copy(out, pix.img.Pix[pix.img.PixOffset(pix.img.Rect.Min.X+origin.X, pix.img.Rect.Min.Y+sy):])
			for i := 0; bgra && i+4 <= len(out); i += 4 {
				out[i], out[i+2] = out[i+2], out[i]
			}
			continue
		}
		for x := range size.Width {
			sx := origin.X + x
			var color [4]float32
			if straight != nil {
				start := 4 * (sy*pix.w + sx)
				for i := range color {
					color[i] = float32(straight[start+i]) / 255
				}
				if premul {
					for i := range 3 {
						color[i] *= color[3]
					}
				}
			} else {
				color = pix.at(sx, sy)
				if !premul && color[3] > 0 {
					for i := range 3 {
						color[i] /= color[3]
					}
				}
			}
			if bgra {
				color[0], color[2] = color[2], color[0]
			}
			format.Encode(data[y*row+x*info.Bytes:], color)
		}
	}
	k.check(k.d.core.WriteTexture(to, data, webgpu.DataLayout{BytesPerRow: row}, size))
}
