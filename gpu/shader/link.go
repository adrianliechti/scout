package shader

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Program is a linked pair of shaders. Shaders can be part of several
// programs, so what differs between those is here.
type Program struct {
	Vertex, Fragment *Shader
	Compute          *Shader
	Attribs          []Active
	Uniforms         []Active
	Blocks           []ActiveBlock
	Samplers         []SamplerSlot
	Feedback         []FeedbackVar

	// Words is how many words the uniforms outside blocks take: each
	// scalar one (a sampler's is its texture unit), a variable's in the
	// order of Type.Size.
	Words int
	// DepthRange is the first of the three words of gl_DepthRange, or -1.
	DepthRange int
	// Varyings are the scalars the vertex shader hands on: first the
	// Interpolated ones the fragment shader reads, then those only
	// transform feedback does.
	Varyings     []VaryingScalar
	Interpolated int

	slots  map[*Var]int
	blocks map[*Block]int
}

// Active is an attribute or uniform a program uses.
type Active struct {
	Name string // with [0] for an array
	Type *Type  // of one element
	Size int
	// Location is an attribute's.
	Location int
	// Word is a uniform's first word; in a block it is -1, and the offset
	// and strides are in bytes.
	Word                              int
	Block                             int // -1: in none
	Offset, ArrayStride, MatrixStride int
	RowMajor                          bool
	Array                             bool
}

type ActiveBlock struct {
	Writable, Atomic bool
	Name             string
	Size             int
	Uniforms         []int
	Vertex, Fragment bool
}

// SamplerSlot is a sampler the program has: the word that holds its
// texture unit.
type SamplerSlot struct {
	Word             int
	Type             *Type
	Vertex, Fragment bool
}

type VaryingScalar struct {
	Flat           bool
	Centroid       bool
	Linear, Sample bool
	Kind           Basic
}

// FeedbackVar is what transform feedback captures: scalars of the varyings
// or, of gl_Position and gl_PointSize, Special.
type FeedbackVar struct {
	Name    string
	Special string
	Base    int
	Type    *Type
	Size    int
}

// Slot is where a program has a variable: a uniform's first word, a
// varying's first scalar, an attribute's location. -1: nowhere, as nothing
// reads it.
func (p *Program) Slot(v *Var) int {
	if s, ok := p.slots[v]; ok {
		return s
	}
	return -1
}

// BlockIndex is the number of a uniform block (of an array of them, the
// first's).
func (p *Program) BlockIndex(b *Block) int { return p.blocks[b] }

// SamplerAt returns the slot of the sampler whose unit is in a word.
func (p *Program) SamplerAt(word int) int {
	for i, s := range p.Samplers {
		if s.Word == word {
			return i
		}
	}
	return -1
}

// LinkOptions are what the page set for linking.
type LinkOptions struct {
	Limits   Limits
	Attribs  map[string]int // bindAttribLocation's
	Feedback []string       // transformFeedbackVaryings'
	Separate bool           // with a buffer for each
	WebGL2   bool
}

func linkErr(format string, args ...any) error { return fmt.Errorf(format, args...) }

// Link links two shaders; its errors are for the program's info log.
func Link(vs, fs *Shader, opt LinkOptions) (*Program, error) {
	if vs.Version != fs.Version {
		return nil, linkErr("Versions of linked shaders have to match.")
	}
	p := &Program{Vertex: vs, Fragment: fs, DepthRange: -1, slots: map[*Var]int{}, blocks: map[*Block]int{}}
	if err := p.linkVaryings(opt); err != nil {
		return nil, err
	}
	if err := p.linkUniforms(opt); err != nil {
		return nil, err
	}
	if err := p.linkBlocks(opt); err != nil {
		return nil, err
	}
	if err := p.linkAttribs(opt); err != nil {
		return nil, err
	}
	return p, nil
}

func findGlobal(s *Shader, name string, st Storage) *Var {
	for _, v := range s.Globals {
		if v.Name == name && v.Storage == st {
			return v
		}
	}
	return nil
}

