package font

// The Khmer and Myanmar shapers, as HarfBuzz implements them
// (hb-ot-shaper-khmer.cc, hb-ot-shaper-myanmar.cc): syllables by their
// grammars over the categories of indic_table.go, a dotted circle in
// broken clusters, then reordering. Khmer moves a COENG RO (a subscript
// Ra) and a pre-base vowel to the start of the syllable and applies its
// basic features all at once; Myanmar sorts a syllable's characters by
// position (kinzi, medial Ra and pre-base vowels before the base) and
// applies its basic features one at a time.

// Khmer categories.
const (
	kcC            = 1
	kcV            = 2
	kcH            = 4 // COENG
	kcZWNJ         = 5
	kcZWJ          = 6
	kcPlaceholder  = 10
	kcDottedCircle = 11
	kcRa           = 15
	kcVAbv         = 20
	kcVBlw         = 21
	kcVPre         = 22
	kcVPst         = 23
	kcRobatic      = 25
	kcXgroup       = 26
	kcYgroup       = 27
)

// Khmer and Myanmar syllable types.
const (
	sylKMConsonant = iota
	sylKMBroken
	sylKMNon
)

// khmerMachine is HarfBuzz's Khmer syllable grammar
// (hb-ot-shaper-khmer-machine.rl).
var khmerMachine = func() *machine {
	c := cats(kcC, kcRa, kcV)
	joiner := cats(kcZWJ, kcZWNJ)
	cn := seq(c, opt(seq(opt(joiner), cats(kcRobatic))))
	xgroup := star(seq(star(joiner), cats(kcXgroup)))
	ygroup := star(cats(kcYgroup))
	matraGroup := seq(opt(cats(kcVPre)), xgroup, opt(cats(kcVBlw)), xgroup, opt(seq(opt(joiner), cats(kcVAbv))),
		xgroup, opt(cats(kcVPst)))
	syllableTail := seq(xgroup, matraGroup, xgroup, opt(seq(cats(kcH), c)), ygroup)
	broken := seq(opt(cats(kcRobatic)), star(seq(cats(kcH), cn)), alt(cats(kcH), syllableTail))
	return newMachine(
		seq(alt(cn, cats(kcPlaceholder), cats(kcDottedCircle)), broken), // consonant syllable
		broken,
		anyCat(),
	)
}()

var khmerMachineTypes = []uint8{sylKMConsonant, sylKMBroken, sylKMNon}

const (
	khPref = iota
	khBlwf
	khAbvf
	khPstf
	khCfar
	khPres // the first feature applied after the syllables
	khAbvs
	khBlws
	khPsts
	khNumFeatures
)

var khmerFeatures = [khNumFeatures]struct {
	tag   string
	flags int
}{
	{"pref", fManualJoiners | fPerSyllable},
	{"blwf", fManualJoiners | fPerSyllable},
	{"abvf", fManualJoiners | fPerSyllable},
	{"pstf", fManualJoiners | fPerSyllable},
	{"cfar", fManualJoiners | fPerSyllable},
	{"pres", fGlobalManualJoiners},
	{"abvs", fGlobalManualJoiners},
	{"blws", fGlobalManualJoiners},
	{"psts", fGlobalManualJoiners},
}

var khmerShaper = &otShaper{
	name: "khmer",
	collectFeatures: func(m *mapBuilder, p *otPlan) {
		m.addGSUBPause(func(p *otPlan, f *Font, b *otBuffer) bool {
			b.findSyllables(khmerMachine, khmerMachineTypes, sylKMBroken)
			return false
		})
		m.addGSUBPause(reorderKhmer)
		// (Uniscribe applies the basic features without pauses)
		m.enableFeature(tag("locl"), fPerSyllable)
		m.enableFeature(tag("ccmp"), fPerSyllable)
		i := 0
		for ; i < khPres; i++ {
			m.addFeature(tag(khmerFeatures[i].tag), khmerFeatures[i].flags, 1)
		}
		m.addGSUBPause(nil)
		for ; i < khNumFeatures; i++ {
			m.addFeature(tag(khmerFeatures[i].tag), khmerFeatures[i].flags, 1)
		}
	},
	overrideFeatures: func(m *mapBuilder, p *otPlan) {
		// (the Khmer specification requires clig)
		m.enableFeature(tag("clig"), 0)
		m.disableFeature(tag("liga"))
	},
	dataCreate: func(p *otPlan) any {
		var masks [khNumFeatures]uint32
		for i, f := range khmerFeatures {
			if f.flags&fGlobal == 0 {
				masks[i] = p.oneMask(tag(f.tag))
			}
		}
		return &masks
	},
	decompose:      decomposeKhmer,
	compose:        composeKhmer,
	setupMasks:     setupIndicCategories,
	normalization:  normComposedDiacriticsNoShortCircuit,
	zeroWidthMarks: zeroMarksNone,
}

var scriptKhmer = &otScript{name: "Khmer", tags: tags("khmr"), shaper: func(uint32) *otShaper { return khmerShaper }}

