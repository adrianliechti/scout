// Package shader defines Scout's checked shader trees and linker. It also
// implements the GLSL ES front end. The WGSL front end in webgpu/wgsl uses
// the same types, operations and constant folding.
package shader

// Expr is a checked expression.
type Expr interface{ Type() *Type }

// Op is an operator. Those of numbers work component by component; a
// scalar operand goes with every component of the other.
type Op uint8

const (
	NoOp Op = iota
	Add
	Sub
	Mul
	Div
	Mod
	MatMul // the product of a matrix and a matrix or vector
	Shl
	Shr
	And
	Or
	Xor
	Less
	Greater
	LessEqual
	GreaterEqual
	Equal // of whole values, to one bool
	NotEqual
	LogicAnd // evaluates its right operand only if it matters
	LogicOr
	LogicXor
	Neg
	Not    // !
	BitNot // ~
)

var opNames = [...]string{"", "+", "-", "*", "/", "%", "*", "<<", ">>", "&", "|", "^", "<", ">", "<=", ">=", "==", "!=", "&&", "||", "^^", "-", "!", "~"}

func (o Op) String() string { return opNames[o] }

type (
	// Lit is a constant: its scalars' bits (a bool's are 0 or 1).
	Lit struct {
		T *Type
		V []uint32
	}
	// Ref is a variable's value.
	Ref struct{ Var *Var }
	// Unary is -x, !x or ~x.
	Unary struct {
		Op Op
		X  Expr
	}
	Binary struct {
		Op   Op
		X, Y Expr
		T    *Type
	}
	// Assign is x = y, or x op= y.
	Assign struct {
		Op   Op
		X, Y Expr
	}
	// IncDec is ++x, --x, x++ or x--.
	IncDec struct {
		X    Expr
		Dec  bool
		Post bool
	}
	Cond  struct{ C, X, Y Expr }
	Comma struct{ X, Y Expr }
	// Index is an array's element, a matrix's column or a vector's
	// component.
	Index struct {
		X, I Expr
		T    *Type
	}
	// Swizzle picks components of a vector.
	Swizzle struct {
		X     Expr
		Comps []uint8
		T     *Type
	}
	// Member is a structure's field.
	Member struct {
		X     Expr
		Field int
	}
	// Call calls a function of the shader.
	Call struct {
		Fn   *Func
		Args []Expr
	}
	// Builtin calls a function of the language, by its name.
	Builtin struct {
		Name string
		Args []Expr
		T    *Type
	}
	// Construct makes a value from others: of an array or structure one
	// for each part; of a vector or matrix their scalars in order, a
	// single scalar for all of a vector or a matrix's diagonal, or one
	// matrix from another.
	Construct struct {
		T    *Type
		Args []Expr
	}
	// Texture samples a texture.
	Texture struct {
		Sampler   Expr
		Coord     Expr  // (with the reference to compare with, and Proj's divisor)
		Compare   Expr  // separate reference for WGSL depth comparisons
		Lod       Expr  // what How says
		Dx, Dy    Expr  // the derivatives of SampleGrad
		Offset    []int // in texels
		Component int   // channel selected by SampleGather
		Proj      bool
		How       SampleHow
		T         *Type
	}
	// Memory is a value in a byte-addressed buffer. Offset includes any
	// dynamic indexing. Offsets, when present, locates the individual
	// scalars of a padded or swizzled value relative to Offset.
	Memory struct {
		Block     *Block
		ViewCount Expr // explicit runtime array length in a WGSL view
		Offset    Expr
		Offsets   []int
		T         *Type
	}
)

type SampleHow uint8

const (
	SampleImplicit SampleHow = iota // the level from the coordinates' derivatives
	SampleBias                      // and Lod added
	SampleLod                       // the level Lod
	SampleGrad                      // the level from Dx and Dy
	SampleFetch                     // the texel at Coord of level Lod
	SampleSize                      // the size of level Lod
	SampleGather                    // one component from four neighboring texels at level zero
)

