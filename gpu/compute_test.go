package gpu_test

import (
	"encoding/binary"
	"math"
	"slices"
	"testing"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/gpu/shader"
	"github.com/adrianliechti/scout/gpu/soft"
	"github.com/adrianliechti/scout/webgpu/wgsl"
)

func TestSoftwareCompute(t *testing.T) {
	d := soft.New()
	defer d.Close()
	checkCompute(t, d)
}

// Exercise the compiler and each backend independently of the JS API.
func checkCompute(t *testing.T, d gpu.ComputeDriver) {
	run := func(t *testing.T, src string, n int, groups [3]int, image gpu.Texture) []uint32 {
		t.Helper()
		m, err := wgsl.Compile(src)
		if err != nil {
			t.Fatal(err)
		}
		entry, err := m.Entry(wgsl.Compute, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		p := shader.LinkCompute(entry.Shader)
		prog, err := d.NewComputeProgram(p)
		if err != nil {
			t.Fatal(err)
		}
		defer prog.Free()
		b := d.NewBuffer()
		defer b.Free()
		b.Resize(n * 4)
		b.Write(0, make([]byte, n*4))
		grid := gpu.Dispatch{Program: prog, Groups: groups, Uniforms: make([]uint32, p.Words), Blocks: make([]gpu.BufferRange, len(p.Blocks))}
		for _, r := range entry.Resources {
			if r.Block != nil {
				grid.Blocks[p.BlockIndex(r.Block)] = gpu.BufferRange{Buffer: b, Bytes: n * 4}
			}
			if r.Count != nil {
				grid.Uniforms[p.Slot(r.Count)] = uint32((n*4 - r.Start) / r.Stride)
			}
		}
		for range p.Samplers {
			grid.Textures = append(grid.Textures, gpu.TextureUse{Texture: image})
		}
		d.Dispatch(&grid)
		d.Finish()
		out := make([]uint32, n)
		bytes := b.Bytes()
		for i := range out {
			out[i] = binary.LittleEndian.Uint32(bytes[i*4:])
		}
		return out
	}
	t.Run("NumericBuiltins", func(t *testing.T) {
		got := run(t, `
const_assert insertBits(0u,15u,28u,4u)==0xf0000000u;
const_assert extractBits(-10,0u,4u)==6;
const_assert dot(vec3u(1,3,5),vec3u(2,4,6))==44u;
const_assert modf(-6.75).whole == -6.0;
const_assert frexp(3.5).fract == 0.875;
const_assert quantizeToF16(ldexp(0.5,2)) == 2.0;
@group(0) @binding(0) var<storage,read_write> dst:array<u32>;
var<workgroup> value:vec2f;
var<workgroup> marker:atomic<u32>;
@compute @workgroup_size(128)
fn main(@builtin(local_invocation_index) i:u32){
    if i==103u {
        value = vec2f(3.5,-6.75);
        atomicStore(&marker,252u);
    }
    let x=workgroupUniformLoad(&value);
    let y=workgroupUniformLoad(&marker);
    let a=frexp(x);
    let b=modf(x);
    let whole=vec2i(b.whole);
    let scaled=ldexp(a.fract,a.exp);
    let field=insertBits(vec2u(0u,1u),vec2u(15u),i,4u);
    let k=i*8;
    dst[k] = u32(dot(whole,vec2i(5,2)));
    dst[k+1] = u32(dot(vec2u(y,1),vec2u(2u,i)));
    dst[k+2] = u32(-b.fract.y * 4);
    dst[k+3] = u32(quantizeToF16(scaled).x*100);
    dst[k+4] = field.y;
    dst[k+5] = extractBits(field.x,i,4u);
    dst[k+6] = u32(extractBits(i32(y),4u,4u));
    dst[k+7] = u32(-scaled.y*100);
}`, 128*8, [3]int{1, 1, 1}, nil)
		for i := range 128 {
			bits := uint32(15) << i
			want := []uint32{3, 504 + uint32(i), 3, 350, bits | 1, bits >> i, math.MaxUint32, 675}
			if row := got[i*8 : (i+1)*8]; !slices.Equal(row, want) {
				t.Fatalf("invocation %d: got %v, want %v", i, row, want)
			}
		}
	})
	t.Run("CompareExchange", func(t *testing.T) {
		got := run(t, `
struct Output { u:atomic<u32>, words:array<u32,5> }
@group(0) @binding(0) var<storage,read_write> dst:Output;
var<workgroup> s:atomic<i32>;
@compute @workgroup_size(1) fn main() {
  atomicStore(&dst.u,17u);
  let failed=atomicCompareExchangeWeak(&dst.u,9u,11u);
  dst.words[0]=failed.old_value;
  dst.words[1]=select(0u,1u,failed.exchanged);
  loop {
    let ok=atomicCompareExchangeWeak(&dst.u,17u,99u);
    if(ok.exchanged) {dst.words[2]=ok.old_value;break;}
    if(ok.old_value!=17u){break;}
  }
  atomicStore(&s,-5);
  loop {
    let swap=atomicCompareExchangeWeak(&s,-5,-7);
    if(swap.exchanged){dst.words[3]=u32(-swap.old_value); break;}
    if(swap.old_value != -5){break;}
  }
  dst.words[4]=u32(-atomicLoad(&s));
}`, 6, [3]int{1, 1, 1}, nil)
		if !slices.Equal(got, []uint32{99, 17, 0, 17, 5, 7}) {
			t.Fatalf("compare exchange returned %v", got)
		}
	})
	t.Run("Pointers", func(t *testing.T) {
		got := run(t, `
struct Pair { first:u32, second:u32 }
@group(0) @binding(0) var<storage,read_write> dst:array<Pair>;
var<private> seed = 3u;
fn step(p:ptr<function, Pair>) {p.first += seed; (*p).second = p.first * 2u;}
fn forward(p:ptr<function,Pair>) { step(p); step(p); }
@compute @workgroup_size(1) fn main(){
    var x:Pair;
    forward(&x);
    var i = 1u;
    var points: array<Pair,2>;
    let local = &points[i];
    let saved = &dst[i];
    i = 0u;
    *local = x;
    saved.first = local.second;
    saved.second = local.first;
    let base = &dst;
    base[i] = points[1];
}`, 4, [3]int{1, 1, 1}, nil)
		if !slices.Equal(got, []uint32{6, 12, 12, 6}) {
			t.Fatalf("pointer writes: %v", got)
		}
	})
	t.Run("PackedIntegers", func(t *testing.T) {
		got := run(t, `
requires packed_4x8_integer_dot_product, swizzle_assignment;
@group(0) @binding(0) var<storage,read_write> dst:array<vec4u>;
@compute @workgroup_size(1) fn main(@builtin(global_invocation_id) id:vec3u){
    let x=pack4xI8(vec4i(i32(id.x)-2, 3, 5, -7));
    let y=pack4xU8(vec4u(1,2,3,4));
    dst[0].yx=vec2u(y,x);
    dst[0].zw=vec2u(u32(dot4I8Packed(x,y)),dot4U8Packed(x,y));
    dst[1]=vec4u(unpack4xI8(x));
    dst[2]=vec4u(pack4xI8Clamp(vec4i(unpack4xI8(x))*100),
                 pack4xU8Clamp(unpack4xU8(y)*100),countOneBits(x),reverseBits(y));
    dst[3]=vec4u(firstLeadingBit(unpack4xI8(x)));
    dst[4]=vec4u(countLeadingZeros(y),countTrailingZeros(y),firstTrailingBit(x),u32(f32(0xffffffff)/16777216.0));
    dst[5]=vec4u(unpack4x8unorm(pack4x8unorm(vec4f(unpack4xU8(y))/255.0))*255.0);
}`, 24, [3]int{1, 1, 1}, nil)
		want := []uint32{
			0xf90503fe, 0x04030201, math.MaxUint32 - 8, 1271,
			math.MaxUint32 - 1, 3, 5, math.MaxUint32 - 6, 0x807f7f80, 0xffffc864, 17, 0x8040c020,
			0, 1, 2, 2, 5, 0, 1, 256, 1, 2, 3, 4,
		}
		if !slices.Equal(got, want) {
			t.Fatalf("got %x want %x", got, want)
		}
	})
	t.Run("Branches", func(t *testing.T) {
		got := run(t, `
@group(0) @binding(0) var<storage,read_write> dst:array<u32>;
fn value(i:u32) -> u32 {
    if (i % 2u == 0u) { return i + 3u; }
    return i * 7u;
}
@compute @workgroup_size(5,2)
fn main(@builtin(global_invocation_id) id:vec3u, @builtin(num_workgroups) num:vec3u) {
    let i = id.y * num.x * 5u + id.x;
    if i >= arrayLength(&dst) {return;}
    if (i % 3u == 0u) { dst[i] = 99u; }
    else { dst[i] = value(i); }
    dst[i] += 1u;
}`, 133, [3]int{7, 2, 1}, nil)
		for i, x := range got {
			want := uint32(i * 7)
			if i%3 == 0 {
				want = 99
			} else if i%2 == 0 {
				want = uint32(i + 3)
			}
			if x != want+1 {
				t.Fatalf("word %d: got %d want %d", i, x, want+1)
			}
		}
	})
	t.Run("Workgroup", func(t *testing.T) {
		got := run(t, `
var<workgroup> tile: array<u32, 128>;
var<workgroup> count: atomic<u32>;
@group(0) @binding(0) var<storage, read_write> dst:array<u32>;
@compute @workgroup_size(128)
fn main(@builtin(local_invocation_index) i:u32, @builtin(workgroup_id) g:vec3u) {
    tile[i] = i + g.x;
    if (i % 2u == 0u) { atomicAdd(&count, 1u); }
    workgroupBarrier();
    let x = tile[127u - i] + atomicLoad(&count);
    workgroupBarrier();
    tile[i] = x * 3u;
    workgroupBarrier();
    dst[g.x * 128u + i] = tile[127u - i];
}`, 384, [3]int{3, 1, 1}, nil)
		for i, x := range got {
			if want := uint32((i%128 + i/128 + 64) * 3); x != want {
				t.Fatalf("word %d: got %d want %d", i, x, want)
			}
		}
	})
	t.Run("ManyWaves", func(t *testing.T) {
		// Cross both wave and workgroup boundaries, ending on a partial
		// wave. The software path distributes these groups across cores.
		const count = 129 * 127
		got := run(t, `
@group(0) @binding(0) var<storage,read_write> data:array<u32>;
@compute @workgroup_size(127)
fn run(@builtin(global_invocation_id) i:vec3u, @builtin(local_invocation_index) k:u32,
       @builtin(workgroup_id) w:vec3u, @builtin(num_workgroups) n:vec3u) {
    data[i.x]=w.x*n.x+k+1u;
}`, count, [3]int{129, 1, 1}, nil)
		for i, x := range got {
			if want := uint32(i/127*129 + i%127 + 1); x != want {
				t.Fatalf("word %d: got %d want %d", i, x, want)
			}
		}
		if d.Info().Software {
			// Overlapping writes are unordered but must never cause a
			// Go data race or a torn word in the software renderer.
			got := run(t, `
@group(0) @binding(0) var<storage,read_write> data:array<u32>;
@compute @workgroup_size(64)
fn run(@builtin(global_invocation_id) i:vec3u) { data[0]=i.x+1u; }`, 1, [3]int{256, 1, 1}, nil)
			if got[0] == 0 || got[0] > 16384 {
				t.Fatalf("unexpected overlapping store %v", got)
			}
		}
	})
	t.Run("StorageTexture", func(t *testing.T) {
		const w, h = 135, 71
		image, err := d.NewTexture(gpu.TextureDesc{W: w, H: h, D: 1, Format: gpu.RGBA8, Levels: 1, Samples: 1, Storage: true, Swizzle: gpu.NoSwizzle})
		if err != nil {
			t.Fatal(err)
		}
		defer image.Free()
		run(t, `
@group(0) @binding(0) var dst:texture_storage_2d<rgba8unorm,write>;
@compute @workgroup_size(4,4)
fn main(@builtin(global_invocation_id) id:vec3u) {
    if all(id.xy < textureDimensions(dst)) {
        textureStore(dst,id.xy,vec4f(f32(id.x)/255.0,f32(id.y)/255.0,0,1));
    }
}`, 1, [3]int{(w + 3) / 4, (h + 3) / 4, 1}, image)
		got := make([]byte, w*h*4)
		d.Read(gpu.Surface{Texture: image}, gpu.Rect{W: w, H: h}, got)
		for i := range w * h {
			if c := got[4*i : 4*i+4]; c[0] != byte(i%w) || c[1] != byte(i/w) || c[2] != 0 || c[3] != 255 {
				t.Fatalf("pixel %d: got %v", i, c)
			}
		}
	})
}
