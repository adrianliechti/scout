package parser

import (
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
	"unsafe"
)

// SyntaxError is returned by the lexer and parser.
type SyntaxError struct {
	Msg    string
	Offset int
	Line   int
	Column int
	File   string
}

func (e *SyntaxError) Error() string {
	if e.File != "" {
		return e.File + ":" + strconv.Itoa(e.Line) + ":" + strconv.Itoa(e.Column) + ": SyntaxError: " + e.Msg
	}
	return "SyntaxError: " + e.Msg + " (line " + strconv.Itoa(e.Line) + ", column " + strconv.Itoa(e.Column) + ")"
}

type lexPanic struct{ err *SyntaxError }

// Lexer converts source text into tokens. It is driven by the parser, which
// tells it when a '/' starts a regular expression and when a '}' continues a
// template literal.
type Lexer struct {
	src   string
	pos   int
	lines LineIndex
	file  string
	// html comments (<!-- and -->) are allowed in scripts, not modules
	allowHTMLComments bool
	// sourceURL is the value of the last //# sourceURL= comment (at
	// sourceURLAt), which names the script in stack traces.
	sourceURL   string
	sourceURLAt int
	// tplErr is the first invalid escape of the template being scanned
	tplErr   string
	tplErrAt int
}

// NewLexer creates a lexer over src.
func NewLexer(src, file string) *Lexer {
	l := &Lexer{src: src, file: file, allowHTMLComments: true}
	// hashbang
	if strings.HasPrefix(src, "#!") {
		i := 2
		for i < len(src) {
			r, n := utf8.DecodeRuneInString(src[i:])
			if isLineTerminator(r) {
				break
			}
			i += n
		}
		l.pos = i
	}
	return l
}

// Source returns the source text.
func (l *Lexer) Source() string { return l.src }

// Position converts a byte offset into a 1-based line and column (columns
// count UTF-16 code units, like browsers do).
func (l *Lexer) Position(off int) (line, col int) {
	return l.lines.Position(l.src, off)
}

// A LineIndex finds the lines and columns of byte offsets in a source text.
// It is built when it is first asked. The zero value is ready to use, for
// one text.
type LineIndex struct {
	starts []int // the offset each line starts at
	// units are the UTF-16 code units before each multiple of unitStep
	// bytes: a minified script is one long line, whose columns would
	// otherwise be counted from its start for each function on the stack
	units []int
}

const unitStep = 1024

// Position converts a byte offset of src into a 1-based line and column. A
// column counts UTF-16 code units.
func (ix *LineIndex) Position(src string, off int) (line, col int) {
	if ix.starts == nil {
		ix.build(src)
	}
	off = min(off, len(src))
	li := max(sort.Search(len(ix.starts), func(i int) bool { return ix.starts[i] > off })-1, 0)
	return li + 1, ix.unitsAt(src, off) - ix.unitsAt(src, ix.starts[li]) + 1
}

func (ix *LineIndex) build(src string) {
	ix.starts = []int{0}
	ix.units = make([]int, 0, len(src)/unitStep+1)
	units := 0
	for i := 0; i < len(src); i++ {
		if i%unitStep == 0 {
			ix.units = append(ix.units, units)
		}
		c := src[i]
		units += byteUnits(c)
		switch {
		case c == '\n', c == '\r' && (i+1 >= len(src) || src[i+1] != '\n'):
			ix.starts = append(ix.starts, i+1)
		case c == 0xe2 && i+2 < len(src) && src[i+1] == 0x80 && (src[i+2] == 0xa8 || src[i+2] == 0xa9):
			ix.starts = append(ix.starts, i+3) // U+2028, U+2029
		}
	}
}

// unitsAt is the number of UTF-16 code units of src before off.
func (ix *LineIndex) unitsAt(src string, off int) int {
	k := off / unitStep
	if k >= len(ix.units) { // (the end of a text that fills its last step)
		k = len(ix.units) - 1
	}
	if k < 0 {
		return 0
	}
	n := ix.units[k]
	for i := k * unitStep; i < off; i++ {
		n += byteUnits(src[i])
	}
	return n
}

// byteUnits is how many UTF-16 code units the character has that starts with
// the byte c: none for a continuation byte, two past U+FFFF.
func byteUnits(c byte) int {
	switch {
	case c < 0x80:
		return 1
	case c < 0xc0:
		return 0
	case c < 0xf0:
		return 1
	}
	return 2
}

func (l *Lexer) errorAt(off int, msg string) {
	line, col := l.Position(off)
	panic(lexPanic{&SyntaxError{Msg: msg, Offset: off, Line: line, Column: col, File: l.file}})
}

