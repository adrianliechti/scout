package font

import (
	"encoding/binary"
	"errors"
	"math"
	"slices"
	"strings"
)

// Variable TrueType fonts (OpenType font variations) are instantiated: a
// static font is built for given axis coordinates and parsed as any other,
// since the sfnt package ignores variations. Deltas from gvar move the
// outline points (and the phantom points, which carry the advance), HVAR
// gives the advances, MVAR the font-wide metrics, cvar the hinting control
// values and GDEF's variation store the positioning. The arithmetic follows
// fontTools' instancer: per-axis scalars multiply each delta in axis tag
// order, deltas accumulate as floats, and each value is rounded once, half
// up.

// Axis is a variation axis of a font (fvar), in user-space units.
type Axis struct {
	Tag               string // "wght", "wdth", "opsz", "ital", "slnt"...
	Min, Default, Max float64
}

var (
	// errUnsupportedVariations reports a variable font without TrueType
	// outlines (CFF2), which instantiate can't vary.
	errUnsupportedVariations = errors.New("font: unsupported variable font: no glyf outlines")
	errBadVariations         = errors.New("font: malformed variable font")
)

// varTables are the tables only a variable font has; an instance drops them.
var varTables = []string{"fvar", "gvar", "avar", "HVAR", "VVAR", "MVAR", "cvar", "STAT"}

// fontAxes returns the variation axes of an sfnt (nil when it is not variable).
func fontAxes(data []byte) []Axis { return parseFvar(tableDir(data)["fvar"]) }

func parseFvar(t []byte) []Axis {
	if len(t) < 16 || u16(t, 0) != 1 {
		return nil
	}
	off, n, size := int(u16(t, 4)), int(u16(t, 8)), int(u16(t, 10))
	if n == 0 || size < 20 || off > len(t) || n*size > len(t)-off {
		return nil
	}
	axes := make([]Axis, n)
	for i := range axes {
		r := off + i*size
		axes[i] = Axis{Tag: string(t[r : r+4]), Min: fixed1616(t, r+4), Default: fixed1616(t, r+8), Max: fixed1616(t, r+12)}
	}
	return axes
}

func fixed1616(b []byte, i int) float64 { return float64(int32(u32(b, i))) / 65536 }
func f2dot14(b []byte, i int) float64   { return float64(i16(b, i)) / 16384 }

// roundHalfUp rounds like fontTools' otRound.
func roundHalfUp(x float64) float64 { return math.Floor(x + 0.5) }

// clampInt converts x, a whole number, to an int in [lo, hi].
func clampInt(x float64, lo, hi int) int {
	if !(x > float64(lo)) {
		return lo
	}
	if x > float64(hi) {
		return hi
	}
	return int(x)
}

// normalizeCoords returns the instance's normalized coordinate on each axis: the
// user value (default if not given) clamped to the axis range, mapped to
// -1, 0, +1 at its min, default and max, then through the avar segment
// maps, and rounded to F2Dot14 precision.
func normalizeCoords(axes []Axis, avar []byte, coords map[string]float64) []float64 {
	norm := make([]float64, len(axes))
	segs := avarSegments(avar, len(axes))
	for i, a := range axes {
		if !(a.Min <= a.Default && a.Default <= a.Max) {
			continue
		}
		v, ok := coords[a.Tag]
		if !ok || math.IsNaN(v) {
			v = a.Default
		}
		v = max(a.Min, min(v, a.Max))
		var n float64
		switch {
		case v < a.Default:
			n = (v - a.Default) / (a.Default - a.Min)
		case v > a.Default:
			n = (v - a.Default) / (a.Max - a.Default)
		}
		if segs != nil {
			n = avarMap(segs[i], n)
		}
		norm[i] = max(-1, min(roundHalfUp(n*16384)/16384, 1))
	}
	return norm
}

