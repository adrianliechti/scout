package layout_test

import (
	"math"
	"testing"

	"github.com/adrianliechti/scout/layout"
	"github.com/adrianliechti/scout/layout/layouttest"
)

type doc struct {
	t    *testing.T
	tree *layout.Tree
	find func(string) layout.Rect
	box  func(string) *layout.Box
}

func lay(t *testing.T, src string) *doc {
	t.Helper()
	root, s := layouttest.Parse(src)
	tree := layout.Layout(root, s, layout.Options{ViewportWidth: 800, ViewportHeight: 600})
	d := &doc{t: t, tree: tree}
	d.box = func(id string) *layout.Box {
		n := layouttest.Find(root, id)
		if n == nil {
			t.Fatalf("no #%s", id)
		}
		return tree.Box(n)
	}
	d.find = func(id string) layout.Rect {
		n := layouttest.Find(root, id)
		if n == nil {
			t.Fatalf("no #%s", id)
		}
		return tree.BoundingRect(n)
	}
	return d
}

func (d *doc) eq(what string, got, want float64) {
	d.t.Helper()
	if math.Abs(got-want) > 0.01 {
		d.t.Errorf("%s = %v, want %v", what, got, want)
	}
}

func (d *doc) rect(id string, x, y, w, h float64) {
	d.t.Helper()
	r := d.find(id)
	if math.Abs(r.X-x) > 0.01 || math.Abs(r.Y-y) > 0.01 || math.Abs(r.W-w) > 0.01 || math.Abs(r.H-h) > 0.01 {
		d.t.Errorf("#%s = %v, want {%v %v %v %v}", id, r, x, y, w, h)
	}
}

const sans = `<style>body { margin: 0; font-family: Arial; font-size: 16px }</style>`

func TestBlockWidths(t *testing.T) {
	d := lay(t, sans+`<div id=a style="width:600px">
		<div id=content style="width:100px;height:40px;padding:5px 6px"></div>
		<div id=border style="box-sizing:border-box;width:100px;height:40px;padding:5px 6px"></div>
		<div id=fill style="padding:0 30px"><div id=fillc style="height:10px"></div></div>
		<div id=center style="width:200px;margin:0 auto;height:10px"></div>
		<div id=pct style="width:50%;height:0;padding-bottom:25%"></div>
		<div id=max style="width:300px;max-width:100px;padding:0 10px;height:10px"></div>
		<div id=min style="box-sizing:border-box;width:10px;min-width:100px;padding:0 10px;height:10px"></div>
	</div>`)
	d.rect("content", 0, 0, 112, 50)
	d.rect("border", 0, 50, 100, 40)
	d.rect("fill", 0, 90, 600, 10)
	d.rect("fillc", 30, 90, 540, 10)
	d.rect("center", 200, 100, 200, 10)
	d.rect("pct", 0, 110, 300, 150)
	d.rect("max", 0, 260, 120, 10)
	d.rect("min", 0, 270, 100, 10)
}

func TestMarginCollapse(t *testing.T) {
	d := lay(t, sans+`<div id=outer style="margin-top:10px">
		<div id=first style="margin-top:30px;height:10px;margin-bottom:20px"></div>
		<div id=second style="margin-top:15px;height:10px;margin-bottom:-5px"></div>
		<div id=empty style="margin-top:40px;margin-bottom:10px"></div>
		<div id=third style="height:10px"></div>
	</div>
	<div id=after style="height:10px;margin-top:5px"></div>`)
	// outer's 10px and first's 30px collapse to 30
	d.rect("outer", 0, 30, 800, 10+20+10+35+10)
	d.rect("first", 0, 30, 800, 10)
	d.rect("second", 0, 60, 800, 10)
	// -5, 40 and 10 collapse through the empty block: 40 - 5 = 35
	d.rect("third", 0, 105, 800, 10)
	d.rect("after", 0, 120, 800, 10)
}

