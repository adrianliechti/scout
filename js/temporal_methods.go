package js

// The shared prototype operations always use the method's own realm and
// check the receiver before touching arguments or invoking user code.
func (r *Runtime) initTemporalMethods(p *Object, k temporalKind) {
	method := func(name string, length int, f func(*Runtime, temporalValue, []Value) Value) {
		r.defineFunc(p, name, length, func(r *Runtime, this Value, args []Value) Value {
			return f(r, r.thisTemporal(this, k), args)
		})
	}
	method("equals", 1, func(r *Runtime, x temporalValue, args []Value) Value {
		y := r.toTemporal(x.kind, arg(args, 0), Undefined)
		return Bool(x.instant() == y.instant() && x.cal == y.cal && x.zone.equal(y.zone))
	})
	method("toString", 0, func(r *Runtime, x temporalValue, args []Value) Value {
		return x.toString(r, arg(args, 0))
	})
	method("toJSON", 0, func(r *Runtime, x temporalValue, args []Value) Value {
		return x.toString(r, Undefined)
	})
	method("toLocaleString", 0, func(r *Runtime, x temporalValue, args []Value) Value {
		return r.temporalLocaleString(x, arg(args, 0), arg(args, 1))
	})
	if k != temporalInstant {
		method("with", 1, func(r *Runtime, x temporalValue, args []Value) Value {
			return r.newTemporal(x.with(r, arg(args, 0), arg(args, 1)), nil)
		})
	}
	if k != temporalPlainMonthDay {
		for _, name := range [...]string{"add", "subtract"} {
			method(name, 1, func(r *Runtime, x temporalValue, args []Value) Value {
				d := r.toDuration(arg(args, 0))
				if name == "subtract" {
					d = d.negated()
				}
				reject := false
				if x.kind.hasDate() {
					reject = r.overflow(r.getOptionsObject(arg(args, 1)))
				}
				return r.newTemporal(x.addDuration(r, d, reject), nil)
			})
		}
		for _, name := range [...]string{"until", "since"} {
			method(name, 1, func(r *Runtime, x temporalValue, args []Value) Value {
				y := r.toTemporal(x.kind, arg(args, 0), Undefined)
				if x.cal != y.cal {
					panic(r.newRangeError("Cannot compare different calendars"))
				}
				since := name == "since"
				opts := r.differenceSettings(x.kind, arg(args, 1), since)
				d := x.difference(r, y, opts)
				if since {
					d = d.negated()
				}
				return r.newDuration(d, nil)
			})
		}
	}
	if k.hasClock() || k == temporalInstant {
		method("round", 1, func(r *Runtime, x temporalValue, args []Value) Value {
			return r.newTemporal(x.round(r, arg(args, 0)), nil)
		})
	}
	if k == temporalPlainDate || k == temporalPlainDateTime || k == temporalZonedDateTime {
		method("withCalendar", 1, func(r *Runtime, x temporalValue, args []Value) Value {
			x.cal = r.toTemporalCalendar(arg(args, 0))
			return r.newTemporal(x, nil)
		})
	}
	if k == temporalPlainDateTime || k == temporalZonedDateTime {
		method("toPlainDate", 0, func(r *Runtime, x temporalValue, args []Value) Value {
			return r.newTemporal(x.plain(temporalPlainDate), nil)
		})
		method("toPlainTime", 0, func(r *Runtime, x temporalValue, args []Value) Value {
			return r.newTemporal(x.plain(temporalPlainTime), nil)
		})
		method("withPlainTime", 0, func(r *Runtime, x temporalValue, args []Value) Value {
			return r.newTemporal(x.withTime(r, arg(args, 0)), nil)
		})
	}
	switch k {
	case temporalInstant:
		method("toZonedDateTimeISO", 1, func(r *Runtime, x temporalValue, args []Value) Value {
			x.zone = r.toTemporalZone(arg(args, 0))
			return r.newTemporal(x.inZone(x.temporalTime), nil)
		})
	case temporalZonedDateTime:
		method("toInstant", 0, func(r *Runtime, x temporalValue, args []Value) Value {
			return r.newTemporal(temporalValue{kind: temporalInstant, temporalTime: x.instant()}, nil)
		})
		method("toPlainDateTime", 0, func(r *Runtime, x temporalValue, args []Value) Value {
			return r.newTemporal(x.plain(temporalPlainDateTime), nil)
		})
		method("withTimeZone", 1, func(r *Runtime, x temporalValue, args []Value) Value {
			x.zone = r.toTemporalZone(arg(args, 0))
			return r.newTemporal(x.inZone(x.instant()), nil)
		})
		method("startOfDay", 0, func(r *Runtime, x temporalValue, args []Value) Value {
			return r.newTemporal(x.inZone(x.zone.start(r, x.days)), nil)
		})
		method("getTimeZoneTransition", 1, func(r *Runtime, x temporalValue, args []Value) Value {
			return r.zoneTransition(x, arg(args, 0))
		})
	case temporalPlainDateTime:
		method("toZonedDateTime", 1, func(r *Runtime, x temporalValue, args []Value) Value {
			x.zone = r.toTemporalZone(arg(args, 0))
			dis := r.disambiguation(r.getOptionsObject(arg(args, 1)))
			return r.newTemporal(x.inZone(x.zone.resolve(r, x.temporalTime, dis)), nil)
		})
	case temporalPlainDate:
		method("toPlainDateTime", 0, func(r *Runtime, x temporalValue, args []Value) Value {
			x.kind = temporalPlainDateTime
			return r.newTemporal(x.withTime(r, arg(args, 0)), nil)
		})
		method("toPlainYearMonth", 0, func(r *Runtime, x temporalValue, args []Value) Value {
			return r.newTemporal(x.partialDate(r, temporalPlainYearMonth), nil)
		})
		method("toPlainMonthDay", 0, func(r *Runtime, x temporalValue, args []Value) Value {
			return r.newTemporal(x.partialDate(r, temporalPlainMonthDay), nil)
		})
		method("toZonedDateTime", 1, func(r *Runtime, x temporalValue, args []Value) Value {
			item, time := arg(args, 0), Undefined
			if item.IsObject() {
				if v := r.optGet(item.obj(), "timeZone"); !v.IsUndefined() {
					x.zone = r.toTemporalZone(v)
					time = r.optGet(item.obj(), "plainTime")
				}
			}
			if x.zone == nil {
				x.zone = r.toTemporalZone(item)
			}
			return r.newTemporal(x.withTime(r, time), nil)
		})
	case temporalPlainYearMonth, temporalPlainMonthDay:
		method("toPlainDate", 1, func(r *Runtime, x temporalValue, args []Value) Value {
			return r.newTemporal(x.completeDate(r, arg(args, 0)), nil)
		})
	}
}

