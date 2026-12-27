package metal

import (
	_ "embed"
	"fmt"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/gpu"
	"github.com/adrianliechti/scout/gpu/shader"
)

//go:embed prelude.metal
var prelude string

// compileSource operates on Scout's checked trees. User names never enter
// Metal source. The linker supplies uniform offsets and varying locations.
func compileSource(p *shader.Program, state *gpu.PipelineState) (string, error) {
	var out strings.Builder
	out.WriteString(prelude)
	lanes := packVaryings(p)
	for _, s := range []*shader.Shader{p.Vertex, p.Fragment} {
		e := emitter{p: p, shader: s, lanes: lanes, prefix: "V", vars: map[*shader.Var]string{}, funcs: map[*shader.Func]string{}, types: map[*shader.Struct]string{}, helpers: map[string]bool{}}
		if s.Fragment {
			e.prefix = "F"
		}
		e.state = state
		e.stage()
		if e.err != nil {
			return "", e.err
		}
		out.WriteString(e.decl.String())
		out.WriteString(e.body.String())
	}
	return out.String(), nil
}

type emitter struct {
	p                    *shader.Program
	shader               *shader.Shader
	prefix               string
	vars                 map[*shader.Var]string
	funcs                map[*shader.Func]string
	types                map[*shader.Struct]string
	helpers              map[string]bool
	lanes                []lane
	state                *gpu.PipelineState
	decl, body           strings.Builder
	err                  error
	effects, derivatives int
	cost                 int
}

func attributeCode(a gpu.Attrib) uint32 {
	code := uint32(a.Type) | uint32(a.Size)<<8
	if a.Normalized {
		code |= 1 << 16
	}
	if a.Integer {
		code |= 1 << 17
	}
	return code
}

func (e *emitter) fail(text string, args ...any) {
	if e.err == nil {
		e.err = fmt.Errorf("metal: "+text, args...)
	}
}
func (e *emitter) printf(format string, args ...any) {
	if e.err == nil {
		fmt.Fprintf(&e.body, format, args...)
		if e.body.Len()+e.decl.Len() > 8<<20 {
			e.fail("shader source is too large")
		}
	}
}
func (e *emitter) name(v *shader.Var) string {
	if n := e.vars[v]; n != "" {
		return n
	}
	n := "v" + strconv.Itoa(len(e.vars))
	e.vars[v] = n
	return n
}
func (e *emitter) special(name, def string) string {
	if v := e.shader.Special(name); v != nil {
		return "g." + e.name(v)
	}
	return def
}

func scalar(t shader.Basic) string {
	return [...]string{"void", "bool", "int", "uint", "float"}[t]
}
func vector(t shader.Basic, n int) string {
	if n <= 1 {
		return scalar(t)
	}
	return scalar(t) + strconv.Itoa(n)
}

func (e *emitter) typ(t *shader.Type) string {
	switch t.Basic {
	case shader.Array:
		return fmt.Sprintf("array<%s, %d>", e.typ(t.Elem), t.Len)
	case shader.StructOf:
		if n := e.types[t.Struct]; n != "" {
			return n
		}
		n := e.prefix + "Type" + strconv.Itoa(len(e.types))
		e.types[t.Struct] = n
		var fields strings.Builder
		for i, f := range t.Struct.Fields {
			fmt.Fprintf(&fields, "    %s m%d;\n", e.typ(f.Type), i)
		}
		fmt.Fprintf(&e.decl, "struct %s {\n%s};\n", n, fields.String())
		return n
	case shader.Sampler:
		n := e.prefix + "Sampler" + strconv.Itoa(int(t.Dim)) + scalar(t.Of)
		if t.Shadow {
			n += "Shadow"
		}
		n += t.ImageAccess
		if t.Multisampled {
			n += "MS"
		}
		if !e.helpers[n] {
			e.helpers[n] = true
			fmt.Fprintf(&e.decl, "struct %s { %s image; sampler state; bool complete; };\n", n, textureType(t))
		}
		return n
	}
	if t.Half {
		if t.Matrix() {
			return fmt.Sprintf("half%dx%d", t.Cols, t.Rows)
		}
		if t.Vector() {
			return "half" + strconv.Itoa(t.Rows)
		}
		return "half"
	}
	if t.Matrix() {
		return fmt.Sprintf("float%dx%d", t.Cols, t.Rows)
	}
	return vector(t.Basic, t.Rows)
}

