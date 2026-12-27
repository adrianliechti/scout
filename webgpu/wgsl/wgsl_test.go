package wgsl

import (
	"errors"
	"strings"
	"testing"
)

func TestEntrySelection(t *testing.T) {
	m, err := Compile(`
@compute @workgroup_size(width, 2) fn first() { put(); }
@compute @workgroup_size(1) fn second() {}
fn put() { dst[0] = value; }
@group(1) @binding(3) var<storage, read_write> dst: array<u32>;
@id(9) override value: u32;
override width: u32;
`)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		args map[string]float64
	}{
		{"", nil}, {"other", nil}, {"first", nil}, {"first", map[string]float64{"width": 4}},
		{"first", map[string]float64{"width": 4, "value": 18}},
		{"first", map[string]float64{"width": 256, "9": 1}},
		{"first", map[string]float64{"width": 4, "9": -1}},
	} {
		if _, err := m.Entry(Compute, c.name, c.args); err == nil {
			t.Errorf("expected error for %s %v", c.name, c.args)
		}
	}
	first, err := m.Entry(Compute, "first", map[string]float64{"width": 8, "9": 32})
	if err != nil {
		t.Fatal(err)
	}
	if first.Shader.WorkgroupSize != [3]int{8, 2, 1} || len(first.Resources) != 1 || first.Resources[0].Slot != (Slot{1, 3}) {
		t.Fatalf("first: %+v", first)
	}
	second, err := m.Entry(Compute, "second", nil)
	if err != nil || len(second.Resources) != 0 || second.Shader.WorkgroupSize != [3]int{1, 1, 1} {
		t.Fatalf("second: %+v %v", second, err)
	}
	if _, err := m.Entry(Compute, "first", nil); err == nil {
		t.Fatal("specializing the pipeline changed the original module")
	}
}

