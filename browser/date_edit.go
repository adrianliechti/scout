package browser

import (
	"image/color"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
)

// Date and time inputs show their value as fields that the user edits one
// by one, as Blink's DateTimeEditElement does: a digit goes into the field
// with the focus and on to the next one once no other can follow, the
// arrow keys step it and move to the ones beside it, Backspace empties it,
// and Tab goes through them and to the button for the picker. The input
// has a value when its fields make a valid one.

// dateFieldKind is what a field holds.
type dateFieldKind uint8

const (
	dateLiteral dateFieldKind = iota // the text between two
	dateMonth
	dateDay
	dateYear
	dateHour // 1 to 12
	dateMinute
	dateSecond
	dateMilli
	datePeriod    // 0 AM, 1 PM
	dateMonthName // 0 January
	dateWeek
)

type dateField struct {
	kind   dateFieldKind
	text   string // of a literal; a field's while it is empty
	value  int
	has    bool
	lo, hi int // what the arrow keys step through
	// steps start at base
	step, base int
	first      int    // the value ArrowUp gives an empty field,
	last       int    // and ArrowDown
	typed      string // the digits typed since the field got the focus
}

// dateKey is what the fields were made for: they are made anew, with the
// input's value, when another script, the user's picker or a form's reset
// changes it.
type dateKey struct{ typ, value, min, max, step string }

type dateEdit struct {
	key    dateKey
	fields []dateField
	at     int  // the field with the focus, len(fields) for the button, -1: none
	all    bool // the text is selected (Ctrl+A)
}

func isDateInput(n *html.Node) bool { return isTag(n, "input") && isDateType(inputType(n)) }

func isDateType(t string) bool {
	switch t {
	case "date", "month", "week", "time", "datetime-local":
		return true
	}
	return false
}

// dateEditOf returns the fields of a date or time input: those the user
// is editing, or ones that show its value.
func (c *Context) dateEditOf(n *html.Node) *dateEdit {
	key := dateKey{inputType(n), c.controlValue(n), attr(n, "min"), attr(n, "max"), attr(n, "step")}
	e := c.hstate().dates.get(n)
	switch {
	case e == nil:
		return &dateEdit{key: key, fields: c.dateFields(n, key.typ, key.value), at: -1}
	case e.key == key:
		return e
	}
	// the field of the kind that has the focus keeps it
	kind := dateLiteral
	if e.at >= 0 && e.at < len(e.fields) {
		kind = e.fields[e.at].kind
	}
	button := e.at == len(e.fields)
	if e.fields = c.dateFields(n, key.typ, key.value); e.key.typ != key.typ {
		e.at = -1
	} else if button {
		e.at = len(e.fields)
	} else if e.at >= 0 {
		at := min(e.at, len(e.fields)-1)
		for i, f := range e.fields {
			if f.kind == kind {
				at = i
				break
			}
		}
		e.at = at
	}
	e.key, e.all = key, false
	return e
}

// dateReset has the fields of an input made anew though its value may be
// what it was (empty, with some fields filled in).
func (c *Context) dateReset(n *html.Node) {
	if e := c.hstate().dates.get(n); e != nil {
		e.key.step = "\x00"
	}
}

var (
	dateMonths  = []string{"January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"}
	datePeriods = []string{"AM", "PM"}

	// the texts a field has room for
	dateRooms = map[dateFieldKind][]string{
		dateMonth:     {"mm", "12"},
		dateDay:       {"dd", "31"},
		dateYear:      {"yyyy", "275760"},
		dateHour:      {"--", "12"},
		dateMinute:    {"--", "59"},
		dateSecond:    {"--", "59"},
		dateMilli:     {"---", "999"},
		datePeriod:    append([]string{"--"}, datePeriods...),
		dateMonthName: append([]string{"---------"}, dateMonths...),
		dateWeek:      {"--", "53"},
	}
)

// dateParts are the components of a valid value of a date or time input.
type dateParts struct {
	ok                      bool
	year, month, day, week  int
	hour, minute, sec, msec int
}

