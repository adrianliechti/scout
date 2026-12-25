package metal

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/gpu/shader"
)

// Uniforms outside blocks are packed words. Uniform blocks use std140,
// including its matrix padding, member offsets and optional row-major order.
// Compute addresses for the path being read, so indexing a large array
// doesn't copy it into thread-local storage.
type address struct {
	block   int  // -1 for packed uniforms
	top     bool // at an interface block, whose fields have individual layouts
	row     bool
	at      int // in words
	dynamic string
}

func (a address) member(t *shader.Type, i int) address {
	f := t.Struct.Fields[i]
	switch {
	case a.top:
		a.row, a.top = f.RowMajor, false
		a.at += f.Offset / 4
	case a.block >= 0:
		a.at += shader.FieldOffset140(t.Struct, i, a.row) / 4
	default:
		for _, field := range t.Struct.Fields[:i] {
			a.at += field.Type.Size()
		}
	}
	return a
}

func (a address) element(t *shader.Type, i int) address {
	if a.top {
		a.block += i
	} else if a.block >= 0 {
		a.at += shader.Stride140(t, a.row) / 4 * i
	} else {
		a.at += t.Elem.Size() * i
	}
	return a
}

func (e *emitter) address(x shader.Expr) (address, bool) {
	switch v := x.(type) {
	case *shader.Ref:
		r := v.Var
		if r.Block != nil {
			return address{block: e.p.BlockIndex(r.Block), at: r.Offset / 4, top: r.Block.Var == r, row: r.RowMajor}, true
		}
		if r.Storage == shader.Uniform || r.Storage == shader.Special && r.Name == "gl_DepthRange" {
			return address{block: -1, at: e.p.Slot(r)}, true
		}
	case *shader.Member:
		if a, ok := e.address(v.X); ok {
			return a.member(v.X.Type(), v.Field), true
		}
	case *shader.Index:
		t := v.X.Type()
		if t.Basic != shader.Array {
			break
		}
		a, ok := e.address(v.X)
		if !ok {
			break
		}
		if lit, ok := v.I.(*shader.Lit); ok {
			return a.element(t, int(lit.V[0])), true
		}
		if t.Has(shader.Sampler) || a.top {
			break
		}
		stride := a.element(t, 1).at - a.at
		a.dynamic += fmt.Sprintf(" + %du * %s", stride, e.index(v))
		return a, true
	}
	return address{}, false
}

func (e *emitter) uniform(a address, t *shader.Type) string {
	if a.dynamic != "" {
		offset := a.dynamic
		a.dynamic = " + offset"
		return "([&]() { uint offset = 0u" + offset + "; return " + e.load(a, t) + "; }())"
	}
	return e.load(a, t)
}

func (e *emitter) load(a address, t *shader.Type) string {
	var parts []string
	switch t.Basic {
	case shader.Sampler:
		slot := e.p.SamplerAt(a.at)
		if slot < 0 {
			e.fail("missing sampler at word %d", a.at)
		}
		return "t" + strconv.Itoa(slot)
	case shader.Array:
		for i := range t.Len {
			parts = append(parts, e.load(a.element(t, i), t.Elem))
		}
	case shader.StructOf:
		for i, f := range t.Struct.Fields {
			parts = append(parts, e.load(a.member(t, i), f.Type))
		}
	default:
		src := "words"
		if a.block >= 0 {
			src = "b" + strconv.Itoa(a.block)
		}
		for c := range t.Cols {
			for r := range t.Rows {
				at := c*t.Rows + r
				if a.block >= 0 && t.Matrix() {
					at = c*4 + r
					if a.row {
						at = r*4 + c
					}
				}
				v := fmt.Sprintf("%s[%du%s]", src, a.at+at, a.dynamic)
				parts = append(parts, fromRaw(t.Basic, v))
			}
		}
	}
	return e.aggregate(t, parts)
}

func (e *emitter) aggregate(t *shader.Type, parts []string) string {
	if t.Scalar() {
		return parts[0]
	}
	if t.Basic == shader.Array || t.Basic == shader.StructOf {
		return e.typ(t) + "{" + strings.Join(parts, ", ") + "}"
	}
	if t.Matrix() {
		cols := make([]string, t.Cols)
		for i := range cols {
			cols[i] = vector(shader.Float, t.Rows) + "(" + strings.Join(parts[i*t.Rows:(i+1)*t.Rows], ", ") + ")"
		}
		parts = cols
	}
	return e.typ(t) + "(" + strings.Join(parts, ", ") + ")"
}
