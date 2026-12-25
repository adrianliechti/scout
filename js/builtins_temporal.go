package js

import (
	"math"

	"github.com/adrianliechti/scout/js/internal/calendar"
)

// Temporal intrinsics. Each realm builds the namespace and its prototypes
// on first use. Native slots, not public properties, identify instances.
type temporalKind uint8

const (
	temporalPlainDate temporalKind = iota
	temporalPlainTime
	temporalPlainDateTime
	temporalZonedDateTime
	temporalDuration
	temporalInstant
	temporalPlainYearMonth
	temporalPlainMonthDay
	numTemporalKinds
	temporalAny      // ISO parser goal for calendar and time zone identifiers
	temporalRelative // GetTemporalRelativeToOption
)

var temporalNames = [numTemporalKinds]string{
	"PlainDate", "PlainTime", "PlainDateTime", "ZonedDateTime", "Duration", "Instant", "PlainYearMonth", "PlainMonthDay",
}

func (k temporalKind) hasDate() bool {
	return k == temporalPlainDate || k == temporalPlainDateTime || k == temporalZonedDateTime || k == temporalPlainYearMonth || k == temporalPlainMonthDay
}
func (k temporalKind) hasClock() bool {
	return k == temporalPlainTime || k == temporalPlainDateTime || k == temporalZonedDateTime
}

// For ZonedDateTime store the local date/time and the offset in seconds
// at that instant. This makes component getters independent of zone lookup.
// Instant stores UTC. Partial dates retain the ISO reference day/year.
type temporalValue struct {
	temporalTime
	zone   *temporalZone
	offset int32
	cal    calendar.ID
	kind   temporalKind
}

func (x temporalValue) instant() temporalTime {
	return x.temporalTime.addNS(-int64(x.offset) * nsSecond)
}
func (x temporalValue) utcOffset() utcOffset {
	return utcOffset{present: true, ns: int64(x.offset) * nsSecond}
}

func (x temporalValue) inZone(instant temporalTime) temporalValue {
	offset := x.zone.offsetAt(instant)
	x.temporalTime = instant.addNS(offset)
	x.offset = int32(offset / nsSecond)
	x.kind = temporalZonedDateTime
	return x
}

func (x temporalValue) plain(kind temporalKind) temporalValue {
	x.kind, x.zone, x.offset = kind, nil, 0
	if kind == temporalPlainTime {
		x.days, x.cal = 0, calendar.ISO
	}
	if !kind.hasClock() {
		x.ns = 0
	}
	return x
}

func (x temporalValue) checked(r *Runtime) temporalValue {
	var valid bool
	switch x.kind {
	case temporalInstant, temporalZonedDateTime:
		valid = x.instant().validInstant()
	case temporalPlainYearMonth:
		valid = x.validYearMonth()
	case temporalPlainDateTime:
		valid = x.validDateTime()
	default:
		valid = x.validDate()
	}
	if !valid {
		panic(r.newRangeError("Temporal value outside the supported range"))
	}
	return x
}

// Allocate the JS object, extension and immutable data together. An
// operation on Temporal values creates only the object it returns.
func temporalObject[T temporalValue | temporalDurationFields](r *Runtime, kind temporalKind, data T, nt *Object) Value {
	proto := r.getPrototypeFromConstructor(nt, r.temporalProto[kind])
	o := &struct {
		extObject
		data T
	}{data: data}
	return objVal(o.init(Object{shape: r.rootShape, proto: proto, flags: objExtensible}, objExt{internal: &o.data}))
}

func (r *Runtime) newTemporal(x temporalValue, nt *Object) Value {
	return temporalObject(r, x.kind, x.checked(r), nt)
}

func temporalData(v Value) *temporalValue {
	if !v.IsObject() {
		return nil
	}
	x, _ := v.obj().internal().(*temporalValue)
	return x
}

