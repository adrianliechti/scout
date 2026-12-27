package uni

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Case is a change of case by CSS's text-transform.
type Case uint8

const (
	NoCase Case = iota
	Uppercase
	Lowercase
	Capitalize
)

// Transform changes the case of text character by character, as browsers
// show it: with the full case mappings, and the rules of the language and
// the context.
type Transform struct {
	Case Case
	Lang string // BCP 47, "" unknown
	// Prev and Prev2 are the last characters before the text, as shown (0
	// none): capitalize looks at them for where a word starts. Next notes
	// those it returns.
	Prev, Prev2 rune
	ij          bool // the j after a capital Dutch ij's i
}

// Next appends what the character of s at byte i shows as to buf, and
// returns it and the character's length.
func (t *Transform) Next(s string, i int, buf []rune) ([]rune, int) {
	c, n := rune(s[i]), 1
	if c >= utf8.RuneSelf {
		c, n = utf8.DecodeRuneInString(s[i:])
	}
	from := len(buf)
	switch t.Case {
	case Uppercase:
		buf = t.upper(s, i, n, c, buf)
	case Lowercase:
		buf = t.lower(s, i, n, c, buf)
	case Capitalize:
		buf = t.capital(s, i, n, c, buf)
	default:
		buf = append(buf, c)
	}
	for _, r := range buf[from:] {
		t.Prev2, t.Prev = t.Prev, r
	}
	return buf, n
}

func (t *Transform) upper(s string, i, n int, c rune, buf []rune) []rune {
	switch {
	case c < 0x80 && c != 'i':
		return append(buf, unicode.ToUpper(c))
	case c == 'i' && turkic(t.Lang):
		return append(buf, 0x130)
	case c == 0x307 && language(t.Lang, "lt") && unicode.Is(unicode.Soft_Dotted, previousBase(s[:i])):
		return buf
	case (c >= 0x370 && c < 0x400 || c >= 0x1f00 && c < 0x2000 || c >= 0x300 && c < 0x346) && language(t.Lang, "el"):
		if out, ok := greekUpper(s, i, n, c, buf); ok {
			return out
		}
	}
	return appendUpper(buf, c)
}

func appendUpper(buf []rune, c rune) []rune {
	if c >= 0x80 {
		load()
		if m, ok := data.upper[c]; ok {
			return append(buf, m...)
		}
	}
	return append(buf, unicode.ToUpper(c))
}

func (t *Transform) lower(s string, i, n int, c rune, buf []rune) []rune {
	switch {
	case c < 0x80 && c != 'I' && c != 'J':
		return append(buf, unicode.ToLower(c))
	case c == 0x3a3:
		load()
		if finalSigmaAt(s, i, n) {
			return append(buf, 0x3c2)
		}
		return append(buf, 0x3c3)
	case turkic(t.Lang):
		switch {
		case c == 0x130:
			return append(buf, 'i')
		case c == 'I' && nextAbove(s[i+n:]) == 0x307:
			return append(buf, 'i')
		case c == 'I':
			return append(buf, 0x131)
		case c == 0x307 && previousBase(s[:i]) == 'I':
			return buf
		}
	case language(t.Lang, "lt"):
		// (the dot stays under an accent)
		switch c {
		case 'I', 'J', 0x12e:
			if nextAbove(s[i+n:]) != 0 {
				return append(buf, unicode.ToLower(c), 0x307)
			}
		case 0xcc:
			return append(buf, 'i', 0x307, 0x300)
		case 0xcd:
			return append(buf, 'i', 0x307, 0x301)
		case 0x128:
			return append(buf, 'i', 0x307, 0x303)
		}
	}
	if c >= 0x80 {
		load()
		if m, ok := data.lower[c]; ok {
			return append(buf, m...)
		}
	}
	return append(buf, unicode.ToLower(c))
}

func (t *Transform) capital(s string, i, n int, c rune, buf []rune) []rune {
	ij := t.ij
	t.ij = false
	switch {
	case ij:
		return append(buf, 'J')
	case !letter(c) || !WordStart(t.Prev, t.Prev2):
		return append(buf, c)
	case c == 'i' && turkic(t.Lang):
		return append(buf, 0x130)
	case c == 'i' && i+n < len(s) && s[i+n] == 'j' && language(t.Lang, "nl"):
		t.ij = true
	}
	if r := unicode.ToTitle(c); r != c || c < 0x80 {
		return append(buf, r)
	}
	load()
	if m, ok := data.upper[c]; ok {
		first := true // a capital and small letters after it
		for _, r := range m {
			if !first {
				r = unicode.ToLower(r)
			}
			first = first && !letter(r) || r == 0x2bc
			buf = append(buf, r)
		}
		return buf
	}
	return append(buf, c)
}

func letter(c rune) bool {
	return unicode.IsLetter(c) || c >= 0x80 && !unicode.IsMark(c) && unicode.Is(unicode.Other_Alphabetic, c)
}