func textureType(t *shader.Type) string {
	if t.Multisampled {
		return "texture2d_ms<" + scalar(t.Of) + ", access::read>"
	}
	prefix := "texture"
	if t.Shadow {
		prefix = "depth"
	}
	dim := [...]string{"2d", "cube", "3d", "2d_array", "2d", "cube_array"}[t.Dim]
	access := ""
	if t.ImageAccess != "" {
		access = ", access::" + t.ImageAccess
	}
	return prefix + dim + "<" + scalar(t.Of) + access + ">"
}

// Each interpolation mode has its own packed vector stream. Flat scalars
// travel as raw uint bits, allowing integer and float outputs to share slots.
type lane struct {
	mode            string
	slot, component int
}

func packVaryings(p *shader.Program) []lane {
	var list []lane
	next := map[string]lane{}
	slots := 0
	for _, s := range p.Varyings[:p.Interpolated] {
		mode := ""
		if s.Flat {
			mode = "flat"
		} else if s.Linear || s.Sample || s.Centroid {
			mode = "center"
			if s.Sample {
				mode = "sample"
			} else if s.Centroid {
				mode = "centroid"
			}
			if s.Linear {
				mode += "_no_perspective"
			} else {
				mode += "_perspective"
			}
		}
		l := next[mode]
		if l.component == 0 {
			l.mode, l.slot = mode, slots
			slots++
		}
		list = append(list, l)
		l.component = (l.component + 1) % 4
		next[mode] = l
	}
	return list
}

func (l lane) field(prefix string) string {
	return fmt.Sprintf("%s.q%d.%c", prefix, l.slot, "xyzw"[l.component])
}

func (e *emitter) raster() {
	e.printf("struct %sRaster {\n    float4 pos [[position]];\n", e.prefix)
	if !e.shader.Fragment {
		e.printf("    float radius [[point_size]];\n")
	}
	if e.p.Words > 0 {
		attr := ""
		if e.shader.Fragment {
			attr = ", flat"
		}
		e.printf("    uint base [[user(base)%s]];\n", attr)
	}
	if e.p.Fragment.Special("gl_PrimitiveID") != nil {
		attr := ""
		if e.shader.Fragment {
			attr = ", flat"
		}
		e.printf("    uint lineIndex [[user(lineIndex)%s]];\n", attr)
	}
	for _, l := range e.lanes {
		if l.component != 0 {
			continue
		}
		typ, attr := "float4", ""
		if l.mode == "flat" {
			typ = "uint4"
		}
		if e.shader.Fragment && l.mode != "" {
			attr = ", " + l.mode
		}
		e.printf("    %s q%d [[user(q%d)%s]];\n", typ, l.slot, l.slot, attr)
	}
	e.printf("};\n")
}

func active(fragment, v, f bool) bool { return fragment && f || !fragment && v }

// Both stages use the same buffer layout. Slots 0..15 hold vertex buffers,
// 16..27 uniform blocks, 28 draw data or a coverage mask, 29 uniform words
// and 30 the output of a transform feedback dispatch.
const (
	blockSlot    = 16
	drawSlot     = 28
	uniformSlot  = 29
	feedbackSlot = 30
)

