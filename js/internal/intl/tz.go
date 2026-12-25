package intl

import (
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:generate go run zonegen.go

// ZoneIdentifier recovers the IANA spelling of a name without replacing
// it with the target of a link. Matching is ASCII case-insensitive.
func ZoneIdentifier(name string) (string, bool) {
	i, ok := slices.BinarySearchFunc(zoneIDs[:], name, func(a, b string) int {
		for i := range min(len(a), len(b)) {
			x, y := a[i], b[i]
			if 'A' <= x && x <= 'Z' {
				x += 'a' - 'A'
			}
			if 'A' <= y && y <= 'Z' {
				y += 'a' - 'A'
			}
			if x != y {
				return int(x) - int(y)
			}
		}
		return len(a) - len(b)
	})
	if !ok {
		return "", false
	}
	return zoneIDs[i], true
}

// DateTimeZone keeps the IANA identifier supplied to DateTimeFormat.
// Offset zones are normalized to ±HH:MM. Named zones are matched using
// ASCII case folding only, just as for Temporal.
func DateTimeZone(name string) (string, bool) {
	if name == "UTC" {
		return "UTC", true
	}
	if off, ok := ParseOffsetZone(name); ok {
		return formatOffsetZone(off), true
	}
	return ZoneIdentifier(name)
}

// The ICU city list excludes UTC and the primary, fixed-offset Etc
// zones. Etc/GMT itself and the signed zero forms are links to UTC.
var supportedZones = sync.OnceValue(func() []string {
	ids := strings.Fields(supp("chrome")["values/timeZone"])
	ids = append(ids, "UTC")
	for _, id := range zoneIDs {
		if (strings.HasPrefix(id, "Etc/GMT+") || strings.HasPrefix(id, "Etc/GMT-")) && id[len("Etc/GMT+"):] != "0" {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
})

// Time zones: identifiers as ICU (and V8) report them, and their
// localized names (UTS #35, Time Zone Names).

// CanonicalZone returns ICU's identifier for an IANA zone name (any
// case), an offset zone ("+05:30") in canonical form, and false for
// a name that is no zone.
func CanonicalZone(name string) (string, bool) {
	if off, ok := ParseOffsetZone(name); ok {
		return formatOffsetZone(off), true
	}
	id, ok := supp("zone/id")[strings.ToLower(name)]
	return id, ok
}

// ParseOffsetZone parses ±HH, ±HHMM or ±HH:MM into minutes.
func ParseOffsetZone(s string) (int, bool) {
	if len(s) < 3 || s[0] != '+' && s[0] != '-' {
		return 0, false
	}
	sign := 1
	if s[0] == '-' {
		sign = -1
	}
	rest := s[1:]
	var hh, mm string
	switch {
	case len(rest) == 2:
		hh = rest
	case len(rest) == 4:
		hh, mm = rest[:2], rest[2:]
	case len(rest) == 5 && rest[2] == ':':
		hh, mm = rest[:2], rest[3:]
	default:
		return 0, false
	}
	if !allDigits(hh) || !allDigits(mm) {
		return 0, false
	}
	h, _ := strconv.Atoi(hh)
	m := 0
	if mm != "" {
		m, _ = strconv.Atoi(mm)
	}
	if h > 23 || m > 59 {
		return 0, false
	}
	return sign * (h*60 + m), true
}

func formatOffsetZone(off int) string {
	sign := "+"
	if off < 0 {
		sign, off = "-", -off
	}
	return sign + pad2(off/60) + ":" + pad2(off%60)
}

func pad2(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

var (
	zoneMu    sync.Mutex
	zoneCache = map[string]*time.Location{}
)

// LoadZone loads a canonical zone (or offset zone).
func LoadZone(id string) *time.Location {
	if off, ok := ParseOffsetZone(id); ok {
		return time.FixedZone(id, off*60)
	}
	if id == "UTC" {
		return time.UTC
	}
	zoneMu.Lock()
	defer zoneMu.Unlock()
	if l, ok := zoneCache[id]; ok {
		return l
	}
	l, err := time.LoadLocation(id)
	if err != nil {
		// a name of ICU's the host's database spells otherwise
		for alias, canon := range supp("zone/id") {
			if canon != id || strings.EqualFold(alias, id) {
				continue
			}
			for _, cand := range []string{zoneCase(alias)} {
				if l2, err2 := time.LoadLocation(cand); err2 == nil {
					l, err = l2, nil
					break
				}
			}
			if err == nil {
				break
			}
		}
		if err != nil {
			l = time.UTC
		}
	}
	zoneCache[id] = l
	return l
}

// zoneCase restores the case of a lower-cased IANA name.
func zoneCase(s string) string {
	parts := strings.Split(s, "/")
	for i, p := range parts {
		w := []byte(p)
		up := true
		for j, c := range w {
			if up && c >= 'a' && c <= 'z' {
				w[j] = c - 32
			}
			up = c == '_' || c == '-'
		}
		parts[i] = string(w)
	}
	return strings.Join(parts, "/")
}

// metazone returns the metazone of a zone at an instant.
func metazone(zone string, t time.Time) string {
	v := supp("metazone")[zone]
	if v == "" {
		return ""
	}
	// Most zones have only one metazone, without date bounds.
	var buf [32]byte
	var ts []byte
	for e := range strings.SplitSeq(v, ";") {
		name, bounds, ok := strings.Cut(e, "|")
		if !ok {
			continue
		}
		from, to, ok := strings.Cut(bounds, "|")
		if !ok {
			continue
		}
		if from == "" && to == "" {
			return name
		}
		if ts == nil {
			ts = t.UTC().AppendFormat(buf[:0], "2006-01-02 15:04")
		}
		if (from == "" || string(ts) >= from) && (to == "" || string(ts) < to) {
			return name
		}
	}
	return ""
}

// tzNames formats zone names for a locale.
type tzNames struct {
	loc    *Locale
	digits func(n, width int) string
}

func (z tzNames) get(key string) (string, bool) { return z.loc.lookup(catTZ, key) }

// gmt formats an offset (in seconds) in the localized GMT format
// (ICU's formatOffsetLocalizedGMT): long "GMT+01:00", short "GMT+1"
// (one-digit hours, the pattern cut after the hours without minutes).
func (z tzNames) gmt(off int, long bool, zeroAsGMT bool) string {
	gmtFmt, _ := z.get("gmtFormat")
	if gmtFmt == "" {
		gmtFmt = "GMT{0}"
	}
	if off == 0 && zeroAsGMT {
		if g, ok := z.get("gmtZeroFormat"); ok {
			return g
		}
		return "GMT"
	}
	hf, _ := z.get("hourFormat")
	if hf == "" {
		hf = "+HH:mm;-HH:mm"
	}
	pos, neg, _ := strings.Cut(hf, ";")
	p := pos
	if off < 0 {
		p, off = neg, -off
	}
	off /= 60
	h, m := off/60, off%60
	if !long && m == 0 {
		if i := strings.Index(p, "mm"); i >= 0 {
			if j := strings.LastIndexByte(p[:i], 'H'); j >= 0 {
				p = p[:j+1]
			}
		}
	}
	hw := 2
	if !long {
		hw = 1
	}
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		switch {
		case strings.HasPrefix(p[i:], "HH"):
			b.WriteString(z.digits(h, hw))
			i++
		case p[i] == 'H':
			b.WriteString(z.digits(h, hw))
		case strings.HasPrefix(p[i:], "mm"):
			b.WriteString(z.digits(m, 2))
			i++
		default:
			b.WriteByte(p[i])
		}
	}
	return strings.Replace(gmtFmt, "{0}", b.String(), 1)
}

// exemplarCity is the zone's city: Chrome's ICU has no localized cities,
// so it is the last part of the identifier.
func (z tzNames) exemplarCity(zone string) string {
	i := strings.LastIndexByte(zone, '/')
	return strings.ReplaceAll(zone[i+1:], "_", " ")
}

// location is the generic location format ("Germany Time", "Sydney Time").
func (z tzNames) location(zone string) string {
	rf, _ := z.get("regionFormat")
	if rf == "" {
		rf = "{0}"
	}
	region := supp("zone/region")[zone]
	if region == "" || zone == "UTC" || strings.HasPrefix(zone, "Etc/") {
		return ""
	}
	name := ""
	single := true
	n := 0
	for zz, r := range supp("zone/region") {
		if r == region && zz != zone {
			n++
		}
	}
	if n > 0 {
		single = supp("zone/primary")[region] == zone
	}
	if single {
		name = z.loc.get(catRegion, "t/"+region)
	}
	if name == "" {
		name = z.exemplarCity(zone)
	}
	return strings.Replace(rf, "{0}", name, 1)
}

// name formats the zone of t as a pattern letter asks: z/zzzz
// specific, v/vvvv generic, O/OOOO offset.
func (z tzNames) name(zone string, t time.Time, ch byte, n int) string {
	if zone == "UTC" {
		zone = "Etc/UTC" // CLDR's names of UTC
	}
	_, offSec := t.Zone()
	dst := t.IsDST()
	long := n >= 4
	switch ch {
	case 'O':
		return z.gmt(offSec, long, zone == "+00:00")
	case 'z':
		kind := "standard"
		if dst {
			kind = "daylight"
		}
		width := "short"
		if long {
			width = "long"
		}
		if v, ok := z.get("zone/" + zone + "/" + width + "/" + kind); ok {
			return v
		}
		if mz := metazone(zone, t); mz != "" {
			if v, ok := z.get("metazone/" + mz + "/" + width + "/" + kind); ok {
				return v
			}
		}
		return z.gmt(offSec, long, zone == "+00:00")
	case 'v':
		width := "short"
		if long {
			width = "long"
		}
		if v, ok := z.get("zone/" + zone + "/" + width + "/generic"); ok {
			return v
		}
		if mz := metazone(zone, t); mz != "" {
			gen, hasGen := z.get("metazone/" + mz + "/" + width + "/generic")
			if !observesDST(t) {
				// a zone without daylight saving time around the date
				// has its standard name (ICU)
				std, ok := z.get("zone/" + zone + "/" + width + "/standard")
				if !ok {
					std, ok = z.get("metazone/" + mz + "/" + width + "/standard")
				}
				if ok && !strings.EqualFold(std, gen) {
					return std
				}
			}
			if hasGen {
				return gen
			}
		}
		if loc := z.location(zone); loc != "" {
			return loc
		}
		return z.gmt(offSec, long, zone == "+00:00")
	}
	return z.gmt(offSec, long, zone == "+00:00")
}

// observesDST reports whether t's zone has daylight saving time at t
// or a transition to or from it within 184 days (ICU's kDstCheckRange).
func observesDST(t time.Time) bool {
	if t.IsDST() {
		return true
	}
	for _, d := range []int{-184, -138, -92, -46, 46, 92, 138, 184} {
		if t.Add(time.Duration(d) * 24 * time.Hour).IsDST() {
			return true
		}
	}
	return false
}
