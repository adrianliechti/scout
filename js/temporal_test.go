package js

import (
	"testing"
	"time"
)

func checkTemporal(t *testing.T, r *Runtime, source, want string) {
	t.Helper()
	got, err := r.RunScript("temporal.js", source)
	if err != nil {
		t.Fatalf("%s: %v", source, err)
	}
	if got.String() != want {
		t.Errorf("%s = %q, want %q", source, got.String(), want)
	}
}

func TestTemporal(t *testing.T) {
	r := New()
	r.SetTimeZone(time.UTC)
	for _, test := range []struct{ expr, want string }{
		{`new Date(-1).toTemporalInstant().epochNanoseconds`, "-1000000"},
		{`Temporal.Instant.fromEpochNanoseconds(-1n).toString()`, "1969-12-31T23:59:59.999999999Z"},
		{`Temporal.Instant.from("1969-12-31T23:59:59.999999999Z").epochMilliseconds`, "-1"},
		{`Temporal.Instant.from("+275760-09-13T00:00Z").epochNanoseconds`, "8640000000000000000000"},
		{`Temporal.Instant.fromEpochNanoseconds(-8640000000000000000000n).toString()`, "-271821-04-20T00:00:00Z"},
		{`Temporal.PlainDate.from("2024-01-31").add({months:1}).toString()`, "2024-02-29"},
		{`Temporal.PlainTime.from("00:00").subtract({nanoseconds: 1}).toString()`, "23:59:59.999999999"},
		{`Temporal.PlainYearMonth.from("2024-02").toPlainDate({day:31}).day`, "29"},
		{`Temporal.PlainMonthDay.from("02-29").toPlainDate({year:2025}).toString()`, "2025-02-28"},
		{`Temporal.PlainDateTime.from("2024-02-29T23:59:59.999999999").round("second").toString()`, "2024-03-01T00:00:00"},
		{`Temporal.Duration.from("P1M").total({unit:"day",relativeTo:"2024-02-01"})`, "29"},
		{`Temporal.Duration.from("-PT1.000000001S").total("nanoseconds")`, "-1000000001"},
		{`Temporal.Duration.from("PT28H").round({smallestUnit:"hour",roundingIncrement:8,roundingMode:"halfEven"}).hours`, "32"},
		{`[28,-4,-28].map(n=>Temporal.Instant.fromEpochMilliseconds(n*3600000).round({
            smallestUnit:"hour",roundingIncrement:8,roundingMode:"halfEven"
        }).epochMilliseconds/3600000).join()`, "32,0,-32"},
		{`Temporal.PlainDateTime.from("1970-01-02T04:00").round({
            smallestUnit:"hour",roundingIncrement:8,roundingMode:"halfEven"
        }).hour`, "0"},
	} {
		checkTemporal(t, r, test.expr, test.want)
	}
}

func TestTemporalNanoseconds(t *testing.T) {
	// Exercise both sides of the signed and unsigned 64-bit boundaries.
	r := New()
	checkTemporal(t, r, `
        const limit=8640000000000000000000n;
        [1n<<63n,1n<<64n,limit].every(m=>[-1n,0n,1n].every(d=>[1n,-1n].every(sign=>{
            const n=(m+d)*sign;
            try {
                const x=Temporal.Instant.fromEpochNanoseconds(n);
                return m+d<=limit && x.epochNanoseconds===n && Temporal.Instant.from(x.toString()).equals(x);
            } catch(e) {
                return m+d>limit && e instanceof RangeError;
            }
        })))`, "true")
}

func TestTemporalTimeZones(t *testing.T) {
	r := New()
	r.SetTimeZone(time.UTC)
	checkTemporal(t, r, `Temporal.Now.timeZoneId()`, "UTC")
	loc, err := time.LoadLocation("Europe/Zurich")
	if err != nil {
		t.Fatal(err)
	}
	r.SetTimeZone(time.FixedZone("Europe/Zurich", 3*3600))
	checkTemporal(t, r, `Temporal.Now.zonedDateTimeISO().offset`, "+03:00")
	r.SetTimeZone(loc)
	checkTemporal(t, r, `Temporal.Now.zonedDateTimeISO().timeZoneId`, "Europe/Zurich")
	checkTemporal(t, r, `
        const gap = Temporal.ZonedDateTime.from("2024-03-31T02:30[Europe/Zurich]");
        const early = Temporal.ZonedDateTime.from("2024-10-27T02:30[Europe/Zurich]");
        const late = Temporal.ZonedDateTime.from("2024-10-27T02:30[Europe/Zurich]", {disambiguation:"later"});
        [gap.hour, gap.hoursInDay, early.hoursInDay,early.offset,late.offset,early.until(late)].join()`, "3,23,25,+02:00,+01:00,PT1H")
	checkTemporal(t, r, `
        const day = gap.subtract({days:1});
        [day.add({days:1}).hour,day.add({hours:24}).hour,day.getTimeZoneTransition("next").toInstant(),
         Temporal.Duration.from("P1D").total({unit:"hour",relativeTo:day})].join()`,
		"3,4,2024-03-31T01:00:00Z,23")
	checkTemporal(t, r, `gap.withTimeZone("US/Eastern").timeZoneId`, "US/Eastern")
}

