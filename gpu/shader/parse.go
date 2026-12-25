package shader

import (
	"fmt"
	"math"
	"slices"
	"strings"
)

// Limits are what a context allows shaders.
type Limits struct {
	VertexAttribs, VertexUniformVectors, FragmentUniformVectors int
	VaryingVectors                                              int
	VertexTextures, FragmentTextures, CombinedTextures          int
	DrawBuffers                                                 int
	VertexBlocks, FragmentBlocks, CombinedBlocks, BlockSize     int
	MinOffset, MaxOffset                                        int
}

// Options are how to compile a shader.
type Options struct {
	Fragment bool
	WebGL2   bool // allows GLSL ES 3.00
	// Extensions are the names shaders can turn on, such as
	// GL_OES_standard_derivatives.
	Extensions map[string]bool
	Limits     Limits
}

type scope map[string]any // *Var, *Type (of a struct), []*Func

type parser struct {
	*Shader
	pp       *preprocessor
	opt      Options
	fragment bool
	version  int
	toks     []token
	pos      int
	scopes   []scope
	prec     map[*Type]Precision // the defaults of float, int and the samplers
	precs    []map[*Type]Precision
	fn       *Func
	allFuncs []*Func
	loops    int
	switches int
	depth    int
	exprs    int
	// GLSL ES 1.00 only has loops that count: the variables of those the
	// parser is in
	counters            []*Var
	fragColor, fragData bool
	inStruct            bool
}

type bail struct{ err *Error }

func (p *parser) peek() *token { return &p.toks[p.pos] }
func (p *parser) at(s string) bool {
	t := &p.toks[p.pos]
	return t.s == s && t.kind != tEOF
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
		p.syntax()
	}
}

func (p *parser) line() int { return p.toks[max(p.pos-1, 0)].line }

func (p *parser) syntax() {
	t := p.peek()
	near := t.s
	if t.kind == tEOF {
		near = ""
	}
	panic(bail{&Error{t.line, near, "syntax error"}})
}

func (p *parser) fail(near, format string, args ...any) {
	panic(bail{&Error{p.line(), near, fmt.Sprintf(format, args...)}})
}

// Compile compiles a shader's source.
func CompileGLSL(src string, opt Options) (s *Shader, err error) {
	longest := 256
	if opt.WebGL2 {
		longest = 1024
	}
	pp, err := preprocess(src, opt.Extensions, longest)
	if err != nil {
		return nil, err
	}
	if pp.version == 300 && !opt.WebGL2 {
		return nil, &Error{1, "300", "client/version number not supported"}
	}
	last := 1
	if n := len(pp.out); n > 0 {
		last = pp.out[n-1].line
	}
	p := &parser{pp: pp, opt: opt, fragment: opt.Fragment, version: pp.version,
		toks:   append(pp.out, token{kind: tEOF, line: last}),
		Shader: &Shader{Fragment: opt.Fragment, Version: pp.version, Exts: pp.on, special: map[string]*Var{}}}
	defer func() {
		if r := recover(); r != nil {
			b, ok := r.(bail)
			if !ok {
				panic(r)
			}
			s, err = nil, b.err
		}
	}()
	if p.pp.invariantAll && p.fragment && p.version >= 300 {
		return nil, &Error{2, "invariant", "#pragma STDGL invariant(all) can not be used in fragment shader"}
	}
	p.setup()
	for p.peek().kind != tEOF {
		p.external()
	}
	p.finish()
	return p.Shader, nil
}

func (p *parser) push() {
	p.scopes = append(p.scopes, scope{})
	p.precs = append(p.precs, nil)
}

func (p *parser) pop() {
	p.scopes = p.scopes[:len(p.scopes)-1]
	p.precs = p.precs[:len(p.precs)-1]
}

func (p *parser) lookup(name string) any {
	for i := len(p.scopes) - 1; i >= 0; i-- {
		if x, ok := p.scopes[i][name]; ok {
			return x
		}
	}
	return nil
}

func (p *parser) declare(name string, x any) {
	s := p.scopes[len(p.scopes)-1]
	if _, ok := s[name]; ok {
		p.fail(name, "redefinition")
	}
	s[name] = x
}

func (p *parser) checkName(name string) {
	if strings.HasPrefix(name, "gl_") {
		p.fail(name, "identifiers starting with \"gl_\" are reserved")
	}
	if strings.HasPrefix(name, "webgl_") || strings.HasPrefix(name, "_webgl_") {
		p.fail(name, "identifiers starting with \"webgl_\" and \"_webgl_\" are reserved")
	}
	if strings.Contains(name, "__") {
		p.fail(name, "identifiers containing two consecutive underscores (__) are reserved as possible future keywords")
	}
}

func (p *parser) setup() {
	p.push()
	p.precs[0] = map[*Type]Precision{typeNames["sampler2D"]: Lowp, typeNames["samplerCube"]: Lowp, typeNames["samplerExternalOES"]: Lowp}
	if p.fragment {
		p.precs[0][intType] = Mediump
	} else {
		p.precs[0][intType], p.precs[0][floatType] = Highp, Highp
	}
	add := func(name string, t *Type, readOnly bool) *Var {
		v := &Var{Name: name, Type: t, Storage: Special, Prec: Mediump, ReadOnly: readOnly, Location: -1}
		p.scopes[0][name], p.special[name] = v, v
		return v
	}
	l := p.opt.Limits
	num := func(name string, n int) {
		v := add(name, intType, true)
		v.Storage, v.Value = Constant, []uint32{uint32(n)}
	}
	num("gl_MaxVertexAttribs", l.VertexAttribs)
	num("gl_MaxVertexUniformVectors", l.VertexUniformVectors)
	num("gl_MaxFragmentUniformVectors", l.FragmentUniformVectors)
	num("gl_MaxVertexTextureImageUnits", l.VertexTextures)
	num("gl_MaxTextureImageUnits", l.FragmentTextures)
	num("gl_MaxCombinedTextureImageUnits", l.CombinedTextures)
	num("gl_MaxDrawBuffers", p.opt.Limits.DrawBuffers)
	if p.version >= 300 {
		num("gl_MaxVertexOutputVectors", l.VaryingVectors)
		num("gl_MaxFragmentInputVectors", l.VaryingVectors)
		num("gl_MinProgramTexelOffset", l.MinOffset)
		num("gl_MaxProgramTexelOffset", l.MaxOffset)
	} else {
		num("gl_MaxVaryingVectors", l.VaryingVectors)
	}
	rng := structType(&Struct{Name: "gl_DepthRangeParameters", Fields: []Field{
		{Name: "near", Type: floatType, Prec: Highp}, {Name: "far", Type: floatType, Prec: Highp}, {Name: "diff", Type: floatType, Prec: Highp}}})
	p.scopes[0]["gl_DepthRangeParameters"] = rng
	add("gl_DepthRange", rng, true)
	vec4, vec2 := vectors[Float][4], vectors[Float][2]
	if !p.fragment {
		at := add("gl_Position", vec4, false)
		at.Prec, at.Invariant = Highp, p.pp.invariantAll
		add("gl_PointSize", floatType, false).Invariant = p.pp.invariantAll
		if p.version >= 300 {
			add("gl_VertexID", intType, true).Prec = Highp
			add("gl_InstanceID", intType, true).Prec = Highp
		}
	} else {
		add("gl_FragCoord", vec4, true)
		add("gl_FrontFacing", boolType, true)
		add("gl_PointCoord", vec2, true)
		if p.version >= 300 {
			add("gl_FragDepth", floatType, false).Prec = Highp
		} else {
			add("gl_FragColor", vec4, false)
			add("gl_FragData", arrayOf(vec4, p.drawBuffers()), false)
			if p.opt.Extensions["GL_EXT_frag_depth"] {
				add("gl_FragDepthEXT", floatType, false)
			}
		}
	}
	p.push()
}

func (p *parser) drawBuffers() int {
	if p.version >= 300 || p.pp.on["GL_EXT_draw_buffers"] {
		return p.opt.Limits.DrawBuffers
	}
	return 1
}

var reserved = func() map[string]bool {
	m := map[string]bool{}
	for w := range strings.FieldsSeq(`asm class union enum typedef template this packed goto inline noinline volatile public static
		extern external interface long short double half fixed unsigned superp input output hvec2 hvec3 hvec4 dvec2 dvec3 dvec4
		fvec2 fvec3 fvec4 sampler3DRect filter sizeof cast namespace using sampler1D sampler1DShadow sampler2DRect sampler2DRectShadow`) {
		m[w] = true
	}
	return m
}()

// reserved1 are the names only GLSL ES 1.00 reserves: 3.00 has them as types.
var reserved1 = map[string]bool{"sampler3D": true, "sampler2DShadow": true}

var keywords = func() map[string]bool {
	m := map[string]bool{}
	for w := range strings.FieldsSeq(`attribute const uniform varying break continue do for while if else in out inout true false
		lowp mediump highp precision invariant discard return struct layout centroid flat smooth case default switch`) {
		m[w] = true
	}
	return m
}()

var es3Keywords = map[string]bool{"layout": true, "centroid": true, "smooth": true, "case": true}

