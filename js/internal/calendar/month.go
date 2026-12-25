package calendar

//go:generate node generate.mjs
//go:generate gofmt -w calendar_data.go

// The tables record the start of each year, the count of preceding
// months, a bit per 30-day month, and the ordinal of the leap month.
type lunarYear struct {
	start        int32
	months, long uint16
	leap         uint8
}

func (y lunarYear) days(month int) int { return 29 + int(y.long>>(month-1)&1) }

// Outside the tabulated range, use the nearest 19-year lunisolar cycle.
// Repeat both the months and their lengths, so day and month arithmetic
// remain inverses at the boundaries of the approximation.
func (c ID) eastAsianYear(year int) (lunarYear, int64, int64) {
	table := &chinese
	if c == Dangi {
		table = &dangi
	}
	i := year - 1800
	if i >= 0 && i < len(table) {
		v := table[i]
		return v, int64(v.start), int64(v.months)
	}
	base := 0
	if i >= len(table) {
		base = len(table) - 20
	}
	cycles := div(int64(i-base), 19)
	v := table[i-int(cycles*19)]
	a, b := table[base], table[base+19]
	return v, int64(v.start) + cycles*int64(b.start-a.start), int64(v.months) + cycles*int64(b.months-a.months)
}

// Hebrew new year. A mean lunation is 29 days and 13753 parts, with
// 25920 parts in a day. Apply the weekday and adjacent-year postponements
// using floor division also for dates before the epoch.
func hebrewMonths(year int64) int64 { return div(235*year-234, 19) }

func hebrewNewMoon(year int64) int64 {
	months := hebrewMonths(year)
	d := 29*months + div(12084+13753*months, 25920)
	if (3*(d+1)%7+7)%7 < 3 {
		d++
	}
	return d
}

func hebrewStart(year int64) int64 {
	d := hebrewNewMoon(year)
	if hebrewNewMoon(year+1)-d == 356 {
		d += 2
	} else if d-hebrewNewMoon(year-1) == 382 {
		d++
	}
	return d - 2092590
}

func hebrewMonthDays(year, month int) int {
	switch month {
	case 2:
		if Hebrew.DaysInYear(year)%10 == 5 {
			return 30
		}
		return 29
	case 3:
		if Hebrew.DaysInYear(year)%10 == 3 {
			return 29
		}
		return 30
	}
	if month >= 6 && Hebrew.leapMonth(year) != 0 {
		if month == 6 {
			return 30
		}
		month--
	}
	return 29 + month%2
}

func (c ID) leapMonth(year int) int {
	switch c {
	case Hebrew:
		if hebrewMonths(int64(year)+1)-hebrewMonths(int64(year)) == 13 {
			return 6
		}
	case Chinese, Dangi:
		v, _, _ := c.eastAsianYear(year)
		return int(v.leap)
	}
	return 0
}

func (c ID) MonthsInYear(year int) int {
	if c == Coptic || c == Ethiopic || c == EthioAA || c.leapMonth(year) != 0 {
		return 13
	}
	return 12
}

// Month codes are positive for common months and negative for a leap
// month after the corresponding common month. Zero denotes no code.
func (c ID) MonthCode(year, month int) int {
	leap := c.leapMonth(year)
	if leap == 0 || month < leap {
		return month
	}
	if month == leap {
		return 1 - month
	}
	return month - 1
}

func (c ID) ValidCode(code int) bool {
	if code > 0 {
		return code <= 12 || code == 13 && (c == Coptic || c == Ethiopic || c == EthioAA)
	}
	return c == Hebrew && code == -5 || (c == Chinese || c == Dangi) && code >= -12 && code < 0
}

// Ordinal returns the constrained month in year and whether code occurs
// in that year. Missing leap months map to the next month in Hebrew and
// the preceding month in Chinese and Dangi.
func (c ID) Ordinal(year, code int) (int, bool) {
	leap := c.leapMonth(year)
	if code < 0 {
		if 1-code == leap {
			return leap, true
		}
		if c == Hebrew {
			return 6, false
		}
		m, _ := c.Ordinal(year, -code)
		return m, false
	}
	if leap != 0 && code >= leap {
		return code + 1, true
	}
	return code, true
}

// MonthIndex numbers months consecutively, including leap months.
// It makes even a difference across hundreds of millennia constant-time.
func (c ID) MonthIndex(year, month int) int64 {
	n := int64(month - 1)
	switch c {
	case Chinese, Dangi:
		_, _, m := c.eastAsianYear(year)
		return m + n
	case Hebrew:
		return hebrewMonths(int64(year)) + n
	}
	return int64(year)*int64(c.MonthsInYear(year)) + n
}

func (c ID) AddMonths(year, month int, delta int64) (int, int) {
	if delta == 0 {
		return year, month
	}
	n := c.MonthIndex(year, month) + delta
	switch c {
	case Chinese, Dangi, Hebrew:
		y := year + int(div(delta*19, 235))
		for c.MonthIndex(y, 1) > n {
			y--
		}
		for c.MonthIndex(y+1, 1) <= n {
			y++
		}
		return y, int(n-c.MonthIndex(y, 1)) + 1
	}
	count := int64(c.MonthsInYear(year))
	y := div(n, count)
	return int(y), int(n-y*count) + 1
}

// MonthDay returns the ISO reference date of a calendar month code and
// day. Choose the latest occurrence in or before 1972, except for the
// specified East Asian leap months (ECMA-402 NonISOMonthDayToISOReferenceDate).
func (c ID) MonthDay(code, day int, reject bool) (int64, bool) {
	if c == ISO {
		last := ISOMonthDays(1972, code)
		if reject && day > last {
			return 0, false
		}
		return ISODays(1972, code, min(last, day)), true
	}
	end := ISODays(1973, 1, 1)
	if (c == Chinese || c == Dangi) && code < 0 {
		if day > 30 && reject {
			return 0, false
		}
		day = min(day, 30)
		y := [...]int{0, 0, 1947, 1966, 1963, 1971, 1960, 1968, 1957, 2014, 1984, 2033, 0}[-code]
		if day == 30 {
			y = [...]int{0, 0, 0, 1955, 1944, 1952, 1941, 1938, 0, 0, 0, 0, 0}[-code]
		}
		if y != 0 {
			m, _ := c.Ordinal(y, code)
			return c.Days(Date{y, m, day}), true
		}
		if reject {
			return 0, false
		}
		code = -code
	}
	year := c.Date(end - 1).Year
	best, maxDays := int64(0), 0
	// Include a full lunar cycle to find the maximum length of the
	// month when the caller supplied no year.
	for i := 0; i < 32; i++ {
		y := year - i
		m, ok := c.Ordinal(y, code)
		if !ok {
			continue
		}
		last := c.DaysInMonth(y, m)
		if last <= maxDays {
			continue
		}
		n := c.Days(Date{y, m, min(day, last)})
		if n >= end {
			continue
		}
		if day <= last {
			return n, true
		}
		best, maxDays = n, last
	}
	return best, !reject && maxDays > 0
}
