package js

import (
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/adrianliechti/scout/js/internal/calendar"
)

// Date objects (§21.4).

const (
	msPerSecond = 1000.0
	msPerMinute = 60000.0
	msPerHour   = 3600000.0
	msPerDay    = 86400000.0
	maxTimeMs   = 8.64e15
)

var weekDayNames = [7]string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}
var monthNames = [12]string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}

func floorDiv(a, b float64) float64 { return math.Floor(a / b) }

// posMod is a modulo b, for an integer b.
func posMod(a, b float64) float64 {
	if n := int64(a); float64(n) == a && n > -1<<62 && n < 1<<62 {
		m := n % int64(b)
		if m < 0 {
			m += int64(b)
		}
		return float64(m)
	}
	m := math.Mod(a, b)
	if m < 0 {
		m += b
	}
	return m
}

// §21.4.1.3 Day / TimeWithinDay
func day(t float64) float64           { return math.Floor(t / msPerDay) }
func timeWithinDay(t float64) float64 { return posMod(t, msPerDay) }

// §21.4.1.4 year computations
func daysInYear(y float64) float64 {
	if posMod(y, 4) != 0 || posMod(y, 100) == 0 && posMod(y, 400) != 0 {
		return 365
	}
	return 366
}

func dayFromYear(y float64) float64 {
	return 365*(y-1970) + math.Floor((y-1969)/4) - math.Floor((y-1901)/100) + math.Floor((y-1601)/400)
}

var cumDays = [13]float64{0, 31, 59, 90, 120, 151, 181, 212, 243, 273, 304, 334, 365}

// civil returns the year, month (from 0) and day of the month of a time that
// is not NaN.
func civil(t float64) (float64, float64, float64) {
	d := calendar.ISODate(int64(math.Floor(t / msPerDay)))
	return float64(d.Year), float64(d.Month - 1), float64(d.Day)
}

func yearFromTime(t float64) float64  { y, _, _ := civil(t); return y }
func monthFromTime(t float64) float64 { _, m, _ := civil(t); return m }
func dateFromTime(t float64) float64  { _, _, d := civil(t); return d }

func weekDay(t float64) float64 { return posMod(day(t)+4, 7) }

func hourFromTime(t float64) float64 { return posMod(math.Floor(t/msPerHour), 24) }
func minFromTime(t float64) float64  { return posMod(math.Floor(t/msPerMinute), 60) }
func secFromTime(t float64) float64  { return posMod(math.Floor(t/msPerSecond), 60) }
func msFromTime(t float64) float64   { return posMod(t, msPerSecond) }

func toIntegerF(x float64) float64 {
	if math.IsNaN(x) {
		return 0
	}
	return math.Trunc(x) + 0
}

// makeTime implements §21.4.1.28 MakeTime.
func makeTime(h, m, s, ms float64) float64 {
	if math.IsNaN(h) || math.IsNaN(m) || math.IsNaN(s) || math.IsNaN(ms) || math.IsInf(h, 0) || math.IsInf(m, 0) || math.IsInf(s, 0) || math.IsInf(ms, 0) {
		return math.NaN()
	}
	// explicit float64 conversions round each product (no fused multiply-add,
	// which Go may otherwise emit on arm64): the spec uses IEEE arithmetic
	hh := float64(toIntegerF(h) * msPerHour)
	mm := float64(toIntegerF(m) * msPerMinute)
	ss := float64(toIntegerF(s) * msPerSecond)
	return ((hh + mm) + ss) + toIntegerF(ms)
}

// makeDay implements §21.4.1.29 MakeDay.
func makeDay(year, month, date float64) float64 {
	if math.IsNaN(year) || math.IsNaN(month) || math.IsNaN(date) || math.IsInf(year, 0) || math.IsInf(month, 0) || math.IsInf(date, 0) {
		return math.NaN()
	}
	y, m, dt := toIntegerF(year), toIntegerF(month), toIntegerF(date)
	ym := y + math.Floor(m/12)
	if math.Abs(ym) > 400000 {
		return math.NaN()
	}
	mn := posMod(m, 12)
	leap := 0.0
	if daysInYear(ym) == 366 && mn >= 2 {
		leap = 1
	}
	d := dayFromYear(ym) + cumDays[int(mn)] + leap
	return d + dt - 1
}

