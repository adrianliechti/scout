//go:build ignore

// Command cldrgen generates js/internal/intl/cldr.bin, the locale data of
// the engine's Intl, from the JSON distribution of CLDR (cldr-json):
//
//	go run js/internal/intl/cldrgen/main.go -cldr DIR -chrome js/internal/intl/cldrgen/chrome.json \
//		-out js/internal/intl/cldr.bin
//
// DIR holds the cldr-json packages of CLDR 48.1, the version of the ICU
// 78 that Chrome 158 ships (npm pack cldr-core@48.1.0 and likewise
// cldr-numbers-full, cldr-dates-full, cldr-localenames-full,
// cldr-misc-full, cldr-units-full, cldr-bcp47 and cldr-cal-<name>-full
// for each of the calendars listed below, each unpacked into
// a directory of its name). chrome.json records what Chrome's ICU ships
// besides (probe.js writes it): the locales each Intl service has, the
// locales they fall back to, and the lists of Intl.supportedValuesOf.
// Data covers the locales Chrome has, and the generated file is covered
// by the Unicode license (LICENSE-UNICODE next to it).
//
// The output is a list of sections, each compressed with DEFLATE:
//
//	"ICLDR1" uvarint(n) n × (string name, uvarint size, uvarint packed size) packed sections...
//
// A string is a uvarint length and bytes. Section "k/CAT" lists the
// keys of a category (CLDR paths below it, "months/format/wide/1"),
// "locales" the data locales (name, parent index + 1), and "d/LANG/CAT"
// the values of the locales of a language in a category, as each
// differs from its parent's: uvarint(locales) × (uvarint locale,
// uvarint(n) × (uvarint key, string value)). Every other section is a
// string map: uvarint(n) × (string key, string value).
package main

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

var cldrDir string

// noValue marks a key a locale does not inherit from its parent.
const noValue = "\u2205\u2205\u2205"

// category is a group of data that the runtime loads together.
type category struct {
	name  string
	files []catFile
}

type catFile struct {
	pkg, file string
	path      []string // below main/LOCALE
	prefix    string   // prepended to the keys
	keep      func(loc, key string) bool
}

// sanctioned are the units of ECMA-402 (IsSanctionedSingleUnitIdentifier).
var sanctioned = strings.Fields(`acre bit byte celsius centimeter day degree fahrenheit fluid-ounce foot gallon gigabit
	gigabyte gram hectare hour inch kilobit kilobyte kilogram kilometer liter megabit megabyte meter microsecond mile
	mile-scandinavian milliliter millimeter millisecond minute month nanosecond ounce percent petabyte pound second stone
	terabit terabyte week yard year`)

var unitKey = regexp.MustCompile(`^(long|short|narrow)/([a-z]+)-(.+?)/`)

func keepUnit(_, key string) bool {
	if strings.HasPrefix(key, "long/per/") || strings.HasPrefix(key, "short/per/") || strings.HasPrefix(key, "narrow/per/") {
		return true
	}
	m := unitKey.FindStringSubmatch(key)
	if m == nil {
		return false
	}
	u := m[3]
	if slices.Contains(sanctioned, u) {
		return true
	}
	// compound units CLDR names directly (kilometer-per-hour)
	if a, b, ok := strings.Cut(u, "-per-"); ok && slices.Contains(sanctioned, a) && slices.Contains(sanctioned, b) {
		return true
	}
	return false
}

var numSysKey = regexp.MustCompile(`^[a-zA-Z]+-numberSystem-([a-z]+)/`)

// nativeNS is filled with each locale's default and native numbering
// systems before the numbers category is read.
var nativeNS = map[string][]string{}

func keepNumbers(loc, key string) bool {
	if strings.HasPrefix(key, "minimalPairs") || strings.HasPrefix(key, "rationalFormats") {
		return false
	}
	m := numSysKey.FindStringSubmatch(key)
	if m == nil {
		return true
	}
	if m[1] == "latn" || loc == "und" {
		return true
	}
	return slices.Contains(nativeNS[loc], m[1])
}

