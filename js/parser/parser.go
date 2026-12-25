package parser

import (
	"strings"
	"unicode/utf8"
)

// Options controls parsing.
type Options struct {
	File   string
	Module bool
	// Strict starts parsing in strict mode.
	Strict bool
	// The following apply to direct eval code, which inherits the context
	// of the calling function.
	AllowNewTarget     bool
	AllowSuperProperty bool
	AllowSuperCall     bool
	InClassFieldInit   bool
	// AllowReturn permits a top-level return (used for function bodies).
	AllowReturn bool
	// AllowAwait parses the program as the body of an async function.
	AllowAwait bool
	// AllowYield parses the program as the body of a generator.
	AllowYield bool
	// Drop is called for each function that may do without its parameters
	// and body until it is called, after those in it. If it returns something
	// they are dropped, and ParseDropped gets them again (see drop.go).
	Drop func(f *Func) (*Dropped, error)
}

type labelInfo struct {
	name      string
	iteration bool
}

type fnCtx struct {
	parent         *fnCtx
	strict         bool
	isAsync        bool
	isGenerator    bool
	isArrow        bool
	allowSuperCall bool
	allowSuperProp bool
	allowNewTarget bool
	allowReturn    bool
	inClassField   bool
	// inParams is set while parsing formal parameters.
	inParams   bool
	kind       FuncKind
	labels     []labelInfo
	breakDepth int // enclosing breakable statements
	iterDepth  int // enclosing loops
	// Arrow parameters are parsed as expressions until we see =>.
	// Track source offsets in the enclosing function so nested bodies
	// cannot hide a yield/await or cause a false positive.
	lastSuspend, lastAwaitName uint32
	dropCtx                    // (see drop.go)
}

// Parser is a recursive-descent JavaScript parser.
type Parser struct {
	// topLevel marks a direct item of a script or module body.
	topLevel        bool
	lex             *Lexer
	tok             Token
	ahead           [2]Token // the next tokens, if they were looked at
	nahead          int
	prevEnd         int
	dynamicParamEnd int   // end of the inserted ')' in a Function constructor, or zero
	prev            Token // the token before tok
	fni             fniState
	fniPIFE         bool // the function about to be parsed is compiled eagerly
	// binParent is the operator whose right operand parseBinary is about
	// to parse (0 elsewhere)
	binParent Tok
	// lhsMsg is V8's error for an invalid target of the assignment or
	// loop head being converted ("" for an assignment); patternDepth
	// counts the patterns around the target being converted
	lhsMsg       string
	patternDepth int
	// likelyCalled is the position of a function V8 guesses is called right
	// away, and so compiles eagerly: one right after a grouping '(' or '!'.
	likelyCalled int
	// fniSpecAt is the position of a function that the language names
	// fniSpecName (var X = function () {}).
	fniSpecAt   int
	fniSpecName string
	fniClass    string // the class whose constructor is about to be parsed
	// fniClassName is the name of the class being parsed
	fniClassName string
	ctx          *fnCtx
	opts         Options
	depth        int
	module       bool
	tla          bool

	labelSetStart      int
	noInArrow          bool
	allowAnonClassDecl bool

	// again are the functions that were dropped, by their positions, in the
	// one being parsed again; whole are the positions of functions of which
	// nothing may be dropped.
	again []*Func
	whole []int
	// root is the position of the one being parsed again (else -1), lastEval
	// that of the last direct eval, and lastDrop of the last function dropped.
	root, lastEval, lastDrop int
	// Spread followed by a trailing comma is legal until a literal is
	// reinterpreted as a pattern. Keep only those rare offsets.
	trailingSpread map[int]bool

	nodes nodes
}

const maxDepth = 2000

// Parse parses a script or module.
func Parse(src string, opts Options) (*Program, error) {
	var whole []int
	for {
		prog, again, err := newParser(src, opts).parse(whole)
		if again < 0 {
			return prog, err
		}
		if whole = append(whole, again); len(whole) > maxWhole {
			opts.Drop = nil
		}
	}
}

func newParser(src string, opts Options) *Parser {
	p := &Parser{lex: NewLexer(src, opts.File), opts: opts, module: opts.Module, labelSetStart: -1, likelyCalled: -1, fniSpecAt: -1,
		root: -1, lastEval: -1, lastDrop: -1}
	if opts.Module {
		p.lex.allowHTMLComments = false
	}
	return p
}

// parse is one attempt to parse a program. If it returns again, it has to be
// parsed once more without dropping anything of the function that is there.
func (p *Parser) parse(whole []int) (prog *Program, again int, err error) {
	opts := p.opts
	p.whole = whole
	again = -1
	defer func() {
		if r := recover(); r != nil {
			switch r := r.(type) {
			case lexPanic:
				prog = nil
				err = r.err
			case dropPanic:
				prog, again = nil, r.at
			default:
				panic(r)
			}
		}
	}()
	p.ctx = &fnCtx{
		strict:         opts.Strict || opts.Module,
		allowNewTarget: opts.AllowNewTarget,
		allowSuperProp: opts.AllowSuperProperty,
		allowSuperCall: opts.AllowSuperCall,
		inClassField:   opts.InClassFieldInit,
		allowReturn:    opts.AllowReturn,
		isAsync:        opts.AllowAwait,
		isGenerator:    opts.AllowYield,
	}
	p.next()
	prog = &Program{Source: p.lex.src, File: opts.File, IsModule: opts.Module, lexer: p.lex}
	prog.Body = p.parseDirectivesAndBody(EOF, nil)
	prog.Strict = p.ctx.strict
	prog.HasTopLevelAwait = p.tla
	prog.SourceURL = p.lex.sourceURL
	return prog, -1, nil
}

// FunctionSource is the text of the function that the Function constructor
// makes of a parameter list and a body. kind selects the function flavor
// ("function", "generator", "async", "asyncGenerator").
func FunctionSource(params, body, kind string) string {
	prefix := "function"
	switch kind {
	case "generator":
		prefix = "function*"
	case "async":
		prefix = "async function"
	case "asyncGenerator":
		prefix = "async function*"
	}
	return "(" + prefix + " anonymous(" + params + "\n) {\n" + body + "\n})"
}

// ParseFunctionParts parses the parameter list and body given to the
// Function constructor, as a program that is their FunctionSource.
func ParseFunctionParts(params, body, kind string) (*Program, error) {
	src := FunctionSource(params, body, kind)
	// Both boundaries have to be the actual delimiters of this function.
	// In particular, comments and default expressions in the parameters
	// cannot consume the start of the body. Check the parameter boundary
	// in parseFunctionRest and the closing brace here, parsing only once.
	p := newParser(src, Options{})
	p.dynamicParamEnd = len(src) - len(" {\n") - len(body) - len("\n})")
	prog, _, err := p.parse(nil)
	if err != nil {
		return nil, err
	}
	invalid := &SyntaxError{Msg: "invalid function source", Line: 1, Column: 1}
	if len(prog.Body) != 1 {
		return nil, invalid
	}
	es, ok := prog.Body[0].(*ExprStmt)
	if !ok {
		return nil, invalid
	}
	fl, ok := es.X.(*FuncLit)
	if !ok || !fl.F.IsDynamic || fl.F.End != len(src)-1 {
		return nil, invalid
	}
	return prog, nil
}

func (p *Parser) errorAt(off int, msg string) {
	p.lex.errorAt(off, msg)
}

func (p *Parser) unexpected() { p.unexpectedTok(p.tok) }

// unexpectedTok reports t as V8's ReportUnexpectedToken does: by the kind
// of token, naming identifiers, keywords and punctuators.
func (p *Parser) unexpectedTok(t Token) {
	p.errorAt(t.Pos, p.unexpectedMsg(t))
}

func (p *Parser) unexpectedMsg(t Token) string {
	switch t.Type {
	case EOF:
		return "Unexpected end of input"
	case Number, BigInt:
		return "Unexpected number"
	case String:
		return "Unexpected string"
	case Template:
		return "Unexpected template string"
	case RegExp:
		return "Unexpected regular expression"
	case PrivateName:
		return "Unexpected identifier '#" + t.Value + "'"
	case Await, Enum:
		return "Unexpected reserved word"
	case At:
		return "Invalid or unexpected token" // V8 has no decorators yet
	case Yield:
		if p.ctx.strict {
			return "Unexpected strict mode reserved word"
		}
		return "Unexpected identifier 'yield'"
	case Ident:
		name := p.tokIdentName(t)
		if !t.Escaped {
			switch name {
			case "async", "get", "set", "of", "using", "accessor":
				return "Unexpected token '" + name + "'" // V8 has tokens for these
			}
		}
		if p.ctx.strict && strictReserved(name) {
			return "Unexpected strict mode reserved word"
		}
		return "Unexpected identifier '" + name + "'"
	}
	if t.Escaped && t.Type.IsKeyword() {
		return "Keyword must not contain escaped characters"
	}
	return "Unexpected token '" + t.Type.String() + "'"
}

// isPlainIdent reports whether t is an identifier V8 scans as a plain
// identifier token, not as one of its contextual keyword tokens.
func (p *Parser) isPlainIdent(t Token) bool {
	if t.Type != Ident {
		return false
	}
	if t.Escaped {
		return true
	}
	switch t.Value {
	case "let", "static", "async", "get", "set", "of", "using", "accessor":
		return false
	}
	return !strictReserved(t.Value)
}

func (p *Parser) tokText(t Token) string {
	if t.End > t.Pos && t.End <= len(p.lex.src) {
		return p.lex.src[t.Pos:t.End]
	}
	return t.Type.String()
}

func (p *Parser) next() {
	p.prevEnd = p.tok.End
	p.prev.Type, p.prev.Pos = p.tok.Type, p.tok.Pos
	if p.nahead > 0 {
		p.tok = p.ahead[0]
		p.nahead--
		if p.nahead > 0 {
			p.ahead[0] = p.ahead[1]
		}
		return
	}
	p.lex.scanNext(&p.tok)
}

func (p *Parser) peek() Token {
	if p.nahead == 0 {
		p.lex.scanNext(&p.ahead[0])
		p.nahead = 1
	}
	return p.ahead[0]
}

func (p *Parser) peek2() Token {
	p.peek()
	if p.nahead == 1 {
		p.lex.scanNext(&p.ahead[1])
		p.nahead = 2
	}
	return p.ahead[1]
}

// arrowNext reports whether the next token is =>. Mostly the next character
// tells that it isn't.
func (p *Parser) arrowNext() bool {
	if l := p.lex; p.nahead == 0 {
		i := l.pos
		for i < len(l.src) && l.src[i] == ' ' {
			i++
		}
		if i < len(l.src) && arrowClass[l.src[i]] {
			return false
		}
	}
	return p.peek().Type == Arrow
}

// arrowClass has the characters that no arrow, line end or comment begins with.
var arrowClass = func() (is [256]bool) {
	for _, c := range ".,;:()[]{}?&|+*%<>!'\"`" {
		is[c] = true
	}
	return is
}()

func (p *Parser) expect(t Tok) Token {
	if p.tok.Type != t {
		p.unexpected()
	}
	p.checkEscapedKeyword()
	tok := p.tok
	p.next()
	return tok
}

func (p *Parser) eat(t Tok) bool {
	if p.tok.Type == t {
		p.checkEscapedKeyword()
		p.next()
		return true
	}
	return false
}

// checkEscapedKeyword rejects a reserved word spelled with escapes where it
// is used as a keyword (await and yield are contextual: checked by callers).
func (p *Parser) checkEscapedKeyword() {
	if t := &p.tok; t.Escaped && t.Type.IsKeyword() && t.Type != Await && t.Type != Yield {
		p.errorAt(t.Pos, "Keyword must not contain escaped characters")
	}
}

func (p *Parser) isIdentName(name string) bool {
	return p.tok.Type == Ident && p.tok.Value == name && !p.tok.Escaped
}

func (p *Parser) semicolon() {
	if p.tok.Type == Semicolon {
		p.next()
		return
	}
	if p.tok.Type == RBrace || p.tok.Type == EOF || p.tok.NewlineBefore {
		return
	}
	if p.prev.Type == Await && !p.ctx.isAsync {
		// `await x` outside an async function: V8 names the mistake
		p.errorAt(p.prev.Pos, "await is only valid in async functions and the top level bodies of modules")
	}
	p.unexpected()
}

func (p *Parser) enter() {
	p.depth++
	if p.depth > maxDepth {
		p.errorAt(p.tok.Pos, "too many nested expressions or statements")
	}
}

func (p *Parser) leave() { p.depth-- }

// strictReserved reports whether name is reserved in strict mode.
func strictReserved(name string) bool {
	switch name {
	case "implements", "interface", "let", "package", "private", "protected", "public", "static", "yield":
		return true
	}
	return false
}

// identifier token usable as an IdentifierReference / BindingIdentifier in
// the current context?
func (p *Parser) isIdentTok(t *Token) bool {
	switch t.Type {
	case Ident:
		if p.ctx.strict && strictReserved(t.Value) {
			return false
		}
		return true
	case Yield:
		return !p.ctx.isGenerator && !p.ctx.strict
	case Await:
		return !p.ctx.isAsync && !p.module && !(p.ctx.inClassField && p.ctx.kind == FuncStaticBlock)
	case Let:
		return false
	}
	return false
}

// Let is not a token type; declared for clarity.
const Let Tok = 255

func (p *Parser) checkBindingName(name string, off int, lexical bool) {
	if p.ctx.strict {
		if name == "eval" || name == "arguments" {
			p.errorAt(off, "Unexpected eval or arguments in strict mode")
		}
		if strictReserved(name) {
			p.errorAt(off, "Unexpected strict mode reserved word")
		}
	}
	if lexical && name == "let" {
		p.errorAt(off, "let is disallowed as a lexically bound name")
	}
	if name == "await" {
		if p.ctx.isAsync || p.module {
			p.errorAt(off, "Unexpected reserved word")
		}
		p.ctx.lastAwaitName = uint32(off)
	}
	if name == "yield" && (p.ctx.isGenerator || p.ctx.strict) {
		p.errorAt(off, "Unexpected identifier 'yield'")
	}
}