func (r *Runtime) thisTemporal(v Value, k temporalKind) temporalValue {
	if x := temporalData(v); x != nil && x.kind == k {
		return *x
	}
	panic(r.newTypeError("Incompatible receiver for Temporal.%s", temporalNames[k]))
}

func (r *Runtime) initTemporal() {
	ns := r.newPlainObject()
	r.setOwn(ns, symToStringTag, StringValue("Temporal"), propConfigurable)
	r.defineGlobalBuiltin(r.atoms.internGo("Temporal"), objVal(ns))
	r.initTemporalNow(ns)
	for k, name := range temporalNames {
		kind := temporalKind(k)
		proto := r.newPlainObject()
		r.temporalProto[kind] = proto
		length := [...]int{3, 0, 3, 2, 0, 1, 2, 2}[kind]
		ctor := r.newNativeCtor(name, length, func(r *Runtime, this Value, args []Value) Value {
			panic(r.newTypeError("Constructor Temporal.%s requires 'new'", name))
		}, func(r *Runtime, args []Value, nt *Object) Value {
			return r.constructTemporal(kind, args, nt)
		}, proto)
		r.defineValue(ns, name, objVal(ctor))
		r.setOwn(proto, symToStringTag, StringValue("Temporal."+name), propConfigurable)
		r.defineFunc(proto, "valueOf", 0, func(r *Runtime, this Value, args []Value) Value {
			panic(r.newTypeError("Cannot convert Temporal.%s to a primitive value", name))
		})
		if kind == temporalDuration {
			r.initTemporalDuration(ctor, proto)
			continue
		}
		r.defineFunc(ctor, "from", 1, func(r *Runtime, this Value, args []Value) Value {
			return r.newTemporal(r.toTemporal(kind, arg(args, 0), arg(args, 1)), nil)
		})
		if kind != temporalPlainMonthDay {
			r.defineFunc(ctor, "compare", 2, func(r *Runtime, this Value, args []Value) Value {
				a := r.toTemporal(kind, arg(args, 0), Undefined)
				b := r.toTemporal(kind, arg(args, 1), Undefined)
				return Int(int64(a.instant().cmp(b.instant())))
			})
		}
		if kind == temporalInstant {
			r.defineFunc(ctor, "fromEpochMilliseconds", 1, func(r *Runtime, this Value, args []Value) Value {
				return r.newTemporal(temporalValue{kind: temporalInstant, temporalTime: r.epochMillis(r.toNumber(arg(args, 0)))}, nil)
			})
			r.defineFunc(ctor, "fromEpochNanoseconds", 1, func(r *Runtime, this Value, args []Value) Value {
				return r.newTemporal(temporalValue{kind: temporalInstant, temporalTime: r.epochNanos(arg(args, 0))}, nil)
			})
		}
		r.initTemporalGetters(proto, kind)
		r.initTemporalMethods(proto, kind)
	}
}

func (r *Runtime) initTemporalNow(ns *Object) {
	now := r.newPlainObject()
	r.defineValue(ns, "Now", objVal(now))
	r.setOwn(now, symToStringTag, StringValue("Temporal.Now"), propConfigurable)
	r.defineFunc(now, "instant", 0, func(r *Runtime, this Value, args []Value) Value {
		return r.newTemporal(temporalValue{kind: temporalInstant, temporalTime: temporalNow()}, nil)
	})
	r.defineFunc(now, "timeZoneId", 0, func(r *Runtime, this Value, args []Value) Value {
		return strVal(r.systemZone().name)
	})
	for _, item := range [...]struct {
		name string
		kind temporalKind
	}{
		{"plainDateTimeISO", temporalPlainDateTime}, {"zonedDateTimeISO", temporalZonedDateTime},
		{"plainDateISO", temporalPlainDate}, {"plainTimeISO", temporalPlainTime},
	} {
		r.defineFunc(now, item.name, 0, func(r *Runtime, this Value, args []Value) Value {
			var z *temporalZone
			if v := arg(args, 0); v.IsUndefined() {
				z = r.systemZone()
			} else {
				z = r.toTemporalZone(v)
			}
			x := temporalValue{zone: z}.inZone(temporalNow())
			if item.kind != temporalZonedDateTime {
				x = x.plain(item.kind)
			}
			return r.newTemporal(x, nil)
		})
	}
}

