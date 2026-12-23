//go:build !ios

package metal

import (
	"math"
	"runtime"
	"unsafe"

	"github.com/adrianliechti/scout/webgl"
)

// attachments is both a snapshot of the (reusable) WebGL target and the
// key for continuing an open Metal render pass.
type attachments struct {
	color          [8]image
	depth, stencil image
	w, h, samples  int
}

func target(t *webgl.Target) attachments {
	a := attachments{w: t.W, h: t.H, samples: 1, depth: surface(t.Depth, false), stencil: surface(t.Stencil, true)}
	for i, s := range t.Colors[:min(len(t.Colors), len(a.color))] {
		a.color[i] = surface(s, false)
	}
	for _, v := range a.images() {
		if v.p != nil {
			a.samples = v.p.t.desc.Samples
			break
		}
	}
	return a
}

func (a attachments) images() [10]image {
	var list [10]image
	copy(list[:], a.color[:])
	list[8], list[9] = a.depth, a.stencil
	return list
}

func single(i image) attachments {
	w, h := i.p.t.size(i.level)
	a := attachments{w: w, h: h, samples: i.p.t.desc.Samples}
	switch {
	case i.p == &i.p.t.stencil:
		a.stencil = i
	case i.p.t.desc.Format.Info().Depth:
		a.depth = i
	default:
		a.color[0] = i
	}
	return a
}

func (d *driver) initialize(i image) {
	// pass defaults to a zero load action on an image's first use.
	d.pass(single(i), nil, nil)
	d.batch()
}

const (
	load         = 1
	clearLoad    = 2
	store        = 1
	storeResolve = 3
)

func (i image) bind(a object) {
	slice, z := i.slice()
	a.send("setTexture:", i.p.id)
	a.send("setLevel:", object(i.level))
	a.send("setSlice:", slice)
	a.send("setDepthPlane:", z)
	a.send("setStoreAction:", store)
}

func (a object) color(i int) object {
	return a.send("colorAttachments").send("objectAtIndexedSubscript:", object(i))
}

func (i image) clearColor(a object, bits [4]uint32) {
	var rgba [4]uint64
	class := i.p.t.desc.Format.Info().Class
	for k, v := range bits {
		x := float64(math.Float32frombits(v))
		switch class {
		case webgl.ClassInt:
			x = float64(int32(v))
		case webgl.ClassUint:
			x = float64(v)
		}
		rgba[k] = math.Float64bits(x)
	}
	a.fp("setClearColor:", rgba)
}

// pass folds unmasked full-surface clears into attachment load actions.
// The first load of every other image is an implicit zero clear.
func (d *driver) pass(t attachments, c *webgl.Clear, q *webgl.Counter) object {
	if d.render != 0 && d.target == t && c == nil && q == nil {
		d.work++
		return d.render
	}
	// The renderable area of a WebGL 2 framebuffer is the intersection
	// of its attachments. A load action only clears that area. Initialize
	// a larger image in full before marking any of its pixels as ready.
	for _, i := range t.images() {
		if i.p != nil {
			if w, h := i.p.t.size(i.level); w != t.w || h != t.h {
				i.ensure()
			}
		}
	}
	cmd := d.commands()
	d.end()
	desc := alloc("MTLRenderPassDescriptor")
	defer desc.release()
	desc.send("setRenderTargetWidth:", object(t.w))
	desc.send("setRenderTargetHeight:", object(t.h))
	desc.send("setDefaultRasterSampleCount:", object(t.samples))
	for k, i := range t.images() {
		if i.p == nil {
			continue
		}
		var a object
		zero := !i.mark()
		switch k {
		case 8:
			a = desc.send("depthAttachment")
			if c != nil && c.Depth {
				a.fp("setClearDepth:", [4]uint64{math.Float64bits(float64(c.DepthValue))})
				zero = true
			} else if zero {
				a.fp("setClearDepth:", [4]uint64{})
			}
		case 9:
			a = desc.send("stencilAttachment")
			if c != nil && c.Stencil {
				a.send("setClearStencil:", object(c.StencilValue))
				zero = true
			}
		default:
			a = desc.color(k)
			if c != nil && k < len(c.Color) && c.Color[k] {
				i.clearColor(a, c.Value)
				zero = true
			} else if zero {
				// Metal's default clear color is opaque black.
				a.fp("setClearColor:", [4]uint64{})
			}
		}
		i.bind(a)
		if zero {
			a.send("setLoadAction:", clearLoad)
		} else {
			a.send("setLoadAction:", load)
		}
	}
	if q != nil {
		buf := d.device.buffer(8)
		clear(buf.bytes(8))
		desc.send("setVisibilityResultBuffer:", buf)
		d.queries = append(d.queries, query{q, buf})
	}
	enc := cmd.send("renderCommandEncoderWithDescriptor:", desc).retain()
	if enc == 0 {
		panic("metal: cannot create render encoder")
	}
	if q != nil {
		enc.send("setVisibilityResultMode:offset:", 1, 0)
	}
	d.render, d.target = enc, t
	return enc
}

type formats struct {
	color          [8]object
	depth, stencil object
	samples        int
}

func (t attachments) formats() formats {
	f := formats{samples: t.samples}
	for k, c := range t.color {
		if c.p != nil {
			f.color[k] = c.p.format
		}
	}
	if t.depth.p != nil {
		f.depth = t.depth.p.format
	}
	if t.stencil.p != nil {
		f.stencil = t.stencil.p.format
	}
	return f
}

