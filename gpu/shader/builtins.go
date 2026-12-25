package shader

import (
	"strings"
	"sync"
)

// The language's functions, but for those of textures: the result, the
// name and the parameters. T, I, U and B are a float, int, uint or bool or
// a vector of them, of one size in a signature; V, W, X and Y only the
// vectors; M a matrix; the others are types. "3" lines need GLSL ES 3.00.
const builtinTable = `
T radians T|T degrees T|T sin T|T cos T|T tan T|T asin T|T acos T|T atan T T|T atan T
3 T sinh T|T cosh T|T tanh T|T asinh T|T acosh T|T atanh T
T pow T T|T exp T|T log T|T exp2 T|T log2 T|T sqrt T|T inversesqrt T
T abs T|T sign T|T floor T|T ceil T|T fract T
3 I abs I|I sign I|T trunc T|T round T|T roundEven T
T mod T T|T mod T float
3 T modf T T
T min T T|T min T float|T max T T|T max T float|T clamp T T T|T clamp T float float
3 I min I I|I min I int|I max I I|I max I int|I clamp I I I|I clamp I int int
3 U min U U|U min U uint|U max U U|U max U uint|U clamp U U U|U clamp U uint uint
T mix T T T|T mix T T float|T step T T|T step float T|T smoothstep T T T|T smoothstep float float T
3 T mix T T B|B isnan T|B isinf T
3 I floatBitsToInt T|U floatBitsToUint T|T intBitsToFloat I|T uintBitsToFloat U
3 uint packSnorm2x16 vec2|vec2 unpackSnorm2x16 uint|uint packUnorm2x16 vec2|vec2 unpackUnorm2x16 uint|uint packHalf2x16 vec2|vec2 unpackHalf2x16 uint
float length T|float distance T T|float dot T T|vec3 cross vec3 vec3|T normalize T
T faceforward T T T|T reflect T T|T refract T T float
M matrixCompMult M M
3 float determinant M|M inverse M
Y lessThan V V|Y lessThan W W|Y lessThanEqual V V|Y lessThanEqual W W
Y greaterThan V V|Y greaterThan W W|Y greaterThanEqual V V|Y greaterThanEqual W W
Y equal V V|Y equal W W|Y equal Y Y|Y notEqual V V|Y notEqual W W|Y notEqual Y Y
3 Y lessThan X X|Y lessThanEqual X X|Y greaterThan X X|Y greaterThanEqual X X|Y equal X X|Y notEqual X X
bool any Y|bool all Y|Y not Y
T dFdx T|T dFdy T|T fwidth T
`

type signature struct {
	es3    bool
	result string
	params []string
}

var builtins = sync.OnceValue(func() map[string][]signature {
	m := map[string][]signature{"outerProduct": nil, "transpose": nil}
	for line := range strings.Lines(builtinTable) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		rest, es3 := strings.CutPrefix(line, "3 ")
		for s := range strings.SplitSeq(rest, "|") {
			f := strings.Fields(s)
			m[f[1]] = append(m[f[1]], signature{es3, f[0], f[2:]})
		}
	}
	return m
})

// match returns the signature's result type for arguments, or nil.
func (s signature) match(args []Expr) *Type {
	if len(args) != len(s.params) {
		return nil
	}
	n, mat := 0, (*Type)(nil)
	kinds := map[string]Basic{"T": Float, "I": Int, "U": Uint, "B": Bool, "V": Float, "W": Int, "X": Uint, "Y": Bool}
	for i, p := range s.params {
		t := args[i].Type()
		if b, ok := kinds[p]; ok {
			if t.Basic != b || t.Matrix() || p >= "V" && t.Rows == 1 || n != 0 && t.Rows != n {
				return nil
			}
			n = t.Rows
		} else if p == "M" {
			if !t.Matrix() || mat != nil && t != mat {
				return nil
			}
			mat = t
		} else if typeNames[p] != t {
			return nil
		}
	}
	if b, ok := kinds[s.result]; ok {
		return vectors[b][n]
	}
	if s.result == "M" {
		return mat
	}
	return typeNames[s.result]
}

// builtin resolves a call of a function of the language. known is false
// when there is none with the name.
func (p *parser) builtin(name string, args []Expr) (e Expr, known bool) {
	if e, known = p.texture(name, args); known {
		return e, true
	}
	sigs, ok := builtins()[name]
	if !ok || p.version < 300 && (len(sigs) == 0 || sigs[0].es3 && len(sigs) == 1) {
		return nil, false
	}
	if strings.HasPrefix(name, "dFd") || name == "fwidth" {
		if !p.fragment || p.version < 300 && !p.pp.on["GL_OES_standard_derivatives"] {
			return nil, false
		}
	}
	var t *Type
	switch {
	case name == "outerProduct":
		if len(args) == 2 {
			if a, b := args[0].Type(), args[1].Type(); a.Vector() && b.Vector() && a.Basic == Float && b.Basic == Float {
				t = matrices[b.Rows][a.Rows]
			}
		}
	case name == "transpose":
		if len(args) == 1 && args[0].Type().Matrix() {
			t = matrices[args[0].Type().Rows][args[0].Type().Cols]
		}
	default:
		for _, s := range sigs {
			if s.es3 && p.version < 300 {
				continue
			}
			if t = s.match(args); t != nil {
				break
			}
		}
		if t != nil && t.Matrix() && name != "matrixCompMult" && t.Cols != t.Rows {
			t = nil
		}
		if name == "determinant" && t != nil && args[0].Type().Cols != args[0].Type().Rows {
			t = nil
		}
	}
	if t == nil {
		return nil, false
	}
	if name == "modf" {
		p.assignable(args[1], "modf")
	}
	return fold(&Builtin{Name: name, Args: args, T: t}), true
}

