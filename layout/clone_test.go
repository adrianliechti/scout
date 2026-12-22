package layout_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/layouttest"
)

// TestClone checks that a copy of a tree keeps its boxes as they were
// while the tree is laid out again, and that it has the nodes Clone gives.
func TestClone(t *testing.T) {
	root, s := layouttest.Parse(`<div id=d style="width:300px"><p id=p>Some text that wraps over a few lines in a narrow box.</p><p id=q>After</p></div>`)
	opt := layout.Options{ViewportWidth: 800, ViewportHeight: 600}
	tree := layout.Layout(root, s, opt)
	p, q := layouttest.Find(root, "p"), layouttest.Find(root, "q")
	other := &html.Node{Type: html.ElementNode, Data: "p"}
	clone, box := tree.Clone(func(b *layout.Box) *html.Node {
		if b.Node == q {
			return other
		}
		return nil
	}, nil)
	cp, cq := box(tree.Box(p)), box(tree.Box(q))
	if cp == nil || cq == nil || cp == tree.Box(p) || clone.Root == tree.Root {
		t.Fatal("the copy shares the tree's boxes")
	}
	for b := cp; b != nil; b = b.Parent {
		if b.Parent == nil && b != clone.Root {
			t.Fatal("a copied box's ancestors are not the copy's")
		}
	}
	if cq.Node != other || cp.Node != p {
		t.Errorf("the copy's nodes: %v, %v", cq.Node, cp.Node)
	}
	texts := func(b *layout.Box) []string {
		var out []string
		b.Walk(func(x *layout.Box) bool {
			for _, f := range x.Frags {
				out = append(out, f.Text)
			}
			return true
		})
		return out
	}
	wantP, wantQ := texts(cp), cq.BorderBox()

	p.FirstChild.Data = strings.Repeat("Longer text, which takes more lines. ", 6)
	dirty := func(n *html.Node) bool {
		return n == p || n == p.FirstChild || n == root || n == layouttest.Find(root, "d") || n.Data == "body" || n.Data == "html"
	}
	tree = layout.Relayout(tree, root, s, dirty, opt)
	if tree.BoundingRect(q).Y == wantQ.Y {
		t.Fatal("the layout did not move #q (the test changes nothing)")
	}
	if got := texts(cp); !slices.Equal(got, wantP) {
		t.Errorf("the copy's text changed: %q, want %q", got, wantP)
	}
	if got := cq.BorderBox(); got != wantQ {
		t.Errorf("the copy's #q moved to %v, want %v", got, wantQ)
	}
}
