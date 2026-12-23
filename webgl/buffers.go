package webgl

import (
	"encoding/binary"
	"math"

	"github.com/adrianliechti/scout/webgl/gl"
)

// BufferObject is a WebGLBuffer.
type BufferObject struct {
	Object
	drv   Buffer
	size  int
	usage uint32
	// kind is what it was first bound as: indices can't be other data
	kind uint32 // 0, ELEMENT_ARRAY_BUFFER or ARRAY_BUFFER for anything else
	// ranges are the vertices that draws' indices name, until the data
	// changes
	ranges map[indexUse]indexRange
}

type indexUse struct {
	at, count int
	kind      ComponentType
	restart   bool
}

type indexRange struct{ min, max uint32 } // min > max: none

// vertices returns the vertices that indices of a buffer name.
func (b *BufferObject) vertices(u indexUse) indexRange {
	r, ok := b.ranges[u]
	if ok {
		return r
	}
	data := b.drv.Bytes()[u.at:]
	r.min = math.MaxUint32
	switch u.kind {
	case UnsignedByte:
		for _, i := range data[:u.count] {
			if i != math.MaxUint8 || !u.restart {
				r.min, r.max = min(r.min, uint32(i)), max(r.max, uint32(i))
			}
		}
	case UnsignedShort:
		for data = data[:2*u.count]; len(data) >= 2; data = data[2:] {
			if i := uint32(binary.LittleEndian.Uint16(data)); i != math.MaxUint16 || !u.restart {
				r.min, r.max = min(r.min, i), max(r.max, i)
			}
		}
	default:
		for data = data[:4*u.count]; len(data) >= 4; data = data[4:] {
			if i := binary.LittleEndian.Uint32(data); i != math.MaxUint32 || !u.restart {
				r.min, r.max = min(r.min, i), max(r.max, i)
			}
		}
	}
	if b.ranges == nil || len(b.ranges) >= 256 {
		b.ranges = map[indexUse]indexRange{}
	}
	b.ranges[u] = r
	return r
}

func (c *Context) CreateBuffer() *BufferObject {
	return &BufferObject{Object: Object{ctx: c}, usage: gl.STATIC_DRAW}
}

func (c *Context) IsBuffer(b *BufferObject) bool {
	return !c.lost && b != nil && b.ctx == c && !b.deleted && b.kind != 0
}

// DeleteBuffer frees a buffer and unbinds it from the current state.
func (c *Context) DeleteBuffer(b *BufferObject) {
	if !c.deletable("deleteBuffer", b, b == nil) {
		return
	}
	b.deleted = true
	c.inputs.program = nil
	for _, p := range []**BufferObject{&c.arrayBuffer, &c.copyRead, &c.copyWrite, &c.packBuffer, &c.unpackBuf, &c.uniformBuf, &c.feedbackBuf, &c.vao.index} {
		if *p == b {
			*p = nil
		}
	}
	for i := range c.vao.attribs {
		if a := &c.vao.attribs[i]; a.buf == b {
			a.buf = nil
		}
	}
	for i := range c.uniformBufs {
		if c.uniformBufs[i].buf == b {
			c.uniformBufs[i] = indexedBuffer{}
		}
	}
	for i := range c.feedback.bufs {
		if c.feedback.bufs[i].buf == b {
			c.feedback.bufs[i] = indexedBuffer{}
		}
	}
	// (vertex arrays that are not bound go on using it)
}

func (c *Context) bufferBinding(target uint32) **BufferObject {
	switch target {
	case gl.ARRAY_BUFFER:
		return &c.arrayBuffer
	case gl.ELEMENT_ARRAY_BUFFER:
		return &c.vao.index
	}
	if c.V2 {
		switch target {
		case gl.COPY_READ_BUFFER:
			return &c.copyRead
		case gl.COPY_WRITE_BUFFER:
			return &c.copyWrite
		case gl.PIXEL_PACK_BUFFER:
			return &c.packBuffer
		case gl.PIXEL_UNPACK_BUFFER:
			return &c.unpackBuf
		case gl.UNIFORM_BUFFER:
			return &c.uniformBuf
		case gl.TRANSFORM_FEEDBACK_BUFFER:
			return &c.feedbackBuf
		}
	}
	return nil
}

