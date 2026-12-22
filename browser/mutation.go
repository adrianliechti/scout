package browser

import (
	"golang.org/x/net/html"

	"github.com/adrianliechti/scout/js"
)

// All DOM mutations made through the JavaScript API go through these
// primitives so that mutation observers, script execution, focus and the
// synthetic layout stay consistent.

type mutationRecord struct {
	typ            string
	target         *html.Node
	added, removed []*html.Node
	prev, next     *html.Node
	attrName       string
	oldValue       *string
	// the record's NodeLists, made when the record reaches script
	addedList, removedList js.Value
}

type observerOptions struct {
	childList, attributes, characterData, subtree bool
	attributeOldValue, characterDataOldValue      bool
	attributeFilter                               []string
}

type mutationRegistration struct {
	target *html.Node
	opts   observerOptions
}

type mutationObserver struct {
	ctx      *Context // the world it was made in, which gets its records
	obj      *js.Object
	callback callable
	regs     []mutationRegistration
	records  []mutationRecord
}

// MutationHook lets automation layers (CDP's DOM domain) observe changes.
type MutationHook func(rec MutationInfo)

// MutationInfo describes a DOM change for hooks.
type MutationInfo struct {
	Type     string // childList, attributes, characterData
	Target   *html.Node
	Added    []*html.Node
	Removed  []*html.Node
	Prev     *html.Node
	AttrName string
}

func (c *Context) queueMutation(rec mutationRecord) {
	c.mutationVersion++
	c.treeVersion++ // DOM changes only (mutationVersion also counts form state)
	if rec.typ == "childList" {
		c.childrenChanged(rec.target)
	}
	c.indexIDs(&rec) // (dom.go)
	c.lyNoteMutation(&rec)
	lc := c.layoutCache
	c.layoutCache = nil
	inert := c.cssMutation(&rec) // style invalidation (css_invalidate.go)
	if lc != nil && lc.mut == c.mutationVersion-1 {
		switch {
		case inert && c.lyInert(&rec):
			lc.mut = c.mutationVersion // a change the layout cannot see
			c.layoutCache = lc
		case c.lyAttrOnly(&rec, true):
			// a change of styles only: the layout is restyled, laid out
			// again only if they change it (layoutTree)
			lc.mut = c.mutationVersion
			c.layoutCache = lc
			c.stylesChanged()
		}
	}
	c.htmlMutation(&rec) // element insertion/removal/attribute steps (html_steps.go)
	if len(c.ce.face) > 0 {
		c.faceRefresh()
	}
	c.slotMutation(&rec) // slotchange (slotchange.go)
	if c.mutationHook != nil {
		c.mutationHook(MutationInfo{Type: rec.typ, Target: rec.target, Added: rec.added, Removed: rec.removed, Prev: rec.prev, AttrName: rec.attrName})
	}
	if c.suppressObservers > 0 {
		return // the caller queues one combined record (replaceChild)
	}
	c.notifyObservers(rec)
}

// dropObservers forgets the mutation observers of disposed realms.
func (c *Context) dropObservers() {
	var keep []*mutationObserver
	for _, mo := range c.page.mutationObservers {
		if !mo.ctx.disposed {
			keep = append(keep, mo)
		}
	}
	c.page.mutationObservers = keep
}

// notifyObservers queues rec for the interested mutation observers.
func (c *Context) notifyObservers(rec mutationRecord) {
	if len(c.page.mutationObservers) == 0 {
		return
	}
	queued := false
	for _, mo := range c.page.mutationObservers {
		if mo.ctx.disposed {
			continue
		}
		var match *observerOptions
		for i := range mo.regs {
			r := &mo.regs[i]
			if !containsNode(r.target, rec.target) {
				continue
			}
			if r.target != rec.target && !r.opts.subtree {
				continue
			}
			switch rec.typ {
			case "childList":
				if !r.opts.childList {
					continue
				}
			case "attributes":
				if !r.opts.attributes {
					continue
				}
				if r.opts.attributeFilter != nil { // an empty filter matches nothing
					found := false
					for _, f := range r.opts.attributeFilter {
						if f == rec.attrName {
							found = true
						}
					}
					if !found {
						continue
					}
				}
			case "characterData":
				if !r.opts.characterData {
					continue
				}
			}
			match = &r.opts
			break
		}
		if match == nil {
			continue
		}
		r := rec
		if (rec.typ == "attributes" && !match.attributeOldValue) || (rec.typ == "characterData" && !match.characterDataOldValue) {
			r.oldValue = nil
		}
		mo.records = append(mo.records, r)
		queued = true
	}
	if queued && !c.mutationDeliveryQueued {
		c.mutationDeliveryQueued = true
		c.queueMicrotask(c.deliverMutations)
	}
}