func TestInlineText(t *testing.T) {
	d := lay(t, sans+`<div id=one>one</div><div id=two>one<br>two</div>
		<div id=wrap style="width:100px">Hello, World! AVATAR Te</div>
		<span id=s1>Hello, World!</span><span id=s2> AVATAR Te</span>`)
	d.rect("one", 0, 0, 800, 18)
	d.rect("two", 0, 18, 800, 36)
	r := d.find("wrap")
	d.eq("wrap height", r.H, 36) // "Hello, World!" "AVATAR Te"
	s1, s2 := d.find("s1"), d.find("s2")
	d.eq("s1 width", s1.W, 91.296875)
	d.eq("s2 left", s2.X, 91.296875)
	d.eq("s2 width", s2.W, 83.890625)
	d.eq("span height", s1.H, 17)
}

func TestLineHeightAndAlign(t *testing.T) {
	d := lay(t, sans+`<div id=lh style="line-height:24px">x<span id=ib style="display:inline-block;width:1px;height:0"></span></div>
		<div id=big>x<span id=bigs style="font-size:32px">X</span></div>
		<div id=sub>x<sub><span id=subs>2</span></sub></div>
		<div id=img>x<img id=im style="width:20px;height:20px"></div>
		<div id=imgm><img style="width:20px;height:20px;margin:5px"></div>
		<div id=ibm><span style="display:inline-block;overflow:hidden;width:20px;height:20px;margin-bottom:7px"></span></div>
		<div id=c style="text-align:center;width:200px"><span id=cs style="display:inline-block;width:50px;height:10px"></span></div>
		<div id=r style="text-align:right;width:200px"><span id=rs style="display:inline-block;width:50px;height:10px"></span></div>`)
	d.eq("lh height", d.find("lh").H, 24)
	d.eq("ib top", d.find("ib").Y-d.find("lh").Y, 17)
	d.eq("big height", d.find("big").H, 37)
	d.eq("sub height", d.find("sub").H, 21.1875)
	d.eq("img line", d.find("img").H, 24)
	// the bottom margin edge of a replaced element (or of an inline-block
	// without a baseline) sits on the baseline, the strut's descent below
	d.eq("img margin line", d.find("imgm").H, 34)
	d.eq("inline-block margin line", d.find("ibm").H, 31)
	d.eq("center", d.find("cs").X, 75)
	d.eq("right", d.find("rs").X, 150)
}

func TestInlineBlockShrink(t *testing.T) {
	d := lay(t, sans+`<div id=w style="width:600px"><div id=ib style="display:inline-block;padding:0 24px"><div style="width:50px;height:10px"></div></div></div>
		<div><div id=ib2 style="display:inline-block">wide wide wide<br>x</div><div id=ib3 style="display:inline-block">wide wide wide</div></div>`)
	d.eq("shrink width", d.find("ib").W, 98)
	d.eq("widest line", d.find("ib2").W, d.find("ib3").W)
}