// avarSegments returns the avar segment map of each of n axes, as arrays
// of (from, to) F2Dot14 pairs; nil if there are none or they are invalid.
// avar 2's extra mappings are ignored.
func avarSegments(avar []byte, n int) [][]byte {
	if len(avar) < 8 || (u16(avar, 0) != 1 && u16(avar, 0) != 2) || int(u16(avar, 6)) != n {
		return nil
	}
	segs := make([][]byte, n)
	off := 8
	for i := range segs {
		if off+2 > len(avar) {
			return nil
		}
		c := int(u16(avar, off))
		off += 2
		if 4*c > len(avar)-off {
			return nil
		}
		segs[i] = avar[off : off+4*c]
		off += 4 * c
	}
	return segs
}

// avarMap maps v through a segment map piecewise linearly, extending its
// first and last segments, as fontTools' piecewiseLinearMap does.
func avarMap(seg []byte, v float64) float64 {
	n := len(seg) / 4
	if n == 0 {
		return v
	}
	// A system font may add an identity anchor after the last
	// real mapping at +1 or before the first at -1. Ignore that
	// duplicate so the end weight is continuous with its neighbors.
	if n > 2 && f2dot14(seg, 4*(n-1)) == 1 && f2dot14(seg, 4*(n-1)+2) == 1 && f2dot14(seg, 4*(n-2)) == 1 {
		n--
	}
	if n > 2 && f2dot14(seg, 0) == -1 && f2dot14(seg, 2) == -1 && f2dot14(seg, 4) == -1 {
		seg = seg[4:]
		n--
	}
	inf := math.Inf(1)
	lo, hi := inf, -inf // smallest and largest from-coordinates
	a, b := -inf, inf   // the from-coordinates around v
	var vlo, vhi, va, vb, exact float64
	found := false
	for i := 0; i < n; i++ {
		k, t := f2dot14(seg, 4*i), f2dot14(seg, 4*i+2)
		// later entries for the same coordinate win
		if k == v {
			exact, found = t, true
		}
		if k <= lo {
			lo, vlo = k, t
		}
		if k >= hi {
			hi, vhi = k, t
		}
		if k < v && k >= a {
			a, va = k, t
		}
		if k > v && k <= b {
			b, vb = k, t
		}
	}
	switch {
	case found:
		return exact
	case v < lo:
		return v + vlo - lo
	case v > hi:
		return v + vhi - hi
	}
	return va + (vb-va)*(v-a)/(b-a)
}

// instancer builds a static instance of a variable TrueType font.
type instancer struct {
	t             map[string][]byte
	numGlyphs     int
	axes          []Axis
	norm          []float64 // normalized instance coordinates by axis
	order         []int     // axis indices by tag, the order fontTools scales deltas in
	adv, lsb      []int     // default hmtx
	advanceDeltas []float32 // fractional remainders after packing hmtx

	gvar   gvarTable
	glyf   []byte
	glyphs []instGlyph
	comps  []instComp
	// rounded points and flags of the simple glyphs
	px, py []int16
	pf     []byte

	// the work left that malformed fonts may cause: tuple deltas to apply
	// (points) and composite points to flatten
	gvarWork, flatWork int

	// scratch for one glyph: original points, accumulated deltas, one
	// tuple's deltas and which points it has
	ox, oy, dx, dy, tx, ty []float64
	has                    []bool
	ends, spts, ppts       []int
	xd, yd                 []int32
	fs, peak, start, end   []float64
	flat                   []instPoint
}

// instantiateWithMetrics returns a static sfnt and the fractional parts
// of its advances for a variable TrueType font at the
// user-space coordinates given by axis tag (axes not given keep their
// default; values are clamped to the axis range). It fails with
// errUnsupportedVariations for CFF2 fonts, and on malformed ones; the
// font's default instance can be used instead.
func instantiateWithMetrics(data []byte, coords map[string]float64) ([]byte, []float32, error) {
	if len(data) < 12 {
		return nil, nil, errBadVariations
	}
	switch u32(data, 0) {
	case 0x00010000, 0x74727565, 0x4f54544f: // TrueType, 'true', 'OTTO'
	default:
		return nil, nil, errBadVariations
	}
	t := tableDir(data)
	axes := parseFvar(t["fvar"])
	if axes == nil {
		return nil, nil, errBadVariations
	}
	if t["glyf"] == nil || t["loca"] == nil {
		return nil, nil, errUnsupportedVariations
	}
	in := newInstancer(t, axes, coords)
	b, err := in.run(u32(data, 0))
	return b, in.advanceDeltas, err
}