// keepTZ leaves out the exemplar cities, which Chrome's ICU does not
// have (it names a city after the zone's identifier).
func keepTZ(_, key string) bool {
	return !strings.HasSuffix(key, "/_type") && !strings.HasSuffix(key, "/exemplarCity")
}

func keepFields(_, key string) bool {
	return true
}

var categories = []category{
	{"num", []catFile{{"cldr-numbers-full", "numbers", []string{"numbers"}, "", keepNumbers}}},
	{"cur", []catFile{{"cldr-numbers-full", "currencies", []string{"numbers", "currencies"}, "", nil}}},
	{"unit", []catFile{{"cldr-units-full", "units", []string{"units"}, "", keepUnit}}},
	{"date", []catFile{{"cldr-dates-full", "ca-gregorian", []string{"dates", "calendars", "gregorian"}, "", nil},
		{"cldr-cal-buddhist-full", "ca-buddhist", []string{"dates", "calendars", "buddhist"}, "buddhist/", keepEras},
		{"cldr-cal-japanese-full", "ca-japanese", []string{"dates", "calendars", "japanese"}, "japanese/", keepEras},
		{"cldr-cal-persian-full", "ca-persian", []string{"dates", "calendars", "persian"}, "persian/", nil}}},
	{"field", []catFile{{"cldr-dates-full", "dateFields", []string{"dates", "fields"}, "", keepFields}}},
	{"tz", []catFile{{"cldr-dates-full", "timeZoneNames", []string{"dates", "timeZoneNames"}, "", keepTZ}}},
	{"lang", []catFile{{"cldr-localenames-full", "languages", []string{"localeDisplayNames", "languages"}, "", nil}}},
	{"names", []catFile{
		{"cldr-localenames-full", "territories", []string{"localeDisplayNames", "territories"}, "t/", nil},
		{"cldr-localenames-full", "scripts", []string{"localeDisplayNames", "scripts"}, "s/", nil},
		{"cldr-localenames-full", "localeDisplayNames", []string{"localeDisplayNames"}, "", keepLDN}}},
	{"list", []catFile{{"cldr-misc-full", "listPatterns", []string{"listPatterns"}, "", nil}}},
	{"cal", calendarFiles()},
}

// Keep the extra calendars in a separate section. Formatting ordinary
// dates need not decompress their month and era names or patterns.
func calendarFiles() []catFile {
	var files []catFile
	for _, name := range []string{"chinese", "coptic", "dangi", "ethiopic", "hebrew", "indian", "islamic", "roc"} {
		files = append(files, catFile{"cldr-cal-" + name + "-full", "ca-" + name, []string{"dates", "calendars", name}, name + "/", keepCalendar})
	}
	return files
}

func keepCalendar(loc, key string) bool {
	return keepEras(loc, key) || strings.HasPrefix(key, "months/") ||
		strings.HasPrefix(key, "monthPatterns/") || strings.HasPrefix(key, "cyclicNameSets/years/")
}

// keepEras keeps what the Buddhist and Japanese calendars add to the
// Gregorian one: their eras and the patterns that show them.
func keepEras(_, key string) bool {
	return strings.HasPrefix(key, "eras/") || strings.HasPrefix(key, "dateFormats/") || strings.HasPrefix(key, "timeFormats/") ||
		strings.HasPrefix(key, "dateTimeFormats") || strings.HasPrefix(key, "dateSkeletons/")
}

// keepLDN keeps the patterns of locale names, the names of keys and of
// calendars (DisplayNames' calendar type).
func keepLDN(_, key string) bool {
	return strings.HasPrefix(key, "localeDisplayPattern/") || strings.HasPrefix(key, "codePatterns/") ||
		strings.HasPrefix(key, "keys/") || strings.HasPrefix(key, "types/calendar/")
}

// rootOnly are languages Chrome's ICU lists without their data: it
// formats them (and their regional locales, like ckb-IR, whose language
// it lacks) with the root locale's numbers and dates, and en-US's names
// of currencies, units and zones (found comparing Chrome's output).
var rootOnly = map[string]bool{"az": true, "bs": true, "kk": true, "uz": true, "pa": true, "kok": true, "sd": true, "oc": true,
	"ckb": true, "ee": true, "ha": true, "ne": true, "om": true, "ps": true, "so": true, "sq": true, "st": true, "ti": true}

