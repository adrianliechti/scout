package browser

import (
	"net"
	"strconv"
	"strings"
	"unsafe"
	"weak"

	"golang.org/x/net/html/atom"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// ---------------------------------------------------------------------------
// Wrapping

func (c *Context) wrap(n *html.Node) js.Value {
	if n == nil {
		return js.Null
	}
	if o := c.wrapper(n); o != nil {
		return o.Value()
	}
	if n.Type == html.DocumentNode && n != c.doc {
		if d := c.docContext(n); d != nil { // another realm's document (membrane.go)
			return c.importValue(d, d.wrap(n))
		}
	}
	if h := c.nodeHome(n); h != nil { // a node of another realm in c's tree (membrane.go)
		return c.importValue(h, h.wrap(n))
	}
	o := c.classFor(n).instance()
	c.setWrapper(n, o)
	o.SetHost(n)
	if n.Type == html.ElementNode && n.Namespace == "" && (n.Data == "form" || n.Data == "select") {
		c.formWrapped(o) // named and indexed properties (html_forms.go)
	} else if c.isDocument(n) {
		c.docWrapped(o, n) // named properties (doc_named.go)
	}
	if n.Type == html.DocumentNode {
		c.defineDocumentLocation(o)
	}
	return o.Value()
}

// defineDocumentLocation gives a document object its [LegacyUnforgeable]
// location, an own property as in Chrome: the window's Location for the
// realm's document, null for others.
func (c *Context) defineDocumentLocation(o *js.Object) {
	if c.docLocation[0].IsUndefined() {
		vm := c.realm()
		c.docLocation[0] = newFn(vm, "get location", func(call *js.Call) (js.Value, error) {
			if c.nodeArg(call.This()) == c.doc && c.location != nil {
				return c.location.Value(), nil
			}
			return js.Null, nil
		})
		c.docLocation[1] = newFn(vm, "set location", func(call *js.Call) (js.Value, error) {
			if c.nodeArg(call.This()) == c.doc && c.location != nil {
				return js.Undefined, c.location.Set("href", call.Arg(0))
			}
			return js.Undefined, nil
		})
	}
	_ = defineAccessorProp(o, "location", c.docLocation[0], c.docLocation[1], false, true)
}

// Wrap returns the JavaScript object for a node (event loop only).
func (c *Context) Wrap(n *html.Node) js.Value { return c.wrap(n) }

// NodeOf returns the node behind a JavaScript value, or nil.
func (c *Context) NodeOf(v js.Value) *html.Node { return c.nodeArg(v) }

func (c *Context) nodeArg(v js.Value) *html.Node {
	if o, ok := asObj(v); ok {
		return c.nodeOfObj(o)
	}
	return nil
}

func (c *Context) thisNode(v js.Value) *html.Node {
	n := c.nodeArg(v)
	if n == nil {
		c.throwType("Illegal invocation")
	}
	// A script traversing the document needs the complete PDF tree.
	if n == c.doc && c.readyState != "loading" {
		c.completePDF()
	}
	return n
}

func (c *Context) thisElement(v js.Value) *html.Node {
	n := c.thisNode(v)
	if n.Type != html.ElementNode {
		c.throwType("Illegal invocation")
	}
	return n
}

func (c *Context) nodeParam(call *js.Call, i int, method, iface string) *html.Node {
	n := c.nodeArg(call.Arg(i))
	if n != nil && c.fr != nil {
		if src, fn := c.foreignNode(call.Arg(i)); fn != nil { // another realm's node (membrane.go)
			c.noteForeignNode(src, fn)
		}
	}
	if n == nil {
		c.throwType("Failed to execute '%s' on '%s': parameter %d is not of type 'Node'.", method, iface, i+1)
	}
	return n
}

func (c *Context) classFor(n *html.Node) *class {
	switch n.Type {
	case html.DocumentNode:
		if c.fragments.get(n) {
			if c.shadowHosts.get(n) != nil {
				return c.classes()["ShadowRoot"]
			}
			return c.classes()["DocumentFragment"]
		}
		if c.plainDocs.get(n) {
			return c.classes()["Document"]
		}
		if c.xmlDocs.get(n) {
			return c.classes()["XMLDocument"]
		}
		if n == c.doc || !c.plainDocs.get(n) {
			return c.classes()["HTMLDocument"]
		}
		return c.classes()["Document"]
	case html.TextNode:
		if c.cdata.get(n) {
			return c.classes()["CDATASection"]
		}
		return c.classes()["Text"]
	case html.CommentNode:
		return c.classes()["Comment"]
	case html.DoctypeNode:
		return c.classes()["DocumentType"]
	case html.RawNode:
		return c.classes()["ProcessingInstruction"]
	case html.ElementNode:
		switch n.Namespace {
		case "":
			if c.ce.unknown.get(n) {
				return c.classes()["HTMLUnknownElement"]
			}
			if name, ok := htmlTagClass[n.Data]; ok {
				return c.classes()[name]
			}
			if strings.Contains(n.Data, "-") || knownHTMLElements[n.Data] {
				return c.classes()["HTMLElement"]
			}
			return c.classes()["HTMLUnknownElement"]
		case "math":
			if cl := c.classes()["MathMLElement"]; cl != nil {
				return cl
			}
		case "svg":
			local := elementLocalName(n) // XML may give SVG elements a prefix
			if local == "svg" {
				return c.classes()["SVGSVGElement"]
			}
			if cl := c.classes()[svgTagClass[local]]; cl != nil {
				return cl
			}
			return c.classes()["SVGElement"]
		}
		return c.classes()["Element"]
	}
	return c.classes()["Node"]
}

func nodeName(n *html.Node) string {
	switch n.Type {
	case html.ElementNode:
		return tagName(n)
	case html.TextNode:
		return "#text"
	case html.CommentNode:
		return "#comment"
	case html.DocumentNode:
		return "#document"
	case html.DoctypeNode:
		return n.Data
	}
	return ""
}

func (c *Context) nodeType(n *html.Node) int {
	switch n.Type {
	case html.ElementNode:
		return 1
	case html.TextNode:
		if c.cdata.get(n) {
			return 4
		}
		return 3
	case html.RawNode:
		return 7
	case html.CommentNode:
		return 8
	case html.DocumentNode:
		if c.fragments.get(n) {
			return 11
		}
		return 9
	case html.DoctypeNode:
		return 10
	}
	return 0
}

// ownerDocument returns the document node a node belongs to.
func (c *Context) ownerDocument(n *html.Node) *html.Node {
	for a := n; a != nil; a = a.Parent {
		if d := c.nodeDocs.get(a); d != nil {
			return d
		}
		if a.Parent == nil {
			if a.Type == html.DocumentNode && !c.fragments.get(a) {
				return a
			}
			if host := c.shadowHosts.get(a); host != nil {
				return c.ownerDocument(host)
			}
		}
	}
	return c.doc
}

// ---------------------------------------------------------------------------
// Collections

type listObject struct {
	c       *Context
	compute func() []*html.Node
	live    bool
	named   bool
	valid   bool
	// What a live list depends on besides its root: the children of node
	// of, or the tree's structure (tree), else attributes and form state too.
	of      *html.Node
	tree    bool
	version int
	cache   []*html.Node
}

func (l *listObject) items() []*html.Node {
	if !l.live {
		if !l.valid {
			l.cache, l.valid = l.compute(), true
		}
		return l.cache
	}
	v := l.c.mutationVersion
	if l.of != nil || l.tree {
		v = l.c.childListVersion
	}
	if l.valid && l.version != v && l.of != nil && l.c.childrenSame(l.of, l.version) {
		l.version = v
	}
	if !l.valid || l.version != v {
		l.cache, l.version, l.valid = l.compute(), v, true
	}
	return l.cache
}

// childrenChanged notes that n's list of children changed.
func (c *Context) childrenChanged(n *html.Node) {
	c.childListVersion++
	c.childLog[c.childListVersion%len(c.childLog)] = uintptr(unsafe.Pointer(n))
}

// childrenSame reports whether n's children are those it had at a version,
// as far as the log knows. (It holds addresses, which keep no node alive:
// one that n has now was not another node's while n lived.)
func (c *Context) childrenSame(n *html.Node, version int) bool {
	if c.childListVersion-version >= len(c.childLog) {
		return false
	}
	for v := version + 1; v <= c.childListVersion; v++ {
		if c.childLog[v%len(c.childLog)] == uintptr(unsafe.Pointer(n)) {
			return false
		}
	}
	return true
}

func (l *listObject) Get(key string) js.Value {
	if i, ok := domIndex(key); ok {
		items := l.items()
		if i < len(items) {
			return l.c.wrap(items[i])
		}
		return js.Undefined
	}
	if key == "length" {
		return js.Int(int64(len(l.items())))
	}
	if l.named && key != "" {
		for _, n := range l.items() {
			if n.Type == html.ElementNode && (attr(n, "id") == key || attr(n, "name") == key) {
				return l.c.wrap(n)
			}
		}
	}
	return js.Undefined
}

func (l *listObject) Set(key string, val js.Value) bool { return false }
func (l *listObject) Has(key string) bool               { return !l.Get(key).IsUndefined() }
func (l *listObject) Delete(key string) bool            { return false }
func (l *listObject) Keys() []string {
	n := len(l.items())
	keys := make([]string, n)
	for i := range keys {
		keys[i] = strconv.Itoa(i)
	}
	return keys
}

func (c *Context) newList(class string, live, named bool, compute func() []*html.Node) js.Value {
	return c.listOf(class, &listObject{c: c, compute: compute, live: live, named: named})
}

func (c *Context) listOf(class string, l *listObject) js.Value {
	return c.dynamicList(class, dynKindList, l)
}

// allCollection is document.all. Pages test for it to find the Internet
// Explorer of long ago, so to them it is undefined (dynHTMLDDA).
type allCollection struct {
	listObject
	document js.Value
	// Names, unlike the list of elements, also change with attributes.
	namesVersion int
	names        map[string][]*html.Node
	keys         []string
}

// indexNames collects ids and, for the elements HTML lists, names. The
// order is tree order and a node with the same id and name counts once.
func (l *allCollection) indexNames() {
	if l.names != nil && l.namesVersion == l.c.mutationVersion {
		return
	}
	l.namesVersion = l.c.mutationVersion
	l.names = make(map[string][]*html.Node)
	l.keys = nil
	add := func(key string, n *html.Node) {
		if l.names[key] == nil {
			l.keys = append(l.keys, key)
		}
		l.names[key] = append(l.names[key], n)
	}
	for _, n := range l.items() {
		id := attr(n, "id")
		if id != "" {
			add(id, n)
		}
		if name := attr(n, "name"); name != "" && name != id && isTag(n, "a", "button", "embed", "form", "frame", "frameset",
			"iframe", "img", "input", "map", "meta", "object", "select", "textarea") {
			add(name, n)
		}
	}
}

func (l *allCollection) Keys() []string {
	l.indexNames()
	return l.keys
}

func (l *allCollection) Get(key string) js.Value {
	if _, ok := domIndex(key); ok {
		return l.listObject.Get(key)
	}
	return l.namedItem(key)
}

func (l *allCollection) namedItem(key string) js.Value {
	l.indexNames()
	switch nodes := l.names[key]; len(nodes) {
	case 0:
		return js.Undefined
	case 1:
		return l.c.wrap(nodes[0])
	}
	return l.c.keptCollection(l.document, "all", key, func() js.Value {
		return l.c.liveCollection(func() []*html.Node {
			l.indexNames()
			return l.names[key]
		})
	})
}

func (l *allCollection) Has(key string) bool { return !l.Get(key).IsUndefined() }

// Only namedItem treats an index as a name and requires an argument.
func (l *allCollection) item(call *js.Call, named bool) js.Value {
	var v js.Value
	if named {
		v = l.namedItem(call.String(0))
	} else {
		v = l.Get(call.OptString(0, ""))
	}
	if v.IsUndefined() {
		return js.Null
	}
	return v
}

// listItemer is the host data of a list of nodes.
type listItemer interface{ items() []*html.Node }

func (c *Context) staticNodeList(nodes []*html.Node) js.Value {
	if nodes == nil {
		nodes = []*html.Node{}
	}
	return c.newList("NodeList", false, false, func() []*html.Node { return nodes })
}

func (c *Context) liveCollection(compute func() []*html.Node) js.Value {
	return c.newList("HTMLCollection", true, true, compute)
}

// treeCollection is a live collection that depends on the structure of the
// tree only: an attribute that changes leaves it as it is.
func (c *Context) treeCollection(compute func() []*html.Node) js.Value {
	return c.listOf("HTMLCollection", &listObject{c: c, compute: compute, live: true, named: true, tree: true})
}

// keptCollection returns the live collection a node's method gave before for
// the same argument, while a script holds it, as Chrome does.
func (c *Context) keptCollection(this js.Value, kind, arg string, create func() js.Value) js.Value {
	o := this.Object()
	if o == nil || len(arg) > 256 {
		return create()
	}
	kept := c.keptLists.Get(o)
	key := kind + "\x00" + arg
	if l := kept[key].Value(); l != nil {
		return l.Value()
	}
	v := create()
	if kept == nil {
		kept = map[string]weak.Pointer[js.Object]{}
		c.keptLists.Set(o, kept)
	} else if len(kept) >= 32 {
		for k, p := range kept {
			if p.Value() == nil {
				delete(kept, k)
			}
		}
	}
	kept[key] = weak.Make(v.Object())
	return v
}

// listItems returns the nodes of a list object.
func (c *Context) listItems(v js.Value) []*html.Node {
	if o, ok := asObj(v); ok {
		if l, ok := o.Host().(listItemer); ok {
			return l.items()
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Selectors

// selectorFor compiles a selector list (selector.go), throwing a
// SyntaxError for an invalid one.
func (c *Context) selectorFor(sel, method string) *selectorList {
	l, err := compileSelector(sel)
	if err != nil {
		c.throwDOM("SyntaxError", "Failed to execute '"+method+"': '"+sel+"' is not a valid selector.")
	}
	return l
}

// querySelectorAll returns root's descendants matching sel (root is the
// scoping root for :scope).
func (c *Context) querySelectorAll(root *html.Node, sel string, first bool) []*html.Node {
	method := "querySelectorAll"
	if first {
		method = "querySelector"
	}
	l := c.selectorFor(sel, method)
	m, within, inside := c.newSelMatcher(root, root), root, true
	if !m.quirks {
		if within, inside = c.queryWithin(l, root); within == nil {
			return nil
		}
	}
	if !inside { // the element an id names, itself
		if m.matchList(l, within) {
			return []*html.Node{within}
		}
		return nil
	}
	return m.queryAll(l, within, first)
}

// queryWithin narrows a query below root whose selector has an #id to the
// element with that id: it returns the node whose descendants to try, or
// the node itself if inside is false, or nil if nothing can match.
func (c *Context) queryWithin(l *selectorList, root *html.Node) (within *html.Node, inside bool) {
	if len(l.sels) != 1 || l.sels[0].rel != 0 {
		return root, true
	}
	cs := l.sels[0]
	parent := false // a sibling combinator follows: it may be any child of the parent
	for i := len(cs.comps) - 1; i >= 0; i-- {
		if i < len(cs.combs) && (cs.combs[i] == '+' || cs.combs[i] == '~') {
			parent = true
		}
		for _, s := range cs.comps[i].simples {
			if s.kind != skID {
				continue
			}
			n, only := c.idElement(root, s.name)
			switch {
			case !only:
				return root, true
			case n == nil:
				return nil, true
			case i == len(cs.comps)-1:
				if n == root || !containsNode(root, n) {
					return nil, true
				}
				return n, false
			}
			if parent {
				if n = n.Parent; n == nil {
					return root, true
				}
			}
			switch {
			case containsNode(n, root):
				return root, true
			case containsNode(root, n):
				return n, true
			}
			return nil, true
		}
	}
	return root, true
}

// matches implements Element.matches (n is the scoping root).
func (c *Context) matches(n *html.Node, sel string) bool {
	l := c.selectorFor(sel, "matches")
	return c.newSelMatcher(n, n).matchList(l, n)
}

// QuerySelector is the Go-side equivalent of root.querySelector(sel).
func (c *Context) QuerySelector(root *html.Node, sel string) (n *html.Node, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = toError(r)
		}
	}()
	if root == nil {
		root = c.Document()
	}
	res := c.querySelectorAll(root, sel, true)
	if len(res) == 0 {
		return nil, nil
	}
	return res[0], nil
}

// QuerySelectorAll is the Go-side equivalent of root.querySelectorAll(sel).
func (c *Context) QuerySelectorAll(root *html.Node, sel string) (nodes []*html.Node, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = toError(r)
		}
	}()
	if root == nil {
		root = c.Document()
	}
	return c.querySelectorAll(root, sel, false), nil
}

