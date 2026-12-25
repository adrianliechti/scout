package intl

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// NumberOptions are the resolved options of an Intl.NumberFormat.
type NumberOptions struct {
	Style           string // decimal, percent, currency, unit
	Currency        string
	CurrencyDisplay string // symbol, narrowSymbol, code, name
	CurrencySign    string // standard, accounting
	Unit            string
	UnitDisplay     string // short, narrow, long
	Notation        string // standard, scientific, engineering, compact
	CompactDisplay  string // short, long
	SignDisplay     string // auto, never, always, exceptZero, negative
	UseGrouping     string // auto, always, min2, false

	MinInt              int
	MinFrac, MaxFrac    int
	MinSig, MaxSig      int
	RoundingType        string // fractionDigits, significantDigits, morePrecision, lessPrecision
	RoundingIncrement   int
	RoundingMode        RoundingMode
	TrailingZeroDisplay string // auto, stripIfInteger

	NumberingSystem string
}

// Part is a piece of formatted output, typed as formatToParts types it.
type Part struct {
	Type, Value string
	Source      string // startRange, endRange, shared (ranges only)
}

// tok is a piece of a pattern's affix.
type tok struct {
	kind byte // 'l' literal, '¤' currency, '%' percent, '‰' per mille, '-' minus, '+' plus
	text string
	n    int // number of ¤
}

type pattern struct {
	pre, suf       []tok // positive
	npre, nsuf     []tok // negative subpattern (hasNeg)
	hasNeg         bool
	num            string // the number part ("#,##0.00")
	primary, secnd int    // grouping sizes (0: none)
	minInt         int
	minFrac        int
	maxFrac        int
	zeros          int // compact patterns: digits of the number part
}

// parsePattern parses a CLDR number pattern.
func parsePattern(s string) *pattern {
	p := &pattern{}
	pos, neg, hasNeg := splitUnquoted(s, ';')
	p.pre, p.num, p.suf = splitAffixes(pos)
	if hasNeg {
		p.hasNeg = true
		p.npre, _, p.nsuf = splitAffixes(neg)
	}
	num := p.num
	if i := strings.IndexByte(num, 'E'); i >= 0 {
		num = num[:i]
	}
	ip, fp, _ := strings.Cut(num, ".")
	if i := strings.LastIndexByte(ip, ','); i >= 0 {
		p.primary = len(ip) - i - 1
		if j := strings.LastIndexByte(ip[:i], ','); j >= 0 {
			p.secnd = i - j - 1
		} else {
			p.secnd = p.primary
		}
	}
	p.minInt = strings.Count(ip, "0")
	p.minFrac = strings.Count(fp, "0")
	p.maxFrac = len(fp)
	p.zeros = strings.Count(ip, "0")
	return p
}

// splitUnquoted splits s at the first sep outside quotes.
func splitUnquoted(s string, sep byte) (string, string, bool) {
	q := false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\'':
			q = !q
		case sep:
			if !q {
				return s[:i], s[i+1:], true
			}
		}
	}
	return s, "", false
}

// splitAffixes splits a subpattern into prefix, number part, suffix.
func splitAffixes(s string) (pre []tok, num string, suf []tok) {
	isNum := func(r rune) bool { return strings.ContainsRune("#0123456789,.@", r) }
	start, end := -1, -1
	q := false
	for i, r := range s {
		if r == '\'' {
			q = !q
			continue
		}
		if q {
			continue
		}
		if isNum(r) || start >= 0 && end == i && (r == 'E' || r == '+' && strings.HasSuffix(s[:i], "E")) {
			if start < 0 {
				start = i
			}
			end = i + utf8.RuneLen(r)
		}
	}
	if start < 0 {
		return affixToks(s), "", nil
	}
	// the exponent of a scientific pattern ("#E0", "0.00E+00")
	for end < len(s) && (s[end] == 'E' || s[end] == '0' || s[end] == '+') {
		end++
	}
	return affixToks(s[:start]), s[start:end], affixToks(s[end:])
}

func affixToks(s string) []tok {
	var out []tok
	lit := func(t string) {
		if t == "" {
			return
		}
		if n := len(out); n > 0 && out[n-1].kind == 'l' {
			out[n-1].text += t
			return
		}
		out = append(out, tok{kind: 'l', text: t})
	}
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		switch r {
		case '\'':
			if strings.HasPrefix(s[i:], "''") {
				lit("'")
				i += 2
				continue
			}
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				lit(s[i+1:])
				return out
			}
			lit(s[i+1 : i+1+j])
			i += j + 2
			continue
		case '¤':
			k := 0
			for strings.HasPrefix(s[i:], "¤") {
				k++
				i += len("¤")
			}
			out = append(out, tok{kind: '¤', n: k})
			continue
		case '%', '‰', '-', '+':
			out = append(out, tok{kind: byte(r), text: string(r)})
			if r == '‰' {
				out[len(out)-1].kind = 'm'
			}
		case '*':
			i += n // padding: the pad character follows
			_, n = utf8.DecodeRuneInString(s[i:])
		default:
			lit(string(r))
		}
		i += n
	}
	return out
}

// symbols are a numbering system's symbols in a locale.
type symbols struct {
	decimal, group, percent, plus, minus, approx, exp, perMille, inf, nan string
}

// NumberFormatter formats numbers as an Intl.NumberFormat does.
type NumberFormatter struct {
	O       NumberOptions
	loc     *Locale
	tag     string // the locale, for plural rules
	ns      string
	digits  []string
	sym     symbols
	plural  *PluralRules
	pat     *pattern // the style's pattern
	minGrp  int      // minimum grouping digits
	grp     bool
	curSym  string // the currency as shown (symbol, code)
	curPat  bool   // the pattern's ¤ is next to the number
	spacing [2]string
	cmax    int // the largest power of ten with a compact pattern (0: unknown, -1: none)
}