func dateValue(t, v string) (p dateParts) {
	f, ok := inputToNumber(t, v)
	if !ok {
		return p
	}
	p.ok = true
	switch t {
	case "month":
		m := int(f)
		p.year = 1970 + floorDiv(m, 12)
		p.month = m - floorDiv(m, 12)*12 + 1
		return p
	case "week":
		y, w, _ := strings.Cut(v, "-W")
		p.year, _ = strconv.Atoi(y)
		p.week, _ = strconv.Atoi(w)
		return p
	}
	ms := int64(math.Round(f))
	day := floorDiv64(ms, msPerDay)
	ms -= day * msPerDay
	if t != "time" {
		at := time.Unix(day*86400, 0).UTC()
		p.year, p.month, p.day = at.Year(), int(at.Month()), at.Day()
	}
	p.hour, p.minute, p.sec, p.msec = int(ms/3600000), int(ms/60000%60), int(ms/1000%60), int(ms%1000)
	return p
}

// dateFields makes the fields of an input for value v.
func (c *Context) dateFields(n *html.Node, t, v string) []dateField {
	val, lo, hi := dateValue(t, v), dateValue(t, attr(n, "min")), dateValue(t, attr(n, "max"))
	both := lo.ok && hi.ok
	si := c.inputSteps(n, t)
	step, base := math.Round(si.step), math.Abs(si.base)
	if si.any {
		step = 60000
	}
	field := func(kind dateFieldKind, value, from, to int) dateField {
		return dateField{kind: kind, text: dateRooms[kind][0], value: value, has: val.ok, lo: from, hi: to, first: from, last: to, step: 1}
	}
	text := func(s string) dateField { return dateField{text: s} }
	// timed is a field of a time, which goes by the input's step where
	// that divides the next larger unit
	timed := func(kind dateFieldKind, value, from, to int, unit, size float64) dateField {
		f, ms := field(kind, value, from, to), step
		if math.Mod(ms, size) == 0 {
			ms = size
		}
		if ms > 0 && math.Mod(size, ms) == 0 && math.Mod(ms, unit) == 0 {
			f.step, f.base = int(ms/unit), int(math.Mod(math.Floor(base/unit), size/unit))
		}
		return f
	}

	year := field(dateYear, val.year, 1, 275760)
	year.first, year.last = time.Now().Year(), time.Now().Year()
	if lo.ok {
		year.lo, year.first = lo.year, lo.year
	}
	if hi.ok {
		year.hi, year.last = hi.year, hi.year
	}
	if year.lo > year.hi {
		year.lo, year.hi, year.first, year.last = year.hi, year.lo, year.last, year.first
	}
	sameYear := both && lo.year == hi.year
	from, to := 1, 12
	if sameYear && lo.month <= hi.month {
		from, to = lo.month, hi.month
	}
	switch t {
	case "month":
		year.text = "----"
		return []dateField{field(dateMonthName, val.month-1, from-1, to-1), text(" "), year}
	case "week":
		from, to = 1, 53
		if sameYear && lo.week <= hi.week {
			from, to = lo.week, hi.week
		}
		year.text = "----"
		return []dateField{text("Week "), field(dateWeek, val.week, from, to), text(", "), year}
	}

	var out []dateField
	days := [2]int{1, 31}
	if t != "time" {
		if sameYear && lo.month == hi.month && lo.day <= hi.day {
			days = [2]int{lo.day, hi.day}
		}
		out = append(out, field(dateMonth, val.month, from, to), text("/"), field(dateDay, val.day, days[0], days[1]), text("/"), year)
		if t == "date" {
			return out
		}
		out = append(out, text(", "))
	}

	// the hours, and what is in one, that min and max leave
	hours, minutes, secs, msecs := [2]int{0, 23}, [2]int{0, 59}, [2]int{0, 59}, [2]int{0, 999}
	one := func(r [2]int) bool { return r[0] == r[1] }
	if both {
		if (t == "time" || one(days)) && lo.hour <= hi.hour {
			hours = [2]int{lo.hour, hi.hour}
		}
		if one(hours) && lo.minute <= hi.minute {
			minutes = [2]int{lo.minute, hi.minute}
		}
		if one(minutes) && lo.sec <= hi.sec {
			secs = [2]int{lo.sec, hi.sec}
		}
		if one(secs) && lo.msec <= hi.msec {
			msecs = [2]int{lo.msec, hi.msec}
		}
	}
	from, to = 1, 12
	if hours[1] < 12 {
		from, to = max(hours[0], 1), max(hours[1], 1)
	} else if hours[0] >= 12 {
		from, to = max(hours[0]-12, 1), max(hours[1]-12, 1)
	}
	hour, period := val.hour%12, val.hour/12
	if hour == 0 {
		hour = 12
	}
	out = append(out, timed(dateHour, hour, from, to, 3600000, 12*3600000), text(":"),
		timed(dateMinute, val.minute, minutes[0], minutes[1], 60000, 3600000))
	start := 0.0
	if si.hasMin {
		start = math.Abs(si.min)
	}
	milli := val.msec != 0 || math.Mod(start, 1000) != 0 || math.Mod(step, 1000) != 0
	if milli || val.sec != 0 || math.Mod(start, 60000) != 0 || math.Mod(step, 60000) != 0 {
		out = append(out, text(":"), timed(dateSecond, val.sec, secs[0], secs[1], 1000, 60000))
		if milli {
			out = append(out, text("."), timed(dateMilli, val.msec, msecs[0], msecs[1], 1, 1000))
		}
	}
	return append(out, text("\u202f"), field(datePeriod, period, 0, 1))
}