func getElementsByTagName(root *html.Node, name string) func() []*html.Node {
	lname := strings.ToLower(name)
	return func() []*html.Node {
		return findAll(root, func(n *html.Node) bool {
			if name == "*" {
				return true
			}
			if n.Namespace == "" {
				return n.Data == lname
			}
			return n.Data == name
		})
	}
}

func getElementsByClassName(root *html.Node, names string) func() []*html.Node {
	want := strings.Fields(names)
	return func() []*html.Node {
		if len(want) == 0 {
			return nil
		}
		return findAll(root, func(n *html.Node) bool {
			for _, w := range want {
				if !hasClass(n, w) {
					return false
				}
			}
			return true
		})
	}
}

// ---------------------------------------------------------------------------
// Node arguments for append/prepend/before/after...

func (c *Context) nodesFromArgs(args []js.Value) *html.Node {
	if len(args) == 1 {
		if n := c.nodeArg(args[0]); n != nil {
			return n
		}
	}
	frag := c.newFragment()
	for _, a := range args {
		n := c.nodeArg(a)
		if n == nil {
			n = newText(toStr(a))
		}
		if c.isFragment(n) {
			for _, ch := range childNodes(n) {
				c.rangesOnRemove(ch) // live ranges (range.go)
				n.RemoveChild(ch)
				frag.AppendChild(ch)
			}
			c.childrenChanged(n)
			continue
		}
		c.validateInsert(frag, n, nil) // e.g. a doctype can't go in a fragment
		if n.Parent != nil {
			c.removeNode(n)
			c.recheckInsertion(frag, n, nil)
		}
		frag.AppendChild(n)
	}
	return frag
}

// validateAttrName checks a "valid attribute local name".
func (c *Context) validateAttrName(name string) {
	if name == "" || strings.ContainsAny(name, "\t\n\f\r /=>\x00") {
		c.throwDOM("InvalidCharacterError", "The string contains invalid characters.")
	}
}

// validateElementName checks a "valid element local name".
func (c *Context) validateElementName(name string) {
	ok := name != ""
	if ok {
		r0 := []rune(name)[0]
		if r0 < 0x80 && (r0|0x20 >= 'a' && r0|0x20 <= 'z') {
			ok = !strings.ContainsAny(name, "\t\n\f\r />\x00")
		} else if r0 == ':' || r0 == '_' || r0 >= 0x80 {
			for _, r := range name {
				if !(r >= 0x80 || r == '-' || r == '.' || r == ':' || r == '_' || r >= '0' && r <= '9' || r|0x20 >= 'a' && r|0x20 <= 'z') {
					ok = false
					break
				}
			}
		} else {
			ok = false
		}
	}
	if !ok {
		c.throwDOM("InvalidCharacterError", "The string contains invalid characters.")
	}
}

// validateAndExtract is DOM "validate and extract" for createElementNS,
// setAttributeNS and the like: the prefix (before the first colon) must
// be a valid namespace prefix and the rest a valid element (or attribute)
// local name, else InvalidCharacterError; a prefix needs a namespace, and
// xml and xmlns their own, else NamespaceError. ns is the namespace URI
// ("" for null).
func (c *Context) validateAndExtract(ns, qname string, element bool) (prefix, local string) {
	local = qname
	i := strings.IndexByte(qname, ':')
	if i >= 0 {
		prefix, local = qname[:i], qname[i+1:]
		if prefix == "" || strings.ContainsAny(prefix, "\t\n\f\r />\x00") {
			c.throwDOM("InvalidCharacterError", "The string contains invalid characters.")
		}
	}
	if element {
		c.validateElementName(local)
	} else {
		c.validateAttrName(local)
	}
	const xmlNS, xmlnsNS = "http://www.w3.org/XML/1998/namespace", "http://www.w3.org/2000/xmlns/"
	switch {
	case i >= 0 && ns == "":
		c.throwDOM("NamespaceError", "The namespace URI provided ('') is not valid for the qualified name provided ('"+qname+"').")
	case prefix == "xml" && ns != xmlNS,
		(qname == "xmlns" || prefix == "xmlns") != (ns == xmlnsNS):
		c.throwDOM("NamespaceError", "The namespace URI provided ('"+ns+"') is not valid for the qualified name provided ('"+qname+"').")
	}
	return prefix, local
}

// ---------------------------------------------------------------------------
// Installation

