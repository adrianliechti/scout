package brotli

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"io"
	"sync"
)

// The static dictionary (RFC 7932 Appendix A), gzip-compressed: 122,784
// bytes of words of 4 to 24 bytes, grouped by length.
//
//go:embed dictionary.bin.gz
var dictionaryGz []byte

var dictionary = sync.OnceValue(func() []byte {
	zr, err := gzip.NewReader(bytes.NewReader(dictionaryGz))
	if err != nil {
		panic(err)
	}
	b, err := io.ReadAll(zr)
	if err != nil || len(b) != dictSize {
		panic("brotli: corrupt embedded dictionary")
	}
	return b
})

const dictSize = 122784

// The dictionary's words of each length: the log2 of their number and the
// offset of the first.
var (
	dictSizeBits = [25]uint8{0, 0, 0, 0, 10, 10, 11, 11, 10, 10, 10, 10, 10, 9, 9, 8, 7, 7, 8, 7, 7, 6, 6, 5, 5}
	dictOffsets  = [25]int32{
		0, 0, 0, 0, 0, 4096, 9216, 21504, 35840, 44032, 53248, 63488, 74752,
		87040, 93696, 100864, 104704, 106752, 108928, 113536, 115968, 118528,
		119872, 121280, 122016,
	}
)

// Transform types: the word as is, without its last or first 1-9 bytes, or
// with its first or all characters in upper case.
const (
	identity   = 0
	omitLast   = 0 // + 1-9
	upperFirst = 10
	upperAll   = 11
	omitFirst  = 11 // + 1-9
)

type transform struct {
	prefix string
	typ    uint8
	suffix string
}

// The 121 word transforms (RFC 7932 Appendix B).
var transforms = [...]transform{
	{"", identity, ""}, {"", identity, " "}, {" ", identity, " "},
	{"", omitFirst + 1, ""}, {"", upperFirst, " "}, {"", identity, " the "},
	{" ", identity, ""}, {"s ", identity, " "}, {"", identity, " of "},
	{"", upperFirst, ""}, {"", identity, " and "}, {"", omitFirst + 2, ""},
	{"", omitLast + 1, ""}, {", ", identity, " "}, {"", identity, ", "},
	{" ", upperFirst, " "}, {"", identity, " in "}, {"", identity, " to "},
	{"e ", identity, " "}, {"", identity, "\""}, {"", identity, "."},
	{"", identity, "\">"}, {"", identity, "\n"}, {"", omitLast + 3, ""},
	{"", identity, "]"}, {"", identity, " for "}, {"", omitFirst + 3, ""},
	{"", omitLast + 2, ""}, {"", identity, " a "}, {"", identity, " that "},
	{" ", upperFirst, ""}, {"", identity, ". "}, {".", identity, ""},
	{" ", identity, ", "}, {"", omitFirst + 4, ""}, {"", identity, " with "},
	{"", identity, "'"}, {"", identity, " from "}, {"", identity, " by "},
	{"", omitFirst + 5, ""}, {"", omitFirst + 6, ""}, {" the ", identity, ""},
	{"", omitLast + 4, ""}, {"", identity, ". The "}, {"", upperAll, ""},
	{"", identity, " on "}, {"", identity, " as "}, {"", identity, " is "},
	{"", omitLast + 7, ""}, {"", omitLast + 1, "ing "}, {"", identity, "\n\t"},
	{"", identity, ":"}, {" ", identity, ". "}, {"", identity, "ed "},
	{"", omitFirst + 9, ""}, {"", omitFirst + 7, ""}, {"", omitLast + 6, ""},
	{"", identity, "("}, {"", upperFirst, ", "}, {"", omitLast + 8, ""},
	{"", identity, " at "}, {"", identity, "ly "}, {" the ", identity, " of "},
	{"", omitLast + 5, ""}, {"", omitLast + 9, ""}, {" ", upperFirst, ", "},
	{"", upperFirst, "\""}, {".", identity, "("}, {"", upperAll, " "},
	{"", upperFirst, "\">"}, {"", identity, "=\""}, {" ", identity, "."},
	{".com/", identity, ""}, {" the ", identity, " of the "}, {"", upperFirst, "'"},
	{"", identity, ". This "}, {"", identity, ","}, {".", identity, " "},
	{"", upperFirst, "("}, {"", upperFirst, "."}, {"", identity, " not "},
	{" ", identity, "=\""}, {"", identity, "er "}, {" ", upperAll, " "},
	{"", identity, "al "}, {" ", upperAll, ""}, {"", identity, "='"},
	{"", upperAll, "\""}, {"", upperFirst, ". "}, {" ", identity, "("},
	{"", identity, "ful "}, {" ", upperFirst, ". "}, {"", identity, "ive "},
	{"", identity, "less "}, {"", upperAll, "'"}, {"", identity, "est "},
	{" ", upperFirst, "."}, {"", upperAll, "\">"}, {" ", identity, "='"},
	{"", upperFirst, ","}, {"", identity, "ize "}, {"", upperAll, "."},
	{"\xc2\xa0", identity, ""}, {" ", identity, ","}, {"", upperFirst, "=\""},
	{"", upperAll, "=\""}, {"", identity, "ous "}, {"", upperAll, ", "},
	{"", upperFirst, "='"}, {" ", upperFirst, ","}, {" ", upperAll, "=\""},
	{" ", upperAll, ", "}, {"", upperAll, ","}, {"", upperAll, "("},
	{"", upperAll, ". "}, {" ", upperAll, "."}, {"", upperAll, "='"},
	{" ", upperAll, ". "}, {" ", upperFirst, "=\""}, {" ", upperAll, "='"},
	{" ", upperFirst, "='"},
}

// word writes the dictionary word of length n (4-24) at address, a word
// index and transform, to dst and returns its length. It fails if the word
// does not exist or does not fit dst.
func word(dst []byte, address, n int) int {
	if n < 4 || n > 24 {
		panic(errInvalid)
	}
	b := uint(dictSizeBits[n])
	t := address >> b
	if t >= len(transforms) {
		panic(errInvalid)
	}
	tr := &transforms[t]
	off := int(dictOffsets[n]) + address&(1<<b-1)*n
	w := dictionary()[off : off+n]
	switch {
	case tr.typ >= omitFirst+1:
		w = w[min(int(tr.typ-omitFirst), n):]
	case tr.typ >= omitLast+1 && tr.typ <= omitLast+9:
		w = w[:n-min(int(tr.typ), n)]
	}
	size := len(tr.prefix) + len(w) + len(tr.suffix)
	if size > len(dst) {
		panic(errInvalid)
	}
	k := copy(dst, tr.prefix)
	u := dst[k : k+len(w)]
	k += copy(u, w)
	copy(dst[k:], tr.suffix)
	switch tr.typ {
	case upperFirst:
		if len(u) > 0 {
			upper(u)
		}
	case upperAll:
		for len(u) > 0 {
			u = u[min(upper(u), len(u)):]
		}
	}
	return size
}

// upper upper-cases the character at the start of p the way RFC 7932 does
// (ASCII letters, and two- and three-byte UTF-8 sequences by flipping a
// bit) and returns its length.
func upper(p []byte) int {
	switch {
	case p[0] < 0xc0:
		if 'a' <= p[0] && p[0] <= 'z' {
			p[0] ^= 32
		}
		return 1
	case p[0] < 0xe0:
		if len(p) > 1 {
			p[1] ^= 32
		}
		return 2
	}
	if len(p) > 2 {
		p[2] ^= 5
	}
	return 3
}
