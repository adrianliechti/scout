package intl

import (
	"errors"
	"slices"
	"sort"
	"strings"
	"sync"
)

// Tag is a parsed Unicode BCP 47 locale identifier (UTS #35).
type Tag struct {
	Lang, Script, Region string
	Variants             []string
	UAttrs               []string    // attributes of the -u- extension
	UKeys                [][2]string // keywords of the -u- extension, sorted by key ("" value: true)
	Exts                 []string    // other extensions ("t-...", "a-..."), sorted by singleton
	Private              string      // "x-..."
}

// ErrInvalidTag reports a string that is not a structurally valid
// language tag.
var ErrInvalidTag = errors.New("invalid language tag")

func isAlpha(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i] | 0x20
		if c < 'a' || c > 'z' {
			return false
		}
	}
	return s != ""
}

func isDigit(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

func isAlnum(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c|0x20 >= 'a' && c|0x20 <= 'z') {
			return false
		}
	}
	return s != ""
}

func title(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + strings.ToLower(s[1:])
}

// IsLanguageSubtag checks the language alone, without script, region or variants.
func IsLanguageSubtag(s string) bool {
	return len(s) >= 2 && len(s) <= 8 && len(s) != 4 && isAlpha(s)
}

// ParseTag parses s as ECMA-402's IsStructurallyValidLanguageTag
// requires and normalizes the case of its subtags.
func ParseTag(s string) (Tag, error) {
	var t Tag
	if IsLanguageSubtag(s) {
		t.Lang = strings.ToLower(s)
		return t, nil
	}
	if s == "" || !isASCII(s) {
		return t, ErrInvalidTag
	}
	parts := strings.Split(strings.ToLower(s), "-")
	i := 0
	// unicode_language_subtag: alpha{2,3} | alpha{5,8}; "root" is not a tag
	if !IsLanguageSubtag(parts[0]) {
		return t, ErrInvalidTag
	}
	t.Lang = parts[0]
	i++
	if i < len(parts) && len(parts[i]) == 4 && isAlpha(parts[i]) {
		t.Script = title(parts[i])
		i++
	}
	if i < len(parts) && (len(parts[i]) == 2 && isAlpha(parts[i]) || len(parts[i]) == 3 && isDigit(parts[i])) {
		t.Region = strings.ToUpper(parts[i])
		i++
	}
	for i < len(parts) {
		p := parts[i]
		if len(p) >= 5 && len(p) <= 8 && isAlnum(p) || len(p) == 4 && p[0] >= '0' && p[0] <= '9' && isAlnum(p) {
			if slices.Contains(t.Variants, p) {
				return t, ErrInvalidTag
			}
			t.Variants = append(t.Variants, p)
			i++
			continue
		}
		break
	}
	seen := map[byte]bool{}
	for i < len(parts) {
		p := parts[i]
		if len(p) != 1 || !isAlnum(p) {
			return t, ErrInvalidTag
		}
		single := p[0]
		if single == 'x' {
			if i+1 >= len(parts) {
				return t, ErrInvalidTag
			}
			for _, q := range parts[i+1:] {
				if len(q) < 1 || len(q) > 8 || !isAlnum(q) {
					return t, ErrInvalidTag
				}
			}
			t.Private = strings.Join(parts[i:], "-")
			break
		}
		if seen[single] {
			return t, ErrInvalidTag
		}
		seen[single] = true
		i++
		start := i
		for i < len(parts) && len(parts[i]) >= 2 && len(parts[i]) <= 8 && isAlnum(parts[i]) {
			i++
		}
		if i == start {
			return t, ErrInvalidTag
		}
		sub := parts[start:i]
		switch single {
		case 'u':
			if err := t.parseU(sub); err != nil {
				return t, err
			}
		case 't':
			ext, ok := transformedExtension(sub)
			if !ok {
				return t, ErrInvalidTag
			}
			t.Exts = append(t.Exts, ext)
		default:
			t.Exts = append(t.Exts, string(single)+"-"+strings.Join(sub, "-"))
		}
	}
	sort.Strings(t.Exts)
	return t, nil
}