func (c *Context) BindBuffer(target uint32, b *BufferObject) {
	const fn = "bindBuffer"
	if c.lost || !c.ownOrNil(fn, b, b == nil) {
		return
	}
	to := c.bufferBinding(target)
	if to == nil {
		c.badEnum(fn, "target")
		return
	}
	if b != nil && !c.kindFits(fn, target, b) {
		return
	}
	*to = b
}

// kindFits keeps a buffer's kind: one with indices has no other data.
func (c *Context) kindFits(fn string, target uint32, b *BufferObject) bool {
	kind := uint32(gl.ARRAY_BUFFER)
	if target == gl.ELEMENT_ARRAY_BUFFER {
		kind = gl.ELEMENT_ARRAY_BUFFER
	}
	if b.kind == 0 {
		b.kind = kind
	}
	if b.kind != kind && target != gl.COPY_READ_BUFFER && target != gl.COPY_WRITE_BUFFER {
		if kind == gl.ELEMENT_ARRAY_BUFFER {
			c.fail(gl.INVALID_OPERATION, fn, "buffers bound to non ELEMENT_ARRAY_BUFFER targets can not be bound to ELEMENT_ARRAY_BUFFER target")
		} else {
			c.fail(gl.INVALID_OPERATION, fn, "element array buffers can not be bound to a different target")
		}
		return false
	}
	return true
}

// bound returns the buffer of a target, or fails.
func (c *Context) bound(fn string, target uint32) *BufferObject {
	p := c.bufferBinding(target)
	if p == nil {
		c.badEnum(fn, "target")
		return nil
	}
	if *p == nil {
		c.fail(gl.INVALID_OPERATION, fn, "no buffer")
		return nil
	}
	return *p
}

// Bound reports whether a buffer is bound to a target.
func (c *Context) Bound(target uint32) bool {
	p := c.bufferBinding(target)
	return p != nil && *p != nil
}

// capturing refuses to touch a buffer that transform feedback writes, or
// that is bound for it and for something else.
func (c *Context) capturing(fn string, b *BufferObject) bool {
	for _, f := range c.capturers {
		if f.has(b) {
			c.fail(gl.INVALID_OPERATION, fn, "Buffer is bound for transform feedback.")
			return true
		}
	}
	if c.torn(b) {
		c.fail(gl.INVALID_OPERATION, fn, "buffer is bound to an indexed transform feedback binding point and some other binding point")
		return true
	}
	return false
}

func (f *TransformFeedback) has(b *BufferObject) bool {
	for i := range f.bufs {
		if f.bufs[i].buf == b {
			return true
		}
	}
	return false
}

// torn tells whether a buffer is bound for transform feedback to write it,
// and for something else too.
func (c *Context) torn(b *BufferObject) bool {
	if b == nil || !c.feedback.has(b) {
		return false
	}
	for _, x := range [...]*BufferObject{c.arrayBuffer, c.copyRead, c.copyWrite, c.packBuffer, c.unpackBuf, c.uniformBuf} {
		if x == b {
			return true
		}
	}
	for i := range c.vao.attribs {
		if c.vao.attribs[i].buf == b {
			return true
		}
	}
	for i := range c.uniformBufs {
		if c.uniformBufs[i].buf == b {
			return true
		}
	}
	return false
}