func (p *Parser) parseIdentName() (string, int) {
	// any IdentifierName including reserved words
	t := p.tok
	if t.Type == Ident || t.Type.IsKeyword() {
		p.next()
		return p.tokIdentName(t), t.Pos
	}
	p.unexpected()
	return "", 0
}

func (p *Parser) tokIdentName(t Token) string {
	if t.Type == Ident || t.Value != "" {
		return t.Value // decoded (escapes)
	}
	return p.lex.src[t.Pos:t.End]
}

// parseBindingIdent parses a BindingIdentifier.
func (p *Parser) parseBindingIdent(lexical bool) *Identifier {
	t := p.tok
	if !p.isIdentTok(&t) {
		p.unexpected()
	}
	name := p.tokIdentName(t)
	if t.Escaped && t.Type == Ident {
		if keyword(name) != Ident {
			p.errorAt(t.Pos, "Keyword must not contain escaped characters")
		}
	}
	p.checkBindingName(name, t.Pos, lexical)
	p.next()
	return p.nodes.idents.add(Identifier{pos{t.Pos}, name})
}

// ---------------------------------------------------------------------------
// Statements

func (p *Parser) parseDirectivesAndBody(end Tok, onStrict func(off int)) []Stmt {
	from := len(p.nodes.stmts.stack)
	directives := true
	octalBefore := -1
	octalMsg := ""
	for p.tok.Type != end {
		if directives {
			if p.tok.Type == String {
				t := p.tok
				raw := p.lex.src[t.Pos:t.End]
				pk := p.peek()
				isDirective := pk.Type == Semicolon || pk.Type == RBrace || pk.Type == EOF || pk.NewlineBefore
				if isDirective {
					switch pk.Type {
					case Dot, LBracket, LParen, Plus, Minus, Comma, Question, Assign:
						if !pk.NewlineBefore || pk.Type != LParen {
							isDirective = false
						}
					}
				}
				if isDirective && pk.NewlineBefore && pk.Type != Semicolon && pk.Type != RBrace && pk.Type != EOF {
					// a following token on a new line might continue the expression
					switch pk.Type {
					case Dot, LBracket, LParen, Plus, Minus, Comma, Question, Assign, Star, Slash, Percent,
						Lt, Gt, Le, Ge, Eq, Ne, StrictEq, StrictNe, And, Or, Nullish, BitAnd, BitOr, BitXor,
						Template, In, Instanceof:
						isDirective = false
					}
				}
				if isDirective {
					if t.OctalEscape && octalBefore < 0 {
						octalBefore, octalMsg = t.Rare.At, t.Rare.Msg
					}
					if raw == `"use strict"` || raw == `'use strict'` {
						p.ctx.strict = true
						if onStrict != nil {
							onStrict(t.Pos) // also in strict code (non-simple parameters)
						}
						if octalBefore >= 0 {
							p.errorAt(octalBefore, octalMsg)
						}
					}
					p.topLevel = end == EOF && p.ctx.parent == nil && !p.opts.AllowReturn
					stmt := p.parseStatementListItem()
					p.nodes.stmts.push(stmt)
					continue
				}
			}
			directives = false
		}
		p.topLevel = end == EOF && p.ctx.parent == nil && !p.opts.AllowReturn
		p.nodes.stmts.push(p.parseStatementListItem())
	}
	return p.nodes.stmts.take(from)
}

func (p *Parser) parseStatementListItem() Stmt {
	top := p.topLevel
	p.topLevel = false
	p.checkEscapedKeyword()
	switch p.tok.Type {
	case Function:
		return p.parseFunctionDecl(false, p.tok.Pos)
	case Class:
		return p.parseClassDecl()
	case Const:
		d := p.parseVarDecl(DeclConst, false)
		p.semicolon()
		return d
	case Import:
		pk := p.peek()
		if pk.Type != LParen && pk.Type != Dot {
			if !p.module {
				p.errorAt(p.tok.Pos, "Cannot use import statement outside a module")
			}
			if !top {
				p.unexpectedTok(pk) // V8 reads import(...) or import.meta
			}
			return p.parseImportDecl()
		}
	case Export:
		if !p.module {
			p.errorAt(p.tok.Pos, "Unexpected token 'export'")
		}
		if !top {
			p.unexpected()
		}
		return p.parseExportDecl()
	case Ident:
		if p.tok.Escaped {
			break
		}
		switch p.tok.Value {
		case "let":
			if p.isLetDecl() {
				d := p.parseVarDecl(DeclLet, false)
				p.semicolon()
				return d
			}
		case "async":
			pk := p.peek()
			if pk.Type == Function && !pk.NewlineBefore {
				start := p.tok.Pos
				p.next()
				return p.parseFunctionDecl(true, start)
			}
		case "using":
			if p.isUsingDecl() {
				if top && !p.module {
					p.errorAt(p.tok.Pos, "Using declaration is not allowed at the top level of a script")
				}
				d := p.parseVarDecl(DeclUsing, false)
				p.semicolon()
				return d
			}
		}
	case Await:
		if p.isAwaitUsingDecl() {
			d := p.parseVarDecl(DeclAwaitUsing, false)
			p.semicolon()
			return d
		}
	}
	return p.parseStatement()
}

func (p *Parser) isLetDecl() bool {
	pk := p.peek()
	switch pk.Type {
	case LBracket, LBrace:
		return true
	case Ident, Yield, Await:
		if pk.Type == Ident && (pk.Value == "in" || pk.Value == "instanceof") {
			return false
		}
		if pk.NewlineBefore && pk.Type == Ident && pk.Value == "of" {
			return false
		}
		return true
	}
	if pk.Type.IsKeyword() && !pk.NewlineBefore {
		if pk.Type == In || pk.Type == Instanceof {
			return false
		}
		return true // let if → error later
	}
	return false
}

func (p *Parser) isUsingDecl() bool {
	pk := p.peek()
	if pk.NewlineBefore {
		return false
	}
	if pk.Type == Ident && !(pk.Value == "in" && !pk.Escaped) {
		if pk.Value == "of" {
			// `using of` ... only a declaration if followed by = (rare)
			pk2 := p.peek2()
			return pk2.Type == Assign
		}
		return true
	}
	return pk.Type == Yield || pk.Type == Await
}

func (p *Parser) isAwaitUsingDecl() bool {
	if !p.ctx.isAsync && !(p.module && p.ctx.parent == nil) {
		return false
	}
	pk := p.peek()
	if pk.Type != Ident || pk.Value != "using" || pk.NewlineBefore || pk.Escaped {
		return false
	}
	pk2 := p.peek2()
	return !pk2.NewlineBefore && (pk2.Type == Ident || pk2.Type == Yield || pk2.Type == Await)
}

func (p *Parser) parseStatement() Stmt {
	p.enter()
	defer p.leave()
	p.checkEscapedKeyword()
	t := p.tok
	switch t.Type {
	case LBrace:
		return p.parseBlock()
	case Semicolon:
		p.next()
		return &EmptyStmt{pos{t.Pos}}
	case Var:
		d := p.parseVarDecl(DeclVar, false)
		p.semicolon()
		return d
	case If:
		return p.parseIf()
	case For:
		return p.parseFor()
	case While:
		p.next()
		p.expect(LParen)
		test := p.parseExpression(false)
		p.expect(RParen)
		body := p.parseLoopBody()
		return &WhileStmt{pos{t.Pos}, test, body}
	case Do:
		p.next()
		body := p.parseLoopBody()
		if p.tok.Type != While {
			p.unexpected()
		}
		p.next()
		p.expect(LParen)
		test := p.parseExpression(false)
		p.expect(RParen)
		p.eat(Semicolon)
		return &DoWhileStmt{pos{t.Pos}, body, test}
	case Continue:
		p.next()
		s := &ContinueStmt{pos: pos{t.Pos}}
		if p.isIdentTok(&p.tok) && !p.tok.NewlineBefore {
			s.Label = p.tokIdentName(p.tok)
			found := false
			for i := len(p.ctx.labels) - 1; i >= 0; i-- {
				if p.ctx.labels[i].name == s.Label {
					if !p.ctx.labels[i].iteration {
						p.errorAt(p.tok.Pos, "Illegal continue statement: '"+s.Label+"' does not denote an iteration statement")
					}
					found = true
					break
				}
			}
			if !found {
				p.errorAt(p.tok.Pos, "Undefined label '"+s.Label+"'")
			}
			p.next()
		} else if p.ctx.iterDepth == 0 {
			p.errorAt(t.Pos, "Illegal continue statement: no surrounding iteration statement")
		}
		p.semicolon()
		return s
	case Break:
		p.next()
		s := &BreakStmt{pos: pos{t.Pos}}
		if p.isIdentTok(&p.tok) && !p.tok.NewlineBefore {
			s.Label = p.tokIdentName(p.tok)
			found := false
			for _, l := range p.ctx.labels {
				if l.name == s.Label {
					found = true
				}
			}
			if !found {
				p.errorAt(p.tok.Pos, "Undefined label '"+s.Label+"'")
			}
			p.next()
		} else if p.ctx.breakDepth == 0 {
			p.errorAt(t.Pos, "Illegal break statement")
		}
		p.semicolon()
		return s
	case Return:
		if !p.ctx.allowReturn {
			p.errorAt(t.Pos, "Illegal return statement")
		}
		p.next()
		s := p.nodes.returns.add(ReturnStmt{pos: pos{t.Pos}})
		if p.tok.Type != Semicolon && p.tok.Type != RBrace && p.tok.Type != EOF && !p.tok.NewlineBefore {
			s.X = p.parseExpression(false)
		}
		p.semicolon()
		return s
	case Throw:
		p.next()
		if p.tok.NewlineBefore {
			p.errorAt(t.Pos, "Illegal newline after throw")
		}
		x := p.parseExpression(false)
		p.semicolon()
		return &ThrowStmt{pos{t.Pos}, x}
	case Try:
		return p.parseTry()
	case Switch:
		return p.parseSwitch()
	case With:
		if p.ctx.strict {
			p.errorAt(t.Pos, "Strict mode code may not include a with statement")
		}
		p.next()
		p.expect(LParen)
		obj := p.parseExpression(false)
		p.expect(RParen)
		within := p.ctx.within
		p.ctx.within = true
		body := p.parseStatement()
		p.ctx.within = within
		p.checkLabelledFunction(body)
		return &WithStmt{pos{t.Pos}, obj, body}
	case Debugger:
		p.next()
		p.semicolon()
		return &DebuggerStmt{pos{t.Pos}}
	case Function:
		// function declarations are only allowed in statement lists, if
		// bodies and labelled statements (Annex B), handled by the callers
		if p.ctx.strict {
			p.errorAt(t.Pos, "In strict mode code, functions can only be declared at top level or inside a block.")
		}
		p.errorAt(t.Pos, "In non-strict mode code, functions can only be declared at top level, inside a block, or as the body of an if statement.")
	case Class:
		p.errorAt(t.Pos, "Unexpected token 'class'")
	case Const:
		p.errorAt(t.Pos, "Lexical declaration cannot appear in a single-statement context")
	case Import:
		pk := p.peek()
		if pk.Type != LParen && pk.Type != Dot {
			if !p.module {
				p.errorAt(t.Pos, "Cannot use import statement outside a module")
			}
			p.unexpectedTok(pk)
		}
	case Ident:
		if t.Value == "let" && !t.Escaped {
			pk := p.peek()
			if pk.Type == LBracket || (pk.Type == LBrace || p.isPlainIdent(pk)) && !pk.NewlineBefore {
				p.errorAt(t.Pos, "Lexical declaration cannot appear in a single-statement context")
			}
		}
		if t.Value == "async" && !t.Escaped {
			pk := p.peek()
			if pk.Type == Function && !pk.NewlineBefore {
				p.errorAt(t.Pos, "Async functions can only be declared at the top level or inside a block.")
			}
		}
	}
	// labeled statement?
	if p.isIdentTok(&p.tok) {
		pk := p.peek()
		if pk.Type == Colon {
			name := p.tokIdentName(p.tok)
			if p.tok.Type == Ident && p.tok.Escaped {
				if keyword(name) != Ident {
					p.errorAt(p.tok.Pos, "Keyword must not contain escaped characters")
				}
			}
			for _, l := range p.ctx.labels {
				if l.name == name {
					p.errorAt(p.tok.Pos, "Label '"+name+"' has already been declared")
				}
			}
			p.next()
			p.next()
			p.ctx.labels = append(p.ctx.labels, labelInfo{name, false})
			if p.labelSetStart < 0 {
				p.labelSetStart = len(p.ctx.labels) - 1
			}
			if p.tok.Type == For || p.tok.Type == While || p.tok.Type == Do {
				for i := p.labelSetStart; i < len(p.ctx.labels); i++ {
					p.ctx.labels[i].iteration = true
				}
			}
			bodyIsLabel := p.isIdentTok(&p.tok) && p.peek().Type == Colon
			if !bodyIsLabel {
				p.labelSetStart = -1
			}
			var body Stmt
			if p.tok.Type == Function {
				if p.ctx.strict {
					p.errorAt(p.tok.Pos, "In strict mode code, functions can only be declared at top level or inside a block.")
				}
				body = p.parseSingleFunctionDecl()
			} else {
				body = p.parseStatement()
			}
			p.ctx.labels = p.ctx.labels[:len(p.ctx.labels)-1]
			return &LabeledStmt{pos{t.Pos}, name, body}
		}
	}
	x := p.parseExpression(false)
	p.semicolon()
	return p.nodes.exprStmts.add(ExprStmt{pos{t.Pos}, x})
}

