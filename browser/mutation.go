package browser

import (
	"slices"

	"github.com/adrianliechti/scout/html"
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

// Base URLs and referrer policies are read by almost every request.
// Inspect a changed subtree once and carry unaffected caches forward.
func (c *Context) trackRequestMetadata(rec *mutationRecord) {
	base := c.baseCache != nil && c.baseCacheVer == c.treeVersion-1
	if !base && !c.refPolicy.ok {
		return
	}
	check := func(n *html.Node) bool {
		if base && isTag(n, "base") {
			base = false
		}
		if c.refPolicy.ok && isTag(n, "meta") {
			c.refPolicy.ok = false
		}
		return !base && !c.refPolicy.ok
	}
	switch rec.typ {
	case "attributes":
		check(rec.target)
	case "childList":
		for _, nodes := range [...][]*html.Node{rec.added, rec.removed} {
			for _, n := range nodes {
				if n.Type == html.ElementNode && (check(n) || n.FirstChild != nil && findFirst(n, check) != nil) {
					return
				}
			}
		}
	}
	if base {
		c.baseCacheVer = c.treeVersion
	}
}

func (c *Context) queueMutation(rec mutationRecord) {
	c.mutationVersion++
	c.treeVersion++ // DOM changes only (mutationVersion also counts form state)
	c.trackRequestMetadata(&rec)
	if rec.typ == "childList" {
		c.childrenChanged(rec.target)
	}
	c.indexIDs(&rec) // (dom.go)
	if len(rec.removed) > 0 {
		c.statesRemoved(&rec)
	}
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
	if c.ce.face.some() {
		c.faceRefresh()
	}
	c.slotMutation(&rec) // slotchange (slotchange.go)
	if c.mutationHook != nil {
		c.mutationHook(MutationInfo{Type: rec.typ, Target: rec.target, Added: rec.added, Removed: rec.removed, Prev: rec.prev, AttrName: rec.attrName})
	}
	if c.suppressObservers > 0 {
		return // the caller queues one combined record (replaceChild)
	}
	if c.cookiePrompt != nil {
		c.MainWorld().cookieMutation(&rec)
	}
	c.notifyObservers(rec)
}

// statesRemoved moves the mouse's hover and press from a removed element to
// the one it was in, until the mouse moves or releases, as Chrome does
// (no click follows then), and forgets a removed :target and the scroll
// positions of what is removed. The states the styles were computed with
// are then those of what is left of the chain (cssStatesChanged).
func (c *Context) statesRemoved(rec *mutationRecord) {
	gone := func(n *html.Node) bool {
		for n != nil {
			if slices.Contains(rec.removed, n) {
				return true
			}
			if n.Parent != nil {
				n = n.Parent
			} else {
				n = c.shadowHosts.get(n)
			}
		}
		return false
	}
	up := rec.target
	if host := c.shadowHosts.get(up); host != nil {
		up = host
	}
	if up.Type != html.ElementNode {
		up = nil
	}
	if gone(c.hovered) {
		c.hovered, c.mouse.hoverLost = up, true
	}
	if gone(c.pressed) {
		c.pressed, c.mouse.pressLost = up, true
	}
	if gone(c.target) {
		c.target = nil
	}
	c.scrollsRemoved(gone)
	if c.css != nil {
		k := &c.css.cacheKey
		for _, n := range [...]**html.Node{&k.hovered, &k.pressed, &k.focused, &k.t} {
			if gone(*n) {
				*n = up
			}
		}
	}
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

// ---------------------------------------------------------------------------
// Mutation primitives

func (c *Context) isFragment(n *html.Node) bool {
	return n.Type == html.DocumentNode && c.fragments.get(n)
}

func (c *Context) isDocument(n *html.Node) bool {
	return n.Type == html.DocumentNode && !c.fragments.get(n)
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
	moving := node.Parent != nil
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
		if moving {
			c.recheckInsertion(parent, node, ref)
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

// Removing a subtree can run blur and iframe unload handlers. They can
// move the parent, the reference child or the node being inserted, even
// across documents. Check the live tree before linking it back together.
func (c *Context) recheckInsertion(parent, node, ref *html.Node) {
	c.validateInsert(parent, node, ref)
	if node.Parent != nil {
		c.throwDOM("HierarchyRequestError", "The new child was reattached during removal.")
	}
}

func (c *Context) appendChild(parent, node *html.Node) { c.insertBefore(parent, node, nil) }

func (c *Context) afterInsert(nodes []*html.Node) {
	for _, n := range nodes {
		if isTag(n, "details") {
			c.detailsGroup(n, false)
		}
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
		if hasAttr(n, "autofocus") {
			c.autofocusInserted(n)
		}
		if isScriptElement(n) {
			scripts = append(scripts, n)
		} else if isTag(n, "meta") {
			c.metaConnected(n)
		}
		walkDescendants(n, func(d *html.Node) bool {
			if isScriptElement(d) {
				scripts = append(scripts, d)
			} else if isTag(d, "meta") {
				c.metaConnected(d)
			} else if isTag(d, "details") {
				c.detailsGroup(d, false)
			}
			if hasAttr(d, "autofocus") {
				c.autofocusInserted(d)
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

// removeNode detaches node from its parent. It reports false when a script,
// told that the node loses the focus, did so or moved it.
func (c *Context) removeNode(node *html.Node) bool {
	parent := node.Parent
	if parent == nil {
		return true
	}
	if c.focused != nil {
		if c.focusRemoving(node); node.Parent != parent {
			return false
		}
	}
	c.disconnectFrames(node, false)
	if node.Parent != parent {
		return false
	}
	prev, next := node.PrevSibling, node.NextSibling
	connected := c.connectedAnywhere(node)
	doc := c.ownerDocument(parent)
	c.rangesOnRemove(node) // live ranges (range.go)
	parent.RemoveChild(node)
	if connected {
		c.cssRemoved(node)
	}
	if c.parserForm.some() {
		c.parserFormRemoved(node) // (forms.go)
	}
	if doc != c.doc {
		c.nodeDocs.set(node, doc)
	}
	c.focusRemoved(node, parent, next)
	c.queueMutation(mutationRecord{typ: "childList", target: parent, removed: []*html.Node{node}, prev: prev, next: next})
	if connected {
		c.disconnectedCallbacks(node)
		if len(c.sel.topLayer)+len(c.sel.openDialogs) > 0 {
			c.topLayerRemoved()
		}
	}
	return true
}

// replacementNodes runs after the old children have been removed. If a
// handler invalidates the insertion, observers and layout still need to
// see the removal.
func (c *Context) replacementNodes(parent, live *html.Node, removed []*html.Node) []*html.Node {
	checked := false
	defer func() {
		if !checked && len(removed) > 0 {
			c.queueMutation(mutationRecord{typ: "childList", target: parent, removed: removed})
		}
	}()
	if live.Parent != nil {
		c.removeNode(live)
	}
	c.recheckInsertion(parent, live, nil)
	checked = true
	if !c.isFragment(live) {
		return []*html.Node{live}
	}
	nodes := childNodes(live)
	for _, n := range nodes {
		c.rangesOnRemove(n)
		live.RemoveChild(n)
	}
	if len(nodes) > 0 {
		c.queueMutation(mutationRecord{typ: "childList", target: live, removed: nodes})
	}
	return nodes
}

// replaceChildren replaces a subtree with freshly constructed nodes.
func (c *Context) replaceChildren(parent *html.Node, nodes []*html.Node) {
	c.replaceAll(parent, nodes, nil)
}

// ParentNode.replaceChildren can supply a live node or fragment. Other
// callers (such as innerHTML) supply a list of new nodes.
func (c *Context) replaceAll(parent *html.Node, nodes []*html.Node, live *html.Node) {
	if c.focused != nil && c.focused != parent {
		if f := c.focused; containsNode(parent, f) {
			c.focusRemoving(f)
		}
	}
	// Unload callbacks can change this list. Snapshot it afterwards.
	c.disconnectFrames(parent, true)
	removed := childNodes(parent)
	wasConnected := len(removed) > 0 && c.connectedAnywhere(parent)
	oldDoc := c.ownerDocument(parent)
	for _, n := range removed {
		c.rangesOnRemove(n) // live ranges (range.go)
		parent.RemoveChild(n)
		if c.parserForm.some() {
			c.parserFormRemoved(n) // (forms.go)
		}
		if oldDoc != c.doc {
			c.nodeDocs.set(n, oldDoc)
		}
	}
	if wasConnected {
		c.cssRemoved(removed...)
		for _, n := range removed {
			c.disconnectedCallbacks(n)
		}
		if len(c.sel.topLayer)+len(c.sel.openDialogs) > 0 {
			c.topLayerRemoved()
		}
	}
	for _, n := range removed {
		c.focusRemoved(n, parent, nil)
	}
	added := nodes
	if live != nil {
		added = c.replacementNodes(parent, live, removed)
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
	if o := c.attrNodes.get(n)[name]; o != nil {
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
		host := c.shadowHosts.get(r)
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
		if r.Type == html.DocumentNode && !c.fragments.get(r) {
			return true
		}
		host := c.shadowHosts.get(r)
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
		if child != node {
			c.validateReplace(parent, node, child)
		}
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
