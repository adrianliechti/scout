package font

import "sort"

// The Universal Shaping Engine (hb-ot-shaper-use.cc, after Microsoft's
// "Developing OpenType Fonts for the Universal Shaping Engine"), for the
// Brahmic scripts that have no shaper of their own: Sinhala, Tibetan,
// Balinese, Javanese, Sundanese, Tai Tham, Chakma, Newa and others.
// Clusters by the USE grammar over each character's USE category
// (use_table.go), a dotted circle in broken clusters; the default
// pre-processing features, then rphf and pref, whose results are noted,
// then the orthographic unit features at once; then a repha moves to
// before the first post-base glyph, pre-base vowels and pre-base
// reordering consonants to after the last halant before them; the
// topographical forms and the presentation features apply last. The
// Arabic joining of the USE scripts that join (Mongolian, Adlam, ...) is
// not done: those scripts are not shaped.

// USE categories (hb-ot-shaper-use-machine.rl).
const (
	ucO     = 0
	ucB     = 1
	ucN     = 4
	ucGB    = 5
	ucCGJ   = 6
	ucSUB   = 11
	ucH     = 12
	ucHN    = 13
	ucZWNJ  = 14
	ucWJ    = 16
	ucR     = 18
	ucCS    = 43
	ucIS    = 44
	ucSk    = 48
	ucG     = 49
	ucJ     = 50
	ucSB    = 51
	ucSE    = 52
	ucHVM   = 53
	ucHM    = 54
	ucHR    = 55
	ucRK    = 56
	ucSP    = 57
	ucFAbv  = 24
	ucFBlw  = 25
	ucFPst  = 26
	ucMAbv  = 27
	ucMBlw  = 28
	ucMPst  = 29
	ucMPre  = 30
	ucCMAbv = 31
	ucCMBlw = 32
	ucVAbv  = 33
	ucVBlw  = 34
	ucVPst  = 35
	ucVPre  = 22
	ucVMAbv = 37
	ucVMBlw = 38
	ucVMPst = 39
	ucVMPre = 23
	ucSMAbv = 41
	ucSMBlw = 42
	ucFMAbv = 45
	ucFMBlw = 46
	ucFMPst = 47
)

type useRange struct {
	lo, hi rune
	cat    uint8
}

func useCategory(c rune) uint8 {
	i := sort.Search(len(useRanges), func(i int) bool { return useRanges[i].hi >= c })
	if i < len(useRanges) && useRanges[i].lo <= c {
		return useRanges[i].cat
	}
	return ucO
}

// USE syllable types.
const (
	useViramaTerminated = iota
	useSakotTerminated
	useStandard
	useNumberJoinerTerminated
	useNumeral
	useSymbol
	useHieroglyph
	useBroken
	useNon
)

// useMachine is HarfBuzz's USE syllable grammar
// (hb-ot-shaper-use-machine.rl).
var useMachine = func() *machine {
	h := cats(ucH, ucHVM, ucIS, ucSk)
	consonantModifiers := seq(star(cats(ucCMAbv)), star(cats(ucCMBlw)),
		star(seq(alt(seq(h, cats(ucB)), cats(ucSUB)), star(cats(ucCMAbv)), star(cats(ucCMBlw)))))
	medialConsonants := seq(opt(cats(ucMPre)), opt(cats(ucMAbv)), opt(cats(ucMBlw)), opt(cats(ucMPst)))
	dependentVowels := alt(seq(star(cats(ucVPre)), star(cats(ucVAbv)), star(cats(ucVBlw)), star(cats(ucVPst))),
		cats(ucH))
	vowelModifiers := seq(opt(cats(ucHVM)), star(cats(ucVMPre)), star(cats(ucVMAbv)), star(cats(ucVMBlw)),
		star(cats(ucVMPst)))
	finalConsonants := seq(star(cats(ucFAbv)), star(cats(ucFBlw)), star(cats(ucFPst)))
	finalModifiers := alt(seq(star(cats(ucFMAbv)), star(cats(ucFMBlw))), opt(cats(ucFMPst)))
	start := seq(opt(cats(ucR, ucCS)), cats(ucB, ucGB))
	middle := seq(consonantModifiers, medialConsonants, dependentVowels, vowelModifiers,
		star(seq(cats(ucSk), cats(ucB))))
	complexTail := seq(middle, finalConsonants, finalModifiers)
	numberJoinerTail := seq(star(seq(cats(ucHN), cats(ucN))), cats(ucHN))
	numeralTail := plus(seq(cats(ucHN), cats(ucN)))
	symbolTail := alt(seq(plus(cats(ucSMAbv)), star(cats(ucSMBlw))), plus(cats(ucSMBlw)))
	viramaTail := seq(consonantModifiers, cats(ucIS, ucRK))
	sakotTail := seq(middle, cats(ucSk))
	tail := alt(complexTail, sakotTail, symbolTail, viramaTail)
	zwnj := opt(cats(ucZWNJ))
	hieroglyph := seq(star(cats(ucSB)), cats(ucG), opt(cats(ucHR)), opt(cats(ucHM)), star(cats(ucSE)),
		star(seq(cats(ucJ), star(cats(ucSB)), opt(seq(cats(ucG), opt(cats(ucHR)), opt(cats(ucHM)), star(cats(ucSE)))))))
	return newMachine(
		seq(start, viramaTail, zwnj),
		seq(start, sakotTail, zwnj),
		seq(start, complexTail, zwnj),
		seq(cats(ucN), numberJoinerTail, zwnj),
		seq(cats(ucN), opt(numeralTail), zwnj),
		seq(alt(cats(ucO), cats(ucGB), plus(cats(ucSB))), opt(tail), zwnj),
		seq(hieroglyph, zwnj),
		cats(ucFMPst),
		seq(opt(cats(ucR)), alt(tail, numberJoinerTail, numeralTail), zwnj),
		anyCat(),
	)
}()

