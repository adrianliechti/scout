package browser

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// clickFromScript implements HTMLElement.click().
func (c *Context) clickFromScript(n *html.Node) {
	// A disabled fieldset is not itself a disabled form control.
	if isFormControl(n) && !isTag(n, "fieldset") && c.isDisabled(n) {
		return
	}
	if c.clicking.get(n) {
		return
	}
	// dispatch runs the activation behavior (legacy-pre-activation,
	// activation and canceled-activation steps) of the activation target
	// on the event's path (js_events.go, events_activation.go).
	c.simulatedClick(n, nil, false)
}

func (c *Context) activationTarget(n *html.Node) *html.Node {
	for p := n; p != nil && p.Type == html.ElementNode; p = p.Parent {
		switch {
		case isTag(p, "a", "area") && hasAttr(p, "href"):
			return p
		case isTag(p, "button"):
			if c.isDisabled(p) {
				return nil
			}
			return p
		case isTag(p, "input"):
			if c.isDisabled(p) {
				return nil
			}
			return p
		case isTag(p, "label"):
			return p
		case isTag(p, "summary"):
			if d := p.Parent; d != nil && isTag(d, "details") && firstChildTag(d, "summary") == p {
				return p
			}
		}
	}
	return nil
}

func (c *Context) activate(act, target *html.Node, checkedChanged bool) {
	if isTag(act, "button") && c.autoTypeInForm(act) {
		return // (commands.go)
	}
	if !isTag(act, "button") || c.attrAssociatedElement(act, "commandfor") == nil {
		c.popoverTargetActivation(act, target) // popovertarget invokers (popover.go)
	}
	switch {
	case isTag(act, "input"):
		switch inputType(act) {
		case "file":
			c.pickFiles(act)
		case "color":
			if c.page.popupClosed != act {
				c.openPicker(act)
			}
		case "checkbox", "radio":
			if checkedChanged && c.isConnected(act) {
				c.fireInputEvent(act, "input", "", "")
				c.fire(act, "change", true, false)
			}
		case "submit", "image":
			if f := c.formOwner(act); f != nil {
				c.requestSubmit(f, act)
			}
		case "reset":
			if f := c.formOwner(act); f != nil {
				c.resetForm(f)
			}
		}
	case isTag(act, "button"):
		switch buttonType(act) {
		case "reset":
			if f := c.formOwner(act); f != nil {
				c.resetForm(f)
				return
			}
		case "button":
		default:
			if f := c.formOwner(act); f != nil {
				c.requestSubmit(f, act)
				return
			}
		}
		c.runCommand(act) // commands.go
	case isTag(act, "a", "area"):
		c.followLink(act)
	case isTag(act, "label"):
		ctl := c.labelControl(act)
		if ctl != nil && !containsNode(ctl, target) && target != ctl {
			// Chrome focuses the control, then forwards the click: trusted
			// if the label's was, with its pointer and position.
			c.focusSource = true
			c.focus(ctl)
			c.focusSource = false
			if !(isFormControl(ctl) && c.isDisabled(ctl)) {
				under := c.clickEvent
				c.simulatedClick(ctl, under, under != nil && under.trusted)
			}
		}
	case isTag(act, "summary"):
		d := act.Parent
		if hasAttr(d, "open") {
			c.removeAttribute(d, "open")
		} else {
			c.setAttribute(d, "open", "")
		}
		dn := d
		c.queueTask(0, func() {
			c.fire(dn, "toggle", false, false)
		})
	}
}

func (c *Context) followLink(a *html.Node) {
	href, ok := getAttr(a, "href")
	if !ok {
		return
	}
	u, err := c.resolve(href)
	if err != nil {
		return
	}
	// target=_blank and unknown names open a popup (frames.go), which
	// emits WindowOpenEvent.
	target := c.hyperlinkTarget(a, "target")
	req := &navRequest{url: u, method: http.MethodGet, referrer: c.navigationReferrer(a), histIndex: -1,
		initiator: c, source: a, emptyFragment: u.Fragment == "" && strings.HasSuffix(strings.TrimSpace(attr(a, "href")), "#")}
	if name, ok := getAttr(a, "download"); ok && u.Scheme != "javascript" {
		if _, active := c.activationState(); !active || c.page.b.opts.Download == nil || !c.downloadsAllowed() {
			return
		}
		switch u.Scheme {
		case "data", "blob":
			c.downloadLocal(u, name)
			return
		case "http", "https":
			if urlOrigin(u) == c.origin() {
				req.downloadName = &name
				target = "_self"
			}
		default:
			return
		}
	}
	relNoOpener(a, target, req) // (frames.go)
	c.navigateTarget(target, req)
}

