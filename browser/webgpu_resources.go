package browser

import (
	"weak"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/webgpu"
	"github.com/adrianliechti/scout/webgpu/wgsl"
)

func (k *gpuCall) deviceCall() js.Value {
	d := k.d
	switch k.op {
	case "destroy":
		d.lose("destroyed", "Device was destroyed.")
		return js.Undefined
	case "pushErrorScope":
		filter := toStr(k.Arg(0))
		if filter != "validation" && filter != "internal" && filter != "out-of-memory" {
			k.failType("Invalid GPUErrorFilter '%s'.", filter)
		}
		d.scopes = append(d.scopes, gpuScope{filter: filter, err: js.Null})
		return js.Undefined
	case "popErrorScope":
		n := len(d.scopes) - 1
		if n < 0 {
			k.c.throwDOM("OperationError", "No error scope to pop.")
		}
		err := d.scopes[n].err
		d.scopes = d.scopes[:n]
		return err
	}
	desc := k.dict(k.Arg(0))
	label := desc.label()
	switch k.op {
	case "createBuffer":
		size := k.number(desc.required("size"), 0)
		usage := k.uint(desc.required("usage"), 0)
		mapped := desc.flag("mappedAtCreation")
		buf, err := d.core.CreateBuffer(size, usage, mapped)
		if err != nil && mapped {
			throwErr(js.RangeError("Cannot map buffer at creation: %s", err))
		}
		d.report(err)
		o := &gpuObject{name: "GPUBuffer", label: label, device: d, props: map[string]js.Value{"size": js.Int(int64(size)), "usage": js.Int(int64(usage))}}
		if buf != nil {
			b := &gpuBuffer{buffer: buf, state: "unmapped"}
			if mapped {
				b.begin(d, webgpu.MapWrite, 0, size)
				b.state = "mapped"
			}
			o.value = b
		}
		return k.c.gpuWrap(o)
	case "createTexture":
		desc := webgpu.TextureDescriptor{
			Size: k.extent(desc.required("size")), Format: toStr(desc.required("format")), Dimension: desc.str("dimension", "2d"),
			MipLevelCount: desc.uint("mipLevelCount", 1), SampleCount: desc.uint("sampleCount", 1), Usage: k.uint(desc.required("usage"), 0),
			ViewFormats: k.formats(desc.get("viewFormats")),
		}
		return d.texture(desc, label)
	case "createSampler":
		s, err := d.core.CreateSampler(k.sampler(desc))
		k.check(err)
		return d.wrap("GPUSampler", label, s)
	case "createShaderModule":
		code := toStr(desc.required("code"))
		module, err := wgsl.CompileWithFeatures(code, d.features)
		var messages []js.Value
		if err != nil {
			diag := &wgsl.Error{Message: err.Error()}
			if e, ok := err.(*wgsl.Error); ok {
				diag = e
			}
			messages = append(messages, k.c.gpuRecord("GPUCompilationMessage", map[string]js.Value{
				"message": js.Str(diag.Message), "type": js.Str("error"), "lineNum": js.Int(int64(diag.Line)), "linePos": js.Int(int64(diag.Column)),
				"offset": js.Int(int64(diag.Offset)), "length": js.Int(int64(diag.Length)),
			}))
			d.report(err)
		}
		info := k.c.gpuRecord("GPUCompilationInfo", map[string]js.Value{"messages": k.c.frozenArray(messages)})
		return k.c.gpuWrap(&gpuObject{name: "GPUShaderModule", label: label, device: d, value: module, props: map[string]js.Value{"compilation": info}})
	case "createBindGroupLayout", "createPipelineLayout", "createBindGroup":
		return k.createBindings(desc, label)
	case "createComputePipeline", "createComputePipelineAsync", "createRenderPipeline", "createRenderPipelineAsync":
		return k.createPipeline(desc, label)
	case "createCommandEncoder":
		return d.wrap("GPUCommandEncoder", label, d.core.CreateCommandEncoder())
	case "createRenderBundleEncoder":
		layout := webgpu.RenderLayout{Colors: k.formats(desc.required("colorFormats")), DepthStencil: desc.str("depthStencilFormat", ""), Samples: desc.uint("sampleCount", 1)}
		return d.wrap("GPURenderBundleEncoder", label, d.core.CreateRenderBundleEncoder(layout, desc.flag("depthReadOnly"), desc.flag("stencilReadOnly")))
	case "createQuerySet":
		kind, count := toStr(desc.required("type")), k.uint(desc.required("count"), 0)
		q, err := d.core.CreateQuerySet(kind, count)
		k.check(err)
		return k.c.gpuWrap(&gpuObject{name: "GPUQuerySet", device: d, label: label, value: q, props: map[string]js.Value{"type": js.Str(kind), "count": js.Int(int64(count))}})
	case "importExternalTexture":
		k.c.throwDOM("NotSupportedError", "External video textures are unavailable.")
	}
	return js.Undefined
}