func (c *Context) deliverMutations() {
	c.mutationDeliveryQueued = false
	slots := c.signalSlots
	c.signalSlots = nil
	for _, mo := range append([]*mutationObserver(nil), c.page.mutationObservers...) {
		if len(mo.records) == 0 {
			continue
		}
		if mo.ctx.realmIfMade == nil || mo.ctx.disposed || (mo.ctx != c && mo.ctx.mainWorld != nil && !mo.ctx.inDocument()) {
			mo.records = nil
			continue
		}
		recs := mo.ctx.recordsToJS(mo.records)
		mo.records = nil
		_, _ = mo.ctx.Call(mo.callback, mo.obj.Value(), recs, mo.obj.Value())
	}
	c.fireSlotChanges(slots)
}

// recordsToJS makes MutationRecord objects of recs; their attributes are
// accessors on MutationRecord.prototype reading the record.
func (c *Context) recordsToJS(recs []mutationRecord) js.Value {
	items := make([]js.Value, len(recs))
	cl := c.classes()["MutationRecord"]
	for i := range recs {
		r := recs[i]
		r.addedList = c.nodeList(r.added)
		r.removedList = c.nodeList(r.removed)
		items[i] = c.realm().NewInstance(cl.js, &r).Value()
	}
	return c.array(items).Value()
}

// installMutationRecord defines MutationRecord's attributes.
func (c *Context) installMutationRecord() {
	cl := c.defineClass("MutationRecord", nil, nil)
	rec := func(this js.Value) *mutationRecord {
		if o := this.Object(); o != nil {
			if r, ok := o.Host().(*mutationRecord); ok {
				return r
			}
		}
		c.throwType("Illegal invocation")
		return nil
	}
	str := func(s *string) js.Value {
		if s == nil {
			return js.Null
		}
		return js.Str(*s)
	}
	cl.getter("type", func(this js.Value) (js.Value, error) { return js.Str(rec(this).typ), nil })
	cl.getter("target", func(this js.Value) (js.Value, error) { return c.wrap(rec(this).target), nil })
	cl.getter("addedNodes", func(this js.Value) (js.Value, error) { return rec(this).addedList, nil })
	cl.getter("removedNodes", func(this js.Value) (js.Value, error) { return rec(this).removedList, nil })
	cl.getter("previousSibling", func(this js.Value) (js.Value, error) { return c.wrap(rec(this).prev), nil })
	cl.getter("nextSibling", func(this js.Value) (js.Value, error) { return c.wrap(rec(this).next), nil })
	cl.getter("attributeName", func(this js.Value) (js.Value, error) {
		if r := rec(this); r.attrName != "" {
			return js.Str(r.attrName), nil
		}
		return js.Null, nil
	})
	cl.getter("attributeNamespace", func(this js.Value) (js.Value, error) { rec(this); return js.Null, nil })
	cl.getter("oldValue", func(this js.Value) (js.Value, error) { return str(rec(this).oldValue), nil })
}