func (e *Lit) Type() *Type       { return e.T }
func (e *Ref) Type() *Type       { return e.Var.Type }
func (e *Unary) Type() *Type     { return e.X.Type() }
func (e *Binary) Type() *Type    { return e.T }
func (e *Assign) Type() *Type    { return e.X.Type() }
func (e *IncDec) Type() *Type    { return e.X.Type() }
func (e *Cond) Type() *Type      { return e.X.Type() }
func (e *Comma) Type() *Type     { return e.Y.Type() }
func (e *Index) Type() *Type     { return e.T }
func (e *Swizzle) Type() *Type   { return e.T }
func (e *Member) Type() *Type    { return e.X.Type().Struct.Fields[e.Field].Type }
func (e *Call) Type() *Type      { return e.Fn.Result }
func (e *Builtin) Type() *Type   { return e.T }
func (e *Construct) Type() *Type { return e.T }
func (e *Texture) Type() *Type   { return e.T }
func (e *Memory) Type() *Type    { return e.T }

func (e *Memory) ScalarOffset(i int) int {
	if e.Offsets != nil {
		return e.Offsets[i]
	}
	return i * e.T.ScalarBytes()
}

// Storage is where a variable lives.
type Storage uint8

const (
	Local    Storage = iota // of a function
	Global                  // of the shader, for one run
	Constant                // (Refs to those with a Value are Lits instead)
	Input                   // a vertex shader's attribute, or a varying in the fragment shader
	Output                  // a varying in the vertex shader, or a fragment shader's color
	Uniform
	Special // a gl_ variable; gl_DepthRange is a uniform the driver sets
)

// Var is a variable.
type Var struct {
	Name    string
	Type    *Type
	Storage Storage
	Prec    Precision
	Line    int
	Init    Expr // a global's initial value

	Value     []uint32 // a constant's
	In, Out   bool     // a parameter's direction
	ReadOnly  bool
	Flat      bool
	Centroid  bool
	Linear    bool // interpolate in screen space
	Sample    bool // evaluate at the sample location
	Invariant bool
	Location  int // by layout or bindAttribLocation; -1: none
	Block     *Block
	Used      bool // by code that main reaches
	Written   bool

	Offset   int // of a block's member, in bytes
	RowMajor bool
	field    int // in its block
}

// Block is a uniform block or a WebGPU buffer.
type Block struct {
	Name, Instance string
	Len            int // of an array of blocks; 0: not one
	Type           *Type
	Layout         string // shared, packed or std140 (all are laid out as std140)
	Size           int    // in bytes
	Used           bool
	Line           int
	// members of a block without an instance name
	members []*Var
	// Var is the instance's variable.
	Var *Var
	// WebGPU storage can be written by compute shaders. Shared blocks
	// are allocated and zeroed afresh for each workgroup.
	Writable, Shared, Atomic bool
	ViewBytes                Expr // byte limit for untyped buffers reinterpreted by WGSL views
}

// Func is a function of the shader.
type Func struct {
	Name   string
	Result *Type
	Params []*Var
	Body   *BlockStmt
	Line   int
	calls  []*Func
	used   bool
	refs   []*Var
}

// Stmt is a checked statement.
type Stmt interface{}

type (
	BlockStmt struct{ List []Stmt }
	// DeclStmt declares a local variable, with its initial value or nil.
	DeclStmt struct {
		Var  *Var
		Init Expr
	}
	ExprStmt struct{ X Expr }
	IfStmt   struct {
		Cond       Expr
		Then, Else *BlockStmt // Else may be nil
	}
	// LoopStmt runs its Body while Cond (nil: true) holds. A do loop
	// checks it after the first run.
	LoopStmt struct {
		Init Stmt
		// CondVar is a variable the condition declares: while (bool b = f())
		CondVar *Var
		Cond    Expr
		Post    Expr
		Body    *BlockStmt
		Do      bool
	}
	SwitchStmt struct {
		X     Expr
		Cases []SwitchCase
	}
	ReturnStmt   struct{ X Expr }
	BreakStmt    struct{}
	ContinueStmt struct{}
	DiscardStmt  struct{}
)

// SwitchCase starts at a label; without a break it goes on in the next.
type SwitchCase struct {
	Default bool
	Value   uint32
	Body    []Stmt
}

// Shader is a compiled shader.
type Shader struct {
	WGSL          bool // compiled from WGSL
	Fragment      bool
	WorkgroupSize [3]int // nonzero for a compute shader
	Version       int    // 100 or 300
	Globals       []*Var
	Blocks        []*Block
	Main          *Func
	Funcs         []*Func // that main reaches, the called before their callers
	Discards      bool
	// Exts are the extensions the shader turned on.
	Exts map[string]bool
	// special variables by name, when used
	special map[string]*Var
}

// Special returns the gl_ variable main's code uses, or nil.
func (s *Shader) Special(name string) *Var {
	if v := s.special[name]; v != nil && v.Used {
		return v
	}
	return nil
}