func (c *Context) installDOMClasses() {
	et := c.classes()["EventTarget"]

	// Collections
	nl := c.defineClass("NodeList", nil, nil)
	listItem := func(call *js.Call) (js.Value, error) {
		items := c.listItems(call.This())
		i := int(toInt(call.Arg(0)))
		if i < 0 || i >= len(items) {
			return js.Null, nil
		}
		return c.wrap(items[i]), nil
	}
	nl.method("item", listItem)
	hc := c.defineClass("HTMLCollection", nil, nil)
	hc.method("item", listItem)
	hc.method("namedItem", func(call *js.Call) (js.Value, error) {
		name := call.String(0)
		for _, n := range c.listItems(call.This()) {
			if attr(n, "id") == name || attr(n, "name") == name {
				return c.wrap(n), nil
			}
		}
		return js.Null, nil
	})
	all := c.defineClass("HTMLAllCollection", nil, nil)
	allItem := func(named bool) js.Func {
		return func(call *js.Call) (js.Value, error) {
			if o := call.This().Object(); o != nil {
				if a, ok := dynOf(o).(*allCollection); ok {
					return a.item(call, named), nil
				}
			}
			return js.Undefined, js.TypeError("Illegal invocation")
		}
	}
	all.methodN("item", 0, allItem(false))
	all.method("namedItem", allItem(true))
	c.defineClass("HTMLFormControlsCollection", hc, nil)
	opts := c.defineClass("HTMLOptionsCollection", hc, nil)
	_ = opts
	c.defineClass("RadioNodeList", nl, nil)

	// Node
	node := c.defineClass("Node", et, nil)
	for i, name := range []string{"ELEMENT_NODE", "ATTRIBUTE_NODE", "TEXT_NODE", "CDATA_SECTION_NODE", "ENTITY_REFERENCE_NODE",
		"ENTITY_NODE", "PROCESSING_INSTRUCTION_NODE", "COMMENT_NODE", "DOCUMENT_NODE", "DOCUMENT_TYPE_NODE",
		"DOCUMENT_FRAGMENT_NODE", "NOTATION_NODE"} {
		node.constant(name, i+1)
	}
	for i, name := range []string{"DOCUMENT_POSITION_DISCONNECTED", "DOCUMENT_POSITION_PRECEDING", "DOCUMENT_POSITION_FOLLOWING",
		"DOCUMENT_POSITION_CONTAINS", "DOCUMENT_POSITION_CONTAINED_BY", "DOCUMENT_POSITION_IMPLEMENTATION_SPECIFIC"} {
		node.constant(name, 1<<i)
	}
	node.getter("nodeType", func(this js.Value) (js.Value, error) { return js.Int(int64(c.nodeType(c.thisNode(this)))), nil })
	node.getter("nodeName", func(this js.Value) (js.Value, error) {
		n := c.thisNode(this)
		switch c.nodeType(n) {
		case 11:
			return js.Str("#document-fragment"), nil
		case 4:
			return js.Str("#cdata-section"), nil
		case 7:
			return js.Str(c.piTarget.get(n)), nil
		}
		if n.Type == html.ElementNode && n.Namespace == "" && !c.isHTMLDoc(n) {
			return js.Str(n.Data), nil // HTML elements in XML documents keep their case
		}
		return js.Str(nodeName(n)), nil
	})
	node.accessor("nodeValue", func(this js.Value) (js.Value, error) {
		n := c.thisNode(this)
		if n.Type == html.TextNode || n.Type == html.CommentNode || n.Type == html.RawNode {
			return js.Str(n.Data), nil
		}
		return js.Null, nil
	}, func(this js.Value, v js.Value) error {
		n := c.thisNode(this)
		if n.Type == html.TextNode || n.Type == html.CommentNode || n.Type == html.RawNode {
			s := ""
			if !v.IsNull() {
				s = toStr(v)
			}
			c.setData(n, s)
		}
		return nil
	})
	node.accessor("textContent", func(this js.Value) (js.Value, error) {
		n := c.thisNode(this)
		if c.isDocument(n) || n.Type == html.DoctypeNode {
			return js.Null, nil
		}
		if n.Type == html.TextNode || n.Type == html.CommentNode || n.Type == html.RawNode {
			return js.Str(n.Data), nil
		}
		return js.Str(textContent(n)), nil
	}, func(this js.Value, v js.Value) error {
		n := c.thisNode(this)
		s := ""
		if !isNullish(v) {
			s = toStr(v)
		}
		c.setTextContent(n, s)
		return nil
	})
	node.getter("parentNode", func(this js.Value) (js.Value, error) { return c.wrap(c.thisNode(this).Parent), nil })
	node.getter("parentElement", func(this js.Value) (js.Value, error) {
		p := c.thisNode(this).Parent
		if p != nil && p.Type == html.ElementNode {
			return c.wrap(p), nil
		}
		return js.Null, nil
	})
	node.getter("childNodes", func(this js.Value) (js.Value, error) {
		n := c.thisNode(this)
		o := this.Object()
		if v := c.childLists.Get(o); !v.IsUndefined() {
			return v, nil
		}
		v := c.listOf("NodeList", &listObject{c: c, compute: func() []*html.Node { return childNodes(n) }, live: true, of: n})
		c.childLists.Set(o, v)
		return v, nil
	})
	node.getter("firstChild", func(this js.Value) (js.Value, error) { return c.wrap(c.thisNode(this).FirstChild), nil })
	node.getter("lastChild", func(this js.Value) (js.Value, error) { return c.wrap(c.thisNode(this).LastChild), nil })
	node.getter("previousSibling", func(this js.Value) (js.Value, error) { return c.wrap(c.thisNode(this).PrevSibling), nil })
	node.getter("nextSibling", func(this js.Value) (js.Value, error) { return c.wrap(c.thisNode(this).NextSibling), nil })
	node.getter("ownerDocument", func(this js.Value) (js.Value, error) {
		n := c.thisNode(this)
		if c.isDocument(n) {
			return js.Null, nil
		}
		return c.wrap(c.ownerDocument(n)), nil
	})
	node.getter("baseURI", func(this js.Value) (js.Value, error) { return js.Str(c.baseURLText()), nil })
	node.method("hasChildNodes", func(call *js.Call) (js.Value, error) {
		return js.Bool(c.thisNode(call.This()).FirstChild != nil), nil
	})
	node.method("getRootNode", func(call *js.Call) (js.Value, error) {
		n := rootOf(c.thisNode(call.This()))
		if o, ok := asObj(call.Arg(0)); ok {
			if v := jsGet(o, "composed"); !v.IsUndefined() && v.Truthy() {
				for c.shadowHosts.get(n) != nil {
					n = rootOf(c.shadowHosts.get(n))
				}
			}
		}
		return c.wrap(n), nil
	})
	node.method("appendChild", func(call *js.Call) (js.Value, error) {
		parent := c.thisNode(call.This())
		child := c.nodeParam(call, 0, "appendChild", "Node")
		c.insertBefore(parent, child, nil)
		return call.Arg(0), nil
	})
	node.method("insertBefore", func(call *js.Call) (js.Value, error) {
		parent := c.thisNode(call.This())
		child := c.nodeParam(call, 0, "insertBefore", "Node")
		ref := c.nodeArg(call.Arg(1))
		if ref == nil && !isNullish(call.Arg(1)) {
			return js.Undefined, js.TypeError("Failed to execute 'insertBefore' on 'Node': parameter 2 is not of type 'Node'.")
		}
		c.insertBefore(parent, child, ref)
		return call.Arg(0), nil
	})
	node.method("removeChild", func(call *js.Call) (js.Value, error) {
		parent := c.thisNode(call.This())
		child := c.nodeParam(call, 0, "removeChild", "Node")
		if child.Parent != parent {
			return js.Undefined, js.DOMException("NotFoundError", "Failed to execute 'removeChild' on 'Node': The node to be removed is not a child of this node.")
		}
		if !c.removeNode(child) {
			return js.Undefined, js.DOMException("NotFoundError", "Failed to execute 'removeChild' on 'Node': "+movedByBlur)
		}
		return call.Arg(0), nil
	})
	node.method("replaceChild", func(call *js.Call) (js.Value, error) {
		parent := c.thisNode(call.This())
		newChild := c.nodeParam(call, 0, "replaceChild", "Node")
		old := c.nodeParam(call, 1, "replaceChild", "Node")
		if old.Parent != parent {
			return js.Undefined, js.DOMException("NotFoundError", "Failed to execute 'replaceChild' on 'Node': The node to be replaced is not a child of this node.")
		}
		c.validateReplace(parent, newChild, old)
		if newChild == old {
			return call.Arg(1), nil
		}
		c.replaceChild(parent, newChild, old)
		return call.Arg(1), nil
	})
	node.method("cloneNode", func(call *js.Call) (js.Value, error) {
		n := c.thisNode(call.This())
		return c.wrap(c.clone(n, call.Bool(0))), nil
	})
	node.method("compareDocumentPosition", func(call *js.Call) (js.Value, error) {
		a := c.thisNode(call.This())
		b := c.nodeParam(call, 0, "compareDocumentPosition", "Node")
		switch documentPosition(a, b) {
		case 0:
			return js.Int(0), nil
		case 2:
			// Disconnected: order the two trees by their roots' addresses
			// (Go's heap does not move), so that the answer is consistent
			// and a.compare(b) and b.compare(a) disagree.
			if uintptr(unsafe.Pointer(rootOf(a))) < uintptr(unsafe.Pointer(rootOf(b))) {
				return js.Int(1 | 32 | 4), nil
			}
			return js.Int(1 | 32 | 2), nil
		case -1: // a precedes b
			if containsNode(a, b) {
				return js.Int(16 | 4), nil
			}
			return js.Int(4), nil
		default:
			if containsNode(b, a) {
				return js.Int(8 | 2), nil
			}
			return js.Int(2), nil
		}
	})
	node.method("normalize", func(call *js.Call) (js.Value, error) {
		c.normalize(c.thisNode(call.This()))
		return js.Undefined, nil
	})
	c.installNodeExtras(node)

	// Shared mixins
	parentNode := []*class{}
	childNode := []*class{}

	elem := c.defineClass("Element", node, nil)
	cdata := c.defineClass("CharacterData", node, nil)
	text := c.defineClass("Text", cdata, func(call *js.Call, this *js.Object) (*js.Object, error) {
		s := ""
		if call.Len() > 0 && !call.Args()[0].IsUndefined() {
			s = toStr(call.Args()[0])
		}
		n := newText(s)
		c.setWrapper(n, this)
		this.SetHost(n)
		return nil, nil
	})
	c.defineClass("CDATASection", text, nil)
	comment := c.defineClass("Comment", cdata, func(call *js.Call, this *js.Object) (*js.Object, error) {
		s := ""
		if call.Len() > 0 && !call.Args()[0].IsUndefined() {
			s = toStr(call.Args()[0])
		}
		n := &html.Node{Type: html.CommentNode, Data: s}
		c.setWrapper(n, this)
		this.SetHost(n)
		return nil, nil
	})
	_ = comment
	pi := c.defineClass("ProcessingInstruction", cdata, nil)
	pi.getter("target", func(this js.Value) (js.Value, error) { return js.Str(c.piTarget.get(c.thisNode(this))), nil })
	c.installPIAttributes(pi)
	doctype := c.defineClass("DocumentType", node, nil)
	document := c.defineClass("Document", node, func(call *js.Call, this *js.Object) (*js.Object, error) {
		d := &html.Node{Type: html.DocumentNode}
		c.plainDocs.set(d, true)
		c.xmlDocs.set(d, true) // an XML document, but not an XMLDocument
		c.setWrapper(d, this)
		this.SetHost(d)
		c.defineDocumentLocation(this)
		return nil, nil
	})
	htmlDocument := c.defineClass("HTMLDocument", document, nil)
	_ = htmlDocument
	c.defineClass("XMLDocument", document, nil)
	frag := c.defineClass("DocumentFragment", node, func(call *js.Call, this *js.Object) (*js.Object, error) {
		f := c.newFragment()
		c.setWrapper(f, this)
		this.SetHost(f)
		return nil, nil
	})
	shadow := c.defineClass("ShadowRoot", frag, nil)
	parentNode = append(parentNode, elem, document, frag)
	childNode = append(childNode, elem, cdata, doctype)

	// DocumentType
	doctype.getter("name", func(this js.Value) (js.Value, error) { return js.Str(c.thisNode(this).Data), nil })
	doctype.getter("publicId", func(this js.Value) (js.Value, error) {
		for _, a := range c.thisNode(this).Attr {
			if a.Key == "public" {
				return js.Str(a.Val), nil
			}
		}
		return js.Str(""), nil
	})
	doctype.getter("systemId", func(this js.Value) (js.Value, error) {
		for _, a := range c.thisNode(this).Attr {
			if a.Key == "system" {
				return js.Str(a.Val), nil
			}
		}
		return js.Str(""), nil
	})

	// CharacterData
	cdata.accessor("data", func(this js.Value) (js.Value, error) { return js.Str(c.thisNode(this).Data), nil },
		func(this js.Value, v js.Value) error {
			s := ""
			if !v.IsNull() {
				s = toStr(v)
			}
			c.setData(c.thisNode(this), s)
			return nil
		})
	cdata.getter("length", func(this js.Value) (js.Value, error) { return js.Int(int64(utf16Len(c.thisNode(this).Data))), nil })
	cdata.method("appendData", func(call *js.Call) (js.Value, error) {
		n := c.thisNode(call.This())
		c.replaceData(n, utf16Len(n.Data), 0, call.String(0)) // range.go
		return js.Undefined, nil
	})
	cdata.method("substringData", func(call *js.Call) (js.Value, error) {
		n := c.thisNode(call.This())
		u := toUTF16(n.Data)
		off, cnt := int(toInt(call.Arg(0))), int(toInt(call.Arg(1)))
		if off < 0 || off > len(u) {
			return js.Undefined, js.DOMException("IndexSizeError", "The offset is greater than the node's length.")
		}
		end := off + cnt
		if end > len(u) || cnt < 0 {
			end = len(u)
		}
		return js.Str(fromUTF16(u[off:end])), nil
	})
	editData := func(n *html.Node, off, cnt int, repl string) {
		u := toUTF16(n.Data)
		if off < 0 || off > len(u) {
			c.throwDOM("IndexSizeError", "The offset is greater than the node's length.")
		}
		end := off + cnt
		if end > len(u) || cnt < 0 {
			end = len(u)
		}
		c.replaceData(n, off, end-off, repl) // range.go
	}
	cdata.method("insertData", func(call *js.Call) (js.Value, error) {
		editData(c.thisNode(call.This()), int(toInt(call.Arg(0))), 0, call.String(1))
		return js.Undefined, nil
	})
	cdata.method("deleteData", func(call *js.Call) (js.Value, error) {
		editData(c.thisNode(call.This()), int(toInt(call.Arg(0))), int(toInt(call.Arg(1))), "")
		return js.Undefined, nil
	})
	cdata.method("replaceData", func(call *js.Call) (js.Value, error) {
		editData(c.thisNode(call.This()), int(toInt(call.Arg(0))), int(toInt(call.Arg(1))), call.String(2))
		return js.Undefined, nil
	})
	text.method("splitText", func(call *js.Call) (js.Value, error) {
		return c.wrap(c.splitText(c.thisNode(call.This()), int(toUint32(call.Arg(0))))), nil // range.go
	})
	text.getter("wholeText", func(this js.Value) (js.Value, error) {
		n := c.thisNode(this)
		start := n
		for start.PrevSibling != nil && start.PrevSibling.Type == html.TextNode {
			start = start.PrevSibling
		}
		var sb strings.Builder
		for t := start; t != nil && t.Type == html.TextNode; t = t.NextSibling {
			sb.WriteString(t.Data)
		}
		return js.Str(sb.String()), nil
	})

	// NonDocumentTypeChildNode
	for _, cl := range []*class{elem, cdata} {
		cl.getter("previousElementSibling", func(this js.Value) (js.Value, error) {
			for s := c.thisNode(this).PrevSibling; s != nil; s = s.PrevSibling {
				if s.Type == html.ElementNode {
					return c.wrap(s), nil
				}
			}
			return js.Null, nil
		})
		cl.getter("nextElementSibling", func(this js.Value) (js.Value, error) {
			for s := c.thisNode(this).NextSibling; s != nil; s = s.NextSibling {
				if s.Type == html.ElementNode {
					return c.wrap(s), nil
				}
			}
			return js.Null, nil
		})
	}

	// ChildNode
	for _, cl := range childNode {
		cl.method("remove", func(call *js.Call) (js.Value, error) {
			if !c.removeNode(c.thisNode(call.This())) {
				return js.Undefined, js.DOMException("NotFoundError", "Failed to execute 'remove' on 'Element': "+movedByBlur)
			}
			return js.Undefined, nil
		})
		cl.method("before", func(call *js.Call) (js.Value, error) {
			n := c.thisNode(call.This())
			parent := n.Parent
			if parent == nil {
				return js.Undefined, nil
			}
			// viable previous sibling not in args
			argSet := c.argNodeSet(call.Args())
			prev := n.PrevSibling
			for prev != nil && argSet[prev] {
				prev = prev.PrevSibling
			}
			ins := c.nodesFromArgs(call.Args())
			var ref *html.Node
			if prev == nil {
				ref = parent.FirstChild
			} else {
				ref = prev.NextSibling
			}
			c.insertBefore(parent, ins, ref)
			return js.Undefined, nil
		})
		cl.method("after", func(call *js.Call) (js.Value, error) {
			n := c.thisNode(call.This())
			parent := n.Parent
			if parent == nil {
				return js.Undefined, nil
			}
			argSet := c.argNodeSet(call.Args())
			next := n.NextSibling
			for next != nil && argSet[next] {
				next = next.NextSibling
			}
			c.insertBefore(parent, c.nodesFromArgs(call.Args()), next)
			return js.Undefined, nil
		})
		cl.method("replaceWith", func(call *js.Call) (js.Value, error) {
			n := c.thisNode(call.This())
			parent := n.Parent
			if parent == nil {
				return js.Undefined, nil
			}
			argSet := c.argNodeSet(call.Args())
			next := n.NextSibling
			for next != nil && argSet[next] {
				next = next.NextSibling
			}
			ins := c.nodesFromArgs(call.Args())
			if n.Parent == parent {
				c.validateReplace(parent, ins, n)
				c.replaceChild(parent, ins, n) // one combined record
			} else {
				c.validateInsert(parent, ins, next)
				c.insertBefore(parent, ins, next)
			}
			return js.Undefined, nil
		})
	}

	// ParentNode
	for _, cl := range parentNode {
		cl.getter("children", func(this js.Value) (js.Value, error) {
			n := c.thisNode(this)
			o := this.Object()
			if v := c.childrenLists.Get(o); !v.IsUndefined() {
				return v, nil
			}
			v := c.listOf("HTMLCollection", &listObject{c: c, compute: func() []*html.Node { return elementChildren(n) }, live: true, named: true, of: n})
			c.childrenLists.Set(o, v)
			return v, nil
		})
		cl.getter("childElementCount", func(this js.Value) (js.Value, error) {
			return js.Int(int64(elementCount(c.thisNode(this)))), nil
		})
		cl.getter("firstElementChild", func(this js.Value) (js.Value, error) {
			for ch := c.thisNode(this).FirstChild; ch != nil; ch = ch.NextSibling {
				if ch.Type == html.ElementNode {
					return c.wrap(ch), nil
				}
			}
			return js.Null, nil
		})
		cl.getter("lastElementChild", func(this js.Value) (js.Value, error) {
			for ch := c.thisNode(this).LastChild; ch != nil; ch = ch.PrevSibling {
				if ch.Type == html.ElementNode {
					return c.wrap(ch), nil
				}
			}
			return js.Null, nil
		})
		cl.method("append", func(call *js.Call) (js.Value, error) {
			n := c.thisNode(call.This())
			c.insertBefore(n, c.nodesFromArgs(call.Args()), nil)
			return js.Undefined, nil
		})
		cl.method("prepend", func(call *js.Call) (js.Value, error) {
			n := c.thisNode(call.This())
			c.insertBefore(n, c.nodesFromArgs(call.Args()), n.FirstChild)
			return js.Undefined, nil
		})
		cl.method("moveBefore", func(call *js.Call) (js.Value, error) {
			n := c.thisNode(call.This())
			if call.Len() < 2 {
				return js.Undefined, js.TypeError("Failed to execute 'moveBefore' on 'Node': 2 arguments required, but only %d present.", call.Len())
			}
			node := c.nodeArg(call.Arg(0))
			if node == nil {
				return js.Undefined, js.TypeError("Failed to execute 'moveBefore' on 'Node': parameter 1 is not of type 'Node'.")
			}
			child := c.optNodeParam(call, 1, "moveBefore", "Node")
			c.moveBefore(n, node, child)
			return js.Undefined, nil
		})
		cl.method("replaceChildren", func(call *js.Call) (js.Value, error) {
			n := c.thisNode(call.This())
			ins := c.nodesFromArgs(call.Args())
			c.validateReplaceAll(n, ins)
			c.replaceAll(n, nil, ins)
			return js.Undefined, nil
		})
		cl.method("querySelector", func(call *js.Call) (js.Value, error) {
			res := c.querySelectorAll(c.thisNode(call.This()), call.String(0), true)
			if len(res) == 0 {
				return js.Null, nil
			}
			return c.wrap(res[0]), nil
		})
		cl.method("querySelectorAll", func(call *js.Call) (js.Value, error) {
			return c.staticNodeList(c.querySelectorAll(c.thisNode(call.This()), call.String(0), false)), nil
		})
		c.selSetLength(cl.proto, "querySelector", 1)
		c.selSetLength(cl.proto, "querySelectorAll", 1)
		if cl == frag {
			continue // Chrome's DocumentFragment has no getElementsBy*
		}
		cl.method("getElementsByTagName", func(call *js.Call) (js.Value, error) {
			name := call.String(0)
			return c.keptCollection(call.This(), "tag", name, func() js.Value {
				return c.treeCollection(getElementsByTagName(c.thisNode(call.This()), name))
			}), nil
		})
		cl.method("getElementsByTagNameNS", func(call *js.Call) (js.Value, error) {
			nsArg0 := call.Arg(0)
			anyNS := !isNullish(nsArg0) && toStr(nsArg0) == "*"
			ns := "\x00none" // null or "" is the null namespace
			if !isNullish(nsArg0) && toStr(nsArg0) != "" {
				ns = nsFromURI(toStr(nsArg0))
			}
			local := call.String(1)
			root := c.thisNode(call.This())
			key := ns + " " + local
			if anyNS {
				key = "* " + local
			}
			return c.keptCollection(call.This(), "ns", key, func() js.Value {
				return c.treeCollection(func() []*html.Node {
					return findAll(root, func(n *html.Node) bool {
						return (anyNS || n.Namespace == ns) && (local == "*" || elementLocalName(n) == local)
					})
				})
			}), nil
		})
		cl.method("getElementsByClassName", func(call *js.Call) (js.Value, error) {
			names := call.String(0)
			return c.keptCollection(call.This(), "class", names, func() js.Value {
				return c.liveCollection(getElementsByClassName(c.thisNode(call.This()), names))
			}), nil
		})
	}
	for _, cl := range []*class{document, frag} {
		cl.method("getElementById", func(call *js.Call) (js.Value, error) {
			id := call.String(0)
			if id == "" {
				return js.Null, nil
			}
			return c.wrap(c.elementByID(c.thisNode(call.This()), id)), nil
		})
	}

	// (what scripts with these names in scope would miss: in with
	// statements and event handler attributes)
	for cl, names := range map[*class]string{
		elem:     "after append before prepend remove replaceChildren replaceWith slot",
		document: "append fullscreen prepend replaceChildren",
		frag:     "append prepend replaceChildren",
		cdata:    "after before remove replaceWith",
		doctype:  "after before remove replaceWith",
	} {
		o := c.realm().NewObject()
		_ = o.SetPrototype(nil)
		for _, k := range strings.Fields(names) {
			_ = o.Set(k, js.Bool(true))
		}
		_ = defineDataAtom(cl.proto, js.SymbolUnscopables, o.Value(), false, true, false)
	}

	c.installElement(elem)
	c.installDocument(document)
	c.installShadowRoot(shadow)
	c.installShadowDOM(elem, shadow)
	c.installARIA(elem)
	c.installAttr(node)
	c.installXPath()  // js_xpath.go
	c.installRanges() // range.go, selection.go
}

