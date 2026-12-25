package metal

import (
	"encoding/binary"
	"fmt"
	"runtime"
	"sync"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/gpu/shader"
)

type driver struct {
	device, queue object
	info          gpu.Info
	close         sync.Once

	group           drawGroup
	resources       *arena
	states          *resource
	samplers        cache[gpu.SamplerState]
	tests           cache[depthStencil]
	helpers         cache[helperKey]
	black           map[*shader.Type]*texture
	validateIndexed object

	// One ordinary (retaining) command buffer at a time. The encoder may
	// survive several WebGL calls, always in the order they were made.
	command, render, blit object
	target                attachments
	serial, completed     uint64
	fenced                uint64
	fence                 *gpu.Fence
	work, transient       int
	queries               []query
	timing                *gpu.Timing
	epoch                 int64
	pending               []submission
	flying                int     // the transient bytes of those pending
	borrowed              *buffer // keeps the last Buffer.Bytes slice alive
	spare                 []staging
	spareBytes            int
	returned              returned
}

func newDriver() (gpu.Driver, error) {
	create, err := loadMetal()
	if err != nil {
		return nil, err
	}
	defer pool().drain()
	device := create()
	if device == 0 {
		return nil, ErrUnavailable
	}
	queue := device.send("newCommandQueue")
	if queue == 0 {
		device.release()
		return nil, fmt.Errorf("metal: cannot create command queue")
	}
	samples := 1
	if device.send("supportsTextureSampleCount:", 4) != 0 {
		samples = 4
	}
	d := &driver{device: device, queue: queue, black: make(map[*shader.Type]*texture)}
	d.info = gpu.Info{
		Name: device.send("name").text() + " (Metal)", Vendor: "Apple", Backend: "Metal",
		Float32Filterable: device.send("supports32BitFloatFiltering") != 0,
		ShaderF16:         true,
		Limits: gpu.Limits{
			TextureSize: 8192, CubeSize: 8192, Texture3DSize: 2048, ArrayLayers: 2048,
			RenderbufferSize: 8192, Viewport: 8192, Samples: samples,
			Anisotropy: 16, PointSize: 511, LineWidth: 1, SubpixelBits: 8,
			Shaders: shader.Limits{
				VertexAttribs: 16, VertexUniformVectors: 1024, FragmentUniformVectors: 1024, VaryingVectors: 30,
				VertexTextures: 16, FragmentTextures: 16, CombinedTextures: 32, DrawBuffers: 8,
				VertexBlocks: 12, FragmentBlocks: 12, CombinedBlocks: 24, BlockSize: 65536, MinOffset: -8, MaxOffset: 7,
			},
		},
	}
	d.resources = &arena{live: make(map[*resource]struct{})}
	d.states = d.resources.add()
	return d, nil
}

func (d *driver) Info() gpu.Info { return d.info }

func (d *driver) Close() {
	d.close.Do(func() {
		defer pool().drain()
		d.submit()
		for len(d.pending) > 0 {
			d.wait()
		}
		d.group = drawGroup{}
		for _, b := range d.spare {
			b.release()
		}
		d.spare = nil
		d.returned.close()
		d.resources.close()
		d.queue.release()
		d.device.release()
		d.black, d.borrowed = nil, nil
		d.queue, d.device = 0, 0
	})
}

// WebGL objects may disappear without an explicit delete. Keep the native
// handles in a separate arena, so Close can release them all and GC can
// reclaim individual resources while a page is still alive. A record must
// never point back to its owner.
type arena struct {
	mu   sync.Mutex
	live map[*resource]struct{}
}

type resource struct {
	arena *arena
	ids   []object
}

func (a *arena) add() *resource {
	a.mu.Lock()
	defer a.mu.Unlock()
	r := &resource{arena: a}
	a.live[r] = struct{}{}
	return r
}

