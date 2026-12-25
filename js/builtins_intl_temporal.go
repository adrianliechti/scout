package js

import (
	"strings"

	"github.com/adrianliechti/scout/js/internal/calendar"
	"github.com/adrianliechti/scout/js/internal/intl"
)

// HandleDateTimeValue. Plain values use their wall fields directly and
// bypass Date's TimeClip. Neither a zone conversion nor a call to valueOf
// is appropriate, even for a date that the formatter's zone skipped.
func (d *intlDateTimeFormat) formatValue(r *Runtime, v Value) (*intl.DateFormatter, float64) {
	x := temporalData(v)
	if x == nil {
		return d.f, r.dateValue(v)
	}
	if x.kind == temporalZonedDateTime {
		panic(r.newTypeError("Use ZonedDateTime.prototype.toLocaleString"))
	}
	x.checkFormatCalendar(r, d.o.Calendar)
	if d.temporal == nil {
		d.temporal = new([numTemporalKinds]*intl.DateFormatter)
	}
	f := d.temporal[x.kind]
	if f == nil {
		f = d.temporalFormatter(r, x.kind)
		d.temporal[x.kind] = f
	}
	return f, x.formatMillis()
}

func (x temporalValue) checkFormatCalendar(r *Runtime, cal string) {
	if x.kind.hasDate() && (x.cal != calendar.ISO || x.kind == temporalPlainYearMonth || x.kind == temporalPlainMonthDay) && x.cal.String() != cal {
		panic(r.newRangeError("Calendar does not match the formatter"))
	}
}

func (x temporalValue) formatMillis() float64 {
	if x.kind == temporalZonedDateTime {
		return float64(x.instant().millis())
	}
	if x.kind.hasDate() && !x.kind.hasClock() {
		x.ns = 12 * nsHour
	}
	return float64(x.temporalTime.millis())
}

func hasDateTimeFields(o intl.DateOptions) bool {
	return o.Weekday != "" || o.Year != "" || o.Month != "" || o.Day != "" || o.DayPeriod != "" || o.Hour != "" || o.Minute != "" || o.Second != "" || o.FracDigits != 0
}

// GetDateTimeFormat and AdjustDateTimeStyleFormat. Select only components
// present in the Temporal type. Materialize at most one pattern per type,
// without re-reading the caller's options or allocating an Intl JS object.
func (d *intlDateTimeFormat) temporalFormatter(r *Runtime, k temporalKind) *intl.DateFormatter {
	o := d.o
	instant := k == temporalInstant || k == temporalZonedDateTime
	hasDate, hasTime := instant || k.hasDate(), instant || k.hasClock()
	partial := k == temporalPlainYearMonth || k == temporalPlainMonthDay
	if !instant {
		o.TimeZone, o.TimeZoneName = "UTC", ""
	}
	if o.DateStyle != "" || o.TimeStyle != "" {
		if !hasDate {
			o.DateStyle = ""
		}
		if !hasTime {
			o.TimeStyle = ""
		}
		if o.DateStyle == "" && o.TimeStyle == "" {
			panic(r.newTypeError("Style does not match the Temporal type"))
		}
		if !instant && (o.TimeStyle == "long" || o.TimeStyle == "full") {
			o.TimeStyle = "medium"
		}
		if partial {
			o.Year, o.Day = "numeric", "numeric"
			switch o.DateStyle {
			case "short":
				o.Month, o.Year = "numeric", "2-digit"
			case "medium":
				o.Month = "short"
			default:
				o.Month = "long"
			}
			o.DateStyle = ""
			if k == temporalPlainMonthDay {
				o.Year = ""
			} else {
				o.Day = ""
			}
		}
	} else {
		explicit := hasDateTimeFields(o)
		if !hasDate {
			o.Weekday, o.Year, o.Month, o.Day, o.Era = "", "", "", "", ""
		}
		if !hasTime {
			o.DayPeriod, o.Hour, o.Minute, o.Second, o.FracDigits = "", "", "", "", 0
		}
		if partial {
			o.Weekday = ""
			if k == temporalPlainMonthDay {
				o.Year, o.Era = "", ""
			} else {
				o.Day = ""
			}
		}
		if !hasDateTimeFields(o) {
			if explicit {
				panic(r.newTypeError("No matching fields for Temporal value"))
			}
			if hasDate {
				o.Month = "numeric"
				if k != temporalPlainYearMonth {
					o.Day = "numeric"
				}
				if k != temporalPlainMonthDay {
					o.Year = "numeric"
				}
			}
			if hasTime {
				o.Hour, o.Minute, o.Second = "numeric", "numeric", "numeric"
			}
			if k == temporalZonedDateTime && o.TimeZoneName == "" {
				o.TimeZoneName = "short"
			}
		}
	}
	if d.f != nil && d.f.O == o {
		return d.f
	}
	return intl.NewDateFormatter(d.data, d.locale, o)
}

