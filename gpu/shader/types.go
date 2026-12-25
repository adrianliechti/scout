package shader

import (
	"fmt"
	"strconv"
	"strings"
)

// Basic is what a type's components are.
type Basic uint8

const (
	Void Basic = iota
	Bool
	Int
	Uint
	Float
	Sampler
	StructOf
	Array
)

// Dim is what a sampler samples.
type Dim uint8

const (
	Dim2D Dim = iota
	DimCube
	Dim3D
	Dim2DArray
	DimExternal // samplerExternalOES: a 2D texture
	DimCubeArray
)

func (d Dim) Cube() bool { return d == DimCube || d == DimCubeArray }

// Type is a type of the language. The basic types have one Type each;
// compare others with Same.
type Type struct {
	Basic Basic
	// Half marks a WGSL f16 scalar, vector or matrix. Its literals use
	// float32 register words, but buffer components occupy two bytes.
	Half bool
	// Cols and Rows shape a number: 1 and 1 for a scalar, 1 and n for a
	// vector, and both 2 to 4 for a matrix.
	Cols, Rows int
	Elem       *Type // an array's element type
	Len        int   // and length
	Struct     *Struct
	// a sampler's
	Dim          Dim
	Of           Basic // Float, Int or Uint
	Shadow       bool
	ImageAccess  string // storage texture access
	Multisampled bool   // a sample index replaces the mip level in textureLoad

	name string
	size int
}

// nesting is how deep structures are in a type.
func (t *Type) nesting() int {
	switch t.Basic {
	case Array:
		return t.Elem.nesting()
	case StructOf:
		n := 0
		for _, f := range t.Struct.Fields {
			n = max(n, f.Type.nesting())
		}
		return n + 1
	}
	return 0
}

// Struct is a structure's definition.
type Struct struct {
	Name   string
	Fields []Field
	block  bool // of an interface block
}

type Field struct {
	Name string
	Type *Type
	Prec Precision
	// in a uniform block
	Offset   int  // in bytes
	RowMajor bool // of its matrices
}

type Precision uint8

const (
	NoPrecision Precision = iota
	Lowp
	Mediump
	Highp
)

// String is the qualifier, with the space that follows it.
func (p Precision) String() string { return [...]string{"", "lowp ", "mediump ", "highp "}[p] }

// described is a type in the words of ANGLE's messages.
func (t *Type) described() string {
	switch {
	case t.Basic == Array:
		return fmt.Sprintf("array[%d] of %s", t.Len, t.Elem.described())
	case t.Basic > Float || t.Scalar():
		return t.String()
	case t.Rows > 1 && t.Cols > 1:
		return fmt.Sprintf("%dX%d matrix of %s", t.Cols, t.Rows, scalarName(t.Basic))
	}
	return fmt.Sprintf("%d-component vector of %s", t.Rows*t.Cols, scalarName(t.Basic))
}

func scalarName(b Basic) string { return [...]string{"void", "bool", "int", "uint", "float"}[b] }

func number(b Basic, cols, rows int) *Type {
	t := &Type{Basic: b, Cols: cols, Rows: rows, size: cols * rows}
	switch {
	case rows == 1:
		t.name = scalarName(b)
	case cols == 1:
		t.name = map[Basic]string{Bool: "b", Int: "i", Uint: "u", Float: ""}[b] + "vec" + strconv.Itoa(rows)
	case cols == rows:
		t.name = "mat" + strconv.Itoa(cols)
	default:
		t.name = "mat" + strconv.Itoa(cols) + "x" + strconv.Itoa(rows)
	}
	return t
}

// The types of numbers: vectors[Float][3] is vec3, matrices[4][3] mat4x3.
var (
	voidType = &Type{Basic: Void, name: "void"}
	vectors  = func() (v [5][5]*Type) {
		for b := Bool; b <= Float; b++ {
			for n := 1; n <= 4; n++ {
				v[b][n] = number(b, 1, n)
			}
		}
		return v
	}()
	matrices = func() (m [5][5]*Type) {
		for c := 2; c <= 4; c++ {
			for r := 2; r <= 4; r++ {
				m[c][r] = number(Float, c, r)
			}
		}
		return m
	}()
	halves = func() (m [5][5]*Type) {
		for c := 1; c <= 4; c++ {
			for r := 1; r <= 4; r++ {
				t := number(Float, c, r)
				t.Half = true
				t.name += "h"
				if c == 1 && r == 1 {
					t.name = "f16"
				}
				m[c][r] = t
			}
		}
		return m
	}()
	boolType, intType, uintType, floatType = vectors[Bool][1], vectors[Int][1], vectors[Uint][1], vectors[Float][1]
)

// VectorType returns the type of n components of a basic type.
func VectorType(b Basic, n int) *Type { return vectors[b][n] }

// MatrixType returns the type of a matrix.
func MatrixType(cols, rows int) *Type { return matrices[cols][rows] }

// HalfType returns a half-precision number, with one column for
// scalars and vectors.
func HalfType(cols, rows int) *Type { return halves[cols][rows] }

// Shape preserves a number's scalar type when selecting components.
func (t *Type) Shape(cols, rows int) *Type {
	if t.Half {
		return HalfType(cols, rows)
	}
	if cols > 1 {
		return MatrixType(cols, rows)
	}
	return VectorType(t.Basic, rows)
}

// ScalarBytes returns the width of a numeric component in a WGSL buffer.
func (t *Type) ScalarBytes() int {
	if t.Half {
		return 2
	}
	return 4
}

