package metal

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/webgl/glsl"
)

var comparisons = map[string]string{
	"lessThan": "<", "lessThanEqual": "<=", "greaterThan": ">", "greaterThanEqual": ">=", "equal": "==", "notEqual": "!=",
}

func (e *emitter) builtin(v *glsl.Builtin) string {
	name := v.Name
	if name == "modf" {
		return e.call(name, v.Args, []*glsl.Var{{In: true}, {Out: true}}, v.T)
	}
	var args []string
	for _, a := range v.Args {
		args = append(args, e.expr(a))
	}
	x, a := args[0], v.Args[0].Type()
	if op := comparisons[name]; op != "" {
		return "(" + x + " " + op + " " + args[1] + ")"
	}
	switch name {
	case "atan":
		if len(args) == 2 {
			name = "atan2"
		}
	case "radians":
		return "(" + x + " * 0.017453292519943295f)"
	case "degrees":
		return "(" + x + " * 57.29577951308232f)"
	case "inversesqrt":
		name = "rsqrt"
	case "roundEven":
		name = "rint"
	case "abs":
		if a.Basic == glsl.Int {
			return e.typ(a) + "(abs(" + x + "))"
		}
	case "sign":
		if a.Basic == glsl.Int {
			name = "glSign"
		}
	case "mod":
		name = "glMod"
	case "mix":
		if v.Args[2].Type().Basic == glsl.Bool {
			name = "select"
		}
	case "floatBitsToInt", "floatBitsToUint", "intBitsToFloat", "uintBitsToFloat":
		name = "as_type<" + e.typ(v.T) + ">"
	case "packHalf2x16":
		return "as_type<uint>(half2(" + x + "))"
	case "unpackHalf2x16":
		return "float2(as_type<half2>(" + x + "))"
	case "packSnorm2x16":
		name = "pack_float_to_snorm2x16"
	case "unpackSnorm2x16":
		name = "unpack_snorm2x16_to_float"
	case "packUnorm2x16":
		name = "pack_float_to_unorm2x16"
	case "unpackUnorm2x16":
		name = "unpack_unorm2x16_to_float"
	case "length":
		if a.Scalar() {
			name = "abs"
		}
	case "distance":
		if a.Scalar() {
			return "abs(" + x + " - " + args[1] + ")"
		}
	case "dot":
		if a.Scalar() {
			return "(" + x + " * " + args[1] + ")"
		}
	case "normalize":
		if a.Scalar() {
			name = "glNormalize"
		}
	case "faceforward":
		if a.Scalar() {
			return "(" + x + " * (" + args[2] + " * " + args[1] + " < 0.0f ? 1.0f : -1.0f))"
		}
	case "reflect":
		if a.Scalar() {
			return "([&]() { float i = " + x + ", n = " + args[1] + "; return i-2.0f*n*i*n; }())"
		}
	case "refract":
		if a.Scalar() {
			name = "glRefract"
		}
	case "matrixCompMult":
		return e.matrixOp("*", x, args[1], a, v.Args[1].Type(), v.T)
	case "outerProduct":
		var cols []string
		for i := range v.T.Cols {
			cols = append(cols, fmt.Sprintf("a*b[%d]", i))
		}
		return "([&]() { auto a = " + x + "; auto b = " + args[1] + "; return " + e.typ(v.T) + "(" + strings.Join(cols, ", ") + "); }())"
	case "inverse":
		name = e.inverse(v.T)
	case "not":
		return "(!" + x + ")"
	case "dFdx":
		name = "glDx"
	case "dFdy":
		name = "glDy"
	case "fwidth":
		name = "glWidth"
	}
	return name + "(" + strings.Join(args, ", ") + ")"
}

// MSL has determinant and transpose but no inverse. Emit the adjugate of
// the requested size once. The only possible sizes here are 2, 3 and 4.
func (e *emitter) inverse(t *glsl.Type) string {
	fn := e.prefix + "Inverse" + strconv.Itoa(t.Cols)
	if e.helpers[fn] {
		return fn
	}
	e.helpers[fn] = true
	var cofactors []string
	for i := range t.Cols {
		for j := range t.Rows {
			var minor []string
			for c := range t.Cols {
				if c == j {
					continue
				}
				for r := range t.Rows {
					if r != i {
						minor = append(minor, fmt.Sprintf("m[%d][%d]", c, r))
					}
				}
			}
			det := minor[0]
			if t.Cols > 2 {
				det = "determinant(" + e.aggregate(glsl.MatrixType(t.Cols-1, t.Rows-1), minor) + ")"
			}
			if (i+j)%2 != 0 {
				det = "-" + det
			}
			cofactors = append(cofactors, det)
		}
	}
	fmt.Fprintf(&e.decl, "inline %s %s(%s m) { return %s * (1.0f / determinant(m)); }\n", e.typ(t), fn, e.typ(t), e.aggregate(t, cofactors))
	return fn
}

