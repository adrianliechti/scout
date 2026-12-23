//go:build !ios

package metal

import (
	"bytes"
	"encoding/binary"
	"unsafe"

	"github.com/adrianliechti/scout/webgl"
)

type geometry struct {
	mode, first, count object
	indices            *buffer
	temporary          object
	indexType          object // MTLIndexTypeUInt16 = 0, MTLIndexTypeUInt32 = 1
}

func (g geometry) draw(enc object, instances int) {
	index := g.temporary
	if g.indices != nil {
		index = g.indices.use()
	}
	if index == 0 {
		enc.send("drawPrimitives:vertexStart:vertexCount:instanceCount:", g.mode, g.first, g.count, object(instances))
	} else {
		enc.send("drawIndexedPrimitives:indexCount:indexType:indexBuffer:indexBufferOffset:instanceCount:",
			g.mode, g.count, g.indexType, index, g.first, object(instances))
	}
}

// Metal has no fans, loops or byte indices, and takes flat varyings from
// the first vertex of a primitive. Keep ordinary draws on the direct path.
// For the other cases assemble a list, preserving winding and vertex IDs.
func (d *driver) geometry(c *webgl.Draw, flat, lines bool) geometry {
	const unsupported = 99
	mode := [...]object{0, 1, unsupported, 2, 3, 4, unsupported}[c.Mode]
	direct := !lines && mode != unsupported && (!flat || c.Mode == webgl.Points)
	g := geometry{mode: mode, first: object(c.First), count: object(c.Count)}
	if direct && c.Index == nil {
		return g
	}
	var data []byte
	var restart uint32
	if c.Index != nil {
		size := c.IndexType.Size()
		data = c.Index.Bytes()[c.First : c.First+c.Count*size]
		restart = uint32(1)<<(8*size) - 1
		if direct && size >= 2 && c.First%4 == 0 {
			// Metal reserves the largest index for strip restart. A GL
			// list, or a WebGL 1 strip, may give it a different meaning.
			strip := c.Mode == webgl.TriangleStrip || c.Mode == webgl.LineStrip
			marker := []byte{255, 255, 255, 255}
			if strip == c.Restart || !bytes.Contains(data, marker[:size]) {
				g.indices = c.Index.(*buffer)
				g.indexType = flag(size == 4)
				return g
			}
		}
	}
	n := c.Count
	switch c.Mode {
	case webgl.Lines, webgl.LineLoop, webgl.LineStrip:
		g.mode = 1
	case webgl.TriangleFan, webgl.TriangleStrip:
		g.mode = 3
	}
	switch c.Mode {
	case webgl.LineLoop, webgl.LineStrip:
		n *= 2
	case webgl.TriangleFan, webgl.TriangleStrip:
		n = max(0, n-2) * 3
	}
	if n == 0 {
		return geometry{}
	}
	d.transient += n * 4
	buf := d.device.buffer(n * 4)
	indices := unsafe.Slice((*uint32)(unsafe.Pointer(&buf.bytes(n * 4)[0])), n)
	out := indices[:0]
	var a, b, first uint32
	line := func(x, y uint32) {
		if flat {
			x, y = y, x
		}
		out = append(out, x, y)
	}
	triangle := func(x, y, z uint32) {
		if flat {
			x, y, z = z, x, y
		}
		out = append(out, x, y, z)
	}
	step := 0
	end := func() {
		if c.Mode == webgl.LineLoop && step >= 2 {
			line(b, first)
		}
		step = 0
	}
	for i := range c.Count {
		v := uint32(c.First + i)
		if data != nil {
			switch c.IndexType {
			case webgl.UnsignedByte:
				v = uint32(data[i])
			case webgl.UnsignedShort:
				v = uint32(binary.LittleEndian.Uint16(data[2*i:]))
			default:
				v = binary.LittleEndian.Uint32(data[4*i:])
			}
			if c.Restart && v == restart {
				end()
				continue
			}
		}
		if step == 0 {
			first = v
		}
		switch c.Mode {
		case webgl.Points:
			out = append(out, v)
		case webgl.Lines:
			if step%2 == 1 {
				line(b, v)
			}
		case webgl.LineStrip, webgl.LineLoop:
			if step >= 1 {
				line(b, v)
			}
		case webgl.Triangles:
			if step%3 == 2 {
				triangle(a, b, v)
			}
		case webgl.TriangleStrip:
			if step >= 2 {
				if step%2 == 0 {
					triangle(a, b, v)
				} else {
					triangle(b, a, v)
				}
			}
		case webgl.TriangleFan:
			if step >= 2 {
				triangle(first, b, v)
			}
		}
		a, b = b, v
		step++
	}
	end()
	return geometry{mode: g.mode, count: object(len(out)), temporary: buf, indexType: 1}
}
