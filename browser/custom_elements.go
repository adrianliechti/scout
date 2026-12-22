package browser

import (
	"strings"

	"golang.org/x/net/html"

	"github.com/adrianliechti/scout/js"
)

// Custom elements (HTML §4.13): the registry, element creation and
// upgrades, and custom element reactions.

type customElementDef struct {
	name      string // the custom element name
	localName string // == name, or the extended built-in's local name
	ctor      *js.Object
	observed  map[string]bool
	callbacks map[string]callable
	// constructionStack holds the elements being upgraded; nil entries are
	// "already constructed" markers.
	constructionStack []*html.Node
	formAssociated    bool
	disableInternals  bool
	disableShadow     bool
}

func (d *customElementDef) autonomous() bool { return d.localName == d.name }

var lifecycleCallbackNames = []string{"connectedCallback", "disconnectedCallback", "adoptedCallback",
	"attributeChangedCallback", "connectedMoveCallback"}

var formCallbackNames = []string{"formAssociatedCallback", "formResetCallback", "formDisabledCallback",
	"formStateRestoreCallback"}

type ceReaction struct {
	upgrade *customElementDef // an upgrade reaction, or else a callback
	cb      callable
	args    []js.Value
}

// ceState is the per-realm custom element bookkeeping.
type ceState struct {
	defs         map[*html.Node]*customElementDef
	isValues     map[*html.Node]string
	reactions    map[*html.Node][]ceReaction
	stack        [][]*html.Node
	backup       []*html.Node
	backupQueued bool
	defining     bool
	unknown      map[*html.Node]bool // failed creations, exposed as HTMLUnknownElement
	whenDefined  map[string]js.Value
	resolvers    map[string]func(js.Value)
	internals    map[*html.Node]*internalsState
	internalsObj map[*js.Object]*internalsState
	face         map[*html.Node]*faceRecord
	faceList     []*html.Node
	faceHold     int
	toStrings    callable
}

var reservedCustomNames = map[string]bool{
	"annotation-xml": true, "color-profile": true, "font-face": true, "font-face-src": true,
	"font-face-uri": true, "font-face-format": true, "font-face-name": true, "missing-glyph": true,
}

func validCustomElementName(name string) bool {
	if name == "" || name[0] < 'a' || name[0] > 'z' || !strings.Contains(name, "-") || reservedCustomNames[name] {
		return false
	}
	for _, r := range name {
		if r >= 'A' && r <= 'Z' {
			return false
		}
		switch r {
		case ' ', '\t', '\n', '\f', '\r', '/', '>', 0:
			return false
		}
	}
	return true
}

func (c *Context) ceInit() {
	if c.ce.defs != nil {
		return
	}
	c.ce.defs = map[*html.Node]*customElementDef{}
	c.ce.isValues = map[*html.Node]string{}
	c.ce.reactions = map[*html.Node][]ceReaction{}
	c.ce.unknown = map[*html.Node]bool{}
	c.ce.whenDefined = map[string]js.Value{}
	c.ce.resolvers = map[string]func(js.Value){}
	c.ce.internals = map[*html.Node]*internalsState{}
	c.ce.internalsObj = map[*js.Object]*internalsState{}
}

// lookupCustomDef implements "look up a custom element definition" for an
// element of doc.
func (c *Context) lookupCustomDef(doc *html.Node, ns, localName, is string) *customElementDef {
	if ns != "" || len(c.customElements) == 0 || doc != c.doc {
		return nil
	}
	if d := c.customElements[localName]; d != nil && d.localName == localName {
		return d
	}
	if is != "" {
		if d := c.customElements[is]; d != nil && d.localName == localName {
			return d
		}
	}
	return nil
}

// isCustom reports whether n's custom element state is "custom".
func (c *Context) isCustom(n *html.Node) bool { return c.customState[n] == "custom" }

// isDefinedElement implements :defined (state "uncustomized" or "custom").
func (c *Context) isDefinedElement(n *html.Node) bool {
	s := c.customState[n]
	return s == "" || s == "custom"
}