// temporalInteger implements ToIntegerWithTruncation. Saturate oversized
// finite values so constraining a field still chooses the correct end.
func (r *Runtime) temporalInteger(v Value) int {
	n := r.toNumber(v)
	if math.IsNaN(n) || math.IsInf(n, 0) {
		panic(r.newRangeError("Invalid Temporal field"))
	}
	// For ISO month-days, even a year outside the representable
	// range participates in the Gregorian leap-year test.
	if math.Abs(n) > 1e9 {
		n = math.Copysign(1e9, n) + math.Mod(n, 400)
	}
	return int(n)
}

func (r *Runtime) constructTemporal(kind temporalKind, args []Value, nt *Object) Value {
	x := temporalValue{kind: kind}
	var y, m, d int
	switch kind {
	case temporalDuration:
		var duration temporalDurationFields
		for i, v := range args[:min(len(args), len(duration))] {
			if !v.IsUndefined() {
				duration[i] = r.durationInteger(v)
			}
		}
		return r.newDuration(duration, nt)
	case temporalInstant:
		x.temporalTime = r.epochNanos(arg(args, 0))
		return r.newTemporal(x, nt)
	case temporalZonedDateTime:
		instant := r.epochNanos(arg(args, 0))
		z := arg(args, 1)
		if !z.IsString() {
			panic(r.newTypeError("Time zone must be a string"))
		}
		x.zone = r.temporalZoneID(z.str().String())
		x.cal = r.constructorCalendar(arg(args, 2))
		return r.newTemporal(x.inZone(instant), nt)
	case temporalPlainMonthDay:
		m, d = r.temporalInteger(arg(args, 0)), r.temporalInteger(arg(args, 1))
		x.cal = r.constructorCalendar(arg(args, 2))
		y = 1972
		if v := arg(args, 3); !v.IsUndefined() {
			y = r.temporalInteger(v)
		}
	case temporalPlainYearMonth:
		y, m = r.temporalInteger(arg(args, 0)), r.temporalInteger(arg(args, 1))
		x.cal = r.constructorCalendar(arg(args, 2))
		d = 1
		if v := arg(args, 3); !v.IsUndefined() {
			d = r.temporalInteger(v)
		}
	case temporalPlainTime:
		x.ns = r.timeArgs(args).regulate(r, true)
		return r.newTemporal(x, nt)
	case temporalPlainDate, temporalPlainDateTime:
		y, m, d = r.temporalInteger(arg(args, 0)), r.temporalInteger(arg(args, 1)), r.temporalInteger(arg(args, 2))
		if kind == temporalPlainDate {
			x.cal = r.constructorCalendar(arg(args, 3))
		} else {
			time := r.timeArgs(args[min(3, len(args)):])
			x.cal = r.constructorCalendar(arg(args, 9))
			x.ns = time.regulate(r, true)
		}
	}
	if m < 1 || m > 12 || d < 1 || d > calendar.ISOMonthDays(y, m) {
		panic(r.newRangeError("Invalid ISO date"))
	}
	x.days = calendar.ISODays(y, m, d)
	return r.newTemporal(x, nt)
}

