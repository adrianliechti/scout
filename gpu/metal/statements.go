package metal

import (
	"fmt"
	"strings"

	"github.com/adrianliechti/scout/gpu/shader"
)

func (e *emitter) function(f *shader.Func) {
	var args []string
	for _, v := range f.Params {
		t := e.typ(v.Type)
		if v.Out {
			t = "thread " + t + "&"
		}
		args = append(args, t+" "+e.name(v))
	}
	e.printf("    %s %s(%s) {\n", e.typ(f.Result), e.funcs[f], strings.Join(args, ", "))
	e.statements(f.Body.List)
	if f.Result.Basic != shader.Void {
		e.printf("    return {};\n")
	}
	e.printf("    }\n")
}

func (e *emitter) statements(list []shader.Stmt) {
	for _, s := range list {
		e.statement(s)
	}
}

func (e *emitter) statement(s shader.Stmt) {
	switch v := s.(type) {
	case nil:
	case *shader.BlockStmt:
		e.printf("{\n")
		e.statements(v.List)
		e.printf("}\n")
	case *shader.DeclStmt:
		init := "{}"
		if v.Init != nil {
			init = e.expr(v.Init)
		}
		e.printf("%s %s = %s;\n", e.typ(v.Var.Type), e.name(v.Var), init)
	case *shader.ExprStmt:
		e.printf("%s;\n", e.expr(v.X))
	case *shader.IfStmt:
		e.printf("if (%s) ", e.expr(v.Cond))
		e.statement(v.Then)
		if v.Else != nil {
			e.printf("else ")
			e.statement(v.Else)
		}
	case *shader.LoopStmt:
		e.loop(v)
	case *shader.SwitchStmt:
		// A GLSL case can fall through a declaration. Hoist storage so
		// jumping to the next label never skips a C++ initialization.
		e.printf("{\n")
		for _, c := range v.Cases {
			for _, s := range c.Body {
				if d, ok := s.(*shader.DeclStmt); ok {
					e.printf("%s %s{};\n", e.typ(d.Var.Type), e.name(d.Var))
				}
			}
		}
		e.printf("switch (%s) {\n", e.expr(v.X))
		for _, c := range v.Cases {
			if c.Default {
				e.printf("default:;\n")
			} else {
				e.printf("case %s:;\n", literal(v.X.Type().Basic, c.Value))
			}
			for _, s := range c.Body {
				if d, ok := s.(*shader.DeclStmt); ok {
					if d.Init != nil {
						e.printf("%s = %s;\n", e.name(d.Var), e.expr(d.Init))
					}
				} else {
					e.statement(s)
				}
			}
		}
		e.printf("}}\n")
	case *shader.ReturnStmt:
		e.printf("return %s;\n", e.expr(v.X))
	case *shader.BreakStmt:
		e.printf("break;\n")
	case *shader.ContinueStmt:
		e.printf("continue;\n")
	case *shader.DiscardStmt:
		e.printf("discard_fragment();\n")
	default:
		e.fail("unknown statement %T", s)
	}
}

func (e *emitter) loop(l *shader.LoopStmt) {
	// As in soft, bound the total number of loop iterations of a shader
	// invocation, including iterations in its callees.
	e.printf("{\n")
	if init, ok := l.Init.(*shader.BlockStmt); ok {
		e.statements(init.List)
	} else {
		e.statement(l.Init)
	}
	cond := "iterations < 262144u"
	if l.Cond != nil {
		cond += " && (" + e.expr(l.Cond) + ")"
	}
	if l.CondVar != nil {
		cond = "bool " + e.name(l.CondVar) + " = " + cond
	}
	if l.Do {
		e.printf("do {\n")
	} else {
		e.printf("for (; %s; %s) {\n", cond, e.expr(l.Post))
	}
	e.printf("++iterations;\n")
	e.statements(l.Body.List)
	if l.Do {
		e.printf("} while (%s);\n", cond)
	} else {
		e.printf("}\n")
	}
	e.printf("}\n")
}

// Calls with out parameters copy values in and out. Direct references
// would alias arguments and also wouldn't work for swizzles. Save a
// subscript's value just once, including for expressions such as a[i++].
func (e *emitter) destination(x shader.Expr, init *strings.Builder) string {
	switch v := x.(type) {
	case *shader.Ref:
		return e.name(v.Var)
	case *shader.Member:
		return fmt.Sprintf("%s.m%d", e.destination(v.X, init), v.Field)
	case *shader.Index:
		base := e.destination(v.X, init)
		name := fmt.Sprintf("sub%d", init.Len())
		fmt.Fprintf(init, "uint %s = %s; ", name, e.index(v))
		return base + "[" + name + "]"
	case *shader.Swizzle:
		return e.destination(v.X, init) + "." + swizzle(v)
	}
	e.fail("invalid destination %T", x)
	return ""
}

func (e *emitter) call(name string, args []shader.Expr, params []*shader.Var, result *shader.Type) string {
	var init, after strings.Builder
	var values []string
	for i, x := range args {
		if !params[i].Out {
			values = append(values, e.expr(x))
			continue
		}
		tmp := "arg" + fmt.Sprint(i)
		dest := e.destination(x, &init)
		start := "{}"
		if params[i].In {
			start = dest
		}
		fmt.Fprintf(&init, "%s %s = %s; ", e.typ(x.Type()), tmp, start)
		fmt.Fprintf(&after, "%s = %s; ", dest, tmp)
		values = append(values, tmp)
	}
	call := name + "(" + strings.Join(values, ", ") + ")"
	if init.Len() == 0 {
		return call
	}
	ret := ""
	if result.Basic != shader.Void {
		call = "auto value = " + call
		ret = "return value;"
	}
	return "([&]() { " + init.String() + call + "; " + after.String() + ret + " }())"
}
