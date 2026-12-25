package js

import "github.com/adrianliechti/scout/js/internal/calendar"

func (r *Runtime) calendarID(s string) calendar.ID {
	if c, ok := calendar.Parse(s); ok {
		return c
	}
	panic(r.newRangeError("Invalid calendar: %s", s))
}

func (r *Runtime) constructorCalendar(v Value) calendar.ID {
	if v.IsUndefined() {
		return calendar.ISO
	}
	if !v.IsString() {
		panic(r.newTypeError("Calendar must be a string"))
	}
	return r.calendarID(v.str().String())
}

func (r *Runtime) toTemporalCalendar(v Value) calendar.ID {
	if x := temporalData(v); x != nil && x.kind.hasDate() {
		return x.cal
	}
	if !v.IsString() {
		panic(r.newTypeError("Invalid calendar"))
	}
	s := v.str().String()
	if c, ok := calendar.Parse(s); ok {
		return c
	}
	if result, ok := parseTemporal(s, temporalAny); ok {
		if result.calendar == "" {
			return calendar.ISO
		}
		return r.calendarID(result.calendar)
	}
	panic(r.newRangeError("Invalid calendar: %s", s))
}

func (r *Runtime) temporalString(v Value) string {
	s := r.toPrimitive(v, hintString)
	if !s.IsString() {
		panic(r.newTypeError("Expected a string"))
	}
	return s.str().String()
}

// ParseMonthCode checks the grammar immediately. Checking the calendar's
// set of valid codes must wait until after the options have been read.
func (r *Runtime) parseMonthCode(v Value) int {
	s := r.temporalString(v)
	if (len(s) == 3 || len(s) == 4 && s[3] == 'L') && s[0] == 'M' && isoDigit(s[1]) && isoDigit(s[2]) {
		n := int(s[1]-'0')*10 + int(s[2]-'0')
		if len(s) == 4 {
			if n == 0 {
				return -100
			} // M00L is grammatical but unsupported
			return -n
		}
		if n != 0 {
			return n
		}
	}
	panic(r.newRangeError("Invalid month code: %s", s))
}

type temporalClock [6]int

func (r *Runtime) timeArgs(args []Value) temporalClock {
	var clock temporalClock
	for i, v := range args[:min(len(args), len(clock))] {
		if !v.IsUndefined() {
			clock[i] = r.temporalInteger(v)
		}
	}
	return clock
}

func (t temporalClock) regulate(r *Runtime, reject bool) int64 {
	var ns int64
	for i, n := range t {
		u := unitHour + temporalUnit(i)
		last := int(unitsPerParent[u]) - 1
		if reject && (n < 0 || n > last) {
			panic(r.newRangeError("Invalid time"))
		}
		ns += int64(min(last, max(0, n))) * unitNS[u]
	}
	return ns
}

type temporalFields struct {
	year, month, code, day      int
	era                         string
	eraYear                     int
	hasYear, hasEra, hasEraYear bool
	clock                       temporalClock
	offset                      utcOffset
	zone                        *temporalZone
}

func (r *Runtime) positiveField(v Value) int {
	n := r.temporalInteger(v)
	if n < 1 {
		panic(r.newRangeError("Expected a positive integer"))
	}
	return n
}

func (f *temporalFields) readEra(r *Runtime, o *Object) {
	if v := r.optGet(o, "era"); !v.IsUndefined() {
		f.era, f.hasEra = r.toString(v).String(), true
	}
	if v := r.optGet(o, "eraYear"); !v.IsUndefined() {
		f.eraYear, f.hasEraYear = r.temporalInteger(v), true
	}
}

