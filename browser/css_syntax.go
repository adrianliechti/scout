package browser

// CSS Syntax Level 3: tokenizer and the component-value / rule parser the
// CSSOM, the cascade, media queries and @supports are built on.

import (
	"math"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

type cssTT uint8

const (
	tkEOF cssTT = iota
	tkIdent
	tkFunction
	tkAtKeyword
	tkHash
	tkString
	tkBadString
	tkURL
	tkBadURL
	tkDelim
	tkNumber
	tkPercentage
	tkDimension
	tkWhitespace
	tkCDO
	tkCDC
	tkColon
	tkSemicolon
	tkComma
	tkLBracket
	tkRBracket
	tkLParen
	tkRParen
	tkLBrace
	tkRBrace
)

type cssTk struct {
	typ    cssTT
	value  string // ident/function name/at-keyword/hash/string/url text, delim char, unit
	num    float64
	isInt  bool
	idHash bool   // hash token with type flag "id"
	repr   string // original text of a number (without unit)
}

type cssTkz struct {
	s     []rune
	pos   int
	numAt int // where the last numeric token's number starts
}

// cssPreprocess applies the input preprocessing of CSS Syntax §3.3.
func cssPreprocess(s string) []rune {
	out := make([]rune, 0, len(s))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		switch r {
		case '\r':
			if i < len(s) && s[i] == '\n' {
				i++
			}
			out = append(out, '\n')
		case '\f':
			out = append(out, '\n')
		case 0:
			out = append(out, 0xFFFD)
		default:
			out = append(out, r)
		}
	}
	return out
}

func cssTokenize(s string) []cssTk {
	t := &cssTkz{s: cssPreprocess(s)}
	var out []cssTk
	for {
		tok := t.next()
		if tok.typ == tkEOF {
			return out
		}
		out = append(out, tok)
	}
}

func (t *cssTkz) peek(k int) rune {
	if t.pos+k < len(t.s) {
		return t.s[t.pos+k]
	}
	return -1
}

func cssIsNameStart(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_' || r >= 0x80
}

func cssIsNameChar(r rune) bool {
	return cssIsNameStart(r) || r >= '0' && r <= '9' || r == '-'
}

func cssIsDigit(r rune) bool { return r >= '0' && r <= '9' }

func cssIsHex(r rune) bool {
	return r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F'
}

func cssIsSpace(r rune) bool { return r == ' ' || r == '\t' || r == '\n' }

func cssIsValidEscape(a, b rune) bool { return a == '\\' && b != '\n' && b != -1 }

func (t *cssTkz) startsIdent(a, b, c rune) bool {
	switch {
	case a == '-':
		return cssIsNameStart(b) || b == '-' || cssIsValidEscape(b, c)
	case cssIsNameStart(a):
		return true
	case a == '\\':
		return cssIsValidEscape(a, b)
	}
	return false
}

func cssIsNumberStart(a, b, c rune) bool {
	if a == '+' || a == '-' {
		return cssIsDigit(b) || b == '.' && cssIsDigit(c)
	}
	if a == '.' {
		return cssIsDigit(b)
	}
	return cssIsDigit(a)
}