// makeDate implements §21.4.1.30 MakeDate.
func makeDate(day, t float64) float64 {
	if math.IsNaN(day) || math.IsNaN(t) || math.IsInf(day, 0) || math.IsInf(t, 0) {
		return math.NaN()
	}
	tv := float64(day*msPerDay) + t // no fused multiply-add (see makeTime)
	if math.IsInf(tv, 0) {
		return math.NaN()
	}
	return tv
}

// timeClip implements §21.4.1.31 TimeClip.
func timeClip(t float64) float64 {
	if math.IsNaN(t) || math.IsInf(t, 0) || math.Abs(t) > maxTimeMs {
		return math.NaN()
	}
	return toIntegerF(t)
}

// localTZA returns the offset in ms of the time zone loc (§21.4.1.25).
func localTZA(loc *time.Location, t float64, isUTC bool) float64 {
	if math.IsNaN(t) {
		return 0
	}
	if isUTC {
		_, off := time.UnixMilli(int64(t)).In(loc).Zone()
		return float64(off) * 1000
	}
	_, off := time.UnixMilli(int64(t)).In(loc).Zone()
	_, off2 := time.UnixMilli(int64(t - float64(off)*1000)).In(loc).Zone()
	return float64(off2) * 1000
}

func localTime(loc *time.Location, t float64) float64 { return t + localTZA(loc, t, true) }
func utcTime(loc *time.Location, t float64) float64   { return t - localTZA(loc, t, false) }

func (r *Runtime) thisTimeValue(v Value, method string) (*Object, float64) {
	if v.IsObject() && v.obj().class == classDate {
		return v.obj(), v.obj().internal().(Value).num()
	}
	if method == "valueOf" || strings.HasPrefix(method, "get") && method != "getYear" {
		panic(r.newTypeError("this is not a Date object.")) // V8's getters
	}
	panic(r.newTypeError("Method Date.prototype.%s called on incompatible receiver %s", method, r.noSideEffectsToString(v)))
}

func setTimeValue(o *Object, t float64) { o.extend().internal = Number(t) }

