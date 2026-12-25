package browser

import (
	"math"
	"strings"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/webgpu"
	"github.com/adrianliechti/scout/webgpu/wgsl"
)

func (k *gpuCall) createBindings(desc gpuDict, label string) js.Value {
	d := k.d
	switch k.op {
	case "createPipelineLayout":
		var groups []*webgpu.BindGroupLayout
		for _, item := range k.list(desc.required("bindGroupLayouts")) {
			var g *webgpu.BindGroupLayout
			if !item.IsNull() {
				g = gpuArg[*webgpu.BindGroupLayout](k, item, "GPUBindGroupLayout")
			}
			groups = append(groups, g)
		}
		layout, err := d.core.CreatePipelineLayout(groups)
		k.check(err)
		return d.wrap("GPUPipelineLayout", label, layout)
	case "createBindGroupLayout":
		var entries []webgpu.BindingLayout
		for _, item := range k.list(desc.required("entries")) {
			a := k.dict(item)
			visibility := k.uint(a.required("visibility"), 0)
			if visibility > 7 {
				k.invalid("invalid visibility flags")
			}
			b := webgpu.BindingLayout{Binding: k.uint(a.required("binding"), 0), Visibility: wgsl.Stage(visibility)}
			for _, key := range []string{"buffer", "sampler", "texture", "storageTexture", "externalTexture"} {
				v := a.get(key)
				if v.IsUndefined() {
					continue
				}
				if b.Kind != "" {
					k.invalid("layout entry has multiple resource types")
				}
				o := k.dict(v)
				switch key {
				case "buffer":
					b.Kind = o.str("type", "uniform")
					if b.Kind != "uniform" && b.Kind != "storage" && b.Kind != "read-only-storage" {
						k.failType("Invalid GPUBufferBindingType.")
					}
					b.Dynamic, b.MinSize = o.flag("hasDynamicOffset"), o.size("minBindingSize", 0)
				case "texture":
					b.Kind, b.Dimension, b.SampleType = key, o.str("viewDimension", "2d"), o.str("sampleType", "float")
					b.Multisampled = o.flag("multisampled")
				case "storageTexture":
					b.Kind, b.Dimension, b.Format = key, o.str("viewDimension", "2d"), toStr(o.required("format"))
					b.Access = gpuEnum(k, map[string]string{"write-only": "write", "read-only": "read", "read-write": "read_write"}, o.str("access", "write-only"))
				case "sampler":
					b.Kind = gpuEnum(k, map[string]string{"filtering": "sampler", "non-filtering": "non-filtering", "comparison": "comparison"}, o.str("type", "filtering"))
				default:
					k.invalid("external texture binding unavailable")
				}
			}
			entries = append(entries, b)
		}
		l, err := d.core.CreateBindGroupLayout(entries)
		k.check(err)
		return d.wrap("GPUBindGroupLayout", label, l)
	}
	layout := gpuArg[*webgpu.BindGroupLayout](k, desc.required("layout"), "GPUBindGroupLayout")
	var entries []webgpu.Binding
	for _, v := range k.list(desc.required("entries")) {
		a := k.dict(v)
		b := webgpu.Binding{Binding: k.uint(a.required("binding"), 0)}
		item := a.required("resource")
		if o, ok := js.HostOf[*gpuObject](item, gpuClass); ok {
			switch o.name {
			case "GPUBuffer":
				b.BufferBinding = k.rangeOf(item, js.Undefined, js.Undefined)
			case "GPUTexture", "GPUTextureView":
				b.View = k.view(item)
			case "GPUSampler":
				b.Sampler = gpuArg[*webgpu.Sampler](k, item, "GPUSampler")
			default:
				k.failType("Invalid GPUBindingResource.")
			}
		} else {
			r := k.dict(item)
			b.BufferBinding = k.rangeOf(r.required("buffer"), r.get("offset"), r.get("size"))
		}
		entries = append(entries, b)
	}
	group, err := d.core.CreateBindGroup(layout, entries)
	k.check(err)
	return d.wrap("GPUBindGroup", label, group)
}