// digits is how many digits a field takes.
func (f *dateField) digits() int { return len(f.format(f.hi)) }

func (f *dateField) format(v int) string {
	switch f.kind {
	case dateYear:
		return pad(v, 4)
	case dateMilli:
		return pad(v, 3)
	case datePeriod:
		return datePeriods[v]
	case dateMonthName:
		return dateMonths[v]
	}
	return pad(v, 2)
}

func (f *dateField) shows() string {
	switch {
	case f.kind == dateLiteral:
		return f.text
	case f.has:
		return f.format(f.value)
	case f.typed != "":
		v, _ := strconv.Atoi(f.typed)
		return f.format(v)
	}
	return f.text
}

// limits are the least and the greatest value a field can have.
func (f *dateField) limits() (lo, hi int) {
	lo = 1
	switch f.kind {
	case dateMonth, dateHour:
		hi = 12
	case dateDay:
		hi = 31
	case dateYear:
		hi = 275760
	case dateWeek:
		hi = 53
	case dateMinute, dateSecond:
		lo, hi = 0, 59
	case dateMilli:
		lo, hi = 0, 999
	case datePeriod:
		lo, hi = 0, 1
	case dateMonthName:
		lo, hi = 0, 11
	}
	return lo, hi
}

// set gives a field a value, or the nearest one it can have.
func (f *dateField) set(v int) {
	lo, hi := f.limits()
	if f.kind == dateHour && v == 0 {
		v = 12
	}
	f.value, f.has = min(max(v, lo), hi), true
}

// round returns the step at v, or the next one in direction dir.
func (f *dateField) round(v, dir int) int {
	v -= f.base
	q := floorDiv(v, f.step)
	if dir > 0 && q*f.step != v {
		q++
	}
	return q*f.step + f.base
}

// stepped returns the value that ArrowUp (dir 1) or ArrowDown gives f.
func (f *dateField) stepped(dir int) int {
	v, end := f.first, f.lo
	if dir < 0 {
		v, end = f.last, f.hi
	}
	if f.has {
		v = f.value + dir
	}
	if v = f.round(v, dir); v < f.lo || v > f.hi {
		v = f.round(end, dir)
	}
	return v
}

func (e *dateEdit) find(kind dateFieldKind) *dateField {
	for i := range e.fields {
		if e.fields[i].kind == kind {
			return &e.fields[i]
		}
	}
	return nil
}

// value is the value that the fields make, "" while one is missing.
func (e *dateEdit) value() string {
	missing := false
	get := func(kind dateFieldKind) int {
		if f := e.find(kind); f != nil && f.has {
			return f.value
		}
		missing = true
		return 0
	}
	v := ""
	switch e.key.typ {
	case "month":
		v = pad(get(dateYear), 4) + "-" + pad(get(dateMonthName)+1, 2)
	case "week":
		v = pad(get(dateYear), 4) + "-W" + pad(get(dateWeek), 2)
	case "date", "datetime-local":
		v = pad(get(dateYear), 4) + "-" + pad(get(dateMonth), 2) + "-" + pad(get(dateDay), 2)
	}
	if e.key.typ == "time" || e.key.typ == "datetime-local" {
		if v != "" {
			v += "T"
		}
		v += pad(get(dateHour)%12+12*get(datePeriod), 2) + ":" + pad(get(dateMinute), 2)
		sec, msec := e.find(dateSecond), e.find(dateMilli)
		milli := msec != nil && msec.has
		if sec != nil && sec.has {
			v += ":" + pad(sec.value, 2)
		} else if milli {
			v += ":00"
		}
		if milli {
			v += "." + pad(msec.value, 3)
		}
	}
	if missing {
		return ""
	}
	return v
}

