package metal

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"

	"github.com/adrianliechti/scout/webgl"
	"github.com/adrianliechti/scout/webgl/glsl"
)

const triangle = `
void main() {
    vec2 p = vec2((gl_VertexID << 1) & 2, gl_VertexID & 2);
    gl_Position = vec4(2.0 * p - 1.0, 0.0, 1.0);
}`

func link(t testing.TB, d webgl.Driver, vs, fs string, feedback ...string) *glsl.Program {
	t.Helper()
	limits := d.Info().Limits.Shaders
	compile := func(src string, fragment bool) *glsl.Shader {
		t.Helper()
		s, err := glsl.Compile("#version 300 es\nprecision highp float;\n"+src, glsl.Options{WebGL2: true, Fragment: fragment, Limits: limits})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	p, err := glsl.Link(compile(vs, false), compile(fs, true), glsl.LinkOptions{WebGL2: true, Limits: limits, Feedback: feedback, Separate: len(feedback) > 1})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func draw(t testing.TB, d webgl.Driver, p *glsl.Program, dst *webgl.Target) *webgl.Draw {
	t.Helper()
	prog, err := d.NewProgram(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(prog.Free)
	r := webgl.Rect{W: dst.W, H: dst.H}
	return &webgl.Draw{Target: dst, Program: prog, Mode: webgl.Triangles, Count: 3, Instances: 1, Viewport: r, Scissor: r,
		DepthRange: [2]float32{0, 1}, Uniforms: make([]uint32, p.Words), Textures: make([]webgl.TextureUse, len(p.Samplers)),
		Blocks: make([]webgl.BufferRange, len(p.Blocks)), Attribs: make([]webgl.Attrib, 16)}
}

func canvas(t testing.TB, d webgl.Driver, w, h int) *webgl.Target {
	t.Helper()
	tex, err := d.NewTexture(webgl.TextureDesc{W: w, H: h, Format: webgl.RGBA8, Swizzle: webgl.NoSwizzle, Levels: 1, D: 1, Samples: 1, Target: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tex.Free)
	return &webgl.Target{W: w, H: h, Colors: []webgl.Surface{{Texture: tex}}}
}

func pixel(t testing.TB, d webgl.Driver, src webgl.Surface, x, y int, want [4]byte) {
	t.Helper()
	var out [4]byte
	d.Read(src, webgl.Rect{X: x, Y: y, W: 1, H: 1}, out[:])
	if out != want {
		t.Errorf("pixel (%d,%d) = %v, want %v", x, y, out, want)
	}
}

func floats(v ...float32) []byte {
	var out []byte
	for _, x := range v {
		out = binary.LittleEndian.AppendUint32(out, math.Float32bits(x))
	}
	return out
}

func TestSampling(t *testing.T) {
	d := open(t)
	target := canvas(t, d, 2, 2)
	for _, tc := range []struct {
		name, typ, expr string
		f               webgl.Format
		want            [4]byte
	}{
		{"depth", "sampler2D", "texture(s, vec2(0.5))", webgl.Depth32F, [4]byte{128, 0, 0, 255}},
		{"compare", "sampler2DShadow", "vec4(texture(s, vec3(0.5,0.5,0.25)))", webgl.Depth32F, [4]byte{255, 255, 255, 255}},
		{"integer", "usampler2D", "vec4(texelFetch(s, ivec2(0), 0)) / 255.0", webgl.RGBA8UI, [4]byte{1, 2, 3, 4}},
		{"fetch-offset", "usampler2D", "vec4(texelFetchOffset(s, ivec2(1), 0, ivec2(-1))) / 255.0", webgl.RGBA8UI, [4]byte{1, 2, 3, 4}},
		{"outside", "usampler2D", "vec4(texelFetch(s, ivec2(-1), 0))", webgl.RGBA8UI, [4]byte{}},
		{"outside-lod", "usampler2D", "vec4(texelFetch(s, ivec2(0), 2))", webgl.RGBA8UI, [4]byte{}},
		{"incomplete", "sampler2D", "texture(s, vec2(0.5))", webgl.R8, [4]byte{0, 0, 0, 255}},
		{"incomplete-size", "sampler2D", "vec4(textureSize(s, 0), 0, 1)", webgl.R8, [4]byte{0, 0, 0, 255}},
		{"incomplete-fetch", "sampler2D", "texelFetch(s, ivec2(3), 1)", webgl.R8, [4]byte{0, 0, 0, 255}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := link(t, d, triangle, "uniform highp "+tc.typ+" s; out vec4 color; void main() {color="+tc.expr+";}")
			c := draw(t, d, p, target)
			if tc.f != webgl.R8 {
				src := makeTexture(t, d, tc.f, 1, 1, 1)
				data := floats(0.5)
				if tc.f == webgl.RGBA8UI {
					data = []byte{1, 2, 3, 4}
				}
				src.Texture.Write(0, webgl.Box{W: 1, H: 1, D: 1}, data)
				c.Textures[0] = webgl.TextureUse{Texture: src.Texture, Sampler: webgl.SamplerState{Compare: tc.name == "compare", CompareFunc: webgl.Less}}
			}
			d.Draw(c)
			pixel(t, d, target.Colors[0], 0, 0, tc.want)
		})
	}
}

// Multiple queued draws must see their original buffer contents, even
// across in-place subrange updates, full replacement and explicit release.
func TestBufferUpdates(t *testing.T) {
	d := open(t)
	dst := canvas(t, d, 3, 1)
	p := link(t, d, triangle, `
layout(std140, row_major) uniform Params { mat2x3 m[2]; } u;
uniform int i;
out vec4 color;
void main(){color=vec4(u.m[i][1],1.0);}`)
	c := draw(t, d, p, dst)
	buf := d.NewBuffer()
	values := make([]byte, 256+p.Blocks[0].Size)
	values[256+48+4+3] = 0x3f // 0.5 in the first row, second column
	buf.Resize(len(values))
	buf.Write(0, values)
	c.Blocks[0] = webgl.BufferRange{At: 256, Bytes: len(values) - 256, Buffer: buf}
	c.Uniforms[0] = 1
	c.Scissor.W = 1
	d.Draw(c)
	buf.Write(256+48+16+4, floats(1))
	c.Scissor.X++
	d.Draw(c)
	clear(values)
	buf.Write(0, values)
	c.Scissor.X++
	d.Draw(c)
	buf.Free()
	pixel(t, d, dst.Colors[0], 0, 0, [4]byte{128, 0, 0, 255})
	pixel(t, d, dst.Colors[0], 1, 0, [4]byte{128, 255, 0, 255})
	pixel(t, d, dst.Colors[0], 2, 0, [4]byte{0, 0, 0, 255})
}

func TestFeedback(t *testing.T) {
	d := open(t)
	p := link(t, d, `
out vec2 pair;
void main(){
    pair=vec2(gl_VertexID, gl_InstanceID);
    gl_Position=vec4(0.,1.,-1.,1.);
}`, "out vec4 color; void main(){color=vec4(1);}", "pair", "gl_Position")
	c := draw(t, d, p, canvas(t, d, 2, 2))
	c.First, c.Count, c.Instances = 3, 4, 2
	c.Discard = true
	c.Feedback = &webgl.Feedback{}
	for _, size := range []int{6 * 8, 6 * 16} {
		buf := d.NewBuffer()
		buf.Resize(size + 4)
		buf.Write(0, make([]byte, size+4))
		c.Feedback.Buffers = append(c.Feedback.Buffers, webgl.BufferRange{Buffer: buf, At: 4, Bytes: size})
	}
	d.Draw(c)
	d.Flush()
	for i, want := range [][]byte{floats(3, 0, 4, 0, 5, 0, 3, 1, 4, 1, 5, 1), bytes.Repeat(floats(0, 1, -1, 1), 6)} {
		got := c.Feedback.Buffers[i].Buffer.Bytes()
		if !bytes.Equal(got, append(make([]byte, 4), want...)) {
			t.Errorf("feedback %d got %x, want prefix and %x", i, got, want)
		}
	}
}

// The index after a restart begins a new fan. GL uses the last vertex
// for flat varyings. Also exercise byte indices and per-instance data.
func TestIndexedInstances(t *testing.T) {
	d := open(t)
	p := link(t, d, `
layout(location=0) in vec2 pos;
layout(location=1) in vec2 rg;
flat out vec4 v;
void main(){
    gl_Position=vec4(pos * vec2(0.5,1.) + vec2(float(gl_InstanceID)-0.5,0.),0.,1.);
    v=vec4(rg, float(gl_VertexID)/255., 1.);
}`, `
flat in vec4 v;
out vec4 color;
void main(){color=gl_FrontFacing ? v : vec4(0);}`)
	dst := canvas(t, d, 8, 4)
	c := draw(t, d, p, dst)
	buf := func(b []byte) webgl.Buffer {
		v := d.NewBuffer()
		v.Resize(len(b))
		v.Write(0, b)
		return v
	}
	c.Attribs[0] = webgl.Attrib{Buffer: buf(floats(-1, -1, 1, -1, 1, 1, -1, 1)), Stride: 8, Size: 2, Type: webgl.Float}
	c.Attribs[1] = webgl.Attrib{Buffer: buf([]byte{10, 12, 14, 16}), Stride: 2, Size: 2, Type: webgl.UnsignedByte, Normalized: true, Divisor: 1}
	c.Index = buf([]byte{0, 0, 1, 2, 255, 0, 2, 3})
	c.Mode, c.Restart, c.IndexType, c.Instances = webgl.TriangleFan, true, webgl.UnsignedByte, 2
	c.First, c.Count = 1, 7
	c.Cull = webgl.CullBack
	c.Samples = &webgl.Counter{}
	d.Draw(c)
	d.Finish()
	if c.Samples.N != 1 {
		t.Errorf("visibility result: %d", c.Samples.N)
	}
	c.Cull = webgl.CullFront
	d.Draw(c)
	d.Finish()
	if c.Samples.N != 1 {
		t.Errorf("culled draw passed samples")
	}
	pixel(t, d, dst.Colors[0], 2, 0, [4]byte{10, 12, 2, 255})
	pixel(t, d, dst.Colors[0], 0, 3, [4]byte{10, 12, 3, 255})
	pixel(t, d, dst.Colors[0], 6, 0, [4]byte{14, 16, 2, 255})
	pixel(t, d, dst.Colors[0], 4, 3, [4]byte{14, 16, 3, 255})
}

func TestShaderValues(t *testing.T) {
	d := open(t)
	dst := canvas(t, d, 2, 2)
	p := link(t, d, triangle, `
uniform float k;
out vec4 color;
void modify(inout vec2 p, out vec2 q) { q=p.yx; p*=2.0; }
void main() {
    mat2 m=mat2(k,0.,0.,k);
    mat2 old=m++;
    --m;
    mat2 inv=inverse(-m);
    vec2 v=matrixCompMult(m, -inv)[0];
    vec4 a=vec4(k, k*0.5, 0.,0.);
    modify(a.xy, a.zw);
    vec2 whole;
    vec2 frac=modf(a.xy,whole);
    for(int j=0; j<2; ++j) v[j]*=k;
    color=vec4(v.x, frac.y, a.z, float(m==old && whole.x==1.0));
}`)
	c := draw(t, d, p, dst)
	c.Uniforms[0] = math.Float32bits(0.5)
	d.Draw(c)
	pixel(t, d, dst.Colors[0], 1, 1, [4]byte{128, 128, 64, 255})
}

// The caller reuses all its scratch space. A group needs the uniform row
// for each object, the state at submission, and a fresh instance ID of zero.
func TestDrawGroups(t *testing.T) {
	d := open(t)
	dst := canvas(t, d, 4, 1)
	other := canvas(t, d, 4, 1)
	p := link(t, d, `
layout(location=0) in float green;
uniform vec2 xy;
flat out vec2 gb;
void main() {
    vec2 p = vec2((gl_VertexID << 1) & 2, gl_VertexID & 2);
    gl_Position = vec4((p.x+xy.x)*0.5-1.0, 2.0*p.y-1.0, 0.0, 1.0);
    gb = vec2(green, gl_InstanceID);
}`, `
uniform vec2 xy;
flat in vec2 gb;
out vec4 color;
void main(){color=vec4(xy.y, gb, 1.0);}`)
	c := draw(t, d, p, dst)
	b := d.NewBuffer()
	b.Resize(1)
	b.Write(0, []byte{42})
	c.Attribs[0] = webgl.Attrib{Buffer: b, Size: 1, Stride: 1, Divisor: 1, Normalized: true, Type: webgl.UnsignedByte}
	submit := func(x, red float32) {
		c.Uniforms[0], c.Uniforms[1] = math.Float32bits(x), math.Float32bits(red/255)
		d.Draw(c)
	}
	// Cross the 4 KiB setBytes boundary and overwrite earlier pixels.
	for range 200 {
		submit(0, 10)
		submit(1, 20)
		submit(0, 30)
	}
	if d.group.n != 600 {
		t.Fatalf("grouped %d draws, want 600", d.group.n)
	}
	c.Scissor.X, c.Scissor.W = 2, 2
	submit(1, 99) // outside the new scissor
	submit(2, 40)
	b.Write(0, []byte{84})
	submit(3, 50)
	first := dst.Colors[0]
	dst.Colors[0] = other.Colors[0]
	submit(3, 60)
	c.Attribs[0] = webgl.Attrib{}
	clear(c.Uniforms)
	d.Flush()
	b.Free()
	for x, want := range [][4]byte{{30, 42, 0, 255}, {20, 42, 0, 255}, {40, 42, 0, 255}, {50, 84, 0, 255}} {
		pixel(t, d, first, x, 0, want)
	}
	pixel(t, d, other.Colors[0], 3, 0, [4]byte{60, 84, 0, 255})
}

func TestGroupedDrawSubmission(t *testing.T) {
	d := open(t)
	dst := canvas(t, d, 2, 1)
	p := link(t, d, triangle, "uniform vec4 tint; out vec4 color; void main(){color = tint;}")
	c := draw(t, d, p, dst)
	c.Scissor.W = 1
	c.Uniforms[0], c.Uniforms[3] = math.Float32bits(1), math.Float32bits(1)
	for range maxBatchWork {
		d.Draw(c)
	}
	// A new group should start the GPU on the first one, without a
	// readback, finish or explicit flush.
	c.Scissor.X = 1
	c.Uniforms[0], c.Uniforms[1] = 0, math.Float32bits(1)
	d.Draw(c)
	if len(d.pending) == 0 {
		t.Fatal("first group still waiting for submission")
	}
	pixel(t, d, dst.Colors[0], 0, 0, [4]byte{255, 0, 0, 255})
	pixel(t, d, dst.Colors[0], 1, 0, [4]byte{0, 255, 0, 255})

	// One draw with many instances should remain a single unit of work.
	c.Instances = maxBatchWork
	d.Draw(c)
	if len(d.pending) != 0 {
		t.Fatal("counted individual instances as separate WebGL draws")
	}
}

// Draws with one serial are a group without another look at them, and those
// with different ones are only if they are the same.
func TestDrawSerials(t *testing.T) {
	d := open(t)
	dst := canvas(t, d, 4, 1)
	p := link(t, d, triangle, "uniform vec4 tint; out vec4 color; void main(){color = tint;}")
	c := draw(t, d, p, dst)
	at := func(serial uint64, x int, red float32) {
		c.Serial, c.Scissor.X, c.Scissor.W = serial, x, 1
		c.Uniforms[0], c.Uniforms[3] = math.Float32bits(red), math.Float32bits(1)
		d.Draw(c)
	}
	group := func(what string, n int) {
		t.Helper()
		if d.group.n != n {
			t.Errorf("%s: a group of %d draws, want %d", what, d.group.n, n)
		}
	}
	at(7, 0, 0)
	at(7, 0, 1)
	group("one serial", 2)
	at(8, 0, 1)
	group("another, the same state", 3)
	at(9, 1, 1)
	group("another state", 1)
	d.drainDraws()
	at(9, 1, 0)
	group("after the group was drawn", 1)
	at(0, 2, 1)
	at(0, 3, 0)
	group("without serials", 1)
	for x, red := range []byte{255, 0, 255, 0} {
		pixel(t, d, dst.Colors[0], x, 0, [4]byte{red, 0, 0, 255})
	}
}

// The page may be ahead of the GPU by so many command buffers, or by so much
// memory.
func TestAhead(t *testing.T) {
	d := open(t)
	dst := canvas(t, d, 256, 256)
	p := link(t, d, triangle, `uniform vec4 tint; out vec4 color; void main(){
		vec4 c = tint; for (int i = 0; i < 400; i++) c = fract(sin(c * 1.7 + gl_FragCoord.xyxy)); color = c; }`)
	c := draw(t, d, p, dst)
	for _, size := range []int{0, 40 << 20} {
		most, bytes := 0, 0
		for range 3 * maxPending {
			c.Uniforms[0]++
			d.Draw(c)
			d.transient += size
			d.Flush()
			most, bytes = max(most, len(d.pending)), max(bytes, d.flying)
			sum := 0
			for _, s := range d.pending {
				sum += s.transient
			}
			if sum != d.flying {
				t.Fatalf("%d bytes are pending, not %d", sum, d.flying)
			}
		}
		if most >= maxPending || bytes >= maxFlying && most >= minPending {
			t.Errorf("draws with %d bytes: %d command buffers with %d bytes at once", size, most, bytes)
		}
		if size == 0 && most < minPending {
			t.Errorf("the page waited with %d command buffers pending", most)
		}
		d.Finish()
		if len(d.pending) != 0 || d.flying != 0 {
			t.Errorf("%d command buffers with %d bytes after Finish", len(d.pending), d.flying)
		}
	}
}

// Keep several large uniform streams in flight. Mutating a sampled texture
// and starting a visibility query must each drain the group before it.
func TestQueuedFrames(t *testing.T) {
	d := open(t)
	p := link(t, d, triangle, `
uniform vec4 tint;
uniform sampler2D s;
out vec4 color;
void main(){color = tint * texture(s,vec2(0.5));}`)
	src := makeTexture(t, d, webgl.RGBA8, 1, 1, 1)
	c := draw(t, d, p, canvas(t, d, 2, 1))
	c.Textures[0].Texture = src.Texture
	tint := p.Uniforms[0].Word // first non-sampler uniform
	for i := range 4 {
		c.Uniforms[tint+i] = math.Float32bits(1)
	}
	var frames []webgl.Surface
	for i := range 5 {
		if i != 0 {
			c.Target = canvas(t, d, 2, 1)
		}
		frames = append(frames, c.Target.Colors[0])
		c.Uniforms[tint] = math.Float32bits(float32(i+1) / 255)
		for x := range 2 {
			c.Scissor.X, c.Scissor.W = x, 1
			src.Texture.Write(0, webgl.Box{W: 1, H: 1, D: 1}, []byte{255, byte(x + 1), 0, 255})
			for range 300 {
				d.Draw(c)
			}
		}
		d.Flush()
	}
	// The first draws do not count towards this query.
	d.Draw(c)
	c.Samples = &webgl.Counter{}
	c.Cull = webgl.CullBoth
	d.Draw(c)
	src.Texture.Free()
	d.Finish()
	if c.Samples.N != 0 {
		t.Errorf("culled draw passed samples")
	}
	for i, frame := range frames {
		for x := range 2 {
			pixel(t, d, frame, x, 0, [4]byte{byte(i + 1), byte(x + 1), 0, 255})
		}
	}
}

func TestMixedAttachments(t *testing.T) {
	d := open(t)
	dst := canvas(t, d, 4, 4)
	// A smaller integer attachment restricts the framebuffer to its size.
	dst.W, dst.H = 2, 2
	dst.Colors = append(dst.Colors, makeTexture(t, d, webgl.RGBA8UI, 2, 2, 1))
	p := link(t, d, triangle, `
layout(location=0) out vec4 a;
layout(location=1) out highp uvec4 b;
void main(){ a=vec4(1.); b=uvec4(1,2,3,4); }`)
	c := draw(t, d, p, dst)
	d.Draw(c)
	pixel(t, d, dst.Colors[1], 1, 1, [4]byte{1, 2, 3, 4})
	pixel(t, d, dst.Colors[0], 0, 0, [4]byte{255, 255, 255, 255})
	pixel(t, d, dst.Colors[0], 2, 2, [4]byte{})
	// A blit is clipped to the smaller framebuffer, including when the
	// larger attachment contains nonzero pixels outside the intersection.
	dst.Colors[0].Texture.Write(0, webgl.Box{X: 2, Y: 2, W: 1, H: 1, D: 1}, []byte{255, 0, 0, 255})
	to := canvas(t, d, 4, 4)
	r := webgl.Rect{W: 4, H: 4}
	d.Blit(&webgl.Blit{From: dst, To: to, Color: true, Src: r, Dst: r, Scissor: r})
	pixel(t, d, to.Colors[0], 0, 0, [4]byte{255, 255, 255, 255})
	pixel(t, d, to.Colors[0], 2, 2, [4]byte{})
}

func TestMultisampleDepthStencil(t *testing.T) {
	d := open(t)
	src := makeTexture(t, d, webgl.Depth24Stencil8, 4, 4, 4)
	dst := makeTexture(t, d, webgl.Depth24Stencil8, 4, 4, 1)
	from := &webgl.Target{W: 4, H: 4, Depth: src, Stencil: src}
	to := &webgl.Target{W: 4, H: 4, Depth: dst, Stencil: dst}
	r := webgl.Rect{W: 4, H: 4}
	d.Clear(&webgl.Clear{Target: from, Scissor: r, Depth: true, DepthValue: 1, Stencil: true, StencilValue: 72, StencilMask: 255})
	d.Blit(&webgl.Blit{From: from, To: to, Depth: true, Stencil: true, Src: r, Dst: r, Scissor: webgl.Rect{W: 1, H: 1}})
	pixel(t, d, dst, 0, 0, [4]byte{72, 255, 255, 255})
	pixel(t, d, dst, 1, 1, [4]byte{})
}
