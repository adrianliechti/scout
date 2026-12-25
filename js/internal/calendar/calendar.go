// Package calendar implements civil calendar arithmetic for Temporal and
// Intl. Days are signed counts from ISO 1970-01-01. Months are one-based
// ordinals, distinct from month codes in calendars with leap months.
package calendar

import (
	"slices"
	"strings"
)

// ID is a canonical Unicode calendar type. ISO is the zero value.
type ID uint8

const (
	ISO ID = iota
	Gregorian
	Buddhist
	Japanese
	ROC
	Coptic
	Ethiopic
	EthioAA
	Indian
	Persian
	IslamicCivil
	IslamicTBLA
	UmmAlQura
	Hebrew
	Chinese
	Dangi
)

var names = [...]string{
	"iso8601", "gregory", "buddhist", "japanese", "roc", "coptic", "ethiopic", "ethioaa",
	"indian", "persian", "islamic-civil", "islamic-tbla", "islamic-umalqura", "hebrew", "chinese", "dangi",
}

func (c ID) String() string { return names[c] }

func Parse(s string) (ID, bool) {
	if s == "iso8601" {
		return ISO, true
	}
	for i := range len(s) {
		if s[i] >= 128 {
			return 0, false
		}
	}
	for id, name := range names {
		if strings.EqualFold(name, s) {
			return ID(id), true
		}
	}
	if strings.EqualFold(s, "islamicc") {
		return IslamicCivil, true
	}
	if strings.EqualFold(s, "ethiopic-amete-alem") {
		return EthioAA, true
	}
	return 0, false
}

// Date contains the year, ordinal month and day in a particular calendar.
type Date struct {
	Year, Month, Day int
}

func div(a, b int64) int64 {
	q := a / b
	if a%b < 0 {
		q--
	}
	return q
}

// ISODate converts an epoch day to the proleptic Gregorian calendar. In
// years beginning in March the leap day comes last, so every 400-year
// era has the same distribution of days.
func ISODate(days int64) Date {
	n := days + 719468
	e := div(n, 146097)
	n -= e * 146097
	y := (n - n/1460 + n/36524 - n/146096) / 365
	n -= 365*y + y/4 - y/100
	m := (5*n + 2) / 153
	d := n - (153*m+2)/5 + 1
	y += e * 400
	if m < 10 {
		return Date{int(y), int(m + 3), int(d)}
	}
	return Date{int(y + 1), int(m - 9), int(d)}
}

func ISODays(year, month, day int) int64 {
	y, m := int64(year), int64(month)-3
	if m < 0 {
		y--
		m += 12
	}
	return 365*y + div(y, 4) - div(y, 100) + div(y, 400) + (153*m+2)/5 + int64(day) - 719469
}

func isoLeap(y int) bool { return y%4 == 0 && (y%100 != 0 || y%400 == 0) }

func ISOMonthDays(year, month int) int {
	switch month {
	case 2:
		if isoLeap(year) {
			return 29
		}
		return 28
	case 4, 6, 9, 11:
		return 30
	}
	return 31
}

func Weekday(days int64) int {
	d := (days + 3) % 7
	if d < 0 {
		d += 7
	}
	return int(d) + 1
}

// ISOWeek uses the Thursday of the week to identify the week-year.
func ISOWeek(days int64) (year, week int) {
	thursday := days + 4 - int64(Weekday(days))
	y := ISODate(thursday).Year
	return y, int((thursday-ISODays(y, 1, 1))/7) + 1
}

// The first five calendars share ISO months, with a constant year shift.
var yearShift = [...]int{ISO: 0, Gregorian: 0, Buddhist: 543, Japanese: 0, ROC: -1911}

func (c ID) YearStart(year int) int64 {
	y := int64(year)
	switch c {
	case Coptic, Ethiopic, EthioAA:
		first := int64(-716367) // 0008-08-27
		if c == Coptic {
			first = -615558
		}
		if c == EthioAA {
			y -= 5500
		}
		return first + 365*(y-1) + div(y, 4)
	case Indian:
		// Chaitra 1 is March 22, or March 21 in a Gregorian leap year.
		return ISODays(year+78, 1, 1) + 80
	case Persian:
		start := -492268 + 365*(y-1) + div(8*y+21, 33)
		if year >= int(persianEarlyYears[0]) && year <= int(persianEarlyYears[len(persianEarlyYears)-1]) {
			if _, early := slices.BinarySearch(persianEarlyYears[:], uint16(year)); early {
				start--
			}
		}
		return start
	case UmmAlQura, IslamicCivil, IslamicTBLA:
		if c == UmmAlQura && year >= 1300 && year <= 1600 {
			return int64(ummAlQura[year-1300].start)
		}
		first := int64(-492148)
		if c == IslamicTBLA {
			first--
		}
		return first + 354*(y-1) + div(11*y+3, 30)
	case Hebrew:
		return hebrewStart(y)
	case Chinese, Dangi:
		_, start, _ := c.eastAsianYear(year)
		return start
	}
	return ISODays(year-yearShift[c], 1, 1)
}

func (c ID) DaysInYear(year int) int {
	return int(c.YearStart(year+1) - c.YearStart(year))
}

