package webdriver

import (
	"encoding/json/v2"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/browser/ax"
	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/jsport"
	"github.com/adrianliechti/scout/internal/wire"
	"github.com/adrianliechti/scout/js"
)

// Web element, shadow root, window and frame reference keys.
const (
	elementKey = "element-6066-11e4-a52e-4f735466cecf"
	shadowKey  = "shadow-6066-11e4-a52e-4f735466cecf"
	windowKey  = "window-fcc6-11e5-b4f8-330a88ab9d7f"
	frameKey   = "frame-075b-4da1-b6ba-e579c2d3230a"
)

type elemKey struct {
	c *browser.Context
	n *html.Node
}

// elemRef is a known element or shadow root: a node of one document.
type elemRef struct {
	c      *browser.Context
	n      *html.Node
	shadow bool
	// gone: c was discarded; c and n are dropped (they would hold on to
	// the document) and its page's id is kept to report a stale reference
	gone bool
	page string
}

// maxGoneElems bounds the references kept for discarded documents.
const maxGoneElems = 1 << 16

// staleIn reports whether r is an element of a document c's page
// discarded.
func (r *elemRef) staleIn(c *browser.Context) bool {
	if r.gone {
		return r.page == c.Page().ID
	}
	return r.c != c && r.c.Page() == c.Page() && r.c.Disposed()
}

// ref returns the reference id of n, a node seen from c (on c's loop).
func (ss *Session) ref(c *browser.Context, n *html.Node, shadow bool) string {
	owner := ownerContext(c, n)
	k := elemKey{owner, n}
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if id, ok := ss.elemIDs[k]; ok {
		return id
	}
	if !ss.elemDocs[owner] {
		ss.retireElemsLocked()
		ss.elemDocs[owner] = true
	}
	id := ss.newElemIDLocked(owner)
	ss.elems[id] = &elemRef{c: owner, n: n, shadow: shadow}
	ss.elemIDs[k] = id
	return id
}

// newElemIDLocked returns a new element id shaped like Chrome's sharedIds,
// f.<browsing context>.d.<document>.e.<n>: WebdriverIO reads the document
// part to notice that a context navigated.
func (ss *Session) newElemIDLocked(c *browser.Context) string {
	f := c.Frame()
	if f.IsZero() || c.LoaderID() == "" {
		return newID()
	}
	ss.elemSeq++
	return "f." + ss.idOfLocked(f, "") + ".d." + c.LoaderID() + ".e." + strconv.Itoa(ss.elemSeq)
}

// ownerContext finds the document of n among the page's browsing contexts
// (a script may return nodes of same-origin frames).
func ownerContext(c *browser.Context, n *html.Node) *browser.Context {
	c = c.MainWorld() // a node has one id in all the document's worlds
	if c.IsConnected(n) {
		return c
	}
	p := c.Page()
	var found *browser.Context
	var walk func(f browser.Frame)
	walk = func(f browser.Frame) {
		cc := f.Context()
		if found != nil || cc == nil {
			return
		}
		if cc.IsConnected(n) {
			found = cc
			return
		}
		for _, k := range cc.ChildFrames() {
			walk(k)
		}
	}
	walk(p.TopFrame())
	for _, f := range p.Popups() {
		walk(f)
	}
	if found != nil {
		return found
	}
	return c
}

// retireElemsLocked turns the references to elements of discarded
// documents into ones that only report a stale element.
func (ss *Session) retireElemsLocked() {
	var gone map[*browser.Context]bool
	for c := range ss.elemDocs {
		if c.Disposed() {
			if gone == nil {
				gone = map[*browser.Context]bool{}
			}
			gone[c] = true
			delete(ss.elemDocs, c)
		}
	}
	if gone == nil {
		return
	}
	if ss.goneElems > maxGoneElems {
		for id, r := range ss.elems {
			if r.gone {
				delete(ss.elems, id)
			}
		}
		ss.goneElems = 0
	}
	for id, r := range ss.elems {
		if !r.gone && gone[r.c] {
			delete(ss.elemIDs, elemKey{r.c, r.n})
			ss.elems[id] = &elemRef{shadow: r.shadow, gone: true, page: r.c.Page().ID}
			ss.goneElems++
		}
	}
}

func (ss *Session) lookup(id string) *elemRef {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.elems[id]
}

