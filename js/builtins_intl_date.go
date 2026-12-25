package js

import (
	"math"
	"strconv"

	"github.com/adrianliechti/scout/js/internal/calendar"
	"github.com/adrianliechti/scout/js/internal/intl"
)

// Intl.DateTimeFormat and the toLocale*String methods of Date.

type intlDateTimeFormat struct {
	locale   string
	data     *intl.Locale
	temporal *[numTemporalKinds]*intl.DateFormatter
	o        intl.DateOptions
	f        *intl.DateFormatter
	bound    *Object
}

var dateComponents = []struct {
	name   string
	values []string
}{
	{"weekday", []string{"narrow", "short", "long"}},
	{"era", []string{"narrow", "short", "long"}},
	{"year", []string{"2-digit", "numeric"}},
	{"month", []string{"2-digit", "numeric", "narrow", "short", "long"}},
	{"day", []string{"2-digit", "numeric"}},
	{"dayPeriod", []string{"narrow", "short", "long"}},
	{"hour", []string{"2-digit", "numeric"}},
	{"minute", []string{"2-digit", "numeric"}},
	{"second", []string{"2-digit", "numeric"}},
	{"fractionalSecondDigits", nil},
	{"timeZoneName", []string{"short", "long", "shortOffset", "longOffset", "shortGeneric", "longGeneric"}},
}

func setComponent(o *intl.DateOptions, name, v string) {
	switch name {
	case "weekday":
		o.Weekday = v
	case "era":
		o.Era = v
	case "year":
		o.Year = v
	case "month":
		o.Month = v
	case "day":
		o.Day = v
	case "dayPeriod":
		o.DayPeriod = v
	case "hour":
		o.Hour = v
	case "minute":
		o.Minute = v
	case "second":
		o.Second = v
	case "timeZoneName":
		o.TimeZoneName = v
	}
}

// dateTimeOptions performs the observable part of CreateDateTimeFormat.
// Temporal formats share the resolved options but apply different defaults.
func (r *Runtime) dateTimeOptions(locales, options Value, required string, zone *temporalZone) *intlDateTimeFormat {
	req := r.canonicalizeLocaleList(locales)
	opts := r.coerceOptions(options)
	const svc = "Intl.DateTimeFormat"
	r.getStringOption(opts, "localeMatcher", svc, []string{"lookup", "best fit"}, "best fit")
	cal := r.typeOption(opts, "calendar")
	if cal != "" {
		if id, ok := calendar.Parse(cal); ok {
			cal = id.String()
		}
	}
	ns := r.numberingSystemOption(opts, svc)
	hour12 := r.getBoolOption(opts, "hour12")
	hc := r.getStringOption(opts, "hourCycle", svc, []string{"h11", "h12", "h23", "h24"}, "")
	if hour12 != 0 {
		hc = ""
	}
	optKw := map[string]string{"ca": cal, "nu": ns, "hc": hc}
	if hour12 != 0 {
		optKw["hc"] = "-" // null: drops a -u-hc keyword
	}
	res := r.intlResolve(intl.SvcDate, req, []string{"ca", "hc", "nu"}, func(k, v string, l *intl.Locale) bool {
		switch k {
		case "ca":
			return intl.SupportedCalendar(v)
		case "nu":
			return intl.IsNumberingSystem(v)
		case "hc":
			return v == "h11" || v == "h12" || v == "h23" || v == "h24"
		}
		return false
	}, optKw)
	dtf := &intlDateTimeFormat{locale: res.Tag.String(), data: res.Data}
	o := &dtf.o
	o.Hour12 = hour12
	o.Calendar = res.Keywords["ca"]
	if o.Calendar == "" {
		o.Calendar = intl.DefaultCalendar(res.Tag)
		if !intl.SupportedCalendar(o.Calendar) {
			o.Calendar = "gregory"
		}
	}
	o.NumberingSystem = res.Keywords["nu"]
	if o.NumberingSystem == "" {
		o.NumberingSystem = intl.DefaultNumberingSystem(res.Data)
	}
	if hour12 == 0 {
		o.HourCycle = res.Keywords["hc"]
	}
	tz := r.optGet(opts, "timeZone")
	if tz.IsUndefined() {
		if zone != nil {
			o.TimeZone = zone.id
		} else {
			o.TimeZone = TimeZoneID(r.zone())
		}
	} else {
		if zone != nil {
			panic(r.newTypeError("Cannot specify timeZone for a ZonedDateTime"))
		}
		name := r.toString(tz).String()
		c, ok := intl.DateTimeZone(name)
		if !ok {
			panic(r.newRangeError("Invalid time zone specified: %s", name))
		}
		o.TimeZone = c
	}
	hasExplicit := false
	for _, c := range dateComponents {
		if c.values == nil {
			v := r.optGet(opts, c.name)
			if !v.IsUndefined() {
				o.FracDigits = r.defaultNumberOption(v, 1, 3, 0, c.name)
				hasExplicit = true
			}
			continue
		}
		v := r.getStringOption(opts, c.name, svc, c.values, "")
		if v != "" {
			setComponent(o, c.name, v)
			hasExplicit = true
		}
	}
	r.getStringOption(opts, "formatMatcher", svc, []string{"basic", "best fit"}, "best fit")
	o.DateStyle = r.getStringOption(opts, "dateStyle", svc, []string{"full", "long", "medium", "short"}, "")
	o.TimeStyle = r.getStringOption(opts, "timeStyle", svc, []string{"full", "long", "medium", "short"}, "")
	if o.DateStyle != "" || o.TimeStyle != "" {
		if hasExplicit {
			panic(r.newTypeError("Invalid option : option"))
		}
		if required == "date" && o.TimeStyle != "" {
			panic(r.newTypeError("Invalid option : timeStyle"))
		}
		if required == "time" && o.DateStyle != "" {
			panic(r.newTypeError("Invalid option : dateStyle"))
		}
	}
	return dtf
}

