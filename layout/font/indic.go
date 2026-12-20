package font

import "sort"

// The Indic shaper, as HarfBuzz implements it (hb-ot-shaper-indic.cc)
// after Microsoft's script development specifications for Devanagari,
// Bengali, Gurmukhi, Gujarati, Oriya, Tamil, Telugu, Kannada and
// Malayalam: text is split into syllables (indicMachine); in each, the
// base consonant is found, a reph, pre-base matras and pre-base
// reordering consonants are moved, and the basic shaping features are
// applied one at a time with masks saying which glyphs each may form
// (rphf the reph, half the half forms before the base, blwf and pstf
// the below- and post-base forms after it); then final reordering moves
// the matras and the reph to where the forms formed put them, and the
// presentation features apply. Fonts for the new specifications
// ('dev2', ...) and the old ('deva', ...) are told apart by the script
// tag the font's GSUB has.

// Indic categories (the syllable machine's alphabet, indic_table.go).
const (
	icX            = 0
	icC            = 1
	icV            = 2
	icN            = 3
	icH            = 4
	icZWNJ         = 5
	icZWJ          = 6
	icM            = 7
	icSM           = 8
	icA            = 9 // also VD
	icPlaceholder  = 10
	icDottedCircle = 11
	icRS           = 12
	icMPst         = 13
	icRepha        = 14
	icRa           = 15
	icCM           = 16
	icSymbol       = 17
	icCS           = 18
	icSMPst        = 57
)

// Positions of glyphs in a syllable, from left to right.
const (
	posStart = iota
	posRaToBecomeReph
	posPreM
	posPreC
	posBaseC
	posAfterMain
	posAboveC
	posBeforeSub
	posBelowC
	posAfterSub
	posBeforePost
	posPostC
	posAfterPost
	posSMVD
	posEnd
)

type indicRange struct {
	lo, hi rune
	v      uint16
}

// indicCategories returns the shaping category and position of c.
func indicCategories(c rune) (cat, pos uint8) {
	i := sort.Search(len(indicRanges), func(i int) bool { return indicRanges[i].hi >= c })
	if i < len(indicRanges) && indicRanges[i].lo <= c {
		v := indicRanges[i].v
		return uint8(v), uint8(v >> 8)
	}
	return icX, posEnd
}

// Syllable types.
const (
	sylConsonant = iota
	sylVowel
	sylStandalone
	sylSymbol
	sylBroken
	sylNonIndic
)

// indicMachine is HarfBuzz's Indic syllable grammar
// (hb-ot-shaper-indic-machine.rl).
var indicMachine = func() *machine {
	c := cats(icC, icRa)
	n := seq(opt(seq(opt(cats(icZWNJ)), cats(icRS))), opt(seq(cats(icN), opt(cats(icN)))))
	z := cats(icZWJ, icZWNJ)
	reph := alt(seq(cats(icRa), cats(icH)), cats(icRepha))
	sm := cats(icSM, icSMPst)
	cn := seq(c, opt(cats(icZWJ)), opt(n))
	symbol := seq(cats(icSymbol), opt(cats(icN)))
	matraGroup := seq(star(z), alt(cats(icM), seq(opt(sm), cats(icMPst))), opt(cats(icN)), opt(cats(icH)))
	syllableTail := seq(opt(seq(opt(z), sm, opt(sm), opt(cats(icZWNJ)))), star(cats(icA)))
	halantGroup := seq(opt(z), cats(icH), opt(seq(cats(icZWJ), opt(cats(icN)))))
	finalHalantGroup := alt(halantGroup, seq(cats(icH), cats(icZWNJ)))
	medialGroup := opt(cats(icCM))
	halantOrMatraGroup := alt(finalHalantGroup, star(matraGroup))
	complexTail := seq(star(seq(halantGroup, cn)), medialGroup, halantOrMatraGroup, syllableTail)
	return newMachine(
		seq(opt(cats(icRepha, icCS)), cn, complexTail),                   // consonant syllable
		seq(opt(reph), cats(icV), opt(n), alt(cats(icZWJ), complexTail)), // vowel syllable
		seq(alt(seq(opt(cats(icRepha, icCS)), cats(icPlaceholder)), seq(opt(reph), cats(icDottedCircle))),
			opt(n), complexTail), // standalone cluster
		seq(symbol, syllableTail),           // symbol cluster
		cats(icSMPst),                       // (a non-Indic cluster)
		seq(opt(reph), opt(n), complexTail), // broken cluster
		anyCat(),                            // other: a non-Indic cluster
	)
}()

