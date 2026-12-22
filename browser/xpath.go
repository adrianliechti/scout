package browser

// XPath 1.0 (https://www.w3.org/TR/xpath-10/) over the DOM's html.Node tree:
// lexer, parser and evaluator. The DOM bindings (document.evaluate,
// XPathResult...) live in js_xpath.go.
//
// Data model: the root node is the root of the context node's tree (the
// document for connected nodes); elements, text (Text and CDATASection),
// comments and processing instructions map to their DOM nodes; attribute
// nodes are (owner element, index in Attr). Namespace declarations are not
// attributes, and there are no namespace nodes (the namespace axis is
// empty, as in browsers). Doctypes are not part of the model.
//
// Every traversal is iterative: trees can be arbitrarily deep.

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/adrianliechti/scout/html"
)

// xpathError is raised while compiling or evaluating an expression. code is a
// DOMException name, or "TypeError".
type xpathError struct{ code, msg string }

func (e *xpathError) Error() string { return e.code + ": " + e.msg }

func xfail(code, format string, args ...any) {
	panic(&xpathError{code, fmt.Sprintf(format, args...)})
}

// xcatch turns an xpathError panic into *err; other panics (JavaScript
// exceptions thrown by a namespace resolver...) propagate.
func xcatch(err *error) {
	if r := recover(); r != nil {
		if xe, ok := r.(*xpathError); ok {
			*err = xe
			return
		}
		panic(r)
	}
}

// ---------------------------------------------------------------------------
// Lexer

type xtokKind uint8

const (
	xtEOF xtokKind = iota
	xtLParen
	xtRParen
	xtLBracket
	xtRBracket
	xtDot
	xtDotDot
	xtAt
	xtComma
	xtColonColon
	xtNameTest // *, prefix:*, QName
	xtNodeType // comment, text, processing-instruction, node (before "(")
	xtOp       // and or mod div / // | + - = != < <= > >= *
	xtFunc     // function name (before "(")
	xtAxis     // axis name (before "::")
	xtLiteral
	xtNumber
	xtVar
)

type xtoken struct {
	kind xtokKind
	s    string
	num  float64
}

func xIsNameStart(r rune) bool { return r == '_' || unicode.IsLetter(r) }

func xIsNameChar(r rune) bool {
	return xIsNameStart(r) || r == '-' || r == '.' || unicode.IsDigit(r) || r == 0xB7 ||
		unicode.In(r, unicode.Mn, unicode.Mc, unicode.Lm, unicode.Nd)
}

func xIsSpace(b byte) bool { return b == ' ' || b == '\t' || b == '\r' || b == '\n' }

func xIsDigit(b byte) bool { return b >= '0' && b <= '9' }

