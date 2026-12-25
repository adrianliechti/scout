package js

import (
	"cmp"
	"math"
	"math/big"

	"github.com/adrianliechti/scout/js/internal/calendar"
)

// CalendarDateAdd first moves by calendar years and months (preserving
// the month code across years), then adds weeks and days to the resulting
// date. Bound the inputs before doing any calendar-specific arithmetic.
func (x temporalValue) addDate(r *Runtime, d temporalDurationFields, reject bool) int64 {
	n := x.days
	if d[unitYear] != 0 || d[unitMonth] != 0 {
		if math.Abs(d[unitYear]) > 600000 || math.Abs(d[unitMonth]) > 8000000 {
			panic(r.newRangeError("Date out of range"))
		}
		c := x.cal
		date := c.Date(n)
		y := date.Year + int(d[unitYear])
		m, ok := c.Ordinal(y, c.MonthCode(date.Year, date.Month))
		if !ok && reject {
			panic(r.newRangeError("Invalid leap month"))
		}
		y, m = c.AddMonths(y, m, int64(d[unitMonth]))
		last := c.DaysInMonth(y, m)
		if date.Day > last && reject {
			panic(r.newRangeError("Invalid day for month"))
		}
		n = c.Days(calendar.Date{Year: y, Month: m, Day: min(last, date.Day)})
	}
	n += 7*int64(d[unitWeek]) + int64(d[unitDay])
	if !(temporalTime{days: n}).validDate() {
		panic(r.newRangeError("Date out of range"))
	}
	return n
}

func (x temporalValue) calendarDays(r *Runtime, d temporalDurationFields) temporalDurationFields {
	if d.largest() >= unitDay {
		return d
	}
	days := d[unitDay]
	d[unitDay] = 0
	d[unitDay] = days + float64(x.addDate(r, d, false)-x.days)
	d[unitYear], d[unitMonth], d[unitWeek] = 0, 0, 0
	return d.checked(r)
}

func (t temporalTime) wholeDays() int64 {
	if t.days < 0 && t.ns != 0 {
		return t.days + 1
	}
	return t.days
}

func (x temporalValue) addDuration(r *Runtime, d temporalDurationFields, reject bool) temporalValue {
	time := d.elapsed(unitHour)
	switch x.kind {
	case temporalInstant:
		if d.largest() <= unitDay {
			panic(r.newRangeError("Cannot add date units to an Instant"))
		}
		x.temporalTime = x.temporalTime.add(time)
	case temporalPlainTime:
		x.ns = (x.ns + time.ns) % nsDay
	case temporalPlainYearMonth:
		if d[unitWeek] != 0 || d[unitDay] != 0 || time != (temporalTime{}) {
			panic(r.newRangeError("Expected only years and months"))
		}
		x = x.partialDate(r, x.kind)
		if !x.validDate() {
			panic(r.newRangeError("First day of month out of range"))
		}
		x.days = x.addDate(r, d, reject)
	case temporalPlainDate:
		d[unitDay] += float64(time.wholeDays())
		x.days = x.addDate(r, d, reject)
	case temporalPlainDateTime:
		time = time.addNS(x.ns)
		d[unitDay] += float64(time.days)
		x.days, x.ns = x.addDate(r, d, reject), time.ns
	case temporalZonedDateTime:
		// Calendar units move the local date. Time units always measure
		// elapsed time, including on days of a UTC offset change.
		instant := x.instant()
		if d.largest() <= unitDay {
			wall := temporalTime{x.addDate(r, d, reject), x.ns}
			if !wall.validDateTime() {
				panic(r.newRangeError("Date-time out of range"))
			}
			instant = x.zone.resolve(r, wall, "compatible")
		}
		instant = instant.add(time)
		if !instant.validInstant() {
			panic(r.newRangeError("Instant out of range"))
		}
		x = x.inZone(instant)
	}
	return x.checked(r)
}

// The lexicographic order of month codes places M05L between M05 and M06.
func monthOrder(code int) int {
	if code < 0 {
		return -2*code + 1
	}
	return 2 * code
}

