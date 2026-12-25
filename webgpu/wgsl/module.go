// Package wgsl checks WebGPU shader modules and lowers their entry points
// to the typed trees consumed by Scout's software and Metal drivers.
package wgsl

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/gpu/shader"
)

// Stage also serves as a GPUShaderStage visibility bit.
type Stage uint8

const (
	Vertex   Stage = 1
	Fragment Stage = 2
	Compute  Stage = 4
)

// Slot is the address of a resource in a pipeline layout.
type Slot struct{ Group, Binding int }

func (b Slot) id() string { return fmt.Sprintf("%d_%d", b.Group, b.Binding) }

// Resource describes one shader binding statically used by an entry point.
type Resource struct {
	Multisampled bool
	Slot
	Kind                  string // uniform, storage, read-only-storage, sampler, comparison, texture, storageTexture
	Dimension, SampleType string
	Format, Access        string
	Block                 *shader.Block
	// Count is a hidden uniform containing the length of the final
	// runtime array. The binding's byte length determines this at draw time.
	Count, Levels *shader.Var
	Start, Stride int
}

// TexturePair is one combined texture unit for the drivers. WGSL can
// sample a texture with different samplers in the same shader.
type TexturePair struct {
	Unit             *shader.Var
	Texture, Sampler *Resource
}

// Entry describes one entry point, including only reachable resources.
type Entry struct {
	Name          string
	Stage         Stage
	Shader        *shader.Shader
	Resources     []*Resource
	Textures      []*TexturePair
	FirstInstance *shader.Var
	missing       string // a statically referenced override without a value
}

// Module is immutable and can be shared by several pipelines.
type Module struct {
	features  []string
	source    string
	entries   []*Entry
	overrides map[string]bool
}

// LanguageFeatures lists the extensions accepted by requires directives.
func LanguageFeatures() []string {
	return []string{"buffer_view", "packed_4x8_integer_dot_product", "readonly_and_readwrite_storage_textures", "swizzle_assignment", "uniform_buffer_standard_layout"}
}

// Compile parses and validates a module, including uncalled functions.
func Compile(src string) (*Module, error) { return CompileWithFeatures(src, nil) }

// CompileWithFeatures permits enable directives for optional features
// requested on the device. They are distinct from requires directives.
func CompileWithFeatures(src string, features []string) (*Module, error) {
	return compile(src, slices.Clone(features), nil)
}

func compile(src string, features []string, constants map[string]float64) (m *Module, err error) {
	tokens, err := lex(src)
	if err != nil {
		return nil, err
	}
	m = &Module{source: src, features: features, overrides: map[string]bool{}}
	p := &parser{m: m, tokens: tokens, constants: constants, decls: map[string]*declaration{}, layouts: map[*shader.Type]*layout{}, buffers: map[*shader.Block]*Resource{}, pairs: map[pairKey]*TexturePair{}}
	defer func() {
		if v := recover(); v != nil {
			e, ok := v.(*Error)
			if !ok {
				panic(v)
			}
			m, err = nil, e
		}
	}()
	p.module()
	return m, nil
}

// Entry selects a stage and applies pipeline constants. If name is
// omitted the stage must have exactly one entry point.
func (m *Module) Entry(stage Stage, name string, constants map[string]float64) (*Entry, error) {
	for k := range constants {
		if _, ok := m.overrides[k]; !ok {
			return nil, fmt.Errorf("unknown override %q", k)
		}
	}
	if len(constants) > 0 {
		var err error
		m, err = compile(m.source, m.features, constants)
		if err != nil {
			return nil, err
		}
	}
	var result *Entry
	for _, e := range m.entries {
		if e.Stage == stage && (name == "" || name == e.Name) {
			if result != nil {
				return nil, fmt.Errorf("entryPoint is required when several functions have this stage")
			}
			result = e
		}
	}
	if result == nil {
		return nil, fmt.Errorf("no matching shader entry point %q", name)
	}
	if result.missing != "" {
		return nil, fmt.Errorf("missing override %q", result.missing)
	}
	return result, nil
}

