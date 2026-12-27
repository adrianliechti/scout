package browser

import (
	"math"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/layout"
)

// Trusted mouse input. A mouse at a viewport point produces Chrome's
// sequence of pointer and compatibility mouse events (Pointer Events,
// UI Events), with Chrome's attribute values: screen coordinates include
// the window's place on the screen, offsetX/Y are relative to the
// target's padding edge, the "no button" value is -1 (0 for MouseEvent
// .button, 0 for which), boundary events carry their relatedTarget, enter
// and leave events go only where someone listens for them, and pointer
// capture retargets the pointer.

// MouseInit carries pointer details for synthesized mouse events.
type MouseInit struct {
	X, Y float64
	// Button is the button pressed or released: 0 left, 1 middle, 2 right,
	// 3 back, 4 forward.
	Button int
	// Buttons are the buttons held down once the event happened, as
	// MouseEvent.buttons has them (left 1, right 2, middle 4, back 8,
	// forward 16).
	Buttons int
	// ClickCount is the detail of mousedown, mouseup and click; a release
	// without one clicks nothing, as in Chrome.
	ClickCount int
	Modifiers  int // CDP bit field: Alt=1, Ctrl=2, Meta=4, Shift=8
	// Force is the pressure while a button is down (CDP's force); NaN for
	// a mouse that reports none, whose pressure is 0.5.
	Force float64
	// DeltaX and DeltaY are the scroll amounts of mouseWheel, in pixels.
	DeltaX, DeltaY float64
	touch          *tapContact // non-nil for a finger and its compatibility events
}

// ButtonBit returns the MouseEvent.buttons bit of a button.
func ButtonBit(button int) int {
	switch button {
	case 0:
		return 1
	case 1:
		return 4
	case 2:
		return 2
	case 3:
		return 8
	case 4:
		return 16
	}
	return 0
}

// mouseState is what the page knows of the mouse.
type mouseState struct {
	known   bool    // it has been over the page
	x, y    float64 // its last viewport position (movementX/Y)
	buttons int     // the buttons held down
	// noCompat is the PREVENT MOUSE EVENT flag: pointerdown was canceled,
	// so no mousedown, mousemove or mouseup until the buttons are up.
	noCompat bool
	// Context.hovered and pressed are where the element under the mouse, and
	// the pressed one, were removed from (statesRemoved)
	hoverLost, pressLost bool
	capture              *html.Node // the element with pointer capture
	selecting            bool       // a primary press is selecting text in a control
	collapse             bool       // collapse an existing selection on release unless dragged
	anchor               int        // UTF-16 offset at the start of the drag
	field                fieldSelection
	// the range input the primary button moves, and its value before
	// (slider.go)
	slider     *html.Node
	sliderFrom string
	part       partPlace // the part of an input it is over (input_parts.go)
	pressed    partPlace // the one the primary button pressed
	spin       spinPress
	spinGen    int            // counts the presses on arrows
	resizing   resizeDrag     // the box it resizes (resizer.go)
	last       *html.Node     // pressed last: its scroller scrolls with the keys
	list       *html.Node     // the list box it selects in (keys.go)
	text       mouseSelection // the page's text selected (mouse_select.go)
	// the element the wheel scrolled last (nil: the viewport), and the part
	// of a device pixel it is to scroll yet
	wheeled   *html.Node
	wheelRest [2]float64
}

// mouseEv describes one trusted mouse or pointer event.
type mouseEv struct {
	typ     string
	target  *html.Node
	related *html.Node
	button  int // the button that changed; -1 for none
	detail  int
	move    bool // movementX/Y are the distance from the last position
}

func isPointerEventType(typ string) bool {
	return strings.HasPrefix(typ, "pointer") || typ == "gotpointercapture" || typ == "lostpointercapture"
}

// newMouseEvent creates a trusted event of the mouse at m.
func (c *Context) newMouseEvent(e mouseEv, m MouseInit) *js.Object {
	typ := e.typ
	pointer := isPointerEventType(typ)
	clickLike := typ == "click" || typ == "auxclick" || typ == "contextmenu"
	drag := strings.HasPrefix(typ, "drag") || typ == "drop"
	enterLeave := !drag && (strings.HasSuffix(typ, "enter") || strings.HasSuffix(typ, "leave"))
	class := "MouseEvent"
	cancelable := !enterLeave && typ != "pointerrawupdate" && typ != "gotpointercapture" && typ != "lostpointercapture"
	switch {
	case pointer, clickLike:
		class = "PointerEvent"
	case drag:
		class = "DragEvent"
		cancelable = typ != "dragleave" && typ != "dragend"
	case typ == "wheel":
		class = "WheelEvent"
		cancelable = c.wheelBlocking()
	}
	ev := c.newEventObject(class, typ, !enterLeave, cancelable)
	es := c.events.Get(ev)
	es.composed = !enterLeave
	es.trusted = true
	x, y := m.X, m.Y
	if clickLike {
		// click is made from the compatibility mouse event: whole pixels
		x, y = math.Floor(x), math.Floor(y)
	}
	c.setMouseCoords(es, x, y, clickLike)
	f := es.fields
	f["view"] = c.window().Value()
	f["button"] = js.Int(int64(e.button))
	f["buttons"] = js.Int(int64(m.Buttons))
	f["detail"] = js.Int(int64(e.detail))
	f["altKey"] = js.Bool(m.Modifiers&1 != 0)
	f["ctrlKey"] = js.Bool(m.Modifiers&2 != 0)
	f["metaKey"] = js.Bool(m.Modifiers&4 != 0)
	f["shiftKey"] = js.Bool(m.Modifiers&8 != 0)
	if e.move && m.touch == nil && c.mouse.known {
		f["movementX"] = js.Number(x - c.mouse.x)
		f["movementY"] = js.Number(y - c.mouse.y)
	}
	if e.related != nil {
		f["relatedTarget"] = c.wrap(e.related)
	}
	if pointer || clickLike {
		if m.touch != nil {
			f["pointerId"], f["pointerType"] = js.Int(int64(m.touch.id)), js.Str("touch")
			if m.Buttons != 0 {
				f["width"], f["height"] = js.Int(2), js.Int(2)
			}
		} else {
			f["pointerId"] = js.Int(1)
			f["pointerType"] = js.Str("mouse")
		}
	}
	if pointer {
		f["isPrimary"] = js.Bool(true)
		f["persistentDeviceId"] = js.Int(1)
		if m.Buttons != 0 {
			p := m.Force
			if math.IsNaN(p) {
				p = 0.5
			}
			f["pressure"] = js.Number(float64(float32(p)))
		}
	} else if typ != "wheel" {
		f["sourceCapabilities"] = js.Bool(m.touch != nil) // the window's capabilities object
	}
	if typ == "wheel" {
		f["deltaX"], f["deltaY"] = js.Number(m.DeltaX), js.Number(m.DeltaY)
		tick := func(d float64) int64 {
			switch {
			case d > 0:
				return -120
			case d < 0:
				return 120
			}
			return 0
		}
		f["wheelDeltaX"], f["wheelDeltaY"] = js.Int(tick(m.DeltaX)), js.Int(tick(m.DeltaY))
	}
	return ev
}