var indicMachineTypes = []uint8{sylConsonant, sylVowel, sylStandalone, sylSymbol, sylNonIndic, sylBroken, sylNonIndic}

// findSyllables sets the syllables of the buffer by machine m, whose
// patterns are of the syllable types types; it reports whether a broken
// cluster was found.
func (b *otBuffer) findSyllables(m *machine, types []uint8, broken uint8) {
	cs := make([]uint8, len(b.info))
	for i := range b.info {
		cs[i] = b.info[i].cat
	}
	serial := uint8(1)
	for p := 0; p < len(cs); {
		n, which := m.match(cs[p:])
		t := uint8(sylNonIndic)
		if n == 0 {
			n = 1
		} else {
			t = types[which]
		}
		if t == broken {
			b.hasBroken = true
		}
		for i := p; i < p+n; i++ {
			b.info[i].syl = serial<<4 | t
		}
		serial++
		if serial == 16 {
			serial = 1
		}
		p += n
	}
}

// nextSyllable returns the end of the syllable that starts at start.
func (b *otBuffer) nextSyllable(start int) int {
	s := b.info[start].syl
	for start++; start < len(b.info) && b.info[start].syl == s; start++ {
	}
	return start
}

// insertDottedCircles inserts a dotted circle at the start of each
// broken cluster (after a reph), as a base for its marks
// (hb_syllabic_insert_dotted_circles).
func (b *otBuffer) insertDottedCircles(f *Font, broken, dcCat uint8, rephaCat, dcPos, raCat, halantCat int) bool {
	if !b.hasBroken {
		return false
	}
	dg := f.glyph(0x25cc).g
	if dg == 0 {
		return false
	}
	dc := otGlyph{cp: 0x25cc, gid: dg, cat: dcCat}
	if dcPos >= 0 {
		dc.pos = uint8(dcPos)
	}
	b.clearOutput()
	b.idx = 0
	last := uint8(0)
	for b.idx < len(b.info) && b.successful {
		s := b.cur().syl
		if last != s && s&0x0f == broken {
			last = s
			g := dc
			g.cluster, g.mask, g.syl = b.cur().cluster, b.cur().mask, s
			if rephaCat >= 0 {
				for b.idx < len(b.info) && last == b.cur().syl && b.cur().cat == uint8(rephaCat) {
					b.nextGlyph()
				}
			}
			if raCat >= 0 && b.idx+1 < len(b.info) && b.cur().cat == uint8(raCat) &&
				b.info[b.idx+1].syl == last && b.info[b.idx+1].cat == uint8(halantCat) {
				b.nextGlyph()
				b.nextGlyph()
			}
			b.outputInfo(g)
		} else {
			b.nextGlyph()
		}
	}
	b.sync()
	return true
}

// Reph positions, modes and below-forms modes of the Indic scripts.
const (
	rephAfterMain  = posAfterMain
	rephBeforeSub  = posBeforeSub
	rephAfterSub   = posAfterSub
	rephBeforePost = posBeforePost
	rephAfterPost  = posAfterPost

	rephImplicit = iota // Ra,H
	rephExplicit        // Ra,H,ZWJ
	rephLogRepha        // an encoded repha, reordered

	blwfPreAndPost = 0
	blwfPostOnly   = 1
)

type indicConfig struct {
	hasOldSpec bool
	virama     rune
	rephPos    int
	rephMode   int
	blwfMode   int
	kannada    bool
	devanagari bool
	malayalam  bool
	tamil      bool
}

