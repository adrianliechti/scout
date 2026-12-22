package browser

import (
	"context"
	"testing"
	"time"

	"github.com/adrianliechti/scout/html"
)

// byID returns the element with the given id.
func (c *Context) byID(id string) *html.Node {
	n, _ := c.QuerySelector(c.Document(), "#"+id)
	return n
}

// inputTestPage loads html with a recorder of input events on the window
// (capture phase): window.log gets one "type@target" entry per event and
// window.evs the events themselves.
func inputTestPage(t *testing.T, html string) *Page {
	t.Helper()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rec := `<script>
window.log = []; window.evs = [];
const id = (n) => !n ? 'null' : n === window ? 'window' : (n.id || n.nodeName);
for (const t of ['pointerover', 'pointerout', 'pointerenter', 'pointerleave', 'pointermove', 'pointerdown', 'pointerup',
  'gotpointercapture', 'lostpointercapture', 'mouseover', 'mouseout', 'mouseenter', 'mouseleave', 'mousemove', 'mousedown',
  'mouseup', 'click', 'dblclick', 'auxclick', 'contextmenu', 'wheel', 'focus', 'blur', 'keydown', 'keyup', 'selectstart'])
  addEventListener(t, (e) => { log.push(t + '@' + id(e.target) + (e.relatedTarget !== undefined && /over|out/.test(t) ? '<' + id(e.relatedTarget) : '')); evs.push(e); }, true);
</script>`
	if err := p.SetContent(ctx, html+rec); err != nil {
		t.Fatal(err)
	}
	return p
}

const inputBoxes = `<!DOCTYPE html><style>body{margin:8px} #box{margin:20px 30px;width:200px;height:60px;border:3px solid;padding:5px 7px}
#btn{margin:10px 60px;width:120px;height:30px} #inner{display:inline-block;width:50px;height:20px;border:2px solid;padding:1px}</style>
<div id=box>box <span id=inner>in</span></div><button id=btn>Press</button><input id=inp>`

func TestTrustedMouseEvents(t *testing.T) {
	p := inputTestPage(t, inputBoxes+`<script>document.getElementById('box').addEventListener('mouseenter', () => {})</script>`)
	_ = p.Do(func(c *Context) {
		c.MouseEvent("mouseMoved", MouseInit{X: 60, Y: 40})
		b := c.box(c.byID("inner"))
		c.MouseEvent("mouseMoved", MouseInit{X: b.x + 5, Y: b.y + 4})
		bb := c.box(c.byID("btn"))
		m := MouseInit{X: bb.x + bb.w/2, Y: bb.y + bb.h/2}
		c.MouseEvent("mouseMoved", m)
		m.ClickCount, m.Buttons = 1, 1
		c.MouseEvent("mousePressed", m)
		m.Buttons = 0
		c.MouseEvent("mouseReleased", m)
	})
	expectEval(t, p, [][2]string{
		// pointer boundary events first, then the mouse ones; mouseenter only
		// where it is listened for
		{`log.join(' ')`, "pointerover@box<null mouseover@box<null mouseenter@box pointermove@box mousemove@box " +
			"pointerout@box<inner pointerover@inner<box mouseout@box<inner mouseover@inner<box pointermove@inner mousemove@inner " +
			"pointerout@inner<btn pointerover@btn<inner mouseout@inner<btn mouseover@btn<inner pointermove@btn mousemove@btn " +
			"pointerdown@btn mousedown@btn focus@btn pointerup@btn mouseup@btn click@btn"},
		// offsets from the padding edge
		{`(e => [e.offsetX, e.offsetY].join())(evs[1])`, "19,17"},
		{`(e => [e.offsetX, e.offsetY, e.layerX].join())(evs[evs.length - 1])`, "58,13,128"},
		// the screen position of the viewport is the window's plus its frame
		{`evs.filter(e => 'screenX' in e).every(e => e.screenX - e.clientX === screenX + (outerWidth - innerWidth) / 2 && e.screenY - e.clientY === screenY + outerHeight - innerHeight)`, "true"},
		{`(e => [e.movementX, e.movementY].join())(evs.filter(e => e.type === 'mousemove')[1])`, "21,-8"},
		{`(e => [e.movementX, e.movementY].join())(evs[4])`, "0,0"},
		// "no button": -1 for pointer events, 0 (which 0) for mouse events
		{`evs.filter(e => /move|over|out/.test(e.type)).map(e => e.button + '/' + e.which).join()`,
			"-1/0,0/0,-1/0,0/0,-1/0,-1/0,0/0,0/0,-1/0,0/0,-1/0,-1/0,0/0,0/0,-1/0,0/0"},
		{`evs.filter(e => /down|up|click/.test(e.type)).map(e => [e.type, e.button, e.buttons, e.which, e.detail, e.pressure].join('/')).join()`,
			"pointerdown/0/1/1/0/0,mousedown/0/1/1/1/,pointerup/0/0/1/0/0,mouseup/0/0/1/1/,click/0/0/1/1/0"},
		{`evs.filter(e => e instanceof PointerEvent).map(e => [e.type, e.pointerId, e.pointerType, e.isPrimary, e.persistentDeviceId].join('/')).slice(-3).join()`,
			"pointerdown/1/mouse/true/1,pointerup/1/mouse/true/1,click/1/mouse/false/0"},
		// sourceCapabilities: the window's object on mouse events, null on pointer events
		{`evs.map(e => e.sourceCapabilities === null ? 'n' : e.sourceCapabilities.firesTouchEvents === false ? 'c' : '?').join('')`,
			"nccnc" + "nnccnc" + "nnccnc" + "nccncc"},
		{`(a => a.every(x => x === a[0]) && a[0] instanceof InputDeviceCapabilities)(evs.map(e => e.sourceCapabilities).filter(Boolean))`, "true"},
		{`evs.every(e => e.isTrusted && e.view === window)`, "true"},
		{`evs.filter(e => e.type === 'mouseenter').map(e => [e.bubbles, e.cancelable, e.composed].join()).join()`, "false,false,false"},
		{`(e => [e.fromElement && e.fromElement.id, e.toElement && e.toElement.id].join())(evs.find(e => e.type === 'mouseout'))`, "box,inner"},
		{`evs.find(e => e.type === 'pointermove').getCoalescedEvents().length`, "1"},
	})
}

