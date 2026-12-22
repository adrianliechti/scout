package layout_test

import (
	"image/color"
	"math"
	"testing"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/layouttest"
)

// Fieldsets and their rendered legends (HTML §15.3.13), with Chromium's
// values. The test styler has no fieldset rules: fieldsetUA is Chrome's
// UA style sheet's, in physical properties (0.35em in LayoutUnits).
const fieldsetUA = `<style>body{margin:0;font-family:Arial;font-size:16px} fieldset{margin:0 2px;border:2px groove #c0c0c0;padding:5.59375px 12px 10px;min-width:min-content} legend{padding:0 2px} .v{writing-mode:vertical-rl;margin:2px 0;padding:12px 5.59375px 12px 10px;min-width:auto;min-height:min-content} .vl{writing-mode:vertical-lr;margin:2px 0;padding:12px 10px 12px 5.59375px;min-width:auto;min-height:min-content} .v legend,.vl legend{padding:2px 0}</style>`

// The rendered legend is shrink-wrapped at the fieldset's padding-inline-start,
// its border box centred on the block-start border or, when taller, at the
// fieldset's edge; its block-end margin and the rest of its height push
// the content down (Chromium's values).
func TestFieldsetLegendPlacement(t *testing.T) {
	d := lay(t, fieldsetUA+`<fieldset id=f1><legend id=l1>Legend text</legend><div id=c1>content</div></fieldset>
	<fieldset id=f2 style="border-width:30px"><legend id=l2 style="font-size:10px;margin:5px 0 3px">Small</legend><div id=c2>content</div></fieldset>
	<fieldset id=f3><legend id=l3 style="padding:10px;margin:5px 7px;border:1px solid red">Boxed</legend><div id=c3>content</div></fieldset>
	<fieldset id=f4 style="border-width:10px 20px 30px 40px;padding:3px 5px 7px 9px"><legend id=l4 style="margin:1px 2px 3px 4px;padding:0 6px">Mixed</legend><div id=c4>content</div></fieldset>
	<fieldset id=f5>text before<legend id=l5>Late</legend><div id=c5>content</div></fieldset>
	<fieldset id=f6 style="border:none"><legend id=l6>No border</legend><div id=c6>content</div></fieldset>
	<fieldset id=f7><legend id=l7></legend></fieldset>`)
	d.rect("f1", 2, 0, 796, 53.5938)
	d.rect("l1", 16, 0, 87.625, 18)
	d.rect("c1", 16, 23.5938, 768, 18)
	d.rect("f2", 2, 53.5938, 796, 93.5938)
	d.rect("l2", 44, 63.0938, 29.0156, 11)
	d.rect("c2", 44, 89.1875, 712, 18)
	d.rect("f3", 2, 147.1875, 796, 80.5938)
	d.rect("l3", 23, 147.1875, 67.375, 40)
	d.rect("c3", 16, 197.7813, 768, 18)
	d.rect("f4", 2, 227.7813, 796, 79)
	d.rect("l4", 55, 227.7813, 54.6875, 18)
	d.rect("c4", 51, 251.7813, 722, 18)
	d.rect("f5", 2, 306.7813, 796, 71.5938)
	d.rect("l5", 16, 306.7813, 35.1406, 18)
	d.rect("c5", 16, 348.375, 768, 18)
	d.rect("f6", 2, 378.375, 796, 51.5938)
	d.rect("l6", 14, 378.375, 75.1563, 18)
	d.rect("c6", 14, 401.9688, 772, 18)
	d.rect("f7", 2, 429.9688, 796, 19.5938)
	d.rect("l7", 16, 430.9688, 4, 0)
}