func (p *Parser) parseLoopBody() Stmt {
	p.ctx.breakDepth++
	p.ctx.iterDepth++
	s := p.parseStatement()
	p.ctx.breakDepth--
	p.ctx.iterDepth--
	if fd, ok := s.(*FuncDecl); ok {
		p.errorAt(fd.Pos(), "In non-strict mode code, functions can only be declared at top level, inside a block, or as the body of an if statement.")
	}
	p.checkLabelledFunction(s)
	return s
}

// checkLabelledFunction rejects a labelled function declaration as the body
// of an if, with or iteration statement (IsLabelledFunction).
func (p *Parser) checkLabelledFunction(s Stmt) {
	ls, ok := s.(*LabeledStmt)
	for ok {
		if fd, isFn := ls.Body.(*FuncDecl); isFn {
			p.errorAt(fd.Pos(), "In non-strict mode code, functions can only be declared at top level, inside a block, or as the body of an if statement.")
		}
		ls, ok = ls.Body.(*LabeledStmt)
	}
}

func (p *Parser) parseBlock() *BlockStmt {
	t := p.expect(LBrace)
	from := len(p.nodes.stmts.stack)
	for p.tok.Type != RBrace {
		if p.tok.Type == EOF {
			p.unexpected()
		}
		p.nodes.stmts.push(p.parseStatementListItem())
	}
	p.next()
	return p.nodes.blocks.add(BlockStmt{pos{t.Pos}, p.nodes.stmts.take(from)})
}

func (p *Parser) parseIf() Stmt {
	t := p.tok
	p.next()
	p.expect(LParen)
	test := p.parseExpression(false)
	p.expect(RParen)
	cons := p.parseIfBody()
	var alt Stmt
	if p.eat(Else) {
		alt = p.parseIfBody()
	}
	return p.nodes.ifs.add(IfStmt{pos{t.Pos}, test, cons, alt})
}

func (p *Parser) parseIfBody() Stmt {
	if p.tok.Type == Function && !p.ctx.strict {
		// Annex B.3.4: FunctionDeclarations in IfStatement clauses
		f := p.parseSingleFunctionDecl()
		return p.nodes.blocks.add(BlockStmt{pos{f.Pos()}, []Stmt{f}})
	}
	s := p.parseStatement()
	p.checkLabelledFunction(s)
	return s
}

func (p *Parser) parseVarDecl(kind DeclKind, noIn bool) *VarDecl {
	t := p.tok
	p.next()
	if kind == DeclAwaitUsing {
		if t.Escaped {
			p.errorAt(t.Pos, "Keyword must not contain escaped characters")
		}
		p.next() // using
		if p.module && p.ctx.parent == nil {
			p.tla = true // (at the end of the block)
		}
	}
	d, from := p.nodes.vars.add(VarDecl{pos: pos{t.Pos}, Kind: kind}), len(p.nodes.declLists.stack)
	for {
		dp := p.tok.Pos
		var target Expr
		if kind == DeclUsing || kind == DeclAwaitUsing {
			target = p.parseBindingIdent(true)
		} else {
			target = p.parseBindingTarget(kind != DeclVar)
		}
		decl := p.nodes.decls.add(Declarator{pos: pos{dp}, Target: target})
		if p.eat(Assign) {
			top := p.fniEnter()
			if id, ok := target.(*Identifier); ok {
				p.fniPush(id.Name, fniVar)
				p.fniSpecAt, p.fniSpecName = p.tok.Pos, id.Name
			}
			decl.Init = p.parseAssign(noIn)
			if _, ok := target.(*Identifier); ok {
				p.fniInferUnlessCall(decl.Init)
			}
			p.fniExit(top)
		} else if !noIn || !(p.tok.Type == In || p.isIdentName("of")) {
			if _, ok := target.(*Identifier); !ok {
				p.errorAt(target.Pos(), "Missing initializer in destructuring declaration")
			}
			if kind == DeclConst || kind == DeclUsing || kind == DeclAwaitUsing {
				p.errorAt(target.Pos(), "Missing initializer in const declaration")
			}
		}
		p.nodes.declLists.push(decl)
		if !p.eat(Comma) {
			break
		}
	}
	d.List = p.nodes.declLists.take(from)
	return d
}

// parseBindingTarget parses a BindingIdentifier or BindingPattern.
func (p *Parser) parseBindingTarget(lexical bool) Expr {
	switch p.tok.Type {
	case LBracket:
		return p.parseArrayBindingPattern(lexical)
	case LBrace:
		return p.parseObjectBindingPattern(lexical)
	}
	return p.parseBindingIdent(lexical)
}

func (p *Parser) parseBindingElement(lexical bool) Expr {
	start := p.tok.Pos
	target := p.parseBindingTarget(lexical)
	if p.eat(Assign) {
		def := p.parseAssign(false)
		return &AssignPattern{pos{start}, target, def}
	}
	return target
}

func (p *Parser) parseArrayBindingPattern(lexical bool) Expr {
	t := p.expect(LBracket)
	ap := &ArrayPattern{pos: pos{t.Pos}}
	for p.tok.Type != RBracket {
		if p.tok.Type == Comma {
			p.next()
			ap.Elems = append(ap.Elems, nil)
			continue
		}
		if p.tok.Type == Ellipsis {
			rp := p.tok.Pos
			p.next()
			ap.Rest = &RestElement{pos{rp}, p.parseBindingTarget(lexical)}
			if p.tok.Type == Comma {
				p.errorAt(p.tok.Pos, "Rest element must be last element")
			}
			break
		}
		ap.Elems = append(ap.Elems, p.parseBindingElement(lexical))
		if p.tok.Type != RBracket {
			p.expect(Comma)
		}
	}
	p.expect(RBracket)
	return ap
}

func (p *Parser) parseObjectBindingPattern(lexical bool) Expr {
	t := p.expect(LBrace)
	op := &ObjectPattern{pos: pos{t.Pos}}
	for p.tok.Type != RBrace {
		if p.tok.Type == Ellipsis {
			rp := p.tok.Pos
			p.next()
			op.Rest = &RestElement{pos{rp}, p.parseBindingIdent(lexical)}
			break
		}
		pp := &PatternProp{pos: pos{p.tok.Pos}}
		keyTok := p.tok
		key, keyExpr, computed := p.parsePropertyKey()
		pp.Key, pp.KeyExpr, pp.Computed = key, keyExpr, computed
		if p.eat(Colon) {
			pp.Value = p.parseBindingElement(lexical)
		} else {
			// shorthand: key must be an identifier
			if computed || !(keyTok.Type == Ident || keyTok.Type == Yield || keyTok.Type == Await) {
				p.unexpected() // V8 wanted a ':' after the key
			}
			if !p.isIdentTok(&keyTok) {
				p.unexpectedTok(keyTok)
			}
			if keyTok.Escaped {
				if keyword(key) != Ident {
					p.errorAt(keyTok.Pos, "Keyword must not contain escaped characters")
				}
			}
			p.checkBindingName(key, keyTok.Pos, lexical)
			var target Expr = p.nodes.idents.add(Identifier{pos{keyTok.Pos}, key})
			if p.eat(Assign) {
				target = &AssignPattern{pos{keyTok.Pos}, target, p.parseAssign(false)}
			}
			pp.Value = target
		}
		op.Props = append(op.Props, pp)
		if p.tok.Type != RBrace {
			p.expect(Comma)
		}
	}
	p.expect(RBrace)
	return op
}

func (p *Parser) parseFor() Stmt {
	t := p.tok
	p.next()
	isAwait := false
	if p.tok.Type == Await {
		if p.tok.Escaped {
			p.errorAt(p.tok.Pos, "Keyword must not contain escaped characters")
		}
		if !p.ctx.isAsync && !(p.module && p.ctx.parent == nil) {
			p.errorAt(p.tok.Pos, "Unexpected reserved word")
		}
		if p.ctx.parent == nil && p.module {
			p.tla = true
		}
		isAwait = true
		p.next()
	}
	p.expect(LParen)
	var init Node
	if p.tok.Type == Semicolon {
		// no init
	} else {
		var decl *VarDecl
		switch {
		case p.tok.Type == Var:
			decl = p.parseVarDecl(DeclVar, true)
		case p.tok.Type == Const:
			decl = p.parseVarDecl(DeclConst, true)
		case p.isIdentName("let") && p.isLetDeclInFor():
			decl = p.parseVarDecl(DeclLet, true)
		case p.isIdentName("using") && p.isUsingDecl():
			decl = p.parseVarDecl(DeclUsing, true)
		case p.tok.Type == Await && p.isAwaitUsingDecl():
			decl = p.parseVarDecl(DeclAwaitUsing, true)
		}
		if decl != nil {
			inOf := p.tok.Type == In || p.isIdentName("of")
			if inOf && len(decl.List) > 1 {
				loop := "for-in"
				if p.tok.Type != In {
					loop = "for-of"
				}
				p.errorAt(decl.List[0].Pos(), "Invalid left-hand side in "+loop+" loop: Must have a single binding.")
			}
			if isAwait && !inOf && decl.List[0].Init != nil {
				p.errorAt(decl.List[0].Pos(), "for-await-of loop variable declaration may not have an initializer.")
			}
			if inOf && len(decl.List) == 1 {
				isOf := p.tok.Type != In
				d0 := decl.List[0]
				if d0.Init != nil {
					// Annex B: for (var x = 1 in obj) allowed in sloppy mode
					_, isId := d0.Target.(*Identifier)
					if isOf || p.ctx.strict || decl.Kind != DeclVar || !isId {
						loop := "for-in"
						if isAwait {
							loop = "for-await-of"
						} else if isOf {
							loop = "for-of"
						}
						p.errorAt(d0.Pos(), loop+" loop variable declaration may not have an initializer.")
					}
				}
				if !isOf && (decl.Kind == DeclUsing || decl.Kind == DeclAwaitUsing) {
					p.errorAt(decl.Pos(), "using declarations are not allowed in for-in")
				}
				return p.parseForInOf(t.Pos, decl, isOf, isAwait)
			}
			for _, d := range decl.List {
				if d.Init == nil {
					if _, ok := d.Target.(*Identifier); !ok {
						p.errorAt(d.Pos(), "Missing initializer in destructuring declaration")
					}
					if decl.Kind == DeclConst || decl.Kind == DeclUsing || decl.Kind == DeclAwaitUsing {
						p.errorAt(d.Pos(), "Missing initializer in const declaration")
					}
				}
			}
			init = decl
		} else {
			startTok := p.tok
			x := p.parseExpressionNoIn()
			if p.tok.Type == In || p.isIdentName("of") {
				isOf := p.tok.Type != In
				if isOf && startTok.Type == Ident && startTok.Value == "async" && !startTok.Escaped {
					if id, ok := x.(*Identifier); ok && id.Name == "async" && !isAwait {
						p.errorAt(startTok.Pos, "The left-hand side of a for-of loop may not be 'async'.")
					}
				}
				if isOf && startTok.Type == Ident && startTok.Value == "let" {
					p.errorAt(startTok.Pos, "The left-hand side of a for-of loop may not start with 'let'.")
				}
				p.lhsMsg = "Invalid left-hand side in for-loop"
				target := p.toAssignTarget(x, false)
				p.lhsMsg = ""
				return p.parseForInOf(t.Pos, target, isOf, isAwait)
			}
			init = x
		}
	}
	if isAwait {
		p.unexpected() // for await (;;)
	}
	p.expect(Semicolon)
	var test, update Expr
	if p.tok.Type != Semicolon {
		test = p.parseExpression(false)
	}
	p.expect(Semicolon)
	if p.tok.Type != RParen {
		update = p.parseExpression(false)
	}
	p.expect(RParen)
	body := p.parseLoopBody()
	return &ForStmt{pos{t.Pos}, init, test, update, body}
}

func (p *Parser) isLetDeclInFor() bool {
	pk := p.peek()
	switch pk.Type {
	case LBracket, LBrace, Yield, Await:
		return true
	case Ident:
		if pk.Value == "in" {
			return false
		}
		return true
	}
	return false
}

func (p *Parser) parseExpressionNoIn() Expr {
	return p.parseExpression(true)
}

func (p *Parser) parseForInOf(start int, left Node, isOf, isAwait bool) Stmt {
	p.checkEscapedKeyword()
	p.next() // in / of
	var right Expr
	if isOf {
		right = p.parseAssign(false)
	} else {
		if isAwait {
			p.unexpectedTok(p.prev) // for await (x in y)
		}
		right = p.parseExpression(false)
	}
	p.expect(RParen)
	body := p.parseLoopBody()
	if isOf {
		return &ForOfStmt{pos{start}, left, right, body, isAwait}
	}
	return &ForInStmt{pos{start}, left, right, body}
}

func (p *Parser) parseTry() Stmt {
	t := p.tok
	p.next()
	s := &TryStmt{pos: pos{t.Pos}}
	s.Block = p.parseBlock()
	if p.tok.Type == Catch {
		p.next()
		if p.eat(LParen) {
			// The restriction on binding let in a lexical declaration does
			// not apply to catch parameters. Strict mode still reserves it.
			s.Param = p.parseBindingTarget(false)
			p.expect(RParen)
		}
		s.Handler = p.parseBlock()
	}
	if p.tok.Type == Finally {
		p.next()
		s.Finalizer = p.parseBlock()
	}
	if s.Handler == nil && s.Finalizer == nil {
		p.errorAt(p.prev.Pos, "Missing catch or finally after try")
	}
	return s
}