// BufferData sets a buffer's contents, or with nil its size.
func (c *Context) BufferData(target uint32, size int64, data []byte, usage uint32) {
	const fn = "bufferData"
	if c.lost {
		return
	}
	b := c.bound(fn, target)
	if b == nil {
		return
	}
	switch usage {
	case gl.STREAM_DRAW, gl.STATIC_DRAW, gl.DYNAMIC_DRAW:
	case gl.STREAM_COPY, gl.STATIC_COPY, gl.DYNAMIC_COPY, gl.STREAM_READ, gl.STATIC_READ, gl.DYNAMIC_READ:
		if !c.V2 {
			c.badEnum(fn, "usage")
			return
		}
	default:
		c.badEnum(fn, "usage")
		return
	}
	if data != nil {
		size = int64(len(data))
	}
	if size < 0 {
		c.fail(gl.INVALID_VALUE, fn, "size < 0")
		return
	}
	if size > 1<<31-1 {
		c.fail(gl.OUT_OF_MEMORY, fn, "size too large")
		return
	}
	if c.capturing(fn, b) {
		return
	}
	if b.drv == nil {
		b.drv = c.drv.NewBuffer()
	}
	c.inputs.program = nil
	b.drv.Resize(int(size))
	b.ranges = nil
	b.size, b.usage = int(size), usage
	if data == nil {
		data = make([]byte, size)
	}
	if len(data) > 0 {
		b.drv.Write(0, data)
	}
}

func (c *Context) BufferSubData(target uint32, at int64, data []byte) {
	const fn = "bufferSubData"
	if c.lost {
		return
	}
	b := c.bound(fn, target)
	if b == nil {
		return
	}
	if at < 0 || at > int64(b.size-len(data)) {
		c.fail(gl.INVALID_VALUE, fn, "buffer overflow")
		return
	}
	if c.capturing(fn, b) {
		return
	}
	if len(data) > 0 {
		b.drv.Write(int(at), data)
		b.ranges = nil
	}
}

func (c *Context) CopyBufferSubData(from, to uint32, src, dst, n int64) {
	const fn = "copyBufferSubData"
	if c.lost {
		return
	}
	a := c.bound(fn, from)
	if a == nil {
		return
	}
	b := c.bound(fn, to)
	if b == nil {
		return
	}
	switch {
	case src < 0 || dst < 0 || n < 0 || src > int64(a.size)-n || dst > int64(b.size)-n:
		c.fail(gl.INVALID_VALUE, fn, "range out of bounds")
	case a == b && src < dst+n && dst < src+n:
		c.fail(gl.INVALID_VALUE, fn, "ranges overlap")
	case (a.kind == gl.ELEMENT_ARRAY_BUFFER) != (b.kind == gl.ELEMENT_ARRAY_BUFFER):
		c.fail(gl.INVALID_OPERATION, fn, "Cannot copy into an element buffer destination from a non-element buffer source")
	case c.capturing(fn, a) || c.capturing(fn, b):
	case n > 0:
		b.ranges = nil
		b.drv.Write(int(dst), append([]byte(nil), a.drv.Bytes()[src:src+n]...))
	}
}

func (c *Context) GetBufferSubData(target uint32, at int64, to []byte) {
	const fn = "getBufferSubData"
	if c.lost {
		return
	}
	b := c.bound(fn, target)
	if b == nil {
		return
	}
	if c.capturing(fn, b) {
		return
	}
	if at < 0 || at > int64(b.size-len(to)) {
		c.fail(gl.INVALID_VALUE, fn, "buffer overflow")
		return
	}
	if len(to) > 0 {
		copy(to, b.drv.Bytes()[at:])
	}
}

func (c *Context) GetBufferParameter(target, p uint32) any {
	const fn = "getBufferParameter"
	if c.lost {
		return nil
	}
	b := c.bound(fn, target)
	if b == nil {
		return nil
	}
	switch p {
	case gl.BUFFER_SIZE:
		return int64(b.size)
	case gl.BUFFER_USAGE:
		return int64(b.usage)
	}
	c.badEnum(fn, "parameter name")
	return nil
}