func (l *Locale) numKey(ns, key string) string {
	k := strings.Replace(key, "%s", ns, 1)
	if v, ok := l.lookup(catNum, k); ok {
		return v
	}
	// The generator supplies root symbols for both Arabic systems.
	// A locale without those systems may mask them with a noValue entry.
	if (ns == "arab" || ns == "arabext") && strings.HasPrefix(k, "symbols-") {
		if v, ok := byName["und"].lookup(catNum, k); ok {
			return v
		}
	}
	return l.get(catNum, strings.Replace(key, "%s", "latn", 1))
}

// SymbolOf returns a number symbol of a numbering system in l
// ("timeSeparator", "decimal").
func (l *Locale) SymbolOf(ns, key string) string {
	return l.numKey(ns, "symbols-numberSystem-%s/"+key)
}

// DefaultNumberingSystem is the locale's numbering system.
func DefaultNumberingSystem(l *Locale) string {
	ns := l.get(catNum, "defaultNumberingSystem")
	if ns == "" || supp("numsys")[ns] == "" {
		return "latn"
	}
	return ns
}

// IsNumberingSystem reports whether ns is a numbering system with digits.
func IsNumberingSystem(ns string) bool {
	_, ok := supp("numsys")[ns]
	return ok
}

// CurrencyDigits is the number of fraction digits of a currency (ISO 4217).
func CurrencyDigits(code string) int {
	f := supp("currency")[code]
	if f == "" {
		f = supp("currency")["DEFAULT"]
	}
	n, err := strconv.Atoi(strings.Fields(f + " 2")[0])
	if err != nil {
		return 2
	}
	return n
}

// NewNumberFormatter creates a formatter for a data locale (tag is the
// resolved locale) and resolved options.
func NewNumberFormatter(loc *Locale, tag string, o NumberOptions) *NumberFormatter {
	f := &NumberFormatter{O: o, loc: loc, tag: tag, ns: o.NumberingSystem}
	if f.ns == "" {
		f.ns = DefaultNumberingSystem(loc)
	}
	f.digits = digitsOf(f.ns)
	sk := "symbols-numberSystem-%s/"
	f.sym = symbols{decimal: loc.numKey(f.ns, sk+"decimal"), group: loc.numKey(f.ns, sk+"group"),
		percent: loc.numKey(f.ns, sk+"percentSign"), plus: loc.numKey(f.ns, sk+"plusSign"),
		minus: loc.numKey(f.ns, sk+"minusSign"), approx: loc.numKey(f.ns, sk+"approximatelySign"),
		exp: loc.numKey(f.ns, sk+"exponential"), perMille: loc.numKey(f.ns, sk+"perMille"),
		inf: loc.numKey(f.ns, sk+"infinity"), nan: loc.numKey(f.ns, sk+"nan")}
	if o.Style == "currency" {
		if v, ok := loc.lookup(catNum, "symbols-numberSystem-"+f.ns+"/currencyDecimal"); ok {
			f.sym.decimal = v
		}
		if v, ok := loc.lookup(catNum, "symbols-numberSystem-"+f.ns+"/currencyGroup"); ok {
			f.sym.group = v
		}
	}
	f.plural = Plurals(pluralLang(tag), false)
	mg, _ := strconv.Atoi(loc.get(catNum, "minimumGroupingDigits"))
	if mg < 1 {
		mg = 1
	}
	switch o.UseGrouping {
	case "always":
		mg = 1
	case "min2":
		mg = 2
	}
	f.minGrp = mg
	f.grp = o.UseGrouping != "false" && o.UseGrouping != ""
	f.pat = f.stylePattern()
	if o.Style == "currency" {
		f.curSym = f.currencyText("other")
	}
	if o.Notation == "compact" {
		f.compactMax() // set up here: Format leaves f as it is
	}
	return f
}

// pluralLang trims a locale to what plural rules are keyed by.
func pluralLang(tag string) string {
	t, err := ParseTag(tag)
	if err != nil {
		return "en"
	}
	if t.Region != "" {
		if _, ok := supp("plural/cardinal")[t.Lang+"-"+t.Region]; ok {
			return t.Lang + "-" + t.Region
		}
	}
	return t.Lang
}

func digitsOf(ns string) []string {
	d := supp("numsys")[ns]
	if d == "" {
		d = "0123456789"
	}
	out := make([]string, 0, 10)
	for _, r := range d {
		out = append(out, string(r))
	}
	return out
}

