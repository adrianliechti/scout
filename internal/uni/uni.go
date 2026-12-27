// Package uni implements the Unicode algorithms of String.prototype that
// Go's standard library lacks: normalization (UAX #15) and the full case
// mappings of SpecialCasing.txt, including Final_Sigma. The data is
// generated from the Unicode Character Database (tables.go, see
// js/regexp/internal/ucdgen) of the same version as Go's unicode package.
package uni

import (
	"encoding/binary"
	"slices"
	"sort"
	"sync"
	"unicode"
)

type rng struct{ lo, hi rune }

type cccRange struct {
	lo, hi rune
	class  uint8
}

var data struct {
	once                 sync.Once
	canon, compat        map[rune][]rune
	comp                 map[[2]rune]rune
	ccc                  []cccRange
	lower, upper         map[rune][]rune
	cased, caseIgnorable []rng
}

func load() {
	data.once.Do(func() {
		data.canon = decodeMappings(canonDecomp)
		data.compat = decodeMappings(compatDecomp)
		data.lower = decodeMappings(specialLower)
		data.upper = decodeMappings(specialUpper)
		data.comp = map[[2]rune]rune{}
		b := []byte(composites)
		prev := rune(-1)
		for len(b) > 0 {
			d := next(&b)
			c := prev + 1 + rune(d)
			prev = c
			a := rune(next(&b))
			data.comp[[2]rune{a, rune(next(&b))}] = c
		}
		b = []byte(combiningClass)
		prev = -1
		for len(b) > 0 {
			lo := prev + 1 + rune(next(&b))
			hi := lo + rune(next(&b))
			data.ccc = append(data.ccc, cccRange{lo, hi, b[0]})
			b = b[1:]
			prev = hi
		}
		data.cased = decodeRanges(cased)
		data.caseIgnorable = decodeRanges(caseIgnorable)
	})
}

func next(b *[]byte) uint64 {
	v, n := binary.Uvarint(*b)
	*b = (*b)[n:]
	return v
}

func decodeMappings(enc string) map[rune][]rune {
	m := map[rune][]rune{}
	b := []byte(enc)
	prev := rune(-1)
	for len(b) > 0 {
		c := prev + 1 + rune(next(&b))
		prev = c
		s := make([]rune, next(&b))
		for i := range s {
			s[i] = rune(next(&b))
		}
		m[c] = s
	}
	return m
}

func decodeRanges(enc string) []rng {
	var out []rng
	b := []byte(enc)
	prev := rune(-1)
	for len(b) > 0 {
		lo := prev + 1 + rune(next(&b))
		hi := lo + rune(next(&b))
		out = append(out, rng{lo, hi})
		prev = hi
	}
	return out
}

func inRanges(rs []rng, c rune) bool {
	i := sort.Search(len(rs), func(i int) bool { return rs[i].hi >= c })
	return i < len(rs) && rs[i].lo <= c
}

// CombiningClass returns the canonical combining class of c.
func CombiningClass(c rune) uint8 {
	if c < 0x300 {
		return 0
	}
	load()
	rs := data.ccc
	i := sort.Search(len(rs), func(i int) bool { return rs[i].hi >= c })
	if i < len(rs) && rs[i].lo <= c {
		return rs[i].class
	}
	return 0
}

// Hangul syllables (UAX #15 / Unicode §3.12)
const (
	sBase  = 0xAC00
	lBase  = 0x1100
	vBase  = 0x1161
	tBase  = 0x11A7
	lCount = 19
	vCount = 21
	tCount = 28
	nCount = vCount * tCount
	sCount = lCount * nCount
)

// Normalize returns s in normalization form "NFC", "NFD", "NFKC" or "NFKD".
func Normalize(s []rune, form string) []rune {
	return NormalizeBuffer(s, form, nil)
}