// fireMouse dispatches a trusted mouse or pointer event; false if canceled.
func (c *Context) fireMouse(e mouseEv, m MouseInit) bool {
	if e.target == nil || c.disposed {
		return true
	}
	if m.touch != nil {
		if m.touch.compat && isPointerEventType(e.typ) {
			return true
		}
		if e.typ == "pointerup" {
			c.notifyActivation()
		}
	} else if e.typ == "mousedown" || e.typ == "pointerdown" {
		c.notifyActivation()
	}
	if e.typ == "pointerdown" {
		c.interactions++ // performance.interactionCount: a tap or click
	}
	switch e.typ {
	case "mousedown", "mouseup", "click", "auxclick", "dblclick":
		if isFormControl(e.target) && !isTag(e.target, "fieldset") && c.isDisabled(e.target) {
			return true
		}
	case "mousemove", "mouseover", "mouseout", "mouseenter", "mouseleave",
		"pointermove", "pointerover", "pointerout", "pointerenter", "pointerleave", "pointerrawupdate":
		if c.unheard() {
			return true
		}
	}
	return c.dispatch(c.wrap(e.target).Object(), c.newMouseEvent(e, m))
}

// setMouseCoords sets the coordinates of a mouse event at the viewport
// point (x, y); whole floors them to pixels, as a click's are.
func (c *Context) setMouseCoords(es *eventState, x, y float64, whole bool) {
	ox, oy, zoom := c.screenOrigin()
	sx, sy := c.windowScroll()
	num := func(v float64) js.Value {
		if whole {
			v = math.Floor(v)
		}
		return js.Number(v)
	}
	f := es.fields
	f["clientX"], f["x"] = num(x), num(x)
	f["clientY"], f["y"] = num(y), num(y)
	f["screenX"], f["screenY"] = num(x*zoom+ox), num(y*zoom+oy)
	f["pageX"], f["pageY"] = num(x+sx), num(y+sy)
}

// mouseRelation is where a mouse event is in its target, from the layout at
// the first time a script asks.
type mouseRelation struct {
	target        js.Value
	offset, layer [2]float64
}

// mouseRelative returns offsetX, offsetY, layerX or layerY of a mouse
// event: whole pixels, but for the offsets of a pointer event.
func (c *Context) mouseRelative(es *eventState, name string) float64 {
	r := es.mouse
	if r == nil || r.target != es.target {
		r = &mouseRelation{target: es.target}
		es.mouse = r
		num := func(k string) float64 { return toNum(nilToNull(es.fields[k])) }
		px, py := num("pageX"), num("pageY")
		r.offset, r.layer = [2]float64{px, py}, [2]float64{px, py}
		if n := c.nodeArg(es.target); n != nil && n.Type == html.ElementNode {
			if h := c.layoutHome(n); h != nil {
				if x, y, ok := h.offsetIn(n, num("clientX"), num("clientY")); ok {
					lx, ly := h.layerOrigin(n)
					r.offset, r.layer = [2]float64{x, y}, [2]float64{px - lx, py - ly}
				}
			}
		}
	}
	v := &r.offset
	if strings.HasPrefix(name, "layer") {
		v = &r.layer
	}
	x := v[0]
	if strings.HasSuffix(name, "Y") {
		x = v[1]
	}
	switch {
	case v == &r.layer:
		return math.Floor(x)
	case es.class == "PointerEvent":
		return math.Floor(x*64+1e-6) / 64
	}
	return math.Round(x)
}

// offsetIn returns where a viewport point is in the padding box of n, as
// offsetX and offsetY tell it; ok is false for an element without a box.
// Of an inline box it is the place in the block that contains it, and of a
// shape that in its drawing.
func (c *Context) offsetIn(n *html.Node, x, y float64) (ox, oy float64, ok bool) {
	b := c.lyBox(n)
	for b == nil && n.Namespace == "svg" && n.Parent != nil && n.Parent.Type == html.ElementNode {
		n = n.Parent
		b = c.lyBox(n)
	}
	if b == nil {
		return 0, 0, false
	}
	if !b.Fixed() {
		sx, sy := c.windowScroll()
		x, y = x+sx, y+sy
	}
	if lx, ly, ok := b.Xform().Inverse(x, y); ok {
		x, y = lx, ly
	}
	r := layerBox(b).BorderBox()
	return x - r.X - b.Border[layout.Left], y - r.Y - b.Border[layout.Top], true
}

// layerBox is the box whose corner the positions in b are relative to: for
// an inline box that of its lines.
func layerBox(b *layout.Box) *layout.Box {
	if b.IsInline() && !b.IsReplaced() {
		if cb := b.Container(); cb != nil {
			return cb
		}
	}
	return b
}

// layerOrigin is the page position of the layer n paints in (that of its
// nearest positioned, transformed, translucent... ancestor), which layerX
// and layerY are relative to; the document for most elements.
func (c *Context) layerOrigin(n *html.Node) (float64, float64) {
	root := documentElement(c.doc)
	for p := n; p != nil && p != root && p.Type == html.ElementNode; p = c.cssInheritParent(p) {
		b := c.lyBox(p)
		if b == nil || b.Style == nil {
			continue
		}
		if st := b.Style; st.Position != layout.PositionStatic || b.Transformed() || st.Opacity < 1 || st.Isolated {
			r := layerBox(b).BorderBox()
			x, y := b.Xform().Point(r.X, r.Y)
			if b.Fixed() {
				sx, sy := c.windowScroll()
				x, y = x+sx, y+sy
			}
			return x, y
		}
	}
	return 0, 0
}

