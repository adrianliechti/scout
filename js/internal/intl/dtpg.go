package intl

import (
	"sort"
	"strings"
	"sync"
)

// A port of the parts of ICU's DateTimePatternGenerator that
// Intl.DateTimeFormat uses: getBestPattern for a skeleton, with
// UDATPG_MATCH_HOUR_FIELD_LENGTH, from CLDR's availableFormats.

// Skeleton fields, in ICU's UDateTimePatternField order.
const (
	fEra = iota
	fYear
	fQuarter
	fMonth
	fWeekOfYear
	fWeekOfMonth
	fWeekday
	fDayOfYear
	fDayOfWeekInMonth
	fDay
	fDayPeriod
	fHour
	fMinute
	fSecond
	fFracSecond
	fZone
	numFields
)

const (
	dtNumeric = 0x100
	dtNarrow  = -0x101
	dtShorter = -0x102
	dtShort   = -0x103
	dtLong    = -0x104
	dtDelta   = 0x10

	extraField   = 0x10000
	missingField = 0x1000

	dateMask = 1<<fDayPeriod - 1
	timeMask = 1<<numFields - 1 - dateMask
)

type dtType struct {
	ch     byte
	field  int
	typ    int
	minLen int
	maxLen int
}

// dtTypes is ICU's dtTypes table.
var dtTypes = []dtType{
	{'G', fEra, dtShort, 1, 3}, {'G', fEra, dtLong, 4, 0}, {'G', fEra, dtNarrow, 5, 0},
	{'y', fYear, dtNumeric, 1, 20}, {'Y', fYear, dtNumeric + dtDelta, 1, 20}, {'u', fYear, dtNumeric + 2*dtDelta, 1, 20},
	{'r', fYear, dtNumeric + 3*dtDelta, 1, 20}, {'U', fYear, dtShort, 1, 3}, {'U', fYear, dtLong, 4, 0}, {'U', fYear, dtNarrow, 5, 0},
	{'Q', fQuarter, dtNumeric, 1, 2}, {'Q', fQuarter, dtShort, 3, 0}, {'Q', fQuarter, dtLong, 4, 0}, {'Q', fQuarter, dtNarrow, 5, 0},
	{'q', fQuarter, dtNumeric + dtDelta, 1, 2}, {'q', fQuarter, dtShort - dtDelta, 3, 0}, {'q', fQuarter, dtLong - dtDelta, 4, 0}, {'q', fQuarter, dtNarrow - dtDelta, 5, 0},
	{'M', fMonth, dtNumeric, 1, 2}, {'M', fMonth, dtShort, 3, 0}, {'M', fMonth, dtLong, 4, 0}, {'M', fMonth, dtNarrow, 5, 0},
	{'L', fMonth, dtNumeric + dtDelta, 1, 2}, {'L', fMonth, dtShort - dtDelta, 3, 0}, {'L', fMonth, dtLong - dtDelta, 4, 0}, {'L', fMonth, dtNarrow - dtDelta, 5, 0},
	{'l', fMonth, dtNumeric + dtDelta, 1, 1},
	{'w', fWeekOfYear, dtNumeric, 1, 2},
	{'W', fWeekOfMonth, dtNumeric, 1, 0},
	{'E', fWeekday, dtShort, 1, 3}, {'E', fWeekday, dtLong, 4, 0}, {'E', fWeekday, dtNarrow, 5, 0}, {'E', fWeekday, dtShorter, 6, 0},
	{'c', fWeekday, dtNumeric + 2*dtDelta, 1, 2}, {'c', fWeekday, dtShort - 2*dtDelta, 3, 0}, {'c', fWeekday, dtLong - 2*dtDelta, 4, 0},
	{'c', fWeekday, dtNarrow - 2*dtDelta, 5, 0}, {'c', fWeekday, dtShorter - 2*dtDelta, 6, 0},
	{'e', fWeekday, dtNumeric + dtDelta, 1, 2}, {'e', fWeekday, dtShort - dtDelta, 3, 0}, {'e', fWeekday, dtLong - dtDelta, 4, 0},
	{'e', fWeekday, dtNarrow - dtDelta, 5, 0}, {'e', fWeekday, dtShorter - dtDelta, 6, 0},
	{'d', fDay, dtNumeric, 1, 2}, {'g', fDay, dtNumeric + dtDelta, 1, 20},
	{'D', fDayOfYear, dtNumeric, 1, 3},
	{'F', fDayOfWeekInMonth, dtNumeric, 1, 0},
	{'a', fDayPeriod, dtShort, 1, 3}, {'a', fDayPeriod, dtLong, 4, 0}, {'a', fDayPeriod, dtNarrow, 5, 0},
	{'b', fDayPeriod, dtShort - dtDelta, 1, 3}, {'b', fDayPeriod, dtLong - dtDelta, 4, 0}, {'b', fDayPeriod, dtNarrow - dtDelta, 5, 0},
	{'B', fDayPeriod, dtShort - 3*dtDelta, 1, 3}, {'B', fDayPeriod, dtLong - 3*dtDelta, 4, 0}, {'B', fDayPeriod, dtNarrow - 3*dtDelta, 5, 0},
	{'h', fHour, dtNumeric + 10*dtDelta, 1, 2}, {'K', fHour, dtNumeric + 11*dtDelta, 1, 2},
	{'H', fHour, dtNumeric + 12*dtDelta, 1, 2}, {'k', fHour, dtNumeric + 13*dtDelta, 1, 2},
	{'m', fMinute, dtNumeric, 1, 2},
	{'s', fSecond, dtNumeric, 1, 2}, {'A', fSecond, dtNumeric + dtDelta, 1, 1000},
	{'S', fFracSecond, dtNumeric, 1, 1000},
	{'v', fZone, dtShort - 2*dtDelta, 1, 0}, {'v', fZone, dtLong - 2*dtDelta, 4, 0},
	{'z', fZone, dtShort, 1, 3}, {'z', fZone, dtLong, 4, 0},
	{'Z', fZone, dtNarrow - dtDelta, 1, 3}, {'Z', fZone, dtLong - dtDelta, 4, 0}, {'Z', fZone, dtShort - dtDelta, 5, 0},
	{'O', fZone, dtShort - dtDelta, 1, 0}, {'O', fZone, dtLong - dtDelta, 4, 0},
	{'V', fZone, dtShort - dtDelta, 1, 0}, {'V', fZone, dtLong - dtDelta, 2, 0},
	{'V', fZone, dtLong - 1 - dtDelta, 3, 0}, {'V', fZone, dtLong - 2 - dtDelta, 4, 0},
	{'X', fZone, dtNarrow - dtDelta, 1, 0}, {'X', fZone, dtShort - dtDelta, 2, 0}, {'X', fZone, dtLong - dtDelta, 4, 0},
	{'x', fZone, dtNarrow - dtDelta, 1, 0}, {'x', fZone, dtShort - dtDelta, 2, 0}, {'x', fZone, dtLong - dtDelta, 4, 0},
}

