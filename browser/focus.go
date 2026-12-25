package browser

import (
	"slices"
	"strings"
	"time"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
	"github.com/adrianliechti/scout/layout"
)

// The focus: which element has it, of which document of the page, whether
// it shows (:focus-visible) and what moving it does. Each document has its
// focused element (Context.focused); one document of the page has the
// keyboard (focusedDoc), and in those around it the frame element that it
// is in is the focused one. focus_tab.go moves it with the Tab key.

// focusState is a document's part of it.
type focusState struct {
	shown  bool       // the focused element matches :focus-visible
	frame  bool       // it is a frame element only as the focus is in its document
	forced bool       // it is not focusable (a dialog with nothing to focus)
	mouse  bool       // the mouse gave the focus last (Blink's last focus type)
	keyed  bool       // a key was pressed since the mouse was
	start  focusStart // where Tab goes on from

	// the radio buttons that had the focus last, one of each group
	radios []*html.Node

	// of a page's or a popup's outermost document
	in   *frame // the frame whose document has the keyboard (nil: this one)
	away bool   // Tab left the page
	auto autofocus
}

// focusHow says who moves the focus: a script, unless mouse or keys do.
type focusHow struct {
	mouse, keys bool
	force       bool  // to an element that is not focusable
	still       bool  // without scrolling to it
	back        bool  // Tab goes backward
	visible     *bool // focus()'s focusVisible
}

// focusLook is what :focus and :focus-visible depend on but for the
// element: whether it shows, and is in a date input but on its button.
type focusLook struct{ shown, button bool }

func (c *Context) focusLook() focusLook {
	return focusLook{c.focus.shown, c.dateButtonFocused()}
}

func (how focusHow) person() bool { return how.mouse || how.keys }

// topDoc is the outermost document around c.
func (c *Context) topDoc() *Context {
	for f := c.bctx(); f != nil && f.parent != nil && f.owner != nil; f = c.bctx() {
		c = f.owner
	}
	return c
}

// focusedDoc is the document of c's page that has the keyboard.
func (c *Context) focusedDoc() *Context {
	top := c.topDoc()
	if f := top.focus.in; f != nil {
		if !f.discarded && f.ctx != nil && !f.ctx.disposed {
			return f.ctx
		}
		top.focus.in = nil
	}
	return top
}

// documentHasFocus implements Document.hasFocus(): of the document with
// the keyboard and those around it.
func (c *Context) documentHasFocus(d *html.Node) bool {
	if d != c.doc || c.disposed || c.page.hidden.Load() || c.topDoc().focus.away {
		return false
	}
	for x := c.focusedDoc(); x != nil; {
		if x == c {
			return true
		}
		f := x.bctx()
		if f == nil || f.parent == nil {
			break
		}
		x = f.owner
	}
	return false
}

// focusInto gives c's document the keyboard: what had the focus elsewhere
// loses it, then its window, and c's window gets it. The frame elements
// around c become their documents' focused elements, without an event. It
// reports whether c's document still has the keyboard then.
func (c *Context) focusInto(how focusHow) bool {
	top, from := c.topDoc(), c.focusedDoc()
	if from != c {
		if from.focused != nil {
			from.blur()
		}
		if !top.focus.away {
			from.fireWindow("blur", false, false)
		}
		if c.disposed || c.focusedDoc() != from {
			return false
		}
		top.focus.in = nil
		if c != top {
			top.focus.in = c.bctx()
		}
		around := map[*Context]bool{}
		for f := c.bctx(); f != nil && f.parent != nil && f.owner != nil && f.element != nil; f = f.owner.bctx() {
			p := f.owner
			around[p] = true
			if p.focused != f.element {
				if p.focused != nil && !p.focus.frame {
					p.blurFor(how, nil)
				}
				p.setFocused(f.element)
				p.focus.frame = true
			}
		}
		for x := from; x != nil; {
			if x.focus.frame && !around[x] {
				x.setFocused(nil)
			}
			f := x.bctx()
			if f == nil || f.parent == nil {
				break
			}
			x = f.owner
		}
	} else if !top.focus.away {
		return !c.disposed
	}
	top.focus.away = false
	c.fireWindow("focus", false, false)
	return !c.disposed && c.focusedDoc() == c
}

// setFocused sets the focused element, and what goes with it.
func (c *Context) setFocused(n *html.Node) {
	old := c.focused
	c.focused = n
	c.focus.frame, c.focus.forced, c.focus.shown = false, false, false
	c.listFocusChanged(old, n)
	if n == nil {
		return
	}
	c.focus.start = focusStart{node: n}
	if isTag(n, "input") && inputType(n) == "radio" {
		group := c.radioGroup(n)
		c.focus.radios = append(slices.DeleteFunc(c.focus.radios, func(o *html.Node) bool {
			return !c.isConnected(o) || slices.Contains(group, o)
		}), n)
	}
	if !slices.Contains(c.page.focusing, c) {
		c.page.focusing = append(c.page.focusing, c)
	}
}