// paddingOrigin is the viewport position of n's padding edge.
func (c *Context) paddingOrigin(n *html.Node) (float64, float64) {
	if n == nil || n.Type != html.ElementNode {
		return 0, 0
	}
	b := c.box(n)
	if lb := c.lyBox(n); lb != nil {
		return b.x + lb.Border[layout.Left], b.y + lb.Border[layout.Top]
	}
	return b.x, b.y
}

// MouseEvent handles a CDP-style mouse event (mouseMoved, mousePressed,
// mouseReleased, mouseWheel) at a point of the synthetic layout. While an
// HTML drag is in progress the input goes to the drag-and-drop processing
// model instead (dnd.go).
func (c *Context) MouseEvent(kind string, m MouseInit) {
	if c.popupMouse(kind, m) {
		return
	}
	if c.dragInput(kind, m) {
		return
	}
	c.mouseInput(kind, m, inputRoute{root: c})
	if kind == "mouseMoved" {
		c.dragMoved(m)
	}
}

// inputRoute is the document pointer input entered (root) and the origin
// of the document it was routed to in root's viewport.
type inputRoute struct {
	root   *Context
	ox, oy float64
}

// frameDoc returns the document of a frame element whose content is under
// the pointer, and the origin of its viewport in c's.
func (c *Context) frameDoc(n *html.Node) (*Context, float64, float64) {
	if n == nil || !isFrameElement(n) {
		return nil, 0, 0
	}
	f := c.frameOf(n)
	if f == nil || f.ctx == nil || f.ctx.disposed || !f.ctx.hasRealm() || f.ctx.doc == nil {
		return nil, 0, 0
	}
	ox, oy := c.paddingOrigin(n)
	if lb := c.lyBox(n); lb != nil {
		ox += lb.Padding[layout.Left]
		oy += lb.Padding[layout.Top]
	}
	return f.ctx, ox, oy
}

// mouseInput delivers pointer input at a point of c's viewport to the
// innermost document under it: over a frame, the frame's document gets the
// input (and the frame element only the boundary events), unless an
// element of c's has pointer capture. A release goes to the document that
// got the press.
func (c *Context) mouseInput(kind string, m MouseInit, in inputRoute) {
	if kind == "mouseReleased" && c.pressFrame != nil {
		fe := c.pressFrame
		c.pressFrame = nil
		if ch, ox, oy := c.frameDoc(fe); ch != nil && ch == c.pressDoc {
			m.X, m.Y = m.X-ox, m.Y-oy
			ch.mouseInput(kind, m, inputRoute{in.root, in.ox + ox, in.oy + oy})
			return
		}
	}
	if kind == "mouseMoved" && c.pressFrame != nil && m.Buttons != 0 {
		// (a press in a frame keeps the mouse there)
		if ch, ox, oy := c.frameDoc(c.pressFrame); ch != nil && ch == c.pressDoc {
			m.X, m.Y = m.X-ox, m.Y-oy
			ch.mouseInput(kind, m, inputRoute{in.root, in.ox + ox, in.oy + oy})
			return
		}
	}
	var hit *html.Node
	if m.touch != nil {
		hit = m.touch.hit(c)
	} else {
		hit = c.hitTest(m.X, m.Y)
	}
	if root := documentElement(c.doc); hit == nil && c.mouse.buttons != 0 && c.isRendered(root) {
		// the mouse is out of the viewport with a button down
		switch kind {
		case "mouseMoved":
			c.mouseMove(root, m)
		case "mouseReleased":
			c.mouseRelease(root, m, in) // (a move there leaves the document)
		}
		return
	}
	if hit == nil {
		switch kind {
		case "mouseMoved":
			c.mouseMove(nil, m)
		case "mouseReleased":
			// A press in the viewport can end outside it, with or without capture.
			if c.mouse.buttons != 0 {
				c.mouseRelease(nil, m, in)
			}
		}
		return
	}
	var child *Context
	var ox, oy float64
	if t := c.mouse.capture; t == nil || !c.isConnected(t) {
		if child, ox, oy = c.frameDoc(hit); child != nil && (c.mouse.resizing.n != nil || c.resizerAt(hit, m.X, m.Y) != nil) {
			child, ox, oy = nil, 0, 0 // (on the frame's own corner)
		}
	}
	cm := m
	cm.X, cm.Y = m.X-ox, m.Y-oy
	cin := inputRoute{in.root, in.ox + ox, in.oy + oy}
	if kind == "mouseMoved" && c.hoverDoc != nil && c.hoverDoc != child {
		c.hoverDoc.pointerLeft(m)
		c.hoverDoc = nil
	}
	if child != nil {
		c.setHover(hit, m, -1, moveButton(m.Buttons))
		c.mouse.known, c.mouse.x, c.mouse.y = true, m.X, m.Y
	} else {
		c.mediaPointer(kind, m, hit) // (media controls: media_controls.go)
	}
	switch kind {
	case "mouseMoved":
		if child != nil {
			c.hoverDoc = child
			child.mouseInput(kind, cm, cin)
			return
		}
		c.mouseMove(hit, m)
	case "mousePressed":
		if child != nil {
			c.hoverDoc = child
			c.pressFrame, c.pressDoc = hit, child
			child.mouseInput(kind, cm, cin)
			return
		}
		c.mousePress(hit, m, in)
	case "mouseReleased":
		c.mouseRelease(hit, m, in)
	case "mouseWheel":
		if child != nil {
			child.mouseInput(kind, cm, cin)
			return
		}
		c.mouseWheel(hit, m)
	}
}

// pointerLeft fires the boundary events of the pointer leaving c's
// document, whether for its parent frame or for the browser controls.
func (c *Context) pointerLeft(m MouseInit) {
	if c.disposed || !c.hasRealm() {
		return
	}
	if c.hoverDoc != nil {
		c.hoverDoc.pointerLeft(m)
		c.hoverDoc = nil
	}
	c.setHover(nil, m, -1, moveButton(m.Buttons))
	c.mouse.known = false
}

// pointerTarget is the target of the mouse's pointer events: the element
// with pointer capture, else the element under it.
func (c *Context) pointerTarget(hit *html.Node) *html.Node {
	if t := c.mouse.capture; t != nil && c.isConnected(t) {
		return t
	}
	if t := c.mouse.spin.n; t != nil && c.isConnected(t) {
		return t // (the arrows of a number, while pressed)
	}
	return hit
}