func (r *Runtime) initTemporalGetters(p *Object, kind temporalKind) {
	getter := func(name string, get func(*Runtime, temporalValue) Value) {
		r.defineGetter(p, r.atoms.internGo(name), name, func(r *Runtime, this Value, args []Value) Value {
			return get(r, r.thisTemporal(this, kind))
		}, nil)
	}
	if kind == temporalInstant || kind == temporalZonedDateTime {
		getter("epochMilliseconds", func(r *Runtime, x temporalValue) Value { return Int(x.instant().millis()) })
		getter("epochNanoseconds", func(r *Runtime, x temporalValue) Value { return bigVal(x.instant().bigNanos()) })
	}
	if kind == temporalZonedDateTime {
		getter("timeZoneId", func(r *Runtime, x temporalValue) Value { return strVal(x.zone.name) })
		getter("offsetNanoseconds", func(r *Runtime, x temporalValue) Value { return Int(x.utcOffset().ns) })
		getter("offset", func(r *Runtime, x temporalValue) Value {
			var b [12]byte
			return strVal(copyASCII(appendOffset(b[:0], x.utcOffset().ns, false)))
		})
		getter("hoursInDay", func(r *Runtime, x temporalValue) Value {
			return Number(float64(x.zone.dayLength(r, x.days)) / float64(nsHour))
		})
	}
	if kind.hasClock() {
		for i := unitHour; i <= unitNanosecond; i++ {
			getter(durationUnits[i].unit, func(r *Runtime, x temporalValue) Value { return Int(int64(timeField(x.ns, i))) })
		}
	}
	if kind.hasDate() {
		for _, name := range [...]string{"calendarId", "monthCode", "year", "month", "day", "era", "eraYear", "daysInMonth", "daysInYear", "monthsInYear", "inLeapYear", "dayOfWeek", "dayOfYear", "weekOfYear", "yearOfWeek", "daysInWeek"} {
			if kind == temporalPlainMonthDay && name != "calendarId" && name != "monthCode" && name != "day" {
				continue
			}
			if kind == temporalPlainYearMonth && (name == "day" || name == "dayOfWeek" || name == "dayOfYear" || name == "weekOfYear" || name == "yearOfWeek" || name == "daysInWeek") {
				continue
			}
			getter(name, func(r *Runtime, x temporalValue) Value { return x.calendarField(name) })
		}
	}
}

func (x temporalValue) calendarField(name string) Value {
	switch name {
	case "calendarId":
		return strVal(calendarStrings[x.cal])
	case "dayOfWeek":
		return Int(int64(calendar.Weekday(x.days)))
	case "daysInWeek":
		return Int(7)
	case "weekOfYear", "yearOfWeek":
		if x.cal != calendar.ISO {
			return Undefined
		}
		year, week := calendar.ISOWeek(x.days)
		if name == "weekOfYear" {
			return Int(int64(week))
		}
		return Int(int64(year))
	}
	d := x.cal.Date(x.days)
	switch name {
	case "year":
		return Int(int64(d.Year))
	case "month":
		return Int(int64(d.Month))
	case "monthCode":
		return strVal(monthCodes[12+x.cal.MonthCode(d.Year, d.Month)])
	case "day":
		return Int(int64(d.Day))
	case "dayOfYear":
		return Int(x.days - x.cal.YearStart(d.Year) + 1)
	case "daysInMonth":
		return Int(int64(x.cal.DaysInMonth(d.Year, d.Month)))
	case "daysInYear":
		return Int(int64(x.cal.DaysInYear(d.Year)))
	case "monthsInYear":
		return Int(int64(x.cal.MonthsInYear(d.Year)))
	case "inLeapYear":
		return Bool(x.cal.Leap(d.Year))
	case "era", "eraYear":
		era, yr := x.cal.Era(d)
		if era == "" {
			return Undefined
		}
		if name == "era" {
			return StringValue(era)
		}
		return Int(int64(yr))
	}
	return Undefined
}

var calendarStrings = func() [calendar.Dangi + 1]*String {
	var a [calendar.Dangi + 1]*String
	for i := range a {
		a[i] = sharedString(calendar.ID(i).String())
	}
	return a
}()

var monthCodes = func() [26]*String {
	var a [26]*String
	for i := 1; i <= 13; i++ {
		s := string([]byte{'M', '0' + byte(i/10), '0' + byte(i%10)})
		a[i+12] = sharedString(s)
		if i <= 12 {
			a[12-i] = sharedString(s + "L")
		}
	}
	return a
}()
