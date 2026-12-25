package layout

import (
	"slices"

	"github.com/adrianliechti/scout/html"
)

// Clone returns a copy of the tree to paint while the document is laid
// out again, on another goroutine: Relayout takes a tree's boxes and
// changes them, and Scroll moves its sticky boxes, but not the copy's.
// The copy has the boxes as they are now (their geometry, lines,
// fragments, fields and markers); it shares their styles, which layout
// makes anew rather than change, and their nodes, but where node returns
// another for a box's (a copy of an element whose attributes painting
// reads, which the page may change meanwhile). The copy is for painting:
// it has no boxes by node, and laying it out again or scrolling it does
// nothing. box maps a box of the tree to the copy's (nil: none).
//
// reuse, if not nil, is a copy made before that nothing reads any more:
// the new copy takes its memory.
func (t *Tree) Clone(node func(b *Box) *html.Node, reuse *Tree) (c *Tree, box func(*Box) *Box) {
	n := 0
	if t.Root != nil {
		t.Root.Walk(func(*Box) bool { n++; return true })
	}
	var slab []Box
	var copies map[*Box]*Box
	if reuse != nil {
		slab, copies = reuse.slab, reuse.copies
		reuse.slab, reuse.copies, reuse.Root = nil, nil, nil
	}
	if cap(slab) < n {
		// A growing list may add just a few boxes per frame. Leave
		// room for the next rows without preallocating on first paint.
		slab = make([]Box, n, max(n, cap(slab)+cap(slab)/4))
	} else {
		if len(slab) > n {
			clear(slab[n:]) // release the removed nodes, fragments and styles
		}
		slab = slab[:n]
	}
	if copies == nil {
		copies = make(map[*Box]*Box, n)
	} else {
		clear(copies)
	}
	i := 0
	if t.Root != nil {
		t.Root.Walk(func(b *Box) bool {
			c := &slab[i]
			children, lines, frags := c.Children, c.Lines, c.Frags // (of the copy before)
			*c = *b
			c.Children = cloneInto(children, b.Children)
			c.Lines = cloneInto(lines, b.Lines)
			c.Frags = cloneInto(frags, b.Frags)
			copies[b] = c
			i++
			return true
		})
	}
	box = func(b *Box) *Box {
		if b == nil {
			return nil
		}
		return copies[b]
	}
	for i := range slab {
		b := &slab[i]
		if node != nil {
			if nd := node(b); nd != nil {
				b.Node = nd
			}
		}
		b.Parent = box(b.Parent)
		b.cont, b.container = box(b.cont), box(b.container)
		b.clampedBy, b.clampTarget = box(b.clampedBy), box(b.clampTarget)
		b.discarded = nil
		for k, x := range b.Children {
			b.Children[k] = box(x)
		}
		if f := b.Field; f != nil {
			c := *f
			c.Lines = slices.Clone(f.Lines)
			for k := range c.Lines {
				l := &c.Lines[k]
				l.stops, l.cl, l.vis = slices.Clone(l.stops), slices.Clone(l.cl), slices.Clone(l.vis)
			}
			b.Field = &c
		}
		if m := b.Marker; m != nil {
			c := *m
			b.Marker = &c
		}
		if s := b.stick; s != nil {
			c := *s
			b.stick = &c
		}
		// Painting has the shaped fragments. Only generated text
		// lacks a source node of its own and needs its string here.
		s := b.text
		b.text = nil
		if s != nil && s.generated != "" {
			b.text = &textData{generated: s.generated}
		}
		b.gridCols, b.gridRows = slices.Clone(b.gridCols), slices.Clone(b.gridRows)
		b.tb = b.tb.clone(box)
		// (what only layout reads)
		b.sub, b.cur, b.earlier = nil, nil, nil
	}
	c = &Tree{Root: box(t.Root), Viewport: t.Viewport, Width: t.Width, Height: t.Height, Left: t.Left,
		vertical: t.vertical, annot: t.annot, principal: t.principal, slab: slab, copies: copies}
	if reuse != nil {
		c.takeDisplayBuffer(reuse)
	}
	c.painted = t.painted
	return c, box
}

// cloneInto returns a copy of s, in the memory of buf if it fits.
func cloneInto[T any](buf, s []T) []T {
	if s == nil {
		return nil
	}
	if buf == nil || cap(buf) < len(s) {
		return slices.Clone(s)
	}
	n := copy(buf[:len(s)], s)
	clear(buf[n:max(n, len(buf))]) // (what they point to)
	return buf[:n]
}
