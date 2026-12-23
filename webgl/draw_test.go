package webgl_test

import (
	"math"
	"testing"

	"github.com/adrianliechti/scout/webgl"
	"github.com/adrianliechti/scout/webgl/gl"
	"github.com/adrianliechti/scout/webgl/soft"
)

// Record what passed validation without including rasterization in timings.
type drawRecorder struct {
	webgl.Driver
	draws int
	attr  webgl.Attrib
	// serial is that of the last draw.
	serial uint64
}

func (r *drawRecorder) Draw(d *webgl.Draw) {
	r.draws++
	r.attr, r.serial = d.Attribs[0], d.Serial
}

func drawContext(t testing.TB, vertex string) (*webgl.Context, *drawRecorder, *webgl.ProgramObject) {
	t.Helper()
	r := &drawRecorder{Driver: soft.New()}
	c := webgl.New(r, true, webgl.DefaultAttributes, 8, 8)
	t.Cleanup(c.Close)
	p := c.CreateProgram()
	attach := func(kind uint32, source string) {
		s := c.CreateShader(kind)
		c.ShaderSource(s, source)
		c.CompileShader(s)
		if c.GetShaderParameter(s, gl.COMPILE_STATUS) != true {
			t.Fatal(c.GetShaderInfoLog(s))
		}
		c.AttachShader(p, s)
	}
	attach(gl.VERTEX_SHADER, vertex)
	attach(gl.FRAGMENT_SHADER, "precision mediump float; void main() { gl_FragColor = vec4(1.); }")
	c.BindAttribLocation(p, 0, "pos")
	c.LinkProgram(p)
	if c.GetProgramParameter(p, gl.LINK_STATUS) != true {
		t.Fatal(c.GetProgramInfoLog(p))
	}
	c.UseProgram(p)
	return c, r, p
}

const vertex = "attribute vec4 pos; void main() { gl_Position = pos; }"

func TestVertexInputBounds(t *testing.T) {
	c, r, _ := drawContext(t, vertex)
	buf := c.CreateBuffer()
	c.BindBuffer(gl.ARRAY_BUFFER, buf)
	c.VertexAttribPointer(0, 2, gl.FLOAT, false, false, 16, 4)
	c.EnableVertexAttribArray(0)
	draw := func(first, count, instances int32, want uint32) {
		t.Helper()
		wantDraws := r.draws
		if want == gl.NO_ERROR {
			wantDraws++
		}
		c.DrawArrays(gl.TRIANGLES, first, count, instances, true)
		if err := c.GetError(); err != want || r.draws != wantDraws {
			t.Fatalf("draw(%d, %d, %d): got error %#x and %d draws, want %#x and %d", first, count, instances, err, r.draws, want, wantDraws)
		}
	}
	draw(0, 3, 1, gl.INVALID_OPERATION)
	// Three 8-byte elements at offsets 4, 20, 36. Resize through an alias.
	c.BindBuffer(gl.COPY_WRITE_BUFFER, buf)
	c.BufferData(gl.COPY_WRITE_BUFFER, 44, nil, gl.STATIC_DRAW)
	draw(0, 3, 1, gl.NO_ERROR)
	draw(1, 3, 1, gl.INVALID_OPERATION)
	c.BufferData(gl.COPY_WRITE_BUFFER, 43, nil, gl.STATIC_DRAW)
	draw(0, 3, 1, gl.INVALID_OPERATION)
	c.VertexAttribDivisor(0, 2)
	draw(0, 3, 4, gl.NO_ERROR)
	draw(0, 3, 5, gl.INVALID_OPERATION)
	c.VertexAttribDivisor(0, 1)
	draw(0, 3, 4, gl.INVALID_OPERATION)
	c.VertexAttribDivisor(0, 0)
	c.VertexAttribPointer(0, 4, gl.UNSIGNED_INT_2_10_10_10_REV, true, false, 0, 0)
	draw(0, 10, 1, gl.NO_ERROR)
	draw(0, 11, 1, gl.INVALID_OPERATION)
	c.VertexAttribPointer(0, 4, gl.FLOAT, false, false, 0, math.MaxInt64-3)
	draw(0, 3, 1, gl.INVALID_OPERATION)
	c.VertexAttribPointer(0, 3, gl.FLOAT, false, false, 0, 0)
	draw(0, 3, 1, gl.NO_ERROR)
	c.DeleteBuffer(buf)
	draw(0, 3, 1, gl.INVALID_OPERATION)
}

