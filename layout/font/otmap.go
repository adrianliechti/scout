package font

import (
	"fmt"
	"math/bits"
	"slices"
	"sort"
	"sync"
)

// Shape plans (HarfBuzz's hb_ot_map_builder_t and hb_ot_shape_plan_t):
// the features a shaper asks for, in stages separated by pauses (where
// the Indic shaper reorders glyphs), resolved against the font's script
// and language system to the lookups each stage applies, with the mask
// bits that enable them per glyph.

// Feature flags (HarfBuzz's hb_ot_map_feature_flags_t).
const (
	fGlobal       = 1 << iota // on for all glyphs
	fHasFallback              // kept even when the font lacks it
	fManualZWNJ               // ZWNJ is not skipped
	fManualZWJ                // ZWJ is not skipped
	fGlobalSearch             // looked up in any script
	fRandom
	fPerSyllable // matches only within the glyph's syllable

	fManualJoiners       = fManualZWNJ | fManualZWJ
	fGlobalManualJoiners = fGlobal | fManualJoiners
	fGlobalHasFallback   = fGlobal | fHasFallback
)

// maxFeatureBits bounds the mask bits of a feature (HB_OT_MAP_MAX_BITS).
const maxFeatureBits = 8

type featureInfo struct {
	tag                    uint32
	seq                    int
	maxValue, defaultValue int
	flags                  int
	stage                  [2]int
}

// pauseFunc runs between stages of GSUB (the Indic reorderings); it
// reports whether it changed the glyphs.
type pauseFunc func(p *otPlan, f *Font, b *otBuffer) bool

type stageInfo struct {
	index int
	fn    pauseFunc
}

// mapBuilder collects the features of a plan.
type mapBuilder struct {
	features []featureInfo
	stage    [2]int
	pauses   [2][]stageInfo
}

func (m *mapBuilder) addFeature(tag uint32, flags, value int) {
	if tag == 0 {
		return
	}
	fi := featureInfo{tag: tag, seq: len(m.features) + 1, maxValue: value, flags: flags, stage: m.stage}
	if flags&fGlobal != 0 {
		fi.defaultValue = value
	}
	m.features = append(m.features, fi)
}

func (m *mapBuilder) enableFeature(tag uint32, flags int) { m.addFeature(tag, fGlobal|flags, 1) }
func (m *mapBuilder) disableFeature(tag uint32)           { m.addFeature(tag, fGlobal, 0) }

func (m *mapBuilder) addGSUBPause(fn pauseFunc) { m.addPause(0, fn) }

func (m *mapBuilder) addPause(table int, fn pauseFunc) {
	m.pauses[table] = append(m.pauses[table], stageInfo{index: m.stage[table], fn: fn})
	m.stage[table]++
}

// featureMap is a feature of a compiled plan.
type featureMap struct {
	tag         uint32
	index       [2]int // in GSUB and GPOS, -1: none
	stage       [2]int
	shift       int
	mask, one   uint32
	autoZWNJ    bool
	autoZWJ     bool
	perSyllable bool
	global      bool
}

// lookupMap is a lookup a plan applies.
type lookupMap struct {
	index       int
	mask        uint32
	autoZWNJ    bool
	autoZWJ     bool
	perSyllable bool
	tag         uint32
}

type stageMap struct {
	lastLookup int
	fn         pauseFunc
}

// planKey identifies a plan of a face.
type planKey struct {
	script   *otScript
	lang     [2]uint32 // language system tags, preferred first
	disabled Features  // the features turned off
	feats    string    // the features a style sets (FeatureSet)
}

// otPlan is a compiled shape plan.
type otPlan struct {
	face        *otFace
	script      *otScript
	user        []Feature // the features a style sets
	chosen      [2]uint32 // the script tags chosen in GSUB and GPOS
	found       [2]bool
	globalMask  uint32
	features    []featureMap // by tag
	lookups     [2][]lookupMap
	stages      [2][]stageMap
	shaper      *otShaper
	data        any // the shaper's plan data
	applyGPOS   bool
	zeroMarks   bool
	fallbackGDE bool // glyph classes from Unicode: the font has none
	// a space shaped in the plan's script (spaceGlyph)
	spaceOnce sync.Once
	space     uint16
	spaceAdv  int32
	// texts shaped (shapeCached)
	cacheMu sync.Mutex
	cache   map[shapeKey][]shapedGlyph
}

