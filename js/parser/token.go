// Package parser implements the lexer, abstract syntax tree and
// recursive-descent parser for the scout JavaScript engine.
//
// The parser targets ECMAScript 2023 (plus a few later additions such as
// `using` declarations). It produces an AST (see ast.go) that is consumed by
// the bytecode compiler in package js. String values in the AST are stored as
// WTF-8 (UTF-8 that may also contain encoded lone surrogates) so that every
// JavaScript string can be represented losslessly; see DecodeWTF8.
package parser

// Tok is a token type.
type Tok uint8

// Token types.
const (
	EOF Tok = iota
	Ident
	PrivateName // #name
	Number
	BigInt
	String
	Template // template chunk; see Token.TplTail
	RegExp

	// punctuators
	LBrace    // {
	RBrace    // }
	LParen    // (
	RParen    // )
	LBracket  // [
	RBracket  // ]
	Dot       // .
	Ellipsis  // ...
	Semicolon // ;
	Comma     // ,
	Lt        // <
	Gt        // >
	Le        // <=
	Ge        // >=
	Eq        // ==
	Ne        // !=
	StrictEq  // ===
	StrictNe  // !==
	Plus      // +
	Minus     // -
	Star      // *
	Slash     // /
	Percent   // %
	StarStar  // **
	Inc       // ++
	Dec       // --
	Shl       // <<
	Sar       // >>
	Shr       // >>>
	BitAnd    // &
	BitOr     // |
	BitXor    // ^
	Not       // !
	BitNot    // ~
	And       // &&
	Or        // ||
	Nullish   // ??
	Question  // ?
	QDot      // ?.
	Colon     // :
	Assign    // =
	AddAssign
	SubAssign
	MulAssign
	DivAssign
	ModAssign
	PowAssign
	ShlAssign
	SarAssign
	ShrAssign
	AndAssign
	OrAssign
	XorAssign
	LAndAssign // &&=
	LOrAssign  // ||=
	NullishAssign
	Arrow // =>
	At    // @

	// keywords (reserved words)
	firstKeyword
	Await
	Break
	Case
	Catch
	Class
	Const
	Continue
	Debugger
	Default
	Delete
	Do
	Else
	Enum
	Export
	Extends
	False
	Finally
	For
	Function
	If
	Import
	In
	Instanceof
	New
	Null
	Return
	Super
	Switch
	This
	Throw
	True
	Try
	Typeof
	Var
	Void
	While
	With
	Yield
	lastKeyword
)

var tokNames = map[Tok]string{
	EOF: "end of input", Ident: "identifier", PrivateName: "private name", Number: "number",
	BigInt: "bigint", String: "string", Template: "template", RegExp: "regexp",
	LBrace: "{", RBrace: "}", LParen: "(", RParen: ")", LBracket: "[", RBracket: "]",
	Dot: ".", Ellipsis: "...", Semicolon: ";", Comma: ",", Lt: "<", Gt: ">", Le: "<=", Ge: ">=",
	Eq: "==", Ne: "!=", StrictEq: "===", StrictNe: "!==", Plus: "+", Minus: "-", Star: "*",
	Slash: "/", Percent: "%", StarStar: "**", Inc: "++", Dec: "--", Shl: "<<", Sar: ">>",
	Shr: ">>>", BitAnd: "&", BitOr: "|", BitXor: "^", Not: "!", BitNot: "~", And: "&&",
	Or: "||", Nullish: "??", Question: "?", QDot: "?.", Colon: ":", Assign: "=",
	AddAssign: "+=", SubAssign: "-=", MulAssign: "*=", DivAssign: "/=", ModAssign: "%=",
	PowAssign: "**=", ShlAssign: "<<=", SarAssign: ">>=", ShrAssign: ">>>=", AndAssign: "&=",
	OrAssign: "|=", XorAssign: "^=", LAndAssign: "&&=", LOrAssign: "||=", NullishAssign: "??=",
	Arrow: "=>", At: "@",
}

var keywords = map[string]Tok{
	"await": Await, "break": Break, "case": Case, "catch": Catch, "class": Class,
	"const": Const, "continue": Continue, "debugger": Debugger, "default": Default,
	"delete": Delete, "do": Do, "else": Else, "enum": Enum, "export": Export,
	"extends": Extends, "false": False, "finally": Finally, "for": For,
	"function": Function, "if": If, "import": Import, "in": In,
	"instanceof": Instanceof, "new": New, "null": Null, "return": Return,
	"super": Super, "switch": Switch, "this": This, "throw": Throw, "true": True,
	"try": Try, "typeof": Typeof, "var": Var, "void": Void, "while": While,
	"with": With, "yield": Yield,
}

// keywordsBy are the keywords by their first letter.
var keywordsBy ['y' - 'a' + 1][]struct {
	name string
	tok  Tok
}

func init() {
	for k, v := range keywords {
		tokNames[v] = k
		by := &keywordsBy[k[0]-'a']
		*by = append(*by, struct {
			name string
			tok  Tok
		}{k, v})
	}
}

// String returns a printable name for the token type.
func (t Tok) String() string {
	if s, ok := tokNames[t]; ok {
		return s
	}
	return "?"
}

// IsKeyword reports whether t is a reserved word token.
func (t Tok) IsKeyword() bool { return t > firstKeyword && t < lastKeyword }

// Token is a lexical token. The parser copies each a few times: what few
// tokens have is apart.
type Token struct {
	Type Tok
	// NewlineBefore reports whether a line terminator precedes the token.
	NewlineBefore bool
	// Escaped reports that an identifier/keyword contained unicode escapes.
	Escaped bool
	// OctalEscape reports a legacy octal escape (or \8 \9) in a string or a
	// legacy octal number literal; illegal in strict mode, where Rare.Msg at
	// Rare.At is the error.
	OctalEscape bool
	// TplTail reports that a Template token ends with '`' (no substitution
	// follows). CookedOK is false when the cooked value is undefined
	// (invalid escape in a tagged template), and Rare has the error if the
	// template is not tagged.
	TplTail  bool
	CookedOK bool
	Pos      int // byte offset of the first character
	End      int // byte offset after the last character
	Num      float64
	// Value holds the identifier name (unescaped), the cooked string value
	// (WTF-8), the regexp pattern, the bigint digits, or the keyword text.
	Value string
	Rare  *TokenRare
}

// TokenRare is what templates, regular expressions and tokens with octal
// escapes have.
type TokenRare struct {
	Raw string // the raw template text or the regexp flags
	Msg string // the error of an escape, at offset At
	At  int
}

// keyword returns the type of the reserved word s, or Ident.
func keyword(s string) Tok {
	if len(s) < 2 || len(s) > 10 || s[0] < 'a' || s[0] > 'y' {
		return Ident
	}
	for _, k := range keywordsBy[s[0]-'a'] {
		if k.name == s {
			return k.tok
		}
	}
	return Ident
}