func (t *cssTkz) next() cssTk {
	// comments
	for t.peek(0) == '/' && t.peek(1) == '*' {
		t.pos += 2
		for t.pos < len(t.s) && !(t.s[t.pos] == '*' && t.peek(1) == '/') {
			t.pos++
		}
		if t.pos < len(t.s) {
			t.pos += 2
		}
	}
	if t.pos >= len(t.s) {
		return cssTk{typ: tkEOF}
	}
	r := t.s[t.pos]
	switch {
	case cssIsSpace(r):
		for t.pos < len(t.s) && cssIsSpace(t.s[t.pos]) {
			t.pos++
		}
		return cssTk{typ: tkWhitespace, value: " "}
	case r == '"' || r == '\'':
		t.pos++
		return t.consumeString(r)
	case r == '#':
		if cssIsNameChar(t.peek(1)) || cssIsValidEscape(t.peek(1), t.peek(2)) {
			t.pos++
			id := t.startsIdent(t.peek(0), t.peek(1), t.peek(2))
			return cssTk{typ: tkHash, value: t.consumeName(), idHash: id}
		}
	case r == '(':
		t.pos++
		return cssTk{typ: tkLParen}
	case r == ')':
		t.pos++
		return cssTk{typ: tkRParen}
	case r == '+' || r == '.':
		if cssIsNumberStart(r, t.peek(1), t.peek(2)) {
			return t.consumeNumeric()
		}
	case r == ',':
		t.pos++
		return cssTk{typ: tkComma}
	case r == '-':
		if cssIsNumberStart(r, t.peek(1), t.peek(2)) {
			return t.consumeNumeric()
		}
		if t.peek(1) == '-' && t.peek(2) == '>' {
			t.pos += 3
			return cssTk{typ: tkCDC}
		}
		if t.startsIdent(r, t.peek(1), t.peek(2)) {
			return t.consumeIdentLike()
		}
	case r == ':':
		t.pos++
		return cssTk{typ: tkColon}
	case r == ';':
		t.pos++
		return cssTk{typ: tkSemicolon}
	case r == '<':
		if t.peek(1) == '!' && t.peek(2) == '-' && t.peek(3) == '-' {
			t.pos += 4
			return cssTk{typ: tkCDO}
		}
	case r == '@':
		if t.startsIdent(t.peek(1), t.peek(2), t.peek(3)) {
			t.pos++
			return cssTk{typ: tkAtKeyword, value: t.consumeName()}
		}
	case r == '[':
		t.pos++
		return cssTk{typ: tkLBracket}
	case r == '\\':
		if cssIsValidEscape(r, t.peek(1)) {
			return t.consumeIdentLike()
		}
	case r == ']':
		t.pos++
		return cssTk{typ: tkRBracket}
	case r == '{':
		t.pos++
		return cssTk{typ: tkLBrace}
	case r == '}':
		t.pos++
		return cssTk{typ: tkRBrace}
	case cssIsDigit(r):
		return t.consumeNumeric()
	case cssIsNameStart(r):
		return t.consumeIdentLike()
	}
	t.pos++
	return cssTk{typ: tkDelim, value: string(r)}
}

func (t *cssTkz) consumeEscape() rune {
	// the backslash is already consumed
	if t.pos >= len(t.s) {
		return 0xFFFD
	}
	r := t.s[t.pos]
	if cssIsHex(r) {
		v := 0
		n := 0
		for n < 6 && t.pos < len(t.s) && cssIsHex(t.s[t.pos]) {
			d, _ := strconv.ParseInt(string(t.s[t.pos]), 16, 32)
			v = v*16 + int(d)
			t.pos++
			n++
		}
		if t.pos < len(t.s) && cssIsSpace(t.s[t.pos]) {
			t.pos++
		}
		if v == 0 || v > 0x10FFFF || v >= 0xD800 && v <= 0xDFFF {
			return 0xFFFD
		}
		return rune(v)
	}
	t.pos++
	return r
}

func (t *cssTkz) consumeName() string {
	var sb strings.Builder
	for t.pos < len(t.s) {
		r := t.s[t.pos]
		if cssIsNameChar(r) {
			sb.WriteRune(r)
			t.pos++
			continue
		}
		if cssIsValidEscape(r, t.peek(1)) {
			t.pos++
			sb.WriteRune(t.consumeEscape())
			continue
		}
		break
	}
	return sb.String()
}

func (t *cssTkz) consumeString(quote rune) cssTk {
	var sb strings.Builder
	for {
		if t.pos >= len(t.s) {
			return cssTk{typ: tkString, value: sb.String()}
		}
		r := t.s[t.pos]
		t.pos++
		switch {
		case r == quote:
			return cssTk{typ: tkString, value: sb.String()}
		case r == '\n':
			t.pos--
			return cssTk{typ: tkBadString}
		case r == '\\':
			if t.pos >= len(t.s) {
				continue
			}
			if t.s[t.pos] == '\n' {
				t.pos++
				continue
			}
			sb.WriteRune(t.consumeEscape())
		default:
			sb.WriteRune(r)
		}
	}
}

func (t *cssTkz) consumeNumber() (float64, bool, string) {
	start := t.pos
	t.numAt = start
	isInt := true
	if r := t.peek(0); r == '+' || r == '-' {
		t.pos++
	}
	for cssIsDigit(t.peek(0)) {
		t.pos++
	}
	if t.peek(0) == '.' && cssIsDigit(t.peek(1)) {
		isInt = false
		t.pos += 2
		for cssIsDigit(t.peek(0)) {
			t.pos++
		}
	}
	if r := t.peek(0); r == 'e' || r == 'E' {
		if cssIsDigit(t.peek(1)) || (t.peek(1) == '+' || t.peek(1) == '-') && cssIsDigit(t.peek(2)) {
			isInt = false
			t.pos += 2
			for cssIsDigit(t.peek(0)) {
				t.pos++
			}
		}
	}
	repr := string(t.s[start:t.pos])
	v, err := strconv.ParseFloat(repr, 64)
	if err != nil {
		// out of range: clamp like browsers do
		if strings.HasPrefix(repr, "-") {
			v = -math.MaxFloat64
		} else {
			v = math.MaxFloat64
		}
	}
	return v, isInt, repr
}

