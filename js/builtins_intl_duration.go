package js

import (
	"math"
	"strconv"

	"github.com/adrianliechti/scout/js/internal/intl"
)

// Intl.DurationFormat: each unit with NumberFormat's unit style, joined
// as a unit list, or the digital form of the time units (1:46:40).

var durationUnits = []struct{ name, unit string }{
	{"years", "year"}, {"months", "month"}, {"weeks", "week"}, {"days", "day"}, {"hours", "hour"},
	{"minutes", "minute"}, {"seconds", "second"}, {"milliseconds", "millisecond"},
	{"microseconds", "microsecond"}, {"nanoseconds", "nanosecond"},
}

type intlDurationFormat struct {
	locale, ns, style string
	styles, displays  [10]string
	fracDigits        int // -1: undefined
	data              *intl.Locale
	numbers           [10]intl.DurationUnit
	list              *intl.ListFormatter
	sep               string
	listPattern       []intl.Part
	listLength        int
	firstNumeric      int // index of first clock or fractional field, or len(durationUnits)
}

func (r *Runtime) newDurationFormat(locales, options Value) *intlDurationFormat {
	req := r.canonicalizeLocaleList(locales)
	opts := r.getOptionsObject(options)
	const svc = "Intl.DurationFormat"
	r.getStringOption(opts, "localeMatcher", svc, localeMatcherValues, "best fit")
	nsOpt := r.numberingSystemOption(opts, svc)
	res := r.intlResolve(intl.SvcNumber, req, []string{"nu"}, supportsNu, map[string]string{"nu": nsOpt})
	df := &intlDurationFormat{locale: res.Tag.String(), ns: res.Keywords["nu"], data: res.Data}
	if df.ns == "" {
		df.ns = intl.DefaultNumberingSystem(res.Data)
	}
	df.style = r.getStringOption(opts, "style", svc, []string{"long", "short", "narrow", "digital"}, "short")
	df.firstNumeric = len(durationUnits)
	for i, u := range durationUnits {
		var values []string
		switch {
		case i < 4:
			values = []string{"long", "short", "narrow"}
		case i < 7:
			values = []string{"long", "short", "narrow", "numeric", "2-digit"}
		default:
			values = []string{"long", "short", "narrow", "numeric"}
		}
		st := r.getStringOption(opts, u.name, svc, values, "")
		display := "always"
		prevNumeric := df.firstNumeric < i
		if st == "" {
			switch {
			case i >= 4 && (df.style == "digital" || prevNumeric):
				st = "numeric"
			case df.style == "digital":
				st, display = "short", "auto"
			default:
				st, display = df.style, "auto"
			}
		}
		// A numeric subsecond is a fraction of the preceding field,
		// never a separately displayed number.
		fraction := i > 6 && st == "numeric"
		if fraction {
			display = "auto"
		}
		display = r.getStringOption(opts, u.name+"Display", svc, []string{"auto", "always"}, display)
		numeric := st == "numeric" || st == "2-digit"
		if fraction && display == "always" || prevNumeric && !numeric {
			panic(r.newRangeError("Incompatible style or display for %s", u.name))
		}
		if prevNumeric && (i == 5 || i == 6) {
			st = "2-digit"
		}
		if numeric && !prevNumeric {
			df.firstNumeric = i
		}
		df.styles[i], df.displays[i] = st, display
	}
	df.fracDigits = r.defaultNumberOption(r.optGet(opts, "fractionalDigits"), 0, 9, -1, "fractionalDigits")
	return df
}

func (r *Runtime) initDurationFormat(ns *Object) {
	ir := r.realm.intl
	c, p := r.intlClass(ns, "DurationFormat", 0, func(r *Runtime, args []Value, nt *Object) Value {
		df := r.newDurationFormat(arg(args, 0), arg(args, 1))
		o := r.ordinaryCreateFromConstructor(nt, r.intlR().durationFormatProto, classObject)
		o.extend().internal = df
		return objVal(o)
	}, nil)
	ir.durationFormatProto = p
	r.supportedLocalesOf(c, intl.SvcNumber)
	r.defineFunc(p, "resolvedOptions", 0, func(r *Runtime, this Value, args []Value) Value {
		df := thisIntl[intlDurationFormat](r, this, "Intl.DurationFormat.prototype.resolvedOptions")
		res := r.newPlainObject()
		r.setData(res, "locale", StringValue(df.locale))
		r.setData(res, "numberingSystem", StringValue(df.ns))
		r.setData(res, "style", StringValue(df.style))
		for i, u := range durationUnits {
			r.setData(res, u.name, StringValue(df.styles[i]))
			r.setData(res, u.name+"Display", StringValue(df.displays[i]))
		}
		if df.fracDigits >= 0 {
			r.setData(res, "fractionalDigits", Int(int64(df.fracDigits)))
		}
		return objVal(res)
	})
	r.defineFunc(p, "format", 1, func(r *Runtime, this Value, args []Value) Value {
		df := thisIntl[intlDurationFormat](r, this, "Intl.DurationFormat.prototype.format")
		return df.formatString(r.toDuration(arg(args, 0)))
	})
	r.defineFunc(p, "formatToParts", 1, func(r *Runtime, this Value, args []Value) Value {
		df := thisIntl[intlDurationFormat](r, this, "Intl.DurationFormat.prototype.formatToParts")
		return r.partsArray(df.format(r.toDuration(arg(args, 0))), func(o *Object, p intl.Part) {
			if p.Source != "" {
				r.setData(o, "unit", StringValue(p.Source))
			}
		})
	})
}

