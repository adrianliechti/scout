package wgsl

import (
	"fmt"

	"github.com/adrianliechti/scout/gpu/shader"
)

// Each entry point has a private interface and list of reachable functions.
// Keep the original functions unchanged so the module can be linked several
// times, including as both stages of one render pipeline.
func (p *parser) entry(f *function) *Entry {
	s := &shader.Shader{WGSL: true, Version: 300, Fragment: f.stage == Fragment, WorkgroupSize: f.group}
	e := &Entry{Name: f.fn.Name, Stage: f.stage, Shader: s}
	cost := map[*function]int{}
	seen := map[*global]bool{}
	pairs := map[*TexturePair]bool{}
	used := map[Slot]bool{}
	shared := 0
	var visit func(*function) int
	visit = func(fn *function) int {
		if cost[fn] != 0 {
			return cost[fn]
		}
		n := 1
		for _, c := range fn.calls {
			n += visit(c)
			if n > 4096 {
				p.fail("function call tree too large")
			}
		}
		cost[fn] = n
		if (fn.discard || fn.derivatives) && f.stage != Fragment || fn.barrier && f.stage != Compute {
			p.fail("operation unavailable in this shader stage")
		}
		s.Discards = s.Discards || fn.discard
		for _, g := range fn.globals {
			if seen[g] {
				continue
			}
			seen[g] = true
			r := g.r
			if r == nil {
				s.Globals = append(s.Globals, g.v)
				continue
			}
			if r.Block != nil {
				s.Blocks = append(s.Blocks, r.Block)
			}
			if r.Kind == "workgroup" {
				shared += align(r.Block.Size, 16)
				if f.stage != Compute || shared > 16384 {
					p.fail("invalid workgroup storage")
				}
				continue
			}
			if f.stage == Vertex && (r.Kind == "storage" || r.Kind == "storageTexture" && r.Access != "read") {
				p.fail("vertex shaders cannot use writable storage")
			}
			if used[r.Slot] {
				p.fail("duplicate @group(%d) @binding(%d)", r.Group, r.Binding)
			}
			used[r.Slot] = true
			e.Resources = append(e.Resources, r)
			for _, v := range []*shader.Var{r.Count, r.Levels} {
				if v != nil {
					s.Globals = append(s.Globals, v)
				}
			}
		}
		for _, pair := range fn.pairs {
			if !pairs[pair] {
				pairs[pair] = true
				e.Textures = append(e.Textures, pair)
				s.Globals = append(s.Globals, pair.Unit)
			}
		}
		s.Funcs = append(s.Funcs, fn.fn)
		return n
	}
	visit(f)
	if len(s.Blocks) > 32 || len(e.Textures) > 16 {
		p.fail("too many resources in shader")
	}

	main := &shader.Func{Name: "main", Result: voidType, Body: &shader.BlockStmt{}}
	s.Main, s.Funcs = main, append(s.Funcs, main)
	call := &shader.Call{Fn: f.fn}
	for i, v := range f.fn.Params {
		a := f.inputs[i]
		var arg shader.Expr
		if t := v.Type; t.Basic == shader.StructOf {
			c := &shader.Construct{T: t}
			for j, member := range t.Struct.Fields {
				c.Args = append(c.Args, p.input(e, member.Type, p.layout(t).fields[j]))
			}
			arg = c
		} else {
			arg = p.input(e, t, a)
		}
		call.Args = append(call.Args, arg)
	}
	t := f.fn.Result
	if t == voidType {
		main.Body.List = []shader.Stmt{&shader.ExprStmt{X: call}}
	} else {
		v := &shader.Var{Name: "result", Type: t, Storage: shader.Local, Used: true}
		main.Body.List = []shader.Stmt{&shader.DeclStmt{Var: v, Init: call}}
		x := &shader.Ref{Var: v}
		if t.Basic == shader.StructOf {
			for j := range t.Struct.Fields {
				p.output(e, &shader.Member{X: x, Field: j}, p.layout(t).fields[j])
			}
		} else {
			p.output(e, x, f.output)
		}
	}
	if f.stage == Vertex && s.Special("gl_Position") == nil {
		p.fail("vertex entry point must produce @builtin(position)")
	}
	return e
}

func (p *parser) input(e *Entry, t *shader.Type, a attributes) shader.Expr {
	v := p.io(e, t, a, true)
	x := &shader.Ref{Var: v}
	if v.Name == "gl_InstanceID" {
		e.FirstInstance = &shader.Var{Name: "firstInstance", Type: uintType, Storage: shader.Uniform, Used: true}
		e.Shader.Globals = append(e.Shader.Globals, e.FirstInstance)
		return p.op(shader.Add, x, &shader.Ref{Var: e.FirstInstance})
	}
	return x
}

