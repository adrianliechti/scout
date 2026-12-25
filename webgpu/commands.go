package webgpu

import (
	"errors"
	"slices"
	"strings"

	"github.com/adrianliechti/scout/gpu"
)

// CommandBuffer retains the resources named by its commands until the
// submission is validated. Destruction or mapping between encoding and
// submission invalidates the entire submission before any work runs.
type CommandBuffer struct {
	queries   map[*QuerySet]bool
	device    *Device
	commands  []func()
	buffers   map[*Buffer]bool
	textures  map[*Texture]bool // true for writes
	submitted bool
}

type Encoder struct {
	*CommandBuffer
	pass     *Pass
	err      error
	finished bool
	debug    int
}

func (d *Device) CreateCommandEncoder() *Encoder {
	return &Encoder{CommandBuffer: &CommandBuffer{device: d, buffers: map[*Buffer]bool{}, textures: map[*Texture]bool{}}}
}

// Invalidate records an encoding error. WebGPU reports it when the
// command buffer is finished, even if the offending pass has ended.
func (e *Encoder) Invalidate(err error) {
	if e.err == nil {
		e.err = err
	}
}
func (e *Encoder) fail(message string) { e.Invalidate(errors.New(message)) }
func (e *Encoder) ready() bool {
	if e.finished || e.pass != nil {
		e.fail("command encoder is finished or a pass is open")
	}
	if e.device.closed {
		e.Invalidate(ErrDestroyed)
	}
	return e.err == nil
}
func (e *Encoder) buffer(b *Buffer, usage int) bool {
	if err := b.check(e.device, usage); err != nil {
		e.Invalidate(err)
		return false
	}
	e.buffers[b] = true
	return true
}
func (e *Encoder) texture(t *Texture, usage int, write bool) bool {
	if err := t.check(e.device, usage); err != nil {
		e.Invalidate(err)
		return false
	}
	e.textures[t] = e.textures[t] || write
	return true
}
func (e *Encoder) add(f func()) {
	if len(e.commands) >= 1<<20 {
		e.fail("too many commands")
		return
	}
	e.commands = append(e.commands, f)
}

func (e *Encoder) DebugGroup(delta int) {
	if e.ready() {
		e.debug += delta
		if e.debug < 0 {
			e.fail("no debug group to pop")
		}
	}
}

func (e *Encoder) Finish() (*CommandBuffer, error) {
	e.ready()
	e.finished = true
	if e.debug != 0 {
		e.fail("unclosed debug group")
	}
	if e.err != nil {
		return nil, e.err
	}
	return e.CommandBuffer, nil
}

func (d *Device) Submit(list []*CommandBuffer) (err error) {
	if d.closed {
		return ErrDestroyed
	}
	for _, c := range list {
		if c == nil || c.device != d || c.submitted {
			return errors.New("invalid or previously submitted command buffer")
		}
		c.submitted = true
		for q := range c.queries {
			if q.counters == nil {
				return errors.New("destroyed query set")
			}
		}
		for b := range c.buffers {
			if err := b.available(d, 0); err != nil {
				return err
			}
		}
		for t := range c.textures {
			if err := t.check(d, 0); err != nil {
				return err
			}
		}
	}
	if d.Interrupted != nil {
		// A partially executed command buffer has no rollback. Lose the
		// device before handing control back to the host.
		defer func() {
			if v := recover(); v != nil {
				if v != gpu.ErrInterrupted {
					panic(v)
				}
				d.Close()
				err = gpu.ErrInterrupted
			}
		}()
		if drv, ok := d.driver.(gpu.Interruptible); ok {
			drv.SetInterrupt(d.Interrupted)
			defer drv.SetInterrupt(nil)
		}
	}
	for _, c := range list {
		for _, run := range c.commands {
			if d.Interrupted != nil && d.Interrupted() {
				panic(gpu.ErrInterrupted)
			}
			run()
		}
		for t, write := range c.textures {
			if write {
				t.Dirty = true
			}
		}
		c.commands, c.buffers, c.textures = nil, nil, nil
	}
	d.driver.Flush()
	return nil
}