// moveButton is the button of a move: none, or the first one held down
// (MouseEvent.which is 1 while dragging with the left button).
func moveButton(buttons int) int {
	for _, b := range []int{0, 1, 2, 3, 4} {
		if buttons&ButtonBit(b) != 0 {
			return b
		}
	}
	return -1
}

// mouseMove moves the mouse over hit, the element under it.
func (c *Context) mouseMove(hit *html.Node, m MouseInit) {
	c.processPendingCapture(m, -1)
	target := c.pointerTarget(hit)
	if target == nil {
		c.pointerLeft(m)
		return
	}
	if c.wantsRawUpdate() {
		c.fireMouse(mouseEv{typ: "pointerrawupdate", target: target, button: -1, move: true}, m)
	}
	c.setHover(target, m, -1, moveButton(m.Buttons))
	c.hoverPart(target, m)
	c.fireMouse(mouseEv{typ: "pointermove", target: target, button: -1, move: true}, m)
	if !c.mouse.noCompat || m.Buttons == 0 {
		c.fireMouse(mouseEv{typ: "mousemove", target: target, button: moveButton(m.Buttons), move: true}, m)
	}
	if c.mouse.selecting && m.Buttons&1 != 0 {
		c.dragFieldSelection(m)
	}
	if c.mouse.text.active && m.Buttons&1 != 0 && !c.disposed {
		c.selectMove(m)
	}
	if c.mouse.slider != nil && m.Buttons&1 != 0 {
		c.slideTo(c.mouse.slider, m)
	}
	if c.mouse.resizing.n != nil && m.Buttons&1 != 0 {
		c.resizeTo(m)
	}
	if c.mouse.list != nil && m.Buttons&1 != 0 && !c.disposed {
		c.dragListBox(m)
	}
	c.mouse.known, c.mouse.x, c.mouse.y = true, m.X, m.Y
}

// mousePress presses m.Button over hit; a press of the primary button
// whose mousedown is not canceled may start a drag (dnd.go).
func (c *Context) mousePress(hit *html.Node, m MouseInit, in inputRoute) {
	c.processPendingCapture(m, -1)
	target := c.pointerTarget(hit)
	c.setHover(target, m, -1, moveButton(c.mouse.buttons))
	m.Buttons |= ButtonBit(m.Button)
	chorded := c.mouse.buttons != 0
	c.mouse.buttons = m.Buttons
	c.mouse.known, c.mouse.x, c.mouse.y = true, m.X, m.Y
	if chorded {
		// another button of a pressed mouse: a pointermove
		c.fireMouse(mouseEv{typ: "pointermove", target: target, button: m.Button}, m)
		if !c.mouse.noCompat {
			c.fireMouse(mouseEv{typ: "mousedown", target: target, button: m.Button, detail: m.ClickCount}, m)
		}
		return
	}
	c.pressed, c.mouse.pressLost, c.mouse.last = target, false, target
	c.mouse.selecting, c.mouse.collapse = false, false
	c.mouse.resizing, c.mouse.pressed, c.mouse.spin = resizeDrag{}, partPlace{}, spinPress{}
	*in.root.dragSlot() = nil
	corner := c.resizerAt(target, m.X, m.Y)
	if m.Button == 0 {
		c.mouse.pressed = c.partAt(target, m.X, m.Y)
	}
	up := ancestorsOf(target)
	ok := c.fireMouse(mouseEv{typ: "pointerdown", target: target, button: m.Button}, m)
	c.lightDismiss(target, m, true) // (top_layer.go)
	target = c.stillThere(up)
	if !ok {
		c.mouse.noCompat = true
	} else {
		ok = c.fireMouse(mouseEv{typ: "mousedown", target: target, button: m.Button, detail: m.ClickCount}, m)
	}
	if ok && !c.disposed && corner != nil && c.pressResizer(corner, m) {
		ok = false
	}
	if ok && !c.disposed && c.isConnected(target) {
		c.mouseDownDefault(target)
		if !c.disposed && c.isConnected(target) && !c.pressPart(target, m) &&
			!c.pressField(target, m) && !c.pressSlider(target, m) &&
			!c.pressListBox(target, m) &&
			(c.inControl(target) || !c.selectPress(target, m)) && !c.disposed {
			c.dragPress(target, m, in)
		}
		if !c.disposed && c.isConnected(target) {
			c.popupPress(target, m)
		}
	}
	if m.Button == 2 && !c.contextMenuOnMouseUp() && !c.disposed {
		c.contextMenu(target, m)
	}
}

// contextMenu fires contextmenu at target. Unless a listener cancels it,
// the embedder shows its context menu (ContextMenuEvent).
func (c *Context) contextMenu(target *html.Node, m MouseInit) {
	if target == nil {
		return
	}
	if c.fireMouse(mouseEv{typ: "contextmenu", target: target, button: 2}, m) && !c.disposed {
		c.page.emit(ContextMenuEvent{Context: c, Target: target})
	}
}

// fieldOffset maps a viewport point to the nearest insertion point in
// the control, undoing its CSS transform and both levels of scrolling.
func (c *Context) fieldOffset(n *html.Node, m MouseInit) (int, bool) {
	b := c.lyBox(n)
	if b == nil || b.Field == nil {
		return 0, false
	}
	if b.Style.ControlPlaceholder {
		return 0, true
	}
	x, y := m.X, m.Y
	if !b.Fixed() {
		sx, sy := c.windowScroll()
		x, y = x+sx, y+sy
	}
	x, y, ok := b.Xform().Inverse(x, y)
	if !ok {
		return 0, false
	}
	r := b.FieldBox()
	sx, sy := b.ScrollOffset()
	x, y = b.FieldPoint(x-r.X+sx, y-r.Y+sy)
	index := 0
	if b.Field.LineHeight > 0 {
		index = int(math.Floor(y / b.Field.LineHeight))
	}
	line := b.Field.Lines[max(0, min(index, len(b.Field.Lines)-1))]
	return line.OffsetAt(x), true
}

