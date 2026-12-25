package layout_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/layouttest"
)

// Pages commonly add a few more rows between successive frames.
func BenchmarkCloneGrowing(b *testing.B) {
	tree := &layout.Tree{Root: new(layout.Box)}
	children := make([]*layout.Box, 2200)
	for i := range children {
		children[i] = &layout.Box{Parent: tree.Root}
	}
	b.ReportAllocs()
	for b.Loop() {
		var copy *layout.Tree
		for n := 2000; n <= len(children); n += 10 {
			tree.Root.Children = children[:n]
			copy, _ = tree.Clone(nil, copy)
		}
	}
}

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

// A nested inline formatting context can run while its parent's text
// is still being measured. Neither can borrow the other's segments.
func TestInlineScratchReuse(t *testing.T) {
	root, st := layouttest.Parse(`<div style="width:195px"><span style="float:right">X</span>
		abc <span>אבג <b>office</b> xyz</span>
		<span style="display:inline-block;max-width:100px">nested
			<span style="direction:rtl">שלום 12</span> and <i>more words</i></span>
		<b id=tail>some text</b> at the end</div>`)
	opt := layout.Options{ViewportWidth: 400, ViewportHeight: 600}
	tree := layout.Layout(root, st, opt)
	tail := layouttest.Find(root, "tail").FirstChild
	changed := map[*html.Node]bool{}
	for n := tail; n != nil; n = n.Parent {
		changed[n] = true
	}
	for _, text := range []string{"new", strings.Repeat("wrap me ", 300), "אבג", "some text"} {
		old, _ := tree.Clone(nil, nil)
		want := layout.Layout(root, st, opt)
		tail.Data = text
		tree = layout.Relayout(tree, root, st, func(n *html.Node) bool { return changed[n] }, opt)
		if diff := layout.Diff(tree, layout.Layout(root, st, opt)); diff != "" {
			t.Fatalf("after editing text: %s", diff)
		}
		// The clone doesn't keep the node index (Diff compares that
		// too), so compare it with a clone of the original layout.
		wantOld, _ := want.Clone(nil, nil)
		if diff := layout.Diff(old, wantOld); diff != "" {
			t.Fatalf("previous frame changed: %s", diff)
		}
	}
}

// TestCloneReuse checks that a copy that takes the memory of one before is
// the same as one that doesn't, whatever the copy before was of, and that
// neither has any of the tree's own memory.
func TestCloneReuse(t *testing.T) {
	pages := []string{
		`<p>Some text that wraps over a few lines in a narrow box, and <b>bold</b> text.</p><ul><li>one<li>two</ul>`,
		`<p>x</p>`,
		`<div></div><p>Other text <i>in</i> more <u>than</u> one <b>piece</b></p><table><tr><td>a<td>b</table><p>a<p>b<p>c`,
		`<div style="columns:2"><p>Text in two columns that is long enough to be in both of them</p></div>`,
		``,
		`<p>Some text that wraps over a few lines in a narrow box, and <b>bold</b> text.</p>`,
	}
	describe := func(tr *layout.Tree) string {
		var out strings.Builder
		var walk func(b *layout.Box, depth int)
		walk = func(b *layout.Box, depth int) {
			fmt.Fprintf(&out, "%*s%p %v lines %v children %d %v\n", depth, "", b.Node, b.BorderBox(), b.Lines, len(b.Children), b.Children == nil)
			for i := range b.Frags {
				f := &b.Frags[i]
				fmt.Fprintf(&out, "%*s- %v %q %d-%d\n", depth, "", f.Rect, f.Text, f.Start, f.End)
			}
			for _, c := range b.Children {
				if c.Parent != b {
					t.Errorf("a child's parent is another box")
				}
				walk(c, depth+1)
			}
		}
		walk(tr.Root, 0)
		for _, it := range tr.DisplayList() {
			var node *html.Node
			if it.Box != nil {
				node = it.Box.Node
			}
			fmt.Fprintf(&out, "item %d %p %d %v %v\n", it.Kind, node, it.Frag, it.Clip, it.Xform)
		}
		return out.String()
	}
	opt := layout.Options{ViewportWidth: 150, ViewportHeight: 600}
	var last *layout.Tree
	for round := range 2 {
		for i, page := range pages {
			root, s := layouttest.Parse(page)
			tree := layout.Layout(root, s, opt)
			was := describe(tree)
			fresh, _ := tree.Clone(nil, nil)
			again, box := tree.Clone(nil, last)
			if got, want := describe(again), describe(fresh); got != want || want != was {
				t.Fatalf("round %d, page %d: the copy in used memory is\n%s\nwant\n%s\nof\n%s", round, i, got, want, was)
			}
			tree.Root.Walk(func(b *layout.Box) bool {
				c := box(b)
				if c == nil || c == b {
					t.Fatalf("page %d: a box has no copy", i)
				}
				if len(b.Frags) > 0 && &b.Frags[0] == &c.Frags[0] || len(b.Lines) > 0 && &b.Lines[0] == &c.Lines[0] ||
					len(b.Children) > 0 && &b.Children[0] == &c.Children[0] {
					t.Fatalf("page %d: the copy shares the tree's memory", i)
				}
				return true
			})
			last = again
		}
	}
}
