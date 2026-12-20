package font

import (
	"unicode/utf8"

	"github.com/adrianliechti/scout/internal/grapheme"
)

// Emoji presentation (UTS #51 §4): an emoji character or sequence shows
// as a colorful emoji, set in the system's color emoji font, or as
// monochrome text. Chrome decides per sequence as Blink's emoji segmenter
// does: a character with Emoji_Presentation, an Emoji_Modifier_Base (✌)
// and the sequences (a modifier sequence 👍🏽, a ZWJ sequence 👨‍👩‍👧, a
// flag of two regional indicators 🇨🇭, a tag sequence 🏴󠁧󠁢󠁥󠁮󠁧󠁿, a keycap 1️⃣)
// are emoji; a character followed by VS16 (U+FE0F) is emoji, by VS15
// (U+FE0E) text. A lone regional indicator or skin tone modifier is text.
// font-variant-emoji (CSS Fonts 4 §6.10) overrides the defaults.
//
// An emoji sequence is set as one cluster (a grapheme cluster, UAX #29):
// in the first face of the font-family list that has it, else in the
// system's emoji font (sysfonts.go), joined by the font's GSUB ligatures
// (Noto Color Emoji's 'ccmp'), and never broken.

// emojiRange is a range of characters with the same emoji properties
// (emoji_tables.go, from emoji-data.txt).
type emojiRange struct {
	lo, hi rune
	p      uint8
}

// Emoji properties (UTS #51 §1.4.1).
const (
	epEmoji        = 1 << iota // Emoji
	epPresentation             // Emoji_Presentation
	epModifier                 // Emoji_Modifier (skin tones)
	epModifierBase             // Emoji_Modifier_Base
	epPictographic             // Extended_Pictographic
	epIdeographic              // a pictograph of line break class ID or EB (UAX #14)
)

const (
	zwj        = 0x200d
	vs15       = 0xfe0e
	vs16       = 0xfe0f
	keycapMark = 0x20e3
	cancelTag  = 0xe007f
)

// emojiProps returns the emoji properties of c.
func emojiProps(c rune) uint8 {
	if c < 0x23 || c >= 0x3300 && c < 0x1f000 || c > 0x1fffd {
		return 0
	}
	lo, hi := 0, len(emojiRanges)
	for lo < hi {
		m := int(uint(lo+hi) >> 1)
		if emojiRanges[m].hi < c {
			lo = m + 1
		} else {
			hi = m
		}
	}
	if lo < len(emojiRanges) && emojiRanges[lo].lo <= c {
		return emojiRanges[lo].p
	}
	return 0
}

// IsEmoji reports whether c is an emoji character (the Emoji property).
func IsEmoji(c rune) bool { return emojiProps(c)&epEmoji != 0 }

// IsPictograph reports whether c is a pictograph lines break around as
// around ideographs: an Extended_Pictographic character of line break
// class ID or EB (UAX #14), most emoji.
func IsPictograph(c rune) bool { return emojiProps(c)&epIdeographic != 0 }

// JoinsPrevious reports whether c continues an emoji sequence (or a
// grapheme cluster): a joiner, variation selector, skin tone modifier,
// tag or the keycap mark. No line breaks before it (UAX #14 LB9, LB30b).
func JoinsPrevious(c rune) bool {
	return c == zwj || c >= 0xfe00 && c <= 0xfe0f || c >= 0x1f3fb && c <= 0x1f3ff ||
		c >= 0xe0020 && c <= 0xe007f || c == keycapMark || c >= 0xe0100 && c <= 0xe01ef
}

func isRegional(c rune) bool { return c >= 0x1f1e6 && c <= 0x1f1ff }

func isKeycapBase(c rune) bool { return c >= '0' && c <= '9' || c == '#' || c == '*' }

// EmojiVariant is the font-variant-emoji property.
type EmojiVariant uint8

const (
	EmojiNormal  EmojiVariant = iota // the default presentation, as Chrome segments emoji
	EmojiText                        // text presentation unless VS16 asks for emoji
	EmojiEmoji                       // emoji presentation unless VS15 asks for text
	EmojiUnicode                     // the Emoji_Presentation property
)

