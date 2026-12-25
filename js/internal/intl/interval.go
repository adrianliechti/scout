package intl

import (
	"slices"
	"sort"
	"strings"
	"sync"
)

// A port of ICU's DateIntervalFormat, which Intl.DateTimeFormat's
// formatRange uses with the skeleton of the formatter's pattern.

// Interval fields, in ICU's order of significance.
const (
	ivEra = iota
	ivYear
	ivMonth
	ivDay
	ivAmPm
	ivHour
	ivMinute
	ivSecond
	numIv
)

var ivLetter = [numIv]byte{'G', 'y', 'M', 'd', 'a', 'h', 'm', 's'}

// ivLevel is ICU's fgCalendarFieldToLevel for the interval fields.
var ivLevel = [numIv]int{0, 10, 20, 30, 40, 50, 60, 70}

// charLevel is ICU's getLevelFromChar (-1: no level).
func charLevel(c byte) int {
	switch c {
	case 'G':
		return 0
	case 'y', 'Y', 'u', 'U', 'r':
		return 10
	case 'M', 'L', 'w', 'W', 'Q', 'q':
		return 20
	case 'd', 'D', 'E', 'c', 'e', 'F', 'g':
		return 30
	case 'a', 'b', 'B':
		return 40
	case 'h', 'H', 'k', 'K':
		return 50
	case 'm':
		return 60
	case 's':
		return 70
	case 'S', 'A':
		return 80
	}
	return -1
}

// fieldUnitIgnored is ICU's isFieldUnitIgnored: the pattern shows no
// field as small as f.
func fieldUnitIgnored(pattern string, f int) bool {
	for _, fl := range patFields(pattern) {
		if ivLevel[f] <= charLevel(fl[0]) {
			return false
		}
	}
	return true
}

// ivPattern is ICU's PatternInfo: the two parts of an interval pattern
// (first empty: second is a pattern for the fallback).
type ivPattern struct{ first, second string }

type intervalData struct {
	pats                   [numIv]ivPattern
	datePattern, timePat   string
	hasDatePat, hasTimePat bool
}

var ivMu sync.Mutex

// skelWidths counts the pattern letters of a skeleton, by letter.
func skelWidths(s string) map[byte]int {
	m := map[byte]int{}
	for i := 0; i < len(s); i++ {
		m[s[i]]++
	}
	return m
}

// splitDateTime is ICU's getDateTimeSkeleton.
func splitDateTime(skel string) (date, normDate, tm, normTime string) {
	var d, nd, t, nt strings.Builder
	var E, dd, M, y, h, H, m, z, v int
	for i := 0; i < len(skel); i++ {
		c := skel[i]
		switch c {
		case 'E':
			d.WriteByte(c)
			E++
		case 'd':
			d.WriteByte(c)
			dd++
		case 'M':
			d.WriteByte(c)
			M++
		case 'y':
			d.WriteByte(c)
			y++
		case 'G', 'Y', 'u', 'Q', 'q', 'L', 'l', 'W', 'w', 'D', 'F', 'g', 'e', 'c', 'U', 'r':
			nd.WriteByte(c)
			d.WriteByte(c)
		case 'a':
			t.WriteByte(c)
		case 'h':
			t.WriteByte(c)
			h++
		case 'H':
			t.WriteByte(c)
			H++
		case 'm':
			t.WriteByte(c)
			m++
		case 'z':
			z++
			t.WriteByte(c)
		case 'v':
			v++
			t.WriteByte(c)
		case 'V', 'Z', 'k', 'K', 'j', 's', 'S', 'A', 'b', 'B', 'O', 'X', 'x':
			t.WriteByte(c)
			nt.WriteByte(c)
		}
	}
	nd.WriteString(strings.Repeat("y", y))
	if M > 0 {
		if M < 3 {
			nd.WriteByte('M')
		} else {
			nd.WriteString(strings.Repeat("M", min(M, 5)))
		}
	}
	if E > 0 {
		if E <= 3 {
			nd.WriteByte('E')
		} else {
			nd.WriteString(strings.Repeat("E", min(E, 5)))
		}
	}
	if dd > 0 {
		nd.WriteByte('d')
	}
	if H > 0 {
		nt.WriteByte('H')
	} else if h > 0 {
		nt.WriteByte('h')
	}
	if m > 0 {
		nt.WriteByte('m')
	}
	if z > 0 {
		nt.WriteByte('z')
	}
	if v > 0 {
		nt.WriteByte('v')
	}
	return d.String(), nd.String(), t.String(), nt.String()
}

// isNumericWidth tells whether a letter of a given width is numeric.
func isNumericWidth(c byte, n int) bool {
	switch c {
	case 'M', 'L', 'E', 'c', 'e', 'Q', 'q':
		return n <= 2
	}
	return true
}

