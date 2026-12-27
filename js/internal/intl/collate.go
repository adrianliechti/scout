package intl

import (
	"encoding/binary"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/adrianliechti/scout/internal/uni"
)

// A compact collation in the spirit of the CLDR root collation (UCA):
// spaces and punctuation, then symbols, digits and letters; letters
// compare by base letter (primary), then accents (secondary), then case
// (tertiary), with the alphabets of the major European languages
// tailored as CLDR does. Scripts other than Latin sort by code point.

// CollatorOptions are the resolved options of an Intl.Collator.
type CollatorOptions struct {
	Usage             string // sort, search
	Sensitivity       string // base, accent, case, variant
	IgnorePunctuation bool
	Numeric           bool
	CaseFirst         string // upper, lower, false
	Collation         string // default, phonebk, ...
}

// Collator compares strings.
type Collator struct {
	O CollatorOptions
	*collationRules
	lang  string
	frSec bool // backwards secondary (fr-CA)
	ascii *asciiWeights
}

// Parsed rules depend only on a built-in tailoring, never on user text.
// The per-case ASCII tables and the rules are safe to share among realms.
type collationRules struct {
	tailor  map[string]int    // letters or digraphs with their primary
	exp     map[string]string // expansions (-1 in tailor)
	longest int               // longest tailored spelling in code points
	digraph bool              // at least one multi-letter ASCII rule
	tables  [2][2]struct {
		once    sync.Once
		weights *asciiWeights
	}
}

var defaultRules collationRules
var parsedRules sync.Map // non-empty values from tailorings -> *collationRules

// asciiWeights has the weights of the ASCII characters, for strings of
// nothing else: most are. V8 has such a table too. All secondary weights of
// ASCII are the same.
type asciiWeights struct {
	primary  [128]int32
	tertiary [128]int8
}

// newASCIIWeights returns the weights c gives the ASCII characters, or nil
// if they are not a matter of the character alone: with digraphs, numbers
// or ignored punctuation.
func (c *Collator) newASCIIWeights() *asciiWeights {
	if c.O.Numeric || c.O.IgnorePunctuation || c.digraph {
		return nil
	}
	entry := &c.tables[b2i(c.O.Sensitivity == "case")][b2i(c.O.CaseFirst == "upper")]
	entry.once.Do(func() { entry.weights = c.buildASCIIWeights() })
	return entry.weights
}

func (c *Collator) buildASCIIWeights() *asciiWeights {
	w := &asciiWeights{}
	for i := range w.primary {
		var buf [3]elem
		es := c.elements(string(rune(i)), buf[:0])
		if len(es) != 1 || es[0].p == 0 || es[0].s != common {
			return nil
		}
		w.primary[i], w.tertiary[i] = int32(es[0].p), int8(c.tertiary(es[0]))
	}
	return w
}

