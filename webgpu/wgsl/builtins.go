package wgsl

import (
	"strings"

	"github.com/adrianliechti/scout/gpu/shader"
)

var builtinNames = map[string]string{
	"inverseSqrt": "inversesqrt", "atan2": "atan", "faceForward": "faceforward", "round": "roundEven",
	"dpdx": "dFdx", "dpdxCoarse": "dFdx", "dpdxFine": "dFdx", "dpdy": "dFdy", "dpdyCoarse": "dFdy", "dpdyFine": "dFdy",
	"fwidthCoarse": "fwidth", "fwidthFine": "fwidth",
	"pack2x16float": "packHalf2x16", "unpack2x16float": "unpackHalf2x16",
	"pack2x16snorm": "packSnorm2x16", "unpack2x16snorm": "unpackSnorm2x16",
	"pack2x16unorm": "packUnorm2x16", "unpack2x16unorm": "unpackUnorm2x16",
}

// Some WGSL builtins return a structure that can only be named through
// type inference. Keep a single type for each overload within the module.
func (p *parser) result(name, first, second string, a, b *shader.Type) *shader.Type {
	if p.results == nil {
		p.results = map[string]*shader.Type{}
	}
	key := "__" + name + "_" + a.String()
	if t := p.results[key]; t != nil {
		return t
	}
	x, y := p.layout(a), p.layout(b)
	off := align(x.size, y.align)
	t := shader.StructType(&shader.Struct{Name: key, Fields: []shader.Field{
		{Name: first, Type: a}, {Name: second, Type: b, Offset: off},
	}})
	n := max(x.align, y.align)
	p.layouts[t] = &layout{size: align(off+y.size, n), align: n, fields: make([]attributes, 2)}
	p.results[key] = t
	return t
}

