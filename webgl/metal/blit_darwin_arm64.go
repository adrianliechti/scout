//go:build !ios

package metal

import (
	"fmt"
	"runtime"
	"unsafe"

	"github.com/adrianliechti/scout/webgl"
)

// Clears with a scissor or write mask and blits requiring conversion use a
// small fullscreen render pipeline. All coordinates are in WebGL row order.
type helperKey struct {
	formats
	write  [4]bool
	class  webgl.FormatClass
	source object // texture kind, zero for clear
	linear bool
}

const fullscreen = `#include <metal_stdlib>
using namespace metal;
vertex float4 cover(uint i [[vertex_id]], constant float& z [[buffer(0)]]) {
    return float4(i == 1 ? 3.0f : -1.0f, i == 2 ? 3.0f : -1.0f, z, 1.0f);
}
`

func (k helperKey) shader() string {
	component := [...]string{"float", "int", "uint"}[k.class]
	result := component + "4"
	if k.source == 0 {
		if k.depth != 0 || k.stencil != 0 {
			return fullscreen + "fragment void fill() {}"
		}
		return fullscreen + "fragment " + result + " fill(constant uint4& v [[buffer(0)]]) { return as_type<" + result + ">(v); }"
	}
	attr := "color(0)"
	dim := map[object]string{tex2D: "2d", texCube: "cube", texArray: "2d_array", tex3D: "3d", texMS: "2d_ms"}[k.source]
	coord := "uint2(c)"
	if k.source == texArray || k.source == texCube {
		coord += ", p.layer"
	}
	if k.source == tex3D {
		coord = "uint3(uint2(c), p.layer)"
	}
	ty := "texture" + dim
	suffix := ""
	if k.depth != 0 {
		ty, result, attr = "depth"+dim, "float", "depth(any)"
	}
	if k.stencil != 0 {
		component, result, attr, suffix = "uint", "uint", "stencil", ".r"
	}
	texture := ty + "<" + component + ", access::read>"
	operation := "return src.read(" + coord + ", p.level)" + suffix + ";"
	if k.source == texMS {
		if k.depth != 0 || k.stencil != 0 {
			operation = "return src.read(uint2(c), 0)" + suffix + ";"
		} else {
			operation = `float4 sum(0.0f);
            for(uint i=0; i<src.get_num_samples(); ++i) sum+=src.read(uint2(c),i);
            return sum / float(src.get_num_samples());`
		}
	} else if k.linear {
		// Filter within the selected face/slice. Reading adjacent texels by
		// hand also works on float formats without sampler filtering.
		texel := func(dx, dy string) string {
			pos := "uint2(clamp(a+int2(" + dx + "," + dy + "),int2(0),int2(p.size)-1))"
			rest := ""
			if k.source == texArray || k.source == texCube {
				rest = ", p.layer"
			}
			if k.source == tex3D {
				pos = "uint3(" + pos + ", p.layer)"
			}
			return "src.read(" + pos + rest + ", p.level)"
		}
		return fullscreen + blitShader(result, attr, texture, fmt.Sprintf(`int2 a=int2(floor(c-0.5f));
        float2 f=fract(c-0.5f);
        return mix(mix(%s,%s,f.x),mix(%s,%s,f.x),f.y);`, texel("0", "0"), texel("1", "0"), texel("0", "1"), texel("1", "1")))
	}
	return fullscreen + blitShader(result, attr, texture, operation)
}

func blitShader(result, attr, texture, operation string) string {
	return fmt.Sprintf(`
struct Blit { float2 src, dst, scale, size; uint level, layer; };
struct Result { %s value [[%s]]; };
fragment Result fill(float4 pos [[position]], %s src [[texture(0)]], constant Blit& p [[buffer(0)]]) {
    float2 c = (pos.xy - p.dst) * p.scale + p.src;
    if (any(c < 0.0f) || any(c >= p.size)) discard_fragment();
    auto read = [&]() -> %s { %s };
    return {read()};
}
`, result, attr, texture, result, operation)
}

