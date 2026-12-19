package font

import (
	"unicode"
	"unicode/utf8"
)

// Arabic joining: a run sets each Arabic letter in the form its neighbors
// give it (Unicode ArabicShaping, the Arabic joining algorithm): isolated,
// final (joined to the letter before), initial (to the letter after) or
// medial, and lam followed by alef as their ligature. The forms are the
// presentation form characters (Arabic Presentation Forms-A and -B), which
// Arabic fonts map; a face without the form sets the letter as it is.
// Context runs in logical order: the letter before is the run's previous
// character, the one after is read ahead in the text measured.

// Joining types.
const (
	jtU = iota // non-joining
	jtR        // right-joining: to the letter before only
	jtD        // dual-joining
	jtC        // join-causing (tatweel, ZWJ)
	jtT        // transparent (marks)
)

// arabicForms are the presentation forms of the joining letters:
// isolated, final, initial, medial (0: none, a right-joining letter).
var arabicForms = map[rune][4]rune{}

func init() {
	// Arabic Presentation Forms-B, in the order of the letters
	dual := func(base, iso rune) { arabicForms[base] = [4]rune{iso, iso + 1, iso + 2, iso + 3} }
	right := func(base, iso rune) { arabicForms[base] = [4]rune{iso, iso + 1, 0, 0} }
	right(0x0622, 0xfe81)
	right(0x0623, 0xfe83)
	right(0x0624, 0xfe85)
	right(0x0625, 0xfe87)
	dual(0x0626, 0xfe89)
	right(0x0627, 0xfe8d)
	dual(0x0628, 0xfe8f)
	right(0x0629, 0xfe93)
	for i, b := range []rune{0x062a, 0x062b, 0x062c, 0x062d, 0x062e} { // teh .. khah
		dual(b, 0xfe95+rune(i)*4)
	}
	for i, b := range []rune{0x062f, 0x0630, 0x0631, 0x0632} { // dal .. zain
		right(b, 0xfea9+rune(i)*2)
	}
	for i, b := range []rune{0x0633, 0x0634, 0x0635, 0x0636, 0x0637, 0x0638, 0x0639, 0x063a} { // seen .. ghain
		dual(b, 0xfeb1+rune(i)*4)
	}
	for i, b := range []rune{0x0641, 0x0642, 0x0643, 0x0644, 0x0645, 0x0646, 0x0647} { // feh .. heh
		dual(b, 0xfed1+rune(i)*4)
	}
	right(0x0648, 0xfeed)
	right(0x0649, 0xfeef)
	dual(0x064a, 0xfef1)
	// Arabic Presentation Forms-A: Persian and Urdu letters
	right(0x0671, 0xfb50)
	dual(0x067e, 0xfb56)
	dual(0x0679, 0xfb66)
	dual(0x0686, 0xfb7a)
	right(0x0688, 0xfb88)
	right(0x0691, 0xfb8c)
	right(0x0698, 0xfb8a)
	dual(0x06a9, 0xfb8e)
	dual(0x06af, 0xfb92)
	right(0x06ba, 0xfb9e)
	dual(0x06be, 0xfbaa)
	dual(0x06c1, 0xfba6)
	right(0x06d2, 0xfbae)
	dual(0x06cc, 0xfbfc)
}

// lamAlef are the lam-alef ligatures by alef: isolated, final.
var lamAlef = map[rune][2]rune{0x0622: {0xfef5, 0xfef6}, 0x0623: {0xfef7, 0xfef8},
	0x0625: {0xfef9, 0xfefa}, 0x0627: {0xfefb, 0xfefc}}

// joiningType returns the joining type of a character.
func joiningType(c rune) int {
	if c < 0x0600 {
		switch {
		case c == 0x200d:
			return jtC
		case c < 0x0300 || c >= 0x0370:
			return jtU
		}
		return jtT // combining diacritics
	}
	if f, ok := arabicForms[c]; ok {
		if f[2] != 0 {
			return jtD
		}
		return jtR
	}
	switch {
	case c == 0x0640:
		return jtC
	case c == 0x200d:
		return jtC
	case unicode.Is(unicode.Mn, c) || unicode.Is(unicode.Me, c):
		return jtT
	}
	return jtU
}

// arabicLetter reports whether c may take a presentation form.
func arabicLetter(c rune) bool { return c >= 0x0622 && c <= 0x06d2 }

// arabicForm returns the presentation form that sets the letter c, n bytes
// at the start of s, after a character that joins to it when joinPrev, and
// the bytes it covers (the alef of a lam-alef ligature too). ok is false
// for a letter with no form.
func arabicForm(c rune, n int, s string, joinPrev bool) (form rune, size int, ok bool) {
	forms, ok := arabicForms[c]
	if !ok {
		return 0, 0, false
	}
	// the next character that isn't a mark
	next, at := rune(-1), n
	for at < len(s) {
		r, m := utf8.DecodeRuneInString(s[at:])
		if joiningType(r) != jtT {
			next = r
			break
		}
		at += m
	}
	if c == 0x0644 { // lam
		if lig, ok := lamAlef[next]; ok && at == n { // (no mark between)
			_, m := utf8.DecodeRuneInString(s[at:])
			if joinPrev {
				return lig[1], at + m, true
			}
			return lig[0], at + m, true
		}
	}
	joinNext := false
	if forms[2] != 0 && next >= 0 {
		switch joiningType(next) {
		case jtR, jtD, jtC:
			joinNext = true
		}
	}
	switch {
	case joinPrev && joinNext:
		return forms[3], n, true
	case joinPrev:
		return forms[1], n, true
	case joinNext:
		return forms[2], n, true
	}
	return forms[0], n, true
}

// joinsNext reports whether a character a following letter joins to.
func joinsNext(c rune) bool {
	switch joiningType(c) {
	case jtD, jtC:
		return true
	}
	return false
}