// intervalSkeletons are the skeletons of the locale's intervalFormats.
func (f *DateFormatter) intervalSkeletons() []string {
	keys := f.loc.keysWithPrefix(f.calCat, f.calPrefix+"dateTimeFormats/intervalFormats/")
	seen := map[string]bool{}
	var out []string
	for _, k := range keys {
		sk, _, _ := strings.Cut(k, "/")
		if seen[sk] || sk == "intervalFormatFallback" || strings.Contains(sk, "-alt-") {
			continue
		}
		seen[sk] = true
		out = append(out, sk)
	}
	sort.Strings(out)
	return out
}

// bestIvSkeleton is ICU's DateIntervalInfo::getBestSkeleton: diff 0
// exact, 1 widths differ, 2 only v/z differ, -1 other fields.
func (f *DateFormatter) bestIvSkeleton(skel string) (string, int) {
	in := skel
	zv := false
	if strings.IndexByte(in, 'z') >= 0 {
		in = strings.ReplaceAll(in, "z", "v")
		zv = true
	}
	iw := skelWidths(in)
	best, bestD, info := "", 0x7fffffff, 0
	for _, k := range f.intervalSkeletons() {
		w := skelWidths(k)
		d, diff := 0, 1
		for c := byte('A'); c <= 'z'; c++ {
			a, b := iw[c], w[c]
			switch {
			case a == b:
			case a == 0 || b == 0:
				diff = -1
				d += 0x1000
			case isNumericWidth(c, a) != isNumericWidth(c, b):
				d += 0x100
			default:
				if a > b {
					d += a - b
				} else {
					d += b - a
				}
			}
		}
		if d < bestD {
			best, bestD, info = k, d, diff
		}
		if d == 0 {
			info = 0
			break
		}
	}
	if zv && info != -1 {
		info = 2
	}
	return best, info
}

func (f *DateFormatter) ivRaw(skel string, field int) string {
	letters := []byte{ivLetter[field]}
	if field == ivHour {
		letters = []byte{'h', 'H'}
	}
	for _, l := range letters {
		if v := f.calKey("dateTimeFormats/intervalFormats/" + skel + "/" + string(l)); v != "" {
			return v
		}
	}
	return ""
}

// adjustIvWidth is ICU's adjustFieldWidth: fields of the best skeleton's
// width widen to the requested width.
func adjustIvWidth(input, best, pattern string, diffInfo int, suppressDayPeriod bool) string {
	iw, bw := skelWidths(input), skelWidths(best)
	if diffInfo == 2 {
		pattern = strings.ReplaceAll(pattern, "v", "z")
	}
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
		n := j - i
		i = j
		if suppressDayPeriod && c == 'a' {
			continue
		}
		sc := c
		if sc == 'L' {
			sc = 'M'
		}
		if bw[sc] == n && iw[sc] > n {
			n = iw[sc]
		}
		b.WriteString(strings.Repeat(string(c), n))
	}
	return strings.TrimSpace(b.String())
}

// setIv is ICU's setIntervalPattern for a field.
func (f *DateFormatter) setIv(d *intervalData, field int, skel, best string, diffInfo int, extSkel, extBest *string) bool {
	p := f.ivRaw(best, field)
	extended := false
	if p == "" {
		if fieldUnitIgnored(best, field) {
			return false
		}
		if field == ivAmPm {
			if hp := f.ivRaw(best, ivHour); hp != "" {
				d.pats[field] = splitIv(adjustIvWidth(skel, best, hp, diffInfo, false))
			}
			return false
		}
		if extSkel != nil {
			*extSkel = string(ivLetter[field]) + skel
			*extBest = string(ivLetter[field]) + best
			p = f.ivRaw(*extBest, field)
			if p == "" && diffInfo == 0 {
				if tb, di := f.bestIvSkeleton(*extBest); tb != "" && di != -1 {
					p = f.ivRaw(tb, field)
					best = tb
				}
			}
			if p != "" {
				extended = true
				best = *extBest
				skel = *extSkel
			}
		}
	}
	if p != "" {
		if diffInfo != 0 {
			p = adjustIvWidth(skel, best, p, diffInfo, false)
		}
		d.pats[field] = splitIv(p)
	}
	return extended
}

// splitIv is ICU's splitPatternInto2Part: the first part ends before
// the first field that repeats.
func splitIv(p string) ivPattern {
	seen := map[int]bool{}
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
		if t := findType(c, j-i); t != nil {
			if seen[t.field] {
				return ivPattern{p[:i], p[i:]}
			}
			seen[t.field] = true
		}
		i = j
	}
	return ivPattern{p, ""}
}