func (p *Parser) parseSwitch() Stmt {
	t := p.tok
	p.next()
	p.expect(LParen)
	disc := p.parseExpression(false)
	p.expect(RParen)
	p.expect(LBrace)
	s := &SwitchStmt{pos: pos{t.Pos}, Disc: disc}
	p.ctx.breakDepth++
	hasDefault := false
	for p.tok.Type != RBrace {
		c := &SwitchCase{pos: pos{p.tok.Pos}}
		if p.eat(Default) {
			if hasDefault {
				p.errorAt(c.Pos(), "More than one default clause in switch statement")
			}
			hasDefault = true
		} else {
			p.expect(Case)
			c.Test = p.parseExpression(false)
		}
		p.expect(Colon)
		from := len(p.nodes.stmts.stack)
		for p.tok.Type != Case && p.tok.Type != Default && p.tok.Type != RBrace {
			if p.tok.Type == EOF {
				p.unexpected()
			}
			stmt := p.parseStatementListItem()
			if decl, ok := stmt.(*VarDecl); ok && (decl.Kind == DeclUsing || decl.Kind == DeclAwaitUsing) {
				p.errorAt(decl.Pos(), "Using declaration is not allowed directly in a switch case")
			}
			p.nodes.stmts.push(stmt)
		}
		c.Body = p.nodes.stmts.take(from)
		s.Cases = append(s.Cases, c)
	}
	p.ctx.breakDepth--
	p.next()
	return s
}

// ---------------------------------------------------------------------------
// Functions

// parseSingleFunctionDecl parses a function declaration that is the body of
// an if or labelled statement, where a generator is not allowed.
func (p *Parser) parseSingleFunctionDecl() Stmt {
	if pk := p.peek(); pk.Type == Star {
		p.errorAt(pk.Pos, "Generators can only be declared at the top level or inside a block.")
	}
	return p.parseFunctionDecl(false, p.tok.Pos)
}

func (p *Parser) parseFunctionDecl(isAsync bool, start int) Stmt {
	p.expect(Function)
	isGen := p.eat(Star)
	var name *Identifier
	// the name of a declaration is bound in the enclosing scope, so it is
	// validated in the enclosing context
	if p.tok.Type != LParen {
		name = p.parseBindingIdent(false)
	} else {
		p.errorAt(p.prev.Pos, "Function statements require a function name")
	}
	f := p.parseFunctionRest(start, name, FuncNormal, isAsync, isGen, true)
	return &FuncDecl{pos{start}, f}
}

func (p *Parser) parseFunctionExpr(isAsync bool, start int) Expr {
	pife := p.likelyCalled == start // (function () {...}) is compiled eagerly
	p.expect(Function)
	isGen := p.eat(Star)
	var name *Identifier
	if p.tok.Type != LParen {
		// the name of a function expression is in the function's own scope
		save := p.ctx
		tmp := fnCtx{strict: save.strict, isAsync: isAsync, isGenerator: isGen}
		p.ctx = &tmp
		name = p.parseBindingIdent(false)
		p.ctx = save
	}
	p.fniPIFE = pife
	f := p.parseFunctionRest(start, name, FuncNormal, isAsync, isGen, false)
	if name == nil {
		p.fniAddFunc(&f.InferredName)
	}
	return p.nodes.funcs.add(FuncLit{pos{start}, f})
}

// parseFunctionRest parses "(params) { body }".
func (p *Parser) parseFunctionRest(start int, name *Identifier, kind FuncKind, isAsync, isGen, isDecl bool) *Func {
	if f := p.skipDropped(start); f != nil {
		return f
	}
	f := &Func{pos: pos{start}, Name: name, Kind: kind, IsAsync: isAsync, IsGenerator: isGen, IsDecl: isDecl, Start: start}
	own := p.fniClass
	if name != nil {
		own = name.Name
	} else if p.fniSpecAt == start {
		own = p.fniSpecName
	}
	pife := p.fniPIFE
	p.fniPIFE, p.fniClass = false, ""
	if !pife {
		outer := p.fniBody(own, false)
		defer func() { p.fniBodyEnd(outer, false) }()
	}
	ctx := &fnCtx{
		parent:      p.ctx,
		strict:      p.ctx.strict,
		isAsync:     isAsync,
		isGenerator: isGen,
		kind:        kind,
		allowReturn: true,
		dropCtx:     p.enterDrop(start),
	}
	switch kind {
	case FuncMethod, FuncGetter, FuncSetter:
		ctx.allowSuperProp = true
		ctx.allowNewTarget = true
	case FuncClassConstructor:
		ctx.allowSuperProp = true
		ctx.allowNewTarget = true
	case FuncDerivedConstructor:
		ctx.allowSuperProp = true
		ctx.allowSuperCall = true
		ctx.allowNewTarget = true
	default:
		ctx.allowNewTarget = true
	}
	saved := p.ctx
	p.ctx = ctx
	defer func() { p.ctx = saved }()
	lparen := p.tok.Pos
	from, mark := saved.dropFrom(lparen, own), p.dropMark()
	p.expect(LParen)
	ctx.inParams = true
	f.Params, f.SimpleParams = p.parseFormalParams()
	if p.dynamicParamEnd != 0 && saved.parent == nil {
		if p.prevEnd != p.dynamicParamEnd {
			p.errorAt(lparen, "invalid function source")
		}
		f.IsDynamic = true
	}
	ctx.inParams = false
	switch kind {
	case FuncGetter:
		if len(f.Params) != 0 {
			p.errorAt(lparen, "Getter must not have any formal parameters.")
		}
	case FuncSetter:
		if len(f.Params) != 1 {
			p.errorAt(lparen, "Setter must have exactly one formal parameter.")
		}
		if _, ok := f.Params[0].(*RestElement); ok {
			p.errorAt(lparen, "Setter function argument must not be a rest parameter")
		}
	}
	p.expect(LBrace)
	wasStrict := ctx.strict
	f.Body = p.parseDirectivesAndBody(RBrace, func(off int) {
		if !f.SimpleParams {
			p.errorAt(off, "Illegal 'use strict' directive in function with non-simple parameter list")
		}
	})
	f.Strict = ctx.strict
	if f.Strict && !wasStrict {
		// retroactively validate name and params
		if name != nil {
			p.checkStrictBinding(name.Name, name.Pos())
		}
		for _, prm := range f.Params {
			p.walkPatternNames(prm, func(id *Identifier) { p.checkStrictBinding(id.Name, id.Pos()) })
		}
	}
	p.checkParamDuplicates(f, f.Strict || !f.SimpleParams || kind == FuncArrow || kind == FuncMethod || kind == FuncGetter || kind == FuncSetter || kind == FuncClassConstructor || kind == FuncDerivedConstructor)
	f.End = p.tok.End
	if !pife && kind != FuncClassConstructor && kind != FuncDerivedConstructor {
		p.drop(f, ctx, from, &mark)
	}
	p.expect(RBrace)
	return f
}

func (p *Parser) checkStrictBinding(name string, off int) {
	if name == "eval" || name == "arguments" {
		p.errorAt(off, "Unexpected eval or arguments in strict mode")
	}
	if strictReserved(name) {
		p.errorAt(off, "Unexpected strict mode reserved word")
	}
}

func (p *Parser) checkParamDuplicates(f *Func, strictCheck bool) {
	if !strictCheck {
		return
	}
	seen := map[string]bool{}
	for _, prm := range f.Params {
		p.walkPatternNames(prm, func(id *Identifier) {
			if seen[id.Name] {
				p.errorAt(id.Pos(), "Duplicate parameter name not allowed in this context")
			}
			seen[id.Name] = true
		})
	}
}

// walkPatternNames calls fn for every bound identifier in a binding pattern.
func (p *Parser) walkPatternNames(e Expr, fn func(*Identifier)) {
	WalkPatternNames(e, fn)
}

// WalkPatternNames calls fn for every identifier bound by pattern e.
func WalkPatternNames(e Expr, fn func(*Identifier)) {
	switch n := e.(type) {
	case *Identifier:
		fn(n)
	case *AssignPattern:
		WalkPatternNames(n.Target, fn)
	case *RestElement:
		WalkPatternNames(n.Target, fn)
	case *ArrayPattern:
		for _, el := range n.Elems {
			if el != nil {
				WalkPatternNames(el, fn)
			}
		}
		if n.Rest != nil {
			WalkPatternNames(n.Rest, fn)
		}
	case *ObjectPattern:
		for _, pp := range n.Props {
			WalkPatternNames(pp.Value, fn)
		}
		if n.Rest != nil {
			WalkPatternNames(n.Rest, fn)
		}
	}
}

func (p *Parser) parseFormalParams() ([]Expr, bool) {
	from := len(p.nodes.exprs.stack)
	simple := true
	for p.tok.Type != RParen {
		if p.tok.Type == Ellipsis {
			rp := p.tok.Pos
			p.next()
			p.nodes.exprs.push(&RestElement{pos{rp}, p.parseBindingTarget(false)})
			simple = false
			if p.tok.Type == Assign {
				p.errorAt(p.tok.Pos, "Rest parameter may not have a default initializer")
			}
			if p.tok.Type != RParen {
				p.errorAt(p.tok.Pos, "Rest parameter must be last formal parameter")
			}
			break
		}
		el := p.parseBindingElement(false)
		if _, ok := el.(*Identifier); !ok {
			simple = false
		}
		p.nodes.exprs.push(el)
		if p.tok.Type != RParen {
			p.expect(Comma)
		}
	}
	p.expect(RParen)
	return p.nodes.exprs.take(from), simple
}

// parseArrowBody parses the body of an arrow function whose params have been
// parsed (and converted) already.
func (p *Parser) parseArrowBody(start int, params []Expr, isAsync bool) Expr {
	if at := int(p.ctx.lastSuspend); at > start {
		p.errorAt(at, "Yield or await expression not allowed in arrow parameters")
	}
	if at := int(p.ctx.lastAwaitName); isAsync && at > start {
		p.errorAt(at, "'await' is not a valid identifier name in an async function")
	}
	if p.tok.NewlineBefore {
		p.errorAt(p.tok.Pos, "Unexpected token '=>'")
	}
	p.expect(Arrow)
	if p.tok.Type == LBrace {
		if f := p.skipDropped(start); f != nil {
			p.fniAddFunc(&f.InferredName)
			return p.nodes.funcs.add(FuncLit{pos{start}, f})
		}
	}
	f := &Func{pos: pos{start}, Params: params, Kind: FuncArrow, IsAsync: isAsync, Start: start}
	f.SimpleParams = true
	for _, prm := range params {
		if _, ok := prm.(*Identifier); !ok {
			f.SimpleParams = false
		}
	}
	ctx := &fnCtx{
		parent:         p.ctx,
		strict:         p.ctx.strict,
		isAsync:        isAsync,
		isArrow:        true,
		kind:           FuncArrow,
		allowSuperCall: p.ctx.allowSuperCall,
		allowSuperProp: p.ctx.allowSuperProp,
		allowNewTarget: p.ctx.allowNewTarget,
		inClassField:   p.ctx.inClassField,
		allowReturn:    true,
		dropCtx:        p.enterDrop(start),
	}
	own := ""
	if p.fniSpecAt == start {
		own = p.fniSpecName
	}
	p.evalInParams(start, ctx)
	pife, from, mark := p.fniPIFE, p.ctx.dropFrom(start, own), p.dropMark()
	saved := p.ctx
	p.ctx = ctx
	defer func() { p.ctx = saved }()
	concise := p.tok.Type != LBrace
	var outer fniState
	if !pife {
		outer = p.fniBody(own, concise)
	}
	p.fniPIFE = false
	defer func() {
		if !pife {
			p.fniBodyEnd(outer, concise)
		}
		p.fniAddFunc(&f.InferredName)
	}()
	for _, prm := range params {
		WalkPatternNames(prm, func(id *Identifier) {
			if id.Name == "await" && isAsync {
				p.errorAt(id.Pos(), "'await' is not a valid identifier name in an async function")
			}
			p.checkBindingName(id.Name, id.Pos(), false)
		})
	}
	if p.tok.Type == LBrace {
		p.next()
		wasStrict := ctx.strict
		f.Body = p.parseDirectivesAndBody(RBrace, func(off int) {
			if !f.SimpleParams {
				p.errorAt(off, "Illegal 'use strict' directive in function with non-simple parameter list")
			}
		})
		if ctx.strict && !wasStrict {
			for _, prm := range params {
				WalkPatternNames(prm, func(id *Identifier) { p.checkStrictBinding(id.Name, id.Pos()) })
			}
		}
		f.End = p.tok.End
		f.Strict = ctx.strict
		p.checkParamDuplicates(f, true)
		if !pife {
			p.drop(f, ctx, from, &mark)
		}
		p.expect(RBrace)
	} else {
		f.ExprBody = p.parseAssign(p.noInArrow)
		f.End = p.prevEnd
		f.Strict = ctx.strict
		p.checkParamDuplicates(f, true)
	}
	return p.nodes.funcs.add(FuncLit{pos{start}, f})
}

// ---------------------------------------------------------------------------
// Classes

func (p *Parser) parseClassDecl() Stmt {
	t := p.tok
	c := p.parseClass(true)
	return &ClassDecl{pos{t.Pos}, c}
}

