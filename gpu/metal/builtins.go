package metal

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/gpu/shader"
)

var comparisons = map[string]string{
	"lessThan": "<", "lessThanEqual": "<=", "greaterThan": ">", "greaterThanEqual": ">=", "equal": "==", "notEqual": "!=",
}

func (e *emitter) builtin(v *shader.Builtin) string {
	name := v.Name
	switch name {
	case "workgroupUniformLoad":
		e.effects++
		return "([&]() { threadgroup_barrier(mem_flags::mem_threadgroup); auto value = " + e.expr(v.Args[0]) + "; threadgroup_barrier(mem_flags::mem_threadgroup); return value; }())"
	case "workgroupBarrier":
		return "threadgroup_barrier(mem_flags::mem_threadgroup)"
	case "storageBarrier":
		return "threadgroup_barrier(mem_flags::mem_device)"
	case "textureBarrier":
		return "threadgroup_barrier(mem_flags::mem_texture)"
	case "textureStore":
		return e.storeImage(v)
	}
	if strings.HasPrefix(name, "atomic") {
		return e.atomic(v)
	}
	if name == "modf" {
		return e.call(name, v.Args, []*shader.Var{{In: true}, {Out: true}}, v.T)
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
		if a.Basic == shader.Int {
			return e.typ(a) + "(abs(" + x + "))"
		}
	case "sign":
		if a.Basic == shader.Int {
			name = "glSign"
		}
	case "mod":
		name = "glMod"
	case "mix":
		if v.Args[2].Type().Basic == shader.Bool {
			name = "select"
		}
	case "bitcast", "floatBitsToInt", "floatBitsToUint", "intBitsToFloat", "uintBitsToFloat":
		name = "as_type<" + e.typ(v.T) + ">"
	case "extractBits", "insertBits":
		name = map[string]string{"extractBits": "wgslExtract", "insertBits": "wgslInsert"}[name] + "<" + e.typ(a) + "," + vector(shader.Uint, a.Rows) + ">"
	case "quantizeToF16":
		half := "half"
		if a.Rows > 1 {
			half += strconv.Itoa(a.Rows)
		}
		return e.typ(a) + "(" + half + "(" + x + "))"
	case "frexp", "wgslModf":
		if name == "wgslModf" {
			name = "modf"
		}
		return "([&]() { " + e.typ(v.T.Struct.Fields[1].Type) + " part; auto f = " + name + "(" + x + ",part); return " + e.typ(v.T) + "{f,part}; }())"
	case "countOneBits":
		name = "popcount"
	case "countLeadingZeros":
		name = "clz"
	case "countTrailingZeros":
		name = "ctz"
	case "reverseBits":
		name = "reverse_bits"
	case "firstLeadingBit", "firstTrailingBit":
		typ := e.typ(a)
		u := vector(shader.Uint, a.Rows)
		bits := u + "(" + x + ")"
		op := "select(ctz(b), " + u + "(~0u), b == 0u)"
		if name == "firstLeadingBit" {
			if a.Basic == shader.Int {
				op = "31u - clz(b ^ (0u - (b >> 31u)))"
			} else {
				op = "31u - clz(b)"
			}
		}
		return "([&]() { auto b = " + bits + "; return " + typ + "(" + op + "); }())"
	case "dot4I8Packed", "dot4U8Packed":
		wide, narrow := "int4", "char4"
		if name == "dot4U8Packed" {
			wide, narrow = "uint4", "uchar4"
		}
		cast := func(x string) string { return wide + "(as_type<" + narrow + ">(" + x + "))" }
		return "([&]() { auto products = " + cast(x) + " * " + cast(args[1]) + "; return products.x + products.y + products.z + products.w; }())"
	case "pack4xI8", "pack4xU8", "pack4xI8Clamp", "pack4xU8Clamp", "pack4x8unorm", "pack4x8snorm":
		switch name {
		case "pack4xI8Clamp":
			x = "clamp(" + x + ", -128, 127)"
		case "pack4xU8Clamp":
			x = "min(" + x + ", 255u)"
		case "pack4x8unorm":
			x = "floor(saturate(" + x + ")*255.0f+0.5f)"
		case "pack4x8snorm":
			x = "int4(floor(clamp(" + x + ",-1.0f,1.0f)*127.0f+0.5f))"
		}
		return "as_type<uint>(uchar4(" + x + "))"
	case "unpack4xI8":
		return "int4(as_type<char4>(" + x + "))"
	case "unpack4xU8":
		return "uint4(as_type<uchar4>(" + x + "))"
	case "unpack4x8unorm":
		return "(float4(as_type<uchar4>(" + x + ")) / 255.0f)"
	case "unpack4x8snorm":
		return "max(float4(as_type<char4>(" + x + ")) / 127.0f, -1.0f)"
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
		if a.Basic != shader.Float {
			sum := "p.x"
			for i := 1; i < a.Rows; i++ {
				sum += " + p." + string("xyzw"[i])
			}
			return "([&]() { auto p = " + x + " * " + args[1] + "; return " + sum + "; }())"
		}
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
func (e *emitter) inverse(t *shader.Type) string {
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
				det = "determinant(" + e.aggregate(shader.MatrixType(t.Cols-1, t.Rows-1), minor) + ")"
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

func (e *emitter) texture(v *shader.Texture) string {
	t := v.Sampler.Type()
	dim := t.Dim
	if dim == shader.DimExternal {
		dim = shader.Dim2D
	}
	n := 2
	if dim.Cube() || dim == shader.Dim3D {
		n = 3
	}
	var code strings.Builder
	fmt.Fprintf(&code, "([&]() { auto binding = %s; ", e.expr(v.Sampler))
	if v.Lod != nil {
		fmt.Fprintf(&code, "auto lod = %s; ", e.expr(v.Lod))
	}
	if t.Multisampled {
		typ := e.typ(v.T)
		if v.How == shader.SampleSize {
			return code.String() + "return " + typ + "(binding.image.get_width(), binding.image.get_height()); }())"
		}
		// For multisampled loads Lod carries the sample index.
		fmt.Fprintf(&code, "uint2 p=uint2(%s); if (p.x >= binding.image.get_width() || p.y >= binding.image.get_height() || uint(lod) >= binding.image.get_num_samples()) return %s(0); ", e.expr(v.Coord), typ)
		return code.String() + "return binding.image.read(p, uint(lod)); }())"
	}
	if v.How == shader.SampleSize {
		fmt.Fprintf(&code, "if (!binding.complete) return %s(0); lod = clamp(lod, 0, int(binding.image.get_num_mip_levels()) - 1); ", e.typ(v.T))
		size := "binding.image.get_width(uint(lod)), binding.image.get_height(uint(lod))"
		switch dim {
		case shader.Dim2DArray, shader.DimCubeArray:
			size += ", binding.image.get_array_size()"
		case shader.Dim3D:
			size += ", binding.image.get_depth(uint(lod))"
		}
		return code.String() + "return " + e.typ(v.T) + "(" + size + "); }())"
	}
	fmt.Fprintf(&code, "auto coord = %s; ", e.expr(v.Coord))
	c := "coord." + "xyz"[:n]
	ref := "coord.z"
	if dim == shader.Dim2DArray || dim.Cube() {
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
		offset = vector(shader.Int, n) + "(" + strings.Join(parts, ", ") + ")"
	}
	method := "sample"
	args := []string{"binding.state", c}
	if v.How == shader.SampleFetch {
		method = "read"
		// Metal reads must be in range, including the mip level and the
		// array layer. An incomplete binding reads opaque black everywhere.
		typ := e.typ(v.T)
		fmt.Fprintf(&code, "if (!binding.complete) return %s(0,0,0,1); ", typ)
		fmt.Fprintf(&code, "if (uint(lod) >= binding.image.get_num_mip_levels()) return %s(0); ", typ)
		ut := vector(shader.Uint, n)
		c = ut + "(" + c + ")"
		if offset != "" {
			c += " + " + ut + "(" + offset + ")"
			offset = ""
		}
		fmt.Fprintf(&code, "auto pos = %s; ", c)
		check := "pos.x >= binding.image.get_width(uint(lod)) || pos.y >= binding.image.get_height(uint(lod))"
		switch dim {
		case shader.Dim2DArray:
			check += " || uint(coord.z) >= binding.image.get_array_size()"
		case shader.Dim3D:
			check += " || pos.z >= binding.image.get_depth(uint(lod))"
		}
		fmt.Fprintf(&code, "if (%s) return %s(0); ", check, typ)
		args = []string{"pos"}
	}
	if dim == shader.Dim2DArray || dim == shader.DimCubeArray {
		component := "coord.z"
		if dim == shader.DimCubeArray {
			component = "coord.w"
		}
		layer := "uint(coord.z)"
		if v.How != shader.SampleFetch {
			layer = "uint(clamp(floor(" + component + " + 0.5f), 0.0f, float(binding.image.get_array_size()-1u)))"
		}
		args = append(args, layer)
	}
	if t.Shadow {
		if v.Compare != nil {
			ref = e.expr(v.Compare)
		}
		method = "sample_compare"
		args = append(args, ref)
	}
	switch v.How {
	case shader.SampleGather:
		if t.Shadow {
			method = "gather_compare"
		} else {
			method = "gather"
			if !dim.Cube() {
				if offset == "" {
					offset = "int2(0)"
				}
				args = append(args, offset)
				offset = ""
			}
			args = append(args, "component::"+string("xyzw"[v.Component]))
		}
	case shader.SampleFetch:
		args = append(args, "uint(lod)")
	case shader.SampleBias:
		args = append(args, "bias(lod)")
	case shader.SampleLod:
		args = append(args, "level(lod)")
	case shader.SampleGrad:
		grad := "gradient2d"
		if dim.Cube() {
			grad = "gradientcube"
		}
		if dim == shader.Dim3D {
			grad = "gradient3d"
		}
		args = append(args, grad+"("+e.expr(v.Dx)+", "+e.expr(v.Dy)+")")
	}
	if offset != "" {
		args = append(args, offset)
	}
	return code.String() + "return binding.image." + method + "(" + strings.Join(args, ", ") + "); }())"
}