type parser struct {
	primitiveIndex              bool
	f16                         bool
	m                           *Module
	tokens                      []token
	pos, depth, loops, switches int
	constants                   map[string]float64
	integers                    map[*shader.Lit][]int64
	floats                      map[*shader.Lit]bool
	decls                       map[string]*declaration
	decl                        *declaration
	scopes                      []map[string]any
	fn                          *function
	layouts                     map[*shader.Type]*layout
	buffers                     map[*shader.Block]*Resource
	pairs                       map[pairKey]*TexturePair
	results                     map[string]*shader.Type
	// The budget also bounds expansion of constants and local variables.
	cost int
}

type declaration struct {
	at        int
	name      string
	missing   string
	resolving bool
	value     any
}

type global struct {
	v *shader.Var
	r *Resource
}

type function struct {
	fn                            *shader.Func
	stage                         Stage
	group                         [3]int
	inputs                        []attributes
	output                        attributes
	handles                       map[int]*global
	body                          int
	variants                      []variant
	globals                       []*global
	pairs                         []*TexturePair
	calls                         []*function
	discard, barrier, derivatives bool
}

func (p *parser) current() token   { return p.tokens[p.pos] }
func (p *parser) at(s string) bool { return p.current().text == s }
func (p *parser) take() string {
	t := p.current()
	if t.text == "" {
		p.fail("unexpected end of shader")
	}
	p.pos++
	return t.text
}
func (p *parser) accept(s string) bool {
	if p.at(s) {
		p.pos++
		return true
	}
	return false
}
func (p *parser) expect(s string) {
	if !p.accept(s) {
		p.fail("expected %q, found %q", s, p.current().text)
	}
}
func (p *parser) id() string {
	if !ident(p.current().text) {
		p.fail("expected identifier")
	}
	return p.take()
}
func (p *parser) fail(format string, args ...any) {
	panic(diagnostic(p.m.source, p.current(), fmt.Sprintf(format, args...)))
}
func (p *parser) nest() func() {
	p.depth++
	if p.depth > 128 {
		p.fail("shader nesting exceeds limit")
	}
	return func() { p.depth-- }
}
func (p *parser) spend(n int) {
	p.cost += n
	if p.cost > 1<<18 {
		p.fail("shader is too complex")
	}
}

// Declarations in WGSL may appear in any order. First index their token
// ranges. Resolution checks dependencies before their users and detects cycles.
func (p *parser) module() {
	var list []*declaration
	for !p.at("") {
		if p.accept(";") {
			continue
		}
		at := p.pos
		for p.accept("@") {
			p.id()
			if p.at("(") {
				p.skip("(", ")")
			}
		}
		kind := p.take()
		switch kind {
		case "requires":
			for {
				feature := p.id()
				if !slices.Contains(LanguageFeatures(), feature) {
					p.fail("unsupported WGSL language feature %q", feature)
				}
				if !p.accept(",") || p.at(";") {
					break
				}
			}
			p.expect(";")
			continue
		case "enable":
			if len(list) != 0 {
				p.fail("enable must precede module declarations")
			}
			for {
				feature := p.id()
				switch {
				case feature == "primitive_index" && slices.Contains(p.m.features, "primitive-index"):
					p.primitiveIndex = true
				case feature == "f16" && slices.Contains(p.m.features, "shader-f16"):
					p.f16 = true
				default:
					p.fail("unsupported WGSL extension %q", feature)
				}
				if !p.accept(",") || p.at(";") {
					break
				}
			}
			p.expect(";")
			continue
		case "diagnostic":
			for !p.accept(";") {
				p.take()
			}
			continue
		case "const_assert":
			list = append(list, &declaration{at: at})
			for !p.accept(";") {
				p.take()
			}
			continue
		case "var":
			if p.at("<") {
				p.skip("<", ">")
			}
		case "const", "override", "alias", "struct", "fn":
		default:
			p.pos--
			p.fail("expected a module declaration")
		}
		name := p.id()
		if p.decls[name] != nil {
			p.fail("duplicate declaration of %q", name)
		}
		d := &declaration{at: at, name: name}
		p.decls[name] = d
		list = append(list, d)
		if kind == "fn" || kind == "struct" {
			for !p.at("{") {
				p.take()
			}
			p.skip("{", "}")
		} else {
			for !p.accept(";") {
				p.take()
			}
		}
	}
	for _, d := range list {
		if f, ok := p.resolve(d).(*function); ok && f.stage != 0 {
			p.pos = d.at
			e := p.entry(f)
			e.missing = d.missing
			p.m.entries = append(p.m.entries, e)
		}
	}
}