func (c *Context) installMutationObserver() {
	c.installMutationRecord()
	var mos map[*js.Object]*mutationObserver = map[*js.Object]*mutationObserver{}
	cl := c.defineClass("MutationObserver", nil, func(call *js.Call, this *js.Object) (*js.Object, error) {
		fn, ok := assertFunction(call.Arg(0))
		if !ok {
			return nil, js.TypeError("Failed to construct 'MutationObserver': parameter 1 is not of type 'MutationCallback'.")
		}
		mos[this] = &mutationObserver{ctx: c, obj: this, callback: fn}
		return nil, nil
	})
	get := func(this js.Value) *mutationObserver {
		o, _ := asObj(this)
		mo := mos[o]
		if mo == nil {
			c.throwType("Illegal invocation")
		}
		return mo
	}
	cl.method("observe", func(call *js.Call) (js.Value, error) {
		mo := get(call.This())
		target := c.nodeArg(call.Arg(0))
		if target == nil {
			return js.Undefined, js.TypeError("Failed to execute 'observe' on 'MutationObserver': parameter 1 is not of type 'Node'.")
		}
		var opts observerOptions
		o, _ := asObj(call.Arg(1))
		has := func(k string) bool { return o != nil && !jsGet(o, k).IsUndefined() && !jsGet(o, k).IsUndefined() }
		b := func(k string) bool { return has(k) && jsGet(o, k).Truthy() }
		opts.childList, opts.subtree = b("childList"), b("subtree")
		opts.attributes, opts.characterData = b("attributes"), b("characterData")
		opts.attributeOldValue, opts.characterDataOldValue = b("attributeOldValue"), b("characterDataOldValue")
		if has("attributeFilter") {
			var f []string
			_ = exportTo(jsGet(o, "attributeFilter"), &f)
			if f == nil {
				f = []string{}
			}
			opts.attributeFilter = f
			if !has("attributes") {
				opts.attributes = true
			}
		}
		if (opts.attributeOldValue) && !has("attributes") {
			opts.attributes = true
		}
		if opts.characterDataOldValue && !has("characterData") {
			opts.characterData = true
		}
		if !opts.childList && !opts.attributes && !opts.characterData {
			return js.Undefined, js.TypeError("Failed to execute 'observe' on 'MutationObserver': The options object must set at least one of 'attributes', 'characterData', or 'childList' to true.")
		}
		for i := range mo.regs {
			if mo.regs[i].target == target {
				mo.regs[i].opts = opts
				return js.Undefined, nil
			}
		}
		mo.regs = append(mo.regs, mutationRegistration{target: target, opts: opts})
		registered := false
		for _, x := range c.page.mutationObservers {
			if x == mo {
				registered = true
			}
		}
		if !registered {
			c.page.mutationObservers = append(c.page.mutationObservers, mo)
		}
		return js.Undefined, nil
	})
	cl.method("disconnect", func(call *js.Call) (js.Value, error) {
		mo := get(call.This())
		mo.regs = nil
		mo.records = nil
		for i, x := range c.page.mutationObservers {
			if x == mo {
				c.page.mutationObservers = append(c.page.mutationObservers[:i:i], c.page.mutationObservers[i+1:]...)
				break
			}
		}
		return js.Undefined, nil
	})
	cl.method("takeRecords", func(call *js.Call) (js.Value, error) {
		mo := get(call.This())
		v := c.recordsToJS(mo.records)
		mo.records = nil
		return v, nil
	})
	_ = c.window().Set("WebKitMutationObserver", cl.ctor.Value())
}

// ---------------------------------------------------------------------------
// Mutation primitives

func (c *Context) isFragment(n *html.Node) bool { return n.Type == html.DocumentNode && c.fragments[n] }

func (c *Context) isDocument(n *html.Node) bool {
	return n.Type == html.DocumentNode && !c.fragments[n]
}

// validateInsert implements the pre-insertion validity checks.
func (c *Context) validateInsert(parent, node, ref *html.Node) {
	c.checkInsertion(parent, node, ref, nil)
}

// validateReplace implements the replace validity checks (node replacing
// child).
func (c *Context) validateReplace(parent, node, child *html.Node) {
	c.checkInsertion(parent, node, nil, child)
}

// validateReplaceAll checks node can replace all of parent's children.
func (c *Context) validateReplaceAll(parent, node *html.Node) {
	if c.isDocument(parent) {
		// Validate against an empty document.
		first, last := parent.FirstChild, parent.LastChild
		parent.FirstChild, parent.LastChild = nil, nil
		defer func() { parent.FirstChild, parent.LastChild = first, last }()
	}
	c.validateInsert(parent, node, nil)
}