func (t *cssTkz) consumeNumeric() cssTk {
	v, isInt, repr := t.consumeNumber()
	if t.startsIdent(t.peek(0), t.peek(1), t.peek(2)) {
		return cssTk{typ: tkDimension, num: v, isInt: isInt, repr: repr, value: t.consumeName()}
	}
	if t.peek(0) == '%' {
		t.pos++
		return cssTk{typ: tkPercentage, num: v, repr: repr}
	}
	return cssTk{typ: tkNumber, num: v, isInt: isInt, repr: repr}
}

func (t *cssTkz) consumeIdentLike() cssTk {
	name := t.consumeName()
	if t.peek(0) == '(' {
		t.pos++
		if strings.EqualFold(name, "url") {
			// a quoted url is a function token
			save := t.pos
			for cssIsSpace(t.peek(0)) && cssIsSpace(t.peek(1)) {
				t.pos++
			}
			r := t.peek(0)
			if cssIsSpace(r) {
				r = t.peek(1)
			}
			if r == '"' || r == '\'' {
				t.pos = save
				return cssTk{typ: tkFunction, value: name}
			}
			t.pos = save
			return t.consumeURL()
		}
		return cssTk{typ: tkFunction, value: name}
	}
	return cssTk{typ: tkIdent, value: name}
}

func (t *cssTkz) consumeURL() cssTk {
	var sb strings.Builder
	for cssIsSpace(t.peek(0)) {
		t.pos++
	}
	for {
		if t.pos >= len(t.s) {
			return cssTk{typ: tkURL, value: sb.String()}
		}
		r := t.s[t.pos]
		t.pos++
		switch {
		case r == ')':
			return cssTk{typ: tkURL, value: sb.String()}
		case cssIsSpace(r):
			for cssIsSpace(t.peek(0)) {
				t.pos++
			}
			if t.peek(0) == ')' {
				t.pos++
				return cssTk{typ: tkURL, value: sb.String()}
			}
			if t.peek(0) == -1 {
				return cssTk{typ: tkURL, value: sb.String()}
			}
			t.consumeBadURL()
			return cssTk{typ: tkBadURL}
		case r == '"' || r == '\'' || r == '(' || r < 0x20 && r != '\t' || r == 0x7f:
			t.consumeBadURL()
			return cssTk{typ: tkBadURL}
		case r == '\\':
			if cssIsValidEscape(r, t.peek(0)) {
				sb.WriteRune(t.consumeEscape())
			} else {
				t.consumeBadURL()
				return cssTk{typ: tkBadURL}
			}
		default:
			sb.WriteRune(r)
		}
	}
}

func (t *cssTkz) consumeBadURL() {
	for t.pos < len(t.s) {
		r := t.s[t.pos]
		t.pos++
		if r == ')' {
			return
		}
		if cssIsValidEscape(r, t.peek(0)) {
			t.consumeEscape()
		}
	}
}

// ---------------------------------------------------------------------------
// Component values

// cssValue is a component value: a preserved token, a function or a simple
// block (kind '(' '[' '{').
type cssValue struct {
	tok      cssTk
	block    rune // 0 for a token or a function
	fn       bool
	children []cssValue
}

func (v *cssValue) isToken(t cssTT) bool { return !v.fn && v.block == 0 && v.tok.typ == t }

func (v *cssValue) isIdent(name string) bool {
	return v.isToken(tkIdent) && strings.EqualFold(v.tok.value, name)
}

func (v *cssValue) isDelim(d string) bool { return v.isToken(tkDelim) && v.tok.value == d }

func (v *cssValue) isWS() bool { return v.isToken(tkWhitespace) }

type cssParser struct {
	toks []cssTk
	pos  int
}

func (p *cssParser) peek() cssTk {
	if p.pos < len(p.toks) {
		return p.toks[p.pos]
	}
	return cssTk{typ: tkEOF}
}

func (p *cssParser) nextTok() cssTk {
	t := p.peek()
	if p.pos < len(p.toks) {
		p.pos++
	}
	return t
}

func cssClosingFor(t cssTT) cssTT {
	switch t {
	case tkLParen, tkFunction:
		return tkRParen
	case tkLBracket:
		return tkRBracket
	}
	return tkRBrace
}

func cssBlockRune(t cssTT) rune {
	switch t {
	case tkLParen:
		return '('
	case tkLBracket:
		return '['
	}
	return '{'
}