var useMachineTypes = []uint8{useViramaTerminated, useSakotTerminated, useStandard, useNumberJoinerTerminated,
	useNumeral, useSymbol, useHieroglyph, useNon, useBroken, useNon}

// findSyllablesUSE sets the syllables by the USE grammar, which skips
// CGJ and a ZWNJ before a mark (those take the syllable before them).
func (b *otBuffer) findSyllablesUSE() {
	info := b.info
	var idx []int
	var cs []uint8
	for i := range info {
		if info[i].cat == ucCGJ {
			continue
		}
		if info[i].cat == ucZWNJ {
			mark := false
			for j := i + 1; j < len(info); j++ {
				if info[j].cat != ucCGJ {
					mark = info[j].isUnicodeMark()
					break
				}
			}
			if mark {
				continue
			}
		}
		idx = append(idx, i)
		cs = append(cs, info[i].cat)
	}
	serial := uint8(1)
	for p := 0; p < len(cs); {
		n, which := useMachine.match(cs[p:])
		t := uint8(useNon)
		if n == 0 {
			n = 1
		} else {
			t = useMachineTypes[which]
		}
		if t == useBroken {
			b.hasBroken = true
		}
		end := len(info)
		if p+n < len(idx) {
			end = idx[p+n]
		}
		for i := idx[p]; i < end; i++ {
			info[i].syl = serial<<4 | t
		}
		serial++
		if serial == 16 {
			serial = 1
		}
		p += n
	}
}

var useTopographical = [...]string{"isol", "init", "medi", "fina"}

const (
	joinIsol = iota
	joinInit
	joinMedi
	joinFina
	joinNone
)

type usePlan struct {
	rphf  uint32
	topo  [4]uint32
	other uint32
}

var useShaper = &otShaper{
	name: "use",
	collectFeatures: func(m *mapBuilder, p *otPlan) {
		m.addGSUBPause(setupSyllablesUSE)
		// default glyph pre-processing
		m.enableFeature(tag("locl"), fPerSyllable)
		m.enableFeature(tag("ccmp"), fPerSyllable)
		m.enableFeature(tag("nukt"), fPerSyllable)
		m.enableFeature(tag("akhn"), fManualZWJ|fPerSyllable)
		// reordering
		m.addGSUBPause(clearSubstitutionFlags)
		m.addFeature(tag("rphf"), fManualZWJ|fPerSyllable, 1)
		m.addGSUBPause(recordRphfUSE)
		m.addGSUBPause(clearSubstitutionFlags)
		m.enableFeature(tag("pref"), fManualZWJ|fPerSyllable)
		m.addGSUBPause(recordPrefUSE)
		// orthographic units
		for _, t := range []string{"rkrf", "abvf", "blwf", "half", "pstf", "vatu", "cjct"} {
			m.enableFeature(tag(t), fManualZWJ|fPerSyllable)
		}
		m.addGSUBPause(reorderUSE)
		m.addGSUBPause(nil)
		// topographical features
		for _, t := range useTopographical {
			m.addFeature(tag(t), 0, 1)
		}
		m.addGSUBPause(nil)
		// standard typographic presentation
		for _, t := range []string{"abvs", "blws", "haln", "pres", "psts"} {
			m.enableFeature(tag(t), fManualZWJ)
		}
	},
	dataCreate: func(p *otPlan) any {
		up := &usePlan{rphf: p.oneMask(tag("rphf"))}
		all := uint32(0)
		for i, t := range useTopographical {
			if f := p.feature(tag(t)); f != nil && !f.global {
				up.topo[i] = f.one
				all |= f.one
			}
		}
		up.other = ^all
		return up
	},
	preprocessText: preprocessVowelConstraints,
	compose:        composeKhmer, // (Unicode's, but no split matra recomposed)
	setupMasks: func(p *otPlan, b *otBuffer, f *Font) {
		for i := range b.info {
			b.info[i].cat = useCategory(b.info[i].cp)
		}
	},
	normalization:  normComposedDiacriticsNoShortCircuit,
	zeroWidthMarks: zeroMarksByGDEFEarly,
}

