package layout_test

import "testing"

// TestReplacedRatioLimits: min and max sizes of a replaced element with a
// ratio (a canvas, natural size 80x40) keep the ratio where they can (CSS
// 2.1 §10.4), and an auto size follows the other's clamped one. Chrome's
// values (as for an 80x40 image).
func TestReplacedRatioLimits(t *testing.T) {
	d := lay(t, sans+`<style>.b{position:relative;width:60px;height:60px} canvas{display:block}
		.b canvas{max-width:100%;max-height:100%}</style>
		<div class=b><canvas id=maxw width=80 height=40></canvas></div>
		<div class=b><canvas id=abs width=80 height=40 style="position:absolute"></canvas></div>
		<div class=b style="width:200px"><canvas id=maxh width=80 height=40 style="max-height:30px"></canvas></div>
		<div><canvas id=minwmaxh width=80 height=40 style="min-width:100px;max-height:45px"></canvas></div>
		<div><canvas id=minhmaxw width=80 height=40 style="min-height:60px;max-width:100px"></canvas></div>
		<div><canvas id=minboth width=80 height=40 style="min-width:100px;min-height:30px"></canvas></div>
		<div><canvas id=conflict width=80 height=40 style="min-width:100px;max-height:20px"></canvas></div>
		<div><canvas id=hmaxw width=80 height=40 style="height:60px;max-width:100px"></canvas></div>
		<div><canvas id=wminh width=80 height=40 style="width:20px;min-height:30px"></canvas></div>
		<div><canvas id=bb width=80 height=40 style="box-sizing:border-box;padding:10px;max-width:60px"></canvas></div>`)
	for _, c := range []struct {
		id   string
		w, h float64
	}{
		{"maxw", 60, 30}, {"abs", 60, 30}, {"maxh", 60, 30}, {"minwmaxh", 100, 45}, {"minhmaxw", 100, 60},
		{"minboth", 100, 50}, {"conflict", 100, 20}, {"hmaxw", 100, 60}, {"wminh", 20, 30}, {"bb", 60, 40},
	} {
		r := d.find(c.id)
		d.eq(c.id+" width", r.W, c.w)
		d.eq(c.id+" height", r.H, c.h)
	}
}

// TestReplacedIntrinsicWidths: fixed min and max heights reach a replaced
// element's intrinsic width through its ratio, and a percentage max-width
// makes its min-content contribution 0 (css-sizing-3 §5.2.2). Chrome's
// values.
func TestReplacedIntrinsicWidths(t *testing.T) {
	d := lay(t, sans+`<style>.ib{display:inline-block} .f{display:flex;width:300px} canvas{display:block}</style>
		<div><span class=ib id=maxh><canvas width=80 height=40 style="max-height:20px"></canvas></span></div>
		<div><span class=ib id=minh><canvas width=80 height=40 style="min-height:60px"></canvas></span></div>
		<div class=f><div id=item><canvas id=c width=400 height=300 style="width:872px;max-width:100%"></canvas></div></div>`)
	d.eq("max-height", d.find("maxh").W, 40)
	d.eq("min-height", d.find("minh").W, 120)
	d.eq("compressible item", d.find("item").W, 300)
	d.eq("compressible canvas", d.find("c").H, 225)
}

func TestRowItemImageHeight(t *testing.T) {
	d := lay(t, sans+`<style>
		.row { display:flex;width:920px;height:200px }
		.item { align-self:center;height:60% }
		svg { width:auto;height:100%;vertical-align:top }
	</style>
	<div class=row>
		<div class=item id=pct><svg width=130 height=100></svg></div>
		<div class=item id=pad style="height:50%;padding:5px;box-sizing:border-box"><svg width=130 height=100></svg></div>
		<div class=item id=stretch style="height:auto;align-self:stretch"><svg width=130 height=100></svg></div>
		<div class=item id=auto style="height:auto"><svg width=130 height=100></svg></div>
		<div class=item id=fixed style="height:110px"><svg width=130 height=100></svg></div>
	</div>`)
	for id, width := range map[string]float64{"pct": 156, "pad": 127, "stretch": 260, "auto": 130, "fixed": 143} {
		d.eq(id, d.find(id).W, width)
	}
}