func (c *Context) fireInputEvent(n *html.Node, typ, inputType, data string) bool {
	return c.inputWithData(n, typ, inputType, data, js.Undefined)
}

func (c *Context) inputWithData(n *html.Node, typ, inputType, data string, entries js.Value) bool {
	ev := c.newEventObject("InputEvent", typ, true, typ == "beforeinput")
	c.events.Get(ev).composed = true
	c.events.Get(ev).targetRanges = c.staticRanges(c.targetRanges)
	c.setEventField(ev, "inputType", inputType)
	if !entries.IsUndefined() && !isTextLike(n) {
		mk, ok := assertFunction(jsGet(c.native(), "clipboardData"))
		detach, canDetach := assertFunction(jsGet(c.native(), "detachDataTransfer"))
		if ok && canDetach {
			if dt, err := mk(js.Undefined, js.Str("readonly"), entries); err == nil {
				c.events.Get(ev).fields["dataTransfer"] = dt
				defer detach(js.Undefined, dt)
			}
		}
	} else if data != "" {
		c.setEventField(ev, "data", data)
	}
	return c.dispatch(c.wrap(n).Object(), ev)
}

// ---------------------------------------------------------------------------
// Automation entry points (call on the event loop, e.g. from Page.Do)

// KeyInit describes a keyboard event.
type KeyInit struct {
	Key, Code string
	KeyCode   int
	Text      string
	Modifiers int
	Location  int
	Repeat    bool
}

func (c *Context) keyboardEvent(typ string, k KeyInit) *js.Object {
	ev := c.newEventObject("KeyboardEvent", typ, true, true)
	es := c.events.Get(ev)
	es.composed = true
	set := func(name string, v any) { es.fields[name] = toValue(c.realm(), v) }
	set("key", k.Key)
	set("code", k.Code)
	set("keyCode", k.KeyCode)
	set("which", k.KeyCode)
	set("location", k.Location)
	set("repeat", k.Repeat)
	set("view", c.window())
	if typ == "keypress" && len([]rune(k.Text)) > 0 {
		set("charCode", int([]rune(k.Text)[0]))
		set("keyCode", int([]rune(k.Text)[0]))
		set("which", int([]rune(k.Text)[0]))
	}
	set("altKey", k.Modifiers&1 != 0)
	set("ctrlKey", k.Modifiers&2 != 0)
	set("metaKey", k.Modifiers&4 != 0)
	set("shiftKey", k.Modifiers&8 != 0)
	set("sourceCapabilities", false) // the window's keyboard
	return ev
}

func (c *Context) keyTarget() *html.Node {
	if c.focused != nil && c.isConnected(c.focused) {
		return c.focused
	}
	if b := docBody(c.doc); b != nil {
		return b
	}
	return documentElement(c.doc)
}

// focusedContext follows the focus chain into child frames.
func (c *Context) focusedContext() *Context {
	for {
		f := c.frameOf(c.focused)
		if f == nil || f.ctx == nil || f.ctx.disposed {
			return c
		}
		c = f.ctx
	}
}

