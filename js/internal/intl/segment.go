package intl

import (
	"unicode"
	"unicode/utf8"

	"github.com/adrianliechti/scout/internal/grapheme"
)

// Segmentation (Intl.Segmenter): grapheme clusters (UAX #29), and word
// and sentence boundaries by UAX #29's rules as CLDR tailors them. Words
// of scripts written without spaces (Thai, Lao, Khmer, Chinese,
// Japanese) need dictionaries this package does not have: their runs
// are one word (Thai) or one word per ideograph.

// Segment is a segment of a string, as byte offsets.
type Segment struct {
	Start, End int
	WordLike   bool
}

// Graphemes splits s into extended grapheme clusters.
func Graphemes(s string) []Segment {
	var out []Segment
	for i := 0; i < len(s); {
		n := grapheme.Next(s[i:])
		if n <= 0 {
			n = 1
		}
		out = append(out, Segment{Start: i, End: i + n})
		i += n
	}
	return out
}

type wbClass uint8

const (
	wbOther wbClass = iota
	wbLetter
	wbNumeric
	wbKatakana
	wbHiragana
	wbIdeo
	wbSA // Thai, Lao, Khmer, Myanmar: words need a dictionary
	wbMidLetter
	wbMidNum
	wbMidNumLet
	wbExtendNumLet
	wbSpace
	wbNewline
	wbRegional
)

func wordClass(r rune) wbClass {
	switch {
	case r == '\n' || r == '\r' || r == '\v' || r == '\f' || r == 0x85 || r == 0x2028 || r == 0x2029:
		return wbNewline
	case r == ' ' || r == '\u3000' || unicode.Is(unicode.Zs, r) && r != 0xa0 && r != 0x202f && r != 0x2007:
		return wbSpace
	case r >= 0x1F1E6 && r <= 0x1F1FF:
		return wbRegional
	case r == '\'' || r == 0x2018 || r == 0x2019 || r == 0x2024 || r == 0xFE52 || r == 0xFF07 || r == 0xFF0E:
		return wbMidNumLet
	case r == '.':
		// ICU breaks "y.com" but not "3.14"
		return wbMidNum
	case r == 0xB7 || r == 0x387 || r == 0x55F || r == 0x5F4 || r == 0x2027 || r == 0xFE13 || r == 0xFE55 || r == 0xFF1A:
		return wbMidLetter
	case r == ',' || r == ';' || r == 0x37E || r == 0x589 || r == 0x60C || r == 0x60D || r == 0x66C || r == 0x7F8 || r == 0x2044 || r == 0xFE10 || r == 0xFE14 || r == 0xFE50 || r == 0xFE54 || r == 0xFF0C || r == 0xFF1B:
		return wbMidNum
	case r == '_' || r == 0x202F || r == 0x203F || r == 0x2040 || r == 0x2054 || r == 0xFE33 || r == 0xFE34 || r == 0xFE4D || r == 0xFE4E || r == 0xFE4F || r == 0xFF3F:
		return wbExtendNumLet
	case unicode.IsDigit(r):
		return wbNumeric
	case unicode.Is(unicode.Katakana, r) || r == 0x30FC || r == 0x309B || r == 0x309C:
		return wbKatakana
	case unicode.Is(unicode.Hiragana, r):
		return wbHiragana
	case unicode.Is(unicode.Han, r):
		return wbIdeo
	case unicode.Is(unicode.Thai, r) || unicode.Is(unicode.Lao, r) || unicode.Is(unicode.Khmer, r) || unicode.Is(unicode.Myanmar, r):
		return wbSA
	case unicode.IsLetter(r) || unicode.IsMark(r):
		return wbLetter
	}
	return wbOther
}

func isAHLetter(c wbClass) bool { return c == wbLetter }

// Words splits s into word segments.
func Words(s string) []Segment {
	units := Graphemes(s)
	cls := make([]wbClass, len(units))
	for i, u := range units {
		r, _ := utf8.DecodeRuneInString(s[u.Start:u.End])
		cls[i] = wordClass(r)
	}
	var out []Segment
	start := 0
	join := func(i int) bool { // no break between units i-1 and i
		a, b := cls[i-1], cls[i]
		switch {
		case a == wbSpace && b == wbSpace:
			return true
		case isAHLetter(a) && isAHLetter(b), isAHLetter(a) && b == wbNumeric, a == wbNumeric && isAHLetter(b), a == wbNumeric && b == wbNumeric:
			return true
		case a == wbKatakana && b == wbKatakana, a == wbHiragana && b == wbHiragana, a == wbSA && b == wbSA:
			return true
		case (isAHLetter(a) || a == wbNumeric || a == wbKatakana || a == wbExtendNumLet) && b == wbExtendNumLet:
			return true
		case a == wbExtendNumLet && (isAHLetter(b) || b == wbNumeric || b == wbKatakana):
			return true
		case (b == wbMidLetter || b == wbMidNumLet) && isAHLetter(a) && i+1 < len(cls) && isAHLetter(cls[i+1]):
			return true
		case (a == wbMidLetter || a == wbMidNumLet) && isAHLetter(b) && i >= 2 && isAHLetter(cls[i-2]):
			return true
		case (b == wbMidNum || b == wbMidNumLet) && a == wbNumeric && i+1 < len(cls) && cls[i+1] == wbNumeric:
			return true
		case (a == wbMidNum || a == wbMidNumLet) && b == wbNumeric && i >= 2 && cls[i-2] == wbNumeric:
			return true
		case a == wbRegional && b == wbRegional:
			// pairs of regional indicators
			n := 0
			for j := i - 1; j >= start && cls[j] == wbRegional; j-- {
				n++
			}
			return n%2 == 1
		}
		return false
	}
	for i := 1; i <= len(units); i++ {
		if i < len(units) && join(i) {
			continue
		}
		seg := Segment{Start: units[start].Start, End: units[i-1].End}
		for j := start; j < i; j++ {
			switch cls[j] {
			case wbLetter, wbNumeric, wbKatakana, wbHiragana, wbIdeo, wbSA:
				seg.WordLike = true
			}
		}
		out = append(out, seg)
		start = i
	}
	return out
}

