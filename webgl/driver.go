// Package webgl implements WebGL 1 and 2: the objects, the state and the
// rules of the two contexts (Context), on top of a Driver that draws.
//
// What a page does ends up as calls of a Driver with everything they need,
// checked and complete: a Driver keeps no state of the page's. Package
// webgl/soft is one that draws in software; one for a GPU implements the
// same interfaces, makes its shaders from the checked trees of package
// webgl/glsl, and can share memory with the Buffers' and images' bytes.
package webgl

import "github.com/adrianliechti/scout/webgl/glsl"

// Driver draws. Its methods, and those of what it makes, are called from
// one goroutine at a time.
//
// Rows of images go from the bottom to the top, as in GL.
type Driver interface {
	Info() Info
	NewBuffer() Buffer
	NewTexture(TextureDesc) (Texture, error)
	// NewProgram makes a program from two linked shaders.
	NewProgram(*glsl.Program) (Program, error)

	Draw(*Draw)
	Clear(*Clear)
	// Blit copies between targets, scaled, and resolves samples.
	Blit(*Blit)
	// Read copies pixels of a surface, in the layout of its format.
	Read(from Surface, r Rect, to []byte)
	// Copy copies texels between textures of the same format.
	Copy(to Surface, x, y int, from Surface, r Rect)
	// Mipmaps computes the levels after base, up to last.
	Mipmaps(t Texture, base, last int)
	// Flush starts what was asked for, Finish also waits for its end.
	Flush()
	Finish()
	// Close frees everything. It can come from another goroutine, when
	// nothing uses the driver any more, and more than once.
	Close()
}

// A LaterReader is a driver that can read while more is drawn (optional).
type LaterReader interface {
	// ReadLater starts what Read does. The function that it returns waits for
	// the end and gives the pixels to use, which has to be done with them when
	// it returns. It is to be called once, on any goroutine, and may be after
	// Close. ReadLater returns nil where only Read will do.
	ReadLater(from Surface, r Rect) func(use func(pix []byte)) error
}

// Info describes a driver.
type Info struct {
	Name     string // of the renderer
	Vendor   string
	Software bool
	Limits   Limits
}

type Limits struct {
	TextureSize, CubeSize, Texture3DSize, ArrayLayers int
	RenderbufferSize                                  int
	Viewport                                          int
	Samples                                           int
	Anisotropy                                        int
	PointSize, LineWidth                              float32
	SubpixelBits                                      int
	Shaders                                           glsl.Limits
}

// Buffer is memory for vertices, indices and uniforms.
type Buffer interface {
	// Resize makes the buffer n bytes long, with undefined contents.
	Resize(n int)
	Write(at int, data []byte)
	// Bytes returns the contents, once what writes them is done, until the
	// next call of the driver. They must not be changed.
	Bytes() []byte
	Free()
}

type Texture interface {
	// Write sets a box of texels of a level, from rows without gaps in the
	// layout of the format.
	Write(level int, b Box, data []byte)
	Free()
}

type Program interface{ Free() }

// Box is a part of an image; of a cube map or an array, Z is the face or
// layer.
type Box struct{ X, Y, Z, W, H, D int }

type Rect struct{ X, Y, W, H int }

// Kind is what a texture is.
type Kind uint8

const (
	Texture2D Kind = iota
	TextureCube
	Texture3D
	Texture2DArray
)

// TextureDesc describes a texture, or a renderbuffer.
type TextureDesc struct {
	Kind    Kind
	Format  Format
	W, H, D int // D: of a 3D texture its depth, of an array its layers
	Levels  int
	Samples int // more than 1: for drawing to only
	// Swizzle maps the four components a shader reads to the texture's: 0
	// to 3, SwizzleZero or SwizzleOne.
	Swizzle [4]uint8
	Target  bool // it can be drawn to
}

const (
	SwizzleZero = 4
	SwizzleOne  = 5
)

// NoSwizzle reads the components as they are.
var NoSwizzle = [4]uint8{0, 1, 2, 3}

// Surface is an image of a texture that is drawn to or copied.
type Surface struct {
	Texture Texture
	Level   int
	Layer   int // or face, or slice
}

// Target is what a draw draws to.
type Target struct {
	Colors  []Surface // by draw buffer; without a Texture: to none
	Depth   Surface
	Stencil Surface
	W, H    int
}

type SamplerState struct {
	Min, Mag            Filter
	Mip                 Mip
	WrapS, WrapT, WrapR Wrap
	MinLod, MaxLod      float32
	BaseLevel, MaxLevel int
	Anisotropy          float32
	Compare             bool // for shadow samplers
	CompareFunc         Func
}

type Filter uint8

const (
	Nearest Filter = iota
	Linear
)

type Mip uint8

const (
	NoMip Mip = iota
	NearestMip
	LinearMip
)

type Wrap uint8

const (
	Repeat Wrap = iota
	ClampToEdge
	MirroredRepeat
)

// Func compares: the incoming value with the stored one.
type Func uint8

const (
	Never Func = iota
	Less
	Equal
	LessEqual
	Greater
	NotEqual
	GreaterEqual
	Always
)

