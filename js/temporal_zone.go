package js

import (
	"sync"
	"time"

	"github.com/adrianliechti/scout/js/internal/intl"
)

// A zone preserves the spelling of IANA links. The finite set of named
// zones and minute offsets is shared by all realms. Never retain an input
// substring (which may be part of a much larger ISO string) as a key.
type temporalZone struct {
	id    string
	name  *String
	loc   *time.Location // nil for offset zones
	fixed int64
}

var (
	utcZone       = &temporalZone{id: "UTC", name: sharedString("UTC"), loc: time.UTC}
	temporalZones sync.Map // IANA spelling (string) or offset minutes (int) -> *temporalZone
)

func lookupTemporalZone(id string) *temporalZone {
	if id == "UTC" {
		return utcZone
	}
	// All three offset spellings share a cache entry. Only construct
	// the normalized identifier on a miss.
	if minutes, ok := intl.ParseOffsetZone(id); ok {
		if cached, ok := temporalZones.Load(minutes); ok {
			return cached.(*temporalZone)
		}
		id, _ = intl.CanonicalZone(id)
		z := &temporalZone{id: id, name: sharedString(id), fixed: int64(minutes) * nsMinute}
		actual, _ := temporalZones.LoadOrStore(minutes, z)
		return actual.(*temporalZone)
	}
	if cached, ok := temporalZones.Load(id); ok {
		return cached.(*temporalZone)
	}
	name, ok := intl.ZoneIdentifier(id)
	if !ok {
		return nil
	}
	if name == "UTC" {
		return utcZone
	}
	if name != id {
		if cached, ok := temporalZones.Load(name); ok {
			return cached.(*temporalZone)
		}
	}
	z := &temporalZone{id: name, name: sharedString(name), loc: intl.LoadZone(name)}
	actual, _ := temporalZones.LoadOrStore(name, z)
	return actual.(*temporalZone)
}

func (r *Runtime) systemZone() *temporalZone {
	loc := r.zone()
	if loc == time.UTC {
		return utcZone
	}
	// Honor the embedder's location, even when it is a fixed offset
	// whose display name is also a valid IANA identifier.
	if z := r.localZone; z != nil && z.loc == loc {
		return z
	}
	id := r.TimeZoneName()
	r.localZone = &temporalZone{id: id, name: NewString(id), loc: loc}
	return r.localZone
}

func (r *Runtime) temporalZoneID(id string) *temporalZone {
	if z := lookupTemporalZone(id); z != nil {
		return z
	}
	panic(r.newRangeError("Invalid time zone: %s", id))
}

func (r *Runtime) toTemporalZone(v Value) *temporalZone {
	if x := temporalData(v); x != nil && x.kind == temporalZonedDateTime {
		return x.zone
	}
	if !v.IsString() {
		panic(r.newTypeError("Expected a time zone string or ZonedDateTime"))
	}
	id := v.str().String()
	if z := lookupTemporalZone(id); z != nil {
		return z
	}
	if s, ok := parseTemporal(id, temporalAny); ok {
		if s.zone != "" {
			return r.temporalZoneID(s.zone)
		}
		if s.offset.z {
			return utcZone
		}
		if s.offset.present && s.offset.matchMinutes {
			return r.temporalZoneID(string(appendOffset(nil, s.offset.ns, false)))
		}
	}
	panic(r.newRangeError("Invalid time zone: %s", id))
}

func (z *temporalZone) equal(other *temporalZone) bool {
	if z == other {
		return true
	}
	if z == nil || other == nil {
		return false
	}
	if z.id == other.id {
		return true
	}
	if z.loc == nil || other.loc == nil {
		return false
	}
	// These US zones follow federal rules only. tzdata 2026d
	// restored them as distinct zones, unlike older CLDR releases.
	if federalZone(z.id) || federalZone(other.id) {
		return false
	}
	a, ok := intl.CanonicalZone(z.id)
	b, ok2 := intl.CanonicalZone(other.id)
	return ok && ok2 && a == b
}

func federalZone(id string) bool {
	switch id {
	case "EST5EDT", "CST6CDT", "MST7MDT", "PST8PDT":
		return true
	}
	return false
}

func (z *temporalZone) offsetAt(t temporalTime) int64 {
	if z.loc == nil || z.loc == time.UTC {
		return z.fixed
	}
	_, off := time.Unix(t.seconds(), 0).In(z.loc).Zone()
	return int64(off) * nsSecond
}

func (r *Runtime) disambiguation(opts *Object) string {
	return r.getStringOption(opts, "disambiguation", "Temporal", []string{"compatible", "earlier", "later", "reject"}, "compatible")
}

func (r *Runtime) offsetOption(opts *Object, def string) string {
	return r.getStringOption(opts, "offset", "Temporal", []string{"prefer", "use", "ignore", "reject"}, def)
}

func roundOffset(ns int64) int64 {
	if ns < 0 {
		return -roundOffset(-ns)
	}
	return (ns + nsMinute/2) / nsMinute * nsMinute
}

func (off utcOffset) matches(ns int64) bool {
	return off.ns == ns || off.matchMinutes && off.ns == roundOffset(ns)
}