func TestMouseButtonsAndCapture(t *testing.T) {
	p := inputTestPage(t, inputBoxes+`<div id=th style="width:30px;height:30px"></div>
<script>document.getElementById('th').addEventListener('pointerdown', e => e.target.setPointerCapture(e.pointerId))</script>`)
	_ = p.Do(func(c *Context) {
		b := c.box(c.byID("th"))
		m := MouseInit{X: b.x + 10, Y: b.y + 10}
		c.MouseEvent("mouseMoved", m)
		_, _ = c.Evaluate(`log.length = 0; evs.length = 0`)
		m.ClickCount, m.Buttons, m.Force = 1, 1, 0.7
		c.MouseEvent("mousePressed", m)
		m.X += 300
		c.MouseEvent("mouseMoved", m)
		m.Buttons = 0
		c.MouseEvent("mouseReleased", m)
	})
	expectEval(t, p, [][2]string{
		{`log.join(' ')`, "pointerdown@th mousedown@th selectstart@th gotpointercapture@th pointermove@th mousemove@th " +
			"pointerup@th mouseup@th lostpointercapture@th click@th pointerout@th<BODY pointerover@BODY<th mouseout@th<BODY mouseover@BODY<th"},
		{`evs.find(e => e.type === 'pointerdown').pressure`, "0.699999988079071"},
		{`(e => [e.button, e.buttons, e.which].join())(evs.find(e => e.type === 'mousemove' && e.target.id === 'th'))`, "0,1,1"},
		{`(e => [e.button, e.buttons, e.pressure].join())(evs.find(e => e.type === 'pointermove' && e.target.id === 'th'))`, "-1,1,0.699999988079071"},
	})
	// a canceled pointerdown: no mousedown, mousemove or mouseup until the
	// buttons are up, and no focus; click still fires
	_ = p.Do(func(c *Context) {
		_, _ = c.Evaluate(`log.length = 0; document.getElementById('inp').addEventListener('pointerdown', e => e.preventDefault(), {once: true})`)
		b := c.box(c.byID("inp"))
		m := MouseInit{X: b.x + 5, Y: b.y + 5, ClickCount: 1, Buttons: 1}
		c.MouseEvent("mousePressed", m)
		m.X++
		c.MouseEvent("mouseMoved", m)
		m.Buttons = 0
		c.MouseEvent("mouseReleased", m)
		m.X++
		c.MouseEvent("mouseMoved", m)
	})
	expectEval(t, p, [][2]string{
		{`log.join(' ')`, "pointerout@BODY<inp pointerover@inp<BODY mouseout@BODY<inp mouseover@inp<BODY pointerdown@inp " +
			"pointermove@inp pointerup@inp click@inp pointermove@inp mousemove@inp"},
		{`document.activeElement.id`, ""},
	})
	// middle and right buttons; no clickCount, no click
	_ = p.Do(func(c *Context) {
		_, _ = c.Evaluate(`log.length = 0; evs.length = 0`)
		b := c.box(c.byID("box"))
		m := MouseInit{X: b.x + 20, Y: b.y + 20, Button: 1, ClickCount: 1}
		c.MouseEvent("mousePressed", m)
		c.MouseEvent("mouseReleased", m)
		m.Button = 2
		c.MouseEvent("mousePressed", m)
		c.MouseEvent("mouseReleased", m)
		m.Button, m.ClickCount = 0, 0
		c.MouseEvent("mousePressed", m)
		c.MouseEvent("mouseReleased", m)
	})
	expectEval(t, p, [][2]string{
		{`log.filter(l => !/over|out/.test(l)).join(' ')`, "pointerdown@box mousedown@box selectstart@#text pointerup@box mouseup@box auxclick@box " +
			"pointerdown@box mousedown@box selectstart@#text contextmenu@box pointerup@box mouseup@box auxclick@box " +
			"pointerdown@box mousedown@box selectstart@#text pointerup@box mouseup@box"},
		{`evs.filter(e => /down|context|aux/.test(e.type)).map(e => [e.type, e.button, e.buttons, e.which, e.detail].join('/')).join()`,
			"pointerdown/1/4/2/0,mousedown/1/4/2/1,auxclick/1/0/2/1,pointerdown/2/2/3/0,mousedown/2/2/3/1,contextmenu/2/2/3/0,auxclick/2/0/3/1,pointerdown/0/1/1/0,mousedown/0/1/1/0"},
	})
}

