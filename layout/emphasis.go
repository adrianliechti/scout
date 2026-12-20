package layout

import (
	"math"
	"unicode"
	"unicode/utf8"

	"github.com/adrianliechti/scout/layout/font"
)

// Emphasis marks (css-text-decor-4 §3), as Chrome 158 sets them. Each
// character that takes a mark (EmphasisTakes) gets the first glyph of
// the mark's string, from the text's font or a fallback, at half the
// text's font size (rounded), centered on it, beside the text on the
// line's over or under side: past the text's em box (its ascent and
// descent in the ratio of the font's typographic ones, Chrome's
// AdjustTextOverUnderOffsetsForEmHeight), whose edge the mark's own em
// box touches. Like ruby annotations, the marks take no room in their
// line box, but move lines apart where they would reach into the next or
// previous line's content (ruby.go).

// EmphasisSize returns the font size of the emphasis marks of text set
// at font-size size.
func EmphasisSize(size float64) float64 { return math.Round(size / 2) }

// EmphasisTakes reports whether character c takes an emphasis mark: not
// separators, control and format characters, unassigned code points and
// punctuation (but # % & @ § ¶ and the like), nor the word separators
// of css-text-3 (Chrome's CanReceiveTextEmphasis).
func EmphasisTakes(c rune) bool {
	switch c {
	case '#', '%', '&', '@', 0xa7, 0xb6, 0x609, 0x60a, 0x66a, 0x2030, 0x2031, 0x204a, 0x204b, 0x2053, 0x303d,
		0xfe5f, 0xfe60, 0xfe6a, 0xfe6b, 0xff03, 0xff05, 0xff06, 0xff20:
		return true
	case 0x1361, 0x10100, 0x10101, 0x1039f, 0xf0b, 0xf0c:
		return false
	}
	if c < 0x80 {
		return c > ' ' && c != 0x7f && !unicode.IsPunct(c)
	}
	// (unassigned code points, as far as Go's tables go, take none)
	return unicode.In(c, unicode.L, unicode.M, unicode.N, unicode.S, unicode.Co)
}

// EmphasisEm returns how far inside the content area (ascent and
// descent of its primary font) the em box of text of style st is at its
// over and under sides, whole pixels: the least over the fonts that set
// text (Chrome's AdjustTextOverUnderOffsetsForEmHeight). Marks go beyond
// the em box.
func EmphasisEm(st *Style, text string) (over, under float64) {
	f, _ := st.Font()
	size := math.Max(0, st.FontSize)
	m := f.Metrics(size)
	asc, desc := m.Ascent, m.Descent
	central := st.CentralBaseline()
	if central {
		h := asc + desc
		desc = math.Floor(h / 2)
		asc = h - desc
	}
	return emAdjust(st, f, size, asc, desc, central, text)
}

func (lc *lctx) emAdjust(st *Style, m *fmetrics, text string) (over, under float64) {
	return emAdjust(st, m.f, m.size, m.asc, m.desc, st.CentralBaseline(), text)
}

func emAdjust(st *Style, f *font.Font, size, asc, desc float64, central bool, text string) (over, under float64) {
	if central {
		// the em box of the central baseline: half the size each side;
		// the content area is split there exactly (Chrome's FixedAscent;
		// layout puts the odd pixel above)
		h := math.Round(size * 64)
		a := (h - math.Floor(h/2)) / 64
		c := (asc + desc) / 2
		return math.Floor(math.Max(0, c-a)), math.Floor(math.Max(0, c-(h/64-a)))
	}
	over, under = math.Inf(1), math.Inf(1)
	for _, face := range usedFaces(st, f, size, text) {
		a, d := face.EmBox(size)
		over = math.Min(over, math.Floor(math.Max(0, asc-a)))
		under = math.Min(under, math.Floor(math.Max(0, desc-d)))
	}
	if math.IsInf(over, 1) {
		return 0, 0
	}
	return over, under
}

// usedFaces returns the faces that set the glyphs of text in font f (f
// alone for ASCII text, as its primary face sets it).
func usedFaces(st *Style, f *font.Font, size float64, text string) []*font.Font {
	ascii := true
	for i := 0; i < len(text); i++ {
		if text[i] >= utf8.RuneSelf {
			ascii = false
			break
		}
	}
	if ascii {
		return []*font.Font{f}
	}
	var faces []*font.Font
	run := st.NewRun(f, size)
	var buf [4]font.Glyph
	for i := 0; i < len(text); {
		gs, n, _, _ := run.Glyphs(text[i:], buf[:0])
		for _, g := range gs {
			if g.ID != 0 && g.Font != nil && !containsFace(faces, g.Font) {
				faces = append(faces, g.Font)
			}
		}
		i += max(n, 1)
	}
	if len(faces) == 0 {
		faces = append(faces, f)
	}
	return faces
}

func containsFace(faces []*font.Font, f *font.Font) bool {
	for _, x := range faces {
		if x == f {
			return true
		}
	}
	return false
}

// rubyAnnotation returns the annotation of the ruby column whose base
// box b (text) is in, when it is on the side of b's emphasis marks: the
// marks go beyond it (Chrome's SetTextEmphasisAnnotationMetrics).
func rubyAnnotation(b *Box) *Box {
	for p := b.Parent; p != nil; p = p.Parent {
		if !rubyPart(p) {
			if p.IsInline() {
				continue
			}
			return nil
		}
		col := p.Parent
		if len(col.Children) < 2 || col.Children[0] != p {
			return nil
		}
		if ann := col.Children[1]; ann.Style.RubyUnder == b.Style.EmphasisUnder {
			return ann
		}
		return nil
	}
	return nil
}

// annotationEm returns the em box of a ruby annotation's text, its top
// and bottom from the annotation's border box: the ascent and descent of
// its font's em box (rounded up, at most the content area's) about its
// baseline (Chrome's ComputeLogicalLineEmHeight). Emphasis marks go
// beyond it.
func annotationEm(ann *Box) (top, bottom float64) {
	if len(ann.Lines) == 0 || ann.Style == nil {
		return 0, ann.H
	}
	st := ann.Style
	f, _ := st.Font()
	fm := f.Metrics(st.FontSize)
	a, d := f.EmBox(st.FontSize)
	bl := ann.Lines[0].rb
	return bl - math.Min(math.Ceil(a), fm.Ascent), bl + math.Min(math.Ceil(d), fm.Descent)
}

// EmphasisRuby returns the em box of the annotation of the ruby whose
// base the text box b is in, when the annotation is on the side of b's
// emphasis marks, which go beyond it: in document coordinates (the
// annotation's border box in vertical lines).
func (b *Box) EmphasisRuby() (Rect, bool) {
	if b.Style == nil || b.Style.Emphasis == "" {
		return Rect{}, false
	}
	ann := rubyAnnotation(b)
	if ann == nil {
		return Rect{}, false
	}
	r := ann.BorderBox()
	if !b.Style.WritingMode.Vertical() {
		top, bottom := annotationEm(ann)
		r.Y, r.H = r.Y+top, bottom-top
	}
	return r, true
}