// element resolves a web element reference in the current document c.
func (ss *Session) element(c *browser.Context, id string) (*html.Node, error) {
	r := ss.lookup(id)
	if r == nil || r.shadow {
		return nil, errorf(errNoSuchElement, "no such element: element %s is unknown", id)
	}
	if r.gone || r.c != c {
		if r.staleIn(c) {
			return nil, staleErr()
		}
		return nil, errorf(errNoSuchElement, "no such element: element %s does not belong to the current browsing context", id)
	}
	if !c.IsConnected(r.n) {
		return nil, staleErr()
	}
	return r.n, nil
}

func staleErr() error {
	return errorf(errStaleElement, "stale element reference: the element is no longer attached to the DOM, or its document was navigated away from")
}

// shadowRoot resolves a shadow root reference.
func (ss *Session) shadowRoot(c *browser.Context, id string) (*html.Node, error) {
	r := ss.lookup(id)
	if r == nil || !r.shadow {
		return nil, errorf(errNoSuchShadowRoot, "no such shadow root: %s is unknown", id)
	}
	if r.gone || r.c != c {
		if r.staleIn(c) {
			return nil, errorf(errDetachedShadowRoot, "detached shadow root")
		}
		return nil, errorf(errNoSuchShadowRoot, "no such shadow root: it does not belong to the current browsing context")
	}
	if !c.IsConnected(r.n) {
		return nil, errorf(errDetachedShadowRoot, "detached shadow root")
	}
	return r.n, nil
}

func (ss *Session) elementJSON(c *browser.Context, n *html.Node) map[string]any {
	return map[string]any{elementKey: ss.ref(c, n, false)}
}

// withElement runs fn with the element of the request's elementId.
func (ss *Session) withElement(r *request, fn func(c *browser.Context, n *html.Node) error) error {
	return ss.inContext(func(c *browser.Context) error {
		n, err := ss.element(c, r.params["elementId"])
		if err != nil {
			return err
		}
		return fn(c, n)
	})
}

// ---------------------------------------------------------------------------
// Finding elements

type locator struct{ using, value string }

func parseLocator(r *request) (locator, error) {
	using, err := r.str("using")
	if err != nil {
		return locator{}, err
	}
	value, err := r.str("value")
	if err != nil {
		return locator{}, err
	}
	switch using {
	case "css selector", "link text", "partial link text", "tag name", "xpath":
	default:
		return locator{}, errorf(errInvalidArgument, "invalid locator strategy %q", using)
	}
	return locator{using, value}, nil
}

func (l locator) String() string {
	b, _ := json.Marshal(map[string]string{"method": l.using, "selector": l.value}, wire.Encode)
	return string(b)
}

const xpathJS = `function (expr) {
	const doc = this.nodeType === 9 ? this : this.ownerDocument;
	const r = doc.evaluate(expr, this, null, 7, null);
	const out = [];
	for (let i = 0; i < r.snapshotLength; i++) out.push(r.snapshotItem(i));
	return out;
}`

// findIn runs a locator strategy below root.
func (ss *Session) findIn(c *browser.Context, root *html.Node, l locator) ([]*html.Node, error) {
	switch l.using {
	case "css selector":
		nodes, err := c.QuerySelectorAll(root, l.value)
		if err != nil {
			return nil, errorf(errInvalidSelector, "invalid selector: %q is not a valid CSS selector", l.value)
		}
		return nodes, nil
	case "tag name":
		if strings.TrimSpace(l.value) == "" {
			return nil, nil
		}
		nodes, err := c.QuerySelectorAll(root, l.value)
		if err != nil {
			return nil, nil
		}
		return nodes, nil
	case "link text", "partial link text":
		links, _ := c.QuerySelectorAll(root, "a")
		var out []*html.Node
		for _, a := range links {
			t := strings.TrimSpace(c.InnerText(a))
			if (l.using == "link text" && t == l.value) || (l.using == "partial link text" && strings.Contains(t, l.value)) {
				out = append(out, a)
			}
		}
		return out, nil
	case "xpath":
		v, w, err := helperCall(c, xpathJS, root, js.Str(l.value))
		if err != nil {
			return nil, errorf(errInvalidSelector, "invalid selector: unable to locate an element with the xpath expression %s: %s", l.value, errText(err))
		}
		var out []*html.Node
		for _, item := range arrayItems(v) {
			n := w.NodeOf(item)
			if n == nil || n.Type != html.ElementNode {
				return nil, errorf(errInvalidSelector, "invalid selector: the result of the xpath expression %q is not an element", l.value)
			}
			out = append(out, n)
		}
		return out, nil
	}
	return nil, errorf(errInvalidArgument, "invalid locator strategy %q", l.using)
}

