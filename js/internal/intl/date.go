package intl

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/adrianliechti/scout/js/internal/calendar"
)

// DateOptions are the requested options of an Intl.DateTimeFormat after
// ECMA-402's option processing.
type DateOptions struct {
	Calendar        string // Unicode calendar type
	NumberingSystem string
	TimeZone        string // IANA identifier or offset zone
	HourCycle       string // h11 h12 h23 h24, "" for the locale's
	Hour12          int    // 0 unset, 1 false, 2 true

	Weekday, Era, Year, Month, Day, DayPeriod string
	Hour, Minute, Second, TimeZoneName        string
	FracDigits                                int
	DateStyle, TimeStyle                      string
}

// DateFormatter formats dates as an Intl.DateTimeFormat does.
type DateFormatter struct {
	O         DateOptions
	Pattern   string
	HourCycle string // h11 h12 h23 h24 of the pattern, "" without hours
	loc       *Locale
	tag       string
	zone      *time.Location
	digits    []string
	ns        string
	gen       *generator
	calendarData
	cal  calendar.ID
	tz   tzNames
	sym  symbols
	lang string
	iv   *intervalData // interval patterns, set up on first use
}

// Calendar-specific patterns and names fall back to the Gregorian
// category. The Hijri variants differ in arithmetic but share CLDR data.
type calendarData struct {
	calCat    cat
	calPrefix string
}

func calendarOf(c calendar.ID) calendarData {
	switch c {
	case calendar.ISO, calendar.Gregorian:
		return calendarData{catDate, ""}
	case calendar.Buddhist, calendar.Japanese, calendar.Persian:
		return calendarData{catDate, c.String() + "/"}
	case calendar.IslamicCivil, calendar.IslamicTBLA, calendar.UmmAlQura:
		return calendarData{catCalendar, "islamic/"}
	case calendar.EthioAA:
		return calendarData{catCalendar, "ethiopic/"}
	}
	return calendarData{catCalendar, c.String() + "/"}
}

// SupportedCalendar reports whether the formatter implements a calendar.
func SupportedCalendar(cal string) bool {
	c, ok := calendar.Parse(cal)
	return ok && c.String() == cal
}

// DefaultCalendar is the preferred calendar of a locale's region.
func DefaultCalendar(t Tag) string {
	region := t.Region
	if region == "" {
		if m, ok := maximizeTag(t); ok {
			region = m.Region
		}
	}
	prefs := supp("calendars")
	p, ok := prefs[region]
	if !ok {
		p = prefs["001"]
	}
	first, _, _ := strings.Cut(p, " ")
	switch first {
	case "gregorian", "":
		return "gregory"
	case "ethiopic-amete-alem":
		return "ethioaa"
	}
	return first
}

// HourCycleOf returns the hour cycle a pattern uses ("" without hours).
func HourCycleOf(pattern string) string {
	for _, f := range patFields(pattern) {
		switch f[0] {
		case 'h':
			return "h12"
		case 'H':
			return "h23"
		case 'K':
			return "h11"
		case 'k':
			return "h24"
		}
	}
	return ""
}

func hourChar(hc string) byte {
	switch hc {
	case "h11":
		return 'K'
	case "h12":
		return 'h'
	case "h23":
		return 'H'
	case "h24":
		return 'k'
	}
	return 'j'
}

// hourPreferences returns the preferred hour symbol and the allowed
// alternatives, in order of preference for the region (CLDR timeData).
func hourPreferences(t Tag) (byte, string) {
	region := t.Region
	if region == "" {
		if m, ok := maximizeTag(t); ok {
			region = m.Region
		}
	}
	td := supp("timedata")
	v, ok := td[t.Lang+"-"+region]
	if !ok {
		v, ok = td[region]
	}
	if !ok {
		v = td["001"]
	}
	allowed, pref, _ := strings.Cut(v, "|")
	if pref == "" {
		return 'H', allowed
	}
	return pref[0], allowed
}

// DefaultHourCycle is the locale's hour cycle.
func DefaultHourCycle(t Tag) string {
	if hc, ok := t.Keyword("hc"); ok && hc != "" {
		return hc
	}
	pref, _ := hourPreferences(t)
	return cycleOf(pref)
}

func cycleOf(c byte) string {
	switch c {
	case 'h':
		return "h12"
	case 'K':
		return "h11"
	case 'k':
		return "h24"
	}
	return "h23"
}

