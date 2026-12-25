package layout

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/adrianliechti/scout/html"
)

// Diff describes the first difference between two layouts of a
// document, "" when there is none: in their box trees, the boxes'
// geometry, line boxes and fragments, their styles (by value), and which
// box is a node's. Tests and checks of incremental layouts (Relayout)
// against complete ones use it.
func Diff(a, b *Tree) string {
	a.UpdateScrollSizes()
	b.UpdateScrollSizes()
	if a == nil || b == nil {
		if a != b {
			return "one tree is nil"
		}
		return ""
	}
	if a.Width != b.Width || a.Height != b.Height {
		return fmt.Sprintf("document size %vx%v != %vx%v", a.Width, a.Height, b.Width, b.Height)
	}
	if (a.Root == nil) != (b.Root == nil) {
		return "one root is nil"
	}
	if a.Root != nil {
		if d := diffBox(a, b, a.Root, b.Root, boxName(a.Root)); d != "" {
			return d
		}
	}
	if len(a.boxes) != len(b.boxes) {
		var extra []string
		for n, x := range a.boxes {
			if _, ok := b.boxes[n]; !ok {
				extra = append(extra, nodeName(n)+" "+x.Kind())
			}
		}
		for n, x := range b.boxes {
			if _, ok := a.boxes[n]; !ok {
				extra = append(extra, "(other) "+nodeName(n)+" "+x.Kind())
			}
		}
		if len(extra) > 5 {
			extra = extra[:5]
		}
		return fmt.Sprintf("%d boxes of nodes != %d: %s", len(a.boxes), len(b.boxes), strings.Join(extra, ", "))
	}
	return ""
}

