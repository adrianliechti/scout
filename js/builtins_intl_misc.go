package js

import (
	"math"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/adrianliechti/scout/js/internal/intl"
)

// Intl.Collator, Intl.RelativeTimeFormat, Intl.ListFormat, Intl.Locale,
// Intl.DisplayNames, Intl.Segmenter, Intl.DurationFormat and the legacy
// Intl.v8BreakIterator.

var localeMatcherValues = []string{"lookup", "best fit"}

// --- Collator

type intlCollator struct {
	locale string
	o      intl.CollatorOptions
	c      *intl.Collator
	bound  *Object
}

func (r *Runtime) newCollator(locales, options Value, nt *Object) *Object {
	req := r.canonicalizeLocaleList(locales)
	opts := r.coerceOptions(options)
	const svc = "Intl.Collator"
	var o intl.CollatorOptions
	o.Usage = r.getStringOption(opts, "usage", svc, []string{"sort", "search"}, "sort")
	r.getStringOption(opts, "localeMatcher", svc, localeMatcherValues, "best fit")
	co := r.typeOption(opts, "collation")
	kn := r.getBoolOption(opts, "numeric")
	kf := r.getStringOption(opts, "caseFirst", svc, []string{"upper", "lower", "false"}, "")
	optKw := map[string]string{"co": co, "kf": kf}
	if kn != 0 {
		optKw["kn"] = map[int]string{1: "false", 2: "true"}[kn]
	}
	res := r.intlResolve(intl.SvcCollator, req, []string{"co", "kf", "kn"}, func(k, v string, l *intl.Locale) bool {
		switch k {
		case "co":
			return v == "phonebk" && strings.HasPrefix(l.Name, "de") || v == "emoji" || v == "eor"
		case "kf":
			return v == "upper" || v == "lower" || v == "false"
		case "kn":
			return v == "true" || v == "false"
		}
		return false
	}, optKw)
	col := &intlCollator{locale: res.Tag.String()}
	o.Collation = res.Keywords["co"]
	if o.Collation == "" || o.Usage == "search" {
		o.Collation = "default"
	}
	o.Numeric = res.Keywords["kn"] == "true"
	o.CaseFirst = res.Keywords["kf"]
	if o.CaseFirst == "" {
		o.CaseFirst = "false"
	}
	o.Sensitivity = r.getStringOption(opts, "sensitivity", svc, []string{"base", "accent", "case", "variant"}, "")
	if o.Sensitivity == "" {
		o.Sensitivity = "variant"
	}
	switch r.getBoolOption(opts, "ignorePunctuation") {
	case 2:
		o.IgnorePunctuation = true
	case 0:
		// Thai ignores punctuation by default
		o.IgnorePunctuation = strings.HasPrefix(col.locale, "th")
	}
	col.o = o
	col.c = intl.NewCollator(col.locale, o)
	obj := r.ordinaryCreateFromConstructor(nt, r.intlR().collatorProto, classObject)
	obj.extend().internal = col
	return obj
}

func (r *Runtime) initCollator(ns *Object) {
	ir := r.realm.intl
	var c *Object
	c, ir.collatorProto = r.intlClass(ns, "Collator", 0, func(r *Runtime, args []Value, nt *Object) Value {
		return objVal(r.newCollator(arg(args, 0), arg(args, 1), nt))
	}, func(r *Runtime, this Value, args []Value) Value {
		return objVal(r.newCollator(arg(args, 0), arg(args, 1), nil))
	})
	ir.collatorCtor = c
	r.supportedLocalesOf(c, intl.SvcCollator)
	p := ir.collatorProto
	r.defineFunc(p, "resolvedOptions", 0, func(r *Runtime, this Value, args []Value) Value {
		col := thisIntl[intlCollator](r, this, "Intl.Collator.prototype.resolvedOptions")
		res := r.newPlainObject()
		r.setData(res, "locale", StringValue(col.locale))
		r.setData(res, "usage", StringValue(col.o.Usage))
		r.setData(res, "sensitivity", StringValue(col.o.Sensitivity))
		r.setData(res, "ignorePunctuation", Bool(col.o.IgnorePunctuation))
		r.setData(res, "collation", StringValue(col.o.Collation))
		r.setData(res, "numeric", Bool(col.o.Numeric))
		r.setData(res, "caseFirst", StringValue(col.o.CaseFirst))
		return objVal(res)
	})
	r.defineGetter(p, r.atoms.internGo("compare"), "compare", func(r *Runtime, this Value, args []Value) Value {
		col := thisIntl[intlCollator](r, this, "get Intl.Collator.prototype.compare")
		if col.bound == nil {
			col.bound = r.newNativeFunc("", 2, func(r *Runtime, this Value, args []Value) Value {
				a := r.toString(arg(args, 0)).String()
				b := r.toString(arg(args, 1)).String()
				return Int(int64(col.c.Compare(a, b)))
			})
		}
		return objVal(col.bound)
	}, nil)
}

