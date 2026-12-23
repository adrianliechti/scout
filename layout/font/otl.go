package font

import "sync"

// The OpenType layout engine (otl*.go, otshape.go): a font's GSUB and
// GPOS lookups applied to a glyph sequence as HarfBuzz applies them, for
// the scripts that need more than ligatures and pair kerning (Indic
// scripts, indic.go). This file reads the tables' common structures
// (OpenType specification, "OpenType Layout Common Table Formats"):
// coverage and class definition tables, the script, feature and lookup
// lists, and GDEF's glyph classes and mark sets. Tables are read in place;
// a lookup's subtables are located once (extensions resolved).

// otFace is the layout data of a face, read the first time text is
// shaped with it.
type otFace struct {
	numGlyphs  int
	gdef       gdefTable
	gsub, gpos otTable
	mu         sync.Mutex
	plans      map[planKey]*otPlan
	advOnce    sync.Once
	adv        []uint16 // glyph advances (advances)
}

// ot returns the face's layout data.
func (f *Font) ot() *otFace {
	if f.base != nil {
		return f.base.ot()
	}
	f.otOnce.Do(func() {
		tables := tableDir(f.data)
		o := &otFace{numGlyphs: f.sf.NumGlyphs()}
		o.gdef = parseGDEF(tables["GDEF"], o.numGlyphs)
		o.gsub = parseOTTable(tables["GSUB"], true, o)
		o.gpos = parseOTTable(tables["GPOS"], false, o)
		f.otData = o
	})
	return f.otData
}

// coverageIndex returns the coverage index of glyph g in a coverage
// table, -1 when not covered.
func coverageIndex(c reader, g uint16) int {
	switch c.u16(0) {
	case 1:
		n := c.u16(2)
		lo, hi := 0, n
		for lo < hi {
			m := int(uint(lo+hi) >> 1)
			v := c.u16(4 + 2*m)
			switch {
			case v < int(g):
				lo = m + 1
			case v > int(g):
				hi = m
			default:
				return m
			}
		}
	case 2:
		n := c.u16(2)
		lo, hi := 0, n
		for lo < hi {
			m := int(uint(lo+hi) >> 1)
			o := 4 + 6*m
			switch {
			case c.u16(o+2) < int(g):
				lo = m + 1
			case c.u16(o) > int(g):
				hi = m
			default:
				return c.u16(o+4) + int(g) - c.u16(o)
			}
		}
	}
	return -1
}

// classOf returns the class of glyph g in a class definition table (0
// for glyphs it doesn't list).
func classOf(c reader, g uint16) int {
	switch c.u16(0) {
	case 1:
		start, n := c.u16(2), c.u16(4)
		if i := int(g) - start; i >= 0 && i < n {
			return c.u16(6 + 2*i)
		}
	case 2:
		n := c.u16(2)
		lo, hi := 0, n
		for lo < hi {
			m := int(uint(lo+hi) >> 1)
			o := 4 + 6*m
			switch {
			case c.u16(o+2) < int(g):
				lo = m + 1
			case c.u16(o) > int(g):
				hi = m
			default:
				return c.u16(o + 4)
			}
		}
	}
	return 0
}

// digest is a set of glyphs that may give false positives, for skipping
// the glyphs a lookup cannot apply to (HarfBuzz's hb_set_digest_t: three
// masks of glyph bits at different shifts).
type digest [3]uint64

var digestShifts = [3]uint{4, 0, 9}

func (d *digest) add(g uint16) {
	for i, s := range digestShifts {
		d[i] |= 1 << ((uint(g) >> s) & 63)
	}
}

func (d *digest) addRange(a, b uint16) {
	for i, s := range digestShifts {
		if (uint(b)>>s)-(uint(a)>>s) >= 63 {
			d[i] = ^uint64(0)
			continue
		}
		lo, hi := (uint(a)>>s)&63, (uint(b)>>s)&63
		ma := ^uint64(0) << lo
		mb := ^uint64(0) >> (63 - hi)
		if lo <= hi {
			d[i] |= ma & mb
		} else {
			d[i] |= ma | mb
		}
	}
}

func (d *digest) mayHave(g uint16) bool {
	return d[0]&(1<<((uint(g)>>4)&63)) != 0 && d[1]&(1<<(uint(g)&63)) != 0 && d[2]&(1<<((uint(g)>>9)&63)) != 0
}

// addCoverage adds a coverage table's glyphs.
func (d *digest) addCoverage(c reader) {
	// (counts bounded by the data, as everywhere a malformed font's
	// counts could make long loops)
	switch c.u16(0) {
	case 1:
		for i, n := 0, min(c.u16(2), (len(c.b)-4)/2); i < n; i++ {
			d.add(uint16(c.u16(4 + 2*i)))
		}
	case 2:
		for i, n := 0, min(c.u16(2), (len(c.b)-4)/6); i < n; i++ {
			o := 4 + 6*i
			if a, b := c.u16(o), c.u16(o+2); a <= b {
				d.addRange(uint16(a), uint16(b))
			}
		}
	default:
		*d = digest{^uint64(0), ^uint64(0), ^uint64(0)}
	}
}