func (p *parser) isBuiltin(name string, args []Expr) bool {
	_, known := p.builtin(name, args)
	return known
}

// texture resolves a call that samples a texture.
func (p *parser) texture(name string, args []Expr) (Expr, bool) {
	if !strings.HasPrefix(name, "tex") {
		return nil, false
	}
	e := &Texture{}
	rest := name
	var wantDim = -1
	if p.version < 300 {
		ext := strings.HasSuffix(rest, "EXT")
		rest = strings.TrimSuffix(rest, "EXT")
		switch {
		case strings.HasPrefix(rest, "texture2D"):
			rest, wantDim = rest[9:], int(Dim2D)
		case strings.HasPrefix(rest, "textureCube"):
			rest, wantDim = rest[11:], int(DimCube)
		default:
			return nil, false
		}
		if wantDim == int(Dim2D) {
			rest, e.Proj = strings.CutPrefix(rest, "Proj")
		}
		lod := rest == "Lod" || rest == "Grad"
		if lod && ext != p.fragment || ext && (!lod || !p.pp.on["GL_EXT_shader_texture_lod"]) || rest == "Grad" && !ext {
			return nil, false
		}
	} else {
		switch {
		case strings.HasPrefix(rest, "texelFetch"):
			rest, e.How = rest[10:], SampleFetch
		case rest == "textureSize":
			rest, e.How = "", SampleSize
		case strings.HasPrefix(rest, "texture"):
			rest, e.Proj = strings.CutPrefix(rest[7:], "Proj")
		default:
			return nil, false
		}
	}
	rest, offset := strings.CutSuffix(rest, "Offset")
	switch {
	case rest == "Lod" && e.How == SampleImplicit:
		e.How = SampleLod
	case rest == "Grad" && e.How == SampleImplicit:
		e.How = SampleGrad
	case rest != "":
		return nil, false
	}
	if len(args) == 0 || args[0].Type().Basic != Sampler {
		return nil, false
	}
	s := args[0].Type()
	e.Sampler = args[0]
	args = args[1:]
	dim := s.Dim
	if dim == DimExternal {
		if p.version >= 300 && !p.pp.on["GL_OES_EGL_image_external_essl3"] {
			return nil, false
		}
		dim = Dim2D
	}
	if wantDim >= 0 && int(dim) != wantDim {
		return nil, false
	}
	next := func(t *Type) Expr {
		if len(args) == 0 || t != nil && args[0].Type() != t {
			return nil
		}
		a := args[0]
		args = args[1:]
		return a
	}
	n := map[Dim]int{Dim2D: 2, DimCube: 3, Dim3D: 3, Dim2DArray: 3}[dim]
	space := n // of the derivatives and offsets
	if dim == Dim2DArray {
		space = 2
	}
	if e.How == SampleSize {
		size := n
		if dim == DimCube {
			size = 2
		}
		e.T = vectors[Int][size]
		if e.Lod = next(intType); e.Lod == nil || len(args) > 0 {
			return nil, false
		}
		return e, true
	}
	e.T = vectors[s.Of][4]
	kind := Float
	if e.How == SampleFetch {
		kind = Int
		if dim == DimCube || s.Shadow {
			return nil, false
		}
	}
	if s.Shadow {
		e.T = floatType
		if n++; e.Proj && dim == Dim2D {
			n = 4
		}
	}
	switch {
	case len(args) == 0:
		return nil, false
	case e.Proj:
		if dim == DimCube || dim == Dim2DArray {
			return nil, false
		}
		t := args[0].Type()
		if t.Basic != Float || t.Matrix() || t.Rows != 4 && (s.Shadow || t.Rows != n+1) {
			return nil, false
		}
		e.Coord = next(nil)
	default:
		if e.Coord = next(vectors[kind][n]); e.Coord == nil {
			return nil, false
		}
	}
	switch e.How {
	case SampleLod:
		if dim == Dim2DArray && s.Shadow || dim == DimCube && s.Shadow {
			return nil, false
		}
		e.Lod = next(floatType)
	case SampleFetch:
		e.Lod = next(intType)
	case SampleGrad:
		e.Dx = next(vectors[Float][space])
		if e.Dy = next(vectors[Float][space]); e.Dx == nil || e.Dy == nil {
			return nil, false
		}
	}
	if (e.How == SampleLod || e.How == SampleFetch) && e.Lod == nil {
		return nil, false
	}
	if offset {
		if dim == DimCube || dim == Dim2DArray && s.Shadow {
			return nil, false
		}
		o := next(vectors[Int][space])
		if o == nil {
			return nil, false
		}
		l, ok := o.(*Lit)
		if !ok {
			p.fail(name, "Texture offset must be a constant expression")
		}
		for _, v := range l.V {
			if int32(v) < -8 || int32(v) > 7 {
				p.fail(name, "Texture offset value out of valid range")
			}
			e.Offset = append(e.Offset, int(int32(v)))
		}
	}
	if len(args) == 1 && e.How == SampleImplicit && p.fragment && !(dim == Dim2DArray && s.Shadow) {
		e.How = SampleBias
		if e.Lod = next(floatType); e.Lod == nil {
			return nil, false
		}
	}
	if len(args) > 0 {
		return nil, false
	}
	if !p.fragment && e.How == SampleImplicit {
		e.How, e.Lod = SampleLod, &Lit{floatType, []uint32{0}} // no derivatives there
	}
	return e, true
}