// localeCompare implements String.prototype.localeCompare with a
// collator of the locales and options.
func (r *Runtime) localeCompareIntl(a, b string, locales, options Value) int {
	if locales.IsUndefined() && options.IsUndefined() {
		loc := r.defaultLocale()
		if r.localeFmt.coll == nil || r.localeFmt.collFor != loc {
			r.need(lazyIntl)
			r.localeFmt.coll = r.newCollator(Undefined, Undefined, nil).internal().(*intlCollator).c
			r.localeFmt.collFor = loc
		}
		return r.localeFmt.coll.Compare(a, b)
	}
	r.need(lazyIntl)
	return r.newCollator(locales, options, nil).internal().(*intlCollator).c.Compare(a, b)
}

// --- RelativeTimeFormat

type intlRelativeTimeFormat struct {
	locale, ns, style, numeric string
	f                          *intl.RelativeTimeFormatter
}

var relativeUnits = map[string]string{
	"second": "second", "seconds": "second", "minute": "minute", "minutes": "minute", "hour": "hour", "hours": "hour",
	"day": "day", "days": "day", "week": "week", "weeks": "week", "month": "month", "months": "month",
	"quarter": "quarter", "quarters": "quarter", "year": "year", "years": "year",
}

func (r *Runtime) initRelativeTimeFormat(ns *Object) {
	ir := r.realm.intl
	c, p := r.intlClass(ns, "RelativeTimeFormat", 0, func(r *Runtime, args []Value, nt *Object) Value {
		req := r.canonicalizeLocaleList(arg(args, 0))
		opts := r.coerceOptions(arg(args, 1))
		const svc = "Intl.RelativeTimeFormat"
		r.getStringOption(opts, "localeMatcher", svc, localeMatcherValues, "best fit")
		nsOpt := r.numberingSystemOption(opts, svc)
		res := r.intlResolve(intl.SvcRelativeTime, req, []string{"nu"}, supportsNu, map[string]string{"nu": nsOpt})
		rt := &intlRelativeTimeFormat{locale: res.Tag.String(), ns: res.Keywords["nu"]}
		if rt.ns == "" {
			rt.ns = intl.DefaultNumberingSystem(res.Data)
		}
		rt.style = r.getStringOption(opts, "style", svc, []string{"long", "short", "narrow"}, "long")
		rt.numeric = r.getStringOption(opts, "numeric", svc, []string{"always", "auto"}, "always")
		rt.f = intl.NewRelativeTimeFormatter(res.Data, rt.locale, rt.ns, rt.style, rt.numeric)
		o := r.ordinaryCreateFromConstructor(nt, r.intlR().relativeTimeFormatProto, classObject)
		o.extend().internal = rt
		return objVal(o)
	}, nil)
	ir.relativeTimeFormatProto = p
	r.supportedLocalesOf(c, intl.SvcRelativeTime)
	r.defineFunc(p, "resolvedOptions", 0, func(r *Runtime, this Value, args []Value) Value {
		rt := thisIntl[intlRelativeTimeFormat](r, this, "Intl.RelativeTimeFormat.prototype.resolvedOptions")
		res := r.newPlainObject()
		r.setData(res, "locale", StringValue(rt.locale))
		r.setData(res, "style", StringValue(rt.style))
		r.setData(res, "numeric", StringValue(rt.numeric))
		r.setData(res, "numberingSystem", StringValue(rt.ns))
		return objVal(res)
	})
	format := func(r *Runtime, rt *intlRelativeTimeFormat, args []Value, method string) []intl.Part {
		v := r.toNumber(arg(args, 0))
		us := r.toString(arg(args, 1)).String()
		unit, ok := relativeUnits[us]
		if !ok {
			panic(r.newRangeError("Invalid unit argument for %s() '%s'", method, us))
		}
		if math.IsNaN(v) || math.IsInf(v, 0) {
			panic(r.newRangeError("Value need to be finite number for %s()", method))
		}
		return rt.f.Format(v, unit)
	}
	r.defineFunc(p, "format", 2, func(r *Runtime, this Value, args []Value) Value {
		rt := thisIntl[intlRelativeTimeFormat](r, this, "Intl.RelativeTimeFormat.prototype.format")
		return StringValue(joinIntlParts(format(r, rt, args, "Intl.RelativeTimeFormat.prototype.format")))
	})
	r.defineFunc(p, "formatToParts", 2, func(r *Runtime, this Value, args []Value) Value {
		rt := thisIntl[intlRelativeTimeFormat](r, this, "Intl.RelativeTimeFormat.prototype.formatToParts")
		parts := format(r, rt, args, "Intl.RelativeTimeFormat.prototype.formatToParts")
		// number parts carry the unit (in Source); merge integer groups
		// as V8 reports them
		vals := make([]Value, 0, len(parts))
		for _, pt := range parts {
			o := r.newPlainObject()
			r.setData(o, "type", StringValue(pt.Type))
			r.setData(o, "value", StringValue(pt.Value))
			if pt.Type != "literal" && pt.Source != "" {
				r.setData(o, "unit", StringValue(pt.Source))
			}
			vals = append(vals, objVal(o))
		}
		return objVal(r.newArrayFrom(vals))
	})
}

