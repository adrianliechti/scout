package webgpu

import (
	"encoding/binary"
	"slices"
	"testing"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/webgpu/wgsl"
)

// Run a compute shader with a storage output at the last binding. This
// also exercises pass ordering for resources produced earlier in e.
func computeWords(t *testing.T, d *Device, e *Encoder, src string, bindings []Binding, n int) []uint32 {
	t.Helper()
	return computeWithLayout(t, d, e, nil, src, bindings, n)
}

func computeWithLayout(t *testing.T, d *Device, e *Encoder, layout *PipelineLayout, src string, bindings []Binding, n int, features ...string) []uint32 {
	t.Helper()
	m := checked[*wgsl.Module](t)(wgsl.CompileWithFeatures(src, features))
	p := checked[*Pipeline](t)(d.CreateComputePipeline(layout, checked[*wgsl.Entry](t)(m.Entry(wgsl.Compute, "", nil))))
	b := checked[*Buffer](t)(d.CreateBuffer(n*4, Storage|CopySrc, false))
	out := checked[*Buffer](t)(d.CreateBuffer(n*4, CopyDst|MapRead, false))
	l := checked[*BindGroupLayout](t)(p.BindGroupLayout(0))
	bindings = append(bindings, Binding{Binding: len(bindings), BufferBinding: BufferBinding{Buffer: b, Size: b.Size}})
	group := checked[*BindGroup](t)(d.CreateBindGroup(l, bindings))
	pass := e.BeginComputePass(nil)
	pass.SetPipeline(p)
	pass.SetBindGroup(0, group, nil)
	pass.DispatchWorkgroups([3]int{1, 1, 1}, nil, 0)
	pass.End()
	e.CopyBufferToBuffer(b, 0, out, 0, b.Size)
	cmd := checked[*CommandBuffer](t)(e.Finish())
	if err := d.Submit([]*CommandBuffer{cmd}); err != nil {
		t.Fatal(err)
	}
	if err := out.Map(MapRead, 0, out.Size); err != nil {
		t.Fatal(err)
	}
	data := out.ReadMapped(0, out.Size)
	out.Unmap()
	words := make([]uint32, n)
	for i := range words {
		words[i] = binary.LittleEndian.Uint32(data[4*i:])
	}
	return words
}

func checkMultisampledLoad(t *testing.T, d *Device) {
	m := checked[*wgsl.Module](t)(wgsl.Compile(fullscreen + `
@fragment fn fs() -> @location(0) vec4f {return vec4f(1,0,0,1);}`))
	entry := checked[*wgsl.Entry](t)
	pipe := checked[*Pipeline](t)(d.CreateRenderPipeline(RenderPipelineDescriptor{
		Vertex: entry(m.Entry(wgsl.Vertex, "", nil)), Fragment: entry(m.Entry(wgsl.Fragment, "", nil)),
		RenderLayout: RenderLayout{Colors: []string{"rgba8unorm"}, DepthStencil: "depth32float", Samples: 4},
		Topology:     gpu.Triangles, SampleMask: 5, Blend: []gpu.BlendState{{Write: [4]bool{true, true, true, true}}}, DepthCompare: gpu.Always, DepthWrite: true,
	}))
	tex := func(f string) *TextureView {
		image := checked[*Texture](t)(d.CreateTexture(TextureDescriptor{Size: Extent{8, 4, 1}, Dimension: "2d", Format: f, SampleCount: 4, MipLevelCount: 1, Usage: RenderAttachment | TextureBinding}))
		return checked[*TextureView](t)(image.CreateView(ViewDescriptor{}))
	}
	color, depth := tex("rgba8unorm"), tex("depth32float")
	e := d.CreateCommandEncoder()
	pass := e.BeginRenderPass(RenderPassDescriptor{
		Colors:       []ColorAttachment{{View: color, LoadOp: "clear", StoreOp: "store"}},
		DepthStencil: &DepthStencilAttachment{View: depth, DepthLoad: "clear", DepthClear: 1, DepthStore: "store"},
	})
	pass.SetPipeline(pipe)
	pass.Draw(DrawArgs{Count: 3, Instances: 1})
	pass.End()
	got := computeWords(t, d, e, `
@group(0) @binding(0) var color:texture_multisampled_2d<f32>;
@group(0) @binding(1) var depth:texture_depth_multisampled_2d;
@group(0) @binding(2) var<storage,read_write> data:array<u32>;
@compute @workgroup_size(4) fn readSamples(@builtin(local_invocation_index) i:u32) {
  let size=textureDimensions(color);
  let p=vec2i(size)-vec2i(1);
  data[i]=textureNumSamples(depth)*100u+size.x*10u+size.y;
  data[i+4u]=u32(textureLoad(color,p,i).x);
  data[i+8u]=u32(textureLoad(depth,p,i));
}`, []Binding{{View: color}, {Binding: 1, View: depth}}, 12)
	for i := range 4 {
		if got[i] != 484 || got[4+i] != uint32(1-i%2) || got[8+i] != uint32(i%2) {
			t.Fatalf("unexpected color/depth sample %d: %v", i, got)
		}
	}
}