func TestFlex(t *testing.T) {
	d := lay(t, sans+`
	<div style="display:flex;width:300px;box-sizing:border-box;padding:0 50px">
		<div id=a style="flex:1;height:10px"></div><div id=b style="flex:1;height:10px"></div></div>
	<div style="display:flex;width:600px"><div id=g style="flex:1;height:10px"></div><div id=f style="width:200px;height:20px"></div></div>
	<div style="display:flex;width:400px;justify-content:space-between;align-items:center;height:50px">
		<div id=j1 style="width:50px;height:10px"></div><div id=j2 style="width:50px;height:20px"></div><div id=j3 style="width:50px;height:30px"></div></div>
	<div style="display:flex;flex-wrap:wrap;width:250px;gap:10px 20px">
		<div id=w1 style="width:100px;height:10px"></div><div id=w2 style="width:100px;height:10px"></div><div id=w3 style="width:100px;height:10px"></div></div>
	<div style="display:flex;width:300px"><div id=sh1 style="width:200px;height:5px"></div><div id=sh2 style="width:200px;flex-shrink:2;height:5px"></div></div>
	<div style="display:flex;flex-direction:column;height:100px"><div id=c1 style="flex:1"></div><div id=c2 style="height:20px"></div></div>
	<div style="display:flex;width:300px"><div id=o1 style="order:2;width:10px;height:5px"></div><div id=o2 style="order:1;width:10px;height:5px"></div></div>
	<div style="display:flex"><div id=st style="width:10px">a<br>b</div><div id=st2 style="width:10px"></div></div>`)
	d.eq("a width", d.find("a").W, 100)
	d.eq("b x", d.find("b").X, 150)
	d.eq("grow", d.find("g").W, 400)
	d.eq("stretch height", d.find("g").H, 10) // explicit height
	d.eq("j2 x", d.find("j2").X, 175)
	d.eq("j3 x", d.find("j3").X, 350)
	d.eq("j1 center y", d.find("j1").Y-d.find("j2").Y, 5)
	d.eq("w3 wraps", d.find("w3").Y-d.find("w1").Y, 20)
	d.eq("w2 x", d.find("w2").X, 120)
	// shrink: 100 overflow, weighted 200*1 : 200*2
	d.eq("sh1", d.find("sh1").W, 200-100.0/3)
	d.eq("sh2", d.find("sh2").W, 200-200.0/3)
	d.eq("column grow", d.find("c1").H, 80)
	d.eq("order", d.find("o2").X, 0)
	d.eq("order2", d.find("o1").X, 10)
	d.eq("stretch", d.find("st2").H, 36)
}

// In an auto-height flex column, an unresolved percentage flex-basis
// uses the content height, including the item's preferred aspect ratio.
func TestFlexColumnAspectRatio(t *testing.T) {
	d := lay(t, sans+`<style>
		.col{display:flex;flex-direction:column;width:320px}
		.item{flex:1 1 0%;aspect-ratio:16/9;box-sizing:border-box;padding:12px}
	</style>
	<div class=col><div class=item id=item><div id=half style="height:50%"></div></div></div>
	<div class=col><div class=item id=short style="height:50px"></div></div>
	<div class=col><div class=item id=narrow style="max-width:160px"></div></div>
	<div class=col style="height:80px"><div class=item id=minimum></div></div>
	<div class=col style="height:80px"><div class=item id=capped style="height:50px"></div></div>`)
	d.eq("ratio", d.find("item").H, 180)
	d.eq("definite child", d.find("half").H, 78)
	d.eq("unresolved basis", d.find("short").H, 180)
	d.eq("max width transfers", d.find("narrow").H, 90)
	d.eq("auto minimum", d.find("minimum").H, 180)
	d.eq("explicit height caps minimum", d.find("capped").H, 80)
}

// A ratio transfers a preferred height from the column's width. For the
// automatic minimum, percentage heights must not hide taller contents.
func TestFlexRatioContentMinimum(t *testing.T) {
	for _, tt := range []struct {
		style  string
		height float64
	}{
		{"", 450},
		{"flex:1", 450},
		{"min-height:0", 200},
		{"overflow:hidden", 200},
		{"max-height:300px", 300},
		{"height:100px", 100},
		{"flex-basis:0", 450},
		{"display:flex", 450},
		{"display:grid", 450},
	} {
		t.Run(tt.style, func(t *testing.T) {
			d := lay(t, sans+`<style>
				.col{display:flex;flex-direction:column;width:300px}
				#media{aspect-ratio:3/2;overflow:clip;flex:none}
				.wrap,#inner{width:100%;height:100%}
				#inner{aspect-ratio:2/3}
			</style><div class=col><div id=media style="`+tt.style+`"><div class=wrap><div id=inner></div></div></div></div>`)
			d.eq("media height", d.find("media").H, tt.height)
			d.eq("percentage child", d.find("inner").H, tt.height)
		})
	}
}

