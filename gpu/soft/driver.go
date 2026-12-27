// Package soft implements gpu.ComputeDriver in Go. Rasterization uses
// multiple cores, as do independent compute workgroups.
//
// A draw runs its vertex shader at once and leaves its triangles waiting,
// sorted by the tiles of the target they touch. They are drawn when their
// result matters (or many wait), each tile by one goroutine: in the draws'
// order, and with a tile's pixels staying in the processor's cache.
package soft

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/gpu/shader"
)

type Driver struct {
	epoch   time.Time
	timing  *gpu.Timing
	workers []*worker
	target  target // what the waiting jobs draw to
	jobs    []*job
	free    []*job
	tris    []triangle
	tiles   [][]int32 // for each tile, the triangles; a job's clear is ^job
	tilesW  int
	verts   int // of all jobs
}

// New makes a driver.
func New() *Driver {
	d := &Driver{epoch: time.Now()}
	for range min(runtime.GOMAXPROCS(0), 16) {
		d.workers = append(d.workers, &worker{})
	}
	return d
}

// ShaderLimits are what shaders may use.
var shaderLimits = shader.Limits{
	VertexAttribs: 16, VertexUniformVectors: 1024, FragmentUniformVectors: 1024, VaryingVectors: 30,
	VertexTextures: 16, FragmentTextures: 16, CombinedTextures: 32, DrawBuffers: 8,
	VertexBlocks: 12, FragmentBlocks: 12, CombinedBlocks: 24, BlockSize: 65536, MinOffset: -8, MaxOffset: 7,
}

func (d *Driver) Info() gpu.Info {
	return gpu.Info{
		Name: "scout software renderer", Vendor: "scout", Software: true, Float32Filterable: true,
		Limits: gpu.Limits{
			TextureSize: 8192, CubeSize: 4096, Texture3DSize: 2048, ArrayLayers: 2048, RenderbufferSize: 8192, Viewport: 8192,
			Samples: 4, Anisotropy: 16, PointSize: 1024, LineWidth: 1, SubpixelBits: 8, Shaders: shaderLimits,
		},
	}
}

func (d *Driver) Close() { *d = Driver{} }

func (d *Driver) BeginTiming() *gpu.Timing {
	d.Flush()
	d.timing = &gpu.Timing{}
	d.timing.Start.N = time.Since(d.epoch).Nanoseconds()
	return d.timing
}

func (d *Driver) EndTiming() {
	d.Flush()
	d.timing.End.N = time.Since(d.epoch).Nanoseconds()
	d.timing = nil
}

func (d *Driver) SetInterrupt(f func() bool) {
	for _, w := range d.workers {
		w.interrupted = f
	}
}

// buffer is a gpu.Buffer in memory.
type buffer struct {
	d    *Driver
	b    []byte
	busy bool // waiting draws read uniforms from it
}

func (d *Driver) NewBuffer() gpu.Buffer { return &buffer{d: d} }

func (b *buffer) settle() {
	if b.busy {
		b.d.Flush()
	}
}

func (b *buffer) Resize(n int) {
	b.settle()
	if cap(b.b) >= n && cap(b.b) <= 2*n+64 {
		b.b = b.b[:n]
		return
	}
	b.b = make([]byte, n)
}

func (b *buffer) Write(at int, data []byte) {
	b.settle()
	copy(b.b[at:], data)
}
func (b *buffer) Bytes() []byte { return b.b }
func (b *buffer) Free()         { b.settle(); b.b = nil }

func (d *Driver) NewTexture(t gpu.TextureDesc) (gpu.Texture, error) {
	x := newTexture(t)
	x.drv = d
	return x, nil
}

// A WebGPU pipeline must report compilation errors when it is created.
// WebGL can defer compilation until a program is actually drawn.
type program struct {
	p      *shader.Program
	once   sync.Once
	vs, fs *code
	err    error
}

func (d *Driver) NewProgram(p *shader.Program) (gpu.Program, error) {
	prog := &program{p: p}
	if p.Vertex.WGSL && !prog.ready() {
		return nil, prog.err
	}
	return prog, nil
}
func (p *program) Free() {}

