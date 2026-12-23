package js

import (
	"math"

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
}

func (r *Runtime) initDurationFormat(ns *Object) {
	ir := r.realm.intl
	c, p := r.intlClass(ns, "DurationFormat", 0, func(r *Runtime, args []Value, nt *Object) Value {
		req := r.canonicalizeLocaleList(arg(args, 0))
		opts := r.getOptionsObject(arg(args, 1))
		const svc = "Intl.DurationFormat"
		r.getStringOption(opts, "localeMatcher", svc, localeMatcherValues, "best fit")
		nsOpt := r.numberingSystemOption(opts, svc)
		res := r.intlResolve(intl.SvcNumber, req, []string{"nu"}, supportsNu, map[string]string{"nu": nsOpt})
		df := &intlDurationFormat{locale: res.Tag.String(), ns: res.Keywords["nu"], data: res.Data}
		if df.ns == "" {
			df.ns = intl.DefaultNumberingSystem(res.Data)
		}
		df.style = r.getStringOption(opts, "style", svc, []string{"long", "short", "narrow", "digital"}, "short")
		prev := ""
		for i, u := range durationUnits {
			var values []string
			def := df.style
			switch {
			case i < 4:
				values = []string{"long", "short", "narrow"}
				if def == "digital" {
					def = "short"
				}
			case i < 7:
				values = []string{"long", "short", "narrow", "numeric", "2-digit"}
				if def == "digital" {
					def = "numeric"
				}
			default:
				values = []string{"long", "short", "narrow", "numeric"}
				if def == "digital" {
					def = "numeric"
				}
			}
			st := r.getStringOption(opts, u.name, svc, values, "")
			display := "auto"
			if st == "" {
				if prev == "numeric" || prev == "2-digit" {
					st = "numeric"
					if i == 5 || i == 6 {
						st = "2-digit"
					}
				} else {
					st = def
				}
				if df.style != "digital" || i < 4 {
					display = "auto"
				} else if i > 6 {
					display = "auto"
				} else {
					display = "always"
					if i == 4 {
						display = "auto"
					}
				}
				if (prev == "numeric" || prev == "2-digit") && (i == 5 || i == 6) {
					display = "always"
				}
			} else {
				display = "always"
			}
			if (prev == "numeric" || prev == "2-digit") && i >= 5 && i <= 6 && st == "numeric" {
				st = "2-digit"
			}
			display = r.getStringOption(opts, u.name+"Display", svc, []string{"auto", "always"}, display)
			df.styles[i], df.displays[i] = st, display
			if i >= 4 {
				prev = st
			}
		}
		df.fracDigits = r.defaultNumberOption(r.optGet(opts, "fractionalDigits"), 0, 9, -1, "fractionalDigits")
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
		return StringValue(joinIntlParts(df.format(r, r.durationRecord(arg(args, 0)))))
	})
	r.defineFunc(p, "formatToParts", 1, func(r *Runtime, this Value, args []Value) Value {
		df := thisIntl[intlDurationFormat](r, this, "Intl.DurationFormat.prototype.formatToParts")
		return r.partsArray(df.format(r, r.durationRecord(arg(args, 0))), func(o *Object, p intl.Part) {
			if p.Source != "" && p.Type != "literal" {
				r.setData(o, "unit", StringValue(p.Source))
			}
		})
	})
}

// durationRecord implements ToDurationRecord.
func (r *Runtime) durationRecord(v Value) [10]float64 {
	var d [10]float64
	if v.k != KindObject {
		if v.k == KindString {
			panic(r.newRangeError("Invalid duration"))
		}
		panic(r.newTypeError("Invalid duration"))
	}
	o := v.obj()
	any := false
	sign := 0
	// the properties in alphabetical order: days hours microseconds
	// milliseconds minutes months nanoseconds seconds weeks years
	order := []int{3, 4, 8, 7, 5, 1, 9, 6, 2, 0}
	for _, i := range order {
		x := r.get(o, r.atoms.internGo(durationUnits[i].name), v)
		if x.k == KindUndefined {
			continue
		}
		any = true
		f := r.toNumber(x)
		if math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) {
			panic(r.newRangeError("Invalid duration"))
		}
		d[i] = f
		if f != 0 {
			s := 1
			if f < 0 {
				s = -1
			}
			if sign != 0 && s != sign {
				panic(r.newRangeError("Invalid duration"))
			}
			sign = s
		}
	}
	if !any {
		panic(r.newTypeError("Invalid duration"))
	}
	return d
}