// setCustomState sets n's custom element state; whether it is defined is
// an element state :defined reads.
func (c *Context) setCustomState(n *html.Node, s string) {
	was := c.isDefinedElement(n)
	c.customState[n] = s
	if c.isDefinedElement(n) != was && cssUsesDefined.Load() {
		c.elemStateVersion++
	}
}

// inertNode reports whether n lives in a document without a browsing
// context (template contents, DOMParser and createHTMLDocument documents).
func (c *Context) inertNode(n *html.Node) bool {
	r := c.shadowIncludingRoot(n)
	if c.isFragment(r) {
		for _, f := range c.templateContent {
			if f == r {
				return true
			}
		}
	}
	return c.ownerDocument(n) != c.doc
}

// ---------------------------------------------------------------------------
// Reactions

// ceScope runs fn as a [CEReactions] API: reactions enqueued meanwhile run
// when it returns (or throws).
func (c *Context) ceScope(fn func()) {
	c.ce.stack = append(c.ce.stack, nil)
	defer c.cePop()
	fn()
}

func (c *Context) cePop() {
	top := len(c.ce.stack) - 1
	q := c.ce.stack[top]
	c.ce.stack[top] = nil
	c.ce.stack = c.ce.stack[:top]
	if len(q) > 0 {
		c.ceInvoke(q)
	}
}

func (c *Context) ceEnqueueElement(n *html.Node) {
	if len(c.ce.stack) > 0 {
		top := len(c.ce.stack) - 1
		c.ce.stack[top] = append(c.ce.stack[top], n)
		return
	}
	c.ce.backup = append(c.ce.backup, n)
	if !c.ce.backupQueued {
		c.ce.backupQueued = true
		c.queueMicrotask(func() {
			q := c.ce.backup
			c.ce.backup = nil
			c.ce.backupQueued = false
			c.ceInvoke(q)
		})
	}
}

func (c *Context) ceInvoke(queue []*html.Node) {
	for _, n := range queue {
		for len(c.ce.reactions[n]) > 0 {
			r := c.ce.reactions[n][0]
			c.ce.reactions[n] = c.ce.reactions[n][1:]
			if len(c.ce.reactions[n]) == 0 {
				delete(c.ce.reactions, n)
			}
			if r.upgrade != nil {
				if err := c.upgradeElement(n, r.upgrade); err != nil {
					c.reportException(err)
				}
				continue
			}
			_, _ = c.Call(r.cb, c.wrap(n), r.args...)
		}
	}
}

func (c *Context) ceEnqueueUpgrade(n *html.Node, def *customElementDef) {
	c.ceInit()
	c.ce.reactions[n] = append(c.ce.reactions[n], ceReaction{upgrade: def})
	c.ceEnqueueElement(n)
}

// ceEnqueueCallback enqueues a lifecycle callback reaction for n.
func (c *Context) ceEnqueueCallback(n *html.Node, name string, args ...js.Value) {
	def := c.ce.defs[n]
	if def == nil {
		return
	}
	cb := def.callbacks[name]
	if cb == nil {
		return
	}
	if name == "attributeChangedCallback" && !def.observed[toStr(args[0])] {
		return
	}
	c.ce.reactions[n] = append(c.ce.reactions[n], ceReaction{cb: cb, args: args})
	c.ceEnqueueElement(n)
}

// tryUpgrade implements "try to upgrade an element".
func (c *Context) tryUpgrade(n *html.Node) {
	if n.Type != html.ElementNode || n.Namespace != "" {
		return
	}
	if s := c.customState[n]; s != "undefined" && !(s == "" && strings.Contains(n.Data, "-")) {
		return
	}
	if def := c.lookupCustomDef(c.ownerDocument(n), n.Namespace, n.Data, c.ce.isValues[n]); def != nil {
		c.ceEnqueueUpgrade(n, def)
	}
}