func isSTerm(r rune) bool {
	switch r {
	case '!', '?', 0x589, 0x61F, 0x6D4, 0x700, 0x701, 0x702, 0x7F9, 0x964, 0x965, 0x1362, 0x1367, 0x1368, 0x203C, 0x203D,
		0x2047, 0x2048, 0x2049, 0x3002, 0xFE56, 0xFE57, 0xFF01, 0xFF1F, 0xFF61:
		return true
	}
	return false
}

func isATerm(r rune) bool { return r == '.' || r == 0x2024 || r == 0xFE52 || r == 0xFF0E }

func isClose(r rune) bool {
	return unicode.In(r, unicode.Ps, unicode.Pe, unicode.Pi, unicode.Pf) || r == '"' || r == '\''
}

func isSContinue(r rune) bool {
	switch r {
	case ',', '-', ':', 0x55D, 0x60C, 0x60D, 0x7F8, 0x1802, 0x1808, 0x2013, 0x2014, 0x3001, 0xFE10, 0xFE11, 0xFE13, 0xFE31,
		0xFE32, 0xFE50, 0xFE51, 0xFE55, 0xFE58, 0xFE63, 0xFF0C, 0xFF0D, 0xFF1A, 0xFF64:
		return true
	}
	return false
}

// Sentences splits s into sentence segments.
func Sentences(s string) []Segment {
	rs := []rune(s)
	offs := make([]int, len(rs)+1)
	o := 0
	for i, r := range rs {
		offs[i] = o
		o += utf8.RuneLen(r)
	}
	offs[len(rs)] = o
	var out []Segment
	start := 0
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		if r == '\n' || r == '\r' || r == 0x2029 || r == 0x85 || r == 0x2028 {
			j := i + 1
			if r == '\r' && j < len(rs) && rs[j] == '\n' {
				j++
			}
			out = append(out, Segment{Start: offs[start], End: offs[j]})
			start = j
			i = j - 1
			continue
		}
		if !isSTerm(r) && !isATerm(r) {
			continue
		}
		aterm := isATerm(r)
		// SB6, SB7: a period between digits, or in U.S.A.
		if aterm && i+1 < len(rs) && unicode.IsDigit(rs[i+1]) {
			continue
		}
		if aterm && i > 0 && unicode.IsLetter(rs[i-1]) && i+1 < len(rs) && unicode.IsUpper(rs[i+1]) {
			continue
		}
		j := i + 1
		for j < len(rs) && (isSTerm(rs[j]) || isATerm(rs[j])) {
			if isSTerm(rs[j]) {
				aterm = false
			}
			j++
		}
		for j < len(rs) && isClose(rs[j]) {
			j++
		}
		k := j
		for k < len(rs) && unicode.Is(unicode.Zs, rs[k]) {
			k++
		}
		// SB8: after a period, a following lowercase word continues
		if aterm {
			m := k
			for m < len(rs) && !unicode.IsLetter(rs[m]) && !unicode.IsDigit(rs[m]) && !isSTerm(rs[m]) && !isATerm(rs[m]) &&
				rs[m] != '\n' && rs[m] != '\r' {
				m++
			}
			if m < len(rs) && unicode.IsLower(rs[m]) {
				i = k - 1
				continue
			}
		}
		// SB8a
		if k < len(rs) && (isSContinue(rs[k]) || isSTerm(rs[k]) || isATerm(rs[k])) {
			i = k - 1
			continue
		}
		if k < len(rs) && (rs[k] == '\n' || rs[k] == '\r' || rs[k] == 0x2029) {
			k++
			if rs[k-1] == '\r' && k < len(rs) && rs[k] == '\n' {
				k++
			}
		}
		if k >= len(rs) {
			break
		}
		out = append(out, Segment{Start: offs[start], End: offs[k]})
		start = k
		i = k - 1
	}
	if start < len(rs) {
		out = append(out, Segment{Start: offs[start], End: offs[len(rs)]})
	}
	return out
}