// typeNames are the types with names in either version, es3Types those
// only GLSL ES 3.00 has.
var typeNames, es3Types = func() (map[string]*Type, map[string]bool) {
	m, es3 := map[string]*Type{"void": voidType}, map[string]bool{}
	for b := Bool; b <= Float; b++ {
		for n := 1; n <= 4; n++ {
			t := vectors[b][n]
			m[t.name] = t
			es3[t.name] = b == Uint
		}
	}
	for c := 2; c <= 4; c++ {
		for r := 2; r <= 4; r++ {
			t := matrices[c][r]
			m[t.name] = t
			es3[t.name] = c != r
			if c == r {
				n := t.name + "x" + strconv.Itoa(r)
				m[n], es3[n] = t, true
			}
		}
	}
	dims := []string{"2D", "Cube", "3D", "2DArray"}
	for _, of := range []Basic{Float, Int, Uint} {
		for d, dn := range dims {
			n := map[Basic]string{Float: "", Int: "i", Uint: "u"}[of] + "sampler" + dn
			m[n] = &Type{Basic: Sampler, Dim: Dim(d), Of: of, name: n, size: 1, Cols: 1, Rows: 1}
			es3[n] = of != Float || d > 1
			if of == Float && d != 2 {
				n += "Shadow"
				m[n], es3[n] = &Type{Basic: Sampler, Dim: Dim(d), Of: of, Shadow: true, name: n, size: 1, Cols: 1, Rows: 1}, true
			}
		}
	}
	m["samplerExternalOES"] = &Type{Basic: Sampler, Dim: DimExternal, Of: Float, name: "samplerExternalOES", size: 1, Cols: 1, Rows: 1}
	return m, es3
}()

func arrayOf(t *Type, n int) *Type {
	return &Type{Basic: Array, Elem: t, Len: n, size: n * t.size}
}

func structType(s *Struct) *Type {
	t := &Type{Basic: StructOf, Struct: s, name: s.Name}
	for _, f := range s.Fields {
		t.size += f.Type.size
	}
	return t
}

func (t *Type) String() string {
	if t.Basic == Array {
		if t.Len < 0 {
			return t.Elem.String() + "[]"
		}
		return t.Elem.String() + "[" + strconv.Itoa(t.Len) + "]"
	}
	if t.Basic == StructOf {
		return "structure '" + t.name + "'"
	}
	return t.name
}

// Size is how many scalars a value has: a matrix's go column by column, a
// structure's field by field and an array's element by element. A sampler
// is one.
func (t *Type) Size() int { return t.size }

// Same reports whether two types are the same one.
func (t *Type) Same(u *Type) bool {
	return t == u || t.Basic == Array && u.Basic == Array && t.Len == u.Len && t.Elem.Same(u.Elem) ||
		t.Basic == StructOf && u.Basic == StructOf && t.Struct == u.Struct
}

func (t *Type) Scalar() bool { return t.Basic >= Bool && t.Basic <= Float && t.size == 1 }
func (t *Type) Vector() bool { return t.Basic <= Float && t.Cols == 1 && t.Rows > 1 }
func (t *Type) Matrix() bool { return t.Cols > 1 }

// number reports whether a type is a scalar, vector or matrix.
func (t *Type) number() bool { return t.Basic >= Bool && t.Basic <= Float }
func (t *Type) arith() bool  { return t.Basic >= Int && t.Basic <= Float }
func (t *Type) integer() bool {
	return t.Basic == Int || t.Basic == Uint
}

// block tells whether a type is an interface block's or an array of them:
// only its members have values.
func (t *Type) block() bool {
	if t.Basic == Array {
		t = t.Elem
	}
	return t.Basic == StructOf && t.Struct.block
}

// Has reports whether a value of the type holds components of a kind.
func (t *Type) Has(b Basic) bool {
	switch t.Basic {
	case Array:
		return b == Array || t.Elem.Has(b)
	case StructOf:
		for _, f := range t.Struct.Fields {
			if f.Type.Has(b) {
				return true
			}
		}
		return b == StructOf
	}
	return t.Basic == b
}

// column is the type of a matrix's columns.
func (t *Type) column() *Type { return vectors[Float][t.Rows] }

// Kinds appends the basic types of the value's scalars, in order.
func (t *Type) Kinds(out []Basic) []Basic {
	switch t.Basic {
	case Array:
		for range t.Len {
			out = t.Elem.Kinds(out)
		}
	case StructOf:
		for _, f := range t.Struct.Fields {
			out = f.Type.Kinds(out)
		}
	default:
		for range t.size {
			out = append(out, t.Basic)
		}
	}
	return out
}

// Components appends the scalar types in register order. Unlike Kinds,
// it distinguishes half and full precision within a single structure.
func (t *Type) Components(out []*Type) []*Type {
	switch t.Basic {
	case Array:
		for range t.Len {
			out = t.Elem.Components(out)
		}
	case StructOf:
		for _, f := range t.Struct.Fields {
			out = f.Type.Components(out)
		}
	default:
		s := t.Shape(1, 1)
		for range t.size {
			out = append(out, s)
		}
	}
	return out
}

func (s *Struct) field(name string) int {
	for i, f := range s.Fields {
		if f.Name == name {
			return i
		}
	}
	return -1
}

func typeList(args []Expr) string {
	var b strings.Builder
	for i, a := range args {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(a.Type().String())
	}
	return b.String()
}