func (p *Parser) parseClass(isDecl bool) *ClassDef {
	t := p.expect(Class)
	c := &ClassDef{pos: pos{t.Pos}, Start: t.Pos}
	savedStrict := p.ctx.strict
	p.ctx.strict = true
	defer func() { p.ctx.strict = savedStrict }()
	savedClass := p.fniClassName
	p.fniClassName = ""
	defer func() { p.fniClassName = savedClass }()
	if p.tok.Type != LBrace && p.tok.Type != Extends {
		c.Name = p.parseBindingIdent(true)
		p.fniClassName = c.Name.Name
	} else if isDecl && !p.allowAnonClassDecl {
		p.unexpected()
	}
	p.allowAnonClassDecl = false
	if p.eat(Extends) {
		c.Super = p.parseLHSExpression()
		if fl, ok := c.Super.(*FuncLit); ok && fl.F.Kind == FuncArrow && c.Super.paren() < 0 {
			at := fl.Pos()
			if i := strings.Index(p.lex.src[at:], "=>"); i >= 0 {
				at += i
			}
			p.errorAt(at, "Unexpected token '=>'")
		}
	}
	p.expect(LBrace)
	privNames := map[string]string{}
	for p.tok.Type != RBrace {
		if p.eat(Semicolon) {
			continue
		}
		m := p.parseClassMember(c.Super != nil)
		if m.Private {
			kind := "field"
			switch m.Kind {
			case ClassGetter:
				kind = "get"
			case ClassSetter:
				kind = "set"
			case ClassMethod:
				kind = "method"
			}
			if m.Static {
				kind = "static " + kind
			}
			if prev, ok := privNames[m.Key]; ok {
				okPair := (prev == "get" && kind == "set") || (prev == "set" && kind == "get") ||
					(prev == "static get" && kind == "static set") || (prev == "static set" && kind == "static get")
				if !okPair {
					p.errorAt(p.prev.Pos, "Identifier '#"+m.Key+"' has already been declared") // V8: the element's end
				}
				privNames[m.Key] = "done"
			} else {
				privNames[m.Key] = kind
			}
		}
		if m.Kind == ClassConstructor {
			if c.Constructor != nil {
				p.errorAt(m.Pos(), "A class may only have one constructor")
			}
			c.Constructor = m.Func
		}
		c.Members = append(c.Members, m)
	}
	c.End = p.tok.End
	p.next()
	return c
}

func (p *Parser) parseClassMember(derived bool) *ClassMember {
	start := p.tok.Pos
	m := &ClassMember{pos: pos{start}}
	// static
	if p.isIdentName("static") {
		pk := p.peek()
		if pk.Type != LParen && pk.Type != Assign && pk.Type != Semicolon && pk.Type != RBrace && !(pk.NewlineBefore && pk.Type != LBrace && pk.Type != LBracket && pk.Type != Star && pk.Type != PrivateName && pk.Type != Ident && pk.Type != String && pk.Type != Number && !pk.Type.IsKeyword()) {
			p.next()
			m.Static = true
			start = p.tok.Pos // the method's source text excludes "static"
			if p.tok.Type == LBrace {
				// static block
				m.Kind = ClassStaticBlock
				m.Func = p.parseStaticBlock()
				return m
			}
		}
	}
	isAsync, isGen := false, false
	kind := ClassMethod
	if p.isIdentName("async") {
		pk := p.peek()
		if pk.Type != LParen && pk.Type != Assign && pk.Type != Semicolon && pk.Type != RBrace && !pk.NewlineBefore {
			p.next()
			isAsync = true
		}
	}
	if p.tok.Type == Star {
		p.next()
		isGen = true
	}
	if !isAsync && !isGen && (p.isIdentName("get") || p.isIdentName("set")) {
		pk := p.peek()
		if pk.Type != LParen && pk.Type != Assign && pk.Type != Semicolon && pk.Type != RBrace && pk.Type != Star {
			if p.tok.Value == "get" {
				kind = ClassGetter
			} else {
				kind = ClassSetter
			}
			p.next()
		}
	}
	isAccessorKw := false
	if !isAsync && !isGen && kind == ClassMethod && p.isIdentName("accessor") {
		pk := p.peek()
		if pk.Type != LParen && pk.Type != Assign && pk.Type != Semicolon && pk.Type != RBrace && !pk.NewlineBefore {
			p.next()
			isAccessorKw = true
		}
	}
	// key
	keyPos := p.tok.Pos
	if p.tok.Type == PrivateName {
		m.Private = true
		m.Key = p.tok.Value
		p.next()
	} else {
		m.Key, m.KeyExpr, m.Computed = p.parsePropertyKey()
	}
	if p.tok.Type == LParen {
		fkind := FuncMethod
		switch kind {
		case ClassGetter:
			fkind = FuncGetter
		case ClassSetter:
			fkind = FuncSetter
		}
		isCtor := !m.Static && !m.Computed && !m.Private && m.Key == "constructor"
		if m.Private && m.Key == "constructor" {
			p.errorAt(keyPos, "Class constructor may not be a private method")
		}
		if isCtor {
			switch {
			case isGen:
				p.errorAt(keyPos, "Class constructor may not be a generator")
			case isAsync:
				p.errorAt(keyPos, "Class constructor may not be an async method")
			case kind != ClassMethod:
				p.errorAt(keyPos, "Class constructor may not be an accessor")
			}
			fkind = FuncClassConstructor
			if derived {
				fkind = FuncDerivedConstructor
			}
			kind = ClassConstructor
		}
		if m.Static && !m.Computed && !m.Private && m.Key == "prototype" {
			p.errorAt(keyPos, "Classes may not have a static property named 'prototype'")
		}
		m.Kind = kind
		if isCtor && p.fniClassName != "" {
			p.fniClass = p.fniClassName
		} else if !m.Computed && !m.Private {
			p.fniSpecAt, p.fniSpecName = start, m.Key
		}
		m.Func = p.parseFunctionRest(start, nil, fkind, isAsync, isGen, false)
		return m
	}
	if isAsync || isGen || kind != ClassMethod {
		p.unexpected()
	}
	// field
	if !m.Computed && m.Key == "constructor" {
		p.errorAt(keyPos, "Classes may not have a field named 'constructor'")
	}
	if !m.Computed && !m.Private && m.Static && m.Key == "prototype" {
		p.errorAt(keyPos, "Classes may not have a static property named 'prototype'")
	}
	m.Kind = ClassField
	if isAccessorKw {
		m.Kind = ClassAccessor
	}
	if p.eat(Assign) {
		ctx := &fnCtx{
			parent:         p.ctx,
			strict:         true,
			kind:           FuncClassFieldInit,
			allowSuperProp: true,
			allowNewTarget: true,
			inClassField:   true,
			dropCtx:        p.enterDrop(-1),
		}
		saved := p.ctx
		p.ctx = ctx
		top := p.fniEnter()
		if !m.Computed {
			key := m.Key
			if m.Private {
				key = "#" + key
			}
			p.fniPush(key, fniLiteral)
		}
		m.Value = p.parseAssign(false)
		p.fniInfer()
		p.fniExit(top)
		p.ctx = saved
	}
	p.semicolon()
	return m
}

func (p *Parser) parseStaticBlock() *Func {
	start := p.tok.Pos
	f := &Func{pos: pos{start}, Kind: FuncStaticBlock, Start: start, Strict: true, SimpleParams: true}
	ctx := &fnCtx{
		parent:         p.ctx,
		strict:         true,
		kind:           FuncStaticBlock,
		allowSuperProp: true,
		allowNewTarget: true,
		inClassField:   true,
		dropCtx:        p.enterDrop(-1),
	}
	saved := p.ctx
	p.ctx = ctx
	p.expect(LBrace)
	for p.tok.Type != RBrace {
		if p.tok.Type == EOF {
			p.unexpected()
		}
		f.Body = append(f.Body, p.parseStatementListItem())
	}
	f.End = p.tok.End
	p.next()
	p.ctx = saved
	return f
}

// parsePropertyKey parses a property name: identifier name, string, number,
// bigint or [computed].
func (p *Parser) parsePropertyKey() (string, Expr, bool) {
	t := p.tok
	switch t.Type {
	case String:
		if p.ctx.strict && t.OctalEscape {
			p.errorAt(t.Rare.At, t.Rare.Msg)
		}
		p.next()
		return t.Value, nil, false
	case Number:
		if p.ctx.strict && t.OctalEscape {
			p.errorAt(t.Rare.At, t.Rare.Msg)
		}
		p.next()
		return NumberToString(t.Num), nil, false
	case BigInt:
		p.next()
		return t.Value, nil, false
	case LBracket:
		p.next()
		x := p.parseAssign(false)
		p.expect(RBracket)
		return "", x, true
	case PrivateName:
		p.unexpected()
	}
	if t.Type == Ident || t.Type.IsKeyword() {
		p.next()
		return p.tokIdentName(t), nil, false
	}
	p.unexpected()
	return "", nil, false
}

// ---------------------------------------------------------------------------
// Expressions

func (p *Parser) parseExpression(noIn bool) Expr {
	start := p.tok.Pos
	x := p.parseAssign(noIn)
	if p.tok.Type == Comma {
		from := len(p.nodes.exprs.stack)
		p.nodes.exprs.push(x)
		for p.eat(Comma) {
			p.nodes.exprs.push(p.parseAssign(noIn))
		}
		list := p.nodes.exprs.take(from)
		return p.nodes.seqs.add(SeqExpr{pos{start}, list})
	}
	return x
}

func isAssignOp(t Tok) bool {
	switch t {
	case Assign, AddAssign, SubAssign, MulAssign, DivAssign, ModAssign, PowAssign,
		ShlAssign, SarAssign, ShrAssign, AndAssign, OrAssign, XorAssign,
		LAndAssign, LOrAssign, NullishAssign:
		return true
	}
	return false
}

func (p *Parser) parseAssign(noIn bool) Expr {
	p.enter()
	names := p.fniEnter()
	x := p.parseAssignExpr(noIn)
	p.fniExit(names)
	p.leave()
	return x
}

func (p *Parser) parseAssignExpr(noIn bool) Expr {
	start := p.tok.Pos
	// yield
	if p.tok.Type == Yield && p.ctx.isGenerator {
		if p.ctx.inParams {
			p.errorAt(start, "Yield expression not allowed in formal parameter")
		}
		p.ctx.lastSuspend = uint32(start)
		return p.parseYield(noIn)
	}
	// arrow function shortcuts: ident => / async ident =>
	if p.tok.Type == Ident || p.isIdentTok(&p.tok) {
		if p.arrowNext() && p.isIdentTok(&p.tok) {
			id := p.parseBindingIdent(false)
			saved := p.noInArrow
			p.noInArrow = noIn
			p.fniPIFE = p.likelyCalled == start
			r := p.parseArrowBody(start, []Expr{id}, false)
			p.noInArrow = saved
			return r
		}
		if p.isIdentName("async") {
			pk := p.peek()
			if !pk.NewlineBefore && (pk.Type == Ident || pk.Type == Yield || pk.Type == Await) && p.peek2().Type == Arrow {
				p.next()
				saved := p.ctx
				tmp := *p.ctx
				tmp.isAsync = true
				p.ctx = &tmp
				id := p.parseBindingIdent(false)
				p.ctx = saved
				savedNoIn := p.noInArrow
				p.noInArrow = noIn
				p.fniPIFE = p.likelyCalled == start
				r := p.parseArrowBody(start, []Expr{id}, true)
				p.noInArrow = savedNoIn
				return r
			}
		}
	}
	savedNoIn := p.noInArrow
	p.noInArrow = noIn
	left := p.parseConditional(noIn)
	p.noInArrow = savedNoIn
	if fl, ok := left.(*FuncLit); ok && fl.F.Kind == FuncArrow && left.paren() < 0 {
		// arrow function: nothing may follow except , ) ] } ; etc.
		return left
	}
	if isAssignOp(p.tok.Type) {
		op := p.tok.Type
		opPos := p.tok.Pos
		var target Expr
		if op == Assign {
			target = p.toAssignTarget(left, false)
		} else {
			target = p.checkSimpleTarget(left, "Invalid left-hand side in assignment", op == LAndAssign || op == LOrAssign || op == NullishAssign)
		}
		p.next()
		if id, ok := target.(*Identifier); ok && (op == Assign || op == LAndAssign || op == LOrAssign || op == NullishAssign) {
			p.fniSpecAt, p.fniSpecName = p.tok.Pos, id.Name
		}
		value := p.parseAssign(noIn)
		if op == Assign {
			p.fniInferUnlessCall(value)
		} else {
			p.fniRemoveLast()
		}
		return p.nodes.assigns.add(AssignExpr{pos: pos{start}, Op: op, Target: target, Value: value, At: opPos})
	}
	return left
}

func (p *Parser) checkSimpleTarget(e Expr, msg string, logical bool) Expr {
	switch n := e.(type) {
	case *Identifier:
		if p.ctx.strict && (n.Name == "eval" || n.Name == "arguments") {
			p.errorAt(n.Pos(), "Unexpected eval or arguments in strict mode")
		}
		return e
	case *MemberExpr:
		return e
	case *CallExpr:
		if !p.ctx.strict && !logical && e.paren() < 0 {
			// Annex B: f() = 1 is a runtime ReferenceError in sloppy mode
			return e
		}
	}
	p.errorAt(p.exprStart(e), msg)
	return nil
}

func (p *Parser) parseYield(noIn bool) Expr {
	t := p.tok
	p.next()
	y := &YieldExpr{pos: pos{t.Pos}}
	if p.tok.NewlineBefore {
		return y
	}
	if p.eat(Star) {
		y.Delegate = true
		y.X = p.parseAssign(noIn)
		return y
	}
	switch p.tok.Type {
	case RParen, RBracket, RBrace, Comma, Semicolon, Colon, EOF, In:
		return y
	case Question:
		return y
	}
	if p.tok.Type == Ident && p.tok.Value == "of" {
		// `yield of` hmm: in for (x of yield) ... treat 'of' as identifier start
	}
	y.X = p.parseAssign(noIn)
	return y
}

func (p *Parser) parseConditional(noIn bool) Expr {
	start := p.tok.Pos
	test := p.parseBinary(0, noIn)
	if p.tok.Type != Question || p.isBareArrow(test) {
		return test
	}
	p.next()
	cons := p.parseAssign(false)
	p.expect(Colon)
	alt := p.parseAssign(noIn)
	return p.nodes.conds.add(CondExpr{pos{start}, test, cons, alt})
}

