package js

import (
	"math"
	"strconv"

	"github.com/adrianliechti/scout/js/internal/calendar"
)

const (
	precisionAuto   = -1
	precisionMinute = -2
)

type temporalFormat struct {
	calendar, zone, offset string
	digits                 int
	step                   int64
	mode                   string
	instantZone            *temporalZone
}

// ToSecondsStringPrecisionRecord. Each conversion is observable, even
// when smallestUnit will override fractionalSecondDigits.
func (r *Runtime) temporalFormat(kind temporalKind, v Value) temporalFormat {
	f := temporalFormat{digits: precisionAuto, step: 1, mode: "trunc"}
	if v.IsUndefined() {
		return f
	}
	o := r.getOptionsObject(v)
	if kind.hasDate() {
		f.calendar = r.getStringOption(o, "calendarName", "Temporal", []string{"auto", "always", "never", "critical"}, "auto")
		if !kind.hasClock() {
			return f
		}
	}
	if digits := r.optGet(o, "fractionalSecondDigits"); !digits.IsUndefined() {
		if digits.IsNumber() {
			n := math.Floor(digits.num())
			if !(n >= 0 && n <= 9) {
				panic(r.newRangeError("Invalid fractionalSecondDigits"))
			}
			f.digits = int(n)
		} else if r.toString(digits).String() != "auto" {
			panic(r.newRangeError("Invalid fractionalSecondDigits"))
		}
	}
	if kind == temporalZonedDateTime {
		f.offset = r.getStringOption(o, "offset", "Temporal", []string{"auto", "never"}, "auto")
	}
	f.mode = r.roundingMode(o, "trunc")
	u := r.temporalUnit(r.optGet(o, "smallestUnit"))
	var zone Value
	switch kind {
	case temporalInstant:
		zone = r.optGet(o, "timeZone")
	case temporalZonedDateTime:
		f.zone = r.getStringOption(o, "timeZoneName", "Temporal", []string{"auto", "critical", "never"}, "auto")
	}
	switch {
	case u == unitUnset:
		if f.digits >= 0 {
			for i := f.digits; i < 9; i++ {
				f.step *= 10
			}
		}
	case u == unitMinute && kind != temporalDuration:
		f.digits, f.step = precisionMinute, nsMinute
	case u >= unitSecond && u <= unitNanosecond:
		f.digits, f.step = int(u-unitSecond)*3, unitNS[u]
	default:
		panic(r.newRangeError("Invalid smallestUnit"))
	}
	if kind == temporalInstant && !zone.IsUndefined() {
		f.instantZone = r.toTemporalZone(zone)
	}
	return f
}

func appendTwo(b []byte, n int) []byte { return append(b, '0'+byte(n/10), '0'+byte(n%10)) }

func appendISOYear(b []byte, y int) []byte {
	if y < 0 || y > 9999 {
		if y < 0 {
			b = append(b, '-')
			y = -y
		} else {
			b = append(b, '+')
		}
		b = appendTwo(b, y/10000)
		y %= 10000
	}
	return appendTwo(appendTwo(b, y/100), y%100)
}

func appendFraction(b []byte, ns int64, digits int) []byte {
	if digits == 0 || digits == precisionAuto && ns == 0 {
		return b
	}
	b = append(b, '.')
	for place := int64(100000000); place > 0 && digits != 0; place /= 10 {
		b = append(b, '0'+byte(ns/place))
		ns %= place
		if digits > 0 {
			digits--
		} else if ns == 0 {
			break
		}
	}
	return b
}

func appendClock(b []byte, ns int64, digits int) []byte {
	b = appendTwo(b, int(ns/nsHour))
	b = appendTwo(append(b, ':'), int(ns/nsMinute%60))
	if digits == precisionMinute {
		return b
	}
	b = appendTwo(append(b, ':'), int(ns/nsSecond%60))
	return appendFraction(b, ns%nsSecond, digits)
}