func newInstancer(t map[string][]byte, axes []Axis, coords map[string]float64) *instancer {
	in := &instancer{t: t, axes: axes, norm: normalizeCoords(axes, t["avar"], coords)}
	in.order = make([]int, len(axes))
	for i := range in.order {
		in.order[i] = i
	}
	slices.SortStableFunc(in.order, func(a, b int) int { return strings.Compare(axes[a].Tag, axes[b].Tag) })
	n := len(axes)
	in.peak, in.start, in.end = make([]float64, n), make([]float64, n), make([]float64, n)
	return in
}

// advanceVariation evaluates HVAR independently of the outline format.
// With no advance mapping, glyph IDs are direct indices into the store.
func (in *instancer) advanceVariation() func(int) float64 {
	h := in.t["HVAR"]
	if len(h) < 20 || u16(h, 0) != 1 {
		return nil
	}
	store := in.itemStore(h, int(u32(h, 4)))
	if store == nil {
		return nil
	}
	m := parseDeltaSetMap(h, int(u32(h, 8)))
	return func(gid int) float64 {
		if m.ok {
			return store.delta(m.get(gid))
		}
		return store.delta(0, gid)
	}
}

func (in *instancer) run(version uint32) ([]byte, error) {
	head, maxp, hhea, hmtx := in.t["head"], in.t["maxp"], in.t["hhea"], in.t["hmtx"]
	if len(head) < 54 || len(maxp) < 6 || len(hhea) < 36 {
		return nil, errBadVariations
	}
	in.numGlyphs = int(u16(maxp, 4))
	nh := min(int(u16(hhea, 34)), in.numGlyphs)
	if (nh == 0 && in.numGlyphs > 0) || len(hmtx) < 4*nh+2*(in.numGlyphs-nh) {
		return nil, errBadVariations
	}
	in.adv, in.lsb = make([]int, in.numGlyphs), make([]int, in.numGlyphs)
	for i := range in.adv {
		if i < nh {
			in.adv[i], in.lsb[i] = int(u16(hmtx, 4*i)), int(i16(hmtx, 4*i+2))
		} else {
			in.adv[i], in.lsb[i] = in.adv[nh-1], int(i16(hmtx, 4*nh+2*(i-nh)))
		}
	}
	in.gvar.parse(in.t["gvar"], in)
	// real fonts take less than a point per byte of gvar
	in.gvarWork, in.flatWork = 64*len(in.gvar.b)+1<<20, instMaxFlat
	if err := in.loadGlyphs(head); err != nil {
		return nil, err
	}
	for gid := range in.glyphs {
		if _, err := in.bounds(gid, 0); err != nil {
			return nil, err
		}
	}

	// advances from HVAR, else the phantom points; left side bearings from
	// the new bounds
	hvar := in.advanceVariation()
	hm := make([]byte, 4*in.numGlyphs)
	advMax, minLSB, minRSB, maxExtent, haveOutlines := 0, math.MaxInt, math.MaxInt, math.MinInt, false
	var bbox [4]int
	for gid := range in.glyphs {
		g := &in.glyphs[gid]
		var adv int
		if hvar != nil {
			// hmtx only stores integers. Keep the interpolated width for
			// layout and painting, where rounding each glyph can change a line break.
			width := min(65535, max(0, float64(in.adv[gid])+hvar(gid)))
			adv = int(roundHalfUp(width))
			if width != float64(adv) {
				if in.advanceDeltas == nil {
					in.advanceDeltas = make([]float32, in.numGlyphs)
				}
				in.advanceDeltas[gid] = float32(width - float64(adv))
			}
		} else {
			adv = clampInt(roundHalfUp(g.right-g.left), 0, 0xffff)
		}
		lsb := clampInt(roundHalfUp(float64(g.box[0])-g.left), -0x8000, 0x7fff)
		binary.BigEndian.PutUint16(hm[4*gid:], uint16(adv))
		binary.BigEndian.PutUint16(hm[4*gid+2:], uint16(lsb))
		advMax = max(advMax, adv)
		if g.nc != 0 {
			w := g.box[2] - g.box[0]
			minLSB, minRSB, maxExtent = min(minLSB, lsb), min(minRSB, adv-lsb-w), max(maxExtent, lsb+w)
			if !haveOutlines {
				bbox, haveOutlines = g.box, true
			}
			bbox = [4]int{min(bbox[0], g.box[0]), min(bbox[1], g.box[1]), max(bbox[2], g.box[2]), max(bbox[3], g.box[3])}
		}
	}
	if !haveOutlines {
		minLSB, minRSB, maxExtent = 0, 0, 0
	}

	out := map[string][]byte{}
	for tag, b := range in.t {
		out[tag] = b
	}
	for _, tag := range varTables {
		delete(out, tag)
	}
	out["glyf"], out["loca"] = in.encodeGlyphs()
	out["hmtx"] = hm
	head = slices.Clone(head)
	for i, v := range bbox {
		binary.BigEndian.PutUint16(head[36+2*i:], uint16(v))
	}
	binary.BigEndian.PutUint16(head[50:], 1) // long loca
	out["head"] = head
	hhea = slices.Clone(hhea)
	binary.BigEndian.PutUint16(hhea[10:], uint16(advMax))
	binary.BigEndian.PutUint16(hhea[12:], uint16(clampInt(float64(minLSB), -0x8000, 0x7fff)))
	binary.BigEndian.PutUint16(hhea[14:], uint16(clampInt(float64(minRSB), -0x8000, 0x7fff)))
	binary.BigEndian.PutUint16(hhea[16:], uint16(clampInt(float64(maxExtent), -0x8000, 0x7fff)))
	binary.BigEndian.PutUint16(hhea[34:], uint16(in.numGlyphs))
	out["hhea"] = hhea
	if m := in.t["MVAR"]; len(m) >= 12 {
		in.applyMVAR(m, out)
	}
	if c := in.t["cvar"]; c != nil && len(in.t["cvt "]) >= 2 {
		out["cvt "] = in.applyCvar(c, slices.Clone(in.t["cvt "]))
	}
	if gpos := in.t["GPOS"]; gpos != nil {
		out["GPOS"] = in.applyPosVariations(gpos, in.t["GDEF"])
	}
	return packInstance(version, out)
}

