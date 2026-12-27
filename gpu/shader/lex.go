package shader

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

type tokKind uint8

const (
	tEOF tokKind = iota
	tIdent
	tInt
	tUint
	tFloat
	tOp
	tNewline // (only while preprocessing)
)

type token struct {
	kind   tokKind
	space  bool // white space before it
	suffix bool // 1.0f
	line   int
	s      string
	hide   []string // macros not to expand it with again
}

// Error is a compile or link error at a line of a source string.
type Error struct {
	Line int
	Near string // the token it is at
	Msg  string
}

func (e *Error) Error() string {
	if e.Line == 0 {
		return "ERROR: " + e.Msg
	}
	return fmt.Sprintf("ERROR: 0:%d: '%s' : %s", e.Line, e.Near, e.Msg)
}

// stripComments replaces comments by a space (keeping the lines) and joins
// lines that end with a backslash.
func stripComments(src string) string {
	src = strings.ReplaceAll(strings.ReplaceAll(src, "\r\n", "\n"), "\r", "\n")
	var b strings.Builder
	b.Grow(len(src))
	held := 0 // newlines joined away, given back at the line's end
	for i := 0; i < len(src); i++ {
		switch c := src[i]; {
		case c == '\\' && i+1 < len(src) && src[i+1] == '\n':
			i++
			held++
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			for i < len(src) && src[i] != '\n' {
				if src[i] == '\\' && i+1 < len(src) && src[i+1] == '\n' {
					i++
					held++
				}
				i++
			}
			i--
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			end := strings.Index(src[i+2:], "*/")
			if end < 0 {
				end = len(src) - i - 2
			}
			held += strings.Count(src[i+2:i+2+end], "\n")
			b.WriteByte(' ')
			i += end + 3
		case c == '\n':
			b.WriteByte('\n')
			for ; held > 0; held-- {
				b.WriteByte('\n')
			}
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func isLetter(c byte) bool { return c == '_' || c|0x20 >= 'a' && c|0x20 <= 'z' }
func isDigit(c byte) bool  { return c >= '0' && c <= '9' }

var ops3 = []string{"<<=", ">>="}
var ops2 = []string{"++", "--", "+=", "-=", "*=", "/=", "%=", "&=", "|=", "^=", "==", "!=", "<=", ">=", "&&", "||", "^^", "<<", ">>", "##"}

// lex splits a source without comments into tokens, with newlines.
func lex(src string) ([]token, error) {
	var out []token
	line, space := 1, false
	add := func(k tokKind, s string) {
		out = append(out, token{kind: k, space: space, line: line, s: s})
		space = false
	}
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == '\n':
			add(tNewline, "\n")
			line++
			i++
		case c == ' ' || c == '\t' || c == '\v' || c == '\f':
			space = true
			i++
		case isLetter(c):
			j := i + 1
			for j < len(src) && (isLetter(src[j]) || isDigit(src[j])) {
				j++
			}
			add(tIdent, src[i:j])
			i = j
		case isDigit(c) || c == '.' && i+1 < len(src) && isDigit(src[i+1]):
			j, k := i, tInt
			if c == '0' && i+1 < len(src) && src[i+1]|0x20 == 'x' {
				j += 2
				for j < len(src) && (isDigit(src[j]) || src[j]|0x20 >= 'a' && src[j]|0x20 <= 'f') {
					j++
				}
			} else {
				for j < len(src) && isDigit(src[j]) {
					j++
				}
				if j < len(src) && src[j] == '.' {
					k = tFloat
					for j++; j < len(src) && isDigit(src[j]); {
						j++
					}
				}
				if j < len(src) && src[j]|0x20 == 'e' {
					e := j + 1
					if e < len(src) && (src[e] == '+' || src[e] == '-') {
						e++
					}
					if e < len(src) && isDigit(src[e]) {
						for k = tFloat; e < len(src) && isDigit(src[e]); {
							e++
						}
						j = e
					}
				}
			}
			end := j
			switch {
			case k == tInt && j < len(src) && src[j]|0x20 == 'u':
				k = tUint
				j++
			case j < len(src) && src[j]|0x20 == 'f' && k == tFloat:
				j++
			}
			if hex := src[i:end]; k != tFloat && len(hex) > 1 && hex[0] == '0' && (hex[1]|0x20 == 'x' && len(hex) == 2 || hex[1]|0x20 != 'x' && strings.ContainsAny(hex, "89")) {
				return nil, &Error{line, hex, "invalid number"}
			}
			if j < len(src) && isLetter(src[j]) {
				return nil, &Error{line, src[i : j+1], "invalid number"}
			}
			add(k, src[i:end])
			out[len(out)-1].suffix = k == tFloat && j > end
			i = j
		default:
			n := 1
			for _, o := range ops3 {
				if strings.HasPrefix(src[i:], o) {
					n = 3
				}
			}
			if n == 1 {
				for _, o := range ops2 {
					if strings.HasPrefix(src[i:], o) {
						n = 2
						break
					}
				}
			}
			if n == 1 && !strings.ContainsRune("+-*/%<>=!&|^~?:;,.()[]{}#", rune(c)) {
				return nil, &Error{line, string(rune(c)), "invalid character"}
			}
			add(tOp, src[i:i+n])
			i += n
		}
	}
	add(tNewline, "\n")
	return out, nil
}

// parseInt reads an integer literal: decimal, octal or hexadecimal.
func parseInt(s string) (uint32, bool) {
	base := 10
	switch {
	case len(s) > 2 && s[0] == '0' && s[1]|0x20 == 'x':
		s, base = s[2:], 16
	case len(s) > 1 && s[0] == '0':
		s, base = s[1:], 8
	}
	v, err := strconv.ParseUint(s, base, 64)
	return uint32(v), err == nil && v <= math.MaxUint32
}

func parseFloat(s string) float32 {
	v, _ := strconv.ParseFloat(s, 32) // (out of range: ±Inf)
	return float32(v)
}

// ---------------------------------------------------------------------------
// Preprocessor

type macro struct {
	fn     bool
	params []string
	body   []token
	fixed  bool // predefined
}

type preprocessor struct {
	toks    []token
	pos     int
	macros  map[string]*macro
	out     []token
	version int
	// exts are the extensions a context has (name to macro defined), on
	// those the shader turns on
	exts, on map[string]bool
	shift    int // what #line adds to the lines
	// #pragma STDGL invariant(all)
	invariantAll bool
}

// preprocess expands a source to tokens without newlines.
// preprocess runs a shader's directives; longest is how long names may be.
func preprocess(src string, exts map[string]bool, longest int) (*preprocessor, error) {
	toks, err := lex(stripComments(src))
	if err != nil {
		return nil, err
	}
	p := &preprocessor{toks: toks, macros: map[string]*macro{}, version: 100, exts: exts, on: map[string]bool{}}
	num := func(name string, v int) {
		p.macros[name] = &macro{fixed: true, body: []token{{kind: tInt, s: strconv.Itoa(v)}}}
	}
	num("GL_ES", 1)
	num("GL_FRAGMENT_PRECISION_HIGH", 1)
	for e := range exts {
		num(e, 1)
	}
	// #version must be the first thing in a shader
	i := 0
	for i < len(toks) && toks[i].kind == tNewline {
		i++
	}
	if i+2 < len(toks) && toks[i].s == "#" && toks[i+1].s == "version" {
		v := toks[i+2]
		switch {
		case v.s == "300" && toks[i+3].s == "es":
			p.version = 300
		case v.s == "100" && toks[i+3].kind == tNewline:
		default:
			return nil, &Error{v.line, v.s, "client/version number not supported"}
		}
		if p.version == 300 && i > 0 {
			return nil, &Error{toks[i].line, "#version", "directive must occur on the first line of the shader"}
		}
		for i < len(toks) && toks[i].kind != tNewline {
			i++
		}
		p.pos = i
	}
	for _, t := range toks {
		if t.kind == tIdent && len(t.s) > longest {
			return nil, &Error{t.line, t.s, "token too long"}
		}
	}
	num("__VERSION__", p.version)
	p.macros["__LINE__"] = &macro{fixed: true}
	num("__FILE__", 0)
	return p, p.run()
}

type ppCond struct{ on, taken, els, outer bool }

func (p *preprocessor) run() error {
	var conds []ppCond
	active := true
	for p.pos < len(p.toks) {
		t := p.toks[p.pos]
		if t.kind == tNewline {
			p.pos++
			continue
		}
		start := p.pos == 0 || p.toks[p.pos-1].kind == tNewline
		if t.s != "#" || !start {
			// text up to the next directive (macro calls may span lines)
			end := p.pos
			for end < len(p.toks) && !(p.toks[end].s == "#" && end > 0 && p.toks[end-1].kind == tNewline) {
				end++
			}
			if active {
				var text []token
				for _, x := range p.toks[p.pos:end] {
					if x.kind != tNewline {
						x.line += p.shift
						text = append(text, x)
					}
				}
				ex, err := p.expand(text, false)
				if err != nil {
					return err
				}
				p.out = append(p.out, ex...)
			}
			p.pos = end
			continue
		}
		p.pos++
		end := p.pos
		for p.toks[end].kind != tNewline {
			end++
		}
		d := p.toks[p.pos:end]
		p.pos = end
		if len(d) == 0 {
			continue
		}
		name, args := d[0].s, d[1:]
		fail := func(at, msg string) error { return &Error{t.line + p.shift, at, msg} }
		switch name {
		case "if", "ifdef", "ifndef":
			c := ppCond{outer: active}
			if active {
				var err error
				if name == "if" {
					c.on, err = p.condition(args, t.line+p.shift)
				} else {
					if len(args) == 0 || args[0].kind != tIdent {
						return fail(name, "macro name missing")
					}
					c.on = (p.macros[args[0].s] != nil) == (name == "ifdef")
				}
				if err != nil {
					return err
				}
			}
			c.taken = c.on
			conds = append(conds, c)
			active = c.on
			continue
		case "elif", "else", "endif":
			if len(conds) == 0 {
				return fail(name, "directive found without a matching #if")
			}
			c := &conds[len(conds)-1]
			if name == "endif" {
				active = c.outer
				conds = conds[:len(conds)-1]
				continue
			}
			if c.els {
				return fail(name, "directive found after #else")
			}
			c.els = name == "else"
			c.on = c.outer && !c.taken
			if c.on && name == "elif" {
				on, err := p.condition(args, t.line+p.shift)
				if err != nil {
					return err
				}
				c.on = on
			}
			c.taken = c.taken || c.on
			active = c.on
			continue
		}
		if !active {
			continue
		}
		switch name {
		case "define":
			if len(args) == 0 || args[0].kind != tIdent {
				return fail(name, "macro name missing")
			}
			n := args[0].s
			if m := p.macros[n]; m != nil && m.fixed || strings.HasPrefix(n, "GL_") || n == "defined" {
				return fail(n, "macro name is reserved")
			}
			m := &macro{body: args[1:]}
			if len(args) > 1 && args[1].s == "(" && !args[1].space {
				m.fn = true
				i := 2
				for ; i < len(args) && args[i].s != ")"; i++ {
					if args[i].kind == tIdent {
						if slices.Contains(m.params, args[i].s) {
							return fail(args[i].s, "duplicate macro parameter name")
						}
						m.params = append(m.params, args[i].s)
					} else if args[i].s != "," {
						return fail(args[i].s, "invalid macro parameter")
					}
				}
				if i == len(args) {
					return fail(n, "macro parameter list not closed")
				}
				m.body = args[i+1:]
			}
			if old := p.macros[n]; old != nil && !sameMacro(old, m) {
				return fail(n, "macro redefined")
			}
			p.macros[n] = m
		case "undef":
			if len(args) == 0 || args[0].kind != tIdent {
				return fail(name, "macro name missing")
			}
			if m := p.macros[args[0].s]; m != nil && m.fixed {
				return fail(args[0].s, "predefined macro undefined")
			}
			delete(p.macros, args[0].s)
		case "error":
			var b strings.Builder
			for i, a := range args {
				if i > 0 && a.space {
					b.WriteByte(' ')
				}
				b.WriteString(a.s)
			}
			return fail("error", b.String())
		case "pragma":
			if len(args) == 5 && args[0].s == "STDGL" && args[1].s == "invariant" && args[3].s == "all" {
				p.invariantAll = true
			}
		case "line":
			ex, err := p.expand(args, false)
			if err != nil {
				return err
			}
			if len(ex) == 0 || ex[0].kind != tInt {
				return fail("line", "invalid line number")
			}
			n, _ := parseInt(ex[0].s)
			p.shift = int(int32(n)) - t.line - 1
		case "extension":
			if len(args) < 3 || args[1].s != ":" {
				return fail(name, "invalid extension directive")
			}
			n, how := args[0].s, args[2].s
			if how != "enable" && how != "require" && how != "warn" && how != "disable" {
				return fail(how, "invalid extension behavior")
			}
			switch {
			case n == "all":
				if how == "enable" || how == "require" {
					return fail(n, "extension cannot have '"+how+"' behavior")
				}
			case !p.exts[n] && how == "require":
				return fail(n, "extension is not supported")
			default:
				p.on[n] = p.exts[n] && how != "disable"
			}
		case "version":
			return fail("version", "directive must occur before anything else, except for comments and white space")
		default:
			return fail(name, "invalid directive name")
		}
	}
	if len(conds) > 0 {
		return &Error{p.toks[len(p.toks)-1].line, "endif", "unterminated conditional directive"}
	}
	return nil
}

func sameMacro(a, b *macro) bool {
	if a.fn != b.fn || len(a.params) != len(b.params) || len(a.body) != len(b.body) {
		return false
	}
	for i := range a.params {
		if a.params[i] != b.params[i] {
			return false
		}
	}
	for i := range a.body {
		if a.body[i].s != b.body[i].s {
			return false
		}
	}
	return true
}

func hidden(t token, name string) bool {
	for _, h := range t.hide {
		if h == name {
			return true
		}
	}
	return false
}

// expand replaces the macros in a list of tokens. In a condition it leaves
// what defined asks for alone.
func (p *preprocessor) expand(in []token, cond bool) ([]token, error) {
	plain := true
	for _, t := range in {
		if t.kind == tIdent && p.macros[t.s] != nil {
			plain = false
			break
		}
	}
	if plain {
		return in, nil
	}
	var out []token
	work := append([]token(nil), in...)
	for len(work) > 0 {
		t := work[0]
		work = work[1:]
		m := p.macros[t.s]
		if cond && t.s == "defined" {
			n := 1
			if len(work) > 0 && work[0].s == "(" {
				n = 3
			}
			n = min(n, len(work))
			out = append(append(out, t), work[:n]...)
			work = work[n:]
			continue
		}
		if t.kind != tIdent || m == nil || hidden(t, t.s) {
			out = append(out, t)
			continue
		}
		if t.s == "__LINE__" {
			out = append(out, token{kind: tInt, line: t.line, s: strconv.Itoa(t.line)})
			continue
		}
		var args [][]token
		if m.fn {
			if len(work) == 0 || work[0].s != "(" {
				out = append(out, t)
				continue
			}
			depth, i := 0, 1
			args = [][]token{nil}
			for ; ; i++ {
				if i >= len(work) {
					return nil, &Error{t.line, t.s, "unterminated macro invocation"}
				}
				a := work[i]
				if depth == 0 && a.s == ")" {
					break
				}
				if depth == 0 && a.s == "," {
					args = append(args, nil)
					continue
				}
				switch a.s {
				case "(":
					depth++
				case ")":
					depth--
				}
				args[len(args)-1] = append(args[len(args)-1], a)
			}
			work = work[i+1:]
			if len(m.params) == 0 && len(args) == 1 && len(args[0]) == 0 {
				args = nil
			}
			if len(args) != len(m.params) {
				return nil, &Error{t.line, t.s, "incorrect number of arguments to macro"}
			}
		}
		hide := append(append([]string(nil), t.hide...), t.s)
		var rep []token
		for _, b := range m.body {
			if b.kind == tIdent && m.fn {
				at := -1
				for i, n := range m.params {
					if n == b.s {
						at = i
					}
				}
				if at >= 0 {
					ex, err := p.expand(args[at], cond)
					if err != nil {
						return nil, err
					}
					rep = append(rep, ex...)
					continue
				}
			}
			b.hide = hide
			b.line = t.line
			rep = append(rep, b)
		}
		if len(out)+len(rep) > 1<<20 {
			return nil, &Error{t.line, t.s, "macro expansion too large"}
		}
		work = append(rep, work...)
	}
	return out, nil
}

// condition evaluates the expression of an #if.
func (p *preprocessor) condition(in []token, line int) (bool, error) {
	ex, err := p.expand(in, true)
	if err != nil {
		return false, err
	}
	c := &ppExpr{p: p, toks: ex, line: line}
	v := c.binary(0)
	if c.err == nil && c.pos < len(c.toks) {
		c.fail("unexpected token in the condition")
	}
	return v != 0, c.err
}

type ppExpr struct {
	p    *preprocessor
	toks []token
	pos  int
	line int
	err  error
	// in an operand of && or || that doesn't count
	skipped int
}

func (c *ppExpr) fail(msg string) {
	if c.err == nil {
		near := "if"
		if c.pos < len(c.toks) {
			near = c.toks[c.pos].s
		}
		c.err = &Error{c.line, near, msg}
	}
}

func (c *ppExpr) next() string {
	if c.pos < len(c.toks) {
		return c.toks[c.pos].s
	}
	return ""
}

var ppPrec = map[string]int{"||": 1, "&&": 2, "|": 3, "^": 4, "&": 5, "==": 6, "!=": 6, "<": 7, ">": 7, "<=": 7, ">=": 7, "<<": 8, ">>": 8, "+": 9, "-": 9, "*": 10, "/": 10, "%": 10}

func (c *ppExpr) binary(prec int) int64 {
	x := c.unary()
	for c.err == nil {
		op := c.next()
		q := ppPrec[op]
		if q == 0 || q <= prec {
			return x
		}
		c.pos++
		skip := op == "&&" && x == 0 || op == "||" && x != 0
		if skip {
			c.skipped++
		}
		y := c.binary(q)
		if skip {
			c.skipped--
		}
		truth := func(b bool) int64 {
			if b {
				return 1
			}
			return 0
		}
		switch op {
		case "||":
			x = truth(x != 0 || y != 0)
		case "&&":
			x = truth(x != 0 && y != 0)
		case "|":
			x |= y
		case "^":
			x ^= y
		case "&":
			x &= y
		case "==":
			x = truth(x == y)
		case "!=":
			x = truth(x != y)
		case "<":
			x = truth(x < y)
		case ">":
			x = truth(x > y)
		case "<=":
			x = truth(x <= y)
		case ">=":
			x = truth(x >= y)
		case "<<":
			x <<= uint64(y) & 63
		case ">>":
			x >>= uint64(y) & 63
		case "+":
			x += y
		case "-":
			x -= y
		case "*":
			x *= y
		default:
			if y == 0 {
				if c.err == nil && c.skipped == 0 {
					c.err = &Error{c.line, strconv.FormatInt(x, 10) + " " + op + " 0", "division by zero"}
				}
				x = 0
			} else if op == "/" {
				x /= y
			} else {
				x %= y
			}
		}
	}
	return x
}

func (c *ppExpr) unary() int64 {
	if c.pos >= len(c.toks) {
		c.fail("unexpected end of the condition")
		return 0
	}
	t := c.toks[c.pos]
	c.pos++
	switch {
	case t.kind == tInt:
		v, ok := parseInt(t.s)
		if !ok {
			c.fail("integer overflow")
		}
		return int64(v)
	case t.s == "defined":
		paren := c.next() == "("
		if paren {
			c.pos++
		}
		if c.pos >= len(c.toks) || c.toks[c.pos].kind != tIdent {
			c.fail("macro name missing")
			return 0
		}
		n := c.next()
		c.pos++
		if paren {
			if c.next() != ")" {
				c.fail("expected ')'")
				return 0
			}
			c.pos++
		}
		if c.p.macros[n] != nil {
			return 1
		}
		return 0
	case t.kind == tIdent:
		if c.skipped == 0 {
			c.pos--
			c.fail("unexpected token after conditional expression")
		}
		return 0
	case t.s == "(":
		v := c.binary(0)
		if c.next() != ")" {
			c.fail("expected ')'")
			return 0
		}
		c.pos++
		return v
	case t.s == "-":
		return -c.unary()
	case t.s == "+":
		return c.unary()
	case t.s == "~":
		return ^c.unary()
	case t.s == "!":
		if c.unary() == 0 {
			return 1
		}
		return 0
	}
	c.pos--
	c.fail("unexpected token in the condition")
	return 0
}
