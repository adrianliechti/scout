package js

import (
	"strings"

	"github.com/adrianliechti/scout/js/internal/calendar"
)

// Temporal's ISO 8601 grammar includes the RFC 9557 annotations, basic
// and extended forms, and expanded years. Parse directly from the input:
// even strings with annotations need no intermediate slices or objects.
type isoReader string

func (p *isoReader) take(c byte) bool {
	if len(*p) == 0 || (*p)[0] != c {
		return false
	}
	*p = (*p)[1:]
	return true
}

func isoDigit(b byte) bool { return b >= '0' && b <= '9' }
func isoAlpha(b byte) bool { return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' }

func (p *isoReader) digits(n int) int {
	if len(*p) < n {
		return -1
	}
	v := 0
	for i := 0; i < n; i++ {
		c := (*p)[i]
		if !isoDigit(c) {
			return -1
		}
		v = v*10 + int(c-'0')
	}
	*p = (*p)[n:]
	return v
}

func (p *isoReader) fraction() int64 {
	if !p.take('.') && !p.take(',') {
		return 0
	}
	if len(*p) == 0 || !isoDigit((*p)[0]) {
		return -1
	}
	var ns int64
	for place := int64(100000000); len(*p) > 0 && isoDigit((*p)[0]); place /= 10 {
		if place == 0 {
			return -1
		}
		ns += int64((*p)[0]-'0') * place
		*p = (*p)[1:]
	}
	return ns
}

// clock parses HH, HHMM or HHMMSS[.fffffffff], with consistent optional
// colons. Only wall-clock times allow a leap second.
func (p *isoReader) clock(offset bool) (ns int64, seconds bool) {
	h := p.digits(2)
	if h < 0 || h > 23 {
		return -1, false
	}
	ns = int64(h) * nsHour
	colon := p.take(':')
	if !colon && (len(*p) == 0 || !isoDigit((*p)[0])) {
		return ns, false
	}
	m := p.digits(2)
	if m < 0 || m > 59 {
		return -1, false
	}
	ns += int64(m) * nsMinute
	if colon {
		if !p.take(':') {
			return ns, false
		}
	} else if len(*p) == 0 || !isoDigit((*p)[0]) {
		return ns, false
	}
	s := p.digits(2)
	if s < 0 || s > 60 || s == 60 && offset {
		return -1, false
	}
	f := p.fraction()
	if f < 0 {
		return -1, false
	}
	return ns + int64(min(59, s))*nsSecond + f, true
}

// utcOffset distinguishes a missing offset (wall time), a Z designator
// (exact time), and a numeric offset to reconcile with a named zone.
type utcOffset struct {
	ns                       int64
	present, z, matchMinutes bool
}

func parseUTCOffset(s string) (utcOffset, bool) {
	p := isoReader(s)
	negative := p.take('-')
	if !negative && !p.take('+') {
		return utcOffset{}, false
	}
	ns, seconds := p.clock(true)
	if ns < 0 || len(p) != 0 {
		return utcOffset{}, false
	}
	if negative {
		ns = -ns
	}
	return utcOffset{ns: ns, present: true, matchMinutes: !seconds}, true
}

type isoString struct {
	wall           temporalTime
	zone, calendar string
	offset         utcOffset
	hasTime        bool
}

func validZoneSyntax(s string) bool {
	if len(s) == 0 {
		return false
	}
	if s[0] == '+' || s[0] == '-' {
		offset, ok := parseUTCOffset(s)
		return ok && offset.matchMinutes
	}
	first := true
	for i := range len(s) {
		c := s[i]
		if !first && c == '/' {
			first = true
			continue
		}
		if !isoAlpha(c) && c != '.' && c != '_' && (first || !isoDigit(c) && c != '-' && c != '+') {
			return false
		}
		first = false
	}
	return !first
}

func validAnnotation(key, value string) bool {
	if len(key) == 0 || len(value) == 0 {
		return false
	}
	for i := range len(key) {
		c := key[i]
		if !(c >= 'a' && c <= 'z' || c == '_' || i > 0 && (isoDigit(c) || c == '-')) {
			return false
		}
	}
	first := true
	for i := range len(value) {
		c := value[i]
		if !first && c == '-' {
			first = true
			continue
		}
		if !isoAlpha(c) && !isoDigit(c) {
			return false
		}
		first = false
	}
	return !first
}

func (v *isoString) annotations(s string) bool {
	first, criticalCalendar := true, false
	for len(s) > 0 {
		if s[0] != '[' {
			return false
		}
		entry, rest, ok := strings.Cut(s[1:], "]")
		if !ok {
			return false
		}
		s = rest
		entry, critical := strings.CutPrefix(entry, "!")
		key, value, pair := strings.Cut(entry, "=")
		if !pair {
			if !first || !validZoneSyntax(entry) {
				return false
			}
			v.zone = entry
		} else if !validAnnotation(key, value) {
			return false
		} else if key == "u-ca" {
			if v.calendar == "" {
				v.calendar, criticalCalendar = value, critical
			} else if critical || criticalCalendar {
				return false
			}
		} else if critical {
			return false
		}
		first = false
	}
	return true
}

func (p *isoReader) yearMonth() (year, month int, extended bool) {
	neg := p.take('-')
	if neg || p.take('+') {
		year = p.digits(6)
		if year < 0 || neg && year == 0 {
			return 0, 0, false
		}
		if neg {
			year = -year
		}
	} else {
		year = p.digits(4)
		if year < 0 {
			return 0, 0, false
		}
	}
	extended = p.take('-')
	month = p.digits(2)
	if month < 1 || month > 12 {
		return 0, 0, false
	}
	return
}

func (p isoReader) monthDay() (int, int, bool) {
	if p.take('-') && !p.take('-') {
		return 0, 0, false
	}
	m := p.digits(2)
	p.take('-')
	d := p.digits(2)
	return m, d, len(p) == 0 && m >= 1 && m <= 12 && d >= 1 && d <= calendar.ISOMonthDays(1972, m)
}

// parseTemporal implements ParseISODateTime. The goal selects the allowed
// productions. temporalAny admits the union used to extract an annotation.
func parseTemporal(s string, goal temporalKind) (isoString, bool) {
	var v isoString
	if i := strings.IndexByte(s, '['); i >= 0 {
		if !v.annotations(s[i:]) {
			return v, false
		}
		s = s[:i]
	}
	p := isoReader(s)
	year, month, sep := p.yearMonth()
	if month != 0 && len(p) == 0 {
		if goal != temporalPlainYearMonth && goal != temporalAny {
			return v, false
		}
		v.wall.days = calendar.ISODays(year, month, 1)
		return v, v.calendar == "" || strings.EqualFold(v.calendar, "iso8601")
	}
	hasDate := false
	if month != 0 && (!sep || p.take('-')) {
		d := p.digits(2)
		if d > 0 && d <= calendar.ISOMonthDays(year, month) && (len(p) == 0 || p.take('T') || p.take('t') || p.take(' ')) {
			v.wall.days = calendar.ISODays(year, month, d)
			hasDate = true
			if len(p) == 0 {
				if !isoDigit(s[len(s)-1]) || goal == temporalPlainTime || goal == temporalInstant {
					return v, false
				}
				return v, goal != temporalZonedDateTime || v.zone != ""
			}
		}
	}
	if !hasDate {
		p = isoReader(s)
		if m, d, ok := p.monthDay(); ok {
			if goal != temporalPlainMonthDay && goal != temporalAny {
				return v, false
			}
			v.wall.days = calendar.ISODays(1972, m, d)
			return v, v.calendar == "" || strings.EqualFold(v.calendar, "iso8601")
		}
		if goal != temporalPlainTime && goal != temporalAny {
			return v, false
		}
		if !p.take('T') {
			p.take('t')
		}
	}
	ns, _ := p.clock(false)
	if ns < 0 {
		return v, false
	}
	v.hasTime, v.wall.ns = true, ns
	if len(p) > 0 {
		if p == "Z" || p == "z" {
			if !hasDate || !(goal == temporalInstant || goal == temporalAny || v.zone != "" && (goal == temporalZonedDateTime || goal == temporalRelative)) {
				return v, false
			}
			v.offset = utcOffset{z: true, present: true}
		} else {
			offset, ok := parseUTCOffset(string(p))
			if !ok {
				return v, false
			}
			v.offset = offset
		}
	}
	if goal == temporalInstant && !v.offset.present || goal == temporalZonedDateTime && v.zone == "" {
		return v, false
	}
	return v, true
}

// ParseTemporalDurationString. Only the final time component can have
// a decimal part. Scale its digits as integers to preserve nanoseconds.
func parseDuration(s string) (temporalDurationFields, bool) {
	var d temporalDurationFields
	p := isoReader(s)
	neg := p.take('-')
	if !neg {
		p.take('+')
	}
	if !p.take('P') && !p.take('p') {
		return d, false
	}
	next := unitYear
	inTime, any := false, false
	for len(p) > 0 {
		if !inTime && (p.take('T') || p.take('t')) {
			next, inTime = unitHour, true
		}
		if len(p) == 0 || !isoDigit(p[0]) {
			return d, false
		}
		var value int64
		for len(p) > 0 && isoDigit(p[0]) {
			if value >= 1<<53 {
				return d, false
			}
			value = value*10 + int64(p[0]-'0')
			p = p[1:]
		}
		hasFraction := len(p) > 0 && (p[0] == '.' || p[0] == ',')
		fraction := p.fraction()
		if fraction < 0 || len(p) == 0 || hasFraction && (!inTime || len(p) != 1) {
			return d, false
		}
		unit := next
		last := unitDay
		if inTime {
			last = unitSecond
		}
		for unit <= last && "ymwdhms"[unit] != p[0]|32 {
			unit++
		}
		if unit > last {
			return d, false
		}
		p = p[1:]
		d[unit] = float64(value)
		if hasFraction {
			ns := fraction * (unitNS[unit] / nsSecond)
			for i := unit + 1; i <= unitNanosecond; i++ {
				d[i] = float64(ns / unitNS[i])
				ns %= unitNS[i]
			}
		}
		any, next = true, unit+1
	}
	if neg {
		d = d.negated()
	}
	return d, any
}