// alike reports whether two shaders' types agree (each has its own
// structures).
func alike(a, b *Type) bool {
	switch {
	case a.Basic != b.Basic:
		return false
	case a.Basic == Array:
		return a.Len == b.Len && alike(a.Elem, b.Elem)
	case a.Basic == StructOf:
		if a.Struct.Name != b.Struct.Name || len(a.Struct.Fields) != len(b.Struct.Fields) {
			return false
		}
		for i, f := range a.Struct.Fields {
			g := b.Struct.Fields[i]
			if f.Name != g.Name || !alike(f.Type, g.Type) || f.RowMajor != g.RowMajor {
				return false
			}
		}
		return true
	}
	return a == b
}

// precisionMismatch returns the name of a field two structures of the same
// form have in different precisions, or "".
func precisionMismatch(name string, a, b *Type) string {
	if a.Basic == Array {
		a, b = a.Elem, b.Elem
	}
	if a.Basic != StructOf {
		return ""
	}
	for i, f := range a.Struct.Fields {
		g := b.Struct.Fields[i]
		if f.Prec != g.Prec {
			return name + "." + f.Name
		}
		if m := precisionMismatch(name+"."+f.Name, f.Type, g.Type); m != "" {
			return m
		}
	}
	return ""
}

func (p *Program) linkVaryings(opt LinkOptions) error {
	add := func(v *Var) int {
		at := len(p.Varyings)
		for _, k := range v.Type.Kinds(nil) {
			p.Varyings = append(p.Varyings, VaryingScalar{Flat: v.Flat || k != Float, Centroid: v.Centroid, Linear: v.Linear, Sample: v.Sample, Kind: k})
		}
		return at
	}
	var types []*Type
	for _, in := range p.Fragment.Globals {
		if in.Storage != Input || !in.Used {
			continue
		}
		out := findGlobal(p.Vertex, in.Name, Output)
		if out == nil {
			return linkErr("Input '%s' of the FRAGMENT shader is not declared in the VERTEX shader: FRAGMENT varying %s does not match any VERTEX varying", in.Name, in.Name)
		}
		if !alike(in.Type, out.Type) {
			return linkErr("Types of VERTEX varying '%s' differ between VERTEX and FRAGMENT shaders.", in.Name)
		}
		if in.Flat != out.Flat || in.Linear != out.Linear || in.Sample != out.Sample || p.Vertex.WGSL && in.Centroid != out.Centroid {
			return linkErr("Interpolation types of varying '%s' differ between VERTEX and FRAGMENT shaders.", in.Name)
		}
		if p.Vertex.Version < 300 && in.Invariant != out.Invariant {
			return linkErr("Invariances of varying '%s' differ between VERTEX and FRAGMENT shaders.\nFRAGMENT varying %s does not match any VERTEX varying", in.Name, in.Name)
		}
		at := add(in)
		p.slots[in], p.slots[out] = at, at
		types = append(types, in.Type)
	}
	p.Interpolated = len(p.Varyings)
	if l := opt.Limits.VaryingVectors; l > 0 && !packs(types, l) {
		return linkErr("Varyings over maximum register limit")
	}
	if p.Vertex.Version < 300 {
		for _, x := range [][2]string{{"gl_FragCoord", "gl_Position"}, {"gl_PointCoord", "gl_PointSize"}} {
			in, out := p.Fragment.Special(x[0]), p.Vertex.Special(x[1])
			if in != nil && in.Invariant && (out == nil || !out.Invariant) {
				return linkErr("%s can only be declared invariant if and only if %s is declared invariant.", x[0], x[1])
			}
		}
	}
	seen, total := map[string]bool{}, 0
	for _, name := range opt.Feedback {
		if seen[name] {
			return linkErr("Two transform feedback varyings specify the same output variable (%s).", name)
		}
		seen[name] = true
		f := FeedbackVar{Name: name, Size: 1}
		if name == "gl_Position" || name == "gl_PointSize" {
			f.Special, f.Type = name, vectors2(name)
			p.Feedback = append(p.Feedback, f)
			total += f.Type.size
			continue
		}
		base, index := name, -1
		if i := strings.IndexByte(name, '['); i > 0 && strings.HasSuffix(name, "]") {
			n, err := strconv.Atoi(name[i+1 : len(name)-1])
			if err != nil {
				return linkErr("Transform feedback varying %s does not exist in the vertex shader.", name)
			}
			base, index = name[:i], n
		}
		v := findGlobal(p.Vertex, base, Output)
		if v == nil || index >= 0 && (v.Type.Basic != Array || index >= v.Type.Len) {
			return linkErr("Transform feedback varying %s does not exist in the vertex shader.", name)
		}
		if v.Type.Basic == StructOf {
			return linkErr("Struct cannot be captured directly (%s).", name)
		}
		if _, ok := p.slots[v]; !ok {
			p.slots[v] = add(v)
		}
		f.Base, f.Type = p.slots[v], v.Type
		if v.Type.Basic == Array {
			f.Type, f.Size = v.Type.Elem, v.Type.Len
			if index >= 0 {
				f.Base, f.Size = f.Base+index*f.Type.size, 1
			}
		}
		if n := f.Size * f.Type.size; opt.Separate && n > 4 {
			return linkErr("Transform feedback varying %s components (%d) exceed the maximum separate components (4).", name, n)
		} else if total += n; !opt.Separate && total > 64 {
			return linkErr("Transform feedback varying total components (%d) exceed the maximum interleaved components (64).", total)
		}
		p.Feedback = append(p.Feedback, f)
	}
	if opt.Separate && len(p.Feedback) > 4 {
		return linkErr("Transform feedback varyings exceed the maximum number of separate attributes (4).")
	}
	return nil
}