func isLineTerminator(r rune) bool {
	return r == '\n' || r == '\r' || r == 0x2028 || r == 0x2029
}

func isWhitespace(r rune) bool {
	switch r {
	case '\t', '\v', '\f', ' ', 0xa0, 0xfeff:
		return true
	}
	return r > 0x7f && unicode.Is(unicode.Zs, r)
}

// IsIDStart reports whether r can start an identifier.
func IsIDStart(r rune) bool {
	if r < 0x80 {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '$' || r == '_'
	}
	// U+2E2F (VERTICAL TILDE) is the only letter in Pattern_Syntax.
	return r != 0x2e2f && (unicode.IsLetter(r) || unicode.Is(unicode.Nl, r) || unicode.Is(unicode.Other_ID_Start, r))
}

// IsIDPart reports whether r can continue an identifier.
func IsIDPart(r rune) bool {
	if r < 0x80 {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '$' || r == '_'
	}
	if r == 0x200c || r == 0x200d {
		return true
	}
	return IsIDStart(r) || unicode.In(r, unicode.Mn, unicode.Mc, unicode.Nd, unicode.Pc, unicode.Other_ID_Continue)
}

func (l *Lexer) peekRune(off int) (rune, int) {
	if off >= len(l.src) {
		return -1, 0
	}
	c := l.src[off]
	if c < utf8.RuneSelf {
		return rune(c), 1
	}
	return utf8.DecodeRuneInString(l.src[off:])
}

// skipSpace skips whitespace and comments; reports whether a line terminator
// was crossed.
func (l *Lexer) skipSpace() bool {
	nl := false
	atLineStart := l.pos == 0
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		switch {
		case c == '\n' || c == '\r':
			nl = true
			atLineStart = true
			l.pos++
		case c == ' ' || c == '\t' || c == '\v' || c == '\f':
			l.pos++
		case c == '/' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '/':
			if l.pos+2 < len(l.src) && (l.src[l.pos+2] == '#' || l.src[l.pos+2] == '@') {
				l.magicComment()
			}
			l.skipLineComment()
		case c == '/' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '*':
			start := l.pos
			end := strings.Index(l.src[l.pos+2:], "*/")
			if end < 0 {
				l.errorAt(start, "Invalid or unexpected token")
			}
			body := l.src[l.pos+2 : l.pos+2+end]
			if strings.ContainsAny(body, "\n\r  ") {
				nl = true
				atLineStart = true
			}
			l.pos += end + 4
		case c == '<' && l.allowHTMLComments && strings.HasPrefix(l.src[l.pos:], "<!--"):
			l.skipLineComment()
		case c == '-' && l.allowHTMLComments && (nl || atLineStart) && strings.HasPrefix(l.src[l.pos:], "-->"):
			l.skipLineComment()
		case c >= utf8.RuneSelf:
			r, n := utf8.DecodeRuneInString(l.src[l.pos:])
			if r == 0x2028 || r == 0x2029 {
				nl = true
				atLineStart = true
				l.pos += n
			} else if isWhitespace(r) {
				l.pos += n
			} else {
				return nl
			}
		default:
			return nl
		}
	}
	return nl
}

// magicComment reads a "//# sourceURL=value" comment at l.pos the way V8
// does: whitespace must follow the # (or legacy @), and nothing but
// whitespace may follow the value.
func (l *Lexer) magicComment() {
	at := l.pos
	end := at
	for end < len(l.src) && l.src[end] != '\n' && l.src[end] != '\r' {
		end++
	}
	line := l.src[at+3 : end]
	if line == "" || (line[0] != ' ' && line[0] != '\t') {
		return
	}
	line = strings.TrimLeft(line, " \t")
	rest, ok := strings.CutPrefix(line, "sourceURL=")
	if !ok {
		return
	}
	rest = strings.TrimLeft(rest, " \t")
	value := rest
	if i := strings.IndexAny(rest, " \t"); i >= 0 {
		value = rest[:i]
		if strings.Trim(rest[i:], " \t") != "" {
			value = ""
		}
	}
	if at >= l.sourceURLAt { // a rescan may see an earlier comment again
		l.sourceURL, l.sourceURLAt = value, at
	}
}

func (l *Lexer) skipLineComment() {
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		if c == '\n' || c == '\r' {
			return
		}
		if c >= utf8.RuneSelf {
			r, n := utf8.DecodeRuneInString(l.src[l.pos:])
			if r == 0x2028 || r == 0x2029 {
				return
			}
			l.pos += n
			continue
		}
		l.pos++
	}
}

// Next scans the next token. A '/' is scanned as a division punctuator; the
// parser calls RescanRegExp when it expects an expression.
func (l *Lexer) Next() (t Token) {
	l.scanNext(&t)
	return t
}

