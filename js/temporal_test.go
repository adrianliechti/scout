package js

import (
	"testing"
	"time"
)

// Keep the inputs and options alive across calls so the measurements
// include the engine's JS dispatch and the allocations by Temporal itself.
func BenchmarkTemporal(b *testing.B) {
	const setup = `
    const date = Temporal.PlainDate.from("2024-01-31");
    const dt = date.toPlainDateTime("15:19:28.123456789");
    const later = dt.add({days: 400, minutes: 45});
    const instant = Temporal.Instant.from("2024-03-31T01:30:00.123456789Z");
    const zoned = instant.toZonedDateTimeISO("Europe/Zurich");
    const month = Temporal.Duration.from("P1M");
    const day = {days: 1};
    const duration = Temporal.Duration.from("PT1H30M45.123456789S");
    const relative = {relativeTo: zoned, unit: "days"};
    `
	for _, tc := range []struct{ name, expr string }{
		{"PlainDate/getYear", "date.year"},
		{"PlainDate/from", `Temporal.PlainDate.from("2024-02-29")`},
		{"PlainDate/add", "date.add(month)"},
		{"PlainDate/addFields", "date.add(day)"},
		{"PlainDateTime/until", "dt.until(later)"},
		{"PlainDateTime/toString", "dt.toString()"},
		{"Instant/from", `Temporal.Instant.from("2024-03-31T01:30:00.123456789Z")`},
		{"Instant/epochNanoseconds", "instant.epochNanoseconds"},
		{"Instant/toZonedDateTimeISO", `instant.toZonedDateTimeISO("Europe/Zurich")`},
		{"ZonedDateTime/from", `Temporal.ZonedDateTime.from("2024-03-31T03:30:00+02:00[Europe/Zurich]")`},
		{"ZonedDateTime/getHour", "zoned.hour"},
		{"ZonedDateTime/toString", "zoned.toString()"},
		{"Duration/from", `Temporal.Duration.from("PT1H30M45.123456789S")`},
		{"Duration/total", `duration.total("seconds")`},
		{"Duration/totalRelative", "month.total(relative)"},
		{"Now/instant", "Temporal.Now.instant()"},
		{"PlainDate/toLocaleString", "date.toLocaleString()"},
		{"ZonedDateTime/toLocaleString", "zoned.toLocaleString()"},
		{"Duration/toLocaleString", "duration.toLocaleString()"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			r := New()
			r.SetTimeZone(time.UTC)
			f, err := r.RunScript("temporal.js", setup+"\n() => "+tc.expr)
			if err != nil {
				b.Fatal(err)
			}
			for range 100 {
				if _, err := r.Call(f, Undefined); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := r.Call(f, Undefined); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