func diffBox(ta, tb *Tree, a, b *Box, path string) string {
	f := func(what string, x, y any) string {
		return fmt.Sprintf("%s: %s %v != %v", path, what, x, y)
	}
	switch {
	case a.kind != b.kind:
		return f("kind", a.Kind(), b.Kind())
	case a.Node != b.Node:
		return f("node", nodeName(a.Node), nodeName(b.Node))
	case a.Pseudo != b.Pseudo:
		return f("pseudo", a.Pseudo, b.Pseudo)
	case a.anonymous != b.anonymous || a.inlineLevel != b.inlineLevel || a.inlineFC != b.inlineFC || a.bfcRoot != b.bfcRoot:
		return f("flags (anonymous, inline-level, inline FC, BFC root)",
			[4]bool{a.anonymous, a.inlineLevel, a.inlineFC, a.bfcRoot}, [4]bool{b.anonymous, b.inlineLevel, b.inlineFC, b.bfcRoot})
	case a.styleMod != b.styleMod:
		return f("style mod", a.styleMod, b.styleMod)
	case !a.Style.Equal(b.Style):
		if a.Style == nil || b.Style == nil {
			return f("has style", a.Style != nil, b.Style != nil)
		}
		x, y := reflect.ValueOf(a.Style).Elem(), reflect.ValueOf(b.Style).Elem()
		for i := range x.NumField() {
			if !deepEqual(x.Field(i), y.Field(i)) {
				name := "style." + x.Type().Field(i).Name
				if x.Field(i).Type() == fontPtr {
					return f(name, x.Field(i).Pointer(), y.Field(i).Pointer())
				}
				return f(name, x.Field(i), y.Field(i))
			}
		}
	case a.Margin != b.Margin || a.Border != b.Border || a.Padding != b.Padding:
		return f("edges (margin, border, padding)", [3][4]float64{a.Margin, a.Border, a.Padding}, [3][4]float64{b.Margin, b.Border, b.Padding})
	case a.x != b.x || a.y != b.y || a.W != b.W || a.H != b.H:
		return f("box", Rect{a.x, a.y, a.W, a.H}, Rect{b.x, b.y, b.W, b.H})
	case a.ax != b.ax || a.ay != b.ay:
		return f("document position", [2]float64{a.ax, a.ay}, [2]float64{b.ax, b.ay})
	case a.ScrollW != b.ScrollW || a.ScrollH != b.ScrollH || a.scrollX != b.scrollX || a.scrollY != b.scrollY:
		return f("scroll", [4]float64{a.ScrollW, a.ScrollH, a.scrollX, a.scrollY}, [4]float64{b.ScrollW, b.ScrollH, b.scrollX, b.scrollY})
	case a.hasBaseline != b.hasBaseline || a.hasBaseline && a.baseline != b.baseline:
		// (without one, the value is left from earlier layouts)
		return f("baseline", a.baseline, b.baseline)
	case a.fixed != b.fixed || a.insets != b.insets:
		return f("fixed, insets", a.insets, b.insets)
	case a.textString() != b.textString():
		return f("text", a.textString(), b.textString())
	case len(a.Lines) != len(b.Lines):
		return f("lines", len(a.Lines), len(b.Lines))
	case len(a.Frags) != len(b.Frags):
		return f("fragments", len(a.Frags), len(b.Frags))
	case len(a.Children) != len(b.Children):
		return f("children", childNames(a), childNames(b))
	case (a.Marker == nil) != (b.Marker == nil):
		return f("marker", a.Marker != nil, b.Marker != nil)
	case (ta.boxes[a.Node] == a) != (tb.boxes[b.Node] == b) && a.Node != nil:
		return f("is the node's box", ta.boxes[a.Node] == a, tb.boxes[b.Node] == b)
	}
	for i := range a.Lines {
		x, y := a.Lines[i], b.Lines[i]
		if x.X != y.X || x.Y != y.Y || x.W != y.W || x.H != y.H || x.Baseline != y.Baseline ||
			(x.Mark == nil) != (y.Mark == nil) || x.Mark != nil && *x.Mark != *y.Mark {
			return f(fmt.Sprintf("line %d", i), x, y)
		}
	}
	for i := range a.Frags {
		x, y := a.Frags[i], b.Frags[i]
		if x.Rect != y.Rect || x.Line != y.Line || x.Baseline != y.Baseline || x.Text != y.Text || x.Start != y.Start ||
			x.End != y.End || x.First != y.First || x.Last != y.Last || (x.Cut == nil) != (y.Cut == nil) || x.Cut != nil && *x.Cut != *y.Cut || x.WordGap != y.WordGap {
			return f(fmt.Sprintf("fragment %d", i), x, y)
		}
	}
	if m, n := a.Marker, b.Marker; m != nil {
		if m.Text != n.Text || m.X != n.X || m.Y != n.Y || m.Bullet != n.Bullet || m.BulletR != n.BulletR {
			return f("marker", *m, *n)
		}
	}
	for i := range a.Children {
		if d := diffBox(ta, tb, a.Children[i], b.Children[i], path+">"+boxName(a.Children[i])+fmt.Sprintf("[%d]", i)); d != "" {
			return d
		}
	}
	return ""
}

func childNames(b *Box) string {
	var out []string
	for _, c := range b.Children {
		out = append(out, boxName(c))
	}
	return strings.Join(out, " ")
}

func boxName(b *Box) string {
	switch {
	case b.Pseudo != "":
		return "::" + b.Pseudo
	case b.anonymous:
		return "(anonymous " + b.Kind() + ")"
	case b.kind == kText:
		return "#text"
	}
	return nodeName(b.Node)
}

func nodeName(n *html.Node) string {
	if n == nil {
		return "(none)"
	}
	if n.Type == html.TextNode {
		s := n.Data
		if len(s) > 20 {
			s = s[:20]
		}
		return fmt.Sprintf("#text %q", s)
	}
	s := n.Data
	if id := attr(n, "id"); id != "" {
		s += "#" + id
	}
	if c := attr(n, "class"); c != "" {
		s += "." + strings.ReplaceAll(c, " ", ".")
	}
	return s
}