func (c *Context) checkInsertion(parent, node, ref, replaced *html.Node) {
	hre := func(msg string) { c.throwDOM("HierarchyRequestError", msg) }
	if !(parent.Type == html.DocumentNode || parent.Type == html.ElementNode) {
		hre("This node type does not support this method.")
	}
	if c.hostIncludingContains(node, parent) {
		hre("The new child element contains the parent.")
	}
	if replaced != nil && replaced.Parent != parent {
		c.throwDOM("NotFoundError", "The node to be replaced is not a child of this node.")
	}
	if ref != nil && ref.Parent != parent {
		c.throwDOM("NotFoundError", "The node before which the new node is to be inserted is not a child of this node.")
	}
	if c.isDocument(node) {
		hre("Nodes of type '#document' may not be inserted inside nodes of type '" + nodeName(parent) + "'.")
	}
	if !c.isDocument(parent) {
		if node.Type == html.DoctypeNode {
			hre("Nodes of type 'DocumentType' may not be inserted inside nodes of type '" + nodeName(parent) + "'.")
		}
		return
	}
	if node.Type == html.TextNode {
		hre("Nodes of type '#text' may not be inserted inside nodes of type '#document'.")
	}
	// The position the node goes to: before ref, or where replaced is.
	at := ref
	if replaced != nil {
		at = replaced
	}
	hasElement := false
	hasDoctype := false
	for ch := parent.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch == replaced || ch == node {
			continue
		}
		switch ch.Type {
		case html.ElementNode:
			hasElement = true
		case html.DoctypeNode:
			hasDoctype = true
		}
	}
	doctypeAfter := func() bool {
		if at == nil {
			return false
		}
		start := at
		if replaced != nil {
			start = at.NextSibling
		}
		for ch := start; ch != nil; ch = ch.NextSibling {
			if ch.Type == html.DoctypeNode && ch != node {
				return true
			}
		}
		return false
	}
	elementBefore := func() bool {
		if at == nil {
			return hasElement
		}
		for ch := at.PrevSibling; ch != nil; ch = ch.PrevSibling {
			if ch.Type == html.ElementNode && ch != node {
				return true
			}
		}
		return false
	}
	checkElement := func() {
		if hasElement {
			hre("Only one element on document allowed.")
		}
		if replaced == nil && ref != nil && ref.Type == html.DoctypeNode {
			hre("The element cannot be inserted before the doctype.")
		}
		if doctypeAfter() {
			hre("The element cannot be inserted before the doctype.")
		}
	}
	switch {
	case c.isFragment(node):
		elements := 0
		for ch := node.FirstChild; ch != nil; ch = ch.NextSibling {
			switch ch.Type {
			case html.ElementNode:
				elements++
			case html.TextNode:
				hre("Nodes of type '#text' may not be inserted inside nodes of type '#document'.")
			}
		}
		if elements > 1 {
			hre("Only one element on document allowed.")
		}
		if elements == 1 {
			checkElement()
		}
	case node.Type == html.ElementNode:
		checkElement()
	case node.Type == html.DoctypeNode:
		if hasDoctype {
			hre("Only one doctype on document allowed.")
		}
		if elementBefore() {
			hre("The doctype must come before the document element.")
		}
	}
}

// insertBefore inserts node (or a fragment's children) into parent before ref.
func (c *Context) insertBefore(parent, node, ref *html.Node) {
	c.validateInsert(parent, node, ref)
	defer c.moveFromOtherRealm(node)() // another realm's node leaves its tree there (membrane.go)
	if ref == node {
		ref = node.NextSibling
	}
	var nodes []*html.Node
	if c.isFragment(node) {
		nodes = childNodes(node)
		if len(nodes) > 0 {
			// A shadow root can be connected: its children are removed
			// from the document first.
			connected := c.connectedAnywhere(node)
			for _, n := range nodes {
				c.rangesOnRemove(n) // live ranges (range.go)
				node.RemoveChild(n)
			}
			// This record ignores the suppress observers flag (DOM "insert").
			saved := c.suppressObservers
			c.suppressObservers = 0
			c.queueMutation(mutationRecord{typ: "childList", target: node, removed: nodes})
			c.suppressObservers = saved
			if connected {
				for _, n := range nodes {
					c.disconnectedCallbacks(n)
				}
			}
			c.rangesOnInsert(parent, ref, len(nodes)) // live ranges (range.go)
		}
	} else {
		c.rangesOnInsert(parent, ref, 1) // live ranges: before the node leaves its parent (range.go)
		if node.Parent != nil {
			// A node moved within its document is removed and inserted, as
			// in Chrome: disconnectedCallback then connectedCallback, and its
			// frames load again (ParentNode.moveBefore keeps it connected).
			c.removeNode(node)
		}
		nodes = []*html.Node{node}
	}
	if len(nodes) == 0 {
		return
	}
	var prev *html.Node
	if ref != nil {
		prev = ref.PrevSibling
	} else {
		prev = parent.LastChild
	}
	doc := c.docForInsert(parent)
	for _, n := range nodes {
		c.adopt(n, doc)
		parent.InsertBefore(n, ref)
	}
	c.queueMutation(mutationRecord{typ: "childList", target: parent, added: nodes, prev: prev, next: ref})
	c.afterInsert(nodes)
}

