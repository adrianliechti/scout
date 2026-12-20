package layout_test

import "testing"

// Anchor positioning: anchor() on several sides, a named anchor,
// position-area, anchor-center, anchor-size(), fallbacks, and
// position-try-fallbacks flipping at the viewport's edge (Chrome's
// values, 800x600).
func TestAnchorPositioning(t *testing.T) {
	d := lay(t, `<body style="margin:0">
		<div id=anc style="anchor-name:--a;position:absolute;left:300px;top:200px;width:100px;height:50px"></div>
		<div id=t1 style="position:absolute;position-anchor:--a;top:anchor(bottom);left:anchor(left);width:10px;height:10px"></div>
		<div id=t2 style="position:absolute;bottom:anchor(--a top);right:anchor(--a right);width:20px;height:20px"></div>
		<div id=t3 style="position:absolute;position-anchor:--a;position-area:right;width:30px;height:10px"></div>
		<div id=t4 style="position:absolute;position-anchor:--a;position-area:bottom span-right;width:40px;height:10px"></div>
		<div id=t5 style="position:absolute;position-anchor:--a;top:anchor(bottom);justify-self:anchor-center;width:60px;height:10px"></div>
		<div id=t6 style="position:absolute;position-anchor:--a;top:anchor(bottom);left:anchor(left);width:anchor-size(width);height:anchor-size(height)"></div>
		<div id=t7 style="position:absolute;position-anchor:--nope;top:anchor(bottom, 7px);left:anchor(left, 9px);width:10px;height:10px"></div>
		<div id=b2 style="anchor-name:--b;position:absolute;left:700px;top:560px;width:60px;height:30px"></div>
		<div id=t8 style="position:absolute;position-anchor:--b;top:anchor(bottom);left:anchor(right);width:50px;height:20px;position-try-fallbacks:flip-block, flip-inline, flip-block flip-inline"></div>
		<div id=t9 style="position:absolute;position-anchor:--b;position-area:bottom;width:50px;height:20px;position-try-fallbacks:top"></div>
		</body>`)
	d.rect("t1", 300, 250, 10, 10)
	d.rect("t2", 380, 180, 20, 20)
	d.rect("t3", 400, 220, 30, 10)
	d.rect("t4", 300, 250, 40, 10)
	d.rect("t5", 320, 250, 60, 10)
	d.rect("t6", 300, 250, 100, 50)
	d.rect("t7", 9, 7, 10, 10)
	d.rect("t8", 650, 540, 50, 20)
	d.rect("t9", 705, 540, 50, 20)
	if got := d.box("t8").PositionTry(); got != 3 {
		t.Errorf("t8 took position option %d, want 3", got)
	}
}

// Size containment and content-visibility: hidden: a box is sized as if
// empty, with its contain-intrinsic-size; a skipped box's contents are
// laid out but not painted; layout containment gives an inline-block no
// baseline, size containment alone keeps its content's (Chrome's
// values, 800x600).
func TestSizeContainment(t *testing.T) {
	d := lay(t, `<body style="margin:0;font:16px Arial">
		<div id=c1 style="contain:size;contain-intrinsic-size:100px 40px;width:200px"><div style="height:300px">x</div></div>
		<div id=c2 style="contain:size"><p>gone</p></div>
		<div id=c3 style="content-visibility:hidden;contain-intrinsic-size:30px"><p id=p3>skipped</p></div>
		<div id=c4 style="display:inline-block;contain:size;contain-intrinsic-size:70px 25px">wide text that is long</div><span id=s4>after</span>
		<div id=c6 style="display:flex;contain:size;contain-intrinsic-height:50px"><div style="height:200px;width:20px"></div></div>
		<div><div id=a style="display:inline-block;contain:layout;height:40px">ab</div><span id=sa>x</span></div>
		</body>`)
	d.rect("c1", 0, 0, 200, 40)
	d.rect("c2", 0, 56, 800, 0)
	d.rect("c3", 0, 72, 800, 30)
	d.rect("c4", 0, 102, 70, 25)
	d.eq("s4 y", d.find("s4").Y, 138)
	d.rect("c6", 0, 156, 800, 50)
	d.eq("sa y", d.find("sa").Y, 206+26)
	if !d.box("c3").Skipped() {
		t.Error("content-visibility: hidden doesn't skip c3's contents")
	}
	for _, it := range d.tree.DisplayList() {
		if it.Box == d.box("p3") {
			t.Error("the skipped contents are painted")
		}
	}
}