func (c *Context) pressField(n *html.Node, m MouseInit) bool {
	if m.Button != 0 || n != c.focused || !hasSelectableText(n) {
		return false
	}
	c.selectionToField(n)
	pos, ok := c.fieldOffset(n, m)
	if !ok {
		return false
	}
	fs := &c.mouse.field
	was := *fs
	*fs = fieldSelection{from: pos, to: pos}
	fs.before[0], fs.before[1] = c.textSelection(n)
	switch start, end := fs.before[0], fs.before[1]; {
	case m.ClickCount >= 3:
		fs.unit = selectParagraphs
	case m.ClickCount == 2:
		fs.unit = selectWords
	case m.Modifiers&8 != 0:
		// what the mouse selected last goes on in its units
		if was.in == n && was.made == fs.before {
			fs.unit, fs.from, fs.to = was.unit, was.from, was.to
		} else {
			fs.from, _ = c.selectionEnds(n)
			fs.to = fs.from
		}
	case start <= pos && pos < end && inputType(n) != "password":
		// A press inside the selection can drag its text (dnd.go).
		c.mouse.anchor, c.mouse.collapse = pos, true
		return false
	}
	if fs.in = n; m.ClickCount >= 2 {
		fs.from, fs.to = c.fieldUnit(n, pos, fs.unit)
	}
	c.mouse.selecting = true
	c.selectFieldTo(n, pos)
	c.restartCaret(n)
	return true
}

// fieldSelection is the selection of a text control the mouse made last.
type fieldSelection struct {
	in           *html.Node
	unit         selectUnit
	from, to     int    // what the press selected, that it extends from
	made, before [2]int // what is selected, and was before the press
}

// fieldUnit returns the word or paragraph of a field at pos.
func (c *Context) fieldUnit(n *html.Node, pos int, unit selectUnit) (int, int) {
	text := c.fieldText(n)
	at := byteOffset16(text, pos)
	switch {
	case unit == selectChars:
		return pos, pos
	case isTag(n, "input") && (unit == selectParagraphs || inputType(n) == "password"):
		return 0, utf16Len(text)
	case unit == selectParagraphs:
		from, to := strings.LastIndexByte(text[:at], '\n')+1, len(text)
		if i := strings.IndexByte(text[at:], '\n'); i >= 0 {
			to = at + i + 1
		}
		return utf16Len(text[:from]), utf16Len(text[:to])
	}
	words := js.Words(text)
	for i, w := range words {
		if at < w.End || i == len(words)-1 {
			return utf16Len(text[:w.Start]), utf16Len(text[:w.End])
		}
	}
	return pos, pos
}

// selectFieldTo extends the selection the mouse makes in a field to pos.
func (c *Context) selectFieldTo(n *html.Node, pos int) {
	fs := &c.mouse.field
	from, to := c.fieldUnit(n, pos, fs.unit)
	if anchor := fs.from; pos < anchor {
		c.selectFrom(n, fs.to, from)
	} else {
		c.selectFrom(n, anchor, max(fs.to, to))
	}
	c.edits.open = nil
	fs.made[0], fs.made[1] = c.textSelection(n)
}

func (c *Context) dragFieldSelection(m MouseInit) {
	if c.disposed || c.pressed == nil || c.pressed != c.focused {
		return
	}
	if pos, ok := c.fieldOffset(c.pressed, m); ok {
		c.selectFieldTo(c.pressed, pos)
	}
}

// inControl reports whether an element is a form control or in one, where
// no selection of the page's text starts.
func (c *Context) inControl(n *html.Node) bool {
	for p := n; p != nil && p.Type == html.ElementNode; p = c.cssInheritParent(p) {
		if isFormControl(p) || isTag(p, "button", "select", "option", "textarea") {
			return true
		}
	}
	return false
}

// mouseDownDefault runs mousedown's default actions: focus moves to the
// nearest focusable ancestor (or away). (A press on content then starts a
// selection: selectPress.)
func (c *Context) mouseDownDefault(target *html.Node) {
	how := focusHow{mouse: true}
	c.focus.keyed = false
	if !c.focusInto(how) {
		return
	}
	for p := target; p != nil && p.Type == html.ElementNode; p = c.cssInheritParent(p) {
		if c.isFocusable(p) || c.delegatesFocus(p) && c.focusDelegate(p, true) != nil {
			if c.focusTo(p, how); isDateInput(p) && !c.disposed && c.focused == p {
				c.datePress(p, c.mouse.x, c.mouse.y)
			}
			return
		}
	}
	c.blurFor(how, nil)
	c.focus.start = focusStart{node: target}
}

// contextMenuOnMouseUp reports whether the context menu opens when the
// right button goes up (Windows) rather than down.
func (c *Context) contextMenuOnMouseUp() bool {
	return c.page.profile().UAPlatform == "Windows"
}

// mouseRelease releases m.Button over hit; hover returns there when
// pointer capture ends.
func (c *Context) mouseRelease(hit *html.Node, m MouseInit, in inputRoute) {
	if m.Button == 0 && c.mouse.collapse && c.pressed != nil && c.pressed == c.focused {
		c.selectFrom(c.pressed, c.mouse.anchor, c.mouse.anchor)
		c.mouse.collapse, c.edits.open = false, nil
	}
	if m.Button == 0 && c.mouse.selecting {
		// The window can coalesce the last move into the release.
		if m.X != c.mouse.x || m.Y != c.mouse.y {
			c.dragFieldSelection(m)
		}
		c.mouse.selecting = false
		if fs := &c.mouse.field; !c.disposed && fs.made[0] != fs.made[1] && fs.made != fs.before && c.isConnected(fs.in) {
			c.fireSelect(fs.in)
		}
	}
	c.processPendingCapture(m, -1)
	target := c.pointerTarget(hit)
	c.setHover(target, m, -1, moveButton(c.mouse.buttons))
	m.Buttons &^= ButtonBit(m.Button)
	c.mouse.buttons = m.Buttons
	c.mouse.known, c.mouse.x, c.mouse.y = true, m.X, m.Y
	if m.Buttons != 0 {
		c.fireMouse(mouseEv{typ: "pointermove", target: target, button: m.Button}, m)
		if !c.mouse.noCompat {
			c.fireMouse(mouseEv{typ: "mouseup", target: target, button: m.Button, detail: m.ClickCount}, m)
		}
		return
	}
	*in.root.dragSlot() = nil
	up := ancestorsOf(target)
	c.fireMouse(mouseEv{typ: "pointerup", target: target, button: m.Button}, m)
	if c.lightDismiss(target, m, false) == target && target != nil {
		c.mouse.pressLost = true // (a dialog closed by a click on its backdrop: no click)
	}
	target = c.stillThere(up)
	if !c.mouse.noCompat {
		c.fireMouse(mouseEv{typ: "mouseup", target: target, button: m.Button, detail: m.ClickCount}, m)
	}
	if c.mouse.slider != nil {
		c.releaseSlider()
	}
	if c.mouse.list != nil {
		c.releaseListBox()
	}
	part, spun := c.mouse.pressed, c.mouse.spin.n != nil
	if part.n != nil {
		c.releasePart()
	}
	if c.mouse.resizing.n != nil {
		c.resizeTo(m) // (the window can coalesce the last move into the release)
		c.mouse.resizing = resizeDrag{}
	}
	if !c.disposed {
		c.selectRelease(m)
	}
	c.mouse.noCompat = false
	// implicit release of pointer capture after pointerup
	captured := c.mouse.capture != nil || spun
	if c.evr != nil {
		c.evr.pointerCapture = nil
	}
	c.processPendingCapture(m, m.Button)
	pressed := c.pressed
	if c.mouse.pressLost {
		pressed = nil
	}
	c.pressed, c.mouse.pressLost = nil, false
	if m.Button == 2 && c.contextMenuOnMouseUp() {
		c.contextMenu(target, m)
	}
	if pressed != nil && m.ClickCount > 0 && !c.disposed {
		c.clickAfterRelease(pressed, target, part, m)
	}
	if hit == nil {
		c.pointerLeft(m)
	} else if captured && !c.disposed && c.isConnected(hit) {
		c.setHover(hit, m, m.Button, m.Button) // hover returns to the element under the mouse
	}
}