func (t *Tag) parseU(sub []string) error {
	i := 0
	for i < len(sub) && len(sub[i]) >= 3 {
		t.UAttrs = append(t.UAttrs, sub[i])
		i++
	}
	for i < len(sub) {
		k := sub[i]
		if len(k) != 2 || !(k[0] >= 'a' && k[0] <= 'z' || k[0] >= '0' && k[0] <= '9') || !(k[1] >= 'a' && k[1] <= 'z') {
			return ErrInvalidTag
		}
		i++
		start := i
		for i < len(sub) && len(sub[i]) >= 3 {
			i++
		}
		v := strings.Join(sub[start:i], "-")
		dup := false
		for _, kv := range t.UKeys {
			if kv[0] == k {
				dup = true
			}
		}
		if !dup { // the first of a repeated key counts
			t.UKeys = append(t.UKeys, [2]string{k, v})
		}
	}
	return nil
}

// transformedExtension canonicalizes the optional source language and the
// ordered fields of a Unicode transformed content extension (UTS #35).
func transformedExtension(sub []string) (string, bool) {
	isKey := func(k string) bool {
		return len(k) == 2 && k[0] >= 'a' && k[0] <= 'z' && k[1] >= '0' && k[1] <= '9'
	}
	i := 0
	for i < len(sub) && !isKey(sub[i]) {
		i++
	}
	var b strings.Builder
	b.WriteByte('t')
	if i > 0 {
		// The outer parser stops at singletons, so tlang cannot contain
		// nested extensions. Reuse the base tag and duplicate variant checks.
		tag, err := ParseTag(strings.Join(sub[:i], "-"))
		if err != nil {
			return "", false
		}
		b.WriteByte('-')
		b.WriteString(strings.ToLower(Canonicalize(tag).BaseName()))
	}
	var fields []string
	for i < len(sub) {
		start := i
		if !isKey(sub[i]) {
			return "", false
		}
		i++
		for i < len(sub) && len(sub[i]) >= 3 {
			i++
		}
		if i == start+1 {
			return "", false
		}
		field := strings.Join(sub[start:i], "-")
		// CLDR bcp47 transform and transform-destination aliases.
		switch field {
		case "m0-names":
			field = "m0-prprname"
		case "m0-beta-metsehaf":
			field = "m0-betamets"
		case "m0-ies-jes":
			field = "m0-iesjes"
		case "m0-tekie-alibekit":
			field = "m0-tekieali"
		case "d0-name":
			field = "d0-charname"
		}
		fields = append(fields, field)
	}
	slices.SortStableFunc(fields, func(a, b string) int { return strings.Compare(a[:2], b[:2]) })
	for _, field := range fields {
		b.WriteByte('-')
		b.WriteString(field)
	}
	return b.String(), true
}

// BaseName is the language, script, region and variants.
func (t Tag) BaseName() string {
	var b strings.Builder
	b.WriteString(t.Lang)
	if t.Script != "" {
		b.WriteString("-" + t.Script)
	}
	if t.Region != "" {
		b.WriteString("-" + t.Region)
	}
	for _, v := range t.Variants {
		b.WriteString("-" + v)
	}
	return b.String()
}

// String formats the tag.
func (t Tag) String() string {
	var b strings.Builder
	b.WriteString(t.BaseName())
	u := t.uExt()
	exts := t.Exts
	if u != "" {
		exts = append(slices.Clone(exts), u)
		sort.Strings(exts)
	}
	for _, e := range exts {
		b.WriteString("-" + e)
	}
	if t.Private != "" {
		b.WriteString("-" + t.Private)
	}
	return b.String()
}

func (t Tag) uExt() string {
	if len(t.UAttrs) == 0 && len(t.UKeys) == 0 {
		return ""
	}
	parts := []string{"u"}
	parts = append(parts, t.UAttrs...)
	for _, kv := range t.UKeys {
		parts = append(parts, kv[0])
		if kv[1] != "" {
			parts = append(parts, kv[1])
		}
	}
	return strings.Join(parts, "-")
}

// Keyword returns the value of a -u- keyword ("" for true) and whether
// the tag has it.
func (t Tag) Keyword(k string) (string, bool) {
	for _, kv := range t.UKeys {
		if kv[0] == k {
			return kv[1], true
		}
	}
	return "", false
}

// SetKeyword sets (or with del removes) a -u- keyword.
func (t *Tag) SetKeyword(k, v string, del bool) {
	keys := t.UKeys[:0:0]
	for _, kv := range t.UKeys {
		if kv[0] != k {
			keys = append(keys, kv)
		}
	}
	if !del {
		keys = append(keys, [2]string{k, v})
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i][0] < keys[j][0] })
	t.UKeys = keys
}