func (c *Context) argNodeSet(args []js.Value) map[*html.Node]bool {
	m := map[*html.Node]bool{}
	for _, a := range args {
		if n := c.nodeArg(a); n != nil {
			m[n] = true
		}
	}
	return m
}

func (c *Context) clone(n *html.Node, deep bool) *html.Node {
	return c.cloneInto(n, deep, nil)
}

// cloneInto clones n into document doc (nil: n's node document). Custom
// element upgrades are reactions: they run once the whole clone is built.
func (c *Context) cloneInto(n *html.Node, deep bool, doc *html.Node) *html.Node {
	if c.shadowHosts.get(n) != nil {
		c.throwDOM("NotSupportedError", "ShadowRoot nodes are not clonable.")
	}
	cl := c.cloneNodeTree(n, deep)
	if doc == nil {
		doc = c.ownerDocument(n)
	}
	if doc != c.doc && !c.isDocument(n) {
		c.nodeDocs.set(cl, doc)
	}
	var created []*html.Node
	if cl.Type == html.ElementNode {
		created = append(created, cl)
	}
	walkDescendants(cl, func(d *html.Node) bool {
		if d.Type == html.ElementNode {
			created = append(created, d)
		}
		return true
	})
	c.elementsCreatedAsync(created)
	return cl
}

func (c *Context) cloneNodeTree(n *html.Node, deep bool) *html.Node {
	cl := &html.Node{Type: n.Type, DataAtom: n.DataAtom, Data: n.Data, Namespace: n.Namespace}
	if len(n.Attr) > 0 {
		cl.Attr = append([]html.Attribute(nil), n.Attr...)
	}
	if c.fragments.get(n) {
		c.fragments.set(cl, true)
	}
	if c.cdata.get(n) {
		c.cdata.set(cl, true)
	}
	if n.Type == html.ElementNode && c.shadowRoots.get(n) != nil {
		c.cloneShadow(n, cl)
	}
	if t, ok := c.piTarget.lookup(n); ok {
		c.piTarget.set(cl, t)
	}
	if v, ok := c.values.lookup(n); ok && isTag(n, "input", "textarea") {
		c.values.set(cl, v)
	}
	if c.indeterminate.get(n) && isTag(n, "input") {
		c.indeterminate.set(cl, true) // (HTML's input cloning steps)
	}
	if v, ok := c.checkedState.lookup(n); ok {
		c.checkedState.set(cl, v)
	}
	if c.startedScripts.get(n) {
		c.startedScripts.set(cl, true)
	}
	if isTag(n, "template") {
		frag := c.newTemplateContent(n)
		if src := c.templateContent.get(n); src != nil && deep {
			for ch := src.FirstChild; ch != nil; ch = ch.NextSibling {
				frag.AppendChild(c.cloneNodeTree(ch, true))
			}
		}
		c.setTemplateContent(cl, frag)
	}
	if is, ok := c.ce.isValues.lookup(n); ok {
		c.ce.isValues.set(cl, is)
	}
	if deep {
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			cl.AppendChild(c.cloneNodeTree(ch, true))
		}
	}
	return cl
}

func (c *Context) equalNodes(a, b *html.Node) bool {
	if a.Type != b.Type || a.Data != b.Data || a.Namespace != b.Namespace || len(a.Attr) != len(b.Attr) {
		return false
	}
	for _, x := range a.Attr {
		v, ok := getAttr(b, x.Key)
		if !ok || v != x.Val {
			return false
		}
	}
	ca, cb := a.FirstChild, b.FirstChild
	for ca != nil && cb != nil {
		if !c.equalNodes(ca, cb) {
			return false
		}
		ca, cb = ca.NextSibling, cb.NextSibling
	}
	return ca == nil && cb == nil
}

func (c *Context) normalize(n *html.Node) {
	for ch := n.FirstChild; ch != nil; {
		next := ch.NextSibling
		if ch.Type == html.TextNode && !c.cdata.get(ch) { // exclusive Text nodes only
			if ch.Data == "" {
				c.removeNode(ch)
				ch = next
				continue
			}
			for next != nil && next.Type == html.TextNode && !c.cdata.get(next) {
				after := next.NextSibling
				l := utf16Len(ch.Data)
				c.replaceData(ch, l, 0, next.Data) // range.go
				c.rangesOnMerge(ch, next, l)
				c.removeNode(next)
				next = after
			}
		} else if ch.Type == html.ElementNode {
			c.normalize(ch)
		}
		ch = next
	}
}

func (c *Context) setTextContent(n *html.Node, s string) {
	switch n.Type {
	case html.TextNode, html.CommentNode, html.RawNode:
		c.setData(n, s)
	case html.ElementNode, html.DocumentNode:
		if c.isDocument(n) {
			return
		}
		var nodes []*html.Node
		if s != "" {
			nodes = []*html.Node{newText(s)}
		}
		c.replaceChildren(n, nodes)
	}
}

// ---------------------------------------------------------------------------
// Element

func (c *Context) attrName(n *html.Node, name string) string {
	if n.Namespace == "" && c.isHTMLDoc(n) {
		return strings.ToLower(name)
	}
	return name
}

func (c *Context) isHTMLDoc(n *html.Node) bool { return !c.xmlDocs.get(c.ownerDocument(n)) }