func binaryPrec(t Tok, noIn bool) int {
	switch t {
	case Nullish:
		return 1
	case Or:
		return 2
	case And:
		return 3
	case BitOr:
		return 4
	case BitXor:
		return 5
	case BitAnd:
		return 6
	case Eq, Ne, StrictEq, StrictNe:
		return 7
	case Lt, Gt, Le, Ge, Instanceof:
		return 8
	case In:
		if noIn {
			return 0
		}
		return 8
	case Shl, Sar, Shr:
		return 9
	case Plus, Minus:
		return 10
	case Star, Slash, Percent:
		return 11
	case StarStar:
		return 12
	}
	return 0
}

func (p *Parser) parseBinary(minPrec int, noIn bool) Expr {
	start := p.tok.Pos
	parent := p.binParent
	p.binParent = 0
	var left Expr
	if p.tok.Type == PrivateName {
		// #x in obj
		t := p.tok
		p.next()
		if p.tok.Type != In {
			p.unexpectedTok(t)
		}
		left = &PrivateIdent{pos{t.Pos}, t.Value}
	} else {
		left = p.parseUnary()
		if minPrec != 0 {
			p.rejectBareArrow(left)
		}
	}
	for {
		op := p.tok.Type
		prec := binaryPrec(op, noIn)
		if prec == 0 || prec <= minPrec && !(op == StarStar && prec == minPrec && false) || p.isBareArrow(left) {
			break
		}
		if op == StarStar {
			// right associative; unary operand on the left is an error
			if u, ok := left.(*UnaryExpr); ok && left.paren() < 0 {
				p.errorAt(u.Pos(), "Unary operator used immediately before exponentiation expression. Parenthesis must be used to disambiguate operator precedence")
			}
			if aw, ok := left.(*AwaitExpr); ok && left.paren() < 0 {
				p.errorAt(aw.Pos(), "Unary operator used immediately before exponentiation expression. Parenthesis must be used to disambiguate operator precedence")
			}
			p.next()
			p.binParent = op
			right := p.parseBinary(prec-1, noIn)
			left = p.nodes.binaries.add(BinaryExpr{pos{start}, op, left, right})
			continue
		}
		// ?? cannot be mixed with || or && without parentheses: V8 stops at
		// the second of the two operators
		if op == Nullish || op == Or || op == And {
			other := parent
			if b, ok := left.(*BinaryExpr); ok && left.paren() < 0 && (b.Op == Nullish || b.Op == Or || b.Op == And) {
				other = b.Op
			}
			if (op == Nullish) != (other == Nullish) && (other == Nullish || other == Or || other == And) {
				p.unexpected()
			}
		}
		if id, ok := left.(*PrivateIdent); ok && op != In {
			p.errorAt(id.Pos(), "Unexpected identifier '#"+id.Name+"'")
		}
		p.next()
		p.binParent = op
		right := p.parseBinary(prec, noIn)
		left = p.nodes.binaries.add(BinaryExpr{pos{start}, op, left, right})
	}
	if id, ok := left.(*PrivateIdent); ok {
		p.errorAt(id.Pos(), "Unexpected identifier '#"+id.Name+"'")
	}
	return left
}

func (p *Parser) parseUnary() Expr {
	p.enter()
	var x Expr
	switch p.tok.Type {
	case Not, BitNot, Plus, Minus, Typeof, Void, Delete, Inc, Dec, Await:
		x = p.parsePrefix()
	}
	if x == nil {
		x = p.parsePostfix()
	}
	p.leave()
	return x
}

// A bare arrow is an AssignmentExpression, never an operand in a
// UnaryExpression, binary expression or new expression.
func (p *Parser) rejectBareArrow(x Expr) {
	if p.isBareArrow(x) {
		p.errorAt(x.Pos(), "Unexpected token '=>'")
	}
}

func (p *Parser) parseUnaryOperand() Expr {
	x := p.parseUnary()
	p.rejectBareArrow(x)
	return x
}

// parsePrefix parses a prefix operator and its operand, or returns nil: await
// may be a name.
func (p *Parser) parsePrefix() Expr {
	t := p.tok
	switch t.Type {
	case Not, BitNot, Plus, Minus, Typeof, Void, Delete:
		p.next()
		if t.Type == Not && p.tok.Type == Function {
			p.likelyCalled = p.tok.Pos // !function () {}()
		}
		x := p.parseUnaryOperand()
		if t.Type == Delete {
			if _, ok := x.(*Identifier); ok && p.ctx.strict {
				p.errorAt(p.prev.Pos, "Delete of an unqualified identifier in strict mode.") // V8: the operand's last token
			}
			if m, ok := x.(*MemberExpr); ok && m.Private {
				p.errorAt(t.Pos, "Private fields can not be deleted")
			}
			if oc, ok := x.(*OptionalChain); ok {
				if m, ok := oc.X.(*MemberExpr); ok && m.Private {
					p.errorAt(t.Pos, "Private fields can not be deleted")
				}
			}
		}
		return p.nodes.unaries.add(UnaryExpr{pos{t.Pos}, t.Type, x})
	case Inc, Dec:
		p.next()
		x := p.parseUnary()
		x = p.checkSimpleTarget(x, "Invalid left-hand side expression in prefix operation", false)
		return &UpdateExpr{pos{t.Pos}, t.Type, true, x}
	case Await:
		if p.ctx.isAsync || (p.module && p.ctx.parent == nil) {
			if t.Escaped {
				p.errorAt(t.Pos, "Keyword must not contain escaped characters")
			}
			if p.ctx.inParams {
				p.errorAt(t.Pos, "Illegal await-expression in formal parameters of async function")
			}
			if p.module && p.ctx.parent == nil {
				p.tla = true
			}
			p.next()
			p.ctx.lastSuspend = uint32(t.Pos)
			x := p.parseUnaryOperand()
			return &AwaitExpr{pos{t.Pos}, x}
		}
		if p.module || (p.ctx.inClassField && p.ctx.kind == FuncStaticBlock) {
			p.errorAt(t.Pos, "Unexpected reserved word")
		}
	}
	return nil
}

func (p *Parser) parsePostfix() Expr {
	x := p.parseLHSExpressionAllowCall()
	if (p.tok.Type == Inc || p.tok.Type == Dec) && !p.tok.NewlineBefore && !p.isBareArrow(x) {
		op := p.tok
		x = p.checkSimpleTarget(x, "Invalid left-hand side expression in postfix operation", false)
		p.next()
		return &UpdateExpr{pos{x.Pos()}, op.Type, false, x}
	}
	return x
}

// parseLHSExpression parses a LeftHandSideExpression without allowing a
// trailing call (used after `extends`). Calls are allowed inside.
func (p *Parser) parseLHSExpression() Expr {
	return p.parseLHSExpressionAllowCall()
}

func (p *Parser) parseLHSExpressionAllowCall() Expr {
	start := p.tok.Pos
	p.checkEscapedKeyword()
	var x Expr
	switch p.tok.Type {
	case New:
		x = p.parseNew()
	case Super:
		x = p.parseSuper()
	case Import:
		x = p.parseImportExpr()
	default:
		x = p.parsePrimary()
	}
	return p.parseCallTail(start, x, true)
}

func (p *Parser) parseSuper() Expr {
	t := p.tok
	p.next()
	switch p.tok.Type {
	case LParen:
		if !p.ctx.allowSuperCall {
			p.errorAt(t.Pos, "'super' keyword unexpected here")
		}
		args := p.parseArguments()
		return p.nodes.calls.add(CallExpr{pos: pos{t.Pos}, Callee: &SuperExpr{pos{t.Pos}}, Args: args, At: t.Pos})
	case Dot, LBracket:
		if !p.ctx.allowSuperProp {
			p.errorAt(t.Pos, "'super' keyword unexpected here")
		}
		if p.tok.Type == Dot {
			p.next()
			if p.tok.Type == PrivateName {
				p.errorAt(p.tok.Pos, "Unexpected private field")
			}
			at := p.tok.Pos
			name, _ := p.parseIdentName()
			return p.nodes.members.add(MemberExpr{pos: pos{t.Pos}, Obj: &SuperExpr{pos{t.Pos}}, Name: name, At: at})
		}
		at := p.tok.Pos
		p.next()
		prop := p.parseExpression(false)
		p.expect(RBracket)
		return p.nodes.members.add(MemberExpr{pos: pos{t.Pos}, Obj: &SuperExpr{pos{t.Pos}}, Prop: prop, Computed: true, At: at})
	}
	p.errorAt(t.Pos, "'super' keyword unexpected here")
	return nil
}

func (p *Parser) parseImportExpr() Expr {
	t := p.tok
	p.next()
	if p.tok.Type == Dot {
		p.next()
		if !p.isIdentName("meta") {
			p.unexpected()
		}
		if !p.module {
			p.errorAt(p.tok.Pos, "Cannot use 'import.meta' outside a module")
		}
		p.next()
		return &ImportMeta{pos{t.Pos}}
	}
	p.expect(LParen)
	ic := &ImportCall{pos: pos{t.Pos}}
	ic.X = p.parseAssign(false)
	if p.eat(Comma) {
		if p.tok.Type != RParen {
			ic.Options = p.parseAssign(false)
			p.eat(Comma)
		}
	}
	p.expect(RParen)
	return ic
}

func (p *Parser) parseNew() Expr {
	t := p.tok
	p.next()
	if p.tok.Type == Dot {
		p.next()
		if !p.isIdentName("target") {
			p.unexpected()
		}
		if !p.ctx.allowNewTarget && !p.newTargetAllowed() {
			p.errorAt(p.tok.Pos, "new.target expression is not allowed here")
		}
		p.next()
		return &NewTargetExpr{pos{t.Pos}}
	}
	var callee Expr
	cstart := p.tok.Pos
	switch p.tok.Type {
	case New:
		callee = p.parseNew()
	case Super:
		// new super(...) is not valid: SuperCall cannot be a new target
		if pk := p.peek(); pk.Type == LParen {
			p.errorAt(p.tok.Pos, "'super' keyword unexpected here")
		}
		callee = p.parseSuper()
	case Import:
		if pk := p.peek(); pk.Type == LParen {
			p.errorAt(p.tok.Pos, "Cannot use new with import")
		}
		callee = p.parseImportExpr()
	default:
		callee = p.parsePrimary()
	}
	p.rejectBareArrow(callee)
	callee = p.parseCallTail(cstart, callee, false)
	if _, ok := callee.(*OptionalChain); ok {
		p.errorAt(t.Pos, "Invalid optional chain from new expression")
	}

	var args []Expr
	if p.tok.Type == LParen {
		args = p.parseArguments()
	}
	return p.nodes.news.add(NewExpr{pos{t.Pos}, callee, args})
}

func (p *Parser) newTargetAllowed() bool {
	for c := p.ctx; c != nil; c = c.parent {
		if !c.isArrow {
			return c.parent != nil || c.allowNewTarget
		}
	}
	return false
}

func (p *Parser) parseArguments() []Expr {
	p.expect(LParen)
	from := len(p.nodes.exprs.stack)
	for p.tok.Type != RParen {
		if p.tok.Type == Ellipsis {
			sp := p.tok.Pos
			p.next()
			p.nodes.exprs.push(&SpreadElement{pos{sp}, p.parseAssign(false)})
		} else {
			p.nodes.exprs.push(p.parseAssign(false))
		}
		if p.tok.Type != RParen {
			if p.tok.Type != Comma {
				p.errorAt(p.prev.Pos, "missing ) after argument list")
			}
			p.next()
		}
	}
	p.next()
	return p.nodes.exprs.take(from)
}

// parseCallTail parses member accesses, calls, tagged templates and optional
// chains following x.
func (p *Parser) parseCallTail(start int, x Expr, allowCall bool) Expr {
	if p.isBareArrow(x) {
		return x // () => {}() is a syntax error: nothing applies to an arrow
	}
	inChain := false
	for {
		switch p.tok.Type {
		case Dot:
			p.next()
			at := p.tok.Pos
			if p.tok.Type == PrivateName {
				x = p.nodes.members.add(MemberExpr{pos: pos{start}, Obj: x, Name: p.tok.Value, Private: true, At: at})
				p.next()
				continue
			}
			name, _ := p.parseIdentName()
			p.fniPush(name, fniLiteral)
			x = p.nodes.members.add(MemberExpr{pos: pos{start}, Obj: x, Name: name, At: at})
		case QDot:
			if !allowCall {
				p.errorAt(p.tok.Pos, "Invalid optional chain from new expression")
			}
			inChain = true
			p.next()
			at := p.tok.Pos
			switch p.tok.Type {
			case LParen:
				args := p.parseArguments()
				x = p.nodes.calls.add(CallExpr{pos: pos{start}, Callee: x, Args: args, Optional: true, At: at})
			case LBracket:
				p.next()
				prop := p.parseExpression(false)
				p.expect(RBracket)
				x = p.nodes.members.add(MemberExpr{pos: pos{start}, Obj: x, Prop: prop, Computed: true, Optional: true, At: at})
			case PrivateName:
				x = p.nodes.members.add(MemberExpr{pos: pos{start}, Obj: x, Name: p.tok.Value, Private: true, Optional: true, At: at})
				p.next()
			case Template:
				p.errorAt(p.tok.Pos, "Invalid tagged template on optional chain")
			default:
				name, _ := p.parseIdentName()
				x = p.nodes.members.add(MemberExpr{pos: pos{start}, Obj: x, Name: name, Optional: true, At: at})
			}
		case LBracket:
			at := p.tok.Pos
			p.next()
			prop := p.parseExpression(false)
			p.expect(RBracket)
			p.fniKey(prop)
			x = p.nodes.members.add(MemberExpr{pos: pos{start}, Obj: x, Prop: prop, Computed: true, At: at})
		case LParen:
			if !allowCall {
				goto done
			}
			at := p.tok.Pos
			if p.prev.Type == Ident || p.prev.Type == Super || p.prev.Type == Await || p.prev.Type == Yield {
				at = p.prev.Pos
			}
			args := p.parseArguments()
			p.fniRemoveLast()
			if id, ok := x.(*Identifier); ok && id.Name == "eval" {
				p.sawEval()
			}
			x = p.nodes.calls.add(CallExpr{pos: pos{start}, Callee: x, Args: args, At: at})
		case Template:
			if inChain {
				p.errorAt(p.tok.Pos, "Invalid tagged template on optional chain")
			}
			tpl := p.parseTemplate(true)
			x = &TaggedTemplate{pos{start}, x, tpl}
		default:
			goto done
		}
	}
done:
	if inChain {
		return &OptionalChain{pos{start}, x}
	}
	return x
}