func (p *program) ready() bool {
	p.once.Do(func() {
		var fail string
		if p.vs, fail = compile(p.p, p.p.Vertex); fail != "" {
			p.err = fmt.Errorf("vertex shader: %s", fail)
			return
		}
		if p.fs, fail = compile(p.p, p.p.Fragment); fail != "" {
			p.err = fmt.Errorf("fragment shader: %s", fail)
		}
	})
	return p.vs != nil && p.fs != nil
}

// target is a gpu.Target with its images.
type target struct {
	desc           gpu.Target
	colors         [8]attachment
	n              int
	depth, stencil attachment
	w, h           int
	samples        int
}

// attachment is one image that is drawn to.
type attachment struct {
	t      *texture
	m      *image
	layer  int
	offset int // the layer's first pixel
}

func newAttachment(s gpu.Surface) attachment {
	t, _ := s.Texture.(*texture)
	if t == nil || s.Level >= len(t.levels) {
		return attachment{}
	}
	if s.ViewFormat != 0 && s.ViewFormat != t.desc.Format {
		view := *t
		view.desc.Format = s.ViewFormat
		view.srgb = s.ViewFormat == gpu.SRGB8A8
		t = &view
	}
	m := &t.levels[s.Level]
	return attachment{t, m, s.Layer, s.Layer * m.w * m.h}
}

func newTarget(t *gpu.Target) target {
	r := target{desc: *t, w: t.W, h: t.H, samples: 1, depth: newAttachment(t.Depth), stencil: newAttachment(t.Stencil)}
	r.desc.Colors = slices.Clone(t.Colors)
	r.n = min(len(t.Colors), 8)
	for i, c := range t.Colors[:r.n] {
		r.colors[i] = newAttachment(c)
	}
	for _, a := range append(r.colors[:r.n:r.n], r.depth, r.stencil) {
		if a.t != nil {
			r.samples = a.t.desc.Samples
		}
	}
	return r
}

func (t *target) same(o *gpu.Target) bool {
	d := &t.desc
	return d.W == o.W && d.H == o.H && d.Depth == o.Depth && d.Stencil == o.Stencil && slices.Equal(d.Colors, o.Colors)
}

func (d *Driver) drawsTo(t *texture) bool {
	if len(d.jobs) == 0 {
		return false
	}
	if d.target.depth.t == t || d.target.stencil.t == t {
		return true
	}
	for _, a := range d.target.desc.Colors {
		if a.Texture == t {
			return true
		}
	}
	return false
}

const (
	tileBits = 6
	tileSize = 1 << tileBits
)

// aim makes the waiting jobs those of a target.
func (d *Driver) aim(t *gpu.Target) {
	if len(d.jobs) > 0 {
		if d.target.same(t) {
			return
		}
		d.Flush()
	}
	d.target = newTarget(t)
	d.tilesW = (t.W + tileSize - 1) >> tileBits
	n := d.tilesW * ((t.H + tileSize - 1) >> tileBits)
	if cap(d.tiles) < n {
		d.tiles = make([][]int32, n)
	}
	d.tiles = d.tiles[:n]
}

// newJob returns a job for the target, from those done before.
func (d *Driver) newJob() *job {
	var j *job
	if n := len(d.free); n > 0 {
		j = d.free[n-1]
		d.free[n-1] = nil
		d.free = d.free[:n-1]
	} else {
		j = &job{}
	}
	j.target = &d.target
	return j
}

func (d *Driver) Finish() { d.Flush() }