// CalendarDateUntil. Compare the unregulated day when deciding if a
// candidate surpasses the target. Jan 31 to Feb 28 is 28 days, even
// though adding one constrained month also lands on Feb 28.
func (x temporalValue) dateUntil(r *Runtime, end int64, largest temporalUnit) temporalDurationFields {
	var d temporalDurationFields
	if x.days == end {
		return d
	}
	sign := cmp.Compare(end, x.days)
	if largest <= unitMonth {
		c := x.cal
		a, b := c.Date(x.days), c.Date(end)
		ac, bc := c.MonthCode(a.Year, a.Month), c.MonthCode(b.Year, b.Month)
		y, m := a.Year, a.Month
		if largest == unitYear {
			y = b.Year
			if (monthOrder(ac)-monthOrder(bc))*sign > 0 || ac == bc && (a.Day-b.Day)*sign > 0 {
				y -= sign
			}
			m, _ = c.Ordinal(y, ac)
			if y == b.Year && ((m-b.Month)*sign > 0 || m == b.Month && (a.Day-b.Day)*sign > 0) {
				y -= sign
				m, _ = c.Ordinal(y, ac)
			}
			d[unitYear] = float64(y - a.Year)
		}
		months := c.MonthIndex(b.Year, b.Month) - c.MonthIndex(y, m)
		if (a.Day-b.Day)*sign > 0 {
			months -= int64(sign)
		}
		d[unitMonth] = float64(months)
		x.days = x.addDate(r, d, false)
	}
	n := end - x.days
	if largest == unitWeek {
		d[unitWeek] = float64(n / 7)
		n %= 7
	}
	d[unitDay] = float64(n)
	return d
}

// Split the difference at the receiver's wall-clock time. On a gap or
// fold that time may resolve to the other side of the destination, in
// which case we move the split back one more date.
func (x temporalValue) splitDifference(r *Runtime, y temporalValue, largest temporalUnit) (temporalDurationFields, temporalTime) {
	start, end := x.instant(), y.instant()
	if start == end || x.days == y.days {
		return temporalDurationFields{}, end.sub(start)
	}
	sign := int64(end.cmp(start))
	day := y.days
	if (y.ns-x.ns)*sign < 0 {
		day -= sign
	}
	for {
		at := temporalTime{day, x.ns}
		if x.zone != nil {
			at = x.zone.resolve(r, at, "compatible")
		}
		remainder := end.sub(at)
		if int64(remainder.sign()) != -sign {
			return x.dateUntil(r, day, largest), remainder
		}
		day -= sign
	}
}

func combineDuration(date temporalDurationFields, t temporalTime) temporalDurationFields {
	d := t.duration(unitHour)
	copy(d[:unitHour], date[:unitHour])
	return d
}

func (x temporalValue) difference(r *Runtime, y temporalValue, o roundingSettings) temporalDurationFields {
	var zero temporalDurationFields
	if o.largest > unitDay {
		t := y.instant().sub(x.instant())
		return t.roundElapsed(o.smallest, o.inc, o.mode).duration(o.largest)
	}
	if !x.zone.equal(y.zone) {
		panic(r.newRangeError("Cannot compute calendar difference in different time zones"))
	}
	if x.instant() == y.instant() && x.zone == nil {
		return zero
	}
	if x.kind == temporalPlainYearMonth {
		x = x.partialDate(r, x.kind)
		y = y.partialDate(r, y.kind)
		if !x.validDate() || !y.validDate() {
			panic(r.newRangeError("First day of month out of range"))
		}
	}
	date, t := x.splitDifference(r, y, o.largest)
	if x.kind == temporalPlainYearMonth {
		date[unitDay] = 0
	}
	if o.inc == 1 && (o.smallest == unitNanosecond || x.kind == temporalPlainDate && o.smallest == unitDay || x.kind == temporalPlainYearMonth && o.smallest == unitMonth) {
		return combineDuration(date, t)
	}
	sign := y.instant().cmp(x.instant())
	if sign == 0 {
		sign = 1
	}
	var nudged temporalTime
	var expanded bool
	if o.smallest < unitDay || o.smallest == unitDay && x.zone != nil {
		w := x.roundingWindow(r, y, date, o.smallest, o.inc)
		progress, span := w.progress(y.instant())
		round := progress == span || progress.sign() != 0 && roundUp(o.mode, sign < 0, progress.add(progress).cmp(span), int64(w.lo[o.smallest])/o.inc%2 != 0)
		date, nudged, expanded = w.lo, w.start, w.shifted
		if round {
			date, nudged, expanded = w.hi, w.end, true
		}
		t = temporalTime{}
	} else if x.zone != nil {
		day := x.addDate(r, date, false)
		start := x.zone.resolve(r, temporalTime{day, x.ns}, "compatible")
		end := x.zone.resolve(r, temporalTime{day + int64(sign), x.ns}, "compatible")
		if !start.validInstant() || !end.validInstant() {
			panic(r.newRangeError("Day out of range"))
		}
		t = t.roundElapsed(o.smallest, o.inc, o.mode)
		if past := t.sub(end.sub(start)); past.sign() != -sign {
			date[unitDay] += float64(sign)
			t = past.roundElapsed(o.smallest, o.inc, o.mode)
			start, expanded = end, true
		}
		nudged = start.add(t)
	} else {
		t.days += int64(date[unitDay])
		rounded := t.roundElapsed(o.smallest, o.inc, o.mode)
		nudged = y.temporalTime.add(rounded.sub(t))
		days := rounded.wholeDays()
		expanded = cmp.Compare(days, t.wholeDays()) == sign
		date[unitDay] = float64(days)
		rounded.days -= days
		t = rounded
	}
	// BubbleRelativeDuration. A rounding carry can complete a month
	// or a year, but weeks stay separate from months and years.
	if expanded && o.smallest != unitWeek {
		for u := min(o.smallest, unitDay) - 1; u >= o.largest; u-- {
			if u == unitWeek && o.largest != unitWeek {
				continue
			}
			candidate := date
			clear(candidate[u+1:])
			candidate[u] += float64(sign)
			boundary := x.dateBoundary(r, candidate)
			if nudged.cmp(boundary) == -sign {
				break
			}
			date, t = candidate, temporalTime{}
		}
	}
	return combineDuration(date, t)
}