func (r *Runtime) initDate() {
	proto := r.newObjectProto(r.objectProto, classObject)
	r.dateProto = proto
	ctor := r.newNativeCtor("Date", 7, func(r *Runtime, this Value, args []Value) Value {
		return strVal(asciiString(dateToString(r.zone(), nowMs(), 0)))
	}, func(r *Runtime, args []Value, nt *Object) Value {
		var tv float64
		switch len(args) {
		case 0:
			tv = nowMs()
		case 1:
			v := args[0]
			if v.IsObject() && v.obj().class == classDate {
				tv = v.obj().internal().(Value).num()
			} else {
				p := r.toPrimitive(v, hintDefault)
				if p.IsString() {
					tv = parseDate(r.zone(), p.str().String())
				} else {
					tv = r.toNumber(p)
				}
			}
			tv = timeClip(tv)
		default:
			tv = timeClip(utcTime(r.zone(), r.dateFromArgs(args)))
		}
		o := r.ordinaryCreateFromConstructor(nt, r.dateProto, classDate)
		o.extend().internal = Number(tv)
		return objVal(o)
	}, proto)
	r.defineGlobalBuiltin(r.atoms.internGo("Date"), objVal(ctor))
	r.defineFunc(ctor, "now", 0, func(r *Runtime, this Value, args []Value) Value {
		return Number(nowMs())
	})
	r.defineFunc(ctor, "parse", 1, func(r *Runtime, this Value, args []Value) Value {
		return Number(parseDate(r.zone(), r.toString(arg(args, 0)).String()))
	})
	r.defineFunc(ctor, "UTC", 7, func(r *Runtime, this Value, args []Value) Value {
		return Number(timeClip(r.dateFromArgs(args)))
	})

	getter := func(name string, local bool, f func(t float64) float64) {
		r.defineFunc(proto, name, 0, func(r *Runtime, this Value, args []Value) Value {
			_, t := r.thisTimeValue(this, name)
			if math.IsNaN(t) {
				return nanValue
			}
			if local {
				t = localTime(r.zone(), t)
			}
			return Number(f(t))
		})
	}
	getter("getDate", true, dateFromTime)
	getter("getDay", true, weekDay)
	getter("getFullYear", true, yearFromTime)
	getter("getHours", true, hourFromTime)
	getter("getMilliseconds", true, msFromTime)
	getter("getMinutes", true, minFromTime)
	getter("getMonth", true, monthFromTime)
	getter("getSeconds", true, secFromTime)
	getter("getTime", false, func(t float64) float64 { return t })
	getter("valueOf", false, func(t float64) float64 { return t })
	getter("getYear", true, func(t float64) float64 { return yearFromTime(t) - 1900 })
	getter("getUTCDate", false, dateFromTime)
	getter("getUTCDay", false, weekDay)
	getter("getUTCFullYear", false, yearFromTime)
	getter("getUTCHours", false, hourFromTime)
	getter("getUTCMilliseconds", false, msFromTime)
	getter("getUTCMinutes", false, minFromTime)
	getter("getUTCMonth", false, monthFromTime)
	getter("getUTCSeconds", false, secFromTime)
	getter("getTimezoneOffset", false, func(t float64) float64 { return (t - localTime(r.zone(), t)) / msPerMinute })

	// setters: first = index of first component (0 year .. 6 ms), n = max args
	setter := func(name string, local bool, first, n int) {
		r.defineFunc(proto, name, n, func(r *Runtime, this Value, args []Value) Value {
			o, t := r.thisTimeValue(this, name)
			vals := make([]float64, 0, n)
			for i := 0; i < n && i < len(args); i++ {
				vals = append(vals, r.toNumber(args[i]))
			}
			if len(vals) == 0 {
				vals = append(vals, math.NaN())
			}
			if math.IsNaN(t) {
				if first != 0 {
					return nanValue
				}
				t = 0
			} else if local {
				t = localTime(r.zone(), t)
			}
			c := [7]float64{yearFromTime(t), monthFromTime(t), dateFromTime(t), hourFromTime(t), minFromTime(t), secFromTime(t), msFromTime(t)}
			for i, v := range vals {
				c[first+i] = v
			}
			nt := makeDate(makeDay(c[0], c[1], c[2]), makeTime(c[3], c[4], c[5], c[6]))
			if local {
				nt = utcTime(r.zone(), nt)
			}
			nt = timeClip(nt)
			setTimeValue(o, nt)
			return Number(nt)
		})
	}
	setter("setDate", true, 2, 1)
	setter("setFullYear", true, 0, 3)
	setter("setHours", true, 3, 4)
	setter("setMilliseconds", true, 6, 1)
	setter("setMinutes", true, 4, 3)
	setter("setMonth", true, 1, 2)
	setter("setSeconds", true, 5, 2)
	setter("setUTCDate", false, 2, 1)
	setter("setUTCFullYear", false, 0, 3)
	setter("setUTCHours", false, 3, 4)
	setter("setUTCMilliseconds", false, 6, 1)
	setter("setUTCMinutes", false, 4, 3)
	setter("setUTCMonth", false, 1, 2)
	setter("setUTCSeconds", false, 5, 2)
	r.defineFunc(proto, "setTime", 1, func(r *Runtime, this Value, args []Value) Value {
		o, _ := r.thisTimeValue(this, "setTime")
		t := timeClip(r.toNumber(arg(args, 0)))
		setTimeValue(o, t)
		return Number(t)
	})
	r.defineFunc(proto, "setYear", 1, func(r *Runtime, this Value, args []Value) Value {
		o, t := r.thisTimeValue(this, "setYear")
		y := r.toNumber(arg(args, 0))
		if math.IsNaN(t) {
			t = 0
		} else {
			t = localTime(r.zone(), t)
		}
		if math.IsNaN(y) {
			setTimeValue(o, math.NaN())
			return nanValue
		}
		yi := toIntegerF(y)
		if yi >= 0 && yi <= 99 {
			yi += 1900
		}
		d := makeDay(yi, monthFromTime(t), dateFromTime(t))
		nt := timeClip(utcTime(r.zone(), makeDate(d, timeWithinDay(t))))
		setTimeValue(o, nt)
		return Number(nt)
	})
	strFn := func(name string, f func(t float64) string) {
		r.defineFunc(proto, name, 0, func(r *Runtime, this Value, args []Value) Value {
			_, t := r.thisTimeValue(this, name)
			if math.IsNaN(t) {
				return StringValue("Invalid Date")
			}
			return StringValue(f(t))
		})
	}
	strFn("toString", func(t float64) string { return dateToString(r.zone(), t, 0) })
	strFn("toDateString", func(t float64) string { return dateToString(r.zone(), t, 1) })
	strFn("toTimeString", func(t float64) string { return dateToString(r.zone(), t, 2) })
	locFn := func(name, required, defaults string) {
		r.defineFunc(proto, name, 0, func(r *Runtime, this Value, args []Value) Value {
			_, t := r.thisTimeValue(this, name)
			return r.dateToLocaleString(t, arg(args, 0), arg(args, 1), required, defaults)
		})
	}
	r.defineFunc(proto, "toTemporalInstant", 0, func(r *Runtime, this Value, args []Value) Value {
		_, t := r.thisTimeValue(this, "toTemporalInstant")
		r.need(lazyTemporal)
		return r.newTemporal(temporalValue{kind: temporalInstant, temporalTime: r.epochMillis(t)}, nil)
	})
	locFn("toLocaleString", "any", "all")
	locFn("toLocaleDateString", "date", "date")
	locFn("toLocaleTimeString", "time", "time")
	utc := r.defineFunc(proto, "toUTCString", 0, func(r *Runtime, this Value, args []Value) Value {
		_, t := r.thisTimeValue(this, "toUTCString")
		if math.IsNaN(t) {
			return StringValue("Invalid Date")
		}
		return StringValue(dateToString(r.zone(), t, 6))
	})
	r.setOwn(proto, r.atoms.internGo("toGMTString"), objVal(utc), propHidden)
	r.defineFunc(proto, "toISOString", 0, func(r *Runtime, this Value, args []Value) Value {
		_, t := r.thisTimeValue(this, "toISOString")
		if math.IsNaN(t) {
			panic(r.newRangeError("Invalid time value"))
		}
		return StringValue(dateToISO(t))
	})
	r.defineFunc(proto, "toJSON", 1, func(r *Runtime, this Value, args []Value) Value {
		o := r.toObject(this)
		tv := r.toPrimitive(objVal(o), hintNumber)
		if tv.IsNumber() && (math.IsNaN(tv.num()) || math.IsInf(tv.num(), 0)) {
			return Null
		}
		return r.invoke(objVal(o), r.atoms.internGo("toISOString"))
	})
	f := r.newNativeFunc("[Symbol.toPrimitive]", 1, func(r *Runtime, this Value, args []Value) Value {
		if !this.IsObject() {
			panic(r.newTypeError("Method Date.prototype [ @@toPrimitive ] called on incompatible receiver %s", r.noSideEffectsToString(this)))
		}
		h := arg(args, 0)
		if h.IsString() {
			switch h.str().String() {
			case "string", "default":
				return r.ordinaryToPrimitive(this.obj(), hintString)
			case "number":
				return r.ordinaryToPrimitive(this.obj(), hintNumber)
			}
		}
		panic(r.newTypeError("Invalid hint: %s", r.noSideEffectsToString(h)))
	})
	r.setOwn(proto, symToPrimitive, objVal(f), propConfigurable)
}

