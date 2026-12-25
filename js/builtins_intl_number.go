package js

import (
	"slices"
	"strings"

	"github.com/adrianliechti/scout/js/internal/intl"
)

// Intl.NumberFormat and Intl.PluralRules.

type intlNumberFormat struct {
	locale   string
	o        intl.NumberOptions
	priority string // computed rounding priority
	f        *intl.NumberFormatter
	bound    *Object
}

var roundingIncrements = []int{1, 2, 5, 10, 20, 25, 50, 100, 200, 250, 500, 1000, 2000, 2500, 5000}

var roundingModes = []string{"ceil", "floor", "expand", "trunc", "halfCeil", "halfFloor", "halfExpand", "halfTrunc", "halfEven"}

// numberingSystemOption reads and checks the numberingSystem option.
func (r *Runtime) numberingSystemOption(opts *Object, service string) string {
	return r.typeOption(opts, "numberingSystem")
}

// typeOption reads an option whose value is a -u- type (numberingSystem,
// calendar, collation): "" for undefined.
func (r *Runtime) typeOption(opts *Object, name string) string {
	v := r.optGet(opts, name)
	if v.IsUndefined() {
		return ""
	}
	s := r.toString(v).String()
	if !isTypeSequence(s) {
		panic(r.newRangeError("Invalid %s : %s", name, s))
	}
	return s
}

func supportsNu(k, v string, l *intl.Locale) bool {
	return k == "nu" && intl.IsNumberingSystem(v)
}

// digitOptions implements SetNumberFormatDigitOptions.
func (r *Runtime) digitOptions(o *intl.NumberOptions, opts *Object, mnfdDefault, mxfdDefault int, notation string) string {
	o.MinInt = r.getNumberOption(opts, "minimumIntegerDigits", 1, 21, 1)
	mnfd := r.optGet(opts, "minimumFractionDigits")
	mxfd := r.optGet(opts, "maximumFractionDigits")
	mnsd := r.optGet(opts, "minimumSignificantDigits")
	mxsd := r.optGet(opts, "maximumSignificantDigits")
	inc := r.getNumberOption(opts, "roundingIncrement", 1, 5000, 1)
	if !slices.Contains(roundingIncrements, inc) {
		panic(r.newRangeError("roundingIncrement value is out of range."))
	}
	o.RoundingIncrement = inc
	o.RoundingMode = intl.RoundingMode(r.getStringOption(opts, "roundingMode", "Intl.NumberFormat", roundingModes, "halfExpand"))
	priority := r.getStringOption(opts, "roundingPriority", "Intl.NumberFormat", []string{"auto", "morePrecision", "lessPrecision"}, "auto")
	o.TrailingZeroDisplay = r.getStringOption(opts, "trailingZeroDisplay", "Intl.NumberFormat", []string{"auto", "stripIfInteger"}, "auto")
	if inc != 1 {
		mxfdDefault = mnfdDefault
	}
	hasSd := !mnsd.IsUndefined() || !mxsd.IsUndefined()
	hasFd := !mnfd.IsUndefined() || !mxfd.IsUndefined()
	needSd, needFd := true, true
	if priority == "auto" {
		needSd = hasSd
		if needSd || !hasFd && notation == "compact" {
			needFd = false
		}
	}
	if needSd {
		if hasSd {
			o.MinSig = r.defaultNumberOption(mnsd, 1, 21, 1, "minimumSignificantDigits")
			o.MaxSig = r.defaultNumberOption(mxsd, o.MinSig, 21, 21, "maximumSignificantDigits")
		} else {
			o.MinSig, o.MaxSig = 1, 21
		}
	}
	if needFd {
		if hasFd {
			lo := r.defaultNumberOption(mnfd, 0, 100, -1, "minimumFractionDigits")
			hi := r.defaultNumberOption(mxfd, 0, 100, -1, "maximumFractionDigits")
			switch {
			case lo < 0:
				lo = min(mnfdDefault, hi)
			case hi < 0:
				hi = max(mxfdDefault, lo)
			case lo > hi:
				panic(r.newRangeError("maximumFractionDigits value is out of range."))
			}
			o.MinFrac, o.MaxFrac = lo, hi
		} else {
			o.MinFrac, o.MaxFrac = mnfdDefault, mxfdDefault
		}
	}
	switch {
	case !needSd && !needFd:
		o.MinFrac, o.MaxFrac, o.MinSig, o.MaxSig = 0, 0, 1, 2
		o.RoundingType = "morePrecision"
		priority = "morePrecision"
	case priority == "auto":
		if hasSd {
			o.RoundingType = "significantDigits"
		} else {
			o.RoundingType = "fractionDigits"
		}
	default:
		o.RoundingType = priority
	}
	if inc != 1 {
		if o.RoundingType != "fractionDigits" {
			panic(r.newTypeError("Rounding increment is only supported for fraction digits"))
		}
		if o.MaxFrac != o.MinFrac {
			panic(r.newRangeError("maximumFractionDigits value is out of range."))
		}
	}
	return priority
}