// NewDateFormatter creates a formatter for a data locale (tag is the
// resolved locale).
func NewDateFormatter(loc *Locale, tag string, o DateOptions) *DateFormatter {
	f := &DateFormatter{O: o, loc: loc, tag: tag}
	t, _ := ParseTag(tag)
	f.lang = t.Lang
	f.ns = o.NumberingSystem
	if f.ns == "" {
		f.ns = DefaultNumberingSystem(loc)
	}
	f.digits = digitsOf(f.ns)
	sk := "symbols-numberSystem-%s/"
	f.sym = symbols{decimal: loc.numKey(f.ns, sk+"decimal")}
	f.zone = LoadZone(o.TimeZone)
	// Look up localized names under the CLDR spelling. Keep the original
	// IANA link for the rules and for Intl's resolvedOptions.
	if o.TimeZone != "UTC" && (o.TimeZoneName != "" || o.TimeStyle == "long" || o.TimeStyle == "full") {
		if key, ok := CanonicalZone(o.TimeZone); ok {
			f.O.TimeZone = key
		}
	}
	f.tz = tzNames{loc, f.num}
	f.cal, _ = calendar.Parse(o.Calendar)
	f.calendarData = calendarOf(f.cal)
	hcTag := t
	hcTag.UKeys = nil
	pref, allowed := hourPreferences(hcTag)
	f.gen = newGenerator(loc, f.calendarData, pref, f.sym.decimal)
	// the hour cycle the options ask for
	hc := o.HourCycle
	if o.Hour12 != 0 {
		hc = cycleOf(pref)
		if o.Hour12 == 2 && pref != 'K' && pref != 'h' {
			hc = "h12"
			if i := strings.IndexAny(allowed, "Kh"); i >= 0 {
				hc = cycleOf(allowed[i])
			}
		} else if o.Hour12 == 1 && pref != 'H' && pref != 'k' {
			hc = "h23"
			if i := strings.IndexAny(allowed, "Hk"); i >= 0 {
				hc = cycleOf(allowed[i])
			}
		}
	}
	if o.DateStyle != "" || o.TimeStyle != "" {
		// V8 gives style patterns the locale's hour cycle too
		if hc == "" {
			hc = DefaultHourCycle(t)
		}
		f.Pattern = f.stylePattern(hc)
	} else {
		f.Pattern = replaceHourCycle(f.gen.BestPattern(f.skeleton(hc)), hc)
	}
	f.HourCycle = HourCycleOf(f.Pattern)
	return f
}

// skeleton builds the ICU skeleton of the component options.
func (f *DateFormatter) skeleton(hc string) string {
	o := f.O
	var b strings.Builder
	pick := func(v string, m map[string]string) {
		if v != "" {
			b.WriteString(m[v])
		}
	}
	pick(o.Weekday, map[string]string{"narrow": "EEEEE", "short": "EEE", "long": "EEEE"})
	pick(o.Era, map[string]string{"narrow": "GGGGG", "short": "GGG", "long": "GGGG"})
	pick(o.Year, map[string]string{"2-digit": "yy", "numeric": "y"})
	pick(o.Month, map[string]string{"2-digit": "MM", "numeric": "M", "narrow": "MMMMM", "short": "MMM", "long": "MMMM"})
	pick(o.Day, map[string]string{"2-digit": "dd", "numeric": "d"})
	if o.Hour != "" {
		c := string(hourChar(hc))
		if o.Hour == "2-digit" {
			c += c
		}
		b.WriteString(c)
	}
	pick(o.DayPeriod, map[string]string{"narrow": "BBBBB", "short": "B", "long": "BBBB"})
	pick(o.Minute, map[string]string{"2-digit": "mm", "numeric": "m"})
	pick(o.Second, map[string]string{"2-digit": "ss", "numeric": "s"})
	if o.FracDigits > 0 {
		b.WriteString(strings.Repeat("S", o.FracDigits))
	}
	pick(o.TimeZoneName, map[string]string{"short": "z", "long": "zzzz", "shortOffset": "O", "longOffset": "OOOO",
		"shortGeneric": "v", "longGeneric": "vvvv"})
	return b.String()
}