func clearSubstitutionFlags(p *otPlan, f *Font, b *otBuffer) bool {
	for i := range b.info {
		b.info[i].props &^= gpSubstituted
	}
	return false
}

func setupSyllablesUSE(p *otPlan, f *Font, b *otBuffer) bool {
	b.findSyllablesUSE()
	up := p.data.(*usePlan)
	info := b.info
	// rphf: on a repha, else the first three glyphs
	if up.rphf != 0 {
		for start := 0; start < len(info); {
			end := b.nextSyllable(start)
			limit := min(3, end-start)
			if info[start].cat == ucR {
				limit = 1
			}
			for i := start; i < start+limit; i++ {
				info[i].mask |= up.rphf
			}
			start = end
		}
	}
	// topographical forms of syllables that join
	if up.other == ^uint32(0) {
		return false
	}
	lastStart, lastForm := 0, joinNone
	for start := 0; start < len(info); {
		end := b.nextSyllable(start)
		t := info[start].syl & 0x0f
		base := start
		if info[base].cat == ucR || info[base].cat == ucCS {
			base++
		}
		if base < end && info[base].cat == ucGB {
			t = useNon // generic bases take marks but don't join words
		}
		switch t {
		case useHieroglyph, useNon, useSymbol:
			lastForm = joinNone
		default:
			join := lastForm == joinFina || lastForm == joinIsol
			if join {
				if lastForm == joinFina {
					lastForm = joinMedi
				} else {
					lastForm = joinInit
				}
				for i := lastStart; i < start; i++ {
					info[i].mask = info[i].mask&up.other | up.topo[lastForm]
				}
			}
			lastForm = joinIsol
			if join {
				lastForm = joinFina
			}
			for i := start; i < end; i++ {
				info[i].mask = info[i].mask&up.other | up.topo[lastForm]
			}
		}
		lastStart = start
		for i := start; i < end; i++ {
			if info[i].cat == ucZWNJ {
				lastForm = joinNone
				break
			}
		}
		start = end
	}
	return false
}

// recordRphfUSE notes a repha the font formed as R.
func recordRphfUSE(p *otPlan, f *Font, b *otBuffer) bool {
	mask := p.data.(*usePlan).rphf
	if mask == 0 {
		return false
	}
	for start := 0; start < len(b.info); {
		end := b.nextSyllable(start)
		for i := start; i < end && b.info[i].mask&mask != 0; i++ {
			if b.info[i].substituted() {
				b.info[i].cat = ucR
				break
			}
		}
		start = end
	}
	return false
}

// recordPrefUSE notes a pre-base reordering form the font formed as
// VPre, which reorders the same way.
func recordPrefUSE(p *otPlan, f *Font, b *otBuffer) bool {
	for start := 0; start < len(b.info); {
		end := b.nextSyllable(start)
		for i := start; i < end; i++ {
			if b.info[i].substituted() {
				b.info[i].cat = ucVPre
				break
			}
		}
		start = end
	}
	return false
}

func isHalantUSE(g *otGlyph) bool {
	return (g.cat == ucH || g.cat == ucHVM || g.cat == ucIS) && !g.ligated()
}

const usePostBase = 1<<ucFAbv | 1<<ucFBlw | 1<<ucFPst | 1<<ucFMAbv | 1<<ucFMBlw | 1<<ucFMPst | 1<<ucMAbv |
	1<<ucMBlw | 1<<ucMPst | 1<<ucMPre | 1<<ucVAbv | 1<<ucVBlw | 1<<ucVPst | 1<<ucVPre | 1<<ucVMAbv |
	1<<ucVMBlw | 1<<ucVMPst | 1<<ucVMPre

func reorderUSE(p *otPlan, f *Font, b *otBuffer) bool {
	ret := b.insertDottedCircles(f, useBroken, ucB, ucR, -1, -1, -1)
	for start := 0; start < len(b.info); {
		end := b.nextSyllable(start)
		reorderSyllableUSE(b, start, end)
		start = end
	}
	return ret
}