// Keep at most one formatter per Temporal type. Only primitive locale
// strings and omitted options can be reused without suppressing user code.
// The runtime's locale and zone can change between calls.
type temporalLocaleCache struct {
	locale, requested     string
	dates                 [numTemporalKinds]*intl.DateFormatter
	systemZone, zonedZone string
	duration              *intlDurationFormat
}

func (r *Runtime) temporalFormatCache(locales, options Value) *temporalLocaleCache {
	if !options.IsUndefined() {
		return nil
	}
	var request string
	if !locales.IsUndefined() {
		if !locales.IsString() || locales.str().Len() == 0 || locales.str().Len() > 128 {
			return nil
		}
		request = locales.str().String()
	}
	c := r.localeFmt.temporal
	if c == nil || c.locale != r.defaultLocale() || c.requested != request {
		c = &temporalLocaleCache{locale: r.defaultLocale(), requested: strings.Clone(request)}
		r.localeFmt.temporal = c
	}
	return c
}

func (r *Runtime) durationLocaleString(d temporalDurationFields, locales, options Value) Value {
	c := r.temporalFormatCache(locales, options)
	var df *intlDurationFormat
	if c != nil {
		df = c.duration
	}
	if df == nil {
		df = r.newDurationFormat(locales, options)
		if c != nil {
			c.duration = df
		}
	}
	return df.formatString(d)
}

func (r *Runtime) temporalLocaleString(x temporalValue, locales, options Value) Value {
	c := r.temporalFormatCache(locales, options)
	if c != nil {
		if x.kind == temporalInstant && c.systemZone != r.TimeZoneName() {
			c.systemZone = r.TimeZoneName()
			c.dates[x.kind] = nil
		} else if x.zone != nil && c.zonedZone != x.zone.id {
			c.zonedZone = x.zone.id
			c.dates[x.kind] = nil
		}
		if f := c.dates[x.kind]; f != nil {
			x.checkFormatCalendar(r, f.O.Calendar)
			return x.localized(f)
		}
	}
	required := "any"
	switch x.kind {
	case temporalPlainDate, temporalPlainYearMonth, temporalPlainMonthDay:
		required = "date"
	case temporalPlainTime:
		required = "time"
	}
	d := r.dateTimeOptions(locales, options, required, x.zone)
	x.checkFormatCalendar(r, d.o.Calendar)
	f := d.temporalFormatter(r, x.kind)
	if c != nil {
		c.dates[x.kind] = f
	}
	return x.localized(f)
}

func (x temporalValue) localized(f *intl.DateFormatter) Value {
	var buf [96]byte
	return localizedString(f.AppendFormat(buf[:0], x.formatMillis()))
}

func localizedString(b []byte) Value {
	for _, c := range b {
		if c >= 128 {
			return StringValue(string(b))
		}
	}
	return strVal(copyASCII(b))
}