// filled reports whether a field has a value.
func (e *dateEdit) filled() bool {
	for i := range e.fields {
		if e.fields[i].has {
			return true
		}
	}
	return false
}

// dateBad reports whether the user filled in fields that make no value.
func (c *Context) dateBad(n *html.Node) bool {
	return c.hstate().dates.get(n) != nil && c.controlValue(n) == "" && c.dateEditOf(n).filled()
}

// dateText is what the input shows.
func (c *Context) dateText(n *html.Node) *layout.DateText {
	e := c.dateEditOf(n)
	d := &layout.DateText{At: e.at, All: e.all, Button: c.dateButton(n),
		Ratio: c.page.profile().DevicePixelRatio, Mark: color.NRGBA{0xb5, 0xd5, 0xff, 255}, MarkText: color.NRGBA{A: 255},
		Parts: make([]layout.DatePart, len(e.fields))}
	for i := range e.fields {
		d.Parts[i] = layout.DatePart{Text: e.fields[i].shows(), Room: dateRooms[e.fields[i].kind]}
	}
	return d
}

// The pseudo-elements of the text of a date input, and of its fields.
const (
	dateEditPart  = "-webkit-datetime-edit"
	dateInnerPart = "-webkit-datetime-edit-fields-wrapper"
)

var dateFieldParts = [...]string{
	dateLiteral: "-webkit-datetime-edit-text", dateMonth: "-webkit-datetime-edit-month-field", dateDay: "-webkit-datetime-edit-day-field",
	dateYear: "-webkit-datetime-edit-year-field", dateHour: "-webkit-datetime-edit-hour-field", dateMinute: "-webkit-datetime-edit-minute-field",
	dateSecond: "-webkit-datetime-edit-second-field", dateMilli: "-webkit-datetime-edit-millisecond-field",
	datePeriod: "-webkit-datetime-edit-ampm-field", dateMonthName: "-webkit-datetime-edit-month-field", dateWeek: "-webkit-datetime-edit-week-field",
}

// dateLook gives the text d of a date input with the style st the look of
// its pseudo-elements. A color goes from the outer ones to those in them.
func (s *lyStyler) dateLook(d *layout.DateText, st *layout.Style, n *html.Node) {
	c := s.c
	box := func(b *layout.DateBox, part string, in *layout.DateBox) {
		es := c.cssStyleOf(n, part)
		b.Color, b.BgColor = in.Color, lyColor(c.cssGet(es, "background-color"))
		if s.authored(es, "color") {
			b.Color = lyColor(c.cssGet(es, "color"))
		}
		fs := c.cssFontSize(es)
		for i, side := range [...]string{"top", "right", "bottom", "left"} {
			b.Padding[i] = s.px(es, c.cssGet(es, "padding-"+side), fs)
		}
		if v := c.cssGet(es, "opacity"); v != "1" {
			o, _ := strconv.ParseFloat(v, 64)
			b.Color.A, b.BgColor.A = uint8(float64(b.Color.A)*o+0.5), uint8(float64(b.BgColor.A)*o+0.5)
		}
	}
	box(&d.Edit, dateEditPart, &layout.DateBox{Color: st.Color})
	box(&d.Inner, dateInnerPart, &d.Edit)
	text := -1
	for i, f := range c.dateEditOf(n).fields {
		if f.kind == dateLiteral {
			if text >= 0 {
				d.Parts[i].DateBox = d.Parts[text].DateBox
				continue
			}
			text = i
		}
		box(&d.Parts[i].DateBox, dateFieldParts[f.kind], &d.Inner)
	}
}

// dateButton reports whether the input has a button for its picker.
func (c *Context) dateButton(n *html.Node) bool { return !hasAttr(n, "readonly") && !c.isDisabled(n) }

// ---------------------------------------------------------------------------
// The focus in the input