func (p *parser) skip(left, right string) {
	p.expect(left)
	for depth := 1; depth > 0; {
		switch p.take() {
		case left:
			depth++
		case right:
			depth--
		}
	}
}

func (p *parser) resolve(d *declaration) any {
	if d.value != nil {
		return d.value
	}
	defer p.nest()()
	if d.resolving {
		p.fail("cyclic reference to %q", d.name)
	}
	d.resolving = true
	parent := p.decl
	p.decl = d
	pos, scopes, fn, loops, switches := p.pos, p.scopes, p.fn, p.loops, p.switches
	// Restore the caller's scopes even when a forward reference reports
	// a diagnostic. Its deferred block exits still need to pop them.
	defer func() {
		p.pos, p.scopes, p.fn, p.loops, p.switches = pos, scopes, fn, loops, switches
		p.decl = parent
		d.resolving = false
	}()
	p.pos, p.scopes, p.fn, p.loops, p.switches = d.at, nil, nil, 0, 0
	a := p.attributes()
	switch p.take() {
	case "struct":
		d.value = p.structure(p.id())
	case "alias":
		p.id()
		p.expect("=")
		d.value = p.typ()
		p.expect(";")
	case "fn":
		d.value = p.function(p.id(), a)
	case "var":
		d.value = p.global(a)
	case "const", "override":
		override := p.tokens[p.pos-1].text == "override"
		name := p.id()
		var t *shader.Type
		if p.accept(":") {
			t = p.typ()
		}
		var x shader.Expr
		if p.accept("=") {
			x = p.expr()
			if t == nil {
				t = x.Type()
				if override {
					x = p.coerce(x, t)
				}
			} else {
				x = p.coerce(x, t)
			}
			if _, ok := x.(*shader.Lit); !ok {
				p.fail("expected constant expression")
			}
		}
		if override {
			if t == nil || !t.Scalar() {
				p.fail("override requires a scalar type")
			}
			key := name
			if a.has("id") {
				key = strconv.Itoa(p.attrInt(a, "id"))
			}
			if _, exists := p.m.overrides[key]; exists {
				p.fail("duplicate override id %q", key)
			}
			v, ok := p.constants[key]
			p.m.overrides[key] = true
			if !ok && x == nil {
				d.missing = key
				v = 1 // placeholder while validating the module
			}
			if ok || x == nil {
				if math.IsNaN(v) || math.IsInf(v, 0) {
					p.fail("invalid override value")
				}
				switch t.Basic {
				case shader.Float:
					x = cast(f32(float32(v)), t)
				case shader.Bool:
					x = boolean(v != 0)
				case shader.Int, shader.Uint:
					if v != math.Trunc(v) || t.Basic == shader.Int && (v < math.MinInt32 || v > math.MaxInt32) || t.Basic == shader.Uint && (v < 0 || v > math.MaxUint32) {
						p.fail("override value out of range")
					}
					x = literal(t, uint32(int64(v)))
				}
			}
		}
		if x == nil {
			p.fail("missing initializer for %q", name)
		}
		d.value = x
		p.expect(";")
	case "const_assert":
		p.assert()
		d.value = true
	}
	return d.value
}
func (p *parser) lookup(name string) any {
	for i := len(p.scopes) - 1; i >= 0; i-- {
		if v := p.scopes[i][name]; v != nil {
			return v
		}
	}
	if d := p.decls[name]; d != nil {
		x := p.resolve(d)
		// Only overrides reachable from the selected entry point need
		// values. This also accounts for helper functions and attributes.
		if p.decl != nil && p.decl.missing == "" {
			p.decl.missing = d.missing
		}
		return x
	}
	return nil
}
func (p *parser) push() { p.scopes = append(p.scopes, map[string]any{}) }
func (p *parser) pop()  { p.scopes = p.scopes[:len(p.scopes)-1] }
func (p *parser) declare(name string, x any) {
	sc := p.scopes[len(p.scopes)-1]
	if sc[name] != nil {
		p.fail("duplicate declaration %q", name)
	}
	sc[name] = x
}