func (c *Context) installElement(elem *class) {
	vm := c.realm()
	elem.getter("namespaceURI", func(this js.Value) (js.Value, error) {
		if ns := elementNamespace(c.thisElement(this)); ns != "" {
			return js.Str(ns), nil
		}
		return js.Null, nil
	})
	elem.getter("prefix", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if i := strings.IndexByte(n.Data, ':'); i > 0 && n.Namespace != "" {
			return js.Str(n.Data[:i]), nil
		}
		return js.Null, nil
	})
	elem.getter("localName", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if i := strings.IndexByte(n.Data, ':'); i > 0 && n.Namespace != "" {
			return js.Str(n.Data[i+1:]), nil
		}
		return js.Str(n.Data), nil
	})
	elem.getter("tagName", func(this js.Value) (js.Value, error) {
		n := c.thisElement(this)
		if n.Namespace == "" && c.isHTMLDoc(n) {
			return js.Str(strings.ToUpper(n.Data)), nil
		}
		return js.Str(n.Data), nil
	})
	c.reflectString(elem, "id", "id")
	c.reflectString(elem, "className", "class")
	c.reflectString(elem, "slot", "slot")
	elem.getter("classList", func(this js.Value) (js.Value, error) { return c.tokenList(c.thisElement(this), "class"), nil })
	elem.getter("part", func(this js.Value) (js.Value, error) { return c.tokenList(c.thisElement(this), "part"), nil })
	elem.accessor("innerHTML", func(this js.Value) (js.Value, error) {
		return js.Str(c.InnerHTML(c.thisElement(this))), nil
	}, func(this js.Value, v js.Value) error {
		c.setInnerHTML(c.thisElement(this), htmlString(v))
		return nil
	})
	elem.accessor("outerHTML", func(this js.Value) (js.Value, error) {
		return js.Str(c.OuterHTML(c.thisElement(this))), nil
	}, func(this js.Value, v js.Value) error {
		return c.setOuterHTML(c.thisElement(this), htmlString(v))
	})
	elem.method("getHTML", func(call *js.Call) (js.Value, error) {
		return js.Str(c.getHTML(c.thisElement(call.This()), call.Arg(0))), nil
	})
	elem.method("setHTMLUnsafe", func(call *js.Call) (js.Value, error) {
		c.dsdParse = true
		defer func() { c.dsdParse = false }()
		c.setInnerHTML(c.thisElement(call.This()), call.String(0))
		return js.Undefined, nil
	})
	elem.method("insertAdjacentHTML", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		pos := strings.ToLower(call.String(0))
		markup := call.String(1)
		var ctxNode *html.Node
		switch pos {
		case "beforebegin", "afterend":
			if n.Parent == nil || c.isDocument(n.Parent) {
				return js.Undefined, js.DOMException("NoModificationAllowedError", "The element has no parent.")
			}
			ctxNode = n.Parent
			if c.isFragment(ctxNode) || (isTag(ctxNode, "html") && c.isHTMLDoc(ctxNode)) {
				ctxNode = newElement("body", "")
			}
		case "afterbegin", "beforeend":
			ctxNode = n
			if isTag(n, "html") && c.isHTMLDoc(n) {
				ctxNode = newElement("body", "")
			}
		default:
			return js.Undefined, js.DOMException("SyntaxError", "The value provided ('"+pos+"') is not one of 'beforeBegin', 'afterBegin', 'beforeEnd', or 'afterEnd'.")
		}
		f := c.newFragment()
		for _, x := range c.parseFragment(markup, ctxNode) {
			f.AppendChild(x)
		}
		c.insertAdjacent(n, pos, f)
		return js.Undefined, nil
	})
	elem.method("insertAdjacentElement", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		other := c.nodeArg(call.Arg(1))
		if other == nil || other.Type != html.ElementNode {
			return js.Undefined, js.TypeError("Failed to execute 'insertAdjacentElement' on 'Element': parameter 2 is not of type 'Element'.")
		}
		if c.insertAdjacent(n, strings.ToLower(call.String(0)), other) {
			return call.Arg(1), nil
		}
		return js.Null, nil
	})
	elem.method("insertAdjacentText", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		c.insertAdjacent(n, strings.ToLower(call.String(0)), newText(call.String(1)))
		return js.Undefined, nil
	})

	// Attributes
	elem.method("getAttribute", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		v, ok := getAttrQName(n, c.attrName(n, call.String(0)))
		return c.strOrNull(v, ok), nil
	})
	elem.method("getAttributeNS", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		ns := nsAttr(call.Arg(0))
		local := call.String(1)
		for _, a := range n.Attr {
			if attrMatchesNS(a, ns, local) {
				return js.Str(a.Val), nil
			}
		}
		return js.Null, nil
	})
	elem.method("setAttribute", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		name := call.String(0)
		c.validateAttrName(name)
		c.setAttribute(n, c.attrName(n, name), call.String(1))
		return js.Undefined, nil
	})
	elem.method("setAttributeNS", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		ns := nsAttr(call.Arg(0))
		qname := call.String(1)
		_, local := c.validateAndExtract(nsArg(call.Arg(0)), qname, false)
		val := call.String(2)
		if ns == "" {
			c.setAttribute(n, local, val)
			return js.Undefined, nil
		}
		for i, a := range n.Attr {
			if attrMatchesNS(a, ns, local) {
				n.Attr[i].Val = val
				c.queueMutation(mutationRecord{typ: "attributes", target: n, attrName: local})
				return js.Undefined, nil
			}
		}
		key := local
		if ns != "xlink" && ns != "xml" && ns != "xmlns" {
			key = qname // other namespaces keep the prefix in Key (attrLocalName)
		}
		n.Attr = append(n.Attr, html.Attribute{Namespace: ns, Key: key, Val: val})
		c.queueMutation(mutationRecord{typ: "attributes", target: n, attrName: local})
		return js.Undefined, nil
	})
	elem.method("removeAttribute", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		c.removeAttribute(n, c.attrName(n, call.String(0)))
		return js.Undefined, nil
	})
	elem.method("removeAttributeNS", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		ns := nsAttr(call.Arg(0))
		local := call.String(1)
		if ns == "" {
			c.removeAttribute(n, local)
			return js.Undefined, nil
		}
		for i, a := range n.Attr {
			if attrMatchesNS(a, ns, local) {
				qn := qualifiedAttrName(a)
				n.Attr = without(n.Attr, i)
				if o := c.attrNodes.get(n)[qn]; o != nil {
					c.detachAttr(n, qn, o, a.Val)
				}
				old := a.Val
				c.queueMutation(mutationRecord{typ: "attributes", target: n, attrName: local, oldValue: &old})
				break
			}
		}
		return js.Undefined, nil
	})
	elem.method("hasAttribute", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		_, ok := getAttrQName(n, c.attrName(n, call.String(0)))
		return js.Bool(ok), nil
	})
	elem.method("hasAttributeNS", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		ns := nsAttr(call.Arg(0))
		local := call.String(1)
		for _, a := range n.Attr {
			if attrMatchesNS(a, ns, local) {
				return js.Bool(true), nil
			}
		}
		return js.Bool(false), nil
	})
	elem.method("hasAttributes", func(call *js.Call) (js.Value, error) {
		return js.Bool(len(c.thisElement(call.This()).Attr) > 0), nil
	})
	elem.method("getAttributeNames", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		names := make([]any, 0, len(n.Attr))
		for _, a := range n.Attr {
			names = append(names, qualifiedAttrName(a))
		}
		return toValue(vm, names).Object().Value(), nil
	})
	elem.method("toggleAttribute", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		name := call.String(0)
		c.validateAttrName(name)
		name = c.attrName(n, name)
		has := hasAttr(n, name)
		force := call.Arg(1)
		if !force.IsUndefined() {
			if force.Truthy() {
				if !has {
					c.setAttribute(n, name, "")
				}
				return js.Bool(true), nil
			}
			c.removeAttribute(n, name)
			return js.Bool(false), nil
		}
		if has {
			c.removeAttribute(n, name)
			return js.Bool(false), nil
		}
		c.setAttribute(n, name, "")
		return js.Bool(true), nil
	})
	elem.getter("attributes", func(this js.Value) (js.Value, error) { return c.namedNodeMap(c.thisElement(this)), nil })
	elem.method("getAttributeNode", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		name := c.attrName(n, call.String(0))
		if !hasAttr(n, name) {
			return js.Null, nil
		}
		return c.attrNode(n, name), nil
	})
	elem.method("getAttributeNodeNS", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		ns := nsAttr(call.Arg(0))
		local := call.String(1)
		for _, a := range n.Attr {
			if attrMatchesNS(a, ns, local) {
				return c.attrNode(n, qualifiedAttrName(a)), nil
			}
		}
		return js.Null, nil
	})
	setNode := func(call *js.Call) (js.Value, error) {
		return c.setAttrNode(c.thisElement(call.This()), call.Arg(0)), nil
	}
	elem.method("setAttributeNode", setNode)
	elem.method("setAttributeNodeNS", setNode)
	elem.method("removeAttributeNode", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		a, _ := asObj(call.Arg(0))
		if _, ok := c.attrNamesOf.Lookup(a); a == nil || !ok {
			return js.Undefined, js.TypeError("Failed to execute 'removeAttributeNode' on 'Element': parameter 1 is not of type 'Attr'.")
		}
		name := c.attrNamesOf.Get(a)
		if !hasAttr(n, name) || c.attrOwners.Get(a) != n {
			return js.Undefined, js.DOMException("NotFoundError", "The attribute was not found.")
		}
		c.attrNode(n, name)
		val := attr(n, name)
		c.removeAttribute(n, name)
		c.detachAttr(n, name, a, val)
		return a.Value(), nil
	})

	matchesFn := func(call *js.Call) (js.Value, error) {
		return js.Bool(c.matches(c.thisElement(call.This()), call.String(0))), nil
	}
	elem.method("matches", matchesFn)
	elem.method("webkitMatchesSelector", matchesFn)
	c.selSetLength(elem.proto, "matches", 1)
	c.selSetLength(elem.proto, "webkitMatchesSelector", 1)
	elem.method("closest", func(call *js.Call) (js.Value, error) {
		n := c.thisElement(call.This())
		sel := call.String(0)
		l := c.selectorFor(sel, "closest")
		m := c.newSelMatcher(n, n)
		for p := n; p != nil && p.Type == html.ElementNode; p = p.Parent {
			if m.matchList(l, p) {
				return c.wrap(p), nil
			}
		}
		return js.Null, nil
	})
	c.selSetLength(elem.proto, "closest", 1)

	c.installElementGeometry(elem) // geometry.go
	c.installPointerCapture(elem)  // events_ui.go
	elem.method("getAnimations", func(call *js.Call) (js.Value, error) { return vm.NewArray().Value(), nil })
	elem.method("requestFullscreen", c.jsRequestFullscreen)
	elem.method("requestPointerLock", func(call *js.Call) (js.Value, error) { return c.resolvedPromise(js.Undefined), nil })

	// Shadow DOM: shadow.go
}

func (c *Context) installShadowRoot(shadow *class) {
	shadow.method("elementFromPoint", func(call *js.Call) (js.Value, error) {
		l := c.elementsFromPoint(c.thisNode(call.This()), call.Float(0), call.Float(1), true)
		if len(l) == 0 {
			return js.Null, nil
		}
		return c.wrap(l[0]), nil
	})
	shadow.method("elementsFromPoint", func(call *js.Call) (js.Value, error) {
		var out []js.Value
		for _, n := range c.elementsFromPoint(c.thisNode(call.This()), call.Float(0), call.Float(1), false) {
			out = append(out, c.wrap(n))
		}
		return c.array(out).Value(), nil
	})
	shadow.accessor("innerHTML", func(this js.Value) (js.Value, error) {
		return js.Str(c.InnerHTML(c.thisNode(this))), nil
	}, func(this js.Value, v js.Value) error {
		c.setInnerHTML(c.thisNode(this), htmlString(v))
		return nil
	})
	shadow.getter("activeElement", func(this js.Value) (js.Value, error) {
		r := c.thisNode(this)
		if c.focused != nil && containsNode(r, c.focused) {
			return c.wrap(c.focused), nil
		}
		return js.Null, nil
	})
	c.cssInstallRootSheets(shadow) // styleSheets, adoptedStyleSheets (css_hooks.go)
}

func htmlString(v js.Value) string {
	if v.IsNull() {
		return ""
	}
	return toStr(v)
}

func nsAttr(v js.Value) string {
	if isNullish(v) {
		return ""
	}
	switch toStr(v) {
	case "http://www.w3.org/1999/xlink":
		return "xlink"
	case "http://www.w3.org/XML/1998/namespace":
		return "xml"
	case "http://www.w3.org/2000/xmlns/":
		return "xmlns"
	case "":
		return ""
	}
	return toStr(v)
}

func qualifiedAttrName(a html.Attribute) string {
	switch a.Namespace {
	case "xlink", "xml", "xmlns":
		if a.Namespace == "xmlns" && a.Key == "xmlns" {
			return "xmlns"
		}
		return a.Namespace + ":" + a.Key
	}
	return a.Key
}