// KeyDown dispatches keydown (and keypress when the key produces text).
// It reports whether the window may run its default shortcut or scroll.
func (c *Context) KeyDown(k KeyInit) bool {
	// Escape cancels a drag, which has the input until it ends.
	if k.Key == "Escape" && c.cancelDrag() || c.popupKey(k, true) {
		return false
	}
	c = c.focusedContext()
	t := c.keyTarget()
	if t == nil {
		return false
	}
	if k.Key != "Escape" {
		c.notifyActivation()
	}
	c.interactions++ // performance.interactionCount: a key press
	if !c.dispatch(c.wrap(t).Object(), c.keyboardEvent("keydown", k)) || c.disposed {
		return false
	}
	if k.Key == " " && k.Modifiers&^modShift == 0 && c.clickedByKeys(t) {
		c.spaceTarget = t // Space activates it when it goes up
	}
	if c.controlKey(t, k) || c.disposed {
		return false
	}
	if k.Text != "" && k.Modifiers&(2|4) == 0 {
		if !c.dispatch(c.wrap(t).Object(), c.keyboardEvent("keypress", k)) || c.disposed {
			return false
		}
		switch {
		case c.controlChar(t, k):
			return false
		case k.Text == "\r" || k.Text == "\n":
			c.enterKey(t, k)
		case k.Text == " " && !c.selReadWrite(t):
			if c.spaceTarget == nil && k.Modifiers&modAlt == 0 {
				c.scrollKey(k)
			}
		default:
			c.InsertText(k.Text)
		}
		return true
	}
	switch k.Key {
	case "Backspace":
		c.deleteKey(t, k)
	case "Delete":
		c.deleteKey(t, k)
	case "Enter":
		c.enterKey(t, k)
	case "Escape":
		if c.closeRequest() { // (close_watcher.go)
			return false
		}
	case "Tab":
		c.moveFocus(k.Modifiers&8 != 0)
	case "ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown", "Home", "End", "PageUp", "PageDown":
		if !c.moveCaret(t, k) {
			c.scrollKey(k)
		}
	default:
		c.editShortcut(t, k)
	}
	return true
}

// editShortcut runs the editing command of a letter with Ctrl or, on a
// Mac, Command (both, here, on either).
func (c *Context) editShortcut(t *html.Node, k KeyInit) {
	m := k.Modifiers &^ modShift
	if m != modCtrl && m != modMeta {
		return
	}
	shift := k.Modifiers&modShift != 0
	switch strings.ToLower(k.Key) {
	case "a":
		if !shift {
			c.SelectAll()
		}
	case "z":
		c.undoStep(shift, false)
	case "y":
		if !shift {
			c.undoStep(true, false)
		}
	case "b", "i", "u":
		if !shift && !isTextLike(t) && c.isEditable(t) {
			c.formatKey(t, map[string]string{"b": "bold", "i": "italic", "u": "underline"}[strings.ToLower(k.Key)])
		}
	}
}

// SelectAll selects the focused field, editing host or document body.
func (c *Context) SelectAll() {
	c = c.focusedContext()
	t := c.keyTarget()
	if t == nil {
		return
	}
	if hasSelectableText(t) {
		c.selectField(t, 0, utf16Len(c.fieldText(t)))
		return
	}
	if host := c.editingHost(t); host == nil {
		t = docBody(c.doc)
	} else if t = host; true {
		r := new(liveRange)
		c.selectNodeContents(r, host)
		if p, ok := c.caretPointAt(host, r.start); ok && len(p.r.units) > 0 {
			c.selectBetween(p.edge(false).pos(), p.edge(true).pos())
			c.selectionChanged()
			return
		}
	}
	if t != nil {
		r := new(liveRange)
		c.selectNodeContents(r, t)
		c.setSelection(r, nil, 1)
		c.selectionChanged()
	}
}

// KeyUp dispatches keyup to the focused element.
func (c *Context) KeyUp(k KeyInit) {
	if c.popupKey(k, false) {
		return
	}
	c = c.focusedContext()
	t := c.keyTarget()
	if t == nil {
		return
	}
	ok := c.dispatch(c.wrap(t).Object(), c.keyboardEvent("keyup", k))
	space := c.spaceTarget
	c.spaceTarget = nil
	if ok && k.Key == " " && space == t && !c.disposed && (inputType(t) != "radio" || !c.isChecked(t)) {
		c.keyboardClick(t)
	}
}

// isButtonLike reports whether n is a control that Space and Enter click.
func isButtonLike(n *html.Node) bool {
	if isTag(n, "button") {
		return true
	}
	if !isTag(n, "input") {
		return false
	}
	switch inputType(n) {
	case "checkbox", "radio", "submit", "reset", "button", "image", "color", "file":
		return true
	}
	return false
}

// clickedByKeys reports whether Space and Enter click n.
func (c *Context) clickedByKeys(n *html.Node) bool { return isButtonLike(n) || isMainSummary(n) }

