package metal

import (
	"fmt"
	"strings"

	"github.com/adrianliechti/scout/gpu/shader"
)

// WGSL lays out buffers in bytes. The checked tree bounds indices and
// describes the offset of each scalar, including any structure padding.
func (e *emitter) memoryWord(m *shader.Memory, i int, t *shader.Type) string {
	if t.Half {
		space := "device"
		if m.Block.Shared {
			space = "threadgroup"
		} else if !m.Block.Writable {
			space = "const device"
		}
		// Store a single half directly. A read-modify-write of the
		// enclosing uint would race a write to the adjacent element.
		return fmt.Sprintf("reinterpret_cast<%s half*>(b%d)[offset / 2u + %du]", space, e.p.BlockIndex(m.Block), m.ScalarOffset(i)/2)
	}
	return fmt.Sprintf("b%d[offset / 4u + %du]", e.p.BlockIndex(m.Block), m.ScalarOffset(i)/4)
}

// A typed view may refer to an incomplete last element. Guard reads
// and writes against the bound range, including suballocated buffers.
func (e *emitter) inView(m *shader.Memory, i int, t *shader.Type) string {
	return fmt.Sprintf("offset + %du <= (%s)", m.ScalarOffset(i)+t.ScalarBytes(), e.expr(m.Block.ViewBytes))
}

func (e *emitter) loadMemory(m *shader.Memory) string {
	i := 0
	var load func(*shader.Type) string
	load = func(t *shader.Type) string {
		var parts []string
		switch t.Basic {
		case shader.Array:
			for range t.Len {
				parts = append(parts, load(t.Elem))
			}
		case shader.StructOf:
			for _, f := range t.Struct.Fields {
				parts = append(parts, load(f.Type))
			}
		default:
			for range t.Size() {
				x := e.memoryWord(m, i, t)
				if m.Block.Atomic && !t.Half {
					x = "atomic_load_explicit(&" + x + ", memory_order_relaxed)"
				}
				if !t.Half {
					x = fromRaw(t.Basic, x)
				}
				if m.Block.ViewBytes != nil {
					x = "(" + e.inView(m, i, t) + " ? " + x + " : " + e.typ(t.Shape(1, 1)) + "(0))"
				}
				parts = append(parts, x)
				i++
			}
		}
		return e.aggregate(t, parts)
	}
	return load(m.T)
}

func (e *emitter) storeMemory(m *shader.Memory, a *shader.Assign) string {
	var code strings.Builder
	fmt.Fprintf(&code, "([&]() { uint offset = uint(%s); ", e.expr(m.Offset))
	y := e.expr(a.Y)
	if a.Op != shader.NoOp {
		y = e.binary(a.Op, e.loadMemory(m), y, m.T, a.Y.Type(), m.T)
	}
	fmt.Fprintf(&code, "auto value = %s; ", y)
	types := m.T.Components(nil)
	for i, v := range flatten("value", m.T) {
		t := types[i]
		lhs, rhs := e.memoryWord(m, i, t), v
		if !t.Half {
			rhs = raw(t.Basic, v)
		}
		if m.Block.ViewBytes != nil {
			fmt.Fprintf(&code, "if (%s) ", e.inView(m, i, t))
		}
		if m.Block.Atomic && !t.Half {
			fmt.Fprintf(&code, "atomic_store_explicit(&%s,%s,memory_order_relaxed); ", lhs, rhs)
		} else {
			fmt.Fprintf(&code, "%s = %s; ", lhs, rhs)
		}
	}
	return code.String() + "return value; }())"
}

func (e *emitter) atomic(v *shader.Builtin) string {
	e.effects++
	m := v.Args[0].(*shader.Memory)
	name := map[string]string{
		"atomicLoad": "load", "atomicStore": "store", "atomicExchange": "exchange", "atomicAdd": "fetch_add",
		"atomicSub": "fetch_sub", "atomicAnd": "fetch_and", "atomicOr": "fetch_or", "atomicXor": "fetch_xor",
		"atomicMax": "fetch_max", "atomicMin": "fetch_min",
	}[v.Name]
	ptr := fmt.Sprintf("&b%d[uint(%s)/4u]", e.p.BlockIndex(m.Block), e.expr(m.Offset))
	if m.T.Basic == shader.Int {
		space := "device"
		if m.Block.Shared {
			space = "threadgroup"
		}
		ptr = "reinterpret_cast<" + space + " atomic_int*>(" + ptr + ")"
	}
	if v.Name == "atomicCompareExchangeWeak" {
		return fmt.Sprintf("([&]() { %s expected = %s; bool ok = atomic_compare_exchange_weak_explicit(%s, &expected, %s, memory_order_relaxed, memory_order_relaxed); return %s{expected, ok}; }())", e.typ(m.T), e.expr(v.Args[1]), ptr, e.expr(v.Args[2]), e.typ(v.T))
	}
	if len(v.Args) == 2 {
		ptr += ", " + e.expr(v.Args[1])
	}
	return "atomic_" + name + "_explicit(" + ptr + ", memory_order_relaxed)"
}

