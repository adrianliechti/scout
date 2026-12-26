package layout_test

import (
	"fmt"
	"image/color"
	"strings"
	"testing"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/layouttest"
)

func TestSameLayout(t *testing.T) {
	a, b := layout.NewStyle(), layout.NewStyle()
	check := func(what string, want bool) {
		t.Helper()
		if a.SameLayout(b) != want || b.SameLayout(a) != want {
			t.Errorf("%s: want SameLayout = %t in both directions", what, want)
		}
	}
	a.Transform = &layout.Transform{A: 1, D: 1}
	check("new containing block", false)
	b.Transform = &layout.Transform{A: 1, D: 1, E: 10}
	b.Opacity = 0.25
	b.Color = color.NRGBA{R: 255, A: 255}
	b.BorderSt[0] = layout.BorderSolid
	check("paint changes", true)
	if a.Equal(b) {
		t.Fatal("paint changes ignored by Equal")
	}
	a.BorderCollapse, b.BorderCollapse = true, true
	check("collapsed border style", false)
	a.BorderSt = b.BorderSt
	a.Control.Parts = &layout.ControlParts{Track: layout.NewStyle()}
	check("new slider track", false)
	b.Control.Parts = &layout.ControlParts{Track: layout.NewStyle()}
	b.Control.Parts.Track.Color = b.Color
	check("track color", true)
	b.Control.Parts.Track.Height = layout.Px(30)
	check("track height", false)
	a.Control.Parts.Track.Height = layout.Px(30)
	b.Control.Parts.NativeThumb = true
	check("native thumb", false)
	a.Control.Parts.NativeThumb = true
	a.Width.Calc = &layout.Calc{Text: "min(50%, 10px)"}
	b.Width.Calc = &layout.Calc{Text: a.Width.Calc.Text}
	check("equal calc expressions", true)
	b.Width.Calc.Text = "min(50%, 11px)"
	check("different calc expressions", false)
}

// overStyler gives some elements other styles than its base styler.
type overStyler struct {
	base interface {
		layout.Styler
		layout.PseudoStyler
	}
	over map[*html.Node]*layout.Style
}

func (s *overStyler) Style(n *html.Node) *layout.Style {
	if st, ok := s.over[n]; ok {
		return st
	}
	return s.base.Style(n)
}

func (s *overStyler) PseudoStyle(n *html.Node, pseudo string) *layout.Style {
	return s.base.PseudoStyle(n, pseudo)
}

// with returns a styler giving the element of id a copy of its style
// changed by fn, on top of s.
func (s *overStyler) with(doc *html.Node, changes map[string]func(*layout.Style)) *overStyler {
	o := &overStyler{base: s, over: map[*html.Node]*layout.Style{}}
	for id, fn := range changes {
		n := layouttest.Find(doc, id)
		if n == nil {
			panic("no element " + id)
		}
		cp := *s.Style(n)
		fn(&cp)
		o.over[n] = &cp
	}
	return o
}

const restylePage = `<!DOCTYPE html><html><head><style>
body { margin: 0; font-family: Arial; font-size: 14px }
.mixed { width: 200px }
.clip { width: 80px; overflow: hidden; white-space: nowrap }
.sticky { position: sticky; top: 0 }
.abs { position: absolute; left: 10px; top: 10px; width: 50px; height: 20px }
.rel { position: relative; height: 40px }
ul.in { list-style-position: inside }
p::before { content: "» " }
.flex { display: flex }
</style></head><body>
<div id=sticky class=sticky>Sticky header</div>
<div id=mixed class=mixed>Some text <span id=split>inline <div id=inner>block inside</div> tail</span> after <b>bold</b><div>block</div>more text</div>
<table id=tbl><tr><td id=td>a</td><td>b</td></tr></table>
<div id=anontbl><div style="display: table-cell">cell without a table</div></div>
<ul class=in id=uli><li id=li1>inside one</li><li>inside two</li></ul>
<ul id=ulo><li id=li2>outside</li></ul>
<div id=legacy><div id=item1>item one</div>loose text<div id=item2>item two</div></div>
<div id=clip class=clip>a long line that is clipped with an ellipsis at its end</div>
<div id=rel class=rel><div id=abs class=abs>abs</div></div>
<p id=p>Paragraph with generated content</p>
<div id=contents style="display: contents">text in contents</div>
<div id=flex class=flex><span id=fi>flex item</span>text item</div>
<div style="height: 2000px"></div>
</body></html>`