func (p *otPlan) feature(tag uint32) *featureMap {
	i := sort.Search(len(p.features), func(i int) bool { return p.features[i].tag >= tag })
	if i < len(p.features) && p.features[i].tag == tag {
		return &p.features[i]
	}
	return nil
}

// oneMask returns the mask that turns feature tag on, 0 when the plan
// lacks it.
func (p *otPlan) oneMask(tag uint32) uint32 {
	if f := p.feature(tag); f != nil {
		return f.one
	}
	return 0
}

// stageLookups returns the lookups of GSUB stage stage.
func (p *otPlan) stageLookups(table, stage int) []lookupMap {
	if stage < 0 || stage >= len(p.stages[table]) {
		return nil
	}
	start := 0
	if stage > 0 {
		start = p.stages[table][stage-1].lastLookup
	}
	return p.lookups[table][start:p.stages[table][stage].lastLookup]
}

// featureStage returns the GSUB stage of feature tag, -1 for none.
func (p *otPlan) featureStage(table int, tag uint32) int {
	if f := p.feature(tag); f != nil {
		return f.stage[table]
	}
	return -1
}

// plan returns the face's plan for a script, language and features.
func (o *otFace) plan(f *Font, key planKey) *otPlan {
	o.mu.Lock()
	defer o.mu.Unlock()
	if p, ok := o.plans[key]; ok {
		return p
	}
	p := newPlan(o, key)
	if o.plans == nil {
		o.plans = map[planKey]*otPlan{}
	}
	o.plans[key] = p
	return p
}

func newPlan(o *otFace, key planKey) *otPlan {
	p := &otPlan{face: o, script: key.script, user: parseFeatureSet(key.feats)}
	var langs []uint32
	for _, l := range key.lang {
		if l != 0 {
			langs = append(langs, l)
		}
	}
	var ls [2]reader
	for t, tbl := range []*otTable{&o.gsub, &o.gpos} {
		s, chosen, found := tbl.findScript(key.script.tags)
		p.chosen[t], p.found[t] = chosen, found
		ls[t] = langSys(s, langs)
	}
	p.shaper = key.script.shaperFor(p.chosen[0])
	var m mapBuilder
	collectFeatures(&m, p, key)
	compilePlan(&m, p, ls)
	p.applyGPOS = len(o.gpos.lookups) > 0
	p.zeroMarks = p.shaper.zeroWidthMarks != zeroMarksNone
	p.fallbackGDE = !o.gdef.hasClasses()
	if p.shaper.dataCreate != nil {
		p.data = p.shaper.dataCreate(p)
	}
	return p
}

// The features HarfBuzz applies to all horizontal text
// (hb_ot_shape_collect_features).
var (
	commonFeatures = []struct {
		tag   string
		flags int
	}{{"abvm", fGlobal}, {"blwm", fGlobal}, {"ccmp", fGlobal}, {"locl", fGlobal},
		{"mark", fGlobalManualJoiners}, {"mkmk", fGlobalManualJoiners}, {"rlig", fGlobal}}
	horizontalFeatures = []struct {
		tag   string
		flags int
	}{{"calt", fGlobal}, {"clig", fGlobal}, {"curs", fGlobal}, {"dist", fGlobal},
		{"kern", fGlobalHasFallback}, {"liga", fGlobal}, {"rclt", fGlobal}}
)

// disableable are the features on by default that runs turn off
// (Run.Ligatures, Run.NoKern).
var disableable = []struct {
	tag string
	f   Features
}{{"liga", Liga}, {"clig", Clig}, {"rlig", Rlig}, {"calt", Calt}, {"kern", Kern}}