type gpuBuffer struct {
	buffer           *webgpu.Buffer
	state            string
	mode, start, end int
	pending          *js.Object
	reject           func(js.Value)
	ranges           []gpuRange
}
type gpuRange struct {
	start, end int
	buffer     *js.Object
}

func (b *gpuBuffer) begin(d *gpuDevice, mode, offset, size int) {
	b.mode, b.start, b.end = mode, offset, offset+size
	if d.mapped == nil {
		d.mapped = map[weak.Pointer[gpuBuffer]]bool{}
	}
	// Device loss detaches outstanding ranges. Reclaim discarded buffers
	// even when the script abandoned them without calling unmap().
	if len(d.mapped) >= 64 && len(d.mapped)%64 == 0 {
		for ref := range d.mapped {
			if ref.Value() == nil {
				delete(d.mapped, ref)
			}
		}
	}
	d.mapped[weak.Make(b)] = true
}
func (b *gpuBuffer) unmap(d *gpuDevice, write bool) {
	if b.pending != nil {
		b.reject(d.c.gpuError("abort", "Buffer was unmapped before mapping completed."))
		b.pending, b.reject = nil, nil
	}
	for _, r := range b.ranges {
		if write && b.mode == webgpu.MapWrite {
			if data, ok := r.buffer.Bytes(); ok {
				b.buffer.WriteMapped(r.start, data)
			}
		}
		_ = r.buffer.Detach()
	}
	b.ranges = nil
	b.state = "unmapped"
	delete(d.mapped, weak.Make(b))
	b.buffer.Unmap()
}

func (k *gpuCall) bufferCall(b *gpuBuffer) js.Value {
	d := k.d
	switch k.op {
	case "destroy":
		b.unmap(d, false)
		b.buffer.Destroy()
	case "unmap":
		b.unmap(d, true)
	case "mapAsync":
		mode, offset := k.uint(k.Arg(0), 0), k.number(k.Arg(1), 0)
		size := k.number(k.Arg(2), b.buffer.Size-offset)
		if err := b.buffer.Map(mode, offset, size); err != nil {
			d.report(err)
			k.c.throwDOM("OperationError", err.Error())
		}
		promise, resolve, reject := k.c.realm().NewPromise()
		b.begin(d, mode, offset, size)
		b.state, b.pending, b.reject = "pending", promise, reject
		k.c.queueTask(0, func() {
			if b.pending != promise {
				return
			}
			d.core.Finish()
			b.state, b.pending, b.reject = "mapped", nil, nil
			resolve(js.Undefined)
		})
		return promise.Value()
	case "getMappedRange":
		offset := k.number(k.Arg(0), 0)
		size := k.number(k.Arg(1), b.buffer.Size-offset)
		if b.state != "mapped" || offset%8 != 0 || size < 0 || size%4 != 0 || offset < b.start || offset > b.end-size {
			k.c.throwDOM("OperationError", "Requested range is outside the current buffer mapping or unaligned.")
		}
		for _, r := range b.ranges {
			if offset < r.end && offset+size > r.start {
				k.c.throwDOM("OperationError", "Requested range overlaps an existing mapped range.")
			}
		}
		ab := k.c.realm().NewArrayBuffer(b.buffer.ReadMapped(offset, size))
		ab.PreventTransfer(b)
		b.ranges = append(b.ranges, gpuRange{offset, offset + size, ab})
		return ab.Value()
	}
	return js.Undefined
}

func (k *gpuCall) buffer(v js.Value) *webgpu.Buffer {
	return gpuArg[*gpuBuffer](k, v, "GPUBuffer").buffer
}
func (k *gpuCall) rangeOf(v, offset, size js.Value) webgpu.BufferBinding {
	b := k.buffer(v)
	at := k.number(offset, 0)
	return webgpu.BufferBinding{Buffer: b, Offset: at, Size: k.number(size, b.Size-at)}
}

func (k *gpuCall) formats(v js.Value) []string {
	var out []string
	for _, v := range k.list(v) {
		s := ""
		if !isNullish(v) {
			s = toStr(v)
		}
		out = append(out, s)
	}
	return out
}

func (k *gpuCall) coords(v js.Value, extent bool) [3]int {
	o := v.Object()
	var out [3]int
	if extent {
		out = [3]int{0, 1, 1}
	}
	if o == nil {
		if extent {
			k.failType("Expected a GPUExtent3D.")
		}
		return out
	}
	if o.IsArray() || o.IsTypedArray() {
		items := k.list(v)
		if len(items) > 3 || extent && len(items) == 0 {
			k.failType("Invalid number of coordinates.")
		}
		for i, x := range items {
			out[i] = k.uint(x, out[i])
		}
	} else {
		a := k.dict(v)
		if extent {
			out = [3]int{k.uint(a.required("width"), 0), a.uint("height", 1), a.uint("depthOrArrayLayers", 1)}
		} else {
			out = [3]int{a.uint("x", 0), a.uint("y", 0), a.uint("z", 0)}
		}
	}
	return out
}
func (k *gpuCall) extent(v js.Value) webgpu.Extent {
	n := k.coords(v, true)
	return webgpu.Extent{Width: n[0], Height: n[1], Depth: n[2]}
}
func (k *gpuCall) origin(v js.Value) webgpu.Origin {
	n := k.coords(v, false)
	return webgpu.Origin{X: n[0], Y: n[1], Z: n[2]}
}

