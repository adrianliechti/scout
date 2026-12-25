package browser

import "testing"

func touchTestPage(t *testing.T, src string) *Page {
	t.Helper()
	b := New(Options{UserAgent: "Mozilla/5.0 (iPad; CPU OS 18_0 like Mac OS X) Mobile Scout/1.0"})
	t.Cleanup(b.Close)
	p := b.NewPage()
	p.SetViewport(480, 360)
	loadHTML(t, p, src)
	return p
}

func tapPage(t *testing.T, p *Page, x, y float64) {
	t.Helper()
	if err := p.Do(func(c *Context) { c.Tap(x, y) }); err != nil {
		t.Fatal(err)
	}
}

func TestTapEvents(t *testing.T) {
	p := touchTestPage(t, `<!doctype html><style>body {margin:0;height:900px} button{height:300px;width:300px}</style>
<button id="b">Tap</button>
<script>
window.log=[];window.events={};window.active=[];
for (const type of ("pointerover pointerenter pointerdown touchstart gotpointercapture pointerup lostpointercapture pointerout pointerleave touchend mouseover mouseenter mousemove mousedown mouseup click").split(" ")) {
	b.addEventListener(type,e=>{
		log.push(e.type); events[type]=e;
		if (type==='pointerdown'||type==='lostpointercapture') active.push(b.hasPointerCapture(e.pointerId));
		if (type==='touchend') active.push(navigator.userActivation.isActive);
	});
}
</script>`)
	expectEval(t, p, [][2]string{
		{`[window,document,b].every(t=>'ontouchstart' in t && 'ontouchend' in t)`, "true"},
		{`scrollTo(0, 100); scrollY`, "100"},
	})
	tapPage(t, p, 40, 30)
	expectEval(t, p, [][2]string{
		{`log.join(" ")`, "pointerover pointerenter pointerdown touchstart gotpointercapture pointerup lostpointercapture pointerout pointerleave touchend mouseover mouseenter mousemove mousedown mouseup click"},
		{`active.join()`, "true,false,true"},
		{`Object.values(events).every(e=>e.isTrusted && e.target===b)`, "true"},
		{`[events.pointerdown,events.pointerup,events.click].map(e=>[e.pointerType,e.pointerId,e.buttons,e.isPrimary].join('/')).join()`, "touch/2/1/true,touch/2/0/true,touch/2/0/false"},
		{`[events.touchstart,events.touchend,events.mousemove,events.mousedown,events.click].every(e=>e.sourceCapabilities.firesTouchEvents)`, "true"},
		{`[events.touchstart,events.touchend].map(e=>[e instanceof TouchEvent,e.touches.length,e.targetTouches.length,e.changedTouches.length].join('/')).join()`, "true/1/1/1,true/0/0/1"},
		{`(e=>e.touches instanceof TouchList && e.touches.item(0)===e.changedTouches[0] && e.targetTouches[0]===e.touches[0])(events.touchstart)`, "true"},
		{`(t=>[t instanceof Touch,t.target===b,t.clientX,t.clientY,t.pageX,t.pageY].join())(events.touchend.changedTouches[0])`, "true,true,40,30,40,130"},
	})
	tapPage(t, p, 40, 30)
	expectEval(t, p, [][2]string{{`events.click.pointerId`, "3"}, {`log.filter(t=>t==='click').length`, "2"}})
}

func TestTapCancel(t *testing.T) {
	p := touchTestPage(t, `<!doctype html><button id="b" style="width:200px;height:120px">Tap</button><script>
window.log=[];window.cancelType="";
for (const type of ['pointerdown','touchstart','pointerup','touchend','mousemove','mousedown','mouseup','click'])
	b.addEventListener(type, e=>{ log.push(type); if(type===cancelType) e.preventDefault() });
</script>`)
	for _, test := range [][2]string{
		{"touchstart", "pointerdown touchstart pointerup touchend"},
		{"touchend", "pointerdown touchstart pointerup touchend"},
		{"pointerdown", "pointerdown touchstart pointerup touchend click"},
		{"", "pointerdown touchstart pointerup touchend mousemove mousedown mouseup click"},
	} {
		eval(t, p, `log.length=0; cancelType='`+test[0]+`'`)
		tapPage(t, p, 50, 30)
		if got := eval(t, p, `log.join(" ")`); got != test[1] {
			t.Errorf("cancel %q: got %q, want %q", test[0], got, test[1])
		}
	}
}