func (p *parser) builtin(name string, args []shader.Expr) shader.Expr {
	count := func(n int) {
		if len(args) != n {
			p.fail("%s takes %d arguments", name, n)
		}
	}
	if strings.HasPrefix(name, "texture") && name != "textureBarrier" {
		if p.fn == nil {
			p.fail("texture operation outside a function")
		}
		return p.texture(name, args)
	}
	call := func(t *shader.Type) shader.Expr { return shader.Fold(&shader.Builtin{Name: name, Args: args, T: t}) }
	switch name {
	case "dpdx", "dpdxCoarse", "dpdxFine", "dpdy", "dpdyCoarse", "dpdyFine", "fwidth", "fwidthCoarse", "fwidthFine":
		count(1)
		if p.fn == nil {
			p.fail("derivative outside a function")
		}
		p.fn.derivatives = true
	case "all", "any":
		count(1)
		if args[0].Type() == boolType {
			return args[0]
		}
	case "abs":
		count(1)
		if args[0].Type().Basic == shader.Uint {
			return args[0]
		}
	case "dot":
		count(2)
		args[0], args[1] = p.match(args[0], args[1])
		t := args[0].Type()
		if !t.Vector() || t != args[1].Type() {
			p.fail("expected vectors of the same type")
		}
		if integer(t) {
			return call(shader.VectorType(t.Basic, 1))
		}
	case "extractBits", "insertBits":
		n := 1
		if name == "insertBits" {
			n++
		}
		count(n + 2)
		if n == 2 {
			args[0], args[1] = p.match(args[0], args[1])
		}
		t := args[0].Type()
		if !integer(t) || n == 2 && args[1].Type() != t {
			p.fail("expected integers of the same type")
		}
		args[n], args[n+1] = p.coerce(args[n], uintType), p.coerce(args[n+1], uintType)
		if off, ok := args[n].(*shader.Lit); ok {
			if cnt, ok := args[n+1].(*shader.Lit); ok && uint64(off.V[0])+uint64(cnt.V[0]) > 32 {
				p.fail("bit field exceeds 32 bits")
			}
		}
		return call(t)
	case "frexp", "modf", "ldexp", "quantizeToF16":
		if name == "ldexp" {
			count(2)
		} else {
			count(1)
		}
		x := p.materialize(args[0], shader.Float)
		t := x.Type()
		if t.Basic != shader.Float || t.Matrix() {
			p.fail("expected a float scalar or vector")
		}
		args[0] = x
		it := shader.VectorType(shader.Int, t.Rows)
		switch name {
		case "modf":
			name = "wgslModf"
			return call(p.result(name, "fract", "whole", t, t))
		case "frexp":
			return call(p.result(name, "fract", "exp", t, it))
		case "ldexp":
			args[1] = p.coerce(args[1], it)
		}
		return call(t)
	case "dot4I8Packed", "dot4U8Packed":
		count(2)
		args[0], args[1] = p.coerce(args[0], uintType), p.coerce(args[1], uintType)
		if name == "dot4I8Packed" {
			return call(intType)
		}
		return call(uintType)
	case "pack4xI8", "pack4xU8", "pack4xI8Clamp", "pack4xU8Clamp", "pack4x8unorm", "pack4x8snorm":
		count(1)
		kind := shader.Uint
		if strings.HasPrefix(name, "pack4xI8") {
			kind = shader.Int
		}
		if strings.HasPrefix(name, "pack4x8") {
			kind = shader.Float
		}
		args[0] = p.coerce(args[0], shader.VectorType(kind, 4))
		return call(uintType)
	case "unpack4xI8", "unpack4xU8", "unpack4x8unorm", "unpack4x8snorm":
		count(1)
		args[0] = p.coerce(args[0], uintType)
		kind := shader.Uint
		if name == "unpack4xI8" {
			kind = shader.Int
		}
		if strings.HasPrefix(name, "unpack4x8") {
			kind = shader.Float
		}
		return call(shader.VectorType(kind, 4))
	case "countOneBits", "countLeadingZeros", "countTrailingZeros", "reverseBits", "firstLeadingBit", "firstTrailingBit":
		count(1)
		t := args[0].Type()
		if !integer(t) {
			p.fail("expected integer argument")
		}
		return call(t)
	case "arrayLength":
		count(1)
		if m, ok := args[0].(*shader.Memory); ok {
			return p.length(m)
		}
		p.fail("arrayLength requires a storage buffer array")
	case "workgroupUniformLoad":
		count(1)
		m, ok := args[0].(*shader.Memory)
		if p.fn == nil || !ok || !m.Block.Shared {
			p.fail("workgroupUniformLoad requires a workgroup pointer")
		}
		p.fn.barrier = true
		if m.T == &atomicInt || m.T == &atomicUint {
			args[0] = p.builtin("atomicLoad", []shader.Expr{m})
		} else {
			p.localSize(m.T)
			args[0] = &shader.Memory{Block: m.Block, Offset: m.Offset, Offsets: p.offsets(m.T), T: m.T}
		}
		return &shader.Builtin{Name: name, Args: args, T: args[0].Type()}
	case "workgroupBarrier", "storageBarrier", "textureBarrier":
		count(0)
		if p.fn == nil {
			p.fail("barrier outside a function")
		}
		p.fn.barrier = true
		return &shader.Builtin{Name: name, T: voidType}
	case "atomicLoad", "atomicStore", "atomicAdd", "atomicSub", "atomicMax", "atomicMin", "atomicAnd", "atomicOr", "atomicXor", "atomicExchange", "atomicCompareExchangeWeak":
		switch name {
		case "atomicLoad":
			count(1)
		case "atomicCompareExchangeWeak":
			count(3)
		default:
			count(2)
		}
		m, ok := args[0].(*shader.Memory)
		if !ok || !m.Block.Writable || m.T != &atomicInt && m.T != &atomicUint {
			p.fail("expected a pointer to a writable atomic integer")
		}
		m.Block.Atomic = true
		t := shader.VectorType(m.T.Basic, 1)
		for i := 1; i < len(args); i++ {
			args[i] = p.coerce(args[i], t)
		}
		switch name {
		case "atomicStore":
			t = voidType
		case "atomicCompareExchangeWeak":
			t = p.result(name, "old_value", "exchanged", t, boolType)
		}
		return &shader.Builtin{Name: name, T: t, Args: args}
	case "select":
		count(3)
		x, y := p.match(args[0], args[1])
		m, t := args[2].Type(), x.Type()
		if !t.Same(y.Type()) || (!t.Scalar() && !t.Vector()) || m.Basic != shader.Bool || m != boolType && m.Rows != t.Rows {
			p.fail("invalid select operands")
		}
		if m == boolType {
			return shader.Fold(&shader.Cond{C: args[2], X: y, Y: x})
		}
		return &shader.Builtin{Name: "mix", Args: []shader.Expr{x, y, args[2]}, T: t}
	case "saturate":
		count(1)
		t := floatType
		if args[0].Type().Half {
			t = halfType
		}
		args = append(args, cast(f32(0), t), cast(f32(1), t))
		name = "clamp"
	case "fma":
		count(3)
		return p.op(shader.Add, p.op(shader.Mul, args[0], args[1]), args[2])
	}
	if s := builtinNames[name]; s != "" {
		name = s
	}
	if name == "min" || name == "max" || name == "clamp" || name == "pow" || name == "mix" || name == "step" || name == "smoothstep" || name == "atan" {
		for i := 1; i < len(args); i++ {
			args[0], args[i] = p.match(args[0], args[i])
		}
		for i := 1; i < len(args); i++ {
			args[0], args[i] = p.match(args[0], args[i])
		}
	}
	if e := shader.MathBuiltin(name, args); e != nil {
		return e
	}
	p.fail("unknown function or invalid arguments to %q", name)
	return nil
}