// overrides are the fixes of CLDR 48.2 to the Gregorian calendar that
// Chrome's ICU has (it has 48.1's otherwise).
var overrides = map[string]map[string]string{
	"en/date": {"dateTimeFormats/availableFormats/Hv": "HH v"},
	"ko/date": {
		"dayPeriods/format/abbreviated/am": "오전", "dayPeriods/format/abbreviated/pm": "오후",
		"dayPeriods/format/narrow/am": "오전", "dayPeriods/format/narrow/pm": "오후",
		"dayPeriods/stand-alone/abbreviated/am": "오전", "dayPeriods/stand-alone/abbreviated/pm": "오후",
		"dayPeriods/stand-alone/narrow/am": "오전", "dayPeriods/stand-alone/narrow/pm": "오후",
	},
}

type chromeInfo struct {
	Version   string                       `json:"version"`
	Supported map[string][]string          `json:"supported"`
	Resolved  map[string]map[string]string `json:"resolved"`
	Values    map[string][]string          `json:"values"`
}

var chrome chromeInfo

func main() {
	out := flag.String("out", "cldr.bin", "output file")
	flag.StringVar(&cldrDir, "cldr", "", "directory of the cldr-json packages")
	chromeFile := flag.String("chrome", "chrome.json", "what Chrome ships (probe.js)")
	flag.Parse()
	if cldrDir == "" {
		log.Fatal("usage: cldrgen -cldr DIR [-chrome chrome.json] [-out cldr.bin]")
	}
	b, err := os.ReadFile(*chromeFile)
	if err != nil {
		log.Fatal(err)
	}
	if err := json.Unmarshal(b, &chrome); err != nil {
		log.Fatal(err)
	}

	parents := map[string]string{}
	for k, v := range jsonPath(readJSON("cldr-core", "supplemental/parentLocales.json"), "supplemental", "parentLocales", "parentLocale").(map[string]any) {
		parents[k] = v.(string)
	}
	parentOf := func(l string) string {
		if p, ok := parents[l]; ok {
			return p
		}
		if i := strings.LastIndexByte(l, '-'); i > 0 {
			return l[:i]
		}
		if l == "und" || l == "root" {
			return ""
		}
		return "und"
	}

	// The data locales: those Chrome formats with data of their own
	// (resolving to themselves), with their parents.
	avail := map[string]bool{}
	for _, svc := range []string{"NumberFormat", "DateTimeFormat", "DisplayNames", "ListFormat", "RelativeTimeFormat"} {
		for _, l := range chrome.Supported[svc] {
			if _, ok := chrome.Resolved[svc][l]; !ok {
				avail[l] = true
			}
		}
	}
	dataLocs := map[string]bool{"und": true}
	var addLoc func(l string)
	addLoc = func(l string) {
		if l == "" || dataLocs[l] {
			return
		}
		if lang, _, _ := strings.Cut(l, "-"); rootOnly[lang] {
			// no data of its own: the language alone, empty
			dataLocs[lang] = true
			return
		}
		if _, err := os.Stat(filepath.Join(cldrDir, "cldr-numbers-full", "main", l)); err != nil {
			if _, err := os.Stat(filepath.Join(cldrDir, "cldr-dates-full", "main", l)); err != nil {
				return // a default content locale or an ICU alias: no data of its own
			}
		}
		dataLocs[l] = true
		addLoc(parentOf(l))
	}
	for l := range avail {
		addLoc(l)
	}
	locs := sortedKeys(dataLocs)
	index := map[string]int{}
	for i, l := range locs {
		index[l] = i
	}

	// numbering systems each locale uses besides latn
	for _, l := range locs {
		m := readMain("cldr-numbers-full", l, "numbers")
		if m == nil {
			continue
		}
		n := jsonPath(m, "numbers").(map[string]any)
		for _, k := range []string{"defaultNumberingSystem", "defaultNumberingSystem-alt-latn"} {
			if s, ok := n[k].(string); ok {
				nativeNS[l] = append(nativeNS[l], s)
			}
		}
		if o, ok := n["otherNumberingSystems"].(map[string]any); ok {
			if s, ok := o["native"].(string); ok {
				nativeNS[l] = append(nativeNS[l], s)
			}
		}
	}
	// a child keeps its parent's numbering systems (ar-EG has arab
	// through ar)
	for _, l := range locs {
		for p := parentOf(l); p != "" && p != "und"; p = parentOf(p) {
			nativeNS[l] = append(nativeNS[l], nativeNS[p]...)
		}
	}

	w := &writer{}
	// data sections, by language
	byLang := map[string][]string{}
	for _, l := range locs {
		lang, _, _ := strings.Cut(l, "-")
		byLang[lang] = append(byLang[lang], l)
	}
	resolved := map[string]map[string]string{} // locale/cat -> resolved values
	var load func(l, cat string) map[string]string
	load = func(l, cat string) map[string]string {
		k := l + "/" + cat
		if m, ok := resolved[k]; ok {
			return m
		}
		m := map[string]string{}
		for _, c := range categories {
			if c.name != cat {
				continue
			}
			for _, f := range c.files {
				d := readMain(f.pkg, l, f.file)
				if d == nil {
					continue
				}
				v := jsonPath(d, f.path...)
				if v == nil {
					continue
				}
				flatten(v, "", func(key, val string) {
					if f.keep == nil || f.keep(l, key) {
						m[f.prefix+key] = val
					}
				})
			}
		}
		if len(m) == 0 && l != "und" {
			// no file: the locale has its parent's data
			m = load(parentOf(l), cat)
		}
		ov := overrides[l+"/"+cat]
		if strings.HasPrefix(l, "en-") && cat == "date" && m["dateTimeFormats/availableFormats/Hv"] == "HH'h' v" {
			ov = overrides["en/date"]
		}
		if ov != nil {
			c := make(map[string]string, len(m))
			for k, v := range m {
				c[k] = v
			}
			for k, v := range ov {
				c[k] = v
			}
			m = c
		}
		if l == "und" && cat == "num" {
			// ICU's root has the symbols of the Arabic numbering systems,
			// as ar and fa have them
			for ns, from := range map[string]string{"arab": "ar", "arabext": "fa"} {
				prefix := "symbols-numberSystem-" + ns + "/"
				for k, v := range load(from, cat) {
					if strings.HasPrefix(k, prefix) {
						if _, ok := m[k]; !ok {
							m[k] = v
						}
					}
				}
			}
		}

		resolved[k] = m
		return m
	}
	for _, c := range categories {
		w.keys, w.keyList = map[string]int{}, nil
		for _, lang := range sortedKeys(byLang) {
			var sec bytes.Buffer
			n := 0
			var body bytes.Buffer
			for _, l := range byLang[lang] {
				if rootOnly[l] {
					continue
				}
				m := load(l, c.name)
				var pm map[string]string
				if p := parentOf(l); p != "" {
					pm = load(p, c.name)
				}
				var keys []string
				for k, v := range m {
					if pv, ok := pm[k]; !ok || pv != v {
						keys = append(keys, k)
					}
				}
				// what the parent has and the locale not (CLDR's no-inheritance
				// marker, which cldr-json leaves out): a deletion
				if len(m) > 0 {
					for k := range pm {
						if _, ok := m[k]; !ok {
							keys = append(keys, k)
						}
					}
				}
				if len(keys) == 0 {
					continue
				}
				sort.Strings(keys)
				n++
				putUvarint(&body, index[l])
				putUvarint(&body, len(keys))
				for _, k := range keys {
					putUvarint(&body, w.key(k))
					v, ok := m[k]
					if !ok {
						v = noValue
					}
					putString(&body, v)
				}
			}
			if n == 0 {
				continue
			}
			putUvarint(&sec, n)
			sec.Write(body.Bytes())
			w.add("d/"+lang+"/"+c.name, sec.Bytes())
		}
		var kb bytes.Buffer
		putUvarint(&kb, len(w.keyList))
		for _, k := range w.keyList {
			putString(&kb, k)
		}
		w.add("k/"+c.name, kb.Bytes())
	}

	// the locale table
	var lt bytes.Buffer
	putUvarint(&lt, len(locs))
	for _, l := range locs {
		putString(&lt, l)
		p := parentOf(l)
		if p == "root" {
			p = "und"
		}
		if i, ok := index[p]; ok {
			putUvarint(&lt, i+1)
		} else {
			putUvarint(&lt, 0)
		}
	}
	w.add("locales", lt.Bytes())

	// Locales Chrome has without data of their own: ICU's aliases
	// (zh-TW is zh-Hant-TW, sr-ME sr-Latn-ME) and CLDR's default content
	// (de-DE is de). "dataloc" maps those not found by truncation.
	{
		likely := map[string]string{}
		for k, v := range jsonPath(readJSON("cldr-core", "supplemental/likelySubtags.json"), "supplemental", "likelySubtags").(map[string]any) {
			likely[k] = v.(string)
		}
		truncate := func(l string) string {
			for ; l != ""; l = parentOf(l) {
				if dataLocs[l] {
					return l
				}
			}
			return "und"
		}
		m := map[string]string{}
		for _, list := range chrome.Supported {
			for _, l := range list {
				if dataLocs[l] {
					continue
				}
				p := strings.Split(l, "-")
				if len(p) != 2 || len(p[1]) == 4 {
					continue
				}
				// the likely script: of lang-REGION, else of the language
				max := likely[l]
				if max == "" {
					max = likely[p[0]]
				}
				if max == "" {
					continue
				}
				ms := strings.Split(max, "-")
				if len(ms) < 2 {
					continue
				}
				// the data of lang-Script-REGION (zh-TW is zh-Hant-TW,
				// sr-BA sr-Cyrl-BA)
				d := truncate(p[0] + "-" + ms[1] + "-" + p[1])
				if d != truncate(l) {
					m[l] = d
				}
			}
		}
		w.addMap("dataloc", m)
	}
	// ICU opens the trees of currency, unit, zone and region names of a
	// locale it lacks in the default locale (en-US) instead of the root
	{
		m := map[string]string{}
		for l := range rootOnly {
			if dataLocs[l] {
				for _, c := range []string{"cur", "unit", "tz", "names"} {
					m[l+"/"+c] = "en"
				}
			}
		}
		w.addMap("altparent", m)
	}
	supplemental(w)
	w.write(*out)
}

