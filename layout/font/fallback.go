package font

import (
	"strings"
	"sync"
)

// Fallback faces: what a composite sets the characters its own faces and
// its fallback face lack in, before that face's .notdef box. The embedded
// faces cover Latin, Greek, Cyrillic and Hebrew; any other character
// (Arabic, CJK, Thai, Devanagari, symbols) falls back, as in browsers, to
// an installed font that has it (sysfonts.go), loaded the first time a
// character needs it.

// fallbackParts returns the fallback segments of a composite whose
// fallback face is fb: installed fonts are regular faces, so bold and
// oblique are synthesized for a bold or oblique fb.
func fallbackParts(fb *Font, oblique bool) []Part {
	return []Part{{Dynamic: systemFont, Bold: fb.bold, Oblique: oblique || fb.ital}}
}

var withFallback struct {
	sync.Mutex
	m map[fallbackKey]*Font
}

type fallbackKey struct {
	f       *Font
	oblique bool
}

// WithFallback returns f (a face, synthesized oblique when oblique) with
// the fallback faces of other scripts: a composite setting the characters
// f lacks in a face that has them. A composite already has them.
func WithFallback(f *Font, oblique bool) *Font {
	if f == nil || f.comp != nil {
		return f
	}
	k := fallbackKey{f, oblique}
	withFallback.Lock()
	defer withFallback.Unlock()
	if c := withFallback.m[k]; c != nil {
		return c
	}
	if withFallback.m == nil {
		withFallback.m = map[fallbackKey]*Font{}
	}
	c := NewComposite(nil, f, oblique)
	withFallback.m[k] = c
	return c
}

// FallbackFace returns the installed font that has r, nil for none: the
// face a composite's fallback segment would set r in. Canvas text, which
// sets each character in one of a list of faces, falls back to it.
func FallbackFace(r rune) *Font {
	if f := systemFont(r); f != nil && f.glyph(r).g != 0 {
		return f
	}
	return nil
}

var withEmoji struct {
	sync.Mutex
	m map[emojiKey]*Font
}

type emojiKey struct {
	families string
	weight   int
	italic   bool
}

// LookupFamilies returns the font of a CSS font-family list, weight and
// style, with the fallback faces of other scripts (WithFallback): the
// embedded face Lookup picks, and the installed emoji fonts the list
// names ("Noto Color Emoji", the generic emoji, EmojiFamily) where they
// stand in it.
func LookupFamilies(families []string, weight int, italic bool) *Font {
	var parts []Part
	known := false
	for _, name := range families {
		if _, ok := classOfName(name); ok {
			known = true
			continue
		}
		if p, ok := EmojiPart(name, known); ok {
			parts = append(parts, p)
		}
	}
	f, obl := Lookup(families, weight, italic)
	if len(parts) == 0 {
		return WithFallback(f, obl)
	}
	k := emojiKey{strings.Join(families, "\x00"), weight, italic}
	withEmoji.Lock()
	defer withEmoji.Unlock()
	if c := withEmoji.m[k]; c != nil {
		return c
	}
	if withEmoji.m == nil || len(withEmoji.m) > 256 {
		withEmoji.m = map[emojiKey]*Font{}
	}
	c := NewComposite(parts, f, obl)
	withEmoji.m[k] = c
	return c
}

// EmojiPart returns the composite part of the installed emoji font a
// font-family name names (EmojiFamily), ok false for none; after: the
// list names it after a family the fallback face stands for.
func EmojiPart(name string, after bool) (p Part, ok bool) {
	e := EmojiFamily(name)
	if e == nil {
		return p, false
	}
	return Part{Font: e, Hinted: e.color != nil && e.color.bitmapOnly, After: after}, true
}