func (df *intlDurationFormat) numberFormatter(i int, o intl.NumberOptions) *intl.NumberFormatter {
	o.MinInt = max(o.MinInt, 1)
	if o.RoundingType == "" {
		o.RoundingType = "fractionDigits"
		o.MaxFrac = max(o.MaxFrac, 0)
	}
	o.RoundingIncrement, o.RoundingMode, o.Notation, o.SignDisplay = 1, "trunc", "standard", "auto"
	if o.UseGrouping == "" {
		o.UseGrouping = "auto"
	}
	o.NumberingSystem = df.ns
	// The configuration belongs to the formatter. Fractional seconds
	// can use different precision, so check the options before reuse.
	if f := df.numbers[i].NumberFormatter; f != nil && f.O == o {
		return f
	}
	f := intl.NewNumberFormatter(df.data, df.locale, o)
	df.numbers[i] = intl.DurationUnit{NumberFormatter: f}
	return f
}

func (df *intlDurationFormat) pattern(n int) []intl.Part {
	if df.listLength == n {
		return df.listPattern
	}
	if df.list == nil {
		style := df.style
		if style == "digital" {
			style = "short"
		}
		df.list = intl.NewListFormatter(df.data, df.locale, "unit", style)
	}
	// List elements are already partitioned. Substitute them in order.
	var placeholders [10]string
	df.listPattern = df.list.Format(placeholders[:n])
	df.listLength = n
	return df.listPattern
}

func (df *intlDurationFormat) unit(i int) *intl.DurationUnit {
	if df.numbers[i].NumberFormatter == nil {
		df.numberFormatter(i, intl.NumberOptions{Style: "unit", Unit: durationUnits[i].unit, UnitDisplay: df.styles[i]})
	}
	return &df.numbers[i]
}

// Write textual fields and the digital group in the locale's list
// order, without first building a list of parts for every number.
func (df *intlDurationFormat) formatString(d temporalDurationFields) Value {
	if df.firstNumeric > 6 && df.firstNumeric < len(durationUnits) {
		// A fractional textual unit still needs plural and affix processing.
		return StringValue(joinIntlParts(df.format(d)))
	}
	var fields [10]int
	n := 0
	for i := 0; i < df.firstNumeric; i++ {
		if d[i] != 0 || df.displays[i] != "auto" {
			fields[n] = i
			n++
		}
	}
	var buf [192]byte
	b := buf[:0]
	neg := d.sign() < 0
	var clock [3]bool
	if df.firstNumeric <= 6 {
		clock = df.clockFields(d)
		if clock != [3]bool{} {
			fields[n] = df.firstNumeric
			n++
		}
	}
	if n == 0 {
		return strVal(emptyString)
	}
	// The one-element pattern has no locale-dependent literals.
	parts := []intl.Part{{Type: "element"}}
	if n > 1 {
		parts = df.pattern(n)
	}
	j := 0
	for _, part := range parts {
		if part.Type != "element" {
			b = append(b, part.Value...)
			continue
		}
		i := fields[j]
		if i == df.firstNumeric {
			var ok bool
			b, ok = df.appendClock(b, d, clock, neg && j == 0)
			if !ok {
				return StringValue(joinIntlParts(df.format(d)))
			}
		} else {
			b = df.unit(i).Append(b, math.Abs(d[i]), neg && j == 0)
		}
		j++
	}
	return localizedString(b)
}

// A numeric subsecond field is part of the preceding unit. Construct
// its decimal from the exact elapsed time. Adding a floating-point
// fraction to a large second count would discard the low digits.
func (df *intlDurationFormat) fieldValue(d temporalDurationFields, i int) intl.Decimal {
	if i < 6 || i >= 9 || df.styles[i+1] != "numeric" {
		return intl.FromFloat(math.Abs(d[i]))
	}
	t := d.elapsed(temporalUnit(i))
	if t.days < 0 {
		t = t.neg()
	}
	var buf [32]byte
	digits := strconv.AppendInt(buf[:0], t.seconds(), 10)
	for place := int64(100000000); place > 0; place /= 10 {
		digits = append(digits, '0'+byte(t.ns/place%10))
	}
	return intl.FromInt(string(digits)).Shift(3 * (i - 9))
}