// isMainSummary reports whether n is the summary of its details.
func isMainSummary(n *html.Node) bool {
	return isTag(n, "summary") && isTag(n.Parent, "details") && firstChildTag(n.Parent, "summary") == n
}

func (c *Context) enterKey(t *html.Node, k KeyInit) {
	if isTag(t, "textarea") || c.isEditable(t) && !isTag(t, "input") {
		if k.Modifiers&^modShift != 0 {
			return
		}
		typ := "insertParagraph"
		if k.Modifiers&modShift != 0 || isTag(t, "textarea") || c.plainText(t) {
			typ = "insertLineBreak"
		}
		c.insertEdit("\n", editEvent{typ: typ, textInput: true, text: "\n"})
		return
	}
	if isTag(t, "a") && hasAttr(t, "href") || c.clickedByKeys(t) && !isCheckable(t) {
		c.keyboardClick(t)
		return
	}
	if isTag(t, "input") {
		if isTextLike(t) && !hasAttr(t, "readonly") && !c.isDisabled(t) {
			// a line break a single line control drops
			c.beforeInput(t, editEvent{typ: "insertLineBreak"})
			c.edits.open = nil
		}
		if inputType(t) == "search" {
			c.post(func() {
				if !c.disposed {
					c.fire(t, "search", true, false)
				}
			})
		}
		c.commitChange(t)
		form := c.formOwner(t)
		if form == nil {
			return
		}
		// Implicit submission: click the default button, or submit.
		for _, n := range c.listedElements(form) {
			if c.isSubmitButton(n) {
				if !c.isDisabled(n) {
					c.keyboardClick(n)
				}
				return
			}
		}
		c.requestSubmit(form, nil)
	}
}

// commitChange ends the user's editing of a field: change fires if its
// value is another than before.
func (c *Context) commitChange(n *html.Node) {
	if before, ok := c.edited.lookup(n); ok {
		c.edited.del(n)
		if c.controlValue(n) != before {
			c.fire(n, "change", true, false)
		}
	}
}

// moveFocus is sequential focus navigation (Tab, Shift+Tab). Past either
// end focus leaves the page for the browser and, the browser having no
// other place for it (as in headless Chrome), comes back: to no element
// going forward, to the last one going backward.
func (c *Context) moveFocus(backward bool) {
	var focusables []*html.Node
	walkDescendants(c.doc, func(n *html.Node) bool {
		if n.Type == html.ElementNode && c.isFocusable(n) && c.isRendered(n) {
			if ti, ok := parseHTMLInt(attr(n, "tabindex")); !ok || ti >= 0 {
				focusables = append(focusables, n)
			}
		}
		return true
	})
	if len(focusables) == 0 {
		return
	}
	idx := -1
	for i, n := range focusables {
		if n == c.focused {
			idx = i
		}
	}
	switch {
	case backward && idx == -1:
		idx = len(focusables) - 1
	case backward:
		idx--
	default:
		idx++
	}
	if idx < 0 || idx >= len(focusables) {
		c.blur()
		if c.disposed {
			return
		}
		w := c.window().Value()
		c.dispatchSimple(w, "blur", false, false)
		c.dispatchSimple(w, "focus", false, false)
		if !backward {
			c.dispatchSimple(w, "focus", false, false)
			return
		}
		idx = len(focusables) - 1
	}
	c.focusSource = true
	c.focus(focusables[idx])
	c.focusSource = false
}

// ---------------------------------------------------------------------------
// Same-document navigation

// fragmentNavigate navigates c's document to the fragment of u (a URL
// equal to the document's but for the fragment); see navigateFragment.
func (c *Context) fragmentNavigate(u *url.URL) {
	c.navigateFragment(&navRequest{url: u, method: http.MethodGet, histIndex: -1})
}

// Focus moves focus to n (if it is focusable), firing focus events.
func (c *Context) Focus(n *html.Node) { c.focus(n) }

// href is the document's URL as Location.href shows it (an empty fragment
// keeps its "#").
func (c *Context) href() string {
	if c.emptyFragment && c.url.Fragment == "" {
		return c.url.String() + "#"
	}
	return c.url.String()
}