func TestTapFrame(t *testing.T) {
	p := touchTestPage(t, `<!doctype html><style>body{margin:0}iframe,button{position:absolute;left:40px;top:60px;width:200px;height:140px;border:none}</style>
<iframe id=f srcdoc="<body style='margin:0'><button style='width:180px;height:120px'>Test</button></body>"></iframe>
<button id=overlay hidden onclick="log.push('overlay')">Over</button><script>window.log=[]</script>`)
	waitFor(t, p, `!!f.contentDocument.querySelector("button")`, "true")
	eval(t, p, `const b=f.contentDocument.querySelector("button");
		b.ontouchend=e=>{const t=e.changedTouches[0]; log.push([t.clientX,t.clientY].join('/')); overlay.hidden=false};
		b.onclick=e=>log.push(e.pointerType); 0`)
	tapPage(t, p, 100, 90)
	expectEval(t, p, [][2]string{{"log.join()", "60/30"}})
	tapPage(t, p, 100, 90)
	expectEval(t, p, [][2]string{{"log.join()", "60/30,overlay"}})
	eval(t, p, `overlay.hidden=true; b.ontouchend=null`)
	tapPage(t, p, 100, 90)
	expectEval(t, p, [][2]string{{"log.join()", "60/30,overlay,touch"}})
}

func TestTapPlayerOverlay(t *testing.T) {
	p := touchTestPage(t, `<!doctype html><style>video,button {position:absolute;inset:0;width:300px;height:160px}</style>
<video id="v"></video><button id="b" hidden>Pause</button><script>
window.log=[];
v.ontouchend = e=>{ b.hidden=false; log.push('show'); e.preventDefault() };
v.onclick = ()=>log.push('toggle');
b.onclick = ()=>log.push('pause');
</script>`)
	tapPage(t, p, 120, 80)
	expectEval(t, p, [][2]string{{"log.join()", "show"}})
	tapPage(t, p, 120, 80)
	expectEval(t, p, [][2]string{{"log.join()", "show,pause"}})
	// Some sites only respond to mouse events, showing controls on hover.
	eval(t, p, `b.hidden=true; v.ontouchend=null; v.onmousemove=()=>{b.hidden=false}; log.length=0`)
	tapPage(t, p, 120, 80)
	expectEval(t, p, [][2]string{{"log.join()", ""}})
	tapPage(t, p, 120, 80)
	expectEval(t, p, [][2]string{{"log.join()", "pause"}})
}

func TestTapTouchActivation(t *testing.T) {
	p := touchTestPage(t, `<!doctype html><button id=b style="width:180px;height:120px">Expand</button>
<script>
window.log=[];
b.ontouchend=e=>{e.preventDefault(); log.push('expand'); b.requestFullscreen()};
b.onclick=()=>log.push('click');
</script>`)
	tapPage(t, p, 70, 60)
	waitFor(t, p, "document.fullscreenElement===b", "true")
	expectEval(t, p, [][2]string{{"log.join()", "expand"}, {"navigator.userActivation.isActive", "false"}})
}

func TestTapRemovedTarget(t *testing.T) {
	p := touchTestPage(t, `<!doctype html><style>button{position:absolute;inset:0;height:120px;width:220px}</style>
<button id=back>Pause</button><button id=front>Close</button><script>
window.log=[];
front.ontouchend=()=>{log.push('close'); front.remove()};
back.onclick=()=>log.push('pause');
</script>`)
	tapPage(t, p, 80, 60)
	expectEval(t, p, [][2]string{{"log.join()", "close"}})
	tapPage(t, p, 80, 60)
	expectEval(t, p, [][2]string{{"log.join()", "close,pause"}})
}