func (c *Context) setInnerHTML(n *html.Node, markup string) {
	target := n
	if isTag(n, "template") {
		if f := c.templateContent.get(n); f != nil {
			target = f
		}
	}
	ctxNode := n
	if n.Type != html.ElementNode {
		ctxNode = newElement("body", "")
	}
	nodes := c.parseFragment(markup, ctxNode)
	c.replaceChildren(target, nodes)
}

func (c *Context) insertAdjacent(n *html.Node, pos string, node *html.Node) bool {
	switch pos {
	case "beforebegin":
		if n.Parent == nil {
			return false
		}
		c.insertBefore(n.Parent, node, n)
	case "afterbegin":
		c.insertBefore(n, node, n.FirstChild)
	case "beforeend":
		c.insertBefore(n, node, nil)
	case "afterend":
		if n.Parent == nil {
			return false
		}
		c.insertBefore(n.Parent, node, n.NextSibling)
	default:
		c.throwDOM("SyntaxError", "The value provided ('"+pos+"') is not one of 'beforeBegin', 'afterBegin', 'beforeEnd', or 'afterEnd'.")
	}
	return true
}

// ---------------------------------------------------------------------------
// Attr and NamedNodeMap

func (c *Context) installAttr(node *class) {
	attrCls := c.defineClass("Attr", node, nil)
	owner := func(this js.Value) (*html.Node, string) {
		o, _ := asObj(this)
		n := c.attrOwners.Get(o)
		name := c.attrNamesOf.Get(o)
		return n, name
	}
	attrCls.getter("name", func(this js.Value) (js.Value, error) { _, name := owner(this); return js.Str(name), nil })
	attrCls.getter("localName", func(this js.Value) (js.Value, error) {
		o, _ := asObj(this)
		if _, _, _, local, ok := c.attrObjectParts(o); ok {
			return js.Str(local), nil
		}
		_, name := owner(this)
		if i := strings.IndexByte(name, ':'); i >= 0 {
			return js.Str(name[i+1:]), nil
		}
		return js.Str(name), nil
	})
	attrCls.getter("nodeName", func(this js.Value) (js.Value, error) { _, name := owner(this); return js.Str(name), nil })
	attrCls.getter("nodeType", func(this js.Value) (js.Value, error) { return js.Int(2), nil })
	attrCls.getter("namespaceURI", func(this js.Value) (js.Value, error) {
		o, _ := asObj(this)
		ns, _, _, _, _ := c.attrObjectParts(o)
		return c.strOrNull(ns, ns != ""), nil
	})
	attrCls.getter("prefix", func(this js.Value) (js.Value, error) {
		o, _ := asObj(this)
		_, prefix, has, _, _ := c.attrObjectParts(o)
		return c.strOrNull(prefix, has), nil
	})
	attrCls.getter("specified", func(this js.Value) (js.Value, error) { return js.Bool(true), nil })
	attrCls.getter("ownerDocument", func(this js.Value) (js.Value, error) {
		o, _ := asObj(this)
		if n := c.attrOwners.Get(o); n != nil {
			return c.wrap(c.ownerDocument(n)), nil
		}
		if d := c.attrDocs.Get(o); d != nil {
			return c.wrap(d), nil
		}
		return c.wrap(c.doc), nil
	})
	attrCls.getter("ownerElement", func(this js.Value) (js.Value, error) {
		n, name := owner(this)
		if n == nil || !hasAttr(n, name) {
			return js.Null, nil
		}
		return c.wrap(n), nil
	})
	valGet := func(this js.Value) (js.Value, error) {
		o, _ := asObj(this)
		n, name := owner(this)
		if n != nil {
			if v, ok := getAttrQName(n, name); ok {
				return js.Str(v), nil
			}
		}
		return js.Str(c.attrValues.Get(o)), nil
	}
	valSet := func(this js.Value, v js.Value) error {
		o, _ := asObj(this)
		n, name := owner(this)
		if n != nil && hasAttr(n, name) {
			c.setAttribute(n, name, toStr(v))
			return nil
		}
		if n != nil {
			for i, a := range n.Attr {
				if a.Namespace != "" && qualifiedAttrName(a) == name {
					old := a.Val
					n.Attr[i].Val = toStr(v)
					c.queueMutation(mutationRecord{typ: "attributes", target: n, attrName: attrLocalName(a), oldValue: &old})
					return nil
				}
			}
		}
		c.attrValues.Set(o, toStr(v))
		return nil
	}
	attrCls.accessor("value", valGet, valSet)
	attrCls.accessor("nodeValue", valGet, valSet)
	attrCls.accessor("textContent", valGet, valSet)
	// Attr nodes are not tree nodes: cloning copies the name and value into
	// a new Attr of the same document, with no owner element.
	attrCls.method("cloneNode", func(call *js.Call) (js.Value, error) {
		o, _ := asObj(call.This())
		if o == nil {
			return js.Undefined, js.TypeError("Illegal invocation")
		}
		if _, ok := c.attrNamesOf.Lookup(o); !ok {
			return js.Undefined, js.TypeError("Illegal invocation")
		}
		cl := c.classes()["Attr"].instance()
		c.attrNamesOf.Set(cl, c.attrNamesOf.Get(o))
		c.attrValues.Set(cl, toStr(must(valGet(o.Value()))))
		d := c.attrDocs.Get(o)
		if n := c.attrOwners.Get(o); n != nil {
			d = c.ownerDocument(n)
		}
		if d != nil && d != c.doc {
			c.attrDocs.Set(cl, d)
		}
		return cl.Value(), nil
	})
	// Chrome's Attr has these from Node
	node.absorb(attrCls, func(this js.Value) bool {
		o, ok := asObj(this)
		if !ok {
			return false
		}
		_, ok = c.attrNamesOf.Lookup(o)
		return ok
	}, "nodeType", "nodeName", "nodeValue", "textContent", "ownerDocument", "cloneNode")

	nnm := c.defineClass("NamedNodeMap", nil, nil)
	nnm.method("item", func(call *js.Call) (js.Value, error) {
		n := c.nnmOwner(call.This())
		i := int(toInt(call.Arg(0)))
		if i < 0 || i >= len(n.Attr) {
			return js.Null, nil
		}
		return c.attrNode(n, qualifiedAttrName(n.Attr[i])), nil
	})
	nnm.method("getNamedItem", func(call *js.Call) (js.Value, error) {
		n := c.nnmOwner(call.This())
		name := c.attrName(n, call.String(0))
		if !hasAttr(n, name) {
			return js.Null, nil
		}
		return c.attrNode(n, name), nil
	})
	nnm.getter("length", func(this js.Value) (js.Value, error) { return js.Int(int64(len(c.nnmOwner(this).Attr))), nil })
	nnm.method("getNamedItemNS", func(call *js.Call) (js.Value, error) {
		n := c.nnmOwner(call.This())
		ns := nsAttr(call.Arg(0))
		local := call.String(1)
		for _, a := range n.Attr {
			if attrMatchesNS(a, ns, local) {
				return c.attrNode(n, qualifiedAttrName(a)), nil
			}
		}
		return js.Null, nil
	})
	nnm.method("removeNamedItemNS", func(call *js.Call) (js.Value, error) {
		n := c.nnmOwner(call.This())
		ns := nsAttr(call.Arg(0))
		local := call.String(1)
		for _, a := range n.Attr {
			if attrMatchesNS(a, ns, local) {
				name := qualifiedAttrName(a)
				o := c.attrNode(n, name)
				c.removeAttribute(n, name)
				return o, nil
			}
		}
		return js.Undefined, js.DOMException("NotFoundError", "Failed to execute 'removeNamedItemNS' on 'NamedNodeMap': No item with name '"+local+"' was found.")

	})
	nnm.method("removeNamedItem", func(call *js.Call) (js.Value, error) {
		n := c.nnmOwner(call.This())
		name := c.attrName(n, call.String(0))
		if !hasAttr(n, name) {
			return js.Undefined, js.DOMException("NotFoundError", "No item with name '"+name+"' was found.")
		}
		a := c.attrNode(n, name)
		val := attr(n, name)
		c.removeAttribute(n, name)
		c.detachAttr(n, name, a.Object(), val)
		return a, nil
	})
	setNamed := func(call *js.Call) (js.Value, error) {
		return c.setAttrNode(c.nnmOwner(call.This()), call.Arg(0)), nil
	}
	nnm.method("setNamedItem", setNamed)
	nnm.method("setNamedItemNS", setNamed)
	impl := c.defineClass("DOMImplementation", nil, nil)
	impl.method("createDocumentType", func(call *js.Call) (js.Value, error) {
		if call.Len() < 3 {
			return js.Undefined, js.TypeError("Failed to execute 'createDocumentType' on 'DOMImplementation': 3 arguments required, but only %d present.", call.Len())
		}
		name := call.String(0)
		if strings.ContainsAny(name, " \t\n\f\r>\x00") {
			return js.Undefined, js.DOMException("InvalidCharacterError", "Failed to execute 'createDocumentType' on 'DOMImplementation': The qualified name provided ('"+name+"') contains the invalid character.")
		}
		dt := &html.Node{Type: html.DoctypeNode, Data: name}
		dt.Attr = []html.Attribute{{Key: "public", Val: call.String(1)}, {Key: "system", Val: call.String(2)}}
		if o, ok := asObj(call.This()); ok {
			if d := c.implDocs.Get(o); d != nil && d != c.doc {
				c.nodeDocs.set(dt, d) // its node document is the implementation's
			}
		}
		return c.wrap(dt), nil
	})
}

func (c *Context) nnmOwner(this js.Value) *html.Node {
	o, _ := asObj(this)
	if n := c.nnmOwners.Get(o); n != nil {
		return n
	}
	c.throwType("Illegal invocation")
	return nil
}

type namedNodeMap struct {
	c *Context
	n *html.Node
}

func (m *namedNodeMap) Get(key string) js.Value {
	if i, ok := domIndex(key); ok {
		if i < len(m.n.Attr) {
			return m.c.attrNode(m.n, qualifiedAttrName(m.n.Attr[i]))
		}
		return js.Undefined
	}
	if hasAttr(m.n, key) {
		return m.c.attrNode(m.n, key)
	}
	return js.Undefined
}
func (m *namedNodeMap) Set(string, js.Value) bool { return false }
func (m *namedNodeMap) Has(key string) bool       { return !m.Get(key).IsUndefined() }
func (m *namedNodeMap) Delete(string) bool        { return false }
func (m *namedNodeMap) Keys() []string {
	keys := make([]string, len(m.n.Attr))
	for i := range keys {
		keys[i] = strconv.Itoa(i)
	}
	return keys
}

func (c *Context) namedNodeMap(n *html.Node) js.Value {
	if v := c.nnms.get(n); v != nil {
		return v.Value()
	}
	o := c.newDynamic(dynKindList, &namedNodeMap{c: c, n: n}, c.classes()["NamedNodeMap"].proto)
	c.nnms.set(n, o)
	c.nnmOwners.Set(o, n)
	return o.Value()
}

// setAttrNode implements DOM "set an attribute" with an Attr object
// (setAttributeNode, setNamedItem): it returns the Attr it replaced.
func (c *Context) setAttrNode(n *html.Node, v js.Value) js.Value {
	a, _ := asObj(v)
	name, ok := c.attrNamesOf.Lookup(a)
	if a == nil || !ok {
		c.throwType("parameter 1 is not of type 'Attr'.")
	}
	if owner := c.attrOwners.Get(a); owner != nil {
		if owner != n {
			c.throwDOM("InUseAttributeError", "The node provided is an attribute node that is already an attribute of another Element; attribute nodes must be explicitly cloned.")
		}
		return a.Value()
	}
	val := c.attrValues.Get(a)
	oldVal, had := getAttr(n, name)
	var old *js.Object
	if had {
		old = c.attrNode(n, name).Object()
	}
	c.setAttribute(n, name, val)
	if old != nil {
		c.detachAttr(n, name, old, oldVal) // keeps the value it had
	}
	c.keepAttrNode(n, name, a)
	c.attrOwners.Set(a, n)
	c.attrDocs.Delete(a)
	if old == nil {
		return js.Null
	}
	return old.Value()
}

// detachAttr turns the Attr a of n into a standalone one holding val, which
// keeps its node document.
func (c *Context) detachAttr(n *html.Node, name string, a *js.Object, val string) {
	c.attrValues.Set(a, val)
	c.attrNamesOf.Set(a, name)
	if d := c.ownerDocument(n); d != c.doc {
		c.attrDocs.Set(a, d)
	} else {
		c.attrDocs.Delete(a)
	}
	if m := c.attrNodes.get(n); m[name] == a {
		delete(m, name)
	}
	c.attrOwners.Delete(a)
}

func (c *Context) keepAttrNode(n *html.Node, name string, a *js.Object) {
	m := c.attrNodes.get(n)
	if m == nil {
		m = map[string]*js.Object{}
		c.attrNodes.set(n, m)
	}
	m[name] = a
}