func TestVertexInputBindings(t *testing.T) {
	c, r, p := drawContext(t, vertex)
	draw := func(want uint32) {
		t.Helper()
		c.DrawArrays(gl.TRIANGLES, 0, 3, 1, false)
		if err := c.GetError(); err != want {
			t.Fatalf("draw error %#x, want %#x", err, want)
		}
	}
	draw(gl.NO_ERROR)
	v := [4]uint32{math.Float32bits(0.75)}
	c.VertexAttrib(0, gl.FLOAT, v)
	draw(gl.NO_ERROR)
	if r.attr.Value != v {
		t.Fatal("stale constant attribute")
	}
	vao := c.CreateVertexArray()
	c.BindVertexArray(vao)
	c.BindBuffer(gl.ARRAY_BUFFER, c.CreateBuffer())
	c.BufferData(gl.ARRAY_BUFFER, 48, nil, gl.STATIC_DRAW)
	c.VertexAttribPointer(0, 4, gl.FLOAT, false, false, 0, 0)
	c.EnableVertexAttribArray(0)
	draw(gl.NO_ERROR)
	if r.attr.Buffer == nil || r.attr.Stride != 16 {
		t.Fatal("missing vertex buffer")
	}
	c.BindVertexArray(nil)
	draw(gl.NO_ERROR)
	if r.attr.Buffer != nil || r.attr.Value != v {
		t.Fatal("failed to restore default vertex array")
	}
	c.BindVertexArray(vao)
	draw(gl.NO_ERROR)
	c.DeleteVertexArray(vao)
	draw(gl.NO_ERROR)
	if r.attr.Buffer != nil {
		t.Fatal("deleted vertex array remains bound")
	}
	// An enabled attribute needs a buffer even if it is not active.
	c.EnableVertexAttribArray(1)
	draw(gl.INVALID_OPERATION)
	c.DisableVertexAttribArray(1)
	c.VertexAttrib(1, gl.INT, v)
	draw(gl.NO_ERROR)
	c.BindAttribLocation(p, 1, "pos")
	c.LinkProgram(p)
	draw(gl.INVALID_OPERATION)
	c.VertexAttrib(1, gl.FLOAT, v)
	draw(gl.NO_ERROR)
}

func TestIndexBounds(t *testing.T) {
	c, r, _ := drawContext(t, vertex)
	c.BindBuffer(gl.ARRAY_BUFFER, c.CreateBuffer())
	c.BufferData(gl.ARRAY_BUFFER, 48, nil, gl.STATIC_DRAW)
	c.VertexAttribPointer(0, 4, gl.FLOAT, false, false, 0, 0)
	c.EnableVertexAttribArray(0)
	c.BindBuffer(gl.ELEMENT_ARRAY_BUFFER, c.CreateBuffer())
	c.BufferData(gl.ELEMENT_ARRAY_BUFFER, 0, []byte{0, 0, 1, 0, 2, 0}, gl.STATIC_DRAW)
	draw := func(at int64, want uint32) {
		t.Helper()
		c.DrawElements(gl.TRIANGLES, 3, gl.UNSIGNED_SHORT, at, 1, "drawElements")
		if err := c.GetError(); err != want {
			t.Fatalf("draw at %d: error %#x, want %#x", at, err, want)
		}
	}
	draw(0, gl.NO_ERROR)
	draw(1, gl.INVALID_OPERATION)
	draw(math.MaxInt64-1, gl.INVALID_OPERATION)
	c.BufferSubData(gl.ELEMENT_ARRAY_BUFFER, 4, []byte{3, 0})
	draw(0, gl.INVALID_OPERATION)
	c.BufferSubData(gl.ELEMENT_ARRAY_BUFFER, 4, []byte{2, 0})
	draw(0, gl.NO_ERROR)
	if r.draws != 2 {
		t.Fatalf("got %d draws, want 2", r.draws)
	}
}

func TestCapabilities(t *testing.T) {
	c, _, _ := drawContext(t, vertex)
	for _, k := range []uint32{gl.BLEND, gl.CULL_FACE, gl.DEPTH_TEST, gl.DITHER, gl.POLYGON_OFFSET_FILL,
		gl.SAMPLE_ALPHA_TO_COVERAGE, gl.SAMPLE_COVERAGE, gl.SCISSOR_TEST, gl.STENCIL_TEST, gl.RASTERIZER_DISCARD} {
		if c.IsEnabled(k) != (k == gl.DITHER) {
			t.Errorf("wrong default for %#x", k)
		}
		c.Enable(k)
		if !c.IsEnabled(k) || c.GetParameter(k) != true {
			t.Errorf("enable failed for %#x", k)
		}
		c.Disable(k)
		if c.IsEnabled(k) || c.GetParameter(k) != false {
			t.Errorf("disable failed for %#x", k)
		}
	}
	c.EnableIndexed(gl.BLEND, 0, true)
	if !c.IsEnabled(gl.BLEND) || c.GetError() != gl.NO_ERROR {
		t.Fatal("indexed blend state did not reach isEnabled")
	}
	c.Lose()
	c.Restore()
	if c.IsEnabled(gl.BLEND) || !c.IsEnabled(gl.DITHER) {
		t.Fatal("capabilities survived context loss")
	}
}