// ancestorsOf returns n and its ancestors, for stillThere.
func ancestorsOf(n *html.Node) []*html.Node {
	var out []*html.Node
	for ; n != nil; n = n.Parent {
		out = append(out, n)
	}
	return out
}

// stillThere returns the target of a mouse event after its pointer event:
// the first of up, the target and its ancestors before, that is still in
// the document.
func (c *Context) stillThere(up []*html.Node) *html.Node {
	for _, n := range up {
		if c.disposed || c.isConnected(n) {
			return n
		}
	}
	return nil
}

// clickAfterRelease fires click (auxclick for other buttons, and dblclick
// for a second click) at the common ancestor of the press and release
// targets; part is the part of an input that was pressed.
func (c *Context) clickAfterRelease(pressed, target *html.Node, part partPlace, m MouseInit) {
	t := target
	for t != nil && !containsNode(t, pressed) {
		t = t.Parent
	}
	if t == nil || t.Type != html.ElementNode {
		return
	}
	if isFormControl(t) && !isTag(t, "fieldset") && c.isDisabled(t) {
		return
	}
	if m.Button != 0 {
		if c.fireMouse(mouseEv{typ: "auxclick", target: t, button: m.Button, detail: m.ClickCount}, m) && m.Button == 1 && !c.disposed {
			c.middleClick(t, m)
		}
		return
	}
	if c.clicking.get(t) {
		return
	}
	c.clicking.set(t, true)
	ok := c.fireMouse(mouseEv{typ: "click", target: t, button: 0, detail: m.ClickCount}, m)
	c.clicking.del(t)
	if ok && part.n != nil {
		c.clickPart(t, part, m)
	}
	if m.ClickCount == 2 && !c.disposed {
		c.fireMouse(mouseEv{typ: "dblclick", target: t, button: 0, detail: 2}, m)
	}
}

// mouseWheel fires wheel at the element under the mouse and, unless a
// listener canceled it, scrolls.
func (c *Context) mouseWheel(target *html.Node, m MouseInit) {
	ok := c.fireMouse(mouseEv{typ: "wheel", target: target, button: -1}, m)
	if ok && !c.disposed {
		c.wheelScroll(target, m.DeltaX, m.DeltaY)
	}
}

// WheelEvent fires a wheel event at the element at (m.X, m.Y) of the
// viewport, or of a frame's document there, without scrolling: for a
// window that scrolls the viewport by itself (a Compositor's), which
// tells the page where it scrolled with ScrollViewportTo. It reports
// whether a listener canceled the event, which would have kept the page
// from scrolling.
func (c *Context) WheelEvent(m MouseInit) (canceled bool) {
	hit := c.hitTest(m.X, m.Y)
	if hit == nil {
		return false
	}
	if t := c.mouse.capture; t == nil || !c.isConnected(t) {
		if child, ox, oy := c.frameDoc(hit); child != nil {
			cm := m
			cm.X, cm.Y = m.X-ox, m.Y-oy
			return child.WheelEvent(cm)
		}
	}
	return !c.fireMouse(mouseEv{typ: "wheel", target: hit, button: -1}, m)
}

// wheelScroll scrolls the nearest ancestor of n that can scroll in the
// wheel's direction, else the viewport.
func (c *Context) wheelScroll(n *html.Node, dx, dy float64) {
	root := documentElement(c.doc)
	for p := n; p != nil && p.Type == html.ElementNode; p = c.cssInheritParent(p) {
		if p == root || isTag(p, "body") {
			break
		}
		b := c.lyBox(p).ScrollBox() // (a fieldset's content box scrolls)
		if b == nil || b.Style == nil || !b.IsScrollContainer() {
			continue
		}
		if !(dx != 0 && userScrolls(b.Style.OverflowX) || dy != 0 && userScrolls(b.Style.OverflowY)) {
			continue
		}
		mx, my, ok := c.maxScroll(p)
		if !ok {
			continue
		}
		x, y := c.elementScroll(p)
		lo, hi := c.scrollRangeX(p, mx)
		top, bottom := c.scrollRangeY(p, my)
		// the parts of a pixel add up
		m := &c.mouse
		if m.wheeled != p {
			m.wheeled, m.wheelRest = p, [2]float64{}
		}
		nx, ny := math.Min(math.Max(x+dx+m.wheelRest[0], lo), hi), math.Min(math.Max(y+dy+m.wheelRest[1], top), bottom)
		if nx != x || ny != y {
			m.wheelRest = [2]float64{nx - c.snapScroll(nx), ny - c.snapScroll(ny)}
			c.scrollElement(p, nx, ny, scrollByUser)
			return
		}
	}
	ux, uy := c.ViewportUserScrolls()
	if !ux {
		dx = 0
	}
	if !uy {
		dy = 0
	}
	if dx == 0 && dy == 0 {
		return
	}
	m := &c.mouse
	if m.wheeled != nil {
		m.wheeled, m.wheelRest = nil, [2]float64{}
	}
	sx, sy := c.windowScroll()
	nx, ny := sx+dx+m.wheelRest[0], sy+dy+m.wheelRest[1]
	m.wheelRest = [2]float64{nx - c.snapScroll(nx), ny - c.snapScroll(ny)}
	c.scrollViewport(nx, ny, scrollByUser)
}