func (e *emitter) storeImage(v *shader.Builtin) string {
	e.effects++
	typ := v.Args[0].Type()
	n := v.Args[1].Type().Rows
	pos, extra := "p.xy", ""
	switch typ.Dim {
	case shader.Dim2DArray:
		pos, extra = "p.xy, p.z", " && p.z < img.get_array_size()"
	case shader.Dim3D:
		pos, extra = "p", " && p.z < img.get_depth()"
	}
	return fmt.Sprintf("([&]() { auto img = %s.image; uint%d p = uint%d(%s); auto value = %s; if (p.x < img.get_width() && p.y < img.get_height()%s) img.write(value, %s); }())",
		e.expr(v.Args[0]), n, n, e.expr(v.Args[1]), e.expr(v.Args[2]), extra, pos)
}

func computeSource(p *shader.Program) (string, error) {
	s := p.Compute
	e := &emitter{p: p, shader: s, prefix: "C", vars: map[*shader.Var]string{}, funcs: map[*shader.Func]string{}, types: map[*shader.Struct]string{}, helpers: map[string]bool{}}
	var params, init []string
	e.printf("struct CStage {\n")
	if p.Words > 0 {
		e.printf("    const device uint* words;\n")
		init = append(init, "words")
		params = append(params, fmt.Sprintf("const device uint* words [[buffer(%d)]]", uniformSlot))
	}
	var shared strings.Builder
	size := s.WorkgroupSize
	count := size[0] * size[1] * size[2]
	slot := 0
	for i, b := range s.Blocks {
		typ := "uint"
		if b.Atomic {
			typ = "atomic_uint"
		}
		scope := "device"
		if !b.Writable {
			scope = "const device"
		}
		if b.Shared {
			scope = "threadgroup"
			n := (b.Size + 3) / 4
			fmt.Fprintf(&shared, "    threadgroup %s b%d[%d];\n    for (uint i = localIndex; i < %du; i += %du) ", typ, i, n, n, count)
			if b.Atomic {
				fmt.Fprintf(&shared, "atomic_store_explicit(&b%d[i], 0u, memory_order_relaxed);\n", i)
			} else {
				fmt.Fprintf(&shared, "b%d[i] = 0u;\n", i)
			}
		} else {
			params = append(params, fmt.Sprintf("%s %s* b%d [[buffer(%d)]]", scope, typ, i, slot))
			slot++
		}
		e.printf("    %s %s* b%d;\n", scope, typ, i)
		init = append(init, fmt.Sprintf("b%d", i))
	}
	if slot > uniformSlot {
		return "", fmt.Errorf("metal: too many compute buffers")
	}
	for i, v := range p.Samplers {
		e.printf("    %s t%d;\n", e.typ(v.Type), i)
		params = append(params, fmt.Sprintf("%s tex%d [[texture(%d)]], sampler smp%d [[sampler(%d)]]", textureType(v.Type), i, i, i, i))
		init = append(init, fmt.Sprintf("{tex%d, smp%d, true}", i, i))
	}
	inputs := []string{"gl_GlobalInvocationID", "gl_LocalInvocationID", "gl_WorkGroupID", "gl_NumWorkGroups", "gl_LocalInvocationIndex"}
	e.stageMembers(inputs)
	params = append(params, "uint3 gid [[thread_position_in_grid]]", "uint3 lid [[thread_position_in_threadgroup]]",
		"uint3 wg [[threadgroup_position_in_grid]]", "uint3 num [[threadgroups_per_grid]]", "uint localIndex [[thread_index_in_threadgroup]]")
	e.printf("kernel void computeMain(%s) {\n", strings.Join(params, ", "))
	if shared.Len() != 0 {
		e.printf("%s    threadgroup_barrier(mem_flags::mem_threadgroup);\n", shared.String())
	}
	e.printf("    CStage g{%s};\n", strings.Join(init, ", "))
	for i, n := range []string{"gid", "lid", "wg", "num", "localIndex"} {
		e.set(inputs[i], n)
	}
	e.printf("    g.run();\n}\n")
	return prelude + e.decl.String() + e.body.String(), e.err
}
