package intl

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// RelativeTimeFormatter formats relative times (Intl.RelativeTimeFormat).
type RelativeTimeFormatter struct {
	loc     *Locale
	style   string // long, short, narrow
	numeric string // always, auto
	nf      *NumberFormatter
}

// NewRelativeTimeFormatter creates a formatter for a data locale.
func NewRelativeTimeFormatter(loc *Locale, tag, ns, style, numeric string) *RelativeTimeFormatter {
	o := NumberOptions{Style: "decimal", MinInt: 1, MaxFrac: 3, RoundingType: "fractionDigits", RoundingIncrement: 1,
		RoundingMode: "halfExpand", UseGrouping: "auto", Notation: "standard", SignDisplay: "auto", NumberingSystem: ns}
	return &RelativeTimeFormatter{loc: loc, style: style, numeric: numeric, nf: NewNumberFormatter(loc, tag, o)}
}

func (r *RelativeTimeFormatter) field(unit, key string) (string, bool) {
	suffix := ""
	switch r.style {
	case "short":
		suffix = "-short"
	case "narrow":
		suffix = "-narrow"
	}
	for _, s := range []string{suffix, "-short", ""} {
		if v, ok := r.loc.lookup(catField, unit+s+"/"+key); ok {
			return v, true
		}
		if s == "" {
			break
		}
	}
	return "", false
}

// Format formats v units (singular unit name) as parts; number parts
// carry the unit.
func (r *RelativeTimeFormatter) Format(v float64, unit string) []Part {
	d := FromFloat(v)
	if r.numeric == "auto" {
		key := ""
		switch {
		case v == 0:
			key = "0"
		case v == 1 || v == 2 || v == -1 || v == -2:
			key = strconv.Itoa(int(v))
		}
		if key != "" {
			if s, ok := r.field(unit, "relative-type-"+key); ok {
				return []Part{{Type: "literal", Value: s}}
			}
		}
	}
	tense := "future"
	if d.Neg {
		tense = "past"
	}
	d.Neg = false
	cat := r.nf.Plural(d)
	pat, ok := r.field(unit, "relativeTime-type-"+tense+"/relativeTimePattern-count-"+cat)
	if !ok {
		pat, _ = r.field(unit, "relativeTime-type-"+tense+"/relativeTimePattern-count-other")
	}
	num := r.nf.Format(d)
	var out []Part
	i := strings.Index(pat, "{0}")
	if i < 0 {
		return []Part{{Type: "literal", Value: pat}}
	}
	if pat[:i] != "" {
		out = append(out, Part{Type: "literal", Value: pat[:i]})
	}
	for _, p := range num {
		p.Source = unit // the unit rides in Source
		out = append(out, p)
	}
	if rest := pat[i+3:]; rest != "" {
		out = append(out, Part{Type: "literal", Value: rest})
	}
	return out
}

// ListFormatter joins lists (Intl.ListFormat).
type ListFormatter struct {
	start, middle, end, two string
	lang                    string
}

// NewListFormatter creates a formatter: typ conjunction, disjunction or
// unit, style long, short or narrow.
func NewListFormatter(loc *Locale, tag, typ, style string) *ListFormatter {
	base := map[string]string{"conjunction": "standard", "disjunction": "or", "unit": "unit"}[typ]
	key := "listPattern-type-" + base
	if style != "long" {
		key += "-" + style
	}
	get := func(part string) string {
		if v, ok := loc.lookup(catList, key+"/"+part); ok {
			return v
		}
		if v, ok := loc.lookup(catList, "listPattern-type-"+base+"/"+part); ok {
			return v
		}
		return "{0}, {1}"
	}
	t, _ := ParseTag(tag)
	return &ListFormatter{start: get("start"), middle: get("middle"), end: get("end"), two: get("2"), lang: t.Lang}
}

