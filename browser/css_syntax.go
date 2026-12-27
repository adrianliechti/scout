package browser

// CSS Syntax Level 3: tokenizer and the component-value / rule parser the
// CSSOM, the cascade, media queries and @supports are built on.

import (
	"cmp"
	"iter"
	"math"
	"reflect"
	"slices"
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
	typ           cssTT
	isInt, idHash bool // integer number, hash token with type flag "id"
	num           float64
	value         string // ident/function name/at-keyword/hash/string/url text, delim char, unit
	repr          string // original text of a number (without unit)
}

type cssTkz struct {
	s     string
	pos   int
	numAt int        // byte offset of the last numeric token, for cssRoundNumbers
	buf   []cssValue // components of the rule being read, outermost first
}

// cssPreprocess applies the input preprocessing of CSS Syntax §3.3. Most
// input can be tokenized in place, with names and numbers slicing it.
func cssPreprocess(s string) string {
	if !strings.ContainsAny(s, "\r\f\x00") && utf8.ValidString(s) {
		return s
	}
	var out strings.Builder
	out.Grow(len(s))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		switch r {
		case '\r':
			if i < len(s) && s[i] == '\n' {
				i++
			}
			r = '\n'
		case '\f':
			r = '\n'
		case 0:
			r = utf8.RuneError
		}
		out.WriteRune(r)
	}
	return out.String()
}