func (f *NumberFormatter) stylePattern() *pattern {
	l, o := f.loc, f.O
	switch {
	case o.Style == "percent" || o.Style == "unit" && o.Unit == "percent":
		return parsePattern(l.numKey(f.ns, "percentFormats-numberSystem-%s/standard"))
	case o.Style == "currency":
		if o.CurrencyDisplay == "name" {
			return parsePattern(l.numKey(f.ns, "decimalFormats-numberSystem-%s/standard"))
		}
		key := "standard"
		if o.CurrencySign == "accounting" {
			key = "accounting"
		}
		p := parsePattern(l.numKey(f.ns, "currencyFormats-numberSystem-%s/"+key))
		// "alphaNextToNumber": a symbol ending in a letter next to the digits
		sym := f.currencyText("other")
		if adj := currencyNextTo(p); adj != 0 {
			var r rune
			if adj < 0 {
				r, _ = utf8.DecodeLastRuneInString(sym)
			} else {
				r, _ = utf8.DecodeRuneInString(sym)
			}
			if unicode.IsLetter(r) {
				if alt, ok := l.lookup(catNum, "currencyFormats-numberSystem-"+f.ns+"/"+key+"-alphaNextToNumber"); ok {
					p = parsePattern(alt)
				} else if alt, ok := l.lookup(catNum, "currencyFormats-numberSystem-latn/"+key+"-alphaNextToNumber"); ok {
					p = parsePattern(alt)
				}
			}
		}
		f.spacing = [2]string{"\u00a0", "\u00a0"}
		if s, ok := l.lookup(catNum, "currencyFormats-numberSystem-"+f.ns+"/currencySpacing/beforeCurrency/insertBetween"); ok {
			f.spacing[0] = s
		} else {
			f.spacing[0] = l.get(catNum, "currencyFormats-numberSystem-latn/currencySpacing/beforeCurrency/insertBetween")
		}
		if s, ok := l.lookup(catNum, "currencyFormats-numberSystem-"+f.ns+"/currencySpacing/afterCurrency/insertBetween"); ok {
			f.spacing[1] = s
		} else {
			f.spacing[1] = l.get(catNum, "currencyFormats-numberSystem-latn/currencySpacing/afterCurrency/insertBetween")
		}
		return p
	}
	return parsePattern(l.numKey(f.ns, "decimalFormats-numberSystem-%s/standard"))
}

// currencyNextTo tells where the pattern's ¤ touches the number: -1 at
// the end of the prefix, 1 at the start of the suffix, 0 nowhere.
func currencyNextTo(p *pattern) int {
	if n := len(p.pre); n > 0 && p.pre[n-1].kind == '¤' {
		return -1
	}
	if len(p.suf) > 0 && p.suf[0].kind == '¤' {
		return 1
	}
	return 0
}

// currencyText is the currency as currencyDisplay shows it.
func (f *NumberFormatter) currencyText(plural string) string {
	c := f.O.Currency
	switch f.O.CurrencyDisplay {
	case "code":
		return c
	case "name":
		if v, ok := f.loc.lookup(catCur, c+"/displayName-count-"+plural); ok {
			return v
		}
		if v, ok := f.loc.lookup(catCur, c+"/displayName-count-other"); ok {
			return v
		}
		if v, ok := f.loc.lookup(catCur, c+"/displayName"); ok {
			return v
		}
		return c
	case "narrowSymbol":
		if v, ok := f.loc.lookup(catCur, c+"/symbol-alt-narrow"); ok {
			return v
		}
	}
	if v, ok := f.loc.lookup(catCur, c+"/symbol"); ok {
		return v
	}
	return c
}

// rounded is a number after rounding, with the fraction digits to show.
type rounded struct {
	d    Decimal
	frac int // fraction digits shown (trailing zeros included)
	exp  int // scientific/engineering exponent, compact power of ten
}

// round applies the digit options (ECMA-402 FormatNumericToString).
func (f *NumberFormatter) round(d Decimal) rounded {
	o := f.O
	mode := o.RoundingMode
	if mode == "" {
		mode = "halfExpand"
	}
	fixed := func() (Decimal, int, int) {
		r := d.RoundIncrement(-o.MaxFrac, max(o.RoundingIncrement, 1), mode)
		fr := max(len(r.Digits)-r.Exp, 0)
		return r, max(fr, o.MinFrac), -o.MaxFrac
	}
	prec := func() (Decimal, int, int) {
		if d.IsZero() {
			return d, max(o.MinSig-1, 0), 1 - o.MaxSig
		}
		mag := d.Magnitude()
		r := d.RoundAt(mag-o.MaxSig+1, mode)
		if r.IsZero() {
			return r, max(o.MinSig-1, 0), mag - o.MaxSig + 1
		}
		rm := r.Magnitude() - o.MaxSig + 1
		fr := max(len(r.Digits)-r.Exp, 0)
		need := o.MinSig - (r.Magnitude() + 1) // fraction digits for minSig
		return r, max(fr, need, 0), rm
	}
	var r Decimal
	var frac int
	switch o.RoundingType {
	case "significantDigits":
		r, frac, _ = prec()
	case "morePrecision", "lessPrecision":
		sr, sf, srm := prec()
		fr, ff, frm := fixed()
		more := o.RoundingType == "morePrecision"
		if (srm <= frm) == more {
			r, frac = sr, sf
		} else {
			r, frac = fr, ff
		}
	default:
		r, frac, _ = fixed()
	}
	if o.TrailingZeroDisplay == "stripIfInteger" && len(r.Digits) <= r.Exp {
		frac = 0
	}
	r.Neg = d.Neg
	return rounded{d: r, frac: frac}
}

// signType: 0 no sign, -1 minus, 1 plus.
func (f *NumberFormatter) signType(orig Decimal, r Decimal) int {
	zero := r.IsZero() && !r.Inf
	neg := orig.Neg && !orig.NaN
	switch f.O.SignDisplay {
	case "never":
		return 0
	case "always":
		if neg {
			return -1
		}
		return 1
	case "exceptZero":
		switch {
		case zero || orig.NaN:
			return 0
		case neg:
			return -1
		}
		return 1
	case "negative":
		if neg && !zero {
			return -1
		}
		return 0
	}
	if neg {
		return -1
	}
	return 0
}

// Format formats a number.
func (f *NumberFormatter) Format(d Decimal) []Part {
	return f.layout(f.prepare(d))
}

// FormatString formats a number to a string.
func (f *NumberFormatter) FormatString(d Decimal) string {
	return joinParts(f.Format(d))
}

// DurationUnit caches the localized pattern for the last plural
// category of a single field in an Intl.DurationFormat.
type DurationUnit struct {
	*NumberFormatter
	category, pattern string
}