// upgradeElement implements "upgrade an element".
func (c *Context) upgradeElement(n *html.Node, def *customElementDef) error {
	if s := c.customState[n]; s != "" && s != "undefined" {
		return nil
	}
	c.ceInit()
	c.ce.defs[n] = def
	c.setCustomState(n, "failed")
	if def.callbacks["attributeChangedCallback"] != nil {
		for _, a := range append([]html.Attribute(nil), n.Attr...) {
			name := qualifiedAttrName(a)
			ns := js.Value(js.Null)
			if a.Namespace != "" {
				ns = js.Str(attrNamespaceURI(a))
			}
			c.ceEnqueueCallback(n, "attributeChangedCallback", js.Str(name), js.Null, js.Str(a.Val), ns)
		}
	}
	if c.isConnected(n) {
		c.ceEnqueueCallback(n, "connectedCallback")
	}
	def.constructionStack = append(def.constructionStack, n)
	var res js.Value
	var err error
	if def.disableShadow && c.shadowRoots[n] != nil {
		err = c.jsError(c.domExceptionValue("NotSupportedError", "Failed to upgrade the element: the definition disables shadow roots but the element has one."))
	} else {
		c.setCustomState(n, "precustomized")
		res, err = c.guard(func() (js.Value, error) { return objValue(jsConstruct(def.ctor.Value())) })
	}
	def.constructionStack = def.constructionStack[:len(def.constructionStack)-1]
	if err == nil && !res.SameValue(c.wrap(n)) {
		err = c.jsError(newTypeError(c.realm(), "Failed to construct 'CustomElement': The result must implement HTMLElement interface").Value())
	}
	if err != nil {
		c.setCustomState(n, "failed")
		delete(c.ce.defs, n)
		delete(c.ce.reactions, n)
		return err
	}
	c.setCustomState(n, "custom")
	if def.formAssociated {
		c.formAssociate(n)
	}
	return nil
}

// jsError turns a value into the error a JavaScript throw of it gives.
func (c *Context) jsError(v js.Value) error {
	if c.thrower == nil {
		fn, _ := c.realm().RunBuiltin("", "(function (e) { throw e; })")
		c.thrower, _ = assertFunction(fn)
	}
	_, err := c.thrower(js.Undefined, v)
	return err
}

// ---------------------------------------------------------------------------
// Element creation

// createElementFor implements DOM "create an element" for localName in the
// HTML namespace of doc. With sync set, a defined autonomous custom element
// is constructed right away; otherwise it gets an upgrade reaction.
func (c *Context) createElementFor(doc *html.Node, n *html.Node, is string, sync bool) *html.Node {
	def := c.lookupCustomDef(doc, n.Namespace, n.Data, is)
	if def == nil {
		if is != "" || (n.Namespace == "" && validCustomElementName(n.Data)) {
			c.setCustomState(n, "undefined")
		}
		if is != "" {
			c.ceInit()
			c.ce.isValues[n] = is
		}
		return n
	}
	c.ceInit()
	if !def.autonomous() {
		// Customized built-in.
		c.ce.isValues[n] = is
		c.setCustomState(n, "undefined")
		if sync {
			if err := c.upgradeElement(n, def); err != nil {
				c.reportException(err)
			}
		} else {
			c.ceEnqueueUpgrade(n, def)
		}
		return n
	}
	if !sync {
		c.setCustomState(n, "undefined")
		c.ceEnqueueUpgrade(n, def)
		return n
	}
	res, err := c.guard(func() (js.Value, error) { return objValue(jsConstruct(def.ctor.Value())) })
	var result *html.Node
	if err == nil {
		result = c.nodeArg(res)
		if result == nil || result.Type != html.ElementNode || result.Namespace != "" || c.classFor(result) == nil {
			err = c.jsError(newTypeError(c.realm(), "Failed to execute 'createElement' on 'Document': The result must implement HTMLElement interface").Value())
		} else {
			msg := ""
			switch {
			case len(result.Attr) > 0:
				msg = "The result must not have attributes"
			case result.FirstChild != nil:
				msg = "The result must not have children"
			case result.Parent != nil:
				msg = "The result must not have a parent"
			case c.ownerDocument(result) != doc:
				msg = "The result must be in the same document"
			case result.Data != n.Data:
				msg = "The result must have the same localName"
			}
			if msg != "" {
				err = c.jsError(c.domExceptionValue("NotSupportedError", "Failed to execute 'createElement' on 'Document': "+msg))
			}
		}
	}
	if err != nil {
		c.reportException(err)
		c.setCustomState(n, "failed")
		c.ce.unknown[n] = true
		return n
	}
	return result
}