func nowMs() float64 {
	return float64(time.Now().UnixMilli())
}

func (r *Runtime) dateFromArgs(args []Value) float64 {
	if len(args) == 0 {
		return math.NaN()
	}
	var c [7]float64
	c[2] = 1
	for i := 0; i < 7 && i < len(args); i++ {
		c[i] = r.toNumber(args[i])
	}
	if len(args) == 1 {
		c[1] = 0
	}
	y := c[0]
	if !math.IsNaN(y) {
		yi := toIntegerF(y)
		if yi >= 0 && yi <= 99 {
			c[0] = 1900 + yi
		}
	}
	return makeDate(makeDay(c[0], c[1], c[2]), makeTime(c[3], c[4], c[5], c[6]))
}

func pad(n float64, w int) string {
	s := strconv.FormatInt(int64(math.Abs(n)), 10)
	for len(s) < w {
		s = "0" + s
	}
	return s
}

func yearString(y float64) string {
	if y >= 0 {
		return pad(y, 4)
	}
	return "-" + pad(-y, 4)
}

// dateToString formats a time value: 0 toString, 1 date, 2 time,
// 3 locale, 4 locale date, 5 locale time, 6 UTC string.
func dateToString(loc *time.Location, t float64, mode int) string {
	if mode == 6 {
		return weekDayNames[int(weekDay(t))] + ", " + pad(dateFromTime(t), 2) + " " + monthNames[int(monthFromTime(t))] + " " +
			yearString(yearFromTime(t)) + " " + pad(hourFromTime(t), 2) + ":" + pad(minFromTime(t), 2) + ":" + pad(secFromTime(t), 2) + " GMT"
	}
	off := localTZA(loc, t, true)
	lt := t + off
	y, mon, day := civil(lt)
	ys := yearString(y)
	date := weekDayNames[int(weekDay(lt))] + " " + monthNames[int(mon)] + " " + pad(day, 2) + " " + ys
	offMin := off / msPerMinute
	sign := "+"
	if offMin < 0 {
		sign = "-"
		offMin = -offMin
	}
	tm := pad(hourFromTime(lt), 2) + ":" + pad(minFromTime(lt), 2) + ":" + pad(secFromTime(lt), 2) + " GMT" + sign + pad(math.Floor(offMin/60), 2) + pad(posMod(offMin, 60), 2)
	if mode == 0 || mode == 2 {
		// V8 names the zone: "GMT+0100 (Central European Standard Time)"
		tm += " (" + zoneDisplayName(zoneNameOf(loc), off/msPerMinute, time.UnixMilli(int64(t)).In(loc).IsDST()) + ")"
	}
	switch mode {
	case 1:
		return date
	case 2:
		return tm
	case 3, 4, 5:
		h := hourFromTime(lt)
		ampm := "AM"
		if h >= 12 {
			ampm = "PM"
		}
		h12 := posMod(h, 12)
		if h12 == 0 {
			h12 = 12
		}
		ds := pad(mon+1, 2) + "/" + pad(day, 2) + "/" + ys
		ts := pad(h12, 2) + ":" + pad(minFromTime(lt), 2) + ":" + pad(secFromTime(lt), 2) + " " + ampm
		switch mode {
		case 4:
			return ds
		case 5:
			return ts
		}
		return ds + ", " + ts
	}
	return date + " " + tm
}