func (d *gpuDevice) texture(desc webgpu.TextureDescriptor, label string) js.Value {
	t, err := d.core.CreateTexture(desc)
	d.report(err)
	props := map[string]js.Value{
		"width": js.Int(int64(desc.Size.Width)), "height": js.Int(int64(desc.Size.Height)), "depthOrArrayLayers": js.Int(int64(desc.Size.Depth)),
		"mipLevelCount": js.Int(int64(desc.MipLevelCount)), "sampleCount": js.Int(int64(desc.SampleCount)),
		"dimension": js.Str(desc.Dimension), "format": js.Str(desc.Format), "usage": js.Int(int64(desc.Usage)),
		"textureBindingViewDimension": js.Undefined,
	}
	o := &gpuObject{name: "GPUTexture", label: label, device: d, props: props}
	if err == nil {
		o.value = t
	}
	return d.c.gpuWrap(o)
}
func (k *gpuCall) textureCall(t *webgpu.Texture) js.Value {
	if k.op == "destroy" {
		t.Destroy()
		return js.Undefined
	}
	desc := k.dict(k.Arg(0))
	label := desc.label()
	levels, layers := desc.uint("mipLevelCount", -1), desc.uint("arrayLayerCount", -1)
	if levels == 0 || layers == 0 {
		k.invalid("texture view cannot be empty")
	}
	view, err := t.CreateView(webgpu.ViewDescriptor{
		Format: desc.str("format", ""), Dimension: desc.str("dimension", ""), Aspect: desc.str("aspect", "all"),
		BaseMipLevel: desc.uint("baseMipLevel", 0), MipLevelCount: max(levels, 0), BaseArrayLayer: desc.uint("baseArrayLayer", 0),
		ArrayLayerCount: max(layers, 0), Usage: desc.uint("usage", 0),
	})
	k.check(err)
	return k.d.wrap("GPUTextureView", label, view)
}

func (k *gpuCall) view(v js.Value) *webgpu.TextureView {
	if o, ok := js.HostOf[*gpuObject](v, gpuClass); ok && o.name == "GPUTexture" {
		t := gpuArg[*webgpu.Texture](k, v, "GPUTexture")
		view, err := t.CreateView(webgpu.ViewDescriptor{})
		k.check(err)
		return view
	}
	return gpuArg[*webgpu.TextureView](k, v, "GPUTextureView")
}

func gpuEnum[T any](k *gpuCall, values map[string]T, name string) T {
	value, ok := values[name]
	if !ok {
		k.failType("Invalid enum value '%s'.", name)
	}
	return value
}

var gpuCompare = map[string]gpu.Func{"never": gpu.Never, "less": gpu.Less, "equal": gpu.Equal, "less-equal": gpu.LessEqual, "greater": gpu.Greater, "not-equal": gpu.NotEqual, "greater-equal": gpu.GreaterEqual, "always": gpu.Always}

func (k *gpuCall) sampler(desc gpuDict) gpu.SamplerState {
	wrap := func(key string) gpu.Wrap {
		return gpuEnum(k, map[string]gpu.Wrap{"clamp-to-edge": gpu.ClampToEdge, "repeat": gpu.Repeat, "mirror-repeat": gpu.MirroredRepeat}, desc.str(key, "clamp-to-edge"))
	}
	filter := func(key string) gpu.Filter {
		return gpuEnum(k, map[string]gpu.Filter{"nearest": gpu.Nearest, "linear": gpu.Linear}, desc.str(key, "nearest"))
	}
	s := gpu.SamplerState{WrapS: wrap("addressModeU"), WrapT: wrap("addressModeV"), WrapR: wrap("addressModeW"), Mag: filter("magFilter"), Min: filter("minFilter"),
		Mip: gpu.NearestMip, MinLod: float32(desc.float("lodMinClamp", 0)), MaxLod: float32(desc.float("lodMaxClamp", 32)), Anisotropy: float32(desc.uint("maxAnisotropy", 1))}
	if filter("mipmapFilter") == gpu.Linear {
		s.Mip = gpu.LinearMip
	}
	if v := desc.get("compare"); !v.IsUndefined() {
		s.Compare, s.CompareFunc = true, gpuEnum(k, gpuCompare, toStr(v))
	}
	return s
}

func (k *gpuCall) color(v js.Value) (out [4]float64) {
	if v.IsUndefined() {
		return out
	}
	if o := v.Object(); o != nil && (o.IsArray() || o.IsTypedArray()) {
		items := k.list(v)
		if len(items) != 4 {
			k.failType("Expected four color components.")
		}
		for i, x := range items {
			out[i] = k.float(x, 0)
		}
	} else {
		a := k.dict(v)
		for i, key := range []string{"r", "g", "b", "a"} {
			out[i] = k.float(a.required(key), 0)
		}
	}
	return out
}