func (e *emitter) stage() {
	s, p := e.shader, e.p
	e.raster()
	e.printf("struct %sStage {\n", e.prefix)
	var params, init []string
	if p.Words > 0 {
		e.printf("    const device uint* words;\n")
		if s.Fragment {
			init = append(init, "words + in.base")
		} else {
			init = append(init, "words + base")
		}
		params = append(params, fmt.Sprintf("const device uint* words [[buffer(%d)]]", uniformSlot))
	}
	slot := blockSlot
	for i, b := range p.Blocks {
		if !active(s.Fragment, b.Vertex, b.Fragment) {
			continue
		}
		typ := "const device uint*"
		if b.Writable {
			typ = "device uint*"
			if b.Atomic {
				typ = "device atomic_uint*"
			}
		}
		e.printf("    %s b%d;\n", typ, i)
		params = append(params, fmt.Sprintf("%s b%d [[buffer(%d)]]", typ, i, slot))
		init = append(init, fmt.Sprintf("b%d", i))
		slot++
	}
	slot = 0
	for i, v := range p.Samplers {
		if !active(s.Fragment, v.Vertex, v.Fragment) {
			continue
		}
		e.printf("    %s t%d;\n", e.typ(v.Type), i)
		params = append(params, fmt.Sprintf("%s tex%d [[texture(%d)]], sampler smp%d [[sampler(%d)]]", textureType(v.Type), i, slot, i, slot))
		mask := "draw.complete"
		if s.Fragment {
			mask = "coverage.z"
		}
		init = append(init, fmt.Sprintf("{tex%d,smp%d,(%s & (1u << %d)) != 0}", i, i, mask, i))
		slot++
	}
	e.stageMembers([]string{"gl_Position", "gl_PointSize", "gl_FragCoord", "gl_FrontFacing", "gl_PrimitiveID", "gl_SampleID", "gl_SampleMaskIn", "gl_SampleMask", "gl_PointCoord", "gl_VertexID", "gl_InstanceID", "gl_FragColor", "gl_FragData", "gl_FragDepth", "gl_FragDepthEXT"})
	if s.Fragment {
		e.fragment(params, strings.Join(init, ", "))
	} else {
		params = append(params, fmt.Sprintf("constant Draw& draw [[buffer(%d)]]", drawSlot))
		for _, a := range p.Attribs {
			if a.Location < 0 {
				continue
			}
			for j := range a.Type.Cols {
				loc := a.Location + j
				params = append(params, fmt.Sprintf("const device uchar* a%d [[buffer(%d)]]", loc, loc))
			}
		}
		e.vertex(params, strings.Join(init, ", "), rasterVertex)
		e.vertex(params, strings.Join(init, ", "), lineVertex)
		if len(p.Feedback) > 0 {
			e.vertex(params, strings.Join(init, ", "), captureVertex)
		}
	}
}

func (e *emitter) stageMembers(specials []string) {
	s := e.shader
	e.printf("    uint iterations;\n")
	for _, v := range s.Globals {
		if v.Storage == shader.Uniform || !v.Used && v.Storage != shader.Output {
			continue
		}
		e.printf("    %s %s;\n", e.typ(v.Type), e.name(v))
	}
	for _, name := range specials {
		if v := s.Special(name); v != nil {
			e.printf("    %s %s;\n", e.typ(v.Type), e.name(v))
		}
	}
	for i, f := range s.Funcs {
		e.funcs[f] = "f" + strconv.Itoa(i)
	}
	for _, f := range s.Funcs {
		e.function(f)
	}
	e.printf("    void run() {\n")
	for _, v := range s.Globals {
		if v.Storage != shader.Uniform && v.Used && v.Init != nil {
			e.printf("    %s = %s;\n", e.name(v), e.expr(v.Init))
		}
	}
	e.printf("    %s();\n    }\n};\n", e.funcs[s.Main])
}

func (e *emitter) set(name, expr string) {
	if v := e.shader.Special(name); v != nil {
		e.printf("    g.%s = %s;\n", e.name(v), expr)
	}
}

type vertexMode int

const (
	rasterVertex vertexMode = iota
	lineVertex
	captureVertex
)