func TestFlexMaxFitContent(t *testing.T) {
	d := lay(t, sans+`<style>
		.row{display:flex;width:300px}
		.item{flex:1;width:min-content;min-width:0;max-width:fit-content;overflow:hidden}
		i{display:inline-block;width:70px;height:22px}
	</style>
	<div class=row><div class=item id=wide><i></i><wbr><i></i></div></div>
	<div class=row style="width:110px"><div class=item id=narrow><i></i><wbr><i></i></div></div>`)
	d.eq("grow to max content", d.find("wide").W, 140)
	d.eq("fit available width", d.find("narrow").W, 110)
}

// A content-based item in an auto-height column has a used height
// for flexing, but its children still resolve percentages as for auto.
func TestFlexColumnPercentages(t *testing.T) {
	d := lay(t, sans+`<style>
		.col{display:flex; flex-direction:column; width:100px}
		.half{height:50%} .row{display:flex; flex-wrap:wrap; gap:10%}
		.tile{width:100%; height:40px}
	</style>
	<div class=col>
		<div id=max style="max-height:50px;overflow:hidden">
			<div class=half id=over><div style="height:90px"></div></div>
			<div id=empty class=half></div>
		</div>
		<div id=row class=row><div class=tile></div><div id=second class=tile></div></div>
		<div style="flex-basis:80px"><div id=basis class=half></div></div>
		<div style="height:90px"><div id=fixed class=half></div></div>
		<div style="aspect-ratio:2"><div id=aspect class=half></div></div>
		<div style="flex-basis:50%;height:55px">
			<div id=percent class=half><div style="height:10px"></div></div>
		</div>
	</div>
	<div class=col style="height:120px"><div style="flex-grow:1"><div class=half id=grown></div></div></div>
	<div class=col style="min-height:120px"><div style="flex-grow:1"><div class=half id=minimum></div></div></div>
	<div class=col><div class=col style="min-height:100px">
		<div id=nested class=half><div style="height:15px"></div></div>
	</div></div>`)
	d.eq("clamped item", d.find("max").H, 50)
	d.eq("overflowing content", d.find("over").H, 90)
	d.eq("empty child", d.find("empty").H, 0)
	d.eq("cyclic row gap", d.find("second").Y-d.find("row").Y, 40)
	d.eq("definite basis", d.find("basis").H, 40)
	d.eq("definite height", d.find("fixed").H, 45)
	d.eq("aspect ratio", d.find("aspect").H, 25)
	d.eq("indefinite basis", d.find("percent").H, 10)
	d.eq("definite column", d.find("grown").H, 60)
	d.eq("minimum height only", d.find("minimum").H, 0)
	d.eq("nested column", d.find("nested").H, 15)
}

// Reuse space from a larger row for a wrapping container, a nested
// column and another sibling. A child must not overwrite its parent's
// unfinished measurements.
func TestNestedFlexLines(t *testing.T) {
	d := lay(t, sans+`
	<div style="display:flex;height:12px">
		<div></div><div></div><div></div><div></div><div></div><div></div>
	</div>
	<div style="display:flex;width:300px;gap:10px">
		<div id=wrap style="display:flex;flex-wrap:wrap;width:110px;gap:10px">
			<div id=a style="width:50px;height:20px"></div>
			<div id=b style="width:50px;height:20px"></div>
			<div id=c style="width:50px;height:20px"></div>
		</div>
		<div id=col style="display:flex;flex-direction:column;flex:1;gap:4px">
			<div id=d style="height:10px"></div><div id=e style="flex:1"></div>
		</div>
	</div>
	<div style="display:flex;width:100px">
		<div id=f style="flex:1;height:10px"></div><div id=g style="flex:1"></div>
	</div>`)
	d.rect("wrap", 0, 12, 110, 50)
	d.rect("a", 0, 12, 50, 20)
	d.rect("b", 60, 12, 50, 20)
	d.rect("c", 0, 42, 50, 20)
	d.rect("col", 120, 12, 180, 50)
	d.rect("d", 120, 12, 180, 10)
	d.rect("e", 120, 26, 180, 36)
	d.rect("f", 0, 62, 50, 10)
	d.rect("g", 50, 62, 50, 10)
}