// A legend is placed in the inline axis by its auto margins, else by its
// text-align of left, right or center (inherited too; start, end and the
// -webkit- values leave it at the start), an end margin offsetting the
// alignment as in Chrome, from the fieldset's inline start: the right
// when it is right to left, whatever the legend's direction.
func TestFieldsetLegendInline(t *testing.T) {
	d := lay(t, fieldsetUA+`<fieldset id=f1 style="width:300px"><legend id=l1 style="text-align:center">Center</legend></fieldset>
	<fieldset id=f2 style="width:300px"><legend id=l2 style="text-align:right">Right</legend></fieldset>
	<fieldset id=f3 style="width:300px;text-align:center"><legend id=l3>Inherited</legend></fieldset>
	<fieldset id=f4 style="width:300px"><legend id=l4 style="margin-left:auto">ML auto</legend></fieldset>
	<fieldset id=f5 style="width:300px"><legend id=l5 style="margin:0 auto">M auto</legend></fieldset>
	<fieldset id=f6 style="width:300px"><legend id=l6 style="margin-right:auto;text-align:right">MR auto</legend></fieldset>
	<fieldset id=f7 style="width:300px"><legend id=l7 style="margin-left:20px;margin-right:30px;text-align:right">Margins R</legend></fieldset>
	<fieldset id=f8 style="width:300px"><legend id=l8 style="margin-left:20px;margin-right:30px;text-align:center">Margins C</legend></fieldset>
	<fieldset id=f9 style="width:300px;direction:rtl"><legend id=l9>RTL</legend><div id=c9>content</div></fieldset>
	<fieldset id=f10 style="width:300px;direction:rtl"><legend id=l10 style="text-align:left">RTL left</legend></fieldset>
	<fieldset id=f11 style="width:300px;direction:rtl"><legend id=l11 style="direction:ltr">ltr legend</legend></fieldset>
	<fieldset id=f12 style="width:300px"><legend id=l12 style="text-align:end">End</legend></fieldset>
	<fieldset id=f13 style="width:300px"><legend id=l13 style="margin-left:-10px">Neg</legend></fieldset>`)
	d.rect("f1", 2, 0, 328, 35.5938)
	d.rect("l1", 139.9844, 0, 52.0313, 18)
	d.rect("f2", 2, 35.5938, 328, 35.5938)
	d.rect("l2", 274.6406, 35.5938, 41.3594, 18)
	d.rect("f3", 2, 71.1875, 328, 35.5938)
	d.rect("l3", 132.8594, 71.1875, 66.2656, 18)
	d.rect("f4", 2, 106.7813, 328, 35.5938)
	d.rect("l4", 254.7813, 106.7813, 61.2188, 18)
	d.rect("f5", 2, 142.375, 328, 35.5938)
	d.rect("l5", 139.5313, 142.375, 52.9219, 18)
	d.rect("f6", 2, 177.9688, 328, 35.5938)
	d.rect("l6", 16, 177.9688, 64.4688, 18)
	d.rect("f7", 2, 213.5625, 328, 35.5938)
	d.rect("l7", 229.0938, 213.5625, 76.9063, 18)
	d.rect("f8", 2, 249.1563, 328, 35.5938)
	d.rect("l8", 147.5469, 249.1563, 76.9063, 18)
	d.rect("f9", 2, 284.75, 328, 53.5938)
	d.rect("l9", 282.0625, 284.75, 33.9375, 18)
	d.rect("c9", 16, 308.3438, 300, 18)
	d.rect("f10", 2, 338.3438, 328, 35.5938)
	d.rect("l10", 16, 338.3438, 59.1406, 18)
	d.rect("f11", 2, 373.9375, 328, 35.5938)
	d.rect("l11", 246.1719, 373.9375, 69.8281, 18)
	d.rect("f12", 2, 409.5313, 328, 35.5938)
	d.rect("l12", 16, 409.5313, 32.4688, 18)
	d.rect("f13", 2, 445.125, 328, 35.5938)
	d.rect("l13", 6, 445.125, 33.3594, 18)
}