func (e *emitter) vertex(params []string, init string, mode vertexMode) {
	switch mode {
	case captureVertex:
		e.printf("kernel void capture(uint index [[thread_position_in_grid]], device uint* dest [[buffer(%d)]], %s) {\n", feedbackSlot, strings.Join(params, ", "))
		e.printf("    uint vid = draw.first + index %% draw.count, iid = index / draw.count;\n")
	case lineVertex:
		e.printf("vertex VRaster vertexLines(uint corner [[vertex_id]], uint segment [[instance_id]], const device uint2* ends [[buffer(%d)]], %s) {\n", feedbackSlot, strings.Join(params, ", "))
		e.printf("    uint iid = segment / draw.count;\n    auto shade = [&](uint vid) -> VRaster {\n")
	default:
		e.printf("vertex VRaster vertexMain(uint vid [[vertex_id]], uint iid [[instance_id]], %s) {\n", strings.Join(params, ", "))
	}
	if e.p.Words > 0 {
		e.printf("    uint base = iid * draw.stride;\n    if (draw.stride != 0) iid = 0;\n")
	}
	e.printf("    VStage g{%s};\n", init)
	e.set("gl_VertexID", "int(vid)")
	e.set("gl_InstanceID", "int(iid)")
	e.set("gl_PointSize", "1.0f")
	values := make([]string, len(e.p.Varyings))
	for _, v := range e.shader.Globals {
		at := e.p.Slot(v)
		if at < 0 {
			continue
		}
		switch v.Storage {
		case shader.Input:
			if !v.Used {
				continue
			}
			t := v.Type
			for col := range t.Cols {
				dest := "g." + e.name(v)
				if t.Matrix() {
					dest += "[" + strconv.Itoa(col) + "]"
				}
				loc := at + col
				args := fmt.Sprintf("draw.attr[%d], vid, iid", loc)
				if e.state != nil && loc < len(e.state.Attribs) {
					a := e.state.Attribs[loc]
					index := "vid"
					if a.Divisor != 0 {
						index = fmt.Sprintf("(iid / %du)", a.Divisor)
					}
					args = fmt.Sprintf("draw.attr[%d].offset + %du * %s, %du", loc, a.Stride, index, attributeCode(a))
				}
				e.printf("    %s = as_type<%s4>(attributeValue(a%d, %s)).%s;\n", dest, scalar(t.Basic), loc, args, "xyzw"[:t.Rows])
			}
		case shader.Output:
			copy(values[at:], flatten("g."+e.name(v), v.Type))
		}
	}
	e.printf("    g.run();\n")
	pos, size := e.special("gl_Position", "float4(0.0f)"), e.special("gl_PointSize", "1.0f")
	if mode == captureVertex {
		e.feedback(values, pos, size)
		e.printf("}\n")
		return
	}
	// Y is reflected so texture and buffer row numbers stay identical to
	// GL's. Metal clips depth to [0,w] instead of [-w,w].
	e.printf("    VRaster out{};\n    out.pos = %s;\n", pos)
	if mode == lineVertex && e.p.Fragment.Special("gl_PrimitiveID") != nil {
		// An expanded line is two triangles in one hardware instance.
		e.printf("    out.lineIndex = 1u + segment %% draw.count;\n")
	}
	if e.p.Words > 0 {
		e.printf("    out.base = base;\n")
	}
	e.printf("    out.pos.y = -out.pos.y;\n    out.pos.z = (out.pos.z + out.pos.w) * 0.5f;\n")
	e.printf("    out.radius = clamp(%s, 1.0f, 511.0f);\n", size)
	for i, l := range e.lanes {
		value := values[i]
		if l.mode == "flat" {
			value = raw(e.p.Varyings[i].Kind, value)
		}
		e.printf("    %s = %s;\n", l.field("out"), value)
	}
	e.printf("    return out;\n")
	if mode == lineVertex {
		e.line()
	}
	e.printf("}\n")
}

