package intl

import (
	"math/big"
	"strconv"
	"strings"
	"sync"
)

// Operands are the plural operands of a formatted number (UTS #35,
// Language Plural Rules): its integer digits, its visible fraction
// digits (with trailing zeros) and the exponent of compact notation.
type Operands struct {
	Int  string // integer digits, "0" at least
	Frac string // visible fraction digits
	Exp  int    // c, e
}

// OperandsOf returns the operands of a decimal shown with at least
// minFrac fraction digits.
func OperandsOf(d Decimal, minFrac int) Operands {
	f := d.FracDigits()
	for len(f) < minFrac {
		f += "0"
	}
	return Operands{Int: d.IntDigits(), Frac: f}
}

// rule is a parsed condition: an or of ands of relations.
type rule [][]relation

type relation struct {
	operand byte // n i v w f t e c
	mod     int64
	neg     bool // !=
	ranges  [][2]int64
}

// PluralRules selects the plural category of numbers in a language.
type PluralRules struct {
	cats  []string // in CLDR order: zero one two few many other
	rules []rule   // for cats[i]; other has none
}

var (
	pluralMu    sync.Mutex
	pluralCache = map[string]*PluralRules{}
)

// Plurals returns the cardinal (or ordinal) rules of a locale's
// language; languages without rules have only "other".
func Plurals(locale string, ordinal bool) *PluralRules {
	kind := "cardinal"
	if ordinal {
		kind = "ordinal"
	}
	src := supp("plural/" + kind)
	lang := locale
	r, ok := src[lang]
	for !ok {
		i := strings.LastIndexByte(lang, '-')
		if i < 0 {
			r = src["root"]
			lang = "root"
			break
		}
		lang = lang[:i]
		r, ok = src[lang]
	}
	key := kind + "/" + lang
	pluralMu.Lock()
	defer pluralMu.Unlock()
	if p, ok := pluralCache[key]; ok {
		return p
	}
	p := &PluralRules{}
	for _, part := range strings.Split(r, ";") {
		c, cond, _ := strings.Cut(part, ":")
		if c == "" {
			continue
		}
		p.cats = append(p.cats, c)
		p.rules = append(p.rules, parseRule(cond))
	}
	if len(p.cats) == 0 || p.cats[len(p.cats)-1] != "other" {
		p.cats = append(p.cats, "other")
		p.rules = append(p.rules, nil)
	}
	pluralCache[key] = p
	return p
}

// Categories lists the categories in CLDR order.
func (p *PluralRules) Categories() []string { return p.cats }

// Select returns the category of the operands.
func (p *PluralRules) Select(o Operands) string {
	for i, r := range p.rules {
		if p.cats[i] == "other" {
			continue
		}
		if r.match(o) {
			return p.cats[i]
		}
	}
	return "other"
}

func parseRule(s string) rule {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	var out rule
	for _, or := range strings.Split(s, " or ") {
		var ands []relation
		for _, and := range strings.Split(or, " and ") {
			ands = append(ands, parseRelation(strings.TrimSpace(and)))
		}
		out = append(out, ands)
	}
	return out
}

func parseRelation(s string) relation {
	var r relation
	op := "="
	i := strings.Index(s, "!=")
	if i >= 0 {
		op = "!="
	} else {
		i = strings.IndexByte(s, '=')
	}
	lhs, rhs := strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+len(op):])
	r.neg = op == "!="
	r.operand = lhs[0]
	if j := strings.IndexByte(lhs, '%'); j >= 0 {
		r.mod, _ = strconv.ParseInt(strings.TrimSpace(lhs[j+1:]), 10, 64)
	}
	for _, rg := range strings.Split(rhs, ",") {
		a, b, isRange := strings.Cut(strings.TrimSpace(rg), "..")
		lo, _ := strconv.ParseInt(a, 10, 64)
		hi := lo
		if isRange {
			hi, _ = strconv.ParseInt(b, 10, 64)
		}
		r.ranges = append(r.ranges, [2]int64{lo, hi})
	}
	return r
}

func (r rule) match(o Operands) bool {
	for _, ands := range r {
		ok := true
		for _, rel := range ands {
			if !rel.match(o) {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// intMod returns the decimal integer s modulo m (m 0: s itself, as
// far as it fits).
func intMod(s string, m int64) int64 {
	if m == 0 {
		if len(s) > 18 {
			return 1 << 62
		}
		n, _ := strconv.ParseInt(s, 10, 64)
		return n
	}
	if len(s) <= 18 {
		n, _ := strconv.ParseInt(s, 10, 64)
		return n % m
	}
	b, _ := new(big.Int).SetString(s, 10)
	return new(big.Int).Mod(b, big.NewInt(m)).Int64()
}

func (r relation) match(o Operands) bool {
	var v int64
	integer := true
	trimmed := strings.TrimRight(o.Frac, "0")
	switch r.operand {
	case 'n':
		v = intMod(o.Int, r.mod)
		integer = trimmed == ""
	case 'i':
		v = intMod(o.Int, r.mod)
	case 'v':
		v = int64(len(o.Frac))
	case 'w':
		v = int64(len(trimmed))
	case 'f':
		v = intMod(strings.TrimLeft(o.Frac, "0")+"", r.mod)
		if o.Frac == "" {
			v = 0
		}
	case 't':
		v = intMod(strings.TrimLeft(trimmed, "0"), r.mod)
		if trimmed == "" {
			v = 0
		}
	case 'e', 'c':
		v = int64(o.Exp)
		if r.mod != 0 {
			v %= r.mod
		}
	}
	in := false
	if integer {
		for _, rg := range r.ranges {
			if v >= rg[0] && v <= rg[1] {
				in = true
				break
			}
		}
	}
	return in != r.neg
}

// PluralCategoriesOrdered lists the categories as resolvedOptions does.
func PluralCategoriesOrdered(p *PluralRules) []string {
	return append([]string(nil), p.cats...)
}

// PluralRange returns the category of a range from the categories of
// its ends (CLDR plural ranges).
func PluralRange(locale, start, end string) string {
	src := supp("plural/ranges")
	lang := pluralLangOf(locale)
	rs, ok := src[lang]
	if !ok {
		return end
	}
	for _, r := range strings.Split(rs, ";") {
		k, v, _ := strings.Cut(r, ":")
		if k == start+"+"+end {
			return v
		}
	}
	return end
}

func pluralLangOf(locale string) string {
	l, _, _ := strings.Cut(locale, "-")
	return l
}