// restyleBase lays out restylePage with what the test styler lacks: a
// -webkit-box, text-overflow and a transform.
func restyleBase(t *testing.T) (*html.Node, *overStyler, *layout.Tree) {
	doc, ts := layouttest.Parse(restylePage)
	s := (&overStyler{base: ts}).with(doc, map[string]func(*layout.Style){
		"legacy": func(st *layout.Style) { st.Display, st.LegacyBox, st.Width = layout.DisplayFlex, true, layout.Px(400) },
		"item2":  func(st *layout.Style) { st.BoxFlex = 1 },
		"clip":   func(st *layout.Style) { st.TextOverflow = 1 },
		"abs":    func(st *layout.Style) { st.Transform = &layout.Transform{A: 1, D: 1, E: 5} },
	})
	return doc, s, layout.Layout(doc, s, layout.Options{ViewportWidth: 800, ViewportHeight: 600})
}

// paintChanges change only what painting reads.
var paintChanges = map[string]func(*layout.Style){
	"mixed":    func(st *layout.Style) { st.Color = color.NRGBA{R: 255, A: 255} }, // inherited by its anonymous blocks
	"split":    func(st *layout.Style) { st.BgColor = color.NRGBA{G: 255, A: 255} },
	"td":       func(st *layout.Style) { st.BgColor = color.NRGBA{B: 255, A: 255} },
	"anontbl":  func(st *layout.Style) { st.Color = color.NRGBA{R: 1, A: 255} }, // anonymous table parts
	"li1":      func(st *layout.Style) { st.Color = color.NRGBA{R: 2, A: 255} }, // an inside marker
	"li2":      func(st *layout.Style) { st.Color = color.NRGBA{R: 3, A: 255} }, // an outside marker
	"legacy":   func(st *layout.Style) { st.Color = color.NRGBA{R: 4, A: 255} }, // an anonymous -webkit-box item
	"item1":    func(st *layout.Style) { st.Outline = layout.Outline{Width: 2, Style: layout.BorderSolid} },
	"clip":     func(st *layout.Style) { st.Color = color.NRGBA{R: 5, A: 255} }, // the ellipsis
	"abs":      func(st *layout.Style) { st.Transform = &layout.Transform{A: 2, D: 2}; st.Opacity = 0.5 },
	"contents": func(st *layout.Style) { st.Color = color.NRGBA{R: 6, A: 255} }, // its text, without a box
	"sticky":   func(st *layout.Style) { st.BoxShadow = []layout.Shadow{{X: 1, Y: 1, Color: color.NRGBA{A: 255}}} },
	"fi":       func(st *layout.Style) { st.Visibility = layout.Hidden; st.ZIndex = 3 },
}

// boxes lists t's boxes in tree order.
func boxes(t *layout.Tree) []*layout.Box {
	var out []*layout.Box
	t.Root.Walk(func(b *layout.Box) bool {
		out = append(out, b)
		return true
	})
	return out
}