// Focus moves focus to n (if it is focusable), firing focus events.
func (c *Context) Focus(n *html.Node) { c.focusTo(n, focusHow{}) }

// focusTo runs the focusing steps for n.
func (c *Context) focusTo(n *html.Node, how focusHow) {
	if n == nil || c.disposed || c.doc == nil || frameDocRoot(c, n) != c.doc {
		return
	}
	if c.delegatesFocus(n) {
		if c.focused != nil && c.focused != n && isShadowIncludingAncestor(c, n, c.focused) {
			return
		}
		if n = c.focusDelegate(n, how.mouse); n == nil {
			return
		}
	}
	if c.focused == n && !c.focus.frame {
		return
	}
	able := func() bool {
		return c.focusableFor(n, how.mouse) || how.force && n.Type == html.ElementNode && c.isConnected(n)
	}
	if !able() {
		return
	}
	if f := c.frameOf(n); f != nil && f.ctx != nil && !f.ctx.disposed {
		if !f.ctx.focusInto(how) || c.focused != n {
			return
		}
		c.focus.frame = false
		c.showFocus(n, how)
		c.fireFocusEvent(n, "focus", false, nil, how)
		c.fireFocusEvent(n, "focusin", true, nil, how)
		return
	}
	if !c.focusInto(how) {
		return
	}
	old := c.focused
	if old != nil {
		// (no element has the focus meanwhile)
		if !c.blurFor(how, n) || !able() {
			return
		}
	}
	c.setFocused(n)
	c.focus.forced = !c.focusableFor(n, false)
	c.showFocus(n, how)
	c.restartCaret(n)
	c.focusCaret(n) // an editing host gets the caret (selection.go)
	if isDateInput(n) {
		c.dateFocus(n, how.back)
	} else if isTextLike(n) {
		c.selectionToField(n)
		if how.keys && isTag(n, "input") {
			c.setTextSelection(n, 0, utf16Len(c.controlValue(n)), "none")
		}
	}
	if !how.still && !how.mouse {
		c.showFocused(n)
	}
	if c.focused != n {
		return
	}
	c.fireFocusEvent(n, "focus", false, old, how)
	if c.focused != n {
		return
	}
	c.fireFocusEvent(n, "focusin", true, old, how)
}

// showFocus decides whether the focus shows on n (:focus-visible): where
// a person typing needs to see it, and elsewhere unless the mouse gave the
// focus and no key was pressed since.
func (c *Context) showFocus(n *html.Node, how focusHow) {
	if how.person() {
		c.focus.mouse = how.mouse
	}
	c.focus.shown = (!c.focus.mouse || c.focus.keyed || c.typedInto(n)) && !isFrameElement(n)
	if how.visible != nil {
		c.focus.shown = *how.visible && !isFrameElement(n)
	}
}

// typedInto reports whether keys write in n.
func (c *Context) typedInto(n *html.Node) bool {
	return isDateInput(n) || isTextLike(n) || c.isEditable(n) && (n.Parent == nil || !c.isEditable(n.Parent))
}

// keyPressed notes a key for :focus-visible.
func (c *Context) keyPressed(k KeyInit) {
	if k.Modifiers&(modAlt|modCtrl|modMeta) == 0 {
		c.focus.keyed = true
		if c.focused != nil && !c.focus.frame {
			c.focus.shown = true
		}
	}
}

// showFocused scrolls to the element that gets the focus, to its caret if
// it has one: into the middle of what is around it if it is out of view.
func (c *Context) showFocused(n *html.Node) {
	if c.typedInto(n) && c.scrollToCaret(n, "focus") {
		return
	}
	c.scrollIntoView(n, "focus", "focus", "auto")
}

// blur takes the focus from the focused element.
func (c *Context) blur() { c.blurFor(focusHow{}, nil) }

// blurFor does so for the element that gets the focus next (nil: none). It
// reports whether no script gave it to another.
func (c *Context) blurFor(how focusHow, next *html.Node) bool {
	old := c.focused
	if old == nil {
		return true
	}
	if c.focus.frame { // (its document loses the focus)
		c.setFocused(nil)
		return c.focusInto(how)
	}
	if isDateInput(old) && (!c.dateGo(old, -1) || c.focused != old) {
		return false
	}
	if c.commitChange(old); c.disposed || c.focused != old {
		return false
	}
	c.setFocused(nil)
	c.fireFocusEvent(old, "blur", false, next, how)
	moved := c.focused != nil
	if !c.disposed {
		c.fireFocusEvent(old, "focusout", true, next, how)
	}
	return !moved && !c.disposed && c.focused == nil
}

