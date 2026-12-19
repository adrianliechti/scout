package font

import "sync"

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