// All the token boundaries are ASCII. The bytes of a non-ASCII code
// point are all name characters, copied together, even in lookahead.
// Only an escape needs to consume a single code point.
func (t *cssTkz) peek(k int) rune {
	if t.pos+k < len(t.s) {
		return rune(t.s[t.pos+k])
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

// At EOF a final backslash escapes the replacement character (CSS Syntax §4.3.8).
func cssIsValidEscape(a, b rune) bool { return a == '\\' && b != '\n' }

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
	r := rune(t.s[t.pos])
	switch {
	case cssIsSpace(r):
		for t.pos < len(t.s) && cssIsSpace(rune(t.s[t.pos])) {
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
	return cssTk{typ: tkDelim, value: t.s[t.pos-1 : t.pos]}
}

func (t *cssTkz) consumeEscape() rune {
	// the backslash is already consumed
	if t.pos >= len(t.s) {
		return 0xFFFD
	}
	r := rune(t.s[t.pos])
	if cssIsHex(r) {
		v := 0
		n := 0
		for n < 6 && t.pos < len(t.s) && cssIsHex(rune(t.s[t.pos])) {
			d := t.s[t.pos]
			if d <= '9' {
				v = v*16 + int(d-'0')
			} else {
				v = v*16 + int((d|0x20)-'a') + 10
			}
			t.pos++
			n++
		}
		if t.pos < len(t.s) && cssIsSpace(rune(t.s[t.pos])) {
			t.pos++
		}
		if v == 0 || v > 0x10FFFF || v >= 0xD800 && v <= 0xDFFF {
			return 0xFFFD
		}
		return rune(v)
	}
	r, n := utf8.DecodeRuneInString(t.s[t.pos:])
	t.pos += n
	return r
}

// text joins the unescaped tail to any escaped parts.
func (t *cssTkz) text(sb *strings.Builder, start, end int) string {
	if sb.Len() == 0 {
		return t.s[start:end]
	}
	sb.WriteString(t.s[start:end])
	return sb.String()
}

func (t *cssTkz) consumeName() string {
	var sb strings.Builder
	start := t.pos
	for t.pos < len(t.s) {
		r := rune(t.s[t.pos])
		if cssIsNameChar(r) {
			t.pos++
			continue
		}
		if !cssIsValidEscape(r, t.peek(1)) {
			break
		}
		sb.WriteString(t.s[start:t.pos])
		t.pos++
		sb.WriteRune(t.consumeEscape())
		start = t.pos
	}
	return t.text(&sb, start, t.pos)
}

func (t *cssTkz) consumeString(quote rune) cssTk {
	var sb strings.Builder
	start := t.pos
	for t.pos < len(t.s) {
		r := rune(t.s[t.pos])
		t.pos++
		switch r {
		case quote:
			return cssTk{typ: tkString, value: t.text(&sb, start, t.pos-1)}
		case '\n':
			t.pos--
			return cssTk{typ: tkBadString}
		case '\\':
			sb.WriteString(t.s[start : t.pos-1])
			if t.pos < len(t.s) {
				if t.s[t.pos] == '\n' {
					t.pos++
				} else {
					sb.WriteRune(t.consumeEscape())
				}
			}
			start = t.pos
		}
	}
	return cssTk{typ: tkString, value: t.text(&sb, start, t.pos)}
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
	repr := t.s[start:t.pos]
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
	start := t.pos
	for t.pos < len(t.s) {
		r := rune(t.s[t.pos])
		t.pos++
		switch {
		case r == ')':
			return cssTk{typ: tkURL, value: t.text(&sb, start, t.pos-1)}
		case cssIsSpace(r):
			end := t.pos - 1
			for cssIsSpace(t.peek(0)) {
				t.pos++
			}
			if t.peek(0) == ')' {
				t.pos++
			} else if t.pos < len(t.s) {
				t.consumeBadURL()
				return cssTk{typ: tkBadURL}
			}
			return cssTk{typ: tkURL, value: t.text(&sb, start, end)}
		case r == '"' || r == '\'' || r == '(' || r < 0x20 && r != '\t' || r == 0x7f:
			t.consumeBadURL()
			return cssTk{typ: tkBadURL}
		case r == '\\':
			if !cssIsValidEscape(r, t.peek(0)) {
				t.consumeBadURL()
				return cssTk{typ: tkBadURL}
			}
			sb.WriteString(t.s[start : t.pos-1])
			sb.WriteRune(t.consumeEscape())
			start = t.pos
		}
	}
	return cssTk{typ: tkURL, value: t.text(&sb, start, t.pos)}
}

func (t *cssTkz) consumeBadURL() {
	for t.pos < len(t.s) {
		r := rune(t.s[t.pos])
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

// component takes the rest of the component value starting with tok.
// A sheet never needs a second copy of its tokens to build its blocks.
func (t *cssTkz) component(tok cssTk) cssValue {
	v := cssValue{tok: tok}
	switch tok.typ {
	case tkLParen, tkLBracket, tkLBrace:
		v.block = cssBlockRune(tok.typ)
		v.children = t.consumeUntil(cssClosingFor(tok.typ))
	case tkFunction:
		v.fn = true
		v.children = t.consumeUntil(tkRParen)
	}
	return v
}

// take copies out a finished block or prelude. All nesting levels and all
// rules of a sheet grow the same buffer, keeping just the values they need.
func (t *cssTkz) take(start int) []cssValue {
	if start == len(t.buf) {
		return nil
	}
	out := slices.Clone(t.buf[start:])
	clear(t.buf[start:])
	t.buf = t.buf[:start]
	return out
}

// borrow returns a view valid until the next write. A sheet immediately
// builds each rule from its prelude and body. Functions and nested blocks
// (e.g. selector arguments kept by the CSSOM) still own their children.
func (t *cssTkz) borrow(start int) []cssValue {
	out := t.buf[start:len(t.buf):len(t.buf)]
	t.buf = t.buf[:start]
	return out
}

// readUntil appends component values and consumes the closing token.
func (t *cssTkz) readUntil(end cssTT) {
	for {
		tok := t.next()
		if tok.typ == tkEOF || tok.typ == end {
			return
		}
		v := t.component(tok)
		t.buf = append(t.buf, v)
	}
}

func (t *cssTkz) consumeUntil(end cssTT) []cssValue {
	start := len(t.buf)
	t.readUntil(end)
	return t.take(start)
}

// cssParseComponents parses a whole string into component values. They are
// shared: styles ask for the same few values again and again. Callers must
// not change them (cssParseOwned returns some to change).
func cssParseComponents(s string) []cssValue {
	switch {
	case len(s) <= cssParsedMaxLen:
		return cssParsed.get(s)
	case len(s) <= cssParsedLongLen:
		return cssParsedLong.get(s)
	}
	return cssParseOwned(s)
}

// cssParsedCache keeps the component values of short strings, those asked
// for last: when a generation is full, it takes the place of the one before.
type cssParsedCache struct {
	mu       sync.Mutex
	now, old map[string][]cssValue
	count    int  // of a generation (0: cssParsedCount)
	verify   bool // panic when shared values were changed (tests)
}

// Animations of a long value, such as a list of gradients, ask for it in
// each frame. Those get few entries of their own.
var (
	cssParsed     cssParsedCache
	cssParsedLong = cssParsedCache{count: 32}
)

const (
	cssParsedMaxLen  = 256
	cssParsedLongLen = 4096
	cssParsedCount   = 1024 // of a generation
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
	if n := cmp.Or(c.count, cssParsedCount); len(c.now) >= n || c.now == nil {
		c.now, c.old = make(map[string][]cssValue, n), c.now
	}
	c.now[s] = vals
}

var cssValueBuffers = sync.Pool{New: func() any { return new([]cssValue) }}

// cssParseOwned gives the caller its own values at every nesting level.
// In particular, a single rgb() token need not keep the whole buffer
// that was grown to parse its arguments.
func cssParseOwned(s string) []cssValue {
	buf := cssValueBuffers.Get().(*[]cssValue)
	t := cssTkz{s: cssPreprocess(s), buf: *buf}
	t.readUntil(tkEOF)
	// A single function may have hundreds of children. Its children
	// already own their storage; don't let a short result pin the
	// scratch space that held them. Transfer a large, well-filled
	// top-level buffer intact and bound what we return to the pool.
	var values []cssValue
	if len(t.buf) > 128 && len(t.buf) >= cap(t.buf)/2 {
		values = t.buf
		*buf = nil
	} else {
		values = t.take(0)
		if cap(t.buf) > 1024 {
			t.buf = nil
		}
		*buf = t.buf
	}
	cssValueBuffers.Put(buf)
	return values
}

// ---------------------------------------------------------------------------
// Rules

// cssRawRule is a parsed rule before it is turned into a CSSOM rule.
type cssRawRule struct {
	at      bool
	name    string     // at-rule name, lowercased
	prelude []cssValue // prelude component values
	hasBody bool       // a {} block was present
	srcBody []cssValue // raw block contents (for at-rules parsed later)
	group   *cssParser // a sheet's unread group, just past the opening brace
}

// A rejected group still consumes its body. Use tokens so braces in
// strings, comments and functions do not end the group.
func (r *cssRawRule) skipGroup() {
	if r.group == nil {
		return
	}
	ends := []cssTT{tkRBrace}
	for len(ends) != 0 {
		t := r.group.t.next().typ
		switch t {
		case tkEOF:
			return
		case tkFunction, tkLParen, tkLBracket, tkLBrace:
			ends = append(ends, cssClosingFor(t))
		case ends[len(ends)-1]:
			ends = ends[:len(ends)-1]
		}
	}
}

type cssRawDecl struct {
	name      string
	value     []cssValue
	important bool
}

// cssParser reads one rule at a time from a sheet or a grouping rule.
// A group in a style rule can mix declarations and rules. It is parsed
// from component values, with complete blocks already in vals.
type cssParser struct {
	t      cssTkz
	vals   []cssValue
	borrow bool // nextRule's result is consumed before asking for another
	closed bool // a group ended in the middle of a prelude
}

func (p *cssParser) next() cssValue {
	if len(p.vals) != 0 {
		v := p.vals[0]
		p.vals = p.vals[1:]
		return v
	}
	tok := p.t.next()
	if p.borrow && tok.typ == tkLBrace {
		return cssValue{tok: tok, block: '{'} // consumeRule decides how to read it
	}
	return p.t.component(tok)
}

func (p *cssParser) nextRule(top bool) (cssRawRule, bool) {
	for {
		if p.closed {
			p.closed = false
			return cssRawRule{}, false
		}
		v := p.next()
		switch v.tok.typ {
		case tkEOF:
			return cssRawRule{}, false
		case tkWhitespace:
			continue
		case tkRBrace:
			if top {
				continue // a stray } is a parse error, skipped
			}
			return cssRawRule{}, false
		case tkCDO, tkCDC:
			if top {
				continue
			}
		}
		if r, ok := p.consumeRule(v, !top); ok {
			return r, true
		}
	}
}

// consumeRule reads an at-rule or a qualified rule beginning with v.
func (p *cssParser) consumeRule(v cssValue, inGroup bool) (cssRawRule, bool) {
	var r cssRawRule
	if v.isToken(tkAtKeyword) {
		r.at, r.name = true, strings.ToLower(v.tok.value)
		v = p.next()
	}
	for v.block != '{' && !v.isToken(tkEOF) && !(r.at && v.isToken(tkSemicolon)) {
		if inGroup && v.isToken(tkRBrace) {
			p.closed = true
			break
		}
		p.t.buf = append(p.t.buf, v)
		v = p.next()
	}
	if v.block == '{' && p.borrow && p.t.s != "" {
		switch r.name {
		case "media", "supports", "container", "layer", "starting-style":
			// The prelude is consumed before parsing any child. Reuse
			// the token buffer even if one group contains the whole sheet.
			r.group = p
		default:
			start := len(p.t.buf)
			p.t.readUntil(tkRBrace)
			v.children = p.t.borrow(start)
		}
	}
	if p.borrow {
		r.prelude = p.t.borrow(0)
	} else {
		r.prelude = p.t.take(0)
	}
	if v.block != '{' {
		return r, r.at
	}
	r.hasBody, r.srcBody = true, v.children
	// A custom-property-looking prelude makes a qualified rule invalid.
	if !r.at {
		pre := cssTrimWS(r.prelude)
		if len(pre) > 0 && pre[0].isToken(tkIdent) && strings.HasPrefix(pre[0].tok.value, "--") {
			if rest := cssTrimWS(pre[1:]); len(rest) > 0 && rest[0].isToken(tkColon) {
				return r, false
			}
		}
	}
	return r, true
}

// cssParseBlock yields a block's declarations and nested rules in source
// order. A nil rule means a declaration. The caller builds the CSSOM as
// it goes, without separate lists of declarations, rules and their order.
func cssParseBlock(vals []cssValue, nestOK bool) iter.Seq2[cssRawDecl, *cssRawRule] {
	return func(yield func(cssRawDecl, *cssRawRule) bool) {
		for i := 0; i < len(vals); {
			v := &vals[i]
			if v.isWS() || v.isToken(tkSemicolon) {
				i++
				continue
			}
			j := i
			for j < len(vals) && !vals[j].isToken(tkSemicolon) && vals[j].block != '{' {
				j++
			}
			body := j < len(vals) && vals[j].block == '{'
			at := v.isToken(tkAtKeyword)
			if !at {
				// Only custom properties can contain a brace block.
				custom := v.isToken(tkIdent) && strings.HasPrefix(v.tok.value, "--")
				if !body || custom || !nestOK {
					end := j
					for end < len(vals) && !vals[end].isToken(tkSemicolon) {
						end++
					}
					if !body || custom {
						if d, ok := cssParseDecl(vals[i:end]); ok {
							if !yield(d, nil) {
								return
							}
							i = end + 1
							continue
						}
					}
					if !body || !nestOK {
						i = end + 1
						continue
					}
				}
			}
			if nestOK {
				r := cssRawRule{at: at, hasBody: body}
				if at {
					r.name = strings.ToLower(v.tok.value)
					i++
				}
				r.prelude = vals[i:j:j]
				if body {
					r.srcBody = vals[j].children
				}
				if !yield(cssRawDecl{}, &r) {
					return
				}
			}
			i = j + 1
		}
	}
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
		sb.WriteString(t.s[last:t.numAt])
		sb.WriteString(r)
		last = t.numAt + len(tok.repr)
	}
	if last == 0 {
		return s
	}
	sb.WriteString(t.s[last:])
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
	sb.Grow(len(s) + 2)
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

// cssSplitSeq yields top-level parts without allocating a list of
// slices. Whitespace separates words; commas preserve empty entries
// (including a final empty entry) so invalid lists are still rejected.
func cssSplitSeq(vals []cssValue, separator cssTT) iter.Seq2[int, []cssValue] {
	return func(yield func(int, []cssValue) bool) {
		start, n := 0, 0
		for i := range vals {
			if !vals[i].isToken(separator) {
				continue
			}
			if separator == tkComma || i > start {
				if !yield(n, vals[start:i:i]) {
					return
				}
				n++
			}
			start = i + 1
		}
		if separator == tkComma || start < len(vals) {
			yield(n, vals[start:len(vals):len(vals)])
		}
	}
}

func cssSplitCommas(vals []cssValue) [][]cssValue {
	var parts [][]cssValue
	for _, p := range cssSplitSeq(vals, tkComma) {
		parts = append(parts, p)
	}
	return parts
}

func cssSplitSpaces(vals []cssValue) [][]cssValue {
	var parts [][]cssValue
	for _, p := range cssSplitSeq(vals, tkWhitespace) {
		parts = append(parts, p)
	}
	return parts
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
