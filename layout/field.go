package layout

import (
	"math"
	"sort"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/adrianliechti/scout/internal/grapheme"
	"github.com/adrianliechti/scout/layout/font"
)

// TextField lays out a control's value or placeholder. Painting, hit
// testing and editing use the same visual lines and insertion points.
type TextField struct {
	Lines             []FieldLine
	LineHeight, Width float64
}

// FieldLine is a visual line without its terminating newline. Offsets
// count UTF-16 units in the original value, as selectionStart does.
type FieldLine struct {
	Text       string
	Start, End int
	stops      []fieldStop
}

type fieldStop struct {
	offset int
	x      float64 // CSS px from the content box's left edge
}

// LineAt puts the caret after a soft wrap at the start of the next line.
func (f *TextField) LineAt(offset int) int {
	return max(0, sort.Search(len(f.Lines), func(i int) bool { return f.Lines[i].Start > offset })-1)
}

func (l FieldLine) stopAt(offset int) int {
	return sort.Search(len(l.stops), func(i int) bool { return l.stops[i].offset >= offset })
}

// XAt returns the position of offset relative to the content box.
func (l FieldLine) XAt(offset int) float64 {
	return l.stops[min(l.stopAt(offset), len(l.stops)-1)].x
}

// OffsetAt returns the nearest insertion point to x in content coordinates.
func (l FieldLine) OffsetAt(x float64) int {
	i := sort.Search(len(l.stops)-1, func(i int) bool {
		return x < (l.stops[i].x+l.stops[i+1].x)/2
	})
	return l.stops[i].offset
}

// Step moves one grapheme or newline in either direction.
func (f *TextField) Step(offset int, forward bool) int {
	i := f.LineAt(offset)
	line := f.Lines[i]
	if !forward {
		if offset == line.Start && i > 0 {
			line = f.Lines[i-1]
		}
		return line.stops[max(0, line.stopAt(offset)-1)].offset
	}
	if offset < line.End {
		return line.stops[line.stopAt(offset+1)].offset
	}
	if i+1 < len(f.Lines) {
		return f.Lines[i+1].Start
	}
	return line.End
}

// charRun hands out the advances of a text's characters one at a time,
// shaping a cluster (a ligature's characters together) as it reaches it
// and splitting a ligature's advance evenly over its characters, as
// carets divide it.
type charRun struct {
	run font.Run
	// upright: the style of vertical text, whose characters set upright
	// advance by their vertical advances, as painting sets them
	upright *Style
	end     int     // where the current cluster ends
	share   float64 // the advance of each of its characters
}

func (c *charRun) reset() {
	c.run.Break()
	c.end = 0
}

// next returns the character at byte pos of text, its length and its
// advance. Characters are taken in order from the start of text (reset).
func (c *charRun) next(text string, pos int) (rune, int, float64) {
	r, n := utf8.DecodeRuneInString(text[pos:])
	if pos >= c.end {
		var cn int
		var w float64
		if c.upright != nil {
			cn, w = verticalCluster(&c.run, c.upright, text[pos:])
		} else {
			cn, w = c.run.Cluster(text[pos:])
		}
		c.end = pos + cn
		c.share = w
		if cn > n {
			c.share = w / float64(utf8.RuneCountInString(text[pos:c.end]))
		}
	}
	return r, n, c.share
}