// Handles only exist while checking calls. Each texture operation
// becomes a reference to a combined unit before it reaches a driver.
type handle struct{ *global }

func (h *handle) Type() *shader.Type { return h.v.Type }

type pairKey struct{ image, sampler *global }

func (p *parser) texture(name string, args []shader.Expr) shader.Expr {
	next := func() shader.Expr {
		if len(args) == 0 {
			p.fail("missing argument to %s", name)
		}
		x := args[0]
		args = args[1:]
		return x
	}
	gather := name == "textureGather" || name == "textureGatherCompare"
	component := -1
	if name == "textureGather" && len(args) > 0 {
		if _, isImage := args[0].(*handle); !isImage {
			c, ok := next().(*shader.Lit)
			if !ok || !c.T.Scalar() || !integer(c.T) || c.V[0] > 3 {
				p.fail("expected a constant texture component between 0 and 3")
			}
			component = int(c.V[0])
		}
	}
	image, ok := next().(*handle)
	if !ok || image.r.Kind != "texture" && image.r.Kind != "storageTexture" {
		p.fail("expected texture")
	}
	r := image.r
	key := pairKey{image: image.global}
	var sampler *Resource
	sampling := gather || strings.HasPrefix(name, "textureSample")
	shadow := name == "textureGatherCompare" || name == "textureSampleCompare" || name == "textureSampleCompareLevel"
	if sampling {
		h, ok := next().(*handle)
		if !ok || h.r.Kind != "sampler" && h.r.Kind != "comparison" || shadow != (h.r.Kind == "comparison") || shadow && r.SampleType != "depth" {
			p.fail("expected compatible sampler")
		}
		if r.Kind == "storageTexture" || r.Multisampled || !gather && image.v.Type.Of != shader.Float {
			p.fail("texture cannot be sampled")
		}
		key.sampler, sampler = h.global, h.r
	}
	if name == "textureSample" || name == "textureSampleBias" || name == "textureSampleCompare" {
		p.fn.derivatives = true
	}
	if name == "textureNumSamples" {
		if !r.Multisampled || len(args) != 0 {
			p.fail("expected a multisampled texture")
		}
		// WebGPU supports four samples for every multisampled texture.
		return literal(uintType, 4)
	}
	pair := p.pairs[key]
	if pair == nil {
		t := image.v.Type
		id := "tex_" + r.Slot.id()
		if sampler != nil {
			id += "_" + sampler.Slot.id()
		}
		if shadow {
			t = shader.NamedType(t.String() + "Shadow")
			if t == nil {
				p.fail("invalid comparison texture")
			}
		}
		if r.Kind == "storageTexture" {
			copy := *t
			copy.ImageAccess = r.Access
			t = &copy
		}
		pair = &TexturePair{Unit: &shader.Var{Name: id, Type: t, Storage: shader.Uniform, Used: true}, Texture: r, Sampler: sampler}
		p.pairs[key] = pair
	}
	p.fn.pairs = append(p.fn.pairs, pair)
	x := &shader.Texture{Sampler: &shader.Ref{Var: pair.Unit}, T: shader.VectorType(image.v.Type.Of, 4)}
	dim := image.v.Type.Dim
	array := dim == shader.Dim2DArray || dim == shader.DimCubeArray
	n := 2
	if dim.Cube() || dim == shader.Dim3D {
		n = 3
	}
	if name == "textureNumLevels" {
		if len(args) != 0 || r.Multisampled || r.Kind == "storageTexture" {
			p.fail("expected a mipmapped texture")
		}
		if r.Levels == nil {
			r.Levels = &shader.Var{Name: "mips_" + r.Slot.id(), Type: uintType, Storage: shader.Uniform, Used: true}
		}
		return &shader.Ref{Var: r.Levels}
	}
	if name == "textureDimensions" || name == "textureNumLayers" {
		if len(args) > 1 || len(args) > 0 && (name == "textureNumLayers" || r.Multisampled || r.Kind == "storageTexture") {
			p.fail("invalid level argument to %s", name)
		}
		x.How = shader.SampleSize
		x.Lod = literal(intType, 0)
		if len(args) != 0 {
			x.Lod = p.level(next())
		}
		if array || dim == shader.Dim3D {
			n = 3
		} else {
			n = 2
		}
		x.T = shader.VectorType(shader.Uint, n)
		if name == "textureNumLayers" {
			if !array {
				p.fail("expected array texture")
			}
			return p.member(x, "z")
		}
		if r.Dimension == "1d" {
			return p.member(x, "x")
		}
		if array {
			return p.member(x, "xy")
		}
		return x
	}
	coord := next()
	base := shader.Int
	if sampling {
		base = shader.Float
	}
	if r.Dimension == "1d" {
		// A 1D view is stored as a one-row texture on both drivers.
		if !coord.Type().Scalar() || !numeric(coord.Type()) {
			p.fail("invalid texture coordinate")
		}
		y := literal(intType, 0)
		if sampling {
			y = f32(0.5)
		}
		x.Coord = p.construct("", shader.VectorType(base, 2), []shader.Expr{cast(coord, shader.VectorType(base, 1)), y})
	} else {
		if !coord.Type().Vector() || coord.Type().Rows != n || !numeric(coord.Type()) {
			p.fail("invalid texture coordinates")
		}
		x.Coord = cast(coord, shader.VectorType(base, n))
	}
	if array {
		layer := next()
		if !layer.Type().Scalar() || !integer(layer.Type()) {
			p.fail("expected integer layer")
		}
		n++
		x.Coord = p.construct("", shader.VectorType(base, n), []shader.Expr{x.Coord, cast(layer, shader.VectorType(base, 1))})
	}
	switch name {
	case "textureLoad":
		if dim.Cube() || r.Access == "write" {
			p.fail("cannot load from this texture")
		}
		x.How = shader.SampleFetch
		x.Lod = literal(intType, 0)
		if r.Kind != "storageTexture" {
			x.Lod = p.level(next())
		}
	case "textureStore":
		if r.Kind != "storageTexture" || r.Access == "read" {
			p.fail("expected writable storage texture")
		}
		color := p.coerce(next(), x.T)
		if len(args) != 0 {
			p.fail("too many arguments to textureStore")
		}
		return &shader.Builtin{Name: name, T: voidType, Args: []shader.Expr{x.Sampler, x.Coord, color}}
	case "textureGather", "textureGatherCompare":
		if r.Dimension == "1d" || dim == shader.Dim3D || (r.SampleType == "depth") != (component < 0) {
			p.fail("invalid texture gather arguments")
		}
		x.How, x.Component = shader.SampleGather, max(0, component)
		if shadow {
			x.Compare = p.coerce(next(), floatType)
		}
	case "textureSample", "textureSampleCompare", "textureSampleCompareLevel":
		if shadow {
			x.T = floatType
			x.Compare = p.coerce(next(), floatType)
			if name == "textureSampleCompareLevel" {
				x.How, x.Lod = shader.SampleLod, f32(0)
			}
		}
	case "textureSampleLevel", "textureSampleBias":
		x.How = shader.SampleLod
		if name == "textureSampleBias" {
			x.How = shader.SampleBias
		}
		x.Lod = p.coerce(next(), floatType)
	case "textureSampleGrad":
		if r.Dimension == "1d" {
			p.fail("invalid gradient dimension")
		}
		x.How = shader.SampleGrad
		x.Dx, x.Dy = p.coerce(next(), coord.Type()), p.coerce(next(), coord.Type())
	default:
		p.fail("unsupported texture operation %q", name)
	}
	if len(args) > 0 {
		offset, ok := next().(*shader.Lit)
		if !sampling || !ok || !integer(offset.T) || !offset.T.Vector() || offset.T.Rows != coord.Type().Rows || dim.Cube() {
			p.fail("expected a constant texel offset")
		}
		for _, v := range offset.V {
			if int32(v) < -8 || int32(v) > 7 {
				p.fail("texel offset out of bounds")
			}
			x.Offset = append(x.Offset, int(int32(v)))
		}
	}
	if len(args) > 0 {
		p.fail("too many arguments to %s", name)
	}
	if r.SampleType == "depth" && !shadow && !gather {
		return p.member(x, "x")
	}
	return x
}

func (p *parser) level(e shader.Expr) shader.Expr {
	if !integer(e.Type()) || !e.Type().Scalar() {
		p.fail("expected integer mip level")
	}
	return cast(e, intType)
}
