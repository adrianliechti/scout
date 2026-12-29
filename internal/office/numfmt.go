package office

import (
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// builtin are the number formats that files refer to only by number.
var builtin = map[int]string{1: "0", 2: "0.00", 3: "#,##0", 4: "#,##0.00", 9: "0%", 10: "0.00%", 11: "0.00E+00", 12: "# ?/?", 13: "# ??/??",
	14: "m/d/yyyy", 15: "d-mmm-yy", 16: "d-mmm", 17: "mmm-yy", 18: "h:mm AM/PM", 19: "h:mm:ss AM/PM", 20: "h:mm", 21: "h:mm:ss", 22: "m/d/yyyy h:mm",
	37: "#,##0 ;(#,##0)", 38: "#,##0 ;[Red](#,##0)", 39: "#,##0.00;(#,##0.00)", 40: "#,##0.00;[Red](#,##0.00)",
	41: `_(* #,##0_);_(* \(#,##0\);_(* "-"_);_(@_)`, 42: `_("$"* #,##0_);_("$"* \(#,##0\);_("$"* "-"_);_(@_)`,
	43: `_(* #,##0.00_);_(* \(#,##0.00\);_(* "-"??_);_(@_)`, 44: `_("$"* #,##0.00_);_("$"* \(#,##0.00\);_("$"* "-"??_);_(@_)`,
	45: "mm:ss", 46: "[h]:mm:ss", 47: "mm:ss.0", 48: "##0.0E+0", 49: "@"}

// general formats a number as Excel does without a format.
func general(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return ""
	}
	a := math.Abs(v)
	if a != 0 && (a >= 1e11 || a < 1e-9) {
		s := strconv.FormatFloat(v, 'E', -1, 64)
		if m, e, ok := strings.Cut(s, "E"); ok && len(m) > 7 {
			x, _ := strconv.ParseFloat(m, 64)
			return strconv.FormatFloat(x, 'f', 5, 64) + "E" + e
		}
		return s
	}
	digits := 9
	if a >= 1 {
		digits = max(0, 10-int(math.Floor(math.Log10(a)))-1)
	}
	s := strconv.FormatFloat(v, 'f', digits, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	if s == "-0" {
		s = "0"
	}
	return s
}

type token struct {
	kind byte // 'l' literal, 'd' digits, 't' date part, '@', '%', 'g' General, '*' fill
	s    string
}

type section struct {
	tokens []token
	color  string
	cond   string
	condV  float64
	date   bool
	ampm   bool
}

var formatColors = map[string]string{"black": "#000", "red": "#f00", "green": "#0f0", "blue": "#00f", "yellow": "#ff0", "magenta": "#f0f", "cyan": "#0ff", "white": "#fff"}

func parseFormat(code string) []section {
	out := []section{{}}
	cur := func() *section { return &out[len(out)-1] }
	add := func(k byte, s string) {
		t := cur().tokens
		if k == 'l' && len(t) > 0 && t[len(t)-1].kind == 'l' {
			t[len(t)-1].s += s
			return
		}
		cur().tokens = append(t, token{k, s})
	}
	r := []rune(code)
	for i := 0; i < len(r); i++ {
		c := r[i]
		switch {
		case c == ';':
			out = append(out, section{})
		case c == '"':
			j := i + 1
			for j < len(r) && r[j] != '"' {
				j++
			}
			add('l', string(r[i+1:min(j, len(r))]))
			i = j
		case c == '\\':
			if i++; i < len(r) {
				add('l', string(r[i]))
			}
		case c == '_':
			i++
			add('l', " ")
		case c == '*':
			i++
			add('*', "")
		case c == '[':
			j := i + 1
			for j < len(r) && r[j] != ']' {
				j++
			}
			b := string(r[i+1 : min(j, len(r))])
			i = j
			l := strings.ToLower(b)
			switch {
			case formatColors[l] != "":
				cur().color = formatColors[l]
			case strings.HasPrefix(b, "$"):
				s, _, _ := strings.Cut(b[1:], "-")
				add('l', s)
			case b != "" && strings.ContainsRune("<>=", rune(b[0])):
				op := strings.TrimRight(b, "0123456789.-+")
				cur().cond, cur().condV = op, number(b[len(op):], 0)
			case strings.Trim(l, "h") == "" || strings.Trim(l, "m") == "" || strings.Trim(l, "s") == "":
				cur().date = true
				add('t', "["+l+"]")
			}
		case c == '0' || c == '#' || c == '?':
			j := i
			for j < len(r) && strings.ContainsRune("0#?.,", r[j]) {
				j++
			}
			add('d', string(r[i:j]))
			i = j - 1
		case c == '.' && i+1 < len(r) && strings.ContainsRune("0#?", r[i+1]):
			j := i + 1
			for j < len(r) && strings.ContainsRune("0#?", r[j]) {
				j++
			}
			add('d', string(r[i:j]))
			i = j - 1
		case c == '%':
			add('%', "%")
		case c == '@':
			add('@', "")
		case (c == 'E' || c == 'e') && i+1 < len(r) && (r[i+1] == '+' || r[i+1] == '-'):
			j := i + 2
			for j < len(r) && r[j] == '0' {
				j++
			}
			add('E', string(r[i:j]))
			i = j - 1
		case strings.HasPrefix(strings.ToLower(string(r[i:min(len(r), i+7)])), "general"):
			add('g', "")
			i += 6
		case strings.HasPrefix(strings.ToUpper(string(r[i:min(len(r), i+5)])), "AM/PM"):
			cur().ampm, cur().date = true, true
			add('t', "ampm")
			i += 4
		case strings.HasPrefix(strings.ToUpper(string(r[i:min(len(r), i+3)])), "A/P"):
			cur().ampm, cur().date = true, true
			add('t', "ap")
			i += 2
		case strings.ContainsRune("yYmMdDhHsS", c):
			j := i
			for j < len(r) && unicode.ToLower(r[j]) == unicode.ToLower(c) {
				j++
			}
			cur().date = true
			add('t', strings.ToLower(string(r[i:j])))
			i = j - 1
		default:
			add('l', string(c))
		}
	}
	return out
}

func isDate(code string) bool {
	for _, s := range parseFormat(code) {
		if s.date {
			return true
		}
	}
	return false
}

// formatNumber formats a number by a format code and returns the color the
// code gives it.
func formatNumber(v float64, code string, epoch1904 bool) (text, color string) {
	if code == "" || strings.EqualFold(code, "general") {
		return general(v), ""
	}
	all := parseFormat(code)
	pick, abs := 0, false
	switch {
	case all[0].cond != "":
		pick = -1
		for i, s := range all {
			if s.cond == "" || compare(v, s.cond, s.condV) {
				pick = i
				break
			}
		}
		if pick < 0 {
			return strings.Repeat("#", 8), ""
		}
	case len(all) >= 2 && v < 0:
		pick, abs = 1, true
	case len(all) >= 3 && v == 0:
		pick = 2
	}
	s := all[pick]
	if len(s.tokens) == 0 {
		return "", s.color
	}
	if s.date {
		if v < 0 || v > 2958466 {
			return strings.Repeat("#", 8), s.color
		}
		return formatDate(v, s, epoch1904), s.color
	}
	neg := v < 0 && !abs
	return formatDigits(math.Abs(v), neg, s), s.color
}

func compare(v float64, op string, x float64) bool {
	switch op {
	case "<":
		return v < x
	case "<=":
		return v <= x
	case ">":
		return v > x
	case ">=":
		return v >= x
	case "=":
		return v == x
	case "<>":
		return v != x
	}
	return false
}

func formatDigits(v float64, neg bool, s section) string {
	// what all digit places together say
	places, exp, frac := "", "", -1
	for i, t := range s.tokens {
		switch t.kind {
		case 'd':
			if frac < 0 {
				places += t.s
			}
		case '%':
			v *= 100
		case 'E':
			exp = t.s
		case 'l':
			if strings.TrimSpace(t.s) == "/" && i > 0 && i+1 < len(s.tokens) {
				frac = i
			}
		}
	}
	if frac > 0 {
		return formatFraction(v, neg, s, frac)
	}
	whole, dec, point := strings.Cut(places, ".")
	for strings.HasSuffix(whole, ",") && !point || point && strings.HasSuffix(whole, ",") {
		v /= 1000
		whole = strings.TrimSuffix(whole, ",")
	}
	for strings.HasSuffix(dec, ",") {
		v /= 1000
		dec = strings.TrimSuffix(dec, ",")
	}
	group := strings.Contains(whole, ",")
	whole = strings.ReplaceAll(whole, ",", "")
	e := 0
	if exp != "" {
		if v != 0 {
			e = int(math.Floor(math.Log10(v)))
		}
		if n := len(whole); n > 1 {
			e = int(math.Floor(float64(e)/float64(n))) * n
		}
		v /= math.Pow(10, float64(e))
		if k := math.Pow(10, float64(len(dec))); math.Round(v*k)/k >= math.Pow(10, float64(max(1, len(whole)))) {
			v, e = v/10, e+1
		}
	}
	// (round as the decimal digits read, not as the binary number is)
	if a, err := strconv.ParseFloat(strconv.FormatFloat(v, 'g', 15, 64), 64); err == nil {
		v = a
	}
	digits := strconv.FormatFloat(roundHalfUp(v, len(dec)), 'f', len(dec), 64)
	in, out, _ := strings.Cut(digits, ".")
	if in == "0" {
		in = ""
	}
	need := strings.Count(whole, "0")
	for len(in) < need {
		in = "0" + in
	}
	if group {
		for i := len(in) - 3; i > 0; i -= 3 {
			in = in[:i] + "," + in[i:]
		}
	}
	for pad := strings.Count(whole, "?") + need - len(in); pad > 0 && strings.Contains(whole, "?"); pad-- {
		in = " " + in
	}
	for i := len(dec) - 1; i >= 0 && i < len(out) && dec[i] != '0' && out[i] == '0'; i-- {
		if dec[i] == '?' {
			break
		}
		out = out[:i]
	}
	if neg && strings.Trim(in+out, "0, ") == "" {
		neg = false
	}
	var b strings.Builder
	done := false
	if neg {
		b.WriteByte('-')
	}
	// digits go where the first places are; the literals between places
	// (phone numbers) split them
	split := 0
	for _, t := range s.tokens {
		if t.kind == 'd' {
			split++
		}
	}
	if split > 1 && !point && !group && exp == "" {
		rest := in
		var parts []string
		for i := len(s.tokens) - 1; i >= 0; i-- {
			t := s.tokens[i]
			switch t.kind {
			case 'd':
				n := len(t.s)
				if split--; split == 0 {
					n = len(rest)
				}
				n = min(n, len(rest))
				parts = append(parts, rest[len(rest)-n:])
				rest = rest[:len(rest)-n]
			case 'l', '%':
				parts = append(parts, t.s)
			}
		}
		for i := len(parts) - 1; i >= 0; i-- {
			b.WriteString(parts[i])
		}
		return b.String()
	}
	for _, t := range s.tokens {
		switch t.kind {
		case 'd':
			if done {
				continue
			}
			done = true
			b.WriteString(in)
			if point {
				b.WriteByte('.')
				b.WriteString(out)
			}
		case 'E':
			b.WriteByte('E')
			if e < 0 {
				b.WriteByte('-')
			} else if strings.Contains(t.s, "+") {
				b.WriteByte('+')
			}
			d := strconv.Itoa(max(e, -e))
			for len(d) < len(t.s)-2 {
				d = "0" + d
			}
			b.WriteString(d)
		case 'g':
			b.WriteString(general(v))
		case 'l', '%':
			b.WriteString(t.s)
		}
	}
	return b.String()
}

func roundHalfUp(v float64, places int) float64 {
	k := math.Pow(10, float64(places))
	if v*k > 1e15 {
		return v
	}
	return math.Floor(v*k+0.5+1e-9) / k
}

func formatFraction(v float64, neg bool, s section, slash int) string {
	den := s.tokens[slash+1].s
	hasWhole := false
	for _, t := range s.tokens[:slash-1] {
		hasWhole = hasWhole || t.kind == 'd'
	}
	whole := 0.0
	if hasWhole {
		whole = math.Floor(v)
		v -= whole
	}
	n, d := 0, 1
	if fixed, err := strconv.Atoi(den); err == nil && fixed > 0 {
		d = fixed
		n = int(math.Round(v * float64(d)))
	} else {
		best := math.Inf(1)
		for q := 1; q < int(math.Pow(10, float64(min(3, len(den))))); q++ {
			p := math.Round(v * float64(q))
			if e := math.Abs(v - p/float64(q)); e < best-1e-12 {
				best, n, d = e, int(p), q
			}
		}
	}
	if hasWhole && n == d {
		whole, n = whole+1, 0
	}
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	if hasWhole && (whole != 0 || n == 0) {
		b.WriteString(strconv.FormatFloat(whole, 'f', 0, 64))
		if n != 0 {
			b.WriteByte(' ')
		}
	}
	if n != 0 || !hasWhole {
		b.WriteString(strconv.Itoa(n) + "/" + strconv.Itoa(d))
	}
	return b.String()
}

func formatDate(v float64, s section, epoch1904 bool) string {
	days := math.Floor(v)
	places := 0
	for i, t := range s.tokens {
		if t.kind == 'd' && strings.HasPrefix(t.s, ".") && i > 0 {
			places = len(t.s) - 1
		}
	}
	unit := math.Pow(10, float64(places))
	secs := math.Round((v-days)*86400*unit) / unit
	if secs >= 86400 {
		days, secs = days+1, 0
	}
	base := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	if epoch1904 {
		base = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
	} else if days < 60 {
		days++ // Excel has a February 29, 1900
	}
	t := base.AddDate(0, 0, int(days))
	day := t.Day()
	if days == 60 && !epoch1904 {
		day = 29
	}
	h, m, sec := int(secs)/3600, int(secs)/60%60, int(secs)%60
	pad := func(n, w int) string {
		d := strconv.Itoa(n)
		for len(d) < w {
			d = "0" + d
		}
		return d
	}
	var b strings.Builder
	for i, k := range s.tokens {
		if k.kind == 'l' {
			b.WriteString(k.s)
		}
		if k.kind == 'd' && strings.HasPrefix(k.s, ".") {
			d := strconv.FormatFloat(secs-math.Floor(secs), 'f', places, 64)
			b.WriteString(strings.TrimPrefix(d, "0"))
		}
		if k.kind != 't' {
			continue
		}
		switch n := len(k.s); k.s[0] {
		case 'y':
			if n <= 2 {
				b.WriteString(pad(t.Year()%100, 2))
			} else {
				b.WriteString(pad(t.Year(), 4))
			}
		case 'd':
			switch n {
			case 1, 2:
				b.WriteString(pad(day, n))
			case 3:
				b.WriteString(t.Format("Mon"))
			default:
				b.WriteString(t.Format("Monday"))
			}
		case 'h':
			x := h
			if s.ampm {
				if x = h % 12; x == 0 {
					x = 12
				}
			}
			b.WriteString(pad(x, min(n, 2)))
		case 's':
			b.WriteString(pad(sec, min(n, 2)))
		case 'm':
			if minutes(s.tokens, i) && n <= 2 {
				b.WriteString(pad(m, n))
				continue
			}
			switch n {
			case 1, 2:
				b.WriteString(pad(int(t.Month()), n))
			case 3:
				b.WriteString(t.Format("Jan"))
			case 5:
				b.WriteString(t.Format("Jan")[:1])
			default:
				b.WriteString(t.Format("January"))
			}
		case 'a':
			x := "AM"
			if h >= 12 {
				x = "PM"
			}
			if k.s == "ap" {
				x = x[:1]
			}
			b.WriteString(x)
		case '[':
			total := int(math.Round(v * 86400))
			x := map[byte]int{'h': total / 3600, 'm': total / 60, 's': total}[k.s[1]]
			b.WriteString(pad(x, n-2))
		}
	}
	return b.String()
}

// minutes reports whether an m is minutes: after hours or before seconds.
func minutes(t []token, i int) bool {
	for j := i - 1; j >= 0; j-- {
		if t[j].kind == 't' {
			if t[j].s[0] == 'h' || strings.HasPrefix(t[j].s, "[h") {
				return true
			}
			break
		}
	}
	for j := i + 1; j < len(t); j++ {
		if t[j].kind == 't' {
			return t[j].s[0] == 's'
		}
	}
	return false
}

// formatText formats text: codes have a fourth section for it.
func formatText(s, code string) string {
	all := parseFormat(code)
	var sec *section
	if len(all) >= 4 {
		sec = &all[3]
	} else if len(all) == 1 {
		for _, t := range all[0].tokens {
			if t.kind == '@' {
				sec = &all[0]
			}
		}
	}
	if sec == nil {
		return s
	}
	var b strings.Builder
	for _, t := range sec.tokens {
		switch t.kind {
		case '@':
			b.WriteString(s)
		case 'l':
			b.WriteString(t.s)
		}
	}
	return b.String()
}