func (k *gpuCall) stage(v js.Value, stage wgsl.Stage) *wgsl.Entry {
	a := k.dict(v)
	m := gpuArg[*wgsl.Module](k, a.required("module"), "GPUShaderModule")
	if m == nil {
		k.invalid("shader module did not compile")
	}
	var constants map[string]float64
	if o := a.get("constants").Object(); o != nil {
		constants = map[string]float64{}
		for _, key := range keysOf(o) {
			constants[key] = k.float(jsGet(o, key), 0)
		}
	}
	e, err := m.Entry(stage, a.str("entryPoint", ""), constants)
	k.check(err)
	return e
}

var gpuTopology = map[string]gpu.Primitive{"point-list": gpu.Points, "line-list": gpu.Lines, "line-strip": gpu.LineStrip, "triangle-list": gpu.Triangles, "triangle-strip": gpu.TriangleStrip}
var gpuFaces = map[string]gpu.Cull{"none": gpu.CullNone, "front": gpu.CullFront, "back": gpu.CullBack}
var gpuFactors = map[string]gpu.Factor{
	"zero": gpu.FactorZero, "one": gpu.FactorOne, "src": gpu.SrcColor, "one-minus-src": gpu.OneMinusSrcColor,
	"src-alpha": gpu.SrcAlpha, "one-minus-src-alpha": gpu.OneMinusSrcAlpha, "dst": gpu.DstColor, "one-minus-dst": gpu.OneMinusDstColor,
	"dst-alpha": gpu.DstAlpha, "one-minus-dst-alpha": gpu.OneMinusDstAlpha, "src-alpha-saturated": gpu.SrcAlphaSaturate,
	"constant": gpu.ConstColor, "one-minus-constant": gpu.OneMinusConstColor,
}
var gpuBlendOps = map[string]gpu.BlendOp{"add": gpu.BlendAdd, "subtract": gpu.BlendSubtract, "reverse-subtract": gpu.BlendReverseSubtract, "min": gpu.BlendMin, "max": gpu.BlendMax}
var gpuStencilOps = map[string]gpu.StencilOp{"keep": gpu.Keep, "zero": gpu.Zero, "replace": gpu.Replace, "invert": gpu.Invert, "increment-clamp": gpu.Incr, "decrement-clamp": gpu.Decr, "increment-wrap": gpu.IncrWrap, "decrement-wrap": gpu.DecrWrap}

func (k *gpuCall) blend(v js.Value) gpu.BlendState {
	a := k.dict(v)
	mask := a.uint("writeMask", 15)
	if mask > 15 {
		k.invalid("invalid color write mask")
	}
	var b gpu.BlendState
	for i := range b.Write {
		b.Write[i] = mask&(1<<i) != 0
	}
	if blend := a.get("blend"); !blend.IsUndefined() {
		settings := k.dict(blend)
		parse := func(key string) (gpu.BlendOp, gpu.Factor, gpu.Factor) {
			c := k.dict(settings.required(key))
			op := gpuEnum(k, gpuBlendOps, c.str("operation", "add"))
			src, dst := gpuEnum(k, gpuFactors, c.str("srcFactor", "one")), gpuEnum(k, gpuFactors, c.str("dstFactor", "zero"))
			if (op == gpu.BlendMin || op == gpu.BlendMax) && (src != gpu.FactorOne || dst != gpu.FactorOne) {
				k.invalid("min and max blending require factors of one")
			}
			return op, src, dst
		}
		b.Enabled = true
		b.Op, b.Src, b.Dst = parse("color")
		b.OpA, b.SrcA, b.DstA = parse("alpha")
	}
	return b
}

func (k *gpuCall) stencil(a gpuDict, key string) gpu.StencilState {
	b := k.dict(a.get(key))
	state := gpu.StencilState{Func: gpuEnum(k, gpuCompare, b.str("compare", "always")), ReadMask: uint8(a.uint("stencilReadMask", 255)), WriteMask: uint8(a.uint("stencilWriteMask", 255)),
		Fail: gpuEnum(k, gpuStencilOps, b.str("failOp", "keep")), DepthFail: gpuEnum(k, gpuStencilOps, b.str("depthFailOp", "keep")), Pass: gpuEnum(k, gpuStencilOps, b.str("passOp", "keep"))}
	if state.Fail == gpu.Keep && state.DepthFail == gpu.Keep && state.Pass == gpu.Keep {
		state.WriteMask = 0
	}
	return state
}