func BenchmarkDrawElements(b *testing.B) {
	c, r, p := drawContext(b, `attribute vec3 pos, normal, tangent, binormal;
attribute vec2 uv;
uniform vec3 offset;
void main() { gl_Position = vec4(pos + normal + tangent + binormal + vec3(uv, 0.) + offset, 1.); }`)
	c.BindBuffer(gl.ARRAY_BUFFER, c.CreateBuffer())
	c.BufferData(gl.ARRAY_BUFFER, 1024, nil, gl.STATIC_DRAW)
	for i := range uint32(5) {
		c.VertexAttribPointer(i, 3, gl.FLOAT, false, false, 60, int64(i)*12)
		c.EnableVertexAttribArray(i)
	}
	c.BindBuffer(gl.ELEMENT_ARRAY_BUFFER, c.CreateBuffer())
	c.BufferData(gl.ELEMENT_ARRAY_BUFFER, 0, []byte{0, 0, 1, 0, 2, 0}, gl.STATIC_DRAW)
	u := c.GetUniformLocation(p, "offset")
	b.ReportAllocs()
	for b.Loop() {
		c.Uniform(u, gl.FLOAT, 3, []uint32{math.Float32bits(float32(r.draws)), 0, 0}, true)
		c.DrawElements(gl.TRIANGLES, 3, gl.UNSIGNED_SHORT, 0, 1, "drawElements")
	}
	if err := c.GetError(); err != gl.NO_ERROR || r.draws != b.N {
		b.Fatalf("got %d of %d draws, error %#x", r.draws, b.N, err)
	}
}

// DrawAgain is only for what nothing has changed since.
func TestDrawAgain(t *testing.T) {
	c, r, p := drawContext(t, "attribute vec4 pos; uniform vec2 shift; void main() { gl_Position = pos + shift.xyxy; }")
	args := [4]float64{gl.TRIANGLES, 0, 3}
	call := func(name string, f func()) {
		c.Begin(name)
		defer c.End()
		f()
	}
	draw := func() { c.DrawArrays(gl.TRIANGLES, 0, 3, 1, false) }
	shift := c.GetUniformLocation(p, "shift")
	again := func(what string, want bool) {
		t.Helper()
		n := r.draws
		if got := c.DrawAgain(false, args); got != want || r.draws-n != map[bool]int{true: 1}[want] {
			t.Errorf("%s: DrawAgain %v after %d draws, want %v", what, got, r.draws-n, want)
		}
	}
	again("nothing drawn", false)
	call("drawArrays", draw)
	again("the same", true)
	again("and again", true)
	if c.DrawAgain(true, args) || c.DrawAgain(false, [4]float64{gl.TRIANGLES, 0, 6}) {
		t.Error("another draw")
	}
	if !c.SetFloats(shift, 1, 2, []uint32{1, 2}) || c.SetFloats(shift, 1, 3, []uint32{1, 2, 3}) || c.SetFloats(shift, 1, 2, []uint32{1}) || c.SetFloats(nil, 1, 2, []uint32{1, 2}) {
		t.Error("SetFloats of other uniforms")
	}
	again("a uniform", true)
	serial := r.serial
	call("enable", func() { c.Enable(gl.BLEND) })
	again("other state", false)
	call("drawArrays", draw)
	if r.serial == serial {
		t.Error("two draws with other state have one serial")
	}
	// uniform1i(l, {valueOf() { drawArrays() }})
	call("uniform1i", func() { call("drawArrays", draw) })
	again("drawn by another function's argument", false)
	call("drawArrays", func() { call("enable", func() {}); draw() })
	again("an argument that did something first", true)
	call("drawArrays", func() { call("drawArrays", draw); c.DrawArrays(gl.TRIANGLES, 0, -1, 1, false) })
	again("the outer draw failed", false)
	for name, f := range map[string]func(){"EndFrame": c.EndFrame, "Resize": func() { c.Resize(4, 4) }, "Restore": func() { c.Lose(); c.Restore(); c.UseProgram(p) }, "Lose": c.Lose} {
		if name == "Lose" {
			defer func() { f(); again(name, false) }()
			continue
		}
		call("drawArrays", draw)
		f()
		again(name, false)
	}
}