func (e *Encoder) CopyBufferToBuffer(src *Buffer, from int, dst *Buffer, to, size int) {
	if !e.ready() || !e.buffer(src, CopySrc) || !e.buffer(dst, CopyDst) {
		return
	}
	if src == dst || (from|to|size)&3 != 0 || !contains(src.Size, from, size) || !contains(dst.Size, to, size) {
		e.fail("invalid buffer copy range or overlapping buffers")
		return
	}
	if size == 0 {
		return
	}
	e.add(func() {
		out := dst.writable()
		if d, ok := e.device.driver.(gpu.BufferTransferDriver); ok {
			d.CopyBuffer(src.buf, from, out, to, size)
			return
		}
		// Bytes is borrowed until the next driver call.
		data := slices.Clone(src.buf.Bytes()[from : from+size])
		out.Write(to, data)
	})
}

func (e *Encoder) ClearBuffer(b *Buffer, offset, size int) {
	if !e.ready() || !e.buffer(b, CopyDst) {
		return
	}
	if (offset|size)&3 != 0 || !contains(b.Size, offset, size) {
		e.fail("invalid clearBuffer range")
		return
	}
	if size == 0 {
		return
	}
	e.add(func() {
		out := b.writable()
		if d, ok := e.device.driver.(gpu.BufferTransferDriver); ok {
			d.ClearBuffer(out, offset, size)
			return
		}
		zeros := make([]byte, min(size, 1<<20))
		for i := 0; i < size; i += len(zeros) {
			out.Write(offset+i, zeros[:min(len(zeros), size-i)])
		}
	})
}

type TextureCopy struct {
	Texture *Texture
	Level   int
	Origin  Origin
	Aspect  string
}

type DataLayout struct{ Offset, BytesPerRow, RowsPerImage int }

func (dst TextureCopy) check(d *Device, usage int, size Extent) error {
	t := dst.Texture
	if err := t.check(d, usage); err != nil {
		return err
	}
	if t.SampleCount != 1 || dst.Level < 0 || dst.Level >= t.MipLevelCount {
		return errors.New("invalid texture copy level or sample count")
	}
	if _, ok := t.aspectFormat(dst.Aspect); !ok {
		return errors.New("invalid texture copy aspect")
	}
	s, pos := t.extent(dst.Level), dst.Origin
	if info := t.format.Info(); (info.Depth || info.Stencil) && (size.Width != s.Width || size.Height != s.Height) {
		return errors.New("depth and stencil copies must cover the whole subresource")
	}
	if !contains(s.Width, pos.X, size.Width) || !contains(s.Height, pos.Y, size.Height) || !contains(s.Depth, pos.Z, size.Depth) {
		return errors.New("texture copy out of bounds")
	}
	return nil
}

// A linear copy transfers exactly one aspect. WebGPU does not prescribe
// an in-memory layout for depth24plus, or allow uploads to depth32float.
func (c TextureCopy) linear(d *Device, usage int, size Extent, l *DataLayout, length int, buffer bool) (gpu.Format, error) {
	if err := c.check(d, usage, size); err != nil {
		return 0, err
	}
	name, _ := c.Texture.aspectFormat(c.Aspect)
	f := formats[name]
	info := f.Info()
	if info.Depth && (info.Stencil || f == gpu.Depth24 || f == gpu.Depth32F && usage == TextureCopyDst) {
		return 0, errors.New("texture aspect does not support this linear copy")
	}
	if buffer && (info.Depth || info.Stencil) && l.Offset%4 != 0 {
		return 0, errors.New("depth/stencil buffer offset must be aligned to 4 bytes")
	}
	if f == gpu.Stencil8 && c.Texture.format != f && usage == TextureCopyDst {
		if _, ok := c.Texture.tex.(gpu.StencilWriter); !ok {
			return 0, errors.New("driver cannot upload a stencil aspect")
		}
	}
	return f, l.check(length, size, info.Bytes, buffer)
}