// Glyph properties (HarfBuzz's HB_OT_LAYOUT_GLYPH_PROPS_*): the GDEF
// class, as the lookup flags that ignore it, the mark attachment class in
// the high byte, and what substitution made of the glyph.
const (
	gpBase        = 0x02
	gpLigature    = 0x04
	gpMark        = 0x08
	gpClassMask   = gpBase | gpLigature | gpMark
	gpSubstituted = 0x10
	gpLigated     = 0x20
	gpMultiplied  = 0x40
	gpPreserve    = gpSubstituted | gpLigated | gpMultiplied
)

// Lookup flags (OpenType: LookupFlag).
const (
	lfRightToLeft         = 0x0001
	lfIgnoreBaseGlyphs    = 0x0002
	lfIgnoreLigatures     = 0x0004
	lfIgnoreMarks         = 0x0008
	lfIgnoreFlags         = 0x000e
	lfUseMarkFilteringSet = 0x0010
	lfMarkAttachmentType  = 0xff00
)

// gdefTable is a font's GDEF table: glyph classes, mark attachment
// classes and mark glyph sets.
type gdefTable struct {
	classes    reader // glyph class definition, nil: none
	markAttach reader
	markSets   []reader // coverage tables
}

func parseGDEF(b []byte, numGlyphs int) gdefTable {
	var t gdefTable
	if len(b) < 12 {
		return t
	}
	g := reader{b}
	t.classes = g.sub(g.u16(4))
	t.markAttach = g.sub(g.u16(10))
	if g.u16(0) == 1 && g.u16(2) >= 2 && len(b) >= 14 {
		if ms := g.sub(g.u16(12)); ms.b != nil && ms.u16(0) == 1 {
			for i, n := 0, ms.u16(2); i < n; i++ {
				t.markSets = append(t.markSets, ms.sub(ms.u32(4+4*i)))
			}
		}
	}
	return t
}

func (t *gdefTable) hasClasses() bool { return t.classes.b != nil }

// props returns the glyph properties GDEF gives glyph g (HarfBuzz's
// GDEF::get_glyph_props).
func (t *gdefTable) props(g uint16) uint16 {
	switch classOf(t.classes, g) {
	case 1:
		return gpBase
	case 2:
		return gpLigature
	case 3:
		return gpMark | uint16(classOf(t.markAttach, g))<<8
	}
	return 0
}

// markSetCovers reports whether mark glyph set i has glyph g.
func (t *gdefTable) markSetCovers(i int, g uint16) bool {
	return i < len(t.markSets) && coverageIndex(t.markSets[i], g) >= 0
}

// otTable is a GSUB or GPOS table.
type otTable struct {
	b        reader
	scripts  reader
	features reader
	lookups  []otLookup
}

// otLookup is a lookup of the lookup list: its type (extensions
// resolved, per subtable), flags and subtables.
type otLookup struct {
	flag    uint16
	markSet uint16
	reverse bool // a reverse chaining single substitution
	subs    []otSubtable
	digest  digest // the glyphs the lookup may apply at
	gsub    bool
}

type otSubtable struct {
	typ uint16
	r   reader
}

// maxLookups bounds the lookups read from a table, maxOTSubtables their
// subtables.
const (
	maxLookups     = 8192
	maxOTSubtables = 1 << 15
)

func parseOTTable(b []byte, gsub bool, o *otFace) otTable {
	var t otTable
	if len(b) < 10 {
		return t
	}
	t.b = reader{b}
	major, minor := t.b.u16(0), t.b.u16(2)
	if major != 1 || minor > 1 {
		return otTable{}
	}
	t.scripts = t.b.sub(t.b.u16(4))
	t.features = t.b.sub(t.b.u16(6))
	ll := t.b.sub(t.b.u16(8))
	n := min(ll.u16(0), maxLookups)
	t.lookups = make([]otLookup, n)
	ext := uint16(9)
	if gsub {
		ext = 7
	}
	budget := maxOTSubtables
	for i := range n {
		lk := ll.sub(ll.u16(2 + 2*i))
		l := &t.lookups[i]
		l.gsub = gsub
		typ := uint16(lk.u16(0))
		l.flag = uint16(lk.u16(2))
		ns := lk.u16(4)
		if l.flag&lfUseMarkFilteringSet != 0 {
			l.markSet = uint16(lk.u16(6 + 2*ns))
		}
		ns = min(ns, max(len(lk.b)-6, 0)/2, budget)
		budget -= ns
		l.subs = make([]otSubtable, 0, ns)
		for j := range ns {
			st := lk.sub(lk.u16(6 + 2*j))
			ty := typ
			if ty == ext && st.u16(0) == 1 {
				ty = uint16(st.u16(2))
				st = st.sub(st.u32(4))
				if ty == ext {
					continue
				}
			}
			if st.b == nil {
				continue
			}
			l.subs = append(l.subs, otSubtable{typ: ty, r: st})
			l.digest.addCoverage(firstCoverage(st, ty, gsub))
		}
		l.reverse = gsub && len(l.subs) > 0 && l.subs[0].typ == 8
	}
	return t
}