func vectors2(name string) *Type {
	if name == "gl_Position" {
		return vectors[Float][4]
	}
	return floatType
}

// uniformOrder returns a shader's uniforms as Chrome lists them: those of
// less than high precision by their type, then structures, then the others
// as they were declared.
func uniformOrder(s *Shader) (out []*Var) {
	key := func(v *Var) int {
		t, k := v.Type, 0
		if t.Basic == Array {
			t, k = t.Elem, 1
		}
		switch {
		case t.Basic == StructOf:
			return 1 << 20
		case v.Prec == Highp:
			return 1 << 21
		}
		return int(t.Basic)<<16 | t.Cols<<8 | t.Rows<<4 | k
	}
	for _, v := range s.Globals {
		if v.Storage == Uniform {
			out = append(out, v)
		}
	}
	slices.SortStableFunc(out, func(a, b *Var) int { return key(a) - key(b) })
	return out
}

func (p *Program) linkUniforms(opt LinkOptions) error {
	type found struct {
		v        *Var
		vert, fr bool
	}
	var all []*found
	by := map[string]*found{}
	for i, s := range []*Shader{p.Vertex, p.Fragment} {
		for _, v := range uniformOrder(s) {
			if i == 1 { // those both declare must agree, used or not
				if o := findGlobal(p.Vertex, v.Name, Uniform); o != nil {
					if !alike(o.Type, v.Type) {
						return linkErr("Types of uniform '%s' differ between VERTEX and FRAGMENT shaders.", v.Name)
					}
					if o.Prec != v.Prec && v.Type.Basic != StructOf && (o.Used && v.Used || s.Version >= 300) {
						return linkErr("Precisions of uniform '%s' differ between VERTEX and FRAGMENT shaders.", v.Name)
					}
					if m := precisionMismatch(v.Name, o.Type, v.Type); m != "" && (o.Used && v.Used || s.Version >= 300) {
						return linkErr("Precisions of uniform '%s' member '%s' differ between VERTEX and FRAGMENT shaders.", v.Name, m)
					}
				}
			}
			used := v.Used
			if i == 0 && !used { // it has its place here if only the other uses it
				o := findGlobal(p.Fragment, v.Name, Uniform)
				used = o != nil && o.Used
			}
			if !used {
				continue
			}
			f := by[v.Name]
			if f == nil {
				f = &found{v: v}
				by[v.Name] = f
				all = append(all, f)
				p.slots[v] = p.Words
				p.Words += v.Type.size
			}
			p.slots[v] = p.slots[f.v]
			f.vert, f.fr = f.vert || i == 0 && v.Used, f.fr || i == 1 && v.Used
		}
	}
	for _, s := range []*Shader{p.Vertex, p.Fragment} {
		if v := s.Special("gl_DepthRange"); v != nil {
			if p.DepthRange < 0 {
				p.DepthRange = p.Words
				p.Words += 3
			}
			p.slots[v] = p.DepthRange
		}
	}
	var samplers []Active
	nv, nf := 0, 0
	for _, f := range all {
		var walk func(name string, t *Type, word int)
		walk = func(name string, t *Type, word int) {
			size, array := 1, t.Basic == Array
			e := t
			if array {
				size, e = t.Len, t.Elem
			}
			if e.Basic == StructOf {
				for i := range size {
					n, w := name, word+i*e.size
					if array {
						n += "[" + strconv.Itoa(i) + "]"
					}
					for _, fd := range e.Struct.Fields {
						walk(n+"."+fd.Name, fd.Type, w)
						w += fd.Type.size
					}
				}
				return
			}
			if array {
				name += "[0]"
			}
			a := Active{Name: name, Type: e, Size: size, Word: word, Block: -1, Array: array, Location: -1}
			if e.Basic == Sampler {
				samplers = append(samplers, a)
				for i := range size {
					p.Samplers = append(p.Samplers, SamplerSlot{word + i, e, f.vert, f.fr})
				}
				if f.vert {
					nv += size
				}
				if f.fr {
					nf += size
				}
				return
			}
			p.Uniforms = append(p.Uniforms, a)
		}
		walk(f.v.Name, f.v.Type, p.slots[f.v])
	}
	p.Uniforms = append(p.Uniforms, samplers...)
	l := opt.Limits
	if l.VertexTextures > 0 && nv > l.VertexTextures {
		return linkErr("VERTEX shader sampler count exceeds the maximum (%d)", l.VertexTextures)
	}
	if l.FragmentTextures > 0 && nf > l.FragmentTextures {
		return linkErr("FRAGMENT shader texture image units count exceeds MAX_TEXTURE_IMAGE_UNITS(%d)", l.FragmentTextures)
	}
	return nil
}

