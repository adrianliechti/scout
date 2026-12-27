package wgsl

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Error locates a compilation message in the original source. Offsets and
// lengths are in UTF-16 code units, as GPUCompilationMessage requires.
type Error struct {
	Message                      string
	Line, Column, Offset, Length int
}

func (e *Error) Error() string { return fmt.Sprintf("%d:%d: %s", e.Line, e.Column, e.Message) }

type token struct {
	text string
	pos  int // in bytes
}

func units(s string) int {
	n := 0
	for _, r := range s {
		n++
		if r > 0xffff {
			n++
		}
	}
	return n
}

func diagnostic(src string, t token, msg string) *Error {
	pre := src[:t.pos]
	line := 1 + strings.Count(pre, "\n") + strings.Count(pre, "\r") - strings.Count(pre, "\r\n")
	col := 1 + units(pre[strings.LastIndexAny(pre, "\r\n")+1:])
	return &Error{msg, line, col, units(pre), units(t.text)}
}

func digit(c byte) bool { return c >= '0' && c <= '9' }
func hex(c byte) bool   { return digit(c) || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' }

func ident(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return r == '_' || unicode.IsLetter(r)
}

func lex(s string) ([]token, error) {
	if len(s) > 1<<20 {
		return nil, diagnostic(s, token{}, "shader exceeds 1 MiB")
	}
	var out []token
	for i := 0; i < len(s); {
		start := i
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f':
			i++
			continue
		case strings.HasPrefix(s[i:], "//"):
			i += 2
			for i < len(s) && s[i] != '\n' && s[i] != '\r' {
				i++
			}
			continue
		case strings.HasPrefix(s[i:], "/*"):
			i += 2
			for n := 1; n > 0; {
				switch {
				case i >= len(s):
					return nil, diagnostic(s, token{"/*", start}, "unterminated block comment")
				case strings.HasPrefix(s[i:], "/*"):
					n++
					i += 2
				case strings.HasPrefix(s[i:], "*/"):
					n--
					i += 2
				default:
					i++
				}
			}
			continue
		case digit(c) || c == '.' && i+1 < len(s) && digit(s[i+1]):
			base16 := strings.HasPrefix(s[i:], "0x") || strings.HasPrefix(s[i:], "0X")
			isDigit := digit
			exponent := "eE"
			if base16 {
				i += 2
				isDigit = hex
				exponent = "pP"
			}
			for i < len(s) && isDigit(s[i]) {
				i++
			}
			if i < len(s) && s[i] == '.' {
				i++
				for i < len(s) && isDigit(s[i]) {
					i++
				}
			}
			if i < len(s) && strings.IndexByte(exponent, s[i]) >= 0 {
				i++
				if i < len(s) && (s[i] == '+' || s[i] == '-') {
					i++
				}
				for i < len(s) && digit(s[i]) {
					i++
				}
			}
			if i < len(s) && strings.IndexByte("fiuh", s[i]) >= 0 {
				i++
			}
		case ident(s[i:]):
			for i < len(s) {
				r, n := utf8.DecodeRuneInString(s[i:])
				if r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) {
					break
				}
				i += n
			}
		default:
			i++
			// '>' may close a template even when followed by '>' or '='.
			// Combine adjacent tokens in expressions and assignments.
			if i < len(s) {
				switch s[start : i+1] {
				case "->", "++", "--", "+=", "-=", "*=", "/=", "%=", "&=", "|=", "^=", "==", "!=", "<=", "&&", "||", "<<":
					i++
				}
			}
		}
		if len(out) >= 1<<17 {
			return nil, diagnostic(s, token{"", start}, "too many tokens")
		}
		out = append(out, token{s[start:i], start})
	}
	return append(out, token{"", len(s)}), nil
}
