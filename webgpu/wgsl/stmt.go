package wgsl

import (
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/gpu/shader"
)

func (p *parser) function(name string, a attributes) *function {
	f := &function{fn: &shader.Func{Name: name, Result: voidType}}
	for k, s := range map[string]Stage{"vertex": Vertex, "fragment": Fragment, "compute": Compute} {
		if a.has(k) {
			if f.stage != 0 {
				p.fail("multiple shader stages")
			}
			f.stage = s
		}
	}
	if f.stage == Compute {
		if !a.has("workgroup_size") {
			p.fail("compute entry point requires @workgroup_size")
		}
		f.group = [3]int{1, 1, 1}
		total := 1
		for i, v := range a["workgroup_size"] {
			n, _ := strconv.Atoi(v)
			if n < 1 || n > 256/total || i == 2 && n > 64 {
				p.fail("workgroup size exceeds device limits")
			}
			f.group[i] = n
			total *= n
		}
	} else if a.has("workgroup_size") {
		p.fail("@workgroup_size requires @compute")
	}
	p.push()
	defer p.pop()
	p.expect("(")
	for !p.at(")") {
		a := p.attributes()
		v := &shader.Var{Name: p.id(), Storage: shader.Local, In: true, ReadOnly: true}
		p.expect(":")
		p.parameter(f, v)
		f.fn.Params = append(f.fn.Params, v)
		f.inputs = append(f.inputs, a)
		if !p.accept(",") {
			break
		}
	}
	p.expect(")")
	if p.accept("->") {
		f.output = p.attributes()
		f.fn.Result = p.typ()
		p.localSize(f.fn.Result)
	}
	p.fn = f
	f.body = p.pos
	f.fn.Body = p.block()
	if f.fn.Result != voidType && !returns(f.fn.Body) {
		p.fail("missing return in %q", name)
	}
	return f
}

func returns(b *shader.BlockStmt) bool {
	if b == nil || len(b.List) == 0 {
		return false
	}
	switch s := b.List[len(b.List)-1].(type) {
	case *shader.ReturnStmt, *shader.DiscardStmt, *shader.LoopStmt, *shader.SwitchStmt:
		return true
	case *shader.BlockStmt:
		return returns(s)
	case *shader.IfStmt:
		return returns(s.Then) && returns(s.Else)
	}
	return false
}

func (p *parser) block() *shader.BlockStmt {
	defer p.nest()()
	p.push()
	defer p.pop()
	body := &shader.BlockStmt{}
	p.expect("{")
	for !p.accept("}") {
		if s := p.stmt(); s != nil {
			body.List = append(body.List, s)
		}
	}
	return body
}

func (p *parser) cond() shader.Expr {
	x := p.expr()
	if x.Type() != boolType {
		p.fail("condition must be bool")
	}
	return x
}
func (p *parser) assert() {
	x, ok := p.cond().(*shader.Lit)
	if !ok || x.V[0] == 0 {
		p.fail("constant assertion failed")
	}
	p.expect(";")
}

func (p *parser) stmt() shader.Stmt {
	defer p.nest()()
	p.attributes()
	switch {
	case p.accept(";"):
		return nil
	case p.at("{"):
		return p.block()
	case p.accept("const_assert"):
		p.assert()
		return nil
	case p.accept("return"):
		var x shader.Expr
		t := p.fn.fn.Result
		if !p.at(";") {
			if t == voidType {
				p.fail("unexpected return value")
			}
			x = p.coerce(p.expr(), t)
		} else if t != voidType {
			p.fail("return value required")
		}
		p.expect(";")
		return &shader.ReturnStmt{X: x}
	case p.accept("discard"):
		p.fn.discard = true
		p.expect(";")
		return &shader.DiscardStmt{}
	case p.accept("break"):
		if p.loops+p.switches == 0 {
			p.fail("break outside loop or switch")
		}
		if p.accept("if") {
			b := &shader.IfStmt{Cond: p.cond(), Then: &shader.BlockStmt{List: []shader.Stmt{&shader.BreakStmt{}}}}
			p.expect(";")
			return b
		}
		p.expect(";")
		return &shader.BreakStmt{}
	case p.accept("continue"):
		if p.loops == 0 {
			p.fail("continue outside loop")
		}
		p.expect(";")
		return &shader.ContinueStmt{}
	case p.accept("if"):
		b := &shader.IfStmt{Cond: p.cond(), Then: p.block()}
		if p.accept("else") {
			if p.at("if") {
				b.Else = &shader.BlockStmt{List: []shader.Stmt{p.stmt()}}
			} else {
				b.Else = p.block()
			}
		}
		return b
	case p.accept("switch"):
		x := p.expr()
		if x.Type() != uintType && x.Type() != intType {
			p.fail("switch selector must be an integer")
		}
		s := &shader.SwitchStmt{X: x}
		p.switches++
		p.expect("{")
		for !p.accept("}") {
			if p.accept("default") {
				s.Cases = append(s.Cases, shader.SwitchCase{Default: true})
			} else {
				p.expect("case")
				for {
					c := shader.SwitchCase{Default: p.accept("default")}
					if !c.Default {
						c.Value = uint32(p.constInt(p.expr()))
					}
					s.Cases = append(s.Cases, c)
					if !p.accept(",") || p.at(":") || p.at("{") {
						break
					}
				}
			}
			p.accept(":")
			b := p.block()
			s.Cases[len(s.Cases)-1].Body = append(b.List, &shader.BreakStmt{})
		}
		p.switches--
		return s
	case p.at("for") || p.at("while") || p.at("loop"):
		kind := p.take()
		p.push()
		defer p.pop()
		s := &shader.LoopStmt{}
		switch kind {
		case "for":
			p.expect("(")
			if !p.at(";") {
				s.Init = p.simple()
			}
			p.expect(";")
			if !p.at(";") {
				s.Cond = p.cond()
			}
			p.expect(";")
			if !p.at(")") {
				s.Post = p.update()
			}
			p.expect(")")
		case "while":
			s.Cond = p.cond()
		}
		p.loops++
		if kind == "loop" {
			s.Body = &shader.BlockStmt{}
			p.expect("{")
			for !p.accept("}") {
				if p.accept("continuing") {
					s.Body.List = append(s.Body.List, p.block())
					p.expect("}")
					break
				}
				if v := p.stmt(); v != nil {
					s.Body.List = append(s.Body.List, v)
				}
			}
		} else {
			s.Body = p.block()
		}
		p.loops--
		return s
	}
	s := p.simple()
	p.expect(";")
	return s
}