// Only the first legend that is neither floated nor absolutely positioned
// is rendered on the border: the others are content (a second legend an
// ordinary block). The content box is the containing block of the
// content's positioned boxes when the fieldset would be.
func TestFieldsetOtherLegends(t *testing.T) {
	d := lay(t, fieldsetUA+`<fieldset id=f1><legend id=l1 style="display:none">None</legend><div id=c1>content</div></fieldset>
	<fieldset id=f2><legend id=l2 style="float:left">Float</legend><div id=c2>content</div></fieldset>
	<fieldset id=f3><legend id=l3 style="position:absolute">Abs</legend><div id=c3>content</div></fieldset>
	<fieldset id=f4><legend id=l4>First</legend><legend id=l5>Second</legend><div id=c4>content</div></fieldset>
	<fieldset id=f5><legend id=l6 style="float:right">Float</legend><legend id=l7>Real</legend><div id=c5>content</div></fieldset>
	<fieldset id=f6 style="position:relative"><legend id=l8>Pos</legend><div id=c6 style="position:absolute;top:0;left:0">abs</div></fieldset>`)
	d.rect("f1", 2, 0, 796, 37.5938)
	d.rect("l1", 0, 0, 0, 0)
	d.rect("c1", 16, 7.5938, 768, 18)
	d.rect("f2", 2, 37.5938, 796, 37.5938)
	d.rect("l2", 16, 45.1875, 39.5781, 18)
	d.rect("c2", 16, 45.1875, 768, 18)
	d.rect("f3", 2, 75.1875, 796, 37.5938)
	d.rect("l3", 16, 82.7813, 31.5781, 18)
	d.rect("c3", 16, 82.7813, 768, 18)
	d.rect("f4", 2, 112.7813, 796, 71.5938)
	d.rect("l4", 16, 112.7813, 35.1094, 18)
	d.rect("l5", 16, 136.375, 768, 18)
	d.rect("c4", 16, 154.375, 768, 18)
	d.rect("f5", 2, 184.375, 796, 53.5938)
	d.rect("l6", 744.4219, 207.9688, 39.5781, 18)
	d.rect("l7", 16, 184.375, 36.9063, 18)
	d.rect("c5", 16, 207.9688, 768, 18)
	d.rect("f6", 2, 237.9688, 796, 35.5938)
	d.rect("l8", 16, 237.9688, 31.5781, 18)
	d.rect("c6", 4, 255.9688, 25.7969, 18)
}

// What the legend adds to the block-start border counts against a
// definite, minimum or maximum block size; the content box fills a
// definite one. A fieldset's min-content and max-content widths are the
// wider of its legend's and its content's (min-inline-size: min-content
// keeps it at least the legend's).
func TestFieldsetSizes(t *testing.T) {
	d := lay(t, fieldsetUA+`<fieldset id=f1 style="height:100px"><legend id=l1 style="font-size:40px">Big</legend><div id=c1>content</div></fieldset>
	<fieldset id=f2 style="height:100px;box-sizing:border-box"><legend id=l2 style="font-size:40px">Big</legend><div id=c2>content</div></fieldset>
	<fieldset id=f3 style="min-height:100px"><legend id=l3 style="font-size:40px">Big</legend><div id=c3>content</div></fieldset>
	<fieldset id=f4 style="max-height:30px"><legend id=l4 style="font-size:40px">Big</legend><div id=c4>content</div></fieldset>
	<fieldset id=f5 style="display:inline-block"><legend id=l5>A rather long legend text here</legend><div id=c5>short</div></fieldset>
	<div style="width:100px"><fieldset id=f6><legend id=l6>Supercalifragilistic</legend><div id=c6>content</div></fieldset></div>
	<fieldset id=f7 style="width:50px"><legend id=l7>Supercalifragilistic and more</legend></fieldset>
	<fieldset id=f8 style="width:200px"><legend id=l8 style="width:100%">Full</legend></fieldset>
	<div style="display:flex;height:150px"><fieldset id=f9><legend id=l9>Flex item</legend><div id=c9>content</div></fieldset></div>`)
	d.rect("f1", 2, 0, 796, 119.5938)
	d.rect("l1", 16, 0, 61.8125, 45)
	d.rect("c1", 16, 50.5938, 768, 18)
	d.rect("f2", 2, 119.5938, 796, 100)
	d.rect("l2", 16, 119.5938, 61.8125, 45)
	d.rect("c2", 16, 170.1875, 768, 18)
	d.rect("f3", 2, 219.5938, 796, 119.5938)
	d.rect("l3", 16, 219.5938, 61.8125, 45)
	d.rect("c3", 16, 270.1875, 768, 18)
	d.rect("f4", 2, 339.1875, 796, 62.5938)
	d.rect("l4", 16, 339.1875, 61.8125, 45)
	d.rect("c4", 16, 389.7813, 768, 18)
	d.rect("f5", 2, 401.7813, 241.9219, 53.5938)
	d.rect("l5", 16, 401.7813, 213.9219, 18)
	d.rect("c5", 16, 425.375, 213.9219, 18)
	d.rect("f6", 2, 455.375, 160.9375, 53.5938)
	d.rect("l6", 16, 455.375, 132.9375, 18)
	d.rect("c6", 16, 478.9688, 132.9375, 18)
	d.rect("f7", 2, 508.9688, 160.9375, 53.5938)
	d.rect("l7", 16, 508.9688, 132.9375, 36)
	d.rect("f8", 2, 562.5625, 228, 35.5938)
	d.rect("l8", 16, 562.5625, 204, 18)
	d.rect("f9", 2, 598.1563, 96.9063, 150)
	d.rect("l9", 16, 598.1563, 68.9063, 18)
	d.rect("c9", 16, 621.75, 68.9063, 18)
}