// findType is ICU's getCanonicalIndex: the last row of the character
// whose minimum length the field reaches.
func findType(ch byte, n int) *dtType {
	for i := range dtTypes {
		if dtTypes[i].ch != ch {
			continue
		}
		for i+1 < len(dtTypes) && dtTypes[i+1].ch == ch && dtTypes[i+1].minLen <= n {
			i++
		}
		return &dtTypes[i]
	}
	return nil
}

// skeleton is a parsed skeleton (ICU's PtnSkeleton).
type skeleton struct {
	typ   [numFields]int
	orig  [numFields]string // the field as written ("MMM")
	base  [numFields]string // the base form (one char, two for numeric MM...)
	valid bool
}

func (s *skeleton) mask() int {
	m := 0
	for i, t := range s.typ {
		if t != 0 {
			m |= 1 << i
		}
	}
	return m
}

// patFields splits a pattern into its fields (runs of one letter
// outside quotes).
func patFields(p string) []string {
	var out []string
	q := false
	for i := 0; i < len(p); {
		c := p[i]
		if c == '\'' {
			q = !q
			i++
			continue
		}
		if q || !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			i++
			continue
		}
		j := i
		for j < len(p) && p[j] == c {
			j++
		}
		out = append(out, p[i:j])
		i = j
	}
	return out
}