type StencilOp uint8

const (
	Keep StencilOp = iota
	Zero
	Replace
	Incr
	Decr
	Invert
	IncrWrap
	DecrWrap
)

// StencilState is one side's.
type StencilState struct {
	Func                Func
	Ref                 uint8
	ReadMask, WriteMask uint8
	Fail, DepthFail     StencilOp
	Pass                StencilOp
}

type Factor uint8

const (
	FactorZero Factor = iota
	FactorOne
	SrcColor
	OneMinusSrcColor
	SrcAlpha
	OneMinusSrcAlpha
	DstColor
	OneMinusDstColor
	DstAlpha
	OneMinusDstAlpha
	SrcAlphaSaturate
	ConstColor
	OneMinusConstColor
	ConstAlpha
	OneMinusConstAlpha
)

type BlendOp uint8

const (
	BlendAdd BlendOp = iota
	BlendSubtract
	BlendReverseSubtract
	BlendMin
	BlendMax
)

// BlendState is one draw buffer's.
type BlendState struct {
	Enabled    bool
	Src, Dst   Factor
	SrcA, DstA Factor
	Op, OpA    BlendOp
	Write      [4]bool // the color mask
}

type Primitive uint8

const (
	Points Primitive = iota
	Lines
	LineLoop
	LineStrip
	Triangles
	TriangleStrip
	TriangleFan
)

type Cull uint8

const (
	CullNone Cull = iota
	CullFront
	CullBack
	CullBoth
)

// Attrib is where a vertex attribute comes from.
type Attrib struct {
	Buffer     Buffer // nil: the constant Value
	Offset     int
	Stride     int
	Size       int
	Type       ComponentType
	Normalized bool
	Integer    bool // the shader reads integers
	Divisor    int
	Value      [4]uint32 // bits
}

type ComponentType uint8

const (
	Byte ComponentType = iota
	UnsignedByte
	Short
	UnsignedShort
	Int
	UnsignedInt
	Float
	HalfFloat
	Int2101010
	UnsignedInt2101010
)

// Size is the bytes of a component (of a packed type, of all four).
func (t ComponentType) Size() int { return [...]int{1, 1, 2, 2, 4, 4, 4, 2, 4, 4}[t] }

type BufferRange struct {
	Buffer    Buffer
	At, Bytes int
}

type TextureUse struct {
	Texture Texture // nil: an incomplete one, black
	Sampler SamplerState
}

// Draw is one draw call.
type Draw struct {
	// Serial, unless 0, is that of draws which only differ in Uniforms:
	// nothing they refer to has changed in between either. No others have it.
	Serial uint64

	Target  *Target
	Program Program

	Mode      Primitive
	First     int // vertex, or of an indexed draw the byte in Index
	Count     int
	Instances int
	Index     Buffer // nil: none
	IndexType ComponentType
	// IndexMin and IndexMax are the least and largest vertex the indices
	// name (not what Restart takes).
	IndexMin, IndexMax uint32
	// Restart: the largest index starts a new strip.
	Restart bool

	// Attribs are by location; Uniforms as Program.Words lays them out
	// (the driver copies them), Blocks by the program's block and Textures
	// by its sampler slot.
	Attribs  []Attrib
	Uniforms []uint32
	Blocks   []BufferRange
	Textures []TextureUse

	Viewport   Rect
	DepthRange [2]float32
	Scissor    Rect // always set, at most the target
	Cull       Cull
	FrontCW    bool
	LineWidth  float32
	// PolygonOffset is the factor and the units.
	PolygonOffset [2]float32

	DepthTest   bool
	DepthFunc   Func
	DepthWrite  bool
	Stencil     bool
	Front, Back StencilState

	Blend      []BlendState // by draw buffer
	BlendColor [4]float32
	// Coverage are the sample masks from alpha and the constant.
	AlphaToCoverage bool
	SampleCoverage  bool
	CoverageValue   float32
	CoverageInvert  bool

	Discard  bool // draws nothing: for transform feedback
	Feedback *Feedback
	// Samples, when set, is increased by the samples that pass (or by one
	// if any does), once the driver has finished them.
	Samples *Counter
}

// Feedback is where transform feedback writes the varyings
// Program.Feedback lists: all into one buffer or each in its own.
type Feedback struct {
	Buffers []BufferRange
}

// Counter counts samples; read it after Driver.Finish.
type Counter struct{ N int64 }

// Clear fills parts of a target.
type Clear struct {
	Target                    *Target
	Scissor                   Rect
	Color                     []bool    // which color buffers
	Value                     [4]uint32 // bits, of the buffers' kind
	Write                     [4]bool
	Depth                     bool
	DepthValue                float32
	Stencil                   bool
	StencilValue, StencilMask uint8
}

// Blit copies a rectangle of one target to another. Negative sizes mirror.
type Blit struct {
	From, To *Target
	Src, Dst Rect
	Scissor  Rect // of To
	Color    bool // From's first color to all of To's
	Depth    bool
	Stencil  bool
	Linear   bool
}