type pipelineKey struct {
	lines bool
	formats
	blend [8]webgl.BlendState
}

var allChannels = [4]bool{true, true, true, true}

func writeMask(m [4]bool) object {
	return flag(m[0])<<3 | flag(m[1])<<2 | flag(m[2])<<1 | flag(m[3])
}

func (d *driver) pipeline(k pipelineKey, vs, fs object) object {
	desc := alloc("MTLRenderPipelineDescriptor")
	defer desc.release()
	desc.send("setVertexFunction:", vs)
	desc.send("setFragmentFunction:", fs)
	desc.send("setRasterSampleCount:", object(k.samples))
	desc.send("setDepthAttachmentPixelFormat:", k.depth)
	desc.send("setStencilAttachmentPixelFormat:", k.stencil)
	for i, f := range k.color {
		if f == 0 {
			continue
		}
		a, b := desc.color(i), k.blend[i]
		a.send("setPixelFormat:", f)
		a.send("setWriteMask:", writeMask(b.Write))
		if b.Enabled {
			// The WebGL driver enums match MTLBlendFactor and MTLBlendOperation.
			a.send("setBlendingEnabled:", 1)
			a.send("setSourceRGBBlendFactor:", object(b.Src))
			a.send("setDestinationRGBBlendFactor:", object(b.Dst))
			a.send("setSourceAlphaBlendFactor:", object(b.SrcA))
			a.send("setDestinationAlphaBlendFactor:", object(b.DstA))
			a.send("setRgbBlendOperation:", object(b.Op))
			a.send("setAlphaBlendOperation:", object(b.OpA))
		}
	}
	var err object
	id := d.device.send("newRenderPipelineStateWithDescriptor:error:", desc, object(unsafe.Pointer(&err)))
	if id == 0 {
		panic(metalError("render pipeline", err))
	}
	return id
}

type depthStencil struct {
	compare        webgl.Func
	write, stencil bool
	front, back    webgl.StencilState
}

func stencilDesc(s webgl.StencilState) object {
	p := alloc("MTLStencilDescriptor")
	p.send("setStencilCompareFunction:", object(s.Func))
	p.send("setReadMask:", object(s.ReadMask))
	p.send("setWriteMask:", object(s.WriteMask))
	p.send("setStencilFailureOperation:", object(s.Fail))
	p.send("setDepthFailureOperation:", object(s.DepthFail))
	p.send("setDepthStencilPassOperation:", object(s.Pass))
	return p
}

func (d *driver) test(enc object, k depthStencil) {
	if k.stencil {
		enc.send("setStencilFrontReferenceValue:backReferenceValue:", object(k.front.Ref), object(k.back.Ref))
		k.front.Ref, k.back.Ref = 0, 0
	}
	id := d.tests[k]
	if id == 0 {
		desc := alloc("MTLDepthStencilDescriptor")
		defer desc.release()
		desc.send("setDepthCompareFunction:", object(k.compare))
		desc.send("setDepthWriteEnabled:", flag(k.write))
		if k.stencil {
			f, b := stencilDesc(k.front), stencilDesc(k.back)
			desc.send("setFrontFaceStencil:", f)
			desc.send("setBackFaceStencil:", b)
			f.release()
			b.release()
		}
		id = d.device.send("newDepthStencilStateWithDescriptor:", desc)
		if id == 0 {
			panic("metal: cannot create depth-stencil state")
		}
		d.tests.put(d.states, k, id)
	}
	enc.send("setDepthStencilState:", id)
}

// MTLViewport and MTLScissorRect. Row zero is the bottom row throughout
// the driver. The vertex shader reflects Y before Metal's viewport transform.
type viewport struct{ x, y, w, h, near, far float64 }

func (enc object) region(v webgl.Rect, z [2]float32, s webgl.Rect) {
	vp := viewport{float64(v.X), float64(v.Y), float64(v.W), float64(v.H), float64(z[0]), float64(z[1])}
	enc.send("setViewport:", object(unsafe.Pointer(&vp)))
	enc.send("setScissorRect:", object(unsafe.Pointer(&s)))
}

func clip(r webgl.Rect, w, h int) webgl.Rect {
	x, y := max(r.X, 0), max(r.Y, 0)
	return webgl.Rect{X: x, Y: y, W: max(0, min(r.X+r.W, w)-x), H: max(0, min(r.Y+r.H, h)-y)}
}

func (d *driver) Clear(c *webgl.Clear) {
	d.drainDraws()
	defer runtime.KeepAlive(c)
	defer pool().drain()
	t := target(c.Target)
	r := clip(c.Scissor, t.w, t.h)
	if r.W == 0 || r.H == 0 {
		return
	}
	if r.W == t.w && r.H == t.h && (len(c.Color) == 0 || c.Write == allChannels) && (!c.Stencil || c.StencilMask == 255) && t.fullSize() {
		d.pass(t, c, nil)
	} else {
		for i, a := range t.color {
			if a.p != nil && i < len(c.Color) && c.Color[i] && c.Write != [4]bool{} {
				d.clearImage(a, c, r)
			}
		}
		if t.depth.p != nil && c.Depth {
			d.clearImage(t.depth, c, r)
		}
		if t.stencil.p != nil && c.Stencil && c.StencilMask != 0 {
			d.clearImage(t.stencil, c, r)
		}
	}
	d.batch()
}

func (t attachments) fullSize() bool {
	for _, i := range t.images() {
		if i.p != nil {
			if w, h := i.p.t.size(i.level); w != t.w || h != t.h {
				return false
			}
		}
	}
	return true
}
