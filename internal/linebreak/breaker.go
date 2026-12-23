package linebreak

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/adrianliechti/scout/internal/grapheme"
)

// Mode is how CSS has text broken: word-break, line-break and what the
// language of the text changes.
type Mode uint8

const (
	BreakAll Mode = 1 << iota // word-break: break-all
	KeepAll                   // word-break: keep-all
	Anywhere                  // line-break: anywhere
	Loose                     // line-break: loose
	Strict                    // line-break: strict: no line begins with small kana
	Chinese                   // the rules of Chinese and Japanese (ICU's _cj)
)

// Object is the character that stands for an object in the text.
const Object = '\ufffc'

// Breaker finds the breaks of a text as Chrome does: after spaces always,
// between two ASCII characters by a table of its own (which breaks no URL
// at its slashes, but at its question mark), else by the rules of State,
// two characters of Latin-1 taken alone.
// The zero Breaker is the start of a text.
type Breaker struct {
	uni     State
	p2, p   rune // the last two characters, 0 before the text's start
	cluster int  // Anywhere: how much of p's character is to come
}

// The ASCII characters lines break between: any of the first string of a
// pair with any of the second.
var asciiTable = newTable(
	"!\"#%&)*+,.:;=>\\]|}~", "(<[{",
	"-", "\"#%&'(*+-<=>@ABCDEFGHIJKLMNOPQRSTUVWXYZ[\\^_`abcdefghijklmnopqrstuvwxyz{|~",
	"?", "#$%&(*+-0123456789<=>@ABCDEFGHIJKLMNOPQRSTUVWXYZ[\\^_`abcdefghijklmnopqrstuvwxyz{|~",
)

func newTable(pairs ...string) (t [128][2]uint64) {
	for i := 0; i < len(pairs); i += 2 {
		for _, a := range pairs[i] {
			for _, b := range pairs[i+1] {
				t[a][b>>6] |= 1 << (b & 63)
			}
		}
	}
	return t
}

// The classes word-break: break-all also breaks between: one of the first
// column with one of the second.
var breakAll = [none]set{
	al: of(al, hl, hy, nu, op, pr),
	hl: of(al, hl, hy, nu, op, pr),
	nu: of(al, hl, hy, nu, op, pr),
	sy: of(al, hl, hy, nu, op, pr),
	cl: of(al, hl, hy, nu, pr),
	cp: of(al, hl, hy, nu, pr),
	ex: of(al, hl, hy, nu, pr, po),
	po: of(al, hl, hy, nu, pr, po),
	is: of(al, hl, hy, nu),
	hy: of(nu, po),
	pr: of(po),
	ba: of(hy),
	sa: of(al, nu, sa),
}

func isSpace(c rune) bool { return c == ' ' || c == '\t' || c == '\n' }
func isDigit(c rune) bool { return c >= '0' && c <= '9' }
func isAlnum(c rune) bool { return isDigit(c) || c|0x20 >= 'a' && c|0x20 <= 'z' }

// Next adds a character to the text and reports whether a line may be
// broken before it; rest is the text after it.
func (b *Breaker) Next(c rune, rest string, m Mode) bool {
	p2, p := b.p2, b.p
	if p < 0x7f && c < 0x7f && m&^(Loose|Strict|Chinese) == 0 {
		b.p2, b.p = p, c
		b.uni.next(property(c), rest)
		switch {
		case p == 0, isSpace(c):
			return false
		case isSpace(p):
			return true
		}
		return ascii(p2, p, c)
	}
	b.p2, b.p = p, c
	last := b.uni.last
	uni := b.uni.next(m.property(c, last), rest) || m.loosens(c, last)
	if p < 0x100 && c < 0x100 && p != '-' {
		// (for two characters of Latin-1 what is before them doesn't count,
		// as in "1.°", which the rule for numbers would keep together)
		var pair State
		pair.next(m.property(p, none), "")
		uni = pair.next(m.property(c, pair.last), "")
	}
	if m&Anywhere != 0 {
		if b.cluster > 0 {
			b.cluster -= utf8.RuneLen(c)
			return false
		}
		n := utf8.RuneLen(c)
		b.cluster = grapheme.Next(string(c)+rest[:min(len(rest), 64)]) - n
	}
	switch {
	case p == 0, isSpace(c):
		return false
	case isSpace(p):
		return true
	case p < 0x7f && c < 0x7f && ascii(p2, p, c):
		return true
	case m&Anywhere != 0, c >= 0xe40 && c <= 0x17b3 && syllable(p, c, rest):
		return true
	case m&BreakAll != 0 && breakAll[plain(p, last)].has(plain(c, property(c)&classMask)) &&
		!(of(cm, zwj).has(property(p)&classMask) && (p2 == 0 || isSpace(p2))): // (a mark without a base)
		return true
	case m&KeepAll != 0:
		base := p
		if unicode.IsMark(p) {
			base = p2
		}
		if word(base) && word(c) {
			return false
		}
	}
	return uni && (p >= 0x7f || c >= 0x7f)
}