func checkTextureViews(t *testing.T, d *Device) {
	tex := checked[*Texture](t)
	lut := tex(d.CreateTexture(TextureDescriptor{Size: Extent{7, 1, 1}, Dimension: "1d", Format: "r8unorm", SampleCount: 1, MipLevelCount: 1, Usage: TextureCopyDst | TextureBinding}))
	if err := d.WriteTexture(TextureCopy{Texture: lut}, []byte{0, 10, 20, 30, 40, 50, 60}, DataLayout{}, lut.Size); err != nil {
		t.Fatal(err)
	}
	array := tex(d.CreateTexture(TextureDescriptor{Size: Extent{2, 2, 18}, Dimension: "2d", Format: "rgba8unorm", SampleCount: 1, MipLevelCount: 2, Usage: TextureCopyDst | TextureBinding}))
	data := make([]byte, 18*4)
	for i := range 18 {
		data[4*i] = byte(i + 1)
	}
	if err := d.WriteTexture(TextureCopy{Texture: array, Level: 1}, data, DataLayout{BytesPerRow: 4, RowsPerImage: 1}, Extent{1, 1, 18}); err != nil {
		t.Fatal(err)
	}
	view := checked[*TextureView](t)
	sampler := checked[*Sampler](t)(d.CreateSampler(gpu.SamplerState{Anisotropy: 1, MaxLod: 32}))
	got := computeWords(t, d, d.CreateCommandEncoder(), `
@group(0) @binding(0) var lut:texture_1d<f32>;
@group(0) @binding(1) var sky:texture_cube_array<f32>;
@group(0) @binding(2) var s:sampler;
@group(0) @binding(3) var<storage,read_write> data:array<u32>;
fn read(t:texture_1d<f32>, smp:sampler, uv:f32) -> f32 {
  return textureSampleLevel(t, smp, uv, 0.0).r;
}
fn sample(smp:sampler, t:texture_1d<f32>) -> f32 {
  return read(t, smp, 0.5);
}
@compute @workgroup_size(1) fn lookup() {
  data[0]=textureDimensions(lut);
  data[1]=u32(round(textureLoad(lut,5,0).r*255));
  data[2]=u32(round(sample(s,lut)*255));
  data[3]=textureNumLayers(sky);
  data[4]=textureNumLevels(sky);
  data[5]=textureDimensions(sky).x;
  data[6]=u32(round(textureSampleLevel(sky,s,vec3f(1,0,0),0,0.0).r*255));
  data[7]=u32(round(textureSampleLevel(sky,s,vec3f(0,0,-1),1,0.0).r*255));
}`, []Binding{{View: view(lut.CreateView(ViewDescriptor{}))},
		{Binding: 1, View: view(array.CreateView(ViewDescriptor{BaseMipLevel: 1, BaseArrayLayer: 6, Dimension: "cube-array"}))},
		{Binding: 2, Sampler: sampler}}, 8)
	for i, want := range []uint32{7, 50, 30, 2, 1, 1, 7, 18} {
		if got[i] != want {
			t.Errorf("lookup[%d] = %d, want %d (all %v)", i, got[i], want, got)
		}
	}
}
func checkColorEncoding(t *testing.T, d *Device) {
	makeTexture := func(format string, views ...string) *Texture {
		return checked[*Texture](t)(d.CreateTexture(TextureDescriptor{
			Size: Extent{1, 1, 1}, Format: format, Dimension: "2d", SampleCount: 1, MipLevelCount: 1,
			Usage: RenderAttachment | TextureCopySrc | TextureCopyDst | TextureBinding, ViewFormats: views,
		}))
	}
	linear, srgb := "rgba8unorm", "rgba8unorm-srgb"
	a := makeTexture(linear, srgb)
	b := makeTexture(srgb, linear)
	view := checked[*TextureView](t)
	asSRGB := view(a.CreateView(ViewDescriptor{Format: srgb}))
	asLinear := view(b.CreateView(ViewDescriptor{Format: linear}))
	native := view(a.CreateView(ViewDescriptor{}))
	e := d.CreateCommandEncoder()
	attachment := func(v *TextureView) ColorAttachment {
		return ColorAttachment{View: v, LoadOp: "clear", Clear: [4]float64{0.5, 0.25, 0, 1}, StoreOp: "store"}
	}
	e.BeginRenderPass(RenderPassDescriptor{Colors: []ColorAttachment{attachment(asSRGB)}}).End()
	e.CopyTextureToTexture(TextureCopy{Texture: a}, TextureCopy{Texture: b}, a.Size)
	got := computeWords(t, d, e, `
@group(0) @binding(0) var a:texture_2d<f32>;
@group(0) @binding(1) var b:texture_2d<f32>;
@group(0) @binding(2) var c:texture_2d<f32>;
@group(0) @binding(3) var<storage,read_write> result:array<u32>;
fn red(t:texture_2d<f32>) -> u32 {return u32(round(255*textureLoad(t,vec2i(),0).r));}
@compute @workgroup_size(1) fn main(){
  result[0]=red(a); result[1]=red(b); result[2]=red(c);
}`, []Binding{{View: native}, {Binding: 1, View: asSRGB}, {Binding: 2, View: asLinear}}, 3)
	if got[0] != 188 || got[1] < 127 || got[1] > 129 || got[2] != 188 {
		t.Errorf("expected sRGB encoding on store, decoding on load and raw copy, got %v", got)
	}
	e = d.CreateCommandEncoder()
	e.BeginRenderPass(RenderPassDescriptor{Colors: []ColorAttachment{attachment(asLinear)}}).End()
	cmd := checked[*CommandBuffer](t)(e.Finish())
	if err := d.Submit([]*CommandBuffer{cmd}); err != nil {
		t.Fatal(err)
	}
	var raw [4]byte
	d.driver.Read(gpu.Surface{Texture: b.tex}, gpu.Rect{W: 1, H: 1}, raw[:])
	if raw != [4]byte{128, 64, 0, 255} {
		t.Errorf("linear view clear stored %v", raw)
	}
	e = d.CreateCommandEncoder()
	e.BeginRenderPass(RenderPassDescriptor{Colors: []ColorAttachment{attachment(native), attachment(asSRGB)}}).End()
	if _, err := e.Finish(); err == nil {
		t.Error("overlapping attachment views accepted")
	}
}
func checkDepthStencil(t *testing.T, d *Device) {
	desc := TextureDescriptor{Size: Extent{2, 1, 1}, Format: "depth32float-stencil8", Dimension: "2d", SampleCount: 1, MipLevelCount: 1,
		Usage: RenderAttachment | TextureCopySrc | TextureCopyDst | TextureBinding}
	if _, err := d.CreateTexture(desc); err == nil {
		t.Fatal("depth32float-stencil8 without feature")
	}
	d.Depth32FloatStencil8 = true
	defer func() { d.Depth32FloatStencil8 = false }()
	for _, name := range []string{"depth24plus-stencil8", "depth32float-stencil8"} {
		desc.Format = name
		tex := checked[*Texture](t)(d.CreateTexture(desc))
		view := checked[*TextureView](t)
		e := d.CreateCommandEncoder()
		e.BeginRenderPass(RenderPassDescriptor{DepthStencil: &DepthStencilAttachment{
			View: view(tex.CreateView(ViewDescriptor{})), DepthLoad: "clear", DepthClear: 0.75, DepthStore: "store",
			StencilLoad: "clear", StencilClear: 31, StencilStore: "store",
		}}).End()
		submit := func() {
			cmd := checked[*CommandBuffer](t)(e.Finish())
			if err := d.Submit([]*CommandBuffer{cmd}); err != nil {
				t.Fatal(err)
			}
		}
		submit()
		depth := TextureCopy{Texture: tex, Aspect: "depth-only"}
		stencil := TextureCopy{Texture: tex, Aspect: "stencil-only"}
		if err := d.WriteTexture(depth, make([]byte, 8), DataLayout{}, desc.Size); err == nil {
			t.Fatal("invalid depth upload accepted")
		}
		if err := d.WriteTexture(stencil, []byte{8, 19}, DataLayout{}, desc.Size); err != nil {
			t.Fatal(err)
		}
		copyOut := checked[*Buffer](t)(d.CreateBuffer(12, MapRead|CopyDst, false))
		e = d.CreateCommandEncoder()
		e.CopyTextureToBuffer(stencil, copyOut, DataLayout{}, desc.Size)
		if name == "depth32float-stencil8" {
			e.CopyTextureToBuffer(depth, copyOut, DataLayout{Offset: 4}, desc.Size)
		}
		submit()
		if err := copyOut.Map(MapRead, 0, 12); err != nil {
			t.Fatal(err)
		}
		raw := copyOut.ReadMapped(0, 12)
		if raw[0] != 8 || raw[1] != 19 || name == "depth32float-stencil8" && binary.LittleEndian.Uint32(raw[4:]) != 0x3f400000 {
			t.Errorf("%s: copied %x", name, raw)
		}
		copyOut.Unmap()
		got := computeWords(t, d, d.CreateCommandEncoder(), `
@group(0) @binding(0) var depth:texture_depth_2d;
@group(0) @binding(1) var stencil:texture_2d<u32>;
@group(0) @binding(2) var<storage,read_write> data:array<u32>;
@compute @workgroup_size(2) fn main(@builtin(local_invocation_index) i:u32){
  let pos=vec2u(i,0);
  data[i]=u32(round(textureLoad(depth,pos,0)*100))*100+textureLoad(stencil,pos,0).r;
}`, []Binding{{View: view(tex.CreateView(ViewDescriptor{Aspect: "depth-only"}))},
			{Binding: 1, View: view(tex.CreateView(ViewDescriptor{Aspect: "stencil-only"}))}}, 2)
		if got[0] != 7508 || got[1] != 7519 {
			t.Errorf("%s: depth/stencil values %v", name, got)
		}
	}
}

