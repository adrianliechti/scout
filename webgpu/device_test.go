package webgpu

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/gpu/soft"
	"github.com/adrianliechti/scout/webgpu/wgsl"
)

func TestSoftware(t *testing.T) {
	d := New(soft.New())
	defer d.Close()
	checkDevice(t, d)
}

func checkDevice(t *testing.T, d *Device) {
	t.Run("Render", func(t *testing.T) { checkRender(t, d, 1) })
	t.Run("FragmentStorage", func(t *testing.T) { checkFragmentStorage(t, d) })
	t.Run("Multisample", func(t *testing.T) { checkRender(t, d, 4) })
	t.Run("MultisampledLoad", func(t *testing.T) { checkMultisampledLoad(t, d) })
	t.Run("Gather", func(t *testing.T) { checkGather(t, d) })
	t.Run("BufferViews", func(t *testing.T) { checkBufferViews(t, d) })
	t.Run("RenderFormats", func(t *testing.T) { checkRenderFormats(t, d) })
	t.Run("FloatFiltering", func(t *testing.T) { checkFloatFiltering(t, d) })
	t.Run("SampleShading", func(t *testing.T) { checkSampleShading(t, d) })
	t.Run("DepthStencil", func(t *testing.T) { checkDepthStencil(t, d) })
	t.Run("ColorEncoding", func(t *testing.T) { checkColorEncoding(t, d) })
	t.Run("TextureViews", func(t *testing.T) { checkTextureViews(t, d) })
	t.Run("Compute", func(t *testing.T) { checkDispatch(t, d) })
	t.Run("Half", func(t *testing.T) { checkHalf(t, d) })
	t.Run("Copies", func(t *testing.T) { checkCopies(t, d) })
	t.Run("Transfers", func(t *testing.T) { checkTransfers(t, d) })
}