func (c *Context) attrNode(n *html.Node, name string) js.Value {
	if o := c.attrNodes.get(n)[name]; o != nil {
		return o.Value()
	}
	o := c.classes()["Attr"].instance()
	c.keepAttrNode(n, name, o)
	c.attrOwners.Set(o, n)
	c.attrNamesOf.Set(o, name)
	return o.Value()
}

// ---------------------------------------------------------------------------
// Document

func (c *Context) installDocument(document *class) {
	vm := c.realm()
	// Metadata and hit testing need no offscreen PDF contents. In
	// particular the realm reads visibilityState during installation.
	docOf := func(this js.Value) *html.Node {
		n := c.nodeArg(this)
		if n == nil || !c.isDocument(n) {
			c.throwType("Illegal invocation")
		}
		return n
	}
	docTree := func(this js.Value) *html.Node {
		d := docOf(this)
		if d == c.doc {
			c.completePDF()
		}
		return d
	}
	document.getter("documentElement", func(this js.Value) (js.Value, error) { return c.wrap(documentElement(docTree(this))), nil })
	document.getter("head", func(this js.Value) (js.Value, error) { return c.wrap(docHead(docTree(this))), nil })
	document.accessor("body", func(this js.Value) (js.Value, error) { return c.wrap(docBody(docTree(this))), nil },
		func(this js.Value, v js.Value) error {
			d := docTree(this)
			nb := c.nodeArg(v)
			if !isNullish(v) && (nb == nil || nb.Type != html.ElementNode || nb.Namespace != "") {
				return js.TypeError("Failed to set the 'body' property on 'Document': Failed to convert value to 'HTMLElement'.")
			}
			if nb == nil || !isTag(nb, "body", "frameset") {
				return js.DOMException("HierarchyRequestError", "The new body element is of type '"+nodeNameOrNull(nb)+"'. It must be either a 'BODY' or 'FRAMESET' element.")
			}
			de := documentElement(d)
			if de == nil {
				return js.DOMException("HierarchyRequestError", "No document element.")
			}
			if old := docBody(d); old != nil {
				if old == nb {
					return nil
				}
				next := old.NextSibling
				c.removeNode(old)
				c.insertBefore(de, nb, next)
				return nil
			}
			c.appendChild(de, nb)
			return nil
		})
	document.accessor("title", func(this js.Value) (js.Value, error) {
		return js.Str(c.titleOf(docOf(this))), nil
	}, func(this js.Value, v js.Value) error {
		d := docOf(this)
		t := findFirst(d, func(n *html.Node) bool { return isTag(n, "title") || (n.Namespace == "svg" && n.Data == "title") })
		if t == nil {
			head := docHead(d)
			if head == nil {
				return nil
			}
			t = newElement("title", "")
			c.appendChild(head, t)
		}
		c.setTextContent(t, toStr(v))
		return nil
	})
	document.getter("URL", func(this js.Value) (js.Value, error) { return js.Str(c.docURL(docOf(this))), nil })
	document.getter("documentURI", func(this js.Value) (js.Value, error) { return js.Str(c.docURL(docOf(this))), nil })
	document.accessor("domain", func(this js.Value) (js.Value, error) {
		if c.docDomain != "" {
			return js.Str(c.docDomain), nil
		}
		return js.Str(c.url.Hostname()), nil
	}, func(this js.Value, v js.Value) error {
		host := c.url.Hostname()
		if c.docDomain != "" {
			host = c.docDomain
		}
		val := strings.ToLower(toStr(v))
		if val == host {
			return nil
		}
		if val == "" || net.ParseIP(host) != nil || !strings.Contains(val, ".") || !strings.HasSuffix(host, "."+val) {
			return js.DOMException("SecurityError", "Failed to set the 'domain' property on 'Document': '"+toStr(v)+"' is not a suffix of '"+host+"'.")
		}
		c.docDomain = val
		return nil
	})
	document.getter("prerendering", func(this js.Value) (js.Value, error) { return js.Bool(false), nil })
	// Obsolete color attributes reflect the body element's attributes.
	for prop, at := range map[string]string{"fgColor": "text", "linkColor": "link", "vlinkColor": "vlink", "alinkColor": "alink", "bgColor": "bgcolor"} {
		at := at
		document.accessor(prop, func(this js.Value) (js.Value, error) {
			if b := docBody(docOf(this)); b != nil && isTag(b, "body") {
				return js.Str(attr(b, at)), nil
			}
			return js.Str(""), nil
		}, func(this js.Value, v js.Value) error {
			if b := docBody(docOf(this)); b != nil && isTag(b, "body") {
				c.setAttribute(b, at, htmlString(v))
			}
			return nil
		})
	}
	document.getter("referrer", func(this js.Value) (js.Value, error) { return js.Str(c.referrer), nil })
	document.accessor("cookie", func(this js.Value) (js.Value, error) { return js.Str(c.getCookie()), nil },
		func(this js.Value, v js.Value) error {
			c.setCookie(toStr(v))
			return nil
		})
	document.getter("lastModified", func(this js.Value) (js.Value, error) {
		return js.Str(c.timeOrigin.Format("01/02/2006 15:04:05")), nil
	})
	document.getter("readyState", func(this js.Value) (js.Value, error) {
		if docOf(this) != c.doc {
			return js.Str("complete"), nil
		}
		return js.Str(c.readyState), nil
	})
	document.getter("compatMode", func(this js.Value) (js.Value, error) {
		d := docOf(this)
		if c.xmlDocs.get(d) {
			return js.Str("CSS1Compat"), nil
		}
		for ch := d.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type == html.DoctypeNode {
				return js.Str("CSS1Compat"), nil
			}
		}
		return js.Str("BackCompat"), nil
	})
	for _, name := range []string{"characterSet", "charset", "inputEncoding"} {
		document.getter(name, func(this js.Value) (js.Value, error) { return js.Str(c.documentCharset(docOf(this))), nil }) // encoding.go
	}
	document.getter("contentType", func(this js.Value) (js.Value, error) {
		if t := c.docContentTypes.get(docOf(this)); t != "" {
			return js.Str(t), nil
		}
		if c.xmlDocs.get(docOf(this)) {
			return js.Str("application/xml"), nil
		}
		return js.Str("text/html"), nil
	})
	document.getter("doctype", func(this js.Value) (js.Value, error) {
		for ch := docOf(this).FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type == html.DoctypeNode {
				return c.wrap(ch), nil
			}
		}
		return js.Null, nil
	})
	document.getter("defaultView", func(this js.Value) (js.Value, error) {
		if docOf(this) == c.doc && !c.disposed { // a discarded document has none
			return c.window().Value(), nil
		}
		return js.Null, nil
	})
	document.getter("activeElement", func(this js.Value) (js.Value, error) {
		d := docOf(this)
		if c.focused != nil && rootOf(c.focused) == d {
			return c.wrap(c.focused), nil
		}
		// Focus inside a shadow tree is reported as the host.
		if c.focused != nil {
			for r := rootOf(c.focused); c.shadowHosts.get(r) != nil; r = rootOf(c.shadowHosts.get(r)) {
				if rootOf(c.shadowHosts.get(r)) == d {
					return c.wrap(c.shadowHosts.get(r)), nil
				}
			}
		}
		return c.wrap(docBody(d)), nil
	})
	document.getter("visibilityState", func(this js.Value) (js.Value, error) { return js.Str(c.visibility(docOf(this))), nil })
	document.getter("hidden", func(this js.Value) (js.Value, error) { return js.Bool(c.visibility(docOf(this)) == "hidden"), nil })
	// [LegacyLenientSetter]: assigning them does nothing
	lenient := func(this js.Value, v js.Value) error { return nil }
	document.accessor("fullscreenElement", c.jsFullscreenElement, lenient)
	document.accessor("fullscreenEnabled", c.jsFullscreenEnabled, lenient)
	document.getter("pointerLockElement", func(this js.Value) (js.Value, error) { return js.Null, nil })
	document.getter("scrollingElement", func(this js.Value) (js.Value, error) { return c.wrap(documentElement(docOf(this))), nil })
	document.getter("currentScript", func(this js.Value) (js.Value, error) {
		if c.currentScript == nil || docOf(this) != c.doc { // only the running script's document has one
			return js.Null, nil
		}
		return c.wrap(c.currentScript), nil
	})
	document.accessor("designMode", func(this js.Value) (js.Value, error) { return js.Str(c.designMode), nil },
		func(this js.Value, v js.Value) error {
			if s := strings.ToLower(toStr(v)); s == "on" || s == "off" {
				c.designMode = s
			}
			return nil
		})
	document.accessor("dir", func(this js.Value) (js.Value, error) { return js.Str(attr(documentElement(docOf(this)), "dir")), nil },
		func(this js.Value, v js.Value) error {
			if de := documentElement(docOf(this)); de != nil {
				c.setAttribute(de, "dir", toStr(v))
			}
			return nil
		})
	c.cssInstallRootSheets(document) // styleSheets, adoptedStyleSheets (css_hooks.go)
	collection := func(name string, tree bool, pred func(n *html.Node) bool) {
		document.getter(name, func(this js.Value) (js.Value, error) {
			d := docTree(this)
			key := name
			if key == "plugins" {
				key = "embeds" // the spec makes plugins return the embeds collection
			}
			if v := c.docCollections.get(d)[key]; !v.IsUndefined() {
				return v, nil
			}
			v := c.listOf("HTMLCollection", &listObject{c: c, compute: func() []*html.Node { return findAll(d, pred) }, live: true, named: true, tree: tree})
			if c.docCollections.get(d) == nil {
				c.docCollections.set(d, map[string]js.Value{})
			}
			c.docCollections.get(d)[key] = v
			return v, nil
		})
	}
	collection("forms", true, func(n *html.Node) bool { return isTag(n, "form") })
	collection("images", true, func(n *html.Node) bool { return isTag(n, "img") })
	collection("links", false, func(n *html.Node) bool { return isTag(n, "a", "area") && hasAttr(n, "href") })
	collection("anchors", false, func(n *html.Node) bool { return isTag(n, "a") && hasAttr(n, "name") })
	collection("scripts", true, func(n *html.Node) bool { return isTag(n, "script") })
	collection("embeds", true, func(n *html.Node) bool { return isTag(n, "embed") })
	collection("plugins", true, func(n *html.Node) bool { return isTag(n, "embed") })
	collection("applets", true, func(n *html.Node) bool { return false })
	document.getter("all", func(this js.Value) (js.Value, error) {
		d := docTree(this)
		if v := c.docCollections.get(d)["all"]; !v.IsUndefined() {
			return v, nil
		}
		v := c.dynamicList("HTMLAllCollection", dynKindAll, &allCollection{document: this, listObject: listObject{c: c, compute: func() []*html.Node {
			return findAll(d, func(n *html.Node) bool { return n.Type == html.ElementNode })
		}, live: true, tree: true}})
		if c.docCollections.get(d) == nil {
			c.docCollections.set(d, map[string]js.Value{})
		}
		c.docCollections.get(d)["all"] = v
		return v, nil
	})
	document.getter("implementation", func(this js.Value) (js.Value, error) {
		// one per document: the nodes it creates belong to that document
		d := docOf(this)
		impl := c.domImpls.get(d)
		if impl == nil {
			impl = c.classes()["DOMImplementation"].instance()
			c.domImpls.set(d, impl)
			c.implDocs.Set(impl, d)
		}
		return impl.Value(), nil
	})
	document.getter("fonts", func(this js.Value) (js.Value, error) {
		if c.fonts.IsUndefined() {
			v, _ := vm.RunBuiltin("", `({ready: Promise.resolve(), status: "loaded", check(){return true}, load(){return Promise.resolve([])}, add(){}, delete(){}, has(){return false}, forEach(){}, addEventListener(){}, removeEventListener(){}, size: 0})`)
			c.fonts = v
		}
		return c.fonts, nil
	})

	document.method("createElement", func(call *js.Call) (js.Value, error) {
		name := call.String(0)
		c.validateElementName(name)
		d := docOf(call.This())
		ns := ""
		if c.xmlDocs.get(d) {
			ns = "\x00xml"
		}
		var n *html.Node
		if ns == "" {
			n = newElement(name, "")
		} else {
			n = &html.Node{Type: html.ElementNode, Data: name}
			if c.docContentTypes.get(d) != "application/xhtml+xml" {
				n.Namespace = "\x00none" // DOM: null unless an XHTML document
			}
		}
		if d != c.doc {
			c.nodeDocs.set(n, d)
		}
		if isTag(n, "template") {
			c.setTemplateContent(n, c.newTemplateContent(n))
		}
		is := ""
		if o, ok := asObj(call.Arg(1)); ok {
			if v := jsGet(o, "is"); !v.IsUndefined() {
				is = toStr(v)
			}
		}
		if ns != "" {
			return c.createdElement(n), nil
		}
		return c.wrap(c.createElementFor(d, n, is, true)), nil
	})
	document.method("createElementNS", func(call *js.Call) (js.Value, error) {
		ns := nsFromURI(nsArg(call.Arg(0)))
		qname := call.String(1)
		c.validateAndExtract(nsArg(call.Arg(0)), qname, true)
		var n *html.Node
		if ns == "" && nsArg(call.Arg(0)) == nsHTML {
			// No lowercasing: createElementNS(HTML, "DIV") is an unknown element.
			n = &html.Node{Type: html.ElementNode, Data: qname, DataAtom: atom.Lookup([]byte(qname))}
		} else if ns == "" {
			n = &html.Node{Type: html.ElementNode, Data: qname, Namespace: "\x00none"}
		} else {
			n = &html.Node{Type: html.ElementNode, Data: qname, Namespace: ns, DataAtom: atom.Lookup([]byte(qname))}
		}
		if isTag(n, "template") {
			c.setTemplateContent(n, c.newTemplateContent(n))
		}
		return c.createdElement(n), nil
	})
	document.method("createTextNode", func(call *js.Call) (js.Value, error) {
		return c.wrap(c.createdIn(docOf(call.This()), newText(call.String(0)))), nil
	})
	document.method("createComment", func(call *js.Call) (js.Value, error) {
		return c.wrap(c.createdIn(docOf(call.This()), &html.Node{Type: html.CommentNode, Data: call.String(0)})), nil
	})
	document.method("createCDATASection", func(call *js.Call) (js.Value, error) {
		if d := docOf(call.This()); !c.xmlDocs.get(d) && !c.plainDocs.get(d) {
			return js.Undefined, js.DOMException("NotSupportedError", "This operation is not supported for HTML documents.")
		}
		if strings.Contains(call.String(0), "]]>") {
			return js.Undefined, js.DOMException("InvalidCharacterError", "String cannot contain ']]>' since it is used as the ending delimiter of CDATA sections.")
		}
		n := c.createdIn(docOf(call.This()), newText(call.String(0)))
		c.cdata.set(n, true)
		return c.wrap(n), nil
	})
	document.method("createProcessingInstruction", func(call *js.Call) (js.Value, error) {
		target := call.String(0)
		if !isXMLNameString(target, call.Arg(0)) {
			c.throwDOM("InvalidCharacterError", "The string contains invalid characters.")
		}
		data := call.String(1)
		if strings.Contains(data, "?>") {
			return js.Undefined, js.DOMException("InvalidCharacterError", "The data provided contains '?>'.")
		}
		n := c.createdIn(docOf(call.This()), &html.Node{Type: html.RawNode, Data: data})
		c.piTarget.set(n, target)
		return c.wrap(n), nil
	})
	document.method("createDocumentFragment", func(call *js.Call) (js.Value, error) {
		return c.wrap(c.createdIn(docOf(call.This()), c.newFragment())), nil
	})
	document.method("createAttribute", func(call *js.Call) (js.Value, error) {
		name := call.String(0)
		c.validateAttrName(name)
		o := c.classes()["Attr"].instance()
		d := docOf(call.This())
		if c.isHTMLDoc(d) {
			name = strings.ToLower(name)
		}
		c.attrNamesOf.Set(o, name)
		if d != c.doc {
			c.attrDocs.Set(o, d)
		}
		return o.Value(), nil
	})
	document.method("createEvent", func(call *js.Call) (js.Value, error) {
		if call.Len() == 0 {
			return js.Undefined, js.TypeError("Failed to execute 'createEvent' on 'Document': 1 argument required, but only 0 present.")
		}
		return c.createEvent(call.String(0)), nil // js_events.go
	})
	document.method("importNode", func(call *js.Call) (js.Value, error) {
		n := c.anyNodeParam(call, 0, "importNode", "Document") // membrane.go
		if c.isDocument(n) {
			return js.Undefined, js.DOMException("NotSupportedError", "The node provided is a document, which may not be imported.")
		}
		deep := call.Arg(1)
		if o, ok := asObj(deep); ok {
			deep = jsGet(o, "deep")
		}
		return c.wrap(c.cloneInto(n, !deep.IsUndefined() && deep.Truthy(), docOf(call.This()))), nil
	})
	document.method("adoptNode", func(call *js.Call) (js.Value, error) {
		d := docOf(call.This())
		if a, ok := asObj(call.Arg(0)); ok {
			if _, isAttr := c.attrNamesOf.Lookup(a); isAttr && c.nodeOfObj(a) == nil {
				if owner := c.attrOwners.Get(a); owner != nil {
					name := c.attrNamesOf.Get(a)
					val := attr(owner, name)
					c.removeAttribute(owner, name)
					c.detachAttr(owner, name, a, val)
				}
				if d != c.doc {
					c.attrDocs.Set(a, d)
				} else {
					c.attrDocs.Delete(a)
				}
				return a.Value(), nil
			}
		}
		if src, fn := c.foreignNode(call.Arg(0)); fn != nil { // membrane.go
			c.adoptForeignNode(src, fn, d)
			return call.Arg(0), nil
		}
		n := c.nodeParam(call, 0, "adoptNode", "Document")
		if c.isDocument(n) {
			return js.Undefined, js.DOMException("NotSupportedError", "The node provided is a document, which may not be adopted.")
		}
		if c.shadowHosts.get(n) != nil {
			return js.Undefined, js.DOMException("HierarchyRequestError", "The node provided is a shadow root, which may not be adopted.")
		}
		c.ceScope(func() {
			changed := c.ownerDocument(n) != d
			c.removeNode(n)
			c.adopt(n, d)
			if d != c.doc {
				c.nodeDocs.set(n, d)
			} else {
				c.nodeDocs.del(n)
			}
			if changed {
				c.imgAdopted(n)
			}
		})
		return call.Arg(0), nil
	})
	document.method("getElementsByName", func(call *js.Call) (js.Value, error) {
		name := call.String(0)
		d := docOf(call.This())
		return c.keptCollection(call.This(), "name", name, func() js.Value {
			return c.newList("NodeList", true, false, func() []*html.Node {
				return findAll(d, func(n *html.Node) bool { return n.Namespace == "" && attr(n, "name") == name })
			})
		}), nil
	})
	document.method("elementFromPoint", func(call *js.Call) (js.Value, error) {
		l := c.elementsFromPoint(docOf(call.This()), call.Float(0), call.Float(1), true)
		if len(l) == 0 {
			return js.Null, nil
		}
		return c.wrap(l[0]), nil
	})
	document.method("elementsFromPoint", func(call *js.Call) (js.Value, error) {
		var out []js.Value
		for _, n := range c.elementsFromPoint(docOf(call.This()), call.Float(0), call.Float(1), false) {
			out = append(out, c.wrap(n))
		}
		return c.array(out).Value(), nil
	})
	document.method("hasFocus", func(call *js.Call) (js.Value, error) { return js.Bool(c.documentHasFocus(docOf(call.This()))), nil })
	document.method("write", func(call *js.Call) (js.Value, error) {
		var sb strings.Builder
		for _, a := range call.Args() {
			sb.WriteString(toStr(a))
		}
		c.documentWrite(docOf(call.This()), sb.String())
		return js.Undefined, nil
	})
	document.method("writeln", func(call *js.Call) (js.Value, error) {
		var sb strings.Builder
		for _, a := range call.Args() {
			sb.WriteString(toStr(a))
		}
		sb.WriteString("\n")
		c.documentWrite(docOf(call.This()), sb.String())
		return js.Undefined, nil
	})
	document.method("open", func(call *js.Call) (js.Value, error) {
		c.documentOpen(docOf(call.This()))
		return call.This(), nil
	})
	document.method("close", func(call *js.Call) (js.Value, error) {
		c.documentClose(docOf(call.This()))
		return js.Undefined, nil
	})
	c.installExecCommand(document, docOf)
	document.method("exitFullscreen", c.jsExitFullscreen)
	document.method("exitPointerLock", func(call *js.Call) (js.Value, error) { return js.Undefined, nil })
	document.method("getAnimations", func(call *js.Call) (js.Value, error) { return vm.NewArray().Value(), nil })
	document.method("startViewTransition", func(call *js.Call) (js.Value, error) {
		if fn, ok := assertFunction(call.Arg(0)); ok {
			_, _ = fn(js.Undefined)
		}
		v, _ := vm.RunBuiltin("", `({finished: Promise.resolve(), ready: Promise.resolve(), updateCallbackDone: Promise.resolve(), skipTransition(){}})`)
		return v, nil
	})
}