// A projected triangle covers the viewport. Unequal clip-space w makes
// its two interpolations visibly different. Check each sample before any
// MSAA resolve can hide errors in coverage, interpolation or sample ID.
func checkSampleShading(t *testing.T, d *Device) {
	m := checked[*wgsl.Module](t)(wgsl.Compile(`
struct Vertex {
  @builtin(position) pos: vec4f,
  @location(0) @interpolate(linear) affine: f32,
  @location(1) perspective: f32,
  @location(2) @interpolate(linear,sample) atSample: f32,
}
@vertex fn vs(@builtin(vertex_index) i:u32) -> Vertex {
  let points=array(vec4f(-1,-1,0,1),vec4f(6,-2,0,2),vec4f(-1,3,0,1));
  let x=select(0.0,2.0,i==1);
  return Vertex(points[i],x,x,x);
}
struct Out { @location(0) color:vec4f, @builtin(sample_mask) mask:u32 }
@fragment fn fs(v:Vertex,@builtin(sample_index) i:u32,@builtin(sample_mask) m:u32)->Out{
  return Out(vec4f(v.affine,v.perspective,v.atSample,f32(i+1)*0.25),m&5u);
}`))
	entry := checked[*wgsl.Entry](t)
	p := checked[*Pipeline](t)(d.CreateRenderPipeline(RenderPipelineDescriptor{
		Vertex: entry(m.Entry(wgsl.Vertex, "", nil)), Fragment: entry(m.Entry(wgsl.Fragment, "", nil)),
		RenderLayout: RenderLayout{Colors: []string{"rgba8unorm"}, Samples: 4},
		Topology:     gpu.Triangles, SampleMask: 15, Blend: []gpu.BlendState{{Write: [4]bool{true, true, true, true}}},
	}))
	tex := checked[*Texture](t)(d.CreateTexture(TextureDescriptor{Size: Extent{4, 4, 1}, Dimension: "2d", Format: "rgba8unorm", SampleCount: 4, MipLevelCount: 1, Usage: RenderAttachment | TextureBinding}))
	view := checked[*TextureView](t)(tex.CreateView(ViewDescriptor{}))
	e := d.CreateCommandEncoder()
	pass := e.BeginRenderPass(RenderPassDescriptor{Colors: []ColorAttachment{{View: view, LoadOp: "clear", StoreOp: "store"}}})
	pass.SetPipeline(p)
	pass.Draw(DrawArgs{Count: 3, Instances: 1})
	pass.End()
	got := computeWords(t, d, e, `
@group(0) @binding(0) var image:texture_multisampled_2d<f32>;
@group(0) @binding(1) var<storage,read_write> results:array<vec4u>;
@compute @workgroup_size(4) fn main(@builtin(local_invocation_index) i:u32) {
  results[i]=vec4u(round(255*textureLoad(image,vec2i(1,2),i)));
}`, []Binding{{View: view}}, 16)
	for i := range 4 {
		c := got[4*i:]
		if i%2 != 0 {
			if c[0]|c[1]|c[2]|c[3] != 0 {
				t.Errorf("sample %d should be masked, got %v", i, got)
			}
			continue
		}
		// x=1.5/4. The first weight at the right-hand vertex is x/2.
		// Perspective correction gives (x/2)/(1-x/4).
		if c[0] < 95 || c[0] > 97 || c[1] < 52 || c[1] > 54 || c[2] < 63 || c[2] > 128 || c[3] < uint32(63*(i+1)) || c[3] > uint32(64*(i+1)) {
			t.Errorf("sample %d: got %v", i, got)
		}
	}
	if got[2] == got[10] {
		t.Errorf("sample locations did not vary: %v", got)
	}
}
func checkGather(t *testing.T, d *Device) {
	tex := checked[*Texture](t)
	desc := TextureDescriptor{Size: Extent{2, 2, 1}, Dimension: "2d", Format: "rgba8uint", SampleCount: 1, MipLevelCount: 1, Usage: TextureBinding | TextureCopyDst}
	colors := tex(d.CreateTexture(desc))
	if err := d.WriteTexture(TextureCopy{Texture: colors}, []byte{0, 10, 0, 0, 0, 20, 0, 0, 0, 30, 0, 0, 0, 40, 0, 0}, DataLayout{BytesPerRow: 8}, colors.Size); err != nil {
		t.Fatal(err)
	}
	desc.Format, desc.Usage = "depth32float", TextureBinding|RenderAttachment
	depth := tex(d.CreateTexture(desc))
	view := checked[*TextureView](t)
	z := view(depth.CreateView(ViewDescriptor{}))
	e := d.CreateCommandEncoder()
	e.BeginRenderPass(RenderPassDescriptor{DepthStencil: &DepthStencilAttachment{View: z, DepthLoad: "clear", DepthClear: 0.5, DepthStore: "store"}}).End()
	sampler := checked[*Sampler](t)
	s := sampler(d.CreateSampler(gpu.SamplerState{WrapS: gpu.Repeat, Anisotropy: 1, MaxLod: 32}))
	c := sampler(d.CreateSampler(gpu.SamplerState{Compare: true, CompareFunc: gpu.Less, Anisotropy: 1, MaxLod: 32}))
	bindings := []BindingLayout{{Kind: "texture", SampleType: "uint"}, {Kind: "texture", SampleType: "depth"}, {Kind: "non-filtering"}, {Kind: "comparison"}, {Kind: "storage"}}
	for i := range bindings {
		bindings[i].Binding = i
		bindings[i].Visibility = wgsl.Compute
	}
	group := checked[*BindGroupLayout](t)(d.CreateBindGroupLayout(bindings))
	layout := checked[*PipelineLayout](t)(d.CreatePipelineLayout([]*BindGroupLayout{group}))
	got := computeWithLayout(t, d, e, layout, `
@group(0) @binding(0) var colors:texture_2d<u32>;
@group(0) @binding(1) var z:texture_depth_2d;
@group(0) @binding(2) var s:sampler;
@group(0) @binding(3) var c:sampler_comparison;
@group(0) @binding(4) var<storage,read_write> data:array<vec4u>;
@compute @workgroup_size(1) fn main(){
  let uv=vec2f(0.5);
  data[0]=textureGather(1,colors,s,uv);
  data[1]=textureGather(1u,colors,s,uv,vec2i(1,0));
  data[2]=vec4u(textureGather(z,s,uv)*64);
  data[3]=vec4u(textureGatherCompare(z,c,uv,0.4));
  data[4]=vec4u(textureGatherCompare(z,c,uv,0.6));
}`, []Binding{{View: view(colors.CreateView(ViewDescriptor{}))}, {Binding: 1, View: z}, {Binding: 2, Sampler: s}, {Binding: 3, Sampler: c}}, 20)
	want := []uint32{30, 40, 20, 10, 40, 30, 10, 20, 32, 32, 32, 32, 1, 1, 1, 1, 0, 0, 0, 0}
	if !slices.Equal(got, want) {
		t.Errorf("gather returned %v, want %v", got, want)
	}
}