func track[T any](d *driver, owner *T) *resource {
	r := d.resources.add()
	runtime.AddCleanup(owner, (*resource).Free, r)
	return r
}

func (r *resource) own(o object) object {
	if o != 0 {
		r.ids = append(r.ids, o)
	}
	return o
}

func (r *resource) drop(o object) {
	for i, id := range r.ids {
		if id == o {
			n := len(r.ids) - 1
			r.ids[i] = r.ids[n]
			r.ids = r.ids[:n]
			// An evicted sampler may already be in the draw's bindings.
			// Keep it alive until the encoder has retained it.
			id.send("autorelease")
			return
		}
	}
}

func (r *resource) release() {
	for _, id := range r.ids {
		id.release()
	}
	r.ids = nil
}

func (r *resource) Free() {
	a := r.arena
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.live[r]; ok {
		delete(a.live, r)
		defer pool().drain()
		r.release()
	}
}

func (a *arena) close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for r := range a.live {
		r.release()
	}
	a.live = nil
}

// Bound caches of immutable Metal state. A command retains everything it
// uses, so eviction doesn't have to wait for the GPU.
type cache[K comparable] map[K]object

func (m *cache[K]) put(owner *resource, k K, id object) object {
	if *m == nil {
		*m = make(cache[K])
	}
	if len(*m) >= 256 {
		for key, old := range *m {
			owner.drop(old)
			delete(*m, key)
			break
		}
	}
	(*m)[k] = owner.own(id)
	return id
}

type query struct {
	counter *gpu.Counter
	result  object
}

type submission struct {
	command   object
	serial    uint64
	transient int
	queries   []query
	timing    *gpu.Timing
}

func (d *driver) commands() object {
	d.borrowed = nil
	if d.command == 0 {
		d.command = d.queue.send("commandBuffer").retain()
		if d.command == 0 {
			panic("metal: cannot create command buffer")
		}
		d.serial++
	}
	d.work++
	return d.command
}

func (d *driver) end() {
	if d.render != 0 {
		d.render.send("endEncoding")
		d.render.release()
		d.render = 0
		d.target = attachments{}
	}
	if d.blit != 0 {
		d.blit.send("endEncoding")
		d.blit.release()
		d.blit = 0
	}
}

func (d *driver) transfer() object {
	cmd := d.commands()
	if d.blit == 0 {
		d.end()
		d.blit = cmd.send("blitCommandEncoder").retain()
	}
	return d.blit
}

func (d *driver) submit() {
	if d.command == 0 {
		return
	}
	d.end()
	d.command.send("commit")
	d.pending = append(d.pending, submission{d.command, d.serial, d.transient, d.queries, d.timing})
	d.flying += d.transient
	d.command, d.work, d.transient, d.queries = 0, 0, 0, nil
}

func (d *driver) wait() error {
	s := d.pending[0]
	d.pending[0] = submission{}
	d.pending = d.pending[1:]
	s.command.send("waitUntilCompleted")
	defer s.command.release()
	d.completed = s.serial
	d.flying -= s.transient
	if t := s.timing; t != nil {
		// A large pass may span multiple command buffers. Completion
		// is processed in order, so retain its first start and last end.
		if t.Start.N == 0 {
			begin := int64(s.command.seconds("GPUStartTime") * 1e9)
			if d.epoch == 0 {
				d.epoch = begin - 1
			}
			t.Start.N = max(1, begin-d.epoch)
		}
		t.End.N = max(t.Start.N, int64(s.command.seconds("GPUEndTime")*1e9)-d.epoch)
	}
	for _, q := range s.queries {
		if binary.LittleEndian.Uint64(q.result.bytes(8)) != 0 {
			q.counter.N++
		}
		q.result.release()
	}
	if e := s.command.send("error"); e != 0 {
		return metalError("command buffer", e)
	}
	return nil
}

const maxBatchWork = 1024