// Append writes an integral duration field in unit style.
// Common fields are small enough to have no grouping, fraction or
// affixes. Apply the locale's plural rule and pattern directly in that
// case, avoiding the Decimal and the intermediate lists of parts.
func (u *DurationUnit) Append(dst []byte, n float64, neg bool) []byte {
	f := u.NumberFormatter
	if !neg && n <= 1<<53 && len(f.pat.pre) == 0 && len(f.pat.suf) == 0 {
		var buf [20]byte
		digits := strconv.AppendInt(buf[:0], int64(n), 10)
		if f.pat.primary == 0 || len(digits) < f.pat.primary+f.minGrp {
			category := f.plural.Select(Operands{Int: string(digits)})
			if category != u.category {
				u.category, u.pattern = category, f.unitPattern(category)
			}
			before, after, ok := strings.Cut(u.pattern, "{0}")
			dst = append(dst, before...)
			if !ok {
				return dst
			}
			dst = f.appendDigits(dst, digits)
			return append(dst, after...)
		}
	}
	d := FromFloat(n)
	d.Neg = neg
	for _, p := range f.Format(d) {
		dst = append(dst, p.Value...)
	}
	return dst
}

// AppendClock writes a duration's ungrouped clock field. The integer and
// fractional values come from exact elapsed time and the rounding mode is
// trunc. Leave uncommon affix patterns to the normal formatting path.
func (f *NumberFormatter) AppendClock(dst []byte, integer, nanos int64, neg bool) ([]byte, bool) {
	if len(f.pat.pre) != 0 || len(f.pat.suf) != 0 || neg && f.pat.hasNeg || f.O.MaxFrac > 9 {
		return dst, false
	}
	if neg {
		dst = append(dst, f.sym.minus...)
	}
	var buf [24]byte
	digits := strconv.AppendInt(buf[:0], integer, 10)
	if len(digits) < f.O.MinInt {
		dst = append(dst, f.digits[0]...)
	}
	dst = f.appendDigits(dst, digits)
	if f.O.MaxFrac != 0 && (nanos != 0 || f.O.MinFrac != 0) {
		// The leading 1 pads the fractional part to nine places.
		frac := strconv.AppendInt(buf[:0], 1000000000+nanos, 10)[1 : 1+f.O.MaxFrac]
		for len(frac) > f.O.MinFrac && frac[len(frac)-1] == '0' {
			frac = frac[:len(frac)-1]
		}
		if len(frac) != 0 {
			dst = append(dst, f.sym.decimal...)
			dst = f.appendDigits(dst, frac)
		}
	}
	return dst, true
}

func (f *NumberFormatter) appendDigits(dst, digits []byte) []byte {
	if f.ns == "latn" {
		return append(dst, digits...)
	}
	for _, digit := range digits {
		dst = append(dst, f.digits[digit-'0']...)
	}
	return dst
}

func joinParts(ps []Part) string {
	var b strings.Builder
	for _, p := range ps {
		b.WriteString(p.Value)
	}
	return b.String()
}

// Plural returns the plural category of d as the formatter shows it.
func (f *NumberFormatter) Plural(d Decimal) string {
	return f.plural.Select(f.Operands(d))
}

// prepared is a number ready to be laid out.
type prepared struct {
	r     rounded
	sign  int
	pat   *pattern
	cpat  *pattern // compact pattern (its affixes are the "compact" parts)
	sci   bool
	unitP string // unit pattern ("{0} km")
	cur   string // currency text
}

// roundForNotation returns the rounded mantissa and, for compact
// notation, the magnitude used to look up the display pattern.
func (f *NumberFormatter) roundForNotation(d Decimal) (rounded, int) {
	o := f.O
	var r rounded
	if o.Style == "percent" {
		d = d.Shift(2)
	}
	switch {
	case d.NaN || d.Inf:
		r = rounded{d: d}
	case o.Notation == "scientific" || o.Notation == "engineering":
		e := 0
		if !d.IsZero() {
			e = d.Magnitude()
			if o.Notation == "engineering" {
				e = floorDiv(e, 3) * 3
			}
		}
		r = f.round(d.Shift(-e))
		if !r.d.IsZero() && r.d.Magnitude() >= 1 && (o.Notation == "scientific" || r.d.Magnitude() >= 3) {
			step := 1
			if o.Notation == "engineering" {
				step = 3
			}
			e += step
			r = f.round(d.Shift(-e))
		}
		r.exp = e
	case o.Notation == "compact":
		return f.roundCompact(d)
	default:
		r = f.round(d)
	}
	return r, 0
}

func (f *NumberFormatter) prepare(d Decimal) prepared {
	o := f.O
	r, mag := f.roundForNotation(d)
	p := prepared{r: r, pat: f.pat, sign: f.signType(d, r.d)}
	p.sci = !d.NaN && !d.Inf && (o.Notation == "scientific" || o.Notation == "engineering")
	// Decimal and percent output need no plural rule or digit strings.
	compact := o.Notation == "compact" && r.exp != 0
	var cat string
	if compact || o.Style == "unit" && o.Unit != "percent" || o.Style == "currency" && o.CurrencyDisplay == "name" {
		op := OperandsOf(r.d, r.frac)
		if compact {
			op.Exp = r.exp
		}
		cat = f.plural.Select(op)
	}
	if compact {
		p.cpat = f.compactAffix(mag, cat)
	}
	switch o.Style {
	case "currency":
		p.cur = f.curSym
		if o.CurrencyDisplay == "name" {
			p.cur = f.currencyText(cat)
			p.unitP = f.loc.numKey(f.ns, "currencyFormats-numberSystem-%s/unitPattern-count-"+cat)
			if p.unitP == "" {
				p.unitP = f.loc.numKey(f.ns, "currencyFormats-numberSystem-%s/unitPattern-count-other")
			}
		}
	case "unit":
		if o.Unit != "percent" {
			p.unitP = f.unitPattern(cat)
		}
	}
	return p
}

