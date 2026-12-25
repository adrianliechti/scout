package shader

import "strings"

// Construction of checked shader trees by the WGSL front end. Both
// languages use the same operations, constant folder and driver compilers.

// NamedType returns a built-in type by its GLSL name.
func NamedType(name string) *Type {
	if t := typeNames[name]; t != nil {
		return t
	}
	return cubeArrays[name]
}

// Cube arrays are available only in WGSL. Keep these names out of the
// GLSL parser's table.
var cubeArrays = func() map[string]*Type {
	m := make(map[string]*Type)
	for _, name := range []string{"samplerCube", "isamplerCube", "usamplerCube", "samplerCubeShadow"} {
		t := *typeNames[name]
		t.Dim = DimCubeArray
		t.name = strings.Replace(name, "Cube", "CubeArray", 1)
		m[t.name] = &t
	}
	return m
}()

// ArrayType returns an array type. A length of zero denotes a runtime-sized array.
func ArrayType(elem *Type, n int) *Type { return arrayOf(elem, n) }

// StructType returns the type of a structure.
func StructType(s *Struct) *Type { return structType(s) }

// Fold evaluates e if its operands are constant.
func Fold(e Expr) Expr { return fold(e) }

// MathBuiltin resolves a call to a built-in math function.
func MathBuiltin(name string, args []Expr) Expr {
	if name == "modf" || name == "outerProduct" { // modf has an out parameter in GLSL
		return nil
	}
	if _, ok := builtins()[name]; !ok {
		return nil
	}
	p := parser{version: 300, fragment: true}
	e, _ := p.builtin(name, args)
	return e
}

// SetSpecial registers a shader input or output provided by the driver.
func (s *Shader) SetSpecial(v *Var) {
	if s.special == nil {
		s.special = make(map[string]*Var)
	}
	s.special[v.Name] = v
}

func (p *Program) addBuffer(b *Block, vertex, fragment bool) {
	if i, ok := p.blocks[b]; ok {
		p.Blocks[i].Vertex = p.Blocks[i].Vertex || vertex
		p.Blocks[i].Fragment = p.Blocks[i].Fragment || fragment
		return
	}
	p.blocks[b] = len(p.Blocks)
	p.Blocks = append(p.Blocks, ActiveBlock{Name: b.Name, Size: b.Size, Vertex: vertex, Fragment: fragment, Writable: b.Writable, Atomic: b.Atomic})
}

// LinkCompute assigns the slots of a compute shader. Its uniforms are
// scalar metadata and the combined texture/sampler pairs used by the driver.
func LinkCompute(s *Shader) *Program {
	p := &Program{Compute: s, DepthRange: -1, slots: map[*Var]int{}, blocks: map[*Block]int{}}
	for _, b := range s.Blocks {
		p.addBuffer(b, false, false)
	}
	for _, v := range s.Globals {
		if v.Storage == Uniform {
			p.slots[v] = p.Words
			if v.Type.Basic == Sampler {
				p.Samplers = append(p.Samplers, SamplerSlot{Word: p.Words, Type: v.Type})
			}
			p.Words += v.Type.Size()
		}
	}
	return p
}