func isWellFormedCurrency(s string) bool {
	if len(s) != 3 {
		return false
	}
	for i := 0; i < 3; i++ {
		if c := s[i] | 0x20; c < 'a' || c > 'z' {
			return false
		}
	}
	return true
}

// isWellFormedUnit implements IsWellFormedUnitIdentifier.
func isWellFormedUnit(u string) bool {
	if intl.IsSanctionedUnit(u) {
		return true
	}
	a, b, ok := strings.Cut(u, "-per-")
	return ok && intl.IsSanctionedUnit(a) && intl.IsSanctionedUnit(b)
}

// newNumberFormat implements InitializeNumberFormat.
func (r *Runtime) newNumberFormat(locales, options Value, nt *Object) *Object {
	req := r.canonicalizeLocaleList(locales)
	opts := r.coerceOptions(options)
	const svc = "Intl.NumberFormat"
	r.getStringOption(opts, "localeMatcher", svc, []string{"lookup", "best fit"}, "best fit")
	ns := r.numberingSystemOption(opts, svc)
	res := r.intlResolve(intl.SvcNumber, req, []string{"nu"}, supportsNu, map[string]string{"nu": ns})
	nf := &intlNumberFormat{locale: res.Tag.String()}
	o := &nf.o
	o.NumberingSystem = res.Keywords["nu"]
	if o.NumberingSystem == "" {
		o.NumberingSystem = intl.DefaultNumberingSystem(res.Data)
	}
	// SetNumberFormatUnitOptions
	o.Style = r.getStringOption(opts, "style", svc, []string{"decimal", "percent", "currency", "unit"}, "decimal")
	cur := r.optGet(opts, "currency")
	if !cur.IsUndefined() {
		c := r.toString(cur).String()
		if !isWellFormedCurrency(c) {
			panic(r.newRangeError("Invalid currency code : %s", c))
		}
		o.Currency = strings.ToUpper(c)
	}
	if o.Style == "currency" && o.Currency == "" {
		panic(r.newTypeError("Currency code is required with currency style."))
	}
	o.CurrencyDisplay = r.getStringOption(opts, "currencyDisplay", svc, []string{"code", "symbol", "narrowSymbol", "name"}, "symbol")
	o.CurrencySign = r.getStringOption(opts, "currencySign", svc, []string{"standard", "accounting"}, "standard")
	unit := r.optGet(opts, "unit")
	if !unit.IsUndefined() {
		u := r.toString(unit).String()
		if !isWellFormedUnit(u) {
			panic(r.newRangeError("Invalid unit argument for Intl.NumberFormat() '%s'", u))
		}
		o.Unit = u
	}
	if o.Style == "unit" && o.Unit == "" {
		panic(r.newTypeError("Invalid unit argument for Intl.NumberFormat() ''"))
	}
	o.UnitDisplay = r.getStringOption(opts, "unitDisplay", svc, []string{"short", "narrow", "long"}, "short")
	o.Notation = r.getStringOption(opts, "notation", svc, []string{"standard", "scientific", "engineering", "compact"}, "standard")
	mnfd, mxfd := 0, 3
	switch {
	case o.Style == "currency" && o.Notation == "standard":
		cd := intl.CurrencyDigits(o.Currency)
		mnfd, mxfd = cd, cd
	case o.Style == "percent":
		mnfd, mxfd = 0, 0
	}
	nf.priority = r.digitOptions(o, opts, mnfd, mxfd, o.Notation)
	o.CompactDisplay = r.getStringOption(opts, "compactDisplay", svc, []string{"short", "long"}, "short")
	defGrouping := "auto"
	if o.Notation == "compact" {
		defGrouping = "min2"
	}
	o.UseGrouping = r.groupingOption(opts, defGrouping)
	o.SignDisplay = r.getStringOption(opts, "signDisplay", svc, []string{"auto", "never", "always", "exceptZero", "negative"}, "auto")
	nf.f = intl.NewNumberFormatter(res.Data, nf.locale, *o)
	obj := r.ordinaryCreateFromConstructor(nt, r.intlR().numberFormatProto, classObject)
	obj.extend().internal = nf
	return obj
}

