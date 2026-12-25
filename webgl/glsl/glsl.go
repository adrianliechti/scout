package glsl

import "github.com/adrianliechti/scout/gpu/shader"

type (
	Basic         = shader.Basic
	Dim           = shader.Dim
	Type          = shader.Type
	Struct        = shader.Struct
	Field         = shader.Field
	Precision     = shader.Precision
	Expr          = shader.Expr
	Op            = shader.Op
	Lit           = shader.Lit
	Ref           = shader.Ref
	Unary         = shader.Unary
	Binary        = shader.Binary
	Assign        = shader.Assign
	IncDec        = shader.IncDec
	Cond          = shader.Cond
	Comma         = shader.Comma
	Index         = shader.Index
	Swizzle       = shader.Swizzle
	Member        = shader.Member
	Call          = shader.Call
	Builtin       = shader.Builtin
	Construct     = shader.Construct
	Texture       = shader.Texture
	SampleHow     = shader.SampleHow
	Storage       = shader.Storage
	Var           = shader.Var
	Block         = shader.Block
	Func          = shader.Func
	Stmt          = shader.Stmt
	BlockStmt     = shader.BlockStmt
	DeclStmt      = shader.DeclStmt
	ExprStmt      = shader.ExprStmt
	IfStmt        = shader.IfStmt
	LoopStmt      = shader.LoopStmt
	SwitchStmt    = shader.SwitchStmt
	ReturnStmt    = shader.ReturnStmt
	BreakStmt     = shader.BreakStmt
	ContinueStmt  = shader.ContinueStmt
	DiscardStmt   = shader.DiscardStmt
	SwitchCase    = shader.SwitchCase
	Shader        = shader.Shader
	Error         = shader.Error
	Program       = shader.Program
	Active        = shader.Active
	ActiveBlock   = shader.ActiveBlock
	SamplerSlot   = shader.SamplerSlot
	VaryingScalar = shader.VaryingScalar
	FeedbackVar   = shader.FeedbackVar
	LinkOptions   = shader.LinkOptions
	Limits        = shader.Limits
	Options       = shader.Options
)

const (
	Void           = shader.Void
	Bool           = shader.Bool
	Int            = shader.Int
	Uint           = shader.Uint
	Float          = shader.Float
	Sampler        = shader.Sampler
	StructOf       = shader.StructOf
	Array          = shader.Array
	Dim2D          = shader.Dim2D
	DimCube        = shader.DimCube
	Dim3D          = shader.Dim3D
	Dim2DArray     = shader.Dim2DArray
	DimExternal    = shader.DimExternal
	NoPrecision    = shader.NoPrecision
	Lowp           = shader.Lowp
	Mediump        = shader.Mediump
	Highp          = shader.Highp
	NoOp           = shader.NoOp
	Add            = shader.Add
	Sub            = shader.Sub
	Mul            = shader.Mul
	Div            = shader.Div
	Mod            = shader.Mod
	MatMul         = shader.MatMul
	Shl            = shader.Shl
	Shr            = shader.Shr
	And            = shader.And
	Or             = shader.Or
	Xor            = shader.Xor
	Less           = shader.Less
	Greater        = shader.Greater
	LessEqual      = shader.LessEqual
	GreaterEqual   = shader.GreaterEqual
	Equal          = shader.Equal
	NotEqual       = shader.NotEqual
	LogicAnd       = shader.LogicAnd
	LogicOr        = shader.LogicOr
	LogicXor       = shader.LogicXor
	Neg            = shader.Neg
	Not            = shader.Not
	BitNot         = shader.BitNot
	SampleImplicit = shader.SampleImplicit
	SampleBias     = shader.SampleBias
	SampleLod      = shader.SampleLod
	SampleGrad     = shader.SampleGrad
	SampleFetch    = shader.SampleFetch
	SampleSize     = shader.SampleSize
	Local          = shader.Local
	Global         = shader.Global
	Constant       = shader.Constant
	Input          = shader.Input
	Output         = shader.Output
	Uniform        = shader.Uniform
	Special        = shader.Special
)

func Compile(src string, opt Options) (*Shader, error)       { return shader.CompileGLSL(src, opt) }
func Link(vs, fs *Shader, opt LinkOptions) (*Program, error) { return shader.Link(vs, fs, opt) }
func VectorType(b Basic, n int) *Type                        { return shader.VectorType(b, n) }
func MatrixType(cols, rows int) *Type                        { return shader.MatrixType(cols, rows) }
func Layout140(t *Type, rowMajor bool) (int, int)            { return shader.Layout140(t, rowMajor) }
func Stride140(t *Type, rowMajor bool) int                   { return shader.Stride140(t, rowMajor) }
func FieldOffset140(s *Struct, i int, rowMajor bool) int {
	return shader.FieldOffset140(s, i, rowMajor)
}
func FloatToInt(x float32) int32                          { return shader.FloatToInt(x) }
func FloatToUint(x float32) uint32                        { return shader.FloatToUint(x) }
func FoldBinary(op Op, x, y *Lit) []uint32                { return shader.FoldBinary(op, x, y) }
func DivInt(x, y int32) int32                             { return shader.DivInt(x, y) }
func ModInt(x, y int32) int32                             { return shader.ModInt(x, y) }
func Float1(name string) func(float32) float32            { return shader.Float1(name) }
func Pack2x16(name string, x, y float32) uint32           { return shader.Pack2x16(name, x, y) }
func Unpack2x16(name string, v uint32) (float32, float32) { return shader.Unpack2x16(name, v) }
func HalfFromFloat(x float32) uint16                      { return shader.HalfFromFloat(x) }
func FloatFromHalf(x uint16) float32                      { return shader.FloatFromHalf(x) }