func (l *Lexer) scanNext(t *Token) {
	nl := false
	if l.pos >= len(l.src) || charClass[l.src[l.pos]]&(classStart|classPlain) == 0 {
		nl = l.skipSpace()
	}
	// most tokens are names and single characters
	if start := l.pos; start < len(l.src) {
		switch class := charClass[l.src[start]]; {
		case class&classStart != 0:
			i := start + 1
			for i < len(l.src) && charClass[l.src[i]]&classPart != 0 {
				i++
			}
			if i < len(l.src) && (l.src[i] == '\\' || l.src[i] >= utf8.RuneSelf) {
				break
			}
			l.pos = i
			name := l.src[start:i]
			t.set(keyword(name), name, start, i, nl)
			return
		case class&classPlain != 0:
			l.pos++
			t.set(plainTokens[l.src[start]], "", start, l.pos, nl)
			return
		}
	}
	if op, n := l.operator(); n > 0 {
		t.set(op, "", l.pos, l.pos+n, nl)
		l.pos += n
		return
	}
	*t = l.scan()
	t.NewlineBefore = nl
}

// set makes t a token that has nothing else. (This is much faster than the
// assignment of a Token.)
func (t *Token) set(typ Tok, value string, pos, end int, nl bool) {
	t.Type, t.NewlineBefore, t.Escaped, t.OctalEscape, t.TplTail, t.CookedOK = typ, nl, false, false, false, false
	t.Pos, t.End, t.Num, t.Value = pos, end, 0, value
	if t.Rare != nil {
		t.Rare = nil
	}
}

// charClass has what an ASCII character may be: the start of a name, a part
// of one, a decimal digit, or a token that no other character extends.
var charClass [256]uint8

const (
	classStart = 1 << iota
	classPart
	classDigit
	classPlain
)

var plainTokens = [128]Tok{'{': LBrace, '}': RBrace, '(': LParen, ')': RParen, '[': LBracket, ']': RBracket,
	';': Semicolon, ',': Comma, ':': Colon, '~': BitNot, '@': At}

func init() {
	for c := range rune(utf8.RuneSelf) {
		if IsIDStart(c) {
			charClass[c] |= classStart
		}
		if IsIDPart(c) {
			charClass[c] |= classPart
		}
		if c >= '0' && c <= '9' {
			charClass[c] |= classDigit
		}
		if plainTokens[c] != 0 {
			charClass[c] |= classPlain
		}
	}
}

// Reset moves the lexer to byte offset pos.
func (l *Lexer) Reset(pos int) { l.pos = pos }

// operator returns the operator at l.pos and its length, or 0 if there is
// something else.
func (l *Lexer) operator() (Tok, int) {
	if l.pos >= len(l.src) {
		return 0, 0
	}
	at := func(i int) byte {
		if l.pos+i < len(l.src) {
			return l.src[l.pos+i]
		}
		return 0
	}
	switch l.src[l.pos] {
	case '.':
		if at(1) >= '0' && at(1) <= '9' {
			return 0, 0
		}
		if at(1) == '.' && at(2) == '.' {
			return Ellipsis, 3
		}
		return Dot, 1
	case '?':
		if at(1) == '?' {
			if at(2) == '=' {
				return NullishAssign, 3
			}
			return Nullish, 2
		}
		if at(1) == '.' && !(at(2) >= '0' && at(2) <= '9') {
			return QDot, 2
		}
		return Question, 1
	case '<':
		if at(1) == '<' {
			if at(2) == '=' {
				return ShlAssign, 3
			}
			return Shl, 2
		}
		if at(1) == '=' {
			return Le, 2
		}
		return Lt, 1
	case '>':
		if at(1) == '>' {
			if at(2) == '>' {
				if at(3) == '=' {
					return ShrAssign, 4
				}
				return Shr, 3
			}
			if at(2) == '=' {
				return SarAssign, 3
			}
			return Sar, 2
		}
		if at(1) == '=' {
			return Ge, 2
		}
		return Gt, 1
	case '=':
		if at(1) == '=' {
			if at(2) == '=' {
				return StrictEq, 3
			}
			return Eq, 2
		}
		if at(1) == '>' {
			return Arrow, 2
		}
		return Assign, 1
	case '!':
		if at(1) == '=' {
			if at(2) == '=' {
				return StrictNe, 3
			}
			return Ne, 2
		}
		return Not, 1
	case '+':
		if at(1) == '+' {
			return Inc, 2
		}
		if at(1) == '=' {
			return AddAssign, 2
		}
		return Plus, 1
	case '-':
		if at(1) == '-' {
			return Dec, 2
		}
		if at(1) == '=' {
			return SubAssign, 2
		}
		return Minus, 1
	case '*':
		if at(1) == '*' {
			if at(2) == '=' {
				return PowAssign, 3
			}
			return StarStar, 2
		}
		if at(1) == '=' {
			return MulAssign, 2
		}
		return Star, 1
	case '/':
		if at(1) == '=' {
			return DivAssign, 2
		}
		return Slash, 1
	case '%':
		if at(1) == '=' {
			return ModAssign, 2
		}
		return Percent, 1
	case '&':
		if at(1) == '&' {
			if at(2) == '=' {
				return LAndAssign, 3
			}
			return And, 2
		}
		if at(1) == '=' {
			return AndAssign, 2
		}
		return BitAnd, 1
	case '|':
		if at(1) == '|' {
			if at(2) == '=' {
				return LOrAssign, 3
			}
			return Or, 2
		}
		if at(1) == '=' {
			return OrAssign, 2
		}
		return BitOr, 1
	case '^':
		if at(1) == '=' {
			return XorAssign, 2
		}
		return BitXor, 1
	}
	return 0, 0
}