// groupingOption implements GetBooleanOrStringNumberFormatOption for
// useGrouping ("false": false).
func (r *Runtime) groupingOption(opts *Object, def string) string {
	v := r.optGet(opts, "useGrouping")
	switch {
	case v.IsUndefined():
		return def
	case v.n == kindTrue:
		return "always"
	case !toBoolean(v):
		return "false"
	}
	s := r.toString(v).String()
	if s == "true" || s == "false" {
		return def
	}
	if s != "min2" && s != "auto" && s != "always" {
		panic(r.newRangeError("Value %s out of range for Intl.NumberFormat options property useGrouping", s))
	}
	return s
}

// toIntlMathValue implements ToIntlMathematicalValue.
func (r *Runtime) toIntlMathValue(v Value) intl.Decimal {
	p := r.toPrimitive(v, hintNumber)
	switch p.Kind() {
	case KindBigInt:
		return intl.FromInt(p.big().String())
	case KindString:
		d, ok := intl.ParseDecimal(trimString(p.str(), 3).String())
		if !ok {
			return intl.Decimal{NaN: true}
		}
		return d
	}
	return intl.FromFloat(r.toNumber(p))
}

func (r *Runtime) initNumberFormat(ns *Object) {
	ir := r.realm.intl
	var c *Object
	c, ir.numberFormatProto = r.intlClass(ns, "NumberFormat", 0, func(r *Runtime, args []Value, nt *Object) Value {
		return objVal(r.newNumberFormat(arg(args, 0), arg(args, 1), nt))
	}, func(r *Runtime, this Value, args []Value) Value {
		return r.chainIntlFormat(this, r.realm.intl.numberFormatCtor, r.newNumberFormat(arg(args, 0), arg(args, 1), nil))
	})
	ir.numberFormatCtor = c
	r.supportedLocalesOf(c, intl.SvcNumber)
	p := ir.numberFormatProto
	r.defineFunc(p, "resolvedOptions", 0, func(r *Runtime, this Value, args []Value) Value {
		nf := unwrapIntlFormat[intlNumberFormat](r, this, r.realm.intl.numberFormatCtor, "UnwrapNumberFormat")
		o := nf.o
		res := r.newPlainObject()
		r.setData(res, "locale", StringValue(nf.locale))
		r.setData(res, "numberingSystem", StringValue(o.NumberingSystem))
		r.setData(res, "style", StringValue(o.Style))
		if o.Style == "currency" {
			r.setData(res, "currency", StringValue(o.Currency))
			r.setData(res, "currencyDisplay", StringValue(o.CurrencyDisplay))
			r.setData(res, "currencySign", StringValue(o.CurrencySign))
		}
		if o.Style == "unit" {
			r.setData(res, "unit", StringValue(o.Unit))
			r.setData(res, "unitDisplay", StringValue(o.UnitDisplay))
		}
		r.setData(res, "minimumIntegerDigits", Int(int64(o.MinInt)))
		if o.RoundingType != "significantDigits" {
			r.setData(res, "minimumFractionDigits", Int(int64(o.MinFrac)))
			r.setData(res, "maximumFractionDigits", Int(int64(o.MaxFrac)))
		}
		if o.RoundingType != "fractionDigits" {
			r.setData(res, "minimumSignificantDigits", Int(int64(o.MinSig)))
			r.setData(res, "maximumSignificantDigits", Int(int64(o.MaxSig)))
		}
		if o.UseGrouping == "false" {
			r.setData(res, "useGrouping", False)
		} else {
			r.setData(res, "useGrouping", StringValue(o.UseGrouping))
		}
		r.setData(res, "notation", StringValue(o.Notation))
		if o.Notation == "compact" {
			r.setData(res, "compactDisplay", StringValue(o.CompactDisplay))
		}
		r.setData(res, "signDisplay", StringValue(o.SignDisplay))
		r.setData(res, "roundingIncrement", Int(int64(o.RoundingIncrement)))
		r.setData(res, "roundingMode", StringValue(string(o.RoundingMode)))
		r.setData(res, "roundingPriority", StringValue(nf.priority))
		r.setData(res, "trailingZeroDisplay", StringValue(o.TrailingZeroDisplay))
		return objVal(res)
	})
	r.defineFunc(p, "formatToParts", 1, func(r *Runtime, this Value, args []Value) Value {
		nf := thisIntl[intlNumberFormat](r, this, "Intl.NumberFormat.prototype.formatToParts")
		return r.partsArray(nf.f.Format(r.toIntlMathValue(arg(args, 0))), nil)
	})
	r.defineGetter(p, r.atoms.internGo("format"), "format", func(r *Runtime, this Value, args []Value) Value {
		nf := unwrapIntlFormat[intlNumberFormat](r, this, r.realm.intl.numberFormatCtor, "UnwrapNumberFormat")
		return r.boundFormat(&nf.bound, 1, func(r *Runtime, v Value) Value {
			return StringValue(nf.f.FormatString(r.toIntlMathValue(v)))
		})
	}, nil)
	rangeArgs := func(r *Runtime, args []Value, method string) (intl.Decimal, intl.Decimal) {
		if arg(args, 0).IsUndefined() {
			panic(r.newTypeError("Invalid start : undefined"))
		}
		if arg(args, 1).IsUndefined() {
			panic(r.newTypeError("Invalid end : undefined"))
		}
		a, b := r.toIntlMathValue(arg(args, 0)), r.toIntlMathValue(arg(args, 1))
		if a.NaN {
			panic(r.newRangeError("Invalid start : NaN"))
		}
		if b.NaN {
			panic(r.newRangeError("Invalid end : NaN"))
		}
		return a, b
	}
	r.defineFunc(p, "formatRange", 2, func(r *Runtime, this Value, args []Value) Value {
		nf := thisIntl[intlNumberFormat](r, this, "Intl.NumberFormat.prototype.formatRange")
		a, b := rangeArgs(r, args, "formatRange")
		var sb strings.Builder
		for _, p := range nf.f.FormatRange(a, b) {
			sb.WriteString(p.Value)
		}
		return StringValue(sb.String())
	})
	r.defineFunc(p, "formatRangeToParts", 2, func(r *Runtime, this Value, args []Value) Value {
		nf := thisIntl[intlNumberFormat](r, this, "Intl.NumberFormat.prototype.formatRangeToParts")
		a, b := rangeArgs(r, args, "formatRangeToParts")
		return r.partsArray(nf.f.FormatRange(a, b), nil)
	})
}