// TestRestylePaintOnly checks that a tree restyled with changes painting
// reads is the tree a layout with the new styles makes, that only the
// boxes whose styles changed have new style pointers, and that the old
// tree stays as it was.
func TestRestylePaintOnly(t *testing.T) {
	doc, s, t1 := restyleBase(t)
	if t1.Restyle(s) != t1 {
		t.Fatal("Restyle with the same styles made a new tree")
	}
	before := boxes(t1)
	oldStyles := make([]*layout.Style, len(before))
	for i, b := range before {
		oldStyles[i] = b.Style
	}
	oldGeom, oldList := t1.Geometry(), len(t1.DisplayList())

	s2 := s.with(doc, paintChanges)
	t2 := t1.Restyle(s2)
	if t2 == nil || t2 == t1 {
		t.Fatalf("Restyle = %p (old tree %p), want a new tree", t2, t1)
	}
	fresh := layout.Layout(doc, s2, layout.Options{ViewportWidth: 800, ViewportHeight: 600})
	if g, w := t2.Geometry(), fresh.Geometry(); g != w {
		t.Errorf("restyled geometry differs from a new layout's:\n%s", firstDiff(g, w))
	}
	after, want := boxes(t2), boxes(fresh)
	if len(after) != len(before) || len(after) != len(want) {
		t.Fatalf("boxes: %d restyled, %d before, %d laid out", len(after), len(before), len(want))
	}
	changed := 0
	for i, b := range after {
		if b == before[i] {
			t.Fatalf("box %d is shared with the old tree", i)
		}
		if !b.Style.Equal(want[i].Style) {
			t.Errorf("box %d (%s): style differs from a new layout's", i, describe(b))
		}
		if same := b.Style == oldStyles[i]; same != b.Style.Equal(oldStyles[i]) {
			t.Errorf("box %d (%s): kept its style pointer = %v, but its style changed = %v", i, describe(b), same, !same)
		}
		if b.Style != oldStyles[i] {
			changed++
		}
		if b.Marker != nil && !b.Marker.Style.Equal(want[i].Marker.Style) {
			t.Errorf("box %d (%s): marker style differs", i, describe(b))
		}
		for j, f := range b.Frags {
			if c := want[i].Frags[j].Cut; (f.Cut == nil) != (c == nil) || c != nil && *f.Cut != *c {
				t.Errorf("box %d (%s): fragment %d is cut otherwise", i, describe(b), j)
			}
		}
		for j, l := range b.Lines {
			if m := want[i].Lines[j].Mark; (l.Mark == nil) != (m == nil) || m != nil && *l.Mark != *m {
				t.Errorf("box %d (%s): line %d has another ellipsis", i, describe(b), j)
			}
		}
		if p := b.Parent; p != nil && !containsBox(p.Children, b) {
			t.Fatalf("box %d: not among its parent's children", i)
		}
		if c := b.Container(); c != nil && !isAncestor(c, b) {
			t.Errorf("box %d (%s): its container is not its ancestor in the copy", i, describe(b))
		}
		if c := b.Continuation(); c != nil && !containsBox(after, c) {
			t.Errorf("box %d (%s): its continuation is not in the copy", i, describe(b))
		}
		if n := b.Node; n != nil && t2.Box(n) != nil && !containsBox(after, t2.Box(n)) {
			t.Errorf("box %d: Tree.Box(%s) is not in the copy", i, n.Data)
		}
	}
	// the anonymous boxes and markers that inherit a changed color, the
	// text runs, the restyled elements' boxes
	if changed < 2*len(paintChanges) {
		t.Errorf("%d boxes changed style, want at least %d", changed, 2*len(paintChanges))
	}
	l2, lw := t2.DisplayList(), fresh.DisplayList()
	if len(l2) != len(lw) {
		t.Fatalf("display list: %d items, want %d", len(l2), len(lw))
	}
	for i := range l2 {
		a, b := l2[i], lw[i]
		if a.Kind != b.Kind || a.Frag != b.Frag || a.Clip != b.Clip || a.Clipped != b.Clipped || a.Opacity != b.Opacity ||
			a.Xform != b.Xform || describe(a.Box) != describe(b.Box) || !a.Box.Style.Equal(b.Box.Style) {
			t.Errorf("display item %d: %+v, want %+v", i, a, b)
		}
	}
	// the old tree is as it was
	for i, b := range boxes(t1) {
		if b != before[i] || b.Style != oldStyles[i] {
			t.Fatalf("old tree box %d changed", i)
		}
	}
	if g := t1.Geometry(); g != oldGeom || len(t1.DisplayList()) != oldList {
		t.Errorf("old tree changed:\n%s", firstDiff(g, oldGeom))
	}
	// scrolling moves the copy's sticky box, not the old tree's
	t2.Scroll(0, 300)
	if g := t1.Geometry(); g != oldGeom {
		t.Errorf("scrolling the copy changed the old tree:\n%s", firstDiff(g, oldGeom))
	}
	fresh.Scroll(0, 300)
	if g, w := t2.Geometry(), fresh.Geometry(); g != w {
		t.Errorf("scrolled copy differs from a scrolled new layout:\n%s", firstDiff(g, w))
	}
	// a restyle of the copy restyles from its styles
	if t3 := t2.Restyle(s2); t3 != t2 {
		t.Error("restyling the copy with its own styles made a new tree")
	}
	if t3 := t2.Restyle(s); t3 == nil || t3.Geometry() != t2.Geometry() {
		t.Error("restyling the copy back failed")
	} else {
		// (the styles layout derives, of anonymous boxes, markers and
		// -webkit-box items, are made anew)
		for i, b := range boxes(t3) {
			if !b.Style.Equal(oldStyles[i]) {
				t.Errorf("box %d (%s): restyled back, it has not its first style", i, describe(b))
			}
		}
	}
}