// A drag can end outside the viewport. Capture defers the leave until the
// button goes up. Either way the next press must go to the new target.
func TestMouseReleaseOutsideViewport(t *testing.T) {
	for _, tc := range []struct {
		name, down, during, after string
	}{
		{"without capture", "", "pointerleave@menu pointerover@HTML<menu mouseleave@menu mouseover@HTML<menu pointermove@HTML mousemove@HTML",
			"pointerup@HTML mouseup@HTML click@HTML"},
		{"with capture", "this.setPointerCapture(event.pointerId)",
			"gotpointercapture@menu pointermove@menu mousemove@menu",
			"pointerup@menu mouseup@menu lostpointercapture@menu click@menu pointerleave@menu pointerover@HTML<menu mouseleave@menu mouseover@HTML<menu"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := inputTestPage(t, `<!doctype html><body style="margin:0">
				<nav id=menu style="height:40px" onpointerdown="`+tc.down+`">Menu</nav>
				<div id=other style="height:40px">Other</div>
				<script>
				const menu = document.getElementById('menu');
				menu.onpointerleave = menu.onmouseleave = () => {};
				const take = () => log.splice(0).filter(e => !/out@/.test(e)).join(' ');
				</script>`)
			if err := p.Do(func(c *Context) {
				press := MouseInit{X: 20, Y: 20, Button: 0, ClickCount: 1, Buttons: 1}
				c.MouseEvent("mousePressed", press)
				_, _ = c.Evaluate("log.length = 0")
				c.MouseEvent("mouseMoved", MouseInit{X: 20, Y: -10, Buttons: 1})
				_, _ = c.Evaluate("window.during = take()")
				c.MouseEvent("mouseReleased", MouseInit{X: 20, Y: -10, ClickCount: 1})
				_, _ = c.Evaluate("window.after = take()")
				press.Y = 60
				c.MouseEvent("mouseMoved", MouseInit{X: 20, Y: 60})
				c.MouseEvent("mousePressed", press)
			}); err != nil {
				t.Fatal(err)
			}
			expectEval(t, p, [][2]string{
				{"during", tc.during}, {"after", tc.after},
				{"menu.hasPointerCapture(1) || menu.matches(':hover')", "false"},
				{`log.filter(e => /^(pointerover|pointerdown|mousedown)@/.test(e)).join(' ')`, "pointerover@other<HTML pointerdown@other mousedown@other"},
			})
		})
	}
}

