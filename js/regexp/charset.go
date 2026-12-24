package regexp

import (
	"encoding/binary"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode"
)

type rng struct{ lo, hi rune }

// charSet is a set of code points (sorted, merged ranges) plus, in v-mode,
// a set of multi-character strings.
type charSet struct {
	ranges []rng
	strs   [][]rune // strings of length != 1 (sorted by length, descending)
	name   string   // used temporarily for named backreferences
	// not is what a negated class ([^...]) lists: when the case is
	// ignored, it matches what matches none of that, not what matches
	// something else (nil: the set isn't one, or its case is folded)
	not *charSet
}

// caseFolding are the code points equal to others when the case is ignored
// by simple case folding.
var caseFolding = sync.OnceValue(func() []rune {
	var out []rune
	for c := rune(0); c <= unicode.MaxRune; c++ {
		if unicode.SimpleFold(c) != c {
			out = append(out, c)
		}
	}
	return out
})

// closeCase adds what equals the members of s by simple case folding.
func (s *charSet) closeCase() {
	s.normalize()
	var more []rng
	for _, c := range caseFolding() {
		if s.contains(c) {
			for f := unicode.SimpleFold(c); f != c; f = unicode.SimpleFold(f) {
				if !s.contains(f) {
					more = append(more, rng{f, f})
				}
			}
		}
	}
	if more != nil {
		s.ranges = append(slices.Clone(s.ranges), more...)
		s.normalize()
	}
}

func (s *charSet) addRange(lo, hi rune) { s.ranges = append(s.ranges, rng{lo, hi}) }

func (s *charSet) addString(r []rune) {
	if len(r) == 1 {
		s.addRange(r[0], r[0])
		return
	}
	for _, x := range s.strs {
		if string(x) == string(r) {
			return
		}
	}
	s.strs = append(s.strs, append([]rune(nil), r...))
}

func (s *charSet) addSet(o *charSet) {
	s.ranges = append(s.ranges, o.ranges...)
	for _, x := range o.strs {
		s.addString(x)
	}
}

func (s *charSet) normalize() {
	if len(s.ranges) > 1 {
		sort.Slice(s.ranges, func(i, j int) bool { return s.ranges[i].lo < s.ranges[j].lo })
		out := s.ranges[:1]
		for _, r := range s.ranges[1:] {
			last := &out[len(out)-1]
			if r.lo <= last.hi+1 {
				if r.hi > last.hi {
					last.hi = r.hi
				}
				continue
			}
			out = append(out, r)
		}
		s.ranges = out
	}
	sort.SliceStable(s.strs, func(i, j int) bool { return len(s.strs[i]) > len(s.strs[j]) })
}

func (s *charSet) contains(c rune) bool {
	rs := s.ranges
	for len(rs) > 0 {
		switch m := &rs[len(rs)/2]; {
		case c < m.lo:
			rs = rs[:len(rs)/2]
		case c > m.hi:
			rs = rs[len(rs)/2+1:]
		default:
			return true
		}
	}
	return false
}

func (s *charSet) complement() *charSet {
	s.normalize()
	out := &charSet{}
	next := rune(0)
	for _, r := range s.ranges {
		if r.lo > next {
			out.ranges = append(out.ranges, rng{next, r.lo - 1})
		}
		next = r.hi + 1
	}
	if next <= 0x10ffff {
		out.ranges = append(out.ranges, rng{next, 0x10ffff})
	}
	return out
}

func (s *charSet) intersect(o *charSet) *charSet {
	s.normalize()
	o.normalize()
	out := &charSet{}
	i, j := 0, 0
	for i < len(s.ranges) && j < len(o.ranges) {
		a, b := s.ranges[i], o.ranges[j]
		lo := max(a.lo, b.lo)
		hi := min(a.hi, b.hi)
		if lo <= hi {
			out.ranges = append(out.ranges, rng{lo, hi})
		}
		if a.hi < b.hi {
			i++
		} else {
			j++
		}
	}
	for _, x := range s.strs {
		for _, y := range o.strs {
			if string(x) == string(y) {
				out.strs = append(out.strs, x)
			}
		}
	}
	return out
}

func (s *charSet) subtract(o *charSet) *charSet {
	out := s.intersect(o.complement())
	for _, x := range s.strs {
		found := false
		for _, y := range o.strs {
			if string(x) == string(y) {
				found = true
			}
		}
		if !found {
			out.strs = append(out.strs, x)
		}
	}
	return out
}

func digitSet() *charSet { return &charSet{ranges: []rng{{'0', '9'}}} }

func wordSet() *charSet {
	return &charSet{ranges: []rng{{'0', '9'}, {'A', 'Z'}, {'_', '_'}, {'a', 'z'}}}
}

func spaceSet() *charSet {
	s := &charSet{}
	for _, c := range []rune{9, 10, 11, 12, 13, 32, 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff} {
		s.addRange(c, c)
	}
	s.addRange(0x2000, 0x200a)
	s.normalize()
	return s
}

var tableCache sync.Map // *unicode.RangeTable -> []rng

func tableRanges(t *unicode.RangeTable) []rng {
	if v, ok := tableCache.Load(t); ok {
		return v.([]rng)
	}
	var out []rng
	add := func(lo, hi, stride rune) {
		if stride == 1 {
			out = append(out, rng{lo, hi})
			return
		}
		for c := lo; c <= hi; c += stride {
			out = append(out, rng{c, c})
		}
	}
	for _, r := range t.R16 {
		add(rune(r.Lo), rune(r.Hi), rune(r.Stride))
	}
	for _, r := range t.R32 {
		add(rune(r.Lo), rune(r.Hi), rune(r.Stride))
	}
	s := &charSet{ranges: out}
	s.normalize()
	tableCache.Store(t, s.ranges)
	return s.ranges
}