// MSAA line coverage is a rectangle of constant width perpendicular to
// the line. The hardware line primitive uses different coverage on slopes.
// Emit a four-corner triangle strip per segment. Compute its normal in
// homogeneous coordinates so lines crossing the near plane still clip.
func (e *emitter) line() {
	e.printf(`    };
    uint2 pair = ends[segment %% draw.count];
    VRaster a = shade(pair.x), b = shade(pair.y);
    float2 size = float2(draw.width, draw.height);
    float2 d = (b.pos.xy * a.pos.w - a.pos.xy * b.pos.w) * size;
    float2 n = float2(-d.y, d.x) * rsqrt(max(dot(d,d), 1e-30f)) / size;
    VRaster v = (corner & 1u) ? b : a;
    v.pos.xy += (corner < 2 ? -n : n) * v.pos.w;
`)
	for _, l := range e.lanes {
		if l.mode == "flat" && l.component == 0 {
			e.printf("    v.q%d = b.q%d;\n", l.slot, l.slot)
		}
	}
	e.printf("    return v;\n")
}

func (e *emitter) feedback(values []string, pos, size string) {
	total := 0
	for _, f := range e.p.Feedback {
		total += f.Type.Size() * f.Size
	}
	offset := 0
	for k, f := range e.p.Feedback {
		n := f.Type.Size() * f.Size
		e.printf("    if (draw.capture == 0 || draw.capture == %du) {\n", k+1)
		e.printf("        uint start = draw.capture == 0 ? index * %du + %du : index * %du;\n", total, offset, n)
		for j := range n {
			value, kind := size, shader.Float
			switch f.Special {
			case "gl_Position":
				value = fmt.Sprintf("%s[%d]", pos, j)
			case "gl_PointSize":
			default:
				value, kind = values[f.Base+j], e.p.Varyings[f.Base+j].Kind
			}
			e.printf("        dest[start + %du] = %s;\n", j, raw(kind, value))
		}
		e.printf("    }\n")
		offset += n
	}
}