func (x temporalValue) withTime(r *Runtime, v Value) temporalValue {
	if v.IsUndefined() {
		if x.zone != nil {
			return x.inZone(x.zone.start(r, x.days))
		}
		x.ns = 0
	} else {
		x.ns = r.toTemporal(temporalPlainTime, v, Undefined).ns
		if x.zone != nil {
			if x.kind == temporalPlainDate && !x.validDateTime() {
				panic(r.newRangeError("Invalid date-time"))
			}
			return x.inZone(x.zone.resolve(r, x.temporalTime, "compatible"))
		}
	}
	return x
}

func (x temporalValue) round(r *Runtime, v Value) temporalValue {
	if v.IsUndefined() {
		panic(r.newTypeError("roundTo is required"))
	}
	var unit temporalUnit
	mode, inc := "halfExpand", int64(1)
	if v.IsString() {
		unit = r.temporalUnit(v)
	} else {
		opts := r.getOptionsObject(v)
		inc = r.roundingIncrement(opts)
		mode = r.roundingMode(opts, mode)
		unit = r.temporalUnit(r.optGet(opts, "smallestUnit"))
	}
	if unit == unitUnset {
		panic(r.newRangeError("smallestUnit is required"))
	}
	if unit < unitDay || unit > unitNanosecond || unit == unitDay && (inc != 1 || x.kind == temporalPlainTime || x.kind == temporalInstant) {
		panic(r.newRangeError("Invalid rounding unit or increment"))
	}
	r.validateIncrement(unit, inc, x.kind == temporalInstant)
	step := unitNS[unit] * inc
	if step == 1 {
		return x
	}
	if x.kind == temporalZonedDateTime {
		return x.roundZoned(r, unit, step, mode)
	}
	x.temporalTime = x.temporalTime.roundTime(step, mode, x.kind == temporalInstant)
	if x.kind == temporalPlainTime {
		x.days = 0
	}
	return x
}