// ViewportUserScrolls reports whether the user may scroll the viewport
// horizontally and vertically: not on an axis where the overflow it takes
// from the root or the body is hidden or clip (a dialog's scroll lock).
// Scripts may scroll it all the same.
func (c *Context) ViewportUserScrolls() (x, y bool) {
	if n := c.fullscreenElement(); n != nil && n != documentElement(c.doc) {
		return false, false
	}
	n := c.viewportOverflowElement(c.doc)
	if n == nil {
		return true, true
	}
	es := c.cssStyleOf(n, "")
	ok := func(p string) bool {
		v := c.cssGet(es, p)
		return v != "hidden" && v != "clip"
	}
	return ok("overflow-x"), ok("overflow-y")
}

func userScrolls(o layout.Overflow) bool {
	return o == layout.OverflowAuto || o == layout.OverflowScroll
}

// setHover moves the mouse's hover to nw, firing the pointer boundary
// events, then the mouse ones. pbtn and mbtn are their button values.
func (c *Context) setHover(nw *html.Node, m MouseInit, pbtn, mbtn int) {
	old, lost := c.hovered, c.mouse.hoverLost
	if old == nw && !lost {
		return
	}
	if old != nil && !c.isConnected(old) {
		old = nil
	}
	c.hovered, c.mouse.hoverLost = nw, false
	c.boundaryEvents(old, nw, lost, m, "pointer", pbtn)
	if !c.disposed {
		c.boundaryEvents(old, nw, lost, m, "mouse", mbtn)
	}
}

// boundaryEvents fires out at old, leave at the ancestors it left (child
// first), over at nw and enter at the ancestors it entered (parent
// first). Like Chrome, enter and leave go only to nodes listening for
// them, unless an ancestor has a capturing listener. When the element the
// mouse was over is gone (lost), old being the one it was in, no out fires.
func (c *Context) boundaryEvents(old, nw *html.Node, lost bool, m MouseInit, prefix string, btn int) {
	if old != nil && !lost {
		c.fireMouse(mouseEv{typ: prefix + "out", target: old, related: nw, button: btn}, m)
	}
	oldChain, newChain := c.boundaryChain(old), c.boundaryChain(nw)
	i, j := len(oldChain), len(newChain)
	for i > 0 && j > 0 && oldChain[i-1] == newChain[j-1] {
		i--
		j--
	}
	leave, enter := prefix+"leave", prefix+"enter"
	all := c.anyCapturing(oldChain, leave)
	for k := 0; k < i && !c.disposed; k++ {
		if all || c.nodeListens(oldChain[k], leave) {
			c.fireMouse(mouseEv{typ: leave, target: oldChain[k], related: nw, button: btn}, m)
		}
	}
	if nw != nil && !c.disposed {
		c.fireMouse(mouseEv{typ: prefix + "over", target: nw, related: old, button: btn}, m)
	}
	all = c.anyCapturing(newChain, enter)
	for k := j - 1; k >= 0 && !c.disposed; k-- {
		if all || c.nodeListens(newChain[k], enter) {
			c.fireMouse(mouseEv{typ: enter, target: newChain[k], related: old, button: btn}, m)
		}
	}
}

// boundaryChain is n and its flat tree ancestors, the document last.
func (c *Context) boundaryChain(n *html.Node) []*html.Node {
	if n == nil || !c.isConnected(n) {
		return nil
	}
	var out []*html.Node
	for p := n; p != nil && p.Type == html.ElementNode; p = c.cssInheritParent(p) {
		out = append(out, p)
	}
	return append(out, c.doc)
}

// targetsOf returns n's event target objects in every world that has one.
func (c *Context) targetsOf(n *html.Node) []struct {
	w *Context
	o *js.Object
} {
	var out []struct {
		w *Context
		o *js.Object
	}
	for _, w := range c.allWorlds() {
		if o := w.wrapper(n); o != nil {
			out = append(out, struct {
				w *Context
				o *js.Object
			}{w, o})
		}
	}
	return out
}

// nodeListens reports whether n has a listener (or event handler) for typ.
func (c *Context) nodeListens(n *html.Node, typ string) bool {
	if n.Type == html.ElementNode && hasAttr(n, "on"+typ) {
		return true
	}
	for _, t := range c.targetsOf(n) {
		for _, l := range t.w.listeners.Get(t.o) {
			if !l.removed && l.typ == typ {
				return true
			}
		}
	}
	return false
}

// anyCapturing reports whether a node of chain has a capturing listener
// for typ.
func (c *Context) anyCapturing(chain []*html.Node, typ string) bool {
	for _, n := range chain {
		for _, t := range c.targetsOf(n) {
			for _, l := range t.w.listeners.Get(t.o) {
				if !l.removed && l.capture && l.typ == typ {
					return true
				}
			}
		}
	}
	return false
}

// anyListener reports whether something in the document (or the window)
// listens for one of types; blocking limits it to listeners that may
// cancel (not passive).
func (c *Context) anyListener(blocking bool, types ...string) bool {
	listens := func(w *Context, o *js.Object, top bool) bool {
		for _, l := range w.listeners.Get(o) {
			// (handlers of the window, document and body are passive)
			if !l.removed && containsStr(types, l.typ) && (!blocking || !l.passive && !(l.handler && top)) {
				return true
			}
		}
		return false
	}
	worlds := c.allWorlds()
	for _, w := range worlds {
		if w.windowIfMade != nil && listens(w, w.window(), true) { // (without a realm nothing listens)
			return true
		}
	}
	found := false
	root, body := documentElement(c.doc), docBody(c.doc)
	c.walkShadowIncluding(c.doc, func(n *html.Node) {
		if found {
			return
		}
		for _, w := range worlds {
			if o := w.wrapper(n); o != nil && listens(w, o, n == c.doc || n == root || n == body) {
				found = true
				return
			}
		}
		if n.Type == html.ElementNode && (!blocking || !isTag(n, "body")) {
			for _, t := range types {
				if hasAttr(n, "on"+t) {
					found = true
				}
			}
		}
	})
	return found
}