func parseSkeleton(s string) skeleton {
	var sk skeleton
	for _, f := range patFields(s) {
		t := findType(f[0], len(f))
		if t == nil {
			continue
		}
		sk.orig[t.field] = f
		typ := t.typ
		if typ > 0 {
			typ += len(f)
		}
		sk.typ[t.field] = typ
		sk.valid = true
	}
	// a 12-hour skeleton has a day period ("a" by default); a 24-hour
	// one none (ICU's DateTimeMatcher::set)
	if h := sk.orig[fHour]; h != "" {
		if h[0] == 'h' || h[0] == 'K' {
			if sk.orig[fDayPeriod] == "" {
				sk.orig[fDayPeriod] = "a"
				sk.typ[fDayPeriod] = dtShort
			}
		} else {
			sk.orig[fDayPeriod] = ""
			sk.typ[fDayPeriod] = 0
		}
	}
	return sk
}

// distance is ICU's DateTimeMatcher::getDistance.
func (req *skeleton) distance(other *skeleton, include int) (int, int, int) {
	d, missing, extra := 0, 0, 0
	for i := 0; i < numFields; i++ {
		my := req.typ[i]
		if include&(1<<i) == 0 {
			my = 0
		}
		ot := other.typ[i]
		if my == ot {
			continue
		}
		switch {
		case my == 0:
			d += extraField
			extra |= 1 << i
		case ot == 0:
			d += missingField
			missing |= 1 << i
		default:
			if my > ot {
				d += my - ot
			} else {
				d += ot - my
			}
		}
	}
	return d, missing, extra
}

// generator holds a locale's availableFormats.
type generator struct {
	loc         *Locale
	calPrefix   string // "" or "buddhist/" ...
	skels       []skeleton
	keys        []string
	pats        []string
	hourChar    byte // the locale's preferred hour ('h', 'H', 'K', 'k')
	decimal     string
	appendItems map[int]string
}

func bootIndex(c byte) int {
	switch {
	case c >= 'A' && c <= 'Z':
		return int(c - 'A')
	case c >= 'a' && c <= 'z':
		return 26 + int(c-'a')
	}
	return 52
}

var (
	genMu    sync.Mutex
	genCache = map[genKey]*generator{}
)

type genKey struct {
	loc       *Locale
	calPrefix string
	hourChar  byte
	decimal   string
}

// newGenerator returns the (shared, read-only) generator of a locale.
func newGenerator(loc *Locale, calPrefix string, hourChar byte, decimal string) *generator {
	k := genKey{loc, calPrefix, hourChar, decimal}
	genMu.Lock()
	g, ok := genCache[k]
	genMu.Unlock()
	if ok {
		return g
	}
	g = buildGenerator(loc, calPrefix, hourChar, decimal)
	genMu.Lock()
	genCache[k] = g
	genMu.Unlock()
	return g
}