// tupleFactors appends the per-axis scalars of a tuple's region (start and
// end nil: derived from the peak) at the instance to fs, in axis tag order
// and skipping 1s. ok is false when the scalar is 0. Per the OpenType
// spec, axes with an invalid region don't count.
func (in *instancer) tupleFactors(fs, peak, start, end []float64) (_ []float64, ok bool) {
	for _, i := range in.order {
		p := peak[i]
		if p == 0 {
			continue
		}
		lo, hi := min(p, 0), max(p, 0)
		if start != nil {
			lo, hi = start[i], end[i]
		}
		if lo > p || p > hi || (lo < 0 && hi > 0) {
			continue
		}
		v := in.norm[i]
		if v == p {
			continue
		}
		if v <= lo || hi <= v {
			return fs, false
		}
		if v < p {
			fs = append(fs, (v-lo)/(p-lo))
		} else {
			fs = append(fs, (v-hi)/(p-hi))
		}
	}
	return fs, true
}

// scaleDelta multiplies d by the factors one at a time, as fontTools pins
// one axis after the other.
func scaleDelta(d int32, fs []float64) float64 {
	v := float64(d)
	for _, f := range fs {
		v = float64(v * f)
	}
	return v
}

// tupleIter walks the tuple variation headers of a gvar glyph's variation
// data or of a cvar table, yielding the tuples that apply.
type tupleIter struct {
	in       *instancer
	d        []byte
	shared   *gvarTable // for gvar's shared peak tuples
	left     int
	hdr, ser int
	buf      []float64
	// the current tuple
	flags int
	body  []byte
	fs    []float64 // its factors (see tupleFactors)
	bad   bool
}