// find runs a locator with the implicit wait. from returns the root node.
func (ss *Session) find(r *request, multiple bool, from func(c *browser.Context) (*html.Node, error)) (any, error) {
	l, err := parseLocator(r)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(ms(ss.timeoutsNow().implicit))
	for {
		var found []any
		err := ss.inContext(func(c *browser.Context) error {
			root, err := from(c)
			if err != nil {
				return err
			}
			nodes, err := ss.findIn(c, root, l)
			if err != nil {
				return err
			}
			for _, n := range nodes {
				found = append(found, ss.elementJSON(c, n))
				if !multiple {
					break
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if len(found) > 0 || !time.Now().Before(deadline) {
			if multiple {
				if found == nil {
					found = []any{}
				}
				return found, nil
			}
			if len(found) == 0 {
				return nil, errorf(errNoSuchElement, "no such element: Unable to locate element: %s", l)
			}
			return found[0], nil
		}
		time.Sleep(min(50*time.Millisecond, time.Until(deadline)))
	}
}

func fromDocument(c *browser.Context) (*html.Node, error) { return c.Document(), nil }

func findElement(_ *Server, ss *Session, r *request) (any, error) {
	return ss.find(r, false, fromDocument)
}

func findElements(_ *Server, ss *Session, r *request) (any, error) {
	return ss.find(r, true, fromDocument)
}

func (ss *Session) fromElement(r *request) func(c *browser.Context) (*html.Node, error) {
	return func(c *browser.Context) (*html.Node, error) { return ss.element(c, r.params["elementId"]) }
}

func (ss *Session) fromShadow(r *request) func(c *browser.Context) (*html.Node, error) {
	return func(c *browser.Context) (*html.Node, error) { return ss.shadowRoot(c, r.params["shadowId"]) }
}

func findElementFromElement(_ *Server, ss *Session, r *request) (any, error) {
	return ss.find(r, false, ss.fromElement(r))
}

func findElementsFromElement(_ *Server, ss *Session, r *request) (any, error) {
	return ss.find(r, true, ss.fromElement(r))
}

func findElementFromShadow(_ *Server, ss *Session, r *request) (any, error) {
	return ss.find(r, false, ss.fromShadow(r))
}

func findElementsFromShadow(_ *Server, ss *Session, r *request) (any, error) {
	return ss.find(r, true, ss.fromShadow(r))
}

func activeElement(_ *Server, ss *Session, _ *request) (any, error) {
	var res any
	err := ss.inContext(func(c *browser.Context) error {
		n := activeElementOf(c)
		if n == nil || n.Type != html.ElementNode {
			return errorf(errNoSuchElement, "no such element: there is no active element")
		}
		res = ss.elementJSON(c, n)
		return nil
	})
	return res, err
}

func elementShadowRoot(_ *Server, ss *Session, r *request) (any, error) {
	var res any
	err := ss.withElement(r, func(c *browser.Context, n *html.Node) error {
		root, _ := c.ShadowRoot(n)
		if root == nil {
			return errorf(errNoSuchShadowRoot, "no such shadow root: the element has no shadow root")
		}
		res = map[string]any{shadowKey: ss.ref(c, root, true)}
		return nil
	})
	return res, err
}

// ---------------------------------------------------------------------------
// Element state

func elementSelected(_ *Server, ss *Session, r *request) (any, error) {
	sel := false
	err := ss.withElement(r, func(c *browser.Context, n *html.Node) error {
		switch {
		case isTag(n, "input"):
			t := strings.ToLower(attr(n, "type"))
			sel = (t == "checkbox" || t == "radio") && c.Checked(n)
		case isTag(n, "option"):
			v, _, err := helperCall(c, `function () { return !!this.selected; }`, n)
			if err != nil {
				return asError(err)
			}
			sel = v.Truthy()
		}
		return nil
	})
	return sel, err
}

// booleanAttributes are reported as "true" when present (WebDriver's list).
var booleanAttributes = map[string]bool{
	"allowfullscreen": true, "allowpaymentrequest": true, "allowusermedia": true, "async": true, "autofocus": true,
	"autoplay": true, "checked": true, "compact": true, "complete": true, "controls": true, "declare": true,
	"default": true, "defaultchecked": true, "defaultselected": true, "defer": true, "disabled": true,
	"ended": true, "formnovalidate": true, "hidden": true, "indeterminate": true, "iscontenteditable": true,
	"ismap": true, "itemscope": true, "multiple": true, "muted": true, "nohref": true, "nomodule": true,
	"noresize": true, "noshade": true, "novalidate": true, "nowrap": true, "open": true, "paused": true,
	"playsinline": true, "pubdate": true, "readonly": true, "required": true, "reversed": true, "scoped": true,
	"seamless": true, "seeking": true, "selected": true, "truespeed": true, "typemustmatch": true, "willvalidate": true,
}

func elementAttribute(_ *Server, ss *Session, r *request) (any, error) {
	name := r.params["name"]
	var res any
	err := ss.withElement(r, func(c *browser.Context, n *html.Node) error {
		v, ok := getAttrQualified(n, name)
		switch {
		case !ok:
			res = nil
		case booleanAttributes[strings.ToLower(name)] && n.Namespace == "":
			res = "true"
		default:
			res = v
		}
		return nil
	})
	return res, err
}

func getAttrQualified(n *html.Node, name string) (string, bool) {
	html := n.Namespace == ""
	for _, a := range n.Attr {
		q := a.Key
		if a.Namespace != "" {
			q = a.Namespace + ":" + a.Key
		}
		if q == name || (html && strings.EqualFold(q, name)) {
			return a.Val, true
		}
	}
	return "", false
}

func elementProperty(_ *Server, ss *Session, r *request) (any, error) {
	name := r.params["name"]
	var res any
	err := ss.withElement(r, func(c *browser.Context, n *html.Node) error {
		v, err := c.CallFunction(`function (k) { return this[k]; }`, c.Wrap(n), js.Str(name))
		if err != nil {
			return asError(err)
		}
		res, err = ss.clone(c, v)
		return err
	})
	return res, err
}

func elementCSS(_ *Server, ss *Session, r *request) (any, error) {
	name := r.params["name"]
	res := ""
	err := ss.withElement(r, func(c *browser.Context, n *html.Node) error {
		v, _, err := helperCall(c, `function (k) { return getComputedStyle(this).getPropertyValue(k); }`, n, js.Str(name))
		if err != nil {
			return asError(err)
		}
		res = jsport.ToStr(v)
		return nil
	})
	return res, err
}

func elementText(_ *Server, ss *Session, r *request) (any, error) {
	res := ""
	err := ss.withElement(r, func(c *browser.Context, n *html.Node) error {
		// like Selenium's getVisibleText, a hidden element has no text
		// (innerText falls back to textContent for those)
		if displayed(c, n) {
			res = normalizeText(c.InnerText(n))
		}
		return nil
	})
	return res, err
}

// normalizeText approximates Selenium's getVisibleText on innerText:
// non-breaking spaces become spaces, lines are trimmed.
func normalizeText(s string) string {
	s = strings.ReplaceAll(s, " ", " ")
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.Trim(l, " \t\r")
	}
	return strings.Trim(strings.Join(lines, "\n"), "\n")
}

func elementTagName(_ *Server, ss *Session, r *request) (any, error) {
	res := ""
	err := ss.withElement(r, func(c *browser.Context, n *html.Node) error {
		res = n.Data
		if n.Namespace == "" {
			res = strings.ToLower(n.Data)
		}
		return nil
	})
	return res, err
}

const rectJS = `function () {
	const r = this.getBoundingClientRect();
	return [r.left + window.scrollX, r.top + window.scrollY, r.width, r.height];
}`

func elementRect(_ *Server, ss *Session, r *request) (any, error) {
	var res any
	err := ss.withElement(r, func(c *browser.Context, n *html.Node) error {
		v, _, err := helperCall(c, rectJS, n)
		if err != nil {
			return asError(err)
		}
		f := numbers(v)
		if len(f) < 4 {
			return errorf(errUnknown, "cannot compute the element's rectangle")
		}
		res = map[string]any{"x": f[0], "y": f[1], "width": f[2], "height": f[3]}
		return nil
	})
	return res, err
}

func elementEnabled(_ *Server, ss *Session, r *request) (any, error) {
	enabled := true
	err := ss.withElement(r, func(c *browser.Context, n *html.Node) error {
		v, _, err := helperCall(c, `function () { try { return !this.matches(':disabled'); } catch (e) { return !this.disabled; } }`, n)
		if err != nil {
			return asError(err)
		}
		enabled = v.Truthy()
		return nil
	})
	return enabled, err
}

func elementDisplayed(_ *Server, ss *Session, r *request) (any, error) {
	shown := false
	err := ss.withElement(r, func(c *browser.Context, n *html.Node) error {
		shown = displayed(c, n)
		return nil
	})
	return shown, err
}

// displayed: options and optgroups are shown with their select.
func displayed(c *browser.Context, n *html.Node) bool {
	if isTag(n, "option", "optgroup") {
		for p := n.Parent; p != nil; p = p.Parent {
			if isTag(p, "select", "datalist") {
				return isTag(p, "select") && c.IsVisible(p)
			}
		}
	}
	if isTag(n, "input") && strings.EqualFold(attr(n, "type"), "hidden") {
		return false
	}
	return c.IsVisible(n)
}

func elementRole(_ *Server, ss *Session, r *request) (any, error) {
	res := ""
	err := ss.withElement(r, func(c *browser.Context, n *html.Node) error {
		if a := ax.NewBuilder(c).Node(n); a != nil {
			res = a.Role
		}
		return nil
	})
	return res, err
}

func elementLabel(_ *Server, ss *Session, r *request) (any, error) {
	res := ""
	err := ss.withElement(r, func(c *browser.Context, n *html.Node) error {
		if a := ax.NewBuilder(c).Node(n); a != nil {
			res = a.Name
		}
		return nil
	})
	return res, err
}

// ---------------------------------------------------------------------------
// Interaction

// centerJS returns the in-view center point of the element's first client
// rect: [x, y, inView, width, height].
const centerJS = `function () {
	const rs = this.getClientRects();
	const r = rs.length ? rs[0] : this.getBoundingClientRect();
	const vw = window.innerWidth, vh = window.innerHeight;
	const left = Math.max(0, Math.min(r.left, r.right)), right = Math.min(vw, Math.max(r.left, r.right));
	const top = Math.max(0, Math.min(r.top, r.bottom)), bottom = Math.min(vh, Math.max(r.top, r.bottom));
	return [Math.floor((left + right) / 2), Math.floor((top + bottom) / 2), right > left && bottom > top ? 1 : 0, r.width, r.height];
}`

// inViewCenter scrolls n into view and returns its in-view center point.
func inViewCenter(c *browser.Context, n *html.Node) (x, y float64, ok bool, err error) {
	c.ScrollIntoView(n)
	v, _, err := helperCall(c, centerJS, n)
	if err != nil {
		return 0, 0, false, asError(err)
	}
	f := numbers(v)
	if len(f) < 3 {
		return 0, 0, false, errorf(errUnknown, "cannot compute the element's position")
	}
	return f[0], f[1], f[2] != 0, nil
}

const selectOptionJS = `function () {
	let sel = this.parentNode;
	while (sel && sel.localName !== 'select' && sel.localName !== 'datalist') sel = sel.parentNode;
	if (!sel || sel.localName !== 'select') return 0;
	if (sel.disabled || this.disabled) return 1;
	if (typeof sel.focus === 'function') sel.focus();
	const was = this.selected;
	this.selected = sel.multiple ? !was : true;
	const ev = (t) => this.dispatchEvent(new MouseEvent(t, {bubbles: true, cancelable: true, composed: true, view: window}));
	ev('mouseover'); ev('mousemove'); ev('mousedown'); ev('mouseup');
	if (this.selected !== was) {
		sel.dispatchEvent(new Event('input', {bubbles: true, composed: true}));
		sel.dispatchEvent(new Event('change', {bubbles: true}));
	}
	ev('click');
	return 1;
}`

func elementClick(_ *Server, ss *Session, r *request) (any, error) {
	err := ss.withElement(r, func(c *browser.Context, n *html.Node) error {
		if isTag(n, "input") && strings.EqualFold(attr(n, "type"), "file") {
			return errorf(errInvalidArgument, "invalid argument: cannot click a file input (send the file paths with Element Send Keys)")
		}
		if isTag(n, "option") {
			if !displayed(c, n) {
				return errorf(errElementNotInteractable, "element not interactable")
			}
			if _, _, err := helperCall(c, selectOptionJS, n); err != nil {
				return asError(err)
			}
			return nil
		}
		if !displayed(c, n) {
			return errorf(errElementNotInteractable, "element not interactable: the element is not displayed")
		}
		x, y, inView, err := inViewCenter(c, n)
		if err != nil {
			return err
		}
		if !inView {
			return errorf(errElementNotInteractable, "element not interactable: the element has no size or is outside the viewport")
		}
		hit := c.HitTest(x, y)
		switch {
		case hit == n || (hit != nil && contains(n, hit)):
			m := browser.MouseInit{X: x, Y: y, ClickCount: 1}
			c.MouseEvent("mouseMoved", m)
			c.MouseEvent("mousePressed", browser.MouseInit{X: x, Y: y, Button: 0, Buttons: 1, ClickCount: 1})
			if !c.Disposed() {
				c.MouseEvent("mouseReleased", browser.MouseInit{X: x, Y: y, Button: 0, ClickCount: 1})
			}
		case hit == nil || contains(hit, n):
			// the point lands on an ancestor (approximate layout): click
			// the element itself
			c.Click(n)
		default:
			return errorf(errElementClickIntercepted, "element click intercepted: Element %s is not clickable at point (%d, %d). Other element would receive the click: %s",
				describe(n), int(x), int(y), describe(hit))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	ss.settleAfterInput()
	return nil, nil
}

var textInputTypes = map[string]bool{
	"": true, "text": true, "search": true, "url": true, "tel": true, "email": true, "password": true,
	"date": true, "month": true, "week": true, "time": true, "datetime-local": true, "number": true,
	"range": true, "color": true, "file": true,
}

const clearJS = `function () {
	if (this.isContentEditable && !('value' in this && this.localName !== 'select')) {
		if (this.innerHTML === '') return;
		this.focus();
		this.innerHTML = '';
		this.dispatchEvent(new InputEvent('input', {bubbles: true, composed: true, inputType: 'deleteContentBackward'}));
		this.blur();
		return;
	}
	const empty = this.type === 'file' ? !(this.files && this.files.length) : this.value === '';
	this.focus();
	if (this.type === 'file') { try { this.value = ''; } catch (e) {} } else { this.value = ''; }
	if (!empty) {
		this.dispatchEvent(new Event('input', {bubbles: true, composed: true}));
		this.dispatchEvent(new Event('change', {bubbles: true}));
	}
	this.blur();
}`

func elementClear(_ *Server, ss *Session, r *request) (any, error) {
	err := ss.withElement(r, func(c *browser.Context, n *html.Node) error {
		editable := false
		switch {
		case isTag(n, "input"):
			editable = textInputTypes[strings.ToLower(attr(n, "type"))] && !hasAttr(n, "readonly")
		case isTag(n, "textarea"):
			editable = !hasAttr(n, "readonly")
		default:
			v, _, err := helperCall(c, `function () { return !!this.isContentEditable; }`, n)
			editable = err == nil && v.Truthy()
		}
		if editable && (isTag(n, "input") || isTag(n, "textarea")) {
			v, _, err := helperCall(c, `function () { return !this.matches(':disabled'); }`, n)
			editable = err == nil && v.Truthy()
		}
		if !editable {
			return errorf(errInvalidElementState, "invalid element state: Element must be user-editable in order to clear it.")
		}
		if !displayed(c, n) {
			return errorf(errElementNotInteractable, "element not interactable")
		}
		c.ScrollIntoView(n)
		if _, _, err := helperCall(c, clearJS, n); err != nil {
			return asError(err)
		}
		return nil
	})
	return nil, err
}

func elementSendKeys(_ *Server, ss *Session, r *request) (any, error) {
	var text string
	if r.has("text") {
		t, err := r.str("text")
		if err != nil {
			return nil, err
		}
		text = t
	} else {
		var parts []string // legacy {"value": ["a", "b"]}
		if err := r.decode("value", &parts); err != nil || parts == nil {
			return nil, errorf(errInvalidArgument, "missing 'text'")
		}
		text = strings.Join(parts, "")
	}
	err := ss.withElement(r, func(c *browser.Context, n *html.Node) error {
		if isTag(n, "input") && strings.EqualFold(attr(n, "type"), "file") {
			return ss.setFiles(c, n, text)
		}
		editable := false
		if v, _, err := helperCall(c, `function () { return !!this.isContentEditable; }`, n); err == nil {
			editable = v.Truthy()
		}
		if !displayed(c, n) && !editable {
			return errorf(errElementNotInteractable, "element not interactable")
		}
		c.ScrollIntoView(n)
		// focus the element unless it has focus; the caret goes to the end
		if _, _, err := helperCall(c, `function () {
			if (document.activeElement === this) return;
			this.focus();
			try {
				if (typeof this.setSelectionRange === 'function' && typeof this.value === 'string') {
					this.setSelectionRange(this.value.length, this.value.length);
				}
			} catch (e) {}
		}`, n); err != nil {
			return asError(err)
		}
		ss.typeText(c, text)
		return nil
	})
	if err != nil {
		return nil, err
	}
	ss.settleAfterInput()
	return nil, nil
}

// setFiles selects files (one path per line) in a file input.
func (ss *Session) setFiles(c *browser.Context, n *html.Node, text string) error {
	var paths []string
	for _, p := range strings.Split(text, "\n") {
		if p = strings.TrimSpace(p); p != "" {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		return errorf(errInvalidArgument, "invalid argument: no file path given")
	}
	if len(paths) > 1 && !hasAttr(n, "multiple") {
		return errorf(errInvalidArgument, "invalid argument: the file input does not accept multiple files")
	}
	var files []browser.InputFile
	for _, p := range paths {
		f, err := browser.ReadInputFile(p)
		if err != nil {
			return errorf(errInvalidArgument, "invalid argument: File not found: %s", p)
		}
		files = append(files, f)
	}
	// natively, with the trusted events of a user's selection
	if err := c.SetInputFiles(n, files, hasAttr(n, "multiple")); err != nil {
		return asError(err)
	}
	return nil
}

func pageSource(_ *Server, ss *Session, _ *request) (any, error) {
	res := ""
	err := ss.inContext(func(c *browser.Context) error {
		doc := c.Document()
		for n := doc.FirstChild; n != nil; n = n.NextSibling {
			if n.Type == html.ElementNode {
				res = c.OuterHTML(n)
				return nil
			}
		}
		res = c.DocumentHTML()
		return nil
	})
	return res, err
}

// ---------------------------------------------------------------------------
// Helpers

func isTag(n *html.Node, names ...string) bool {
	if n == nil || n.Type != html.ElementNode || n.Namespace != "" {
		return false
	}
	for _, name := range names {
		if n.Data == name {
			return true
		}
	}
	return false
}

func attr(n *html.Node, k string) string {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == k {
			return a.Val
		}
	}
	return ""
}

func hasAttr(n *html.Node, k string) bool {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == k {
			return true
		}
	}
	return false
}

func contains(anc, n *html.Node) bool {
	for p := n; p != nil; p = p.Parent {
		if p == anc {
			return true
		}
	}
	return false
}

// describe renders an element's start tag, like chromedriver's messages.
func describe(n *html.Node) string {
	if n == nil {
		return "(nothing)"
	}
	if n.Type != html.ElementNode {
		return n.Data
	}
	var b strings.Builder
	b.WriteString("<" + n.Data)
	for _, a := range n.Attr {
		v := a.Val
		if len(v) > 60 {
			v = v[:60] + "…"
		}
		fmt.Fprintf(&b, " %s=%s", a.Key, strconv.Quote(v))
	}
	b.WriteString(">")
	return b.String()
}

// arrayItems lists the items of a JavaScript array.
func arrayItems(v js.Value) []js.Value {
	o := v.Object()
	if o == nil {
		return nil
	}
	n := int(jsport.ToInt(jsport.Get(o, "length")))
	out := make([]js.Value, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, jsport.Get(o, strconv.Itoa(i)))
	}
	return out
}

// numbers converts a JavaScript array of numbers.
func numbers(v js.Value) []float64 {
	items := arrayItems(v)
	out := make([]float64, len(items))
	for i, x := range items {
		f := jsport.ToNum(x)
		if math.IsNaN(f) {
			f = 0
		}
		out[i] = f
	}
	return out
}
