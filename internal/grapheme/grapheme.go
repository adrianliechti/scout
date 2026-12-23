// Package grapheme finds extended grapheme clusters using UAX #29.
package grapheme

import "unicode/utf8"

// Grapheme_Cluster_Break values and the extra properties in gen.go.
const (
	other = iota
	cr
	lf
	control
	extend
	zwj
	regional
	prepend
	spacingMark
	l
	v
	t
	lv
	lvt
)
const (
	classMask    = 15
	pictographic = 16
	consonant    = 32
	indicExtend  = 64
	indicMask    = consonant | indicExtend
	linker       = indicMask
)

func property(r rune) byte { return classes[index[r>>8]][r&255] }

// Next returns the byte length of the first cluster, zero for empty input.
// Call it at a cluster boundary. It allocates no space and reads at most
// one rune beyond the cluster.
func Next(s string) int {
	// An ASCII second byte starts a new cluster except in CRLF.
	// It cannot continue a multi-byte first rune.
	if len(s) > 1 && s[1] < utf8.RuneSelf && s[0] != '\r' {
		return 1
	}
	return nextUnicode(s)
}

func nextUnicode(s string) int {
	if len(s) < 2 {
		return len(s)
	}
	r, i := utf8.DecodeRuneInString(s)
	p := property(r)
	prev := p & classMask
	emoji := p&pictographic != 0
	afterZWJ := false
	indic := p&indicMask == consonant
	linked := false
	oddRI := prev == regional
	for i < len(s) {
		r, n := utf8.DecodeRuneInString(s[i:])
		p = property(r)
		cur := p & classMask
		switch {
		case prev == cr && cur == lf: // GB3
			return i + n
		case prev >= cr && prev <= control || cur >= cr && cur <= control: // GB4, GB5
			return i
		case prev == l && (cur == l || cur == v || cur == lv || cur == lvt): // GB6
		case (prev == lv || prev == v) && (cur == v || cur == t): // GB7
		case (prev == lvt || prev == t) && cur == t: // GB8
		case cur == extend || cur == zwj || cur == spacingMark || prev == prepend: // GB9–9b
		case linked && p&indicMask == consonant: // GB9c
		case afterZWJ && p&pictographic != 0: // GB11
		case oddRI && cur == regional: // GB12, GB13
		default:
			return i
		}
		afterZWJ = emoji && cur == zwj
		emoji = p&pictographic != 0 || emoji && cur == extend
		oddRI = cur == regional && !oddRI
		switch p & indicMask {
		case indicExtend:
		case linker:
			linked = indic
		default:
			indic, linked = p&indicMask == consonant, false
		}
		prev = cur
		i += n
	}
	return i
}

// Around returns the ends of the cluster of s that byte i is inside, or i
// for both where it is between two clusters or at an end of s.
func Around(s string, i int) (from, to int) {
	if i <= 0 || i >= len(s) || s[i] < utf8.RuneSelf && s[i-1] < utf8.RuneSelf && s[i] != '\n' {
		return i, i
	}
	// back to a character that starts a cluster whatever is before it
	for from = i; from > 0 && !utf8.RuneStart(s[from]); {
		from--
	}
	for from > 0 {
		r, n := utf8.DecodeLastRuneInString(s[:from])
		from -= n
		if p := property(r); p == other || p == control || p == cr {
			break
		}
	}
	for {
		to = from + max(Next(s[from:]), 1)
		if to == i {
			return i, i
		}
		if to > i {
			return from, to
		}
		from = to
	}
}