func buildGenerator(loc *Locale, calPrefix string, hourChar byte, decimal string) *generator {
	g := &generator{loc: loc, calPrefix: calPrefix, hourChar: hourChar, decimal: decimal}
	// ICU's PatternMap: elements keyed by base skeleton (canonical field
	// lengths) and skeleton, iterated by the first letter of the base,
	// each list in insertion order
	type elem struct {
		base, key, pat string
		sk             skeleton
		specified      bool
	}
	var elems []elem
	find := func(base string, sk *skeleton) (byBase, exact int) {
		byBase, exact = -1, -1
		for i := range elems {
			if elems[i].base != base {
				continue
			}
			if byBase < 0 {
				byBase = i
			}
			if sk != nil && elems[i].sk.typ == sk.typ {
				exact = i
			}
		}
		return
	}
	// addPattern for canonical items and style patterns: no override
	addStd := func(pattern string) {
		sk := parseSkeleton(pattern)
		base := baseOf(&sk)
		if b, _ := find(base, nil); b >= 0 {
			return
		}
		elems = append(elems, elem{base, pattern, pattern, sk, false})
	}
	// addPatternWithSkeleton for availableFormats (override but from the root)
	addAvail := func(key, pattern string, override bool) {
		sk := parseSkeleton(key)
		base := baseOf(&sk)
		b, exact := find(base, &sk)
		if b >= 0 && (!elems[b].specified || !override) && !override {
			return
		}
		if exact >= 0 {
			if !override || elems[exact].specified {
				return
			}
			elems[exact].pat, elems[exact].key, elems[exact].specified = pattern, key, true
			return
		}
		elems = append(elems, elem{base, key, pattern, sk, true})
	}
	for _, c := range "GyQMwWEDFdaHmsSv" {
		addStd(string(c))
	}
	for _, st := range []string{"full", "long", "medium", "short"} {
		for _, kind := range []string{"dateFormats/", "timeFormats/"} {
			if p := g.calValue(kind + st); p != "" {
				addStd(p)
			}
		}
	}
	// another calendar has availableFormats of its own (ICU does not
	// mix in the Gregorian ones); the most specific locale's come first
	seen := map[string]bool{}
	for l := loc; l != nil; l = l.parentFor(catDate) {
		l.ensure(catDate)
		var keys []string
		prefix := calPrefix + "dateTimeFormats/availableFormats/"
		for k, v := range l.data[catDate] {
			if strings.HasPrefix(k, prefix) && v != noValue {
				keys = append(keys, k[len(prefix):])
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			if strings.Contains(k, "-alt-") || strings.Contains(k, "-count-") || seen[k] {
				continue
			}
			seen[k] = true
			// cldr-json resolves the root into every locale: all override
			addAvail(k, l.data[catDate][prefix+k], true)
		}
	}
	sort.SliceStable(elems, func(i, j int) bool {
		return bootIndex(elems[i].base[0]) < bootIndex(elems[j].base[0])
	})
	for _, e := range elems {
		g.keys = append(g.keys, e.key)
		g.skels = append(g.skels, e.sk)
		g.pats = append(g.pats, e.pat)
	}
	return g
}

// baseOf is the base skeleton: each field at its row's minimum length
// (MM is M, MMMM stays MMMM).
func baseOf(sk *skeleton) string {
	var b strings.Builder
	for i := 0; i < numFields; i++ {
		f := sk.orig[i]
		if f == "" {
			continue
		}
		t := findType(f[0], len(f))
		if t == nil {
			continue
		}
		b.WriteString(strings.Repeat(string(t.ch), t.minLen))
	}
	if b.Len() == 0 {
		return " "
	}
	return b.String()
}

func (g *generator) calValue(k string) string {
	if g.calPrefix != "" {
		if v, ok := g.loc.lookup(catDate, g.calPrefix+k); ok {
			return v
		}
	}
	return g.loc.get(catDate, k)
}

func (g *generator) availableFormat(k string) string {
	if g.calPrefix != "" {
		if v, ok := g.loc.lookup(catDate, g.calPrefix+"dateTimeFormats/availableFormats/"+k); ok {
			return v
		}
	}
	return g.loc.get(catDate, "dateTimeFormats/availableFormats/"+k)
}

// mapMeta replaces the hour metacharacters j, J and C (ICU's
// mapSkeletonMetacharacters).
func (g *generator) mapMeta(s string) (string, bool) {
	var b strings.Builder
	capJ := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case 'j', 'C':
			extra := 0
			for i+1 < len(s) && s[i+1] == c {
				extra++
				i++
			}
			hourLen := 1 + extra&1
			dpLen := 1
			if extra >= 2 {
				dpLen = 3 + extra>>1
			}
			hc := byte('h')
			if c == 'j' {
				hc = g.hourChar
			} else {
				hc = g.hourChar
			}
			if hc == 'H' || hc == 'k' {
				dpLen = 0
			}
			for ; dpLen > 0; dpLen-- {
				b.WriteByte('a')
			}
			for ; hourLen > 0; hourLen-- {
				b.WriteByte(hc)
			}
		case 'J':
			b.WriteByte('H')
			capJ = true
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), capJ
}