// Attributes that carry enumerants keep the name. Numeric arguments are
// constant expressions, including overrides in workgroup_size.
type attributes map[string][]string

func (a attributes) has(k string) bool { _, ok := a[k]; return ok }
func (a attributes) first(k string) string {
	if len(a[k]) != 0 {
		return a[k][0]
	}
	return ""
}
func (p *parser) attributes() attributes {
	var a attributes
	for p.accept("@") {
		if a == nil {
			a = attributes{}
		}
		k := p.id()
		if a.has(k) {
			p.fail("duplicate attribute @%s", k)
		}
		var vals []string
		switch k {
		case "vertex", "fragment", "compute", "invariant", "must_use":
		case "workgroup_size", "align", "size", "id", "location", "binding", "group", "blend_src":
			p.expect("(")
			for {
				n := p.constInt(p.expr())
				vals = append(vals, strconv.Itoa(n))
				if !p.accept(",") || p.at(")") {
					break
				}
			}
			p.expect(")")
			if len(vals) > 1 && k != "workgroup_size" || len(vals) > 3 {
				p.fail("invalid @%s arguments", k)
			}
		case "builtin", "interpolate", "diagnostic":
			p.expect("(")
			for !p.at(")") {
				vals = append(vals, p.id())
				if !p.accept(",") {
					break
				}
			}
			p.expect(")")
		default:
			p.fail("unknown attribute @%s", k)
		}
		a[k] = vals
	}
	return a
}
func (p *parser) attrInt(a attributes, k string) int {
	n, err := strconv.Atoi(a.first(k))
	if err != nil || n < 0 {
		p.fail("expected a non-negative @%s value", k)
	}
	return n
}

func (p *parser) global(a attributes) *global {
	space, access := "", ""
	if p.accept("<") {
		space = p.id()
		if p.accept(",") {
			access = p.id()
		}
		p.expect(">")
	}
	name := p.id()
	v := &shader.Var{Name: name, Storage: shader.Global, Used: true}
	g := &global{v: v}
	if space == "private" {
		if p.accept(":") {
			v.Type = p.typ()
		}
		if p.accept("=") {
			init := p.expr()
			if v.Type == nil {
				v.Type = init.Type()
			}
			v.Init = p.coerce(init, v.Type)
			if !isLiteral(v.Init) {
				p.fail("private initializer must be constant")
			}
		} else if v.Type == nil {
			p.fail("initializer required")
		}
		p.localSize(v.Type)
		p.expect(";")
		return g
	}
	p.expect(":")
	r := &Resource{}
	if space == "" {
		kind := p.id()
		p.handle(v, r, kind)
		v.ReadOnly = true
	} else {
		t := p.typ()
		v.Type = t
		l := p.layout(t)
		switch space {
		case "storage", "uniform", "workgroup":
			if space != "storage" && l.runtime {
				p.fail("runtime arrays require storage")
			}
			r.Kind = space
			if space == "storage" && access != "read_write" {
				if access != "" && access != "read" {
					p.fail("invalid storage access mode")
				}
				r.Kind = "read-only-storage"
			}
			v.ReadOnly = space == "uniform" || r.Kind == "read-only-storage"
			if l.hasBool && space != "workgroup" {
				p.fail("buffer types cannot contain bool")
			}
			if l.atomic && v.ReadOnly {
				p.fail("atomic values require writable storage or workgroup memory")
			}
			v.Block = &shader.Block{Name: name, Type: t, Var: v, Size: l.size, Layout: "wgsl", Used: true, Writable: !v.ReadOnly, Shared: space == "workgroup"}
			r.Block = v.Block
			p.buffers[v.Block] = r
			if l.runtime {
				r.Start, r.Stride = l.start, l.stride
				r.Count = &shader.Var{Name: "count_" + name, Type: uintType, Storage: shader.Uniform, Used: true}
			}
			if l.opaque {
				v.Block.ViewBytes = u32(uint32(l.size))
				if l.runtime {
					v.Block.ViewBytes = &shader.Ref{Var: r.Count}
				}
			}
		default:
			p.fail("unsupported address space %q", space)
		}
	}
	if space != "workgroup" {
		r.Group, r.Binding = p.attrInt(a, "group"), p.attrInt(a, "binding")
		if r.Count != nil {
			// A vertex and fragment shader can use different element
			// layouts for the same binding. Each needs its own bound.
			r.Count.Name = fmt.Sprintf("count_%s_%d_%d", r.Slot.id(), r.Start, r.Stride)
		}
		if r.Group >= 4 || r.Binding >= 1000 {
			p.fail("binding exceeds device limits")
		}
	}
	g.r = r
	p.expect(";")
	return g
}