func checked[T any](t *testing.T) func(T, error) T {
	t.Helper()
	return func(x T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
}

func checkRender(t *testing.T, d *Device, samples int) {
	m := checked[*wgsl.Module](t)(wgsl.Compile(`
struct Params {
  transform: mat3x3f,
  color: vec4f,
}
@group(0) @binding(0) var<uniform> params: Params;
struct Vertex {
 @builtin(position) pos: vec4f,
 @location(0) color: vec4f,
}
@vertex fn vs(@builtin(vertex_index) index: u32) -> Vertex {
  let corners = array(vec2f(-1, 1), vec2f(-1,-1), vec2f(1,1));
  let p = params.transform * vec3f(corners[index], 1);
  return Vertex(vec4f(p.xy, 0.25, 1), params.color);
}
@fragment fn fs(input: Vertex, @builtin(front_facing) front: bool) -> @location(0) vec4f {
  return select(vec4f(0, 1, 0, 1), input.color * params.color, front);
}`))
	entry := checked[*wgsl.Entry](t)
	desc := RenderPipelineDescriptor{
		Vertex: entry(m.Entry(wgsl.Vertex, "", nil)), Fragment: entry(m.Entry(wgsl.Fragment, "", nil)),
		RenderLayout: RenderLayout{Colors: []string{"bgra8unorm"}, Samples: samples, DepthStencil: "depth24plus"},
		Topology:     gpu.Triangles, DepthCompare: gpu.Less, DepthWrite: true, SampleMask: math.MaxUint32,
		Blend: []gpu.BlendState{{Write: [4]bool{true, true, true, true}}},
	}
	p := checked[*Pipeline](t)(d.CreateRenderPipeline(desc))
	u := checked[*Buffer](t)(d.CreateBuffer(64, Uniform|CopyDst, false))
	data := make([]byte, 64)
	for _, i := range []int{0, 5, 10, 12, 15} {
		binary.LittleEndian.PutUint32(data[i*4:], math.Float32bits(1))
	}
	if err := d.WriteBuffer(u, 0, data); err != nil {
		t.Fatal(err)
	}
	l := checked[*BindGroupLayout](t)(p.BindGroupLayout(0))
	g := checked[*BindGroup](t)(d.CreateBindGroup(l, []Binding{{Binding: 0, BufferBinding: BufferBinding{Buffer: u, Size: 64}}}))
	view := func(format string, count int) *TextureView {
		tex := checked[*Texture](t)(d.CreateTexture(TextureDescriptor{Size: Extent{32, 24, 1}, Dimension: "2d", Format: format, MipLevelCount: 1, SampleCount: count, Usage: RenderAttachment | TextureCopySrc}))
		return checked[*TextureView](t)(tex.CreateView(ViewDescriptor{}))
	}
	result := view("bgra8unorm", 1)
	color := ColorAttachment{View: result, LoadOp: "clear", StoreOp: "store", Clear: [4]float64{0, 0, 1, 1}}
	if samples > 1 {
		color.View, color.Resolve, color.StoreOp = view("bgra8unorm", samples), result, "discard"
	}
	e := d.CreateCommandEncoder()
	pass := e.BeginRenderPass(RenderPassDescriptor{Colors: []ColorAttachment{color}, DepthStencil: &DepthStencilAttachment{View: view("depth24plus", samples), DepthLoad: "clear", DepthStore: "store", DepthClear: 1}})
	pass.SetPipeline(p)
	pass.SetBindGroup(0, g, nil)
	pass.Draw(DrawArgs{Count: 3, Instances: 1})
	pass.End()
	out := checked[*Buffer](t)(d.CreateBuffer(256*24, MapRead|CopyDst, false))
	e.CopyTextureToBuffer(TextureCopy{Texture: result.Texture}, out, DataLayout{BytesPerRow: 256}, Extent{32, 24, 1})
	c := checked[*CommandBuffer](t)(e.Finish())
	if err := d.Submit([]*CommandBuffer{c}); err != nil {
		t.Fatal(err)
	}
	if err := out.Map(MapRead, 0, out.Size); err != nil {
		t.Fatal(err)
	}
	b := out.ReadMapped(0, out.Size)
	out.Unmap()
	for _, tc := range []struct {
		x, y int
		want []byte
	}{{1, 1, []byte{0, 0, 255, 255}}, {15, 3, []byte{0, 0, 255, 255}}, {15, 21, []byte{255, 0, 0, 255}}, {31, 22, []byte{255, 0, 0, 255}}, {43, 8, []byte{0, 0, 0, 0}}} {
		at := tc.y*256 + tc.x*4
		if got := b[at : at+4]; !bytes.Equal(got, tc.want) {
			t.Errorf("BGRA pixel (%d,%d) got %v want %v", tc.x, tc.y, got, tc.want)
		}
	}
	if err := d.Submit([]*CommandBuffer{c}); err == nil {
		t.Fatal("reused command buffer")
	}
}

func checkDispatch(t *testing.T, d *Device) {
	m := checked[*wgsl.Module](t)(wgsl.Compile(`
@group(1) @binding(1) var<storage,read_write> buf:array<u32>;
@group(1) @binding(3) var<uniform> scale:u32;
@compute @workgroup_size(8)
fn write(@builtin(global_invocation_id) id:vec3u) {
  if id.x >= arrayLength(&buf) {return;}
  buf[id.x] = id.x * scale;
}`))
	l := checked[*BindGroupLayout](t)(d.CreateBindGroupLayout([]BindingLayout{
		{Binding: 3, Kind: "uniform", Visibility: wgsl.Compute, Dynamic: true},
		{Binding: 1, Kind: "storage", Visibility: wgsl.Compute, Dynamic: true},
	}))
	layout := checked[*PipelineLayout](t)(d.CreatePipelineLayout([]*BindGroupLayout{nil, l}))
	p := checked[*Pipeline](t)(d.CreateComputePipeline(layout, checked[*wgsl.Entry](t)(m.Entry(wgsl.Compute, "", nil))))
	buffer := checked[*Buffer](t)
	b := buffer(d.CreateBuffer(512, Storage|CopySrc, false))
	args := buffer(d.CreateBuffer(1024, Uniform|CopyDst|Indirect, false))
	out := buffer(d.CreateBuffer(512, MapRead|CopyDst, false))
	group := checked[*BindGroup](t)(d.CreateBindGroup(l, []Binding{
		{Binding: 1, BufferBinding: BufferBinding{Buffer: b, Size: 60}},
		{Binding: 3, BufferBinding: BufferBinding{Buffer: args, Size: 4}},
	}))
	e := d.CreateCommandEncoder()
	pass := e.BeginComputePass(nil)
	pass.SetPipeline(p)
	pass.SetBindGroup(1, group, []int{256, 512})
	pass.DispatchWorkgroups([3]int{}, args, 0)
	pass.End()
	e.CopyBufferToBuffer(b, 0, out, 0, 512)
	c := checked[*CommandBuffer](t)(e.Finish())
	if err := d.WriteBuffer(args, 512, []byte{7, 0, 0, 0}); err != nil {
		t.Fatal(err)
	}
	if err := d.WriteBuffer(args, 0, []byte{2, 0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0}); err != nil {
		t.Fatal(err)
	}
	if err := d.Submit([]*CommandBuffer{c}); err != nil {
		t.Fatal(err)
	}
	if err := out.Map(MapRead, 0, 512); err != nil {
		t.Fatal(err)
	}
	data := out.ReadMapped(0, 512)
	out.Unmap()
	for i := range 128 {
		want := uint32(0)
		if i >= 64 && i < 79 {
			want = uint32(i-64) * 7
		}
		if got := binary.LittleEndian.Uint32(data[i*4:]); got != want {
			t.Fatalf("word %d got %d want %d", i, got, want)
		}
	}
}

func checkCopies(t *testing.T, d *Device) {
	size := Extent{2, 2, 2}
	tex := checked[*Texture](t)(d.CreateTexture(TextureDescriptor{Size: size, Dimension: "2d", Format: "bgra8unorm", MipLevelCount: 1, SampleCount: 1, Usage: TextureCopySrc | TextureCopyDst}))
	data := make([]byte, 200)
	for i := range data {
		data[i] = byte(i)
	}
	cp := TextureCopy{Texture: tex}
	if err := d.WriteTexture(cp, data, DataLayout{4, 12, 3}, size); err != nil {
		t.Fatal(err)
	}
	dst := checked[*Buffer](t)(d.CreateBuffer(1024, CopyDst|MapRead, false))
	e := d.CreateCommandEncoder()
	e.CopyTextureToBuffer(cp, dst, DataLayout{8, 256, 2}, size)
	c := checked[*CommandBuffer](t)(e.Finish())
	if err := d.Submit([]*CommandBuffer{c}); err != nil {
		t.Fatal(err)
	}
	if err := dst.Map(MapRead, 0, 1024); err != nil {
		t.Fatal(err)
	}
	read := dst.ReadMapped(0, 1024)
	dst.Unmap()
	for i, start := range []int{4, 16, 40, 52} {
		at := 8 + i*256
		if !bytes.Equal(read[at:at+8], data[start:start+8]) {
			t.Errorf("invalid row %d: %v", i, read[at:at+8])
		}
	}
}

func TestInterruptDispatch(t *testing.T) {
	d := New(soft.New())
	defer d.Close()
	m := checked[*wgsl.Module](t)(wgsl.Compile("@compute @workgroup_size(1) fn run() { var i = 0u; while (i < 10000u) { i++; } }"))
	pipeline := checked[*Pipeline](t)(d.CreateComputePipeline(nil, checked[*wgsl.Entry](t)(m.Entry(wgsl.Compute, "", nil))))
	e := d.CreateCommandEncoder()
	pass := e.BeginComputePass(nil)
	pass.SetPipeline(pipeline)
	pass.DispatchWorkgroups([3]int{1, 1, 1}, nil, 0)
	pass.End()
	cmd := checked[*CommandBuffer](t)(e.Finish())
	var polls int
	d.Interrupted = func() bool { polls++; return polls >= 3 }
	if err := d.Submit([]*CommandBuffer{cmd}); err != gpu.ErrInterrupted || !d.Destroyed() {
		t.Fatalf("interrupted after %d polls: %v, destroyed: %v", polls, err, d.Destroyed())
	}
}

// Exercise both the native transfer encoders and the CPU path. Row padding
// and gaps between layers belong to the destination, even on the last row.
func checkTransfers(t *testing.T, d *Device) {
	size := Extent{3, 2, 2}
	tex := checked[*Texture](t)(d.CreateTexture(TextureDescriptor{Size: size, Dimension: "2d", Format: "rgba8unorm", MipLevelCount: 1, SampleCount: 1, Usage: TextureCopySrc | TextureCopyDst}))
	data := make([]byte, 48)
	for i := range data {
		data[i] = byte(i + 1)
	}
	src := TextureCopy{Texture: tex}
	if err := d.WriteTexture(src, data, DataLayout{0, 12, 2}, size); err != nil {
		t.Fatal(err)
	}
	const n = 8 + 4*256 + 12
	tmp := checked[*Buffer](t)(d.CreateBuffer(n, CopySrc|CopyDst, false))
	out := checked[*Buffer](t)(d.CreateBuffer(n, CopyDst|MapRead, false))
	want := bytes.Repeat([]byte{0xa5}, n)
	if err := d.WriteBuffer(tmp, 0, want); err != nil {
		t.Fatal(err)
	}
	e := d.CreateCommandEncoder()
	e.CopyTextureToBuffer(src, tmp, DataLayout{8, 256, 3}, size)
	e.ClearBuffer(tmp, 12, 4)
	e.CopyBufferToBuffer(tmp, 0, out, 0, n)
	e.ClearBuffer(tmp, 0, n)
	if err := d.Submit([]*CommandBuffer{checked[*CommandBuffer](t)(e.Finish())}); err != nil {
		t.Fatal(err)
	}
	for i, row := range []int{0, 1, 3, 4} {
		copy(want[8+256*row:], data[12*i:12*i+12])
	}
	clear(want[12:16])
	if err := out.Map(MapRead, 0, n); err != nil {
		t.Fatal(err)
	}
	defer out.Unmap()
	for i, b := range out.ReadMapped(0, n) {
		if want[i] != b {
			t.Fatalf("byte %d: got %02x, want %02x", i, b, want[i])
		}
	}
}

func TestIndexBounds(t *testing.T) {
	d := New(soft.New())
	defer d.Close()
	b := checked[*Buffer](t)(d.CreateBuffer(512, Index|CopyDst, true))
	b.WriteMapped(0, []byte{3, 0, 0, 0})
	b.Unmap()
	draw := gpu.Draw{Index: b.buf, Count: 128, IndexType: gpu.UnsignedInt}
	check := func(want uint32) {
		t.Helper()
		draw.IndexMax = math.MaxUint32
		if _, ok := b.indexBounds(&draw, 0); !ok || draw.IndexMax != want {
			t.Fatalf("index max = %d, ok = %t, want %d", draw.IndexMax, ok, want)
		}
	}
	e := d.CreateCommandEncoder()
	e.ClearBuffer(b, 0, 4)
	cmd := checked[*CommandBuffer](t)(e.Finish())
	check(3)
	check(3)
	if err := d.Submit([]*CommandBuffer{cmd}); err != nil {
		t.Fatal(err)
	}
	check(0)
	if err := d.WriteBuffer(b, 4, []byte{0xff, 0xff, 0, 0}); err != nil {
		t.Fatal(err)
	}
	check(math.MaxUint16)
	draw.IndexType, draw.Restart = gpu.UnsignedShort, true
	check(0)
	draw.Restart = false
	check(math.MaxUint16)
	if _, ok := b.indexBounds(&draw, -1); ok {
		t.Fatal("negative base vertex reused cached bounds")
	}
}