// setupIndicCategories sets the shaping categories of the characters
// (the Khmer and Myanmar shapers keep no positions).
func setupIndicCategories(p *otPlan, b *otBuffer, f *Font) {
	for i := range b.info {
		b.info[i].cat, _ = indicCategories(b.info[i].cp)
	}
}

func reorderKhmer(p *otPlan, f *Font, b *otBuffer) bool {
	masks := p.data.(*[khNumFeatures]uint32)
	ret := b.insertDottedCircles(f, sylKMBroken, kcDottedCircle, -1, -1, -1, -1)
	for start := 0; start < len(b.info); {
		end := b.nextSyllable(start)
		if t := b.info[start].syl & 0x0f; t == sylKMConsonant || t == sylKMBroken {
			reorderKhmerSyllable(masks, b, start, end)
		}
		start = end
	}
	return ret
}

func reorderKhmerSyllable(masks *[khNumFeatures]uint32, b *otBuffer, start, end int) {
	info := b.info
	post := masks[khBlwf] | masks[khAbvf] | masks[khPstf]
	for i := start + 1; i < end; i++ {
		info[i].mask |= post
	}
	coengs := 0
	for i := start + 1; i < end; i++ {
		switch {
		case info[i].cat == kcH && coengs < 2 && i+1 < end:
			coengs++
			if info[i+1].cat == kcRa {
				// COENG RO: to the start, for pref
				info[i].mask |= masks[khPref]
				info[i+1].mask |= masks[khPref]
				b.mergeClusters(start, i+2)
				t0, t1 := info[i], info[i+1]
				copy(info[start+2:i+2], info[start:i])
				info[start], info[start+1] = t0, t1
				// what follows takes cfar (MS Khmer fonts tell
				// COENG RO before and after another subscript apart)
				if masks[khCfar] != 0 {
					for j := i + 2; j < end; j++ {
						info[j].mask |= masks[khCfar]
					}
				}
				coengs = 2
			}
		case info[i].cat == kcVPre:
			// a left vowel piece to the start
			b.mergeClusters(start, i+1)
			t := info[i]
			copy(info[start+1:i+1], info[start:i])
			info[start] = t
		}
	}
}

// decomposeKhmer decomposes the split vowels Unicode doesn't: their
// left part (U+17C1) and the vowel.
func decomposeKhmer(ab rune) (a, b rune, ok bool) {
	switch ab {
	case 0x17be, 0x17bf, 0x17c0, 0x17c4, 0x17c5:
		return 0x17c1, ab, true
	}
	return decomposeUnicode(ab)
}

// composeKhmer is Unicode composition but for split vowels.
func composeKhmer(a, b rune) (rune, bool) {
	gc := genCatOf(a)
	if gc == gcSpacingMark || gc == gcEnclosingMark || gc == gcNonSpacingMark {
		return 0, false
	}
	return composeUnicode(a, b)
}

// Myanmar categories.
const (
	mcC            = 1
	mcIV           = 2
	mcDB           = 3 // dot below
	mcH            = 4
	mcZWNJ         = 5
	mcZWJ          = 6
	mcSM           = 8 // visarga and Shan tones
	mcA            = 9
	mcGB           = 10
	mcDottedCircle = 11
	mcRa           = 15
	mcCS           = 18
	mcVAbv         = 20
	mcVBlw         = 21
	mcVPre         = 22
	mcVPst         = 23
	mcAs           = 32 // asat
	mcMH           = 35 // medial ha
	mcMR           = 36 // medial ra
	mcMW           = 37 // medial wa, Shan wa
	mcMY           = 38 // medial ya, Mon na, Mon ma
	mcPT           = 39 // Pwo and other tones
	mcVS           = 40 // variation selectors
	mcML           = 41 // medial Mon la
	mcSMPst        = 57
)

// myanmarMachine is HarfBuzz's Myanmar syllable grammar
// (hb-ot-shaper-myanmar-machine.rl).
var myanmarMachine = func() *machine {
	j := cats(mcZWJ, mcZWNJ)
	k := seq(cats(mcRa), cats(mcAs), cats(mcH)) // kinzi
	sm := cats(mcSM, mcSMPst)
	c := cats(mcC, mcRa)
	as := cats(mcAs)
	medialGroup := seq(opt(cats(mcMY)), opt(as), opt(cats(mcMR)),
		opt(seq(alt(seq(cats(mcMW), opt(cats(mcMH)), opt(cats(mcML))), seq(cats(mcMH), opt(cats(mcML))), cats(mcML)),
			opt(as))))
	dbAs := opt(seq(cats(mcDB), opt(as)))
	mainVowelGroup := seq(star(seq(cats(mcVPre), opt(cats(mcVS)))), star(cats(mcVAbv)), star(cats(mcVBlw)),
		star(cats(mcA)), dbAs)
	postVowelGroup := seq(cats(mcVPst), opt(cats(mcMH)), opt(cats(mcML)), star(as), star(cats(mcVAbv)),
		star(cats(mcA)), dbAs)
	toneGroup := alt(sm, seq(cats(mcPT), star(cats(mcA)), opt(cats(mcDB)), opt(as)))
	complexTail := seq(star(as), medialGroup, mainVowelGroup, star(postVowelGroup), star(toneGroup), opt(j))
	syllableTail := seq(star(seq(cats(mcH), alt(c, cats(mcIV)), opt(cats(mcVS)))), alt(cats(mcH), complexTail))
	return newMachine(
		seq(opt(alt(k, cats(mcCS))), alt(c, cats(mcIV), cats(mcGB), cats(mcDottedCircle)), opt(cats(mcVS)),
			syllableTail), // consonant syllable
		alt(j, cats(mcSMPst)),                      // a non-Myanmar cluster
		seq(opt(k), opt(cats(mcVS)), syllableTail), // broken cluster
		anyCat(),
	)
}()