func (l *DataLayout) check(length int, size Extent, block int, buffer bool) error {
	row := block * size.Width
	if l.Offset < 0 || l.Offset > length || l.BytesPerRow < 0 || l.RowsPerImage < 0 ||
		buffer && (l.BytesPerRow%256 != 0 || l.Offset%block != 0) {
		return errors.New("invalid texture data offset or row alignment")
	}
	if min(size.Width, size.Height, size.Depth) == 0 {
		return nil
	}
	if l.BytesPerRow == 0 && size.Height == 1 && size.Depth == 1 {
		l.BytesPerRow = row
	}
	if l.RowsPerImage == 0 && size.Depth == 1 {
		l.RowsPerImage = size.Height
	}
	if l.BytesPerRow < row || l.RowsPerImage < size.Height || l.BytesPerRow > 1<<32-1 || l.RowsPerImage > 1<<32-1 {
		return errors.New("texture copy requires sufficient bytesPerRow and rowsPerImage")
	}
	// Avoid multiplying two untrusted strides. The final row needs no padding.
	if row > length-l.Offset || (int64(size.Depth-1)*int64(l.RowsPerImage)+int64(size.Height-1)) > int64((length-l.Offset-row)/l.BytesPerRow) {
		return errors.New("texture copy exceeds data length")
	}
	return nil
}

func swizzleBGRA(p []byte) {
	for i := 0; i < len(p); i += 4 {
		p[i], p[i+2] = p[i+2], p[i]
	}
}
func (t *Texture) bgra() bool { return t.Format == "bgra8unorm" || t.Format == "bgra8unorm-srgb" }

func (dst TextureCopy) upload(f gpu.Format, data []byte, l DataLayout, size Extent) {
	if min(size.Width, size.Height, size.Depth) == 0 {
		return
	}
	t := dst.Texture
	row := size.Width * f.Info().Bytes
	b := gpu.Box{X: dst.Origin.X, Y: dst.Origin.Y, W: size.Width, H: size.Height, D: 1}
	var tmp []byte
	for i := range size.Depth {
		at := l.Offset + i*l.RowsPerImage*l.BytesPerRow
		var src []byte
		if row == l.BytesPerRow && !t.bgra() {
			src = data[at : at+row*size.Height]
		} else {
			if tmp == nil {
				tmp = make([]byte, row*size.Height)
			}
			for y := range size.Height {
				start := at + y*l.BytesPerRow
				copy(tmp[y*row:], data[start:start+row])
			}
			if t.bgra() {
				swizzleBGRA(tmp)
			}
			src = tmp
		}
		b.Z = dst.Origin.Z + i
		if f == gpu.Stencil8 && f != t.format {
			t.tex.(gpu.StencilWriter).WriteStencil(dst.Level, b, src)
		} else {
			t.tex.Write(dst.Level, b, src)
		}
	}
	t.Dirty = true
}

func (d *Device) WriteTexture(dst TextureCopy, data []byte, l DataLayout, size Extent) error {
	f, err := dst.linear(d, TextureCopyDst, size, &l, len(data), false)
	if err != nil {
		return err
	}
	dst.upload(f, data, l, size)
	return nil
}

func (e *Encoder) CopyBufferToTexture(b *Buffer, l DataLayout, dst TextureCopy, size Extent) {
	if !e.ready() || !e.buffer(b, CopySrc) || !e.texture(dst.Texture, TextureCopyDst, true) {
		return
	}
	f, err := dst.linear(e.device, TextureCopyDst, size, &l, b.Size, true)
	if err != nil {
		e.Invalidate(err)
		return
	}
	if min(size.Width, size.Height, size.Depth) == 0 {
		return
	}
	e.add(func() {
		n := (l.RowsPerImage*(size.Depth-1)+size.Height-1)*l.BytesPerRow + size.Width*f.Info().Bytes
		data := slices.Clone(b.buf.Bytes()[l.Offset : l.Offset+n])
		l.Offset = 0
		dst.upload(f, data, l, size)
	})
}