func (it *tupleIter) next() bool {
	in, d, n := it.in, it.d, len(it.in.axes)
	for it.left > 0 {
		it.left--
		if it.hdr+4 > len(d) {
			it.bad = true
			return false
		}
		size, flags := int(u16(d, it.hdr)), int(u16(d, it.hdr+2))
		it.hdr += 4
		peak, k := in.peak, -1
		if flags&0x8000 != 0 { // embedded peak tuple
			if it.hdr+2*n > len(d) {
				it.bad = true
				return false
			}
			for i := range peak {
				peak[i] = f2dot14(d, it.hdr+2*i)
			}
			it.hdr += 2 * n
		} else {
			if k = flags & 0xfff; it.shared == nil || k >= len(it.shared.factors) {
				it.bad = true
				return false
			}
			peak = it.shared.peaks[k*n : (k+1)*n]
		}
		var start, end []float64
		if flags&0x4000 != 0 { // intermediate region
			if it.hdr+4*n > len(d) {
				it.bad = true
				return false
			}
			start, end = in.start, in.end
			for i := range start {
				start[i], end[i] = f2dot14(d, it.hdr+2*i), f2dot14(d, it.hdr+2*n+2*i)
			}
			it.hdr += 4 * n
		}
		if it.ser > len(d) || size > len(d)-it.ser {
			it.bad = true
			return false
		}
		it.flags, it.body = flags, d[it.ser:it.ser+size]
		it.ser += size
		if k >= 0 && start == nil {
			if it.fs = it.shared.factors[k]; it.fs != nil {
				return true
			}
			continue
		}
		var ok bool
		if it.buf, ok = in.tupleFactors(it.buf[:0], peak, start, end); ok {
			it.fs = it.buf
			return true
		}
	}
	return false
}

// decodePointNumbers decodes packed point numbers at b[off:] into pts; all
// reports that the tuple has deltas for every point.
func decodePointNumbers(b []byte, off int, pts []int) (_ []int, all bool, next int, ok bool) {
	if off >= len(b) {
		return pts, false, off, false
	}
	n := int(b[off])
	off++
	if n == 0 {
		return pts, true, off, true
	}
	if n&0x80 != 0 {
		if off >= len(b) {
			return pts, false, off, false
		}
		n = (n&0x7f)<<8 | int(b[off])
		off++
	}
	p := 0
	for len(pts) < n {
		if off >= len(b) {
			return pts, false, off, false
		}
		ctl := int(b[off])
		off++
		run := ctl&0x7f + 1
		if len(pts)+run > n {
			return pts, false, off, false
		}
		if ctl&0x80 != 0 {
			if 2*run > len(b)-off {
				return pts, false, off, false
			}
			for j := 0; j < run; j++ {
				p += int(u16(b, off))
				off += 2
				pts = append(pts, p)
			}
		} else {
			if run > len(b)-off {
				return pts, false, off, false
			}
			for j := 0; j < run; j++ {
				p += int(b[off])
				off++
				pts = append(pts, p)
			}
		}
	}
	return pts, false, off, true
}

// decodePackedDeltas decodes n packed deltas at b[off:] into d.
func decodePackedDeltas(b []byte, off, n int, d []int32) (_ []int32, next int, ok bool) {
	d = d[:0]
	for len(d) < n {
		if off >= len(b) {
			return d, off, false
		}
		ctl := b[off]
		off++
		run := int(ctl&0x3f) + 1
		if len(d)+run > n {
			return d, off, false
		}
		size := [4]int{1, 2, 0, 4}[ctl>>6] // bytes, words, zeros, longs
		if size*run > len(b)-off {
			return d, off, false
		}
		r := b[off : off+size*run]
		off += size * run
		switch size {
		case 0:
			for j := 0; j < run; j++ {
				d = append(d, 0)
			}
		case 1:
			for _, c := range r {
				d = append(d, int32(int8(c)))
			}
		case 2:
			for j := 0; j < len(r); j += 2 {
				d = append(d, int32(int16(uint16(r[j])<<8|uint16(r[j+1]))))
			}
		case 4:
			for j := 0; j < len(r); j += 4 {
				d = append(d, int32(u32(r, j)))
			}
		}
	}
	return d, off, true
}