// ascii reports a break between ASCII characters p and c, p2 before them.
func ascii(p2, p, c rune) bool {
	if p == '-' && isDigit(c) {
		return isAlnum(p2) // (else it is a minus sign)
	}
	return asciiTable[p][c>>6]>>(c&63)&1 != 0
}

// syllable reports whether c, with rest after it, starts a syllable after p
// in a script that sets no spaces between words (class SA). ICU finds the
// words in dictionaries; this breaks some of them, but its lines are about
// as long. In Thai and Lao only the syllables that start with a vowel can
// be told.
func syllable(p, c rune, rest string) bool {
	switch {
	case c >= 0xe40 && c <= 0xe44:
		return p >= 0xe01 && p <= 0xe5b && (p < 0xe40 || p > 0xe44)
	case c >= 0xec0 && c <= 0xec4:
		return p >= 0xe81 && p <= 0xedf && (p < 0xec0 || p > 0xec4)
	case c >= 0x1000 && c <= 0x102a: // Myanmar, but the end of a syllable or a stacked letter
		next, n := utf8.DecodeRuneInString(rest)
		if next == 0x1037 {
			next, _ = utf8.DecodeRuneInString(rest[n:])
		}
		return p >= 0x1000 && p <= 0x104f && p != 0x1039 && next != 0x1039 && next != 0x103a
	case c >= 0x1780 && c <= 0x17b3: // Khmer
		return p >= 0x1780 && p <= 0x17d3 && p != 0x17d2
	}
	return false
}

// plain is the class break-all takes a character of class x for.
func plain(c rune, x byte) byte {
	switch {
	case c == '+', c == '|', x == dc:
		return al
	case x == none, unicode.Is(unicode.Co, c):
		return zw // (which it breaks nowhere at)
	}
	return x
}

// word reports whether keep-all keeps a character together with others:
// a letter or a number, but of scripts that need a dictionary (nor does it
// know those past the BMP).
func word(c rune) bool {
	return c < 0x10000 && (unicode.IsLetter(c) || unicode.IsNumber(c)) && property(c)&classMask != sa
}

// property returns the properties of c after a character of class last,
// changed as ICU's rules for the mode do.
func (m Mode) property(c rune, last byte) byte {
	p := property(c)
	if c < 0x7f {
		return p
	}
	ideograph := id | p&eastAsian
	// (ICU leaves the characters a mode takes out of a class without one)
	other := ap | p&eastAsian
	x := p & classMask
	switch {
	case x == cj:
		if m&Strict == 0 {
			return ideograph
		}
	case m&Chinese != 0 && c == '“':
		return op
	case m&Chinese != 0 && c == '”':
		return cl
	case m&Chinese != 0 && m&Strict == 0 && (c == '〜' || c == '゠'):
		return other
	case m&Loose == 0:
	case strings.ContainsRune("々〻ゝゞヽヾ", c):
		return other
	case m&Chinese == 0:
	case strings.ContainsRune("！？‼⁇⁈⁉・：；･", c), last != nu && strings.ContainsRune("¤±€№﹩＄￡￥￦", c):
		return other
	}
	return p
}

// loosens reports a break only a loose mode allows before c after a
// character of class last.
func (m Mode) loosens(c rune, last byte) bool {
	if m&Loose == 0 || c < 0x7f {
		return false
	}
	x := property(c) & classMask
	return x == in && last == in || m&Chinese != 0 &&
		(last == id && (x == hh || c == '–') ||
			(ideo|hangul).has(last) && strings.ContainsRune("°‰′″‵℃℉﹪％￠", c))
}