var myanmarMachineTypes = []uint8{sylKMConsonant, sylKMNon, sylKMBroken, sylKMNon}

var myanmarShaper = &otShaper{
	name: "myanmar",
	collectFeatures: func(m *mapBuilder, p *otPlan) {
		m.addGSUBPause(func(p *otPlan, f *Font, b *otBuffer) bool {
			b.findSyllables(myanmarMachine, myanmarMachineTypes, sylKMBroken)
			return false
		})
		m.enableFeature(tag("locl"), fPerSyllable)
		m.enableFeature(tag("ccmp"), fPerSyllable)
		m.addGSUBPause(reorderMyanmar)
		for _, t := range []string{"rphf", "pref", "blwf", "pstf"} {
			m.enableFeature(tag(t), fManualZWJ|fPerSyllable)
			m.addGSUBPause(nil)
		}
		m.addGSUBPause(nil)
		for _, t := range []string{"pres", "abvs", "blws", "psts"} {
			m.enableFeature(tag(t), fManualZWJ)
		}
	},
	setupMasks:     setupIndicCategories,
	normalization:  normComposedDiacriticsNoShortCircuit,
	zeroWidthMarks: zeroMarksByGDEFEarly,
}

// scriptMyanmar: fonts made for the old 'mymr' tag, from before the
// Myanmar specification, get the default shaper.
var scriptMyanmar = &otScript{name: "Myanmar", tags: tags("mym2", "mymr"), shaper: func(chosen uint32) *otShaper {
	if chosen == tagDFLT || chosen == taglatn || chosen == tag("mymr") {
		return defaultShaper
	}
	return myanmarShaper
}}

const myanmarConsonants = 1<<mcC | 1<<mcCS | 1<<mcRa | 1<<mcIV | 1<<mcGB | 1<<mcDottedCircle

func reorderMyanmar(p *otPlan, f *Font, b *otBuffer) bool {
	ret := b.insertDottedCircles(f, sylKMBroken, mcDottedCircle, -1, -1, -1, -1)
	for start := 0; start < len(b.info); {
		end := b.nextSyllable(start)
		if t := b.info[start].syl & 0x0f; t == sylKMConsonant || t == sylKMBroken {
			reorderMyanmarSyllable(b, start, end)
		}
		start = end
	}
	return ret
}

func reorderMyanmarSyllable(b *otBuffer, start, end int) {
	info := b.info
	base := end
	hasReph := false
	limit := start
	if start+3 <= end && info[start].cat == mcRa && info[start+1].cat == mcAs && info[start+2].cat == mcH {
		// kinzi
		limit += 3
		base = start
		hasReph = true
	}
	if !hasReph {
		base = limit
	}
	for i := limit; i < end; i++ {
		if isOneOf(&info[i], myanmarConsonants) {
			base = i
			break
		}
	}
	i := start
	if hasReph {
		for ; i < start+3; i++ {
			info[i].pos = posAfterMain
		}
	}
	for ; i < base; i++ {
		info[i].pos = posPreC
	}
	if i < end {
		info[i].pos = posBaseC
		i++
	}
	pos := uint8(posAfterMain)
	for ; i < end; i++ {
		switch cat := info[i].cat; {
		case cat == mcMR: // pre-base reordering
			info[i].pos = posPreC
		case cat == mcVPre: // left matra
			info[i].pos = posPreM
		case cat == mcVS:
			info[i].pos = info[i-1].pos
		case pos == posAfterMain && cat == mcVBlw:
			pos = posBelowC
			info[i].pos = pos
		case pos == posBelowC && cat == mcA:
			info[i].pos = posBeforeSub
		case pos == posBelowC && cat == mcVBlw:
			info[i].pos = pos
		case pos == posBelowC:
			pos = posAfterSub
			info[i].pos = pos
		default:
			info[i].pos = pos
		}
	}
	b.sort(start, end, func(x, y *otGlyph) int { return int(x.pos) - int(y.pos) })
	// flip a sequence of left matras
	first, last := end, end
	for i := start; i < end; i++ {
		if info[i].pos == posPreM {
			if first == end {
				first = i
			}
			last = i
		}
	}
	if first < last {
		b.reverseRange(first, last+1)
		k := first
		for j := k; j <= last; j++ {
			if info[j].cat == mcVPre {
				b.reverseRange(k, j+1)
				k = j + 1
			}
		}
	}
}