// mayStartEmoji reports quickly whether text starting with c (s, which
// starts with c) may start an emoji presentation sequence: an emoji
// character, or a keycap base followed by VS16 or the keycap mark.
func mayStartEmoji(c rune, s string) bool {
	switch {
	case c < 0x80:
		// '#', '*', digits: only as keycaps (VS16 is EF B8 8F, U+20E3
		// E2 83 A3)
		return isKeycapBase(c) && len(s) > 1 && (s[1] == 0xef || s[1] == 0xe2)
	case c < 0x203c:
		return c == 0xa9 || c == 0xae
	}
	return emojiProps(c)&epEmoji != 0
}

// emojiSequence returns the length of the cluster that starts s (a
// grapheme cluster) and whether it has emoji presentation in variant v.
// s starts with c, cn bytes long.
func emojiSequence(s string, c rune, cn int, v EmojiVariant) (n int, emoji bool) {
	n = grapheme.Next(s)
	if n < cn {
		n = cn
	}
	next := rune(-1)
	if cn < n {
		next, _ = utf8.DecodeRuneInString(s[cn:])
	}
	switch next {
	case vs15:
		return n, false
	case vs16:
		return n, true // whatever the variant
	}
	if v == EmojiText {
		return n, false
	}
	p := emojiProps(c)
	switch {
	case isRegional(c):
		// a flag is a pair; a lone regional indicator is text
		return n, isRegional(next) || v == EmojiEmoji
	case p&epModifier != 0:
		return n, v == EmojiEmoji // a lone skin tone: text
	case isKeycapBase(c):
		return n, false // a keycap without VS16: text, in Chrome
	case next >= 0 && emojiProps(next)&epModifier != 0 && p&epModifierBase != 0:
		return n, true
	case p&epPresentation != 0:
		return n, true
	case p&epModifierBase != 0 && v != EmojiUnicode:
		return n, true // Blink's segmenter takes modifier bases as emoji
	case v == EmojiEmoji && p&epEmoji != 0:
		return n, true
	}
	// a ZWJ sequence of emoji ("🏳‍🌈" without VS16) is emoji
	for i := cn; i < n; {
		r, rn := utf8.DecodeRuneInString(s[i:])
		i += rn
		if r == zwj && i < n {
			if r2, _ := utf8.DecodeRuneInString(s[i:]); emojiProps(r2)&epEmoji != 0 {
				return n, true
			}
		}
	}
	return n, false
}

// EmojiSequence returns the length of the emoji presentation sequence
// that starts s in variant v, 0 when s starts no such sequence (text, or
// an emoji character with text presentation). Canvas text, which picks
// faces itself, sets such a sequence as one cluster (SetsEmoji,
// Run.Glyphs).
func EmojiSequence(s string, v EmojiVariant) int {
	if s == "" {
		return 0
	}
	c, cn := rune(s[0]), 1
	if c >= utf8.RuneSelf {
		c, cn = utf8.DecodeRuneInString(s)
	}
	if !mayStartEmoji(c, s) {
		return 0
	}
	n, emoji := emojiSequence(s, c, cn, v)
	if !emoji {
		return 0
	}
	return n
}

// isIgnorable reports whether c is a default ignorable that HarfBuzz
// hides when a sequence leaves it unjoined: joiners, variation selectors
// and tags.
func isIgnorable(c rune) bool {
	return c == zwj || c == 0x200c || c >= 0xfe00 && c <= 0xfe0f || c >= 0xe0000 && c <= 0xe0fff ||
		c >= 0x180b && c <= 0x180f
}

// SetsEmoji reports whether face f sets the emoji sequence s (an
// EmojiSequence) itself: it has glyphs for its characters (joiners and
// variation selectors aside), and, for a sequence asking for emoji
// presentation with VS16, it is a color font or maps the variation
// sequence (cmap format 14). Chrome takes the first face of a
// font-family list that does, else the system's emoji font.
func (f *Font) SetsEmoji(s string) bool {
	if f.comp != nil {
		f = f.primary()
	}
	f.load()
	c, cn := utf8.DecodeRuneInString(s)
	if f.glyph(c).g == 0 {
		return false
	}
	if next, _ := utf8.DecodeRuneInString(s[cn:]); next == vs16 && !f.IsColor() {
		if _, ok := f.variant(c, vs16); !ok {
			return false
		}
	}
	for _, r := range s[cn:] {
		if !isIgnorable(r) && f.glyph(r).g == 0 {
			return false
		}
	}
	return true
}