// gvarTable is a parsed gvar header.
type gvarTable struct {
	b     []byte
	peaks []float64 // shared peak tuples, an axis count each
	// the factors of each shared tuple at the instance, nil if it doesn't
	// apply
	factors [][]float64
	count   int
	long    bool
	data    int // offset of the glyph variation data
}

func (g *gvarTable) parse(b []byte, in *instancer) {
	axes := len(in.axes)
	if len(b) < 20 || u16(b, 0) != 1 || int(u16(b, 4)) != axes {
		return
	}
	sc, so := int(u16(b, 6)), int(u32(b, 8))
	count, long, data := int(u16(b, 12)), u16(b, 14)&1 != 0, int(u32(b, 16))
	osize := 2
	if long {
		osize = 4
	}
	if so < 0 || so > len(b) || 2*sc*axes > len(b)-so || data < 0 || data > len(b) || 20+(count+1)*osize > len(b) {
		return
	}
	g.peaks, g.factors = make([]float64, sc*axes), make([][]float64, sc)
	for i := range g.peaks {
		g.peaks[i] = f2dot14(b, so+2*i)
	}
	for k := range g.factors {
		if fs, ok := in.tupleFactors(nil, g.peaks[k*axes:(k+1)*axes], nil, nil); ok {
			g.factors[k] = append(fs, 1)[:len(fs)] // not nil
		}
	}
	g.b, g.count, g.long, g.data = b, count, long, data
}

// glyph returns the variation data of glyph gid.
func (g *gvarTable) glyph(gid int) []byte {
	if gid >= g.count {
		return nil
	}
	var a, b int
	if g.long {
		a, b = int(u32(g.b, 20+4*gid)), int(u32(g.b, 24+4*gid))
	} else {
		a, b = 2*int(u16(g.b, 20+2*gid)), 2*int(u16(g.b, 22+2*gid))
	}
	n := len(g.b) - g.data
	if a < 0 || b <= a || b > n {
		return nil
	}
	return g.b[g.data+a : g.data+b]
}

// itemStore is an item variation store, with the scalar factors of each
// region at the instance.
type itemStore struct {
	factors [][]float64
	zero    []bool
	data    []itemData
}

type itemData struct {
	rows        []byte
	items, size int
	words       int
	long        bool
	regions     []int // region by column, -1: invalid
}

// itemStore parses the item variation store at b[off:]; nil if it is
// missing or invalid.
func (in *instancer) itemStore(b []byte, off int) *itemStore {
	if off <= 0 || off > len(b)-8 || u16(b, off) != 1 {
		return nil
	}
	v := b[off:]
	rl, n := int(u32(v, 2)), int(u16(v, 6))
	if rl <= 0 || rl > len(v)-4 || 4*n > len(v)-8 {
		return nil
	}
	s := &itemStore{}
	ac, rc := int(u16(v, rl)), int(u16(v, rl+2))
	if 6*ac*rc > len(v)-rl-4 {
		return nil
	}
	na := len(in.axes)
	s.factors, s.zero = make([][]float64, rc), make([]bool, rc)
	for r := range s.factors {
		for i := range na {
			in.peak[i], in.start[i], in.end[i] = 0, 0, 0
			if i < ac {
				o := rl + 4 + 6*(r*ac+i)
				in.start[i], in.peak[i], in.end[i] = f2dot14(v, o), f2dot14(v, o+2), f2dot14(v, o+4)
			}
		}
		var ok bool
		s.factors[r], ok = in.tupleFactors(nil, in.peak, in.start, in.end)
		s.zero[r] = !ok
	}
	s.data = make([]itemData, n)
	for i := range s.data {
		o := int(u32(v, 8+4*i))
		if o <= 0 || o > len(v)-6 {
			continue
		}
		items, wc, ri := int(u16(v, o)), int(u16(v, o+2)), int(u16(v, o+4))
		long := wc&0x8000 != 0
		wc &= 0x7fff
		if wc > ri || 2*ri > len(v)-o-6 {
			continue
		}
		size := wc*2 + (ri - wc)
		if long {
			size *= 2
		}
		rows := o + 6 + 2*ri
		if items*size > len(v)-rows {
			continue
		}
		d := itemData{rows: v[rows : rows+items*size], items: items, size: size, words: wc, long: long, regions: make([]int, ri)}
		for k := range d.regions {
			d.regions[k] = int(u16(v, o+6+2*k))
			if d.regions[k] >= rc {
				d.regions[k] = -1
			}
		}
		s.data[i] = d
	}
	return s
}

