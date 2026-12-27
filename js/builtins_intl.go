package js

import (
	"math"
	"slices"
	"strings"

	"github.com/adrianliechti/scout/internal/uni"
	"github.com/adrianliechti/scout/js/internal/intl"
)

// Intl (ECMA-402). The formatting and the locale data live in
// internal/intl; this file and builtins_intl_*.go are the JavaScript
// objects: option processing in the order the specification reads
// options, V8's error messages and the shape V8 gives the objects.
// Intl is a lazy builtin: a realm builds it on first access.

// SetLocale sets the default locale of Intl and the toLocale*String
// methods in every realm of the runtime ("" restores en-US). Browsers
// use their UI language (navigator.language).
func (r *Runtime) SetLocale(tag string) {
	if c, err := intl.CanonicalizeTag(tag); err == nil {
		r.locale = c
		return
	}
	r.locale = ""
}

// Locale returns the default locale.
func (r *Runtime) Locale() string { return r.defaultLocale() }

func (r *Runtime) defaultLocale() string {
	if r.locale == "" {
		return "en-US"
	}
	return r.locale
}

// localeCaches keeps the formatters of toLocaleString() and
// localeCompare() without arguments, for the default locale (and zone).
type localeCaches struct {
	temporal *temporalLocaleCache
	num      *intl.NumberFormatter
	numFor   string
	date     map[string]*intl.DateFormatter
	dateFor  map[string]string
	coll     *intl.Collator
	collFor  string
}

// intlRealm holds a realm's Intl intrinsics.
type intlRealm struct {
	numberFormatProto, dateTimeFormatProto, collatorProto, pluralRulesProto *Object
	relativeTimeFormatProto, listFormatProto, displayNamesProto             *Object
	localeProto, segmenterProto, segmentsProto, segmentIteratorProto        *Object
	breakIteratorProto, durationFormatProto                                 *Object
	numberFormatCtor, dateTimeFormatCtor, collatorCtor                      *Object
	// fallback symbols of the legacy constructor behavior
	fallbackSym *Symbol
}

func (r *Runtime) intlR() *intlRealm {
	r.need(lazyIntl)
	return r.realm.intl
}

func (r *Runtime) initIntl() {
	ir := &intlRealm{}
	r.realm.intl = ir
	ns := r.newObjectProto(r.objectProto, classObject)
	r.defineFunc(ns, "getCanonicalLocales", 1, func(r *Runtime, this Value, args []Value) Value {
		return r.stringArray(r.canonicalizeLocaleList(arg(args, 0)))
	})
	r.defineFunc(ns, "supportedValuesOf", 1, func(r *Runtime, this Value, args []Value) Value {
		key := r.toString(arg(args, 0)).String()
		var vals []string
		switch key {
		case "calendar", "collation", "currency", "numberingSystem", "timeZone", "unit":
			vals = intl.SupportedValues(key)
		default:
			panic(r.newRangeError("Invalid key : %s", key))
		}
		return r.stringArray(vals)
	})
	r.initDateTimeFormat(ns)
	r.initNumberFormat(ns)
	r.initCollator(ns)
	r.initBreakIterator(ns)
	r.initPluralRules(ns)
	r.initRelativeTimeFormat(ns)
	r.initListFormat(ns)
	r.initLocale(ns)
	r.initDisplayNames(ns)
	r.initSegmenter(ns)
	r.initDurationFormat(ns)
	r.setOwn(ns, symToStringTag, StringValue("Intl"), propConfigurable)
	r.defineGlobalBuiltin(r.atoms.internGo("Intl"), objVal(ns))
}

func (r *Runtime) stringArray(ss []string) Value {
	vals := make([]Value, len(ss))
	for i, s := range ss {
		vals[i] = StringValue(s)
	}
	return objVal(r.newArrayFrom(vals))
}

// intlClass creates an Intl constructor with its prototype: the
// constructor's [[Call]] runs call (nil: a TypeError asking for new).
func (r *Runtime) intlClass(ns *Object, name string, length int, ctor func(r *Runtime, args []Value, nt *Object) Value, call nativeFn) (*Object, *Object) {
	proto := r.newObjectProto(r.objectProto, classObject)
	if call == nil {
		call = func(r *Runtime, this Value, args []Value) Value {
			panic(r.newTypeError("Constructor Intl.%s requires 'new'", name))
		}
	}
	c := r.newNativeCtor(name, length, call, func(r *Runtime, args []Value, nt *Object) Value {
		return ctor(r, args, nt)
	}, proto)
	r.setOwn(proto, symToStringTag, StringValue("Intl."+name), propConfigurable)
	r.setOwn(ns, r.atoms.internGo(name), objVal(c), propHidden)
	return c, proto
}