// name reads an identifier that may be declared.
func (p *parser) name() string {
	t := p.peek()
	if t.kind != tIdent || keywords[t.s] && !(p.version < 300 && es3Keywords[t.s]) || p.typeName(t.s) != nil && typeNames[t.s] != nil || t.s == "samplerExternalOES" {
		p.syntax()
	}
	p.pos++
	if reserved[t.s] || p.version < 300 && reserved1[t.s] {
		p.fail(t.s, "Illegal use of reserved word")
	}
	return t.s
}

// typeName returns the basic type or structure of a name.
func (p *parser) typeName(s string) *Type {
	if t := typeNames[s]; t != nil {
		if s == "samplerExternalOES" {
			if !p.pp.on["GL_OES_EGL_image_external"] && !p.pp.on["GL_OES_EGL_image_external_essl3"] {
				return nil
			}
		} else if es3Types[s] && p.version < 300 {
			return nil
		}
		return t
	}
	t, _ := p.lookup(s).(*Type)
	return t
}

// ---------------------------------------------------------------------------
// Declarations

type qualifiers struct {
	storage             string // const, attribute, varying, uniform, in, out, inout
	centroid, invariant bool
	flat, smooth        bool
	prec                Precision
	location            int
	layout              string
	rowMajor            bool
	columnMajor         bool
	hasLayout           bool
	any                 bool
}

var precisions = map[string]Precision{"lowp": Lowp, "mediump": Mediump, "highp": Highp}

func (p *parser) qualifiers() (q qualifiers) {
	q.location = -1
	order := func(format string, args ...any) {
		p.pos++
		p.fail("qualifier sequence", format, args...)
	}
	stored := false
	for {
		t := p.peek()
		if t.kind != tIdent {
			return q
		}
		switch t.s {
		case "invariant":
			if q.invariant {
				order("The invariant qualifier specified multiple times.")
			} else if stored || q.flat || q.smooth || q.prec != NoPrecision {
				order("The invariant qualifier has to be first in the expression.")
			}
		case "flat", "smooth":
			switch {
			case p.version < 300:
			case stored:
				order("Storage qualifiers have to be after interpolation qualifiers.")
			case q.prec != NoPrecision:
				order("Precision qualifiers have to be after interpolation qualifiers.")
			}
		case "const", "attribute", "varying", "uniform", "in", "out", "inout":
			if q.prec != NoPrecision {
				order("Precision qualifiers have to be after storage qualifiers.")
			}
			stored = true
		case "centroid":
			if p.version >= 300 {
				if q.storage != "" {
					p.pos++
					p.fail("centroid", "invalid qualifier combination")
				}
				stored = true
			}
		case "lowp", "mediump", "highp":
			if q.prec != NoPrecision {
				order("The precision qualifier specified multiple times.")
			}
		}
		switch t.s {
		case "const", "attribute", "varying", "uniform", "in", "out", "inout":
			if p.version >= 300 && (t.s == "attribute" || t.s == "varying") {
				p.pos++
				p.fail(t.s, "Illegal use of reserved word")
			}
			if q.storage == "const" && t.s == "in" {
				break // const in: a parameter's
			}
			if q.storage != "" {
				p.syntax()
			}
			q.storage = t.s
		case "centroid", "flat", "smooth", "layout":
			if p.version < 300 {
				if t.s == "flat" || t.s != "layout" && t.s != "centroid" && t.s != "smooth" {
					p.syntax()
				}
				return q
			}
			switch t.s {
			case "centroid":
				q.centroid = true
			case "flat":
				q.flat = true
			case "smooth":
				q.smooth = true
			default:
				p.pos++
				p.layout(&q)
				q.any = true
				continue
			}
		case "invariant":
			q.invariant = true
		case "lowp", "mediump", "highp":
			q.prec = precisions[t.s]
		default:
			return q
		}
		q.any = true
		p.pos++
	}
}

func (p *parser) layout(q *qualifiers) {
	p.expect("(")
	q.hasLayout = true
	for {
		n := p.peek().s
		p.pos++
		switch n {
		case "shared", "packed":
			p.fail(n, "Only std140 layout is allowed in WebGL")
		case "std140":
			q.layout = n
		case "row_major":
			q.rowMajor, q.columnMajor = true, false
		case "column_major":
			q.rowMajor, q.columnMajor = false, true
		case "location":
			p.expect("=")
			t := p.peek()
			p.pos++
			v, ok := parseInt(t.s)
			if t.kind != tInt && t.kind != tUint || !ok || int32(v) < 0 {
				p.fail(t.s, "invalid layout qualifier: location must be a non-negative integer")
			}
			q.location = int(v)
		default:
			p.fail(n, "invalid layout qualifier")
		}
		if !p.accept(",") {
			break
		}
	}
	p.expect(")")
}

// precOf is the precision a declaration has: its own or the default.
func (p *parser) precOf(t *Type, prec Precision) Precision {
	for t.Basic == Array {
		t = t.Elem
	}
	if t.Basic == Bool || t.Basic == StructOf || t.Basic == Void {
		if prec != NoPrecision {
			p.fail(map[Basic]string{Bool: "bool", StructOf: "structure", Void: "void"}[t.Basic], "illegal type for precision qualifier")
		}
		return prec
	}
	if prec != NoPrecision {
		return prec
	}
	if t.Basic == Float {
		t = floatType
	} else if t.Basic != Sampler {
		t = intType
	}
	for i := len(p.precs) - 1; i >= 0; i-- {
		if d, ok := p.precs[i][t]; ok {
			return d
		}
	}
	if t.Basic == Sampler {
		p.fail(t.String(), "No precision specified")
	}
	p.fail("", "No precision specified for (%s)", t)
	return NoPrecision
}

// typeSpec reads a type, possibly a structure's definition, and in GLSL ES
// 3.00 its array size.
func (p *parser) typeSpec() *Type {
	t := p.peek()
	if t.kind != tIdent {
		p.syntax()
	}
	var ty *Type
	if t.s == "struct" {
		p.pos++
		ty = p.structDef()
	} else {
		if ty = p.typeName(t.s); ty == nil {
			if reserved[t.s] || p.version < 300 && reserved1[t.s] {
				p.pos++
				p.fail(t.s, "Illegal use of reserved word")
			}
			p.syntax()
		}
		p.pos++
	}
	if p.version >= 300 && p.at("[") {
		ty = p.arrayType(ty, true)
	}
	return ty
}

// arrayType reads "[n]"; empty brackets, where allowed, make a length of -1.
func (p *parser) arrayType(t *Type, empty bool) *Type {
	p.expect("[")
	if t.Basic == Array {
		p.fail("[", "cannot declare arrays of arrays")
	}
	if t.Basic == Void {
		p.fail("void", "cannot declare arrays of this type")
	}
	if empty && p.version >= 300 && p.accept("]") {
		return &Type{Basic: Array, Elem: t, Len: -1}
	}
	x := p.expression()
	p.expect("]")
	l, ok := x.(*Lit)
	if !ok {
		p.fail("", "constant expression required")
	}
	if !l.T.Scalar() || !l.T.integer() {
		p.fail("", "array size must be a constant integer expression")
	}
	n := int(int32(l.V[0]))
	if n < 0 {
		p.fail("", "array size must be non-negative")
	}
	if n == 0 {
		p.fail("", "array size must be greater than zero")
	}
	if n > 65536 || n*t.size > 1<<20 {
		p.fail("", "array size too large")
	}
	return arrayOf(t, n)
}

func (p *parser) structDef() *Type {
	s := &Struct{}
	if p.inStruct {
		p.fail("struct", "Embedded struct definitions are not allowed")
	}
	p.inStruct = true
	defer func() { p.inStruct = false }()
	if !p.at("{") {
		s.Name = p.name()
		p.checkName(s.Name)
	}
	p.expect("{")
	for !p.accept("}") {
		q := p.qualifiers()
		if q.storage != "" || q.invariant || q.flat || q.smooth || q.hasLayout {
			p.fail(q.storage, "invalid qualifier on struct member")
		}
		t := p.typeSpec()
		if t.Basic == Void {
			p.fail("void", "illegal use of type 'void'")
		}
		for {
			f := Field{Name: p.name(), Type: t}
			p.checkName(f.Name)
			if p.at("[") {
				f.Type = p.arrayType(t, false)
			}
			if f.Type.Basic == Array && f.Type.Len < 0 {
				p.fail(f.Name, "implicitly sized array")
			}
			f.Prec = p.precOf(t, q.prec)
			if s.field(f.Name) >= 0 {
				p.fail(f.Name, "duplicate field name in structure")
			}
			if t.Basic == StructOf && t.nesting() >= 4 {
				p.fail(f.Name, "Reference of struct type %s exceeds maximum allowed nesting level of 4", t.Struct.Name)
			}
			s.Fields = append(s.Fields, f)
			if !p.accept(",") {
				break
			}
		}
		p.expect(";")
	}
	if len(s.Fields) == 0 {
		p.syntax()
	}
	t := structType(s)
	if s.Name != "" {
		p.declare(s.Name, t)
	}
	return t
}