// delta returns the delta of an item at the instance.
func (s *itemStore) delta(outer, inner int) float64 {
	if outer >= len(s.data) || inner >= s.data[outer].items {
		return 0
	}
	d := &s.data[outer]
	row := d.rows[inner*d.size : (inner+1)*d.size]
	sum, off := 0.0, 0
	for k, r := range d.regions {
		var v int32
		switch {
		case k < d.words && d.long:
			v = int32(u32(row, off))
			off += 4
		case k < d.words || d.long:
			v = int32(i16(row, off))
			off += 2
		default:
			v = int32(int8(row[off]))
			off++
		}
		if v != 0 && r >= 0 && !s.zero[r] {
			sum += scaleDelta(v, s.factors[r])
		}
	}
	return sum
}

// deltaSetMap is a DeltaSetIndexMap, mapping glyphs to item store items.
type deltaSetMap struct {
	b                     []byte
	count, size, innerBit int
	ok                    bool
}

func parseDeltaSetMap(b []byte, off int) deltaSetMap {
	if off <= 0 || off > len(b)-4 {
		return deltaSetMap{}
	}
	m := deltaSetMap{size: int(b[off+1]>>4&3) + 1, innerBit: int(b[off+1]&0xf) + 1}
	switch b[off] {
	case 0:
		m.count, off = int(u16(b, off+2)), off+4
	case 1:
		if off > len(b)-6 {
			return deltaSetMap{}
		}
		m.count, off = int(u32(b, off+2)), off+6
	default:
		return deltaSetMap{}
	}
	if m.count <= 0 || m.count > (len(b)-off)/m.size {
		return deltaSetMap{}
	}
	m.b, m.ok = b[off:off+m.count*m.size], true
	return m
}

func (m deltaSetMap) get(i int) (outer, inner int) {
	i = min(i, m.count-1)
	e := 0
	for _, c := range m.b[i*m.size : (i+1)*m.size] {
		e = e<<8 | int(c)
	}
	return e >> m.innerBit, e & (1<<m.innerBit - 1)
}

// mvarFields maps MVAR value tags to the fields they vary (table, offset;
// unsigned fields are marked). The ascender, descender and line gap deltas
// apply to the hhea table's as well, as FreeType applies them to the face's
// metrics however they were derived.
var mvarFields = map[string][]struct {
	table    string
	off      int
	unsigned bool
}{
	"hasc": {{"OS/2", 68, false}, {"hhea", 4, false}},
	"hdsc": {{"OS/2", 70, false}, {"hhea", 6, false}},
	"hlgp": {{"OS/2", 72, false}, {"hhea", 8, false}},
	"hcla": {{"OS/2", 74, true}},
	"hcld": {{"OS/2", 76, true}},
	"vasc": {{"vhea", 4, false}},
	"vdsc": {{"vhea", 6, false}},
	"vlgp": {{"vhea", 8, false}},
	"hcrs": {{"hhea", 18, false}},
	"hcrn": {{"hhea", 20, false}},
	"hcof": {{"hhea", 22, false}},
	"vcrs": {{"vhea", 18, false}},
	"vcrn": {{"vhea", 20, false}},
	"vcof": {{"vhea", 22, false}},
	"xhgt": {{"OS/2", 86, false}},
	"cpht": {{"OS/2", 88, false}},
	"sbxs": {{"OS/2", 10, false}},
	"sbys": {{"OS/2", 12, false}},
	"sbxo": {{"OS/2", 14, false}},
	"sbyo": {{"OS/2", 16, false}},
	"spxs": {{"OS/2", 18, false}},
	"spys": {{"OS/2", 20, false}},
	"spxo": {{"OS/2", 22, false}},
	"spyo": {{"OS/2", 24, false}},
	"strs": {{"OS/2", 26, false}},
	"stro": {{"OS/2", 28, false}},
	"unds": {{"post", 10, false}},
	"undo": {{"post", 8, false}},
}