// scan scans a token other than those of plainTokens and operators.
func (l *Lexer) scan() Token {
	start := l.pos
	if l.pos >= len(l.src) {
		return Token{Type: EOF, Pos: start, End: start}
	}
	c := l.src[l.pos]
	switch c {
	case '.': // (.5, or it would be an operator)
		return l.scanNumber()
	case '"', '\'':
		return l.scanString(c)
	case '`':
		l.pos++
		return l.scanTemplate(start)
	case '#':
		l.pos++
		r, _ := l.peekRune(l.pos)
		if r == '\\' || IsIDStart(r) {
			name, esc := l.scanIdentName()
			return Token{Type: PrivateName, Value: name, Pos: start, End: l.pos, Escaped: esc}
		}
		l.errorAt(start, "Invalid or unexpected token")
	}
	if c >= '0' && c <= '9' {
		return l.scanNumber()
	}
	r, _ := l.peekRune(l.pos)
	if r == '\\' || IsIDStart(r) {
		name, esc := l.scanIdentName()
		return Token{Type: keyword(name), Value: name, Pos: start, End: l.pos, Escaped: esc}
	}
	l.errorAt(start, "Invalid or unexpected token")
	return Token{}
}

func (l *Lexer) scanIdentName() (string, bool) {
	var sb strings.Builder
	escaped := false
	first := true
	start := l.pos
	for {
		r, n := l.peekRune(l.pos)
		if r == '\\' {
			bs := l.pos
			if l.pos+1 >= len(l.src) || l.src[l.pos+1] != 'u' {
				l.errorAt(bs, "Invalid or unexpected token")
			}
			if !escaped {
				sb.WriteString(l.src[start:l.pos])
			}
			escaped = true
			l.pos += 2
			cp := l.scanUnicodeEscapeBody()
			if cp < 0 {
				l.errorAt(bs, "Invalid Unicode escape sequence")
			}
			if (first && !IsIDStart(rune(cp))) || (!first && !IsIDPart(rune(cp))) {
				l.errorAt(bs, "Invalid or unexpected token")
			}
			sb.WriteRune(rune(cp))
		} else if r >= 0 && ((first && IsIDStart(r)) || (!first && IsIDPart(r))) {
			if escaped {
				sb.WriteRune(r)
			}
			l.pos += n
		} else {
			break
		}
		first = false
	}
	if !escaped {
		return l.src[start:l.pos], false
	}
	return sb.String(), true
}

// scanUnicodeEscapeBody scans after "\u": XXXX or {X...}. Returns -1 on error.
func (l *Lexer) scanUnicodeEscapeBody() int {
	if l.pos < len(l.src) && l.src[l.pos] == '{' {
		l.pos++
		v := 0
		nd := 0
		for l.pos < len(l.src) && l.src[l.pos] != '}' {
			d := hexVal(l.src[l.pos])
			if d < 0 {
				return -1
			}
			v = v*16 + d
			if v > 0x10ffff {
				return -2
			}
			nd++
			l.pos++
		}
		if l.pos >= len(l.src) || nd == 0 {
			return -1
		}
		l.pos++
		return v
	}
	if l.pos+4 > len(l.src) {
		return -1
	}
	v := 0
	for i := 0; i < 4; i++ {
		d := hexVal(l.src[l.pos+i])
		if d < 0 {
			return -1
		}
		v = v*16 + d
	}
	l.pos += 4
	return v
}