// The page goes on while the GPU works on what it submitted. A frame may be
// many command buffers, so that a few of them are no reason to wait, unless
// they hold on to much memory. (A queue has 64 at most, and commandBuffer
// waits for one.)
const (
	maxPending = 48
	minPending = 3
	maxFlying  = 96 << 20
)

func (d *driver) ahead() bool {
	return len(d.pending) >= maxPending || len(d.pending) >= minPending && d.flying >= maxFlying
}

// Limit how much work an application can enqueue before an explicit sync.
func (d *driver) batch() {
	if d.work >= maxBatchWork || d.transient >= 32<<20 {
		d.flush()
	}
}

func (d *driver) flush() {
	d.submit()
	// (what the GPU is done with can be used again)
	for len(d.pending) > 0 && (d.ahead() || d.pending[0].command.send("status") >= statusCompleted) {
		if err := d.wait(); err != nil {
			panic(err)
		}
	}
}

const statusCompleted = 4 // MTLCommandBufferStatusCompleted; MTLCommandBufferStatusError follows

func (d *driver) finish() {
	d.submit()
	for len(d.pending) > 0 {
		if err := d.wait(); err != nil {
			panic(err)
		}
	}
}

func (d *driver) BeginTiming() *gpu.Timing {
	d.Flush()
	d.timing = &gpu.Timing{}
	// Create a command buffer even if the timed pass turns out empty.
	defer pool().drain()
	d.commands()
	return d.timing
}

func (d *driver) EndTiming() {
	d.Flush()
	d.timing = nil
}

func (d *driver) Flush()  { d.drainDraws(); defer pool().drain(); d.flush() }
func (d *driver) Finish() { d.drainDraws(); defer pool().drain(); d.finish() }

// The last command in the queue covers all preceding submissions. Give
// its waiter a reference of its own, as for ReadLater. Only the driver
// goroutine updates completion serials and reclaims staging buffers.
func (d *driver) Fence() *gpu.Fence {
	d.Flush()
	if len(d.pending) == 0 {
		return nil
	}
	if d.fenced == d.serial {
		return d.fence
	}
	cmd := d.pending[len(d.pending)-1].command.retain()
	f := &gpu.Fence{Done: make(chan struct{})}
	d.fence, d.fenced = f, d.serial
	go func() {
		defer pool().drain()
		defer cmd.release()
		cmd.send("waitUntilCompleted")
		if e := cmd.send("error"); e != 0 {
			f.Err = metalError("command buffer", e)
		}
		close(f.Done)
	}()
	return f
}

// Large uniform streams and canvas readbacks recur at the same sizes each
// frame. Reuse shared storage only after its last command has completed.
type staging struct {
	object
	size int
	last uint64
}

func (d *driver) stage(n int) staging {
	for _, b := range d.returned.take() {
		d.recycle(b)
	}
	size := (n + 4095) &^ 4095
	for i, b := range d.spare {
		if b.size == size && b.last <= d.completed {
			end := len(d.spare) - 1
			d.spare[i] = d.spare[end]
			d.spare = d.spare[:end]
			d.spareBytes -= size
			return b
		}
	}
	return staging{object: d.device.buffer(size), size: size}
}

func (d *driver) recycle(b staging) {
	const limit = 16 << 20
	if b.size > limit {
		b.release()
		return
	}
	for d.spareBytes+b.size > limit || len(d.spare) >= 32 {
		// Outstanding command buffers retain their own references.
		old := d.spare[0]
		old.release()
		d.spareBytes -= old.size
		d.spare = d.spare[1:]
	}
	b.last = d.serial
	d.spare = append(d.spare, b)
	d.spareBytes += b.size
}

// returned is storage that other goroutines are done with (ReadLater).
type returned struct {
	sync.Mutex
	list   []staging
	closed bool
}

func (r *returned) add(b staging) {
	r.Lock()
	defer r.Unlock()
	if r.closed {
		b.release()
		return
	}
	r.list = append(r.list, b)
}