// firstCoverage returns the coverage table of a subtable's first glyph.
func firstCoverage(st reader, typ uint16, gsub bool) reader {
	ctx, chain := uint16(5), uint16(6)
	if !gsub {
		ctx, chain = 7, 8
	}
	switch {
	case typ == ctx:
		switch st.u16(0) {
		case 1, 2:
			return st.sub(st.u16(2))
		case 3:
			return st.sub(st.u16(6))
		}
		return reader{}
	case typ == chain:
		switch st.u16(0) {
		case 1, 2:
			return st.sub(st.u16(2))
		case 3:
			nb := st.u16(2)
			if st.u16(4+2*nb) == 0 {
				return reader{}
			}
			return st.sub(st.u16(4 + 2*nb + 2))
		}
		return reader{}
	}
	// every other subtable has its coverage first after the format
	return st.sub(st.u16(2))
}

// findScript returns the script table of the first of tags the script
// list has, and the tag chosen (HarfBuzz's
// hb_ot_layout_table_select_script: then DFLT, dflt and latn). found is
// false when only a fallback was found.
func (t *otTable) findScript(tags []uint32) (s reader, chosen uint32, found bool) {
	try := func(tag uint32) (reader, bool) {
		n := t.scripts.u16(0)
		for i := range n {
			rec := 2 + 6*i
			if uint32(t.scripts.u32(rec)) == tag {
				return t.scripts.sub(t.scripts.u16(rec + 4)), true
			}
		}
		return reader{}, false
	}
	for _, tag := range tags {
		if s, ok := try(tag); ok {
			return s, tag, true
		}
	}
	for _, tag := range []uint32{tagDFLT, tagdflt, taglatn} {
		if s, ok := try(tag); ok {
			return s, tag, false
		}
	}
	return reader{}, 0, false
}

// langSys returns a script's language system for the first of lang tags
// it has, else its default one.
func langSys(s reader, langs []uint32) reader {
	if s.b == nil {
		return reader{}
	}
	n := s.u16(2)
	// (then a 'dflt' language system, which HarfBuzz prefers to the
	// default one: hb_ot_layout_script_select_language)
	for j := 0; j <= len(langs); j++ {
		l := tagdflt
		if j < len(langs) {
			l = langs[j]
		}
		for i := range n {
			rec := 4 + 6*i
			if uint32(s.u32(rec)) == l {
				return s.sub(s.u16(rec + 4))
			}
		}
	}
	if off := s.u16(0); off != 0 {
		return s.sub(off)
	}
	return reader{}
}

// featureIndices returns the features of a language system by tag
// (the first index of a tag listed twice), and its required feature
// index (-1: none).
func (t *otTable) featureIndices(ls reader) (map[uint32]int, int) {
	m := map[uint32]int{}
	req := -1
	if ls.b == nil {
		return m, req
	}
	if r := ls.u16(2); r != 0xffff {
		req = r
	}
	nf := t.features.u16(0)
	for i, n := 0, ls.u16(4); i < n; i++ {
		fi := ls.u16(6 + 2*i)
		if fi >= nf {
			continue
		}
		tag := uint32(t.features.u32(2 + 6*fi))
		if _, ok := m[tag]; !ok {
			m[tag] = fi
		}
	}
	return m, req
}

// findFeatureAnywhere returns the index of the first feature with tag in
// the feature list, whatever the script (HarfBuzz's F_GLOBAL_SEARCH, for
// 'vert'), -1 for none.
func (t *otTable) findFeatureAnywhere(tag uint32) int {
	for i, n := 0, t.features.u16(0); i < n; i++ {
		if uint32(t.features.u32(2+6*i)) == tag {
			return i
		}
	}
	return -1
}

// featureTag returns the tag of feature fi.
func (t *otTable) featureTag(fi int) uint32 { return uint32(t.features.u32(2 + 6*fi)) }

// featureLookups returns the lookup indices of feature fi.
func (t *otTable) featureLookups(fi int) []int {
	if fi < 0 || fi >= t.features.u16(0) {
		return nil
	}
	ft := t.features.sub(t.features.u16(2 + 6*fi + 4))
	n := ft.u16(2)
	out := make([]int, 0, n)
	for i := range n {
		if li := ft.u16(4 + 2*i); li < len(t.lookups) {
			out = append(out, li)
		}
	}
	return out
}

func tag(s string) uint32 {
	return uint32(s[0])<<24 | uint32(s[1])<<16 | uint32(s[2])<<8 | uint32(s[3])
}

var (
	tagDFLT = tag("DFLT")
	tagdflt = tag("dflt")
	taglatn = tag("latn")
)

func tagString(t uint32) string {
	return string([]byte{byte(t >> 24), byte(t >> 16), byte(t >> 8), byte(t)})
}