func TestGrid(t *testing.T) {
	d := lay(t, sans+`
	<div style="display:grid;grid-template-columns:1fr 1fr;width:200px;padding:6px 20px">
		<div id=a style="height:10px"></div><div id=b style="height:10px"></div><div id=c style="height:30px"></div></div>
	<div style="display:grid;grid-template-columns:100px repeat(2, 1fr);gap:10px;width:400px">
		<div id=d style="grid-column:2 / 4;height:5px"></div><div id=e style="height:5px"></div><div id=f style="grid-row:1;grid-column:1;height:5px"></div></div>
	<div style="display:grid;grid-template-columns:repeat(auto-fill, 100px);width:350px">
		<div id=g1 style="height:5px"></div><div id=g2></div><div id=g3></div><div id=g4 style="height:5px"></div></div>
	<div style="display:grid;grid-template-columns:auto 1fr;width:300px">
		<div id=h1>Hello</div><div id=h2>x</div></div>
	<div style="display:grid;grid-template-areas:'head head' 'side main';grid-template-columns:50px 1fr;width:200px">
		<div id=ar1 style="grid-area:head;height:5px"></div><div id=ar2 style="grid-area:main;height:5px"></div><div id=ar3 style="grid-area:side;height:5px"></div></div>`)
	ga := d.find("a")
	d.eq("a x", ga.X, 20)
	d.eq("a y", ga.Y, 6)
	d.eq("a w", ga.W, 100)
	d.eq("b x", d.find("b").X, 120)
	d.eq("c y", d.find("c").Y, 16)
	d.eq("d x", d.find("d").X, 110)
	d.eq("d w", d.find("d").W, 290)
	d.eq("f x", d.find("f").X, 0)
	d.eq("e row", d.find("e").Y-d.find("d").Y, 15)
	d.eq("g4 wraps", d.find("g4").Y-d.find("g1").Y, 5)
	d.eq("auto track", d.find("h2").X, d.find("h1").W)
	d.eq("area main x", d.find("ar2").X, 50)
	d.eq("area main y", d.find("ar2").Y-d.find("ar1").Y, 5)
	d.eq("area side x", d.find("ar3").X, 0)
}

func TestPositioned(t *testing.T) {
	d := lay(t, sans+`<div style="height:100px"></div>
	<div id=cb style="position:relative;padding:15px;height:50px;width:300px">
		<div id=inset style="position:absolute;top:0;left:0;width:5px;height:5px"></div>
		<div id=static style="position:absolute;width:5px;height:5px"></div>
		<div id=br style="position:absolute;right:10px;bottom:10px;width:5px;height:5px"></div>
		<div id=stretch style="position:absolute;left:10px;right:10px;top:0;bottom:0"></div>
		<div id=rel style="position:relative;left:7px;top:3px;height:5px"></div>
	</div>
	<div id=fixed style="position:fixed;bottom:0;right:0;width:20px;height:20px"></div>`)
	d.rect("inset", 0, 100, 5, 5)
	d.rect("static", 15, 115, 5, 5)
	d.rect("br", 330-15, 100+80-15, 5, 5)
	d.rect("stretch", 10, 100, 310, 80)
	d.rect("rel", 22, 118, 300, 5)
	d.rect("fixed", 780, 580, 20, 20)
}