func checkFloatFiltering(t *testing.T, d *Device) {
	tex := checked[*Texture](t)(d.CreateTexture(TextureDescriptor{Size: Extent{2, 1, 1}, Dimension: "2d", Format: "r32float", MipLevelCount: 1, SampleCount: 1, Usage: TextureCopyDst | TextureBinding}))
	if err := d.WriteTexture(TextureCopy{Texture: tex}, []byte{0, 0, 0, 0, 0, 0, 128, 63}, DataLayout{}, tex.Size); err != nil {
		t.Fatal(err)
	}
	view := checked[*TextureView](t)(tex.CreateView(ViewDescriptor{}))
	layout := checked[*BindGroupLayout](t)(d.CreateBindGroupLayout([]BindingLayout{{Kind: "texture", Visibility: wgsl.Compute}}))
	bindings := []Binding{{View: view}}
	if _, err := d.CreateBindGroup(layout, bindings); err == nil {
		t.Error("r32float accepted as filterable without the feature")
	}
	got := computeWords(t, d, d.CreateCommandEncoder(), `
@group(0) @binding(0) var image:texture_2d<f32>;
@group(0) @binding(1) var<storage, read_write> out:array<u32>;
@compute @workgroup_size(1) fn read(){
    out[0] = u32(textureLoad(image,vec2i(1,0),0).r);
}`, bindings, 1)
	if got[0] != 1 {
		t.Fatal("textureLoad", got)
	}
	sampler := checked[*Sampler](t)(d.CreateSampler(gpu.SamplerState{Anisotropy: 1, MaxLod: 32, Min: gpu.Linear, Mag: gpu.Linear}))
	const code = `
@group(0) @binding(0) var image:texture_2d<f32>;
@group(0) @binding(1) var s:sampler;
@group(0) @binding(2) var<storage, read_write> out:array<u32>;
@compute @workgroup_size(1) fn sample(){
    out[0]=u32(textureSampleLevel(image,s,vec2f(0.5),0.0).r*100.0);
}`
	group := checked[*BindGroupLayout](t)(d.CreateBindGroupLayout([]BindingLayout{
		{Kind: "texture", SampleType: "unfilterable-float", Visibility: wgsl.Compute},
		{Binding: 1, Kind: "sampler", Visibility: wgsl.Compute},
		{Binding: 2, Kind: "storage", Visibility: wgsl.Compute},
	}))
	pipe := checked[*PipelineLayout](t)(d.CreatePipelineLayout([]*BindGroupLayout{group}))
	m := checked[*wgsl.Module](t)(wgsl.Compile(code))
	entry := checked[*wgsl.Entry](t)(m.Entry(wgsl.Compute, "", nil))
	if _, err := d.CreateComputePipeline(pipe, entry); err == nil {
		t.Error("accepted filtering sampler with unfilterable layout")
	}
	if d.SupportsFloat32Filtering() {
		d.Float32Filterable = true
		defer func() { d.Float32Filterable = false }()
		got = computeWords(t, d, d.CreateCommandEncoder(), code, append(bindings, Binding{Binding: 1, Sampler: sampler}), 1)
		if got[0] != 50 {
			t.Errorf("filtered r32float texture returned %v, want 50", got)
		}
	}
}