// dateGo moves the focus within an input to field at, or away (-1), once
// the digits typed into the one that had it are its value. It reports
// whether no script interfered.
func (c *Context) dateGo(n *html.Node, at int) bool {
	e := c.dateEditOf(n)
	if e.at >= 0 && e.at < len(e.fields) {
		c.typed = typeAhead{}
		f := &e.fields[e.at]
		if typed := f.typed; typed != "" {
			f.typed = ""
			if !f.has {
				v, _ := strconv.Atoi(typed)
				f.set(v)
				if c.dateEdited(n, e); c.disposed {
					return false
				}
				e = c.dateEditOf(n)
			}
		}
	}
	if at >= 0 && c.focused != n {
		return true
	}
	if at = min(at, len(e.fields)); at != e.at || e.all {
		e.at, e.all = at, false
		c.lyStateChanged(n)
	}
	switch hs := c.hstate(); {
	case at >= 0:
		hs.dates.set(n, e)
	case e.key.value != "" && e.value() == e.key.value || !e.filled():
		hs.dates.del(n)
	}
	c.restartCaret(n)
	return true
}

// dateNext returns the field after at, or before it, which can be the
// button if tab is set; -1 past the ends.
func (c *Context) dateNext(n *html.Node, e *dateEdit, at int, backward, tab bool) int {
	d := 1
	if backward {
		d = -1
	}
	for i := at + d; i >= 0 && i < len(e.fields); i += d {
		if e.fields[i].kind != dateLiteral {
			return i
		}
	}
	if !backward && tab && at < len(e.fields) && c.dateButton(n) {
		return len(e.fields)
	}
	return -1
}

// dateFocus puts the focus that the input gets into its first field, or
// its last stop when Tab goes backward.
func (c *Context) dateFocus(n *html.Node, backward bool) {
	e := c.dateEditOf(n)
	at := -1
	if backward {
		at = len(e.fields)
		if !c.dateButton(n) {
			at = c.dateNext(n, e, at, true, false)
		}
	} else {
		at = c.dateNext(n, e, -1, false, false)
	}
	c.dateGo(n, at)
}

// dateTab moves the focus to the next stop within the input, if there is one.
func (c *Context) dateTab(n *html.Node, backward bool) bool {
	e := c.dateEditOf(n)
	if e.at < 0 {
		return false
	}
	at := c.dateNext(n, e, e.at, backward, true)
	if at < 0 {
		return false
	}
	c.dateGo(n, at)
	return true
}

// dateButtonFocused reports whether the focus is on the button of an
// input's picker, which leaves the input without :focus.
func (c *Context) dateButtonFocused() bool {
	n := c.focused
	if n == nil || !isDateInput(n) {
		return false
	}
	e := c.hstate().dates.get(n)
	return e != nil && e.at == len(e.fields)
}

// datePress is a press on an input with the focus: on one of its fields,
// which gets it.
func (c *Context) datePress(n *html.Node, x, y float64) {
	if at := c.datePartAt(n, x, y); at >= 0 && at < len(c.dateEditOf(n).fields) {
		c.dateGo(n, at)
	}
}

// datePartAt returns the field of an input at a place of the viewport, the
// number of fields for the button, or -1.
func (c *Context) datePartAt(n *html.Node, x, y float64) int {
	b := c.lyBox(n)
	if b == nil || b.Style == nil || b.Style.Date == nil {
		return -1
	}
	f := b.DateField()
	if f == nil {
		return -1
	}
	if b.Style.Date.Button && c.partAt(n, x, y).name == layout.PickerIndicator {
		return len(b.Style.Date.Parts)
	}
	r := c.toViewport(b, b.ContentBox())
	return f.PartAt(b.Style.Date, x-r.x, y-r.y)
}

// ---------------------------------------------------------------------------
// Editing

// dateEdited gives the input the value its fields make now, with input and
// change events when it is another one.
func (c *Context) dateEdited(n *html.Node, e *dateEdit) {
	old := c.controlValue(n)
	e.all = false
	v := c.sanitize(n, e.key.typ, e.value())
	hs := c.hstate()
	hs.dates.set(n, e)
	c.userValidity.set(n, true)
	if v == old {
		c.lyStateChanged(n)
		return
	}
	if _, ok := c.edited.lookup(n); !ok {
		c.edited.set(n, old)
	}
	c.values.set(n, v)
	hs.cleanValue.del(n)
	e.key.value = v
	c.lyStateChanged(n)
	c.sliderInput(n)
	if !c.disposed {
		c.commitChange(n)
	}
}