func (r *Runtime) newDateTimeFormat(locales, options Value, required, defaults string, nt *Object) *Object {
	dtf := r.dateTimeOptions(locales, options, required, nil)
	o := dtf.o
	if o.DateStyle == "" && o.TimeStyle == "" {
		need := true
		if required == "date" || required == "any" {
			if o.Weekday != "" || o.Year != "" || o.Month != "" || o.Day != "" {
				need = false
			}
		}
		if required == "time" || required == "any" {
			if o.DayPeriod != "" || o.Hour != "" || o.Minute != "" || o.Second != "" || o.FracDigits != 0 {
				need = false
			}
		}
		if need && (defaults == "date" || defaults == "all") {
			o.Year, o.Month, o.Day = "numeric", "numeric", "numeric"
		}
		if need && (defaults == "time" || defaults == "all") {
			o.Hour, o.Minute, o.Second = "numeric", "numeric", "numeric"
		}
	}
	dtf.f = intl.NewDateFormatter(dtf.data, dtf.locale, o)
	obj := r.ordinaryCreateFromConstructor(nt, r.intlR().dateTimeFormatProto, classObject)
	obj.extend().internal = dtf
	return obj
}

// dateValue converts a format argument to a time value.
func (r *Runtime) dateValue(v Value) float64 {
	var t float64
	if v.IsUndefined() {
		t = nowMs()
	} else {
		t = timeClip(r.toNumber(v))
	}
	if math.IsNaN(t) {
		panic(r.newRangeError("Invalid time value"))
	}
	return t
}