func TestWheelEvents(t *testing.T) {
	p := inputTestPage(t, inputBoxes+`<div style="height:3000px"></div>`)
	_ = p.Do(func(c *Context) {
		c.MouseEvent("mouseWheel", MouseInit{X: 60, Y: 40, DeltaY: 30})
		_, _ = c.Evaluate(`document.getElementById('box').addEventListener('wheel', e => e.preventDefault())`)
		c.MouseEvent("mouseWheel", MouseInit{X: 60, Y: 40, DeltaX: -7, DeltaY: 30})
	})
	expectEval(t, p, [][2]string{
		// window listeners are passive by default: the first wheel is not
		// cancelable and scrolls; the box's listener cancels the second
		{`evs.map(e => [e.type, e.cancelable, e.deltaX, e.deltaY, e.deltaMode, e.wheelDeltaX, e.wheelDeltaY, e.wheelDelta, e.button, e.which, e.sourceCapabilities].join('/')).join()`,
			"wheel/false/0/30/0/0/-120/-120/0/0/,wheel/true/-7/30/0/120/-120/-120/0/0/"},
		{`scrollY`, "30"},
		{`(e => [e.wheelDelta, e.wheelDeltaX, e.wheelDeltaY].join())(new WheelEvent('wheel', {deltaY: 30, deltaX: -7.5}))`, "30,-7,30"},
		{`(e => [e.wheelDelta, e.wheelDeltaX, e.wheelDeltaY].join())(new WheelEvent('wheel', {deltaY: 30, wheelDeltaY: 5, wheelDeltaX: 9}))`, "5,9,5"},
	})
}

func TestKeyboardActivationAndTab(t *testing.T) {
	p := inputTestPage(t, `<!DOCTYPE html><button id=b1>one</button><form id=f><input id=fi><button id=fb>go</button></form>
<label id=lb for=cb>check</label><input type=checkbox id=cb>
<script>document.getElementById('f').onsubmit = e => e.preventDefault();
for (const id of ['b1', 'fb', 'cb', 'lb']) document.getElementById(id).addEventListener('click', e => (window.clicks = window.clicks || []).push(
  [id, e.isTrusted, e.pointerId, e.pointerType, e.detail, e.clientX, e.sourceCapabilities === null].join('/')));</script>`)
	key := func(c *Context, k KeyInit) { c.KeyDown(k); c.KeyUp(k) }
	_ = p.Do(func(c *Context) {
		c.Focus(c.byID("b1"))
		key(c, KeyInit{Key: "Enter", Code: "Enter", KeyCode: 13, Text: "\r"})
		key(c, KeyInit{Key: " ", Code: "Space", KeyCode: 32, Text: " "})
		c.Focus(c.byID("fi"))
		key(c, KeyInit{Key: "Enter", Code: "Enter", KeyCode: 13, Text: "\r"})
		_, _ = c.Evaluate(`document.getElementById('lb').click()`)
	})
	expectEval(t, p, [][2]string{
		// Enter clicks on keypress, Space on keyup; implicit submission
		// clicks the default button; all trusted with no pointer
		{`clicks.join(' ')`, "b1/true/-1//0/0/true b1/true/-1//0/0/true fb/true/-1//0/0/true lb/false/-1//0/0/true cb/false/-1//0/0/false"},
		{`log.filter(l => /key|click/.test(l)).slice(0, 6).join(' ')`, "keydown@b1 click@b1 keyup@b1 keydown@b1 keyup@b1 click@b1"},
	})
	// Tab past the last control leaves the page and comes back to no
	// element; Shift+Tab past the first comes back to the last
	_ = p.Do(func(c *Context) {
		c.Focus(c.byID("cb"))
		_, _ = c.Evaluate(`log.length = 0; evs.length = 0`)
		key(c, KeyInit{Key: "Tab", Code: "Tab", KeyCode: 9})
		_, _ = c.Evaluate(`window.after1 = document.activeElement.nodeName`)
		key(c, KeyInit{Key: "Tab", Code: "Tab", KeyCode: 9})
		key(c, KeyInit{Key: "Tab", Code: "Tab", KeyCode: 9, Modifiers: 8})
	})
	expectEval(t, p, [][2]string{
		{`log.join(' ')`, "keydown@cb blur@cb blur@window focus@window focus@window keyup@BODY keydown@BODY focus@b1 keyup@b1 " +
			"keydown@b1 blur@b1 blur@window focus@window focus@cb keyup@cb"},
		{`after1`, "BODY"},
		{`evs.filter(e => e instanceof FocusEvent).map(e => e.sourceCapabilities ? 'c' : 'n').join('')`, "ncnc"},
	})
}