// PrepareCalendarFields, ToTemporalTimeRecord and CalendarMergeFields.
// Access and convert in lexicographic order, once each, including for
// proxies. When merging, the original fields come from the internal slots.
func (r *Runtime) readTemporalFields(k temporalKind, cal calendar.ID, o *Object, base *temporalValue) temporalFields {
	var f temporalFields
	date, clock := k.hasDate() || k == temporalRelative, k.hasClock() || k == temporalRelative
	zone := k == temporalZonedDateTime || k == temporalRelative
	if base != nil {
		for i := range f.clock {
			f.clock[i] = timeField(base.ns, unitHour+temporalUnit(i))
		}
		if zone {
			f.zone, f.offset = base.zone, base.utcOffset()
		}
	}
	any := false
	if date {
		if k != temporalPlainYearMonth {
			if v := r.optGet(o, "day"); !v.IsUndefined() {
				f.day = r.positiveField(v)
				any = true
			}
		}
		if cal.HasEra() {
			f.readEra(r, o)
			any = any || f.hasEra || f.hasEraYear
		}
	}
	readTime := func(u temporalUnit) {
		if v := r.optGet(o, durationUnits[u].unit); !v.IsUndefined() {
			f.clock[u-unitHour] = r.temporalInteger(v)
			any = true
		}
	}
	if clock {
		readTime(unitHour)
		readTime(unitMicrosecond)
		readTime(unitMillisecond)
		readTime(unitMinute)
	}
	if date {
		if v := r.optGet(o, "month"); !v.IsUndefined() {
			f.month = r.positiveField(v)
			any = true
		}
		if v := r.optGet(o, "monthCode"); !v.IsUndefined() {
			f.code = r.parseMonthCode(v)
			any = true
		}
	}
	if clock {
		readTime(unitNanosecond)
	}
	if zone {
		if v := r.optGet(o, "offset"); !v.IsUndefined() {
			off, ok := parseUTCOffset(r.temporalString(v))
			if !ok {
				panic(r.newRangeError("Invalid UTC offset"))
			}
			off.matchMinutes = false
			f.offset = off
			any = true
		}
	}
	if clock {
		readTime(unitSecond)
	}
	if zone && base == nil {
		if v := r.optGet(o, "timeZone"); !v.IsUndefined() {
			f.zone = r.toTemporalZone(v)
		} else if k == temporalZonedDateTime {
			panic(r.newTypeError("timeZone is required"))
		}
	}
	if date {
		if v := r.optGet(o, "year"); !v.IsUndefined() {
			f.year, f.hasYear = r.temporalInteger(v), true
			any = true
		}
	}
	if !any && (k == temporalPlainTime || base != nil) {
		panic(r.newTypeError("No recognized Temporal fields"))
	}
	if base != nil && date {
		d := cal.Date(base.days)
		if f.month == 0 && f.code == 0 {
			f.code = cal.MonthCode(d.Year, d.Month)
		}
		if f.day == 0 && k != temporalPlainYearMonth {
			f.day = d.Day
		}
		if !f.hasYear && !f.hasEra && !f.hasEraYear && k != temporalPlainMonthDay {
			f.year, f.hasYear = d.Year, true
		}
	}
	return f
}