// Format joins the items as parts (element and literal).
func (l *ListFormatter) Format(items []string) []Part {
	switch len(items) {
	case 0:
		return nil
	case 1:
		return []Part{{Type: "element", Value: items[0]}}
	}
	// build from the end: end(n-2, n-1), then middle, then start
	pat := func(p string, a []Part, b string) []Part {
		p = l.contextual(p, b)
		i0, i1 := strings.Index(p, "{0}"), strings.Index(p, "{1}")
		var out []Part
		lit := func(s string) {
			if s != "" {
				out = append(out, Part{Type: "literal", Value: s})
			}
		}
		lit(p[:i0])
		out = append(out, a...)
		lit(p[i0+3 : i1])
		out = append(out, Part{Type: "element", Value: b})
		lit(p[i1+3:])
		return out
	}
	if len(items) == 2 {
		return pat(l.two, []Part{{Type: "element", Value: items[0]}}, items[1])
	}
	n := len(items)
	// left to right: start, middles, end
	acc := pat(l.start, []Part{{Type: "element", Value: items[0]}}, items[1])
	for i := 2; i < n-1; i++ {
		acc = pat(l.middle, acc, items[i])
	}
	return pat(l.end, acc, items[n-1])
}

// contextual applies ICU's contextual list patterns: Spanish y→e, o→u,
// Hebrew ו→-ו.
func (l *ListFormatter) contextual(p, next string) string {
	switch l.lang {
	case "es":
		lower := strings.ToLower(next)
		if strings.Contains(p, " y ") {
			if strings.HasPrefix(lower, "i") && !startsWithAny(lower[1:], "a", "e", "o", "u") ||
				strings.HasPrefix(lower, "hi") && !startsWithAny(lower[2:], "a", "e") {
				return strings.Replace(p, " y ", " e ", 1)
			}
		}
		if strings.Contains(p, " o ") {
			if strings.HasPrefix(lower, "o") || strings.HasPrefix(lower, "ho") || strings.HasPrefix(lower, "8") ||
				strings.HasPrefix(lower, "11") && !hasDigitPrefixAt(lower, 2) {
				return strings.Replace(p, " o ", " u ", 1)
			}
		}
	case "he":
		r, _ := utf8.DecodeRuneInString(next)
		if !unicode.Is(unicode.Hebrew, r) && strings.Contains(p, "ו{1}") {
			return strings.Replace(p, "ו{1}", "ו-{1}", 1)
		}
	}
	return p
}