func (e *Encoder) CopyTextureToBuffer(src TextureCopy, b *Buffer, l DataLayout, size Extent) {
	t := src.Texture
	if !e.ready() || !e.buffer(b, CopyDst) || !e.texture(t, TextureCopySrc, false) {
		return
	}
	f, err := src.linear(e.device, TextureCopySrc, size, &l, b.Size, true)
	if err != nil {
		e.Invalidate(err)
		return
	}
	if min(size.Width, size.Height, size.Depth) == 0 {
		return
	}
	e.add(func() {
		row := size.Width * f.Info().Bytes
		out := b.writable()
		var tmp []byte
		from := gpu.Rect{X: src.Origin.X, Y: src.Origin.Y, W: size.Width, H: size.Height}
		copyDriver, _ := e.device.driver.(gpu.TextureBufferDriver)
		for i := range size.Depth {
			surface := gpu.Surface{Texture: t.tex, Level: src.Level, Layer: src.Origin.Z + i, ViewFormat: f}
			at := l.Offset + i*l.BytesPerRow*l.RowsPerImage
			if copyDriver != nil && !t.bgra() && copyDriver.CopyTextureToBuffer(surface, from, out, at, l.BytesPerRow) {
				continue
			}
			if tmp == nil {
				tmp = make([]byte, row*size.Height)
			}
			e.device.driver.Read(surface, from, tmp)
			if t.bgra() {
				swizzleBGRA(tmp)
			}
			if row == l.BytesPerRow {
				out.Write(at, tmp)
				continue
			}
			for y := range size.Height {
				out.Write(at+y*l.BytesPerRow, tmp[y*row:(y+1)*row])
			}
		}
	})
}

func (e *Encoder) CopyTextureToTexture(src, dst TextureCopy, size Extent) {
	if !e.ready() || !e.texture(src.Texture, TextureCopySrc, false) || !e.texture(dst.Texture, TextureCopyDst, true) {
		return
	}
	if err := src.check(e.device, TextureCopySrc, size); err != nil {
		e.Invalidate(err)
		return
	}
	if err := dst.check(e.device, TextureCopyDst, size); err != nil {
		e.Invalidate(err)
		return
	}
	srcFormat, _ := src.Texture.aspectFormat(src.Aspect)
	dstFormat, _ := dst.Texture.aspectFormat(dst.Aspect)
	if srcFormat != src.Texture.Format || dstFormat != dst.Texture.Format {
		e.fail("texture-to-texture copies require all aspects")
		return
	}
	if strings.TrimSuffix(src.Texture.Format, "-srgb") != strings.TrimSuffix(dst.Texture.Format, "-srgb") || src.Texture == dst.Texture && src.Level == dst.Level && src.Origin.Z < dst.Origin.Z+size.Depth && dst.Origin.Z < src.Origin.Z+size.Depth {
		e.fail("incompatible texture formats or overlapping subresources")
		return
	}
	if min(size.Width, size.Height, size.Depth) == 0 {
		return
	}
	e.add(func() {
		from := gpu.Rect{X: src.Origin.X, Y: src.Origin.Y, W: size.Width, H: size.Height}
		for i := range size.Depth {
			to := gpu.Surface{Texture: dst.Texture.tex, Level: dst.Level, Layer: dst.Origin.Z + i}
			if src.Texture.format != dst.Texture.format {
				// Copy raw texels between compatible linear and sRGB textures.
				to.ViewFormat = src.Texture.format
			}
			e.device.driver.Copy(to, dst.Origin.X, dst.Origin.Y,
				gpu.Surface{Texture: src.Texture.tex, Level: src.Level, Layer: src.Origin.Z + i}, from)
		}
	})
}