// --- ListFormat

type intlListFormat struct {
	locale, typ, style string
	f                  *intl.ListFormatter
}

func (r *Runtime) initListFormat(ns *Object) {
	ir := r.realm.intl
	c, p := r.intlClass(ns, "ListFormat", 0, func(r *Runtime, args []Value, nt *Object) Value {
		req := r.canonicalizeLocaleList(arg(args, 0))
		opts := r.getOptionsObject(arg(args, 1))
		const svc = "Intl.ListFormat"
		r.getStringOption(opts, "localeMatcher", svc, localeMatcherValues, "best fit")
		res := r.intlResolve(intl.SvcList, req, nil, nil, nil)
		lf := &intlListFormat{locale: res.Tag.String()}
		lf.typ = r.getStringOption(opts, "type", svc, []string{"conjunction", "disjunction", "unit"}, "conjunction")
		lf.style = r.getStringOption(opts, "style", svc, []string{"long", "short", "narrow"}, "long")
		lf.f = intl.NewListFormatter(res.Data, lf.locale, lf.typ, lf.style)
		o := r.ordinaryCreateFromConstructor(nt, r.intlR().listFormatProto, classObject)
		o.extend().internal = lf
		return objVal(o)
	}, nil)
	ir.listFormatProto = p
	r.supportedLocalesOf(c, intl.SvcList)
	r.defineFunc(p, "resolvedOptions", 0, func(r *Runtime, this Value, args []Value) Value {
		lf := thisIntl[intlListFormat](r, this, "Intl.ListFormat.prototype.resolvedOptions")
		res := r.newPlainObject()
		r.setData(res, "locale", StringValue(lf.locale))
		r.setData(res, "type", StringValue(lf.typ))
		r.setData(res, "style", StringValue(lf.style))
		return objVal(res)
	})
	items := func(r *Runtime, v Value) []string {
		if v.IsUndefined() {
			return nil
		}
		it := r.getIterator(v, false)
		var out []string
		for {
			x, ok := r.iterStep(it)
			if !ok {
				break
			}
			if !x.IsString() {
				r.iteratorClose(it)
				panic(r.newTypeError("Iterable yielded %s which is not a string", r.noSideEffectsToString(x)))
			}
			out = append(out, x.str().String())
		}
		return out
	}
	r.defineFunc(p, "format", 1, func(r *Runtime, this Value, args []Value) Value {
		lf := thisIntl[intlListFormat](r, this, "Intl.ListFormat.prototype.format")
		return StringValue(joinIntlParts(lf.f.Format(items(r, arg(args, 0)))))
	})
	r.defineFunc(p, "formatToParts", 1, func(r *Runtime, this Value, args []Value) Value {
		lf := thisIntl[intlListFormat](r, this, "Intl.ListFormat.prototype.formatToParts")
		return r.partsArray(lf.f.Format(items(r, arg(args, 0))), nil)
	})
}

// --- DisplayNames

type intlDisplayNames struct {
	locale, style, typ, fallback, langDisplay string
	d                                         *intl.DisplayNames
}