func nsArg(v js.Value) string {
	if isNullish(v) {
		return ""
	}
	return toStr(v)
}

func nodeNameOrNull(n *html.Node) string {
	if n == nil {
		return "null"
	}
	return nodeName(n)
}

func (c *Context) titleOf(d *html.Node) string {
	de := documentElement(d)
	var t *html.Node
	if de != nil && de.Namespace == "svg" {
		t = childTag(de, "title")
	}
	if t == nil {
		t = findFirst(d, func(n *html.Node) bool { return isTag(n, "title") })
	}
	if t == nil {
		return ""
	}
	return strings.Join(strings.Fields(textContent(t)), " ")
}

func (c *Context) documentTitle() string { return c.titleOf(c.doc) }

func (c *Context) docURL(d *html.Node) string {
	if d == c.doc {
		return c.url.String()
	}
	if u, ok := c.fx().docURLs.lookup(d); ok { // membrane.go
		return u
	}
	return "about:blank"
}

func (c *Context) createdElement(n *html.Node) js.Value {
	if n.Namespace == "\x00xml" || n.Namespace == "\x00none" {
		n.Namespace = "\x00none"
	}
	if n.Namespace == "" {
		return c.wrap(c.createElementFor(c.ownerDocument(n), n, "", true))
	}
	return c.wrap(n)
}

// ---------------------------------------------------------------------------
// document.write / open / close

func (c *Context) documentWrite(d *html.Node, markup string) {
	if d != c.doc {
		return
	}
	c.checkDynamicMarkup("write")
	if c.xmlDocs.get(d) {
		c.throwDOM("InvalidStateError", "Failed to execute 'write' on 'Document': Only HTML documents support write().")
	}
	if m := c.mainWorld; m != nil {
		m.documentWrite(d, markup)
		return
	}
	if c.scriptParser != nil {
		c.scriptParserWrite(markup) // after document.open() (docwrite.go)
		return
	}
	if lp := c.mainParser; lp != nil && lp.scriptDepth > 0 {
		// A script the parser runs: the markup goes to the insertion
		// point, right after the script.
		lp.write(markup)
		return
	}
	if c.ignoreDestructiveWrites > 0 {
		return // an async or deferred external script can't wipe the document
	}
	// Without an insertion point, write implies open().
	c.documentOpen(d)
	if c.scriptParser != nil {
		c.scriptParserWrite(markup)
	}
}

func (c *Context) unmarkScripts(n *html.Node) {
	if isTag(n, "script") {
		c.startedScripts.del(n)
	}
	walkDescendants(n, func(d *html.Node) bool {
		if isTag(d, "script") {
			c.startedScripts.del(d)
		}
		return true
	})
}

// installPutForwards gives the DOMTokenList attributes their
// [PutForwards=value] setters (el.classList = "a b" sets the attribute),
// and SVGAElement its relList.
func (c *Context) installPutForwards() {
	if a := c.classes()["SVGAElement"]; a != nil {
		a.getter("relList", func(this js.Value) (js.Value, error) { return c.tokenList(c.thisElement(this), "rel"), nil })
	}
	_, err := c.realm().RunBuiltin("", `(() => {
  const list = [['Element', 'classList'], ['Element', 'part'], ['HTMLLinkElement', 'relList'],
    ['HTMLLinkElement', 'sizes'], ['HTMLLinkElement', 'blocking'], ['HTMLScriptElement', 'blocking'],
    ['HTMLStyleElement', 'blocking'], ['HTMLAnchorElement', 'relList'], ['HTMLAreaElement', 'relList'],
    ['HTMLFormElement', 'relList'], ['HTMLOutputElement', 'htmlFor'], ['HTMLIFrameElement', 'sandbox'],
    ['SVGAElement', 'relList']];
  for (const [name, prop] of list) {
    const C = globalThis[name];
    if (!C) continue;
    const d = Object.getOwnPropertyDescriptor(C.prototype, prop);
    if (!d || !d.get || d.set) continue;
    const set = Object.getOwnPropertyDescriptor({ set [prop](v) { this[prop].value = v; } }, prop).set;
    Object.defineProperty(C.prototype, prop, { get: d.get, set, enumerable: d.enumerable, configurable: true });
  }
})()`)
	if err != nil {
		throwErr(err)
	}
}

// movedByBlur is Chrome's message for a node that a script takes away as
// it loses the focus for its removal.
const movedByBlur = "The node to be removed is no longer a child of this node. Perhaps it was moved in a 'blur' event handler?"