func dateToISO(t float64) string {
	y := yearFromTime(t)
	var ys string
	switch {
	case y >= 0 && y <= 9999:
		ys = pad(y, 4)
	case y < 0:
		ys = "-" + pad(-y, 6)
	default:
		ys = "+" + pad(y, 6)
	}
	return ys + "-" + pad(monthFromTime(t)+1, 2) + "-" + pad(dateFromTime(t), 2) + "T" + pad(hourFromTime(t), 2) + ":" +
		pad(minFromTime(t), 2) + ":" + pad(secFromTime(t), 2) + "." + pad(msFromTime(t), 3) + "Z"
}

// parseDate implements Date.parse: the ISO format (§21.4.1.32) and a
// lenient legacy format similar to other engines.
func parseDate(loc *time.Location, s string) float64 {
	if t, ok := parseISODate(loc, s); ok {
		return t
	}
	return parseLegacyDate(loc, s)
}

func parseISODate(loc *time.Location, s string) (float64, bool) {
	i := 0
	num := func(n int) (int, bool) {
		if i+n > len(s) {
			return 0, false
		}
		v := 0
		for j := 0; j < n; j++ {
			c := s[i+j]
			if c < '0' || c > '9' {
				return 0, false
			}
			v = v*10 + int(c-'0')
		}
		i += n
		return v, true
	}
	var year int
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		neg := s[i] == '-'
		i++
		y, ok := num(6)
		if !ok {
			return 0, false
		}
		if neg {
			if y == 0 {
				return math.NaN(), true
			}
			y = -y
		}
		year = y
	} else {
		y, ok := num(4)
		if !ok {
			return 0, false
		}
		year = y
	}
	month, dayN := 1, 1
	if i < len(s) && s[i] == '-' {
		i++
		m, ok := num(2)
		if !ok {
			return 0, false
		}
		month = m
		if i < len(s) && s[i] == '-' {
			i++
			d, ok := num(2)
			if !ok {
				return 0, false
			}
			dayN = d
		}
	}
	if i < len(s) && s[i] != 'T' && s[i] != 't' {
		if i < len(s) && (s[i] >= '0' && s[i] <= '9') {
			return math.NaN(), true
		}
		return 0, false
	}
	hasTime := false
	h, mi, sec, ms := 0, 0, 0, 0
	tz := 0
	hasTZ := false
	if i < len(s) {
		hasTime = true
		i++
		var ok bool
		if h, ok = num(2); !ok {
			return math.NaN(), true
		}
		if i >= len(s) || s[i] != ':' {
			return math.NaN(), true
		}
		i++
		if mi, ok = num(2); !ok {
			return math.NaN(), true
		}
		if i < len(s) && s[i] == ':' {
			i++
			if sec, ok = num(2); !ok {
				return math.NaN(), true
			}
			if i < len(s) && (s[i] == '.' || s[i] == ',') {
				i++
				start := i
				frac := 0
				nd := 0
				for i < len(s) && s[i] >= '0' && s[i] <= '9' {
					if nd < 3 {
						frac = frac*10 + int(s[i]-'0')
						nd++
					}
					i++
				}
				if i == start {
					return math.NaN(), true
				}
				for nd < 3 {
					frac *= 10
					nd++
				}
				ms = frac
			}
		}
		if i < len(s) {
			switch s[i] {
			case 'Z', 'z':
				hasTZ = true
				i++
			case '+', '-':
				sign := 1
				if s[i] == '-' {
					sign = -1
				}
				i++
				th, ok := num(2)
				if !ok {
					return math.NaN(), true
				}
				tm := 0
				if i < len(s) && s[i] == ':' {
					i++
				}
				if tm, ok = num(2); !ok {
					return math.NaN(), true
				}
				tz = sign * (th*60 + tm)
				hasTZ = true
			}
		}
	}
	if i != len(s) {
		return math.NaN(), true
	}
	if month < 1 || month > 12 || dayN < 1 || dayN > 31 || h > 24 || mi > 59 || sec > 59 || (h == 24 && (mi != 0 || sec != 0 || ms != 0)) {
		return math.NaN(), true
	}
	dd := makeDay(float64(year), float64(month-1), float64(dayN))
	if dateFromTime(dd*msPerDay) != float64(dayN) {
		return math.NaN(), true
	}
	t := makeDate(dd, makeTime(float64(h), float64(mi), float64(sec), float64(ms)))
	if hasTZ {
		t -= float64(tz) * msPerMinute
	} else if hasTime {
		t = utcTime(loc, t)
	}
	return timeClip(t), true
}