// consumeComponent consumes one component value starting at the current token.
func (p *cssParser) consumeComponent() cssValue {
	t := p.nextTok()
	switch t.typ {
	case tkLParen, tkLBracket, tkLBrace:
		v := cssValue{tok: t, block: cssBlockRune(t.typ)}
		v.children = p.consumeUntil(cssClosingFor(t.typ))
		return v
	case tkFunction:
		v := cssValue{tok: t, fn: true}
		v.children = p.consumeUntil(tkRParen)
		return v
	}
	return cssValue{tok: t}
}

// consumeUntil consumes component values up to the closing token (consumed).
func (p *cssParser) consumeUntil(end cssTT) []cssValue {
	var out []cssValue
	for {
		t := p.peek()
		if t.typ == tkEOF {
			return out
		}
		if t.typ == end {
			p.pos++
			return out
		}
		out = append(out, p.consumeComponent())
	}
}

// cssParseComponents parses a whole string into component values. They are
// shared: styles ask for the same few values again and again. Callers must
// not change them (cssParseOwned returns some to change).
func cssParseComponents(s string) []cssValue {
	if len(s) > cssParsedMaxLen {
		return cssParseOwned(s)
	}
	return cssParsed.get(s)
}

// cssParsedCache keeps the component values of short strings, those asked
// for last: when a generation is full, it takes the place of the one before.
type cssParsedCache struct {
	mu       sync.Mutex
	now, old map[string][]cssValue
	verify   bool // panic when shared values were changed (tests)
}

var cssParsed cssParsedCache

const (
	cssParsedMaxLen = 256
	cssParsedCount  = 1024 // of a generation
)

func (c *cssParsedCache) get(s string) []cssValue {
	c.mu.Lock()
	vals, ok := c.now[s]
	if !ok {
		if vals, ok = c.old[s]; ok {
			c.put(s, vals)
		}
	}
	c.mu.Unlock()
	if ok {
		if c.verify && !reflect.DeepEqual(vals, cssParseOwned(s)) {
			panic("css: shared component values of " + strconv.Quote(s) + " were changed")
		}
		return vals
	}
	s = strings.Clone(s) // (not the style sheet it is of)
	vals = cssParseOwned(s)
	vals = vals[:len(vals):len(vals)]
	c.mu.Lock()
	c.put(s, vals)
	c.mu.Unlock()
	return vals
}

// put adds the values of s, with mu held.
func (c *cssParsedCache) put(s string, vals []cssValue) {
	if len(c.now) >= cssParsedCount || c.now == nil {
		c.now, c.old = make(map[string][]cssValue, cssParsedCount), c.now
	}
	c.now[s] = vals
}

// cssParseOwned parses a whole string into component values of the
// caller's own.
func cssParseOwned(s string) []cssValue {
	p := &cssParser{toks: cssTokenize(s)}
	var out []cssValue
	for p.peek().typ != tkEOF {
		out = append(out, p.consumeComponent())
	}
	return out
}

// ---------------------------------------------------------------------------
// Rules

// cssRawRule is a parsed rule before it is turned into a CSSOM rule.
type cssRawRule struct {
	at      bool
	name    string     // at-rule name, lowercased
	prelude []cssValue // prelude component values
	block   *cssBlock  // nil for a statement at-rule
	hasBody bool       // a {} block was present
	srcBody []cssValue // raw block contents (for at-rules parsed later)
}

// cssBlock is a block's contents: declarations interleaved with rules.
type cssBlock struct {
	decls []cssRawDecl
	rules []cssRawRule
	// items in order: decl runs and rules; a nested rule records the number of
	// declarations before it, so the order can be rebuilt.
	order []cssBlockItem
}

type cssBlockItem struct {
	rule bool
	idx  int
}

type cssRawDecl struct {
	name      string
	value     []cssValue
	important bool
}

func (p *cssParser) skipWS() {
	for p.peek().typ == tkWhitespace {
		p.pos++
	}
}

// consumeRuleList consumes a stylesheet's (or a grouping rule's) rules.
func (p *cssParser) consumeRuleList(top bool) []cssRawRule {
	var out []cssRawRule
	for {
		t := p.peek()
		switch t.typ {
		case tkEOF:
			return out
		case tkWhitespace:
			p.pos++
		case tkRBrace:
			if top {
				p.pos++ // a stray } is a parse error, skipped
				continue
			}
			return out
		case tkCDO, tkCDC:
			p.pos++
			if !top {
				// in a nested list, <!-- starts a qualified rule
				p.pos--
				if r, ok := p.consumeQualifiedRule(false); ok {
					out = append(out, r)
				}
			}
		case tkAtKeyword:
			out = append(out, p.consumeAtRule(false))
		default:
			if r, ok := p.consumeQualifiedRule(false); ok {
				out = append(out, r)
			}
		}
	}
}

