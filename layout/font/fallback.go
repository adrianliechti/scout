package font

import (
	"io/fs"
	"sync"
)

// Fallback faces: what a composite sets the characters its own faces and
// its fallback face lack in, before that face's .notdef box. The embedded
// faces cover Latin, Greek and Cyrillic; scripts they lack fall back, as
// in browsers, to a face that has them:
//
//   - Arabic to the embedded Noto Sans Arabic (a small subset, so Arabic
//     text never shows boxes; the Liberation faces have Hebrew);
//   - any other character to an installed font that has it (sysfonts.go):
//     CJK, Thai, Devanagari, symbols.
//
// Each is loaded the first time a character needs it.

// notoFace is an embedded Noto face, loaded on first use.
type notoFace struct {
	file string
	once sync.Once
	f    *Font
}

func (n *notoFace) font() *Font {
	n.once.Do(func() {
		data, err := fs.ReadFile(files, "fonts/"+n.file+".woff2")
		if err != nil {
			return
		}
		if f, err := Parse(data, n.file); err == nil {
			n.f = f
		}
	})
	return n.f
}

var (
	notoArabic = [2]*notoFace{{file: "NotoSansArabic-Regular"}, {file: "NotoSansArabic-Bold"}}

	// the Unicode blocks the subset covers
	arabicRanges = []Range{{0x0600, 0x06ff}, {0x0750, 0x077f}, {0x0870, 0x08ff},
		{0xfb50, 0xfdff}, {0xfe70, 0xfeff}}
)

// fallbackParts returns the fallback segments of a composite whose
// fallback face is fb: bold faces for a bold one, slanted for an oblique.
func fallbackParts(fb *Font, oblique bool) []Part {
	w := 0
	if fb.bold {
		w = 1
	}
	ital := oblique || fb.ital
	noto := func(n *notoFace) func(rune) *Font {
		return func(rune) *Font { return n.font() }
	}
	return []Part{
		{Ranges: arabicRanges, Dynamic: noto(notoArabic[w]), Oblique: ital},
		// installed fonts are regular faces: bold is synthesized
		{Dynamic: systemFont, Bold: fb.bold, Oblique: ital},
	}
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

// FallbackFace returns the face of another script that has r (bold for a
// bold font, when the face has a bold), nil for none: the face a
// composite's fallback segments would set r in. Canvas text, which sets
// each character in one of a list of faces, falls back to it.
func FallbackFace(r rune, bold bool) *Font {
	w := 0
	if bold {
		w = 1
	}
	for _, rg := range arabicRanges {
		if r >= rg.Lo && r <= rg.Hi {
			if f := notoArabic[w].font(); f != nil && f.glyph(r).g != 0 {
				return f
			}
		}
	}
	if f := systemFont(r); f != nil && f.glyph(r).g != 0 {
		return f
	}
	return nil
}
