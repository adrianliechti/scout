package soft_test

import (
	"math"
	"testing"

	"github.com/adrianliechti/scout/webgl"
	"github.com/adrianliechti/scout/webgl/gl"
	"github.com/adrianliechti/scout/webgl/soft"
)

type page struct {
	*webgl.Context
	t *testing.T
}

func open(t *testing.T, v2 bool, a webgl.Attributes, w, h int) page {
	c := webgl.New(soft.New(), v2, a, w, h)
	c.Report = func(s string) { t.Log(s) }
	t.Cleanup(c.Close)
	return page{c, t}
}

func (p page) program(vs, fs string) *webgl.ProgramObject {
	p.t.Helper()
	o := p.CreateProgram()
	for _, s := range []struct {
		kind uint32
		src  string
	}{{gl.VERTEX_SHADER, vs}, {gl.FRAGMENT_SHADER, fs}} {
		sh := p.CreateShader(s.kind)
		p.ShaderSource(sh, s.src)
		p.CompileShader(sh)
		if p.GetShaderParameter(sh, gl.COMPILE_STATUS) != true {
			p.t.Fatal(p.GetShaderInfoLog(sh))
		}
		p.AttachShader(o, sh)
	}
	p.LinkProgram(o)
	if p.GetProgramParameter(o, gl.LINK_STATUS) != true {
		p.t.Fatal(p.GetProgramInfoLog(o))
	}
	p.UseProgram(o)
	return o
}

func floats(v ...float32) []byte {
	b := make([]byte, 0, 4*len(v))
	for _, f := range v {
		u := math.Float32bits(f)
		b = append(b, byte(u), byte(u>>8), byte(u>>16), byte(u>>24))
	}
	return b
}

func (p page) array(prog *webgl.ProgramObject, name string, size int32, v ...float32) {
	p.t.Helper()
	b := p.CreateBuffer()
	p.BindBuffer(gl.ARRAY_BUFFER, b)
	p.BufferData(gl.ARRAY_BUFFER, int64(4*len(v)), floats(v...), gl.STATIC_DRAW)
	at := p.GetAttribLocation(prog, name)
	if at < 0 {
		p.t.Fatalf("no attribute %s", name)
	}
	p.EnableVertexAttribArray(uint32(at))
	p.VertexAttribPointer(uint32(at), size, gl.FLOAT, false, false, 0, 0)
}

func (p page) at(x, y int) [4]byte {
	w, h := p.Size()
	pix := make([]byte, 4*w*h)
	p.Pixels(pix)
	return [4]byte(pix[4*(y*w+x):])
}

func (p page) ok() {
	p.t.Helper()
	if e := p.GetError(); e != 0 {
		p.t.Fatalf("error %#x", e)
	}
}

func TestTriangle(t *testing.T) {
	for _, aa := range []bool{false, true} {
		p := open(t, false, webgl.Attributes{Alpha: true, Depth: true, Antialias: aa}, 100, 60)
		o := p.program(`attribute vec2 p; varying vec2 v; void main() { v = p * .5 + .5; gl_Position = vec4(p, 0, 1); }`,
			`precision mediump float; varying vec2 v; uniform vec4 k; void main() { gl_FragColor = vec4(v, 0, 1) * k; }`)
		p.array(o, "p", 2, -1, -1, 1, -1, -1, 1)
		p.Uniform(p.GetUniformLocation(o, "k"), gl.FLOAT, 4, []uint32{math.Float32bits(1), math.Float32bits(1), math.Float32bits(1), math.Float32bits(1)}, false)
		p.ClearColor(0, 0, 1, 1)
		p.Clear(gl.COLOR_BUFFER_BIT | gl.DEPTH_BUFFER_BIT)
		p.DrawArrays(gl.TRIANGLES, 0, 3, 1, false)
		p.ok()
		for _, c := range []struct {
			x, y int
			want [4]byte
		}{{0, 59, [4]byte{1, 2, 0, 255}}, {99, 0, [4]byte{0, 0, 255, 255}}, {20, 40, [4]byte{52, 83, 0, 255}}, {50, 30, [4]byte{}}} {
			got := p.at(c.x, c.y)
			if c.want == ([4]byte{}) {
				t.Logf("aa %v edge %v", aa, got)
				continue
			}
			for i := range got {
				if d := int(got[i]) - int(c.want[i]); d > 1 || d < -1 {
					t.Errorf("aa %v (%d, %d): %v, want %v", aa, c.x, c.y, got, c.want)
					break
				}
			}
		}
	}
}