// supplemental writes the string maps.
func supplemental(w *writer) {
	sup := func(file string, path ...string) any {
		return jsonPath(readJSON("cldr-core", "supplemental/"+file), append([]string{"supplemental"}, path...)...)
	}
	// plural rules: "one:RULE;few:RULE" without the samples
	for t, file := range map[string]string{"cardinal": "plurals.json", "ordinal": "ordinals.json"} {
		m := map[string]string{}
		for lang, v := range sup(file, "plurals-type-"+t).(map[string]any) {
			m[lang] = pluralRules(v.(map[string]any))
		}
		w.addMap("plural/"+t, m)
	}
	// plural ranges: "lang" -> "start+end:result;..."
	{
		m := map[string]string{}
		for lang, v := range sup("pluralRanges.json", "plurals").(map[string]any) {
			var parts []string
			for k, r := range v.(map[string]any) {
				a, b, _ := strings.Cut(strings.TrimPrefix(k, "pluralRange-start-"), "-end-")
				parts = append(parts, a+"+"+b+":"+r.(string))
			}
			sort.Strings(parts)
			m[lang] = strings.Join(parts, ";")
		}
		w.addMap("plural/ranges", m)
	}
	// likely subtags
	{
		m := map[string]string{}
		for k, v := range sup("likelySubtags.json", "likelySubtags").(map[string]any) {
			m[k] = v.(string)
		}
		w.addMap("likely", m)
	}
	// aliases: "lang:iw" -> "he", "region:DD" -> "DE"...
	{
		m := map[string]string{}
		al := sup("aliases.json", "metadata", "alias").(map[string]any)
		for kind, prefix := range map[string]string{"languageAlias": "lang:", "territoryAlias": "region:", "scriptAlias": "script:",
			"variantAlias": "variant:", "subdivisionAlias": "subdivision:"} {
			for k, v := range al[kind].(map[string]any) {
				r, _ := v.(map[string]any)["_replacement"].(string)
				m[prefix+strings.ReplaceAll(k, "_", "-")] = r
			}
		}
		w.addMap("alias", m)
	}
	// currency digits: "USD" -> "2 0 2 0" (digits, rounding, cash digits, cash rounding)
	{
		m := map[string]string{}
		for k, v := range sup("currencyData.json", "currencyData", "fractions").(map[string]any) {
			f := v.(map[string]any)
			get := func(n, def string) string {
				if s, ok := f[n].(string); ok {
					return s
				}
				return def
			}
			d, r := get("_digits", "2"), get("_rounding", "0")
			m[k] = d + " " + r + " " + get("_cashDigits", d) + " " + get("_cashRounding", r)
		}
		w.addMap("currency", m)
		// the region's currency (first in tender today), for Locale
		reg := map[string]string{}
		for k, v := range sup("currencyData.json", "currencyData", "region").(map[string]any) {
			for _, e := range v.([]any) {
				for code, info := range e.(map[string]any) {
					in := info.(map[string]any)
					if _, ok := in["_to"]; ok {
						continue
					}
					if t, ok := in["_tender"]; ok && t == "false" {
						continue
					}
					reg[k] = code
				}
			}
		}
		w.addMap("region/currency", reg)
	}
	// metazones: zone -> "MZ" or "MZ|from|to;MZ2|from|to"
	{
		m := map[string]string{}
		var walk func(prefix string, v any)
		walk = func(prefix string, v any) {
			switch x := v.(type) {
			case []any:
				var parts []string
				for _, e := range x {
					u := e.(map[string]any)["usesMetazone"].(map[string]any)
					from, _ := u["_from"].(string)
					to, _ := u["_to"].(string)
					parts = append(parts, u["_mzone"].(string)+"|"+from+"|"+to)
				}
				m[prefix] = strings.Join(parts, ";")
			case map[string]any:
				for k, e := range x {
					p := k
					if prefix != "" {
						p = prefix + "/" + k
					}
					walk(p, e)
				}
			}
		}
		walk("", sup("metaZones.json", "metaZones", "metazoneInfo", "timezone"))
		w.addMap("metazone", m)
		// golden zones: "MZ" -> zone for territory 001, "MZ/TT" -> zone of TT
		g := map[string]string{}
		for _, e := range sup("metaZones.json", "metaZones", "metazones").([]any) {
			z := e.(map[string]any)["mapZone"].(map[string]any)
			t := z["_territory"].(string)
			k := z["_other"].(string)
			if t != "001" {
				k += "/" + t
			}
			g[k] = z["_type"].(string)
		}
		w.addMap("metazone/golden", g)
	}
	// time zones: lower-case IANA name -> ICU's ID; the canonical IDs
	// with the region of each ("zone/region")
	{
		ids := map[string]string{}
		region := map[string]string{}
		tz := jsonPath(readJSON("cldr-bcp47", "bcp47/timezone.json"), "keyword", "u", "tz").(map[string]any)
		for key, v := range tz {
			e, ok := v.(map[string]any)
			if !ok {
				continue
			}
			alias, _ := e["_alias"].(string)
			if alias == "" {
				continue
			}
			names := strings.Fields(alias)
			canon := names[0]
			if pa, ok := e["_preferred"].(string); ok && pa != "" {
				// a deprecated key: its aliases name the preferred zone
				if pe, ok := tz[pa].(map[string]any); ok {
					if pal, _ := pe["_alias"].(string); pal != "" {
						canon = strings.Fields(pal)[0]
					}
				}
			}
			for _, n := range names {
				ids[strings.ToLower(n)] = canon
			}
			if r, ok := e["_region"].(string); ok {
				region[canon] = r
			} else if len(key) >= 3 && !strings.HasPrefix(key, "utc") && key != "unk" && key != "gmt" {
				region[canon] = strings.ToUpper(key[:2])
			}
		}
		// ICU's links of UTC
		for _, n := range []string{"Etc/UTC", "Etc/UCT", "UCT", "Etc/Universal", "Universal", "Etc/Zulu", "Zulu", "UTC",
			"Etc/GMT", "GMT", "Etc/GMT0", "Etc/GMT+0", "Etc/GMT-0", "Etc/Greenwich", "Greenwich", "GMT0", "GMT+0", "GMT-0"} {
			ids[strings.ToLower(n)] = "UTC"
		}
		w.addMap("zone/id", ids)
		w.addMap("zone/region", region)
		prim := map[string]string{}
		for k, v := range sup("primaryZones.json", "primaryZones").(map[string]any) {
			prim[k] = v.(string)
		}
		w.addMap("zone/primary", prim)
	}
	// hour cycles: region (or lang_REGION) -> "allowed|preferred"
	{
		m := map[string]string{}
		for k, v := range sup("timeData.json", "timeData").(map[string]any) {
			e := v.(map[string]any)
			m[k] = e["_allowed"].(string) + "|" + e["_preferred"].(string)
		}
		w.addMap("timedata", m)
	}
	// day period rules: lang -> "morning1 06:00 12:00;noon 12:00;..."
	{
		m := map[string]string{}
		for lang, v := range sup("dayPeriods.json", "dayPeriodRuleSet").(map[string]any) {
			var parts []string
			for name, r := range v.(map[string]any) {
				e := r.(map[string]any)
				if at, ok := e["_at"].(string); ok {
					parts = append(parts, name+" "+at)
				} else {
					parts = append(parts, name+" "+e["_from"].(string)+" "+e["_before"].(string))
				}
			}
			sort.Strings(parts)
			m[lang] = strings.Join(parts, ";")
		}
		w.addMap("dayperiods", m)
	}
	// numbering systems: id -> digits
	{
		m := map[string]string{}
		for k, v := range sup("numberingSystems.json", "numberingSystems").(map[string]any) {
			e := v.(map[string]any)
			if e["_type"] == "numeric" {
				m[k] = e["_digits"].(string)
			}
		}
		w.addMap("numsys", m)
	}
	// week data: "first:US" -> "sun", "min:US" -> "1", "wkstart:IL"...
	{
		m := map[string]string{}
		wd := sup("weekData.json", "weekData").(map[string]any)
		for kind, prefix := range map[string]string{"firstDay": "first:", "minDays": "min:", "weekendStart": "wkstart:", "weekendEnd": "wkend:"} {
			for k, v := range wd[kind].(map[string]any) {
				if !strings.Contains(k, "-") {
					m[prefix+k] = v.(string)
				}
			}
		}
		w.addMap("weekdata", m)
	}
	// calendar preferences: region -> "gregorian islamic-umalqura..."
	{
		m := map[string]string{}
		for k, v := range sup("calendarPreferenceData.json", "calendarPreferenceData").(map[string]any) {
			var cals []string
			for _, c := range v.([]any) {
				cals = append(cals, c.(string))
			}
			m[k] = strings.Join(cals, " ")
		}
		w.addMap("calendars", m)
	}
	// Chrome: locales each service has ("svc/NumberFormat"), what others
	// resolve to ("resolved/NumberFormat" map, kept implicit: a locale
	// not listed and not available falls back by the BCP 47 lookup), and
	// the supported values
	{
		m := map[string]string{}
		for svc, list := range chrome.Supported {
			var own []string
			for _, l := range list {
				if _, ok := chrome.Resolved[svc][l]; !ok {
					own = append(own, l)
				}
			}
			sort.Strings(own)
			m["svc/"+svc] = strings.Join(own, " ")
		}
		for k, v := range chrome.Values {
			m["values/"+k] = strings.Join(v, " ")
		}
		m["version"] = chrome.Version
		w.addMap("chrome", m)
	}
}