// Indic scripts.
var (
	scriptDevanagari = indicScript("Devanagari", "dev2", "deva",
		&indicConfig{true, 0x094d, rephBeforePost, rephImplicit, blwfPreAndPost, false, true, false, false})
	scriptBengali = indicScript("Bengali", "bng2", "beng",
		&indicConfig{true, 0x09cd, rephAfterSub, rephImplicit, blwfPreAndPost, false, false, false, false})
	scriptGurmukhi = indicScript("Gurmukhi", "gur2", "guru",
		&indicConfig{true, 0x0a4d, rephBeforeSub, rephImplicit, blwfPreAndPost, false, false, false, false})
	scriptGujarati = indicScript("Gujarati", "gjr2", "gujr",
		&indicConfig{true, 0x0acd, rephBeforePost, rephImplicit, blwfPreAndPost, false, false, false, false})
	scriptOriya = indicScript("Oriya", "ory2", "orya",
		&indicConfig{true, 0x0b4d, rephAfterMain, rephImplicit, blwfPreAndPost, false, false, false, false})
	scriptTamil = indicScript("Tamil", "tml2", "taml",
		&indicConfig{true, 0x0bcd, rephAfterPost, rephImplicit, blwfPreAndPost, false, false, false, true})
	scriptTelugu = indicScript("Telugu", "tel2", "telu",
		&indicConfig{true, 0x0c4d, rephAfterPost, rephExplicit, blwfPostOnly, false, false, false, false})
	scriptKannada = indicScript("Kannada", "knd2", "knda",
		&indicConfig{true, 0x0ccd, rephAfterPost, rephImplicit, blwfPostOnly, true, false, false, false})
	scriptMalayalam = indicScript("Malayalam", "mlm2", "mlym",
		&indicConfig{true, 0x0d4d, rephAfterMain, rephLogRepha, blwfPreAndPost, false, false, true, false})
)

// indicScript returns an Indic script: its new and old script tags, and
// the Indic shaper but for fonts made for the default script.
func indicScript(name, newTag, oldTag string, cfg *indicConfig) *otScript {
	return &otScript{name: name, tags: tags(newTag, oldTag), data: cfg, shaper: func(chosen uint32) *otShaper {
		if chosen == tagDFLT || chosen == taglatn {
			return defaultShaper
		}
		return indicShaper
	}}
}

func tags(ts ...string) []uint32 {
	out := make([]uint32, len(ts))
	for i, t := range ts {
		out[i] = tag(t)
	}
	return out
}

// The Indic features, in the order they apply.
const (
	inNukt = iota
	inAkhn
	inRphf
	inRkrf
	inPref
	inBlwf
	inAbvf
	inHalf
	inPstf
	inVatu
	inCjct
	inInit // the first feature applied after final reordering
	inPres
	inAbvs
	inBlws
	inPsts
	inHaln
	inNumFeatures
)

var indicFeatures = [inNumFeatures]struct {
	tag   string
	flags int
}{
	{"nukt", fGlobalManualJoiners | fPerSyllable},
	{"akhn", fGlobalManualJoiners | fPerSyllable},
	{"rphf", fManualJoiners | fPerSyllable},
	{"rkrf", fGlobalManualJoiners | fPerSyllable},
	{"pref", fManualJoiners | fPerSyllable},
	{"blwf", fManualJoiners | fPerSyllable},
	{"abvf", fManualJoiners | fPerSyllable},
	{"half", fManualJoiners | fPerSyllable},
	{"pstf", fManualJoiners | fPerSyllable},
	{"vatu", fGlobalManualJoiners | fPerSyllable},
	{"cjct", fGlobalManualJoiners | fPerSyllable},
	{"init", fManualJoiners | fPerSyllable},
	{"pres", fGlobalManualJoiners | fPerSyllable},
	{"abvs", fGlobalManualJoiners | fPerSyllable},
	{"blws", fGlobalManualJoiners | fPerSyllable},
	{"psts", fGlobalManualJoiners | fPerSyllable},
	{"haln", fGlobalManualJoiners | fPerSyllable},
}

var indicShaper = &otShaper{
	name:             "indic",
	collectFeatures:  collectIndicFeatures,
	overrideFeatures: overrideIndicFeatures,
	dataCreate:       newIndicPlan,
	preprocessText:   preprocessVowelConstraints,
	decompose:        decomposeIndic,
	compose:          composeIndic,
	setupMasks:       setupIndicMasks,
	normalization:    normComposedDiacriticsNoShortCircuit,
	zeroWidthMarks:   zeroMarksNone,
}

func collectIndicFeatures(m *mapBuilder, p *otPlan) {
	m.addGSUBPause(setupIndicSyllables)
	m.enableFeature(tag("locl"), fPerSyllable)
	// (the Indic specifications don't ask for ccmp, but fonts use it
	// first)
	m.enableFeature(tag("ccmp"), fPerSyllable)
	m.addGSUBPause(initialReorderingIndic)
	i := 0
	for ; i < inInit; i++ {
		m.addFeature(tag(indicFeatures[i].tag), indicFeatures[i].flags, 1)
		m.addGSUBPause(nil)
	}
	m.addGSUBPause(finalReorderingIndic)
	for ; i < inNumFeatures; i++ {
		m.addFeature(tag(indicFeatures[i].tag), indicFeatures[i].flags, 1)
	}
}