// numberToLocaleString implements Number.prototype.toLocaleString and
// BigInt.prototype.toLocaleString.
func (r *Runtime) numberToLocaleString(d intl.Decimal, locales, options Value) Value {
	if locales.IsUndefined() && options.IsUndefined() {
		if f := r.defaultNumberFormatter(); f != nil {
			return StringValue(f.FormatString(d))
		}
	}
	r.need(lazyIntl)
	nf := r.newNumberFormat(locales, options, nil).internal().(*intlNumberFormat)
	return StringValue(nf.f.FormatString(d))
}

// defaultNumberFormatter caches the formatter of toLocaleString().
func (r *Runtime) defaultNumberFormatter() *intl.NumberFormatter {
	loc := r.defaultLocale()
	if r.localeFmt.num != nil && r.localeFmt.numFor == loc {
		return r.localeFmt.num
	}
	res := intl.ResolveLocale(intl.SvcNumber, []string{loc}, loc, []string{"nu"}, supportsNu, nil)
	o := intl.NumberOptions{Style: "decimal", MinInt: 1, MaxFrac: 3, RoundingType: "fractionDigits", RoundingIncrement: 1,
		RoundingMode: "halfExpand", TrailingZeroDisplay: "auto", UseGrouping: "auto", Notation: "standard", SignDisplay: "auto"}
	o.NumberingSystem = res.Keywords["nu"]
	if o.NumberingSystem == "" {
		o.NumberingSystem = intl.DefaultNumberingSystem(res.Data)
	}
	r.localeFmt.num = intl.NewNumberFormatter(res.Data, res.Tag.String(), o)
	r.localeFmt.numFor = loc
	return r.localeFmt.num
}

// Intl.PluralRules

type intlPluralRules struct {
	locale  string
	typ     string
	o       intl.NumberOptions
	prio    string
	f       *intl.NumberFormatter
	rules   *intl.PluralRules
	ordinal bool
}

