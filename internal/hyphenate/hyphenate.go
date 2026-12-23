// Package hyphenate finds where words may be hyphenated, by Liang's
// algorithm with the TeX hyphenation patterns of their language.
package hyphenate

import (
	"bytes"
	"compress/gzip"
	"embed"
	"io"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// The patterns are those of the tex-hyphen project (patterns/README.md).
//
//go:embed patterns/*.tex.gz
var files embed.FS

// Dict is the dictionary of a language. It is read when first used.
type Dict struct {
	files   []string
	noNames bool // capitalized words are not hyphenated

	once  sync.Once
	codes map[rune]uint8
	// The patterns are a trie: node i was reached by the letter label[i];
	// its children are the nodes from first[i] up to first[i+1]; value[i] is
	// where in levels the pattern that ends there has its levels, after
	// their number, 0: none.
	label  []uint8
	first  []uint32
	value  []uint32
	levels []uint8
}

const edge = 1 // the code of the dot, a word's start and end

var (
	german    = &Dict{files: []string{"de-1996"}}
	american  = &Dict{files: []string{"en-us"}, noNames: true}
	british   = &Dict{files: []string{"en-gb"}, noNames: true}
	norwegian = &Dict{files: []string{"no", "nb"}}

	dicts = map[string]*Dict{
		"en": american, // (without a region)
		"de": german,
		"es": {files: []string{"es"}},
		"et": {files: []string{"et"}},
		"fr": {files: []string{"fr"}},
		"it": {files: []string{"it"}},
		"nb": norwegian,
		"nl": {files: []string{"nl"}},
		"nn": {files: []string{"no", "nn"}},
		"no": norwegian,
		"pt": {files: []string{"pt"}},
		"sk": {files: []string{"sk"}},
		"uk": {files: []string{"uk"}},
	}
)

// For returns the dictionary for text of a language (a BCP 47 tag), nil if
// there is none.
func For(lang string) *Dict {
	if lang == "" {
		return nil
	}
	lang = strings.ToLower(lang)
	if region, ok := strings.CutPrefix(lang, "en-"); ok {
		switch region, _, _ = strings.Cut(region, "-"); region {
		case "us", "as", "gu", "mh", "mp", "pr", "um", "vi":
			return american
		}
		return british
	}
	for {
		if d := dicts[lang]; d != nil {
			return d
		}
		i := strings.LastIndexByte(lang, '-')
		if i < 0 {
			return nil
		}
		lang = lang[:i]
	}
}

// Limits are the fewest characters of a word that is hyphenated, and
// before and after its hyphen.
type Limits struct{ Word, Before, After uint8 }

// Default is hyphenate-limit-chars: auto.
var Default = Limits{5, 2, 3}

// longest is the number of characters of the longest word hyphenated.
const longest = 62

// Points appends to dst where in word (byte offsets) it may be hyphenated.
// Quotes and brackets before the word and punctuation after it are not
// part of it.
func (d *Dict) Points(dst []int, word string, l Limits) []int {
	lead := 0
	for lead < len(word) {
		c, n := utf8.DecodeRuneInString(word[lead:])
		if !unicode.In(c, unicode.Zs, unicode.Ps, unicode.Pi, unicode.Pf) && c != '"' && c != '\'' {
			break
		}
		lead += n
	}
	word = strings.TrimRightFunc(word[lead:], func(c rune) bool {
		return unicode.In(c, unicode.Zs, unicode.P, unicode.Cc)
	})
	if len(word) < int(max(l.Word, l.Before+l.After)) {
		return dst
	}
	d.once.Do(d.read)
	var buf [longest + 2]uint8 // the letters' codes, between edges
	var at [longest]uint8      // where they start
	buf[0] = edge
	n := 0
	for i, c := range word {
		if n == 0 && d.noNames && unicode.IsUpper(c) {
			return dst
		}
		if n == longest || i > 255 {
			return dst
		}
		if c == '’' {
			c = '\''
		}
		code := d.codes[c]
		if code == 0 {
			if code = d.codes[unicode.ToLower(c)]; code == 0 {
				return dst
			}
		}
		at[n] = uint8(i)
		n++
		buf[n] = code
	}
	if n < int(l.Word) {
		return dst
	}
	buf[n+1] = edge
	codes := buf[:n+2]
	var levels [longest + 3]uint8
	for i := range codes {
		node := uint32(0)
		for _, c := range codes[i:] {
			from, to := d.first[node], d.first[node+1]
			k := bytes.IndexByte(d.label[from:to], c)
			if k < 0 {
				break
			}
			node = from + uint32(k)
			if v := d.value[node]; v != 0 {
				for k, lv := range d.levels[v+1 : v+1+uint32(d.levels[v])] {
					levels[i+k] = max(levels[i+k], lv)
				}
			}
		}
	}
	for i := max(1, int(l.Before)); i <= n-max(1, int(l.After)); i++ {
		if levels[i+1]&1 != 0 {
			dst = append(dst, lead+int(at[i]))
		}
	}
	return dst
}

// pattern is one of a dictionary's patterns: letters and the levels before,
// between and after them.
type pattern struct{ letters, levels []uint8 }

// read reads the dictionary's files.
func (d *Dict) read() {
	d.codes = map[rune]uint8{'.': edge}
	var ps []pattern
	for _, name := range d.files {
		f, err := files.Open("patterns/" + name + ".tex.gz")
		if err != nil {
			panic(err)
		}
		z, err := gzip.NewReader(f)
		if err != nil {
			panic(err)
		}
		src, err := io.ReadAll(z)
		if err != nil {
			panic(err)
		}
		ps = d.parse(ps, src)
		f.Close()
	}
	delete(d.codes, '.')
	d.build(ps)
}

// parse appends the patterns and exceptions of a TeX file to ps.
func (d *Dict) parse(ps []pattern, src []byte) []pattern {
	const (
		patterns = iota + 1
		exceptions
	)
	in := 0
	// (their letters and levels are cut from one array)
	arena := make([]uint8, 0, 3*len(src))
	for line := range bytes.Lines(src) {
		if i := bytes.IndexByte(line, '%'); i >= 0 {
			line = line[:i]
		}
		for word := range bytes.FieldsSeq(line) {
			switch {
			case bytes.HasPrefix(word, []byte(`\patterns{`)):
				in, word = patterns, word[len(`\patterns{`):]
			case bytes.HasPrefix(word, []byte(`\hyphenation{`)):
				in, word = exceptions, word[len(`\hyphenation{`):]
			}
			end := bytes.HasSuffix(word, []byte("}"))
			if end {
				word = word[:len(word)-1]
			}
			if in != 0 && len(word) > 0 {
				at := len(arena)
				if in == exceptions {
					arena = append(arena, edge)
				}
				for _, c := range string(word) {
					if in == patterns && '0' <= c && c <= '9' || in == exceptions && c == '-' {
						continue
					}
					arena = append(arena, d.code(c))
				}
				if in == exceptions {
					arena = append(arena, edge)
				}
				p := pattern{letters: arena[at:len(arena):len(arena)]}
				at = len(arena)
				if in == exceptions {
					arena = append(arena, 0) // (before its edge)
				}
				// (an exception's levels are above those of all patterns)
				level, none := uint8(0), uint8(0)
				if in == exceptions {
					level, none = 10, 10
				}
				for _, c := range string(word) {
					switch {
					case in == patterns && '0' <= c && c <= '9':
						level = uint8(c - '0')
					case in == exceptions && c == '-':
						level = 11
					default:
						arena = append(arena, level)
						level = none
					}
				}
				arena = append(arena, level)
				if in == exceptions {
					arena = append(arena, 0)
				}
				p.levels = arena[at:len(arena):len(arena)]
				ps = append(ps, p)
			}
			if end {
				in = 0
			}
		}
	}
	return ps
}

// code returns a letter's code.
func (d *Dict) code(c rune) uint8 {
	code := d.codes[c]
	if code == 0 {
		code = uint8(len(d.codes) + 1)
		d.codes[c] = code
	}
	return code
}

// build makes the trie of the patterns, a level of nodes after the other.
func (d *Dict) build(ps []pattern) {
	slices.SortStableFunc(ps, func(a, b pattern) int { return bytes.Compare(a.letters, b.letters) })
	type span struct{ from, to int32 } // the patterns that go through a node
	spans := []span{{0, int32(len(ps))}}
	d.label = append(d.label, 0)
	d.levels = append(d.levels, 0)
	known := map[string]uint32{}
	for depth, node, end := 0, 0, 1; node < end; depth, end = depth+1, len(spans) {
		for ; node < end; node++ {
			s := spans[node]
			value := uint32(0)
			for s.from < s.to && len(ps[s.from].letters) == depth {
				lv := ps[s.from].levels // (the last, an exception, counts)
				v, ok := known[string(lv)]
				if !ok {
					v = uint32(len(d.levels))
					known[string(lv)] = v
					d.levels = append(append(d.levels, uint8(len(lv))), lv...)
				}
				value = v
				s.from++
			}
			d.value = append(d.value, value)
			d.first = append(d.first, uint32(len(spans)))
			for s.from < s.to {
				c, to := ps[s.from].letters[depth], s.from+1
				for to < s.to && ps[to].letters[depth] == c {
					to++
				}
				spans = append(spans, span{s.from, to})
				d.label = append(d.label, c)
				s.from = to
			}
		}
	}
	d.first = append(d.first, uint32(len(spans)))
	d.label, d.value, d.first, d.levels = slices.Clip(d.label), slices.Clip(d.value), slices.Clip(d.first), slices.Clip(d.levels)
}