// intervals sets up the interval patterns (ICU's initializePattern).
func (f *DateFormatter) intervals() *intervalData {
	ivMu.Lock()
	defer ivMu.Unlock()
	if f.iv != nil {
		return f.iv
	}
	d := &intervalData{}
	f.iv = d
	skel := patternSkeleton(f.Pattern)
	date, normDate, tm, normTime := splitDateTime(skel)
	// setSeparateDateTimePtn
	sk := normDate
	if normTime != "" {
		sk = normTime
	}
	found := false
	if best, diffInfo := f.bestIvSkeleton(sk); best != "" {
		if date != "" {
			d.datePattern, d.hasDatePat = f.gen.BestPattern(date), true
		}
		if tm != "" {
			d.timePat, d.hasTimePat = f.gen.BestPattern(tm), true
		}
		if diffInfo != -1 {
			found = true
			if normTime == "" {
				var es, eb string
				f.setIv(d, ivDay, sk, best, diffInfo, &es, &eb)
				if f.setIv(d, ivMonth, sk, best, diffInfo, &es, &eb) {
					best, sk = eb, es
				}
				f.setIv(d, ivYear, sk, best, diffInfo, &es, &eb)
				f.setIv(d, ivEra, sk, best, diffInfo, &es, &eb)
			} else {
				f.setIv(d, ivMinute, sk, best, diffInfo, nil, nil)
				f.setIv(d, ivHour, sk, best, diffInfo, nil, nil)
				f.setIv(d, ivAmPm, sk, best, diffInfo, nil, nil)
			}
		}
	}
	timeOnlyFallback := func() {
		p := f.gen.BestPattern("yMd" + tm)
		for _, fl := range []int{ivDay, ivMonth, ivYear} {
			d.pats[fl] = ivPattern{"", p}
		}
		d.pats[ivEra] = ivPattern{"", f.gen.BestPattern("GyMd" + tm)}
	}
	if !found {
		if tm != "" && date == "" {
			timeOnlyFallback()
		}
		return d
	}
	switch {
	case tm == "":
	case date == "":
		timeOnlyFallback()
	default:
		full := skel
		for _, x := range []struct {
			fl int
			ch byte
		}{{ivDay, 'd'}, {ivMonth, 'M'}, {ivYear, 'y'}, {ivEra, 'G'}} {
			if strings.IndexByte(date, x.ch) < 0 && !(x.ch == 'M' && strings.IndexByte(date, 'L') >= 0) {
				full = string(x.ch) + full
				d.pats[x.fl] = ivPattern{"", f.gen.BestPattern(full)}
			}
		}
		glue := f.calKey("dateTimeFormats/medium")
		if glue == "" {
			glue = "{1} {0}"
		}
		dp := f.gen.BestPattern(date)
		for _, fl := range []int{ivAmPm, ivHour, ivMinute} {
			if tp := d.pats[fl]; tp.first != "" {
				combined := strings.Replace(strings.Replace(glue, "{0}", tp.first+tp.second, 1), "{1}", dp, 1)
				d.pats[fl] = splitIv(combined)
			}
		}
	}
	return d
}

// patternSkeleton is ICU's staticGetSkeleton: the fields of a pattern as
// written, in canonical order (a day period it adds for 12-hour times
// left out).
func patternSkeleton(p string) string {
	byField := map[int]string{}
	for _, fl := range patFields(p) {
		if t := findType(fl[0], len(fl)); t != nil {
			byField[t.field] = fl
		}
	}
	var b strings.Builder
	for i := 0; i < numFields; i++ {
		b.WriteString(byField[i])
	}
	return b.String()
}

// FormatRange formats a range of time values.
func (f *DateFormatter) FormatRange(a, b float64) []Part {
	fa, fb := f.fieldsAt(a), f.fieldsAt(b)
	field := -1
	switch {
	case fa.era != fb.era:
		field = ivEra
	case fa.year != fb.year:
		field = ivYear
	case fa.month != fb.month || fa.leapMonth != fb.leapMonth:
		field = ivMonth
	case fa.day != fb.day:
		field = ivDay
	case fa.hour/12 != fb.hour/12:
		field = ivAmPm
	case fa.hour%12 != fb.hour%12:
		field = ivHour
	case fa.minute != fb.minute:
		field = ivMinute
	case fa.second != fb.second:
		field = ivSecond
	case fa.ms != fb.ms && f.O.FracDigits > 0:
		// ECMA-402 compares only the displayed digits of a second.
		scale := 1
		switch f.O.FracDigits {
		case 1:
			scale = 100
		case 2:
			scale = 10
		}
		if fa.ms/scale != fb.ms/scale {
			field = ivSecond
		}
	}
	single := func() []Part { return f.formatPattern(f.Pattern, fa, "shared") }
	if field < 0 {
		return single()
	}
	sameDay := field >= ivAmPm
	d := f.intervals()
	ip := d.pats[field]
	if ip.first == "" && ip.second == "" {
		if fieldUnitIgnored(f.Pattern, field) {
			return single()
		}
		return f.fallback(d, fa, fb, sameDay, f.Pattern)
	}
	if ip.first == "" {
		return f.fallback(d, fa, fb, sameDay, ip.second)
	}
	return f.formatInterval(ip, fa, fb)
}