func (p *cssParser) consumeAtRule(nested bool) cssRawRule {
	t := p.nextTok()
	r := cssRawRule{at: true, name: strings.ToLower(t.value)}
	for {
		t := p.peek()
		switch t.typ {
		case tkSemicolon:
			p.pos++
			return r
		case tkEOF:
			return r
		case tkRBrace:
			if nested {
				return r
			}
			p.pos++ // a stray } in a prelude at the top level is skipped
			r.prelude = append(r.prelude, cssValue{tok: t})
			continue
		case tkLBrace:
			p.pos++
			start := p.pos
			body := p.consumeUntil(tkRBrace)
			_ = start
			r.hasBody = true
			r.srcBody = body
			return r
		}
		r.prelude = append(r.prelude, p.consumeComponent())
	}
}

// consumeQualifiedRule consumes a style rule. ok is false when it's dropped.
func (p *cssParser) consumeQualifiedRule(nested bool) (cssRawRule, bool) {
	var r cssRawRule
	for {
		t := p.peek()
		switch t.typ {
		case tkEOF:
			return r, false
		case tkRBrace:
			if nested {
				return r, false
			}
			r.prelude = append(r.prelude, p.consumeComponent())
			continue
		case tkLBrace:
			p.pos++
			body := p.consumeUntil(tkRBrace)
			r.hasBody = true
			r.srcBody = body
			// a custom-property-looking prelude makes the rule invalid
			pre := cssTrimWS(r.prelude)
			if len(pre) > 0 && pre[0].isToken(tkIdent) && strings.HasPrefix(pre[0].tok.value, "--") {
				rest := cssTrimWS(pre[1:])
				if len(rest) > 0 && rest[0].isToken(tkColon) {
					return r, false
				}
			}
			return r, true
		}
		r.prelude = append(r.prelude, p.consumeComponent())
	}
}

// cssParseBlock parses a block's contents (declarations and nested rules).
func cssParseBlock(vals []cssValue, nestOK bool) *cssBlock {
	b := &cssBlock{}
	i := 0
	for i < len(vals) {
		v := vals[i]
		switch {
		case v.isWS() || v.isToken(tkSemicolon):
			i++
		case v.isToken(tkAtKeyword):
			// an at-rule: up to ; or a {} block
			j := i + 1
			r := cssRawRule{at: true, name: strings.ToLower(v.tok.value)}
			for j < len(vals) {
				if vals[j].isToken(tkSemicolon) {
					j++
					break
				}
				if vals[j].block == '{' {
					r.hasBody = true
					r.srcBody = vals[j].children
					j++
					break
				}
				r.prelude = append(r.prelude, vals[j])
				j++
			}
			i = j
			if nestOK {
				b.order = append(b.order, cssBlockItem{rule: true, idx: len(b.rules)})
				b.rules = append(b.rules, r)
			}
		default:
			// a declaration if it parses as one, else a nested rule
			end := i
			for end < len(vals) && !vals[end].isToken(tkSemicolon) {
				end++
			}
			if d, ok := cssParseDecl(vals[i:end]); ok && !cssDeclHasBraceBlock(vals[i:end]) {
				b.order = append(b.order, cssBlockItem{idx: len(b.decls)})
				b.decls = append(b.decls, d)
				i = end
				continue
			}
			if d, ok := cssParseDecl(vals[i:end]); ok && strings.HasPrefix(d.name, "--") {
				// a custom property may hold {} blocks
				b.order = append(b.order, cssBlockItem{idx: len(b.decls)})
				b.decls = append(b.decls, d)
				i = end
				continue
			}
			if !nestOK {
				i = end
				continue
			}
			// a nested qualified rule: prelude up to a {} block
			j := i
			var r cssRawRule
			found := false
			for j < len(vals) {
				if vals[j].block == '{' {
					r.hasBody = true
					r.srcBody = vals[j].children
					j++
					found = true
					break
				}
				if vals[j].isToken(tkSemicolon) {
					break
				}
				r.prelude = append(r.prelude, vals[j])
				j++
			}
			if !found {
				// an invalid declaration: skip to the next ;
				i = end
				continue
			}
			i = j
			b.order = append(b.order, cssBlockItem{rule: true, idx: len(b.rules)})
			b.rules = append(b.rules, r)
		}
	}
	return b
}

// cssParseDeclList parses a declaration list (a style attribute, cssText):
// nested rules are invalid and skipped up to the next top-level ;.
func cssParseDeclList(s string) []cssRawDecl {
	vals := cssParseComponents(s)
	var out []cssRawDecl
	i := 0
	for i < len(vals) {
		if vals[i].isWS() || vals[i].isToken(tkSemicolon) {
			i++
			continue
		}
		end := i
		for end < len(vals) && !vals[end].isToken(tkSemicolon) {
			end++
		}
		if d, ok := cssParseDecl(vals[i:end]); ok {
			if strings.HasPrefix(d.name, "--") || !cssDeclHasBraceBlock(vals[i:end]) {
				out = append(out, d)
			}
		}
		i = end
	}
	return out
}

