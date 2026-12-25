package webgpu

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/gpu/soft"
	"github.com/adrianliechti/scout/webgpu/wgsl"
)

const fullscreen = `
@vertex fn vs(@builtin(vertex_index) i: u32) -> @builtin(position) vec4f {
  let corners = array(vec2f(-1, -1), vec2f(3,-1), vec2f(-1,3));
  return vec4f(corners[i], 0, 1);
}
`

func checkFragmentStorage(t *testing.T, d *Device) {
	// Odd sizes, partial quads and multiple tiles. Neither discarded
	// fragments nor helper lanes should contribute to the counter.
	const w, h = 131, 67
	m := checked[*wgsl.Module](t)(wgsl.Compile(fullscreen + `
@group(0) @binding(0) var<storage,read_write> counts: array<atomic<u32>>;
@group(0) @binding(1) var<storage,read_write> pixels: array<u32>;
@fragment fn fs(@builtin(position) pos: vec4f) {
  let x = u32(pos.x);
  let y = u32(pos.y);
  if (x == 0u || y == 0u) { discard; }
  if (x%3u == 0u) {
    atomicAdd(&counts[0], 1u);
    pixels[y*131u+x] = x+y;
  } else {
    atomicAdd(&counts[1], 1u);
  }
}`))
	entry := checked[*wgsl.Entry](t)
	layout := RenderLayout{Colors: []string{"rgba8unorm"}, Samples: 1}
	pipe := checked[*Pipeline](t)(d.CreateRenderPipeline(RenderPipelineDescriptor{
		Vertex: entry(m.Entry(wgsl.Vertex, "", nil)), Fragment: entry(m.Entry(wgsl.Fragment, "", nil)),
		RenderLayout: layout, Topology: gpu.Triangles, SampleMask: math.MaxUint32, Blend: []gpu.BlendState{{}},
	}))
	color := checked[*Texture](t)(d.CreateTexture(TextureDescriptor{Size: Extent{w, h, 1}, Dimension: "2d", Format: "rgba8unorm", SampleCount: 1, MipLevelCount: 1, Usage: RenderAttachment}))
	view := checked[*TextureView](t)(color.CreateView(ViewDescriptor{}))
	buffer := checked[*Buffer](t)
	counts := buffer(d.CreateBuffer(8, Storage|CopySrc, false))
	// When compute and rasterization use separate copies of a buffer,
	// the second dispatch must see the fragment shader's changes.
	readCounts := func() []uint32 {
		return computeWords(t, d, d.CreateCommandEncoder(), `
@group(0) @binding(0) var<storage,read> counts: vec2u;
@group(0) @binding(1) var<storage,read_write> result: vec2u;
@compute @workgroup_size(1) fn main() { result = counts; }`,
			[]Binding{{Binding: 0, BufferBinding: BufferBinding{Buffer: counts, Size: 8}}}, 2)
	}
	if v := readCounts(); v[0] != 0 || v[1] != 0 {
		t.Fatalf("initial counts %v", v)
	}
	pixels := buffer(d.CreateBuffer(w*h*4, Storage|CopySrc, false))
	out := buffer(d.CreateBuffer(pixels.Size+8, MapRead|CopyDst, false))
	l := checked[*BindGroupLayout](t)(pipe.BindGroupLayout(0))
	group := checked[*BindGroup](t)(d.CreateBindGroup(l, []Binding{
		{Binding: 0, BufferBinding: BufferBinding{Buffer: counts, Size: 8}},
		{Binding: 1, BufferBinding: BufferBinding{Buffer: pixels, Size: pixels.Size}},
	}))
	p := d.CreateRenderBundleEncoder(layout, false, false)
	p.SetPipeline(pipe)
	p.SetBindGroup(0, group, nil)
	p.Draw(DrawArgs{Count: 3, Instances: 1})
	bundle := checked[*RenderBundle](t)(p.FinishBundle())
	e := d.CreateCommandEncoder()
	p = e.BeginRenderPass(RenderPassDescriptor{Colors: []ColorAttachment{{View: view, LoadOp: "clear", StoreOp: "store"}}})
	p.ExecuteBundles([]*RenderBundle{bundle})
	p.End()
	e.CopyBufferToBuffer(counts, 0, out, 0, 8)
	e.CopyBufferToBuffer(pixels, 0, out, 8, pixels.Size)
	if err := d.Submit([]*CommandBuffer{checked[*CommandBuffer](t)(e.Finish())}); err != nil {
		t.Fatal(err)
	}
	if err := out.Map(MapRead, 0, out.Size); err != nil {
		t.Fatal(err)
	}
	b := out.ReadMapped(0, out.Size)
	out.Unmap()
	got := [2]uint32{binary.LittleEndian.Uint32(b), binary.LittleEndian.Uint32(b[4:])}
	if v := readCounts(); [2]uint32(v) != got {
		t.Errorf("compute read %v, copied counts %v", v, got)
	}
	const n = (w - 1) / 3 * (h - 1)
	if want := [2]uint32{n, (w-1)*(h-1) - n}; got != want {
		t.Errorf("fragment counts %v, want %v", got, want)
	}
	for y := range h {
		for x := range w {
			var want uint32
			if x > 0 && y > 0 && x%3 == 0 {
				want = uint32(x + y)
			}
			if v := binary.LittleEndian.Uint32(b[8+4*(y*w+x):]); v != want {
				t.Fatalf("pixel (%d,%d) wrote %d, want %d", x, y, v, want)
			}
		}
	}
}