func (k *gpuCall) createPipeline(a gpuDict, label string) js.Value {
	var layout *webgpu.PipelineLayout
	v := a.required("layout")
	if v.IsString() {
		if toStr(v) != "auto" {
			k.failType("Invalid GPUAutoLayoutMode.")
		}
	} else {
		layout = gpuArg[*webgpu.PipelineLayout](k, v, "GPUPipelineLayout")
	}
	if strings.HasPrefix(k.op, "createCompute") {
		p, err := k.d.core.CreateComputePipeline(layout, k.stage(a.required("compute"), wgsl.Compute))
		k.check(err)
		return k.d.wrap("GPUComputePipeline", label, p)
	}
	vertex := a.required("vertex")
	desc := webgpu.RenderPipelineDescriptor{Layout: layout, Vertex: k.stage(vertex, wgsl.Vertex), DepthCompare: gpu.Always}
	for _, buf := range k.dict(vertex).list("buffers") {
		var b webgpu.VertexBufferLayout
		if !isNullish(buf) {
			x := k.dict(buf)
			b.Stride = k.number(x.required("arrayStride"), 0)
			b.Instance = gpuEnum(k, map[string]bool{"vertex": false, "instance": true}, x.str("stepMode", "vertex"))
			for _, v := range k.list(x.required("attributes")) {
				o := k.dict(v)
				b.Attributes = append(b.Attributes, webgpu.VertexAttribute{
					Format: toStr(o.required("format")), Location: k.uint(o.required("shaderLocation"), 0), Offset: k.number(o.required("offset"), 0),
				})
			}
		}
		desc.Buffers = append(desc.Buffers, b)
	}
	if fragment := a.get("fragment"); !isNullish(fragment) {
		desc.Fragment = k.stage(fragment, wgsl.Fragment)
		for _, v := range k.list(k.dict(fragment).required("targets")) {
			format := ""
			var blend gpu.BlendState
			if !isNullish(v) {
				format = toStr(k.dict(v).required("format"))
				blend = k.blend(v)
			}
			desc.Colors = append(desc.Colors, format)
			desc.Blend = append(desc.Blend, blend)
		}
	}
	prim := k.dict(a.get("primitive"))
	desc.Topology = gpuEnum(k, gpuTopology, prim.str("topology", "triangle-list"))
	desc.Cull = gpuEnum(k, gpuFaces, prim.str("cullMode", "none"))
	desc.FrontCW = gpuEnum(k, map[string]bool{"ccw": false, "cw": true}, prim.str("frontFace", "ccw"))
	desc.StripIndexFormat = prim.str("stripIndexFormat", "")
	if prim.flag("unclippedDepth") {
		k.invalid("unclippedDepth requires depth-clip-control")
	}
	ms := k.dict(a.get("multisample"))
	desc.Samples = ms.uint("count", 1)
	desc.SampleMask = uint32(ms.uint("mask", math.MaxUint32))
	desc.AlphaToCoverage = ms.flag("alphaToCoverageEnabled")
	if depth := a.get("depthStencil"); !isNullish(depth) {
		s := k.dict(depth)
		desc.DepthStencil = toStr(s.required("format"))
		desc.DepthCompare = gpuEnum(k, gpuCompare, s.str("depthCompare", "always"))
		desc.DepthWrite = s.flag("depthWriteEnabled")
		desc.DepthBias = [2]float32{float32(s.float("depthBiasSlopeScale", 0)), float32(s.float("depthBias", 0))}
		desc.StencilFront, desc.StencilBack = k.stencil(s, "stencilFront"), k.stencil(s, "stencilBack")
	}
	p, err := k.d.core.CreateRenderPipeline(desc)
	k.check(err)
	return k.d.wrap("GPURenderPipeline", label, p)
}