func (df *intlDurationFormat) numberFormatter(o intl.NumberOptions) *intl.NumberFormatter {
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
	return intl.NewNumberFormatter(df.data, df.locale, o)
}

// format implements PartitionDurationFormatPattern.
func (df *intlDurationFormat) format(r *Runtime, d [10]float64) []intl.Part {
	neg := false
	for _, x := range d {
		if x < 0 {
			neg = true
		}
	}
	var groups [][]intl.Part
	numericFrom := -1
	for i := 4; i < 7; i++ {
		if df.styles[i] == "numeric" || df.styles[i] == "2-digit" {
			numericFrom = i
			break
		}
	}
	sep := df.data.SymbolOf(df.ns, "timeSeparator")
	if sep == "" {
		sep = ":"
	}
	for i := 0; i < len(durationUnits); i++ {
		v := d[i]
		st := df.styles[i]
		if numericFrom >= 0 && i >= numericFrom && i <= 6 {
			// the digital group: hours:minutes:seconds(.fraction)
			var part []intl.Part
			shown := false
			for j := numericFrom; j <= 6; j++ {
				x := math.Abs(d[j])
				o := intl.NumberOptions{Style: "decimal", UseGrouping: "false"}
				if df.styles[j] == "2-digit" {
					o.MinInt = 2
				}
				frac := intl.FromFloat(x)
				if j == 6 {
					// fold the subsecond units into the seconds
					ms := math.Abs(d[7])*1e6 + math.Abs(d[8])*1e3 + math.Abs(d[9])
					if df.styles[7] == "numeric" && ms != 0 || df.fracDigits > 0 {
						frac = intl.FromFloat(x + ms/1e9)
						o.MaxFrac = 9
						if df.fracDigits >= 0 {
							o.MinFrac, o.MaxFrac = df.fracDigits, df.fracDigits
						}
					}
				}
				if neg && len(part) == 0 && !shown {
					frac.Neg = true
				}
				if len(part) > 0 {
					part = append(part, intl.Part{Type: "literal", Value: sep})
				}
				for _, p := range df.numberFormatter(o).Format(frac) {
					p.Source = durationUnits[j].unit
					part = append(part, p)
				}
				shown = true
			}
			groups = append(groups, part)
			i = 6
			if df.styles[7] == "numeric" {
				i = 9
			}
			continue
		}
		if v == 0 && df.displays[i] == "auto" {
			continue
		}
		o := intl.NumberOptions{Style: "unit", Unit: durationUnits[i].unit, UnitDisplay: st}
		x := v
		if st == "numeric" {
			o = intl.NumberOptions{Style: "decimal"}
		}
		val := intl.FromFloat(math.Abs(x))
		if neg && len(groups) == 0 {
			val.Neg = true
		}
		var part []intl.Part
		for _, p := range df.numberFormatter(o).Format(val) {
			if p.Type != "literal" {
				p.Source = durationUnits[i].unit
			}
			part = append(part, p)
		}
		groups = append(groups, part)
	}
	// a unit list of the groups
	style := df.style
	if style == "digital" {
		style = "short"
	}
	lf := intl.NewListFormatter(df.data, df.locale, "unit", style)
	placeholders := make([]string, len(groups))
	for i := range groups {
		placeholders[i] = string(rune(0xE000 + i))
	}
	var out []intl.Part
	for _, p := range lf.Format(placeholders) {
		if p.Type == "element" {
			out = append(out, groups[[]rune(p.Value)[0]-0xE000]...)
			continue
		}
		out = append(out, p)
	}
	return out
}
