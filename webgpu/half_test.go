package webgpu

import (
	"slices"
	"testing"

	"github.com/adrianliechti/scout/webgpu/wgsl"
)

func checkHalf(t *testing.T, d *Device) {
	for _, c := range []struct {
		name, src string
		want      []uint32
	}{
		{"layout", `
struct Block {
  a: f16,
  b: vec3h,
  c: f16,
  d: array<vec2h, 2>
}
@group(0) @binding(0) var<storage, read_write> buf: Block;
@compute @workgroup_size(1) fn main() {
  buf.a = 1.0h;
  buf.b = vec3h(-2.0h, 0.5h, 2.0h);
  buf.c = 4;
  buf.d[0] = buf.b.yx;
  buf.d[1] = vec2h(buf.a, buf.c);
}`, []uint32{0x00003c00, 0, 0x3800c000, 0x44004000, 0xc0003800, 0x44003c00}},
		{"workgroup", `
var<workgroup> a: array<f16, 8>;
@group(0) @binding(0) var<storage, read_write> buf: array<f16>;
@compute @workgroup_size(8) fn main(@builtin(local_invocation_index) i: u32) {
  a[i] = f16(i + 1u);
  workgroupBarrier();
  buf[i] = a[7u - i];
}`, []uint32{0x47004800, 0x45004600, 0x42004400, 0x3c004000}},
		{"conversion", `
@group(0) @binding(0) var<storage, read_write> buf: array<u32>;
@compute @workgroup_size(1) fn main(@builtin(local_invocation_index) i: u32) {
  let pair = bitcast<vec2h>(0xc0003c00u + i);
  let value = (pair.x + 0.0002h) - 1.0;
  buf[0] = bitcast<u32>(pair.yx);
  buf[1] = bitcast<u32>(f32(value));
  buf[2] = bitcast<u32>(i32(pair.y) >> 1u);
  buf[3] = bitcast<u32>(pair * vec2h(2.0h, -2.0h));
  let four = bitcast<vec4h>(vec2u(buf[0], buf[3]));
  let words = bitcast<vec2u>(four.wzyx);
  buf[4] = words.x;
  buf[5] = words.y;
}`, []uint32{0x3c00c000, 0, 0xffffffff, 0x44004000, 0x40004400, 0xc0003c00}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := computeWithLayout(t, d, d.CreateCommandEncoder(), nil, "enable f16;\n"+c.src, nil, len(c.want), "shader-f16")
			if !slices.Equal(got, c.want) {
				t.Errorf("got %08x, want %08x", got, c.want)
			}
		})
	}
}

func TestHalfFeature(t *testing.T) {
	features := []string{"shader-f16"}
	for _, c := range []struct {
		src      string
		features []string
	}{
		{"enable f16; var<private> h: f16;", nil},
		{"var<private> h: f16;", features},
		{"var<private> h: vec2h;", features},
		{"fn f() { let v = 1.0h; }", features},
		{"enable f16; fn f() { let v = bitcast<u32>(1.0h); }", features},
		{"enable f16; fn f() { let v = bitcast<vec3h>(0u); }", features},
		{"enable f16; fn f() { let v = 1.0h + 2.0f; }", features},
		{"enable f16; fn f() { let v: f16 = 1.0f; }", features},
	} {
		if _, err := wgsl.CompileWithFeatures(c.src, c.features); err == nil {
			t.Errorf("accepted %q with %v", c.src, c.features)
		}
	}
}
