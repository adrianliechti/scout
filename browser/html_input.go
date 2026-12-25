package browser

// <input> value conversions (number, date, month, week, time,
// datetime-local, range), value sanitization, steps and the type-specific
// validity checks.

import (
	"fmt"
	"image/color"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

var validFloatRe = regexp.MustCompile(`^-?(?:\d+(?:\.\d+)?|\.\d+)(?:[eE][+-]?\d+)?$`)

// parseValidFloat implements "rules for parsing floating-point number
// values" on a valid floating-point number string.
func parseValidFloat(s string) (float64, bool) {
	if !validFloatRe.MatchString(s) {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

// stepTypes are the input types the min, max and step attributes apply to.
func numericInput(t string) bool {
	switch t {
	case "date", "month", "week", "time", "datetime-local", "number", "range":
		return true
	}
	return false
}

func dateInput(t string) bool {
	switch t {
	case "date", "month", "week", "time":
		return true
	}
	return false
}

const msPerDay = 86400000

func validDate(y, m, d int) bool {
	if y < 1 || m < 1 || m > 12 || d < 1 {
		return false
	}
	return d <= time.Date(y, time.Month(m)+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func atoiDigits(s string, minLen, maxLen int) (int, bool) {
	if len(s) < minLen || (maxLen > 0 && len(s) > maxLen) {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.Atoi(s)
	return v, err == nil
}

func parseDateParts(s string) (y, m, d int, ok bool) {
	parts := strings.Split(s, "-")
	if len(parts) != 3 {
		return
	}
	var ok1, ok2, ok3 bool
	y, ok1 = atoiDigits(parts[0], 4, 0)
	m, ok2 = atoiDigits(parts[1], 2, 2)
	d, ok3 = atoiDigits(parts[2], 2, 2)
	ok = ok1 && ok2 && ok3 && validDate(y, m, d)
	return
}

// parseTimeMS parses a valid time string to milliseconds after midnight.
func parseTimeMS(s string) (float64, bool) {
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}
	h, ok1 := atoiDigits(parts[0], 2, 2)
	mi, ok2 := atoiDigits(parts[1], 2, 2)
	if !ok1 || !ok2 || h > 23 || mi > 59 {
		return 0, false
	}
	ms := float64(h*3600000 + mi*60000)
	if len(parts) == 3 {
		sec, frac, hasFrac := strings.Cut(parts[2], ".")
		sv, ok := atoiDigits(sec, 2, 2)
		if !ok || sv > 59 {
			return 0, false
		}
		ms += float64(sv * 1000)
		if hasFrac {
			fv, ok := atoiDigits(frac, 1, 3)
			if !ok {
				return 0, false
			}
			for i := len(frac); i < 3; i++ {
				fv *= 10
			}
			ms += float64(fv)
		}
	}
	return ms, true
}

func daysFromCivil(y, m, d int) float64 {
	return float64(time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

// weeksInYear returns 52 or 53 (ISO 8601).
func weeksInYear(y int) int {
	_, w := time.Date(y, 12, 28, 0, 0, 0, 0, time.UTC).ISOWeek()
	return w
}

// inputToNumber converts a value string to a number for type t.
func inputToNumber(t, s string) (float64, bool) {
	switch t {
	case "number", "range":
		return parseValidFloat(s)
	case "date":
		y, m, d, ok := parseDateParts(s)
		if !ok {
			return 0, false
		}
		return daysFromCivil(y, m, d) * msPerDay, true
	case "month":
		ys, ms, ok := strings.Cut(s, "-")
		if !ok {
			return 0, false
		}
		y, ok1 := atoiDigits(ys, 4, 0)
		m, ok2 := atoiDigits(ms, 2, 2)
		if !ok1 || !ok2 || y < 1 || m < 1 || m > 12 {
			return 0, false
		}
		return float64((y-1970)*12 + m - 1), true
	case "week":
		ys, ws, ok := strings.Cut(s, "-W")
		if !ok {
			return 0, false
		}
		y, ok1 := atoiDigits(ys, 4, 0)
		w, ok2 := atoiDigits(ws, 2, 2)
		if !ok1 || !ok2 || y < 1 || w < 1 || w > weeksInYear(y) {
			return 0, false
		}
		// Monday of ISO week 1: the week with January 4th.
		jan4 := time.Date(y, 1, 4, 0, 0, 0, 0, time.UTC)
		wd := (int(jan4.Weekday()) + 6) % 7
		monday := jan4.AddDate(0, 0, -wd+(w-1)*7)
		return float64(monday.Unix()) * 1000, true
	case "time":
		return parseTimeMS(s)
	case "datetime-local":
		i := strings.IndexAny(s, "T ")
		if i < 0 {
			return 0, false
		}
		y, m, d, ok := parseDateParts(s[:i])
		if !ok {
			return 0, false
		}
		tm, ok := parseTimeMS(s[i+1:])
		if !ok {
			return 0, false
		}
		return daysFromCivil(y, m, d)*msPerDay + tm, true
	}
	return 0, false
}

func pad(v, n int) string {
	s := strconv.Itoa(v)
	for len(s) < n {
		s = "0" + s
	}
	return s
}

func formatTimeMS(ms int64) string {
	h, mi, sec, frac := ms/3600000, ms/60000%60, ms/1000%60, ms%1000
	s := pad(int(h), 2) + ":" + pad(int(mi), 2)
	if sec != 0 || frac != 0 {
		s += ":" + pad(int(sec), 2)
		if frac != 0 {
			s += "." + pad(int(frac), 3)
		}
	}
	return s
}

func formatDate(t time.Time) string {
	return pad(t.Year(), 4) + "-" + pad(int(t.Month()), 2) + "-" + pad(t.Day(), 2)
}

// numberToInput converts a number to a value string for type t.
func (c *Context) numberToInput(t string, f float64) string {
	switch t {
	case "number", "range":
		return c.jsNumber(f)
	case "date":
		return formatDate(time.UnixMilli(int64(math.Floor(f))).UTC())
	case "month":
		m := int(math.Floor(f))
		y := 1970 + floorDiv(m, 12)
		return pad(y, 4) + "-" + pad(m-floorDiv(m, 12)*12+1, 2)
	case "week":
		y, w := time.UnixMilli(int64(math.Floor(f))).UTC().ISOWeek()
		return pad(y, 4) + "-W" + pad(w, 2)
	case "time":
		ms := int64(math.Round(f)) % msPerDay
		if ms < 0 {
			ms += msPerDay
		}
		return formatTimeMS(ms)
	case "datetime-local":
		ms := int64(math.Round(f))
		day := floorDiv64(ms, msPerDay)
		s := formatTimeMS(ms - day*msPerDay)
		if ms%1000 != 0 {
			s = strings.TrimRight(s, "0") // (a time keeps them, as in Chrome)
		}
		return formatDate(time.Unix(day*86400, 0).UTC()) + "T" + s
	}
	return ""
}

func floorDiv(a, b int) int {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}

func floorDiv64(a, b int64) int64 {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}

// setNumber sets the value of an input to a number, a time as precisely as
// its step is.
func (c *Context) setNumber(n *html.Node, t string, f float64) {
	v := c.numberToInput(t, f)
	if si := c.inputSteps(n, t); t == "time" && !si.any {
		step := math.Round(si.step)
		if math.Mod(step, 60000) != 0 && len(v) == 5 {
			v += ":00"
		}
		if math.Mod(step, 1000) != 0 && len(v) == 8 {
			v += ".000"
		}
	}
	c.setControlValue(n, v)
}

// jsNumber formats f as JavaScript's Number::toString does.
func (c *Context) jsNumber(f float64) string { return toStr(js.Number(f)) }

// stepInfo is the allowed value step of an input with the step scale
// factor applied, its step base, and its minimum and maximum.
type stepInfo struct {
	step           float64
	any            bool
	base           float64
	min, max       float64
	hasMin, hasMax bool
}

func (c *Context) inputSteps(n *html.Node, t string) stepInfo {
	var si stepInfo
	def, scale := 1.0, 1.0
	switch t {
	case "date":
		scale = msPerDay
	case "week":
		scale = 7 * msPerDay
	case "time", "datetime-local":
		def, scale = 60, 1000
	}
	si.step = def * scale
	if v, ok := getAttr(n, "step"); ok {
		if strings.EqualFold(strings.TrimSpace(v), "any") {
			si.any = true
		} else if f, ok := parseHTMLFloat(v); ok && f > 0 {
			if t == "date" || t == "month" || t == "week" {
				f = max(1, math.Round(f))
			}
			si.step = f * scale
		}
	}
	si.min, si.hasMin = inputToNumber(t, attr(n, "min"))
	si.max, si.hasMax = inputToNumber(t, attr(n, "max"))
	if t == "range" {
		if !si.hasMin {
			si.min, si.hasMin = 0, true
		}
		if !si.hasMax {
			si.max, si.hasMax = 100, true
		}
		if si.max < si.min {
			si.max = si.min
		}
	}
	switch {
	case si.hasMin && hasAttr(n, "min"):
		si.base = si.min
	default:
		if v, ok := inputToNumber(t, attr(n, "value")); ok {
			si.base = v
		} else if t == "week" {
			si.base = -259200000
		} else if t == "range" {
			si.base = si.min
		}
	}
	return si
}

// decimals returns the number of decimal digits of f.
func (c *Context) decimals(f float64) int {
	s := strconv.FormatFloat(f, 'f', -1, 64)
	if i := strings.IndexByte(s, '.'); i >= 0 {
		return min(len(s)-i-1, 15)
	}
	return 0
}

// ladder does step arithmetic in scaled integers so that decimal steps
// give exact results.
type ladder struct {
	scale   float64
	s, b    int64
	exact   bool
	si      stepInfo
	context *Context
}

func (c *Context) newLadder(si stepInfo, vals ...float64) ladder {
	d := max(c.decimals(si.step), c.decimals(si.base))
	if si.hasMin {
		d = max(d, c.decimals(si.min))
	}
	if si.hasMax {
		d = max(d, c.decimals(si.max))
	}
	for _, v := range vals {
		d = max(d, c.decimals(v))
	}
	l := ladder{scale: math.Pow(10, float64(d)), si: si, context: c, exact: true}
	for _, v := range append([]float64{si.step, si.base, si.min, si.max}, vals...) {
		if math.Abs(v*l.scale) > 1<<52 {
			l.exact = false
		}
	}
	l.s, l.b = l.int(si.step), l.int(si.base)
	if l.s == 0 {
		l.exact = false
	}
	return l
}

func (l ladder) int(f float64) int64 { return int64(math.Round(f * l.scale)) }
func (l ladder) float(i int64) float64 {
	return math.Round(float64(i)) / l.scale
}

// onLadder reports whether v - base is an integral multiple of the step.
func (l ladder) onLadder(v float64) bool {
	if !l.exact {
		q := (v - l.si.base) / l.si.step
		return math.Abs(q-math.Round(q)) < 1e-9
	}
	return (l.int(v)-l.b)%l.s == 0
}

// rung returns base + k*step for the k from floor (dir < 0), ceil (dir >
// 0) or round-half-up (dir == 0) of (v - base) / step.
func (l ladder) rung(v float64, dir int) float64 {
	if !l.exact {
		q := (v - l.si.base) / l.si.step
		switch {
		case dir < 0:
			q = math.Floor(q)
		case dir > 0:
			q = math.Ceil(q)
		default:
			q = math.Floor(q + 0.5)
		}
		return l.si.base + q*l.si.step
	}
	d := l.int(v) - l.b
	var k int64
	switch {
	case dir < 0:
		k = floorDiv64(d, l.s)
	case dir > 0:
		k = -floorDiv64(-d, l.s)
	default:
		k = floorDiv64(2*d+l.s, 2*l.s)
	}
	return l.float(l.b + k*l.s)
}

// add returns v + k steps.
func (l ladder) add(v, k float64) float64 {
	if !l.exact || math.Abs(k*float64(l.s)) > 1<<52 {
		return v + k*l.si.step
	}
	return l.float(l.int(v) + int64(k)*l.s)
}

// stripInputNewlines keeps the common single-line value allocation-free.
func stripInputNewlines(v string) string {
	return strings.ReplaceAll(strings.ReplaceAll(v, "\r", ""), "\n", "")
}

// sanitize implements the value sanitization algorithm of input type t.
func (c *Context) sanitize(n *html.Node, t, v string) string {
	switch t {
	case "text", "search", "tel", "password":
		return stripInputNewlines(v)
	case "url":
		return strings.Trim(stripInputNewlines(v), "\t\n\f\r ")
	case "email":
		v = stripInputNewlines(v)
		if hasAttr(n, "multiple") {
			parts := strings.Split(v, ",")
			for i, p := range parts {
				parts[i] = emailASCII(strings.Trim(p, "\t\n\f\r "))
			}
			return strings.Join(parts, ",")
		}
		return emailASCII(strings.Trim(v, "\t\n\f\r "))
	case "number":
		if _, ok := parseValidFloat(v); !ok {
			return ""
		}
	case "date", "month", "week", "time":
		if _, ok := inputToNumber(t, v); !ok {
			return ""
		}
	case "datetime-local":
		f, ok := inputToNumber(t, v)
		if !ok {
			return ""
		}
		return c.numberToInput(t, f)
	case "color":
		// any CSS color, as Chrome takes it, in sRGB hex without alpha
		if c, ok := cssParseColorNRGBA(v, color.NRGBA{A: 255}); ok {
			return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
		}
		return "#000000"
	case "range":
		return c.sanitizeRange(n, v)
	}
	return v
}

func (c *Context) sanitizeRange(n *html.Node, v string) string {
	si := c.inputSteps(n, "range")
	f, ok := parseValidFloat(v)
	changed := !ok
	if !ok {
		f = si.min + (si.max-si.min)/2
	}
	if f < si.min {
		f, changed = si.min, true
	}
	if f > si.max {
		f, changed = si.max, true
	}
	if !si.any {
		l := c.newLadder(si, f)
		if !l.onLadder(f) {
			r := l.rung(f, 0)
			if r > si.max {
				r = l.rung(si.max, -1)
			}
			if r < si.min {
				r = l.rung(si.min, 1)
			}
			f, changed = r, true
		}
	}
	if !changed {
		return v
	}
	return c.jsNumber(f)
}

// stepInput implements stepUp() and stepDown().
func (c *Context) stepInput(n *html.Node, dir float64, nv js.Value) {
	t := inputType(n)
	if !numericInput(t) {
		c.throwDOM("InvalidStateError", "This form element is not steppable.")
	}
	si := c.inputSteps(n, t)
	if si.any {
		c.throwDOM("InvalidStateError", "This form element does not have an allowed value step.")
	}
	k := 1.0
	if !nv.IsUndefined() {
		k = float64(toInt32(nv))
	}
	// stepDown(n) is stepUp(-n), negated without overflow (as Blink does).
	if count := dir * k; count != 0 {
		dir, k = math.Copysign(1, count), math.Abs(count)
	}
	value, ok := inputToNumber(t, c.controlValue(n))
	if !ok {
		value = 0
	}
	if v, ok := c.stepped(n, si, value, dir, k); ok {
		c.setNumber(n, t, v)
	}
}

// stepped returns a value k steps up or down (dir) from another; not ok
// when there is none.
func (c *Context) stepped(n *html.Node, si stepInfo, value, dir, k float64) (v float64, ok bool) {
	if si.hasMin && si.hasMax && si.min > si.max {
		return 0, false
	}
	l := c.newLadder(si, value)
	if si.hasMin && si.hasMax && l.rung(si.min, 1) > si.max {
		return 0, false
	}
	before := value
	if !l.onLadder(value) {
		// Snapping to the next rung counts as the first step (as Blink does).
		value = l.rung(value, int(dir))
		if k > 1 {
			value = l.add(value, dir*(k-1))
		}
	} else {
		value = l.add(value, dir*k)
	}
	if si.hasMin && value < si.min {
		value = l.rung(si.min, 1)
	}
	if si.hasMax && value > si.max {
		value = l.rung(si.max, -1)
	}
	if (dir < 0 && value > before) || (dir > 0 && value < before) {
		return 0, false
	}
	return value, true
}

// inputValidity computes the validity flags of an input.
func (c *Context) inputValidity(n *html.Node, v *validity) {
	t := inputType(n)
	val := c.controlValue(n)
	mutable := !c.isDisabled(n) && !hasAttr(n, "readonly")
	required := hasAttr(n, "required")
	switch t {
	case "checkbox":
		v.valueMissing = required && !c.isChecked(n)
	case "radio":
		if required || anyRequired(c.radioGroup(n)) {
			checked := false
			for _, o := range c.radioGroup(n) {
				if c.isChecked(o) {
					checked = true
				}
			}
			v.valueMissing = !checked // (disabled: not validated, still missing)
		}
	case "file":
		v.valueMissing = required && c.hstate().files.get(n).count == 0
	case "hidden", "range", "color", "submit", "image", "reset", "button":
	default:
		v.valueMissing = required && mutable && val == ""
	}
	if val == "" {
		v.badInput = t == "number" && c.fieldText(n) != "" || isDateType(t) && c.dateBad(n)
		return
	}
	switch t {
	case "email":
		parts := []string{val}
		if hasAttr(n, "multiple") {
			parts = strings.Split(val, ",")
		}
		for _, p := range parts {
			if !emailRe.MatchString(p) {
				v.typeMismatch = true
			}
		}
	case "url":
		if _, err := whatwgParse(val, nil); err != nil {
			v.typeMismatch = true
		}
	}
	if p, ok := getAttr(n, "pattern"); ok {
		switch t {
		case "text", "search", "tel", "url", "email", "password":
			if c.patternValid(p) {
				vals := []string{val}
				if t == "email" && hasAttr(n, "multiple") {
					vals = strings.Split(val, ",")
				}
				for _, s := range vals {
					if !c.patternMatches(p, s) {
						v.patternMismatch = true
					}
				}
			}
		}
	}
	if c.userValidity.get(n) {
		if ml, ok := parseHTMLNonNegInt(attr(n, "maxlength")); ok && int64(utf16Len(val)) > ml {
			v.tooLong = true
		}
		if ml, ok := parseHTMLNonNegInt(attr(n, "minlength")); ok && int64(utf16Len(val)) < ml {
			v.tooShort = true
		}
	}
	if !numericInput(t) {
		return
	}
	f, ok := inputToNumber(t, val)
	if !ok {
		return
	}
	si := c.inputSteps(n, t)
	if t == "time" && si.hasMin && si.hasMax && si.min > si.max {
		// A reversed range wraps past midnight.
		if f > si.max && f < si.min {
			v.rangeUnderflow, v.rangeOverflow = true, true
		}
	} else {
		v.rangeUnderflow = si.hasMin && f < si.min
		v.rangeOverflow = si.hasMax && f > si.max
	}
	if !si.any && !c.newLadder(si, f).onLadder(f) {
		v.stepMismatch = true
	}
}

// patternValid reports whether a pattern attribute compiles with the v
// flag (an invalid pattern is ignored).
// patternValid reports whether a pattern compiles with the v flag (an
// invalid one is ignored: no pattern mismatch).
func (c *Context) patternValid(p string) bool {
	re := jsGet(c.realm().Global(), "RegExp")
	if _, err := jsConstruct(re, js.Str(p), js.Str("v")); err != nil {
		return false // (alone: a)(b escapes the group it is wrapped in)
	}
	_, err := jsConstruct(re, js.Str("^(?:"+p+")$"), js.Str("v"))
	return err == nil
}

// patternMatches matches a value against a pattern (with the v flag).
// Patterns without escapes or classes, where RE2 and the v flag agree,
// are matched in linear time (a backtracking engine can take exponential
// time on nested quantifiers); the others use the script engine.
func (c *Context) patternMatches(p, s string) bool {
	if !strings.ContainsAny(p, `\[`) {
		if re, err := regexp.Compile(`^(?:` + p + `)$`); err == nil {
			return re.MatchString(s)
		}
	}
	return c.jsRegexMatch("^(?:"+p+")$", s)
}

func (c *Context) installInputValueAs(input *class) {
	vm := c.realm()
	input.accessor("valueAsNumber", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		t := inputType(n)
		if !numericInput(t) {
			return js.Number(math.NaN()), nil
		}
		if f, ok := inputToNumber(t, c.controlValue(n)); ok {
			return js.Number(f), nil
		}
		return js.Number(math.NaN()), nil
	}, func(this js.Value, v js.Value) error {
		n := c.thisElement(this)
		t := inputType(n)
		f := toNum(v)
		if math.IsInf(f, 0) {
			return js.TypeError("Failed to set the 'valueAsNumber' property on 'HTMLInputElement': The value provided is infinite.")
		}
		if !numericInput(t) {
			return js.DOMException("InvalidStateError", "This input element does not support Number values.")
		}
		if math.IsNaN(f) {
			c.setControlValue(n, "")
			return nil
		}
		c.setNumber(n, t, f)
		return nil
	})
	input.accessor("valueAsDate", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		t := inputType(n)
		if !dateInput(t) {
			return js.Null, nil
		}
		f, ok := inputToNumber(t, c.controlValue(n))
		if !ok {
			return js.Null, nil
		}
		if t == "month" {
			m := int(f)
			f = float64(time.Date(1970+floorDiv(m, 12), time.Month(m-floorDiv(m, 12)*12+1), 1, 0, 0, 0, 0, time.UTC).Unix()) * 1000
		}
		d, err := jsConstruct(jsGet(vm.Global(), "Date"), js.Number(f))
		if err != nil {
			return js.Null, nil
		}
		return d.Value(), nil
	}, func(this js.Value, v js.Value) error {
		n := c.thisElement(this)
		t := inputType(n)
		if !v.IsNull() {
			o, ok := asObj(v)
			if !ok || o.ClassName() != "Date" {
				return js.TypeError("Failed to set the 'valueAsDate' property on 'HTMLInputElement': The provided value is not a Date.")
			}
		}
		if !dateInput(t) {
			return js.DOMException("InvalidStateError", "This input element does not support Date values.")
		}
		if v.IsNull() {
			c.setControlValue(n, "")
			return nil
		}
		f := toNum(v)
		if math.IsNaN(f) {
			c.setControlValue(n, "")
			return nil
		}
		if t == "month" {
			tm := time.UnixMilli(int64(f)).UTC()
			f = float64((tm.Year()-1970)*12 + int(tm.Month()) - 1)
		}
		c.setNumber(n, t, f)
		return nil
	})
}

// emailASCII converts an email address's internationalized domain to its
// ASCII (punycode) form, as Chrome sanitizes an email input's value
// (test@exämle.com is test@xn--exmle-hra.com); others stay as they are.
func emailASCII(addr string) string {
	i := strings.LastIndexByte(addr, '@')
	if i < 0 {
		return addr
	}
	domain := addr[i+1:]
	for _, r := range domain {
		if r >= 0x80 {
			if d, err := domainToASCII(domain); err == nil {
				return addr[:i+1] + d
			}
			break
		}
	}
	return addr
}