func (c ID) Leap(year int) bool {
	switch c {
	case Hebrew, Chinese, Dangi:
		return c.MonthsInYear(year) == 13
	case IslamicCivil, IslamicTBLA, UmmAlQura:
		return c.DaysInYear(year) == 355
	}
	return c.DaysInYear(year) == 366
}

func (c ID) DaysInMonth(year, month int) int {
	switch c {
	case Coptic, Ethiopic, EthioAA:
		if month == 13 {
			return c.DaysInYear(year) - 360
		}
		return 30
	case Indian:
		if month == 1 {
			return c.DaysInYear(year) - 335
		}
		if month <= 6 {
			return 31
		}
		return 30
	case Persian:
		if month <= 6 {
			return 31
		}
		if month == 12 {
			return c.DaysInYear(year) - 336
		}
		return 30
	case IslamicCivil, IslamicTBLA, UmmAlQura:
		if c == UmmAlQura && year >= 1300 && year <= 1600 {
			return ummAlQura[year-1300].days(month)
		}
		if month == 12 {
			return c.DaysInYear(year) - 325
		}
		return 29 + month%2
	case Hebrew:
		return hebrewMonthDays(year, month)
	case Chinese, Dangi:
		tab, _, _ := c.eastAsianYear(year)
		return tab.days(month)
	}
	return ISOMonthDays(year-yearShift[c], month)
}

// Days returns the epoch day for a valid date.
func (c ID) Days(d Date) int64 {
	if c <= ROC {
		return ISODays(d.Year-yearShift[c], d.Month, d.Day)
	}
	days := c.YearStart(d.Year) + int64(d.Day-1)
	for m := 1; m < d.Month; m++ {
		days += int64(c.DaysInMonth(d.Year, m))
	}
	return days
}

// Date returns the calendar date at the given epoch day. Start with
// the mean year length, then correct for the actual leap-year cycle.
func (c ID) Date(days int64) Date {
	if c <= ROC {
		d := ISODate(days)
		d.Year += yearShift[c]
		return d
	}
	var year int
	switch c {
	case Chinese, Dangi:
		year = ISODate(days).Year
	case IslamicCivil, IslamicTBLA, UmmAlQura:
		year = 1 + int(div((days+492148)*30, 10631))
	case Hebrew:
		year = 1 + int(div((days+2092590)*98496, 35975351))
	case Coptic, Ethiopic, EthioAA:
		year = 1 + int(div((days-c.YearStart(1))*4, 1461))
	default:
		year = 1 + int(div((days-c.YearStart(1))*33, 12053))
	}
	for c.YearStart(year) > days {
		year--
	}
	for c.YearStart(year+1) <= days {
		year++
	}
	n := int(days - c.YearStart(year))
	for m := 1; ; m++ {
		length := c.DaysInMonth(year, m)
		if n < length {
			return Date{year, m, n + 1}
		}
		n -= length
	}
}

func (c ID) HasEra() bool { return c != ISO && c != Chinese && c != Dangi }

var japaneseEras = [...]struct {
	start int
	name  string
	base  int
}{
	{20190501, "reiwa", 2018}, {19890108, "heisei", 1988}, {19261225, "showa", 1925},
	{19120730, "taisho", 1911}, {18730101, "meiji", 1867},
}

// Era returns the era code and era year, or an empty name for calendars
// without eras. Japanese dates before the Gregorian reform use CE/BCE.
func (c ID) Era(d Date) (string, int) {
	y := d.Year
	switch c {
	case Japanese:
		date := int64(y)*10000 + int64(d.Month*100+d.Day)
		for _, e := range japaneseEras {
			if date >= int64(e.start) {
				return e.name, y - e.base
			}
		}
		fallthrough
	case Gregorian:
		if y <= 0 {
			return "bce", 1 - y
		}
		return "ce", y
	case Buddhist:
		return "be", y
	case Coptic, Hebrew:
		return "am", y
	case Ethiopic:
		if y <= 0 {
			return "aa", y + 5500
		}
		return "am", y
	case EthioAA:
		return "aa", y
	case Persian:
		return "ap", y
	case Indian:
		return "shaka", y
	case ROC:
		if y <= 0 {
			return "broc", 1 - y
		}
		return "roc", y
	case IslamicCivil, IslamicTBLA, UmmAlQura:
		if y <= 0 {
			return "bh", 1 - y
		}
		return "ah", y
	}
	return "", 0
}

// EraYear converts a possibly out-of-era year into an arithmetic year.
func (c ID) EraYear(name string, year int) (int, bool) {
	switch c {
	case Japanese:
		for _, e := range japaneseEras {
			if name == e.name {
				return year + e.base, true
			}
		}
		fallthrough
	case Gregorian:
		if name == "bc" || name == "bce" {
			return 1 - year, true
		}
		return year, name == "ce" || name == "ad"
	case Ethiopic:
		if name == "aa" {
			return year - 5500, true
		}
		return year, name == "am"
	case ROC:
		if name == "broc" {
			return 1 - year, true
		}
		return year, name == "roc"
	case IslamicCivil, IslamicTBLA, UmmAlQura:
		if name == "bh" {
			return 1 - year, true
		}
		return year, name == "ah"
	}
	era, _ := c.Era(Date{1, 1, 1})
	return year, era != "" && name == era
}
