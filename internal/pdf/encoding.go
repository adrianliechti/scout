package pdf

// Single-byte font encodings (PDF 32000-1, Annex D). ToUnicode and
// Differences take precedence. A missing encoding in a damaged file is
// common, so retain readable WinAnsi characters in unassigned positions.
// Symbol and ZapfDingbats use their own built-in character sets.
func simpleRune(enc name, c byte) rune {
	switch enc {
	case "StandardEncoding":
		if r := standard[c]; r != 0 {
			return r
		}
	case "MacRomanEncoding":
		if c >= 0x80 {
			return macRoman[c-0x80]
		}
	case "Symbol":
		if c >= 0x20 && c < 0x80 {
			return symbol[c-0x20]
		}
		if c >= 0xa0 {
			return symbolExtra[c-0xa0]
		}
	case "ZapfDingbats":
		switch {
		case c >= 0x20 && c < 0x80:
			return dingbats[c-0x20]
		case c >= 0x80 && c < 0x8e:
			return 0x2768 + rune(c-0x80)
		case c >= 0xa0:
			return dingbatsExtra[c-0xa0]
		}
	}
	if c >= 0x80 && c < 0xa0 {
		return winAnsi[c-0x80]
	}
	return rune(c)
}

// The non-Latin-1 positions of StandardEncoding and WinAnsiEncoding.
var standard = [256]rune{
	39: '’', 96: '‘',
	164: '⁄', 166: 'ƒ', 168: '¤', '\'', '“', 172: '‹', '›', 'ﬁ', 'ﬂ',
	177: '–', '†', '‡', '·', 183: '•', '‚', '„', '”', 188: '…', '‰',
	193: '`', '´', 'ˆ', '˜', '¯', '˘', '˙', '¨', 202: '˚', '¸', 205: '˝', '˛', 'ˇ',
	208: '—', 225: 'Æ', 227: 'ª', 232: 'Ł', 'Ø', 'Œ', 'º',
	241: 'æ', 245: 'ı', 248: 'ł', 'ø', 'œ', 'ß',
}

var winAnsi = []rune("€•‚ƒ„…†‡ˆ‰Š‹Œ•Ž••‘’“”•–—˜™š›œ•žŸ")

var macRoman = []rune(
	"ÄÅÇÉÑÖÜáàâäãåçéèêëíìîïñóòôöõúùûü" +
		"†°¢£§•¶ß®©™´¨≠ÆØ∞±≤≥¥µ∂∑∏π∫ªºΩæø" +
		"¿¡¬√ƒ≈∆«»…\u00a0ÀÃÕŒœ–—“”‘’÷◊ÿŸ⁄€‹›ﬁﬂ" +
		"‡·‚„‰ÂÊÁËÈÍÎÏÌÓÔ\uf8ffÒÚÛÙıˆ˜¯˘˙˚¸˝˛ˇ")

// Use Greek letters for ambiguous mathematical symbols (Delta, Omega,
// mu), and Unicode bracket pieces for the extensible delimiters.
var symbol = []rune(
	" !∀#∃%&∋()∗+,−./0123456789:;<=>?" +
		"≅ΑΒΧΔΕΦΓΗΙϑΚΛΜΝΟΠΘΡΣΤΥςΩΞΨΖ[∴]⊥_" +
		"‾αβχδεφγηιϕκλμνοπθρστυϖωξψζ{|}∼�")

var symbolExtra = []rune(
	"€ϒ′≤∕∞ƒ♣♦♥♠↔←↑→↓°±″≥×∝∂•÷≠≡≈…⏐⎯↵" +
		"ℵℑℜ℘⊗⊕∅∩∪⊃⊇⊄⊂⊆∈∉∠∇®©™∏√⋅¬∧∨⇔⇐⇑⇒⇓" +
		"◊⟨®©™∑⎛⎜⎝⎡⎢⎣⎧⎨⎩⎪�⟩∫⌠⎮⌡⎞⎟⎠⎤⎥⎦⎫⎬⎭�")

var dingbats = []rune(
	" ✁✂✃✄☎✆✇✈✉☛☞✌✍✎✏✐✑✒✓✔✕✖✗✘✙✚✛✜✝✞✟" +
		"✠✡✢✣✤✥✦✧★✩✪✫✬✭✮✯✰✱✲✳✴✵✶✷✸✹✺✻✼✽✾✿" +
		"❀❁❂❃❄❅❆❇❈❉❊❋●❍■❏❐❑❒▲▼◆❖◗❘❙❚❛❜❝❞�")

var dingbatsExtra = []rune(
	"�❡❢❣❤❥❦❧♣♦♥♠①②③④⑤⑥⑦⑧⑨⑩❶❷❸❹❺❻❼❽❾❿" +
		"➀➁➂➃➄➅➆➇➈➉➊➋➌➍➎➏➐➑➒➓➔→↔↕➘➙➚➛➜➝➞➟" +
		"➠➡➢➣➤➥➦➧➨➩➪➫➬➭➮➯�➱➲➳➴➵➶➷➸➹➺➻➼➽➾�")