func (x temporalValue) dateBoundary(r *Runtime, d temporalDurationFields) temporalTime {
	wall := temporalTime{x.addDate(r, d, false), x.ns}
	if x.zone == nil {
		return wall
	}
	t := x.zone.resolve(r, wall, "compatible")
	if !t.validInstant() {
		panic(r.newRangeError("Date boundary out of range"))
	}
	return t
}

type temporalWindow struct {
	lo, hi     temporalDurationFields
	start, end temporalTime
	shifted    bool
}

// ComputeNudgeWindow. The bounding dates are measured from the same
// origin. Their separation accounts for leap years, short months and DST.
func (x temporalValue) roundingWindow(r *Runtime, y temporalValue, d temporalDurationFields, u temporalUnit, inc int64) temporalWindow {
	target := y.instant()
	sign := target.cmp(x.instant())
	if sign == 0 {
		sign = 1
	}
	if u == unitWeek {
		d[unitWeek] += math.Trunc(d[unitDay] / 7)
	}
	clear(d[u+1:])
	d[u] = float64(int64(d[u]) / inc * inc)
	w := temporalWindow{lo: d, hi: d, start: x.instant()}
	if d.sign() != 0 {
		w.start = x.dateBoundary(r, d)
	}
	w.hi[u] += float64(sign) * float64(inc)
	w.end = x.dateBoundary(r, w.hi)
	if target.cmp(w.end) == sign {
		w.lo, w.start, w.shifted = w.hi, w.end, true
		w.hi[u] += float64(sign) * float64(inc)
		w.end = x.dateBoundary(r, w.hi)
	}
	return w
}

func (w temporalWindow) progress(dest temporalTime) (temporalTime, temporalTime) {
	p, span := dest.sub(w.start), w.end.sub(w.start)
	if span.days < 0 {
		return p.neg(), span.neg()
	}
	return p, span
}

func (x temporalValue) relativeTotal(r *Runtime, y temporalValue, u temporalUnit) float64 {
	sign := y.instant().cmp(x.instant())
	d, _ := x.splitDifference(r, y, u)
	w := x.roundingWindow(r, y, d, u, 1)
	p, span := w.progress(y.instant())
	if p.sign() == 0 {
		return w.lo[u]
	}
	// For a single unit the span is at most one calendar year. Combine
	// the integral and fractional parts before the one rounding to Number.
	n := p.days*nsDay + p.ns
	den := span.days*nsDay + span.ns
	if den <= 0 {
		panic(r.newRangeError("Invalid calendar unit length"))
	}
	whole := int64(w.lo[u])
	if math.Abs(float64(whole))+1 < float64(1<<53)/float64(den) {
		return float64(whole*den+int64(sign)*n) / float64(den)
	}
	num := new(big.Int).Mul(big.NewInt(whole), big.NewInt(den))
	num.Add(num, big.NewInt(int64(sign)*n))
	total, _ := new(big.Rat).SetFrac(num, big.NewInt(den)).Float64()
	return total
}
