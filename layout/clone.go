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
	if reuse != nil && cap(reuse.slab) >= n {
		slab, reuse.slab, reuse.Root = reuse.slab[:n], nil, nil
	} else {
		slab = make([]Box, n)
	}
	copies := make(map[*Box]*Box, n)
	i := 0
	if t.Root != nil {
		t.Root.Walk(func(b *Box) bool {
			slab[i] = *b
			copies[b] = &slab[i]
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
		if b.Children != nil {
			ch := make([]*Box, len(b.Children))
			for k, x := range b.Children {
				ch[k] = box(x)
			}
			b.Children = ch
		}
		b.Lines = slices.Clone(b.Lines)
		if b.Frags != nil {
			b.Frags = slices.Clone(b.Frags)
			for k := range b.Frags {
				if e := b.Frags[k].Ellipsis; e != nil {
					c := *e
					b.Frags[k].Ellipsis = &c
				}
			}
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
		if s := b.text; s != nil {
			c := *s
			b.text = &c
		}
		b.gridCols, b.gridRows = slices.Clone(b.gridCols), slices.Clone(b.gridRows)
		b.tb = b.tb.clone(box)
		// (what only layout reads)
		b.sub, b.earlier = nil, nil
	}
	c = &Tree{Root: box(t.Root), Viewport: t.Viewport, Width: t.Width, Height: t.Height, Left: t.Left,
		vertical: t.vertical, annot: t.annot, principal: t.principal, slab: slab}
	return c, box
}