// The content box takes the fieldset's flex or grid layout, overflow and
// padding (percentages of the fieldset's containing block), and is an
// independent formatting context: margins don't collapse through it.
func TestFieldsetContent(t *testing.T) {
	d := lay(t, fieldsetUA+`<fieldset id=f1 style="display:flex;column-gap:10px"><legend id=l1>Flex</legend><div id=c1>A</div><div id=d1>B</div></fieldset>
	<fieldset id=f2 style="display:grid;grid-template-columns:100px 100px"><legend id=l2>Grid</legend><div id=c2>A</div><div id=d2>B</div><div id=e2>C</div></fieldset>
	<fieldset id=f3 style="height:80px;overflow:auto"><legend id=l3>Scroll</legend><div id=c3 style="height:200px">tall</div></fieldset>
	<div style="width:400px"><fieldset id=f4 style="padding:5% 10%"><legend id=l4>Pct</legend><div id=c4>content</div></fieldset></div>
	<p id=p0 style="margin:0">before</p><fieldset id=f5 style="margin:20px 2px"><legend id=l5>Margin</legend><div id=c5 style="margin-top:30px">content</div></fieldset>`)
	d.rect("f1", 2, 0, 796, 53.5938)
	d.rect("l1", 16, 0, 34.2344, 18)
	d.rect("c1", 16, 23.5938, 10.6719, 18)
	d.rect("d1", 36.6719, 23.5938, 10.6719, 18)
	d.rect("f2", 2, 53.5938, 796, 71.5938)
	d.rect("l2", 16, 53.5938, 34.2344, 18)
	d.rect("c2", 16, 77.1875, 100, 18)
	d.rect("d2", 116, 77.1875, 100, 18)
	d.rect("e2", 16, 95.1875, 100, 18)
	d.rect("f3", 2, 125.1875, 796, 99.5938)
	d.rect("l3", 16, 125.1875, 44.0156, 18)
	d.rect("c3", 16, 148.7813, 768, 200)
	d.rect("f4", 2, 224.7813, 396, 78)
	d.rect("l4", 44, 224.7813, 27.125, 18)
	d.rect("c4", 44, 262.7813, 312, 18)
	d.rect("p0", 0, 302.7813, 800, 18)
	d.rect("f5", 2, 340.7813, 796, 83.5938)
	d.rect("l5", 16, 340.7813, 52.9063, 18)
	d.rect("c5", 16, 394.375, 768, 18)
}