func padFrac(s string, n int) string {
	if len(s) < n {
		s += strings.Repeat("0", n-len(s))
	}
	return s
}

func floorDiv(a, b int) int {
	q := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		q--
	}
	return q
}

// roundCompact accounts for rounding across a magnitude boundary.
func (f *NumberFormatter) roundCompact(d Decimal) (rounded, int) {
	if d.IsZero() {
		return f.round(d), 0
	}
	mag := d.Magnitude()
	mult := f.compactMultiplier(mag)
	r := f.round(d.Shift(mult))
	if !r.d.IsZero() && r.d.Magnitude() != mag+mult {
		if m2 := f.compactMultiplier(mag + 1); m2 != mult {
			mult = m2
			r = f.round(d.Shift(mult))
		}
		mag++
	}
	r.exp = -mult
	return r, mag
}

func (f *NumberFormatter) compactAffix(mag int, cat string) *pattern {
	pow := mag
	if mx := f.compactMax(); pow > mx {
		pow = mx
	}
	s := f.compactPattern(pow, cat)
	if s == "" || s == "0" {
		return nil
	}
	return parsePattern(s)
}

func (f *NumberFormatter) compactBase() string {
	if f.O.Style == "currency" && f.O.CurrencyDisplay != "name" {
		// ICU has short compact currency patterns only
		return "currencyFormats-numberSystem-%s/short/standard/"
	}
	if f.O.CompactDisplay == "long" {
		return "decimalFormats-numberSystem-%s/long/decimalFormat/"
	}
	return "decimalFormats-numberSystem-%s/short/decimalFormat/"
}

func (f *NumberFormatter) compactPattern(pow int, cat string) string {
	base := f.compactBase()
	key := base + "1" + strings.Repeat("0", pow) + "-count-"
	if v := f.loc.numKey(f.ns, key+cat); v != "" {
		return v
	}
	if v := f.loc.numKey(f.ns, key+"other"); v != "" {
		return v
	}
	if f.O.CompactDisplay == "long" && strings.HasPrefix(base, "decimalFormats") {
		// long names missing: the short ones
		key = strings.Replace(key, "long/decimalFormat", "short/decimalFormat", 1)
		if v := f.loc.numKey(f.ns, key+cat); v != "" {
			return v
		}
		return f.loc.numKey(f.ns, key+"other")
	}
	return ""
}

func (f *NumberFormatter) compactMax() int {
	if f.cmax == 0 {
		f.cmax = -1
		for p := 20; p > 0; p-- {
			if f.compactPattern(p, "other") != "" {
				f.cmax = p
				break
			}
		}
	}
	return max(f.cmax, 0)
}

// compactMultiplier is the power of ten that scales a number of
// magnitude mag for its compact pattern (0: shown in full).
func (f *NumberFormatter) compactMultiplier(mag int) int {
	if mag < 3 {
		return 0
	}
	if mx := f.compactMax(); mag > mx {
		mag = mx
	}
	s := f.compactPattern(mag, "other")
	if s == "" || s == "0" {
		return 0
	}
	pos, _, _ := splitUnquoted(s, ';')
	zeros := strings.Count(pos, "0")
	return -(mag - zeros + 1)
}

// unitPattern is the pattern of the unit for a plural category.
func (f *NumberFormatter) unitPattern(cat string) string {
	w := f.O.UnitDisplay
	if w == "" {
		w = "short"
	}
	u := f.O.Unit
	if p := unitPatternOf(f.loc, w, u, cat); p != "" {
		return p
	}
	// a per unit CLDR lacks: X per Y
	if a, b, ok := strings.Cut(u, "-per-"); ok {
		num := unitPatternOf(f.loc, w, a, cat)
		if per := unitKeyValue(f.loc, w, b, "perUnitPattern"); per != "" {
			return strings.Replace(per, "{0}", num, 1)
		}
		den := strings.TrimSpace(strings.Replace(unitPatternOf(f.loc, w, b, "one"), "{0}", "", 1))
		cp := f.loc.get(catUnit, w+"/per/compoundUnitPattern")
		return strings.Replace(strings.Replace(cp, "{0}", num, 1), "{1}", den, 1)
	}
	return "{0} " + u
}

// unitCategories are the CLDR categories of the sanctioned units.
var unitCategories = map[string]string{
	"acre": "area", "hectare": "area", "bit": "digital", "byte": "digital", "gigabit": "digital", "gigabyte": "digital",
	"kilobit": "digital", "kilobyte": "digital", "megabit": "digital", "megabyte": "digital", "petabyte": "digital",
	"terabit": "digital", "terabyte": "digital", "celsius": "temperature", "fahrenheit": "temperature", "degree": "angle",
	"centimeter": "length", "foot": "length", "inch": "length", "kilometer": "length", "meter": "length", "mile": "length",
	"mile-scandinavian": "length", "millimeter": "length", "yard": "length", "day": "duration", "hour": "duration",
	"microsecond": "duration", "millisecond": "duration", "minute": "duration", "month": "duration", "nanosecond": "duration",
	"second": "duration", "week": "duration", "year": "duration", "fluid-ounce": "volume", "gallon": "volume",
	"liter": "volume", "milliliter": "volume", "gram": "mass", "kilogram": "mass", "ounce": "mass", "pound": "mass",
	"stone": "mass", "percent": "concentr",
}