func hexVal(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

func (l *Lexer) scanDigits(start int, base int, allowSep bool) (string, bool) {
	// returns digits without separators; ok=false if none
	var sb strings.Builder
	lastSep := false
	n := 0
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		if c == '_' && allowSep {
			if n == 0 {
				l.errorAt(start, "Invalid or unexpected token")
			}
			if lastSep {
				l.errorAt(l.pos, "Only one underscore is allowed as numeric separator")
			}
			lastSep = true
			l.pos++
			continue
		}
		d := hexVal(c)
		if d < 0 || d >= base {
			break
		}
		sb.WriteByte(c)
		lastSep = false
		n++
		l.pos++
	}
	if lastSep {
		l.errorAt(l.pos, "Numeric separators are not allowed at the end of numeric literals")
	}
	return sb.String(), n > 0
}

func (l *Lexer) scanNumber() Token {
	start := l.pos
	// an integer of a few digits
	if c := l.src[start]; c != '0' {
		n, i := 0, start
		for i < len(l.src) && i < start+15 && charClass[l.src[i]]&classDigit != 0 {
			n = n*10 + int(l.src[i]-'0')
			i++
		}
		if i > start && (i == len(l.src) || l.src[i] < utf8.RuneSelf && l.src[i] != '.' && l.src[i] != '\\' && charClass[l.src[i]]&classPart == 0) {
			l.pos = i
			return Token{Type: Number, Num: float64(n), Pos: start, End: i}
		}
	}
	t := Token{Type: Number, Pos: start}
	c := l.src[l.pos]
	next := byte(0)
	if l.pos+1 < len(l.src) {
		next = l.src[l.pos+1]
	}
	if c == '0' && (next == 'x' || next == 'X' || next == 'o' || next == 'O' || next == 'b' || next == 'B') {
		base := 16
		switch next {
		case 'o', 'O':
			base = 8
		case 'b', 'B':
			base = 2
		}
		l.pos += 2
		digits, ok := l.scanDigits(start, base, true)
		if !ok {
			l.errorAt(start, "Invalid or unexpected token")
		}
		if l.pos < len(l.src) && l.src[l.pos] == 'n' {
			l.pos++
			bi, _ := new(big.Int).SetString(digits, base)
			t.Type = BigInt
			t.Value = bi.String()
		} else {
			t.Num = parseIntDigits(digits, base)
		}
		l.checkAfterNumber(start)
		t.End = l.pos
		return t
	}
	if c == '0' && next == '_' {
		l.errorAt(l.pos+1, "Numeric separator can not be used after leading 0.")
	}
	if c == '0' && next >= '0' && next <= '9' {
		// legacy octal (or decimal with leading zero)
		l.pos++
		j := l.pos
		octal := true
		for j < len(l.src) && l.src[j] >= '0' && l.src[j] <= '9' {
			if l.src[j] >= '8' {
				octal = false
			}
			j++
		}
		if j < len(l.src) && l.src[j] == '_' {
			l.errorAt(j, "Invalid or unexpected token")
		}
		t.OctalEscape = true
		t.Rare = &TokenRare{At: start, Msg: "Decimals with leading zeros are not allowed in strict mode."}
		if octal {
			t.Rare.Msg = "Octal literals are not allowed in strict mode."
			t.Num = parseIntDigits(l.src[l.pos:j], 8)
			l.pos = j
			if l.pos < len(l.src) && l.src[l.pos] == 'n' {
				l.errorAt(start, "Invalid or unexpected token")
			}
			l.checkAfterNumber(start)
			t.End = l.pos
			return t
		}
		// NonOctalDecimalIntegerLiteral: continue as decimal (may have fraction)
		l.pos = start
	}
	var sb strings.Builder
	isInt := true
	if c != '.' {
		d, _ := l.scanDigits(start, 10, true)
		sb.WriteString(d)
	}
	if l.pos < len(l.src) && l.src[l.pos] == 'n' && c != '.' {
		if sb.Len() > 1 && sb.String()[0] == '0' {
			l.errorAt(start, "Invalid or unexpected token")
		}
		l.pos++
		t.Type = BigInt
		t.Value = sb.String()
		l.checkAfterNumber(start)
		t.End = l.pos
		return t
	}
	if l.pos < len(l.src) && l.src[l.pos] == '.' {
		isInt = false
		l.pos++
		sb.WriteByte('.')
		if l.pos < len(l.src) && l.src[l.pos] == '_' {
			l.errorAt(start, "Invalid or unexpected token")
		}
		d, _ := l.scanDigits(start, 10, true)
		sb.WriteString(d)
	}
	if l.pos < len(l.src) && (l.src[l.pos] == 'e' || l.src[l.pos] == 'E') {
		isInt = false
		l.pos++
		sb.WriteByte('e')
		if l.pos < len(l.src) && (l.src[l.pos] == '+' || l.src[l.pos] == '-') {
			sb.WriteByte(l.src[l.pos])
			l.pos++
		}
		d, ok := l.scanDigits(start, 10, true)
		if !ok {
			l.errorAt(start, "Invalid or unexpected token")
		}
		sb.WriteString(d)
	}
	_ = isInt
	s := sb.String()
	if s == "." {
		l.errorAt(start, "Invalid or unexpected token")
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		if ne, ok := err.(*strconv.NumError); ok && ne.Err == strconv.ErrRange {
			// f is ±Inf or 0 already
		} else {
			l.errorAt(start, "Invalid or unexpected token")
		}
	}
	t.Num = f
	l.checkAfterNumber(start)
	t.End = l.pos
	return t
}