func pluralRules(v map[string]any) string {
	var parts []string
	for _, c := range []string{"zero", "one", "two", "few", "many", "other"} {
		r, ok := v["pluralRule-count-"+c].(string)
		if !ok {
			continue
		}
		if i := strings.IndexByte(r, '@'); i >= 0 {
			r = r[:i]
		}
		parts = append(parts, c+":"+strings.TrimSpace(r))
	}
	return strings.Join(parts, ";")
}

// writer collects the sections.
type writer struct {
	keys     map[string]int
	keyList  []string
	sections []section
}

type section struct {
	name string
	data []byte
}

func (w *writer) key(k string) int {
	if i, ok := w.keys[k]; ok {
		return i
	}
	w.keys[k] = len(w.keyList)
	w.keyList = append(w.keyList, k)
	return w.keys[k]
}

func (w *writer) add(name string, data []byte) {
	w.sections = append(w.sections, section{name, data})
}

func (w *writer) addMap(name string, m map[string]string) {
	var b bytes.Buffer
	putUvarint(&b, len(m))
	for _, k := range sortedKeys(m) {
		putString(&b, k)
		putString(&b, m[k])
	}
	w.add(name, b.Bytes())
}

func (w *writer) write(name string) {
	var head, body bytes.Buffer
	head.WriteString("ICLDR1")
	putUvarint(&head, len(w.sections))
	raw, packed := 0, 0
	stats := map[string][2]int{}
	for _, s := range w.sections {
		var c bytes.Buffer
		fw, err := flate.NewWriter(&c, flate.BestCompression)
		if err != nil {
			log.Fatal(err)
		}
		fw.Write(s.data)
		fw.Close()
		putString(&head, s.name)
		putUvarint(&head, len(s.data))
		putUvarint(&head, c.Len())
		body.Write(c.Bytes())
		raw += len(s.data)
		packed += c.Len()
		g := s.name
		if strings.HasPrefix(g, "d/") {
			g = "d/" + g[strings.LastIndexByte(g, '/')+1:]
		}
		st := stats[g]
		stats[g] = [2]int{st[0] + len(s.data), st[1] + c.Len()}
	}
	if os.Getenv("CLDRGEN_STATS") != "" {
		for _, g := range sortedKeys(stats) {
			fmt.Printf("%-20s %8d %8d\n", g, stats[g][0], stats[g][1])
		}
	}
	head.Write(body.Bytes())
	if err := os.WriteFile(name, head.Bytes(), 0o644); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%s: %d sections, %d bytes (%d unpacked)\n", name, len(w.sections), head.Len(), raw)
}