func (d *driver) helper(k helperKey) object {
	if p := d.helpers[k]; p != 0 {
		return p
	}
	lib, err := d.device.library(k.shader())
	if err != nil {
		panic(err)
	}
	defer lib.release()
	vs := lib.send("newFunctionWithName:", nsString("cover"))
	fs := lib.send("newFunctionWithName:", nsString("fill"))
	defer vs.release()
	defer fs.release()
	key := pipelineKey{formats: k.formats}
	key.blend[0].Write = k.write
	return d.helpers.put(d.states, k, d.pipeline(key, vs, fs))
}

func (d *driver) cover(i image, k helperKey, scissor webgl.Rect, z float32, ref, mask uint8) object {
	t := single(i)
	k.formats = t.formats()
	k.class = i.p.t.desc.Format.Info().Class
	enc := d.pass(t, nil, nil)
	enc.send("setRenderPipelineState:", d.helper(k))
	enc.send("setVertexBytes:length:atIndex:", object(unsafe.Pointer(&z)), 4, 0)
	enc.region(webgl.Rect{W: t.w, H: t.h}, [2]float32{0, 1}, scissor)
	enc.send("setCullMode:", 0)
	enc.floats("setDepthBias:slopeScale:clamp:", 0, 0, 0)
	state := depthStencil{compare: webgl.Always, write: t.depth.p != nil, stencil: t.stencil.p != nil}
	if state.stencil {
		state.front = webgl.StencilState{Func: webgl.Always, Pass: webgl.Replace, WriteMask: mask, Ref: ref}
		state.back = state.front
	}
	d.test(enc, state)
	return enc
}

func (d *driver) clearImage(i image, c *webgl.Clear, r webgl.Rect) {
	enc := d.cover(i, helperKey{write: c.Write}, r, c.DepthValue, c.StencilValue, c.StencilMask)
	value := c.Value
	enc.send("setFragmentBytes:length:atIndex:", object(unsafe.Pointer(&value)), 16, 0)
	enc.send("drawPrimitives:vertexStart:vertexCount:", 3, 0, 3)
}

// resolve stores the samples as well as the result. A page may continue to
// draw into or read from the multisample framebuffer after a resolve.
func (d *driver) resolve(src, dst image) {
	src.ensure()
	dst.mark()
	d.end()
	desc := alloc("MTLRenderPassDescriptor")
	defer desc.release()
	a := desc.color(0)
	src.bind(a)
	slice, z := dst.slice()
	a.send("setLoadAction:", load)
	a.send("setStoreAction:", storeResolve)
	a.send("setResolveTexture:", dst.p.id)
	a.send("setResolveLevel:", object(dst.level))
	a.send("setResolveSlice:", slice)
	a.send("setResolveDepthPlane:", z)
	enc := d.commands().send("renderCommandEncoderWithDescriptor:", desc)
	enc.send("endEncoding")
}

func (d *driver) resolved(src webgl.Surface) webgl.Surface {
	desc := src.Texture.(*texture).desc
	desc.Samples = 1
	t, err := d.newTexture(desc)
	if err != nil {
		panic(err)
	}
	dst := webgl.Surface{Texture: t}
	r := webgl.Rect{W: desc.W, H: desc.H}
	for _, s := range []bool{false, true} {
		d.blitImage(surface(src, s), surface(dst, s), blitRegion{r, r, r, desc.W, desc.H}, false)
	}
	return dst
}

