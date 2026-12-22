package layout

import "github.com/adrianliechti/scout/html"

// The top layer (css-position-4 §3): modal dialogs and popovers are laid
// out as siblings of the root element, over the document and each after
// its ::backdrop. Their containing block is the viewport or the initial
// containing block, and no ancestor of theirs clips or transforms them.
// Their boxes are the last children of the root's box.

// collectTopLayer notes the elements of the top layer, which their
// parents' boxes leave out.
func (bd *builder) collectTopLayer(root *html.Node) {
	if t, ok := bd.s.(TopLayer); ok {
		for _, n := range t.TopLayer() {
			if n != root {
				bd.top = append(bd.top, n)
			}
		}
	}
}

// addTopLayer adds the boxes of the top layer to the root's box.
func (bd *builder) addTopLayer(root *Box) {
	if len(bd.top) == 0 || root.kind == kReplaced {
		return
	}
	kidsOK := bd.kidsReusable(root)
	for _, n := range bd.top {
		st := bd.s.Style(n)
		if st == nil || st.Display == DisplayNone || !st.isOutOfFlow() {
			continue
		}
		if bd.ps != nil {
			if bs := bd.ps.PseudoStyle(n, "backdrop"); bs != nil && bs.Display != DisplayNone && bs.isOutOfFlow() {
				root.add(&Box{Node: n, Style: bs, Pseudo: "backdrop", kind: kBlock, bfcRoot: true, top: true})
			}
		}
		if old := bd.reuse(n, st, root, kidsOK); old != nil {
			old.top = true
			root.add(old)
			continue
		}
		b := bd.newBox(n, st, root)
		if b == nil {
			continue
		}
		b.top = true
		bd.setSkip(b, n)
		root.add(b)
		bd.fill(b, n, st)
	}
}

// Backdrop returns the box of the ::backdrop of an element in the top
// layer, or nil.
func (t *Tree) Backdrop(n *html.Node) *Box {
	if t == nil || t.Root == nil {
		return nil
	}
	for i := len(t.Root.Children) - 1; i >= 0 && t.Root.Children[i].top; i-- {
		if b := t.Root.Children[i]; b.Node == n && b.Pseudo == "backdrop" {
			return b
		}
	}
	return nil
}
