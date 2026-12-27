package wgsl

import (
	"slices"
	"strings"

	"github.com/adrianliechti/scout/gpu/shader"
)

// Pointers are compile-time access paths. The backends receive only typed
// lvalues and bounded byte offsets, never a shader-supplied machine address.
type pointer struct {
	target shader.Expr
	root   *shader.Var
}

func (*pointer) Type() *shader.Type { return voidType }

func (p *parser) address() *pointer {
	x := p.postfix(true)
	for cur := x; ; {
		switch v := cur.(type) {
		case *shader.Memory:
			return &pointer{x, v.Block.Var}
		case *shader.Index:
			if v.X.Type().Vector() {
				p.fail("cannot take the address of a vector component")
			}
			cur = v.X
		case *shader.Member:
			cur = v.X
		case *shader.Ref:
			if v.Var.ReadOnly {
				p.fail("cannot take the address of %q", v.Var.Name)
			}
			return &pointer{x, v.Var}
		default:
			p.fail("expected an addressable variable")
		}
	}
}

// Evaluate dynamic indices once when the pointer is created. Copy the
// access path so that deriving another pointer does not change this one.
func (p *parser) alias(v *shader.Var, ref *pointer) shader.Stmt {
	var indices []shader.Expr
	index := func(i shader.Expr) shader.Expr {
		if isLiteral(i) {
			return i
		}
		indices = append(indices, cast(i, uintType))
		return &shader.Index{X: &shader.Ref{Var: v}, I: u32(uint32(len(indices) - 1)), T: uintType}
	}
	var capture func(shader.Expr) shader.Expr
	capture = func(x shader.Expr) shader.Expr {
		switch a := x.(type) {
		case *shader.Memory:
			out := &shader.Memory{Block: a.Block, Offset: index(a.Offset), T: a.T}
			if a.ViewCount != nil {
				out.ViewCount = index(a.ViewCount)
			}
			return out
		case *shader.Index:
			return &shader.Index{X: capture(a.X), I: index(a.I), T: a.T}
		case *shader.Member:
			return &shader.Member{X: capture(a.X), Field: a.Field}
		}
		return x
	}
	p.declare(v.Name, &pointer{capture(ref.target), ref.root})
	if len(indices) == 0 {
		return nil
	}
	v.Type = shader.ArrayType(uintType, len(indices))
	return &shader.DeclStmt{Var: v, Init: &shader.Construct{T: v.Type, Args: indices}}
}

func (p *parser) parameter(f *function, v *shader.Var) {
	k := p.current().text
	switch {
	case f.stage == 0 && (k == "sampler" || k == "sampler_comparison" || strings.HasPrefix(k, "texture_")):
		// Check the body against placeholder handles even for unused functions.
		g := &global{v: v, r: &Resource{}}
		p.handle(v, g.r, p.take())
		if f.handles == nil {
			f.handles = map[int]*global{}
		}
		f.handles[len(f.fn.Params)] = g
		p.declare(v.Name, g)
		return
	case f.stage == 0 && p.accept("ptr"):
		p.expect("<")
		p.expect("function")
		p.expect(",")
		v.Type = p.typ()
		if p.accept(",") {
			p.expect("read_write")
		}
		p.expect(">")
		v.Out, v.ReadOnly = true, false
	default:
		v.Type = p.typ()
	}
	p.localSize(v.Type)
	p.declareParameter(v)
}

func (p *parser) declareParameter(v *shader.Var) {
	if v.Out {
		p.declare(v.Name, &pointer{&shader.Ref{Var: v}, v})
	} else {
		p.declare(v.Name, v)
	}
}

func (p *parser) call(f *function, args []shader.Expr) shader.Expr {
	if len(args) != len(f.fn.Params) {
		p.fail("incorrect argument count for %q", f.fn.Name)
	}
	var roots []*shader.Var
	var handles []*global
	actual := args[:0]
	for i, a := range args {
		v := f.fn.Params[i]
		if h := f.handles[i]; h != nil {
			arg, ok := a.(*handle)
			if !ok || !sameHandle(h.r, arg.r) {
				p.fail("incompatible texture or sampler for %q", v.Name)
			}
			handles = append(handles, arg.global)
			continue
		}
		if v.Out {
			ref, ok := a.(*pointer)
			if !ok || ref.root.Storage != shader.Local || !ref.target.Type().Same(v.Type) {
				p.fail("expected a pointer to a local %s", v.Type)
			}
			if slices.Contains(roots, ref.root) {
				p.fail("aliased pointer arguments")
			}
			roots = append(roots, ref.root)
			a = ref.target
		}
		actual = append(actual, p.coerce(a, v.Type))
	}
	if handles != nil {
		f = p.specialize(f, handles)
	}
	p.fn.calls = append(p.fn.calls, f)
	return &shader.Call{Fn: f.fn, Args: actual}
}

func sameHandle(a, b *Resource) bool {
	return a.Kind == b.Kind && a.Dimension == b.Dimension && a.SampleType == b.SampleType && a.Multisampled == b.Multisampled && a.Format == b.Format && a.Access == b.Access
}

type variant struct {
	handles []*global
	fn      *function
}

// Each combination of texture and sampler bindings maps to one static
// texture unit in the driver. Specialize on bindings, retaining ordinary
// function arguments, and reuse the body at subsequent call sites.
func (p *parser) specialize(f *function, handles []*global) *function {
	for _, v := range f.variants {
		if slices.Equal(v.handles, handles) {
			return v.fn
		}
	}
	if len(f.variants) >= 256 {
		p.fail("too many texture binding combinations")
	}
	defer p.nest()()
	pos, scopes, fn, loops, switches := p.pos, p.scopes, p.fn, p.loops, p.switches
	defer func() {
		p.pos, p.scopes, p.fn, p.loops, p.switches = pos, scopes, fn, loops, switches
	}()
	g := &function{fn: &shader.Func{Name: f.fn.Name, Result: f.fn.Result}}
	p.pos, p.scopes, p.fn, p.loops, p.switches = f.body, nil, g, 0, 0
	p.push()
	j := 0
	for i, v := range f.fn.Params {
		if f.handles[i] != nil {
			p.declare(v.Name, handles[j])
			j++
		} else {
			p.declareParameter(v)
			g.fn.Params = append(g.fn.Params, v)
		}
	}
	g.fn.Body = p.block()
	p.spend(p.pos - f.body)
	f.variants = append(f.variants, variant{handles, g})
	return g
}