func (c *Context) fireFocusEvent(n *html.Node, typ string, bubbles bool, related *html.Node, how focusHow) {
	if c.disposed || c.unheard() {
		return
	}
	ev := c.newEventObject("FocusEvent", typ, bubbles, false)
	c.events.Get(ev).composed = true
	c.setEventField(ev, "view", c.window())
	if related != nil {
		c.setEventField(ev, "relatedTarget", c.wrap(related))
	}
	if how.person() {
		c.setEventField(ev, "sourceCapabilities", false) // moved by the mouse or keyboard
	}
	c.dispatch(c.wrap(n).Object(), ev)
}

// focusRemoving takes the focus from an element that is about to be
// removed with n, telling it, as Chrome does.
func (c *Context) focusRemoving(n *html.Node) {
	if f := c.focused; f != nil && containsNode(n, f) {
		c.blur()
	}
}

// focusRemoved is the rest of it: once n, which was before next, is gone.
func (c *Context) focusRemoved(n, parent, next *html.Node) {
	if c.focused != nil && containsNode(n, c.focused) {
		c.setFocused(nil)
	}
	c.focus.start.removed(n, parent, next)
}

// focusFixup is the focus fixup rule of the rendering update: focus left on
// an element that stopped being focusable (disabled, no longer rendered, as
// in a closed dialog) moves to the viewport.
func (c *Context) focusFixup() {
	n := c.focused
	if n == nil || c.focus.frame {
		return
	}
	if c.focus.forced && c.isConnected(n) && !c.inertAttr(n) && c.isRendered(n) || c.focusableFor(n, false) {
		return
	}
	c.blur()
}

// ---------------------------------------------------------------------------
// What can have it

func (c *Context) naturallyFocusable(n *html.Node) bool {
	if n.Namespace == "svg" && n.Data == "a" {
		return hasAttr(n, "href") || hasAttr(n, "xlink:href")
	}
	if n.Namespace != "" {
		return false
	}
	switch n.Data {
	case "a", "area":
		if hasAttr(n, "href") && !c.isEditable(n) {
			return true
		}
	case "button", "select", "textarea", "iframe":
		return true
	case "summary":
		if defaultTabIndex(n) == 0 {
			return true
		}
	case "audio", "video":
		return hasAttr(n, "controls")
	case "input":
		return !strings.EqualFold(attr(n, "type"), "hidden")
	}
	return c.isEditable(n) && (n.Parent == nil || !c.isEditable(n.Parent))
}

// isFocusable reports whether a press of the mouse can focus n.
func (c *Context) isFocusable(n *html.Node) bool {
	if n == nil || n.Type != html.ElementNode || !c.isConnected(n) {
		return false
	}
	if _, ok := parseHTMLInt(attr(n, "tabindex")); !ok && !c.naturallyFocusable(n) {
		return false
	}
	return c.canHaveFocus(n)
}

// canHaveFocus reports whether nothing keeps the focus from n: it is
// neither disabled nor inert, and shown (image map areas have no box of
// their own: their image's is).
func (c *Context) canHaveFocus(n *html.Node) bool {
	if c.isDisabled(n) || c.inertAttr(n) {
		return false
	}
	if isTag(n, "area") {
		img := c.areaImage(n)
		return img != nil && c.isRendered(img)
	}
	if !c.isRendered(n) || c.cssInSkippedContents(n) {
		return false
	}
	es := c.cssStyleOf(n, "")
	return es == nil || c.cssGet(es, "visibility") == "visible"
}

// areaImage is the image whose map an image map area is in.
func (c *Context) areaImage(area *html.Node) *html.Node {
	m := area.Parent
	for m != nil && !isTag(m, "map") {
		m = m.Parent
	}
	if m == nil {
		return nil
	}
	return findFirst(rootOf(m), func(n *html.Node) bool {
		name, ok := strings.CutPrefix(attr(n, "usemap"), "#")
		return ok && name != "" && isTag(n, "img", "input", "object") && (name == attr(m, "name") || name == attr(m, "id"))
	})
}

// focusableFor reports whether n can get the focus from the mouse or else
// from a script, which can focus what scrolls too.
func (c *Context) focusableFor(n *html.Node, mouse bool) bool {
	return c.isFocusable(n) || !mouse && c.focusableScroller(n)
}

// focusableScroller reports whether n scrolls content that does not fit.
func (c *Context) focusableScroller(n *html.Node) bool {
	if n == nil || n.Type != html.ElementNode || !c.isConnected(n) || c.isRootScroller(n) || isTextLike(n) {
		return false
	}
	b := c.lyBox(n)
	if b == nil || !b.IsScrollContainer() || b.ScrollNode() != n {
		return false
	}
	if b.Style.OverflowX == layout.OverflowHidden && b.Style.OverflowY == layout.OverflowHidden {
		return false
	}
	mx, my, ok := c.maxScroll(n)
	return ok && (mx > 0 || my > 0) && c.canHaveFocus(n)
}