func collectFeatures(m *mapBuilder, p *otPlan, key planKey) {
	m.enableFeature(tag("rvrn"), 0)
	m.addGSUBPause(nil)
	if key.script.rtl {
		m.enableFeature(tag("rtla"), 0)
	} else {
		m.enableFeature(tag("ltra"), 0)
		m.enableFeature(tag("ltrm"), 0)
	}
	m.addFeature(tag("frac"), 0, 1)
	m.addFeature(tag("numr"), 0, 1)
	m.addFeature(tag("dnom"), 0, 1)
	m.enableFeature(tag("Harf"), 0)
	m.enableFeature(tag("HARF"), 0)
	if p.shaper.collectFeatures != nil {
		p.shaper.collectFeatures(m, p)
	}
	m.enableFeature(tag("Buzz"), 0)
	m.enableFeature(tag("BUZZ"), 0)
	for _, f := range commonFeatures {
		m.addFeature(tag(f.tag), f.flags, 1)
	}
	for _, f := range horizontalFeatures {
		m.addFeature(tag(f.tag), f.flags, 1)
	}
	// the features styles, and letter spacing, turn off, and those styles
	// set
	for _, f := range disableable {
		if key.disabled&f.f != 0 {
			m.addFeature(tag(f.tag), fGlobal, 0)
		}
	}
	for _, f := range p.user {
		m.addFeature(tag(f.Tag), fGlobal, f.Value)
	}
	if p.shaper.overrideFeatures != nil {
		p.shaper.overrideFeatures(m, p)
	}
}

func compilePlan(m *mapBuilder, p *otPlan, ls [2]reader) {
	o := p.face
	tables := [2]*otTable{&o.gsub, &o.gpos}
	const globalShift = 31
	globalBit := uint32(1) << globalShift
	p.globalMask = globalBit
	var reqIndex [2]int
	var reqTag [2]uint32
	reqStage := [2]int{}
	var featIdx [2]map[uint32]int
	for t := range 2 {
		featIdx[t], reqIndex[t] = tables[t].featureIndices(ls[t])
		if reqIndex[t] >= 0 {
			reqTag[t] = tables[t].featureTag(reqIndex[t])
		}
	}
	// sort features and merge those added twice
	fs := m.features
	slices.SortStableFunc(fs, func(a, b featureInfo) int {
		if a.tag != b.tag {
			if a.tag < b.tag {
				return -1
			}
			return 1
		}
		return a.seq - b.seq
	})
	if len(fs) > 0 {
		j := 0
		for i := 1; i < len(fs); i++ {
			if fs[i].tag != fs[j].tag {
				j++
				fs[j] = fs[i]
				continue
			}
			if fs[i].flags&fGlobal != 0 {
				fs[j].flags |= fGlobal
				fs[j].maxValue = fs[i].maxValue
				fs[j].defaultValue = fs[i].defaultValue
			} else {
				fs[j].flags &^= fGlobal
				fs[j].maxValue = max(fs[j].maxValue, fs[i].maxValue)
			}
			fs[j].flags |= fs[i].flags & fHasFallback
			fs[j].stage[0] = min(fs[j].stage[0], fs[i].stage[0])
			fs[j].stage[1] = min(fs[j].stage[1], fs[i].stage[1])
		}
		fs = fs[:j+1]
	}
	// allocate mask bits
	nextBit := 4
	for _, fi := range fs {
		for t := range 2 {
			if reqTag[t] == fi.tag {
				reqStage[t] = fi.stage[t]
			}
		}
		need := 0
		if !(fi.flags&fGlobal != 0 && fi.maxValue == 1) {
			need = min(maxFeatureBits, bits.Len(uint(fi.maxValue)))
		}
		if fi.maxValue == 0 || nextBit+need > globalShift {
			continue
		}
		found := false
		var index [2]int
		for t := range 2 {
			if i, ok := featIdx[t][fi.tag]; ok {
				index[t] = i
				found = true
			} else {
				index[t] = -1
			}
		}
		if !found && fi.flags&fGlobalSearch != 0 {
			for t := range 2 {
				if i := tables[t].findFeatureAnywhere(fi.tag); i >= 0 {
					index[t] = i
					found = true
				}
			}
		}
		if !found && fi.flags&fHasFallback == 0 {
			continue
		}
		fm := featureMap{tag: fi.tag, index: index, stage: fi.stage,
			autoZWNJ: fi.flags&fManualZWNJ == 0, autoZWJ: fi.flags&fManualZWJ == 0,
			perSyllable: fi.flags&fPerSyllable != 0, global: fi.flags&fGlobal != 0}
		if fi.flags&fGlobal != 0 && fi.maxValue == 1 {
			fm.shift, fm.mask = globalShift, globalBit
		} else {
			fm.shift = nextBit
			fm.mask = (uint32(1)<<(nextBit+need) - 1) &^ (uint32(1)<<nextBit - 1)
			nextBit += need
			p.globalMask |= uint32(fi.defaultValue<<fm.shift) & fm.mask
		}
		fm.one = uint32(1) << fm.shift & fm.mask
		p.features = append(p.features, fm)
	}
	m.addPause(0, nil)
	m.addPause(1, nil)
	for t := range 2 {
		var lookups []lookupMap
		si := 0
		last := 0
		add := func(fi int, mask uint32, zwnj, zwj, perSyl bool, tg uint32) {
			for _, li := range tables[t].featureLookups(fi) {
				lookups = append(lookups, lookupMap{index: li, mask: mask, autoZWNJ: zwnj, autoZWJ: zwj,
					perSyllable: perSyl, tag: tg})
			}
		}
		for stage := 0; stage < m.stage[t]; stage++ {
			if reqIndex[t] >= 0 && reqStage[t] == stage {
				add(reqIndex[t], globalBit, true, true, false, reqTag[t])
			}
			for _, f := range p.features {
				if f.stage[t] == stage && f.index[t] >= 0 {
					add(f.index[t], f.mask, f.autoZWNJ, f.autoZWJ, f.perSyllable, f.tag)
				}
			}
			// sort this stage's lookups and merge duplicates
			if last+1 < len(lookups) {
				s := lookups[last:]
				slices.SortStableFunc(s, func(a, b lookupMap) int { return a.index - b.index })
				j := last
				for i := j + 1; i < len(lookups); i++ {
					if lookups[i].index != lookups[j].index {
						j++
						lookups[j] = lookups[i]
						continue
					}
					lookups[j].mask |= lookups[i].mask
					lookups[j].autoZWNJ = lookups[j].autoZWNJ && lookups[i].autoZWNJ
					lookups[j].autoZWJ = lookups[j].autoZWJ && lookups[i].autoZWJ
				}
				lookups = lookups[:j+1]
			}
			last = len(lookups)
			if si < len(m.pauses[t]) && m.pauses[t][si].index == stage {
				p.stages[t] = append(p.stages[t], stageMap{lastLookup: len(lookups), fn: m.pauses[t][si].fn})
				si++
			}
		}
		p.lookups[t] = lookups
	}
}