func (p *parser) precision() {
	prec, ok := precisions[p.peek().s]
	if !ok {
		p.syntax()
	}
	p.pos++
	t := p.typeName(p.peek().s)
	if t == nil {
		p.syntax()
	}
	p.pos++
	if t != floatType && t != intType && t.Basic != Sampler {
		p.fail(t.String(), "illegal type argument for default precision qualifier")
	}
	p.expect(";")
	m := &p.precs[len(p.precs)-1]
	if *m == nil {
		*m = map[*Type]Precision{}
	}
	(*m)[t] = prec
}

// external reads a declaration outside functions.
func (p *parser) external() {
	if p.accept("precision") {
		p.precision()
		return
	}
	q := p.qualifiers()
	// invariant gl_Position;
	if q.invariant && q.storage == "" && p.peek().kind == tIdent && p.typeName(p.peek().s) == nil {
		for {
			n := p.peek().s
			p.pos++
			v, _ := p.lookup(n).(*Var)
			if v == nil {
				p.fail(n, "undeclared identifier declared as invariant or precise")
			}
			p.invariant(v)
			if !p.accept(",") {
				break
			}
		}
		p.expect(";")
		return
	}
	if q.hasLayout && p.at(";") && q.storage == "uniform" { // the default layout
		p.pos++
		if q.layout != "" {
			p.defaults().layout = q.layout
		}
		if q.rowMajor || q.columnMajor {
			p.defaults().rowMajor = q.rowMajor
		}
		return
	}
	if p.version >= 300 && q.storage == "uniform" && p.peek().kind == tIdent && p.typeName(p.peek().s) == nil && p.toks[p.pos+1].s == "{" {
		p.block(q)
		return
	}
	t := p.typeSpec()
	if q.prec != NoPrecision {
		p.precOf(t, q.prec)
	}
	if p.accept(";") {
		return // a structure's definition
	}
	name := p.name()
	if p.at("(") {
		p.function(t, name, q)
		return
	}
	p.variables(t, name, q, true)
}

// invariant notes that a variable is invariant, if one of its kind can be.
func (p *parser) invariant(v *Var) {
	switch {
	case v.Storage == Special && (v.Name == "gl_Position" || v.Name == "gl_PointSize" || v.Name == "gl_FragCoord" || v.Name == "gl_PointCoord" ||
		p.version < 300 && (v.Name == "gl_FragColor" || v.Name == "gl_FragData")):
	case v.Storage == Output, v.Storage == Input && p.fragment && p.version < 300:
	default:
		p.fail("invariant", "Cannot be qualified as invariant.")
	}
	v.Invariant = true
}

type layoutDefaults struct {
	layout   string
	rowMajor bool
}

func (p *parser) defaults() *layoutDefaults {
	d, _ := p.scopes[0]["\x00layout"].(*layoutDefaults)
	if d == nil {
		d = &layoutDefaults{layout: "shared"}
		p.scopes[0]["\x00layout"] = d
	}
	return d
}

// variables reads the rest of a declaration after the first name.
func (p *parser) variables(t *Type, name string, q qualifiers, global bool) (out []Stmt) {
	for {
		p.checkName(name)
		v := &Var{Name: name, Type: t, Location: q.location, Line: p.line(), Prec: q.prec,
			Flat: q.flat, Centroid: q.centroid, Invariant: q.invariant}
		if p.at("[") {
			v.Type = p.arrayType(t, true)
		}
		if t.Basic == Void {
			p.fail(name, "illegal use of type 'void'")
		}
		v.Prec = p.precOf(v.Type, q.prec)
		p.qualify(v, q, global)
		if v.Invariant {
			p.invariant(v)
		}
		var init Expr
		if p.accept("=") {
			if v.Storage == Input || v.Storage == Output || v.Storage == Uniform {
				p.fail(name, "cannot initialize this type of qualifier")
			}
			init = p.assignment()
			it := init.Type()
			if v.Type.Basic == Array && v.Type.Len < 0 && it.Basic == Array && it.Elem.Same(v.Type.Elem) {
				v.Type = it
			}
			if !it.Same(v.Type) {
				p.fail("=", "cannot convert from '%s' to '%s'", it, v.Type)
			}
			if p.version < 300 && it.Basic == Array {
				p.fail("=", "cannot initialize arrays in this version")
			}
			l, constant := init.(*Lit)
			switch {
			case v.Storage == Constant:
				if !constant && !p.computed(init) {
					p.fail("=", "assigning non-constant to 'const %s%s'", v.Prec, v.Type.described())
				}
				if constant {
					v.Value = l.V
				}
			case global && !constant && p.version >= 300 && !p.computed(init):
				p.fail("=", "global variable initializers must be constant expressions")
			}
		} else {
			if v.Storage == Constant {
				p.fail(name, "variables with qualifier 'const' must be initialized")
			}
			if v.Type.Basic == Array && v.Type.Len < 0 {
				p.fail(name, "implicitly sized arrays need to be initialized")
			}
		}
		if v.Type.Has(Sampler) && v.Storage != Uniform {
			p.fail(name, "samplers must be uniform")
		}
		if global {
			p.declareGlobal(v)
			v.Init = init
		} else {
			p.declare(name, v)
			if v.Value == nil {
				if v.Storage == Constant {
					v.Storage = Local
				}
				out = append(out, &DeclStmt{v, init})
			}
		}
		if !p.accept(",") {
			break
		}
		name = p.name()
	}
	p.expect(";")
	return out
}

// computed reports whether an expression that wasn't folded is a constant
// one: functions the front end leaves to the driver, of constants.
func (p *parser) computed(e Expr) bool {
	switch x := e.(type) {
	case *Lit:
		return true
	case *Unary:
		return p.computed(x.X)
	case *Binary:
		return p.computed(x.X) && p.computed(x.Y)
	case *Index:
		return p.computed(x.X) && p.computed(x.I)
	case *Swizzle:
		return p.computed(x.X)
	case *Member:
		return p.computed(x.X)
	case *Cond:
		return p.computed(x.C) && p.computed(x.X) && p.computed(x.Y)
	case *Construct:
		for _, a := range x.Args {
			if !p.computed(a) {
				return false
			}
		}
		return true
	case *Builtin:
		for _, a := range x.Args {
			if !p.computed(a) {
				return false
			}
		}
		return x.Name != "modf"
	case *Ref:
		return x.Var.ReadOnly && x.Var.Storage != Special && x.Var.Storage != Uniform && x.Var.Storage != Input
	}
	return false
}

func (p *parser) declareGlobal(v *Var) {
	// ES 3.00's outputs and ES 1.00's varyings may be declared once
	p.declare(v.Name, v)
	if v.Value == nil {
		if v.Storage == Constant {
			v.Storage = Global
		}
		p.Globals = append(p.Globals, v)
	}
}

func (p *parser) qualify(v *Var, q qualifiers, global bool) {
	elem := v.Type
	if elem.Basic == Array {
		elem = elem.Elem
	}
	if !global && q.storage != "" && q.storage != "const" {
		p.fail(q.storage, "only allowed at global scope")
	}
	if q.layout != "" {
		p.fail(q.layout, "layout qualifier only valid for interface blocks")
	}
	if q.invariant && !global {
		p.fail("invariant", "only allowed at global scope")
	}
	switch q.storage {
	case "":
		v.Storage = Local
		if global {
			v.Storage = Global
		}
		if q.flat || q.centroid || q.smooth {
			p.fail(v.Name, "invalid qualifier on this variable")
		}
	case "const":
		v.Storage, v.ReadOnly = Constant, true
	case "uniform":
		v.Storage, v.ReadOnly = Uniform, true
		v.RowMajor = q.rowMajor
	case "attribute":
		if p.fragment {
			p.fail("attribute", "supported in vertex shaders only")
		}
		if elem.Basic != Float || v.Type.Basic == Array {
			p.fail(v.Type.String(), "cannot be an attribute")
		}
		v.Storage, v.ReadOnly = Input, true
	case "varying":
		if elem.Basic != Float {
			p.fail(v.Type.String(), "cannot be a varying")
		}
		v.Storage = Output
		if p.fragment {
			v.Storage, v.ReadOnly = Input, true
		} else if p.pp.invariantAll {
			v.Invariant = true
		}
	case "in", "out":
		if p.version < 300 {
			p.fail(q.storage, "storage qualifier supported in GLSL ES 3.00 only")
		}
		if (q.storage == "in") == !p.fragment { // an attribute
			if q.storage == "in" {
				if !v.Type.number() || elem.Basic == Bool {
					p.fail(v.Type.String(), "cannot be a vertex input")
				}
				if q.flat || q.centroid || q.smooth {
					p.fail(v.Name, "interpolation qualifiers cannot be used on vertex inputs")
				}
			}
		}
		if q.storage == "out" && p.fragment && (!elem.number() || elem.Matrix() || elem.Basic == Bool) {
			p.fail(v.Type.String(), "cannot be a fragment output")
		}
		if varying := (q.storage == "in") == p.fragment; varying {
			if elem.Has(Bool) || elem.Has(Sampler) {
				p.fail(v.Type.String(), "cannot be a varying")
			}
			if (elem.Has(Int) || elem.Has(Uint)) && !q.flat {
				p.fail(v.Name, "must use 'flat' interpolation here")
			}
			if q.location >= 0 {
				p.fail(v.Name, "location must only be specified for a vertex shader input or fragment shader output")
			}
		}
		v.Storage = Output
		if q.storage == "in" {
			v.Storage, v.ReadOnly = Input, true
		}
	default:
		p.fail(q.storage, "invalid qualifier")
	}
	if q.location >= 0 && v.Storage != Input && v.Storage != Output {
		p.fail(v.Name, "location must only be specified for a vertex shader input or fragment shader output")
	}
}

