package webgl

// Format is how a texture's texels are stored, as drivers know it. Formats
// GPUs don't have (three components, luminance) become others with a
// swizzle.
type Format uint8

const (
	R8 Format = iota
	RG8
	RGBA8
	SRGB8A8
	R8Snorm
	RG8Snorm
	RGBA8Snorm
	RGB10A2
	R16F
	RG16F
	RGBA16F
	RG11B10F
	RGB9E5
	R32F
	RG32F
	RGBA32F
	R8I
	RG8I
	RGBA8I
	R8UI
	RG8UI
	RGBA8UI
	R16I
	RG16I
	RGBA16I
	R16UI
	RG16UI
	RGBA16UI
	R32I
	RG32I
	RGBA32I
	R32UI
	RG32UI
	RGBA32UI
	RGB10A2UI
	Depth16
	Depth24 // four bytes: the value in the low three
	Depth32F
	Depth24Stencil8  // four bytes: the stencil in the lowest
	Depth32FStencil8 // eight bytes: the float, then the stencil in the first of four
	Stencil8
)

// FormatInfo describes a format.
type FormatInfo struct {
	Bytes          int // of a texel
	Comps          int
	Class          FormatClass
	Depth, Stencil bool
}

// FormatClass is what a shader reads from a format or writes to it.
type FormatClass uint8

const (
	ClassFloat FormatClass = iota // normalized numbers too
	ClassInt
	ClassUint
)

var formats = [...]FormatInfo{
	R8: {1, 1, ClassFloat, false, false}, RG8: {2, 2, ClassFloat, false, false}, RGBA8: {4, 4, ClassFloat, false, false}, SRGB8A8: {4, 4, ClassFloat, false, false},
	R8Snorm: {1, 1, ClassFloat, false, false}, RG8Snorm: {2, 2, ClassFloat, false, false}, RGBA8Snorm: {4, 4, ClassFloat, false, false},
	RGB10A2: {4, 4, ClassFloat, false, false}, R16F: {2, 1, ClassFloat, false, false}, RG16F: {4, 2, ClassFloat, false, false}, RGBA16F: {8, 4, ClassFloat, false, false},
	RG11B10F: {4, 3, ClassFloat, false, false}, RGB9E5: {4, 3, ClassFloat, false, false},
	R32F: {4, 1, ClassFloat, false, false}, RG32F: {8, 2, ClassFloat, false, false}, RGBA32F: {16, 4, ClassFloat, false, false},
	R8I: {1, 1, ClassInt, false, false}, RG8I: {2, 2, ClassInt, false, false}, RGBA8I: {4, 4, ClassInt, false, false},
	R8UI: {1, 1, ClassUint, false, false}, RG8UI: {2, 2, ClassUint, false, false}, RGBA8UI: {4, 4, ClassUint, false, false},
	R16I: {2, 1, ClassInt, false, false}, RG16I: {4, 2, ClassInt, false, false}, RGBA16I: {8, 4, ClassInt, false, false},
	R16UI: {2, 1, ClassUint, false, false}, RG16UI: {4, 2, ClassUint, false, false}, RGBA16UI: {8, 4, ClassUint, false, false},
	R32I: {4, 1, ClassInt, false, false}, RG32I: {8, 2, ClassInt, false, false}, RGBA32I: {16, 4, ClassInt, false, false},
	R32UI: {4, 1, ClassUint, false, false}, RG32UI: {8, 2, ClassUint, false, false}, RGBA32UI: {16, 4, ClassUint, false, false},
	RGB10A2UI: {4, 4, ClassUint, false, false},
	Depth16:   {2, 1, ClassFloat, true, false}, Depth24: {4, 1, ClassFloat, true, false}, Depth32F: {4, 1, ClassFloat, true, false},
	Depth24Stencil8: {4, 1, ClassFloat, true, true}, Depth32FStencil8: {8, 1, ClassFloat, true, true}, Stencil8: {1, 1, ClassUint, false, true},
}

func (f Format) Info() FormatInfo { return formats[f] }