func (r *Runtime) initDateTimeFormat(ns *Object) {
	ir := r.realm.intl
	var c *Object
	c, ir.dateTimeFormatProto = r.intlClass(ns, "DateTimeFormat", 0, func(r *Runtime, args []Value, nt *Object) Value {
		return objVal(r.newDateTimeFormat(arg(args, 0), arg(args, 1), "any", "date", nt))
	}, func(r *Runtime, this Value, args []Value) Value {
		return r.chainIntlFormat(this, r.realm.intl.dateTimeFormatCtor, r.newDateTimeFormat(arg(args, 0), arg(args, 1), "any", "date", nil))
	})
	ir.dateTimeFormatCtor = c
	r.supportedLocalesOf(c, intl.SvcDate)
	p := ir.dateTimeFormatProto
	r.defineFunc(p, "resolvedOptions", 0, func(r *Runtime, this Value, args []Value) Value {
		d := unwrapIntlFormat[intlDateTimeFormat](r, this, r.realm.intl.dateTimeFormatCtor, "UnwrapDateTimeFormat")
		o := d.o
		res := r.newPlainObject()
		r.setData(res, "locale", StringValue(d.locale))
		r.setData(res, "calendar", StringValue(o.Calendar))
		r.setData(res, "numberingSystem", StringValue(o.NumberingSystem))
		r.setData(res, "timeZone", StringValue(o.TimeZone))
		if hc := d.f.HourCycle; hc != "" {
			r.setData(res, "hourCycle", StringValue(hc))
			r.setData(res, "hour12", Bool(hc == "h11" || hc == "h12"))
		}
		if o.DateStyle == "" && o.TimeStyle == "" {
			comps := intl.ComponentsOf(d.f.Pattern)
			for _, c := range dateComponents {
				v, ok := comps[c.name]
				if !ok {
					continue
				}
				if c.name == "fractionalSecondDigits" {
					n, _ := strconv.Atoi(v)
					r.setData(res, c.name, Int(int64(n)))
					continue
				}
				r.setData(res, c.name, StringValue(v))
			}
		}
		if o.DateStyle != "" {
			r.setData(res, "dateStyle", StringValue(o.DateStyle))
		}
		if o.TimeStyle != "" {
			r.setData(res, "timeStyle", StringValue(o.TimeStyle))
		}
		return objVal(res)
	})
	r.defineFunc(p, "formatToParts", 1, func(r *Runtime, this Value, args []Value) Value {
		d := thisIntl[intlDateTimeFormat](r, this, "Intl.DateTimeFormat.prototype.formatToParts")
		f, t := d.formatValue(r, arg(args, 0))
		return r.partsArray(f.Format(t), nil)
	})
	r.defineGetter(p, r.atoms.internGo("format"), "format", func(r *Runtime, this Value, args []Value) Value {
		d := unwrapIntlFormat[intlDateTimeFormat](r, this, r.realm.intl.dateTimeFormatCtor, "UnwrapDateTimeFormat")
		return r.boundFormat(&d.bound, 1, func(r *Runtime, v Value) Value {
			f, t := d.formatValue(r, v)
			return StringValue(f.FormatString(t))
		})
	}, nil)
	rangeArgs := func(r *Runtime, d *intlDateTimeFormat, args []Value) (*intl.DateFormatter, float64, float64) {
		a, b := arg(args, 0), arg(args, 1)
		if a.IsUndefined() || b.IsUndefined() {
			panic(r.newTypeError("Both start and end are required"))
		}
		x, y := temporalData(a), temporalData(b)
		if x != nil || y != nil {
			// ToDateTimeFormattable runs on both endpoints before
			// SameTemporalType, including observable numeric coercion.
			if x == nil {
				r.toNumber(a)
			}
			if y == nil {
				r.toNumber(b)
			}
			if x == nil || y == nil || x.kind != y.kind {
				panic(r.newTypeError("Temporal types must match"))
			}
			f, ta := d.formatValue(r, a)
			_, tb := d.formatValue(r, b)
			return f, ta, tb
		}
		ta, tb := timeClip(r.toNumber(a)), timeClip(r.toNumber(b))
		if math.IsNaN(ta) || math.IsNaN(tb) {
			panic(r.newRangeError("Invalid time value"))
		}
		return d.f, ta, tb
	}
	r.defineFunc(p, "formatRange", 2, func(r *Runtime, this Value, args []Value) Value {
		d := thisIntl[intlDateTimeFormat](r, this, "Intl.DateTimeFormat.prototype.formatRange")
		f, a, b := rangeArgs(r, d, args)
		return StringValue(joinIntlParts(f.FormatRange(a, b)))
	})
	r.defineFunc(p, "formatRangeToParts", 2, func(r *Runtime, this Value, args []Value) Value {
		d := thisIntl[intlDateTimeFormat](r, this, "Intl.DateTimeFormat.prototype.formatRangeToParts")
		f, a, b := rangeArgs(r, d, args)
		return r.partsArray(f.FormatRange(a, b), nil)
	})
}

func joinIntlParts(ps []intl.Part) string {
	n := 0
	for _, p := range ps {
		n += len(p.Value)
	}
	b := make([]byte, 0, n)
	for _, p := range ps {
		b = append(b, p.Value...)
	}
	return string(b)
}

// dateToLocaleString implements Date.prototype.toLocaleString,
// toLocaleDateString and toLocaleTimeString.
func (r *Runtime) dateToLocaleString(t float64, locales, options Value, required, defaults string) Value {
	if math.IsNaN(t) {
		return StringValue("Invalid Date")
	}
	r.need(lazyIntl)
	key := required + "/" + defaults
	if locales.IsUndefined() && options.IsUndefined() {
		if f := r.localeFmt.date[key]; f != nil && r.localeFmt.dateFor[key] == r.defaultLocale()+"|"+TimeZoneID(r.zone()) {
			return StringValue(f.FormatString(t))
		}
	}
	d := r.newDateTimeFormat(locales, options, required, defaults, nil).internal().(*intlDateTimeFormat)
	if locales.IsUndefined() && options.IsUndefined() {
		if r.localeFmt.date == nil {
			r.localeFmt.date = map[string]*intl.DateFormatter{}
			r.localeFmt.dateFor = map[string]string{}
		}
		r.localeFmt.date[key] = d.f
		r.localeFmt.dateFor[key] = r.defaultLocale() + "|" + TimeZoneID(r.zone())
	}
	return StringValue(d.f.FormatString(t))
}
