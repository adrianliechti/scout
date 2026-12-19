package font

import (
	"slices"
	"sync"
)

// Composite fonts are what a font-family list resolves to when it names
// web fonts: the faces of its @font-face rules (a family's faces split
// by unicode-range are one segment each) followed by an embedded face.
// Every character is set in the first face whose ranges hold it and
// that has a glyph for it (CSS Fonts 4 §5.2, per-character fallback);
// the fallback face takes the rest. A segment whose face is not loaded
// yet is skipped, and its Load is called the first time it would have
// been used.

// Range is a range of characters, Lo through Hi.
type Range struct{ Lo, Hi rune }

// Part is a face of a composite font.
type Part struct {
	// Font is the face, nil while it is not loaded.
	Font *Font
	// Ranges are the characters it is for (unicode-range); none: all.
	Ranges []Range
	// Load starts loading the face. A composite calls it once, the first
	// time it measures a character of Ranges while Font is nil, from the
	// goroutine that measures (layout or painting).
	Load func()
	// Bold and Oblique are synthesized: the face lacks the weight or
	// slant asked for.
	Bold, Oblique bool
}

type segment struct {
	Part
	once sync.Once
}

// maxSegments bounds the faces of a composite (a pick is a byte).
const maxSegments = 120

type composite struct {
	segs    []segment // the last is the fallback face, for all characters
	primary int       // the first available font (primaryFace)
	// pick by rune below denseRunes: the segment's index, pending set
	// when an unloaded segment before it holds the rune
	tabOnce sync.Once
	tab     []uint8
}

const pending = 0x80

// NewComposite returns a font that sets each character in the first
// loaded segment whose ranges hold it and whose face has its glyph, else
// in fallback (synthesized oblique when fallbackOblique).
func NewComposite(segs []Part, fallback *Font, fallbackOblique bool) *Font {
	if len(segs) > maxSegments {
		segs = segs[:maxSegments]
	}
	fallback = fallback.primary()
	fallback.load()
	c := &composite{segs: make([]segment, 0, len(segs)+1)}
	for _, s := range segs {
		if s.Font != nil {
			s.Font = s.Font.primary()
		}
		s.Ranges = normRanges(s.Ranges)
		c.segs = append(c.segs, segment{Part: s})
	}
	c.segs = append(c.segs, segment{Part: Part{Font: fallback, Oblique: fallbackOblique}})
	// the first available font (css-fonts-4 §5.2): the first face whose
	// ranges hold the space; one not loaded yet stands for the fallback
	c.primary = len(c.segs) - 1
	for i := range c.segs[:len(c.segs)-1] {
		if s := &c.segs[i]; s.covers(' ') {
			if s.Font != nil {
				c.primary = i
			}
			break
		}
	}
	f := &Font{comp: c, class: fallback.class}
	f.once.Do(func() {})
	return f
}

// normRanges sorts and merges ranges.
func normRanges(rs []Range) []Range {
	if len(rs) == 0 {
		return nil
	}
	out := make([]Range, 0, len(rs))
	for _, r := range rs {
		if r.Hi >= r.Lo && r.Hi >= 0 {
			out = append(out, Range{max(r.Lo, 0), r.Hi})
		}
	}
	if len(out) == 0 {
		return []Range{{-1, -1}} // holds nothing
	}
	slices.SortFunc(out, func(a, b Range) int { return int(a.Lo - b.Lo) })
	n := 0
	for _, r := range out[1:] {
		if r.Lo <= out[n].Hi+1 {
			out[n].Hi = max(out[n].Hi, r.Hi)
		} else {
			n++
			out[n] = r
		}
	}
	return out[:n+1]
}

func (s *segment) covers(r rune) bool {
	if s.Ranges == nil {
		return true
	}
	lo, hi := 0, len(s.Ranges)
	for lo < hi {
		m := (lo + hi) >> 1
		if s.Ranges[m].Hi < r {
			lo = m + 1
		} else {
			hi = m
		}
	}
	return lo < len(s.Ranges) && s.Ranges[lo].Lo <= r
}

func (s *segment) load() {
	if s.Load != nil {
		s.once.Do(s.Load)
	}
}

// primary returns the face that stands for f: f, or a composite's first
// available font.
func (f *Font) primary() *Font {
	if f.comp != nil {
		return f.comp.segs[f.comp.primary].Font
	}
	return f
}

// primaryFace returns the first available font, after starting to load
// the face that will be it.
func (c *composite) primaryFace() *Font {
	for i := range c.segs[:c.primary] {
		if s := &c.segs[i]; s.covers(' ') {
			s.load()
			break
		}
	}
	return c.segs[c.primary].Font
}

// find returns the index of the segment that sets r, and whether an
// unloaded segment before it holds r.
func (c *composite) find(r rune) (int, bool) {
	pend := false
	last := len(c.segs) - 1
	for i := range c.segs[:last] {
		s := &c.segs[i]
		if !s.covers(r) {
			continue
		}
		if s.Font == nil {
			pend = true
			continue
		}
		if s.Font.glyph(r).g != 0 {
			return i, pend
		}
	}
	return last, pend
}

// pick returns the segment that sets r, loading the unloaded ones before
// it that hold r.
func (c *composite) pick(r rune) (*Font, *segment) {
	var i int
	var pend bool
	if r >= 0 && r < denseRunes {
		c.tabOnce.Do(c.fill)
		v := c.tab[r]
		i, pend = int(v&^pending), v&pending != 0
	} else {
		i, pend = c.find(r)
	}
	if pend {
		for j := range c.segs[:i] {
			if s := &c.segs[j]; s.Font == nil && s.covers(r) {
				s.load()
			}
		}
	}
	s := &c.segs[i]
	return s.Font, s
}

func (c *composite) fill() {
	c.tab = make([]uint8, denseRunes)
	if len(c.segs) == 1 {
		return
	}
	for r := rune(0); r < denseRunes; r++ {
		i, pend := c.find(r)
		v := uint8(i)
		if pend {
			v |= pending
		}
		c.tab[r] = v
	}
}

// Covers reports whether f sets r with a glyph of its own: for a
// composite, one of a segment's faces, not of its fallback. It asks for
// the unloaded segments that hold r.
func (f *Font) Covers(r rune) bool {
	if f.comp == nil {
		return f.HasGlyph(r)
	}
	face, s := f.comp.pick(r)
	return s != &f.comp.segs[len(f.comp.segs)-1] && face.glyph(r).g != 0
}

// Faces returns the loaded faces of a composite, f's own face for
// another font.
func (f *Font) Faces() []*Font {
	if f.comp == nil {
		return []*Font{f}
	}
	var out []*Font
	for i := range f.comp.segs {
		if s := &f.comp.segs[i]; s.Font != nil && !slices.Contains(out, s.Font) {
			out = append(out, s.Font)
		}
	}
	return out
}