// applyMVAR adds the MVAR deltas to the metrics in the tables of out,
// copying the tables it changes.
func (in *instancer) applyMVAR(m []byte, out map[string][]byte) {
	size, n := int(u16(m, 6)), int(u16(m, 8))
	s := in.itemStore(m, int(u16(m, 10)))
	if s == nil || size < 8 {
		return
	}
	copied := map[string]bool{}
	for i := 0; i < n && 12+i*size+8 <= len(m); i++ {
		r := 12 + i*size
		fields := mvarFields[string(m[r:r+4])]
		if fields == nil {
			continue
		}
		d := roundHalfUp(s.delta(int(u16(m, r+4)), int(u16(m, r+6))))
		if d == 0 {
			continue
		}
		for _, f := range fields {
			t := out[f.table]
			if len(t) < f.off+2 {
				continue
			}
			if !copied[f.table] {
				t = slices.Clone(t)
				out[f.table], copied[f.table] = t, true
			}
			if f.unsigned {
				binary.BigEndian.PutUint16(t[f.off:], uint16(clampInt(float64(u16(t, f.off))+d, 0, 0xffff)))
			} else {
				binary.BigEndian.PutUint16(t[f.off:], uint16(clampInt(float64(i16(t, f.off))+d, -0x8000, 0x7fff)))
			}
		}
	}
}

// applyCvar adds the cvar deltas to the control values in cvt.
func (in *instancer) applyCvar(c, cvt []byte) []byte {
	if len(c) < 8 || u16(c, 0) != 1 {
		return cvt
	}
	n := len(cvt) / 2
	sum := make([]float64, n)
	tc := int(u16(c, 4))
	it := tupleIter{in: in, d: c, left: tc & 0xfff, hdr: 8, ser: int(u16(c, 6))}
	var shared []int
	sharedAll, havePts := false, tc&0x8000 != 0
	if havePts {
		var ok bool
		if shared, sharedAll, it.ser, ok = decodePointNumbers(c, it.ser, nil); !ok {
			return cvt
		}
	}
	for it.next() {
		pts, all, pos := shared, sharedAll, 0
		if it.flags&0x2000 != 0 {
			var ok bool
			if in.ppts, all, pos, ok = decodePointNumbers(it.body, 0, in.ppts[:0]); !ok {
				return cvt
			}
			pts = in.ppts
		} else if !havePts {
			continue
		}
		cnt := len(pts)
		if all {
			cnt = n
		}
		var ok bool
		if in.xd, _, ok = decodePackedDeltas(it.body, pos, cnt, in.xd[:0]); !ok {
			return cvt
		}
		for k, d := range in.xd {
			p := k
			if !all {
				p = pts[k]
			}
			if p < n {
				sum[p] += scaleDelta(d, it.fs)
			}
		}
	}
	if it.bad {
		return cvt
	}
	for i, d := range sum {
		binary.BigEndian.PutUint16(cvt[2*i:], uint16(clampInt(float64(i16(cvt, 2*i))+roundHalfUp(d), -0x8000, 0x7fff)))
	}
	return cvt
}

// packInstance writes the tables of an instance as a standalone font.
func packInstance(version uint32, tables map[string][]byte) ([]byte, error) {
	dir := make([]sfntTable, 0, len(tables))
	for tag, t := range tables {
		if len(tag) == 4 {
			dir = append(dir, sfntTable{sfntTag(tag), t})
		}
	}
	return packTables(version, dir)
}
