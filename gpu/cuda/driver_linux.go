//go:build cuda && cgo

// Package cuda runs buffer compute pipelines through the NVIDIA driver.
// Rasterization and texture operations use Scout's software driver. The
// CUDA driver API and its headers are the only native dependency.
package cuda

/*
#cgo CFLAGS: -I/usr/local/cuda/include
#cgo LDFLAGS: -lcuda
#include <cuda.h>
#include <stdlib.h>

static CUresult create(CUcontext *ctx, CUdevice dev) {
#if CUDA_VERSION >= 13000
	return cuCtxCreate(ctx, NULL, 0, dev);
#else
	return cuCtxCreate(ctx, 0, dev);
#endif
}

static CUresult launch(CUfunction fn, unsigned x, unsigned y, unsigned z,
	unsigned a, unsigned b, unsigned c, void *args) {
	void *params[] = { args };
	return cuLaunchKernel(fn, x, y, z, a, b, c, 0, NULL, params, NULL);
}
*/
import "C"

import (
	"errors"
	"fmt"
	"runtime"
	"slices"
	"sync"
	"unsafe"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/gpu/shader"
	"github.com/adrianliechti/scout/gpu/soft"
)

type driver struct {
	gpu.ComputeDriver
	info gpu.Info
	dev  *device
}

var _ gpu.ComputeDriver = (*driver)(nil)

// Keep each driver's allocations and modules in a separate CUDA context.
// Its lifetime ends with the driver, even if Go wrappers remain reachable.
type device struct {
	mu  sync.Mutex
	ctx C.CUcontext
}

func cudaError(status C.CUresult) error {
	if status == C.CUDA_SUCCESS {
		return nil
	}
	var name *C.char
	C.cuGetErrorName(status, &name)
	return fmt.Errorf("cuda: %s (%d)", C.GoString(name), status)
}

func check(status C.CUresult) {
	if err := cudaError(status); err != nil {
		panic(err)
	}
}