func (r *Runtime) initPluralRules(ns *Object) {
	ir := r.realm.intl
	c, p := r.intlClass(ns, "PluralRules", 0, func(r *Runtime, args []Value, nt *Object) Value {
		req := r.canonicalizeLocaleList(arg(args, 0))
		opts := r.coerceOptions(arg(args, 1))
		const svc = "Intl.PluralRules"
		r.getStringOption(opts, "localeMatcher", svc, []string{"lookup", "best fit"}, "best fit")
		pr := &intlPluralRules{}
		pr.typ = r.getStringOption(opts, "type", svc, []string{"cardinal", "ordinal"}, "cardinal")
		pr.o.Notation = r.getStringOption(opts, "notation", svc, []string{"standard", "scientific", "engineering", "compact"}, "standard")
		pr.o.CompactDisplay = r.getStringOption(opts, "compactDisplay", svc, []string{"short", "long"}, "short")
		pr.prio = r.digitOptions(&pr.o, opts, 0, 3, pr.o.Notation)
		res := r.intlResolve(intl.SvcPlural, req, nil, nil, nil)
		pr.locale = res.Tag.String()
		pr.ordinal = pr.typ == "ordinal"
		pr.o.Style, pr.o.UseGrouping, pr.o.NumberingSystem = "decimal", "false", "latn"
		pr.f = intl.NewNumberFormatter(res.Data, pr.locale, pr.o)
		pr.rules = intl.Plurals(pr.locale, pr.ordinal)
		o := r.ordinaryCreateFromConstructor(nt, r.intlR().pluralRulesProto, classObject)
		o.extend().internal = pr
		return objVal(o)
	}, nil)
	ir.pluralRulesProto = p
	r.supportedLocalesOf(c, intl.SvcPlural)
	r.defineFunc(p, "resolvedOptions", 0, func(r *Runtime, this Value, args []Value) Value {
		pr := thisIntl[intlPluralRules](r, this, "Intl.PluralRules.prototype.resolvedOptions")
		res := r.newPlainObject()
		r.setData(res, "locale", StringValue(pr.locale))
		r.setData(res, "type", StringValue(pr.typ))
		r.setData(res, "notation", StringValue(pr.o.Notation))
		if pr.o.Notation == "compact" {
			r.setData(res, "compactDisplay", StringValue(pr.o.CompactDisplay))
		}
		r.setData(res, "minimumIntegerDigits", Int(int64(pr.o.MinInt)))
		if pr.o.RoundingType != "significantDigits" {
			r.setData(res, "minimumFractionDigits", Int(int64(pr.o.MinFrac)))
			r.setData(res, "maximumFractionDigits", Int(int64(pr.o.MaxFrac)))
		}
		if pr.o.RoundingType != "fractionDigits" {
			r.setData(res, "minimumSignificantDigits", Int(int64(pr.o.MinSig)))
			r.setData(res, "maximumSignificantDigits", Int(int64(pr.o.MaxSig)))
		}
		r.setData(res, "pluralCategories", r.stringArray(intl.PluralCategoriesOrdered(pr.rules)))
		r.setData(res, "roundingIncrement", Int(int64(pr.o.RoundingIncrement)))
		r.setData(res, "roundingMode", StringValue(string(pr.o.RoundingMode)))
		r.setData(res, "roundingPriority", StringValue(pr.prio))
		r.setData(res, "trailingZeroDisplay", StringValue(pr.o.TrailingZeroDisplay))
		return objVal(res)
	})
	r.defineFunc(p, "select", 1, func(r *Runtime, this Value, args []Value) Value {
		pr := thisIntl[intlPluralRules](r, this, "Intl.PluralRules.prototype.select")
		return StringValue(pr.selectNum(r.toIntlMathValue(arg(args, 0))))
	})
	r.defineFunc(p, "selectRange", 2, func(r *Runtime, this Value, args []Value) Value {
		pr := thisIntl[intlPluralRules](r, this, "Intl.PluralRules.prototype.selectRange")
		if arg(args, 0).IsUndefined() {
			panic(r.newTypeError("Invalid startRange : undefined"))
		}
		if arg(args, 1).IsUndefined() {
			panic(r.newTypeError("Invalid endRange : undefined"))
		}
		a, b := r.toIntlMathValue(arg(args, 0)), r.toIntlMathValue(arg(args, 1))
		if a.NaN {
			panic(r.newRangeError("Invalid startRange : NaN"))
		}
		if b.NaN {
			panic(r.newRangeError("Invalid endRange : NaN"))
		}
		return StringValue(intl.PluralRange(pr.locale, pr.selectNum(a), pr.selectNum(b)))
	})
}

func (pr *intlPluralRules) selectNum(d intl.Decimal) string {
	if d.NaN || d.Inf {
		return "other"
	}
	return pr.rules.Select(pr.f.Operands(d))
}
