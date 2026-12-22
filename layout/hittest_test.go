package layout_test

import (
	"testing"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/layouttest"
)

func hitID(t *layout.Tree, x, y float64) string {
	b := t.HitTest(x, y, 0, 0)
	for b != nil && (b.Node == nil || b.Node.Type != html.ElementNode) {
		b = b.Parent
	}
	if b == nil {
		return ""
	}
	for _, a := range b.Node.Attr {
		if a.Key == "id" {
			return a.Val
		}
	}
	return b.Node.Data
}

func TestHitTestOrder(t *testing.T) {
	root, s := layouttest.Parse(`<body style="margin:0">
<div id=a style="position:absolute;left:0;top:0;width:100px;height:100px;z-index:10"></div>
<div id=b style="position:fixed;left:50px;top:50px;width:100px;height:100px;z-index:20"></div>
<div id=neg style="position:absolute;left:200px;top:0;width:100px;height:100px;z-index:-1"></div>
<div id=flow style="margin-left:250px;width:100px;height:50px"></div>
<div id=p1 style="position:relative;width:400px;height:30px;margin-top:100px"><span id=lbl1>label one</span></div>
<div id=ov style="position:absolute;left:0;top:150px;width:60px;height:60px"></div>
<div id=p2 style="position:relative;width:400px;height:30px"><span id=lbl2>label two</span></div>
<div id=hid style="visibility:hidden;width:50px;height:20px"></div>
<div id=pe style="pointer-events:none;position:absolute;left:500px;top:0;width:50px;height:50px"></div>
<div id=clip style="overflow:hidden;width:50px;height:20px"><div id=inner style="width:300px;height:20px"></div></div>
</body>`)
	tree := layout.Layout(root, s, layout.Options{ViewportWidth: 800, ViewportHeight: 600})
	cases := []struct {
		x, y float64
		want string
	}{
		{10, 10, "a"},
		{60, 60, "b"}, // fixed z 20 over abs z 10
		{120, 120, "b"},
		{210, 10, "body"}, // negative z under the body's flow? body has no background: the root canvas
		{260, 10, "flow"}, // in-flow block over the negative z box
		{10, 160, "ov"},   // abs over the earlier relative parent's label
		{510, 10, "body"}, // pointer-events none
	}
	for _, c := range cases {
		got := hitID(tree, c.x, c.y)
		if c.want == "body" && (got == "body" || got == "html") {
			continue
		}
		if got != c.want {
			t.Errorf("hit(%v,%v) = %q, want %q", c.x, c.y, got, c.want)
		}
	}
	// the label of the later relative parent paints over the abs box
	l2 := tree.BoundingRect(layouttest.Find(root, "lbl2"))
	if got := hitID(tree, l2.X+5, l2.Y+5); got != "lbl2" {
		t.Errorf("label two: %q (rect %v)", got, l2)
	}
	in := tree.BoundingRect(layouttest.Find(root, "inner"))
	if got := hitID(tree, in.X+100, in.Y+5); got == "inner" {
		t.Errorf("hit through overflow clip")
	}
	if got := hitID(tree, in.X+10, in.Y+5); got != "inner" {
		t.Errorf("inner: %q", got)
	}
}