// replaceHourCycle forces the hour character of a pattern (V8's
// ReplaceHourCycleInPattern).
func replaceHourCycle(p, hc string) string {
	if hc == "" {
		return p
	}
	rep := hourChar(hc)
	var b strings.Builder
	q := false
	var last byte
	for i := 0; i < len(p); i++ {
		c := p[i]
		switch {
		case c == '\'':
			q = !q
			b.WriteByte(c)
		case !q && (c == 'H' || c == 'h' || c == 'K' || c == 'k'):
			if last == 'd' {
				b.WriteByte(' ')
			}
			b.WriteByte(rep)
		default:
			b.WriteByte(c)
		}
		last = c
	}
	return b.String()
}

func (f *DateFormatter) calKey(key string) string {
	if f.calPrefix != "" {
		if v, ok := f.loc.lookup(f.calCat, f.calPrefix+key); ok {
			return v
		}
	}
	return f.loc.get(catDate, key)
}

// stylePattern is the pattern of dateStyle/timeStyle.
func (f *DateFormatter) stylePattern(hc string) string {
	o := f.O
	var p string
	switch {
	case o.DateStyle != "" && o.TimeStyle != "":
		glue := f.styleGlue(o.DateStyle)
		p = strings.Replace(strings.Replace(glue, "{1}", f.calKey("dateFormats/"+o.DateStyle), 1), "{0}", f.calKey("timeFormats/"+o.TimeStyle), 1)
	case o.DateStyle != "":
		p = f.calKey("dateFormats/" + o.DateStyle)
	default:
		p = f.calKey("timeFormats/" + o.TimeStyle)
	}
	p = stripAltPattern(p)
	if hc == "" || o.TimeStyle == "" || HourCycleOf(p) == hc {
		return p
	}
	// another hour cycle: the pattern for its skeleton (V8's ReplaceSkeleton)
	var b strings.Builder
	for _, c := range SkeletonOf(p) {
		switch c {
		case 'a', 'b', 'B':
		case 'h', 'H', 'K', 'k':
			b.WriteByte(hourChar(hc))
		default:
			b.WriteRune(c)
		}
	}
	return replaceHourCycle(f.gen.BestPattern(b.String()), hc)
}

func (f *DateFormatter) styleGlue(style string) string {
	if f.calPrefix != "" {
		if v, ok := f.loc.lookup(f.calCat, f.calPrefix+"dateTimeFormats-atTime/standard/"+style); ok {
			return v
		}
	}
	return f.gen.dateTimeGlue(style)
}

func stripAltPattern(p string) string { return p }

// spaces replaces the narrow and thin spaces of CLDR's date patterns
// with ASCII spaces, as V8 does for web compatibility.
var spaces = strings.NewReplacer("\u202f", " ", "\u2009", " ")

// Most fields (digits, punctuation and ASCII names) need no conversion.
// The two spaces both start with 0xe2 in UTF-8.
func dateSpaces(s string) string {
	if strings.IndexByte(s, 0xe2) < 0 {
		return s
	}
	return spaces.Replace(s)
}

// fields are the calendar fields of an instant in the formatter's zone.
type fields struct {
	t                                   time.Time
	era, year, month, day, weekday      int // month 1-13, weekday 0 = Sunday
	leapMonth                           bool
	hour, minute, second, ms, offsetSec int
	dst                                 bool
}

// FieldsAt breaks a time value down in the formatter's zone and calendar.
func (f *DateFormatter) fieldsAt(ms float64) fields {
	sec := math.Floor(ms / 1000)
	t := time.Unix(int64(sec), int64(ms-sec*1000)*int64(time.Millisecond)).In(f.zone)
	var fl fields
	fl.t = t
	_, fl.offsetSec = t.Zone()
	fl.dst = t.IsDST()
	y, m, d := t.Date()
	fl.year, fl.month, fl.day = y, int(m), d
	fl.weekday = int(t.Weekday())
	fl.hour, fl.minute, fl.second = t.Clock()
	fl.ms = t.Nanosecond() / int(time.Millisecond)
	fl.era = 1
	if y <= 0 {
		fl.era, fl.year = 0, 1-y
	}
	switch f.cal {
	case calendar.ISO, calendar.Gregorian:
	case calendar.Buddhist:
		fl.era, fl.year = 0, y+543
	case calendar.ROC:
		if y > 1911 {
			fl.era, fl.year = 1, y-1911
		} else {
			fl.era, fl.year = 0, 1912-y
		}
	case calendar.Japanese:
		fl.era, fl.year = japaneseEra(y, int(m), d)
	default:
		date := f.cal.Date(calendar.ISODays(y, int(m), d))
		fl.month, fl.day = date.Month, date.Day
		era, year := f.cal.Era(date)
		fl.era, fl.year = 0, year
		switch f.cal {
		case calendar.Chinese, calendar.Dangi:
			fl.year = date.Year
			code := f.cal.MonthCode(date.Year, date.Month)
			fl.month, fl.leapMonth = max(code, -code), code < 0
		case calendar.Hebrew:
			// CLDR reserves slot 6 for Adar I and uses a distinct
			// spelling for slot 7 (Adar II) in leap years.
			if f.cal.MonthsInYear(date.Year) == 13 {
				fl.leapMonth = date.Month == 7
			} else if date.Month >= 6 {
				fl.month++
			}
		case calendar.Coptic, calendar.Ethiopic, calendar.IslamicCivil, calendar.IslamicTBLA, calendar.UmmAlQura:
			if era == "am" || era == "bh" {
				fl.era = 1
			}
		}
	}
	return fl
}