// New opens the first visible NVIDIA device. It never substitutes a
// software adapter on systems where CUDA is unavailable.
func New() (gpu.Driver, error) {
	if err := cudaError(C.cuInit(0)); err != nil {
		return nil, err
	}
	var id C.CUdevice
	if err := cudaError(C.cuDeviceGet(&id, 0)); err != nil {
		return nil, err
	}
	var name [256]C.char
	if err := cudaError(C.cuDeviceGetName(&name[0], C.int(len(name)), id)); err != nil {
		return nil, err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	dev := new(device)
	if err := cudaError(C.create(&dev.ctx, id)); err != nil {
		return nil, err
	}
	if err := cudaError(C.cuCtxPopCurrent(&dev.ctx)); err != nil {
		C.cuCtxDestroy(dev.ctx)
		return nil, err
	}
	d := &driver{ComputeDriver: soft.New(), dev: dev}
	d.info = d.ComputeDriver.Info()
	d.info.Name, d.info.Vendor, d.info.Backend = C.GoString(&name[0])+" (CUDA)", "NVIDIA", "CUDA"
	d.info.Software, d.info.ShaderF16 = false, true
	return d, nil
}

func (d *driver) Info() gpu.Info { return d.info }

// CUDA's current context belongs to the calling OS thread. Restore the
// previous context before the Go scheduler can reuse the thread.
func (d *device) enter() error {
	d.mu.Lock()
	if d.ctx == nil {
		d.mu.Unlock()
		return errors.New("cuda: device is closed")
	}
	runtime.LockOSThread()
	if err := cudaError(C.cuCtxPushCurrent(d.ctx)); err != nil {
		runtime.UnlockOSThread()
		d.mu.Unlock()
		return err
	}
	return nil
}

func (d *device) leave() {
	var old C.CUcontext
	status := C.cuCtxPopCurrent(&old)
	runtime.UnlockOSThread()
	d.mu.Unlock()
	check(status)
}

func (d *device) begin() {
	if err := d.enter(); err != nil {
		panic(err)
	}
}

func (d *driver) Close() {
	d.dev.mu.Lock()
	defer d.dev.mu.Unlock()
	if d.dev.ctx != nil {
		C.cuCtxDestroy(d.dev.ctx)
		d.dev.ctx = nil
		d.ComputeDriver.Close()
	}
}

func (d *driver) Finish() {
	d.ComputeDriver.Finish()
	d.dev.begin()
	defer d.dev.leave()
	check(C.cuCtxSynchronize())
}

// The cleanup argument cannot retain its owner. The context serializes
// garbage collection of idle resources with dispatches and Close.
type resource struct {
	dev    *device
	ptr    C.CUdeviceptr
	module C.CUmodule
}

func (r *resource) release() {
	if r.dev.enter() != nil {
		return
	}
	defer r.dev.leave()
	if r.ptr != 0 {
		C.cuMemFree(r.ptr)
		r.ptr = 0
	}
	if r.module != nil {
		C.cuModuleUnload(r.module)
		r.module = nil
	}
}

type program struct {
	r  *resource
	fn C.CUfunction
	p  *shader.Program
}

func (p *program) Free() { p.r.release() }

func (d *driver) NewComputeProgram(p *shader.Program) (gpu.Program, error) {
	if len(p.Samplers) != 0 {
		// Textures live with the rasterizer. Its kernels see the host
		// copies of any buffers shared with CUDA.
		return d.ComputeDriver.NewComputeProgram(p)
	}
	src, err := soft.ComputePTX(p)
	if err != nil {
		return nil, err
	}
	if err := d.dev.enter(); err != nil {
		return nil, err
	}
	defer d.dev.leave()
	code := C.CString(src)
	defer C.free(unsafe.Pointer(code))
	r := &resource{dev: d.dev}
	if err := cudaError(C.cuModuleLoadData(&r.module, unsafe.Pointer(code))); err != nil {
		return nil, err
	}
	prog := &program{r: r, p: p}
	entry := C.CString("scout")
	defer C.free(unsafe.Pointer(entry))
	if err := cudaError(C.cuModuleGetFunction(&prog.fn, r.module, entry)); err != nil {
		C.cuModuleUnload(r.module)
		return nil, err
	}
	runtime.AddCleanup(prog, (*resource).release, r)
	return prog, nil
}

func (d *driver) Dispatch(grid *gpu.Dispatch) {
	g := grid.Groups
	if g[0] <= 0 || g[1] <= 0 || g[2] <= 0 {
		return
	}
	p, native := grid.Program.(*program)
	if !native {
		c := *grid
		c.Blocks = slices.Clone(grid.Blocks)
		for i, r := range c.Blocks {
			c.Blocks[i].Buffer = host(r.Buffer, true)
		}
		d.ComputeDriver.Dispatch(&c)
		return
	}
	d.ComputeDriver.Finish()
	d.dev.begin()
	defer d.dev.leave()
	s := p.p.Compute
	size := s.WorkgroupSize
	n := 2 * len(s.Blocks)
	args := make([]uint64, max(1, n+(p.p.Words+1)/2))
	for i, block := range s.Blocks {
		if block.Shared {
			continue
		}
		r := grid.Blocks[i]
		b := r.Buffer.(*buffer)
		if b.r.dev != d.dev || r.Bytes < 0 || r.At < 0 || r.At > b.size-r.Bytes || r.At%4 != 0 {
			panic("cuda: invalid binding range")
		}
		b.upload()
		args[i*2] = uint64(b.r.ptr) + uint64(r.At)
		args[i*2+1] = uint64(r.Bytes)
		if block.Writable {
			b.onGPU = true
		}
	}
	for i, word := range grid.Uniforms {
		args[n+i/2] |= uint64(word) << uint(32*(i%2))
	}
	check(C.launch(p.fn, C.uint(g[0]), C.uint(g[1]), C.uint(g[2]), C.uint(size[0]), C.uint(size[1]), C.uint(size[2]), unsafe.Pointer(&args[0])))
	runtime.KeepAlive(grid)
}

// A buffer has a host copy for the rasterizer and a device copy allocated
// on first use. At most one copy is newer. Consecutive dispatches need
// neither a queue wait nor a trip through host memory.
type buffer struct {
	r            *resource
	host         gpu.Buffer
	size         int
	onCPU, onGPU bool
}

func (d *driver) NewBuffer() gpu.Buffer {
	r := &resource{dev: d.dev}
	b := &buffer{host: d.ComputeDriver.NewBuffer(), r: r}
	runtime.AddCleanup(b, (*resource).release, r)
	return b
}

func (b *buffer) Resize(n int) {
	if b.r.ptr != 0 {
		b.r.release()
	}
	b.host.Resize(n)
	b.size, b.onCPU, b.onGPU = n, true, false
}

func (b *buffer) Free() {
	b.r.release()
	b.host.Free()
	b.size = 0
}

func (b *buffer) Write(at int, data []byte) {
	if at != 0 || len(data) != b.size {
		b.download()
	}
	b.host.Write(at, data)
	b.onCPU, b.onGPU = true, false
}

func (b *buffer) Bytes() []byte {
	b.download()
	return b.host.Bytes()
}

// Called with the context current.
func (b *buffer) upload() {
	if !b.onCPU || b.size == 0 {
		return
	}
	if b.r.ptr == 0 {
		check(C.cuMemAlloc(&b.r.ptr, C.size_t(b.size)))
	}
	check(C.cuMemcpyHtoD(b.r.ptr, unsafe.Pointer(&b.host.Bytes()[0]), C.size_t(b.size)))
	b.onCPU = false
}

func (b *buffer) download() {
	if !b.onGPU || b.size == 0 {
		return
	}
	b.r.dev.begin()
	defer b.r.dev.leave()
	data := make([]byte, b.size)
	check(C.cuMemcpyDtoH(unsafe.Pointer(&data[0]), b.r.ptr, C.size_t(b.size)))
	b.host.Write(0, data)
	b.onGPU = false
}

func host(buf gpu.Buffer, write bool) gpu.Buffer {
	if buf == nil {
		return nil
	}
	b := buf.(*buffer)
	b.download()
	if write {
		b.onCPU = true
	}
	return b.host
}

func (d *driver) Draw(draw *gpu.Draw) {
	c := *draw
	c.Index = host(c.Index, false)
	c.Attribs = slices.Clone(c.Attribs)
	for i, a := range c.Attribs {
		c.Attribs[i].Buffer = host(a.Buffer, false)
	}
	c.Blocks = slices.Clone(c.Blocks)
	for i, r := range c.Blocks {
		// Fragment shaders can write storage buffers. A following CUDA
		// dispatch must upload the rasterizer's results before reading.
		c.Blocks[i].Buffer = host(r.Buffer, true)
	}
	if c.Feedback != nil {
		c.Feedback = &gpu.Feedback{Buffers: slices.Clone(c.Feedback.Buffers)}
		for i, r := range c.Feedback.Buffers {
			c.Feedback.Buffers[i].Buffer = host(r.Buffer, true)
		}
	}
	d.ComputeDriver.Draw(&c)
}