// parserCreateElement is "create an element for a token" for a node the
// parser is about to insert: a defined custom element is constructed now,
// before its attributes are added. It returns the element to insert in
// place of n (the constructor's result for autonomous custom elements).
func (c *Context) parserCreateElement(n *html.Node) *html.Node {
	if n.Type != html.ElementNode || n.Namespace != "" {
		return n
	}
	is := attr(n, "is")
	def := c.lookupCustomDef(c.doc, "", n.Data, is)
	if def == nil {
		if validCustomElementName(n.Data) || is != "" {
			c.setCustomState(n, "undefined")
			if is != "" {
				c.ceInit()
				c.ce.isValues[n] = is
			}
		}
		return n
	}
	c.ceInit()
	c.microtaskCheckpoint()
	attrs := n.Attr
	n.Attr = nil
	result := n
	c.dynamicMarkupBlock++
	defer func() { c.dynamicMarkupBlock-- }()
	c.ceScope(func() {
		if def.autonomous() {
			result = c.createElementFor(c.doc, n, "", true)
		} else {
			c.ce.isValues[n] = is
			c.setCustomState(n, "undefined")
			if err := c.upgradeElement(n, def); err != nil {
				c.reportException(err)
			}
		}
		// Attributes are appended after construction.
		result.Attr = append(result.Attr, attrs...)
		if c.isCustom(result) {
			for _, a := range attrs {
				ns := js.Value(js.Null)
				if a.Namespace != "" {
					ns = js.Str(attrNamespaceURI(a))
				}
				c.ceEnqueueCallback(result, "attributeChangedCallback", js.Str(qualifiedAttrName(a)), js.Null, js.Str(a.Val), ns)
			}
		}
	})
	return result
}

// elementsCreatedAsync handles elements created without the synchronous
// custom elements flag (cloning): defined ones get upgrade reactions.
func (c *Context) elementsCreatedAsync(nodes []*html.Node) {
	for _, n := range nodes {
		if n.Type != html.ElementNode {
			continue
		}
		if c.inertNode(n) {
			if validCustomElementName(n.Data) && n.Namespace == "" {
				c.setCustomState(n, "undefined")
			}
			continue
		}
		c.createElementFor(c.ownerDocument(n), n, c.ce.isValues[n], false)
	}
}

// ---------------------------------------------------------------------------
// The [HTMLConstructor] of HTMLElement and its subclasses.