// In vertical writing modes the legend is on the block-start border (the
// right in vertical-rl, the left in vertical-lr) at the inline start (the
// bottom when right to left); a legend in another writing mode is an
// orthogonal flow.
func TestFieldsetVertical(t *testing.T) {
	d := lay(t, fieldsetUA+`<fieldset id=f1 class=v><legend id=l1>Legend text</legend><div id=c1>content</div></fieldset>
	<fieldset id=f2 class=vl><legend id=l2>Legend</legend><div id=c2>content</div></fieldset>
	<fieldset id=f3 class=v style="direction:rtl"><legend id=l3>RTL</legend><div id=c3>content</div></fieldset>
	<fieldset id=f4><legend id=l4 style="writing-mode:vertical-rl;padding:2px 0">Vert</legend><div id=c4>content</div></fieldset>
	<fieldset id=f5 class=v><legend id=l5 style="writing-mode:horizontal-tb;padding:0 2px">Horiz</legend><div id=c5>content</div></fieldset>
	<fieldset id=f6 class=v style="border-width:2px 20px 2px 2px"><legend id=l6 style="font-size:10px">Short</legend><div id=c6>content</div></fieldset>`)
	d.rect("f1", 0, 2, 53.5938, 115.625)
	d.rect("l1", 35.5938, 16, 18, 87.625)
	d.rect("c1", 12, 16, 18, 87.625)
	d.rect("f2", 0, 119.625, 53.5938, 85.3906)
	d.rect("l2", 0, 133.625, 18, 57.3906)
	d.rect("c2", 23.5938, 133.625, 18, 57.3906)
	d.rect("f3", 0, 207.0156, 53.5938, 80.4844)
	d.rect("l3", 35.5938, 239.5625, 18, 33.9375)
	d.rect("c3", 12, 221.0156, 18, 52.4844)
	d.rect("f4", 2, 289.5, 796, 68.0625)
	d.rect("l4", 16, 289.5, 18, 32.4688)
	d.rect("c4", 16, 327.5625, 768, 18)
	d.rect("f5", 0, 359.5625, 76.9375, 80.4844)
	d.rect("l5", 35.5938, 373.5625, 41.3438, 18)
	d.rect("c5", 12, 373.5625, 18, 52.4844)
	d.rect("f6", 0, 442.0469, 55.5938, 80.4844)
	d.rect("l6", 40.0938, 456.0469, 11, 27.9063)
	d.rect("c6", 12, 456.0469, 18, 52.4844)
}

// A fieldset's content box scrolls (ScrollBox): its scrollable overflow
// is below the legend, with the fieldset's padding.
func TestFieldsetScrollBox(t *testing.T) {
	d := lay(t, fieldsetUA+`<fieldset id=f style="height:80px;overflow:auto"><legend>Scroll</legend><div style="height:200px">tall</div></fieldset>
	<fieldset id=g><legend style="font-size:40px">Big</legend>content</fieldset>`)
	f := d.box("f")
	if f.IsScrollContainer() {
		t.Errorf("the fieldset's box scrolls: its content box should")
	}
	c := f.ScrollBox()
	if c == f || !c.IsScrollContainer() || c.ScrollNode() != f.Node {
		t.Fatalf("ScrollBox = %v, a scroll container of the fieldset", c)
	}
	d.eq("client height", c.PaddingBox().H, 99.59375-18-2)
	d.eq("scroll height", c.ScrollH, 215.59375) // (Chrome: 216)
	d.eq("scroll width", c.ScrollW, 792)
	g := d.box("g").ScrollBox()
	d.eq("g scroll height", g.ScrollH, 33.59375) // (Chrome: 34)
}