func overrideIndicFeatures(m *mapBuilder, p *otPlan) {
	// ZWNJ must clear half without clearing other features
	m.addFeature(tag("half"), 0, 0)
	m.disableFeature(tag("liga"))
	m.addGSUBPause(nil)
}

// wouldSubstitute is a feature's lookups, to test whether the font forms
// a sequence by it.
type wouldSubstitute struct {
	lookups     []lookupMap
	zeroContext bool
}

func (w *wouldSubstitute) test(o *otFace, gs ...uint16) bool {
	for _, lm := range w.lookups {
		if lm.index < len(o.gsub.lookups) {
			l := &o.gsub.lookups[lm.index]
			if l.digest.mayHave(gs[0]) && o.gsub.wouldApply(l, gs, w.zeroContext) {
				return true
			}
		}
	}
	return false
}

type indicPlan struct {
	config                       *indicConfig
	isOldSpec                    bool
	virama                       uint16 // the virama's glyph
	rphf, pref, blwf, pstf, vatu wouldSubstitute
	masks                        [inNumFeatures]uint32
}

func newIndicPlan(p *otPlan) any {
	ip := &indicPlan{config: p.script.data.(*indicConfig)}
	ip.isOldSpec = ip.config.hasOldSpec && p.chosen[0]&0xff != '2'
	// zero-context tests for the new specifications, not for the old
	// ones nor Malayalam (as Uniscribe does, by HarfBuzz's tests)
	zero := !ip.isOldSpec && !ip.config.malayalam
	w := func(t string) wouldSubstitute {
		return wouldSubstitute{p.stageLookups(0, p.featureStage(0, tag(t))), zero}
	}
	ip.rphf, ip.pref, ip.blwf, ip.pstf, ip.vatu = w("rphf"), w("pref"), w("blwf"), w("pstf"), w("vatu")
	for i, f := range indicFeatures {
		if f.flags&fGlobal == 0 {
			ip.masks[i] = p.oneMask(tag(f.tag))
		}
	}
	return ip
}

func setupIndicMasks(p *otPlan, b *otBuffer, f *Font) {
	for i := range b.info {
		g := &b.info[i]
		g.cat, g.pos = indicCategories(g.cp)
	}
}

func setupIndicSyllables(p *otPlan, f *Font, b *otBuffer) bool {
	b.findSyllables(indicMachine, indicMachineTypes, sylBroken)
	return false
}

// flag returns the bit of a category below 32 (FLAG_UNSAFE).
func flag(c uint8) uint32 {
	if c < 32 {
		return 1 << c
	}
	return 0
}

const (
	consonantFlags = 1<<icC | 1<<icCS | 1<<icRa | 1<<icCM | 1<<icV | 1<<icPlaceholder | 1<<icDottedCircle
	joinerFlags    = 1<<icZWJ | 1<<icZWNJ
)

// isOneOf reports whether g is of one of the categories flags; a glyph
// that ligated is of none.
func isOneOf(g *otGlyph, flags uint32) bool {
	return !g.ligated() && flag(g.cat)&flags != 0
}

func isConsonant(g *otGlyph) bool { return isOneOf(g, consonantFlags) }
func isJoiner(g *otGlyph) bool    { return isOneOf(g, joinerFlags) }
func isHalant(g *otGlyph) bool    { return isOneOf(g, 1<<icH) }

// consonantPosition returns where a consonant goes when it follows the
// base: below it or after it if the font has such a form of it, else it
// may be the base (consonant_position_from_face; the sequences are
// tried in both orders, as fonts copied old lookups to new scripts).
func (ip *indicPlan) consonantPosition(o *otFace, consonant uint16) uint8 {
	v := ip.virama
	if ip.blwf.test(o, v, consonant) || ip.blwf.test(o, consonant, v) ||
		ip.vatu.test(o, v, consonant) || ip.vatu.test(o, consonant, v) {
		return posBelowC
	}
	if ip.pstf.test(o, v, consonant) || ip.pstf.test(o, consonant, v) {
		return posPostC
	}
	if ip.pref.test(o, v, consonant) || ip.pref.test(o, consonant, v) {
		return posPostC
	}
	return posBaseC
}