func (r *returned) take() []staging {
	r.Lock()
	defer r.Unlock()
	l := r.list
	r.list = nil
	return l
}

func (r *returned) close() {
	r.Lock()
	defer r.Unlock()
	for _, b := range r.list {
		b.release()
	}
	r.list, r.closed = nil, true
}

// A buffer shares its storage between Go and Metal. Orphan storage which
// outstanding commands are reading. Only reading back GPU writes (transform
// feedback) needs a wait.
type buffer struct {
	*resource
	d             *driver
	id            object
	data          []byte
	read, written uint64
}

func (d *driver) NewBuffer() gpu.Buffer {
	b := &buffer{d: d}
	b.resource = track(d, b)
	return b
}

func (b *buffer) replace(n int) {
	if max(b.read, b.written) > b.d.completed {
		b.d.transient += len(b.data)
		b.d.batch()
	}
	id := b.d.device.buffer(n)
	b.drop(b.id)
	b.id, b.data = b.own(id), id.bytes(n)
	b.read, b.written = 0, 0
}

func (b *buffer) Free() { b.d.drainDraws(); b.resource.Free() }

func (b *buffer) Resize(n int) {
	b.d.drainDraws()
	defer runtime.KeepAlive(b)
	if n == len(b.data) && b.id != 0 && max(b.read, b.written) <= b.d.completed {
		return
	}
	defer pool().drain()
	b.replace(n)
}

func (b *buffer) Write(at int, data []byte) {
	b.d.drainDraws()
	defer runtime.KeepAlive(b)
	if len(data) == 0 {
		return
	}
	if max(b.read, b.written) > b.d.completed {
		defer pool().drain()
		if at == 0 && len(data) == len(b.data) {
			b.replace(len(data))
		} else {
			// An ordered GPU copy keeps small updates to large busy buffers
			// cheap without stalling for their previous use.
			b.d.upload(b.id, at, data)
			b.written = b.d.serial
			return
		}
	}
	copy(b.data[at:], data)
}

func (b *buffer) Bytes() []byte {
	if b.written > b.d.completed {
		d := b.d
		defer pool().drain()
		if b.written == d.serial {
			d.submit()
		}
		// Later draws or submissions may still be in flight. They
		// cannot affect this buffer's contents.
		for d.completed < b.written {
			if err := d.wait(); err != nil {
				panic(err)
			}
		}
	}
	b.d.borrowed = b
	return b.data
}

func (b *buffer) use() object {
	b.read = b.d.serial
	return b.id
}

func (d *driver) CopyBuffer(src gpu.Buffer, from int, dst gpu.Buffer, to, size int) {
	d.drainDraws()
	defer pool().drain()
	defer runtime.KeepAlive(src)
	defer runtime.KeepAlive(dst)
	b := dst.(*buffer)
	blit := d.transfer()
	blit.send("copyFromBuffer:sourceOffset:toBuffer:destinationOffset:size:", src.(*buffer).use(), object(from), b.id, object(to), object(size))
	b.written = d.serial
	d.batch()
}

func (d *driver) ClearBuffer(dst gpu.Buffer, offset, size int) {
	d.drainDraws()
	defer pool().drain()
	defer runtime.KeepAlive(dst)
	b := dst.(*buffer)
	// NSRange is a pair of NSUInteger arguments.
	d.transfer().send("fillBuffer:range:value:", b.id, object(offset), object(size), 0)
	b.written = d.serial
	d.batch()
}

func (d *driver) upload(to object, at int, data []byte) {
	d.transient += len(data)
	tmp := d.device.buffer(len(data))
	defer tmp.release()
	copy(tmp.bytes(len(data)), data)
	d.transfer().send("copyFromBuffer:sourceOffset:toBuffer:destinationOffset:size:", tmp, 0, to, object(at), object(len(data)))
	d.batch()
}