// keywordAliases are the deprecated values of -u- keywords (CLDR's
// bcp47 data) that canonicalization replaces.
var keywordAliases = map[string]string{
	"ca-ethiopic-amete-alem": "ethioaa", "ca-islamicc": "islamic-civil", "ks-primary": "level1", "ks-tertiary": "level3",
	"ms-imperial": "uksystem", "co-dictionary": "dict", "co-gb2312han": "gb2312", "co-phonebook": "phonebk",
	"co-traditional": "trad", "kb-yes": "", "kc-yes": "", "kh-yes": "", "kk-yes": "", "kn-yes": "",
	"kb-no": "false", "kc-no": "false", "kh-no": "false", "kk-no": "false", "kn-no": "false",
	"tz-aqams": "nzakl", "tz-cnckg": "cnsha", "tz-cnhrb": "cnsha", "tz-cnkhg": "cnurc", "tz-cuba": "cuhav",
	"tz-egypt": "egcai", "tz-eire": "iedub", "tz-est": "papty", "tz-gmt0": "gmt", "tz-hongkong": "hkhkg",
	"tz-hst": "ushnl", "tz-iceland": "isrey", "tz-iran": "irthr", "tz-israel": "jeruslm", "tz-jamaica": "jmkin",
	"tz-japan": "jptyo", "tz-libya": "lytip", "tz-mst": "usphx", "tz-navajo": "usden", "tz-poland": "plwaw",
	"tz-portugal": "ptlis", "tz-prc": "cnsha", "tz-roc": "twtpe", "tz-rok": "krsel", "tz-turkey": "trist",
	"tz-uct": "utc", "tz-usnavajo": "usden", "tz-zulu": "utc", "rg-cn11": "cnbj", "sd-cn11": "cnbj",
	"rg-cz10a": "cz110", "sd-cz10a": "cz110", "rg-fra": "frges", "sd-fra": "frges", "rg-frg": "frges",
	"sd-frg": "frges", "rg-lud": "lucl", "sd-lud": "lucl", "rg-no23": "no50", "sd-no23": "no50",
}

// Canonicalize applies CLDR's aliases and the canonical syntax to a
// structurally valid tag (UTS #35 canonicalization, as ECMA-402's
// CanonicalizeUnicodeLocaleId does).
func Canonicalize(t Tag) Tag {
	al := supp("alias")
	// A wildcard "und" alias replaces just its matching variants.
	applyLang := func(key string) bool {
		r, ok := al["lang:"+key]
		if !ok {
			return false
		}
		rt, err := ParseTag(r)
		if err != nil {
			return false
		}
		if rt.Lang != "und" {
			t.Lang = rt.Lang
		}
		if t.Script == "" {
			t.Script = rt.Script
		}
		if t.Region == "" {
			t.Region = rt.Region
		}
		return true
	}
	if len(t.Variants) > 0 {
		t.Variants = slices.Clone(t.Variants)
		// Match the compound alias before the single heploc variant.
		if slices.Contains(t.Variants, "hepburn") && slices.Contains(t.Variants, "heploc") {
			t.Variants = slices.DeleteFunc(t.Variants, func(v string) bool {
				return v == "hepburn" || v == "heploc"
			})
			t.Variants = append(t.Variants, "alalc97")
		}
		for i := 0; i < len(t.Variants); {
			v := t.Variants[i]
			if applyLang(t.Lang+"-"+v) || applyLang("und-"+v) {
				t.Variants = slices.Delete(t.Variants, i, i+1)
			} else {
				i++
			}
		}
	}
	if t.Region != "" {
		if r, ok := al["lang:"+t.Lang+"-"+t.Region]; ok {
			if rt, err := ParseTag(r); err == nil {
				t.Lang, t.Region = rt.Lang, rt.Region
				if t.Script == "" {
					t.Script = rt.Script
				}
			}
		}
	}
	applyLang(t.Lang)
	if t.Script != "" {
		if r, ok := al["script:"+t.Script]; ok {
			t.Script = title(r)
		}
	}
	if t.Region != "" {
		if r, ok := al["region:"+t.Region]; ok {
			regs := strings.Fields(r)
			t.Region = regs[0]
			if len(regs) > 1 {
				// the region most likely for the language
				if m, ok := maximizeTag(Tag{Lang: t.Lang, Script: t.Script}); ok && slices.Contains(regs, m.Region) {
					t.Region = m.Region
				}
			}
		}
	}
	for i, v := range t.Variants {
		if r, ok := al["variant:"+v]; ok && isAlnum(r) {
			t.Variants[i] = strings.ToLower(r)
		}
	}
	slices.Sort(t.Variants)
	t.Variants = slices.Compact(t.Variants)
	keys := slices.Clone(t.UKeys)
	slices.SortFunc(keys, func(a, b [2]string) int { return strings.Compare(a[0], b[0]) })
	for i, kv := range keys {
		if kv[1] == "true" {
			kv[1] = ""
		}
		if r, ok := keywordAliases[kv[0]+"-"+kv[1]]; ok {
			kv[1] = r
		}
		keys[i] = kv
	}
	t.UKeys = keys
	if len(t.UAttrs) > 1 {
		t.UAttrs = slices.Clone(t.UAttrs)
	}
	slices.Sort(t.UAttrs)
	t.UAttrs = slices.Compact(t.UAttrs)
	return t
}