func checkRenderFormats(t *testing.T, d *Device) {
	desc := TextureDescriptor{Size: Extent{1, 1, 1}, Dimension: "2d", MipLevelCount: 1, SampleCount: 1, Usage: RenderAttachment | TextureBinding}
	for _, name := range []string{"rgb9e5ufloat", "rgba8snorm", "rg11b10ufloat"} {
		desc.Format = name
		if _, err := d.CreateTexture(desc); err == nil {
			t.Errorf("accepted %s render target without feature", name)
		}
	}
	for _, name := range []string{"rg32float", "r32uint", "rgba32sint"} {
		desc.Format, desc.SampleCount = name, 4
		if _, err := d.CreateTexture(desc); err == nil {
			t.Errorf("accepted 4x %s texture", name)
		}
	}
	// Four normalized 8-bit targets already consume the 32-byte budget.
	l := RenderLayout{Colors: []string{"rgba8unorm", "bgra8unorm", "rgba8unorm-srgb", "rgb10a2unorm"}, Samples: 1}
	if err := l.check(d); err != nil {
		t.Fatal(err)
	}
	l.Colors = append(l.Colors, "r8unorm")
	if l.check(d) == nil {
		t.Error("accepted attachments over 32 bytes")
	}
	// The packed float target supports blending and resolves when enabled.
	d.RG11B10Renderable = true
	defer func() { d.RG11B10Renderable = false }()
	desc.Format = "rg11b10ufloat"
	tex := checked[*Texture](t)
	ms := tex(d.CreateTexture(desc))
	desc.SampleCount = 1
	resolved := tex(d.CreateTexture(desc))
	view := checked[*TextureView](t)
	output := view(resolved.CreateView(ViewDescriptor{}))
	e := d.CreateCommandEncoder()
	e.BeginRenderPass(RenderPassDescriptor{Colors: []ColorAttachment{{
		View: view(ms.CreateView(ViewDescriptor{})), Resolve: output,
		LoadOp: "clear", StoreOp: "discard", Clear: [4]float64{4, 2, 0.5, 0},
	}}}).End()
	got := computeWords(t, d, e, `
@group(0) @binding(0) var image:texture_2d<f32>;
@group(0) @binding(1) var<storage,read_write> data:vec4u;
@compute @workgroup_size(1) fn main(){
   data=vec4u(textureLoad(image,vec2i(),0)*2.0);
}`, []Binding{{View: output}}, 4)
	if !slices.Equal(got, []uint32{8, 4, 1, 2}) {
		t.Errorf("resolved HDR texture = %v", got)
	}
}