func (df *intlDurationFormat) fractionOptions(o *intl.NumberOptions) {
	o.MaxFrac = 9
	if df.fracDigits >= 0 {
		o.MinFrac, o.MaxFrac = df.fracDigits, df.fracDigits
	}
}

// Each numeric field always uses the same decimal options.
func (df *intlDurationFormat) clockNumber(i int) *intl.NumberFormatter {
	if f := df.numbers[i].NumberFormatter; f != nil {
		return f
	}
	o := intl.NumberOptions{Style: "decimal", UseGrouping: "false"}
	if df.styles[i] == "2-digit" {
		o.MinInt = 2
	}
	if i == 6 {
		df.fractionOptions(&o)
	}
	return df.numberFormatter(i, o)
}

// appendClock uses integer seconds and nanoseconds even for very long
// durations. A floating point intermediate would lose the low digits.
func (df *intlDurationFormat) appendClock(b []byte, d temporalDurationFields, fields [3]bool, neg bool) ([]byte, bool) {
	start := len(b)
	for k, show := range fields {
		if !show {
			continue
		}
		i := k + 4
		whole, ns := int64(math.Abs(d[i])), int64(0)
		if i == 6 {
			t := d.elapsed(unitSecond)
			if t.days < 0 {
				t = t.neg()
			}
			whole, ns = t.seconds(), t.ns%nsSecond
		}
		if len(b) > start {
			b = append(b, df.separator()...)
		}
		var ok bool
		b, ok = df.clockNumber(i).AppendClock(b, whole, ns, neg)
		if !ok {
			return nil, false
		}
		neg = false
	}
	return b, true
}

// clockFields decides which fields to show before rounding. When hours
// and seconds are both visible, keep the minutes between them even if zero.
func (df *intlDurationFormat) clockFields(d temporalDurationFields) [3]bool {
	hours := df.firstNumeric == 4 && (d[4] != 0 || df.displays[4] == "always")
	seconds := d[6] != 0 || d[7] != 0 || d[8] != 0 || d[9] != 0 || df.displays[6] == "always"
	minutes := df.firstNumeric <= 5 && (hours && seconds || d[5] != 0 || df.displays[5] == "always")
	return [3]bool{hours, minutes, seconds}
}

func (df *intlDurationFormat) separator() string {
	if df.sep == "" {
		df.sep = df.data.SymbolOf(df.ns, "timeSeparator")
		if df.sep == "" {
			df.sep = ":"
		}
	}
	return df.sep
}

// format implements PartitionDurationFormatPattern.
func (df *intlDurationFormat) format(d temporalDurationFields) []intl.Part {
	neg := d.sign() < 0
	var storage [10][]intl.Part
	groups := storage[:0]
	for i := 0; i < len(durationUnits); i++ {
		v := d[i]
		st := df.styles[i]
		if i == df.firstNumeric && i <= 6 {
			// the digital group: hours:minutes:seconds(.fraction)
			var part []intl.Part
			for k, show := range df.clockFields(d) {
				if !show {
					continue
				}
				j := 4 + k
				frac := df.fieldValue(d, j)
				frac.Neg = neg && len(groups) == 0 && len(part) == 0
				if len(part) > 0 {
					part = append(part, intl.Part{Type: "literal", Value: df.separator()})
				}
				for _, p := range df.clockNumber(j).Format(frac) {
					p.Source = durationUnits[j].unit
					part = append(part, p)
				}
			}
			if len(part) > 0 {
				groups = append(groups, part)
			}
			break
		}
		fraction := i >= 6 && i < 9 && df.styles[i+1] == "numeric"
		if !fraction && v == 0 && df.displays[i] == "auto" {
			continue
		}
		o := intl.NumberOptions{Style: "unit", Unit: durationUnits[i].unit, UnitDisplay: st}
		if fraction {
			df.fractionOptions(&o)
		}
		val := df.fieldValue(d, i)
		if fraction && val.IsZero() && df.displays[i] == "auto" {
			break
		}
		val.Neg = neg && len(groups) == 0
		part := df.numberFormatter(i, o).Format(val)
		for j := range part {
			part[j].Source = durationUnits[i].unit
		}
		groups = append(groups, part)
		if fraction {
			break
		}
	}
	if len(groups) == 0 {
		return nil
	}
	if len(groups) == 1 {
		return groups[0]
	}
	parts := df.pattern(len(groups))
	n := len(parts) - len(groups)
	for _, g := range groups {
		n += len(g)
	}
	out := make([]intl.Part, 0, n)
	i := 0
	for _, p := range parts {
		if p.Type == "element" {
			out = append(out, groups[i]...)
			i++
		} else {
			out = append(out, p)
		}
	}
	return out
}
