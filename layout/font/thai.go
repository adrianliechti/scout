package font

// The Thai and Lao shaper (hb-ot-shaper-thai.cc): the default features,
// marks without advances, and SARA AM decomposed into NIKHAHIT and SARA
// AA with the NIKHAHIT moved before the above-base marks that precede it,
// as Uniscribe does (https://linux.thai.net/~thep/th-otf/shaping.html).
// The fallback shaping of fonts without Thai GSUB through their private
// use glyphs is not done.

var thaiShaper = &otShaper{
	name:           "thai",
	preprocessText: preprocessThai,
	normalization:  normComposedDiacritics,
	zeroWidthMarks: zeroMarksByGDEFLate,
}

var (
	scriptThai = &otScript{name: "Thai", tags: tags("thai"), shaper: func(uint32) *otShaper { return thaiShaper }}
	scriptLao  = &otScript{name: "Lao", tags: tags("lao "), shaper: func(uint32) *otShaper { return thaiShaper }}
)

// (Lao's characters are Thai's plus 0x80)
func isSaraAm(c rune) bool { return c&^0x80 == 0x0e33 }

func isThaiAboveBaseMark(c rune) bool {
	c &^= 0x80
	return c >= 0x0e34 && c <= 0x0e37 || c >= 0x0e47 && c <= 0x0e4e || c == 0x0e31 || c == 0x0e3b
}

func preprocessThai(p *otPlan, b *otBuffer, f *Font) {
	b.clearOutput()
	count := len(b.info)
	for b.idx = 0; b.idx < count; {
		u := b.cur().cp
		if !isSaraAm(u) {
			b.nextGlyph()
			continue
		}
		// NIKHAHIT, then SARA AA in place of SARA AM
		nikhahit := b.outputGlyph(0)
		nikhahit.cp = u - 0x0e33 + 0x0e4d
		b.setUnicodeProps(nikhahit)
		b.setContinuation(nikhahit)
		b.replaceGlyph(0)
		b.prev().cp = u - 1
		b.setUnicodeProps(b.prev())
		end := len(b.out)
		b.out[end-2].setGenCat(gcNonSpacingMark)
		start := end - 2
		for start > 0 && isThaiAboveBaseMark(b.out[start-1].cp) {
			start--
		}
		if start+2 < end {
			// the NIKHAHIT before the above-base marks
			b.mergeOutClusters(start, end)
			t := b.out[end-2]
			copy(b.out[start+1:end-1], b.out[start:end-2])
			b.out[start] = t
		}
		// (NIKHAHIT is a mark: in the cluster before)
		if start > 0 {
			b.mergeOutClusters(start-1, end)
		}
	}
	b.sync()
}