func (lc *lctx) textField(b *Box, width float64) *TextField {
	st, n := b.Style, b.Node
	multi := isTag(n, "textarea")
	password := false
	if !multi {
		if !isTag(n, "input") {
			return nil
		}
		switch strings.ToLower(strings.TrimSpace(attr(n, "type"))) {
		case "", "text", "search", "email", "tel", "url", "number":
		case "password":
			password = !st.ControlPlaceholder
		default:
			return nil
		}
	}
	m := lc.metrics(st)
	field := &TextField{LineHeight: m.lh}
	wrap := multi && st.WhiteSpace.wraps() && !strings.EqualFold(attr(n, "wrap"), "off")
	cr := charRun{run: st.NewRun(m.f, m.size)}
	if uprightText(st) {
		cr.upright = st
	}
	text := st.ControlText
	start := 0
	align := st.TextAlign
	if st.RTL {
		// a right-to-left field starts at its line-right end
		switch align {
		case TextAlignStart, TextAlignJustify:
			align = TextAlignEnd
		case TextAlignEnd:
			align = TextAlignStart
		}
	}
	// Share backing storage across lines, keeping the initial allocation
	// small for long values with many multi-byte characters.
	stops := make([]fieldStop, 0, min(len(text), 1024)+1)
	for {
		cr.reset()
		stops = append(stops, fieldStop{offset: start})
		end, split, splitAt := 0, 0, 0
		prev, prev2 := rune(-1), rune(-1)
		for end < len(text) && text[end] != '\n' {
			cluster := text[end : end+grapheme.Next(text[end:])]
			first, _ := utf8.DecodeRuneInString(cluster)
			inLigature := end < cr.end // (no wrap inside one)
			if wrap && !inLigature && (prev == ' ' || prev == '\t' || prev == 0x200b || breakBetween(prev2, prev, first, st.WordBreak)) {
				split, splitAt = end, len(stops)
			}
			prev2, prev = prev, first
			last := stops[len(stops)-1]
			x, offset := last.x, last.offset
			if password {
				for _, r := range cluster {
					offset += utf16.RuneLen(r)
				}
				x += cr.run.Next('•')
			} else {
				for p := end; p < end+len(cluster); {
					r, n, w := cr.next(text, p)
					offset += utf16.RuneLen(r)
					x += w
					p += n
				}
			}
			if wrap && end > 0 && !inLigature && x > width+0.001 && first != ' ' && first != '\t' {
				// Prefer a word boundary. Even an overlong word
				// wraps only between complete grapheme clusters.
				if split > 0 {
					end, stops = split, stops[:splitAt]
				}
				break
			}
			stops = append(stops, fieldStop{offset, x})
			end += len(cluster)
		}
		last := stops[len(stops)-1]
		line := FieldLine{Text: text[:end], Start: start, End: last.offset, stops: stops}
		if password {
			line.Text = strings.Repeat("•", len(stops)-1)
		}
		field.Width = math.Max(field.Width, last.x)
		if dx := width - last.x; dx < 0 && st.RTL || dx > 0 && (align == TextAlignCenter || align == TextAlignRight || align == TextAlignEnd) {
			// (a line too long for the field is aligned at its start,
			// overflowing at its end: the line-left one when right to
			// left, where the field's scroll origin is at line-right)
			if align == TextAlignCenter && dx > 0 {
				dx /= 2
			}
			for i := range stops {
				stops[i].x += dx
			}
		}
		field.Lines = append(field.Lines, line)
		if end == len(text) {
			break
		}
		stops = stops[len(stops):]
		start = line.End
		if text[end] == '\n' {
			end++
			start++
		}
		text = text[end:]
	}
	return field
}

// FieldRect maps a rectangle of b's text field, x along its lines from
// their line-left edge and y across them from the content box's
// block-start edge, to coordinates relative to b's content box, before
// scrolling. In vertical writing modes the lines run down (up in
// sideways-lr) and follow one another leftwards (vertical-rl,
// sideways-rl) or rightwards.
func (b *Box) FieldRect(x, y, w, h float64) Rect {
	wm := b.Style.WritingMode
	if !wm.Vertical() {
		return Rect{X: x, Y: y, W: w, H: h}
	}
	cb := b.ContentBox()
	px, py, pw, ph := physRect(wm, x, y, w, h, cb.W, cb.H)
	return Rect{X: px, Y: py, W: pw, H: ph}
}

// FieldPoint maps a point relative to b's content box, before scrolling,
// to its text field's coordinates: FieldRect's inverse.
func (b *Box) FieldPoint(x, y float64) (float64, float64) {
	wm := b.Style.WritingMode
	if !wm.Vertical() {
		return x, y
	}
	cb := b.ContentBox()
	switch wm {
	case VerticalRL, SidewaysRL:
		return y, cb.W - x
	case SidewaysLR:
		return cb.H - y, x
	}
	return y, x
}