func isASCII(s string) bool {
	for len(s) >= 8 {
		if binary.LittleEndian.Uint64([]byte(s[:8]))&0x8080808080808080 != 0 {
			return false
		}
		s = s[8:]
	}
	for i := range len(s) {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// compare is Compare for ASCII strings that differ.
func (w *asciiWeights) compare(a, b string, tertiary bool) int {
	n := min(len(a), len(b))
	third := 0
	for i := range n {
		x, y := a[i], b[i]
		if x == y {
			continue
		}
		if p, q := w.primary[x], w.primary[y]; p != q {
			if p < q {
				return -1
			}
			return 1
		}
		if t, u := w.tertiary[x], w.tertiary[y]; third == 0 && t != u {
			third = 1
			if t < u {
				third = -1
			}
		}
	}
	switch {
	case len(a) < len(b):
		return -1
	case len(a) > len(b):
		return 1
	case tertiary:
		return third
	}
	return 0
}

type elem struct {
	p    int // primary (0: ignorable at level 1)
	s    int // secondary
	t    int // tertiary (case and variants)
	vari bool
	num  string // digits of a numeric run
}

// punctOrder is the root order of ASCII punctuation and symbols.
const punctOrder = "_-,;:!?.'\"()[]{}@*/\\&#%`^+<=>|~$"

const (
	pVariable = 0x100
	pSymbol   = 0x400
	pDigit    = 0x800
	pLatin    = 0x1000
	pOther    = 0x10000
)

func latin(c rune) int { return pLatin + int(c-'a')*32 }

// tailorings lists, by language, letters (and digraphs) placed after a
// base letter: "ch>h" sorts ch right after h; several after the same
// base follow in order.
var tailorings = map[string]string{
	"sv":         "å>z ä>z ö>z æ=ä ø=ö ô=ö ő=ö œ=ö ę=ä ü=y ű=y",
	"fi":         "å>z ä>z ö>z æ=ä ø=ö",
	"da":         "æ>z ø>z å>z ä=æ ö=ø aa=å",
	"nb":         "æ>z ø>z å>z ä=æ ö=ø aa=å",
	"no":         "æ>z ø>z å>z ä=æ ö=ø aa=å",
	"nn":         "æ>z ø>z å>z ä=æ ö=ø aa=å",
	"es":         "ñ>n",
	"cs":         "č>c ch>h ř>r š>s ž>z",
	"sk":         "ä>a č>c ch>h ô>o ř>r š>s ž>z",
	"pl":         "ą>a ć>c ę>e ł>l ń>n ó>o ś>s ź>z ż>z",
	"hr":         "č>c ć>c dž>d đ>d lj>l nj>n š>s ž>z",
	"bs":         "č>c ć>c dž>d đ>d lj>l nj>n š>s ž>z",
	"sr":         "č>c ć>c dž>d đ>d lj>l nj>n š>s ž>z",
	"sl":         "č>c š>s ž>z",
	"tr":         "ç>c ğ>g ı<i ö>o ş>s ü>u",
	"az":         "ç>c ğ>g ı<i ö>o ş>s ü>u",
	"lt":         "y=i ą>a č>c ę>e ė>e į>i š>s ų>u ū>u ž>z",
	"lv":         "č>c ģ>g ķ>k ļ>l ņ>n š>s ž>z",
	"et":         "š>s z>s ž>s õ>w ä>w ö>w ü>w",
	"hu":         "cs>c dz>d dzs>d gy>g ly>l ny>n sz>s ty>t zs>z ö>o ő=ö ü>u ű=ü",
	"ro":         "ă>a â>a î>i ș>s ş=ș ț>t ţ=ț",
	"is":         "á>a ð>d é>e í>i ó>o ú>u ý>y þ>z æ>z ö>z",
	"de-phonebk": "ä=ae ö=oe ü=ue",
}

// NewCollator creates a collator for a locale (and its collation).
func NewCollator(tag string, o CollatorOptions) *Collator {
	t, _ := ParseTag(tag)
	c := &Collator{O: o, lang: t.Lang}
	spec := tailorings[t.Lang]
	if t.Lang == "de" && (o.Collation == "phonebk" || o.Usage == "search") {
		spec = tailorings["de-phonebk"]
	}
	c.frSec = t.Lang == "fr" && t.Region == "CA"
	if o.CaseFirst == "" || o.CaseFirst == "false" {
		// Danish and Maltese sort uppercase first (CLDR)
		if t.Lang == "da" || t.Lang == "mt" {
			c.O.CaseFirst = "upper"
		}
	}
	c.collationRules = rulesFor(spec)
	c.ascii = c.newASCIIWeights()
	return c
}

func rulesFor(spec string) *collationRules {
	if spec == "" {
		return &defaultRules
	}
	if rules, ok := parsedRules.Load(spec); ok {
		return rules.(*collationRules)
	}
	c := &collationRules{tailor: make(map[string]int)}
	after := map[string]int{}
	for _, rule := range strings.Fields(spec) {
		switch {
		case strings.Contains(rule, ">"):
			l, base, _ := strings.Cut(rule, ">")
			b := c.primaryOf(base)
			after[base]++
			c.tailor[l] = b + after[base]
		case strings.Contains(rule, "<"):
			l, base, _ := strings.Cut(rule, "<")
			c.tailor[l] = c.primaryOf(base) - 1
		case strings.Contains(rule, "="):
			l, same, _ := strings.Cut(rule, "=")
			if p, ok := c.tailor[same]; ok {
				c.tailor[l] = p
			} else if len([]rune(same)) == 2 {
				// an expansion (de phonebook: ä is ae)
				c.tailor[l] = -1
				if c.exp == nil {
					c.exp = make(map[string]string)
				}
				c.exp[l] = same
			} else {
				c.tailor[l] = c.primaryOf(same)
			}
		}
	}
	for key := range c.tailor {
		c.longest = max(c.longest, utf8.RuneCountInString(key))
		c.digraph = c.digraph || len(key) > 1 && isASCII(key)
	}
	rules, _ := parsedRules.LoadOrStore(spec, c)
	return rules.(*collationRules)
}

func (c *collationRules) primaryOf(s string) int {
	if p, ok := c.tailor[s]; ok {
		return p
	}
	r := []rune(s)[0]
	if r >= 'a' && r <= 'z' {
		return latin(r)
	}
	return pOther + int(r)
}

// secondary weights of the common Latin diacritics, in root order
var accentOrder = map[rune]int{0x301: 1, 0x300: 2, 0x306: 3, 0x302: 4, 0x30C: 5, 0x30A: 6, 0x308: 7, 0x30B: 8, 0x303: 9,
	0x307: 10, 0x328: 11, 0x327: 12, 0x304: 13, 0x335: 14, 0x338: 15}

// strokes are letters the root collation sorts as accented base letters.
var strokes = map[rune]rune{'ø': 'o', 'đ': 'd', 'ł': 'l', 'ð': 'd', 'ħ': 'h', 'ŧ': 't', 'ƀ': 'b', 'ɨ': 'i'}

// common is the secondary and tertiary weight of unaccented,
// lowercase characters.
const common = 5

// pinyinAccents sort before the plain vowel in Chinese (pinyin tones).
var pinyinAccents = map[rune]int{0x304: 1, 0x301: 2, 0x30C: 3, 0x300: 4}

func (c *Collator) elements(s string, out []elem) []elem {
	// Canonically equivalent sequences must match before tailoring.
	// This also orders combining marks belonging to different input runes.
	var composed [48]rune
	src := uni.NormalizeBuffer([]rune(s), "NFC", composed[:])
	if len(src) > cap(out) {
		// Allow some extra weights for accents and expansions.
		out = make([]elem, 0, max(len(src), min(len(s), len(src)+len(src)/4)))
	}
	asciiNumbers := c.O.Numeric && isASCII(s)
	lowerOf := func(r rune) rune {
		if c.lang == "tr" || c.lang == "az" {
			switch r {
			case 'I':
				return 'ı'
			case 'İ':
				return 'i'
			}
		}
		return unicode.ToLower(r)
	}
	for i := 0; i < len(src); {
		r := src[i]
		lr := lowerOf(r)
		upper := r != lr
		// tailored digraphs and letters (on the composed text, also in
		// their compatibility forms)
		matched := false
		var key [3]rune
		count := min(c.longest, len(src)-i, len(key))
		for j := 0; j < count; j++ {
			key[j] = lowerOf(src[i+j])
		}
		for n := count; n >= 1; n-- {
			k := string(key[:n])
			variant := 0
			p, ok := c.tailor[k]
			if !ok {
				if isASCII(k) {
					continue
				}
				var buf [8]rune
				normalized := uni.NormalizeBuffer(key[:n], "NFKC", buf[:])
				k = string(normalized)
				if p, ok = c.tailor[k]; !ok {
					continue
				}
				variant = 2
			}
			if p == -1 {
				// an expansion: its letters, then a secondary difference
				for j, er := range c.exp[k] {
					out = append(out, elem{p: c.primaryOf(string(er)), s: common, t: b2i(upper && j == 0) + variant})
				}
				out = append(out, elem{s: common + 0x30, t: common})
			} else {
				out = append(out, elem{p: p, s: common, t: b2i(upper) + variant})
			}
			i += n
			matched = true
			break
		}
		if matched {
			continue
		}
		i++
		switch {
		case r < 128 && lr >= 'a' && lr <= 'z':
			out = append(out, elem{p: latin(lr), s: common, t: b2i(upper)})
			continue
		case c.O.Numeric && r >= '0' && r <= '9':
			j := i
			for j < len(src) && src[j] >= '0' && src[j] <= '9' {
				j++
			}
			var digits string
			if asciiNumbers {
				digits = s[i-1 : j]
			} else {
				digits = string(src[i-1 : j])
			}
			digits = strings.TrimLeft(digits, "0")
			out = append(out, elem{p: pDigit, num: digits, s: common})
			i = j
			continue
		case unicode.IsDigit(r):
			out = append(out, elem{p: pDigit + int(digitValue(r))*2, s: common})
			continue
		case unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r):
			e := elem{vari: true, s: common}
			if k := strings.IndexRune(punctOrder, r); k >= 0 {
				e.p = pVariable + 1 + k
			} else if unicode.IsSpace(r) {
				e.p = pVariable
			} else if unicode.IsSymbol(r) {
				e.p = pSymbol + int(r)%0x300
				e.vari = r == '`' || r == '^'
			} else {
				e.p = pVariable + 64 + int(r)%0x200
			}
			out = append(out, e)
			continue
		}
		if st, ok := strokes[lr]; ok {
			out = append(out, elem{p: c.primaryOf(string(st)), s: common, t: b2i(upper)}, elem{s: common + 0x40, t: common})
			continue
		}
		if lr == 'ß' {
			// s, a secondary difference, s (the root's expansion)
			out = append(out, elem{p: c.primaryOf("s"), s: common, t: b2i(upper)}, elem{s: common + 0x50, t: common},
				elem{p: c.primaryOf("s"), s: common, t: b2i(upper)})
			continue
		}
		// decompose: the base letter and its accents
		var compat, canon [4]rune
		dec := uni.NormalizeBuffer([]rune{r}, "NFKD", compat[:])
		variant := false
		if len(dec) > 1 || dec[0] != r {
			first := uni.NormalizeBuffer([]rune{r}, "NFD", canon[:])[0]
			variant = len(dec) > 1 && first != dec[0] || len(dec) == 1 && first == r
		}
		for _, d := range dec {
			if uni.CombiningClass(d) != 0 || unicode.Is(unicode.Mn, d) {
				if c.lang == "zh" && len(out) > 0 && out[len(out)-1].s == common {
					if w, ok := pinyinAccents[d]; ok {
						out[len(out)-1].s = w
						continue
					}
				}
				w := accentOrder[d]
				if w == 0 {
					w = 0x40 + int(d)%0x100
				}
				out = append(out, elem{s: common + w, t: common})
				continue
			}
			ld := lowerOf(d)
			e := elem{s: common, t: b2i(upper || d != ld)}
			if variant {
				e.t += 2
			}
			switch {
			case ld >= 'a' && ld <= 'z' || c.tailor[string(ld)] != 0:
				e.p = c.primaryOf(string(ld))
			case ld == 'æ':
				out = append(out, elem{p: latin('a'), s: common, t: e.t + 4})
				e.p = latin('e')
			case ld == 'œ':
				out = append(out, elem{p: latin('o'), s: common, t: e.t + 4})
				e.p = latin('e')
			case ld == 'ı':
				e.p = latin('i') + 1
			case ld == 'þ':
				e.p = latin('z') + 8
			case ld == 'ŋ':
				e.p = latin('n') + 1
			default:
				e.p = pOther + int(ld)
			}
			out = append(out, e)
		}
	}
	return out
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func digitValue(r rune) int {
	if r >= '0' && r <= '9' {
		return int(r - '0')
	}
	for _, rt := range unicode.Nd.R16 {
		if uint16(r) >= rt.Lo && uint16(r) <= rt.Hi {
			return int(uint16(r)-rt.Lo) % 10
		}
	}
	return 0
}

// Compare returns -1, 0 or 1 (ICU's default tertiary strength: strings
// equal at the levels compared are equal).
func (c *Collator) Compare(a, b string) int {
	if a == b {
		return 0
	}
	if c.ascii != nil && isASCII(a) && isASCII(b) {
		return c.ascii.compare(a, b, c.O.Sensitivity != "base" && c.O.Sensitivity != "accent")
	}
	return c.compareText(a, b)
}

// Keep the temporary weights off the heap for short names. Keeping the
// buffers in this function leaves the ASCII path with a small frame.
func (c *Collator) compareText(a, b string) int {
	var x, y [24]elem
	return c.compareElements(c.elements(a, x[:0]), c.elements(b, y[:0]))
}

func (c *Collator) compareElements(ea, eb []elem) int {
	if c.O.IgnorePunctuation {
		ea, eb = dropVariable(ea), dropVariable(eb)
	}
	if r := cmpPrimary(ea, eb); r != 0 {
		return r
	}
	if c.O.Sensitivity == "base" {
		return 0
	}
	if c.O.Sensitivity != "case" {
		sa, sb := ea, eb
		if c.frSec {
			sa, sb = reversed(ea), reversed(eb)
		}
		if r := cmpWeights(sa, sb, func(e elem) int { return e.s }); r != 0 {
			return r
		}
	}
	if c.O.Sensitivity == "accent" {
		return 0
	}
	return cmpWeights(ea, eb, c.tertiary)
}

// tertiary returns the weight of e at the third level.
func (c *Collator) tertiary(e elem) int {
	upperFirst := c.O.CaseFirst == "upper"
	if c.O.Sensitivity == "case" {
		// case differences only: base letters' case bits
		if e.p == 0 {
			return 0
		}
		t := e.t & 1
		if upperFirst {
			t = 1 - t
		}
		return t + 1
	}
	t := e.t
	if e.p != 0 && t&1 != 0 && upperFirst {
		t -= 2
	}
	return t + 2
}

func dropVariable(es []elem) []elem {
	out := es[:0]
	for _, e := range es {
		if !e.vari {
			out = append(out, e)
		}
	}
	return out
}

func reversed(es []elem) []elem {
	out := make([]elem, len(es))
	for i, e := range es {
		out[len(es)-1-i] = e
	}
	return out
}

func cmpPrimary(a, b []elem) int {
	i, j := 0, 0
	for {
		for i < len(a) && a[i].p == 0 {
			i++
		}
		for j < len(b) && b[j].p == 0 {
			j++
		}
		if i >= len(a) || j >= len(b) {
			break
		}
		if a[i].num != "" && b[j].num != "" {
			x, y := a[i].num, b[j].num
			if len(x) != len(y) {
				if len(x) < len(y) {
					return -1
				}
				return 1
			}
			if x != y {
				if x < y {
					return -1
				}
				return 1
			}
		} else if a[i].p != b[j].p {
			if a[i].p < b[j].p {
				return -1
			}
			return 1
		}
		i++
		j++
	}
	switch {
	case i < len(a):
		return 1
	case j < len(b):
		return -1
	}
	return 0
}

// cmpWeights compares the nonzero weights of two element lists.
func cmpWeights(a, b []elem, w func(elem) int) int {
	i, j := 0, 0
	for {
		for i < len(a) && w(a[i]) == 0 {
			i++
		}
		for j < len(b) && w(b[j]) == 0 {
			j++
		}
		if i >= len(a) || j >= len(b) {
			break
		}
		if x, y := w(a[i]), w(b[j]); x != y {
			if x < y {
				return -1
			}
			return 1
		}
		i++
		j++
	}
	switch {
	case i < len(a):
		return 1
	case j < len(b):
		return -1
	}
	return 0
}