func reorderSyllableUSE(b *otBuffer, start, end int) {
	switch b.info[start].syl & 0x0f {
	case useViramaTerminated, useSakotTerminated, useStandard, useSymbol, useBroken:
	default:
		return
	}
	info := b.info
	// a repha moves before the first post-base glyph, or to the end
	if info[start].cat == ucR && end-start > 1 {
		for i := start + 1; i < end; i++ {
			post := uint64(1)<<info[i].cat&usePostBase != 0 || isHalantUSE(&info[i])
			if post || i == end-1 {
				if post {
					i--
				}
				b.mergeClusters(start, i+1)
				t := info[start]
				copy(info[start:i], info[start+1:i+1])
				info[i] = t
				break
			}
		}
	}
	// pre-base vowels and reordering forms move back, after a halant
	j := start
	for i := start; i < end; i++ {
		if isHalantUSE(&info[i]) {
			j = i + 1
		} else if (info[i].cat == ucVPre || info[i].cat == ucVMPre) && info[i].ligComp() == 0 && j < i {
			b.mergeClusters(j, i+1)
			t := info[i]
			copy(info[j+1:i+1], info[j:i])
			info[j] = t
		}
	}
}

// useScript returns a script shaped with USE, of OpenType tag t, but in
// a font made for the default script (as HarfBuzz does).
func useScript(name, t string) *otScript {
	return &otScript{name: name, tags: tags(t), shaper: func(chosen uint32) *otShaper {
		if chosen == tagDFLT || chosen == taglatn {
			return defaultShaper
		}
		return useShaper
	}}
}

// USE scripts by block.
var (
	scriptSinhala = useScript("Sinhala", "sinh")
	useBlocks     = []struct {
		lo, hi rune
		sc     *otScript
	}{
		{0x0f00, 0x0fff, useScript("Tibetan", "tibt")},
		{0x1700, 0x171f, useScript("Tagalog", "tglg")},
		{0x1720, 0x173f, useScript("Hanunoo", "hano")},
		{0x1740, 0x175f, useScript("Buhid", "buhd")},
		{0x1760, 0x177f, useScript("Tagbanwa", "tagb")},
		{0x1900, 0x194f, useScript("Limbu", "limb")},
		{0x1950, 0x197f, useScript("Tai Le", "tale")},
		{0x1a00, 0x1a1f, useScript("Buginese", "bugi")},
		{0x1a20, 0x1aaf, useScript("Tai Tham", "lana")},
		{0x1b00, 0x1b7f, useScript("Balinese", "bali")},
		{0x1b80, 0x1bbf, useScript("Sundanese", "sund")},
		{0x1bc0, 0x1bff, useScript("Batak", "batk")},
		{0x1c00, 0x1c4f, useScript("Lepcha", "lepc")},
		{0xa800, 0xa82f, useScript("Syloti Nagri", "sylo")},
		{0xa880, 0xa8df, useScript("Saurashtra", "saur")},
		{0xa900, 0xa92f, useScript("Kayah Li", "kali")},
		{0xa930, 0xa95f, useScript("Rejang", "rjng")},
		{0xa980, 0xa9df, useScript("Javanese", "java")},
		{0xaa00, 0xaa5f, useScript("Cham", "cham")},
		{0xaa80, 0xaadf, useScript("Tai Viet", "tavt")},
		{0xabc0, 0xabff, useScript("Meetei Mayek", "mtei")},
		{0x11000, 0x1107f, useScript("Brahmi", "brah")},
		{0x11080, 0x110cf, useScript("Kaithi", "kthi")},
		{0x11100, 0x1114f, useScript("Chakma", "cakm")},
		{0x11180, 0x111df, useScript("Sharada", "shrd")},
		{0x11200, 0x1124f, useScript("Khojki", "khoj")},
		{0x112b0, 0x112ff, useScript("Khudawadi", "sind")},
		{0x11300, 0x1137f, useScript("Grantha", "gran")},
		{0x11400, 0x1147f, useScript("Newa", "newa")},
		{0x11480, 0x114df, useScript("Tirhuta", "tirh")},
		{0x11580, 0x115ff, useScript("Siddham", "sidd")},
		{0x11600, 0x1165f, useScript("Modi", "modi")},
		{0x11680, 0x116cf, useScript("Takri", "takr")},
		{0x11700, 0x1174f, useScript("Ahom", "ahom")},
	}
)

// useScriptOf returns the USE script of c, nil for none.
func useScriptOf(c rune) *otScript {
	i := sort.Search(len(useBlocks), func(i int) bool { return useBlocks[i].hi >= c })
	if i < len(useBlocks) && useBlocks[i].lo <= c {
		return useBlocks[i].sc
	}
	return nil
}