// bestRaw finds the closest available skeleton (ICU getBestRaw).
func (g *generator) bestRaw(req *skeleton, include int) (int, int, int) {
	best, bestD, bestMissing, bestExtra := -1, 0x7fffffff, -1, 0
	for i := range g.skels {
		d, missing, extra := req.distance(&g.skels[i], include)
		if d < bestD || d == bestD && bestMissing < missing {
			best, bestD, bestMissing, bestExtra = i, d, missing, extra
			if d == 0 {
				break
			}
		}
	}
	if bestMissing < 0 {
		bestMissing = 0
	}
	return best, bestMissing, bestExtra
}

// BestPattern returns the pattern for a skeleton (ICU getBestPattern
// with UDATPG_MATCH_HOUR_FIELD_LENGTH).
func (g *generator) BestPattern(skel string) string {
	mapped, capJ := g.mapMeta(skel)
	req := parseSkeleton(mapped)
	i, missing, extra := g.bestRaw(&req, -1)
	if i >= 0 && missing == 0 && extra == 0 {
		return g.adjust(g.pats[i], &req, &g.skels[i], capJ, false)
	}
	need := req.mask()
	date := g.bestAppending(&req, need&dateMask, capJ)
	tm := g.bestAppending(&req, need&timeMask, capJ)
	if date == "" {
		return tm
	}
	if tm == "" {
		return date
	}
	style := "short"
	switch len(req.orig[fMonth]) {
	case 4:
		style = "long"
		if req.orig[fWeekday] != "" {
			style = "full"
		}
	case 3:
		style = "medium"
	}
	glue := g.dateTimeGlue(style)
	return strings.Replace(strings.Replace(glue, "{1}", date, 1), "{0}", tm, 1)
}

// dateTimeGlue is the pattern joining a date and a time ({1} the date).
func (g *generator) dateTimeGlue(style string) string {
	for _, k := range []string{"dateTimeFormats-atTime/standard/" + style, "dateTimeFormats/" + style} {
		if v := g.calValue(k); v != "" {
			return v
		}
	}
	return "{1} {0}"
}

func (g *generator) bestAppending(req *skeleton, missingFields int, capJ bool) string {
	if missingFields == 0 {
		return ""
	}
	i, missing, _ := g.bestRaw(req, missingFields)
	if i < 0 {
		return ""
	}
	result := g.adjust(g.pats[i], req, &g.skels[i], capJ, false)
	last := 0
	for missing != 0 {
		if last == missing {
			break
		}
		if missing&(1<<fSecond|1<<fFracSecond) == 1<<fFracSecond && missingFields&(1<<fSecond|1<<fFracSecond) == 1<<fSecond|1<<fFracSecond {
			result = g.adjust(result, req, nil, capJ, true)
			missing &^= 1 << fFracSecond
			continue
		}
		start := missing
		j, m2, _ := g.bestRaw(req, missing)
		if j < 0 {
			break
		}
		tmp := g.adjust(g.pats[j], req, &g.skels[j], capJ, false)
		found := start &^ m2
		top := 0
		for b := numFields - 1; b >= 0; b-- {
			if found&(1<<b) != 0 {
				top = b
				break
			}
		}
		if f := g.appendItem(top); f != "" {
			s := strings.Replace(f, "{0}", result, 1)
			s = strings.Replace(s, "{1}", tmp, 1)
			s = strings.Replace(s, "{2}", g.fieldName(top), 1)
			result = s
		}
		missing = m2
		last = start
	}
	return result
}

var appendNames = [numFields]string{"Era", "Year", "Quarter", "Month", "Week", "Week-Of-Month", "Day-Of-Week", "Day-Of-Year",
	"Day-Of-Week-In-Month", "Day", "Dayperiod", "Hour", "Minute", "Second", "FractionalSecond", "Timezone"}