// CalendarResolveFields checks completeness before consistency. When a
// year is supplied for a month-day, constrain against that year first,
// then find the calendar's ISO reference date.
func (f temporalFields) date(r *Runtime, k temporalKind, cal calendar.ID, reject bool) int64 {
	md := k == temporalPlainMonthDay
	if k == temporalPlainYearMonth {
		f.day = 1
	}
	needYear := !md || cal != calendar.ISO && (f.month != 0 || f.code == 0)
	if needYear && !f.hasYear && !f.hasEraYear || f.hasEra != f.hasEraYear || f.day == 0 || f.month == 0 && f.code == 0 {
		panic(r.newTypeError("Incomplete date fields"))
	}
	if f.hasEra {
		year, ok := cal.EraYear(f.era, f.eraYear)
		if !ok || f.hasYear && f.year != year {
			panic(r.newRangeError("Invalid era or era year"))
		}
		f.year, f.hasYear = year, true
	}
	if f.code != 0 && !cal.ValidCode(f.code) {
		panic(r.newRangeError("Invalid month code for calendar"))
	}
	if !f.hasYear && cal == calendar.ISO {
		f.year, f.hasYear = 1972, true
	}
	if f.hasYear {
		if (!md || cal != calendar.ISO) && (f.year < -300000 || f.year > 300000) {
			panic(r.newRangeError("Invalid year"))
		}
		if f.code != 0 {
			m, ok := cal.Ordinal(f.year, f.code)
			if !ok && reject || f.month != 0 && m != f.month {
				panic(r.newRangeError("Month and monthCode do not match"))
			}
			f.month = m
		}
		maxMonth := cal.MonthsInYear(f.year)
		if reject && f.month > maxMonth {
			panic(r.newRangeError("Invalid month"))
		}
		f.month = min(f.month, maxMonth)
		last := cal.DaysInMonth(f.year, f.month)
		if reject && f.day > last {
			panic(r.newRangeError("Invalid day"))
		}
		f.day = min(f.day, last)
		if !md {
			return cal.Days(calendar.Date{Year: f.year, Month: f.month, Day: f.day})
		}
		f.code = cal.MonthCode(f.year, f.month)
	}
	days, ok := cal.MonthDay(f.code, f.day, reject)
	if !ok {
		panic(r.newRangeError("Invalid month-day"))
	}
	return days
}

func (x temporalValue) partialDate(r *Runtime, k temporalKind) temporalValue {
	d := x.cal.Date(x.days)
	x = x.plain(k)
	if k == temporalPlainYearMonth {
		x.days -= int64(d.Day - 1)
	} else {
		x.days, _ = x.cal.MonthDay(x.cal.MonthCode(d.Year, d.Month), d.Day, false)
	}
	return x
}

func (x temporalValue) completeDate(r *Runtime, item Value) temporalValue {
	if !item.IsObject() {
		panic(r.newTypeError("Date fields must be an object"))
	}
	d := x.cal.Date(x.days)
	f := temporalFields{code: x.cal.MonthCode(d.Year, d.Month)}
	if x.kind == temporalPlainYearMonth {
		f.year, f.hasYear = d.Year, true
		if v := r.optGet(item.obj(), "day"); !v.IsUndefined() {
			f.day = r.positiveField(v)
		}
	} else {
		f.day = d.Day
		if x.cal.HasEra() {
			f.readEra(r, item.obj())
		}
		if v := r.optGet(item.obj(), "year"); !v.IsUndefined() {
			f.year, f.hasYear = r.temporalInteger(v), true
		}
	}
	x.kind = temporalPlainDate
	x.days = f.date(r, x.kind, x.cal, false)
	return x
}

type temporalOptions struct {
	disambiguation, offset string
	reject                 bool
}

func (r *Runtime) temporalOptions(k temporalKind, options Value, with bool) temporalOptions {
	opts := r.getOptionsObject(options)
	var o temporalOptions
	if k == temporalZonedDateTime || k == temporalRelative {
		def := "reject"
		if with {
			def = "prefer"
		}
		o.disambiguation = r.disambiguation(opts)
		o.offset = r.offsetOption(opts, def)
	}
	o.reject = r.overflow(opts)
	return o
}

func (f temporalFields) interpret(r *Runtime, k temporalKind, cal calendar.ID, o temporalOptions) temporalValue {
	x := temporalValue{kind: k, cal: cal, zone: f.zone}
	if k != temporalPlainTime {
		x.days = f.date(r, k, cal, o.reject)
	}
	if k.hasClock() || k == temporalRelative {
		x.ns = f.clock.regulate(r, o.reject)
	}
	if f.zone != nil {
		x = x.inZone(f.zone.interpret(r, x.temporalTime, f.offset, o.disambiguation, o.offset, false))
	} else if k == temporalRelative {
		x = x.plain(temporalPlainDate)
	}
	return x.checked(r)
}