func (l *Lexer) checkAfterNumber(start int) {
	r, _ := l.peekRune(l.pos)
	if r >= 0 && (IsIDStart(r) || r == '\\' || (r >= '0' && r <= '9')) {
		l.errorAt(start, "Invalid or unexpected token")
	}
}

func parseIntDigits(digits string, base int) float64 {
	if len(digits) <= 12 {
		v, _ := strconv.ParseUint(digits, base, 64)
		return float64(v)
	}
	bi, ok := new(big.Int).SetString(digits, base)
	if !ok {
		return math.NaN()
	}
	f, _ := new(big.Float).SetInt(bi).Float64()
	return f
}

// scanString scans a quoted string literal.
func (l *Lexer) scanString(q byte) Token {
	start := l.pos
	l.pos++
	// fast path: no escapes, ASCII/UTF-8 only
	i := l.pos
	for i < len(l.src) {
		c := l.src[i]
		if c == q {
			v := l.src[l.pos:i]
			l.pos = i + 1
			return Token{Type: String, Value: v, Pos: start, End: l.pos}
		}
		if c == '\\' || c == '\n' || c == '\r' {
			break
		}
		i++
	}
	var few [256]uint16
	buf := few[:0]
	t := Token{Type: String, Pos: start}
	for {
		if l.pos >= len(l.src) {
			l.errorAt(start, "Invalid or unexpected token")
		}
		c := l.src[l.pos]
		if c == q {
			l.pos++
			break
		}
		if c == '\n' || c == '\r' {
			l.errorAt(start, "Invalid or unexpected token")
		}
		if c == '\\' {
			bs := l.pos
			l.pos++
			msg, oct := l.scanEscape(&buf, false)
			if msg != "" {
				if msg == "Invalid or unexpected token" {
					l.errorAt(start, msg)
				}
				l.errorAt(bs, msg)
			}
			if oct != 0 && !t.OctalEscape {
				// V8 places an octal escape at its digits, \8 at the backslash
				t.OctalEscape = true
				t.Rare = &TokenRare{At: bs + 1, Msg: "Octal escape sequences are not allowed in strict mode."}
				if oct == 2 {
					t.Rare.At, t.Rare.Msg = bs, "\\8 and \\9 are not allowed in strict mode."
				}
			}
			continue
		}
		r, n := utf8.DecodeRuneInString(l.src[l.pos:])
		l.pos += n
		buf = appendRune16(buf, r)
	}
	t.Value = EncodeWTF8(buf)
	t.End = l.pos
	return t
}

func appendRune16(buf []uint16, r rune) []uint16 {
	if r >= 0x10000 {
		r -= 0x10000
		return append(buf, uint16(0xd800+(r>>10)), uint16(0xdc00+(r&0x3ff)))
	}
	return append(buf, uint16(r))
}

