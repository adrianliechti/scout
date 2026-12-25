package js

import (
	"math"
	"math/big"
	"math/bits"
)

// Duration retains the ten individual Number fields. They need not be
// balanced, and subsecond counts may be larger than a safe integer.
type temporalDurationFields [10]float64

func (d temporalDurationFields) largest() temporalUnit {
	for i, v := range d {
		if v != 0 {
			return temporalUnit(i)
		}
	}
	return unitNanosecond
}

func (d temporalDurationFields) sign() int {
	for _, v := range d {
		if v < 0 {
			return -1
		}
		if v > 0 {
			return 1
		}
	}
	return 0
}

func (d temporalDurationFields) negated() temporalDurationFields {
	for i, n := range d {
		if n != 0 {
			d[i] = -n
		}
	}
	return d
}

// Split a large integral float at a day boundary without losing low
// digits to floating-point division. For an already bounded duration the
// quotient is at most 2^53 / 86400 and therefore fits in one word.
func splitDurationField(n float64, perDay int64) (int64, int64) {
	if n < 1<<63 {
		return int64(n) / perDay, int64(n) % perDay
	}
	b := math.Float64bits(n)
	mantissa := b&((1<<52)-1) | 1<<52
	shift := int(b>>52) - 1023 - 52
	q, rem := bits.Div64(mantissa>>(64-shift), mantissa<<shift, uint64(perDay))
	return int64(q), int64(rem)
}

func (d temporalDurationFields) elapsed(first temporalUnit) temporalTime {
	var days, ns int64
	for i := first; i <= unitNanosecond; i++ {
		if d[i] == 0 {
			continue
		}
		perDay := nsDay / unitNS[i]
		n := math.Abs(d[i])
		var q, rem int64
		if n < float64(perDay) {
			rem = int64(n)
		} else {
			q, rem = splitDurationField(n, perDay)
		}
		if d[i] < 0 {
			q, rem = -q, -rem
		}
		days += q
		ns += rem * unitNS[i]
	}
	return balanceTime(days, ns)
}

func (t temporalTime) validDuration() bool {
	if t.days < 0 {
		t = t.neg()
	}
	return t.seconds() < 1<<53
}

func (d temporalDurationFields) checked(r *Runtime) temporalDurationFields {
	sign := d.sign()
	for i, n := range d {
		if n == 0 {
			continue
		}
		if sign < 0 && n > 0 || sign > 0 && n < 0 {
			panic(r.newRangeError("Duration fields must have the same sign"))
		}
		if i < int(unitDay) {
			if math.Abs(n) >= 1<<32 {
				panic(r.newRangeError("Calendar unit out of range"))
			}
		} else if math.Abs(n) > float64(1<<53)*float64(nsSecond)/float64(unitNS[i]) {
			panic(r.newRangeError("Duration out of range"))
		}
	}
	if !d.elapsed(unitDay).validDuration() {
		panic(r.newRangeError("Duration out of range"))
	}
	return d
}

// TemporalDurationFromInternal. One fused multiply-add gives the
// correctly rounded result even for unsafe subsecond counts.
func (t temporalTime) duration(largest temporalUnit) temporalDurationFields {
	var d temporalDurationFields
	neg := t.days < 0
	if neg {
		t = t.neg()
	}
	largest = max(largest, unitDay)
	scale := unitNS[largest]
	d[largest] = math.FMA(float64(t.days), float64(nsDay/scale), float64(t.ns/scale))
	for u := largest + 1; u <= unitNanosecond; u++ {
		d[u] = float64(timeField(t.ns, u))
	}
	if neg {
		return d.negated()
	}
	return d
}

func (t temporalTime) total(u temporalUnit) float64 {
	scale := unitNS[u]
	if t.days >= -104 && t.days < 104 {
		return float64(t.days*nsDay+t.ns) / float64(scale)
	}
	if t.ns%scale == 0 {
		return math.FMA(float64(t.days), float64(nsDay/scale), float64(t.ns/scale))
	}
	// Avoid double rounding a large fractional total.
	n, _ := new(big.Rat).SetFrac(t.bigNanos(), big.NewInt(scale)).Float64()
	return n
}

func durationData(v Value) *temporalDurationFields {
	if !v.IsObject() {
		return nil
	}
	d, _ := v.obj().internal().(*temporalDurationFields)
	return d
}

func (r *Runtime) durationInteger(v Value) float64 {
	n := r.toNumber(v)
	if n != math.Trunc(n) || math.IsInf(n, 0) {
		panic(r.newRangeError("Duration fields must be finite integers"))
	}
	return n + 0
}