func (p *parser) handle(v *shader.Var, r *Resource, k string) {
	if k == "sampler" || k == "sampler_comparison" {
		r.Kind = "sampler"
		if k == "sampler_comparison" {
			r.Kind = "comparison"
		}
		v.Type = shader.NamedType("sampler2D")
		return
	}
	r.Kind = "texture"
	prefix := "texture_"
	scalar := "f32"
	switch {
	case k == "texture_multisampled_2d":
		prefix = "texture_multisampled_"
		r.Multisampled = true
		p.expect("<")
		scalar = p.id()
		p.expect(">")
	case k == "texture_depth_multisampled_2d":
		prefix = "texture_depth_multisampled_"
		r.Multisampled = true
		r.SampleType = "depth"
	case strings.HasPrefix(k, "texture_depth_"):
		prefix = "texture_depth_"
		r.SampleType = "depth"
	case strings.HasPrefix(k, "texture_storage_"):
		prefix = "texture_storage_"
		r.Kind = "storageTexture"
		p.expect("<")
		r.Format = p.id()
		p.expect(",")
		r.Access = p.id()
		p.expect(">")
		if strings.HasSuffix(r.Format, "uint") {
			scalar = "u32"
		} else if strings.HasSuffix(r.Format, "sint") {
			scalar = "i32"
		}
		switch r.Access {
		case "read", "read_write", "write":
		default:
			p.fail("invalid storage texture access")
		}
	case strings.HasPrefix(k, prefix):
		p.expect("<")
		scalar = p.id()
		p.expect(">")
	default:
		p.fail("resource type expected")
	}
	dim := strings.TrimPrefix(k, prefix)
	suffix := map[string]string{"1d": "2D", "2d": "2D", "3d": "3D", "2d_array": "2DArray", "cube": "Cube", "cube_array": "CubeArray"}[dim]
	if suffix == "" || r.Kind == "storageTexture" && strings.HasPrefix(dim, "cube") || r.SampleType == "depth" && (dim == "3d" || dim == "1d") {
		p.fail("unsupported texture dimension %q", dim)
	}
	r.Dimension = strings.ReplaceAll(dim, "_", "-")
	kind := map[string]string{"f32": "float", "i32": "sint", "u32": "uint"}[scalar]
	if kind == "" {
		p.fail("invalid texture component type")
	}
	if r.SampleType == "" {
		r.SampleType = kind
	}
	v.Type = shader.NamedType(map[string]string{"i32": "i", "u32": "u"}[scalar] + "sampler" + suffix)
	if r.Multisampled {
		if r.SampleType == "float" {
			r.SampleType = "unfilterable-float"
		}
		ms := *v.Type
		ms.Multisampled = true
		v.Type = &ms
	}
}