func (e *emitter) texture(v *glsl.Texture) string {
	t := v.Sampler.Type()
	dim := t.Dim
	if dim == glsl.DimExternal {
		dim = glsl.Dim2D
	}
	n := 2
	if dim == glsl.DimCube || dim == glsl.Dim3D {
		n = 3
	}
	var code strings.Builder
	fmt.Fprintf(&code, "([&]() { auto binding = %s; ", e.expr(v.Sampler))
	if v.Lod != nil {
		fmt.Fprintf(&code, "auto lod = %s; ", e.expr(v.Lod))
	}
	if v.How == glsl.SampleSize {
		fmt.Fprintf(&code, "if (!binding.complete) return %s(0); lod = clamp(lod, 0, int(binding.image.get_num_mip_levels()) - 1); ", e.typ(v.T))
		size := "binding.image.get_width(uint(lod)), binding.image.get_height(uint(lod))"
		switch dim {
		case glsl.Dim2DArray:
			size += ", binding.image.get_array_size()"
		case glsl.Dim3D:
			size += ", binding.image.get_depth(uint(lod))"
		}
		return code.String() + "return " + e.typ(v.T) + "(" + size + "); }())"
	}
	fmt.Fprintf(&code, "auto coord = %s; ", e.expr(v.Coord))
	c := "coord." + "xyz"[:n]
	ref := "coord.z"
	if dim == glsl.Dim2DArray || dim == glsl.DimCube {
		ref = "coord.w"
	}
	if v.Proj {
		divisor := "coord." + string("xyzw"[v.Coord.Type().Rows-1])
		c = "(" + c + " / " + divisor + ")"
		ref = "(" + ref + " / " + divisor + ")"
	}
	offset := ""
	if len(v.Offset) > 0 {
		var parts []string
		for _, o := range v.Offset {
			parts = append(parts, strconv.Itoa(o))
		}
		offset = vector(glsl.Int, n) + "(" + strings.Join(parts, ", ") + ")"
	}
	method := "sample"
	args := []string{"binding.state", c}
	if v.How == glsl.SampleFetch {
		method = "read"
		// Metal reads must be in range, including the mip level and the
		// array layer. An incomplete binding reads opaque black everywhere.
		typ := e.typ(v.T)
		fmt.Fprintf(&code, "if (!binding.complete) return %s(0,0,0,1); ", typ)
		fmt.Fprintf(&code, "if (uint(lod) >= binding.image.get_num_mip_levels()) return %s(0); ", typ)
		ut := vector(glsl.Uint, n)
		c = ut + "(" + c + ")"
		if offset != "" {
			c += " + " + ut + "(" + offset + ")"
			offset = ""
		}
		fmt.Fprintf(&code, "auto pos = %s; ", c)
		check := "pos.x >= binding.image.get_width(uint(lod)) || pos.y >= binding.image.get_height(uint(lod))"
		switch dim {
		case glsl.Dim2DArray:
			check += " || uint(coord.z) >= binding.image.get_array_size()"
		case glsl.Dim3D:
			check += " || pos.z >= binding.image.get_depth(uint(lod))"
		}
		fmt.Fprintf(&code, "if (%s) return %s(0); ", check, typ)
		args = []string{"pos"}
	}
	if dim == glsl.Dim2DArray {
		layer := "uint(coord.z)"
		if v.How != glsl.SampleFetch {
			layer = "uint(clamp(floor(coord.z + 0.5f), 0.0f, float(binding.image.get_array_size()-1u)))"
		}
		args = append(args, layer)
	}
	if t.Shadow {
		method = "sample_compare"
		args = append(args, ref)
	}
	switch v.How {
	case glsl.SampleFetch:
		args = append(args, "uint(lod)")
	case glsl.SampleBias:
		args = append(args, "bias(lod)")
	case glsl.SampleLod:
		args = append(args, "level(lod)")
	case glsl.SampleGrad:
		grad := "gradient2d"
		if dim == glsl.DimCube {
			grad = "gradientcube"
		}
		if dim == glsl.Dim3D {
			grad = "gradient3d"
		}
		args = append(args, grad+"("+e.expr(v.Dx)+", "+e.expr(v.Dy)+")")
	}
	if offset != "" {
		args = append(args, offset)
	}
	return code.String() + "return binding.image." + method + "(" + strings.Join(args, ", ") + "); }())"
}