func (p *Parser) parseTemplate(tagged bool) *TemplateLit {
	t := p.tok
	tl := &TemplateLit{pos: pos{t.Pos}}
	for {
		tok := p.tok
		if tok.Type != Template {
			p.unexpected()
		}
		if !tok.CookedOK && !tagged {
			p.errorAt(tok.Rare.At, tok.Rare.Msg)
		}
		tl.Quasis = append(tl.Quasis, TemplateElement{Cooked: tok.Value, CookedOK: tok.CookedOK, Raw: tok.Rare.Raw})
		if tok.TplTail {
			p.next()
			return tl
		}
		p.next()
		tl.Exprs = append(tl.Exprs, p.parseExpression(false))
		if p.tok.Type != RBrace {
			p.errorAt(p.tok.Pos, "Missing } in template expression")
		}
		// continue the template after '}'
		p.nahead = 0
		p.tok = p.lex.ContinueTemplate(p.tok.Pos)
	}
}

func (p *Parser) parsePrimary() Expr {
	p.checkEscapedKeyword()
	t := p.tok
	switch t.Type {
	case This:
		p.next()
		return p.nodes.this.add(ThisExpr{pos{t.Pos}})
	case Null:
		p.next()
		return &NullLit{pos{t.Pos}}
	case True:
		p.next()
		return p.nodes.bools.add(BoolLit{pos{t.Pos}, true})
	case False:
		p.next()
		return p.nodes.bools.add(BoolLit{pos{t.Pos}, false})
	case Number:
		if t.OctalEscape && p.ctx.strict {
			p.errorAt(t.Rare.At, t.Rare.Msg)
		}
		p.next()
		return p.nodes.numbers.add(NumberLit{pos{t.Pos}, t.Num})
	case BigInt:
		p.next()
		return &BigIntLit{pos{t.Pos}, t.Value}
	case String:
		if t.OctalEscape && p.ctx.strict {
			p.errorAt(t.Rare.At, t.Rare.Msg)
		}
		p.next()
		return p.nodes.strings.add(StringLit{pos{t.Pos}, t.Value})
	case Template:
		return p.parseTemplate(false)
	case Slash, DivAssign:
		p.nahead = 0
		rt := p.lex.RescanRegExp(t.Pos)
		p.tok = rt
		p.next()
		return &RegExpLit{pos{t.Pos}, rt.Value, rt.Rare.Raw}
	case LParen:
		return p.parseParenOrArrow()
	case LBracket:
		return p.parseArrayLiteral()
	case LBrace:
		return p.parseObjectLiteral()
	case Function:
		return p.parseFunctionExpr(false, t.Pos)
	case Class:
		c := p.parseClass(false)
		if c.Name == nil {
			p.fniAddFunc(&c.InferredName)
		}
		return &ClassLit{pos{t.Pos}, c}
	case Ident:
		if t.Value == "async" && !t.Escaped {
			pk := p.peek()
			if pk.Type == Function && !pk.NewlineBefore {
				p.next()
				return p.parseFunctionExpr(true, t.Pos)
			}
			if pk.Type == LParen && !pk.NewlineBefore {
				return p.parseAsyncCallOrArrow()
			}
		}
		if t.Value == "let" && p.ctx.strict {
			p.errorAt(t.Pos, "Unexpected strict mode reserved word")
		}
	}
	if p.isIdentTok(&t) {
		if t.Type == Await {
			p.ctx.lastAwaitName = uint32(t.Pos)
		}
		name := p.tokIdentName(t)
		if t.Escaped && t.Type == Ident {
			if keyword(name) != Ident {
				p.errorAt(t.Pos, "Keyword must not contain escaped characters")
			}
			if p.ctx.strict && strictReserved(name) {
				p.errorAt(t.Pos, "Keyword must not contain escaped characters")
			}
		}
		if name == "arguments" && p.inClassFieldNoFunc() {
			p.errorAt(t.Pos, "'arguments' is not allowed in class field initializer or static initialization block")
		}
		p.next()
		p.fniPush(name, fniVar)
		return p.nodes.idents.add(Identifier{pos{t.Pos}, name})
	}
	if t.Type == Ident && p.ctx.strict && strictReserved(t.Value) {
		p.errorAt(t.Pos, "Unexpected strict mode reserved word")
	}
	p.unexpected()
	return nil
}

func (p *Parser) inClassFieldNoFunc() bool {
	for c := p.ctx; c != nil; c = c.parent {
		if c.kind == FuncClassFieldInit || c.kind == FuncStaticBlock {
			return true
		}
		if !c.isArrow {
			return c.inClassField && c.parent == nil
		}
	}
	return false
}

// isBareArrow reports an arrow function outside parentheses: an
// AssignmentExpression, which no operator, call or member access follows.
func (p *Parser) isBareArrow(x Expr) bool {
	fl, ok := x.(*FuncLit)
	return ok && fl.F.Kind == FuncArrow && x.paren() < 0
}

// parseParenOrArrow parses a parenthesized expression or arrow parameters.
func (p *Parser) parseParenOrArrow() Expr {
	start := p.tok.Pos
	eager := p.likelyCalled == start
	p.next()
	p.likelyCalled = p.tok.Pos
	from := len(p.nodes.exprs.stack)
	trailingComma := false
	var restPos = -1
	for p.tok.Type != RParen {
		if p.tok.Type == Ellipsis {
			rp := p.tok.Pos
			restPos = rp
			p.next()
			target := p.parseBindingTarget(false)
			p.nodes.exprs.push(&RestElement{pos{rp}, target})
			if p.tok.Type == Assign {
				p.errorAt(p.tok.Pos, "Rest parameter may not have a default initializer")
			}
			if p.tok.Type != RParen {
				p.errorAt(target.Pos(), "Rest parameter must be last formal parameter")
			}
			break
		}
		p.nodes.exprs.push(p.parseAssign(false))
		if p.tok.Type != RParen {
			p.expect(Comma)
			if p.tok.Type == RParen {
				trailingComma = true
			}
		}
	}
	rparen := p.tok
	p.next()
	if p.tok.Type != Arrow && len(p.nodes.exprs.stack) == from+1 && restPos < 0 && !trailingComma {
		x := p.nodes.exprs.stack[from]
		p.nodes.exprs.stack = p.nodes.exprs.stack[:from]
		x.setParen(start)
		return x
	}
	items := p.nodes.exprs.take(from)
	if p.tok.Type == Arrow {
		for i, it := range items {
			if _, ok := it.(*RestElement); ok {
				continue
			}
			items[i] = p.toAssignElement(it, true)
		}
		p.fniPIFE = eager
		return p.parseArrowBody(start, items, false)
	}
	if restPos >= 0 {
		p.errorAt(restPos, "Unexpected token '...'")
	}
	if len(items) == 0 || trailingComma {
		p.unexpectedTok(rparen) // V8 wanted an arrow after ()
	}
	x := p.nodes.seqs.add(SeqExpr{pos{items[0].Pos()}, items})
	x.setParen(start)
	return x
}

// exprStart is where e starts, counting its parentheses (V8 reports an
// invalid target there).
func (p *Parser) exprStart(e Expr) int {
	if at := e.paren(); at >= 0 {
		return at
	}
	return e.Pos()
}

func (p *Parser) parseAsyncCallOrArrow() Expr {
	start := p.tok.Pos
	eager := p.likelyCalled == start
	asyncTok := p.tok
	p.next() // async
	p.expect(LParen)
	from := len(p.nodes.exprs.stack)
	for p.tok.Type != RParen {
		if p.tok.Type == Ellipsis {
			sp := p.tok.Pos
			p.next()
			p.nodes.exprs.push(&SpreadElement{pos{sp}, p.parseAssign(false)})
		} else {
			p.nodes.exprs.push(p.parseAssign(false))
		}
		if p.tok.Type != RParen {
			p.expect(Comma)
		}
	}
	trailing := p.prev.Type == Comma
	p.next()
	items := p.nodes.exprs.take(from)
	if p.tok.Type == Arrow && !p.tok.NewlineBefore {
		for i, it := range items {
			if s, ok := it.(*SpreadElement); ok {
				if i != len(items)-1 || trailing {
					p.errorAt(s.Pos(), "Rest parameter must be last formal parameter")
				}
				items[i] = &RestElement{pos{s.Pos()}, p.toAssignTarget(s.X, true)}
				continue
			}
			items[i] = p.toAssignElement(it, true)
		}
		p.fniPIFE = eager
		return p.parseArrowBody(start, items, true)
	}
	return p.nodes.calls.add(CallExpr{pos: pos{start}, Callee: p.nodes.idents.add(Identifier{pos{asyncTok.Pos}, "async"}), Args: items, At: asyncTok.Pos})
}

func (p *Parser) markTrailingSpread(at int) {
	if p.trailingSpread == nil {
		p.trailingSpread = make(map[int]bool)
	}
	p.trailingSpread[at] = true
}

func (p *Parser) parseArrayLiteral() Expr {
	t := p.expect(LBracket)
	from := len(p.nodes.exprs.stack)
	for p.tok.Type != RBracket {
		if p.tok.Type == Comma {
			p.next()
			p.nodes.exprs.push(nil)
			continue
		}
		var el Expr
		if p.tok.Type == Ellipsis {
			sp := p.tok.Pos
			p.next()
			el = &SpreadElement{pos{sp}, p.parseAssign(false)}
		} else {
			el = p.parseAssign(false)
		}
		p.nodes.exprs.push(el)
		if p.tok.Type != RBracket {
			p.expect(Comma)
			if p.tok.Type == RBracket {
				if s, ok := el.(*SpreadElement); ok {
					p.markTrailingSpread(s.Pos())
				}
			}
		}
	}
	p.next()
	return p.nodes.arrays.add(ArrayLit{pos{t.Pos}, p.nodes.exprs.take(from)})
}

func (p *Parser) parseObjectLiteral() Expr {
	t := p.expect(LBrace)
	o := p.nodes.objects.add(ObjectLit{pos: pos{t.Pos}})
	hasProto, from := false, len(p.nodes.propLists.stack)
	for p.tok.Type != RBrace {
		prop := p.parseObjectProperty(o)
		if prop.Kind == PropProto {
			if hasProto {
				// duplicate __proto__ is an error unless this is a pattern
				if o.DupProto == 0 {
					o.DupProto = prop.Pos() + 1
				}
			}
			hasProto = true
		}
		p.nodes.propLists.push(prop)
		if p.tok.Type != RBrace {
			p.expect(Comma)
			if prop.Kind == PropSpread && p.tok.Type == RBrace {
				p.markTrailingSpread(prop.Pos())
			}
		}
	}
	p.next()
	o.Props = p.nodes.propLists.take(from)
	return o
}

func (p *Parser) parseObjectProperty(o *ObjectLit) *Property {
	start := p.tok.Pos
	prop := p.nodes.props.add(Property{pos: pos{start}})
	if p.tok.Type == Ellipsis {
		p.next()
		prop.Kind = PropSpread
		prop.Value = p.parseAssign(false)
		return prop
	}
	isAsync, isGen := false, false
	kind := PropInit
	if p.isIdentName("async") {
		pk := p.peek()
		if pk.Type != LParen && pk.Type != Colon && pk.Type != Comma && pk.Type != RBrace && pk.Type != Assign && !pk.NewlineBefore {
			p.next()
			isAsync = true
		}
	}
	if p.tok.Type == Star {
		p.next()
		isGen = true
	}
	if !isAsync && !isGen && (p.isIdentName("get") || p.isIdentName("set")) {
		pk := p.peek()
		if pk.Type != LParen && pk.Type != Colon && pk.Type != Comma && pk.Type != RBrace && pk.Type != Assign {
			if p.tok.Value == "get" {
				kind = PropGet
			} else {
				kind = PropSet
			}
			p.next()
		}
	}
	keyTok := p.tok
	prop.Key, prop.KeyExpr, prop.Computed = p.parsePropertyKey()
	if p.tok.Type == LParen {
		fkind := FuncMethod
		switch kind {
		case PropGet:
			fkind = FuncGetter
		case PropSet:
			fkind = FuncSetter
		default:
			kind = PropMethod
		}
		prop.Kind = kind
		if !prop.Computed {
			p.fniSpecAt, p.fniSpecName = start, prop.Key
		}
		f := p.parseFunctionRest(start, nil, fkind, isAsync, isGen, false)
		prop.Value = p.nodes.funcs.add(FuncLit{pos{start}, f})
		return prop
	}
	if isAsync || isGen || kind != PropInit {
		p.unexpected()
	}
	if p.eat(Colon) {
		top := p.fniEnter()
		if !prop.Computed {
			p.fniPush(prop.Key, fniLiteral)
			p.fniSpecAt, p.fniSpecName = p.tok.Pos, prop.Key
		}
		prop.Value = p.parseAssign(false)
		p.fniInfer()
		p.fniExit(top)
		if !prop.Computed && prop.Key == "__proto__" {
			prop.Kind = PropProto
		}
		return prop
	}
	// shorthand
	if prop.Computed || !(keyTok.Type == Ident || keyTok.Type == Yield || keyTok.Type == Await) {
		p.unexpected() // V8 wanted a ':' after the key
	}
	if !p.isIdentTok(&keyTok) {
		p.unexpectedTok(keyTok)
	}
	if keyTok.Escaped {
		if keyword(prop.Key) != Ident {
			p.errorAt(keyTok.Pos, "Keyword must not contain escaped characters")
		}
	}
	if prop.Key == "arguments" && p.inClassFieldNoFunc() {
		p.errorAt(keyTok.Pos, "'arguments' is not allowed in class field initializer or static initialization block")
	}
	if keyTok.Type == Await {
		p.ctx.lastAwaitName = uint32(keyTok.Pos)
	}
	prop.Kind = PropShorthand
	prop.Value = p.nodes.idents.add(Identifier{pos{keyTok.Pos}, prop.Key})
	if p.tok.Type == Assign {
		p.next()
		prop.CoverInit = p.parseAssign(false)
		o.CoverInit = true
	}
	return prop
}

