package layout

import (
	"math"
	"strings"

	"github.com/adrianliechti/scout/layout/font"
)

// Tabs (css-text-3 §4.2, as Chrome): a preserved tab goes on to the next tab
// stop of its line, a multiple of tab-size from where the line starts, or to
// the one after it when less than half a space is left. A run of them is a
// segment, an atom and a fragment of its own, whose width depends on its
// place in the line.

// TabWidth returns the width of n tabs at x of their line, set in font f.
func (s *Style) TabWidth(f *font.Font, x float64, n int) float64 {
	space := f.Advance(' ', s.FontSize)
	w := s.tabSize(space)
	if w <= 0 || n <= 0 {
		return 0
	}
	first := w - math.Mod(math.Max(x, 0), w)
	if first < space/2 {
		first += w
	}
	return first + float64(n-1)*w
}

// tabSize returns the distance of the tab stops, space being the advance of
// a space.
func (s *Style) tabSize(space float64) float64 {
	w := s.TabSize
	if !s.TabLen {
		w *= space + s.WordSpacing + s.LetterSpacing
	}
	if w == 0 {
		return s.LetterSpacing
	}
	return w
}

// place sets the width of an atom of tabs at x of its line.
func (a *atom) place(d *ifcData, x float64) {
	it := &d.items[a.it]
	a.sw = snapWidth(it.box.Style.TabWidth(it.m.f, x, a.spaces))
}

// isTabs reports whether the text of a fragment is a run of tabs.
func isTabs(text string) bool { return text != "" && text[0] == '\t' }

// tabsWidth returns the width of the tabs of a fragment w wide before byte at
// of its text: all but the first go from stop to stop.
func (s *Style) tabsWidth(f *font.Font, text string, w float64, at int) float64 {
	n := strings.Count(text[:at], "\t")
	if n == 0 {
		return 0
	}
	return w - float64(strings.Count(text[at:], "\t"))*s.tabSize(f.Advance(' ', s.FontSize))
}
