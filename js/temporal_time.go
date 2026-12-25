package js

import (
	"cmp"
	"math"
	"math/big"
	"time"
)

const (
	nsSecond      = int64(1_000_000_000)
	nsMinute      = 60 * nsSecond
	nsHour        = 60 * nsMinute
	nsDay         = 24 * nsHour
	maxInstantDay = 100_000_000
)

// temporalTime is an exact count of nanoseconds, split at midnight. ns
// is always nonnegative and less than nsDay, even before the epoch. The
// same representation holds a civil date and time, a UTC instant, or a
// time difference. Neither time.UnixNano nor a float spans Temporal's
// range at nanosecond precision. Only the BigInt boundary needs big.Int.
type temporalTime struct {
	days, ns int64
}

func balanceTime(days, ns int64) temporalTime {
	days += ns / nsDay
	ns %= nsDay
	if ns < 0 {
		days--
		ns += nsDay
	}
	return temporalTime{days, ns}
}

func (a temporalTime) add(b temporalTime) temporalTime { return balanceTime(a.days+b.days, a.ns+b.ns) }
func (a temporalTime) sub(b temporalTime) temporalTime { return balanceTime(a.days-b.days, a.ns-b.ns) }
func (a temporalTime) addNS(ns int64) temporalTime     { return balanceTime(a.days, a.ns+ns) }
func (a temporalTime) neg() temporalTime               { return balanceTime(-a.days, -a.ns) }
func (a temporalTime) cmp(b temporalTime) int {
	if a.days != b.days {
		return cmp.Compare(a.days, b.days)
	}
	return cmp.Compare(a.ns, b.ns)
}
func (a temporalTime) sign() int      { return a.cmp(temporalTime{}) }
func (a temporalTime) seconds() int64 { return a.days*86400 + a.ns/nsSecond }
func (a temporalTime) millis() int64  { return a.days*86400000 + a.ns/1000000 }
func (a temporalTime) validInstant() bool {
	return a.days >= -maxInstantDay && (a.days < maxInstantDay || a.days == maxInstantDay && a.ns == 0)
}
func (a temporalTime) validDate() bool { return a.days >= -maxInstantDay-1 && a.days <= maxInstantDay }
func (a temporalTime) validDateTime() bool {
	return a.validDate() && (a.days != -maxInstantDay-1 || a.ns > 0)
}
func (a temporalTime) validYearMonth() bool {
	// First of April -271821 through the end of September +275760.
	return a.days >= -maxInstantDay-19 && a.days <= maxInstantDay+17
}

func fromUnix(sec, ns int64) temporalTime {
	return balanceTime(sec/86400, sec%86400*nsSecond+ns)
}

func temporalNow() temporalTime {
	now := time.Now()
	return fromUnix(now.Unix(), int64(now.Nanosecond()))
}

func (r *Runtime) epochMillis(n float64) temporalTime {
	if n != math.Trunc(n) || math.Abs(n) > maxTimeMs {
		panic(r.newRangeError("Invalid epoch milliseconds"))
	}
	ms := int64(n)
	return balanceTime(ms/86400000, ms%86400000*1000000)
}

func (r *Runtime) epochNanos(v Value) temporalTime {
	n := r.toBigInt(v)
	if n.IsInt64() {
		return balanceTime(0, n.Int64())
	}
	var days, ns big.Int
	if n.BitLen() <= 73 {
		days.DivMod(n, big.NewInt(nsDay), &ns)
		t := temporalTime{days.Int64(), ns.Int64()}
		if t.validInstant() {
			return t
		}
	}
	panic(r.newRangeError("Invalid epoch nanoseconds"))
}

func (a temporalTime) bigNanos() *big.Int {
	if a.days >= -106751 && a.days <= 106750 {
		return big.NewInt(a.days*nsDay + a.ns)
	}
	n := new(big.Int).Mul(big.NewInt(a.days), big.NewInt(nsDay))
	return n.Add(n, big.NewInt(a.ns))
}

// Unit order also indexes the internal fields of Temporal.Duration.
type temporalUnit int

const (
	unitYear temporalUnit = iota
	unitMonth
	unitWeek
	unitDay
	unitHour
	unitMinute
	unitSecond
	unitMillisecond
	unitMicrosecond
	unitNanosecond
	unitAuto
	unitUnset
)

var unitNS = [...]int64{unitDay: nsDay, nsHour, nsMinute, nsSecond, 1000000, 1000, 1}
var unitsPerParent = [...]int64{unitHour: 24, 60, 60, 1000, 1000, 1000}

func timeField(ns int64, unit temporalUnit) int {
	return int(ns / unitNS[unit] % unitsPerParent[unit])
}

// Temporal rounds a magnitude away from zero or towards zero according
// to the sign, comparison with the midpoint and parity of the quotient.
func roundUp(mode string, negative bool, half int, odd bool) bool {
	switch mode {
	case "ceil":
		return !negative
	case "floor":
		return negative
	case "expand":
		return true
	case "trunc":
		return false
	}
	if half != 0 {
		return half > 0
	}
	switch mode {
	case "halfCeil":
		return !negative
	case "halfFloor":
		return negative
	case "halfEven":
		return odd
	case "halfExpand":
		return true
	}
	return false
}