// toAssignTarget converts an expression parsed with the cover grammar into
// an assignment or binding pattern.
func (p *Parser) toAssignTarget(e Expr, binding bool) Expr {
	paren := e.paren() >= 0
	switch n := e.(type) {
	case *Identifier:
		if binding {
			p.checkBindingName(n.Name, n.Pos(), false)
		} else if p.ctx.strict && (n.Name == "eval" || n.Name == "arguments") {
			p.errorAt(n.Pos(), "Unexpected eval or arguments in strict mode")
		}
		if binding && paren {
			p.errorAt(n.Pos(), "Invalid destructuring assignment target")
		}
		return n
	case *MemberExpr:
		if binding {
			p.errorAt(n.Pos(), "Invalid destructuring assignment target")
		}
		return n
	case *CallExpr:
		if !binding && !p.ctx.strict && !paren {
			return n
		}
	case *ArrayLit:
		if paren {
			break
		}
		ap := &ArrayPattern{pos: n.pos}
		p.patternDepth++
		defer func() { p.patternDepth-- }()
		for i, el := range n.Elems {
			if el == nil {
				ap.Elems = append(ap.Elems, nil)
				continue
			}
			if s, ok := el.(*SpreadElement); ok {
				if i != len(n.Elems)-1 || p.trailingSpread[s.Pos()] {
					p.errorAt(s.Pos(), "Rest element must be last element")
				}
				if a, isAssign := s.X.(*AssignExpr); isAssign {
					p.errorAt(a.Pos(), "Invalid destructuring assignment target")
				}
				ap.Rest = &RestElement{pos{s.Pos()}, p.nestedTarget(p.toAssignTarget(s.X, binding))}
				continue
			}
			ap.Elems = append(ap.Elems, p.toAssignElement(el, binding))
		}
		return ap
	case *ObjectLit:
		if paren {
			break
		}
		op := &ObjectPattern{pos: n.pos}
		p.patternDepth++
		defer func() { p.patternDepth-- }()
		for i, prop := range n.Props {
			switch prop.Kind {
			case PropSpread:
				if i != len(n.Props)-1 || p.trailingSpread[prop.Pos()] {
					p.errorAt(prop.Pos(), "Rest element must be last element")
				}
				t := p.nestedTarget(p.toAssignTarget(prop.Value, binding))
				switch t.(type) {
				case *Identifier, *MemberExpr:
				default:
					if binding {
						p.errorAt(prop.Value.Pos(), "`...` must be followed by an identifier in declaration contexts")
					}
					p.errorAt(prop.Value.Pos(), "`...` must be followed by an assignable reference in assignment contexts")
				}
				op.Rest = &RestElement{pos{prop.Pos()}, t}
			case PropInit, PropProto:
				op.Props = append(op.Props, &PatternProp{pos: prop.pos, Key: prop.Key, KeyExpr: prop.KeyExpr, Computed: prop.Computed, Value: p.toAssignElement(prop.Value, binding)})
			case PropShorthand:
				id := prop.Value.(*Identifier)
				if binding {
					p.checkBindingName(id.Name, id.Pos(), false)
				} else if p.ctx.strict && (id.Name == "eval" || id.Name == "arguments") {
					p.errorAt(id.Pos(), "Unexpected eval or arguments in strict mode")
				}
				var v Expr = id
				if prop.CoverInit != nil {
					v = &AssignPattern{pos{id.Pos()}, id, prop.CoverInit}
				}
				op.Props = append(op.Props, &PatternProp{pos: prop.pos, Key: prop.Key, Value: v})
			default:
				p.errorAt(prop.Pos(), "Invalid destructuring assignment target")
			}
		}
		return op
	case *AssignExpr:
		// only valid as element; handled in toAssignElement
	}
	switch {
	case binding || p.patternDepth > 0:
		p.errorAt(p.exprStart(e), "Invalid destructuring assignment target")
	case p.lhsMsg != "":
		p.errorAt(p.exprStart(e), p.lhsMsg)
	}
	p.errorAt(p.exprStart(e), "Invalid left-hand side in assignment")
	return nil
}

func (p *Parser) toAssignElement(e Expr, binding bool) Expr {
	if a, ok := e.(*AssignExpr); ok && a.Op == Assign && e.paren() < 0 {
		var target Expr
		switch a.Target.(type) {
		case *ArrayPattern, *ObjectPattern:
			target = a.Target
			if binding {
				target = p.revalidateBinding(target)
			}
		default:
			target = p.nestedTarget(p.toAssignTarget(a.Target, binding))
		}
		return &AssignPattern{pos{a.Pos()}, target, a.Value}
	}
	return p.nestedTarget(p.toAssignTarget(e, binding))
}

// nestedTarget rejects a call expression inside a destructuring pattern
// (the Annex B runtime error applies only to a whole assignment target).
func (p *Parser) nestedTarget(e Expr) Expr {
	if _, ok := e.(*CallExpr); ok {
		p.errorAt(e.Pos(), "Invalid destructuring assignment target")
	}
	return e
}

// revalidateBinding checks that an assignment pattern is a valid binding
// pattern (no member expressions).
func (p *Parser) revalidateBinding(e Expr) Expr {
	var check func(e Expr)
	check = func(e Expr) {
		switch n := e.(type) {
		case *Identifier:
			p.checkBindingName(n.Name, n.Pos(), false)
		case *MemberExpr:
			p.errorAt(n.Pos(), "Invalid destructuring assignment target")
		case *AssignPattern:
			check(n.Target)
		case *RestElement:
			check(n.Target)
		case *ArrayPattern:
			for _, el := range n.Elems {
				if el != nil {
					check(el)
				}
			}
			if n.Rest != nil {
				check(n.Rest)
			}
		case *ObjectPattern:
			for _, pp := range n.Props {
				check(pp.Value)
			}
			if n.Rest != nil {
				check(n.Rest)
			}
		}
	}
	check(e)
	return e
}

// ---------------------------------------------------------------------------
// Modules

func (p *Parser) parseModuleSpecifierString() string {
	if p.tok.Type != String {
		p.unexpected()
	}
	s := p.tok.Value
	p.next()
	return s
}

func (p *Parser) parseImportAttributes() map[string]string {
	if p.tok.Type == With || p.isIdentName("assert") && !p.tok.NewlineBefore {
		p.next()
		p.expect(LBrace)
		attrs := map[string]string{}
		for p.tok.Type != RBrace {
			var key string
			if p.tok.Type == String {
				key = p.tok.Value
				p.next()
			} else {
				key, _ = p.parseIdentName()
			}
			p.expect(Colon)
			if p.tok.Type != String {
				p.unexpected()
			}
			if _, dup := attrs[key]; dup {
				p.errorAt(p.tok.Pos, "Import attribute has duplicate key '"+key+"'")
			}
			attrs[key] = p.tok.Value
			p.next()
			if p.tok.Type != RBrace {
				p.expect(Comma)
			}
		}
		p.next()
		return attrs
	}
	return nil
}

func (p *Parser) parseModuleExportName() string {
	if p.tok.Type == String {
		s := p.tok.Value
		if !utf8.ValidString(s) { // WTF-8: a lone surrogate
			p.errorAt(p.tok.Pos, "Invalid module export name: contains unpaired surrogate")
		}
		p.next()
		return s
	}
	n, _ := p.parseIdentName()
	return n
}

func (p *Parser) parseImportDecl() Stmt {
	t := p.tok
	p.next()
	d := &ImportDecl{pos: pos{t.Pos}}
	if p.tok.Type == String {
		d.Source = p.parseModuleSpecifierString()
		d.Attrs = p.parseImportAttributes()
		p.semicolon()
		return d
	}
	if p.tok.Type != Star && p.tok.Type != LBrace {
		id := p.parseBindingIdent(true)
		d.Default = id.Name
		if !p.eat(Comma) {
			goto from
		}
	}
	if p.tok.Type == Star {
		p.next()
		if !p.isIdentName("as") {
			p.unexpected()
		}
		p.next()
		d.Namespace = p.parseBindingIdent(true).Name
	} else if p.tok.Type == LBrace {
		p.next()
		for p.tok.Type != RBrace {
			isStr := p.tok.Type == String
			nameTok := p.tok
			imported := p.parseModuleExportName()
			local := imported
			if p.isIdentName("as") {
				p.next()
				local = p.parseBindingIdent(true).Name
			} else {
				if isStr || nameTok.Type != Ident {
					p.errorAt(nameTok.Pos, "invalid import binding")
				}
				p.checkBindingName(local, nameTok.Pos, true)
			}
			d.Specs = append(d.Specs, &ImportSpec{imported, local})
			if p.tok.Type != RBrace {
				p.expect(Comma)
			}
		}
		p.next()
	} else {
		p.unexpected()
	}
from:
	if !p.isIdentName("from") {
		p.unexpected()
	}
	p.next()
	d.Source = p.parseModuleSpecifierString()
	d.Attrs = p.parseImportAttributes()
	p.semicolon()
	return d
}

func (p *Parser) parseExportDecl() Stmt {
	t := p.tok
	p.next()
	p.checkEscapedKeyword()
	switch p.tok.Type {
	case Star:
		p.next()
		e := &ExportAll{pos: pos{t.Pos}}
		if p.isIdentName("as") {
			p.next()
			e.HasName = true
			e.Exported = p.parseModuleExportName()
		}
		if !p.isIdentName("from") {
			p.unexpected()
		}
		p.next()
		e.Source = p.parseModuleSpecifierString()
		e.Attrs = p.parseImportAttributes()
		p.semicolon()
		return e
	case Default:
		p.next()
		d := &ExportDefault{pos: pos{t.Pos}}
		switch {
		case p.tok.Type == Function:
			fstart := p.tok.Pos
			p.next()
			isGen := p.eat(Star)
			var name *Identifier
			if p.tok.Type != LParen {
				name = p.parseBindingIdent(false)
			}
			f := p.parseFunctionRest(fstart, name, FuncNormal, false, isGen, true)
			d.Decl = &FuncDecl{pos{fstart}, f}
		case p.isIdentName("async") && p.peek().Type == Function && !p.peek().NewlineBefore:
			fstart := p.tok.Pos
			p.next()
			p.next()
			isGen := p.eat(Star)
			var name *Identifier
			if p.tok.Type != LParen {
				name = p.parseBindingIdent(false)
			}
			f := p.parseFunctionRest(fstart, name, FuncNormal, true, isGen, true)
			d.Decl = &FuncDecl{pos{fstart}, f}
		case p.tok.Type == Class:
			p.allowAnonClassDecl = true
			cs := p.tok.Pos
			c := p.parseClass(true)
			d.Decl = &ClassDecl{pos{cs}, c}
		default:
			d.X = p.parseAssign(false)
			p.semicolon()
		}
		return d
	case LBrace:
		p.next()
		e := &ExportNamed{pos: pos{t.Pos}}
		var localToks []Token
		for p.tok.Type != RBrace {
			lt := p.tok
			local := p.parseModuleExportName()
			exported := local
			if p.isIdentName("as") {
				p.next()
				exported = p.parseModuleExportName()
			}
			localToks = append(localToks, lt)
			e.Specs = append(e.Specs, &ExportSpec{local, exported})
			if p.tok.Type != RBrace {
				p.expect(Comma)
			}
		}
		p.next()
		if p.isIdentName("from") {
			p.next()
			e.Source = p.parseModuleSpecifierString()
			e.HasSrc = true
			e.Attrs = p.parseImportAttributes()
		} else {
			for _, lt := range localToks {
				if lt.Type == String || (lt.Type != Ident && lt.Type.IsKeyword()) {
					p.errorAt(lt.Pos, "invalid export binding")
				}
			}
		}
		p.semicolon()
		return e
	case Var:
		d := p.parseVarDecl(DeclVar, false)
		p.semicolon()
		return &ExportDecl{pos{t.Pos}, d}
	case Const:
		d := p.parseVarDecl(DeclConst, false)
		p.semicolon()
		return &ExportDecl{pos{t.Pos}, d}
	case Function:
		return &ExportDecl{pos{t.Pos}, p.parseFunctionDecl(false, p.tok.Pos)}
	case Class:
		return &ExportDecl{pos{t.Pos}, p.parseClassDecl()}
	case Ident:
		if p.isIdentName("let") {
			d := p.parseVarDecl(DeclLet, false)
			p.semicolon()
			return &ExportDecl{pos{t.Pos}, d}
		}
		if p.isIdentName("async") {
			start := p.tok.Pos
			p.next()
			return &ExportDecl{pos{t.Pos}, p.parseFunctionDecl(true, start)}
		}
	}
	p.unexpected()
	return nil
}