func (c *Context) appendChild(parent, node *html.Node) { c.insertBefore(parent, node, nil) }

func (c *Context) afterInsert(nodes []*html.Node) {
	for _, n := range nodes {
		if !c.connectedAnywhere(n) {
			continue
		}
		c.connectedCallbacks(n)
		if !c.isConnected(n) {
			continue
		}
		c.framesConnected(n) // iframes get browsing contexts (frames.go)
		c.cssInserted(n)     // style load events, stylesheet links (css_hooks.go)
		var scripts []*html.Node
		if isScriptElement(n) {
			scripts = append(scripts, n)
		} else if isTag(n, "link") {
			c.linkConnected(n)
		} else if isTag(n, "meta") {
			c.metaConnected(n)
		}
		walkDescendants(n, func(d *html.Node) bool {
			if isScriptElement(d) {
				scripts = append(scripts, d)
			} else if isTag(d, "link") {
				c.linkConnected(d)
			} else if isTag(d, "meta") {
				c.metaConnected(d)
			}
			return true
		})
		for _, s := range scripts {
			c.scriptConnected(s)
		}
	}
	if len(nodes) > 0 && nodes[0].Parent != nil && isScriptElement(nodes[0].Parent) {
		c.scriptChildrenChanged(nodes[0].Parent)
	}
}

// removeNode detaches node from its parent.
func (c *Context) removeNode(node *html.Node) {
	parent := node.Parent
	if parent == nil {
		return
	}
	prev, next := node.PrevSibling, node.NextSibling
	connected := c.connectedAnywhere(node)
	doc := c.ownerDocument(parent)
	c.rangesOnRemove(node) // live ranges (range.go)
	parent.RemoveChild(node)
	if len(c.parserForm) > 0 {
		c.parserFormRemoved(node) // (forms.go)
	}
	if doc != c.doc {
		c.nodeDocs[node] = doc
	}
	if c.focused != nil && containsNode(node, c.focused) {
		c.focused = nil
	}
	c.queueMutation(mutationRecord{typ: "childList", target: parent, removed: []*html.Node{node}, prev: prev, next: next})
	if connected {
		c.disconnectedCallbacks(node)
		c.framesDisconnected(node)
		c.cssRemoved(node) // stylesheet links (css_link.go)
	}
}

// replaceChildren removes all children of parent and inserts nodes.
func (c *Context) replaceChildren(parent *html.Node, nodes []*html.Node) {
	removed := childNodes(parent)
	wasConnected := len(removed) > 0 && c.connectedAnywhere(parent)
	oldDoc := c.ownerDocument(parent)
	for _, n := range removed {
		c.rangesOnRemove(n) // live ranges (range.go)
		parent.RemoveChild(n)
		if len(c.parserForm) > 0 {
			c.parserFormRemoved(n) // (forms.go)
		}
		if oldDoc != c.doc {
			c.nodeDocs[n] = oldDoc
		}
	}
	if wasConnected {
		for _, n := range removed {
			c.disconnectedCallbacks(n)
			c.framesDisconnected(n)
		}
		c.cssRemoved(parent) // stylesheet links (css_link.go)
	}
	if c.focused != nil && c.focused != parent && containsNode(parent, c.focused) {
		c.focused = nil
	}
	var added []*html.Node
	for _, n := range nodes {
		if c.isFragment(n) {
			for _, ch := range childNodes(n) {
				c.rangesOnRemove(ch) // live ranges (range.go)
				n.RemoveChild(ch)
				added = append(added, ch)
			}
			c.childrenChanged(n)
			continue
		}
		c.rangesOnRemove(n)
		if n.Parent != nil {
			c.childrenChanged(n.Parent)
		}
		detach(n)
		added = append(added, n)
	}
	doc := c.docForInsert(parent)
	for _, n := range added {
		c.adopt(n, doc)
		parent.AppendChild(n)
	}
	if len(removed) > 0 || len(added) > 0 {
		c.queueMutation(mutationRecord{typ: "childList", target: parent, added: added, removed: removed})
	}
	c.afterInsert(added)
}