// block reads a uniform block.
func (p *parser) block(q qualifiers) {
	d := *p.defaults()
	b := &Block{Name: p.name(), Layout: d.layout, Line: p.line()}
	p.checkName(b.Name)
	if q.layout != "" {
		b.Layout = q.layout
	}
	if q.rowMajor || q.columnMajor {
		d.rowMajor = q.rowMajor
	}
	p.declare(b.Name, b)
	p.expect("{")
	p.inStruct = true
	defer func() { p.inStruct = false }()
	s := &Struct{Name: b.Name, block: true}
	for !p.accept("}") {
		mq := p.qualifiers()
		if mq.storage != "" && mq.storage != "uniform" || mq.layout != "" || mq.location >= 0 {
			p.fail(mq.storage, "invalid qualifier on a block member")
		}
		row := d.rowMajor
		if mq.rowMajor || mq.columnMajor {
			row = mq.rowMajor
		}
		t := p.typeSpec()
		for {
			f := Field{Name: p.name(), Type: t, RowMajor: row}
			p.checkName(f.Name)
			if p.at("[") {
				f.Type = p.arrayType(t, false)
			}
			if f.Type.Has(Sampler) {
				p.fail(f.Name, "samplers are not allowed in interface blocks")
			}
			f.Prec = p.precOf(t, mq.prec)
			if s.field(f.Name) >= 0 {
				p.fail(f.Name, "duplicate field name in structure")
			}
			s.Fields = append(s.Fields, f)
			if !p.accept(",") {
				break
			}
		}
		p.expect(";")
	}
	if len(s.Fields) == 0 {
		p.syntax()
	}
	b.Size = layoutStruct(s)
	if b.Size > p.opt.Limits.BlockSize && p.opt.Limits.BlockSize > 0 {
		p.fail(b.Name, "uniform block is too large")
	}
	b.Type = structType(s)
	if !p.at(";") {
		b.Instance = p.name()
		p.checkName(b.Instance)
		t := b.Type
		if p.at("[") {
			t = p.arrayType(t, false)
			b.Len = t.Len
		}
		b.Var = &Var{Name: b.Instance, Type: t, Storage: Uniform, ReadOnly: true, Block: b, Location: -1}
		p.declare(b.Instance, b.Var)
	} else {
		for i, f := range s.Fields {
			v := &Var{Name: f.Name, Type: f.Type, Prec: f.Prec, Storage: Uniform, ReadOnly: true, Block: b, Location: -1, Offset: f.Offset, RowMajor: f.RowMajor, field: i}
			p.declare(f.Name, v)
			b.members = append(b.members, v)
		}
	}
	p.expect(";")
	p.Blocks = append(p.Blocks, b)
}

func alignTo(n, a int) int { return (n + a - 1) / a * a }

// Layout140 returns a type's alignment and size in a std140 block. The
// step from an array's element or a matrix's column to the next is
// Stride140's.
func Layout140(t *Type, rowMajor bool) (align, size int) {
	switch {
	case t.Basic == Array:
		s := Stride140(t, rowMajor)
		return 16, s * t.Len // (elements align to 16)
	case t.Basic == StructOf:
		at := 0
		for _, f := range t.Struct.Fields {
			a, s := Layout140(f.Type, rowMajor)
			at = alignTo(at, a) + s
			if f.Type.Basic == StructOf {
				at = alignTo(at, 16)
			}
		}
		return 16, alignTo(at, 16)
	case t.Matrix():
		n := t.Cols
		if rowMajor {
			n = t.Rows
		}
		return 16, 16 * n
	}
	switch t.Rows {
	case 1:
		return 4, 4
	case 2:
		return 8, 8
	}
	return 16, 4 * t.Rows
}

func Stride140(t *Type, rowMajor bool) int {
	if t.Basic == Array {
		_, s := Layout140(t.Elem, rowMajor)
		return alignTo(s, 16)
	}
	return 16
}

// FieldOffset140 returns where a structure's field is in it.
func FieldOffset140(s *Struct, i int, rowMajor bool) int {
	at := 0
	for k, f := range s.Fields[:i+1] {
		a, n := Layout140(f.Type, rowMajor)
		at = alignTo(at, a)
		if k == i {
			break
		}
		if at += n; f.Type.Basic == StructOf {
			at = alignTo(at, 16)
		}
	}
	return at
}

// layoutStruct places a block's members (each with its own matrix order)
// and returns the block's size.
func layoutStruct(s *Struct) int {
	at := 0
	for i := range s.Fields {
		f := &s.Fields[i]
		a, n := Layout140(f.Type, f.RowMajor)
		at = alignTo(at, a)
		f.Offset = at
		at += n
	}
	return alignTo(at, 16)
}

// function reads a function's prototype or definition.
func (p *parser) function(result *Type, name string, q qualifiers) {
	if q.storage != "" || q.invariant || q.flat || q.hasLayout {
		p.fail(name, "no qualifiers allowed for function return")
	}
	p.checkName(name)
	if result.Basic == Array && (p.version < 300 || result.Len < 0) || result.Has(Sampler) {
		p.fail(name, "invalid function return type")
	}
	if p.version >= 300 && len(builtins()[name]) > 0 || p.version >= 300 && strings.HasPrefix(name, "texture") && (name == "texture" || name == "textureLod" || name == "textureSize") {
		p.fail(name, "Name of a built-in function cannot be redeclared as function")
	}
	p.expect("(")
	f := &Func{Name: name, Result: result, Line: p.line()}
	if p.at("void") && p.toks[p.pos+1].s == ")" {
		p.pos++
	}
	for !p.at(")") {
		pq := p.qualifiers()
		defines := p.at("struct") && (p.toks[p.pos+1].s == "{" || p.toks[p.pos+2].s == "{")
		t := p.typeSpec()
		v := &Var{Type: t, Storage: Local, In: true, Location: -1}
		if p.peek().kind == tIdent {
			v.Name = p.name()
			p.checkName(v.Name)
			if p.at("[") {
				v.Type = p.arrayType(t, false)
			}
		}
		if defines {
			p.fail(v.Name, "Function parameter type cannot be a structure definition")
		}
		if t.Basic == Void || v.Type.Basic == Array && v.Type.Len < 0 {
			p.fail(v.Name, "illegal use of type '%s'", v.Type)
		}
		switch pq.storage {
		case "", "in":
		case "const":
			v.ReadOnly = true
		case "out":
			v.In, v.Out = false, true
		case "inout":
			v.Out = true
		default:
			p.fail(pq.storage, "qualifier not allowed on function parameter")
		}
		if v.Out && v.Type.Has(Sampler) {
			p.fail(v.Name, "samplers cannot be output parameters")
		}
		v.Prec = p.precOf(v.Type, pq.prec)
		f.Params = append(f.Params, v)
		if !p.accept(",") {
			break
		}
	}
	p.expect(")")
	fns, _ := p.lookup(name).([]*Func)
	if x := p.scopes[1][name]; x != nil && fns == nil {
		p.fail(name, "redefinition")
	}
	if p.version < 300 {
		var args []Expr
		for _, v := range f.Params {
			args = append(args, &Ref{v})
		}
		if len(args) > 0 && p.isBuiltin(name, args) {
			p.fail(name, "built-in functions cannot be redefined")
		}
	}
	var prior *Func
	for _, g := range fns {
		if sameParams(g, f) {
			prior = g
		}
	}
	if name == "main" {
		if len(f.Params) > 0 {
			p.fail("main", "function cannot take any parameter(s)")
		}
		if result.Basic != Void {
			p.fail("main", "main function cannot return a value")
		}
	}
	if prior != nil {
		if !prior.Result.Same(result) {
			p.fail(name, "overloaded functions must have the same return type")
		}
		for i := range f.Params {
			if f.Params[i].Out != prior.Params[i].Out || f.Params[i].In != prior.Params[i].In {
				p.fail(name, "function must have the same parameter qualifiers in all of its declarations")
			}
		}
	} else {
		p.scopes[1][name] = append(fns, f)
		p.allFuncs = append(p.allFuncs, f)
	}
	if p.accept(";") {
		if prior != nil && p.version < 300 {
			p.fail(name, "duplicate function prototype declarations are not allowed")
		}
		return
	}
	if prior != nil {
		if prior.Body != nil {
			p.fail(name, "function already has a body")
		}
		prior.Params, prior.Line = f.Params, f.Line
		f = prior
	}
	p.fn = f
	p.push()
	for _, v := range f.Params {
		if v.Name != "" {
			p.declare(v.Name, v)
		}
	}
	p.expect("{")
	f.Body = p.statements()
	p.pop()
	if result.Basic != Void && !returns(f.Body.List) {
		p.fail(name, "function does not return a value")
	}
	p.fn = nil
	if name == "main" {
		p.Main = f
	}
}