// BindBufferRange is bindBufferRange; with a size of 0, bindBufferBase.
func (c *Context) BindBufferRange(target, index uint32, b *BufferObject, at, size int64, whole bool) {
	fn := "bindBufferRange"
	if whole {
		fn = "bindBufferBase"
	}
	if c.lost || !c.ownOrNil(fn, b, b == nil) {
		return
	}
	var list []indexedBuffer
	align := int64(4)
	switch target {
	case gl.UNIFORM_BUFFER:
		list, align = c.uniformBufs, 256
	case gl.TRANSFORM_FEEDBACK_BUFFER:
		list = c.feedback.bufs
		if c.feedback.active && !c.feedback.paused {
			c.fail(gl.INVALID_OPERATION, fn, "transform feedback is active")
			return
		}
	default:
		c.badEnum(fn, "target")
		return
	}
	if int(index) >= len(list) {
		c.fail(gl.INVALID_VALUE, fn, "index out of range")
		return
	}
	if b != nil && !whole && (size <= 0 || at < 0 || at%align != 0 || target == gl.TRANSFORM_FEEDBACK_BUFFER && size%4 != 0) {
		c.fail(gl.INVALID_VALUE, fn, "invalid offset or size")
		return
	}
	if b != nil && !c.kindFits(fn, target, b) {
		return
	}
	*c.bufferBinding(target) = b
	list[index] = indexedBuffer{b, int(at), int(size)}
	if whole {
		list[index].at, list[index].size = 0, 0
	}
}

// span is the part of the buffer an indexed binding names.
func (b indexedBuffer) span() BufferRange {
	if b.buf == nil || b.buf.drv == nil {
		return BufferRange{}
	}
	n := max(b.buf.size-b.at, 0)
	if b.size > 0 {
		n = min(n, b.size)
	}
	return BufferRange{Buffer: b.buf.drv, At: b.at, Bytes: n}
}

// ---- vertex arrays

// VertexArray is a WebGLVertexArrayObject.
type VertexArray struct {
	Object
	index     *BufferObject
	attribs   [16]vertexAttrib
	everBound bool
}

type vertexAttrib struct {
	on         bool
	buf        *BufferObject
	size       int // 0: 4
	kind       uint32
	stride     int
	offset     int64
	divisor    int
	normalized bool
	integer    bool
}

type attribValue struct {
	v    [4]uint32
	kind uint32 // FLOAT, INT or UNSIGNED_INT
}

func (c *Context) CreateVertexArray() *VertexArray { return &VertexArray{Object: Object{ctx: c}} }

func (c *Context) IsVertexArray(v *VertexArray) bool {
	return !c.lost && v != nil && v.ctx == c && !v.deleted && v.everBound
}

func (c *Context) DeleteVertexArray(v *VertexArray) {
	if c.deletable("deleteVertexArray", v, v == nil) {
		v.deleted = true
		if c.vao == v {
			c.vao = c.vao0
			c.inputs.program = nil
		}
	}
}

func (c *Context) BindVertexArray(v *VertexArray) {
	if c.lost || !c.ownOrNil("bindVertexArray", v, v == nil) {
		return
	}
	if v == nil {
		v = c.vao0
	}
	v.everBound = true
	c.vao = v
	c.inputs.program = nil
}

func (c *Context) attrib(fn string, i uint32) *vertexAttrib {
	if c.lost {
		return nil
	}
	if i >= uint32(len(c.vao.attribs)) {
		c.fail(gl.INVALID_VALUE, fn, "index out of range")
		return nil
	}
	return &c.vao.attribs[i]
}

func (c *Context) EnableVertexAttribArray(i uint32) {
	if a := c.attrib("enableVertexAttribArray", i); a != nil {
		c.inputs.program = nil
		a.on = true
	}
}

func (c *Context) DisableVertexAttribArray(i uint32) {
	if a := c.attrib("disableVertexAttribArray", i); a != nil {
		c.inputs.program = nil
		a.on = false
	}
}

func (c *Context) VertexAttribDivisor(i, n uint32) {
	if a := c.attrib("vertexAttribDivisor", i); a != nil {
		c.inputs.program = nil
		a.divisor = int(min(n, math.MaxInt32))
	}
}

var componentTypes = map[uint32]ComponentType{
	gl.BYTE: Byte, gl.UNSIGNED_BYTE: UnsignedByte, gl.SHORT: Short, gl.UNSIGNED_SHORT: UnsignedShort, gl.INT: Int, gl.UNSIGNED_INT: UnsignedInt,
	gl.FLOAT: Float, gl.HALF_FLOAT: HalfFloat, gl.INT_2_10_10_10_REV: Int2101010, gl.UNSIGNED_INT_2_10_10_10_REV: UnsignedInt2101010,
}