// scanEscape scans an escape after the backslash. Returns ok=false for an
// invalid escape; octal reports a legacy octal escape.
// scanEscape scans the escape after a backslash. msg is V8's error for an
// invalid one; octal reports a legacy octal escape (1) or \8 \9 (2).
func (l *Lexer) scanEscape(buf *[]uint16, template bool) (msg string, octal int) {
	if l.pos >= len(l.src) {
		return "Invalid or unexpected token", 0
	}
	c := l.src[l.pos]
	switch c {
	case 'n':
		*buf = append(*buf, '\n')
	case 't':
		*buf = append(*buf, '\t')
	case 'r':
		*buf = append(*buf, '\r')
	case 'b':
		*buf = append(*buf, '\b')
	case 'f':
		*buf = append(*buf, '\f')
	case 'v':
		*buf = append(*buf, '\v')
	case '\r':
		l.pos++
		if l.pos < len(l.src) && l.src[l.pos] == '\n' {
			l.pos++
		}
		return "", 0
	case '\n':
	case 'x':
		if l.pos+2 >= len(l.src) || hexVal(l.src[l.pos+1]) < 0 || hexVal(l.src[l.pos+2]) < 0 {
			return "Invalid hexadecimal escape sequence", 0
		}
		a, b := hexVal(l.src[l.pos+1]), hexVal(l.src[l.pos+2])
		*buf = append(*buf, uint16(a*16+b))
		l.pos += 3
		return "", 0
	case 'u':
		l.pos++
		cp := l.scanUnicodeEscapeBody()
		if cp == -2 {
			return "Undefined Unicode code-point", 0
		}
		if cp < 0 {
			return "Invalid Unicode escape sequence", 0
		}
		*buf = appendRune16(*buf, rune(cp))
		return "", 0
	case '0', '1', '2', '3', '4', '5', '6', '7':
		if c == '0' && (l.pos+1 >= len(l.src) || l.src[l.pos+1] < '0' || l.src[l.pos+1] > '9') {
			*buf = append(*buf, 0)
			l.pos++
			return "", 0
		}
		if template {
			return "Octal escape sequences are not allowed in template strings.", 0
		}
		v := int(c - '0')
		l.pos++
		maxDigits := 2
		if c >= '4' {
			maxDigits = 1
		}
		for i := 0; i < maxDigits && l.pos < len(l.src) && l.src[l.pos] >= '0' && l.src[l.pos] <= '7'; i++ {
			v = v*8 + int(l.src[l.pos]-'0')
			l.pos++
		}
		*buf = append(*buf, uint16(v))
		return "", 1
	case '8', '9':
		if template {
			return "\\8 and \\9 are not allowed in template strings.", 0
		}
		*buf = append(*buf, uint16(c))
		l.pos++
		return "", 2
	default:
		r, n := utf8.DecodeRuneInString(l.src[l.pos:])
		l.pos += n
		if r == 0x2028 || r == 0x2029 {
			return "", 0
		}
		*buf = appendRune16(*buf, r)
		return "", 0
	}
	l.pos++
	return "", 0
}

// scanTemplate scans template characters after '`' or after the '}' that
// closes a substitution. start is the offset of the opening character.
func (l *Lexer) scanTemplate(start int) Token {
	var few [256]uint16
	cooked := few[:0]
	cookedOK := true
	rawStart := l.pos
	var raw strings.Builder
	for {
		if l.pos >= len(l.src) {
			l.errorAt(l.pos, "Unexpected end of input")
		}
		c := l.src[l.pos]
		if c == '`' {
			raw.WriteString(l.src[rawStart:l.pos])
			l.pos++
			return l.finishTemplate(start, cooked, cookedOK, raw.String(), true)
		}
		if c == '$' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '{' {
			raw.WriteString(l.src[rawStart:l.pos])
			l.pos += 2
			return l.finishTemplate(start, cooked, cookedOK, raw.String(), false)
		}
		if c == '\\' {
			l.pos++
			if l.pos < len(l.src) && l.src[l.pos] == '\r' {
				// line continuation: CR and CRLF are LF in the raw value
				raw.WriteString(l.src[rawStart:l.pos])
				raw.WriteByte('\n')
				l.pos++
				if l.pos < len(l.src) && l.src[l.pos] == '\n' {
					l.pos++
				}
				rawStart = l.pos
				continue
			}
			save := l.pos
			msg, _ := l.scanEscape(&cooked, true)
			if msg != "" {
				if cookedOK {
					l.tplErr, l.tplErrAt = msg, l.pos
				}
				cookedOK = false
				// skip the bad escape: advance one char
				l.pos = save
				if l.pos < len(l.src) {
					_, n := utf8.DecodeRuneInString(l.src[l.pos:])
					l.pos += n
				}
			}
			continue
		}
		if c == '\r' {
			// normalize CRLF and CR to LF in both cooked and raw
			raw.WriteString(l.src[rawStart:l.pos])
			raw.WriteByte('\n')
			cooked = append(cooked, '\n')
			l.pos++
			if l.pos < len(l.src) && l.src[l.pos] == '\n' {
				l.pos++
			}
			rawStart = l.pos
			continue
		}
		r, n := utf8.DecodeRuneInString(l.src[l.pos:])
		l.pos += n
		cooked = appendRune16(cooked, r)
	}
}

func (l *Lexer) finishTemplate(start int, cooked []uint16, ok bool, raw string, tail bool) Token {
	t := Token{Type: Template, Pos: start, End: l.pos, TplTail: tail, CookedOK: ok, Rare: &TokenRare{Raw: raw}}
	if ok {
		t.Value = EncodeWTF8(cooked)
	} else {
		t.Rare.Msg, t.Rare.At = l.tplErr, l.tplErrAt
	}
	return t
}