func setFromTables(ts ...*unicode.RangeTable) *charSet {
	s := &charSet{}
	for _, t := range ts {
		s.ranges = append(s.ranges, tableRanges(t)...)
	}
	s.normalize()
	return s
}

// Unicode property data beyond unicode.Categories / Scripts / Properties
// comes from ucd_tables.go (generated, same Unicode version).

var ucdCache sync.Map // encoded table -> []rng or [][]rune

// decodeRanges decodes an encodeRanges table (ucdgen).
func decodeRanges(enc string) []rng {
	if v, ok := ucdCache.Load(enc); ok {
		return v.([]rng)
	}
	var out []rng
	prev := rune(-1)
	b := []byte(enc)
	for len(b) > 0 {
		gap, n := binary.Uvarint(b)
		b = b[n:]
		l, m := binary.Uvarint(b)
		b = b[m:]
		lo := prev + 1 + rune(gap)
		out = append(out, rng{lo, lo + rune(l)})
		prev = lo + rune(l)
	}
	ucdCache.Store(enc, out)
	return out
}

// decodeStrings decodes an encodeStrings table (ucdgen).
func decodeStrings(enc string) [][]rune {
	if v, ok := ucdCache.Load(enc); ok {
		return v.([][]rune)
	}
	var out [][]rune
	b := []byte(enc)
	for len(b) > 0 {
		l, n := binary.Uvarint(b)
		b = b[n:]
		s := make([]rune, l)
		for i := range s {
			c, m := binary.Uvarint(b)
			b = b[m:]
			s[i] = rune(c)
		}
		out = append(out, s)
	}
	ucdCache.Store(enc, out)
	return out
}

func setFromRanges(rs []rng) *charSet {
	return &charSet{ranges: slices.Clone(rs)}
}

// lookupProperty resolves \p{...} bodies (§22.2.2.9 UnicodeMatchProperty:
// exact names and aliases only). strs reports a property of strings
// (v-mode only).
func lookupProperty(body string, vmode bool) (*charSet, bool) {
	name, value, hasEq := strings.Cut(body, "=")
	if hasEq {
		switch name {
		case "General_Category", "gc":
			return generalCategory(value), false
		case "Script", "sc":
			return script(value), false
		case "Script_Extensions", "scx":
			return scriptExtensions(value), false
		}
		return nil, false
	}
	if s := generalCategory(body); s != nil {
		return s, false
	}
	if a, ok := ucdBinaryAliases[body]; ok {
		body = a
	}
	switch body {
	case "Any":
		return &charSet{ranges: []rng{{0, 0x10ffff}}}, false
	case "ASCII":
		return &charSet{ranges: []rng{{0, 0x7f}}}, false
	case "Assigned":
		return generalCategory("Cn").complement(), false
	}
	if enc, ok := ucdBinary[body]; ok {
		return setFromRanges(decodeRanges(enc)), false
	}
	if slices.Contains(ucdBinaryFromGo, body) {
		return setFromTables(unicode.Properties[body]), false
	}
	if !vmode {
		return nil, false
	}
	var encs []string
	if body == "RGI_Emoji" {
		for _, enc := range ucdStrings {
			encs = append(encs, enc)
		}
	} else if enc, ok := ucdStrings[body]; ok {
		encs = append(encs, enc)
	}
	if encs == nil {
		return nil, false
	}
	s := &charSet{}
	for _, enc := range encs {
		for _, seq := range decodeStrings(enc) {
			if len(seq) == 1 {
				s.addRange(seq[0], seq[0])
			} else {
				s.strs = append(s.strs, seq)
			}
		}
	}
	s.normalize()
	return s, true
}

func script(v string) *charSet {
	if a, ok := ucdScriptAliases[v]; ok {
		v = a
	}
	if v == "Unknown" {
		all := &charSet{}
		for _, t := range unicode.Scripts {
			all.ranges = append(all.ranges, tableRanges(t)...)
		}
		all.normalize()
		return all.complement()
	}
	if t, ok := unicode.Scripts[v]; ok {
		return setFromTables(t)
	}
	return nil
}

// scriptExtensions: the script's code points without Script_Extensions,
// plus those whose extensions include it.
func scriptExtensions(v string) *charSet {
	s := script(v)
	if s == nil {
		return nil
	}
	if a, ok := ucdScriptAliases[v]; ok {
		v = a
	}
	s = s.subtract(setFromRanges(decodeRanges(ucdScxListed)))
	if enc, ok := ucdScx[v]; ok {
		s.ranges = append(s.ranges, decodeRanges(enc)...)
		s.normalize()
	}
	return s
}

func generalCategory(v string) *charSet {
	if a, ok := ucdCategoryAliases[v]; ok {
		v = a
	}
	switch v {
	case "LC":
		return setFromTables(unicode.Lu, unicode.Ll, unicode.Lt)
	case "Cn":
		if t, ok := unicode.Categories["Cn"]; ok {
			return setFromTables(t)
		}
		// unassigned: complement of the other categories
		all := &charSet{}
		for n, t := range unicode.Categories {
			if len(n) == 2 {
				all.ranges = append(all.ranges, tableRanges(t)...)
			}
		}
		all.normalize()
		return all.complement()
	case "C":
		s := setFromTables(unicode.Cc, unicode.Cf, unicode.Cs, unicode.Co) // C may lack Cn
		s.addSet(generalCategory("Cn"))
		s.normalize()
		return s
	}
	if len(v) > 2 {
		return nil // long names were mapped by the aliases
	}
	if t, ok := unicode.Categories[v]; ok {
		return setFromTables(t)
	}
	return nil
}