func unitKeyValue(l *Locale, width, unit, field string) string {
	cat := unitCategories[unit]
	if a, b, ok := strings.Cut(unit, "-per-"); ok {
		_ = b
		switch {
		case a == "kilometer" || a == "meter" || a == "mile":
			if b == "hour" || b == "second" {
				cat = "speed"
			}
			if b == "gallon" || b == "liter" {
				cat = "consumption"
			}
		case a == "liter" && b == "kilometer":
			cat = "consumption"
		}
	}
	if cat == "" {
		return ""
	}
	for _, w := range []string{width, "short"} {
		if v, ok := l.lookup(catUnit, w+"/"+cat+"-"+unit+"/"+field); ok {
			return v
		}
	}
	return ""
}

func unitPatternOf(l *Locale, width, unit, cat string) string {
	if v := unitKeyValue(l, width, unit, "unitPattern-count-"+cat); v != "" {
		return v
	}
	return unitKeyValue(l, width, unit, "unitPattern-count-other")
}

// numberParts lays out the digits of a rounded number.
func (f *NumberFormatter) numberParts(p prepared) []Part {
	r := p.r
	if r.d.NaN {
		return []Part{{Type: "nan", Value: f.sym.nan}}
	}
	if r.d.Inf {
		return []Part{{Type: "infinity", Value: f.sym.inf}}
	}
	var out []Part
	ip := r.d.IntDigits()
	minInt := max(f.O.MinInt, 1)
	for len(ip) < minInt {
		ip = "0" + ip
	}
	pat := f.pat
	if p.cpat != nil {
		pat = f.pat // grouping of the style's pattern
	}
	primary, secnd := pat.primary, pat.secnd
	if p.sci {
		primary = 0
	}
	if !f.grp || primary == 0 || len(ip) < primary+f.minGrp {
		out = append(out, Part{Type: "integer", Value: f.localDigits(ip)})
	} else {
		var groups []string
		rest := ip
		g := primary
		for len(rest) > g {
			groups = append([]string{rest[len(rest)-g:]}, groups...)
			rest = rest[:len(rest)-g]
			g = secnd
		}
		groups = append([]string{rest}, groups...)
		for i, gr := range groups {
			if i > 0 {
				out = append(out, Part{Type: "group", Value: f.sym.group})
			}
			out = append(out, Part{Type: "integer", Value: f.localDigits(gr)})
		}
	}
	if fr := padFrac(r.d.FracDigits(), r.frac); fr != "" {
		out = append(out, Part{Type: "decimal", Value: f.sym.decimal})
		out = append(out, Part{Type: "fraction", Value: f.localDigits(fr)})
	}
	if p.sci {
		out = append(out, Part{Type: "exponentSeparator", Value: f.sym.exp})
		e := r.exp
		if e < 0 {
			out = append(out, symParts("exponentMinusSign", f.sym.minus)...)
			e = -e
		}
		out = append(out, Part{Type: "exponentInteger", Value: f.localDigits(strconv.Itoa(e))})
	}
	return out
}

func (f *NumberFormatter) localDigits(s string) string {
	if f.ns == "latn" {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		b.WriteString(f.digits[s[i]-'0'])
	}
	return b.String()
}

// affixes returns the prefix and suffix tokens for the sign (ICU's
// patternInfoToStringBuilder).
func affixesFor(p *pattern, sign int) (pre, suf []tok) {
	if sign < 0 {
		if p.hasNeg {
			return p.npre, p.nsuf
		}
		return append([]tok{{kind: '-', text: "-"}}, p.pre...), p.suf
	}
	if sign > 0 {
		if p.hasNeg && hasTok(p.npre, '-') || p.hasNeg && hasTok(p.nsuf, '-') {
			return swapSign(p.npre), swapSign(p.nsuf)
		}
		if hasTok(p.pre, '+') || hasTok(p.suf, '+') {
			return p.pre, p.suf
		}
		return append([]tok{{kind: '+', text: "+"}}, p.pre...), p.suf
	}
	return p.pre, p.suf
}

func hasTok(ts []tok, k byte) bool {
	for _, t := range ts {
		if t.kind == k {
			return true
		}
	}
	return false
}

func swapSign(ts []tok) []tok {
	out := make([]tok, len(ts))
	for i, t := range ts {
		if t.kind == '-' {
			t = tok{kind: '+', text: "+"}
		}
		out[i] = t
	}
	return out
}

// pieces are a formatted number taken apart as ICU's range formatter
// sees it: the outer affixes (a unit or currency name pattern), the
// middle ones (the pattern's: sign, currency symbol, percent, compact
// suffix) and the digits.
type pieces struct {
	outerPre, midPre, num, midSuf, outerSuf []Part
	outerPat                                string
}

func (pc pieces) join() []Part {
	var out []Part
	for _, s := range [][]Part{pc.outerPre, pc.midPre, pc.num, pc.midSuf, pc.outerSuf} {
		out = append(out, s...)
	}
	return out
}

// layout assembles the parts of a prepared number.
func (f *NumberFormatter) layout(p prepared) []Part {
	return f.pieces(p).join()
}