func (c *Context) htmlConstruct(iface string, call *js.Call, this *js.Object) (*js.Object, error) {
	nt := call.NewTarget()
	var def *customElementDef
	if nt != nil {
		for _, d := range c.customElements {
			if d.ctor == nt {
				def = d
				break
			}
		}
	}
	if def == nil {
		throwErr(js.TypeError("Failed to construct '" + iface + "': Illegal constructor"))
	}
	if def.autonomous() {
		if iface != "HTMLElement" {
			throwErr(js.TypeError("Failed to construct '" + iface + "': Illegal constructor: autonomous custom elements must extend HTMLElement"))
		}
	} else {
		want := "HTMLUnknownElement"
		if name, ok := htmlTagClass[def.localName]; ok {
			want = name
		} else if knownHTMLElements[def.localName] {
			want = "HTMLElement"
		}
		// A customized built-in extends the interface of the element it
		// extends, exactly: HTMLButtonElement for a button, HTMLElement for
		// a section. This holds for upgrades too, which then fail.
		if want != iface {
			throwErr(js.TypeError("Failed to construct '" + iface + "': Illegal constructor: localName does not match the HTML element interface"))
		}
	}
	if len(def.constructionStack) == 0 {
		c.ceInit()
		n := newElement(def.localName, "")
		c.setWrapper(n, this)
		this.SetHost(n)
		c.setCustomState(n, "custom")
		c.ce.defs[n] = def
		if !def.autonomous() {
			c.ce.isValues[n] = def.name
		}
		if def.formAssociated {
			c.faceRegister(n)
		}
		return nil, nil
	}
	top := len(def.constructionStack) - 1
	n := def.constructionStack[top]
	if n == nil {
		throwErr(js.TypeError("Failed to construct 'HTMLElement': This instance is already constructed"))
	}
	def.constructionStack[top] = nil
	if existing := c.wrappers[n]; existing != nil {
		if proto, ok := asObj(jsGet(nt, "prototype")); ok {
			_ = existing.SetPrototype(proto)
		}
		return existing, nil
	}
	c.setWrapper(n, this)
	this.SetHost(n)
	return nil, nil
}

// constructCustomElement is the HTMLElement constructor.
func (c *Context) constructCustomElement(call *js.Call, this *js.Object) (*js.Object, error) {
	return c.htmlConstruct("HTMLElement", call, this)
}

// ---------------------------------------------------------------------------
// Registry