// TestRestyleLayoutChanges checks that Restyle refuses style changes
// layout reads.
func TestRestyleLayoutChanges(t *testing.T) {
	doc, s, t1 := restyleBase(t)
	for name, change := range map[string]map[string]func(*layout.Style){
		"width":        {"mixed": func(st *layout.Style) { st.Width = layout.Px(250) }},
		"font size":    {"split": func(st *layout.Style) { st.FontSize = 20 }},
		"padding":      {"td": func(st *layout.Style) { st.Padding[0] = layout.Px(3) }},
		"display":      {"fi": func(st *layout.Style) { st.Display = layout.DisplayBlock }},
		"position":     {"sticky": func(st *layout.Style) { st.Position = layout.PositionRelative }},
		"no transform": {"abs": func(st *layout.Style) { st.Transform = nil }},
		"transform":    {"rel": func(st *layout.Style) { st.Transform = &layout.Transform{A: 1, D: 1} }},
		"inherited":    {"legacy": func(st *layout.Style) { st.LineHeight = 30 }}, // its anonymous item's
		"list style":   {"li2": func(st *layout.Style) { st.ListStyleType = "square" }},
		"flex":         {"item1": func(st *layout.Style) { st.BoxFlex = 2 }},
		"contents":     {"contents": func(st *layout.Style) { st.LetterSpacing = 1 }},
	} {
		if t2 := t1.Restyle(s.with(doc, change)); t2 != nil {
			t.Errorf("%s: Restyle made a tree, want nil", name)
		}
	}
	// no style at all
	gone := &overStyler{base: s, over: map[*html.Node]*layout.Style{layouttest.Find(doc, "td"): nil}}
	if t1.Restyle(gone) != nil {
		t.Error("an element without a style: Restyle made a tree")
	}
}

// TestRestyleContentsRoot checks a root element with display: contents,
// whose box has a style of its own.
func TestRestyleContentsRoot(t *testing.T) {
	doc, ts := layouttest.Parse(`<!DOCTYPE html><html style="display: contents"><body style="margin: 0">text</body></html>`)
	s := &overStyler{base: ts}
	t1 := layout.Layout(doc, s, layout.Options{ViewportWidth: 300, ViewportHeight: 200})
	if t1.Restyle(s) != t1 {
		t.Fatal("Restyle with the same styles made a new tree")
	}
	root := doc.LastChild
	s2 := s.with(doc, nil)
	cp := *ts.Style(root)
	cp.Color = color.NRGBA{R: 255, A: 255}
	s2.over[root] = &cp
	t2 := t1.Restyle(s2)
	if t2 == nil || t2 == t1 {
		t.Fatal("no restyled tree")
	}
	if t2.Root.Style.Display != layout.DisplayBlock || t2.Root.Style.Color != cp.Color {
		t.Errorf("root style: display %v color %v", t2.Root.Style.Display, t2.Root.Style.Color)
	}
	if g, w := t2.Geometry(), layout.Layout(doc, s2, layout.Options{ViewportWidth: 300, ViewportHeight: 200}).Geometry(); g != w {
		t.Errorf("restyled geometry differs:\n%s", firstDiff(g, w))
	}
}

func describe(b *layout.Box) string {
	s := b.Kind()
	if b.Node != nil {
		s += " " + b.Node.Data
		if id := attrOf(b.Node, "id"); id != "" {
			s += "#" + id
		}
	}
	if b.Pseudo != "" {
		s += "::" + b.Pseudo
	}
	if b.Anonymous() {
		s += " (anonymous)"
	}
	return s
}

func attrOf(n *html.Node, k string) string {
	for _, a := range n.Attr {
		if a.Key == k {
			return a.Val
		}
	}
	return ""
}

func containsBox(list []*layout.Box, b *layout.Box) bool {
	for _, x := range list {
		if x == b {
			return true
		}
	}
	return false
}

func isAncestor(a, b *layout.Box) bool {
	for p := b.Parent; p != nil; p = p.Parent {
		if p == a {
			return true
		}
	}
	return false
}

func firstDiff(a, b string) string {
	la, lb := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := 0; i < len(la) && i < len(lb); i++ {
		if la[i] != lb[i] {
			return fmt.Sprintf("line %d:\n got  %s\n want %s", i+1, la[i], lb[i])
		}
	}
	return fmt.Sprintf("lengths %d and %d", len(la), len(lb))
}