// ToTemporalPartialDurationRecord reads and converts in alphabetical
// order, leaving missing fields unchanged for Duration.prototype.with.
func (r *Runtime) readDuration(v Value, d temporalDurationFields) temporalDurationFields {
	if !v.IsObject() {
		panic(r.newTypeError("Expected duration fields"))
	}
	any := false
	for _, i := range [...]temporalUnit{unitDay, unitHour, unitMicrosecond, unitMillisecond, unitMinute, unitMonth, unitNanosecond, unitSecond, unitWeek, unitYear} {
		x := r.optGet(v.obj(), durationUnits[i].name)
		if !x.IsUndefined() {
			d[i] = r.durationInteger(x)
			any = true
		}
	}
	if !any {
		panic(r.newTypeError("No duration fields"))
	}
	return d
}

func (r *Runtime) toDuration(v Value) temporalDurationFields {
	if d := durationData(v); d != nil {
		return *d
	}
	if v.IsString() {
		d, ok := parseDuration(v.str().String())
		if !ok {
			panic(r.newRangeError("Invalid duration string"))
		}
		return d.checked(r)
	}
	return r.readDuration(v, temporalDurationFields{}).checked(r)
}

func (r *Runtime) newDuration(d temporalDurationFields, nt *Object) Value {
	return temporalObject(r, temporalDuration, d.checked(r), nt)
}

func (r *Runtime) thisDuration(v Value) temporalDurationFields {
	d := durationData(v)
	if d == nil {
		panic(r.newTypeError("Incompatible receiver for Temporal.Duration"))
	}
	return *d
}

func (r *Runtime) initTemporalDuration(ctor, p *Object) {
	r.defineFunc(ctor, "from", 1, func(r *Runtime, this Value, args []Value) Value {
		return temporalObject(r, temporalDuration, r.toDuration(arg(args, 0)), nil)
	})
	r.defineFunc(ctor, "compare", 2, func(r *Runtime, this Value, args []Value) Value {
		a, b := r.toDuration(arg(args, 0)), r.toDuration(arg(args, 1))
		relative := r.relativeTo(r.getOptionsObject(arg(args, 2)))
		if a == b {
			return Int(0)
		}
		largest := min(a.largest(), b.largest())
		if relative.zone != nil && largest <= unitDay {
			return Int(int64(relative.addDuration(r, a, false).instant().cmp(relative.addDuration(r, b, false).instant())))
		}
		if largest < unitDay {
			if relative.kind == temporalRelative {
				panic(r.newRangeError("Calendar units require relativeTo"))
			}
			a = relative.calendarDays(r, a)
			b = relative.calendarDays(r, b)
		}
		return Int(int64(a.elapsed(unitDay).cmp(b.elapsed(unitDay))))
	})
	for i, u := range durationUnits {
		r.defineGetter(p, r.atoms.internGo(u.name), u.name, func(r *Runtime, this Value, args []Value) Value {
			return Number(r.thisDuration(this)[i])
		}, nil)
	}
	r.defineGetter(p, r.atoms.internGo("sign"), "sign", func(r *Runtime, this Value, args []Value) Value {
		return Int(int64(r.thisDuration(this).sign()))
	}, nil)
	r.defineGetter(p, r.atoms.internGo("blank"), "blank", func(r *Runtime, this Value, args []Value) Value {
		return Bool(r.thisDuration(this).sign() == 0)
	}, nil)
	r.defineFunc(p, "with", 1, func(r *Runtime, this Value, args []Value) Value {
		d := r.thisDuration(this)
		return r.newDuration(r.readDuration(arg(args, 0), d), nil)
	})
	for _, name := range [...]string{"negated", "abs"} {
		r.defineFunc(p, name, 0, func(r *Runtime, this Value, args []Value) Value {
			d := r.thisDuration(this)
			if name == "negated" || d.sign() < 0 {
				d = d.negated()
			}
			return temporalObject(r, temporalDuration, d, nil)
		})
	}
	for _, name := range [...]string{"add", "subtract"} {
		r.defineFunc(p, name, 1, func(r *Runtime, this Value, args []Value) Value {
			a, b := r.thisDuration(this), r.toDuration(arg(args, 0))
			if name == "subtract" {
				b = b.negated()
			}
			largest := min(a.largest(), b.largest())
			if largest < unitDay {
				panic(r.newRangeError("Calendar units cannot be added without a date"))
			}
			t := a.elapsed(unitDay).add(b.elapsed(unitDay))
			if !t.validDuration() {
				panic(r.newRangeError("Duration out of range"))
			}
			return r.newDuration(t.duration(largest), nil)
		})
	}
	r.defineFunc(p, "round", 1, func(r *Runtime, this Value, args []Value) Value {
		return r.newDuration(r.thisDuration(this).round(r, arg(args, 0)), nil)
	})
	r.defineFunc(p, "total", 1, func(r *Runtime, this Value, args []Value) Value {
		return Number(r.thisDuration(this).total(r, arg(args, 0)))
	})
	r.defineFunc(p, "toString", 0, func(r *Runtime, this Value, args []Value) Value {
		return r.thisDuration(this).toString(r, arg(args, 0))
	})
	r.defineFunc(p, "toJSON", 0, func(r *Runtime, this Value, args []Value) Value {
		return r.thisDuration(this).toString(r, Undefined)
	})
	r.defineFunc(p, "toLocaleString", 0, func(r *Runtime, this Value, args []Value) Value {
		d := r.thisDuration(this)
		return r.durationLocaleString(d, arg(args, 0), arg(args, 1))
	})
}