func (c *Context) installCustomElements() {
	vm := c.realm()
	c.ceInit()
	reg := c.defineClass("CustomElementRegistry", nil, nil)
	reg.method("define", func(call *js.Call) (js.Value, error) {
		name := call.String(0)
		ctor, ok := asObj(call.Arg(1))
		if ok {
			_, ok = assertConstructor(ctor.Value())
		}
		if !ok {
			return js.Undefined, js.TypeError("Failed to execute 'define' on 'CustomElementRegistry': parameter 2 is not a constructor.")
		}
		if !validCustomElementName(name) {
			return js.Undefined, js.DOMException("SyntaxError", "Failed to execute 'define' on 'CustomElementRegistry': \""+name+"\" is not a valid custom element name")
		}
		if c.customElements[name] != nil {
			return js.Undefined, js.DOMException("NotSupportedError", "Failed to execute 'define' on 'CustomElementRegistry': the name \""+name+"\" has already been used with this registry")
		}
		for _, d := range c.customElements {
			if d.ctor == ctor {
				return js.Undefined, js.DOMException("NotSupportedError", "Failed to execute 'define' on 'CustomElementRegistry': this constructor has already been used with this registry")
			}
		}
		localName := name
		if o, ok := asObj(call.Arg(2)); ok {
			if ext := jsGet(o, "extends"); !isNullish(ext) {
				e := toStr(ext)
				if validCustomElementName(e) {
					return js.Undefined, js.DOMException("NotSupportedError", "Failed to execute 'define' on 'CustomElementRegistry': \""+e+"\" is a valid custom element name")
				}
				if _, ok := htmlTagClass[e]; !ok && !knownHTMLElements[e] {
					return js.Undefined, js.DOMException("NotSupportedError", "Failed to execute 'define' on 'CustomElementRegistry': \""+e+"\" is an HTMLUnknownElement")
				}
				localName = e
			}
		}
		if c.ce.defining {
			return js.Undefined, js.DOMException("NotSupportedError", "Failed to execute 'define' on 'CustomElementRegistry': this registry is already defining an element")
		}
		c.ce.defining = true
		def := &customElementDef{name: name, localName: localName, ctor: ctor, observed: map[string]bool{}, callbacks: map[string]callable{}}
		func() {
			defer func() { c.ce.defining = false }()
			proto, ok := asObj(jsGet(ctor, "prototype"))
			if !ok {
				c.throwType("Failed to execute 'define' on 'CustomElementRegistry': The prototype of the constructor is not an object.")
			}
			readCallbacks := func(names []string) {
				for _, k := range names {
					v := jsGet(proto, k)
					if v.IsUndefined() {
						continue
					}
					fn, ok := assertFunction(v)
					if !ok {
						c.throwType("Failed to execute 'define' on 'CustomElementRegistry': The '%s' property of the prototype is not a function.", k)
					}
					def.callbacks[k] = fn
				}
			}
			readCallbacks(lifecycleCallbackNames)
			if def.callbacks["attributeChangedCallback"] != nil {
				for _, s := range c.toStringSeq(jsGet(ctor, "observedAttributes")) {
					def.observed[s] = true
				}
			}
			for _, s := range c.toStringSeq(jsGet(ctor, "disabledFeatures")) {
				switch s {
				case "internals":
					def.disableInternals = true
				case "shadow":
					def.disableShadow = true
				}
			}
			if fa := jsGet(ctor, "formAssociated"); !fa.IsUndefined() && fa.Truthy() {
				def.formAssociated = true
				readCallbacks(formCallbackNames)
			}
		}()
		c.customElements[name] = def
		// Upgrade candidates in shadow-including tree order.
		c.walkShadowIncluding(c.doc, func(n *html.Node) {
			if n.Type == html.ElementNode && n.Namespace == "" && n.Data == localName && c.customState[n] != "custom" && c.customState[n] != "failed" {
				if def.autonomous() || c.ce.isValues[n] == name {
					c.ceEnqueueUpgrade(n, def)
				}
			}
		})
		if p := c.ce.resolvers[name]; p != nil {
			p(ctor.Value())
			delete(c.ce.resolvers, name)
		}
		if _, ok := c.ce.whenDefined[name]; !ok {
			p, resolve, _ := vm.NewPromise()
			resolve(ctor.Value())
			c.ce.whenDefined[name] = p.Value()
		}
		return js.Undefined, nil
	})
	reg.method("get", func(call *js.Call) (js.Value, error) {
		if d := c.customElements[call.String(0)]; d != nil {
			return d.ctor.Value(), nil
		}
		return js.Undefined, nil
	})
	reg.method("getName", func(call *js.Call) (js.Value, error) {
		for name, d := range c.customElements {
			if d.ctor.Value().SameValue(call.Arg(0)) {
				return js.Str(name), nil
			}
		}
		return js.Null, nil
	})
	reg.method("whenDefined", func(call *js.Call) (js.Value, error) {
		name := call.String(0)
		if !validCustomElementName(name) {
			return c.rejectedPromise(c.domExceptionValue("SyntaxError", "Failed to execute 'whenDefined' on 'CustomElementRegistry': \""+name+"\" is not a valid custom element name")), nil
		}
		if p, ok := c.ce.whenDefined[name]; ok {
			return p, nil
		}
		p, resolve, _ := vm.NewPromise()
		pv := p.Value()
		if d := c.customElements[name]; d != nil {
			resolve(d.ctor.Value())
		} else {
			c.ce.resolvers[name] = resolve
		}
		c.ce.whenDefined[name] = pv
		return pv, nil
	})
	reg.method("upgrade", func(call *js.Call) (js.Value, error) {
		root := c.nodeParam(call, 0, "upgrade", "CustomElementRegistry")
		c.walkShadowIncluding(root, func(n *html.Node) {
			if n.Type != html.ElementNode || n.Namespace != "" {
				return
			}
			if s := c.customState[n]; s == "custom" || s == "failed" {
				return
			}
			if c.inertNode(n) {
				return
			}
			if def := c.lookupCustomDef(c.ownerDocument(n), "", n.Data, c.ce.isValues[n]); def != nil {
				c.ceEnqueueUpgrade(n, def)
			}
		})
		return js.Undefined, nil
	})
	c.customRegistry = reg.instance()
}