// The border is painted from the legend's middle when it is taller than
// the border, and not behind it (Chrome's FieldsetPainter).
func TestFieldsetLegendGap(t *testing.T) {
	d := lay(t, fieldsetUA+`<fieldset id=f><legend>Legend text</legend>content</fieldset>
	<fieldset id=g style="border-width:30px"><legend style="font-size:10px">Small</legend>content</fieldset>
	<fieldset id=h class=v><legend>Legend text</legend>content</fieldset>
	<fieldset id=i class=vl><legend>Legend</legend>content</fieldset>
	<fieldset id=j><legend id=jl style="position:relative;left:30px">Moved</legend>content</fieldset>
	<fieldset id=k>no legend</fieldset>`)
	check := func(id string, wantInset [4]float64, want layout.Rect) {
		t.Helper()
		inset, gap, ok := d.box(id).LegendGap()
		if !ok {
			t.Fatalf("#%s has no legend gap", id)
		}
		for i := range inset {
			d.eq(id+" inset", inset[i], wantInset[i])
		}
		if math.Abs(gap.X-want.X) > 0.01 || math.Abs(gap.Y-want.Y) > 0.01 || math.Abs(gap.W-want.W) > 0.01 || math.Abs(gap.H-want.H) > 0.01 {
			t.Errorf("#%s gap = %v, want %v", id, gap, want)
		}
	}
	f := d.find("f")
	check("f", [4]float64{layout.Top: 8}, layout.Rect{X: 16, Y: f.Y, W: 87.625, H: 18})
	g := d.find("g")
	check("g", [4]float64{}, layout.Rect{X: 44, Y: g.Y, W: 29.015625, H: 30})
	h := d.find("h")
	check("h", [4]float64{layout.Right: 8}, layout.Rect{X: h.Right() - 18, Y: h.Y + 14, W: 18, H: 87.625})
	i := d.find("i")
	check("i", [4]float64{layout.Left: 8}, layout.Rect{X: 0, Y: i.Y + 14, W: 18, H: 57.390625})
	j := d.find("j")
	check("j", [4]float64{layout.Top: 8}, layout.Rect{X: 16, Y: j.Y, W: d.find("jl").W, H: 18}) // (not at 46)
	if _, _, ok := d.box("k").LegendGap(); ok {
		t.Errorf("a fieldset without a legend has a gap")
	}
}

// Laying a document out again keeps a fieldset's legend and content where
// a layout from scratch puts them, when its content changes and when the
// legend that is rendered changes.
func TestFieldsetRelayout(t *testing.T) {
	const src = fieldsetUA + `<fieldset id=f><legend id=a>First</legend><div id=x>content</div><legend id=b>Second</legend></fieldset>`
	root, s := layouttest.Parse(src)
	opt := layout.Options{ViewportWidth: 800, ViewportHeight: 600}
	tree := layout.Layout(root, s, opt)
	ids := []string{"f", "a", "x", "b"}
	rects := func(tree *layout.Tree) []layout.Rect {
		var out []layout.Rect
		for _, id := range ids {
			out = append(out, tree.BoundingRect(layouttest.Find(root, id)))
		}
		return out
	}
	want := rects(tree)
	// dirty: the changed node and its ancestors
	dirty := func(changed *html.Node) func(*html.Node) bool {
		return func(n *html.Node) bool {
			for c := changed; c != nil; c = c.Parent {
				if c == n {
					return true
				}
			}
			return false
		}
	}
	x := layouttest.Find(root, "x")
	x.FirstChild.Data = "other content"
	tree = layout.Relayout(tree, root, s, dirty(x.FirstChild), opt)
	if got := rects(tree); !equalRects(got, want) {
		t.Errorf("relayout = %v, want %v", got, want)
	}
	// the first legend goes: the second is rendered
	f, a := layouttest.Find(root, "f"), layouttest.Find(root, "a")
	f.RemoveChild(a)
	tree = layout.Relayout(tree, root, s, dirty(f), opt)
	fresh := layout.Layout(root, s, opt)
	ids = []string{"f", "x", "b"}
	if got, want := rects(tree), rects(fresh); !equalRects(got, want) {
		t.Errorf("relayout = %v, want %v", got, want)
	}
	if r := tree.BoundingRect(layouttest.Find(root, "b")); r.Y != 0 || r.W > 100 {
		t.Errorf("the second legend = %v, not rendered on the border", r)
	}
}

