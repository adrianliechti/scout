package browser

// Glue between the CSS engine and the DOM: element and document accessors,
// mutation hooks, checkVisibility and natives for cssom.js.

import (
	"math"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// cssInstallElementSheets defines HTMLLinkElement.sheet, HTMLStyleElement.sheet
// and HTMLStyleElement.disabled.
func (c *Context) cssInstallElementSheets(link, style *class) {
	link.getter("sheet", func(this js.Value) (js.Value, error) {
		s := c.cssLinkSheet(c.thisElement(this))
		if s == nil {
			return js.Null, nil
		}
		return c.cssSheetObject(s), nil
	})
	// [PutForwards=value] DOMTokenList
	style.accessor("blocking", func(this js.Value) (js.Value, error) {
		return c.tokenList(c.thisElement(this), "blocking"), nil
	}, func(this js.Value, v js.Value) error {
		c.setAttribute(c.thisElement(this), "blocking", toStr(v))
		return nil
	})
	style.getter("sheet", func(this js.Value) (js.Value, error) {
		s := c.cssStyleSheetFor(c.thisElement(this))
		if s == nil {
			return js.Null, nil
		}
		return c.cssSheetObject(s), nil
	})
	style.accessor("disabled", func(this js.Value) (js.Value, error) {
		s := c.cssStyleSheetFor(c.thisElement(this))
		return js.Bool(s != nil && s.disabled), nil
	}, func(this js.Value, v js.Value) error {
		s := c.cssStyleSheetFor(c.thisElement(this))
		if s != nil && s.disabled != v.Truthy() {
			s.disabled = v.Truthy()
			c.cssSheetChanged(s)
		}
		return nil
	})
}

// cssInstallRootSheets defines styleSheets and adoptedStyleSheets on
// Document or ShadowRoot.
func (c *Context) cssInstallRootSheets(cl *class) {
	cl.getter("styleSheets", func(this js.Value) (js.Value, error) {
		return c.cssStyleSheets(c.thisNode(this)), nil
	})
	cl.accessor("adoptedStyleSheets", func(this js.Value) (js.Value, error) {
		return c.cssAdoptedArray(c.thisNode(this)).Value(), nil
	}, func(this js.Value, v js.Value) error {
		c.cssSetAdopted(c.thisNode(this), v)
		return nil
	})
}

func (c *Context) cssAdoptedArray(root *html.Node) *js.Object {
	st := c.cssState()
	if a := st.adoptedArr.get(root); a != nil {
		return a
	}
	a := c.realm().NewArray()
	st.adoptedArr.set(root, a)
	return a
}

// cssSetAdopted implements the adoptedStyleSheets setter.
func (c *Context) cssSetAdopted(root *html.Node, v js.Value) {
	vm := c.realm()
	if isNullish(v) {
		c.throwType("Failed to set the 'adoptedStyleSheets' property: The provided value cannot be converted to a sequence.")
	}
	o, ok := asObj(v)
	if !ok {
		c.throwType("Failed to set the 'adoptedStyleSheets' property: The provided value cannot be converted to a sequence.")
	}
	from, _ := assertFunction(jsGet(jsGet(vm.Global(), "Array").Object(), "from"))
	lst, err := from(js.Undefined, o.Value())
	if err != nil {
		throwErr(err)
	}
	arr := lst.Object()
	n := int(toInt(jsGet(arr, "length")))
	var sheets []*cssSheet
	for i := 0; i < n; i++ {
		item := jsGet(arr, itoa(i))
		s := c.cssSheetOf(item)
		if s == nil {
			if o, ok := asObj(item); ok {
				if t, _ := o.GetAtom(js.SymbolToStringTag); toStr(t) == "CSSStyleSheet" || c.foreignBrand(o.Value()) == "CSSStyleSheet" {
					// another realm's sheet
					sheets = append(sheets, &cssSheet{})
					continue
				}
			}
			c.throwType("Failed to set the 'adoptedStyleSheets' property: Failed to convert value to 'CSSStyleSheet'.")
		}
		sheets = append(sheets, s)
	}
	target := c.cssAdoptedArray(root)
	_ = target.Set("length", js.Int(0))
	defer c.cssAdoptedChanged(root)
	doc := c.ownerDocument(root)
	if root.Type == html.DocumentNode && c.shadowHosts.get(root) == nil {
		doc = root
	}
	for i, s := range sheets {
		if !s.constructed {
			c.throwDOM("NotAllowedError", "Can't adopt non-constructed stylesheets.")
		}
		if s.constructorDoc != doc && !(s.constructorDoc == c.doc && doc == c.doc) {
			c.throwDOM("NotAllowedError", "Sharing constructed stylesheets in multiple documents is not allowed")
		}
		_ = target.Set(itoa(i), s.obj.Value())
	}
}

func itoa(i int) string {
	if i >= 0 && i < 10 {
		return string(rune('0' + i))
	}
	var b [20]byte
	p := len(b)
	neg := i < 0
	if neg {
		i = -i
	}
	for i > 0 {
		p--
		b[p] = byte('0' + i%10)
		i /= 10
	}
	if neg {
		p--
		b[p] = '-'
	}
	return string(b[p:])
}

// cssAdoptedChanged invalidates after root's adoptedStyleSheets changed.
func (c *Context) cssAdoptedChanged(root *html.Node) {
	c.cssSheetsMoved()
	c.cssTreeChanged(root)
}

// cssShadowAttached restyles a host's subtree after it got a shadow root:
// the flat tree changed there only (its children are slotted or not
// rendered now).
func (c *Context) cssShadowAttached(host *html.Node) {
	if c.css == nil {
		return
	}
	c.css.cq.nearest = nil // (other query containers)
	c.cssDropHost(host)
}

// cssDropHost drops the styles and the layout of a shadow host's subtree.
func (c *Context) cssDropHost(host *html.Node) {
	c.layoutCache = nil
	c.lyRelayoutAll() // (the host's children in the flat tree change)
	c.cssDropTree(host)
	c.cssAnimSchedule()
}

// cssDropTree drops the styles of a shadow host's subtree, its shadow
// trees included.
func (c *Context) cssDropTree(host *html.Node) {
	inv := cssInvalidator{c: c, st: c.cssState(), budget: math.MaxInt}
	inv.dropTree(host)
}

// cssAdoptedSheets reads a root's adopted sheets.
func (c *Context) cssAdoptedSheets(root *html.Node) []*cssSheet {
	st := c.cssState()
	a := st.adoptedArr.get(root)
	if a == nil {
		return nil
	}
	n := int(toInt(jsGet(a, "length")))
	var out []*cssSheet
	for i := 0; i < n; i++ {
		if s := c.cssSheetOf(jsGet(a, itoa(i))); s != nil && s.constructed {
			out = append(out, s)
		}
	}
	return out
}

// cssCheckVisibility implements Element.checkVisibility(options).
func (c *Context) cssCheckVisibility(n *html.Node, opts js.Value) bool {
	if n == nil || !c.isRendered(n) && (n.Namespace != "svg" || svgOutermost(n) || !c.svgLaid(n)) {
		return false
	}
	if c.cssDisplay(n) == "contents" {
		return false
	}
	flag := func(names ...string) bool {
		o, ok := asObj(opts)
		if !ok {
			return false
		}
		for _, name := range names {
			if v := jsGet(o, name); !v.IsUndefined() && v.Truthy() {
				return true
			}
		}
		return false
	}
	// content-visibility: hidden ancestors skip their contents
	if c.cssInSkippedContents(n) {
		return false
	}
	if flag("contentVisibilityAuto") {
		// an ancestor's content-visibility: auto skips its contents
		for p := c.cssInheritParent(n); p != nil; p = c.cssInheritParent(p) {
			if c.cssProp(p, "content-visibility") == "auto" && c.cvSkipped(p) {
				return false
			}
		}
	}
	if flag("opacityProperty", "checkOpacity") {
		for p := n; p != nil; p = c.cssInheritParent(p) {
			if c.cssProp(p, "opacity") == "0" {
				return false
			}
		}
	}
	if flag("visibilityProperty", "checkVisibilityCSS") {
		if v := c.cssProp(n, "visibility"); v != "visible" {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// Mutation hooks

// cssInserted runs when n was connected: <style> elements fire load and
// stylesheet links start loading.
func (c *Context) cssInserted(n *html.Node) {
	if !c.cssState().animRules {
		// a <style> (or its text) that declares animations
		style := n
		if n.Type == html.TextNode {
			style = n.Parent
		}
		if style != nil && isTag(style, "style") && strings.Contains(cssChildText(style), "animation") {
			c.cssState().animRules = true
		}
	}
	if !c.cssState().transRules {
		style := n
		if n.Type == html.TextNode {
			style = n.Parent
		}
		if style != nil && isTag(style, "style") && strings.Contains(cssChildText(style), "transition") {
			c.cssState().transRules = true
		}
	}
	st := c.cssState()
	visit := func(e *html.Node) {
		if e.Type != html.ElementNode {
			return
		}
		if !st.animRules || !st.transRules {
			c.cssStyleAttrRules(e)
		}
		c.styleAttr(e) // (has a policy decide)
		if e.Namespace != "" {
			return
		}
		switch e.Data {
		case "style":
			if cssStyleTypeOK(e) {
				c.cssStyleImports(e, cssChildText(e))
				c.cssStyleLoaded(e)
			}
		case "link":
			c.cssLinkUpdate(e)
		}
	}
	// shadow trees too (a declarative shadow root comes with its host)
	var walk func(r *html.Node)
	walk = func(r *html.Node) {
		for d := r.FirstChild; d != nil; d = d.NextSibling {
			if d.Type != html.ElementNode {
				continue
			}
			visit(d)
			walk(d)
			if sr := c.shadowRoots.get(d); sr != nil {
				walk(sr)
			}
		}
	}
	visit(n)
	walk(n)
	if sr := c.shadowRoots.get(n); sr != nil {
		walk(sr)
	}
	c.cssAnimSchedule()
}

// cssStyleAttrRules notes that n's style attribute declares animations or
// transitions.
func (c *Context) cssStyleAttrRules(n *html.Node) {
	s, ok := getAttr(n, "style")
	if !ok || len(s) < len("animation:a") {
		return
	}
	s = strings.ToLower(s)
	if strings.Contains(s, "animation") {
		c.cssState().animRules = true
	}
	if strings.Contains(s, "transition") {
		c.cssState().transRules = true
	}
}

// cssAttrChanged runs after an attribute of n changed.
func (c *Context) cssAttrChanged(n *html.Node, name string) {
	if name == "style" {
		if c.mainWorld != nil {
			c.allowStyle(n, attr(n, "style")) // an automation client's
		}
		c.styleAttr(n)
		c.cssStyleAttrRules(n)
	}
	c.cssAnimSchedule()
	if n.Type != html.ElementNode || n.Namespace != "" {
		return
	}
	switch n.Data {
	case "link":
		switch name {
		case "href", "rel", "as", "import", "media", "type", "disabled", "crossorigin", "imagesrcset", "imagesizes", "referrerpolicy", "integrity":
			if c.isConnected(n) {
				c.cssLinkUpdate(n)
				if name == "media" && hasAttr(n, "import") {
					c.cssTreeChanged(rootOf(n))
					c.cssSheetsMoved()
				}
			}
		}
	}
}

// cssQueueEvent fires a simple event at an element as a task; check, when
// set, must still hold when the task runs.
func (c *Context) cssQueueEvent(n *html.Node, typ string, check func() bool) {
	p := c.page
	if p == nil {
		return
	}
	requests := p.requestStarted()
	c.post(func() {
		defer requests.finished()
		if c.disposed {
			return
		}
		if check != nil && !check() {
			return
		}
		c.fire(n, typ, false, false)
		c.microtaskCheckpoint()
	})
}

// ---------------------------------------------------------------------------
// Natives for cssom.js

func (c *Context) cssNatives() *js.Object {
	vm := c.realm()
	p := vm.NewObject()
	_ = p.Set("supports", newFn(vm, "supports", func(call *js.Call) (js.Value, error) {
		if call.Len() >= 2 {
			name := call.String(0)
			value := call.String(1)
			if !strings.HasPrefix(name, "--") {
				name = strings.ToLower(name)
				if !cssKnownProperty(name) {
					return js.Bool(false), nil
				}
			}
			return js.Bool(cssSupportsDecl(name, cssTrimWS(cssParseComponents(value)))), nil
		}
		text := call.String(0)
		if r, ok := cssParseSupports(cssParseComponents(text)); ok {
			return js.Bool(r), nil
		}
		if r, ok := cssParseSupports(cssParseComponents("(" + text + ")")); ok {
			return js.Bool(r), nil
		}
		return js.Bool(false), nil
	}))
	_ = p.Set("mediaMatches", newFn(vm, "mediaMatches", func(call *js.Call) (js.Value, error) {
		if c.disposed { // a document that is gone has no viewport
			return js.Bool(false), nil
		}
		return js.Bool(c.cssMediaMatches(cssParseMediaListText(call.String(0)))), nil
	}))
	_ = p.Set("mediaList", newFn(vm, "mediaList", func(call *js.Call) (js.Value, error) {
		c.mediaLists.Set(call.Arg(0).Object(), true)
		return js.Undefined, nil
	}))
	_ = p.Set("mediaText", newFn(vm, "mediaText", func(call *js.Call) (js.Value, error) {
		return js.Str(cssParseMediaListText(call.String(0)).text()), nil
	}))
	_ = p.Set("computed", newFn(vm, "computed", func(call *js.Call) (js.Value, error) {
		if v, ok := c.forwardGlobalCall(call, "getComputedStyle"); ok { // another realm's element (membrane.go)
			return v, nil
		}
		n := c.nodeArg(call.Arg(0))
		if n == nil || n.Type != html.ElementNode {
			return js.Undefined, js.TypeError("Failed to execute 'getComputedStyle' on 'Window': parameter 1 is not of type 'Element'.")
		}
		pseudo := ""
		if v := call.Arg(1); !isNullish(v) {
			pseudo = strings.ToLower(strings.TrimSpace(toStr(v)))
			pseudo = strings.TrimPrefix(strings.TrimPrefix(pseudo, ":"), ":")
			switch pseudo {
			case "before", "after", "marker", "details-content", "placeholder", "first-line", "first-letter", "selection", "backdrop", "file-selector-button":
			case "":
			default:
				pseudo = "invalid"
			}
		}
		return c.cssComputedStyle(n, pseudo), nil
	}))
	_ = p.Set("registerProperty", newFn(vm, "registerProperty", func(call *js.Call) (js.Value, error) {
		o, ok := asObj(call.Arg(0))
		if !ok {
			return js.Undefined, js.TypeError("Failed to execute 'registerProperty' on 'CSS': parameter 1 is not of type 'PropertyDefinition'.")
		}
		name := jsGet(o, "name")
		if name.IsUndefined() {
			return js.Undefined, js.TypeError("Failed to execute 'registerProperty' on 'CSS': required member name is undefined.")
		}
		inh := jsGet(o, "inherits")
		if inh.IsUndefined() {
			return js.Undefined, js.TypeError("Failed to execute 'registerProperty' on 'CSS': required member inherits is undefined.")
		}
		nm := toStr(name)
		if !strings.HasPrefix(nm, "--") {
			return js.Undefined, js.DOMException("SyntaxError", "The name provided is not a valid custom property name.")
		}
		st := c.cssState()
		if st.registered == nil {
			st.registered = map[string]*cssRegProp{}
		}
		if st.registered[nm] != nil {
			return js.Undefined, js.DOMException("InvalidModificationError", "The name provided has already been registered.")
		}
		rp := &cssRegProp{syntax: "*", inherits: inh.Truthy()}
		if s := jsGet(o, "syntax"); !s.IsUndefined() {
			rp.syntax = toStr(s)
		}
		if iv := jsGet(o, "initialValue"); !iv.IsUndefined() {
			rp.initial, rp.hasInitial = strings.TrimSpace(toStr(iv)), true
		}
		if _, ok := cssParseSyntax(rp.syntax); !ok {
			return js.Undefined, js.DOMException("SyntaxError", "Failed to execute 'registerProperty' on 'CSS': The syntax provided is not a valid custom property syntax.")
		}
		if !rp.hasInitial && strings.TrimSpace(rp.syntax) != "*" {
			return js.Undefined, js.DOMException("SyntaxError", "Failed to execute 'registerProperty' on 'CSS': An initial value must be provided if the syntax is not '*'")
		}
		if !rp.parse() {
			return js.Undefined, js.DOMException("SyntaxError", "Failed to execute 'registerProperty' on 'CSS': The initial value provided does not parse for the given syntax.")
		}
		st.registered[nm] = rp
		c.cssChanged()
		return js.Undefined, nil
	}))
	return p
}