func (r *Runtime) initDisplayNames(ns *Object) {
	ir := r.realm.intl
	c, p := r.intlClass(ns, "DisplayNames", 2, func(r *Runtime, args []Value, nt *Object) Value {
		req := r.canonicalizeLocaleList(arg(args, 0))
		opts := r.getOptionsObject(arg(args, 1))
		const svc = "Intl.DisplayNames"
		r.getStringOption(opts, "localeMatcher", svc, localeMatcherValues, "best fit")
		res := r.intlResolve(intl.SvcDisplayNames, req, nil, nil, nil)
		dn := &intlDisplayNames{locale: res.Tag.String()}
		dn.style = r.getStringOption(opts, "style", svc, []string{"narrow", "short", "long"}, "long")
		dn.typ = r.getStringOption(opts, "type", svc, []string{"language", "region", "script", "currency", "calendar", "dateTimeField"}, "")
		if dn.typ == "" {
			panic(r.newTypeError("invalid_argument"))
		}
		dn.fallback = r.getStringOption(opts, "fallback", svc, []string{"code", "none"}, "code")
		dn.langDisplay = r.getStringOption(opts, "languageDisplay", svc, []string{"dialect", "standard"}, "dialect")
		dn.d = intl.NewDisplayNames(res.Data, dn.style, dn.typ, dn.langDisplay)
		o := r.ordinaryCreateFromConstructor(nt, r.intlR().displayNamesProto, classObject)
		o.extend().internal = dn
		return objVal(o)
	}, nil)
	ir.displayNamesProto = p
	r.supportedLocalesOf(c, intl.SvcDisplayNames)
	r.defineFunc(p, "resolvedOptions", 0, func(r *Runtime, this Value, args []Value) Value {
		dn := thisIntl[intlDisplayNames](r, this, "Intl.DisplayNames.prototype.resolvedOptions")
		res := r.newPlainObject()
		r.setData(res, "locale", StringValue(dn.locale))
		r.setData(res, "style", StringValue(dn.style))
		r.setData(res, "type", StringValue(dn.typ))
		r.setData(res, "fallback", StringValue(dn.fallback))
		if dn.typ == "language" {
			r.setData(res, "languageDisplay", StringValue(dn.langDisplay))
		}
		return objVal(res)
	})
	r.defineFunc(p, "of", 1, func(r *Runtime, this Value, args []Value) Value {
		dn := thisIntl[intlDisplayNames](r, this, "Intl.DisplayNames.prototype.of")
		code := r.toString(arg(args, 0)).String()
		bad := func() { panic(r.newRangeError("invalid_argument")) }
		switch dn.typ {
		case "language":
			t, err := intl.ParseTag(code)
			if err != nil || len(t.UKeys) > 0 || len(t.Exts) > 0 || t.Private != "" || len(t.UAttrs) > 0 {
				bad()
			}
			code = intl.Canonicalize(t).String()
		case "region":
			if !(len(code) == 2 && isASCIIAlpha(code) || len(code) == 3 && isASCIIDigits(code)) {
				bad()
			}
			code = strings.ToUpper(code)
		case "script":
			if len(code) != 4 || !isASCIIAlpha(code) {
				bad()
			}
			code = strings.ToUpper(code[:1]) + strings.ToLower(code[1:])
		case "currency":
			if !isWellFormedCurrency(code) {
				bad()
			}
			code = strings.ToUpper(code)
		case "calendar":
			if !isTypeSequence(code) {
				bad()
			}
			code = strings.ToLower(code)
		case "dateTimeField":
			switch code {
			case "era", "year", "quarter", "month", "weekOfYear", "weekday", "day", "dayPeriod", "hour", "minute", "second", "timeZoneName":
			default:
				bad()
			}
		}
		if name, ok := dn.d.Of(code); ok {
			return StringValue(name)
		}
		if dn.fallback == "none" {
			return Undefined
		}
		if dn.typ == "calendar" && code == "gregory" {
			code = "gregorian" // V8 falls back to ICU's key
		}
		return StringValue(code)
	})
}

func isASCIIAlpha(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i] | 0x20; c < 'a' || c > 'z' {
			return false
		}
	}
	return true
}

// --- Locale

type intlLocale struct {
	tag intl.Tag
}

func isIntlLocale(o *Object) bool { _, ok := o.internal().(*intlLocale); return ok }