func TestWritableBindingOverlap(t *testing.T) {
	d := New(soft.New())
	defer d.Close()
	m := checked[*wgsl.Module](t)(wgsl.Compile(`
@group(0) @binding(0) var<storage,read_write> a:array<u32>;
@group(0) @binding(1) var<storage,read_write> b:array<u32>;
@compute @workgroup_size(1) fn run(){a[0]=b[0];}`))
	l := checked[*BindGroupLayout](t)(d.CreateBindGroupLayout([]BindingLayout{
		{Binding: 0, Kind: "storage", Visibility: wgsl.Compute},
		{Binding: 1, Kind: "storage", Visibility: wgsl.Compute, Dynamic: true},
	}))
	pl := checked[*PipelineLayout](t)(d.CreatePipelineLayout([]*BindGroupLayout{l}))
	pipe := checked[*Pipeline](t)(d.CreateComputePipeline(pl, checked[*wgsl.Entry](t)(m.Entry(wgsl.Compute, "", nil))))
	data := checked[*Buffer](t)(d.CreateBuffer(512, Storage|Indirect, false))
	g := checked[*BindGroup](t)(d.CreateBindGroup(l, []Binding{
		{Binding: 0, BufferBinding: BufferBinding{Buffer: data, Size: 256}},
		{Binding: 1, BufferBinding: BufferBinding{Buffer: data, Size: 256}},
	}))
	for _, tc := range []struct {
		offset   int
		indirect *Buffer
		valid    bool
	}{{0, nil, false}, {256, nil, true}, {256, data, false}} {
		e := d.CreateCommandEncoder()
		p := e.BeginComputePass(nil)
		p.SetPipeline(pipe)
		p.SetBindGroup(0, g, []int{0}) // superseded before dispatch
		p.SetBindGroup(0, g, []int{tc.offset})
		p.DispatchWorkgroups([3]int{1, 1, 1}, tc.indirect, 0)
		p.End()
		if _, err := e.Finish(); (err == nil) != tc.valid {
			t.Errorf("offset %d indirect %v: %v", tc.offset, tc.indirect != nil, err)
		}
	}
}

func TestDepthSampling(t *testing.T) {
	d := New(soft.New())
	defer d.Close()
	depth := checked[*Texture](t)(d.CreateTexture(TextureDescriptor{Size: Extent{8, 8, 1}, Dimension: "2d", Format: "depth24plus", MipLevelCount: 1, SampleCount: 1, Usage: RenderAttachment | TextureBinding}))
	view := checked[*TextureView](t)(depth.CreateView(ViewDescriptor{}))
	l := checked[*BindGroupLayout](t)(d.CreateBindGroupLayout([]BindingLayout{{Kind: "texture", SampleType: "depth", Visibility: wgsl.Fragment}}))
	g := checked[*BindGroup](t)(d.CreateBindGroup(l, []Binding{{View: view}}))
	for _, bundle := range []bool{false, true} {
		for _, readOnly := range []bool{false, true} {
			e := d.CreateCommandEncoder()
			a := &DepthStencilAttachment{View: view, DepthReadOnly: readOnly}
			if !readOnly {
				a.DepthLoad = "load"
				a.DepthStore = "store"
			}
			p := e.BeginRenderPass(RenderPassDescriptor{DepthStencil: a})
			if bundle {
				b := d.CreateRenderBundleEncoder(RenderLayout{Samples: 1, DepthStencil: "depth24plus"}, readOnly, false)
				b.SetBindGroup(0, g, nil)
				p.ExecuteBundles([]*RenderBundle{checked[*RenderBundle](t)(b.FinishBundle())})
			} else {
				p.SetBindGroup(0, g, nil)
			}
			p.End()
			if _, err := e.Finish(); (err == nil) != readOnly {
				t.Errorf("readOnly %v bundle %v: %v", readOnly, bundle, err)
			}
		}
	}
}