func (p *Program) linkBlocks(opt LinkOptions) error {
	by := map[string]*Block{}
	count := [2]int{}
	for i, s := range []*Shader{p.Vertex, p.Fragment} {
		for _, b := range s.Blocks {
			if b.Layout == "wgsl" {
				// The WGSL front end has already laid out each buffer.
				// Each stage has its own binding, even if their types differ.
				p.addBuffer(b, i == 0, i == 1)
				continue
			}
			o := by[b.Name]
			if o != nil {
				switch {
				case (o.Instance == "") != (b.Instance == ""):
					return linkErr("Instance name qualifiers of uniform block '%s' differ between VERTEX and FRAGMENT shaders.", b.Name)
				case !alike(o.Type, b.Type) || o.Len != b.Len:
					return linkErr("Fields of uniform block '%s' differ between VERTEX and FRAGMENT shaders.", b.Name)
				}
				if m := precisionMismatch(b.Name, o.Type, b.Type); m != "" {
					return linkErr("Precisions of uniform block '%s' member '%s' differ between VERTEX and FRAGMENT shaders.", b.Name, m)
				}
			}
			if o == nil {
				by[b.Name] = b
			}
			if !b.Used && b.Layout == "packed" {
				continue
			}
			count[i] += max(b.Len, 1)
			if o != nil {
				if at, ok := p.blocks[o]; ok {
					p.blocks[b] = at
					for k := range max(b.Len, 1) {
						p.Blocks[at+k].Fragment = true
					}
					continue
				}
			}
			p.blocks[b] = len(p.Blocks)
			if o != nil {
				p.blocks[o] = len(p.Blocks)
			}
			first := len(p.Uniforms)
			prefix := ""
			if b.Instance != "" {
				prefix = b.Name + "."
			}
			for _, f := range b.Type.Struct.Fields {
				p.blockUniforms(prefix+f.Name, f.Type, len(p.Blocks), f.Offset, f.RowMajor)
			}
			var idx []int
			for u := first; u < len(p.Uniforms); u++ {
				idx = append(idx, u)
			}
			for k := range max(b.Len, 1) {
				name := b.Name
				if b.Len > 0 {
					name += "[" + strconv.Itoa(k) + "]"
				}
				p.Blocks = append(p.Blocks, ActiveBlock{Name: name, Size: b.Size, Uniforms: idx, Vertex: i == 0, Fragment: i == 1})
			}
		}
	}
	for _, b := range by {
		for _, m := range b.members {
			for _, s := range []*Shader{p.Vertex, p.Fragment} {
				if v := findGlobal(s, m.Name, Uniform); v != nil {
					return linkErr("Name conflicts between a uniform and a uniform block field: %s", m.Name)
				}
			}
		}
	}
	l := opt.Limits
	if l.VertexBlocks > 0 && (count[0] > l.VertexBlocks || count[1] > l.FragmentBlocks || len(p.Blocks) > l.CombinedBlocks) {
		return linkErr("Too many uniform blocks")
	}
	return nil
}

