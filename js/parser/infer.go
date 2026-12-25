package parser

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Function name inference, after V8's FuncNameInferrer: an anonymous
// function that gets no name from the language (o.f = function () {})
// still has one in V8's stack traces ("o.f"), made from the names of the
// expressions around it as the parser met them. The functions whose
// bodies V8 compiles lazily (all but parenthesized function expressions)
// infer from a fresh start, as V8 parses them only when first called.

type fniKind uint8

const (
	fniVar       fniKind = iota // an identifier reference
	fniLiteral                  // a property name
	fniEnclosing                // the name of the constructor around
)

type fniName struct {
	s    string
	kind fniKind
}

type fniState struct {
	names []fniName
	funcs []*string // InferredName fields waiting for a name
	depth int       // open while positive
	// shared counts the funcs that belong to the enclosing code, in a
	// concise arrow body (see fniBody)
	shared int
}

// fniEnter opens a state; fniExit(top) closes it, dropping the names
// pushed since.
func (p *Parser) fniEnter() int {
	p.fni.depth++
	return len(p.fni.names)
}

func (p *Parser) fniExit(top int) {
	if top <= len(p.fni.names) {
		p.fni.names = p.fni.names[:top]
	}
	p.fni.depth--
}

func (p *Parser) fniPush(s string, kind fniKind) {
	if p.fni.depth > 0 && s != "" && !(kind == fniLiteral && s == "prototype") {
		p.fni.names = append(p.fni.names, fniName{s, kind})
	}
}

// fniKey pushes the name of a computed member access: a string that is
// not an array index, else "<computed>".
func (p *Parser) fniKey(e Expr) {
	if s, ok := e.(*StringLit); ok && !isIndexString(s.Value) {
		p.fniPush(s.Value, fniLiteral)
		return
	}
	p.fniPush("<computed>", fniLiteral)
}

func (p *Parser) fniAddFunc(name *string) {
	if p.fni.depth > 0 {
		p.fni.funcs = append(p.fni.funcs, name)
	}
}

func (p *Parser) fniRemoveLast() {
	if p.fni.depth > 0 && len(p.fni.funcs) > 0 {
		if len(p.fni.funcs) == p.fni.shared {
			p.fni.shared--
		}
		p.fni.funcs = p.fni.funcs[:len(p.fni.funcs)-1]
	}
}

// fniInfer names the waiting functions after the names on the stack.
func (p *Parser) fniInfer() {
	if len(p.fni.funcs) == 0 {
		return
	}
	var b strings.Builder
	ns := p.fni.names
	for i, n := range ns {
		if n.kind == fniVar && i+1 < len(ns) && ns[i+1].kind == fniVar {
			continue // of consecutive variables, the last counts
		}
		if b.Len() > 0 {
			b.WriteByte('.')
		}
		b.WriteString(n.s)
	}
	name := b.String()
	for _, f := range p.fni.funcs {
		*f = name
	}
	p.fni.funcs = p.fni.funcs[:0]
	p.fni.shared = 0
}

// fniInferUnlessCall infers for an assignment or initializer, except when
// its value is a call (a = function () {}() names nothing).
func (p *Parser) fniInferUnlessCall(v Expr) {
	switch v.(type) {
	case *CallExpr, *NewExpr:
		p.fniRemoveLast()
	default:
		p.fniInfer()
	}
}

// fniBody starts inference afresh for a function body V8 would compile
// lazily, with the function's name if it looks like a constructor's, and
// returns the outer state, for fniBodyEnd. A concise arrow body (x => e)
// starts with no names but shares the functions waiting for one, as V8
// parses it in line: a call in it drops the last of them, an assignment
// names them. The functions it defines itself wait no longer than it.
func (p *Parser) fniBody(own string, concise bool) (outer fniState) {
	outer = p.fni
	// (the lists use the free end of the outer ones)
	p.fni = fniState{names: outer.names[len(outer.names):], depth: 1}
	if concise {
		p.fni.funcs, p.fni.shared = outer.funcs, len(outer.funcs)
	} else {
		p.fni.funcs = outer.funcs[len(outer.funcs):]
	}
	if r, _ := utf8.DecodeRuneInString(own); unicode.IsUpper(r) {
		p.fni.names = append(p.fni.names, fniName{own, fniEnclosing})
	}
	return outer
}

// fniBodyEnd goes on with the state that fniBody returned.
func (p *Parser) fniBodyEnd(outer fniState, concise bool) {
	if concise {
		outer.funcs = outer.funcs[:p.fni.shared]
	}
	p.fni = outer
}

func isIndexString(s string) bool {
	if s == "" || len(s) > 10 || (len(s) > 1 && s[0] == '0') {
		return false
	}
	n := uint64(0)
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
		n = n*10 + uint64(s[i]-'0')
	}
	return n < 1<<32-1
}