func initialReorderingIndic(p *otPlan, f *Font, b *otBuffer) bool {
	ip := p.data.(*indicPlan)
	o := p.face
	if ip.virama = f.glyph(ip.config.virama).g; ip.virama != 0 {
		for i := range b.info {
			if b.info[i].pos == posBaseC {
				b.info[i].pos = ip.consonantPosition(o, b.info[i].gid)
			}
		}
	}
	// (HarfBuzz since 15 also skips a Ra,H that starts a broken cluster;
	// Chrome 158 does not yet)
	ret := b.insertDottedCircles(f, sylBroken, icDottedCircle, icRepha, posEnd, -1, -1)
	for start := 0; start < len(b.info); {
		end := b.nextSyllable(start)
		switch b.info[start].syl & 0x0f {
		case sylConsonant, sylVowel, sylStandalone, sylBroken:
			// (vowels and placeholders act as consonants; dotted circles
			// were inserted in broken clusters)
			ip.initialReorderingConsonantSyllable(o, p, b, start, end)
		}
		start = end
	}
	return ret
}

func (ip *indicPlan) initialReorderingConsonantSyllable(o *otFace, p *otPlan, b *otBuffer, start, end int) {
	info := b.info
	cfg := ip.config
	// (legacy Kannada: Ra,H,ZWJ behaves as Ra,ZWJ,H)
	if cfg.kannada && start+3 <= end && isOneOf(&info[start], 1<<icRa) && isOneOf(&info[start+1], 1<<icH) &&
		isOneOf(&info[start+2], 1<<icZWJ) {
		b.mergeClusters(start+1, start+3)
		info[start+1], info[start+2] = info[start+2], info[start+1]
	}

	// 1. Find the base consonant: from the end, the first consonant that
	// has no below-base or post-base form, else the first consonant; a
	// Ra,H that starts the syllable with consonants after it is a reph.
	base := end
	hasReph := false
	limit := start
	if ip.masks[inRphf] != 0 && start+3 <= end &&
		(cfg.rephMode == rephImplicit && !isJoiner(&info[start+2]) ||
			cfg.rephMode == rephExplicit && info[start+2].cat == icZWJ) {
		gs := []uint16{info[start].gid, info[start+1].gid}
		if ip.rphf.test(o, gs...) ||
			cfg.rephMode == rephExplicit && ip.rphf.test(o, info[start].gid, info[start+1].gid, info[start+2].gid) {
			limit += 2
			for limit < end && isJoiner(&info[limit]) {
				limit++
			}
			base = start
			hasReph = true
		}
	} else if cfg.rephMode == rephLogRepha && info[start].cat == icRepha {
		limit++
		for limit < end && isJoiner(&info[limit]) {
			limit++
		}
		base = start
		hasReph = true
	}
	{
		i := end
		seenBelow := false
		for {
			i--
			if isConsonant(&info[i]) {
				if info[i].pos != posBelowC && (info[i].pos != posPostC || seenBelow) {
					base = i
					break
				}
				if info[i].pos == posBelowC {
					seenBelow = true
				}
				base = i
			} else if start < i && info[i].cat == icZWJ && info[i-1].cat == icH {
				// a ZWJ after a halant asks for a half form: the search stops
				break
			}
			if i <= limit {
				break
			}
		}
	}
	if hasReph && base == start && limit-base <= 2 {
		// no other consonant: no reph, Ra is the base
		hasReph = false
	}

	// 2. Matras were decomposed by normalization; 3. marks are in
	// canonical order. Reorder the characters:
	for i := start; i < base; i++ {
		info[i].pos = min(posPreC, info[i].pos)
	}
	if base < end {
		info[base].pos = posBaseC
	}
	if hasReph {
		info[start].pos = posRaToBecomeReph
	}
	// old specifications: the first halant after the base moves after
	// the last consonant (not in Kannada if a halant is already there)
	if ip.isOldSpec {
		disallowDouble := cfg.kannada
		for i := base + 1; i < end; i++ {
			if info[i].cat == icH {
				j := end - 1
				for ; j > i; j-- {
					if isConsonant(&info[j]) || disallowDouble && info[j].cat == icH {
						break
					}
				}
				if info[j].cat != icH && j > i {
					t := info[i]
					copy(info[i:j], info[i+1:j+1])
					info[j] = t
				}
				break
			}
		}
	}
	// marks move with the character before them
	{
		lastPos := uint8(posStart)
		for i := start; i < end; i++ {
			if flag(info[i].cat)&(joinerFlags|1<<icN|1<<icRS|1<<icCM|1<<icH) != 0 {
				info[i].pos = lastPos
				if info[i].cat == icH && info[i].pos == posPreM {
					// (Uniscribe doesn't move a halant with a left matra)
					for j := i; j > start; j-- {
						if info[j-1].pos != posPreM {
							info[i].pos = info[j-1].pos
							break
						}
					}
				}
			} else if info[i].pos != posSMVD {
				if info[i].cat == icMPst && i > start && info[i-1].cat == icSM {
					info[i-1].pos = info[i].pos
				}
				lastPos = info[i].pos
			}
		}
	}
	// post-base consonants own what is before them since the last
	// consonant or matra
	{
		last := base
		for i := base + 1; i < end; i++ {
			if isConsonant(&info[i]) {
				for j := last + 1; j < i; j++ {
					if info[j].pos < posSMVD {
						info[j].pos = info[i].pos
					}
				}
				last = i
			} else if flag(info[i].cat)&(1<<icM|1<<icMPst) != 0 {
				last = i
			}
		}
	}
	{
		// (syllable numbers the glyphs to account for the sort)
		syl := info[start].syl
		for i := start; i < end; i++ {
			info[i].syl = uint8(i - start)
		}
		seg := info[start:end]
		sort.SliceStable(seg, func(x, y int) bool { return seg[x].pos < seg[y].pos })
		// find the base again; flip a sequence of left matras
		firstLeft, lastLeft := end, end
		base = end
		for i := start; i < end; i++ {
			if info[i].pos == posBaseC {
				base = i
				break
			} else if info[i].pos == posPreM {
				if firstLeft == end {
					firstLeft = i
				}
				lastLeft = i
			}
		}
		if firstLeft < lastLeft {
			b.reverseRange(firstLeft, lastLeft+1)
			// nuktas and the like back in order
			i := firstLeft
			for j := i; j <= lastLeft; j++ {
				if flag(info[j].cat)&(1<<icM|1<<icMPst) != 0 {
					b.reverseRange(i, j+1)
					i = j + 1
				}
			}
		}
		// merge the clusters of glyphs after the base that moved; before
		// the base, final reordering does
		if ip.isOldSpec || end-start > 127 {
			b.mergeClusters(base, end)
		} else {
			for i := base; i < end; i++ {
				if info[i].syl != 255 {
					lo, hi := i, i
					j := start + int(info[i].syl)
					for j != i {
						lo, hi = min(lo, j), max(hi, j)
						next := start + int(info[j].syl)
						info[j].syl = 255
						j = next
					}
					b.mergeClusters(max(base, lo), hi+1)
				}
			}
		}
		for i := start; i < end; i++ {
			info[i].syl = syl
		}
	}

	// masks
	for i := start; i < end && info[i].pos == posRaToBecomeReph; i++ {
		info[i].mask |= ip.masks[inRphf]
	}
	mask := ip.masks[inHalf]
	if !ip.isOldSpec && cfg.blwfMode == blwfPreAndPost {
		mask |= ip.masks[inBlwf]
	}
	for i := start; i < base; i++ {
		info[i].mask |= mask
	}
	mask = ip.masks[inBlwf] | ip.masks[inAbvf] | ip.masks[inPstf]
	for i := base + 1; i < end; i++ {
		info[i].mask |= mask
	}
	if ip.isOldSpec && cfg.devanagari {
		// old-spec eyelash Ra: blwf applies to a Ra,H before the base
		// (not Ra,H,ZWJ)
		for i := start; i+1 < base; i++ {
			if info[i].cat == icRa && info[i+1].cat == icH && (i+2 == base || info[i+2].cat != icZWJ) {
				info[i].mask |= ip.masks[inBlwf]
				info[i+1].mask |= ip.masks[inBlwf]
			}
		}
	}
	const prefLen = 2
	if ip.masks[inPref] != 0 && base+prefLen < end {
		// a Halant,Ra for pre-base reordering
		for i := base + 1; i+prefLen-1 < end; i++ {
			if ip.pref.test(o, info[i].gid, info[i+1].gid) {
				info[i].mask |= ip.masks[inPref]
				info[i+1].mask |= ip.masks[inPref]
				break
			}
		}
	}
	// ZWJ and ZWNJ: a ZWNJ turns half forms off before it
	for i := start + 1; i < end; i++ {
		if isJoiner(&info[i]) {
			nonJoiner := info[i].cat == icZWNJ
			j := i
			for {
				j--
				if nonJoiner {
					info[j].mask &^= ip.masks[inHalf]
				}
				if j <= start || isConsonant(&info[j]) {
					break
				}
			}
		}
	}
}