func isDateSpace(c rune) bool {
	switch c {
	case ' ', '\t', '\n', '\v', '\f', '\r', 0xa0, 0x202f, 0x205f, 0x3000, 0xfeff, 0x1680:
		return true
	}
	return c >= 0x2000 && c <= 0x200a
}

// parseLegacyDate parses strings like "Sat Jan 1 2000 00:00:00 GMT+0100",
// "Jan 1, 2000", "1/2/2000 10:00 PM", "2024 Apr 7 1:00 AM".
func parseLegacyDate(loc *time.Location, s string) float64 {
	i := 0
	nums, numLens := make([]int, 0, 3), make([]int, 0, 3)
	month := -1
	h, mi, sec, ms := -1, 0, 0, 0
	ampm := 0
	tzSet := false
	tz := 0
	negYear := false
	slashDate := false
	for i < len(s) {
		c, width := utf8.DecodeRuneInString(s[i:])
		switch {
		case isDateSpace(c) || c == ',':
			i += width
		case c == '(':
			depth := 0
			for i < len(s) {
				if s[i] == '(' {
					depth++
				} else if s[i] == ')' {
					depth--
					if depth == 0 {
						i++
						break
					}
				}
				i++
			}
		case c >= '0' && c <= '9':
			start := i
			v := 0
			for i < len(s) && s[i] >= '0' && s[i] <= '9' {
				if v < 1e9 {
					v = v*10 + int(s[i]-'0')
				}
				i++
			}
			if i < len(s) && s[i] == ':' && h < 0 {
				// time
				h = v
				i++
				readN := func() (int, bool) {
					st := i
					n := 0
					for i < len(s) && s[i] >= '0' && s[i] <= '9' {
						n = n*10 + int(s[i]-'0')
						i++
					}
					return n, i > st
				}
				var ok bool
				if mi, ok = readN(); !ok {
					return math.NaN()
				}
				if i < len(s) && s[i] == ':' {
					i++
					if sec, ok = readN(); !ok {
						return math.NaN()
					}
					if i < len(s) && s[i] == '.' {
						i++
						st := i
						f := 0
						nd := 0
						for i < len(s) && s[i] >= '0' && s[i] <= '9' {
							if nd < 3 {
								f = f*10 + int(s[i]-'0')
								nd++
							}
							i++
						}
						if i == st {
							return math.NaN()
						}
						for nd < 3 {
							f *= 10
							nd++
						}
						ms = f
					}
				}
				continue
			}
			if i < len(s) && (s[i] == '/' || s[i] == '-') && month < 0 && len(nums) == 0 {
				slashDate = true
			}
			if len(nums) == 3 {
				return math.NaN()
			}
			nums = append(nums, v)
			numLens = append(numLens, i-start)
			if i < len(s) && (s[i] == '/' || s[i] == '-' || s[i] == '.') {
				i++
			}
		case c == '+' || c == '-':
			if tzSet || h >= 0 {
				// time zone offset
				sign := 1
				if c == '-' {
					sign = -1
				}
				i++
				st := i
				v := 0
				for i < len(s) && s[i] >= '0' && s[i] <= '9' {
					v = v*10 + int(s[i]-'0')
					i++
				}
				n := i - st
				if n == 0 {
					return math.NaN()
				}
				if i < len(s) && s[i] == ':' {
					i++
					st2 := i
					m := 0
					for i < len(s) && s[i] >= '0' && s[i] <= '9' {
						m = m*10 + int(s[i]-'0')
						i++
					}
					if i == st2 {
						return math.NaN()
					}
					v = v*60 + m
				} else if n <= 2 {
					v *= 60
				} else {
					v = (v/100)*60 + v%100
				}
				tz = sign * v
				tzSet = true
				continue
			}
			if c == '-' && len(nums) == 0 && month >= 0 {
				negYear = true
			}
			i++
		case c == '.' || c == '/':
			i++
		case c < 128 && (c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'):
			st := i
			for i < len(s) && s[i] < 128 && (s[i] >= 'a' && s[i] <= 'z' || s[i] >= 'A' && s[i] <= 'Z') {
				i++
			}
			// A T separator belongs to the ISO grammar only. Do not
			// accept it here after fixed-width date parsing failed.
			w := s[st:i]
			switch {
			case strings.EqualFold(w, "am") || strings.EqualFold(w, "a"):
				ampm = 1
			case strings.EqualFold(w, "pm") || strings.EqualFold(w, "p"):
				ampm = 2
			case strings.EqualFold(w, "gmt") || strings.EqualFold(w, "utc") || strings.EqualFold(w, "ut") || strings.EqualFold(w, "z"):
				tzSet = true
			case len(w) >= 3:
				found := false
				for k, m := range monthNames {
					if strings.EqualFold(w[:3], m) {
						month = k
						found = true
						break
					}
				}
				if !found {
					for _, d := range weekDayNames {
						if strings.EqualFold(w[:3], d) {
							found = true
							break
						}
					}
				}
				if !found {
					switch {
					case strings.EqualFold(w, "est"):
						tz, tzSet, found = -5*60, true, true
					case strings.EqualFold(w, "edt"):
						tz, tzSet, found = -4*60, true, true
					case strings.EqualFold(w, "cst"):
						tz, tzSet, found = -6*60, true, true
					case strings.EqualFold(w, "cdt"):
						tz, tzSet, found = -5*60, true, true
					case strings.EqualFold(w, "mst"):
						tz, tzSet, found = -7*60, true, true
					case strings.EqualFold(w, "mdt"):
						tz, tzSet, found = -6*60, true, true
					case strings.EqualFold(w, "pst"):
						tz, tzSet, found = -8*60, true, true
					case strings.EqualFold(w, "pdt"):
						tz, tzSet, found = -7*60, true, true
					}
				}
				if !found {
					return math.NaN()
				}
			default:
				return math.NaN()
			}
		default:
			return math.NaN()
		}
	}
	var year, dayN int
	switch {
	case month >= 0:
		switch len(nums) {
		case 1:
			return math.NaN()
		case 2:
			if numLens[0] > 2 || nums[0] > 31 {
				year, dayN = nums[0], nums[1]
			} else {
				dayN, year = nums[0], nums[1]
			}
		default:
			return math.NaN()
		}
	case slashDate && len(nums) == 3:
		if numLens[0] > 2 || nums[0] > 31 {
			year, month, dayN = nums[0], nums[1]-1, nums[2]
		} else {
			month, dayN, year = nums[0]-1, nums[1], nums[2]
		}
	default:
		return math.NaN()
	}
	if negYear {
		year = -year
	} else if year < 100 && numLens[len(numLens)-1] <= 2 {
		if year < 50 {
			year += 2000
		} else {
			year += 1900
		}
	}
	if h < 0 {
		h = 0
	}
	if ampm != 0 {
		if h > 12 {
			return math.NaN()
		}
		if h == 12 {
			h = 0
		}
		if ampm == 2 {
			h += 12
		}
	}
	if month < 0 || month > 11 || dayN < 1 || dayN > 31 || h > 24 || mi > 59 || sec > 59 {
		return math.NaN()
	}
	t := makeDate(makeDay(float64(year), float64(month), float64(dayN)), makeTime(float64(h), float64(mi), float64(sec), float64(ms)))
	if tzSet {
		t -= float64(tz) * msPerMinute
	} else {
		t = utcTime(loc, t)
	}
	return timeClip(t)
}