func appendOffset(b []byte, ns int64, rounded bool) []byte {
	if rounded {
		ns = roundOffset(ns)
	}
	if ns < 0 {
		b = append(b, '-')
		ns = -ns
	} else {
		b = append(b, '+')
	}
	if ns%nsMinute == 0 {
		return appendClock(b, ns, precisionMinute)
	}
	return appendClock(b, ns, precisionAuto)
}

func appendAnnotation(b []byte, prefix, name, show string) []byte {
	b = append(b, '[')
	if show == "critical" {
		b = append(b, '!')
	}
	b = append(b, prefix...)
	b = append(b, name...)
	return append(b, ']')
}

// Write into a stack buffer, then allocate the result with its String
// header in one block (including expanded years and both annotations).
func (x temporalValue) toString(r *Runtime, options Value) Value {
	f := r.temporalFormat(x.kind, options)
	if f.step != 1 {
		if x.kind == temporalZonedDateTime {
			x = x.inZone(x.instant().roundTime(f.step, f.mode, true))
		} else {
			x.temporalTime = x.temporalTime.roundTime(f.step, f.mode, x.kind == temporalInstant)
			x.checked(r)
		}
	}
	if f.instantZone != nil {
		x.offset = int32(f.instantZone.offsetAt(x.temporalTime) / nsSecond)
		x.temporalTime = x.temporalTime.addNS(int64(x.offset) * nsSecond)
	}
	var buf [128]byte
	b := buf[:0]
	full := x.cal != calendar.ISO || f.calendar == "always" || f.calendar == "critical"
	if x.kind != temporalPlainTime {
		d := calendar.ISODate(x.days)
		if full || x.kind != temporalPlainMonthDay {
			b = append(appendISOYear(b, d.Year), '-')
		}
		b = appendTwo(b, d.Month)
		if full || x.kind != temporalPlainYearMonth {
			b = appendTwo(append(b, '-'), d.Day)
		}
	}
	if x.kind.hasClock() || x.kind == temporalInstant {
		if len(b) > 0 {
			b = append(b, 'T')
		}
		b = appendClock(b, x.ns, f.digits)
	}
	if x.kind == temporalInstant && f.instantZone == nil {
		b = append(b, 'Z')
	} else if (x.kind == temporalZonedDateTime || f.instantZone != nil) && f.offset != "never" {
		b = appendOffset(b, x.utcOffset().ns, true)
	}
	if x.kind == temporalZonedDateTime && f.zone != "never" {
		b = appendAnnotation(b, "", x.zone.id, f.zone)
	}
	if full && f.calendar != "never" {
		b = appendAnnotation(b, "u-ca=", x.cal.String(), f.calendar)
	}
	return strVal(copyASCII(b))
}

func (d temporalDurationFields) toString(r *Runtime, options Value) Value {
	f := r.temporalFormat(temporalDuration, options)
	if f.step != 1 {
		t := d.elapsed(unitHour).roundElapsed(unitNanosecond, f.step, f.mode)
		rounded := t.duration(min(d.largest(), unitSecond))
		for i := unitYear; i <= unitDay; i++ {
			rounded[i] += d[i]
		}
		d = rounded.checked(r)
	}
	var buf [160]byte
	b := buf[:0]
	if d.sign() < 0 {
		b = append(b, '-')
		d = d.negated()
	}
	b = append(b, 'P')
	for i := unitYear; i <= unitDay; i++ {
		if d[i] != 0 {
			b = append(strconv.AppendInt(b, int64(d[i]), 10), "YMWD"[i])
		}
	}
	s := d.elapsed(unitSecond)
	seconds := s != (temporalTime{}) || d.largest() >= unitSecond || f.digits != precisionAuto
	if d[unitHour] != 0 || d[unitMinute] != 0 || seconds {
		b = append(b, 'T')
		if n := d[unitHour]; n != 0 {
			b = append(strconv.AppendInt(b, int64(n), 10), 'H')
		}
		if n := d[unitMinute]; n != 0 {
			b = append(strconv.AppendInt(b, int64(n), 10), 'M')
		}
		if seconds {
			b = strconv.AppendInt(b, s.seconds(), 10)
			b = append(appendFraction(b, s.ns%nsSecond, f.digits), 'S')
		}
	}
	return strVal(copyASCII(b))
}