// CanonicalizeTag parses and canonicalizes s.
func CanonicalizeTag(s string) (string, error) {
	t, err := ParseTag(s)
	if err != nil {
		return "", err
	}
	return Canonicalize(t).String(), nil
}

// maximizeTag adds likely subtags (UTS #35); false if nothing is known.
func maximizeTag(t Tag) (Tag, bool) {
	ls := supp("likely")
	lang := t.Lang
	var m string
	var ok bool
	try := func(k string) bool {
		m, ok = ls[k]
		return ok
	}
	switch {
	case t.Script != "" && t.Region != "" && try(lang+"-"+t.Script+"-"+t.Region):
	case t.Region != "" && try(lang+"-"+t.Region):
	case t.Script != "" && try(lang+"-"+t.Script):
	case try(lang):
	case lang != "und" && t.Script != "" && try("und-"+t.Script):
	default:
		return t, false
	}
	mt, err := ParseTag(m)
	if err != nil {
		return t, false
	}
	if t.Lang == "und" || t.Lang == "" {
		t.Lang = mt.Lang
	}
	if t.Script == "" {
		t.Script = mt.Script
	}
	if t.Region == "" {
		t.Region = mt.Region
	}
	return t, true
}

// Maximize implements Intl.Locale.prototype.maximize.
func Maximize(t Tag) Tag {
	m, _ := maximizeTag(t)
	return m
}

// Minimize implements Intl.Locale.prototype.minimize (favoring the
// region).
func Minimize(t Tag) Tag {
	max, ok := maximizeTag(t)
	if !ok {
		return t
	}
	for _, trial := range []Tag{{Lang: max.Lang}, {Lang: max.Lang, Region: max.Region}, {Lang: max.Lang, Script: max.Script}} {
		if m, ok := maximizeTag(trial); ok && m.Lang == max.Lang && m.Script == max.Script && m.Region == max.Region {
			t.Lang, t.Script, t.Region = trial.Lang, trial.Script, trial.Region
			return t
		}
	}
	t.Lang, t.Script, t.Region = max.Lang, max.Script, max.Region
	return t
}

// Service names the Intl constructors, whose available locales differ.
type Service string

const (
	SvcNumber       Service = "NumberFormat"
	SvcDate         Service = "DateTimeFormat"
	SvcCollator     Service = "Collator"
	SvcPlural       Service = "PluralRules"
	SvcRelativeTime Service = "RelativeTimeFormat"
	SvcList         Service = "ListFormat"
	SvcDisplayNames Service = "DisplayNames"
	SvcSegmenter    Service = "Segmenter"
)

var (
	availMu sync.Mutex
	avail   = map[Service]map[string]bool{}
)

// available returns the locales Chrome's ICU has for a service.
func available(svc Service) map[string]bool {
	availMu.Lock()
	defer availMu.Unlock()
	if m, ok := avail[svc]; ok {
		return m
	}
	m := map[string]bool{}
	for _, l := range strings.Fields(supp("chrome")["svc/"+string(svc)]) {
		m[l] = true
	}
	avail[svc] = m
	return m
}

// lookup implements BestAvailableLocale: the longest prefix of the
// locale (without extensions) that the service has.
func lookup(svc Service, base string) string {
	av := available(svc)
	for base != "" {
		if av[base] {
			return base
		}
		i := strings.LastIndexByte(base, '-')
		if i < 0 {
			return ""
		}
		base = base[:i]
		if j := strings.LastIndexByte(base, '-'); j >= 0 && len(base)-j == 2 {
			base = base[:j]
		}
	}
	return ""
}