func negateRounding(mode string) string {
	switch mode {
	case "ceil":
		return "floor"
	case "floor":
		return "ceil"
	case "halfCeil":
		return "halfFloor"
	case "halfFloor":
		return "halfCeil"
	}
	return mode
}

// RoundTime and RoundTemporalInstant round within a day, so even a
// negative epoch uses the positive rounding mode.
func roundClock(ns, step int64, mode string) int64 {
	q, rem := ns/step, ns%step
	if rem != 0 && roundUp(mode, false, cmp.Compare(rem*2, step), q%2 != 0) {
		q++
	}
	return q * step
}

func (t temporalTime) roundClock(step int64, mode string) temporalTime {
	if step == 1 {
		return t
	}
	return balanceTime(t.days, roundClock(t.ns, step, mode))
}

// roundElapsed is for signed time durations. Sub-day steps divide the
// day evenly. Day increments can be as large as a billion.
func (t temporalTime) roundElapsed(unit temporalUnit, inc int64, mode string) temporalTime {
	if t.days < 0 {
		return t.neg().roundElapsed(unit, inc, negateRounding(mode)).neg()
	}
	if unit == unitDay {
		q, rem := t.days/inc, t.days%inc
		half := cmp.Compare(2*rem+2*t.ns/nsDay, inc)
		if half == 0 && 2*t.ns%nsDay != 0 {
			half = 1
		}
		if (rem != 0 || t.ns != 0) && roundUp(mode, false, half, q%2 != 0) {
			q++
		}
		return temporalTime{days: q * inc}
	}
	step := unitNS[unit] * inc
	if mode == "halfEven" && t.days%2 != 0 && nsDay/step%2 != 0 && t.ns%step*2 == step {
		// An odd number of increments per day flips the parity.
		return balanceTime(t.days, roundClock(t.ns+step, step, mode)-step)
	}
	return t.roundClock(step, mode)
}

func (r *Runtime) temporalUnit(v Value) temporalUnit {
	if v.IsUndefined() {
		return unitUnset
	}
	s := r.toString(v).String()
	if s == "auto" {
		return unitAuto
	}
	for i, u := range durationUnits {
		if s == u.unit || s == u.name {
			return temporalUnit(i)
		}
	}
	panic(r.newRangeError("Invalid Temporal unit: %s", s))
}

func (r *Runtime) roundingIncrement(opts *Object) int64 {
	v := r.optGet(opts, "roundingIncrement")
	if v.IsUndefined() {
		return 1
	}
	n := math.Trunc(r.toNumber(v))
	if !(n >= 1 && n <= 1e9) {
		panic(r.newRangeError("Invalid rounding increment"))
	}
	return int64(n)
}

func (r *Runtime) roundingMode(opts *Object, def string) string {
	return r.getStringOption(opts, "roundingMode", "Temporal", roundingModes, def)
}

func (r *Runtime) validateIncrement(unit temporalUnit, inc int64, instant bool) {
	if unit <= unitDay {
		return
	}
	maximum := unitsPerParent[unit]
	if instant {
		maximum = nsDay / unitNS[unit]
	}
	if maximum%inc != 0 || !instant && inc == maximum {
		panic(r.newRangeError("Invalid rounding increment"))
	}
}

func (r *Runtime) overflow(o *Object) bool {
	return r.getStringOption(o, "overflow", "Temporal", []string{"constrain", "reject"}, "constrain") == "reject"
}

type roundingSettings struct {
	largest, smallest temporalUnit
	mode              string
	inc               int64
}

func (r *Runtime) differenceSettings(kind temporalKind, options Value, since bool) roundingSettings {
	opts := r.getOptionsObject(options)
	large := r.temporalUnit(r.optGet(opts, "largestUnit"))
	inc := r.roundingIncrement(opts)
	mode := r.roundingMode(opts, "trunc")
	small := r.temporalUnit(r.optGet(opts, "smallestUnit"))
	first, last, def := unitYear, unitNanosecond, unitDay
	switch kind {
	case temporalPlainDate:
		last = unitDay
	case temporalPlainYearMonth:
		last, def = unitMonth, unitYear
	case temporalInstant:
		first, def = unitHour, unitSecond
	case temporalPlainTime:
		first, def = unitHour, unitHour
	case temporalZonedDateTime:
		def = unitHour
	}
	if small == unitUnset {
		small = last
	}
	if large >= unitAuto {
		large = min(small, def)
	}
	if large < first || small > last || large > small {
		panic(r.newRangeError("Invalid unit for Temporal difference"))
	}
	r.validateIncrement(small, inc, false)
	if since {
		mode = negateRounding(mode)
	}
	return roundingSettings{large, small, mode, inc}
}