// ContinueTemplate scans the next template chunk; the lexer must be
// positioned just after the '}' that closes a substitution.
func (l *Lexer) ContinueTemplate(rbracePos int) Token {
	l.pos = rbracePos + 1
	return l.scanTemplate(rbracePos)
}

// RescanRegExp scans a regular expression literal starting at offset pos
// (which holds '/').
func (l *Lexer) RescanRegExp(pos int) Token {
	l.pos = pos + 1
	inClass := false
	for {
		if l.pos >= len(l.src) {
			l.errorAt(pos, "Invalid regular expression: missing /")
		}
		c := l.src[l.pos]
		if c == '\n' || c == '\r' {
			l.errorAt(pos, "Invalid regular expression: missing /")
		}
		if c >= utf8.RuneSelf {
			r, n := utf8.DecodeRuneInString(l.src[l.pos:])
			if r == 0x2028 || r == 0x2029 {
				l.errorAt(pos, "Invalid regular expression: missing /")
			}
			l.pos += n
			continue
		}
		if c == '\\' {
			l.pos++
			if l.pos < len(l.src) {
				r, n := utf8.DecodeRuneInString(l.src[l.pos:])
				if isLineTerminator(r) {
					l.errorAt(pos, "Invalid regular expression: missing /")
				}
				l.pos += n
			}
			continue
		}
		if c == '[' {
			inClass = true
		} else if c == ']' {
			inClass = false
		} else if c == '/' && !inClass {
			break
		}
		l.pos++
	}
	pattern := l.src[pos+1 : l.pos]
	l.pos++
	fstart := l.pos
	for {
		r, n := l.peekRune(l.pos)
		if r == '\\' {
			l.errorAt(l.pos, "Invalid regular expression flags")
		}
		if r < 0 || !IsIDPart(r) {
			break
		}
		l.pos += n
	}
	return Token{Type: RegExp, Value: pattern, Rare: &TokenRare{Raw: l.src[fstart:l.pos]}, Pos: pos, End: l.pos}
}

// EncodeWTF8 converts UTF-16 code units to a WTF-8 Go string (surrogate
// pairs are combined; lone surrogates are encoded as 3-byte sequences).
func EncodeWTF8(u []uint16) string {
	ascii := true
	for _, c := range u {
		if c >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		b := make([]byte, len(u))
		for i, c := range u {
			b[i] = byte(c)
		}
		return unsafe.String(unsafe.SliceData(b), len(b))
	}
	b := make([]byte, 0, len(u)*2)
	for i := 0; i < len(u); i++ {
		c := rune(u[i])
		if c >= 0xd800 && c <= 0xdbff && i+1 < len(u) && u[i+1] >= 0xdc00 && u[i+1] <= 0xdfff {
			c = 0x10000 + (c-0xd800)<<10 + rune(u[i+1]-0xdc00)
			i++
		}
		b = AppendWTF8(b, c)
	}
	return string(b)
}

// AppendWTF8 appends the WTF-8 encoding of code point r (which may be a
// surrogate).
func AppendWTF8(b []byte, r rune) []byte {
	if r >= 0xd800 && r <= 0xdfff {
		return append(b, byte(0xe0|r>>12), byte(0x80|(r>>6)&0x3f), byte(0x80|r&0x3f))
	}
	return utf8.AppendRune(b, r)
}

// DecodeWTF8 converts a WTF-8 (or UTF-8) string to UTF-16 code units.
// Invalid bytes are decoded as U+FFFD.
func DecodeWTF8(s string) []uint16 {
	u := make([]uint16, 0, len(s))
	for i := 0; i < len(s); {
		c := s[i]
		if c < 0x80 {
			u = append(u, uint16(c))
			i++
			continue
		}
		if c == 0xed && i+2 < len(s) && s[i+1] >= 0xa0 && s[i+1] <= 0xbf && s[i+2]&0xc0 == 0x80 {
			r := rune(c&0x0f)<<12 | rune(s[i+1]&0x3f)<<6 | rune(s[i+2]&0x3f)
			u = append(u, uint16(r))
			i += 3
			continue
		}
		r, n := utf8.DecodeRuneInString(s[i:])
		u = appendRune16(u, r)
		i += n
	}
	return u
}

// IsASCII reports whether s contains only ASCII bytes.
func IsASCII(s string) bool {
	i := 0
	for p := unsafe.Pointer(unsafe.StringData(s)); i+8 <= len(s); i += 8 {
		if *(*uint64)(unsafe.Add(p, i))&0x8080808080808080 != 0 {
			return false
		}
	}
	for ; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}