func (f *NumberFormatter) pieces(p prepared) pieces {
	var pc pieces
	pc.num = f.numberParts(p)
	if p.cpat != nil {
		// the compact pattern's affixes replace the style's; a currency
		// pattern has the currency in it
		cp := p.cpat
		pre, suf := affixesFor(cp, p.sign)
		pc.midPre = f.affixParts(pre, p, true)
		pc.midSuf = f.affixParts(suf, p, true)
		if n := len(pre); n > 0 && pre[n-1].kind == '¤' && needsSpacing(p.cur, true) {
			pc.midPre = append(pc.midPre, Part{Type: "literal", Value: f.spacing[0]})
		}
		if len(suf) > 0 && suf[0].kind == '¤' && needsSpacing(p.cur, false) {
			pc.midSuf = append([]Part{{Type: "literal", Value: f.spacing[1]}}, pc.midSuf...)
		}
		if f.O.Style == "percent" || f.O.Style == "currency" && f.O.CurrencyDisplay != "name" && !hasTok(cp.pre, '¤') && !hasTok(cp.suf, '¤') {
			// compact data without a currency pattern: wrap in the style's
			f.wrapStyle(&pc, p)
		}
	} else {
		pre, suf := affixesFor(p.pat, p.sign)
		pc.midPre = f.affixParts(pre, p, false)
		pc.midSuf = f.affixParts(suf, p, false)
		// currency spacing
		if f.O.Style == "currency" && f.O.CurrencyDisplay != "name" {
			if n := len(pre); n > 0 && pre[n-1].kind == '¤' && needsSpacing(p.cur, true) {
				pc.midPre = append(pc.midPre, Part{Type: "literal", Value: f.spacing[0]})
			}
			if len(suf) > 0 && suf[0].kind == '¤' && needsSpacing(p.cur, false) {
				pc.midSuf = append([]Part{{Type: "literal", Value: f.spacing[1]}}, pc.midSuf...)
			}
		}
	}
	f.applyUnit(&pc, p)
	return pc
}

// wrapStyle puts compact parts into the style's own pattern (percent,
// or a currency without compact currency data).
func (f *NumberFormatter) wrapStyle(pc *pieces, p prepared) {
	pre, suf := f.pat.pre, f.pat.suf
	out := f.affixParts(pre, p, false)
	if n := len(pre); n > 0 && pre[n-1].kind == '¤' && needsSpacing(p.cur, true) {
		out = append(out, Part{Type: "literal", Value: f.spacing[0]})
	}
	// a leading sign stays in front
	in := pc.midPre
	i := 0
	for i < len(in) && (in[i].Type == "minusSign" || in[i].Type == "plusSign") {
		i++
	}
	pc.midPre = append(append(append([]Part{}, in[:i]...), out...), in[i:]...)
	sp := f.affixParts(suf, p, false)
	if len(suf) > 0 && suf[0].kind == '¤' && needsSpacing(p.cur, false) {
		sp = append([]Part{{Type: "literal", Value: f.spacing[1]}}, sp...)
	}
	pc.midSuf = append(pc.midSuf, sp...)
}

func (f *NumberFormatter) applyUnit(pc *pieces, p prepared) {
	if p.unitP == "" {
		return
	}
	pc.outerPat = p.unitP
	if !strings.Contains(p.unitP, "{0}") {
		pc.midPre, pc.num, pc.midSuf = nil, nil, nil
	}
	typ := "unit"
	if f.O.Style == "currency" {
		typ = "currency"
	}
	dst := &pc.outerPre
	s := p.unitP
	for s != "" {
		i := strings.IndexByte(s, '{')
		if i < 0 || i+2 >= len(s) || s[i+2] != '}' {
			*dst = append(*dst, textParts(s, typ)...)
			break
		}
		*dst = append(*dst, textParts(s[:i], typ)...)
		switch s[i+1] {
		case '0':
			dst = &pc.outerSuf
		case '1':
			*dst = append(*dst, textParts(p.cur, typ)...)
		}
		s = s[i+3:]
	}
}

// textParts splits text into typ parts and literal spaces.
func textParts(s, typ string) []Part {
	var out []Part
	for s != "" {
		i := strings.IndexFunc(s, func(r rune) bool { return !isSpace(r) })
		if i < 0 {
			out = append(out, Part{Type: "literal", Value: s})
			break
		}
		if i > 0 {
			out = append(out, Part{Type: "literal", Value: s[:i]})
			s = s[i:]
		}
		j := strings.IndexFunc(s, isSpace)
		if j < 0 {
			j = len(s)
		}
		// spaces inside a name ("US dollars") belong to it
		for j < len(s) {
			k := strings.IndexFunc(s[j:], func(r rune) bool { return !isSpace(r) })
			if k < 0 {
				break
			}
			if typ == "literal" {
				break
			}
			e := strings.IndexFunc(s[j+k:], isSpace)
			if e < 0 {
				j = len(s)
				break
			}
			j += k + e
		}
		out = append(out, Part{Type: typ, Value: s[:j]})
		s = s[j:]
	}
	return out
}

func isSpace(r rune) bool {
	return r == ' ' || r == '\u00a0' || r == '\u202f' || r == '\u2009' || r == '\u200f' || r == '\u200e' || r == '\u061c'
}

// symParts types a symbol; bidi marks around it are literals (as
// ICU's field positions leave them out).
func symParts(typ, s string) []Part {
	isMark := func(r rune) bool { return r == '\u200e' || r == '\u200f' || r == '\u061c' }
	core := strings.TrimFunc(s, isMark)
	if core == "" {
		return []Part{{Type: typ, Value: s}}
	}
	i := strings.Index(s, core)
	var out []Part
	if i > 0 {
		out = append(out, Part{Type: "literal", Value: s[:i]})
	}
	out = append(out, Part{Type: typ, Value: core})
	if rest := s[i+len(core):]; rest != "" {
		out = append(out, Part{Type: "literal", Value: rest})
	}
	return out
}

// needsSpacing applies CLDR's currencySpacing: a currency whose edge
// next to the digits is not a symbol gets a space.
func needsSpacing(cur string, before bool) bool {
	var r rune
	if before {
		r, _ = utf8.DecodeLastRuneInString(cur)
	} else {
		r, _ = utf8.DecodeRuneInString(cur)
	}
	if r == utf8.RuneError {
		return false
	}
	return !unicode.IsSymbol(r) && !unicode.IsSpace(r) && !unicode.Is(unicode.Z, r)
}