func putUvarint(b *bytes.Buffer, n int) {
	var buf [binary.MaxVarintLen64]byte
	b.Write(buf[:binary.PutUvarint(buf[:], uint64(n))])
}

func putString(b *bytes.Buffer, s string) {
	putUvarint(b, len(s))
	b.WriteString(s)
}

func readJSON(pkg, file string) any {
	b, err := os.ReadFile(filepath.Join(cldrDir, pkg, file))
	if err != nil {
		log.Fatal(err)
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		log.Fatalf("%s/%s: %v", pkg, file, err)
	}
	return v
}

// readMain reads main/LOCALE/FILE.json of a package, nil if it has none.
func readMain(pkg, loc, file string) any {
	b, err := os.ReadFile(filepath.Join(cldrDir, pkg, "main", loc, file+".json"))
	if err != nil {
		return nil
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		log.Fatalf("%s/%s/%s: %v", pkg, loc, file, err)
	}
	return jsonPath(v, "main", loc)
}

func jsonPath(v any, path ...string) any {
	for _, p := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[p]
	}
	return v
}

func flatten(v any, prefix string, f func(k, v string)) {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if prefix != "" {
				k = prefix + "/" + k
			}
			flatten(e, k, f)
		}
	case string:
		f(prefix, x)
	case float64:
		f(prefix, fmt.Sprint(x))
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