func (p *parser) output(e *Entry, x shader.Expr, a attributes) {
	v := p.io(e, x.Type(), a, false)
	if v.Name == "gl_Position" {
		// The shared rasterizer addresses row zero at NDC -1, and clips
		// against -w <= z <= w. WebGPU uses row zero at +1 and 0 <= z <= w.
		w := p.member(x, "w")
		x = &shader.Construct{T: x.Type(), Args: []shader.Expr{
			p.member(x, "x"), &shader.Unary{Op: shader.Neg, X: p.member(x, "y")},
			p.op(shader.Sub, p.op(shader.Mul, f32(2), p.member(x, "z")), w), w,
		}}
	}
	body := e.Shader.Main.Body
	body.List = append(body.List, &shader.ExprStmt{X: &shader.Assign{X: &shader.Ref{Var: v}, Y: x}})
}

func (p *parser) io(e *Entry, t *shader.Type, a attributes, in bool) *shader.Var {
	s := e.Shader
	v := &shader.Var{Type: t, Used: true, Written: !in, Storage: shader.Special, Location: -1, Invariant: a.has("invariant")}
	if a.has("location") {
		n := p.attrInt(a, "location")
		if a.has("builtin") || e.Stage == Compute || n >= 16 || !numeric(t) || t.Matrix() || !in && s.Fragment && n >= 8 {
			p.fail("invalid @location(%d) interface", n)
		}
		v.Storage = shader.Output
		if in {
			v.Storage = shader.Input
		}
		v.Name, v.Location = fmt.Sprintf("location%d", n), n
		for _, o := range s.Globals {
			if o.Storage == v.Storage && o.Location == n {
				p.fail("duplicate @location(%d)", n)
			}
		}
		if in == s.Fragment {
			if a.has("interpolate") {
				args := a["interpolate"]
				switch a.first("interpolate") {
				case "flat":
					v.Flat = true
				case "linear":
					v.Linear = true
				case "perspective":
				default:
					p.fail("unknown interpolation mode")
				}
				if len(args) > 2 {
					p.fail("invalid interpolation arguments")
				}
				if len(args) == 2 {
					switch args[1] {
					case "sample":
						v.Sample = true
					case "centroid":
						v.Centroid = true
					case "center", "first", "either":
					default:
						p.fail("unknown interpolation sampling mode")
					}
					if v.Flat != (args[1] == "first" || args[1] == "either") {
						p.fail("invalid interpolation sampling mode")
					}
				}
			}
			if integer(t) && !v.Flat {
				p.fail("integer varyings require flat interpolation")
			}
		}
		s.Globals = append(s.Globals, v)
		return v
	}
	name := a.first("builtin")
	var want *shader.Type
	switch {
	case in && e.Stage == Vertex:
		v.Name = map[string]string{"vertex_index": "gl_VertexID", "instance_index": "gl_InstanceID"}[name]
		want = uintType
	case !in && e.Stage == Vertex && name == "position":
		v.Name, want = "gl_Position", shader.VectorType(shader.Float, 4)
	case in && s.Fragment:
		switch name {
		case "position":
			v.Name, want = "gl_FragCoord", shader.VectorType(shader.Float, 4)
		case "primitive_index":
			if !p.primitiveIndex {
				p.fail("primitive_index requires enable primitive_index")
			}
			v.Name, want = "gl_PrimitiveID", uintType
		case "front_facing":
			v.Name, want = "gl_FrontFacing", boolType
		case "sample_index":
			v.Name, want = "gl_SampleID", uintType
		case "sample_mask":
			v.Name, want = "gl_SampleMaskIn", uintType
		}
	case !in && s.Fragment && name == "sample_mask":
		v.Name, want = "gl_SampleMask", uintType
	case !in && s.Fragment && name == "frag_depth":
		v.Name, want = "gl_FragDepth", floatType
	case in && e.Stage == Compute:
		v.Name = map[string]string{
			"workgroup_id": "gl_WorkGroupID", "num_workgroups": "gl_NumWorkGroups",
			"global_invocation_id": "gl_GlobalInvocationID", "local_invocation_id": "gl_LocalInvocationID",
			"local_invocation_index": "gl_LocalInvocationIndex",
		}[name]
		want = shader.VectorType(shader.Uint, 3)
		if name == "local_invocation_index" {
			want = uintType
		}
	}
	if v.Name == "" || want != t || s.Special(v.Name) != nil {
		p.fail("invalid or missing entry point attribute for %s (builtin %q)", t, name)
	}
	s.SetSpecial(v)
	return v
}