func TestFloats(t *testing.T) {
	d := lay(t, sans+`<div id=c style="width:300px">
		<div id=f style="float:left;width:100px;height:50px"></div>first<br style="clear:both"><span id=n>next</span></div>
	<div style="width:300px"><div id=fl style="float:left;width:100px;height:30px"></div><div id=fr style="float:right;width:50px;height:30px"></div><div id=bfc style="overflow:hidden;height:10px"></div></div>
	<div id=cont style="overflow:hidden"><div style="float:left;height:40px;width:10px"></div></div>`)
	d.eq("clear", d.find("n").Y-d.find("c").Y, 50)
	d.eq("container", d.find("c").H, 50+18)
	d.eq("bfc x", d.find("bfc").X, 100)
	d.eq("bfc w", d.find("bfc").W, 150)
	d.eq("fr x", d.find("fr").X, 250)
	d.eq("contains floats", d.find("cont").H, 40)
}

func TestTable(t *testing.T) {
	d := lay(t, sans+`<table id=t style="border-spacing:0"><tr><td id=a style="padding:0">aaaa</td><td id=b style="padding:0;width:100px">b</td></tr>
		<tr><td id=c colspan=2 style="padding:0;height:30px">c</td></tr></table>`)
	a, b, c := d.find("a"), d.find("b"), d.find("c")
	d.eq("b x", b.X, a.W)
	d.eq("b w", b.W, 100)
	d.eq("c w", c.W, a.W+100)
	d.eq("c y", c.Y, 18)
	d.eq("table h", d.find("t").H, 48)
}

func TestReplacedAndControls(t *testing.T) {
	d := lay(t, `<style>body{margin:0}.bare{padding:0;border:0;margin:0}</style>
		<div><canvas id=cv></canvas></div><div><canvas id=cv2 width=200 height=40></canvas></div>
		<div><input id=in></div><div><input id=in1 size=1></div><div><input id=in40 size=40></div>
		<div><input id=cb type=checkbox class=bare></div><div><textarea id=ta></textarea></div>
		<div><svg id=svg></svg></div>`)
	d.eq("canvas w", d.find("cv").W, 300)
	d.eq("canvas h", d.find("cv").H, 150)
	d.eq("canvas2", d.find("cv2").W, 200)
	// text fields: round(avg char width) * size + round(max char width) -
	// round(avg), as Chrome on macOS takes them from the font (the width of
	// "x" and the ascent: 7 and 12 for Liberation Sans at 13.33px), plus
	// padding and border; the values are Mac Chrome's
	in := d.find("in")
	d.eq("input w", in.W, 153)
	d.eq("input h", in.H, 21)
	d.eq("input1 w", d.find("in1").W, 20)
	d.eq("input40 w", d.find("in40").W, 293)
	d.eq("checkbox", d.find("cb").W, 13)
	d.eq("svg", d.find("svg").W, 300)
}

func TestDisplayContentsAndNone(t *testing.T) {
	d := lay(t, sans+`<div id=p style="padding:7px"><div style="display:contents;padding:50px"><div id=c style="height:10px"></div></div><div style="display:none" id=none></div></div>`)
	d.rect("c", 7, 7, 786, 10)
	if d.box("none") != nil {
		t.Error("display:none has a box")
	}
}

func TestOverflowScrollSize(t *testing.T) {
	d := lay(t, sans+`<div id=s style="overflow:auto;width:100px;height:50px"><div style="width:300px;height:200px"></div></div>`)
	b := d.box("s")
	d.eq("scrollW", b.ScrollW, 300)
	d.eq("scrollH", b.ScrollH, 200)
	d.eq("doc height", d.tree.Height, 600)
}

func TestWhiteSpace(t *testing.T) {
	d := lay(t, sans+`<div id=pre style="white-space:pre">a
b
c</div><div id=nowrap style="white-space:nowrap;width:10px">aaa bbb ccc</div>
<div id=pl style="white-space:pre-line">a   b
c</div>`)
	d.eq("pre", d.find("pre").H, 54)
	d.eq("nowrap", d.find("nowrap").H, 18)
	d.eq("pre-line", d.find("pl").H, 36)
}