// NormalizeBuffer is Normalize with optional scratch space. The result
// may alias either s or scratch. Their backing stores must be distinct.
func NormalizeBuffer(s []rune, form string, scratch []rune) []rune {
	compat := form == "NFKC" || form == "NFKD"
	compose := form == "NFC" || form == "NFKC"
	quick := true
	// Below the first combining mark all sequences are already NFC.
	// Compatibility and decomposed forms need to consider Latin-1.
	limit := rune(0xa0)
	if form == "NFC" {
		limit = 0x300
	}
	for _, c := range s {
		if c >= limit {
			quick = false
			break
		}
	}
	if quick {
		return s
	}
	load()
	// decompose
	out := scratch[:0]
	if cap(out) < len(s) {
		out = make([]rune, 0, len(s))
	}
	for _, c := range s {
		if c >= sBase && c < sBase+sCount {
			si := c - sBase
			out = append(out, lBase+si/nCount, vBase+(si%nCount)/tCount)
			if t := si % tCount; t != 0 {
				out = append(out, tBase+t)
			}
			continue
		}
		if compat {
			if d, ok := data.compat[c]; ok {
				out = append(out, d...)
				continue
			}
		}
		if d, ok := data.canon[c]; ok {
			out = append(out, d...)
			continue
		}
		out = append(out, c)
	}
	// canonical ordering: stable sort of each run of non-starters
	for i := 0; i < len(out); {
		if CombiningClass(out[i]) == 0 {
			i++
			continue
		}
		j := i
		for j < len(out) && CombiningClass(out[j]) != 0 {
			j++
		}
		run := out[i:j]
		slices.SortStableFunc(run, func(a, b rune) int { return int(CombiningClass(a)) - int(CombiningClass(b)) })
		i = j
	}
	if !compose {
		return out
	}
	// canonical composition (the reference algorithm of UAX #15): a
	// character combines with the last starter unless blocked
	if len(out) == 0 {
		return out
	}
	starter := -1
	lastClass := 256 // no starter yet
	if CombiningClass(out[0]) == 0 {
		starter, lastClass = 0, 0
	}
	res := out[:1]
	for _, c := range out[1:] {
		cc := int(CombiningClass(c))
		if starter >= 0 && (lastClass < cc || lastClass == 0) {
			if p, ok := composePair(res[starter], c); ok {
				res[starter] = p
				continue
			}
		}
		if cc == 0 {
			starter = len(res)
		}
		lastClass = cc
		res = append(res, c)
	}
	return res
}

func composePair(a, b rune) (rune, bool) {
	// Hangul LV and LVT
	if a >= lBase && a < lBase+lCount && b >= vBase && b < vBase+vCount {
		return sBase + ((a-lBase)*vCount+(b-vBase))*tCount, true
	}
	if a >= sBase && a < sBase+sCount && (a-sBase)%tCount == 0 && b > tBase && b < tBase+tCount {
		return a + (b - tBase), true
	}
	c, ok := data.comp[[2]rune{a, b}]
	return c, ok
}

// ToUpper returns the full uppercase mapping of s (SpecialCasing.txt,
// unconditional mappings).
func ToUpper(s []rune) []rune {
	load()
	out := make([]rune, 0, len(s))
	for _, c := range s {
		if m, ok := data.upper[c]; ok {
			out = append(out, m...)
			continue
		}
		out = append(out, unicode.ToUpper(c))
	}
	return out
}

// ToLower returns the full lowercase mapping of s, with the Final_Sigma
// condition for U+03A3.
func ToLower(s []rune) []rune {
	load()
	out := make([]rune, 0, len(s))
	for i, c := range s {
		if c == 0x3a3 {
			if finalSigma(s, i) {
				out = append(out, 0x3c2)
			} else {
				out = append(out, 0x3c3)
			}
			continue
		}
		if m, ok := data.lower[c]; ok {
			out = append(out, m...)
			continue
		}
		out = append(out, unicode.ToLower(c))
	}
	return out
}

// finalSigma: preceded by a cased letter (skipping case-ignorable ones) and
// not followed by one (Unicode §3.13, Table 3-17).
func finalSigma(s []rune, i int) bool {
	before := false
	for j := i - 1; j >= 0; j-- {
		if inRanges(data.caseIgnorable, s[j]) {
			continue
		}
		before = inRanges(data.cased, s[j])
		break
	}
	if !before {
		return false
	}
	for j := i + 1; j < len(s); j++ {
		if inRanges(data.caseIgnorable, s[j]) {
			continue
		}
		return !inRanges(data.cased, s[j])
	}
	return true
}

// HasUpper reports whether c's full uppercase mapping is another character
// or several.
func HasUpper(c rune) bool {
	if c < 0x80 {
		return 'a' <= c && c <= 'z'
	}
	if unicode.ToUpper(c) != c {
		return true
	}
	load()
	_, ok := data.upper[c]
	return ok
}

// Upper returns the full uppercase mapping of s in language lang (BCP 47,
// "" unknown).
func Upper(s, lang string) string {
	t := Transform{Case: Uppercase, Lang: lang}
	var buf []rune
	for i := 0; i < len(s); {
		var n int
		buf, n = t.Next(s, i, buf)
		i += n
	}
	return string(buf)
}