// The sentinel temporalRelative means that no starting date was given.
// Plain relative dates act as date-times at midnight.
func (r *Runtime) relativeTo(o *Object) temporalValue {
	v := r.optGet(o, "relativeTo")
	if v.IsUndefined() {
		return temporalValue{kind: temporalRelative}
	}
	x := r.toTemporal(temporalRelative, v, Undefined)
	if x.kind == temporalPlainDate {
		x.kind = temporalPlainDateTime
	}
	return x
}

func (d temporalDurationFields) round(r *Runtime, v Value) temporalDurationFields {
	if v.IsUndefined() {
		panic(r.newTypeError("roundTo is required"))
	}
	var o *Object
	if !v.IsString() {
		o = r.getOptionsObject(v)
	}
	large := r.temporalUnit(r.optGet(o, "largestUnit"))
	relative := r.relativeTo(o)
	inc := r.roundingIncrement(o)
	mode := r.roundingMode(o, "halfExpand")
	if o != nil {
		v = r.optGet(o, "smallestUnit")
	}
	small := r.temporalUnit(v)
	if small == unitAuto || large == unitUnset && small == unitUnset {
		panic(r.newRangeError("Invalid rounding unit"))
	}
	if small == unitUnset {
		small = unitNanosecond
	}
	if large >= unitAuto {
		large = min(d.largest(), small)
	}
	if large > small || small <= unitDay && large != small && inc != 1 {
		panic(r.newRangeError("Invalid duration rounding options"))
	}
	r.validateIncrement(small, inc, false)
	if relative.kind != temporalRelative {
		if relative.zone == nil && d.sign() == 0 {
			return temporalDurationFields{}
		}
		relative.checked(r)
		target := relative.addDuration(r, d, false)
		return relative.difference(r, target, roundingSettings{large, small, mode, inc})
	}
	if min(large, d.largest()) < unitDay {
		panic(r.newRangeError("Calendar units require relativeTo"))
	}
	t := d.elapsed(unitDay).roundElapsed(small, inc, mode)
	if !t.validDuration() {
		panic(r.newRangeError("Duration out of range"))
	}
	return t.duration(large)
}

func (d temporalDurationFields) total(r *Runtime, v Value) float64 {
	if v.IsUndefined() {
		panic(r.newTypeError("totalOf is required"))
	}
	var o *Object
	if !v.IsString() {
		o = r.getOptionsObject(v)
	}
	relative := r.relativeTo(o)
	if !v.IsString() {
		v = r.optGet(o, "unit")
	}
	unit := r.temporalUnit(v)
	if unit == unitUnset {
		panic(r.newRangeError("unit is required"))
	}
	if unit == unitAuto {
		panic(r.newRangeError("Invalid unit"))
	}
	if relative.kind != temporalRelative {
		if relative.zone == nil && d.sign() == 0 {
			return 0
		}
		relative.checked(r)
		target := relative.addDuration(r, d, false)
		if unit < unitDay || unit == unitDay && relative.zone != nil {
			return relative.relativeTotal(r, target, unit)
		}
		return target.instant().sub(relative.instant()).total(unit)
	}
	if min(unit, d.largest()) < unitDay {
		panic(r.newRangeError("Calendar units require relativeTo"))
	}
	return d.elapsed(unitDay).total(unit)
}