// returns reports whether statements have a return anywhere (whether each
// path does, the language leaves open).
func returns(list []Stmt) bool {
	for _, s := range list {
		switch x := s.(type) {
		case *ReturnStmt, *DiscardStmt:
			return true
		case *BlockStmt:
			if returns(x.List) {
				return true
			}
		case *IfStmt:
			if returns(x.Then.List) || x.Else != nil && returns(x.Else.List) {
				return true
			}
		case *LoopStmt:
			if returns(x.Body.List) {
				return true
			}
		case *SwitchStmt:
			for _, c := range x.Cases {
				if returns(c.Body) {
					return true
				}
			}
		}
	}
	return false
}

func sameParams(f, g *Func) bool {
	if len(f.Params) != len(g.Params) {
		return false
	}
	for i := range f.Params {
		if !f.Params[i].Type.Same(g.Params[i].Type) {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// Statements

func (p *parser) statements() *BlockStmt {
	b := &BlockStmt{}
	for !p.accept("}") {
		if p.peek().kind == tEOF {
			p.syntax()
		}
		b.List = append(b.List, p.statement()...)
	}
	return b
}

// scoped reads a statement in a scope of its own.
func (p *parser) scoped() *BlockStmt {
	p.push()
	defer p.pop()
	if p.accept("{") {
		return p.statements()
	}
	return &BlockStmt{p.statement()}
}

// loopBody reads what a loop repeats: in the scope of its header.
func (p *parser) loopBody() *BlockStmt {
	p.loops++
	defer func() { p.loops-- }()
	if p.accept("{") {
		return p.statements()
	}
	return &BlockStmt{p.statement()}
}

func (p *parser) startsDeclaration() bool {
	t := p.peek()
	if t.kind != tIdent {
		return false
	}
	switch t.s {
	case "const", "lowp", "mediump", "highp", "struct", "in", "out", "inout", "uniform", "attribute", "varying", "invariant":
		return true
	case "flat", "centroid", "smooth", "layout":
		return p.version >= 300
	}
	return p.typeName(t.s) != nil && p.toks[p.pos+1].s != "(" && !(p.toks[p.pos+1].s == "[" && p.constructorAhead())
}

// constructorAhead tells float[3](…) from a declaration.
func (p *parser) constructorAhead() bool {
	i, depth := p.pos+1, 0
	for ; p.toks[i].kind != tEOF; i++ {
		switch p.toks[i].s {
		case "[":
			depth++
		case "]":
			if depth--; depth == 0 {
				return p.toks[i+1].s == "("
			}
		}
	}
	return false
}

func (p *parser) condition() Expr {
	x := p.expression()
	if x.Type() != boolType {
		p.fail("", "boolean expression expected")
	}
	return x
}

func (p *parser) nest() func() {
	if p.depth++; p.depth > 200 {
		p.fail("", "statement is nested too deeply")
	}
	return func() { p.depth-- }
}

func (p *parser) statement() []Stmt {
	defer p.nest()()
	t := p.peek()
	switch t.s {
	case ";":
		p.pos++
		return nil
	case "{":
		p.pos++
		p.push()
		defer p.pop()
		return []Stmt{p.statements()}
	case "precision":
		p.pos++
		p.precision()
		return nil
	case "if":
		p.pos++
		p.expect("(")
		c := p.condition()
		p.expect(")")
		s := &IfStmt{Cond: c, Then: p.scoped()}
		if p.accept("else") {
			s.Else = p.scoped()
		}
		if l, ok := c.(*Lit); ok {
			switch {
			case l.V[0] != 0:
				return []Stmt{s.Then}
			case s.Else != nil:
				return []Stmt{s.Else}
			}
			return nil
		}
		return []Stmt{s}
	case "for":
		p.pos++
		p.expect("(")
		p.push()
		defer p.pop()
		l := &LoopStmt{}
		if p.startsDeclaration() {
			l.Init = &BlockStmt{p.declaration()}
		} else if !p.accept(";") {
			l.Init = &ExprStmt{p.expression()}
			p.expect(";")
		}
		if !p.at(";") {
			p.loopCondition(l)
		}
		p.expect(";")
		if !p.at(")") {
			l.Post = p.expression()
		}
		p.expect(")")
		if p.version < 300 {
			p.counters = append(p.counters, p.counter(l))
			defer func() { p.counters = p.counters[:len(p.counters)-1] }()
		}
		l.Body = p.loopBody()
		return []Stmt{l}
	case "while":
		p.pos++
		if p.version < 300 {
			p.fail("while", "This type of loop is not allowed")
		}
		p.expect("(")
		p.push()
		defer p.pop()
		l := &LoopStmt{}
		p.loopCondition(l)
		p.expect(")")
		l.Body = p.loopBody()
		return []Stmt{l}
	case "do":
		p.pos++
		if p.version < 300 {
			p.fail("do", "This type of loop is not allowed")
		}
		p.loops++
		l := &LoopStmt{Do: true, Body: p.scoped()}
		p.loops--
		p.expect("while")
		p.expect("(")
		l.Cond = p.condition()
		p.expect(")")
		p.expect(";")
		return []Stmt{l}
	case "switch":
		if p.version < 300 {
			p.pos++
			p.fail("switch", "Illegal use of reserved word")
		}
		p.pos++
		return []Stmt{p.switchStmt()}
	case "break", "continue":
		p.pos++
		if p.loops == 0 && (t.s == "continue" || p.switches == 0) {
			p.fail(t.s, "%s statement only allowed in loops", t.s)
		}
		p.expect(";")
		if t.s == "break" {
			return []Stmt{&BreakStmt{}}
		}
		return []Stmt{&ContinueStmt{}}
	case "discard":
		p.pos++
		if !p.fragment {
			p.fail("discard", "discard supported in fragment shaders only")
		}
		p.expect(";")
		return []Stmt{&DiscardStmt{}}
	case "return":
		p.pos++
		r := &ReturnStmt{}
		if !p.at(";") {
			r.X = p.expression()
			if p.fn.Result.Basic == Void {
				p.fail("return", "void function cannot return a value")
			}
			if !r.X.Type().Same(p.fn.Result) {
				p.fail("return", "function return is not matching type")
			}
		} else if p.fn.Result.Basic != Void {
			p.fail("return", "non-void function must return a value")
		}
		p.expect(";")
		return []Stmt{r}
	case "case", "default":
		if p.version >= 300 {
			p.syntax()
		}
	}
	if p.startsDeclaration() {
		return p.declaration()
	}
	x := p.expression()
	p.expect(";")
	if x.Type().block() {
		p.fail("", "expression statement is not allowed for interface blocks")
	}
	if _, ok := x.(*Lit); ok {
		return nil
	}
	return []Stmt{&ExprStmt{x}}
}

// counter checks the header of a loop as GLSL ES 1.00 limits it (appendix
// A) and returns the loop's variable.
func (p *parser) counter(l *LoopStmt) *Var {
	constant := func(x Expr) bool {
		_, ok := x.(*Lit)
		return ok || p.computed(x)
	}
	var d *DeclStmt
	if b, ok := l.Init.(*BlockStmt); ok && len(b.List) == 1 {
		d, _ = b.List[0].(*DeclStmt)
	}
	switch {
	case d == nil || d.Init == nil:
		p.fail("for", "Invalid init declaration")
	case d.Var.Type != intType && d.Var.Type != floatType:
		p.fail(d.Var.Type.String(), "Invalid type for loop index")
	case !constant(d.Init):
		p.fail(d.Var.Name, "Loop index cannot be initialized with non-constant expression")
	}
	index := func(x Expr, kind string) {
		r, ok := x.(*Ref)
		if !ok {
			p.fail("for", "Invalid %s", kind)
		}
		if r.Var != d.Var {
			p.fail(r.Var.Name, "Expected loop index")
		}
	}
	if l.Cond == nil {
		p.fail("for", "Missing condition")
	}
	c, ok := l.Cond.(*Binary)
	if !ok {
		p.fail("for", "Invalid condition")
	}
	index(c.X, "condition")
	switch c.Op {
	case Less, Greater, LessEqual, GreaterEqual, Equal, NotEqual:
	default:
		p.fail("for", "Invalid relational operator")
	}
	if !constant(c.Y) {
		p.fail(d.Var.Name, "Loop index cannot be compared with non-constant expression")
	}
	switch x := l.Post.(type) {
	case nil:
		p.fail("for", "Missing expression")
	case *IncDec:
		index(x.X, "expression")
	case *Assign:
		index(x.X, "expression")
		if x.Op != Add && x.Op != Sub {
			p.fail(assignText[x.Op], "Invalid operator")
		}
		if !constant(x.Y) {
			p.fail(d.Var.Name, "Loop index cannot be modified by non-constant expression")
		}
	default:
		p.fail("for", "Invalid expression")
	}
	return d.Var
}

func (p *parser) counts(v *Var) bool { return slices.Contains(p.counters, v) }

func (p *parser) loopCondition(l *LoopStmt) {
	if !p.startsDeclaration() {
		l.Cond = p.condition()
		return
	}
	q := p.qualifiers()
	t := p.typeSpec()
	if t != boolType {
		p.fail("", "boolean expression expected")
	}
	n := p.name()
	p.checkName(n)
	l.CondVar = &Var{Name: n, Type: t, Prec: q.prec, Location: -1}
	p.expect("=")
	if l.Cond = p.assignment(); l.Cond.Type() != boolType {
		p.fail("", "boolean expression expected")
	}
	p.declare(n, l.CondVar)
}

// declaration reads local variables or a structure.
func (p *parser) declaration() []Stmt {
	q := p.qualifiers()
	t := p.typeSpec()
	if p.accept(";") {
		return nil
	}
	if p.peek().kind == tIdent && p.toks[p.pos+1].s == "(" {
		p.fail(p.peek().s, "local function prototype declarations are not allowed")
	}
	return p.variables(t, p.name(), q, false)
}

func (p *parser) switchStmt() Stmt {
	p.expect("(")
	s := &SwitchStmt{X: p.expression()}
	p.expect(")")
	t := s.X.Type()
	if !t.Scalar() || !t.integer() {
		p.fail("switch", "init-expression in a switch statement must be a scalar integer")
	}
	p.expect("{")
	p.push()
	defer p.pop()
	p.switches++
	defer func() { p.switches-- }()
	seen, def, ended := map[uint32]bool{}, false, true // (an empty one is fine)
	for !p.accept("}") {
		switch {
		case p.accept("case"):
			x := p.expression()
			p.expect(":")
			l, ok := x.(*Lit)
			if !ok || l.T != t {
				p.fail("case", "case label must be a constant expression of the type of the switch")
			}
			if seen[l.V[0]] {
				p.fail("case", "duplicate case label")
			}
			seen[l.V[0]] = true
			s.Cases = append(s.Cases, SwitchCase{Value: l.V[0]})
		case p.accept("default"):
			p.expect(":")
			if def {
				p.fail("default", "duplicate default label")
			}
			def = true
			s.Cases = append(s.Cases, SwitchCase{Default: true})
		default:
			if len(s.Cases) == 0 {
				p.fail("switch", "statement before the first label")
			}
			c := &s.Cases[len(s.Cases)-1]
			c.Body = append(c.Body, p.statement()...)
			ended = true
			continue
		}
		ended = false
	}
	if !ended {
		p.fail("switch", "no statement between the last case label and the end of the switch statement")
	}
	return s
}

// ---------------------------------------------------------------------------
// Expressions

func (p *parser) expression() Expr {
	x := p.assignment()
	for p.accept(",") {
		y := p.assignment()
		for _, t := range [...]*Type{x.Type(), y.Type()} {
			switch {
			case t.block():
				p.fail(",", "sequence operator is not allowed for interface blocks")
			case p.opt.WebGL2 && (t.Basic == Void || t.Has(Array)):
				p.fail(",", "sequence operator is not allowed for void, arrays, or structs containing arrays")
			}
		}
		if acts(x) || p.version >= 300 { // (never a constant expression there)
			x = &Comma{x, y}
		} else {
			x = y
		}
	}
	return x
}

var assignOps = map[string]Op{"=": NoOp, "+=": Add, "-=": Sub, "*=": Mul, "/=": Div, "%=": Mod, "<<=": Shl, ">>=": Shr, "&=": And, "|=": Or, "^=": Xor}

var assignText = func() map[Op]string {
	m := map[Op]string{MatMul: "*="}
	for s, o := range assignOps {
		m[o] = s
	}
	return m
}()

func (p *parser) assignment() Expr {
	defer p.nest()()
	x := p.ternary()
	t := p.peek()
	op, ok := assignOps[t.s]
	if !ok || t.kind != tOp {
		return x
	}
	p.pos++
	y := p.assignment()
	p.assignable(x, "assign")
	if op == NoOp {
		if p.version < 300 && x.Type().Basic == StructOf && x.Type().Has(Array) && x.Type().Same(y.Type()) {
			p.fail(t.s, "undefined operation for structs containing arrays")
		}
		if !x.Type().Same(y.Type()) || x.Type().Basic == Array && p.version < 300 || x.Type().Has(Sampler) {
			p.fail(t.s, "cannot convert from '%s' to '%s'", y.Type(), x.Type())
		}
		return &Assign{Op: op, X: x, Y: y}
	}
	b, _ := p.binaryOp(op, t.s, x, y).(*Binary)
	if b == nil || !b.T.Same(x.Type()) {
		p.wrongOperands(t.s, x, y)
	}
	return &Assign{Op: b.Op, X: x, Y: y}
}

// assignable checks that an expression can be written to, and notes it.
func (p *parser) assignable(x Expr, op string) {
	switch e := x.(type) {
	case *Ref:
		v := e.Var
		if p.counts(v) {
			p.fail(v.Name, "Loop index cannot be statically assigned to within the body of the loop")
		}
		if v.ReadOnly {
			what := "can't modify a const"
			switch v.Storage {
			case Uniform:
				what = "can't modify a uniform"
			case Input:
				what = "can't modify an input"
			case Special:
				what = "can't modify " + v.Name
			}
			p.fail(op, "l-value required (%s \"%s\")", what, v.Name)
		}
		v.Written = true
		return
	case *Index:
		p.assignable(e.X, op)
		return
	case *Member:
		p.assignable(e.X, op)
		return
	case *Swizzle:
		seen := 0
		for _, c := range e.Comps {
			if seen>>c&1 == 1 {
				p.fail(op, "l-value of swizzle cannot have duplicate components")
			}
			seen |= 1 << c
		}
		p.assignable(e.X, op)
		return
	}
	p.fail(op, "l-value required")
}

func (p *parser) wrongOperands(op string, x, y Expr) {
	p.fail(op, "wrong operand types - no operation '%s' exists that takes a left-hand operand of type '%s' and a right operand of type '%s' (or there is no acceptable conversion)", op, x.Type(), y.Type())
}

func (p *parser) ternary() Expr {
	x := p.binary(0)
	if !p.at("?") {
		return x
	}
	p.pos++
	if x.Type() != boolType {
		p.fail("?:", "boolean expression expected")
	}
	a := p.expression()
	p.expect(":")
	b := p.assignment()
	if !a.Type().Same(b.Type()) || a.Type().Has(Sampler) {
		p.fail("?:", "mismatching ternary operator operand types '%s' and '%s'", a.Type(), b.Type())
	}
	switch a.Type().Basic {
	case Array:
		p.fail("?:", "ternary operator is not allowed for arrays in ESSL 1.0 and webgl")
	case StructOf:
		p.fail("?:", "ternary operator is not allowed for structures in ESSL 1.0 and webgl")
	case Void:
		if p.opt.WebGL2 {
			p.fail("?:", "ternary operator is not allowed for void")
		}
	}
	if l, ok := x.(*Lit); ok {
		if l.V[0] != 0 {
			return a
		}
		return b
	}
	return fold(&Cond{x, a, b})
}

var binaryPrec = map[string]struct {
	prec int
	op   Op
}{
	"||": {1, LogicOr}, "^^": {2, LogicXor}, "&&": {3, LogicAnd}, "|": {4, Or}, "^": {5, Xor}, "&": {6, And},
	"==": {7, Equal}, "!=": {7, NotEqual}, "<": {8, Less}, ">": {8, Greater}, "<=": {8, LessEqual}, ">=": {8, GreaterEqual},
	"<<": {9, Shl}, ">>": {9, Shr}, "+": {10, Add}, "-": {10, Sub}, "*": {11, Mul}, "/": {11, Div}, "%": {11, Mod},
}

func (p *parser) binary(prec int) Expr {
	x := p.unary()
	for {
		t := p.peek()
		b, ok := binaryPrec[t.s]
		if !ok || t.kind != tOp || b.prec <= prec {
			return x
		}
		p.pos++
		y := p.binary(b.prec)
		e := p.binaryOp(b.op, t.s, x, y)
		if e == nil {
			p.wrongOperands(t.s, x, y)
		}
		x = e
	}
}

func (p *parser) count() {
	if p.exprs++; p.exprs > 1<<18 {
		p.fail("", "shader is too large")
	}
}

// binaryOp makes a binary operation, or nil when there is none for the
// operands.
func (p *parser) binaryOp(op Op, s string, x, y Expr) Expr {
	p.count()
	a, b := x.Type(), y.Type()
	if a.block() || b.block() {
		p.fail(s, "Invalid operation for interface blocks")
	}
	var t *Type
	switch op {
	case LogicAnd, LogicOr, LogicXor:
		if a == boolType && b == boolType {
			t = boolType
		}
		if l, ok := x.(*Lit); ok && t != nil && op != LogicXor { // the right operand may not be constant
			if (l.V[0] != 0) == (op == LogicOr) {
				return l
			}
			return y
		}
	case Equal, NotEqual:
		if a.Same(b) && a.Basic != Void && !a.Has(Sampler) && (p.version >= 300 || !a.Has(Array)) {
			t = boolType
		}
	case Less, Greater, LessEqual, GreaterEqual:
		if a == b && a.Scalar() && a.arith() {
			t = boolType
		}
	case Mod, And, Or, Xor:
		if p.version >= 300 && a.integer() && a.Basic == b.Basic && a.Cols == 1 && b.Cols == 1 {
			t = broadcast(a, b)
		}
	case Shl, Shr:
		if p.version >= 300 && a.integer() && b.integer() && (a.size == b.size || b.size == 1) {
			t = a
		}
	case Mul:
		if !a.arith() || a.Basic != b.Basic {
			return nil
		}
		switch {
		case a.Matrix() && b.Matrix():
			if a.Cols == b.Rows {
				op, t = MatMul, matrices[b.Cols][a.Rows]
			}
		case a.Matrix() && b.Vector():
			if a.Cols == b.Rows {
				op, t = MatMul, a.column()
			}
		case a.Vector() && b.Matrix():
			if a.Rows == b.Rows {
				op, t = MatMul, vectors[Float][b.Cols]
			}
		default:
			t = broadcast(a, b)
		}
	default:
		if a.arith() && a.Basic == b.Basic {
			t = broadcast(a, b)
		}
	}
	if t == nil {
		return nil
	}
	return fold(&Binary{Op: op, X: x, Y: y, T: t})
}

// broadcast is the type of a component-wise operation, or nil.
func broadcast(a, b *Type) *Type {
	switch {
	case a == b || b.size == 1:
		return a
	case a.size == 1:
		return b
	}
	return nil
}

func (p *parser) unary() Expr {
	defer p.nest()()
	p.count()
	t := p.peek()
	if t.kind != tOp {
		return p.postfix()
	}
	switch t.s {
	case "++", "--":
		p.pos++
		x := p.unary()
		p.incdec(x, t.s)
		return &IncDec{X: x, Dec: t.s == "--"}
	case "+", "-", "!", "~":
		p.pos++
		x := p.unary()
		k := x.Type()
		op := map[string]Op{"-": Neg, "!": Not, "~": BitNot}[t.s]
		if t.s == "!" && k != boolType || t.s == "~" && (!k.integer() || p.version < 300) || (t.s == "+" || t.s == "-") && !k.arith() {
			p.fail(t.s, "wrong operand type - no operation '%s' exists that takes an operand of type %s (or there is no acceptable conversion)", t.s, k)
		}
		if t.s == "+" {
			return x
		}
		return fold(&Unary{op, x})
	}
	return p.postfix()
}

func (p *parser) incdec(x Expr, op string) {
	if !x.Type().arith() {
		p.fail(op, "wrong operand type - no operation '%s' exists that takes an operand of type %s (or there is no acceptable conversion)", op, x.Type())
	}
	p.assignable(x, op)
}

func (p *parser) postfix() Expr {
	x := p.primary()
	for {
		t := p.peek()
		if t.kind != tOp {
			return x
		}
		switch t.s {
		case "[":
			p.pos++
			i := p.expression()
			p.expect("]")
			x = p.index(x, i)
		case ".":
			p.pos++
			f := p.peek()
			if f.kind != tIdent {
				p.syntax()
			}
			p.pos++
			x = p.member(x, f.s)
		case "++", "--":
			p.pos++
			p.incdec(x, t.s)
			x = &IncDec{X: x, Dec: t.s == "--", Post: true}
		default:
			return x
		}
	}
}

func (p *parser) index(x, i Expr) Expr {
	t := x.Type()
	if !i.Type().Scalar() || !i.Type().integer() {
		p.fail("[]", "integer expression required")
	}
	var e *Type
	n := t.Len
	switch {
	case t.Basic == Array:
		e = t.Elem
	case t.Matrix():
		e, n = t.column(), t.Cols
	case t.Vector():
		e, n = vectors[t.Basic][1], t.Rows
	default:
		p.fail("[", "left of '[' is not of array, matrix, or vector type")
	}
	l, constant := i.(*Lit)
	if constant {
		if v := int32(l.V[0]); v < 0 || int(v) >= n {
			if i.Type() == intType && v < 0 {
				p.fail("[]", "negative index")
			}
			p.fail("[]", "array index out of range '%d'", l.V[0])
		}
	}
	if !constant && p.version < 300 && (p.fragment || !ofUniform(x)) {
		if v := p.varying(i); v != nil {
			p.fail(v.Name, "Index expression can only contain const or loop symbols")
		}
	}
	if !constant && p.version >= 300 {
		if t.Basic == Array && t.Elem.Basic == Sampler {
			p.fail("[]", "array indexes for sampler arrays must be constant integral expressions")
		}
		if r, ok := x.(*Ref); ok && r.Var.Block != nil && r.Var.Block.Len > 0 && r.Var.Block.Var == r.Var {
			p.fail("[]", "array indexes for uniform block arrays must be constant integral expressions")
		}
		if r, ok := x.(*Ref); ok && p.fragment && r.Var.Storage == Output && t.Basic == Array {
			p.fail("[]", "array indexes for fragment outputs must be constant integral expressions")
		}
	}
	return fold(&Index{x, i, e})
}

// ofUniform reports whether an expression is a uniform or part of one.
func ofUniform(x Expr) bool {
	switch e := x.(type) {
	case *Ref:
		return e.Var.Storage == Uniform
	case *Index:
		return ofUniform(e.X)
	case *Member:
		return ofUniform(e.X)
	}
	return false
}

// varying returns a variable in an expression that is neither constant nor a
// loop's, or nil.
func (p *parser) varying(x Expr) (v *Var) {
	each(x, func(e Expr) bool {
		if r, ok := e.(*Ref); ok && v == nil && !p.computed(r) && !p.counts(r.Var) {
			v = r.Var
		}
		return v == nil
	})
	return v
}

// acts reports whether an expression does more than have a value.
func acts(x Expr) (yes bool) {
	each(x, func(e Expr) bool {
		switch e.(type) {
		case *Assign, *IncDec, *Call, *Builtin:
			yes = true
		}
		return !yes
	})
	return yes
}

// each visits an expression and its parts, as long as f says so.
func each(x Expr, f func(Expr) bool) {
	if x == nil || !f(x) {
		return
	}
	switch e := x.(type) {
	case *Unary:
		each(e.X, f)
	case *Binary:
		each(e.X, f)
		each(e.Y, f)
	case *Assign:
		each(e.X, f)
		each(e.Y, f)
	case *IncDec:
		each(e.X, f)
	case *Cond:
		each(e.C, f)
		each(e.X, f)
		each(e.Y, f)
	case *Comma:
		each(e.X, f)
		each(e.Y, f)
	case *Index:
		each(e.X, f)
		each(e.I, f)
	case *Swizzle:
		each(e.X, f)
	case *Member:
		each(e.X, f)
	case *Call:
		for _, a := range e.Args {
			each(a, f)
		}
	case *Builtin:
		for _, a := range e.Args {
			each(a, f)
		}
	case *Construct:
		for _, a := range e.Args {
			each(a, f)
		}
	case *Texture:
		for _, a := range []Expr{e.Sampler, e.Coord, e.Compare, e.Lod, e.Dx, e.Dy} {
			each(a, f)
		}
	}
}

func (p *parser) member(x Expr, name string) Expr {
	t := x.Type()
	if t.Basic == Array && name == "length" && p.version >= 300 {
		p.expect("(")
		p.expect(")")
		n := &Lit{intType, []uint32{uint32(t.Len)}}
		if acts(x) {
			return &Comma{x, n}
		}
		return n
	}
	if t.Basic == StructOf {
		f := t.Struct.field(name)
		if f < 0 {
			p.fail(name, "no such field in structure")
		}
		return fold(&Member{x, f})
	}
	if !t.Vector() {
		p.fail(".", "field selection requires structure, vector, or interface block on left hand side")
	}
	s := &Swizzle{X: x}
	set := -1
	for _, c := range name {
		at := strings.IndexRune("xyzwrgbastpq", c)
		if at < 0 || set >= 0 && at/4 != set || len(name) > 4 {
			p.fail(name, "illegal vector field selection")
		}
		set = at / 4
		if at%4 >= t.Rows {
			p.fail(name, "vector field selection out of range")
		}
		s.Comps = append(s.Comps, uint8(at%4))
	}
	if inner, ok := x.(*Swizzle); ok { // v.zyx.xy is v.zy
		for i, c := range s.Comps {
			s.Comps[i] = inner.Comps[c]
		}
		s.X = inner.X
	}
	s.T = vectors[t.Basic][len(s.Comps)]
	return fold(s)
}

func (p *parser) primary() Expr {
	t := p.peek()
	switch t.kind {
	case tInt, tUint:
		p.pos++
		v, ok := parseInt(t.s)
		if !ok {
			if p.version >= 300 {
				p.fail(t.s, "Integer overflow")
			}
			v = math.MaxUint32
		}
		if t.kind == tUint {
			if p.version < 300 {
				p.fail(t.s, "Unsigned integers are unsupported prior to GLSL ES 3.00")
			}
			return &Lit{uintType, []uint32{v}}
		}
		return &Lit{intType, []uint32{v}}
	case tFloat:
		p.pos++
		if p.version < 300 && t.suffix {
			p.fail(t.s+"f", "Floating-point suffix unsupported prior to GLSL ES 3.00")
		}
		return &Lit{floatType, []uint32{fbits(parseFloat(t.s))}}
	case tOp:
		if p.accept("(") {
			x := p.expression()
			p.expect(")")
			return x
		}
		p.syntax()
	case tEOF:
		p.syntax()
	}
	if t.s == "true" || t.s == "false" {
		p.pos++
		return &Lit{boolType, []uint32{b2u(t.s == "true")}}
	}
	if p.toks[p.pos+1].s == "(" || p.typeName(t.s) != nil {
		if ty := p.typeName(t.s); ty != nil {
			p.pos++
			if p.version >= 300 && p.at("[") {
				ty = p.arrayType(ty, true)
			}
			return p.construct(ty)
		}
		return p.call()
	}
	name := p.name()
	x := p.lookup(name)
	v, _ := x.(*Var)
	switch {
	case v != nil:
	case x != nil:
		p.fail(name, "variable expected")
	default:
		p.fail(name, "undeclared identifier")
	}
	return p.ref(v)
}

func (p *parser) ref(v *Var) Expr {
	if v.Value != nil {
		return &Lit{v.Type, v.Value}
	}
	if v.Storage == Special && p.version < 300 && p.fragment {
		p.fragColor, p.fragData = p.fragColor || v.Name == "gl_FragColor", p.fragData || v.Name == "gl_FragData"
		if p.fragColor && p.fragData {
			panic(bail{&Error{0, "", "cannot use both gl_FragData and gl_FragColor"}})
		}
	}
	if v.Storage == Special && v.Name == "gl_FragDepthEXT" && !p.pp.on["GL_EXT_frag_depth"] {
		p.fail(v.Name, "extension is disabled")
	}
	if p.fn != nil && v.Storage != Local {
		p.fn.refs = append(p.fn.refs, v)
	} else if v.Storage != Local {
		v.Used = true // by a global's initial value
	}
	return &Ref{v}
}

func (p *parser) args() []Expr {
	p.expect("(")
	var args []Expr
	if p.at("void") && p.toks[p.pos+1].s == ")" {
		p.pos++
	}
	for !p.at(")") {
		a := p.assignment()
		if a.Type().Basic == Void {
			p.fail("void", "cannot use a void expression as an argument")
		}
		args = append(args, a)
		if !p.accept(",") {
			break
		}
	}
	p.expect(")")
	return args
}

func (p *parser) construct(t *Type) Expr {
	args := p.args()
	name := t.String()
	if len(args) == 0 {
		p.fail(name, "constructor does not have any arguments")
	}
	if t.Basic == Void || t.Basic == Sampler {
		p.fail(name, "cannot construct this type")
	}
	if t.Basic == Array {
		if t.Len < 0 {
			t = arrayOf(t.Elem, len(args))
		}
		if len(args) != t.Len {
			p.fail(name, "array constructor needs one argument per array element")
		}
		for _, a := range args {
			if !a.Type().Same(t.Elem) {
				p.fail(name, "Array constructor argument has an incorrect type")
			}
		}
		return fold(&Construct{t, args})
	}
	if t.Basic == StructOf {
		if len(args) != len(t.Struct.Fields) {
			p.fail(name, "Number of constructor parameters does not match the number of structure fields")
		}
		for i, a := range args {
			if !a.Type().Same(t.Struct.Fields[i].Type) {
				p.fail(name, "Structure constructor arguments do not match structure fields")
			}
		}
		return fold(&Construct{t, args})
	}
	n, full := 0, false
	for _, a := range args {
		at := a.Type()
		if !at.number() {
			p.fail(name, "cannot convert a '%s'", at)
		}
		if at.Matrix() && t.Matrix() && (len(args) > 1 || p.version < 300 && false) {
			p.fail(name, "constructing matrix from matrix can only take one argument")
		}
		if full {
			p.fail(name, "too many arguments")
		}
		n += at.size
		full = n >= t.size
	}
	if !(len(args) == 1 && (args[0].Type().size == 1 || t.Matrix() && args[0].Type().Matrix())) && n < t.size {
		p.fail(name, "not enough data provided for construction")
	}
	if len(args) == 1 && args[0].Type() == t {
		return args[0]
	}
	return fold(&Construct{t, args})
}

func (p *parser) call() Expr {
	name := p.name()
	line := p.line()
	x := p.lookup(name)
	args := p.args()
	fns, user := x.([]*Func)
	if x != nil && !user {
		p.toks[p.pos-1].line = line
		p.fail(name, "'%s' : function name expected", name)
	}
	for _, f := range fns {
		if len(f.Params) != len(args) {
			continue
		}
		same := true
		for i, a := range args {
			same = same && a.Type().Same(f.Params[i].Type)
		}
		if !same {
			continue
		}
		for i, a := range args {
			if f.Params[i].Out {
				p.assignable(a, name)
			}
		}
		if p.fn != nil {
			p.fn.calls = append(p.fn.calls, f)
		} else {
			p.fail(name, "function calls are not allowed in constant expressions")
		}
		return &Call{f, args}
	}
	e, known := p.builtin(name, args)
	if !known {
		var b strings.Builder
		b.WriteString(name + "(")
		b.WriteString(typeList(args) + ")")
		p.fail(name, "no matching overloaded function found")
	}
	return e
}

// ---------------------------------------------------------------------------

// finish checks the whole shader and marks what main uses.
func (p *parser) finish() {
	if p.Main == nil {
		p.pos = len(p.toks) - 1
		panic(bail{&Error{0, "", "Missing main()"}})
	}
	state := map[*Func]int{}
	var visit func(f *Func)
	visit = func(f *Func) {
		switch state[f] {
		case 1:
			panic(bail{&Error{f.Line, f.Name, "Recursive function call in the following call chain: " + f.Name + " -> " + f.Name}})
		case 2:
			return
		}
		state[f] = 1
		if f.Body == nil {
			panic(bail{&Error{f.Line, f.Name, "function is called but not defined: Missing body"}})
		}
		for _, g := range f.calls {
			visit(g)
		}
		for _, v := range f.refs {
			v.Used = true
			if v.Block != nil {
				v.Block.Used = true
			}
		}
		state[f] = 2
		p.Funcs = append(p.Funcs, f)
	}
	visit(p.Main)
	for _, f := range p.allFuncs { // recursion fails even in functions main doesn't reach
		if f.Body != nil {
			n := len(p.Funcs)
			visit2(f, state)
			p.Funcs = p.Funcs[:n]
		}
	}
	for _, f := range p.Funcs {
		p.Discards = p.Discards || discards(f.Body.List)
	}
	if p.fragment && p.version >= 300 {
		var outs []*Var
		for _, v := range p.Globals {
			if v.Storage == Output {
				outs = append(outs, v)
			}
		}
		taken := map[int]bool{}
		for _, v := range outs {
			if v.Location < 0 {
				if len(outs) > 1 {
					panic(bail{&Error{v.Line, v.Name, "must explicitly specify all locations when using multiple fragment outputs"}})
				}
				v.Location = 0
			}
			n := 1
			if v.Type.Basic == Array {
				n = v.Type.Len
			}
			for i := range n {
				l := v.Location + i
				if taken[l] {
					panic(bail{&Error{v.Line, v.Name, "conflicting output locations with previously defined output"}})
				}
				if l >= p.opt.Limits.DrawBuffers {
					panic(bail{&Error{v.Line, v.Name, "output location must be < MAX_DRAW_BUFFERS"}})
				}
				taken[l] = true
			}
		}
	}
	p.checkUniforms()
}

func visit2(f *Func, state map[*Func]int) {
	switch state[f] {
	case 1:
		panic(bail{&Error{f.Line, f.Name, "Recursive function call in the following call chain: " + f.Name + " -> " + f.Name}})
	case 2:
		return
	}
	state[f] = 1
	for _, g := range f.calls {
		visit2(g, state)
	}
	state[f] = 2
}

func (p *parser) checkUniforms() {
	limit := p.opt.Limits.VertexUniformVectors
	if p.fragment {
		limit = p.opt.Limits.FragmentUniformVectors
	}
	var types []*Type
	for _, v := range p.Globals {
		if v.Storage == Uniform && v.Used {
			types = append(types, v.Type)
		}
	}
	if limit > 0 && !packs(types, limit) {
		panic(bail{&Error{0, "", "too many uniforms"}})
	}
}

func discards(list []Stmt) bool {
	for _, s := range list {
		switch x := s.(type) {
		case *DiscardStmt:
			return true
		case *BlockStmt:
			if discards(x.List) {
				return true
			}
		case *IfStmt:
			if discards(x.Then.List) || x.Else != nil && discards(x.Else.List) {
				return true
			}
		case *LoopStmt:
			if discards(x.Body.List) {
				return true
			}
		case *SwitchStmt:
			for _, c := range x.Cases {
				if discards(c.Body) {
					return true
				}
			}
		}
	}
	return false
}