func (d *driver) Blit(b *webgl.Blit) {
	d.drainDraws()
	defer runtime.KeepAlive(b)
	defer pool().drain()
	a, t := target(b.From), target(b.To)
	src, dst := b.Src, b.Dst
	if dst.W < 0 {
		dst.X += dst.W
		dst.W = -dst.W
		src.X += src.W
		src.W = -src.W
	}
	if dst.H < 0 {
		dst.Y += dst.H
		dst.H = -dst.H
		src.Y += src.H
		src.H = -src.H
	}
	s := clip(b.Scissor, t.w, t.h)
	x, y := max(dst.X, s.X), max(dst.Y, s.Y)
	r := webgl.Rect{X: x, Y: y, W: min(dst.X+dst.W, s.X+s.W) - x, H: min(dst.Y+dst.H, s.Y+s.H) - y}
	if r.W <= 0 || r.H <= 0 || src.W == 0 || src.H == 0 {
		return
	}
	area := blitRegion{src, dst, r, a.w, a.h}
	if b.Color {
		for _, i := range t.color {
			d.blitImage(a.color[0], i, area, b.Linear)
		}
	}
	if b.Depth {
		d.blitImage(a.depth, t.depth, area, false)
	}
	if b.Stencil {
		d.blitImage(a.stencil, t.stencil, area, false)
	}
	d.batch()
}

type blitParams struct {
	src, dst, scale, size [2]float32
	level, layer          uint32
}

type blitRegion struct {
	src, dst, scissor webgl.Rect
	w, h              int // source framebuffer, possibly smaller than its attachments
}

func (d *driver) blitImage(a, b image, area blitRegion, linear bool) {
	if a.p == nil || b.p == nil {
		return
	}
	src, dst, r := area.src, area.dst, area.scissor
	aw, ah := a.p.t.size(a.level)
	bw, bh := b.p.t.size(b.level)
	w, h := min(area.w, aw), min(area.h, ah)
	if src.W == dst.W && src.H == dst.H && a.p.format == b.p.format {
		dx, dy := src.X-dst.X, src.Y-dst.Y
		from := clip(webgl.Rect{X: r.X + dx, Y: r.Y + dy, W: r.W, H: r.H}, w, h)
		if from.W == 0 || from.H == 0 {
			return
		}
		if a.p.t.desc.Samples == b.p.t.desc.Samples && a.p.id != b.p.id {
			d.copy(b, from.X-dx, from.Y-dy, a, from)
			return
		}
		if a.p.t.kind == texMS && !a.p.t.desc.Format.Info().Depth && a.p != &a.p.t.stencil &&
			aw == bw && ah == bh && dx == 0 && dy == 0 && from.W == aw && from.H == ah {
			d.resolve(a, b)
			return
		}
	}
	a.ensure()
	// Metal cannot read and render to the same subresource. Snapshot the
	// source first, including for different framebuffers sharing storage.
	if a.p.id == b.p.id {
		t, err := d.newTexture(webgl.TextureDesc{W: w, H: h, Format: a.p.t.desc.Format, Swizzle: webgl.NoSwizzle})
		if err != nil {
			panic(err)
		}
		defer t.Free()
		tmp := surface(webgl.Surface{Texture: t}, a.p == &a.p.t.stencil)
		d.copy(tmp, 0, 0, a, webgl.Rect{W: w, H: h})
		a = tmp
	}
	enc := d.cover(b, helperKey{write: allChannels, source: a.p.t.kind, linear: linear}, r, 0, 0, 255)
	p := blitParams{
		src:   [2]float32{float32(src.X), float32(src.Y)},
		dst:   [2]float32{float32(dst.X), float32(dst.Y)},
		scale: [2]float32{float32(src.W) / float32(dst.W), float32(src.H) / float32(dst.H)},
		size:  [2]float32{float32(w), float32(h)},
		level: uint32(a.level), layer: uint32(a.layer),
	}
	enc.send("setFragmentTexture:atIndex:", a.p.id, 0)
	enc.send("setFragmentBytes:length:atIndex:", object(unsafe.Pointer(&p)), object(unsafe.Sizeof(p)), 0)
	enc.send("drawPrimitives:vertexStart:vertexCount:", 3, 0, 3)
}
