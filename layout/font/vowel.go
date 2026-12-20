package font

// Vowel constraints: a dotted circle between an independent vowel and a
// vowel sign that would make it look like another vowel, as HarfBuzz
// inserts one (_hb_preprocess_text_vowel_constraints, generated from
// Microsoft's IndicShapingInvalidCluster.txt); default ignorables
// between them don't count.

type vowelConstraint struct {
	firsts, seconds []rune
	third           rune // a third character the dotted circle goes before
}

func preprocessVowelConstraints(p *otPlan, b *otBuffer, f *Font) {
	rules := vowelConstraints[p.script.name]
	if len(rules) == 0 {
		return
	}
	at := func(i int) rune {
		pos := b.idx
		for j := 0; j < i && pos < len(b.info); j++ {
			pos++
			for pos < len(b.info) && b.info[pos].isDefaultIgnorable() {
				pos++
			}
		}
		if pos < len(b.info) {
			return b.info[pos].cp
		}
		return 0
	}
	next := func() {
		for {
			b.nextGlyph()
			if !b.successful || b.idx >= len(b.info) || !b.cur().isDefaultIgnorable() {
				return
			}
		}
	}
	b.clearOutput()
	count := len(b.info)
	for b.idx = 0; b.idx+1 < count && b.successful; {
		matched := false
		c0 := at(0)
	rules:
		for _, r := range rules {
			for _, f := range r.firsts {
				if f != c0 {
					continue
				}
				c1 := at(1)
				if r.third != 0 {
					if c1 == r.seconds[0] && b.idx+2 < count && at(2) == r.third {
						next()
						matched = true
					}
				} else {
					for _, s := range r.seconds {
						matched = matched || s == c1
					}
				}
				break rules
			}
		}
		next()
		if matched {
			g := b.outputGlyph(0)
			g.cp = 0x25cc
			b.setUnicodeProps(g)
			g.uprops &^= upContinuation
			next()
		}
	}
	b.sync()
}

var vowelConstraints = map[string][]vowelConstraint{
	"Devanagari": {
		{[]rune{0x0905}, []rune{0x093A, 0x093B, 0x093E, 0x0945, 0x0946, 0x0949, 0x094A, 0x094B, 0x094C, 0x094F, 0x0956, 0x0957}, 0},
		{[]rune{0x0906}, []rune{0x093A, 0x0945, 0x0946, 0x0947, 0x0948}, 0},
		{[]rune{0x0909}, []rune{0x0941}, 0},
		{[]rune{0x090F}, []rune{0x0945, 0x0946, 0x0947}, 0},
		{[]rune{0x0930}, []rune{0x094D}, 0x0907},
	},
	"Bengali": {
		{[]rune{0x0985}, []rune{0x09BE}, 0},
		{[]rune{0x098B}, []rune{0x09C3}, 0},
		{[]rune{0x098C}, []rune{0x09E2}, 0},
	},
	"Gurmukhi": {
		{[]rune{0x0A05}, []rune{0x0A3E, 0x0A48, 0x0A4C}, 0},
		{[]rune{0x0A72}, []rune{0x0A3F, 0x0A40, 0x0A47}, 0},
		{[]rune{0x0A73}, []rune{0x0A41, 0x0A42, 0x0A4B}, 0},
	},
	"Gujarati": {
		{[]rune{0x0A85}, []rune{0x0ABE, 0x0AC5, 0x0AC7, 0x0AC8, 0x0AC9, 0x0ACB, 0x0ACC}, 0},
		{[]rune{0x0AC5}, []rune{0x0ABE}, 0},
	},
	"Oriya": {
		{[]rune{0x0B05}, []rune{0x0B3E}, 0},
		{[]rune{0x0B0F, 0x0B13}, []rune{0x0B57}, 0},
	},
	"Tamil": {
		{[]rune{0x0B85}, []rune{0x0BC2}, 0},
	},
	"Telugu": {
		{[]rune{0x0C12}, []rune{0x0C4C, 0x0C55}, 0},
		{[]rune{0x0C3F, 0x0C46, 0x0C4A}, []rune{0x0C55}, 0},
	},
	"Kannada": {
		{[]rune{0x0C89, 0x0C8B}, []rune{0x0CBE}, 0},
		{[]rune{0x0C92}, []rune{0x0CCC}, 0},
	},
	"Malayalam": {
		{[]rune{0x0D07, 0x0D09}, []rune{0x0D57}, 0},
		{[]rune{0x0D0E}, []rune{0x0D46}, 0},
		{[]rune{0x0D12}, []rune{0x0D3E, 0x0D57}, 0},
	},
	"Sinhala": {
		{[]rune{0x0D85}, []rune{0x0DCF, 0x0DD0, 0x0DD1}, 0},
		{[]rune{0x0D8B, 0x0D8F, 0x0D94}, []rune{0x0DDF}, 0},
		{[]rune{0x0D8D}, []rune{0x0DD8}, 0},
		{[]rune{0x0D91}, []rune{0x0DCA, 0x0DD9, 0x0DDA, 0x0DDC, 0x0DDD, 0x0DDE}, 0},
	},
	"Brahmi": {
		{[]rune{0x11005}, []rune{0x11038}, 0},
		{[]rune{0x1100B}, []rune{0x1103E}, 0},
		{[]rune{0x1100F}, []rune{0x11042}, 0},
	},
	"Khojki": {
		{[]rune{0x11200}, []rune{0x1122C, 0x11231, 0x11233}, 0},
		{[]rune{0x11206}, []rune{0x1122C}, 0},
		{[]rune{0x1122C}, []rune{0x11230, 0x11231}, 0},
		{[]rune{0x11240}, []rune{0x1122E}, 0},
	},
	"Khudawadi": {
		{[]rune{0x112B0}, []rune{0x112E0, 0x112E5, 0x112E6, 0x112E7, 0x112E8}, 0},
	},
	"Tirhuta": {
		{[]rune{0x11481}, []rune{0x114B0}, 0},
		{[]rune{0x1148B, 0x1148D}, []rune{0x114BA}, 0},
		{[]rune{0x114AA}, []rune{0x114B5, 0x114B6}, 0},
	},
	"Modi": {
		{[]rune{0x11600, 0x11601}, []rune{0x11639, 0x1163A}, 0},
	},
	"Takri": {
		{[]rune{0x11680}, []rune{0x116AD, 0x116B4, 0x116B5}, 0},
		{[]rune{0x11686}, []rune{0x116B2}, 0},
	},
}