func startsWithAny(s string, prefixes ...string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

func hasDigitPrefixAt(s string, i int) bool {
	return i < len(s) && s[i] >= '0' && s[i] <= '9'
}

// DisplayNames looks up names of codes (Intl.DisplayNames).
type DisplayNames struct {
	loc                     *Locale
	style, typ, langDisplay string
}

// NewDisplayNames creates a lookup for a data locale.
func NewDisplayNames(loc *Locale, style, typ, langDisplay string) *DisplayNames {
	return &DisplayNames{loc: loc, style: style, typ: typ, langDisplay: langDisplay}
}

func (d *DisplayNames) alt(c cat, key string) (string, bool) {
	if d.style != "long" {
		if v, ok := d.loc.lookup(c, key+"-alt-short"); ok {
			return v, true
		}
	}
	return d.loc.lookup(c, key)
}

var calendarKeys = map[string]string{"gregory": "gregorian", "ethioaa": "ethiopic-amete-alem", "islamicc": "islamic-civil"}

// Of returns the name of code ("" and false: none), code being valid
// and canonical for the type.
func (d *DisplayNames) Of(code string) (string, bool) {
	switch d.typ {
	case "region":
		switch code {
		case "001":
			return "", false // not in Chrome's ICU
		case "HK", "MO":
			// Chromium's ICU has the short names of Hong Kong and Macao
			if v, ok := d.loc.lookup(catRegion, "t/"+code+"-alt-short"); ok {
				return v, true
			}
		}
		return d.alt(catRegion, "t/"+code)
	case "script":
		if d.style != "long" {
			if v, ok := d.loc.lookupPrimary(catRegion, "s/"+code+"-alt-short"); ok {
				return v, true
			}
		}
		return d.loc.lookupPrimary(catRegion, "s/"+code)
	case "currency":
		// V8 names currencies alike in every style
		if code == "XXX" {
			return "", false
		}
		return d.loc.lookup(catCur, code+"/displayName")
	case "calendar":
		k := code
		if c, ok := calendarKeys[code]; ok {
			k = c
		}
		return d.loc.lookupPrimary(catRegion, "types/calendar/"+k)
	case "dateTimeField":
		k := map[string]string{"weekOfYear": "week", "dayPeriod": "dayperiod", "timeZoneName": "zone"}[code]
		if k == "" {
			k = code
		}
		switch d.style {
		case "short":
			k += "-short"
		case "narrow":
			k += "-narrow"
		}
		return d.loc.lookup(catField, k+"/displayName")
	case "language":
		return d.language(code)
	}
	return "", false
}

// language names a language tag: the whole tag's name, else the
// language's with its script, region and variants in parentheses.
func (d *DisplayNames) language(code string) (string, bool) {
	t, err := ParseTag(code)
	if err != nil {
		return "", false
	}
	rest := Tag{Script: t.Script, Region: t.Region, Variants: t.Variants}
	if d.langDisplay != "standard" {
		// ICU's dialect names: language-script-region when both are
		// there (its buffer keeps that key, so nothing else matches), else
		// language-script or language-region
		var key string
		switch {
		case t.Script != "" && t.Region != "":
			key = t.Lang + "-" + t.Script + "-" + t.Region
		case t.Script != "":
			key = t.Lang + "-" + t.Script
		case t.Region != "":
			key = t.Lang + "-" + t.Region
		}
		if key != "" {
			if v, ok := d.alt(catLang, key); ok {
				return d.compose(v, Tag{Variants: t.Variants}), true
			}
		}
	}
	name, ok := d.alt(catLang, t.Lang)
	if !ok {
		if rest.Script == "" && rest.Region == "" {
			return "", false
		}
		name = t.Lang
	}
	return d.compose(name, rest), true
}

func (d *DisplayNames) compose(name string, rest Tag) string {
	var extra []string
	if rest.Script != "" {
		if v, ok := d.loc.lookupPrimary(catRegion, "s/"+rest.Script); ok {
			extra = append(extra, v)
		} else {
			extra = append(extra, rest.Script)
		}
	}
	if rest.Region != "" {
		if v, ok := d.loc.lookup(catRegion, "t/"+rest.Region); ok {
			extra = append(extra, v)
		} else {
			extra = append(extra, rest.Region)
		}
	}
	for _, v := range rest.Variants {
		extra = append(extra, strings.ToUpper(v))
	}
	if len(extra) == 0 {
		return name
	}
	sep := d.loc.get(catRegion, "localeDisplayPattern/localeSeparator")
	if sep == "" {
		sep = "{0}, {1}"
	}
	joined := extra[0]
	for _, e := range extra[1:] {
		joined = strings.Replace(strings.Replace(sep, "{0}", joined, 1), "{1}", e, 1)
	}
	pat := d.loc.get(catRegion, "localeDisplayPattern/localePattern")
	if pat == "" {
		pat = "{0} ({1})"
	}
	return strings.Replace(strings.Replace(pat, "{0}", name, 1), "{1}", joined, 1)
}

// LocaleInfo answers Intl.Locale's info getters.
type LocaleInfo struct{ Tag Tag }

// A Unicode region override or subdivision has a two-letter or
// three-digit region followed by one to four alphanumeric characters.
func (li LocaleInfo) subdivision(key string) string {
	code, ok := li.Tag.Keyword(key)
	if !ok || len(code) < 3 {
		return ""
	}
	n := 2
	if !isAlpha(code[:2]) {
		if !isDigit(code[:3]) {
			return ""
		}
		n = 3
	}
	if len(code) > n+4 || !isAlnum(code[n:]) {
		return ""
	}
	return Canonicalize(Tag{Lang: "und", Region: strings.ToUpper(code[:n])}).Region
}

func (li LocaleInfo) region() string {
	if r := li.subdivision("rg"); r != "" {
		return r
	}
	if li.Tag.Region != "" {
		return li.Tag.Region
	}
	if r := li.subdivision("sd"); r != "" {
		return r
	}
	if m, ok := maximizeTag(li.Tag); ok && m.Region != "" {
		return m.Region
	}
	return "001"
}

// Calendars lists the preferred calendars.
func (li LocaleInfo) Calendars() []string {
	if v, ok := li.Tag.Keyword("ca"); ok && v != "" {
		return []string{v}
	}
	p := supp("calendars")[li.region()]
	if p == "" {
		p = supp("calendars")["001"]
	}
	var out []string
	for _, c := range strings.Fields(p) {
		switch c {
		case "gregorian":
			c = "gregory"
		case "ethiopic-amete-alem":
			c = "ethioaa"
		}
		out = append(out, c)
	}
	return out
}

// Collations gives an explicit preference, otherwise the collations
// that the collator accepts for this language.
func (li LocaleInfo) Collations() []string {
	if v, ok := li.Tag.Keyword("co"); ok {
		return []string{v}
	}
	var ids []string
	for _, co := range collations {
		if co.lang == "" || li.Tag.Lang == co.lang {
			ids = append(ids, co.id)
		}
	}
	return ids
}

// HourCycles lists the hour cycles.
func (li LocaleInfo) HourCycles() []string {
	t := li.Tag
	t.Region = li.region()
	return []string{DefaultHourCycle(t)}
}

// NumberingSystems lists the numbering systems.
func (li LocaleInfo) NumberingSystems() []string {
	if v, ok := li.Tag.Keyword("nu"); ok {
		return []string{v}
	}
	l := LocaleData(li.Tag)
	def := DefaultNumberingSystem(l)
	if native := l.get(catNum, "otherNumberingSystems/native"); native != def && IsNumberingSystem(native) {
		return []string{def, native}
	}
	return []string{def}
}

// TimeZones lists the time zones of the locale's region (nil without one).
func (li LocaleInfo) TimeZones() []string {
	if li.Tag.Region == "" {
		return nil
	}
	var out []string
	for z, r := range supp("zone/region") {
		if r == li.Tag.Region {
			out = append(out, z)
		}
	}
	sortStrings(out)
	return out
}

// TextDirection returns the default direction of the explicit or likely
// script. The empty string denotes an unknown or unwritten direction.
func (li LocaleInfo) TextDirection() string {
	script := li.Tag.Script
	if script == "" {
		script = Maximize(li.Tag).Script
	}
	// The RTL field of CLDR common/properties/scriptMetadata.txt.
	switch script {
	case "Aran", "Syre", "Syrj", "Syrn": // Arabic and Syriac script variants
		return "rtl"
	case "Adlm", "Arab", "Armi", "Avst", "Chrs", "Cprt", "Elym", "Gara",
		"Hatr", "Hebr", "Hung", "Khar", "Lydi", "Mand", "Mani", "Mend",
		"Merc", "Mero", "Narb", "Nbat", "Nkoo", "Orkh", "Ougr", "Palm",
		"Phli", "Phlp", "Phnx", "Prti", "Rohg", "Samr", "Sarb", "Sidt",
		"Sogd", "Sogo", "Syrc", "Thaa", "Yezi":
		return "rtl"
	case "", "Zyyy", "Zinh", "Zzzz", "Zxxx", "Brai":
		return ""
	case "Latn", "Cyrl", "Grek", "Hans", "Hant", "Hani", "Hang", "Kore", "Jpan", "Deva":
		return "ltr"
	}
	// A well-formed script subtag need not represent a known script.
	if script >= "Qaaa" && script <= "Qabx" {
		return ""
	}
	if _, ok := dataLocale("en").lookup(catRegion, "s/"+script); ok {
		return "ltr"
	}
	return ""
}

var dayNum = map[string]int{"mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6, "sun": 7}

// WeekInfo returns the first day of the week, the weekend (1 Monday ...
// 7 Sunday) and the minimal days of the first week.
func (li LocaleInfo) WeekInfo() (first int, weekend []int, minDays int) {
	wd := supp("weekdata")
	r := li.region()
	get := func(prefix string) string {
		if v, ok := wd[prefix+r]; ok {
			return v
		}
		return wd[prefix+"001"]
	}
	first = dayNum[get("first:")]
	if fw, ok := li.Tag.Keyword("fw"); ok && dayNum[fw] != 0 {
		first = dayNum[fw]
	}
	minDays, _ = strconv.Atoi(get("min:"))
	s, e := dayNum[get("wkstart:")], dayNum[get("wkend:")]
	for d := s; ; d = d%7 + 1 {
		weekend = append(weekend, d)
		if d == e || len(weekend) > 7 {
			break
		}
	}
	sortInts(weekend)
	return
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

func sortInts(s []int) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}