func (p *Program) blockUniforms(name string, t *Type, block, at int, row bool) {
	size, array := 1, t.Basic == Array
	e, stride := t, 0
	if array {
		size, e, stride = t.Len, t.Elem, Stride140(t, row)
	}
	if e.Basic == StructOf {
		for i := range size {
			n := name
			if array {
				n += "[" + strconv.Itoa(i) + "]"
			}
			for k, f := range e.Struct.Fields {
				p.blockUniforms(n+"."+f.Name, f.Type, block, at+i*stride+FieldOffset140(e.Struct, k, row), row)
			}
		}
		return
	}
	if array {
		name += "[0]"
	}
	a := Active{Name: name, Type: e, Size: size, Word: -1, Block: block, Offset: at, ArrayStride: stride, Array: array, Location: -1}
	if e.Matrix() {
		a.MatrixStride, a.RowMajor = 16, row
	}
	p.Uniforms = append(p.Uniforms, a)
}

func (p *Program) linkAttribs(opt LinkOptions) error {
	limit := opt.Limits.VertexAttribs
	taken := make([]string, limit)
	place := func(v *Var, at int) error {
		for i := range v.Type.Cols {
			if at+i >= limit {
				return linkErr("Attribute (%s) at location %d is too big to fit", v.Name, at)
			}
			if o := taken[at+i]; o != "" {
				return linkErr("Attribute '%s' aliases attribute '%s' at location %d", v.Name, o, at+i)
			}
			taken[at+i] = v.Name
		}
		p.slots[v] = at
		return nil
	}
	var rest, used []*Var
	for _, v := range p.Vertex.Globals {
		if v.Storage != Input || !v.Used && p.Vertex.Version < 300 {
			continue
		}
		if v.Used {
			used = append(used, v)
		}
		at, bound := opt.Attribs[v.Name]
		if v.Location >= 0 {
			at, bound = v.Location, true
		}
		if !bound {
			if v.Used {
				rest = append(rest, v)
			}
			continue
		}
		if err := place(v, at); err != nil {
			return err
		}
	}
	for _, v := range rest {
		at := 0
	search:
		for ; ; at++ {
			if at+v.Type.Cols > limit {
				return linkErr("Too many attributes (%s)", v.Name)
			}
			for i := range v.Type.Cols {
				if taken[at+i] != "" {
					continue search
				}
			}
			break
		}
		if err := place(v, at); err != nil {
			return err
		}
	}
	for _, v := range used {
		p.Attribs = append(p.Attribs, Active{Name: v.Name, Type: v.Type, Size: 1, Location: p.slots[v], Block: -1, Word: -1})
	}
	for _, n := range []string{"gl_VertexID", "gl_InstanceID"} {
		if v := p.Vertex.Special(n); v != nil {
			p.Attribs = append(p.Attribs, Active{Name: n, Type: v.Type, Size: 1, Location: -1, Block: -1, Word: -1})
		}
	}
	return nil
}