func TestInputDeviceCapabilities(t *testing.T) {
	_, p := newTestPage(t)
	expectEval(t, p, [][2]string{
		{`(c => [c.firesTouchEvents, c instanceof InputDeviceCapabilities, InputDeviceCapabilities.length].join())(new InputDeviceCapabilities())`, "false,true,0"},
		{`new InputDeviceCapabilities({firesTouchEvents: 1}).firesTouchEvents`, "true"},
		{`(c => new MouseEvent('x', {sourceCapabilities: c}).sourceCapabilities === c)(new InputDeviceCapabilities())`, "true"},
		{`String(new UIEvent('x').sourceCapabilities)`, "null"},
		{`try { new MouseEvent('x', {sourceCapabilities: {}}) } catch (e) { e.message }`,
			"Failed to construct 'MouseEvent': Failed to read the 'sourceCapabilities' property from 'UIEventInit': Failed to convert value to 'InputDeviceCapabilities'."},
		{`try { InputDeviceCapabilities() } catch (e) { e.constructor.name }`, "TypeError"},
		{`[new MouseEvent('x', {button: -1}).button, new MouseEvent('x', {button: -1}).which, new PointerEvent('x', {button: -1}).button, new MouseEvent('x', {button: -2}).which].join()`,
			"0,0,-1,4294967295"},
		{`(e => [e.fromElement === document.body, e.toElement].join())(new MouseEvent('mouseover', {relatedTarget: document.body}))`, "true,"},
		{`(e => [e.fromElement, e.toElement === document.body].join())(new MouseEvent('mouseout', {relatedTarget: document.body}))`, ",true"},
		{`String(new UIEvent('x').pseudoTarget)`, "null"},
		{`new PointerEvent('pointermove').getCoalescedEvents().length + new PointerEvent('x').getPredictedEvents().length`, "0"},
	})
}

// The embedder's context menu is the default action of contextmenu.
func TestContextMenuEvent(t *testing.T) {
	p := inputTestPage(t, inputBoxes+`<script>document.getElementById('btn').oncontextmenu = e => e.preventDefault()</script>`)
	var menus []string
	stop := p.Subscribe(func(ev Event) {
		if ev, ok := ev.(ContextMenuEvent); ok && ev.Context != nil {
			menus = append(menus, ev.Target.Data)
		}
	})
	defer stop()
	_ = p.Do(func(c *Context) {
		for _, id := range []string{"inner", "btn"} {
			b := c.box(c.byID(id))
			m := MouseInit{X: b.x + 2, Y: b.y + 2, Button: 2, ClickCount: 1, Buttons: 2}
			c.MouseEvent("mousePressed", m)
			m.Buttons = 0
			c.MouseEvent("mouseReleased", m)
		}
		// the left button opens none
		b := c.box(c.byID("box"))
		c.MouseEvent("mousePressed", MouseInit{X: b.x + 2, Y: b.y + 2, ClickCount: 1, Buttons: 1})
		c.MouseEvent("mouseReleased", MouseInit{X: b.x + 2, Y: b.y + 2, ClickCount: 1})
	})
	if len(menus) != 1 || menus[0] != "span" {
		t.Fatalf("context menus over %v, want one over the span (the button's is canceled)", menus)
	}
}