func (r *Runtime) newLocale(tagV, options Value, nt *Object) *Object {
	if !tagV.IsString() && !tagV.IsObject() {
		panic(r.newTypeError("First argument to Intl.Locale constructor can't be empty or missing"))
	}
	var s string
	if tagV.IsObject() && isIntlLocale(tagV.obj()) {
		s = tagV.obj().internal().(*intlLocale).tag.String()
	} else {
		s = r.toString(tagV).String()
	}
	opts := r.coerceOptions(options)
	t, err := intl.ParseTag(s)
	if err != nil {
		panic(r.newRangeError("Incorrect locale information provided"))
	}
	bad := func() { panic(r.newRangeError("Incorrect locale information provided")) }
	str := func(name string, valid func(string) bool) (string, bool) {
		v := r.optGet(opts, name)
		if v.IsUndefined() {
			return "", false
		}
		x := r.toString(v).String()
		if !valid(x) {
			bad()
		}
		return x, true
	}
	if v, ok := str("language", func(x string) bool {
		tt, err := intl.ParseTag(x)
		return err == nil && tt.BaseName() == strings.ToLower(x) && tt.Script == "" && tt.Region == ""
	}); ok {
		t.Lang = strings.ToLower(v)
	}
	if v, ok := str("script", func(x string) bool { return len(x) == 4 && isASCIIAlpha(x) }); ok {
		t.Script = strings.ToUpper(v[:1]) + strings.ToLower(v[1:])
	}
	if v, ok := str("region", func(x string) bool {
		return len(x) == 2 && isASCIIAlpha(x) || len(x) == 3 && isASCIIDigits(x)
	}); ok {
		t.Region = strings.ToUpper(v)
	}
	if v, ok := str("variants", func(x string) bool {
		tt, err := intl.ParseTag("und-" + x)
		return err == nil && len(tt.Variants) > 0 && tt.BaseName() == "und-"+strings.ToLower(x)
	}); ok {
		t.Variants = strings.Split(strings.ToLower(v), "-")
	}
	kw := func(opt, key string, values []string) {
		v := r.optGet(opts, opt)
		if v.IsUndefined() {
			return
		}
		var x string
		if key == "kn" {
			x = map[bool]string{true: "true", false: "false"}[toBoolean(v)]
		} else {
			x = r.toString(v).String()
		}
		if values != nil && !contains(values, x) {
			panic(r.newRangeError("Value %s out of range for Intl.Locale options property %s", x, opt))
		}
		if values == nil && !isTypeSequence(x) {
			bad()
		}
		if x == "true" {
			x = ""
		}
		t.SetKeyword(key, strings.ToLower(x), false)
	}
	kw("calendar", "ca", nil)
	kw("collation", "co", nil)
	kw("firstDayOfWeek", "fw", nil)
	kw("hourCycle", "hc", []string{"h11", "h12", "h23", "h24"})
	kw("caseFirst", "kf", []string{"upper", "lower", "false"})
	kw("numeric", "kn", nil)
	kw("numberingSystem", "nu", nil)
	if fw, ok := t.Keyword("fw"); ok {
		if d := map[string]string{"0": "sun", "7": "sun", "1": "mon", "2": "tue", "3": "wed", "4": "thu", "5": "fri", "6": "sat"}[fw]; d != "" {
			t.SetKeyword("fw", d, false)
		}
	}
	t = intl.Canonicalize(t)
	o := r.ordinaryCreateFromConstructor(nt, r.intlR().localeProto, classObject)
	o.extend().internal = &intlLocale{tag: t}
	return o
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func (r *Runtime) initLocale(ns *Object) {
	ir := r.realm.intl
	_, p := r.intlClass(ns, "Locale", 1, func(r *Runtime, args []Value, nt *Object) Value {
		return objVal(r.newLocale(arg(args, 0), arg(args, 1), nt))
	}, nil)
	ir.localeProto = p
	this := func(r *Runtime, v Value, m string) intl.Tag {
		return thisIntl[intlLocale](r, v, "Intl.Locale.prototype."+m).tag
	}
	mk := func(r *Runtime, t intl.Tag) Value {
		o := r.newObjectProto(r.intlR().localeProto, classObject)
		o.extend().internal = &intlLocale{tag: t}
		return objVal(o)
	}
	r.defineFunc(p, "toString", 0, func(r *Runtime, v Value, args []Value) Value {
		return StringValue(this(r, v, "toString").String())
	})
	r.defineFunc(p, "maximize", 0, func(r *Runtime, v Value, args []Value) Value {
		return mk(r, intl.Maximize(this(r, v, "maximize")))
	})
	r.defineFunc(p, "minimize", 0, func(r *Runtime, v Value, args []Value) Value {
		return mk(r, intl.Minimize(this(r, v, "minimize")))
	})
	getter := func(name string, f func(t intl.Tag) Value) {
		r.defineGetter(p, r.atoms.internGo(name), name, func(r *Runtime, v Value, args []Value) Value {
			return f(this(r, v, name))
		}, nil)
	}
	optStr := func(s string, ok bool) Value {
		if !ok {
			return Undefined
		}
		return StringValue(s)
	}
	getter("language", func(t intl.Tag) Value { return StringValue(t.Lang) })
	getter("script", func(t intl.Tag) Value { return optStr(t.Script, t.Script != "") })
	getter("region", func(t intl.Tag) Value { return optStr(t.Region, t.Region != "") })
	getter("variants", func(t intl.Tag) Value { return optStr(strings.Join(t.Variants, "-"), len(t.Variants) > 0) })
	getter("baseName", func(t intl.Tag) Value { return StringValue(t.BaseName()) })
	kwGetter := func(name, key string) {
		getter(name, func(t intl.Tag) Value { return optStr(t.Keyword(key)) })
	}
	kwGetter("calendar", "ca")
	kwGetter("caseFirst", "kf")
	kwGetter("collation", "co")
	kwGetter("firstDayOfWeek", "fw")
	kwGetter("hourCycle", "hc")
	getter("numeric", func(t intl.Tag) Value {
		v, ok := t.Keyword("kn")
		return Bool(ok && (v == "" || v == "true"))
	})
	kwGetter("numberingSystem", "nu")
	info := func(name string, f func(li intl.LocaleInfo) Value) {
		r.defineFunc(p, name, 0, func(r *Runtime, v Value, args []Value) Value {
			return f(intl.LocaleInfo{Tag: this(r, v, name)})
		})
	}
	info("getCalendars", func(li intl.LocaleInfo) Value { return r.stringArray(li.Calendars()) })
	info("getCollations", func(li intl.LocaleInfo) Value {
		if v, ok := li.Tag.Keyword("co"); ok && v != "" {
			return r.stringArray([]string{v})
		}
		c := []string{"emoji", "eor"}
		switch li.Tag.Lang {
		case "de":
			c = []string{"emoji", "eor", "phonebk"}
		case "zh":
			c = []string{"emoji", "eor", "pinyin", "stroke", "zhuyin"}
		case "ar":
			c = []string{"compat", "emoji", "eor"}
		case "ja":
			c = []string{"emoji", "eor", "unihan"}
		case "ko":
			c = []string{"emoji", "eor", "searchjl", "unihan"}
		}
		return r.stringArray(c)
	})
	info("getHourCycles", func(li intl.LocaleInfo) Value {
		if v, ok := li.Tag.Keyword("hc"); ok && v != "" {
			return r.stringArray([]string{v})
		}
		return r.stringArray(li.HourCycles())
	})
	info("getNumberingSystems", func(li intl.LocaleInfo) Value { return r.stringArray(li.NumberingSystems()) })
	info("getTimeZones", func(li intl.LocaleInfo) Value {
		z := li.TimeZones()
		if z == nil {
			return Undefined
		}
		return r.stringArray(z)
	})
	info("getTextInfo", func(li intl.LocaleInfo) Value {
		o := r.newPlainObject()
		r.setData(o, "direction", StringValue(li.TextDirection()))
		return objVal(o)
	})
	info("getWeekInfo", func(li intl.LocaleInfo) Value {
		first, weekend, minDays := li.WeekInfo()
		o := r.newPlainObject()
		r.setData(o, "firstDay", Int(int64(first)))
		vals := make([]Value, len(weekend))
		for i, d := range weekend {
			vals[i] = Int(int64(d))
		}
		r.setData(o, "weekend", objVal(r.newArrayFrom(vals)))
		_ = minDays
		return objVal(o)
	})
}

// --- Segmenter

type intlSegmenter struct {
	locale, granularity string
}

type intlSegments struct {
	seg  *intlSegmenter
	s    *String
	list []segRange // in UTF-16 units
}

type segRange struct {
	start, end int
	wordLike   bool
}

type intlSegmentIter struct {
	segs *intlSegments
	i    int
}

// segmentString splits a JavaScript string, returning UTF-16 ranges.
func segmentString(s *String, granularity string) []segRange {
	u := s.U16()
	// to UTF-8, keeping a map back to UTF-16 offsets (lone surrogates
	// become U+FFFD, one unit each)
	var b []byte
	off := make([]int, 0, len(u)+1) // byte offset -> utf16 offset, per rune start
	byteToU16 := map[int]int{}
	for i := 0; i < len(u); {
		r := rune(u[i])
		n := 1
		if utf16.IsSurrogate(r) && i+1 < len(u) {
			if d := utf16.DecodeRune(r, rune(u[i+1])); d != utf8.RuneError {
				r, n = d, 2
			} else {
				r = utf8.RuneError
			}
		} else if utf16.IsSurrogate(r) {
			r = utf8.RuneError
		}
		byteToU16[len(b)] = i
		b = utf8.AppendRune(b, r)
		i += n
	}
	byteToU16[len(b)] = len(u)
	_ = off
	str := string(b)
	var segs []intl.Segment
	switch granularity {
	case "word":
		segs = intl.Words(str)
	case "sentence":
		segs = intl.Sentences(str)
	default:
		segs = intl.Graphemes(str)
	}
	out := make([]segRange, len(segs))
	for i, sg := range segs {
		out[i] = segRange{byteToU16[sg.Start], byteToU16[sg.End], sg.WordLike}
	}
	return out
}

func (r *Runtime) initSegmenter(ns *Object) {
	ir := r.realm.intl
	c, p := r.intlClass(ns, "Segmenter", 0, func(r *Runtime, args []Value, nt *Object) Value {
		req := r.canonicalizeLocaleList(arg(args, 0))
		opts := r.getOptionsObject(arg(args, 1))
		const svc = "Intl.Segmenter"
		r.getStringOption(opts, "localeMatcher", svc, localeMatcherValues, "best fit")
		res := r.intlResolve(intl.SvcSegmenter, req, nil, nil, nil)
		sg := &intlSegmenter{locale: res.Tag.String()}
		sg.granularity = r.getStringOption(opts, "granularity", svc, []string{"grapheme", "word", "sentence"}, "grapheme")
		o := r.ordinaryCreateFromConstructor(nt, r.intlR().segmenterProto, classObject)
		o.extend().internal = sg
		return objVal(o)
	}, nil)
	ir.segmenterProto = p
	r.supportedLocalesOf(c, intl.SvcSegmenter)
	r.defineFunc(p, "resolvedOptions", 0, func(r *Runtime, this Value, args []Value) Value {
		sg := thisIntl[intlSegmenter](r, this, "Intl.Segmenter.prototype.resolvedOptions")
		res := r.newPlainObject()
		r.setData(res, "locale", StringValue(sg.locale))
		r.setData(res, "granularity", StringValue(sg.granularity))
		return objVal(res)
	})
	segsProto := r.newObjectProto(r.objectProto, classObject)
	ir.segmentsProto = segsProto
	iterProto := r.newObjectProto(r.iteratorProto, classObject)
	ir.segmentIteratorProto = iterProto
	r.defineFunc(p, "segment", 1, func(r *Runtime, this Value, args []Value) Value {
		sg := thisIntl[intlSegmenter](r, this, "Intl.Segmenter.prototype.segment")
		s := r.toString(arg(args, 0))
		o := r.newObjectProto(segsProto, classObject)
		o.extend().internal = &intlSegments{seg: sg, s: s, list: segmentString(s, sg.granularity)}
		return objVal(o)
	})
	segData := func(r *Runtime, ss *intlSegments, sr segRange) Value {
		o := r.newPlainObject()
		r.setData(o, "segment", strVal(ss.s.Substring(sr.start, sr.end)))
		r.setData(o, "index", Int(int64(sr.start)))
		r.setData(o, "input", strVal(ss.s))
		if ss.seg.granularity == "word" {
			r.setData(o, "isWordLike", Bool(sr.wordLike))
		}
		return objVal(o)
	}
	r.defineFunc(segsProto, "containing", 1, func(r *Runtime, this Value, args []Value) Value {
		ss := thisIntl[intlSegments](r, this, "%Segments.prototype%.containing")
		n := r.toIntegerOrInfinity(arg(args, 0))
		if n < 0 || n >= float64(ss.s.Len()) {
			return Undefined
		}
		for _, sr := range ss.list {
			if float64(sr.start) <= n && n < float64(sr.end) {
				return segData(r, ss, sr)
			}
		}
		return Undefined
	})
	r.defineFuncSym(segsProto, symIterator, "[Symbol.iterator]", 0, func(r *Runtime, this Value, args []Value) Value {
		ss := thisIntl[intlSegments](r, this, "%Segments.prototype%[@@iterator]")
		o := r.newObjectProto(iterProto, classObject)
		o.extend().internal = &intlSegmentIter{segs: ss}
		return objVal(o)
	})
	r.defineFunc(iterProto, "next", 0, func(r *Runtime, this Value, args []Value) Value {
		it := thisIntl[intlSegmentIter](r, this, "%SegmentIterator.prototype%.next")
		if it.i >= len(it.segs.list) {
			return objVal(r.createIterResult(Undefined, true))
		}
		sr := it.segs.list[it.i]
		it.i++
		return objVal(r.createIterResult(segData(r, it.segs, sr), false))
	})
	r.setOwn(iterProto, symToStringTag, StringValue("Segmenter String Iterator"), propConfigurable)
}

// --- v8BreakIterator (V8's legacy API)

type intlBreakIterator struct {
	locale, typ string
	s           *String
	list        []segRange
	pos         int // index of the current boundary
}

func (r *Runtime) initBreakIterator(ns *Object) {
	ir := r.realm.intl
	newBI := func(r *Runtime, args []Value, nt *Object) Value {
		req := r.canonicalizeLocaleList(arg(args, 0))
		opts := r.coerceOptions(arg(args, 1))
		const svc = "Intl.v8BreakIterator"
		r.getStringOption(opts, "localeMatcher", svc, localeMatcherValues, "best fit")
		typ := r.getStringOption(opts, "type", svc, []string{"character", "word", "sentence", "line"}, "word")
		res := r.intlResolve(intl.SvcSegmenter, req, nil, nil, nil)
		bi := &intlBreakIterator{locale: res.Tag.String(), typ: typ, s: emptyString}
		o := r.ordinaryCreateFromConstructor(nt, r.intlR().breakIteratorProto, classObject)
		o.extend().internal = bi
		return objVal(o)
	}
	c, p := r.intlClass(ns, "v8BreakIterator", 0, newBI, func(r *Runtime, this Value, args []Value) Value {
		return newBI(r, args, nil)
	})
	ir.breakIteratorProto = p
	r.supportedLocalesOf(c, intl.SvcSegmenter)
	bi := func(r *Runtime, v Value, m string) *intlBreakIterator {
		return thisIntl[intlBreakIterator](r, v, "Intl.v8BreakIterator.prototype."+m)
	}
	r.defineFunc(p, "resolvedOptions", 0, func(r *Runtime, this Value, args []Value) Value {
		b := bi(r, this, "resolvedOptions")
		res := r.newPlainObject()
		r.setData(res, "locale", StringValue(b.locale))
		r.setData(res, "type", StringValue(b.typ))
		return objVal(res)
	})
	bound := func(name string, length int, f func(r *Runtime, b *intlBreakIterator, args []Value) Value) {
		r.defineGetter(p, r.atoms.internGo(name), name, func(r *Runtime, this Value, args []Value) Value {
			b := bi(r, this, name)
			return objVal(r.newNativeFunc("", length, func(r *Runtime, _ Value, args []Value) Value { return f(r, b, args) }))
		}, nil)
	}
	gran := func(t string) string {
		switch t {
		case "character":
			return "grapheme"
		case "line":
			return "word"
		}
		return t
	}
	bound("adoptText", 1, func(r *Runtime, b *intlBreakIterator, args []Value) Value {
		b.s = r.toString(arg(args, 0))
		b.list = segmentString(b.s, gran(b.typ))
		b.pos = 0
		return Undefined
	})
	bound("first", 0, func(r *Runtime, b *intlBreakIterator, args []Value) Value {
		b.pos = 0
		return Int(0)
	})
	bound("next", 0, func(r *Runtime, b *intlBreakIterator, args []Value) Value {
		if b.pos >= len(b.list) {
			return Int(-1)
		}
		b.pos++
		return Int(int64(b.list[b.pos-1].end))
	})
	bound("current", 0, func(r *Runtime, b *intlBreakIterator, args []Value) Value {
		if b.pos == 0 {
			return Int(0)
		}
		return Int(int64(b.list[b.pos-1].end))
	})
	bound("breakType", 0, func(r *Runtime, b *intlBreakIterator, args []Value) Value {
		if b.typ != "word" || b.pos == 0 {
			return StringValue("none")
		}
		if b.list[b.pos-1].wordLike {
			return StringValue("letter")
		}
		return StringValue("none")
	})
}

// RegionNames returns the names that regions have in a language ("de"), by
// their two-letter codes: the long ones, as Intl.DisplayNames has them, or
// the short ones (US) where there are such.
func RegionNames(lang string, short bool) map[string]string {
	style := "long"
	if short {
		style = "short"
	}
	res := intl.ResolveLocale(intl.SvcDisplayNames, []string{lang}, "en", nil, nil, nil)
	names := intl.NewDisplayNames(res.Data, style, "region", "dialect")
	out := map[string]string{}
	for a := 'A'; a <= 'Z'; a++ {
		for b := 'A'; b <= 'Z'; b++ {
			code := string([]rune{a, b})
			if name, ok := names.Of(code); ok && name != code {
				out[code] = name
			}
		}
	}
	return out
}