// wordChar reports whether c continues a word.
func wordChar(c rune) bool {
	if unicode.Is(unicode.Han, c) || unicode.Is(unicode.Hiragana, c) {
		return false
	}
	return letter(c) || unicode.IsDigit(c) || unicode.IsMark(c) || c == '_' ||
		unicode.Is(unicode.Pc, c)
}

// WordStart reports whether a letter after prev (and prev2 before it)
// starts a word: apostrophes, a middle dot, a soft hyphen and ZWNJ only
// join letters.
func WordStart(prev, prev2 rune) bool {
	if unicode.Is(unicode.Han, prev) || unicode.Is(unicode.Hiragana, prev) {
		return true
	}
	if wordChar(prev) {
		return false
	}
	switch prev {
	case '\'', '’', '·', '\u00ad', '\u200c', '\u200d':
		return !wordChar(prev2)
	}
	return true
}

// language reports whether lang is the language tag, or one of its
// variants.
func language(lang, tag string) bool {
	return len(lang) >= len(tag) && strings.EqualFold(lang[:len(tag)], tag) &&
		(len(lang) == len(tag) || lang[len(tag)] == '-')
}

func turkic(lang string) bool { return language(lang, "tr") || language(lang, "az") }

// finalSigmaAt is finalSigma for the character of s at byte i, n long.
func finalSigmaAt(s string, i, n int) bool {
	before := false
	for j := i; j > 0; {
		r, m := utf8.DecodeLastRuneInString(s[:j])
		j -= m
		if !inRanges(data.caseIgnorable, r) {
			before = inRanges(data.cased, r)
			break
		}
	}
	if !before {
		return false
	}
	for _, r := range s[i+n:] {
		if !inRanges(data.caseIgnorable, r) {
			return !inRanges(data.cased, r)
		}
	}
	return true
}

// Unicode SpecialCasing context rules consider the next above mark up
// to the next starter, skipping intervening marks in other positions.
func nextAbove(s string) rune {
	for _, r := range s {
		switch CombiningClass(r) {
		case 0:
			return 0
		case 230:
			return r
		}
	}
	return 0
}

// previousBase finds the preceding starter unless an above mark intervenes.
func previousBase(s string) rune {
	for len(s) > 0 {
		r, n := utf8.DecodeLastRuneInString(s)
		switch CombiningClass(r) {
		case 0:
			return r
		case 230:
			return 0
		}
		s = s[:len(s)-n]
	}
	return 0
}

// greekUpper appends the capitals of Greek text: without accents and
// breathings, with a dialytika where an accent had told two vowels apart
// (ICU's greek_upper).
func greekUpper(s string, i, n int, c rune, buf []rune) ([]rune, bool) {
	if c < 0x346 {
		// a mark: gone, but the dialytika
		if r, _ := utf8.DecodeLastRuneInString(strings.TrimRight(s[:i], "\u0300\u0301\u0304\u0306\u0308\u0313\u0314\u0342\u0343\u0344\u0345")); !unicode.Is(unicode.Greek, r) {
			return buf, false
		}
		switch c {
		case 0x300, 0x301, 0x304, 0x306, 0x313, 0x314, 0x342, 0x343:
			return buf, true
		}
		return buf, false
	}
	base, accent, dialytika, iota := greekParts(c)
	if !unicode.Is(unicode.Greek, base) || !unicode.IsLetter(base) {
		return buf, false
	}
	up := unicode.ToUpper(base)
	if up == 'Η' && accent && !iota && !dialytika {
		// the word ή (or) keeps its accent
		p, _ := utf8.DecodeLastRuneInString(s[:i])
		q, _ := utf8.DecodeRuneInString(s[i+n:])
		if !(i > 0 && wordChar(p)) && !(i+n < len(s) && wordChar(q)) {
			return append(buf, 'Ή'), true
		}
	}
	if (up == 'Ι' || up == 'Υ') && !dialytika && !accent && i > 0 {
		p, _ := utf8.DecodeLastRuneInString(s[:i])
		if pb, pa, pd, _ := greekParts(p); pa && !pd && strings.ContainsRune("ΑΕΗΙΟΥΩ", unicode.ToUpper(pb)) {
			dialytika = true
		}
	}
	if dialytika {
		switch up {
		case 'Ι':
			up, dialytika = 'Ϊ', false
		case 'Υ':
			up, dialytika = 'Ϋ', false
		}
	}
	buf = append(buf, up)
	if dialytika {
		buf = append(buf, 0x308)
	}
	if iota {
		buf = append(buf, 'Ι')
	}
	return buf, true
}

// greekParts takes a Greek letter apart: the letter itself, and whether it
// has an accent, a dialytika and an iota beneath.
func greekParts(c rune) (base rune, accent, dialytika, iota bool) {
	base = c
	for i, r := range Normalize([]rune{c}, "NFD") {
		switch {
		case i == 0:
			base = r
		case r == 0x300 || r == 0x301 || r == 0x342:
			accent = true
		case r == 0x308:
			dialytika = true
		case r == 0x345:
			iota = true
		}
	}
	return base, accent, dialytika, iota
}