func equalRects(a, b []layout.Rect) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if math.Abs(a[i].X-b[i].X) > 0.001 || math.Abs(a[i].Y-b[i].Y) > 0.001 || math.Abs(a[i].W-b[i].W) > 0.001 || math.Abs(a[i].H-b[i].H) > 0.001 {
			return false
		}
	}
	return true
}

// Restyling a fieldset (Restyle, RestyleNodes) gives its box and its
// content box their styles made from its new one: a change of what
// painting reads keeps the layout, one of its padding or overflow (its
// content box's) doesn't.
func TestFieldsetRestyle(t *testing.T) {
	doc, ts := layouttest.Parse(fieldsetUA + `<fieldset id=f style="overflow:hidden"><legend id=l>Legend</legend>text <b>bold</b></fieldset>`)
	s := &overStyler{base: ts}
	opt := layout.Options{ViewportWidth: 800, ViewportHeight: 600}
	t1 := layout.Layout(doc, s, opt)
	if t1.Restyle(s) != t1 {
		t.Fatal("Restyle with the same styles made a new tree")
	}
	s2 := s.with(doc, map[string]func(*layout.Style){"f": func(st *layout.Style) {
		st.Color = color.NRGBA{R: 255, A: 255}
		st.BorderCol = [4]color.NRGBA{{B: 255, A: 255}, {B: 255, A: 255}, {B: 255, A: 255}, {B: 255, A: 255}}
	}})
	t2 := t1.Restyle(s2)
	if t2 == nil || t2 == t1 {
		t.Fatalf("Restyle = %p, want a new tree", t2)
	}
	fresh := layout.Layout(doc, s2, opt)
	if g, w := t2.Geometry(), fresh.Geometry(); g != w {
		t.Errorf("restyled geometry differs from a new layout's:\n%s", firstDiff(g, w))
	}
	f := t2.Box(layouttest.Find(doc, "f"))
	c := f.ScrollBox()
	if f.Style.BorderCol[0].B != 255 || c.Style.Color.R != 255 || c.Style.Padding != s2.Style(f.Node).Padding || f.IsScrollContainer() || !c.IsScrollContainer() {
		t.Errorf("restyled fieldset: border %v, content color %v, padding %v", f.Style.BorderCol[0], c.Style.Color, c.Style.Padding)
	}
	// the same in place
	t3 := layout.Layout(doc, s, opt).RestyleNodes(s2, []*html.Node{f.Node}, nil)
	if t3 == nil {
		t.Fatal("RestyleNodes = nil, want the tree restyled")
	}
	if g, w := t3.Geometry(), fresh.Geometry(); g != w {
		t.Errorf("geometry restyled in place differs from a new layout's:\n%s", firstDiff(g, w))
	}
	f3 := t3.Box(f.Node)
	if c3 := f3.ScrollBox(); f3.Style.BorderCol[0].B != 255 || c3.Style.Color.R != 255 || !c3.IsScrollContainer() || f3.IsScrollContainer() {
		t.Errorf("fieldset restyled in place: border %v, content color %v", f3.Style.BorderCol[0], c3.Style.Color)
	}
	for name, fn := range map[string]func(*layout.Style){
		"padding":  func(st *layout.Style) { st.Padding[0] = layout.Px(20) },
		"overflow": func(st *layout.Style) { st.OverflowX, st.OverflowY = layout.OverflowVisible, layout.OverflowVisible },
		"display":  func(st *layout.Style) { st.Display = layout.DisplayFlex },
	} {
		if t1.Restyle(s.with(doc, map[string]func(*layout.Style){"f": fn})) != nil {
			t.Errorf("%s: Restyle made a tree, want nil", name)
		}
	}
}

// Size containment sizes a fieldset as if it had neither legend nor
// content (Chromium's values).
func TestFieldsetContainedSize(t *testing.T) {
	d := lay(t, fieldsetUA+`<fieldset id=k style="contain:size;width:100px"><legend id=kl>Contained</legend>x</fieldset>`)
	d.rect("k", 2, 0, 128, 19.59375)
	d.rect("kl", 16, 0, 76.953125, 18)
}
