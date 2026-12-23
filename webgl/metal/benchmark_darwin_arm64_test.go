//go:build !ios

package metal

import (
	"math"
	"testing"

	"github.com/adrianliechti/scout/webgl"
	"github.com/adrianliechti/scout/webgl/soft"
)

// Include the wait and CPU readback used when presenting a canvas. Warm
// the pipeline first so that compilation isn't charged to steady-state frames.
func BenchmarkDrawRead(b *testing.B) {
	for _, backend := range []string{"Metal", "Software"} {
		b.Run(backend, func(b *testing.B) {
			var d webgl.Driver
			if backend == "Metal" {
				d = open(b)
			} else {
				d = soft.New()
				b.Cleanup(d.Close)
			}
			const w, h = 1024, 768
			dst := canvas(b, d, w, h)
			p := link(b, d, triangle, `
uniform float phase;
out vec4 color;
void main(){
    vec2 uv=gl_FragCoord.xy/vec2(1024.,768.);
    float a=sin(phase+uv.x*32.)+cos(phase+uv.y*24.);
    color=vec4(uv,0.5+0.25*a,1.);
}`)
			c := draw(b, d, p, dst)
			out := make([]byte, 4*w*h)
			frame := func() {
				d.Draw(c)
				d.Read(dst.Colors[0], c.Viewport, out)
			}
			frame()
			if out[3] != 255 || out[len(out)-4] != 255 {
				b.Fatalf("did not render the full frame")
			}
			b.SetBytes(int64(len(out)))
			b.ReportAllocs()
			var phase float32
			for b.Loop() {
				phase += 0.02
				c.Uniforms[0] = math.Float32bits(phase)
				frame()
			}
		})
	}
}

// Model a WebGL 1 scene that repeatedly submits the same indexed mesh with
// a different transform. Include clearing, synchronizing and reading a frame.
func BenchmarkRepeatedDraws(b *testing.B) {
	d := open(b)
	dst := canvas(b, d, 1024, 1024)
	p := link(b, d, `
layout(location=0) in vec2 pos;
uniform mat4 transform;
void main() { gl_Position = transform * vec4(pos, 0.0, 1.0); }`,
		"out vec4 color; void main(){color=vec4(1);}")
	c := draw(b, d, p, dst)
	buffer := func(data []byte) webgl.Buffer {
		buf := d.NewBuffer()
		buf.Resize(len(data))
		buf.Write(0, data)
		return buf
	}
	c.Attribs[0] = webgl.Attrib{Buffer: buffer(floats(0, 0, .009, 0, 0, .018)), Size: 2, Stride: 8, Type: webgl.Float}
	c.Index, c.IndexType = buffer([]byte{0, 0, 1, 0, 2, 0}), webgl.UnsignedShort
	for _, i := range []int{0, 5, 10, 15} {
		c.Uniforms[i] = math.Float32bits(1)
	}
	clear := &webgl.Clear{Target: dst, Scissor: c.Viewport, Color: []bool{true}, Write: allChannels}
	out := make([]byte, dst.W*dst.H*4)
	frame := func() {
		d.Clear(clear)
		for y := range 100 {
			c.Uniforms[13] = math.Float32bits(float32(y)/50 - 1)
			for x := range 200 {
				c.Uniforms[12] = math.Float32bits(float32(x)/100 - 1)
				d.Draw(c)
			}
		}
		d.Read(dst.Colors[0], c.Viewport, out)
	}
	frame()
	if out[0] != 255 || out[len(out)-1] != 0 {
		b.Fatal("missing or oversized geometry")
	}
	b.ReportAllocs()
	for b.Loop() {
		frame()
	}
	b.ReportMetric(20000, "draws/frame")
}