func cssDeclHasBraceBlock(vals []cssValue) bool {
	for _, v := range vals {
		if v.block == '{' {
			return true
		}
	}
	return false
}

func cssTrimWS(vals []cssValue) []cssValue {
	for len(vals) > 0 && vals[0].isWS() {
		vals = vals[1:]
	}
	for len(vals) > 0 && vals[len(vals)-1].isWS() {
		vals = vals[:len(vals)-1]
	}
	return vals[:len(vals):len(vals)] // (appending copies: see cssParseComponents)
}

// cssParseDecl parses `name: value [!important]`.
func cssParseDecl(vals []cssValue) (cssRawDecl, bool) {
	vals = cssTrimWS(vals)
	if len(vals) < 2 || !vals[0].isToken(tkIdent) {
		return cssRawDecl{}, false
	}
	d := cssRawDecl{name: vals[0].tok.value}
	rest := cssTrimWS(vals[1:])
	if len(rest) == 0 || !rest[0].isToken(tkColon) {
		return cssRawDecl{}, false
	}
	rest = cssTrimWS(rest[1:])
	// !important
	if n := len(rest); n >= 2 && rest[n-1].isToken(tkIdent) && strings.EqualFold(rest[n-1].tok.value, "important") {
		k := n - 2
		for k >= 0 && rest[k].isWS() {
			k--
		}
		if k >= 0 && rest[k].isDelim("!") {
			d.important = true
			rest = cssTrimWS(rest[:k])
		}
	}
	if !strings.HasPrefix(d.name, "--") {
		d.name = strings.ToLower(d.name)
	}
	d.value = rest
	return d, true
}

// ---------------------------------------------------------------------------
// Serialization of component values

func cssSerializeValues(vals []cssValue) string {
	var sb strings.Builder
	cssWriteValues(&sb, vals, false)
	return sb.String()
}

// cssWriteValues writes component values, collapsing whitespace.
func cssWriteValues(sb *strings.Builder, vals []cssValue, raw bool) {
	pendingSpace := false
	for i := range vals {
		v := &vals[i]
		if v.isWS() {
			pendingSpace = sb.Len() > 0
			continue
		}
		if v.isToken(tkComma) {
			sb.WriteString(",")
			pendingSpace = true
			continue
		}
		if pendingSpace {
			s := sb.String()
			if !strings.HasSuffix(s, "(") && !strings.HasSuffix(s, " ") {
				sb.WriteByte(' ')
			}
			pendingSpace = false
		}
		cssWriteValue(sb, v)
	}
}

func cssWriteValue(sb *strings.Builder, v *cssValue) {
	if v.fn {
		sb.WriteString(cssEscapeIdent(v.tok.value))
		sb.WriteByte('(')
		cssWriteValues(sb, cssTrimWS(v.children), false)
		sb.WriteByte(')')
		return
	}
	switch v.block {
	case '(':
		sb.WriteByte('(')
		cssWriteValues(sb, cssTrimWS(v.children), false)
		sb.WriteByte(')')
		return
	case '[':
		sb.WriteByte('[')
		cssWriteValues(sb, cssTrimWS(v.children), false)
		sb.WriteByte(']')
		return
	case '{':
		sb.WriteByte('{')
		cssWriteValues(sb, cssTrimWS(v.children), false)
		sb.WriteByte('}')
		return
	}
	sb.WriteString(cssTokenString(v.tok))
}