func TestStorageLayout(t *testing.T) {
	m, err := Compile(`
struct Item { position: vec3f, radius: f32, basis: mat3x3f, }
struct List { @size(8) count:u32, @align(32) data: array<Item> }
@group(0) @binding(0) var<storage> input: List;
@compute @workgroup_size(1) fn main(){let n=arrayLength(&input.data);let last=input.data[n-1];}`)
	if err != nil {
		t.Fatal(err)
	}
	e, err := m.Entry(Compute, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	r := e.Resources[0]
	if r.Kind != "read-only-storage" || r.Count == nil || r.Block.Size != 96 || r.Start != 32 || r.Stride != 64 {
		t.Fatalf("incorrect storage layout: %+v size %d", r, r.Block.Size)
	}
	fields := r.Block.Type.Struct.Fields[1].Type.Elem.Struct.Fields
	if fields[1].Offset != 12 || fields[2].Offset != 16 {
		t.Fatalf("incorrect item layout: %+v", fields)
	}
}

func TestTextureParameters(t *testing.T) {
	m, err := Compile(`
@group(0) @binding(1) var a:texture_2d<f32>;
@group(0) @binding(2) var b:texture_2d<f32>;
@group(0) @binding(3) var s:sampler;
fn get(t:texture_2d<f32>, uv:vec2f, smp:sampler) -> vec4f {
  let n:vec2<f32>=uv;
  return textureSample(t, smp, n);
}
@fragment fn image() -> @location(0) vec4f {
    return get(a,vec2f(0),s)+get(b,vec2f(0),s)+get(a,vec2f(1),s);
}
`)
	if err != nil {
		t.Fatal(err)
	}
	e, err := m.Entry(Fragment, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Textures) != 2 || e.Textures[0].Texture.Binding != 1 || e.Textures[1].Texture.Binding != 2 || len(e.Shader.Funcs) != 4 {
		t.Fatalf("got %d pairs, %d functions", len(e.Textures), len(e.Shader.Funcs))
	}
}

func TestConstants(t *testing.T) {
	for _, src := range []string{
		"const_assert f32(0xffffffff) == 4294967296.0;",
		"const_assert u32(0x100000000 - 1) == 0xffffffffu;",
		"const_assert (0xffff * 0xffff) > 0x7fffffff;",
		"const_assert -3.5 % 2.0 == -1.5;",
		"const a:array<vec2<u32>,1>=array(vec2u(42,0));const_assert a[0].x==42;",
		"const v = vec2(1, 0xffffffff);const n:vec2u = v;const_assert n.y==0xffffffffu;",
	} {
		if _, err := Compile(src); err != nil {
			t.Errorf("%s: %v", src, err)
		}
	}
}

func TestDiagnostics(t *testing.T) {
	const src = "// 🙂\r\n/* 文 */ invalid"
	_, err := Compile(src)
	var e *Error
	if !errors.As(err, &e) || e.Line != 2 || e.Column != 9 || e.Offset != 15 || e.Length != 7 {
		t.Fatalf("diagnostic: %#v", err)
	}
	for _, src := range []string{
		"/*", "/* nested /* */", "alias A = A;", "fn a(){b();} fn b(){a();}",
		"fn f(x:ptr<function,u32>){} fn g(){f(0u);}",
		"fn f(x:ptr<function,u32>){} fn g(){let a=0u;f(&a);}",
		"fn f(x:ptr<function,u32>){} fn g(){var a=0;f(&a);}",
		"fn f(x:ptr<function,u32>,y:ptr<function,u32>){} fn g(){var a=0u;f(&a,&a);}",
		"fn f(t:texture_2d<f32>){} fn g(t:texture_2d<u32>){f(t);}",
		"fn f(t:texture_2d<f32>){textureLoad(t,42,0);}",
		"fn g(){let val=123;let p=&val;}", "fn g(){var a:u32;let b=*a;}",
		"var<workgroup> s:buffer<5>;", "struct S {a:buffer<8>}", "var<workgroup> s:buffer;",
		"@group(0) @binding(0) var<uniform> s:buffer;",
		"var<workgroup> a:buffer<16>; fn f(){let x=a;}",
		"var<workgroup> a:buffer<16>; fn f(){let x=bufferView<vec2u>(&a,4);}",
		"var<workgroup> a:buffer<16>; fn f(){let x=bufferView<vec4u>(&a,16);}",
		"var<workgroup> a:buffer<16>; fn f(){let x=bufferView<atomic<u32>>(&a,0);}",
		"var<workgroup> a:buffer<16>; fn f(){let x=bufferArrayView<array<u32>>(&a,0,7);}",
		"var<workgroup> a:buffer<16>; fn f(){let x=bufferArrayView<array<u32>>(&a,4,16);}",
		"var<workgroup> a:u32; fn f(){let x=bufferLength(&a);}",
		"fn f(t:texture_2d<f32>,s:sampler){let x=textureGather(4,t,s,vec2f());}",
		"fn f(t:texture_2d<f32>,s:sampler){let x=textureGather(t,s,vec2f());}",
		"fn f(t:texture_3d<u32>,s:sampler){let x=textureGather(0,t,s,vec3f());}",
		"fn f(){var a:atomic<i32>;}", "var<workgroup> a:u32; fn f(){atomicLoad(&a);}",
		"var<workgroup> a:atomic<u32>; fn f(){a=12u;}",
		"@group(0) @binding(0) var<storage> b:atomic<u32>;",
		"@group(0) @binding(0) var<uniform> b:array<bool,2>;",
		"fn f(){let x=extractBits(1u,31u,2u);}", "fn g(){let x=insertBits(1u,3u,40u,0u);}",
		"fn f(){var x:i32;let y=workgroupUniformLoad(&x);}",
		"const x: f32 = 7u;", "const x: i32 = 0xffffffff;", "const x: u32 = -1;",
		"const x=2/0;", "const x=0x7fffffffffffffff+1;", "const x=vec3f(1,2);",
		"const x=array(0,1)[2];", "const_assert 2 > 3;",
		"@compute fn a(){}", "@compute @workgroup_size(257) fn a(){}",
		"@compute @workgroup_size(2,8,17) fn a(){}", "@vertex fn a(){}",
		"@compute @workgroup_size(1) fn a(){discard;}", "@fragment fn a(){workgroupBarrier();}",
		"@group(0) @binding(0) var<uniform> a:array<f32>;",
		"fn a(){let x=1;x=2;}", "fn a(){var x=vec3u();x.xx=vec2u();}",
		"fn a(){let p=vec2u(1,2);let v=p.z;}", "fn a(){var a:array<u32, 0xffffffff>;}",
		"fn a(){let v=" + strings.Repeat("(", 160) + "1" + strings.Repeat(")", 160) + ";}",
	} {
		if _, err := Compile(src); !errors.As(err, &e) {
			t.Errorf("expected a compilation diagnostic for %q, got %v", src, err)
		}
	}
}

func FuzzCompile(f *testing.F) {
	for _, src := range []string{
		"", "/* /* */ */", "const a = 1+2;", "fn f(){ let x=vec4f(0); }",
		"@compute @workgroup_size(1) fn f(){ for (var i=0;i<4;i++) {} }",
		"@fragment fn f()->@location(0) vec4f{return vec4f(0,1,0,1);}",
		"@group(0) @binding(0) var<storage,read_write> a:array<vec2u>;fn f(){a[1].x=3;}",
		"fn bump(p:ptr<function,u32>){ *p+=1; } fn f(){var a=0u;let b=&a; bump(b);}",
		"fn get(t:texture_2d<f32>)->vec4f{return textureLoad(t,vec2i(),0);}",
		"var<workgroup> v:atomic<i32>; fn f(){let x=atomicCompareExchangeWeak(&v,2,3);}",
		"const x=frexp(vec3f(1,2,3)); const y=ldexp(x.fract,x.exp);",
		"const_assert extractBits(0xFFu,4,4)==15u;",
		"var<workgroup> s:buffer<16>;fn f(){let p=bufferView<array<u32>>(&s,0);(*p)[0]=bufferLength(&s);}",
		"@group(0) @binding(0) var<storage> a:buffer;fn f(){let p=bufferArrayView<array<vec2f>>(&a,0,8);let n=arrayLength(p);}",
		"fn f(t:texture_2d<f32>,s:sampler){let x=textureGather(2,t,s,vec2f(0.5));}",
	} {
		f.Add(src)
	}
	f.Fuzz(func(t *testing.T, src string) {
		m, err := Compile(src)
		if err == nil {
			for _, stage := range []Stage{Vertex, Fragment, Compute} {
				_, _ = m.Entry(stage, "", nil)
			}
		}
	})
}