// shapeTrace, when set (by tests), is called after each lookup.
var shapeTrace func(msg string, b *otBuffer)

// apply applies the plan's lookups of a table to b, running the pauses
// between stages (HarfBuzz's hb_ot_map_t::apply).
func (p *otPlan) apply(t int, f *Font, b *otBuffer) {
	o := p.face
	c := otApply{b: b, face: o, gpos: t == 1, hasClasses: o.gdef.hasClasses()}
	c.t = &o.gsub
	if t == 1 {
		c.t = &o.gpos
	}
	i := 0
	for _, st := range p.stages[t] {
		for ; i < st.lastLookup && b.successful; i++ {
			lm := &p.lookups[t][i]
			if lm.index >= len(c.t.lookups) {
				continue
			}
			l := &c.t.lookups[lm.index]
			c.lookupIndex = lm.index
			c.lookupMask = lm.mask
			c.autoZWJ, c.autoZWNJ = lm.autoZWJ, lm.autoZWNJ
			c.perSyllable = lm.perSyllable
			c.nestingLeft = maxNesting
			c.applyString(l)
			if shapeTrace != nil {
				shapeTrace(fmt.Sprintf("lookup %d %s", lm.index, tagString(lm.tag)), b)
			}
		}
		if st.fn != nil {
			st.fn(p, f, b)
			if shapeTrace != nil {
				shapeTrace("pause", b)
			}
		}
	}
}