// supportedLocalesOf defines a constructor's supportedLocalesOf.
func (r *Runtime) supportedLocalesOf(c *Object, svc intl.Service) {
	r.defineFunc(c, "supportedLocalesOf", 1, func(r *Runtime, this Value, args []Value) Value {
		req := r.canonicalizeLocaleList(arg(args, 0))
		opts := r.coerceOptions(arg(args, 1))
		if opts != nil {
			r.getStringOption(opts, "localeMatcher", "Intl.supportedLocalesOf", []string{"lookup", "best fit"}, "best fit")
		}
		return r.stringArray(intl.SupportedLocales(svc, req))
	})
}

// canonicalizeLocaleList implements CanonicalizeLocaleList.
func (r *Runtime) canonicalizeLocaleList(v Value) []string {
	if v.IsUndefined() {
		return nil
	}
	var o *Object
	if v.IsString() || v.IsObject() && v.obj().internal() != nil && isIntlLocale(v.obj()) {
		o = r.newArrayFrom([]Value{v})
	} else {
		o = r.toObject(v)
	}
	n := r.lengthOf(o)
	var out []string
	for k := int64(0); k < n; k++ {
		key := r.toPropertyKey(Number(float64(k)))
		if !r.hasProperty(o, key) {
			continue
		}
		e := r.get(o, key, objVal(o))
		if !e.IsString() && !e.IsObject() {
			panic(r.newTypeError("Language ID should be string or object."))
		}
		var tag string
		if e.IsObject() && isIntlLocale(e.obj()) {
			tag = e.obj().internal().(*intlLocale).tag.String()
		} else {
			tag = r.toString(e).String()
		}
		c, err := intl.CanonicalizeTag(tag)
		if err != nil {
			panic(r.newRangeError("Invalid language tag: %s", tag))
		}
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

// coerceOptions implements CoerceOptionsToObject (nil: undefined).
func (r *Runtime) coerceOptions(v Value) *Object {
	if v.IsUndefined() {
		return nil
	}
	return r.toObject(v)
}

// getOptionsObject implements GetOptionsObject (newer constructors:
// a non-object throws).
func (r *Runtime) getOptionsObject(v Value) *Object {
	if v.IsUndefined() {
		return nil
	}
	if !v.IsObject() {
		panic(r.newTypeError("Options argument must be an object"))
	}
	return v.obj()
}

func (r *Runtime) optGet(o *Object, name string) Value {
	if o == nil {
		return Undefined
	}
	return r.get(o, r.atoms.internGo(name), objVal(o))
}

// getStringOption implements GetOption for strings: def is returned for
// undefined ("" def with a nil list means undefined stays "").
func (r *Runtime) getStringOption(o *Object, name, service string, values []string, def string) string {
	v := r.optGet(o, name)
	if v.IsUndefined() {
		return def
	}
	s := r.toString(v).String()
	if values != nil && !slices.Contains(values, s) {
		panic(r.newRangeError("Value %s out of range for %s options property %s", s, service, name))
	}
	return s
}

// getBoolOption implements GetOption for booleans: 0 undefined, 1
// false, 2 true.
func (r *Runtime) getBoolOption(o *Object, name string) int {
	v := r.optGet(o, name)
	if v.IsUndefined() {
		return 0
	}
	if toBoolean(v) {
		return 2
	}
	return 1
}

// defaultNumberOption implements DefaultNumberOption (-1: undefined).
func (r *Runtime) defaultNumberOption(v Value, lo, hi int, def int, name string) int {
	if v.IsUndefined() {
		return def
	}
	f := r.toNumber(v)
	if math.IsNaN(f) || f < float64(lo) || f > float64(hi) {
		panic(r.newRangeError("%s value is out of range.", name))
	}
	return int(math.Floor(f))
}

// getNumberOption implements GetNumberOption.
func (r *Runtime) getNumberOption(o *Object, name string, lo, hi, def int) int {
	return r.defaultNumberOption(r.optGet(o, name), lo, hi, def, name)
}

// isTypeSequence checks the type production of a -u- value (3*8alphanum
// *("-" 3*8alphanum)), as numberingSystem and calendar options must be.
func isTypeSequence(s string) bool {
	if s == "" {
		return false
	}
	for _, p := range strings.Split(s, "-") {
		if len(p) < 3 || len(p) > 8 {
			return false
		}
		for i := 0; i < len(p); i++ {
			c := p[i]
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
				return false
			}
		}
	}
	return true
}

// intlResolve resolves the locale of a service.
func (r *Runtime) intlResolve(svc intl.Service, req []string, relevant []string, supports func(k, v string, l *intl.Locale) bool, options map[string]string) intl.Resolved {
	return intl.ResolveLocale(svc, req, r.defaultLocale(), relevant, supports, options)
}

// The optional legacy constructor behavior is shared by NumberFormat and
// DateTimeFormat. One symbol belongs to this realm, even if the constructors
// were called through another realm or have since been replaced.
func (ir *intlRealm) fallbackKey(r *Runtime) Atom {
	if ir.fallbackSym == nil {
		ir.fallbackSym = r.atoms.newSymbol(NewString("IntlLegacyConstructedSymbol"))
	}
	return ir.fallbackSym.atom
}

func (r *Runtime) chainIntlFormat(this Value, ctor, instance *Object) Value {
	if !r.ordinaryHasInstance(objVal(ctor), this) {
		return objVal(instance)
	}
	d := dataDesc(objVal(instance), 0)
	r.definePropertyOrThrow(this.obj(), r.realm.intl.fallbackKey(r), &d)
	return this
}

// Only the format getter and resolvedOptions can unwrap a legacy receiver.
// A real formatter always wins over a fallback on the same object.
func unwrapIntlFormat[T any](r *Runtime, this Value, ctor *Object, method string) *T {
	if this.IsObject() {
		if format, ok := this.obj().internal().(*T); ok {
			return format
		}
		if r.ordinaryHasInstance(objVal(ctor), this) {
			this = r.get(this.obj(), r.realm.intl.fallbackKey(r), this)
		}
	}
	return thisIntl[T](r, this, method)
}

// thisIntl returns the internal state of an Intl object of type T, or
// throws V8's incompatible receiver error.
func thisIntl[T any](r *Runtime, this Value, method string) *T {
	if this.IsObject() {
		if s, ok := this.obj().internal().(*T); ok {
			return s
		}
	}
	panic(r.newTypeError("Method %s called on incompatible receiver %s", method, r.noSideEffectsToString(this)))
}

// newPlainObject creates an ordinary object for results.
func (r *Runtime) newPlainObject() *Object {
	return r.newObjectProto(r.objectProto, classObject)
}

func (r *Runtime) setData(o *Object, key string, v Value) {
	r.createDataProperty(o, r.atoms.internGo(key), v)
}

// partsArray converts formatted parts to an array of {type, value}
// objects (and source for ranges, unit for relative times).
func (r *Runtime) partsArray(parts []intl.Part, extra func(o *Object, p intl.Part)) Value {
	vals := make([]Value, len(parts))
	for i, p := range parts {
		o := r.newPlainObject()
		r.setData(o, "type", StringValue(p.Type))
		r.setData(o, "value", StringValue(p.Value))
		if extra != nil {
			extra(o, p)
		} else if p.Source != "" {
			r.setData(o, "source", StringValue(p.Source))
		}
		vals[i] = objVal(o)
	}
	return objVal(r.newArrayFrom(vals))
}

// boundFormat returns the cached bound function of a format getter.
func (r *Runtime) boundFormat(cache **Object, length int, fn func(r *Runtime, v Value) Value) Value {
	if *cache == nil {
		*cache = r.newNativeFunc("", length, func(r *Runtime, this Value, args []Value) Value {
			return fn(r, arg(args, 0))
		})
	}
	return objVal(*cache)
}

// localeCase implements TransformCase. Share the context-dependent
// mappings with CSS, including combining marks around a dotted i.
func (r *Runtime) localeCase(s *String, locales Value, upper bool) *String {
	loc := r.defaultLocale()
	if req := r.canonicalizeLocaleList(locales); len(req) > 0 {
		loc = req[0]
	}
	lang, _, _ := strings.Cut(loc, "-")
	if lang != "tr" && lang != "az" && lang != "lt" {
		return r.caseConvert(s, upper)
	}
	t := uni.Transform{Lang: lang, Case: uni.Lowercase}
	special := byte('I')
	if upper {
		t.Case = uni.Uppercase
		special = 'i'
	}
	if s.isASCII() && (lang == "lt" || strings.IndexByte(s.ascii(), special) < 0) {
		return r.caseConvert(s, upper)
	}
	text := s.WTF8()
	b := stringBuilder{wide: true, u: make([]uint16, 0, s.Len())}
	var scratch [4]rune
	for i := 0; i < len(text); {
		// Surrogate code units are preserved by ECMAScript. They form
		// boundaries for the Unicode context rules on either side.
		if text[i] == 0xed && i+2 < len(text) && text[i+1] >= 0xa0 {
			b.writeGo(text[i : i+3])
			i += 3
			continue
		}
		mapped, n := t.Next(text, i, scratch[:0])
		for _, c := range mapped {
			b.writeRune(c)
		}
		i += n
	}
	return b.take()
}