func (e *emitter) fragment(params []string, init string) {
	s := e.shader
	var results []string
	alpha := ""
	e.printf("struct Colors {\n")
	add := func(n int, t *shader.Type, value string) {
		e.printf("    %s c%d [[color(%d)]];\n", e.typ(t), n, n)
		results = append(results, value)
		if n == 0 && t.Basic == shader.Float && t.Rows == 4 {
			alpha = value + ".a"
		}
	}
	for _, v := range s.Globals {
		if v.Storage != shader.Output || !v.Written {
			continue
		}
		n := max(0, v.Location)
		if v.Type.Basic == shader.Array {
			for i := range v.Type.Len {
				add(n+i, v.Type.Elem, fmt.Sprintf("g.%s[%d]", e.name(v), i))
			}
		} else {
			add(n, v.Type, "g."+e.name(v))
		}
	}
	if v := s.Special("gl_FragColor"); v != nil && v.Written {
		n := 1
		if s.Exts["GL_EXT_draw_buffers"] {
			n = 8
		}
		for i := range n {
			add(i, v.Type, "g."+e.name(v))
		}
	}
	if v := s.Special("gl_FragData"); v != nil && v.Written {
		for i := range v.Type.Len {
			add(i, v.Type.Elem, fmt.Sprintf("g.%s[%d]", e.name(v), i))
		}
	}
	for _, name := range []string{"gl_FragDepth", "gl_FragDepthEXT"} {
		if v := s.Special(name); v != nil && v.Written {
			e.printf("    float z [[depth(any)]];\n")
			results = append(results, "saturate(g."+e.name(v)+")")
		}
	}
	// Writing sample_mask can disable hidden surface removal on tile
	// GPUs. Omit it entirely when the pipeline keeps full coverage.
	mask := e.state == nil || !e.state.FullCoverage || s.Special("gl_SampleMask") != nil
	if mask {
		e.printf("    uint mask [[sample_mask]];\n")
		results = append(results, "mask")
	}
	e.printf("};\n")
	resultType := "Colors"
	if len(results) == 0 {
		resultType = "void"
	}
	params = append(params, fmt.Sprintf("constant uint4& coverage [[buffer(%d)]]", drawSlot))
	if s.Special("gl_PrimitiveID") != nil {
		params = append(params, "uint prim [[primitive_id]]")
	}
	if s.Special("gl_SampleID") != nil {
		params = append(params, "uint sampleID [[sample_id]]")
	}
	if s.Special("gl_SampleMaskIn") != nil {
		params = append(params, "uint sampleMask [[sample_mask]]")
	}
	if s.Special("gl_FrontFacing") != nil {
		params = append(params, "bool front [[front_facing]]")
	}
	if s.Special("gl_PointCoord") != nil {
		params = append(params, "float2 point [[point_coord]]")
	}
	e.printf("fragment %s fragmentMain(FRaster in [[stage_in]], %s) {\n", resultType, strings.Join(params, ", "))
	e.printf("    FStage g{%s};\n", init)
	e.set("gl_FragCoord", "in.pos")
	e.set("gl_FrontFacing", "front")
	e.set("gl_SampleID", "sampleID")
	e.set("gl_SampleMaskIn", "sampleMask & coverage.x")
	e.set("gl_PrimitiveID", "in.lineIndex == 0u ? prim : in.lineIndex - 1u")
	e.set("gl_PointCoord", "float2(point.x, 1.0f-point.y)")
	for _, v := range s.Globals {
		if v.Storage != shader.Input || !v.Used {
			continue
		}
		at := e.p.Slot(v)
		for i, x := range flatten("g."+e.name(v), v.Type) {
			l := e.lanes[at+i]
			val := l.field("in")
			if l.mode == "flat" {
				val = fromRaw(e.p.Varyings[at+i].Kind, val)
			}
			e.printf("    %s = %s;\n", x, val)
		}
	}
	e.printf("    g.run();\n")
	if mask {
		e.printf("    uint mask=coverage.x;\n")
	}
	if v := s.Special("gl_SampleMask"); v != nil {
		e.printf("    mask &= g.%s;\n", e.name(v))
	}
	if mask && alpha != "" {
		// Use the same deterministic alpha thresholds as the reference
		// renderer. The hardware mode dithers the mask by pixel position.
		e.printf("    if (coverage.y != 0) mask &= (1u << uint(saturate(%s) * float(coverage.y))) - 1u;\n", alpha)
	}
	if len(results) > 0 {
		e.printf("    return {%s};\n", strings.Join(results, ", "))
	}
	e.printf("}\n")
}

func raw(b shader.Basic, x string) string {
	if b == shader.Bool {
		return "uint(" + x + ")"
	}
	if b == shader.Uint {
		return x
	}
	return "as_type<uint>(" + x + ")"
}

func fromRaw(b shader.Basic, x string) string {
	if b == shader.Bool {
		return "bool(" + x + ")"
	}
	if b == shader.Uint {
		return x
	}
	return "as_type<" + scalar(b) + ">(" + x + ")"
}

// flatten is the scalar order of shader.Type.Size, retaining assignable paths.
func flatten(base string, t *shader.Type) []string {
	var out []string
	switch {
	case t.Basic == shader.StructOf:
		for i, f := range t.Struct.Fields {
			out = append(out, flatten(fmt.Sprintf("%s.m%d", base, i), f.Type)...)
		}
	case t.Basic == shader.Array:
		for i := range t.Len {
			out = append(out, flatten(fmt.Sprintf("%s[%d]", base, i), t.Elem)...)
		}
	case t.Matrix():
		for col := range t.Cols {
			for row := range t.Rows {
				out = append(out, fmt.Sprintf("%s[%d][%d]", base, col, row))
			}
		}
	case t.Vector():
		for i := range t.Rows {
			out = append(out, fmt.Sprintf("%s[%d]", base, i))
		}
	default:
		out = append(out, base)
	}
	return out
}