// TestCalcLengths covers Length.Calc: percentage-dependent math expressions
// that only layout can resolve against the right basis.
func TestCalcLengths(t *testing.T) {
	d := lay(t, sans+`<div style="width:800px">
		<div id=w style="width:min(50%,300px);height:10px"></div>
		<div id=w2 style="width:max(50%,300px);height:10px"></div>
		<div id=m style="margin-left:min(10%,50px);padding-left:max(5%,10px);width:100px;height:10px"></div>
		<div style="display:flex;width:400px"><div id=fb style="flex-basis:min(25%,300px);height:5px"></div><div id=fb2 style="height:5px;width:10px"></div></div>
		<div style="display:grid;grid-template-columns:min(25%,300px) 1fr;column-gap:max(1%,10px);width:400px"><div id=g1 style="height:5px"></div><div id=g2 style="height:5px"></div></div>
		<div style="position:relative;width:400px;height:100px"><div id=abs style="position:absolute;left:min(50%,100px);top:max(10%,4px);width:10px;height:10px"></div></div>
		<div id=auto style="height:min(50%,40px)">x</div>
	</div>`)
	d.eq("min width", d.find("w").W, 300)
	d.eq("max width", d.find("w2").W, 400)
	m := d.box("m")
	d.eq("margin", m.Margin[3], 50)
	d.eq("padding", m.Padding[3], 40)
	d.eq("flex-basis", d.find("fb").W, 100)
	d.eq("grid track", d.find("g1").W, 100)
	d.eq("grid gap", d.find("g2").X, 110)
	d.eq("grid fr", d.find("g2").W, 290)
	abs := d.find("abs")
	d.eq("abs left", abs.X, 100)
	d.eq("abs top", abs.Y-d.find("g1").Y-5, 10)
	// A percentage height against an auto-height parent behaves as auto.
	if h := d.find("auto").H; h <= 0 || h == 40 {
		t.Errorf("calc height against auto basis = %v, want auto", h)
	}
}

func TestCalcResolve(t *testing.T) {
	l := layout.Length{Calc: &layout.Calc{Eval: func(b float64) float64 { return math.Min(b/2, 30) }}}
	if !l.HasPct() {
		t.Error("calc length should depend on the basis")
	}
	if v, ok := l.Resolve(40); !ok || v != 20 {
		t.Errorf("Resolve(40) = %v %v", v, ok)
	}
	if v, ok := l.Resolve(100); !ok || v != 30 {
		t.Errorf("Resolve(100) = %v %v", v, ok)
	}
	if _, ok := l.Resolve(-1); ok {
		t.Error("Resolve against an unknown basis should fail")
	}
	nan := layout.Length{Calc: &layout.Calc{Eval: func(float64) float64 { return math.NaN() }}}
	if v, ok := nan.Resolve(10); !ok || v != 0 {
		t.Errorf("NaN resolves to %v %v, want 0", v, ok)
	}
}

// Found comparing www.blick.ch with Chrome (test/pagecompare): an icon
// button (line-height: 0, an inline svg) was 4px taller and its icon sat
// at the bottom.
func TestLineHeightZeroAndButtonContent(t *testing.T) {
	d := lay(t, sans+`<div id=z style="line-height:0"><img style="width:24px;height:24px"></div>
		<div id=zn style="line-height:0;font-size:30px">x<img style="width:24px;height:24px"></div>
		<button id=b style="width:40px;height:40px;border:0;padding:0;line-height:0"><img id=bi style="width:24px;height:24px"></button>
		<button id=b2 style="width:40px;height:40px;border:0;padding:0"><img id=b2i style="width:24px;height:24px"></button>`)
	// line-height: 0 is no line-height: normal; the strut adds nothing
	d.eq("line-height 0", d.find("z").H, 24)
	d.eq("line-height 0, large font", d.find("zn").H, 24)
	// the content of a button is centered once, atomic inlines included
	d.eq("button icon", d.find("bi").Y-d.find("b").Y, 8)
	d.eq("button icon on a strut", d.find("b2i").Y-d.find("b2").Y, 6.5)
}