// affixParts converts affix tokens to parts.
func (f *NumberFormatter) affixParts(ts []tok, p prepared, compact bool) []Part {
	var out []Part
	for _, t := range ts {
		switch t.kind {
		case 'l':
			if compact {
				out = append(out, textParts(t.text, "compact")...)
			} else {
				out = append(out, Part{Type: "literal", Value: t.text})
			}
		case '¤':
			cur := p.cur
			if cur == "" {
				cur = f.O.Currency
			}
			out = append(out, Part{Type: "currency", Value: cur})
		case '%':
			if f.O.Style == "percent" {
				out = append(out, symParts("percentSign", f.sym.percent)...)
			} else if f.O.Style == "unit" {
				out = append(out, symParts("unit", f.sym.percent)...)
			}
		case 'm':
			out = append(out, symParts("percentSign", f.sym.perMille)...)
		case '-':
			out = append(out, symParts("minusSign", f.sym.minus)...)
		case '+':
			out = append(out, symParts("plusSign", f.sym.plus)...)
		}
	}
	// merge adjacent literals
	var m []Part
	for _, q := range out {
		if n := len(m); n > 0 && m[n-1].Type == "literal" && q.Type == "literal" {
			m[n-1].Value += q.Value
			continue
		}
		m = append(m, q)
	}
	return m
}

// FormatRange formats a range of numbers (Intl.NumberFormat's
// formatRange): ICU's range formatter with collapse "auto" and the
// "approximately" identity fallback.
func (f *NumberFormatter) FormatRange(a, b Decimal) []Part {
	pa, pb := f.prepare(a), f.prepare(b)
	A, B := f.pieces(pa), f.pieces(pb)
	if joinParts(A.join()) == joinParts(B.join()) {
		A.midPre = append([]Part{{Type: "approximatelySign", Value: f.sym.approx}}, A.midPre...)
		return withSource(A.join(), "shared")
	}
	collapseOuter := A.outerPat == B.outerPat && joinParts(A.outerPre) == joinParts(B.outerPre) && joinParts(A.outerSuf) == joinParts(B.outerSuf)
	collapseMiddle := collapseOuter && joinParts(A.midPre) == joinParts(B.midPre) && joinParts(A.midSuf) == joinParts(B.midSuf) &&
		utf8.RuneCountInString(joinParts(A.midPre)+joinParts(A.midSuf)) > 1
	rp := f.loc.numKey(f.ns, "miscPatterns-numberSystem-%s/range")
	if rp == "" {
		rp = "{0}–{1}"
	}
	i0, i1 := strings.Index(rp, "{0}"), strings.Index(rp, "{1}")
	sep := rp[i0+3 : i1]
	repeat := !collapseMiddle && utf8.RuneCountInString(joinParts(A.midPre)+joinParts(A.midSuf)) > 0 ||
		!collapseOuter && utf8.RuneCountInString(joinParts(A.outerPre)+joinParts(A.outerSuf)) > 0
	if repeat {
		if r, _ := utf8.DecodeRuneInString(sep); !unicode.IsSpace(r) {
			sep = " " + sep
		}
		if r, _ := utf8.DecodeLastRuneInString(sep); !unicode.IsSpace(r) {
			sep += " "
		}
	}
	var out []Part
	add := func(ps []Part, src string) { out = append(out, withSource(ps, src)...) }
	if rp[:i0] != "" {
		add([]Part{{Type: "literal", Value: rp[:i0]}}, "shared")
	}
	if collapseOuter {
		add(A.outerPre, "shared")
	} else {
		add(A.outerPre, "startRange")
	}
	if collapseMiddle {
		add(A.midPre, "shared")
	} else {
		add(A.midPre, "startRange")
	}
	add(A.num, "startRange")
	if !collapseMiddle {
		add(A.midSuf, "startRange")
	}
	if !collapseOuter {
		add(A.outerSuf, "startRange")
	}
	add([]Part{{Type: "literal", Value: sep}}, "shared")
	if !collapseOuter {
		add(B.outerPre, "endRange")
	}
	if !collapseMiddle {
		add(B.midPre, "endRange")
	}
	add(B.num, "endRange")
	if collapseMiddle {
		add(B.midSuf, "shared")
	} else {
		add(B.midSuf, "endRange")
	}
	if collapseOuter {
		add(B.outerSuf, "shared")
	} else {
		add(B.outerSuf, "endRange")
	}
	if rest := rp[i1+3:]; rest != "" {
		add([]Part{{Type: "literal", Value: rest}}, "shared")
	}
	// merge adjacent literals of a source
	var m []Part
	for _, q := range out {
		if n := len(m); n > 0 && m[n-1].Type == "literal" && q.Type == "literal" && m[n-1].Source == q.Source {
			m[n-1].Value += q.Value
			continue
		}
		m = append(m, q)
	}
	return m
}

func withSource(ps []Part, src string) []Part {
	out := make([]Part, len(ps))
	for i, p := range ps {
		p.Source = src
		out[i] = p
	}
	return out
}

// Operands returns the plural operands of d as the formatter rounds it.
func (f *NumberFormatter) Operands(d Decimal) Operands {
	r, _ := f.roundForNotation(d)
	// UTS #35 plural operands describe the full rounded value. For
	// example 1.2c3 has integer operand 1200 and compact exponent 3.
	op := OperandsOf(r.d.Shift(r.exp), max(0, r.frac-r.exp))
	if f.O.Notation == "compact" {
		op.Exp = r.exp
	}
	return op
}

// IsSanctionedUnit reports whether u is a unit of ECMA-402's
// IsSanctionedSingleUnitIdentifier.
func IsSanctionedUnit(u string) bool {
	_, ok := unitCategories[u]
	return ok
}