// wheelBlocking reports whether wheel events are cancelable: some
// listener for them is not passive (Chrome dispatches them non-blocking
// otherwise).
func (c *Context) wheelBlocking() bool {
	return c.anyListener(true, "wheel", "mousewheel")
}

// wantsRawUpdate reports whether pointerrawupdate is dispatched: in a
// secure context, when something listens for it.
func (c *Context) wantsRawUpdate() bool {
	return c.isSecureContext() && c.anyListener(false, "pointerrawupdate")
}

// processPendingCapture moves pointer capture to the pending target
// (setPointerCapture, releasePointerCapture), firing lostpointercapture
// and gotpointercapture like the pointer event that follows.
func (c *Context) processPendingCapture(m MouseInit, btn int) {
	if c.evr == nil {
		return
	}
	pending := c.evr.pointerCapture
	if pending != nil && !c.isConnected(pending) {
		pending, c.evr.pointerCapture = nil, nil
	}
	active := c.mouse.capture
	if pending == active {
		return
	}
	c.mouse.capture = pending
	if active != nil && c.isConnected(active) {
		c.fireMouse(mouseEv{typ: "lostpointercapture", target: active, button: btn}, m)
	}
	if pending != nil && !c.disposed {
		c.fireMouse(mouseEv{typ: "gotpointercapture", target: pending, button: btn}, m)
	}
}

// Click performs a trusted mouse click on n, as a user would: the mouse
// moves to its center, then presses and releases the left button.
func (c *Context) Click(n *html.Node) {
	if n == nil || n.Type != html.ElementNode {
		return
	}
	b := c.box(n)
	m := MouseInit{X: b.x + b.w/2, Y: b.y + b.h/2, ClickCount: 1, Force: math.NaN()}
	c.mouseMove(n, m)
	m.Buttons = 1
	c.mousePress(n, m, inputRoute{root: c})
	m.Buttons = 0
	if !c.disposed {
		c.mouseRelease(n, m, inputRoute{root: c})
	}
}

// simulatedClick fires the click of an activation that is not a press of
// the mouse: HTMLElement.click() (under nil, untrusted), a keyboard
// activation (under nil, trusted), or a label forwarding its click (under
// the label's click). Its pointer is unknown (pointerId -1) and it has no
// position, unless the click it forwards had them.
func (c *Context) simulatedClick(n *html.Node, under *eventState, trusted bool) {
	if c.clicking.get(n) {
		return
	}
	c.clicking.set(n, true)
	defer c.clicking.del(n)
	ev := c.newEventObject("PointerEvent", "click", true, true)
	es := c.events.Get(ev)
	es.composed = true
	es.trusted = trusted
	f := es.fields
	f["view"] = c.window().Value()
	f["pointerId"] = js.Int(-1)
	if under != nil && eventIsA(under.class, "MouseEvent") {
		u := under.fields
		x, y := toNum(nilToNull(u["clientX"])), toNum(nilToNull(u["clientY"]))
		c.setMouseCoords(es, x, y, true)
		f["screenX"], f["screenY"] = u["screenX"], u["screenY"]
		for _, k := range []string{"detail", "button", "buttons", "altKey", "ctrlKey", "metaKey", "shiftKey"} {
			if v, ok := u[k]; ok {
				f[k] = v
			}
		}
		if eventIsA(under.class, "PointerEvent") {
			f["pointerId"], f["pointerType"] = nilToNull(u["pointerId"]), nilToNull(u["pointerType"])
		}
		f["sourceCapabilities"] = js.Bool(u["sourceCapabilities"] == js.Bool(true))
	}
	c.dispatch(c.wrap(n).Object(), ev)
}

// keyboardClick is the click of a button or link activated with Enter or
// Space: trusted, with no pointer and no position.
func (c *Context) keyboardClick(n *html.Node) {
	if isFormControl(n) && !isTag(n, "fieldset") && c.isDisabled(n) {
		return
	}
	c.simulatedClick(n, nil, true)
}

// coalescedEvents returns PointerEvent.getCoalescedEvents(): a trusted
// pointermove or pointerrawupdate coalesces itself.
func (c *Context) coalescedEvents(es *eventState) js.Value {
	if !es.trusted || (es.typ != "pointermove" && es.typ != "pointerrawupdate") {
		return c.array(nil).Value()
	}
	ev := c.newEventObject("PointerEvent", es.typ, false, false)
	ces := c.events.Get(ev)
	ces.composed = true
	for k, v := range es.fields {
		ces.fields[k] = v
	}
	ces.target = es.target
	return c.array([]js.Value{ev.Value()}).Value()
}

// installInputDeviceCapabilities defines InputDeviceCapabilities, the
// UIEvent.sourceCapabilities of events that come from an input device.
func (c *Context) installInputDeviceCapabilities() {
	c.evr.idc = map[*js.Object]bool{}
	cl := c.defineClass("InputDeviceCapabilities", nil, func(call *js.Call, this *js.Object) (*js.Object, error) {
		fires := false
		if v := call.Arg(0); !isNullish(v) {
			o, ok := asObj(v)
			if !ok {
				return nil, js.TypeError("Failed to construct 'InputDeviceCapabilities': The provided value is not of type 'InputDeviceCapabilitiesInit'.")
			}
			if f := jsGet(o, "firesTouchEvents"); !f.IsUndefined() {
				fires = f.Truthy()
			}
		}
		c.evr.idc[this] = fires
		return nil, nil
	})
	cl.getter("firesTouchEvents", func(this js.Value) (js.Value, error) {
		o, _ := asObj(this)
		fires, ok := c.evr.idc[o]
		if !ok {
			return js.Undefined, js.TypeError("Illegal invocation")
		}
		return js.Bool(fires), nil
	})
}

// isCapabilities reports whether o is an InputDeviceCapabilities object.
func (c *Context) isCapabilities(o *js.Object) bool {
	_, ok := c.evr.idc[o]
	return ok
}

// sharedCapabilities returns the window's InputDeviceCapabilities object
// for devices that fire touch events or not.
func (c *Context) sharedCapabilities(firesTouch bool) *js.Object {
	i := 0
	if firesTouch {
		i = 1
	}
	if o := c.evr.idcShared[i]; o != nil {
		return o
	}
	o := c.classes()["InputDeviceCapabilities"].instance()
	c.evr.idc[o] = firesTouch
	c.evr.idcShared[i] = o
	return o
}