// cssNumberString formats a number of the text scout stores and computes
// with: the shortest text that reads back as the same double, never with an
// exponent. Chrome keeps full doubles too and rounds only where it
// serializes a value for a script; cssRoundNumbers does that here.
func cssNumberString(f float64) string {
	if math.IsInf(f, 0) || math.IsNaN(f) {
		return "0"
	}
	if f == math.Trunc(f) && math.Abs(f) < 1e15 {
		return strconv.FormatInt(int64(f), 10)
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// cssNumberRounded formats a number as Chrome serializes it: six
// significant digits (66.666667 is 66.6667), but no exponent: six decimals
// then.
func cssNumberRounded(f float64) string {
	if math.IsInf(f, 0) || math.IsNaN(f) {
		return "0"
	}
	if f == math.Trunc(f) && math.Abs(f) < 1e15 {
		return strconv.FormatInt(int64(f), 10)
	}
	s := strconv.FormatFloat(f, 'g', 6, 64)
	if strings.ContainsRune(s, 'e') {
		s = strconv.FormatFloat(f, 'f', 6, 64)
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	if s == "-0" {
		s = "0"
	}
	return s
}

// cssRoundNumbers rewrites the numbers of a value's text as a script reads
// them, six significant digits: the text of what getPropertyValue, cssText
// and getComputedStyle return. Only numbers written as cssNumberString
// writes them (cssNumberRounded) or as cssCalcNumber writes them in math
// functions (cssCalcNumberRounded) change, so text kept as written
// (unicode-range's U+0025-00FF) stays. The two differ only in the form
// cssCalcNumber gives large and small numbers, with an exponent.
func cssRoundNumbers(s string) string {
	if !cssHasLongNumber(s) {
		return s
	}
	t := &cssTkz{s: cssPreprocess(s)}
	var sb strings.Builder
	last := 0
	for {
		tok := t.next()
		if tok.typ == tkEOF {
			break
		}
		if tok.typ != tkNumber && tok.typ != tkPercentage && tok.typ != tkDimension {
			continue
		}
		var r string
		switch tok.repr {
		case cssNumberString(tok.num):
			r = cssNumberRounded(tok.num)
		case cssCalcNumber(tok.num):
			r = cssCalcNumberRounded(tok.num)
		default:
			continue
		}
		if r == tok.repr {
			continue
		}
		sb.WriteString(string(t.s[last:t.numAt]))
		sb.WriteString(r)
		last = t.numAt + len(tok.repr)
	}
	if last == 0 {
		return s
	}
	sb.WriteString(string(t.s[last:]))
	return sb.String()
}

// cssHasLongNumber reports whether s has a number of seven digits or more,
// the only ones cssRoundNumbers may change.
func cssHasLongNumber(s string) bool {
	n := 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c >= '0' && c <= '9':
			if n++; n >= 7 {
				return true
			}
		case c != '.':
			n = 0
		}
	}
	return false
}

// cssExposedValue is the text a script reads of a property's value: numbers
// rounded as Chrome serializes them, except in a custom property's value,
// which reads back as written.
func cssExposedValue(name, v string) string {
	if strings.HasPrefix(name, "--") {
		return v
	}
	return cssRoundNumbers(v)
}

func cssTokenString(t cssTk) string {
	switch t.typ {
	case tkIdent:
		return cssEscapeIdent(t.value)
	case tkFunction:
		return cssEscapeIdent(t.value) + "("
	case tkAtKeyword:
		return "@" + cssEscapeIdent(t.value)
	case tkHash:
		return "#" + cssEscapeName(t.value)
	case tkString:
		return cssQuoteString(t.value)
	case tkURL:
		return "url(" + cssQuoteString(t.value) + ")"
	case tkBadURL:
		return "url()"
	case tkDelim:
		return t.value
	case tkNumber:
		return cssNumberString(t.num)
	case tkPercentage:
		return cssNumberString(t.num) + "%"
	case tkDimension:
		return cssNumberString(t.num) + cssEscapeName(t.value)
	case tkWhitespace:
		return " "
	case tkCDO:
		return "<!--"
	case tkCDC:
		return "-->"
	case tkColon:
		return ":"
	case tkSemicolon:
		return ";"
	case tkComma:
		return ","
	case tkLBracket:
		return "["
	case tkRBracket:
		return "]"
	case tkLParen:
		return "("
	case tkRParen:
		return ")"
	case tkLBrace:
		return "{"
	case tkRBrace:
		return "}"
	}
	return ""
}

func cssQuoteString(s string) string {
	var sb strings.Builder
	sb.WriteByte('"')
	for _, r := range s {
		switch {
		case r == 0:
			sb.WriteRune(0xFFFD)
		case r < 0x20 || r == 0x7f:
			sb.WriteString("\\" + strconv.FormatInt(int64(r), 16) + " ")
		case r == '"' || r == '\\':
			sb.WriteByte('\\')
			sb.WriteRune(r)
		default:
			sb.WriteRune(r)
		}
	}
	sb.WriteByte('"')
	return sb.String()
}

// cssEscapeIdent serializes an identifier (CSSOM §2.1).
func cssEscapeIdent(s string) string {
	simple := true
	for i, r := range s {
		if !(cssIsNameChar(r)) || i == 0 && cssIsDigit(r) {
			simple = false
			break
		}
	}
	if simple && s != "-" && !(len(s) > 1 && s[0] == '-' && cssIsDigit(rune(s[1]))) {
		return s
	}
	var sb strings.Builder
	rs := []rune(s)
	for i, r := range rs {
		switch {
		case r == 0:
			sb.WriteRune(0xFFFD)
		case r >= 1 && r <= 0x1f || r == 0x7f:
			sb.WriteString("\\" + strconv.FormatInt(int64(r), 16) + " ")
		case i == 0 && cssIsDigit(r), i == 1 && cssIsDigit(r) && rs[0] == '-':
			sb.WriteString("\\" + strconv.FormatInt(int64(r), 16) + " ")
		case i == 0 && r == '-' && len(rs) == 1:
			sb.WriteString("\\-")
		case cssIsNameChar(r):
			sb.WriteRune(r)
		default:
			sb.WriteByte('\\')
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

func cssEscapeName(s string) string {
	var sb strings.Builder
	for _, r := range s {
		if cssIsNameChar(r) {
			sb.WriteRune(r)
		} else if r < 0x20 || r == 0x7f {
			sb.WriteString("\\" + strconv.FormatInt(int64(r), 16) + " ")
		} else {
			sb.WriteByte('\\')
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

// cssSplitTopLevel splits component values at top-level commas.
func cssSplitCommas(vals []cssValue) [][]cssValue {
	var out [][]cssValue
	start := 0
	for i := range vals {
		if vals[i].isToken(tkComma) {
			out = append(out, vals[start:i:i])
			start = i + 1
		}
	}
	return append(out, vals[start:len(vals):len(vals)])
}

// cssSplitSpaces splits component values at top-level whitespace.
func cssSplitSpaces(vals []cssValue) [][]cssValue {
	var out [][]cssValue
	var cur []cssValue
	for _, v := range vals {
		if v.isWS() {
			if len(cur) > 0 {
				out = append(out, cur)
				cur = nil
			}
			continue
		}
		cur = append(cur, v)
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// cssWordLike reports whether a component value is a word of a property
// value: a function, a ( or [ block, or a token that whitespace normally
// separates from the next word.
func cssWordLike(v *cssValue) bool {
	if v.fn || v.block == '(' || v.block == '[' {
		return true
	}
	switch v.tok.typ {
	case tkIdent, tkNumber, tkPercentage, tkDimension, tkHash, tkString, tkURL:
		return true // (a block's token is its opening one)
	}
	return false
}

var cssSpace = cssValue{tok: cssTk{typ: tkWhitespace, value: " "}}

// cssSeparate puts whitespace between adjacent words, at every depth.
// Minified CSS leaves it out where the tokenizer doesn't need it
// ("var(--w)solid", "minmax(0,1fr)max(...)", "1fr[b]", `"a""b"`): they
// are distinct component values all the same (css-syntax-3), which the
// consumers splitting at whitespace must see and Chrome serializes
// spaced. It allocates only when it inserts.
func cssSeparate(vals []cssValue) []cssValue {
	var out []cssValue
	for i := range vals {
		v := vals[i]
		changed := false
		if v.fn || v.block != 0 {
			if ch := cssSeparate(v.children); len(ch) != len(v.children) {
				v.children, changed = ch, true
			}
		}
		space := i > 0 && cssWordLike(&vals[i-1]) && cssWordLike(&v)
		if out == nil && (changed || space) {
			out = append(make([]cssValue, 0, len(vals)+2), vals[:i]...)
		}
		if space {
			out = append(out, cssSpace)
		}
		if out != nil {
			out = append(out, v)
		}
	}
	if out == nil {
		return vals
	}
	return out
}

// cssRawText reconstructs source text of component values (for preludes
// whose original spelling is kept, like @supports conditions).
func cssRawText(vals []cssValue) string {
	var sb strings.Builder
	var write func(vs []cssValue)
	write = func(vs []cssValue) {
		for i := range vs {
			v := &vs[i]
			if v.fn {
				sb.WriteString(cssEscapeIdent(v.tok.value))
				sb.WriteByte('(')
				write(v.children)
				sb.WriteByte(')')
				continue
			}
			switch v.block {
			case '(':
				sb.WriteByte('(')
				write(v.children)
				sb.WriteByte(')')
				continue
			case '[':
				sb.WriteByte('[')
				write(v.children)
				sb.WriteByte(']')
				continue
			case '{':
				sb.WriteByte('{')
				write(v.children)
				sb.WriteByte('}')
				continue
			}
			if v.tok.typ == tkNumber || v.tok.typ == tkPercentage || v.tok.typ == tkDimension {
				s := v.tok.repr
				if v.tok.typ == tkPercentage {
					s += "%"
				} else if v.tok.typ == tkDimension {
					s += cssEscapeName(v.tok.value)
				}
				sb.WriteString(s)
				continue
			}
			sb.WriteString(cssTokenString(v.tok))
		}
	}
	write(vals)
	return sb.String()
}
