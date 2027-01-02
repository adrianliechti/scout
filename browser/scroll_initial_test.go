package browser

import "testing"

func TestScrollInitialTarget(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(320, 200)
	loadHTML(t, p, `<!doctype html><style>
		body {margin:0;height:2000px}
		#box {position:absolute;top:600px;width:200px;height:100px;overflow:auto}
		#inner {height:1000px;padding-top:300px}
		.target {height:20px;scroll-initial-target:nearest}
	</style>
	<div id=box><div id=inner><div id=one class=target></div><div class=target></div></div></div>
	<script>var first=[box.scrollTop,scrollY].join()</script>`)
	expect(t, p, "first", "300,0")
	expect(t, p, `[box.scrollTop,scrollY].join()`, "300,0")
	eval(t, p, `one.style.scrollSnapAlign='center'`)
	expect(t, p, "box.scrollTop", "260")
	eval(t, p, `one.style.scrollSnapAlign='end'`)
	expect(t, p, "box.scrollTop", "220")
	eval(t, p, `one.style.scrollInitialTarget='none'`)
	expect(t, p, "box.scrollTop", "320")
	eval(t, p, `box.scrollTop=0;inner.style.paddingTop='420px'`)
	expect(t, p, "box.scrollTop", "0")
}

func TestScrollInitialTargetRoot(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(320, 200)
	loadHTML(t, p, `<!doctype html><style>
		html {scroll-padding-top:10px}
		body {margin:0;height:2000px}
		#one {position:absolute;top:400px;height:20px;width:100px;scroll-margin-top:15px;scroll-initial-target:nearest}
	</style><div id=one></div>`)
	expect(t, p, "scrollY", "375")
	eval(t, p, `one.style.top="325px"`)
	expect(t, p, "scrollY", "300")
	scrollPage(t, p, 0, 0)
	eval(t, p, `one.style.top="400px"`)
	expect(t, p, "scrollY", "0")
}

func TestScrollInitialTargetRTL(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!doctype html><style>
		#box {position:relative;direction:rtl;overflow:auto;width:200px;height:100px}
		#target {position:absolute;right:300px;width:20px;height:20px;scroll-initial-target:nearest}
	</style><div id=box><div style="width:800px"></div><div id=target></div></div>`)
	expect(t, p, "box.scrollLeft", "-300")
}

func TestScrollInitialTargetMandatorySnap(t *testing.T) {
	for _, tt := range []struct{ snap, want string }{
		{"none", "200,200"},
		{"y mandatory", "200,400"},
		{"inline mandatory", "300,200"},
		{"both mandatory", "300,400"},
	} {
		t.Run(tt.snap, func(t *testing.T) {
			_, p := newTestPage(t)
			loadHTML(t, p, `<!doctype html><style>
				#box {position:relative;overflow:auto;width:300px;height:300px;scroll-snap-type:`+tt.snap+`}
				.item {position:absolute;top:200px;left:200px;width:200px;height:200px}
			</style><div id=box>
				<div style="width:1000px;height:1000px"></div>
				<div class=item style="scroll-initial-target:nearest"></div>
				<div class=item style="overflow:auto"><div style="scroll-snap-align:start"></div></div>
				<div class=item style="top:600px;left:600px;scroll-snap-align:start"></div>
				<div class=item style="top:400px;left:400px;scroll-snap-align:start end"></div>
				<div class=item style="top:210px;left:500px;scroll-snap-align:none start"></div>
			</div>`)
			expect(t, p, "[box.scrollLeft,box.scrollTop].join()", tt.want)
		})
	}
}