// InterpretISODateTimeOffset and DisambiguatePossibleEpochNanoseconds.
// IANA changes are more than a day apart. Try the offsets on either side
// of the wall time and verify each against the corresponding instant.
// Folds have two candidates and gaps have none.
func (z *temporalZone) interpret(r *Runtime, wall temporalTime, off utcOffset, disambiguation, option string, startOfDay bool) temporalTime {
	if off.z || off.present && option == "use" {
		return wall.addNS(-off.ns)
	}
	useOffset := off.present && option != "ignore"
	if useOffset && (wall.days < -maxInstantDay || wall.days > maxInstantDay) {
		panic(r.newRangeError("Wall time out of range"))
	}
	before := z.offsetAt(wall.addNS(-nsDay))
	after := z.offsetAt(wall.addNS(nsDay))
	a := wall.addNS(-before)
	if before == after {
		if useOffset && option == "reject" && !off.matches(before) {
			panic(r.newRangeError("Offset does not match the time zone"))
		}
		return a
	}
	b := wall.addNS(-after)
	okA, okB := z.offsetAt(a) == before, z.offsetAt(b) == after
	if useOffset {
		if okA && off.matches(before) {
			return a
		}
		if okB && off.matches(after) {
			return b
		}
		if option == "reject" {
			panic(r.newRangeError("Offset does not match the time zone"))
		}
	}
	if okA != okB {
		if okA {
			return a
		}
		return b
	}
	if disambiguation == "reject" {
		panic(r.newRangeError("Ambiguous or nonexistent local time"))
	}
	if okA { // overlap, before is the larger offset
		if disambiguation == "later" {
			return b
		}
		return a
	}
	if startOfDay {
		// A gap may have begun on the previous day. The start of the
		// date is the transition itself, not midnight plus the gap.
		start, _ := time.Unix(a.seconds(), 0).In(z.loc).ZoneBounds()
		return fromUnix(start.Unix(), 0)
	}
	if disambiguation == "earlier" {
		return b
	}
	return a
}

func (z *temporalZone) resolve(r *Runtime, t temporalTime, disambiguation string) temporalTime {
	return z.interpret(r, t, utcOffset{}, disambiguation, "", false)
}

func (z *temporalZone) start(r *Runtime, days int64) temporalTime {
	start := z.interpret(r, temporalTime{days: days}, utcOffset{}, "compatible", "", true)
	if !start.validInstant() {
		panic(r.newRangeError("Day is outside the supported range"))
	}
	return start
}

func (z *temporalZone) dayLength(r *Runtime, day int64) int64 {
	a, b := z.start(r, day), z.start(r, day+1)
	return (b.days-a.days)*nsDay + b.ns - a.ns
}

// transition skips abbreviation-only changes and the synthetic year
// boundaries in the POSIX extension at the end of a TZif file.
func (z *temporalZone) transition(t temporalTime, next bool) (temporalTime, bool) {
	if z.loc == nil || z.loc == time.UTC {
		return temporalTime{}, false
	}
	sec := t.seconds()
	if !next && t.ns%nsSecond == 0 {
		sec--
	}
	const maxSec = maxInstantDay * 86400
	for sec >= -maxSec && sec <= maxSec {
		start, end := time.Unix(sec, 0).In(z.loc).ZoneBounds()
		bound := end
		if !next {
			bound = start
		}
		if bound.IsZero() {
			break
		}
		n := bound.Unix()
		if n <= -maxSec || n > maxSec {
			break
		}
		if next && n <= sec {
			// Go's recurring rule may end at day 365 in a leap year.
			sec += 86400
			continue
		}
		if !next && n > sec {
			break
		}
		if z.offsetAt(fromUnix(n-1, 0)) != z.offsetAt(fromUnix(n, 0)) {
			return fromUnix(n, 0), true
		}
		if next {
			sec = n
		} else {
			sec = n - 1
		}
	}
	return temporalTime{}, false
}

func (r *Runtime) zoneTransition(x temporalValue, arg Value) Value {
	if arg.IsUndefined() {
		panic(r.newTypeError("Direction is required"))
	}
	var direction string
	if arg.IsString() {
		direction = arg.str().String()
	} else {
		v := r.optGet(r.getOptionsObject(arg), "direction")
		if v.IsUndefined() {
			panic(r.newRangeError("direction is required"))
		}
		direction = r.toString(v).String()
	}
	if direction != "next" && direction != "previous" {
		panic(r.newRangeError("Invalid transition direction"))
	}
	t, ok := x.zone.transition(x.instant(), direction == "next")
	if !ok {
		return Null
	}
	return r.newTemporal(x.inZone(t), nil)
}

// Round a zoned wall time using its original offset when it is ambiguous.
// Days instead use the elapsed time since the actual start of the day.
func (x temporalValue) roundZoned(r *Runtime, unit temporalUnit, step int64, mode string) temporalValue {
	if unit == unitDay {
		start := x.zone.start(r, x.days)
		end := x.zone.start(r, x.days+1)
		delta := x.instant().sub(start)
		length := end.sub(start)
		// Some backward shifts cross midnight. Even if the local
		// date has started twice, the only choices are its two bounds.
		if delta.sign() != 0 && roundUp(mode, false, delta.add(delta).cmp(length), false) {
			start = end
		}
		return x.inZone(start)
	}
	wall := x.temporalTime.roundTime(step, mode, false)
	return x.inZone(x.zone.interpret(r, wall, x.utcOffset(), "compatible", "prefer", false))
}