// Flush draws what waits.
func (d *Driver) Flush() {
	if len(d.jobs) == 0 {
		return
	}
	var busy []int
	for i, t := range d.tiles {
		if len(t) > 0 {
			busy = append(busy, i)
		}
	}
	// Storage writes can address pixels or words in any tile. Run
	// those batches on one worker so atomics and ordinary accesses have
	// a defined execution order without racing other tiles.
	step := 1
	for _, j := range d.jobs {
		if j.fs != nil && j.fs.writes {
			step = len(busy)
			break
		}
	}
	d.parallel(len(busy), step, func(w *worker, i int) {
		t := busy[i]
		w.tile(d, t%d.tilesW, t/d.tilesW, d.tiles[t])
	})
	for _, i := range busy {
		d.tiles[i] = d.tiles[i][:0]
	}
	for _, j := range d.jobs {
		if j.counter != nil {
			j.counter.N += j.passed.Load()
		}
		for _, s := range j.env.textures {
			if s.t != nil {
				s.source.busy = false
			}
		}
		for _, b := range j.buffers {
			b.busy = false
		}
		if len(d.free) < 256 && cap(j.verts) < 1<<18 {
			// Keep the scratch storage, without retaining the program,
			// target or bound resources of a completed job.
			clear(j.env.textures)
			clear(j.env.blocks)
			*j = job{verts: j.verts[:0], u: j.u, env: env{uniforms: j.env.uniforms[:0], textures: j.env.textures[:0], blocks: j.env.blocks[:0]}}
			d.free = append(d.free, j)
		}
	}
	clear(d.jobs)
	d.jobs = d.jobs[:0]
	d.target = target{}
	d.tris = d.tris[:0]
	d.verts = 0
	for _, w := range d.workers {
		w.raster.job, w.env, w.u = nil, nil, nil
	}
}

// failure is a panic of a worker.
type failure struct {
	what  any
	stack []byte
}

func (f *failure) Error() string { return fmt.Sprintf("%v\n%s", f.what, f.stack) }

// parallel runs f for n pieces of work, with a worker for each goroutine;
// a goroutine takes step pieces at a time.
func (d *Driver) parallel(n, step int, f func(w *worker, i int)) {
	if n <= step || len(d.workers) == 1 {
		for i := range n {
			f(d.workers[0], i)
		}
		return
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	var failed atomic.Pointer[failure]
	defer func() { // a mistake here is the caller's to handle, not the end of the program
		if f := failed.Load(); f != nil {
			if f.what == gpu.ErrInterrupted {
				panic(gpu.ErrInterrupted)
			}
			panic(f)
		}
	}()
	for _, w := range d.workers[:min(len(d.workers), (n+step-1)/step)] {
		wg.Go(func() {
			defer func() {
				if r := recover(); r != nil {
					failed.Store(&failure{r, debug.Stack()})
					next.Store(int64(n))
				}
			}()
			for {
				i := int(next.Add(int64(step))) - step
				if i >= n {
					return
				}
				for k := i; k < min(i+step, n); k++ {
					f(w, k)
				}
			}
		})
	}
	wg.Wait()
}

// Mipmaps implements gpu.Driver.
func (d *Driver) Mipmaps(t gpu.Texture, base, last int) {
	x := t.(*texture)
	if x.busy || d.drawsTo(x) {
		d.Flush()
	}
	x.mipmaps(base, last)
}

func (d *Driver) Read(from gpu.Surface, r gpu.Rect, to []byte) {
	a := newAttachment(from)
	if a.t == nil {
		return
	}
	if d.drawsTo(from.Texture.(*texture)) {
		d.Flush()
	}
	size := a.t.desc.Format.Info().Bytes
	for y := range r.H {
		a.t.encode(a.m, a.offset+(r.Y+y)*a.m.w+r.X, to[y*r.W*size:], r.W)
	}
}

func (d *Driver) Copy(to gpu.Surface, x, y int, from gpu.Surface, r gpu.Rect) {
	// Copy raw bytes, independent of an attachment's color encoding.
	from.ViewFormat, to.ViewFormat = 0, 0
	a, b := newAttachment(from), newAttachment(to)
	if a.t == nil || b.t == nil {
		return
	}
	if d.drawsTo(a.t) || d.drawsTo(b.t) || b.t.busy {
		d.Flush()
	}
	row := make([]byte, r.W*r.H*a.t.desc.Format.Info().Bytes)
	d.Read(from, r, row)
	b.t.Write(to.Level, gpu.Box{X: x, Y: y, Z: to.Layer, W: r.W, H: r.H, D: 1}, row)
}