func TestTemporalIntl(t *testing.T) {
	r := New()
	r.SetTimeZone(time.UTC)
	checkTemporal(t, r, `
        const date = Temporal.PlainDate.from("2024-03-26");
        const instant=Temporal.Instant.from("2024-03-26T23:30Z");
        date.toLocaleString()`, "3/26/2024")
	checkTemporal(t, r, `date.withCalendar("islamic-tbla").toLocaleString("en-u-ca-islamic-tbla",{dateStyle:"long"})`, "Ramadan 17, 1445 AH")
	checkTemporal(t, r, `date.withCalendar("hebrew").monthCode`, "M06")
	checkTemporal(t, r, `new Intl.DateTimeFormat("en-u-ca-hebrew").format(date.withCalendar("hebrew"))`, "16 Adar II 5784")
	checkTemporal(t, r, `instant.toZonedDateTimeISO("+00:00").toLocaleString().includes("GMT")`, "true")
	checkTemporal(t, r, `instant.toZonedDateTimeISO("+02:00").toLocaleString().includes("GMT+2")`, "true")
	checkTemporal(t, r, `instant.toLocaleString().startsWith("3/26/2024")`, "true")
	r.SetTimeZone(time.FixedZone("+02:00", 7200))
	checkTemporal(t, r, `instant.toLocaleString().startsWith("3/27/2024")`, "true")
	r.SetLocale("de-DE")
	checkTemporal(t, r, `date.toLocaleString()`, "26.3.2024")
	checkTemporal(t, r, `
        const duration=Temporal.Duration.from("PT1H2M3.000000004S");
        Object.defineProperty(duration,"hours",{get(){throw new Error("read hours")}});
        duration.toLocaleString("en",{style:"digital"})`, "1:02:03.000000004")
}

func TestTemporalDurationFormat(t *testing.T) {
	r := New()
	checkTemporal(t, r, `Temporal.Duration.from("PT9007199254740991.234567891S").toLocaleString("en", {style: "digital"})`, "0:00:9007199254740991.234567891")
	checkTemporal(t, r, `Temporal.Duration.from("-P1DT2H3M").toLocaleString("en", {style: "digital"})`, "-1 day, 2:03:00")
	checkTemporal(t, r, `Temporal.Duration.from("PT1.0000003S").toLocaleString("en", {milliseconds: "numeric"})`, "1.0000003 sec")
	// Vary plural categories and the number of displayed units while
	// reusing the formatter. Check the buffer path against the parts.
	checkTemporal(t, r, `
        const durations = ["PT0S", "PT1H", "PT2H", "-PT20M", "P1200D", "PT1H2M3.456789123S"].map(Temporal.Duration.from);
        ["en", "de", "pl", "ar", "ja"].every(locale => {
            const fmt = new Intl.DurationFormat(locale);
            return durations.every(d => fmt.formatToParts(d).map(p => p.value).join("") === d.toLocaleString(locale));
        })`, "true")
}

func TestTemporalIntrinsics(t *testing.T) {
	r := New()
	if !r.Global().IsLazy("Temporal") {
		t.Fatal("Temporal was initialized eagerly")
	}
	other := r.NewRealm()
	if err := r.Global().Set("other", ObjectValue(other.Global())); err != nil {
		t.Fatal(err)
	}
	checkTemporal(t, r, `
        const saved=Temporal;
        const ctor=other.Function("return null");
        ctor.prototype=null;
        const x=Reflect.construct(saved.PlainDate,[2024,1,1],ctor);
        Object.getPrototypeOf(x)===other.Temporal.PlainDate.prototype && !(x instanceof Temporal.PlainDate)`, "true")
	checkTemporal(t, r, `
        delete globalThis.Temporal;
        new Date(0).toTemporalInstant() instanceof saved.Instant`, "true")
	checkTemporal(t, r, `
        const original=new saved.PlainDate(2024,1,31);
        Object.defineProperty(original,"month",{get(){throw 0}});
        saved.PlainDate.from(original).add({months:1}).toString()`, "2024-02-29")
}

// Warm the inline caches before checking that JS calls create only their
// result. Parsed fields, time-zone lookups and intermediate dates stay off
// the heap. Use the interpreter so a compilation won't affect the count.
func TestTemporalAllocations(t *testing.T) {
	r := New()
	r.SetInterpret(true)
	r.SetTimeZone(time.UTC)
	_, err := r.RunScript("temporal.js", `
        const date=Temporal.PlainDate.from("2024-01-31");
        const duration=Temporal.Duration.from("P1M");
        const zoned=Temporal.ZonedDateTime.from("2024-01-31T10:00[Europe/Zurich]");
    `)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		expr string
		max  float64
	}{
		{"date.year", 0}, {"zoned.hour", 0}, {"zoned.timeZoneId", 0}, {"date.monthCode", 0},
		{`Temporal.PlainDate.from("2024-02-29")`, 1},
		{`Temporal.Instant.from("2024-01-31T09:00:01.23456789Z")`, 1},
		{`Temporal.ZonedDateTime.from("2024-01-31T10:00[Europe/Zurich]")`, 1},
		{`zoned.withTimeZone("+02")`, 1},
		{`zoned.withTimeZone("europe/zurich")`, 1},
		{"date.add(duration)", 1}, {"zoned.toString()", 1},
		{"zoned.epochNanoseconds", 1},
		{"Temporal.Instant.fromEpochNanoseconds(8640000000000000000000n)", 1},
	} {
		f, err := r.RunScript("temporal.js", "() => "+tc.expr)
		if err != nil {
			t.Fatal(err)
		}
		n := testing.AllocsPerRun(100, func() {
			if _, err := r.Call(f, Undefined); err != nil {
				t.Fatal(err)
			}
		})
		if n > tc.max {
			t.Errorf("%s allocated %.2f objects per call, want at most %.0f", tc.expr, n, tc.max)
		}
	}
}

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
    const max = Temporal.Instant.fromEpochNanoseconds(8640000000000000000000n);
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
		{"Instant/maxEpochNanoseconds", "max.epochNanoseconds"},
		{"Instant/fromMax", "Temporal.Instant.fromEpochNanoseconds(8640000000000000000000n)"},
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