func (g *generator) appendItem(field int) string {
	if v := g.calValue("dateTimeFormats/appendItems/" + appendNames[field]); v != "" {
		return v
	}
	return "{0} \u251c{2}: {1}\u2524"
}

var fieldNameKeys = [numFields]string{"era", "year", "quarter", "month", "week", "weekOfMonth", "weekday", "dayOfYear",
	"weekdayOfMonth", "day", "dayperiod", "hour", "minute", "second", "second", "zone"}

func (g *generator) fieldName(field int) string {
	return "'" + g.loc.get(catField, fieldNameKeys[field]+"/displayName") + "'"
}

// adjust stretches the fields of a found pattern to the requested
// lengths (ICU adjustFieldTypes).
func (g *generator) adjust(pattern string, req *skeleton, spec *skeleton, capJ bool, fixFrac bool) string {
	var b strings.Builder
	q := false
	for i := 0; i < len(pattern); {
		c := pattern[i]
		if c == '\'' {
			q = !q
			b.WriteByte(c)
			i++
			continue
		}
		if q || !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			b.WriteByte(c)
			i++
			continue
		}
		j := i
		for j < len(pattern) && pattern[j] == c {
			j++
		}
		field := pattern[i:j]
		i = j
		t := findType(c, len(field))
		if t == nil {
			b.WriteString(field)
			continue
		}
		tv := t.field
		if fixFrac {
			// only the seconds gain their fraction
			b.WriteString(field)
			if tv == fSecond {
				b.WriteString(g.decimal)
				b.WriteString(req.orig[fFracSecond])
			}
			continue
		}
		if req.typ[tv] == 0 {
			b.WriteString(field)
			continue
		}
		reqField := req.orig[tv]
		reqChar := reqField[0]
		reqLen := len(reqField)
		if reqChar == 'E' && reqLen < 3 {
			reqLen = 3
		}
		adjLen := reqLen
		if tv == fMinute || tv == fSecond {
			adjLen = len(field)
		} else if spec != nil && reqChar != 'c' && reqChar != 'e' {
			skelLen := len(spec.orig[tv])
			patNum := t.typ > 0
			skelNum := spec.typ[tv] > 0
			if skelLen == reqLen || patNum && !skelNum || skelNum && !patNum {
				adjLen = len(field)
			}
		}
		ch := reqChar
		if tv == fHour || tv == fMonth || tv == fWeekday || tv == fYear && reqChar != 'Y' {
			ch = c
		}
		if ch == 'E' && adjLen < 3 {
			ch = 'e'
		}
		if tv == fHour && g.hourChar != 0 {
			switch {
			case capJ || reqChar == g.hourChar:
				ch = g.hourChar
			case reqChar == 'h' && g.hourChar == 'K':
				ch = 'K'
			case reqChar == 'H' && g.hourChar == 'k':
				ch = 'k'
			case reqChar == 'k' && g.hourChar == 'H':
				ch = 'H'
			case reqChar == 'K' && g.hourChar == 'h':
				ch = 'h'
			}
		}
		b.WriteString(strings.Repeat(string(ch), adjLen))
	}
	return b.String()
}

// SkeletonOf returns the skeleton of a pattern (its fields, without
// literals), as ICU's staticGetSkeleton does.
func SkeletonOf(pattern string) string {
	sk := parseSkeleton(pattern)
	var b strings.Builder
	for i := 0; i < numFields; i++ {
		if sk.orig[i] != "" {
			f := sk.orig[i]
			// canonical characters of the skeleton
			switch f[0] {
			case 'L':
				f = strings.Repeat("M", len(f))
			case 'c':
				if len(f) >= 3 {
					f = strings.Repeat("E", len(f))
				}
			case 'b', 'B':
				if f[0] == 'b' {
					f = strings.Repeat("a", len(f))
				}
			}
			b.WriteString(f)
		}
	}
	return b.String()
}