// toStringSeq converts an iterable to a sequence<DOMString> (undefined: none).
func (c *Context) toStringSeq(v js.Value) []string {
	if v.IsUndefined() {
		return nil
	}
	if c.ce.toStrings == nil {
		fn, err := c.realm().RunBuiltin("", "(function (v) { if (Object(v) !== v) throw new TypeError('The provided value cannot be converted to a sequence.'); return Array.from(v, String); })")
		if err != nil {
			return nil
		}
		c.ce.toStrings, _ = assertFunction(fn)
	}
	res, err := c.ce.toStrings(js.Undefined, v)
	if err != nil {
		throwErr(err)
	}
	var out []string
	_ = exportTo(res, &out)
	return out
}

// walkShadowIncluding visits n's shadow-including inclusive descendants in
// shadow-including tree order.
func (c *Context) walkShadowIncluding(n *html.Node, fn func(*html.Node)) {
	fn(n)
	if n.Type == html.ElementNode {
		if sr := c.shadowRoots[n]; sr != nil {
			c.walkShadowIncluding(sr, fn)
		}
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		c.walkShadowIncluding(ch, fn)
	}
}

func (c *Context) domExceptionValue(name, msg string) js.Value {
	if c.helpers.domException != nil {
		v, err := c.helpers.domException(js.Undefined, js.Str(msg), js.Str(name))
		if err == nil {
			return v
		}
	}
	return c.realm().NewError(js.KindError, msg).Value()
}

// ---------------------------------------------------------------------------
// Hooks called by the mutation primitives.

// connectedCallbacks runs when n was inserted into a connected parent.
func (c *Context) connectedCallbacks(n *html.Node) {
	if len(c.customElements) == 0 && len(c.ce.defs) == 0 {
		return
	}
	c.walkShadowIncluding(n, func(e *html.Node) {
		if e.Type != html.ElementNode {
			return
		}
		if c.isCustom(e) {
			c.ceEnqueueCallback(e, "connectedCallback")
		} else {
			c.tryUpgrade(e)
		}
	})
}

// disconnectedCallbacks runs when n was removed from a connected parent.
func (c *Context) disconnectedCallbacks(n *html.Node) {
	if len(c.ce.defs) == 0 {
		return
	}
	c.walkShadowIncluding(n, func(e *html.Node) {
		if e.Type == html.ElementNode && c.isCustom(e) {
			c.ceEnqueueCallback(e, "disconnectedCallback")
		}
	})
}

// adoptedCallbacks runs when n moved from oldDoc to newDoc.
func (c *Context) adoptedCallbacks(n, oldDoc, newDoc *html.Node) {
	if len(c.ce.defs) == 0 || oldDoc == newDoc {
		return
	}
	c.walkShadowIncluding(n, func(e *html.Node) {
		if e.Type == html.ElementNode && c.isCustom(e) {
			c.ceEnqueueCallback(e, "adoptedCallback", c.wrap(oldDoc), c.wrap(newDoc))
		}
	})
}

func (c *Context) attributeChanged(n *html.Node, name, old string, had bool, newVal *string) {
	if !c.isCustom(n) {
		return
	}
	oldV := js.Value(js.Null)
	if had {
		oldV = js.Str(old)
	}
	newV := js.Value(js.Null)
	if newVal != nil {
		newV = js.Str(*newVal)
	}
	c.ceEnqueueCallback(n, "attributeChangedCallback", js.Str(name), oldV, newV, js.Null)
}

// formAssociate is called when a form-associated custom element is
// upgraded; form owner tracking is in forms.go.
func (c *Context) formAssociate(n *html.Node) { c.faceRegister(n) }

// checkDynamicMarkup throws while the parser constructs a custom element
// (the throw-on-dynamic-markup-insertion counter).
func (c *Context) checkDynamicMarkup(method string) {
	if c.dynamicMarkupBlock > 0 {
		c.throwDOM("InvalidStateError", "Failed to execute '"+method+"' on 'Document': Custom Element constructor should not use open(), write() or close().")
	}
}