func finalReorderingIndic(p *otPlan, f *Font, b *otBuffer) bool {
	if len(b.info) == 0 {
		return false
	}
	ip := p.data.(*indicPlan)
	for start := 0; start < len(b.info); {
		end := b.nextSyllable(start)
		ip.finalReorderingSyllable(b, start, end)
		start = end
	}
	return false
}

func (ip *indicPlan) finalReorderingSyllable(b *otBuffer, start, end int) {
	info := b.info
	cfg := ip.config
	// a halant glyph that ligated and multiplied lost its category
	if v := ip.virama; v != 0 {
		for i := start; i < end; i++ {
			if info[i].gid == v && info[i].ligated() && info[i].multiplied() {
				info[i].cat = icH
				info[i].props &^= gpLigated | gpMultiplied
			}
		}
	}

	// 4. Final reordering: find the base again.
	tryPref := ip.masks[inPref] != 0
	base := start
	for ; base < end; base++ {
		if info[base].pos >= posBaseC {
			if tryPref && base+1 < end {
				for i := base + 1; i < end; i++ {
					if info[i].mask&ip.masks[inPref] != 0 {
						if !(info[i].substituted() && info[i].ligatedAndDidntMultiply()) {
							// a pref candidate that formed nothing: the
							// base is around here
							base = i
							for base < end && isHalant(&info[base]) {
								base++
							}
							if base < end {
								info[base].pos = posBaseC
							}
							tryPref = false
						}
						break
					}
				}
				if base == end {
					break
				}
			}
			if cfg.malayalam {
				// skip over below (not post) forms that didn't form
				for i := base + 1; i < end; i++ {
					for i < end && isJoiner(&info[i]) {
						i++
					}
					if i == end || !isHalant(&info[i]) {
						break
					}
					i++
					for i < end && isJoiner(&info[i]) {
						i++
					}
					if i < end && isConsonant(&info[i]) && info[i].pos == posBelowC {
						base = i
						info[base].pos = posBaseC
					}
				}
			}
			if start < base && info[base].pos > posBaseC {
				base--
			}
			break
		}
	}
	if base == end && start < base && isOneOf(&info[base-1], 1<<icZWJ) {
		base--
	}
	if base < end {
		for start < base && isOneOf(&info[base], 1<<icN|1<<icH) {
			base--
		}
	}

	// Reorder matras: a pre-base matra moves after the last standalone
	// halant before the base (not one a ZWJ follows).
	if start+1 < end && start < base {
		newPos := base - 1
		if base == end {
			newPos = base - 2
		}
		if !cfg.malayalam && !cfg.tamil {
		search:
			for newPos > start && !isOneOf(&info[newPos], 1<<icM|1<<icMPst|1<<icH) {
				newPos--
			}
			if isHalant(&info[newPos]) && info[newPos].pos != posPreM {
				if newPos+1 < end && info[newPos+1].cat == icZWJ && newPos > start {
					newPos--
					goto search
				}
			} else {
				newPos = start
			}
		}
		if start < newPos && info[newPos].pos != posPreM {
			for i := newPos; i > start; i-- {
				if info[i-1].pos == posPreM {
					old := i - 1
					if old < base && base <= newPos {
						base--
					}
					t := info[old]
					copy(info[old:newPos], info[old+1:newPos+1])
					info[newPos] = t
					b.mergeClusters(newPos, min(end, base+1))
					newPos--
				}
			}
		} else {
			for i := start; i < base; i++ {
				if info[i].pos == posPreM {
					b.mergeClusters(i, min(end, base+1))
					break
				}
			}
		}
	}

	// Reorder the reph: a reph formed of Ra,H (that ligated), or an
	// encoded repha (that didn't).
	if start+1 < end && info[start].pos == posRaToBecomeReph &&
		(info[start].cat == icRepha) != info[start].ligatedAndDidntMultiply() {
		var newRephPos int
		rephPos := cfg.rephPos
		step5 := func() bool {
			newRephPos = start + 1
			for newRephPos < base && !isHalant(&info[newRephPos]) {
				newRephPos++
			}
			if newRephPos < base && isHalant(&info[newRephPos]) {
				if newRephPos+1 < base && isJoiner(&info[newRephPos+1]) {
					newRephPos++
				}
				return true
			}
			return false
		}
		found := false
		if rephPos == rephAfterPost {
			found = step5()
		} else {
			// 2. after the first explicit halant between the first
			// post-reph consonant and the main one
			found = step5()
			// 3. after the main consonant
			if !found && rephPos == rephAfterMain {
				newRephPos = base
				for newRephPos+1 < end && info[newRephPos+1].pos <= posAfterMain {
					newRephPos++
				}
				found = newRephPos < end
			}
			// 4. before a post-base consonant
			if !found && rephPos == rephAfterSub {
				newRephPos = base
				for newRephPos+1 < end &&
					(1<<info[newRephPos+1].pos)&(1<<posPostC|1<<posAfterPost|1<<posSMVD) == 0 {
					newRephPos++
				}
				found = newRephPos < end
			}
			// 5.
			if !found {
				found = step5()
			}
		}
		if !found {
			// 6. at the end of the syllable (before a halant after a
			// matra)
			newRephPos = end - 1
			for newRephPos > start && info[newRephPos].pos == posSMVD {
				newRephPos--
			}
			if isHalant(&info[newRephPos]) {
				for i := base + 1; i < newRephPos; i++ {
					if flag(info[i].cat)&(1<<icM|1<<icMPst) != 0 {
						newRephPos--
					}
				}
			}
		}
		b.mergeClusters(start, newRephPos+1)
		reph := info[start]
		copy(info[start:newRephPos], info[start+1:newRephPos+1])
		info[newRephPos] = reph
		if start < base && base <= newRephPos {
			base--
		}
	}

	// Reorder pre-base reordering consonants (that formed by pref).
	if tryPref && base+1 < end {
		for i := base + 1; i < end; i++ {
			if info[i].mask&ip.masks[inPref] != 0 {
				if info[i].ligatedAndDidntMultiply() {
					newPos := base
					if !cfg.malayalam && !cfg.tamil {
						for newPos > start && !isOneOf(&info[newPos-1], 1<<icM|1<<icMPst|1<<icH) {
							newPos--
						}
					}
					if newPos > start && isHalant(&info[newPos-1]) {
						if newPos < end && isJoiner(&info[newPos]) {
							newPos++
						}
					}
					old := i
					b.mergeClusters(newPos, old+1)
					t := info[old]
					copy(info[newPos+1:old+1], info[newPos:old])
					info[newPos] = t
					if newPos <= base && base < old {
						base++
					}
				}
				break
			}
		}
	}

	// init applies to a left matra at a word start
	if info[start].pos == posPreM {
		var prevGC int
		if start > 0 {
			prevGC = info[start-1].genCat()
		} else if b.pre != 0 {
			prevGC = genCatOf(b.pre)
		} else {
			prevGC = gcSpaceSeparator
		}
		if !(prevGC >= gcFormat && prevGC <= gcNonSpacingMark) {
			info[start].mask |= ip.masks[inInit]
		}
	}
}

// decomposeIndic is Unicode decomposition but for the characters the
// Indic shaper keeps whole.
func decomposeIndic(ab rune) (a, b rune, ok bool) {
	switch ab {
	case 0x0931, 0x09dc, 0x09dd, 0x0b94:
		return 0, 0, false
	}
	return decomposeUnicode(ab)
}

// composeIndic is Unicode composition, but split matras stay split,
// and Bengali Ya+Nukta composes (a composition exclusion).
func composeIndic(a, b rune) (rune, bool) {
	gc := genCatOf(a)
	if gc == gcSpacingMark || gc == gcEnclosingMark || gc == gcNonSpacingMark {
		return 0, false
	}
	if a == 0x09af && b == 0x09bc {
		return 0x09df, true
	}
	return composeUnicode(a, b)
}