func (c *Context) VertexAttribPointer(i uint32, size int32, kind uint32, normalized, integer bool, stride int32, offset int64) {
	fn := "vertexAttribPointer"
	if integer {
		fn = "vertexAttribIPointer"
	}
	a := c.attrib(fn, i)
	if a == nil {
		return
	}
	t, ok := componentTypes[kind]
	packed := t == Int2101010 || t == UnsignedInt2101010
	if !c.V2 && (packed || t == HalfFloat || t == Int || t == UnsignedInt) || integer && (packed || t == Float || t == HalfFloat) {
		ok = false
	}
	switch {
	case !ok:
		c.badEnum(fn, "type")
		return
	case size < 1 || size > 4:
		c.fail(gl.INVALID_VALUE, fn, "bad size")
		return
	case stride < 0 || stride > 255:
		c.fail(gl.INVALID_VALUE, fn, "bad stride")
		return
	case offset < 0:
		c.fail(gl.INVALID_VALUE, fn, "bad offset")
		return
	case packed && size != 4:
		c.fail(gl.INVALID_OPERATION, fn, "size != 4")
		return
	case int(stride)%t.Size() != 0 || offset%int64(t.Size()) != 0:
		c.fail(gl.INVALID_OPERATION, fn, "stride or offset not valid for type")
		return
	case c.arrayBuffer == nil && offset != 0:
		c.fail(gl.INVALID_OPERATION, fn, "no ARRAY_BUFFER is bound and offset is non-zero")
		return
	}
	c.inputs.program = nil
	a.buf, a.size, a.kind, a.normalized, a.integer, a.stride, a.offset = c.arrayBuffer, int(size), kind, normalized, integer, int(stride), offset
}

// VertexAttrib sets a constant attribute, of floats, INTs or UNSIGNED_INTs.
func (c *Context) VertexAttrib(i, kind uint32, v [4]uint32) {
	if c.attrib("vertexAttrib", i) != nil {
		c.inputs.program = nil
		c.values[i] = attribValue{v, kind}
	}
}

func (c *Context) GetVertexAttribOffset(i, p uint32) int64 {
	const fn = "getVertexAttribOffset"
	a := c.attrib(fn, i)
	if a == nil {
		return 0
	}
	if p != gl.VERTEX_ATTRIB_ARRAY_POINTER {
		c.badEnum(fn, "parameter name")
		return 0
	}
	return a.offset
}

func (c *Context) GetVertexAttrib(i, p uint32) any {
	const fn = "getVertexAttrib"
	a := c.attrib(fn, i)
	if a == nil {
		return nil
	}
	switch p {
	case gl.VERTEX_ATTRIB_ARRAY_BUFFER_BINDING:
		return a.buf
	case gl.VERTEX_ATTRIB_ARRAY_ENABLED:
		return a.on
	case gl.VERTEX_ATTRIB_ARRAY_SIZE:
		if a.size == 0 {
			return int64(4)
		}
		return int64(a.size)
	case gl.VERTEX_ATTRIB_ARRAY_STRIDE:
		return int64(a.stride)
	case gl.VERTEX_ATTRIB_ARRAY_TYPE:
		if a.kind == 0 {
			return int64(gl.FLOAT)
		}
		return int64(a.kind)
	case gl.VERTEX_ATTRIB_ARRAY_NORMALIZED:
		return a.normalized
	case gl.CURRENT_VERTEX_ATTRIB:
		v := c.values[i]
		switch v.kind {
		case gl.INT:
			return []int32{int32(v.v[0]), int32(v.v[1]), int32(v.v[2]), int32(v.v[3])}
		case gl.UNSIGNED_INT:
			return v.v[:]
		}
		f := make([]float32, 4)
		for k := range f {
			f[k] = math.Float32frombits(v.v[k])
		}
		return f
	case gl.VERTEX_ATTRIB_ARRAY_DIVISOR:
		if c.V2 || c.exts["ANGLE_instanced_arrays"] {
			return int64(a.divisor)
		}
	case gl.VERTEX_ATTRIB_ARRAY_INTEGER:
		if c.V2 {
			return a.integer
		}
	}
	c.badEnum(fn, "parameter name")
	return nil
}
