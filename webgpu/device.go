// Package webgpu implements Scout's WebGPU device, resources, pipelines
// and command buffers. It does not depend on the JavaScript runtime. The
// browser supplies Web IDL conversion, promises, error scopes and canvases.
package webgpu

import (
	"errors"
	"fmt"
	"runtime"
	"sync/atomic"

	"github.com/adrianliechti/scout/gpu"
)

const (
	MaxBufferSize       = 256 << 20
	MaxStorageBinding   = 128 << 20
	MaxUniformBinding   = 65536
	BufferAlignment     = 256
	MaxGroups           = 4
	MaxVertexBuffers    = 8
	MaxAttributes       = 16
	MaxColorAttachments = 8
	MaxWorkgroups       = 65535
	maxMemory           = 512 << 20
)

var (
	ErrOutOfMemory = errors.New("device memory limit exceeded")
	ErrDestroyed   = errors.New("device is destroyed")
)

// Device owns its driver. As with gpu.Driver, calls are serialized by the
// page or worker. Only resource accounting is shared with the GC.
type Device struct {
	// Allow nonzero firstInstance in indirect draws when requested.
	IndirectFirstInstance bool
	TimestampQuery        bool
	BGRA8Storage          bool
	RG11B10Renderable     bool
	Float32Filterable     bool
	Depth32FloatStencil8  bool
	// Interrupted optionally polls the host's cancellation flag. It can be
	// called concurrently by software shader workers during Submit.
	Interrupted func() bool
	driver      gpu.ComputeDriver
	allocated   *atomic.Int64
	closed      bool
}

func New(d gpu.ComputeDriver) *Device {
	return &Device{driver: d, allocated: new(atomic.Int64)}
}

func (d *Device) SupportsFloat32Filtering() bool {
	return d.driver.Info().Float32Filterable
}

func (d *Device) SupportsShaderF16() bool { return d.driver.Info().ShaderF16 }

func (d *Device) SupportsTimestamps() bool {
	_, ok := d.driver.(gpu.TimedDriver)
	return ok
}

func (d *Device) Close() {
	if !d.closed {
		d.closed = true
		d.driver.Close()
	}
}

func (d *Device) Finish() {
	if !d.closed {
		d.driver.Finish()
	}
}

func (d *Device) Fence() *gpu.Fence {
	if f, ok := d.driver.(gpu.FenceDriver); ok && !d.closed {
		return f.Fence()
	}
	d.Finish()
	return nil
}

func (d *Device) Destroyed() bool { return d.closed }

type allocation struct {
	total *atomic.Int64
	bytes atomic.Int64
}

func (d *Device) reserve(bytes int64) (*allocation, error) {
	if d.closed {
		return nil, ErrDestroyed
	}
	if d.allocated.Add(bytes) > maxMemory {
		d.allocated.Add(-bytes)
		return nil, ErrOutOfMemory
	}
	a := &allocation{total: d.allocated}
	a.bytes.Store(bytes)
	return a, nil
}
func (a *allocation) release() { a.total.Add(-a.bytes.Swap(0)) }

// Buffer usage flags.
const (
	MapRead = 1 << iota
	MapWrite
	CopySrc
	CopyDst
	Index
	Vertex
	Uniform
	Storage
	Indirect
	QueryResolve
)

type Buffer struct {
	device      *Device
	buf         gpu.Buffer
	memory      *allocation
	Size, Usage int
	mapped      bool
	indices     []indexRange
}

// writable invalidates cached index bounds at execution time, including
// writes encoded before the draws that populate the cache. Buffers that
// a shader may write are never cached.
func (b *Buffer) writable() gpu.Buffer {
	b.indices = b.indices[:0]
	return b.buf
}

// contains checks a range without adding two offsets supplied by scripts.
func contains(total, offset, size int) bool {
	return offset >= 0 && size >= 0 && size <= total && offset <= total-size
}

func (d *Device) CreateBuffer(size, usage int, mapped bool) (*Buffer, error) {
	if usage <= 0 || usage >= QueryResolve*2 || usage&MapRead != 0 && usage & ^(MapRead|CopyDst) != 0 || usage&MapWrite != 0 && usage & ^(MapWrite|CopySrc) != 0 {
		return nil, errors.New("invalid buffer usage")
	}
	if size < 0 || size > MaxBufferSize || mapped && size%4 != 0 {
		return nil, fmt.Errorf("invalid buffer size %d", size)
	}
	a, err := d.reserve(int64(max(size, 4)))
	if err != nil {
		return nil, err
	}
	b := &Buffer{device: d, memory: a, Size: size, Usage: usage, mapped: mapped}
	runtime.AddCleanup(b, (*allocation).release, a)
	b.buf = d.driver.NewBuffer()
	b.buf.Resize(size)
	return b, nil
}

func (b *Buffer) Destroy() {
	if b.buf != nil {
		if !b.device.closed {
			b.buf.Free()
		}
		b.buf = nil
		b.mapped = false
		b.memory.release()
	}
}

func (b *Buffer) check(d *Device, usage int) error {
	if d.closed {
		return ErrDestroyed
	}
	if b == nil || b.device != d || b.buf == nil || b.Usage&usage != usage {
		return errors.New("buffer is destroyed, belongs to another device, or has incompatible usage")
	}
	return nil
}

func (b *Buffer) available(d *Device, usage int) error {
	if err := b.check(d, usage); err != nil {
		return err
	}
	if b.mapped {
		return errors.New("buffer is mapped or has a pending map operation")
	}
	return nil
}

func (d *Device) WriteBuffer(b *Buffer, offset int, src []byte) error {
	if err := b.available(d, CopyDst); err != nil {
		return err
	}
	if offset%4 != 0 || len(src)%4 != 0 || !contains(b.Size, offset, len(src)) {
		return errors.New("writeBuffer range is unaligned or out of bounds")
	}
	b.writable().Write(offset, src)
	return nil
}

// Map reserves a range for CPU access. The browser keeps any ArrayBuffers
// handed to script separate from driver storage until Unmap.
func (b *Buffer) Map(mode, offset, size int) error {
	if mode != MapRead && mode != MapWrite {
		return errors.New("invalid map mode")
	}
	if err := b.available(b.device, mode); err != nil {
		return err
	}
	if offset%8 != 0 || size%4 != 0 || !contains(b.Size, offset, size) {
		return errors.New("invalid mapping range")
	}
	b.mapped = true
	return nil
}

func (b *Buffer) ReadMapped(offset, size int) []byte {
	if !b.mapped || b.device.closed || !contains(b.Size, offset, size) {
		return nil
	}
	dst := make([]byte, size)
	copy(dst, b.buf.Bytes()[offset:offset+size])
	return dst
}
func (b *Buffer) WriteMapped(offset int, src []byte) {
	if b.mapped && !b.device.closed && contains(b.Size, offset, len(src)) {
		b.writable().Write(offset, src)
	}
}
func (b *Buffer) Unmap() { b.mapped = false }

// BufferBinding describes a bounded subrange. Size is always explicit.
type BufferBinding struct {
	Buffer       *Buffer
	Offset, Size int
}

func (b BufferBinding) check(d *Device, usage int) error {
	if err := b.Buffer.check(d, usage); err != nil {
		return err
	}
	if !contains(b.Buffer.Size, b.Offset, b.Size) {
		return errors.New("buffer range out of bounds")
	}
	return nil
}