// fallback is ICU's fallbackFormat: a time range after the single date
// on the same day, else "{0} – {1}" of whole dates.
func (f *DateFormatter) fallback(d *intervalData, fa, fb fields, sameDay bool, pattern string) []Part {
	if sameDay && d.hasDatePat && d.hasTimePat {
		glue := f.calKey("dateTimeFormats/medium")
		i0, i1 := strings.Index(glue, "{0}"), strings.Index(glue, "{1}")
		if i0 >= 0 && i1 >= 0 {
			rng := f.fallbackRange(fa, fb, d.timePat)
			date := f.formatPattern(d.datePattern, fa, "shared")
			lit := func(s string) []Part {
				if s == "" {
					return nil
				}
				return []Part{{Type: "literal", Value: spaces.Replace(unquote(s)), Source: "shared"}}
			}
			var out []Part
			if i0 < i1 {
				out = append(append(append(append(lit(glue[:i0]), rng...), lit(glue[i0+3:i1])...), date...), lit(glue[i1+3:])...)
			} else {
				out = append(append(append(append(lit(glue[:i1]), date...), lit(glue[i1+3:i0])...), rng...), lit(glue[i0+3:])...)
			}
			return mergeLiterals(out)
		}
	}
	return f.fallbackRange(fa, fb, pattern)
}

func unquote(s string) string {
	if !strings.Contains(s, "'") {
		return s
	}
	var b strings.Builder
	q := false
	for i := 0; i < len(s); i++ {
		if s[i] == '\'' {
			if i+1 < len(s) && s[i+1] == '\'' {
				b.WriteByte('\'')
				i++
				continue
			}
			q = !q
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func mergeLiterals(ps []Part) []Part {
	m := ps[:0]
	for _, q := range ps {
		if n := len(m); n > 0 && m[n-1].Type == "literal" && q.Type == "literal" && m[n-1].Source == q.Source {
			m[n-1].Value += q.Value
			continue
		}
		m = append(m, q)
	}
	return m
}

// formatInterval formats the two parts of an interval pattern.
func (f *DateFormatter) formatInterval(ip ivPattern, fa, fb fields) []Part {
	var buf [24]Part
	out := f.appendPattern(buf[:0], ip.first, fa, "shared")
	split := len(out)
	out = f.appendPattern(out, ip.second, fb, "shared")
	first, second := out[:split], out[split:]
	// Each endpoint spans the first through last field present in both
	// halves. In "Jan 3 – 5, 2019" only the two days are endpoint fields.
	lo1, hi1, lo2, hi2 := len(first), -1, len(second), -1
	for i, a := range first {
		if a.Type == "literal" {
			continue
		}
		for j, b := range second {
			if a.Type == b.Type {
				lo1, hi1 = min(lo1, i), max(hi1, i)
				lo2, hi2 = min(lo2, j), max(hi2, j)
			}
		}
	}
	for i := lo1; i <= hi1; i++ {
		first[i].Source = "startRange"
	}
	for i := lo2; i <= hi2; i++ {
		second[i].Source = "endRange"
	}
	return slices.Clone(mergeLiterals(out))
}

// fallbackRange formats "{0} – {1}" with a pattern.
func (f *DateFormatter) fallbackRange(fa, fb fields, pattern string) []Part {
	fp := f.calKey("dateTimeFormats/intervalFormats/intervalFormatFallback")
	i0, i1 := strings.Index(fp, "{0}"), strings.Index(fp, "{1}")
	if i0 < 0 || i1 < 0 {
		fp = "{0} – {1}"
		i0, i1 = 0, strings.Index(fp, "{1}")
	}
	a, b := "startRange", "endRange"
	if i0 > i1 {
		i0, i1, fa, fb, a, b = i1, i0, fb, fa, b, a
	}
	var buf [32]Part
	out := buf[:0]
	lit := func(s string) {
		if s != "" {
			out = append(out, Part{Type: "literal", Value: spaces.Replace(s), Source: "shared"})
		}
	}
	lit(fp[:i0])
	out = f.appendPattern(out, pattern, fa, a)
	lit(fp[i0+3 : i1])
	out = f.appendPattern(out, pattern, fb, b)
	lit(fp[i1+3:])
	return slices.Clone(mergeLiterals(out))
}