func (p *parser) simple() shader.Stmt {
	if p.at("var") || p.at("const") || p.at("let") {
		kind := p.take()
		if kind == "var" && p.accept("<") {
			p.expect("function")
			p.expect(">")
		}
		v := &shader.Var{Name: p.id(), Storage: shader.Local, ReadOnly: kind != "var"}
		if p.accept(":") {
			v.Type = p.typ()
		}
		var init shader.Expr
		if p.accept("=") {
			init = p.expr()
			if kind == "let" && v.Type == nil {
				switch x := init.(type) {
				case *pointer:
					return p.alias(v, x)
				case *handle:
					p.declare(v.Name, x)
					return nil
				}
			}
			if v.Type == nil {
				v.Type = init.Type()
				if kind != "const" {
					init = p.coerce(init, v.Type)
				}
			} else {
				init = p.coerce(init, v.Type)
			}
		} else if v.Type == nil || v.ReadOnly {
			p.fail("initializer required")
		}
		p.localSize(v.Type)
		if kind == "const" {
			if !isLiteral(init) {
				p.fail("constant expression required")
			}
			p.declare(v.Name, init)
			return nil
		}
		p.declare(v.Name, v)
		return &shader.DeclStmt{Var: v, Init: init}
	}
	return &shader.ExprStmt{X: p.update()}
}

func (p *parser) update() shader.Expr {
	if p.accept("_") {
		p.expect("=")
		e := p.expr()
		switch e.(type) {
		case *handle, *pointer:
			return u32(0)
		}
		return e
	}
	x := p.postfix(false)
	op := p.current().text
	if op == ";" || op == ")" {
		switch x.(type) {
		case *shader.Call, *shader.Builtin:
			return x
		}
		p.fail("expected assignment or function call")
	}
	root := x
	for {
		switch v := root.(type) {
		case *shader.Index:
			root = v.X
			continue
		case *shader.Member:
			root = v.X
			continue
		case *shader.Swizzle:
			seen := uint8(0)
			for _, c := range v.Comps {
				if seen&(1<<c) != 0 {
					p.fail("duplicate component in assignment")
				}
				seen |= 1 << c
			}
			root = v.X
			continue
		case *shader.Ref:
			if v.Var.ReadOnly {
				p.fail("cannot assign to %q", v.Var.Name)
			}
		case *shader.Memory:
			if !v.Block.Writable {
				p.fail("cannot write to a read-only buffer")
			}
			if root != x {
				s, ok := x.(*shader.Swizzle)
				if !ok || s.X != root {
					p.fail("invalid buffer assignment")
				}
				m := *v
				m.T = s.T
				for _, c := range s.Comps {
					m.Offsets = append(m.Offsets, int(c)*4)
				}
				x = &m
			}
		default:
			p.fail("invalid assignment target")
		}
		break
	}
	p.take()
	if op == ">" && p.accept(">") {
		op = ">>"
	}
	if (op == ">>" || op == "<<") && p.accept("=") {
		op += "="
	}
	a := &shader.Assign{X: x}
	switch op {
	case "++", "--":
		if !x.Type().Scalar() || !integer(x.Type()) {
			p.fail("increment requires an integer")
		}
		a.Op = shader.Add
		if op == "--" {
			a.Op = shader.Sub
		}
		a.Y = literal(x.Type(), 1)
	case "=":
		a.Y = p.coerce(p.expr(), x.Type())
	default:
		a.Op = operators[strings.TrimSuffix(op, "=")].op
		if !strings.HasSuffix(op, "=") || a.Op == shader.NoOp || a.Op >= shader.Less {
			p.fail("invalid assignment operator")
		}
		y := p.expr()
		_, y = p.match(x, y)
		v := p.op(a.Op, x, y)
		if !v.Type().Same(x.Type()) {
			p.fail("invalid compound assignment")
		}
		if bin, ok := v.(*shader.Binary); ok {
			a.Op = bin.Op
			a.Y = y
		} else {
			a.Op = shader.NoOp
			a.Y = v
		}
	}
	return a
}