func (c *Context) setAttribute(n *html.Node, name, val string) {
	old, had := getAttr(n, name)
	setAttrRaw(n, name, val)
	rec := mutationRecord{typ: "attributes", target: n, attrName: name}
	if had {
		rec.oldValue = &old
	}
	c.queueMutation(rec)
	c.attributeChanged(n, name, old, had, &val)
	c.attrElementChanged(n, name) // popover.go
	c.frameAttrChanged(n, name)
	c.eventAttrChanged(n, name) // js_events.go
	c.cssAttrChanged(n, name)
	if isScriptElement(n) {
		c.scriptAttrChanged(n, name, had)
	}
}

func (c *Context) removeAttribute(n *html.Node, name string) {
	old, had := getAttr(n, name)
	if !had {
		return
	}
	removeAttrRaw(n, name)
	if o := c.attrNodes[attrKey{n, name}]; o != nil {
		c.detachAttr(n, name, o, old) // the Attr keeps its last value
	}
	c.queueMutation(mutationRecord{typ: "attributes", target: n, attrName: name, oldValue: &old})
	c.attributeChanged(n, name, old, had, nil)
	c.attrElementChanged(n, name) // popover.go
	c.frameAttrChanged(n, name)
	c.eventAttrChanged(n, name) // js_events.go
	c.cssAttrChanged(n, name)
}

func (c *Context) setData(n *html.Node, data string) {
	old := n.Data
	n.Data = data
	c.rangesOnSetData(n, old, data) // live ranges (range.go)
	c.queueMutation(mutationRecord{typ: "characterData", target: n, oldValue: &old})
}

func (c *Context) isConnected(n *html.Node) bool {
	r := rootOf(n)
	for r != nil {
		if r == c.doc {
			return true
		}
		host := c.shadowHosts[r]
		if host == nil {
			return false
		}
		r = rootOf(host)
	}
	return false
}

// inAnyDocument reports whether n is connected in the DOM's sense: its
// shadow-including root is a document, this context's or one without a
// browsing context (createHTMLDocument, DOMParser). isConnected is for
// this context's document only.
func (c *Context) inAnyDocument(n *html.Node) bool {
	r := rootOf(n)
	for r != nil {
		if r.Type == html.DocumentNode && !c.fragments[r] {
			return true
		}
		host := c.shadowHosts[r]
		if host == nil {
			return false
		}
		r = rootOf(host)
	}
	return false
}

// SetMutationHook registers a callback for every DOM change.
func (c *Context) SetMutationHook(h MutationHook) { c.mutationHook = h }

// replaceChild implements the DOM "replace" algorithm for valid input:
// child is replaced by node with one combined mutation record.
func (c *Context) replaceChild(parent, node, child *html.Node) {
	ref := child.NextSibling
	if ref == node {
		ref = node.NextSibling
	}
	prev := child.PrevSibling // captured before node moves (DOM "replace" step)
	if node.Parent != nil && !c.isFragment(node) {
		c.removeNode(node) // its own record, at its old parent
	}
	var added []*html.Node
	if c.isFragment(node) {
		added = childNodes(node)
	} else {
		added = []*html.Node{node}
	}
	c.suppressObservers++
	func() {
		defer func() { c.suppressObservers-- }()
		c.removeNode(child)
		c.insertBefore(parent, node, ref)
	}()
	c.notifyObservers(mutationRecord{typ: "childList", target: parent, added: added, removed: []*html.Node{child}, prev: prev, next: ref})
}