// delegatesFocus reports whether n is a shadow host that passes the focus
// on to what is in its shadow tree.
func (c *Context) delegatesFocus(n *html.Node) bool {
	r := c.shadowRoots.get(n)
	return r != nil && c.shadowOf(r).delegatesFocus
}

// focusDelegate is the element that gets the focus for such a host: the
// one with autofocus, else the first in its shadow tree.
func (c *Context) focusDelegate(host *html.Node, mouse bool) *html.Node {
	var first, auto *html.Node
	walkDescendants(c.shadowRoots.get(host), func(n *html.Node) bool {
		if auto != nil || n.Type != html.ElementNode {
			return auto == nil
		}
		to := n
		if c.delegatesFocus(n) {
			to = c.focusDelegate(n, mouse)
		} else if !c.focusableFor(n, mouse) {
			return true
		}
		if to != nil {
			if first == nil {
				first = to
			}
			if hasAttr(n, "autofocus") {
				auto = to
			}
		}
		return auto == nil
	})
	if auto != nil {
		return auto
	}
	return first
}

// inertAttr reports whether n is inert through the inert attribute on
// itself or a flat-tree inclusive ancestor (slots, shadow hosts).
func (c *Context) inertAttr(n *html.Node) bool {
	if m := c.topModal(); m != nil && !c.flatContains(m, n) {
		return true
	}
	for x, i := n, 0; x != nil && i < 4096; i++ {
		if x.Type == html.ElementNode && x.Namespace == "" && hasAttr(x, "inert") {
			return true
		}
		if s := c.assignedSlot(x); s != nil {
			x = s
		} else {
			x = c.parentOrHost(x)
		}
	}
	return false
}

func (c *Context) isEditable(n *html.Node) bool {
	return c.selEditable(n) // selector.go: contenteditable inheritance, designMode on connected nodes
}

// ---------------------------------------------------------------------------
// autofocus

// autofocus is the elements with the attribute that wait for a frame of
// the page: the first that can gets the focus, once.
type autofocus struct {
	waiting []autofocusElement
	done    bool
}

type autofocusElement struct {
	c *Context
	n *html.Node
}

// autofocusInserted has an element with autofocus that was inserted wait.
func (c *Context) autofocusInserted(n *html.Node) {
	top := c.topDoc()
	a := &top.focus.auto
	if a.done || !c.isConnected(n) || !sameOrigin(c, top) {
		return
	}
	a.waiting = append(slices.DeleteFunc(a.waiting, func(e autofocusElement) bool { return e.n == n }), autofocusElement{c, n})
	top.queueFrame(time.Time{})
}

// flushAutofocus is a frame's step for them.
func (c *Context) flushAutofocus() {
	a := &c.focus.auto
	if len(a.waiting) == 0 {
		return
	}
	if c.focusedDoc() != c || c.focused != nil || c.target != nil {
		a.waiting, a.done = nil, true
		return
	}
	for len(a.waiting) > 0 {
		e := a.waiting[0]
		if e.c.disposed || !e.c.isConnected(e.n) {
			a.waiting = a.waiting[1:]
			continue
		}
		if e.c.renderBlocked() {
			c.queueFrame(time.Time{})
			return
		}
		a.waiting = a.waiting[1:]
		aimed := false
		for x := e.c; x != c; x = x.bctx().owner {
			aimed = aimed || x.target != nil
		}
		if aimed || !e.c.isFocusable(e.n) && !(e.c.delegatesFocus(e.n) && e.c.focusDelegate(e.n, false) != nil) {
			continue
		}
		a.waiting, a.done = nil, true
		e.c.focusTo(e.n, focusHow{})
		return
	}
}

// ---------------------------------------------------------------------------
// The members

// focusMethods defines focus() and blur().
func (c *Context) focusMethods(cl *class) {
	cl.method("focus", func(call *js.Call) (js.Value, error) {
		var how focusHow
		if o, ok := asObj(call.Arg(0)); ok {
			if v := jsGet(o, "focusVisible"); !v.IsUndefined() {
				visible := v.Truthy()
				how.visible = &visible
			}
			how.still = jsGet(o, "preventScroll").Truthy()
		}
		c.focusTo(c.thisElement(call.This()), how)
		return js.Undefined, nil
	})
	cl.method("blur", func(call *js.Call) (js.Value, error) {
		if n := c.thisElement(call.This()); c.selFocused(n) { // (or a host of what has it)
			c.blur()
		}
		return js.Undefined, nil
	})
}
