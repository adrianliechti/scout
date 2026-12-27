package wgsl

import "github.com/adrianliechti/scout/gpu/shader"

// A buffer has no members and cannot be read directly. Its entire binding
// is available to typed views, including any trailing padding.
func (p *parser) bufferType() *shader.Type {
	t := shader.StructType(&shader.Struct{Name: "buffer"})
	l := &layout{opaque: true, align: 4, size: 4, runtime: true, stride: 1}
	if p.accept("<") {
		n := p.constInt(p.binary(9))
		p.expect(">")
		if n <= 0 || n%4 != 0 || n > 1<<27 {
			p.fail("invalid buffer size")
		}
		l.size, l.runtime = n, false
	}
	p.layouts[t] = l
	return t
}

func (p *parser) viewNumber(x shader.Expr, alignment int) shader.Expr {
	if x.Type() != uintType && x.Type() != intType {
		p.fail("expected an integer byte count")
	}
	if isLiteral(x) {
		n := p.constInt(x)
		if n < 0 || n%alignment != 0 {
			p.fail("invalid buffer view offset or size")
		}
		return u32(uint32(n))
	}
	return p.op(shader.And, cast(x, uintType), u32(uint32(-alignment)))
}

func (p *parser) bufferView(name string) shader.Expr {
	n := 1
	var t *shader.Type
	if name != "bufferLength" {
		p.expect("<")
		t = p.typ()
		p.expect(">")
		n++
		if name == "bufferArrayView" {
			n++
		}
	}
	args := p.args()
	if len(args) != n {
		p.fail("invalid argument count for %s", name)
	}
	ref, ok := args[0].(*pointer)
	if !ok {
		p.fail("expected a pointer to a buffer")
	}
	m, ok := ref.target.(*shader.Memory)
	if !ok || !p.layout(m.T).opaque {
		p.fail("expected a pointer to a buffer")
	}
	length := m.Block.ViewBytes
	if t == nil {
		return length
	}
	l := p.layout(t)
	if l.opaque || l.atomic || l.hasBool || n == 3 && !l.runtime {
		p.fail("invalid buffer view type")
	}
	offset := p.viewNumber(args[1], l.align)
	bytes := length
	if isLiteral(length) {
		limit := p.constInt(length)
		if l.size > limit || isLiteral(offset) && p.constInt(offset) > limit-l.size {
			p.fail("buffer view exceeds buffer size")
		}
	}
	if n == 3 {
		bytes = p.viewNumber(args[2], 1)
		if isLiteral(bytes) {
			size := p.constInt(bytes)
			if size < l.start+l.stride || (size-l.start)%l.stride != 0 {
				p.fail("invalid buffer array view size")
			}
			if isLiteral(length) && (size > p.constInt(length) || isLiteral(offset) && p.constInt(offset) > p.constInt(length)-size) {
				p.fail("buffer array view exceeds buffer size")
			}
		}
	}
	// Keep offset arithmetic in range. Both drivers also guard individual
	// loads and stores, since a runtime binding can be smaller than T.
	offset = p.viewLimit(offset, length)
	out := &shader.Memory{Block: m.Block, Offset: offset, T: t}
	if n == 3 {
		// Store the count separately, so a let-bound pointer evaluates its
		// size expression only once and retains the explicit view limit.
		out.ViewCount = p.viewCount(p.viewLimit(bytes, length), l.start, l.stride)
	}
	return &pointer{target: out, root: ref.root}
}

func (p *parser) viewLimit(x, limit shader.Expr) shader.Expr {
	return shader.Fold(&shader.Builtin{Name: "min", Args: []shader.Expr{x, limit}, T: uintType})
}

func (p *parser) viewCount(bytes shader.Expr, start, stride int) shader.Expr {
	if start != 0 {
		prefix := u32(uint32(start))
		bytes = p.op(shader.Sub, shader.Fold(&shader.Builtin{Name: "max", Args: []shader.Expr{bytes, prefix}, T: uintType}), prefix)
	}
	return p.op(shader.Div, bytes, u32(uint32(stride)))
}
