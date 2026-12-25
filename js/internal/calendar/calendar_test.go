package calendar

import "testing"

func TestTemporalCalendars(t *testing.T) {
	// ISO 2000-01-01 is epoch day 10957.
	for id, want := range [...]Date{
		ISO: {2000, 1, 1}, Gregorian: {2000, 1, 1}, Buddhist: {2543, 1, 1}, Japanese: {2000, 1, 1}, ROC: {89, 1, 1},
		Coptic: {1716, 4, 22}, Ethiopic: {1992, 4, 22}, EthioAA: {7492, 4, 22}, Indian: {1921, 10, 11}, Persian: {1378, 10, 11},
		IslamicCivil: {1420, 9, 24}, IslamicTBLA: {1420, 9, 25}, UmmAlQura: {1420, 9, 24}, Hebrew: {5760, 4, 23},
		Chinese: {1999, 11, 25}, Dangi: {1999, 11, 25},
	} {
		c := ID(id)
		if got := c.Date(10957); got != want {
			t.Errorf("%s: got %v, want %v", c, got, want)
		}
		for _, days := range []int64{-100000001, -719162, -1, 0, 11016, 100000000} {
			d := c.Date(days)
			if c.Days(d) != days {
				t.Errorf("%s: %d -> %v -> %d", c, days, d, c.Days(d))
			}
		}
	}
}

func TestTemporalCalendarYears(t *testing.T) {
	for i := range names {
		c := ID(i)
		for y := 1200; y <= 3000; y++ {
			days := 0
			for m := 1; m <= c.MonthsInYear(y); m++ {
				code := c.MonthCode(y, m)
				if n, ok := c.Ordinal(y, code); !ok || n != m || !c.ValidCode(code) {
					t.Fatalf("%s %d-%d: code %d", c, y, m, code)
				}
				days += c.DaysInMonth(y, m)
			}
			if days != c.DaysInYear(y) {
				t.Fatalf("%s %d: %d days in months, year length %d", c, y, days, c.DaysInYear(y))
			}
			if ny, nm := c.AddMonths(y, 1, int64(c.MonthsInYear(y))); ny != y+1 || nm != 1 {
				t.Fatalf("%s %d: next year starts at %d-%d", c, y, ny, nm)
			}
		}
	}
}