// japaneseEra uses the same calendar boundaries as Temporal. CLDR
// stores the five modern Japanese eras at indices 232 through 236.
// Dates before 1873 use the Gregorian era and year.
func japaneseEra(y, m, d int) (int, int) {
	era, year := calendar.Japanese.Era(calendar.Date{Year: y, Month: m, Day: d})
	switch era {
	case "reiwa":
		return 236, year
	case "heisei":
		return 235, year
	case "showa":
		return 234, year
	case "taisho":
		return 233, year
	case "meiji":
		return 232, year
	case "bce":
		return 0, year
	default:
		return 1, year
	}
}

func (f *DateFormatter) num(n int, width int) string {
	s := strconv.Itoa(n)
	for len(s) < width {
		s = "0" + s
	}
	if f.ns == "latn" {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			b.WriteString(f.digits[s[i]-'0'])
		} else {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

var monthKeys = []string{"", "1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11", "12", "13"}
var dayKeys = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

func widthKey(n int) string {
	switch {
	case n == 4:
		return "wide"
	case n == 5:
		return "narrow"
	case n == 6:
		return "short"
	}
	return "abbreviated"
}

// name looks up a calendar name ("months/format/wide/1") with CLDR's
// fallbacks between contexts and widths.
func (f *DateFormatter) name(kind, ctx, width, key string) string {
	try := func(c, w string) (string, bool) {
		k := kind + "/" + c + "/" + w + "/" + key
		if f.calPrefix != "" {
			if v, ok := f.loc.lookup(f.calCat, f.calPrefix+k); ok {
				return v, true
			}
		}
		return f.loc.lookup(catDate, k)
	}
	if v, ok := try(ctx, width); ok {
		return v
	}
	other := "format"
	if ctx == "format" {
		other = "stand-alone"
	}
	if v, ok := try(other, width); ok {
		return v
	}
	if width == "short" {
		if v, ok := try(ctx, "abbreviated"); ok {
			return v
		}
	}
	return key
}

// FormatToParts formats a time value.
func (f *DateFormatter) Format(ms float64) []Part {
	return f.formatPattern(f.Pattern, f.fieldsAt(ms), "")
}

// FormatString formats a time value to a string.
func (f *DateFormatter) FormatString(ms float64) string {
	var buf [96]byte
	return string(f.AppendFormat(buf[:0], ms))
}

// AppendFormat formats directly into the caller's buffer without
// materializing a list of parts.
func (f *DateFormatter) AppendFormat(dst []byte, ms float64) []byte {
	f.walkPattern(f.Pattern, f.fieldsAt(ms), func(_, v string) {
		dst = append(dst, v...)
	})
	return dst
}

func (f *DateFormatter) formatPattern(pattern string, fl fields, source string) []Part {
	var buf [16]Part
	return slices.Clone(f.appendPattern(buf[:0], pattern, fl, source))
}

func (f *DateFormatter) appendPattern(out []Part, pattern string, fl fields, source string) []Part {
	start := len(out)
	f.walkPattern(pattern, fl, func(typ, val string) {
		if n := len(out); typ == "literal" && n > start && out[n-1].Type == "literal" {
			out[n-1].Value += val
		} else {
			out = append(out, Part{Type: typ, Value: val, Source: source})
		}
	})
	return out
}

func (f *DateFormatter) walkPattern(pattern string, fl fields, emit func(string, string)) {
	lit := func(s string) {
		if s != "" {
			emit("literal", dateSpaces(s))
		}
	}
	hasMinute := strings.ContainsRune(pattern, 'm')
	hasSecond := strings.ContainsRune(pattern, 's')
	for i := 0; i < len(pattern); {
		c := pattern[i]
		if c == '\'' {
			if i+1 < len(pattern) && pattern[i+1] == '\'' {
				lit("'")
				i += 2
				continue
			}
			j := strings.IndexByte(pattern[i+1:], '\'')
			if j < 0 {
				lit(pattern[i+1:])
				break
			}
			lit(pattern[i+1 : i+1+j])
			i += j + 2
			continue
		}
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			j := i + 1
			for j < len(pattern) && pattern[j] != '\'' && !(pattern[j] >= 'a' && pattern[j] <= 'z' || pattern[j] >= 'A' && pattern[j] <= 'Z') {
				j++
			}
			lit(pattern[i:j])
			i = j
			continue
		}
		j := i
		for j < len(pattern) && pattern[j] == c {
			j++
		}
		n := j - i
		i = j
		typ, val := f.field(c, n, fl, hasMinute, hasSecond)
		if typ == "" {
			continue
		}
		emit(typ, dateSpaces(val))
	}
}

func (f *DateFormatter) field(c byte, n int, fl fields, hasMinute, hasSecond bool) (string, string) {
	switch c {
	case 'G':
		w := "eraAbbr"
		if n == 4 {
			w = "eraNames"
		} else if n == 5 {
			w = "eraNarrow"
		}
		k := "eras/" + w + "/" + strconv.Itoa(fl.era)
		if f.cal == calendar.Japanese && fl.era <= 1 {
			return "era", f.loc.get(catDate, k)
		}
		if f.calPrefix != "" {
			if v, ok := f.loc.lookup(f.calCat, f.calPrefix+k); ok {
				return "era", v
			}
		}
		return "era", f.loc.get(catDate, k)
	case 'y', 'Y', 'u':
		if n == 2 {
			return "year", f.num(fl.year%100, 2)
		}
		return "year", f.num(fl.year, n)
	case 'r':
		return "relatedYear", f.num(fl.year, n)
	case 'U':
		// 1984 was year one of the sexagenary cycle.
		key := strconv.Itoa(((fl.year-1984)%60+60)%60 + 1)
		return "yearName", f.name("cyclicNameSets/years", "format", widthKey(n), key)
	case 'M', 'L':
		ctx := "format"
		if c == 'L' {
			ctx = "stand-alone"
		}
		width := widthKey(n)
		var month string
		if n <= 2 {
			month = f.num(fl.month, n)
			ctx, width = "numeric", "all"
		} else {
			key := monthKeys[fl.month]
			if fl.leapMonth && f.cal == calendar.Hebrew {
				key += "-yeartype-leap"
			}
			month = f.name("months", ctx, width, key)
		}
		if fl.leapMonth && f.cal != calendar.Hebrew {
			pattern := f.calKey("monthPatterns/" + ctx + "/" + width + "/leap")
			month = strings.Replace(pattern, "{0}", month, 1)
		}
		return "month", month
	case 'd':
		return "day", f.num(fl.day, n)
	case 'E', 'c', 'e':
		if c != 'E' && n <= 2 {
			return "weekday", f.num(fl.weekday+1, n)
		}
		ctx := "format"
		if c == 'c' {
			ctx = "stand-alone"
		}
		return "weekday", f.name("days", ctx, widthKey(max(n, 3)), dayKeys[fl.weekday])
	case 'a', 'b':
		key := "am"
		if fl.hour >= 12 {
			key = "pm"
		}
		if c == 'b' {
			if fl.hour == 12 && fl.minute == 0 && fl.second == 0 {
				key = "noon"
			}
		}
		return "dayPeriod", f.name("dayPeriods", "format", widthKey(n), key)
	case 'B':
		return "dayPeriod", f.flexibleDayPeriod(fl, n, hasMinute, hasSecond)
	case 'h':
		h := fl.hour % 12
		if h == 0 {
			h = 12
		}
		return "hour", f.num(h, n)
	case 'H':
		return "hour", f.num(fl.hour, n)
	case 'K':
		return "hour", f.num(fl.hour%12, n)
	case 'k':
		h := fl.hour
		if h == 0 {
			h = 24
		}
		return "hour", f.num(h, n)
	case 'm':
		return "minute", f.num(fl.minute, n)
	case 's':
		return "second", f.num(fl.second, n)
	case 'S':
		s := strconv.Itoa(fl.ms + 1000)[1:]
		for len(s) < n {
			s += "0"
		}
		return "fractionalSecond", f.num0(s[:n])
	case 'z', 'v', 'O', 'V', 'Z', 'x', 'X':
		ch := c
		if ch != 'z' && ch != 'v' {
			ch = 'O'
		}
		return "timeZoneName", f.tz.name(f.O.TimeZone, fl.t, ch, n)
	case 'Q', 'q':
		return "quarter", f.num((fl.month+2)/3, n)
	}
	return "literal", strings.Repeat(string(c), n)
}

func (f *DateFormatter) num0(s string) string {
	if f.ns == "latn" {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		b.WriteString(f.digits[s[i]-'0'])
	}
	return b.String()
}

// flexibleDayPeriod picks a "B" day period by CLDR's day period rules.
func (f *DateFormatter) flexibleDayPeriod(fl fields, n int, hasMinute, hasSecond bool) string {
	rules := supp("dayperiods")[f.lang]
	if rules == "" {
		rules = supp("dayperiods")["root"]
	}
	minute, second := 0, 0
	if hasMinute {
		minute = fl.minute
	}
	if hasSecond {
		second = fl.second
	}
	width := widthKey(n)
	get := func(key string) (string, bool) {
		k := "dayPeriods/format/" + width + "/" + key
		if v, ok := f.loc.lookup(catDate, k); ok {
			return v, true
		}
		return f.loc.lookup(catDate, "dayPeriods/format/abbreviated/"+key)
	}
	if fl.hour == 12 && minute == 0 && second == 0 && strings.Contains(rules, "noon ") {
		if v, ok := get("noon"); ok {
			return v
		}
	}
	hm := pad2(fl.hour) + ":00"
	for _, r := range strings.Split(rules, ";") {
		p := strings.Fields(r)
		if len(p) != 3 {
			continue
		}
		from, before := p[1], p[2]
		if from <= before && hm >= from && hm < before || from > before && (hm >= from || hm < before) {
			if v, ok := get(p[0]); ok {
				return v
			}
		}
	}
	key := "am"
	if fl.hour >= 12 {
		key = "pm"
	}
	v, _ := get(key)
	return v
}

// ComponentsOf reads the component options back from a pattern, as
// resolvedOptions reports them.
func ComponentsOf(pattern string) map[string]string {
	m := map[string]string{}
	for _, fl := range patFields(pattern) {
		n := len(fl)
		switch fl[0] {
		case 'G':
			m["era"] = map[bool]string{true: "long", false: "short"}[n == 4]
			if n == 5 {
				m["era"] = "narrow"
			}
		case 'y', 'Y', 'u', 'U', 'r':
			if n == 2 {
				m["year"] = "2-digit"
			} else {
				m["year"] = "numeric"
			}
		case 'M', 'L':
			m["month"] = map[int]string{1: "numeric", 2: "2-digit", 3: "short", 4: "long", 5: "narrow"}[min(n, 5)]
		case 'd':
			m["day"] = map[bool]string{true: "2-digit", false: "numeric"}[n == 2]
		case 'E', 'c', 'e':
			switch {
			case n == 4:
				m["weekday"] = "long"
			case n == 5:
				m["weekday"] = "narrow"
			default:
				m["weekday"] = "short"
			}
		case 'B', 'b':
			switch {
			case n == 4:
				m["dayPeriod"] = "long"
			case n == 5:
				m["dayPeriod"] = "narrow"
			default:
				m["dayPeriod"] = "short"
			}
		case 'h', 'H', 'K', 'k':
			m["hour"] = map[bool]string{true: "2-digit", false: "numeric"}[n == 2]
		case 'm':
			m["minute"] = map[bool]string{true: "2-digit", false: "numeric"}[n == 2]
		case 's':
			m["second"] = map[bool]string{true: "2-digit", false: "numeric"}[n == 2]
		case 'S':
			m["fractionalSecondDigits"] = strconv.Itoa(n)
		case 'z':
			m["timeZoneName"] = map[bool]string{true: "long", false: "short"}[n >= 4]
		case 'O':
			m["timeZoneName"] = map[bool]string{true: "longOffset", false: "shortOffset"}[n >= 4]
		case 'v':
			m["timeZoneName"] = map[bool]string{true: "longGeneric", false: "shortGeneric"}[n >= 4]
		}
	}
	return m
}
