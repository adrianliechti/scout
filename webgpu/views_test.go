package webgpu

import (
	"encoding/binary"
	"slices"
	"testing"
)

func checkBufferViews(t *testing.T, d *Device) {
	b := checked[*Buffer](t)(d.CreateBuffer(512, CopyDst|Storage, false))
	data := make([]byte, 512)
	for i, v := range []uint32{16, 12, 100, 200, 7, 11, 15, 19, 999} {
		binary.LittleEndian.PutUint32(data[256+4*i:], v)
	}
	if err := d.WriteBuffer(b, 0, data); err != nil {
		t.Fatal(err)
	}
	got := computeWords(t, d, d.CreateCommandEncoder(), `
requires buffer_view;
struct Data { tag: u32, words:array<u32>, }
@group(0) @binding(0) var<storage,read> src:buffer;
@group(0) @binding(1) var<storage,read_write> dst:buffer;
var<workgroup> local:buffer<32>;
@compute @workgroup_size(1) fn main() {
  let meta=*bufferView<vec4u>(&src,0);
  var offset=meta.x;
  var size=meta.y;
  let values=bufferArrayView<array<u32>>(&src,offset,size);
  let all=bufferView<array<u32>>(&src,offset);
  let s=bufferArrayView<Data>(&src,offset,size);
  offset=0u;
  size=4u;
  let out=bufferView<array<u32>>(&dst,0);
  out[0]=bufferLength(&src);
  out[1]=bufferLength(&local);
  out[2]=arrayLength(values);
  out[3]=arrayLength(all);
  out[4]=arrayLength(&s.words);
  out[5]=s.tag;
  out[6]=(*values)[1];
  out[7]=(*s).words[1];
  *bufferView<vec2u>(&local,8)=vec2u(17,20);
  *bufferView<vec2u>(&dst,32)=*bufferView<vec2u>(&local,8);
  out[10]=*bufferView<u32>(&src,meta.x+1u);
  // No read may escape the suballocation into the sentinel at byte 32.
  out[11]=*bufferView<u32>(&src,meta.x*2u);
  out[12]=arrayLength(out);
  out[13]=(*all)[3];
}`, []Binding{{BufferBinding: BufferBinding{Buffer: b, Offset: 256, Size: 32}}}, 14)
	if !slices.Equal(got, []uint32{32, 32, 3, 4, 2, 7, 11, 15, 17, 20, 7, 0, 14, 19}) {
		t.Errorf("buffer views returned %v", got)
	}
}