// dateKeyDown is the default action of a key in an input.
func (c *Context) dateKeyDown(n *html.Node, k KeyInit) bool {
	if c.isDisabled(n) {
		return false
	}
	e := c.dateEditOf(n)
	button := e.at == len(e.fields)
	if c.page.popups && c.dateButton(n) {
		switch {
		case k.Key == "ArrowDown" && k.Modifiers == modAlt, k.Key == " " && k.Modifiers == 0, k.Key == "F4" && !c.onMac(),
			k.Key == "Enter" && button:
			return c.openPicker(n)
		}
	}
	if e.at < 0 || button {
		return false
	}
	f := &e.fields[e.at]
	switch k.Key {
	case "ArrowLeft", "ArrowRight":
		at := c.dateNext(n, e, e.at, k.Key == "ArrowLeft", false)
		if at < 0 {
			return false
		}
		c.dateGo(n, at)
		return true
	case "ArrowUp", "ArrowDown":
		if hasAttr(n, "readonly") || k.Key == "ArrowDown" && k.Modifiers&modAlt != 0 {
			return false
		}
		dir := 1
		if k.Key == "ArrowDown" {
			dir = -1
		}
		v := f.stepped(dir)
		if p := e.find(datePeriod); f.kind == dateHour && f.has && f.lo == 1 && f.hi == 12 && (v%12-f.value%12)*dir < 0 {
			p.set(p.stepped(dir)) // past noon or midnight
		}
		f.typed = ""
		f.set(v)
		c.dateEdited(n, e)
		return true
	case "Backspace", "Delete":
		if hasAttr(n, "readonly") {
			return false
		}
		f.has, f.typed, c.typed = false, "", typeAhead{}
		c.dateEdited(n, e)
		return true
	}
	return false
}

// dateChar types a character into the field with the focus.
func (c *Context) dateChar(n *html.Node, r rune) bool {
	if r == '\r' || r == '\n' {
		return false
	}
	e := c.dateEditOf(n)
	if e.at < 0 || e.at >= len(e.fields) || c.isDisabled(n) || hasAttr(n, "readonly") {
		return true
	}
	f := &e.fields[e.at]
	switch f.kind {
	case datePeriod:
		switch r {
		case 'a', 'A', '1':
			f.set(0)
		case 'p', 'P', '2':
			f.set(1)
		default:
			return true
		}
		c.dateEdited(n, e)
		return true
	case dateMonthName:
		if !unicode.IsPrint(r) {
			return true
		}
		at := -1
		if f.has {
			at = f.value
		}
		i := c.typeAheadIndex(n, r, len(dateMonths), at, func(i int) (string, bool) { return dateMonths[i], true })
		if nr, err := strconv.Atoi(c.typed.text); i < 0 && err == nil && nr >= 1 && nr <= 12 {
			i = nr - 1 // (its number)
		}
		if i >= 0 {
			f.set(i)
			c.dateEdited(n, e)
		}
		return true
	}
	if r < '0' || r > '9' {
		return true
	}
	digits := f.digits()
	if len(f.typed) >= digits {
		f.typed = f.typed[len(f.typed)-digits+1:]
	}
	f.typed += string(r)
	v, _ := strconv.Atoi(f.typed)
	_, most := f.limits()
	full := len(f.typed) >= digits || v*10 > most
	switch {
	case v == 0 && f.kind != dateMinute && f.kind != dateSecond && f.kind != dateMilli:
		f.has = false // (it shows, and is the least value once the focus leaves)
	case f.kind == dateHour && v > 12 && v < 24:
		// an hour of 24
		f.set(v - 12)
		e.find(datePeriod).set(1)
	default:
		f.set(v)
	}
	at := e.at
	c.dateEdited(n, e)
	if !full || c.disposed || c.focused != n && c.focused != nil {
		return true
	}
	if c.focused == nil { // (a script took the focus away: it comes back)
		if c.focusTo(n, focusHow{still: true}); c.disposed || c.focused != n {
			return true
		}
	}
	if next := c.dateNext(n, c.dateEditOf(n), at, false, false); next >= 0 {
		c.dateGo(n, next)
	}
	return true
}

// dateInsert is text that comes other than from keys, from an agent or an
// input method: a value of the input, or what a person would type.
func (c *Context) dateInsert(n *html.Node, text string) {
	e := c.dateEditOf(n)
	if v := c.sanitize(n, e.key.typ, strings.TrimSpace(text)); v != "" {
		e.fields = c.dateFields(n, e.key.typ, v)
		c.dateEdited(n, e)
		return
	}
	for _, r := range text {
		if c.disposed || c.focused != n {
			return
		}
		c.dateChar(n, r)
	}
}