// SupportedLocales implements SupportedLocales: the requested
// (canonical) locales that the service has data for.
func SupportedLocales(svc Service, requested []string) []string {
	out := []string{}
	for _, l := range requested {
		t, err := ParseTag(l)
		if err != nil {
			continue
		}
		if lookup(svc, t.BaseName()) != "" {
			out = append(out, l)
		}
	}
	return out
}

// Resolved is the result of ResolveLocale.
type Resolved struct {
	Tag      Tag     // the locale, with the -u- keywords used
	Data     *Locale // the locale whose data serves it
	Keywords map[string]string
}

// ResolveLocale implements ResolveLocale (lookup matching, as V8 does
// for both matchers): the first requested locale the service has, else
// def, with the -u- keywords of relevant that the requested locale
// carries and supports says are valid. Options override keywords: an
// option value that differs drops the keyword from the locale.
func ResolveLocale(svc Service, requested []string, def string, relevant []string, supports func(key, value string, data *Locale) bool, options map[string]string) Resolved {
	var found string
	var ext Tag
	for _, l := range requested {
		t, err := ParseTag(l)
		if err != nil {
			continue
		}
		if a := lookup(svc, t.BaseName()); a != "" {
			found, ext = a, t
			break
		}
	}
	if found == "" {
		dt, _ := ParseTag(def)
		found = lookup(svc, dt.BaseName())
		if found == "" {
			found = lookup(svc, "en-US")
		}
		ext = Tag{}
	}
	res := Resolved{Data: dataLocale(found), Keywords: map[string]string{}}
	tag, _ := ParseTag(found)
	for _, key := range relevant {
		v, has := ext.Keyword(key)
		useExt := false
		if has {
			if v == "" {
				v = "true"
			}
			if supports(key, v, res.Data) {
				useExt = true
			} else if (key == "kn" || key == "kf") && v == "true" {
				useExt = supports(key, "true", res.Data)
			}
		}
		val := ""
		if useExt {
			val = v
		}
		if ov, ok := options[key]; ok && ov != "" {
			if ov == "-" {
				// null: the option drops the keyword
				useExt, val = false, ""
			} else if supports(key, ov, res.Data) || ov == "true" || ov == "false" {
				if ov != val {
					useExt = false
				}
				val = ov
			}
		}
		if val != "" {
			res.Keywords[key] = val
		}
		if useExt {
			kv := v
			if kv == "true" {
				kv = ""
			}
			tag.SetKeyword(key, kv, false)
		}
	}
	res.Tag = tag
	return res
}

// LocaleData returns the data locale for a tag outside of an Intl
// service's negotiation (Intl.Locale's info getters).
func LocaleData(t Tag) *Locale {
	return dataLocale(t.BaseName())
}

// Keep the identifiers exposed by supportedValuesOf in sync with
// locale negotiation. The phonebook collation is specific to German.
var collations = []struct{ id, lang string }{
	{"emoji", ""}, {"eor", ""}, {"phonebk", "de"},
}

func (l *Locale) SupportsCollation(id string) bool {
	for _, co := range collations {
		if co.id == id {
			return co.lang == "" || l.lang == co.lang
		}
	}
	return false
}

// Include historical currencies with names in the bundled CLDR data.
// XXX represents an unknown currency and has no DisplayNames result.
var namedCurrencies = sync.OnceValue(func() []string {
	var codes []string
	for _, key := range dataLocale("en").keysWithPrefix(catCur, "") {
		if code, ok := strings.CutSuffix(key, "/displayName"); ok && len(code) == 3 && isAlpha(code) && code != "XXX" {
			codes = append(codes, code)
		}
	}
	slices.Sort(codes)
	return codes
})

// SupportedValues returns the supported identifiers for Intl.supportedValuesOf(key).
func SupportedValues(key string) []string {
	switch key {
	case "collation":
		ids := make([]string, len(collations))
		for i, co := range collations {
			ids[i] = co.id
		}
		return ids
	case "currency":
		return namedCurrencies()
	case "timeZone":
		return supportedZones()
	}
	values := strings.Fields(supp("chrome")["values/"+key])
	if key == "calendar" {
		// Only include canonical calendars the formatter implements.
		values = slices.DeleteFunc(values, func(id string) bool { return !SupportedCalendar(id) })
	}
	return values
}