func (x temporalValue) with(r *Runtime, fields, options Value) temporalValue {
	if !fields.IsObject() {
		panic(r.newTypeError("Expected an object"))
	}
	if t := temporalData(fields); t != nil && t.kind != temporalInstant {
		panic(r.newTypeError("Invalid partial Temporal object"))
	}
	o := fields.obj()
	if !r.optGet(o, "calendar").IsUndefined() || !r.optGet(o, "timeZone").IsUndefined() {
		panic(r.newTypeError("Unexpected calendar or timeZone"))
	}
	f := r.readTemporalFields(x.kind, x.cal, o, &x)
	return f.interpret(r, x.kind, x.cal, r.temporalOptions(x.kind, options, true))
}

// ToTemporalDate, ToTemporalTime and the other ToTemporal operations.
// Return a record, not a temporary JS object. Only from() itself exposes
// a new instance. Existing instances bypass user-defined accessors.
func (r *Runtime) toTemporal(k temporalKind, v, options Value) temporalValue {
	src := temporalData(v)
	if k == temporalInstant {
		if src != nil && (src.kind == temporalInstant || src.kind == temporalZonedDateTime) {
			return temporalValue{kind: k, temporalTime: src.instant()}
		}
		v = r.toPrimitive(v, hintString)
	} else if v.IsObject() {
		var cal calendar.ID
		if src != nil && src.kind.hasDate() {
			cal = src.cal
		}
		if src != nil {
			if src.kind == k {
				r.temporalOptions(k, options, false)
				return *src
			}
			if src.kind == temporalPlainDateTime || src.kind == temporalZonedDateTime || src.kind == temporalPlainDate {
				if k == temporalRelative {
					if src.kind == temporalZonedDateTime {
						return *src
					}
					return src.plain(temporalPlainDate)
				}
				if k == temporalPlainDate || k == temporalPlainDateTime || k == temporalPlainTime && src.kind != temporalPlainDate {
					r.temporalOptions(k, options, false)
					return src.plain(k).checked(r)
				}
			}
		}
		if k != temporalPlainTime && (src == nil || !src.kind.hasDate()) {
			if c := r.optGet(v.obj(), "calendar"); !c.IsUndefined() {
				cal = r.toTemporalCalendar(c)
			}
		}
		f := r.readTemporalFields(k, cal, v.obj(), nil)
		return f.interpret(r, k, cal, r.temporalOptions(k, options, false))
	}
	if !v.IsString() {
		panic(r.newTypeError("Expected a Temporal object or string"))
	}
	s, ok := parseTemporal(v.str().String(), k)
	if !ok {
		panic(r.newRangeError("Invalid Temporal string"))
	}
	x := temporalValue{kind: k, temporalTime: s.wall}
	if k == temporalInstant {
		x.temporalTime = s.wall.addNS(-s.offset.ns)
		return x.checked(r)
	}
	if (k == temporalZonedDateTime || k == temporalRelative) && s.zone != "" {
		x.zone = r.temporalZoneID(s.zone)
	}
	if s.calendar != "" && k != temporalPlainTime {
		x.cal = r.calendarID(s.calendar)
	}
	o := r.temporalOptions(k, options, false)
	switch k {
	case temporalPlainYearMonth, temporalPlainMonthDay:
		if k == temporalPlainYearMonth || x.cal != calendar.ISO {
			x.checked(r)
		}
		x = x.partialDate(r, k)
	case temporalPlainDate, temporalPlainTime:
		x = x.plain(k)
	case temporalZonedDateTime, temporalRelative:
		if x.zone == nil {
			x = x.plain(temporalPlainDate)
		} else {
			x = x.inZone(x.zone.interpret(r, x.temporalTime, s.offset, o.disambiguation, o.offset, !s.hasTime))
		}
	}
	return x.checked(r)
}