func xlex(src string) []xtoken {
	var toks []xtoken
	n := len(src)
	i := 0
	add := func(k xtokKind, s string) { toks = append(toks, xtoken{kind: k, s: s}) }
	readNCName := func() string {
		start := i
		for i < n {
			r, sz := utf8.DecodeRuneInString(src[i:])
			if i == start && !xIsNameStart(r) || i > start && !xIsNameChar(r) {
				break
			}
			i += sz
		}
		return src[start:i]
	}
	for {
		for i < n && xIsSpace(src[i]) {
			i++
		}
		if i >= n {
			return toks
		}
		// XPath 1.0 §3.7: after a token other than @ :: ( [ , or an
		// operator, * is the multiply operator and a name an operator name.
		opContext := false
		if k := len(toks); k > 0 {
			switch toks[k-1].kind {
			case xtAt, xtColonColon, xtLParen, xtLBracket, xtComma, xtOp:
			default:
				opContext = true
			}
		}
		ch := src[i]
		switch {
		case ch == '(':
			add(xtLParen, "(")
			i++
		case ch == ')':
			add(xtRParen, ")")
			i++
		case ch == '[':
			add(xtLBracket, "[")
			i++
		case ch == ']':
			add(xtRBracket, "]")
			i++
		case ch == '@':
			add(xtAt, "@")
			i++
		case ch == ',':
			add(xtComma, ",")
			i++
		case ch == ':':
			if i+1 < n && src[i+1] == ':' {
				add(xtColonColon, "::")
				i += 2
			} else {
				xfail("SyntaxError", "unexpected ':'")
			}
		case ch == '.' && i+1 < n && src[i+1] == '.':
			add(xtDotDot, "..")
			i += 2
		case ch == '.' && !(i+1 < n && xIsDigit(src[i+1])):
			add(xtDot, ".")
			i++
		case ch == '.' || xIsDigit(ch):
			start := i
			for i < n && xIsDigit(src[i]) {
				i++
			}
			if i < n && src[i] == '.' {
				i++
				for i < n && xIsDigit(src[i]) {
					i++
				}
			}
			f, err := strconv.ParseFloat(src[start:i], 64)
			if err != nil {
				xfail("SyntaxError", "bad number")
			}
			toks = append(toks, xtoken{kind: xtNumber, s: src[start:i], num: f})
		case ch == '"' || ch == '\'':
			j := strings.IndexByte(src[i+1:], ch)
			if j < 0 {
				xfail("SyntaxError", "unterminated string literal")
			}
			add(xtLiteral, src[i+1:i+1+j])
			i += j + 2
		case ch == '$':
			i++
			name := readNCName()
			if name == "" {
				xfail("SyntaxError", "bad variable reference")
			}
			if i+1 < n && src[i] == ':' && src[i+1] != ':' {
				i++
				local := readNCName()
				if local == "" {
					xfail("SyntaxError", "bad variable reference")
				}
				name += ":" + local
			}
			add(xtVar, name)
		case ch == '/':
			if i+1 < n && src[i+1] == '/' {
				add(xtOp, "//")
				i += 2
			} else {
				add(xtOp, "/")
				i++
			}
		case ch == '|' || ch == '+' || ch == '-' || ch == '=':
			add(xtOp, src[i:i+1])
			i++
		case ch == '!':
			if i+1 < n && src[i+1] == '=' {
				add(xtOp, "!=")
				i += 2
			} else {
				xfail("SyntaxError", "unexpected '!'")
			}
		case ch == '<' || ch == '>':
			if i+1 < n && src[i+1] == '=' {
				add(xtOp, src[i:i+2])
				i += 2
			} else {
				add(xtOp, src[i:i+1])
				i++
			}
		case ch == '*':
			i++
			if opContext {
				add(xtOp, "*")
			} else {
				add(xtNameTest, "*")
			}
		default:
			r, _ := utf8.DecodeRuneInString(src[i:])
			if !xIsNameStart(r) {
				xfail("SyntaxError", "unexpected character %q", r)
			}
			name := readNCName()
			if opContext {
				switch name {
				case "and", "or", "mod", "div":
					add(xtOp, name)
					continue
				}
				xfail("SyntaxError", "unexpected name %q", name)
			}
			if i+1 < n && src[i] == ':' && src[i+1] != ':' {
				if src[i+1] == '*' {
					add(xtNameTest, name+":*")
					i += 2
					continue
				}
				i++
				local := readNCName()
				if local == "" {
					xfail("SyntaxError", "bad qualified name")
				}
				name += ":" + local
			}
			j := i
			for j < n && xIsSpace(src[j]) {
				j++
			}
			switch {
			case j < n && src[j] == '(':
				switch name {
				case "comment", "text", "processing-instruction", "node":
					add(xtNodeType, name)
				default:
					add(xtFunc, name)
				}
			case j+1 < n && src[j] == ':' && src[j+1] == ':':
				add(xtAxis, name)
			default:
				add(xtNameTest, name)
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Syntax tree

type xaxis uint8

const (
	axAncestor xaxis = iota
	axAncestorOrSelf
	axAttribute
	axChild
	axDescendant
	axDescendantOrSelf
	axFollowing
	axFollowingSibling
	axNamespace
	axParent
	axPreceding
	axPrecedingSibling
	axSelf
)

var xaxisNames = map[string]xaxis{
	"ancestor": axAncestor, "ancestor-or-self": axAncestorOrSelf, "attribute": axAttribute,
	"child": axChild, "descendant": axDescendant, "descendant-or-self": axDescendantOrSelf,
	"following": axFollowing, "following-sibling": axFollowingSibling, "namespace": axNamespace,
	"parent": axParent, "preceding": axPreceding, "preceding-sibling": axPrecedingSibling, "self": axSelf,
}

func (a xaxis) reverse() bool {
	return a == axAncestor || a == axAncestorOrSelf || a == axPreceding || a == axPrecedingSibling
}

type xtestKind uint8

const (
	ntNode    xtestKind = iota // node()
	ntText                     // text()
	ntComment                  // comment()
	ntPI                       // processing-instruction('target'?)
	ntAny                      // *
	ntNSAny                    // prefix:*
	ntName                     // QName
)

type xnodeTest struct {
	kind      xtestKind
	local     string // name test local part, PI target
	lower     string // local, ASCII-lowercased (HTML elements in HTML documents)
	ns        string // namespace URI of a prefixed test
	hasNS     bool   // the name test had a prefix
	hasTarget bool   // processing-instruction('target')
}

type xstep struct {
	axis  xaxis
	test  xnodeTest
	preds []xexpr
}

type xexpr any

type (
	xLit    struct{ s string }
	xNum    struct{ v float64 }
	xVarRef struct{ name string }
	xNeg    struct{ e xexpr }
	xBin    struct {
		op   string
		l, r xexpr
	}
	xUnion struct{ l, r xexpr }
	xCall  struct {
		fn   xfn
		args []xexpr
	}
	xFilter struct {
		prim  xexpr
		preds []xexpr
	}
	xPath struct {
		filter   xexpr // nil for a location path
		absolute bool
		steps    []*xstep
	}
)

type xvt uint8

const (
	xvNodes xvt = iota
	xvNum
	xvStr
	xvBool
	xvUnknown
)

type xfn uint8

const (
	fnLast xfn = iota
	fnPosition
	fnCount
	fnID
	fnLocalName
	fnNamespaceURI
	fnName
	fnString
	fnConcat
	fnStartsWith
	fnContains
	fnSubstringBefore
	fnSubstringAfter
	fnSubstring
	fnStringLength
	fnNormalizeSpace
	fnTranslate
	fnBoolean
	fnNot
	fnTrue
	fnFalse
	fnLang
	fnNumber
	fnSum
	fnFloor
	fnCeiling
	fnRound
)

type xfnInfo struct {
	fn       xfn
	min, max int // max < 0: unbounded
	typ      xvt
}

var xfuncs = map[string]xfnInfo{
	"last": {fnLast, 0, 0, xvNum}, "position": {fnPosition, 0, 0, xvNum},
	"count": {fnCount, 1, 1, xvNum}, "id": {fnID, 1, 1, xvNodes},
	"local-name": {fnLocalName, 0, 1, xvStr}, "namespace-uri": {fnNamespaceURI, 0, 1, xvStr},
	"name": {fnName, 0, 1, xvStr}, "string": {fnString, 0, 1, xvStr},
	"concat": {fnConcat, 2, -1, xvStr}, "starts-with": {fnStartsWith, 2, 2, xvBool},
	"contains": {fnContains, 2, 2, xvBool}, "substring-before": {fnSubstringBefore, 2, 2, xvStr},
	"substring-after": {fnSubstringAfter, 2, 2, xvStr}, "substring": {fnSubstring, 2, 3, xvStr},
	"string-length": {fnStringLength, 0, 1, xvNum}, "normalize-space": {fnNormalizeSpace, 0, 1, xvStr},
	"translate": {fnTranslate, 3, 3, xvStr}, "boolean": {fnBoolean, 1, 1, xvBool},
	"not": {fnNot, 1, 1, xvBool}, "true": {fnTrue, 0, 0, xvBool}, "false": {fnFalse, 0, 0, xvBool},
	"lang": {fnLang, 1, 1, xvBool}, "number": {fnNumber, 0, 1, xvNum}, "sum": {fnSum, 1, 1, xvNum},
	"floor": {fnFloor, 1, 1, xvNum}, "ceiling": {fnCeiling, 1, 1, xvNum}, "round": {fnRound, 1, 1, xvNum},
}

// ---------------------------------------------------------------------------
// Parser

type xpathExpr struct {
	src  string
	root xexpr
}

type xparser struct {
	toks    []xtoken
	pos     int
	resolve func(prefix string) (string, bool)
}

// compileXPath parses src. resolve maps namespace prefixes to URIs (nil: no
// prefix can be resolved).
func compileXPath(src string, resolve func(prefix string) (string, bool)) (expr *xpathExpr, err error) {
	defer xcatch(&err)
	p := &xparser{toks: xlex(src), resolve: resolve}
	if len(p.toks) == 0 {
		xfail("SyntaxError", "empty expression")
	}
	e := p.parseExpr()
	if p.peek().kind != xtEOF {
		xfail("SyntaxError", "unexpected token %q", p.peek().s)
	}
	return &xpathExpr{src: src, root: e}, nil
}

func (p *xparser) peek() xtoken {
	if p.pos < len(p.toks) {
		return p.toks[p.pos]
	}
	return xtoken{kind: xtEOF}
}

func (p *xparser) next() xtoken {
	t := p.peek()
	if p.pos < len(p.toks) {
		p.pos++
	}
	return t
}

func (p *xparser) isOp(s string) bool {
	t := p.peek()
	return t.kind == xtOp && t.s == s
}

func (p *xparser) expect(k xtokKind, what string) {
	if p.next().kind != k {
		xfail("SyntaxError", "expected %s", what)
	}
}

func (p *xparser) parseExpr() xexpr { return p.parseBinary(0) }

// Binary operator precedence levels, loosest first.
var xopLevels = [][]string{{"or"}, {"and"}, {"=", "!="}, {"<", "<=", ">", ">="}, {"+", "-"}, {"*", "div", "mod"}}

func (p *xparser) parseBinary(level int) xexpr {
	if level == len(xopLevels) {
		return p.parseUnary()
	}
	l := p.parseBinary(level + 1)
	for {
		t := p.peek()
		matched := false
		if t.kind == xtOp {
			for _, op := range xopLevels[level] {
				if t.s == op {
					matched = true
				}
			}
		}
		if !matched {
			return l
		}
		p.next()
		l = &xBin{op: t.s, l: l, r: p.parseBinary(level + 1)}
	}
}

func (p *xparser) parseUnary() xexpr {
	if p.isOp("-") {
		p.next()
		return &xNeg{p.parseUnary()}
	}
	l := p.parsePathExpr()
	for p.isOp("|") {
		p.next()
		l = &xUnion{l, p.parsePathExpr()}
	}
	return l
}

func (p *xparser) parsePathExpr() xexpr {
	switch p.peek().kind {
	case xtLiteral, xtNumber, xtVar, xtLParen, xtFunc:
		f := p.parseFilter()
		if p.isOp("/") || p.isOp("//") {
			path := &xPath{filter: f}
			p.parseRelative(path, true)
			path.steps = xoptimize(path.steps)
			return path
		}
		return f
	}
	path := &xPath{}
	switch {
	case p.isOp("/"):
		p.next()
		path.absolute = true
		if p.startsStep() {
			p.parseRelative(path, false)
		}
	case p.isOp("//"):
		p.next()
		path.absolute = true
		path.steps = append(path.steps, xdescendantOrSelfNode())
		p.parseRelative(path, false)
	default:
		if !p.startsStep() {
			xfail("SyntaxError", "unexpected token %q", p.peek().s)
		}
		p.parseRelative(path, false)
	}
	path.steps = xoptimize(path.steps)
	return path
}

func xdescendantOrSelfNode() *xstep {
	return &xstep{axis: axDescendantOrSelf, test: xnodeTest{kind: ntNode}}
}

func (p *xparser) startsStep() bool {
	switch p.peek().kind {
	case xtDot, xtDotDot, xtAt, xtAxis, xtNameTest, xtNodeType:
		return true
	}
	return false
}

// parseRelative parses a relative location path into path.steps. With
// leadingSlash, it starts at a "/" or "//" operator.
func (p *xparser) parseRelative(path *xPath, leadingSlash bool) {
	if !leadingSlash {
		path.steps = append(path.steps, p.parseStep())
	}
	for {
		switch {
		case p.isOp("/"):
			p.next()
		case p.isOp("//"):
			p.next()
			path.steps = append(path.steps, xdescendantOrSelfNode())
		default:
			return
		}
		path.steps = append(path.steps, p.parseStep())
	}
}

func (p *xparser) parseStep() *xstep {
	switch p.peek().kind {
	case xtDot:
		p.next()
		return &xstep{axis: axSelf, test: xnodeTest{kind: ntNode}}
	case xtDotDot:
		p.next()
		return &xstep{axis: axParent, test: xnodeTest{kind: ntNode}}
	}
	axis := axChild
	switch t := p.peek(); t.kind {
	case xtAt:
		p.next()
		axis = axAttribute
	case xtAxis:
		p.next()
		a, ok := xaxisNames[t.s]
		if !ok {
			xfail("SyntaxError", "unknown axis %q", t.s)
		}
		axis = a
		p.expect(xtColonColon, "'::'")
	}
	st := &xstep{axis: axis, test: p.parseNodeTest()}
	for p.peek().kind == xtLBracket {
		st.preds = append(st.preds, p.parsePredicate())
	}
	return st
}

func (p *xparser) parseNodeTest() xnodeTest {
	t := p.next()
	switch t.kind {
	case xtNameTest:
		return p.nameTest(t.s)
	case xtNodeType:
		p.expect(xtLParen, "'('")
		var nt xnodeTest
		switch t.s {
		case "node":
			nt.kind = ntNode
		case "text":
			nt.kind = ntText
		case "comment":
			nt.kind = ntComment
		case "processing-instruction":
			nt.kind = ntPI
			if p.peek().kind == xtLiteral {
				nt.local = p.next().s
				nt.hasTarget = true
			}
		}
		p.expect(xtRParen, "')'")
		return nt
	}
	xfail("SyntaxError", "expected a node test")
	return xnodeTest{}
}

func (p *xparser) nameTest(s string) xnodeTest {
	if s == "*" {
		return xnodeTest{kind: ntAny}
	}
	if prefix, ok := strings.CutSuffix(s, ":*"); ok {
		return xnodeTest{kind: ntNSAny, ns: p.namespace(prefix), hasNS: true}
	}
	if i := strings.IndexByte(s, ':'); i >= 0 {
		local := s[i+1:]
		return xnodeTest{kind: ntName, local: local, lower: xlower(local), ns: p.namespace(s[:i]), hasNS: true}
	}
	return xnodeTest{kind: ntName, local: s, lower: xlower(s)}
}

func (p *xparser) namespace(prefix string) string {
	if p.resolve != nil {
		if ns, ok := p.resolve(prefix); ok && ns != "" {
			return ns
		}
	}
	xfail("NamespaceError", "cannot resolve the namespace prefix %q", prefix)
	return ""
}

func (p *xparser) parsePredicate() xexpr {
	p.expect(xtLBracket, "'['")
	e := p.parseExpr()
	p.expect(xtRBracket, "']'")
	return e
}

func (p *xparser) parseFilter() xexpr {
	prim := p.parsePrimary()
	var preds []xexpr
	for p.peek().kind == xtLBracket {
		preds = append(preds, p.parsePredicate())
	}
	if len(preds) == 0 {
		return prim
	}
	return &xFilter{prim: prim, preds: preds}
}

func (p *xparser) parsePrimary() xexpr {
	t := p.next()
	switch t.kind {
	case xtLiteral:
		return &xLit{t.s}
	case xtNumber:
		return &xNum{t.num}
	case xtVar:
		return &xVarRef{t.s}
	case xtLParen:
		e := p.parseExpr()
		p.expect(xtRParen, "')'")
		return e
	case xtFunc:
		info, ok := xfuncs[t.s]
		if !ok {
			xfail("SyntaxError", "unknown function %q", t.s)
		}
		p.expect(xtLParen, "'('")
		var args []xexpr
		if p.peek().kind != xtRParen {
			args = append(args, p.parseExpr())
			for p.peek().kind == xtComma {
				p.next()
				args = append(args, p.parseExpr())
			}
		}
		p.expect(xtRParen, "')'")
		if len(args) < info.min || info.max >= 0 && len(args) > info.max {
			xfail("SyntaxError", "wrong number of arguments to %s()", t.s)
		}
		return &xCall{fn: info.fn, args: args}
	}
	xfail("SyntaxError", "unexpected token %q", t.s)
	return nil
}

// xoptimize simplifies a location path: self::node() steps go, and
// descendant-or-self::node() followed by a child, descendant or self step
// without positional predicates fuses into one descendant(-or-self) step.
func xoptimize(steps []*xstep) []*xstep {
	kept := steps[:0:0]
	for _, s := range steps {
		if s.axis == axSelf && s.test.kind == ntNode && len(s.preds) == 0 {
			continue
		}
		kept = append(kept, s)
	}
	out := kept[:0:0]
	for i := 0; i < len(kept); i++ {
		s := kept[i]
		if s.axis == axDescendantOrSelf && s.test.kind == ntNode && len(s.preds) == 0 && i+1 < len(kept) {
			nx := kept[i+1]
			fused := true
			for _, p := range nx.preds {
				if xpositional(p) {
					fused = false
				}
			}
			if fused {
				switch nx.axis {
				case axChild, axDescendant:
					out = append(out, &xstep{axis: axDescendant, test: nx.test, preds: nx.preds})
					i++
					continue
				case axSelf, axDescendantOrSelf:
					out = append(out, &xstep{axis: axDescendantOrSelf, test: nx.test, preds: nx.preds})
					i++
					continue
				}
			}
		}
		out = append(out, s)
	}
	return out
}

// xpositional reports whether predicate e may depend on the context
// position or size (a number, or a use of position() or last()).
func xpositional(e xexpr) bool {
	switch xstaticType(e) {
	case xvNum, xvUnknown:
		return true
	}
	return xusesPosition(e)
}

func xusesPosition(e xexpr) bool {
	switch e := e.(type) {
	case *xCall:
		if e.fn == fnLast || e.fn == fnPosition {
			return true
		}
		for _, a := range e.args {
			if xusesPosition(a) {
				return true
			}
		}
	case *xBin:
		return xusesPosition(e.l) || xusesPosition(e.r)
	case *xNeg:
		return xusesPosition(e.e)
	case *xUnion:
		return xusesPosition(e.l) || xusesPosition(e.r)
	case *xFilter:
		return xusesPosition(e.prim) // predicates have their own context
	case *xPath:
		if e.filter != nil {
			return xusesPosition(e.filter)
		}
	}
	return false
}

func xstaticType(e xexpr) xvt {
	switch e := e.(type) {
	case *xLit:
		return xvStr
	case *xNum, *xNeg:
		return xvNum
	case *xBin:
		switch e.op {
		case "+", "-", "*", "div", "mod":
			return xvNum
		}
		return xvBool
	case *xUnion, *xPath:
		return xvNodes
	case *xFilter:
		return xvNodes
	case *xCall:
		for _, info := range xfuncs {
			if info.fn == e.fn {
				return info.typ
			}
		}
	}
	return xvUnknown
}

// ---------------------------------------------------------------------------
// Values

// xnode is an XPath node: a DOM node (a < 0) or the attribute n.Attr[a].
type xnode struct {
	n *html.Node
	a int
}

type xval struct {
	t     xvt
	nodes []xnode
	n     float64
	s     string
	b     bool
}

func xnodes(ns []xnode) xval { return xval{t: xvNodes, nodes: ns} }
func xnumber(f float64) xval { return xval{t: xvNum, n: f} }
func xstring(s string) xval  { return xval{t: xvStr, s: s} }
func xbool(b bool) xval      { return xval{t: xvBool, b: b} }

// xstrVal returns the string-value of a node.
func xstrVal(x xnode) string {
	if x.a >= 0 {
		return x.n.Attr[x.a].Val
	}
	n := x.n
	switch n.Type {
	case html.TextNode, html.CommentNode, html.RawNode:
		return n.Data
	case html.ElementNode, html.DocumentNode:
	default:
		return ""
	}
	if f := n.FirstChild; f != nil && f == n.LastChild && f.Type == html.TextNode {
		return f.Data
	}
	var sb strings.Builder
	for c := n.FirstChild; c != nil; {
		if c.Type == html.TextNode {
			sb.WriteString(c.Data)
		}
		if c.FirstChild != nil {
			c = c.FirstChild
			continue
		}
		for c != n && c.NextSibling == nil {
			c = c.Parent
		}
		if c == n {
			break
		}
		c = c.NextSibling
	}
	return sb.String()
}

func xtoString(v xval) string {
	switch v.t {
	case xvNodes:
		if len(v.nodes) == 0 {
			return ""
		}
		return xstrVal(v.nodes[0])
	case xvNum:
		return xnumToString(v.n)
	case xvBool:
		if v.b {
			return "true"
		}
		return "false"
	}
	return v.s
}

func xtoNumber(v xval) float64 {
	switch v.t {
	case xvNum:
		return v.n
	case xvBool:
		if v.b {
			return 1
		}
		return 0
	}
	return xstrToNum(xtoString(v))
}

func xtoBool(v xval) bool {
	switch v.t {
	case xvNodes:
		return len(v.nodes) > 0
	case xvNum:
		return v.n != 0 && !math.IsNaN(v.n)
	case xvStr:
		return v.s != ""
	}
	return v.b
}

// xstrToNum implements the number() conversion of a string: optional
// whitespace, an optional minus sign, digits with an optional decimal point.
func xstrToNum(s string) float64 {
	s = strings.Trim(s, " \t\r\n")
	t := strings.TrimPrefix(s, "-")
	digits, dots := 0, 0
	for i := 0; i < len(t); i++ {
		switch {
		case xIsDigit(t[i]):
			digits++
		case t[i] == '.':
			dots++
		default:
			return math.NaN()
		}
	}
	if digits == 0 || dots > 1 {
		return math.NaN()
	}
	f, err := strconv.ParseFloat(t, 64)
	if err != nil {
		return math.NaN()
	}
	if len(t) < len(s) {
		f = -f
	}
	return f
}

func xnumToString(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case f == 0:
		return "0"
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// xround implements round(): the closest integer, ties toward +Infinity.
func xround(x float64) float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) || x == 0 {
		return x
	}
	if x < 0 && x >= -0.5 {
		return math.Copysign(0, -1)
	}
	r := math.Floor(x)
	if x-r >= 0.5 {
		r++
	}
	return r
}

func xlower(s string) string {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c >= 'A' && c <= 'Z' {
			b := []byte(s)
			for j := i; j < len(b); j++ {
				if b[j] >= 'A' && b[j] <= 'Z' {
					b[j] += 'a' - 'A'
				}
			}
			return string(b)
		}
	}
	return s
}

func xisXMLSpace(r rune) bool { return r == ' ' || r == '\t' || r == '\r' || r == '\n' }

// ---------------------------------------------------------------------------
// Evaluation

type xpathEnv struct {
	xmlDoc   bool             // the context node belongs to an XML document
	piTarget *nodeMap[string] // processing instruction targets
}

type xeval struct {
	xpathEnv
	root *html.Node // root of the context node's tree
	fake *html.Node // holder element of a detached context attribute
	ord  map[*html.Node]xord
}

type xord struct{ pre, last int32 }

type xctx struct {
	node      xnode
	pos, size int
}

// evaluate evaluates e with context node x. fake, if not nil, is a parentless
// holder element standing for a detached attribute (x is its attribute 0).
func (e *xpathExpr) evaluate(x xnode, env xpathEnv, fake *html.Node) (v xval, err error) {
	defer xcatch(&err)
	ev := &xeval{xpathEnv: env, fake: fake}
	ev.root = rootOf(x.n)
	return ev.eval(e.root, &xctx{node: x, pos: 1, size: 1}), nil
}

func (ev *xeval) rootNode() xnode {
	if ev.fake != nil {
		return xnode{ev.fake, 0}
	}
	return xnode{ev.root, -1}
}

func (ev *xeval) eval(e xexpr, ctx *xctx) xval {
	switch e := e.(type) {
	case *xLit:
		return xstring(e.s)
	case *xNum:
		return xnumber(e.v)
	case *xVarRef:
		// The DOM provides no variable bindings.
		return xstring("")
	case *xNeg:
		return xnumber(-xtoNumber(ev.eval(e.e, ctx)))
	case *xBin:
		return ev.binary(e, ctx)
	case *xUnion:
		l, r := ev.nodeSet(e.l, ctx), ev.nodeSet(e.r, ctx)
		if len(l) == 0 {
			return xnodes(r)
		}
		if len(r) == 0 {
			return xnodes(l)
		}
		out := make([]xnode, 0, len(l)+len(r))
		out = append(append(out, l...), r...)
		return xnodes(ev.sortUnique(out))
	case *xCall:
		return ev.call(e, ctx)
	case *xFilter:
		ns := append([]xnode(nil), ev.nodeSet(e.prim, ctx)...)
		for _, p := range e.preds {
			if len(ns) == 0 {
				break
			}
			ns = ev.applyPredicate(ns, p)
		}
		return xnodes(ns)
	case *xPath:
		var in []xnode
		switch {
		case e.filter != nil:
			in = ev.nodeSet(e.filter, ctx)
		case e.absolute:
			in = []xnode{ev.rootNode()}
		default:
			in = []xnode{ctx.node}
		}
		for _, st := range e.steps {
			if len(in) == 0 {
				break
			}
			if len(st.preds) == 0 {
				in = ev.stepNoPredicates(in, st)
			} else {
				in = ev.stepWithPredicates(in, st)
			}
		}
		return xnodes(in)
	}
	xfail("SyntaxError", "bad expression")
	return xval{}
}

func (ev *xeval) nodeSet(e xexpr, ctx *xctx) []xnode {
	v := ev.eval(e, ctx)
	if v.t != xvNodes {
		xfail("TypeError", "Expression does not evaluate to a node-set.")
	}
	return v.nodes
}

func (ev *xeval) binary(e *xBin, ctx *xctx) xval {
	switch e.op {
	case "or":
		return xbool(xtoBool(ev.eval(e.l, ctx)) || xtoBool(ev.eval(e.r, ctx)))
	case "and":
		return xbool(xtoBool(ev.eval(e.l, ctx)) && xtoBool(ev.eval(e.r, ctx)))
	case "=", "!=", "<", "<=", ">", ">=":
		return xbool(xcompare(e.op, ev.eval(e.l, ctx), ev.eval(e.r, ctx)))
	}
	a, b := xtoNumber(ev.eval(e.l, ctx)), xtoNumber(ev.eval(e.r, ctx))
	switch e.op {
	case "+":
		return xnumber(a + b)
	case "-":
		return xnumber(a - b)
	case "*":
		return xnumber(a * b)
	case "div":
		return xnumber(a / b)
	}
	return xnumber(math.Mod(a, b))
}

func xcmpNum(op string, a, b float64) bool {
	switch op {
	case "=":
		return a == b
	case "!=":
		return a != b
	case "<":
		return a < b
	case "<=":
		return a <= b
	case ">":
		return a > b
	}
	return a >= b
}

// xcompareAtoms compares two values none of which is a node-set.
func xcompareAtoms(op string, l, r xval) bool {
	if op == "=" || op == "!=" {
		eq := false
		switch {
		case l.t == xvBool || r.t == xvBool:
			eq = xtoBool(l) == xtoBool(r)
		case l.t == xvNum || r.t == xvNum:
			eq = xtoNumber(l) == xtoNumber(r)
		default:
			eq = xtoString(l) == xtoString(r)
		}
		return eq == (op == "=")
	}
	return xcmpNum(op, xtoNumber(l), xtoNumber(r))
}

// xflip mirrors a relational operator (a op b == b flip(op) a).
func xflip(op string) string {
	switch op {
	case "<":
		return ">"
	case "<=":
		return ">="
	case ">":
		return "<"
	case ">=":
		return "<="
	}
	return op
}

// xcompare implements XPath 1.0 §3.4 comparisons.
func xcompare(op string, l, r xval) bool {
	if l.t != xvNodes && r.t != xvNodes {
		return xcompareAtoms(op, l, r)
	}
	if l.t == xvNodes && r.t == xvNodes {
		return xcompareSets(op, l.nodes, r.nodes)
	}
	if l.t != xvNodes { // put the node-set on the left
		l, r = r, l
		op = xflip(op)
	}
	switch r.t {
	case xvBool:
		return xcompareAtoms(op, xbool(len(l.nodes) > 0), r)
	case xvNum:
		for _, x := range l.nodes {
			if xcmpNum(op, xstrToNum(xstrVal(x)), r.n) {
				return true
			}
		}
	default:
		if op == "=" || op == "!=" {
			for _, x := range l.nodes {
				if (xstrVal(x) == r.s) == (op == "=") {
					return true
				}
			}
			return false
		}
		n := xstrToNum(r.s)
		for _, x := range l.nodes {
			if xcmpNum(op, xstrToNum(xstrVal(x)), n) {
				return true
			}
		}
	}
	return false
}

func xcompareSets(op string, a, b []xnode) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	switch op {
	case "=":
		if len(a) > len(b) {
			a, b = b, a
		}
		set := make(map[string]struct{}, len(a))
		for _, x := range a {
			set[xstrVal(x)] = struct{}{}
		}
		for _, y := range b {
			if _, ok := set[xstrVal(y)]; ok {
				return true
			}
		}
		return false
	case "!=":
		// True unless both sets hold one and the same string.
		first := xstrVal(a[0])
		for _, x := range a[1:] {
			if xstrVal(x) != first {
				return true
			}
		}
		for _, y := range b {
			if xstrVal(y) != first {
				return true
			}
		}
		return false
	}
	// Relational: compare the extremes of the numeric values (NaN never
	// compares true).
	minMax := func(ns []xnode) (lo, hi float64, ok bool) {
		lo, hi = math.Inf(1), math.Inf(-1)
		for _, x := range ns {
			f := xstrToNum(xstrVal(x))
			if math.IsNaN(f) {
				continue
			}
			ok = true
			lo, hi = math.Min(lo, f), math.Max(hi, f)
		}
		return
	}
	aLo, aHi, okA := minMax(a)
	bLo, bHi, okB := minMax(b)
	if !okA || !okB {
		return false
	}
	switch op {
	case "<", "<=":
		return xcmpNum(op, aLo, bHi)
	}
	return xcmpNum(op, aHi, bLo)
}

// applyPredicate filters ns (in axis order; owned by the caller) by p.
func (ev *xeval) applyPredicate(ns []xnode, p xexpr) []xnode {
	switch p := p.(type) {
	case *xNum:
		if k := p.v; k >= 1 && k <= float64(len(ns)) && k == math.Trunc(k) {
			return ns[int(k)-1 : int(k)]
		}
		return ns[:0]
	case *xCall:
		if p.fn == fnLast {
			return ns[len(ns)-1:]
		}
	}
	size := len(ns)
	kept := ns[:0]
	ctx := xctx{size: size}
	for i, x := range ns {
		ctx.node, ctx.pos = x, i+1
		v := ev.eval(p, &ctx)
		var keep bool
		if v.t == xvNum {
			keep = v.n == float64(i+1)
		} else {
			keep = xtoBool(v)
		}
		if keep {
			kept = append(kept, x)
		}
	}
	return kept
}

func (ev *xeval) stepWithPredicates(in []xnode, st *xstep) []xnode {
	var out, buf []xnode
	for _, x := range in {
		buf = ev.axisNodes(buf[:0], x, st.axis, &st.test)
		ns := buf
		for _, p := range st.preds {
			if len(ns) == 0 {
				break
			}
			ns = ev.applyPredicate(ns, p)
		}
		if st.axis.reverse() {
			for i := len(ns) - 1; i >= 0; i-- {
				out = append(out, ns[i])
			}
		} else {
			out = append(out, ns...)
		}
	}
	if len(in) > 1 {
		out = ev.sortUnique(out)
	}
	return out
}

// stepNoPredicates applies a predicate-free step to a node-set in document
// order, returning a node-set in document order without duplicates.
func (ev *xeval) stepNoPredicates(in []xnode, st *xstep) []xnode {
	t := &st.test
	if len(in) == 1 {
		out := ev.axisNodes(nil, in[0], st.axis, t)
		if st.axis.reverse() {
			xreverse(out)
		}
		return out
	}
	var out []xnode
	switch st.axis {
	case axSelf:
		for _, x := range in {
			if ev.matches(x, axSelf, t) {
				out = append(out, x)
			}
		}
		return out
	case axAttribute:
		// Attributes of elements in document order are in document order.
		for _, x := range in {
			out = ev.axisNodes(out, x, axAttribute, t)
		}
		return out
	case axNamespace:
		return nil
	case axPreceding:
		// preceding(x) grows with x in document order.
		out = ev.axisNodes(nil, in[len(in)-1], axPreceding, t)
		xreverse(out)
		return out
	case axFollowing:
		// following(x) is every node past x's last descendant (an
		// attribute: past its owner): use the smallest such bound.
		ord := ev.index()
		best, bound := in[0], int32(math.MaxInt32)
		for _, x := range in {
			o := ord[x.n]
			b := o.last
			if x.a >= 0 {
				b = o.pre
			}
			if b < bound {
				best, bound = x, b
			}
		}
		return ev.axisNodes(nil, best, axFollowing, t)
	case axDescendant, axDescendantOrSelf:
		hasAttr := false
		for _, x := range in {
			if x.a >= 0 {
				hasAttr = true
			}
		}
		if !hasAttr {
			// Skip context nodes inside an earlier one's subtree: the
			// results are then disjoint and in document order.
			ord := ev.index()
			cover := int32(-1)
			for _, x := range in {
				o := ord[x.n]
				if o.pre <= cover {
					continue
				}
				cover = o.last
				out = ev.axisNodes(out, x, st.axis, t)
			}
			return out
		}
	case axAncestor, axAncestorOrSelf, axParent:
		seen := map[*html.Node]bool{}
		for _, x := range in {
			if st.axis == axAncestorOrSelf && ev.matches(x, axAncestorOrSelf, t) {
				out = append(out, x)
			}
			p := ev.parentOf(x)
			for ; p != nil && !seen[p]; p = p.Parent {
				seen[p] = true
				if ev.matchNode(p, t) {
					out = append(out, xnode{p, -1})
				}
				if st.axis == axParent {
					break
				}
			}
		}
		return ev.sortUnique(out)
	case axFollowingSibling:
		seen := map[*html.Node]bool{}
		for _, x := range in {
			if x.a >= 0 {
				continue
			}
			for s := x.n.NextSibling; s != nil && !seen[s]; s = s.NextSibling {
				seen[s] = true
				if ev.matchNode(s, t) {
					out = append(out, xnode{s, -1})
				}
			}
		}
		return ev.sortUnique(out)
	case axPrecedingSibling:
		seen := map[*html.Node]bool{}
		for i := len(in) - 1; i >= 0; i-- {
			x := in[i]
			if x.a >= 0 {
				continue
			}
			for s := x.n.PrevSibling; s != nil && !seen[s]; s = s.PrevSibling {
				seen[s] = true
				if ev.matchNode(s, t) {
					out = append(out, xnode{s, -1})
				}
			}
		}
		return ev.sortUnique(out)
	}
	for _, x := range in {
		out = ev.axisNodes(out, x, st.axis, t)
	}
	return ev.sortUnique(out)
}

func xreverse(ns []xnode) {
	for i, j := 0, len(ns)-1; i < j; i, j = i+1, j-1 {
		ns[i], ns[j] = ns[j], ns[i]
	}
}

// parentOf returns the parent of an XPath node (an attribute's owner).
func (ev *xeval) parentOf(x xnode) *html.Node {
	if x.a >= 0 {
		if x.n == ev.fake {
			return nil
		}
		return x.n
	}
	return x.n.Parent
}

// axisNodes appends the nodes on axis from x that pass t, in axis order.
func (ev *xeval) axisNodes(out []xnode, x xnode, axis xaxis, t *xnodeTest) []xnode {
	n := x.n
	isAttr := x.a >= 0
	switch axis {
	case axSelf:
		if ev.matches(x, axis, t) {
			out = append(out, x)
		}
	case axChild:
		if isAttr {
			break
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if ev.matchNode(c, t) {
				out = append(out, xnode{c, -1})
			}
		}
	case axAttribute:
		if isAttr || n.Type != html.ElementNode {
			break
		}
		for i := range n.Attr {
			if ev.attrVisible(n, i) && ev.matchAttr(n, i, t) {
				out = append(out, xnode{n, i})
			}
		}
	case axParent:
		if p := ev.parentOf(x); p != nil && ev.matchNode(p, t) {
			out = append(out, xnode{p, -1})
		}
	case axAncestor, axAncestorOrSelf:
		if axis == axAncestorOrSelf && ev.matches(x, axis, t) {
			out = append(out, x)
		}
		for p := ev.parentOf(x); p != nil; p = p.Parent {
			if ev.matchNode(p, t) {
				out = append(out, xnode{p, -1})
			}
		}
	case axDescendant, axDescendantOrSelf:
		if axis == axDescendantOrSelf && ev.matches(x, axis, t) {
			out = append(out, x)
		}
		if !isAttr {
			out = ev.descendants(out, n, t)
		}
	case axFollowingSibling:
		if isAttr {
			break
		}
		for s := n.NextSibling; s != nil; s = s.NextSibling {
			if ev.matchNode(s, t) {
				out = append(out, xnode{s, -1})
			}
		}
	case axPrecedingSibling:
		if isAttr {
			break
		}
		for s := n.PrevSibling; s != nil; s = s.PrevSibling {
			if ev.matchNode(s, t) {
				out = append(out, xnode{s, -1})
			}
		}
	case axFollowing:
		if isAttr {
			if n == ev.fake {
				break
			}
			// An attribute precedes its owner's descendants.
			out = ev.descendants(out, n, t)
		}
		for a := n; a != nil; a = a.Parent {
			for s := a.NextSibling; s != nil; s = s.NextSibling {
				if ev.matchNode(s, t) {
					out = append(out, xnode{s, -1})
				}
				out = ev.descendants(out, s, t)
			}
		}
	case axPreceding:
		if isAttr && n == ev.fake {
			break
		}
		for a := n; a != nil; a = a.Parent {
			for s := a.PrevSibling; s != nil; s = s.PrevSibling {
				out = ev.reverseSubtree(out, s, t)
			}
		}
	}
	return out
}

// descendants appends root's descendants that pass t, in document order.
func (ev *xeval) descendants(out []xnode, root *html.Node, t *xnodeTest) []xnode {
	for c := root.FirstChild; c != nil; {
		if ev.matchNode(c, t) {
			out = append(out, xnode{c, -1})
		}
		if c.FirstChild != nil {
			c = c.FirstChild
			continue
		}
		for c != root && c.NextSibling == nil {
			c = c.Parent
		}
		if c == root {
			break
		}
		c = c.NextSibling
	}
	return out
}

// reverseSubtree appends the nodes of s's subtree (s included) that pass t,
// in reverse document order.
func (ev *xeval) reverseSubtree(out []xnode, s *html.Node, t *xnodeTest) []xnode {
	c := s
	for c.LastChild != nil {
		c = c.LastChild
	}
	for {
		if ev.matchNode(c, t) {
			out = append(out, xnode{c, -1})
		}
		if c == s {
			return out
		}
		if c.PrevSibling != nil {
			c = c.PrevSibling
			for c.LastChild != nil {
				c = c.LastChild
			}
		} else {
			c = c.Parent
		}
	}
}

// matches tests a node met on axis.
func (ev *xeval) matches(x xnode, axis xaxis, t *xnodeTest) bool {
	if x.a >= 0 {
		if axis == axAttribute {
			return ev.matchAttr(x.n, x.a, t)
		}
		return t.kind == ntNode // the principal node type is element
	}
	return ev.matchNode(x.n, t)
}

// xelemLocal returns an element's local name.
func xelemLocal(n *html.Node) string {
	if n.Namespace != "" {
		if i := strings.IndexByte(n.Data, ':'); i > 0 {
			return n.Data[i+1:]
		}
	}
	return n.Data
}

// matchNode tests a non-attribute node (principal node type: element).
func (ev *xeval) matchNode(n *html.Node, t *xnodeTest) bool {
	switch t.kind {
	case ntNode:
		return n.Type != html.DoctypeNode
	case ntText:
		return n.Type == html.TextNode
	case ntComment:
		return n.Type == html.CommentNode
	case ntPI:
		return n.Type == html.RawNode && (!t.hasTarget || ev.piTarget.get(n) == t.local)
	}
	if n.Type != html.ElementNode {
		return false
	}
	switch t.kind {
	case ntAny:
		return true
	case ntNSAny:
		return elementNamespace(n) == t.ns
	}
	// Name tests match HTML elements of HTML documents case-insensitively,
	// and an unprefixed one matches them despite their namespace (HTML
	// "Interactions with XPath").
	htmlElem := n.Namespace == "" && !ev.xmlDoc
	if t.hasNS {
		if elementNamespace(n) != t.ns {
			return false
		}
		if htmlElem {
			return n.Data == t.lower
		}
		return xelemLocal(n) == t.local
	}
	if htmlElem {
		return n.Data == t.lower
	}
	return elementNamespace(n) == "" && xelemLocal(n) == t.local
}

// attrVisible reports whether n.Attr[i] is an attribute node and not a
// namespace declaration.
func (ev *xeval) attrVisible(n *html.Node, i int) bool {
	a := n.Attr[i]
	if a.Namespace == "xmlns" || a.Namespace == nsXMLNS {
		return false
	}
	if a.Namespace == "" && ev.xmlDoc && (a.Key == "xmlns" || strings.HasPrefix(a.Key, "xmlns:")) {
		return false
	}
	return true
}

// attrName returns the namespace URI and local name of n.Attr[i].
func (ev *xeval) attrName(n *html.Node, i int) (ns, local string) {
	a := n.Attr[i]
	switch a.Namespace {
	case "":
		if ev.xmlDoc {
			// The XML parser keeps prefixed names as they are.
			if j := strings.IndexByte(a.Key, ':'); j > 0 {
				return xprefixNamespace(n, a.Key[:j]), a.Key[j+1:]
			}
		}
		return "", a.Key
	case "xlink", "xml", "xmlns":
		return attrNamespaceURI(a), a.Key
	}
	return a.Namespace, a.Key
}

// xprefixNamespace resolves prefix with the xmlns declarations in scope at e.
func xprefixNamespace(e *html.Node, prefix string) string {
	switch prefix {
	case "xml":
		return nsXML
	case "xmlns":
		return nsXMLNS
	}
	for ; e != nil && e.Type == html.ElementNode; e = e.Parent {
		for _, a := range e.Attr {
			if p, ok := xmlnsDecl(a); ok && p == prefix {
				return a.Val
			}
		}
	}
	return "\x00unbound:" + prefix
}

func (ev *xeval) matchAttr(n *html.Node, i int, t *xnodeTest) bool {
	switch t.kind {
	case ntNode, ntAny:
		return true
	case ntNSAny:
		ns, _ := ev.attrName(n, i)
		return ns == t.ns
	case ntName:
		ns, local := ev.attrName(n, i)
		if ns != t.ns {
			return false
		}
		if ns == "" && n.Namespace == "" && !ev.xmlDoc {
			return local == t.lower
		}
		return local == t.local
	}
	return false
}

// index numbers the nodes of the context tree in document order: pre is a
// node's position, last the position of its last descendant.
func (ev *xeval) index() map[*html.Node]xord {
	if ev.ord != nil {
		return ev.ord
	}
	m := make(map[*html.Node]xord, 256)
	root := ev.root
	var i int32
	for n := root; ; {
		m[n] = xord{pre: i, last: i}
		i++
		if n.FirstChild != nil {
			n = n.FirstChild
			continue
		}
		for {
			o := m[n]
			o.last = i - 1
			m[n] = o
			if n == root {
				ev.ord = m
				return m
			}
			if n.NextSibling != nil {
				n = n.NextSibling
				break
			}
			n = n.Parent
		}
	}
}

// xslowCompare orders two nodes without an index.
func xslowCompare(a, b xnode) int {
	if a.n == b.n {
		return a.a - b.a
	}
	switch documentPosition(a.n, b.n) {
	case -1:
		return -1
	case 1:
		return 1
	}
	return 0
}

type xkeyed struct {
	keys  []int64
	nodes []xnode
}

func (k xkeyed) Len() int           { return len(k.keys) }
func (k xkeyed) Less(i, j int) bool { return k.keys[i] < k.keys[j] }
func (k xkeyed) Swap(i, j int) {
	k.keys[i], k.keys[j] = k.keys[j], k.keys[i]
	k.nodes[i], k.nodes[j] = k.nodes[j], k.nodes[i]
}

// sortUnique sorts ns (owned by the caller) in document order and drops
// duplicates.
func (ev *xeval) sortUnique(ns []xnode) []xnode {
	if len(ns) < 2 {
		return ns
	}
	if len(ns) <= 8 && ev.ord == nil {
		for i := 1; i < len(ns); i++ {
			for j := i; j > 0 && xslowCompare(ns[j-1], ns[j]) > 0; j-- {
				ns[j-1], ns[j] = ns[j], ns[j-1]
			}
		}
	} else {
		ord := ev.index()
		keys := make([]int64, len(ns))
		sorted := true
		for i, x := range ns {
			keys[i] = int64(ord[x.n].pre)<<24 | int64(x.a+1)
			if i > 0 && keys[i] < keys[i-1] {
				sorted = false
			}
		}
		if !sorted {
			sort.Sort(xkeyed{keys, ns})
		}
	}
	out := ns[:1]
	for _, x := range ns[1:] {
		if x != out[len(out)-1] {
			out = append(out, x)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Core function library

func (ev *xeval) call(e *xCall, ctx *xctx) xval {
	str := func(i int) string { return xtoString(ev.eval(e.args[i], ctx)) }
	num := func(i int) float64 { return xtoNumber(ev.eval(e.args[i], ctx)) }
	// optNode returns the node a name function applies to (ok=false: none).
	optNode := func() (xnode, bool) {
		if len(e.args) == 0 {
			return ctx.node, true
		}
		ns := ev.nodeSet(e.args[0], ctx)
		if len(ns) == 0 {
			return xnode{}, false
		}
		return ns[0], true
	}
	strArg := func() string {
		if len(e.args) == 0 {
			return xstrVal(ctx.node)
		}
		return str(0)
	}
	switch e.fn {
	case fnLast:
		return xnumber(float64(ctx.size))
	case fnPosition:
		return xnumber(float64(ctx.pos))
	case fnCount:
		return xnumber(float64(len(ev.nodeSet(e.args[0], ctx))))
	case fnID:
		v := ev.eval(e.args[0], ctx)
		var ids []string
		if v.t == xvNodes {
			for _, x := range v.nodes {
				ids = append(ids, strings.FieldsFunc(xstrVal(x), xisXMLSpace)...)
			}
		} else {
			ids = strings.FieldsFunc(xtoString(v), xisXMLSpace)
		}
		return xnodes(ev.byIDs(ids))
	case fnLocalName, fnNamespaceURI, fnName:
		x, ok := optNode()
		if !ok {
			return xstring("")
		}
		return xstring(ev.nameOf(x, e.fn))
	case fnString:
		return xstring(strArg())
	case fnConcat:
		var sb strings.Builder
		for i := range e.args {
			sb.WriteString(str(i))
		}
		return xstring(sb.String())
	case fnStartsWith:
		return xbool(strings.HasPrefix(str(0), str(1)))
	case fnContains:
		return xbool(strings.Contains(str(0), str(1)))
	case fnSubstringBefore:
		s, sep := str(0), str(1)
		if i := strings.Index(s, sep); i >= 0 {
			return xstring(s[:i])
		}
		return xstring("")
	case fnSubstringAfter:
		s, sep := str(0), str(1)
		if i := strings.Index(s, sep); i >= 0 {
			return xstring(s[i+len(sep):])
		}
		return xstring("")
	case fnSubstring:
		s := str(0)
		start := xround(num(1))
		end := math.Inf(1)
		if len(e.args) == 3 {
			end = start + xround(num(2))
		}
		return xstring(xsubstring(s, start, end))
	case fnStringLength:
		return xnumber(float64(utf8.RuneCountInString(strArg())))
	case fnNormalizeSpace:
		return xstring(strings.Join(strings.FieldsFunc(strArg(), xisXMLSpace), " "))
	case fnTranslate:
		return xstring(xtranslate(str(0), str(1), str(2)))
	case fnBoolean:
		return xbool(xtoBool(ev.eval(e.args[0], ctx)))
	case fnNot:
		return xbool(!xtoBool(ev.eval(e.args[0], ctx)))
	case fnTrue:
		return xbool(true)
	case fnFalse:
		return xbool(false)
	case fnLang:
		return xbool(ev.lang(ctx.node, str(0)))
	case fnNumber:
		if len(e.args) == 0 {
			return xnumber(xstrToNum(xstrVal(ctx.node)))
		}
		return xnumber(num(0))
	case fnSum:
		total := 0.0
		for _, x := range ev.nodeSet(e.args[0], ctx) {
			total += xstrToNum(xstrVal(x))
		}
		return xnumber(total)
	case fnFloor:
		return xnumber(math.Floor(num(0)))
	case fnCeiling:
		return xnumber(math.Ceil(num(0)))
	case fnRound:
		return xnumber(xround(num(0)))
	}
	xfail("SyntaxError", "unknown function")
	return xval{}
}

// xsubstring returns the characters of s at 1-based positions p with
// start <= p < end.
func xsubstring(s string, start, end float64) string {
	if math.IsNaN(start) || math.IsNaN(end) {
		return ""
	}
	runes := []rune(s)
	from := math.Max(start, 1)
	to := math.Min(end, float64(len(runes)+1))
	if from >= to {
		return ""
	}
	return string(runes[int(from)-1 : int(to)-1])
}

func xtranslate(s, from, to string) string {
	fr, tr := []rune(from), []rune(to)
	var sb strings.Builder
	for _, r := range s {
		idx := -1
		for i, f := range fr {
			if f == r {
				idx = i
				break
			}
		}
		switch {
		case idx < 0:
			sb.WriteRune(r)
		case idx < len(tr):
			sb.WriteRune(tr[idx])
		}
	}
	return sb.String()
}

// nameOf implements local-name(), namespace-uri() and name().
func (ev *xeval) nameOf(x xnode, fn xfn) string {
	if x.a >= 0 {
		ns, local := ev.attrName(x.n, x.a)
		switch fn {
		case fnLocalName:
			return local
		case fnNamespaceURI:
			if strings.HasPrefix(ns, "\x00") {
				return ""
			}
			return ns
		}
		return qualifiedAttrName(x.n.Attr[x.a])
	}
	n := x.n
	switch n.Type {
	case html.ElementNode:
		switch fn {
		case fnLocalName:
			return xelemLocal(n)
		case fnNamespaceURI:
			return elementNamespace(n)
		}
		return n.Data
	case html.RawNode:
		if fn == fnNamespaceURI {
			return ""
		}
		return ev.piTarget.get(n)
	}
	return ""
}

// lang implements lang(): the xml:lang in scope at x is s or a subtag of s.
func (ev *xeval) lang(x xnode, s string) bool {
	e := x.n
	if x.a < 0 && e.Type != html.ElementNode {
		e = e.Parent
	}
	for ; e != nil && e.Type == html.ElementNode; e = e.Parent {
		for _, a := range e.Attr {
			if a.Namespace == "xml" && a.Key == "lang" || a.Namespace == "" && a.Key == "xml:lang" {
				v := xlower(a.Val)
				s = xlower(s)
				return v == s || strings.HasPrefix(v, s+"-")
			}
		}
	}
	return false
}

// byIDs returns the elements of the context tree whose ID is one of ids (the
// first such element per ID), in document order.
func (ev *xeval) byIDs(ids []string) []xnode {
	if len(ids) == 0 || ev.fake != nil {
		return nil
	}
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	var out []xnode
	root := ev.root
	for c := root; c != nil; {
		if c.Type == html.ElementNode {
			if id, ok := getAttr(c, "id"); ok && want[id] {
				delete(want, id)
				out = append(out, xnode{c, -1})
				if len(want) == 0 {
					break
				}
			}
		}
		if c.FirstChild != nil {
			c = c.FirstChild
			continue
		}
		for c != root && c.NextSibling == nil {
			c = c.Parent
		}
		if c == root {
			break
		}
		c = c.NextSibling
	}
	return out
}
