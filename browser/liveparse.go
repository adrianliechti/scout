package browser

import (
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/htmlparse"
)

// liveParser runs the incremental HTML parser (internal/htmlparse) on input
// that arrives in chunks, mirroring the parser's tree into the live DOM as
// it goes: the parser of a document's source (scripts.go load), the
// script-created parser of document.open() and the HTML streaming methods.
// The parser builds its own tree; every mutation it makes there is repeated
// on the DOM node mapped to each parser node, through the DOM's mutation
// machinery (mutation records, custom element reactions, script and style
// hooks). Character data is coalesced per pump, like the spec's pending
// text.
type liveParser struct {
	c        *Context
	ps       *htmlparse.Parser
	doc      *html.Node                // the document the nodes belong to
	real     map[*html.Node]*html.Node // parser node -> DOM node
	content  map[*html.Node]*html.Node // parser template -> its declarative shadow root
	merged   map[*html.Node]bool       // parser Text nodes merged into an existing DOM Text node
	rootRef  *html.Node                // top-level nodes go before this DOM node (streaming)
	fragment bool                      // a fragment parser (streaming): no synchronous custom elements
	scripts  bool                      // scripts run (else they're marked already started)
	dsd      bool                      // declarative shadow roots

	// filter, when set, decides as each element or comment is first
	// inserted (the streaming methods' sanitizer): 0 keep, 1 drop (with its
	// subtree), 2 replace with its children.
	filter  func(r *html.Node) int
	seen    map[*html.Node]bool
	seenDSD map[*html.Node]bool
	dropped map[*html.Node]bool
	slots   map[*html.Node]liveSlot // parser node replaced with its children: where they go
	refGone bool                    // the reference node left the target: nothing more goes in

	text        liveText
	scriptDepth int
	sp          *parserState // receives the blocking and deferred scripts
	blocking    *scriptRun   // the pending parsing-blocking script
	stopped     bool

	main    bool         // the parser of the document's source (scripts.go load)
	pos     sourceCursor // its source positions of inline scripts and handlers
	onDone  func()       // called once the input is parsed and nothing is pending
	writing int          // >0 while document.write() feeds markup
	waiting bool         // the pending parsing-blocking script is downloading
	// sheetWait: the parser inserted a style sheet in the body, which it is
	// to wait for (cssPauseParser)
	sheetWait bool
	yields    bool // it goes on from another task after the pending script
	waitGen   int  // counts the waits: a stale wake-up is ignored
	posted    bool // a task resumes the parser

	// inputs counts the writes to the input; specInputs is its value when
	// the speculative parser last ran (specced), over the same input when
	// they are equal (speculate.go).
	inputs, specInputs int
	specced            bool
}

type liveSlot struct{ parent, ref *html.Node }

// liveText is character data not yet put into the DOM.
type liveText struct {
	n          *html.Node // the DOM Text node
	parent     *html.Node // for a new node: where it goes
	ref        *html.Node
	parserNode *html.Node
	from       int // first byte of parserNode.Data still to commit
}

func newLiveParser(c *Context, doc *html.Node) *liveParser {
	return &liveParser{c: c, doc: doc, real: map[*html.Node]*html.Node{}, scripts: true, dsd: true, sp: &parserState{}}
}

func (lp *liveParser) hooks() *htmlparse.Hooks {
	return &htmlparse.Hooks{
		Insert:     lp.onInsert,
		Remove:     lp.onRemove,
		AppendText: lp.onAppendText,
		FlushText:  lp.flushText,
		AddAttrs:   lp.onAddAttrs,
		FormAssociate: func(n, form *html.Node) {
			lp.c.parserAssociate(lp.node(n, nil), lp.node(form, nil))
		},
		ShouldYield: func() bool { return lp.c.page.tasks.hasInput.Load() },
	}
}

// node returns the DOM node for parser node n, creating it first; into is
// the DOM node it is about to be inserted into, if known.
func (lp *liveParser) node(n, into *html.Node) *html.Node {
	r, _ := lp.nodeFresh(n, into)
	return r
}

// nodeFresh is node, also reporting whether the node was created now.
func (lp *liveParser) nodeFresh(n, into *html.Node) (*html.Node, bool) {
	if r := lp.real[n]; r != nil {
		return r, false
	}
	c := lp.c
	r := &html.Node{Type: n.Type, Data: n.Data, DataAtom: n.DataAtom, Namespace: n.Namespace}
	if len(n.Attr) > 0 {
		r.Attr = append([]html.Attribute(nil), n.Attr...)
		c.noteEventAttrs(r.Attr)
	}
	c.createdIn(lp.doc, r)
	if r.Type == html.RawNode {
		c.piTarget.set(r, r.Namespace)
		r.Namespace = ""
	}
	if r.Type == html.ElementNode {
		if inert := into != nil && c.inertNode(into); lp.fragment || inert {
			// No synchronous custom elements: defined ones get upgrade
			// reactions, except in template contents, whose document has
			// no registry.
			if is, ok := getAttr(r, "is"); ok && r.Namespace == "" {
				c.ceInit()
				c.ce.isValues.set(r, is)
			}
			if !inert {
				c.elementsCreatedAsync([]*html.Node{r})
			} else if validCustomElementName(r.Data) && r.Namespace == "" {
				c.customState.set(r, "undefined")
			}
		} else {
			r = c.parserCreateElement(r)
		}
		if isTag(r, "details") && hasAttr(r, "open") {
			c.detailsToggle(r, true)
		}
		if isTag(r, "template") && c.templateContent.get(r) == nil {
			c.setTemplateContent(r, c.newTemplateContent(r))
		}
		if !lp.fragment && isTag(r, "link", "style") {
			c.parserLinks.set(r, true)
		}
		if isScriptElement(r) {
			c.parserScripts.set(r, true)
			c.nonAsync.set(r, true)
			if !lp.scripts {
				c.startedScripts.set(r, true)
			}
		}
		if lp.main && lp.writing == 0 {
			lp.noteSource(r)
		}
	}
	lp.real[n] = r
	return r, true
}

// Inline code starts just after its opening tag. Capture the position
// as the real parser reaches it, including in malformed markup. Generated
// elements and scripts produced by document.write have no source tag.
func (lp *liveParser) noteSource(n *html.Node) {
	inline := isTag(n, "script") && !hasAttr(n, "src")
	handler := false
	for i := range n.Attr {
		a := &n.Attr[i]
		if a.Namespace == "" && len(a.Key) > 2 && strings.HasPrefix(a.Key, "on") {
			handler = true
			break
		}
	}
	if !inline && !handler {
		return
	}
	end, ok := lp.ps.SourceTagEnd()
	if !ok {
		return
	}
	position := lp.pos.at(end)
	if inline {
		lp.c.scriptPos.set(n, position)
	}
	if handler {
		lp.c.handlerPos.set(n, position)
	}
}

// container returns the DOM node the children of parser node n go into.
func (lp *liveParser) container(n *html.Node) *html.Node {
	if root := lp.content[n]; root != nil {
		return root
	}
	if sl, ok := lp.slots[n]; ok {
		return sl.parent
	}
	r := lp.node(n, nil)
	if isTag(r, "template") {
		if f := lp.c.templateContent.get(r); f != nil {
			return f
		}
	}
	return r
}

// Where refIn says a node goes.
const (
	refOK   = iota
	refDrop // the node is dropped
	refLost // the stream's reference node left its target: the stream errors
)

// refIn returns the DOM node to insert before in DOM parent rp, the
// container of parser node parent, for parser reference node ref (nil:
// append).
func (lp *liveParser) refIn(parent, rp, ref *html.Node) (*html.Node, int) {
	if lp.fragment && lp.rootRef != nil && rp == lp.real[lp.ps.Root()] && lp.rootRef.Parent != rp {
		return nil, refLost
	}
	if ref != nil {
		if r := lp.real[ref]; r != nil && r.Parent == rp {
			return r, refOK
		}
		if lp.fragment {
			return nil, refDrop
		}
		return nil, refOK
	}
	if sl, has := lp.slots[parent]; has {
		if sl.ref != nil && sl.ref.Parent != rp {
			return nil, refDrop
		}
		return sl.ref, refOK
	}
	if lp.fragment && parent == lp.ps.Root() {
		return lp.rootRef, refOK
	}
	return nil, refOK
}

func (lp *liveParser) onInsert(parent, n, ref *html.Node) {
	if lp.stopped {
		return
	}
	c := lp.c
	if n.Type == html.TextNode {
		lp.flushText()
		rp := lp.container(parent)
		rref, st := lp.refIn(parent, rp, ref)
		if st != refOK {
			if st == refLost {
				lp.refLost()
			}
			lp.real[n] = lp.node(n, rp)
			return
		}
		prev := rp.LastChild
		if rref != nil {
			prev = rref.PrevSibling
		}
		if prev != nil && prev.Type == html.TextNode {
			// Characters go into an adjacent Text node.
			lp.real[n] = prev
			if lp.merged == nil {
				lp.merged = make(map[*html.Node]bool)
			}
			lp.merged[n] = true
			lp.text = liveText{n: prev, parserNode: n}
			return
		}
		t := lp.node(n, rp)
		t.Data = ""
		lp.text = liveText{n: t, parent: rp, ref: rref, parserNode: n}
		return
	}
	lp.flushText()
	rp := lp.container(parent)
	rref, st := lp.refIn(parent, rp, ref)
	r, fresh := lp.nodeFresh(n, rp)
	if st != refOK {
		if st == refLost {
			lp.refLost()
		}
		return
	}
	if lp.dropped[n] {
		return
	}
	if lp.filter != nil && !lp.seen[n] && (r.Type == html.ElementNode || r.Type == html.CommentNode) {
		if lp.seen == nil {
			lp.seen = make(map[*html.Node]bool)
			lp.dropped = make(map[*html.Node]bool)
			lp.slots = make(map[*html.Node]liveSlot)
		}
		lp.seen[n] = true
		switch lp.filter(r) {
		case 1:
			lp.dropped[n] = true
			return
		case 2:
			if isTag(r, "template") {
				// A template's children are its content: nothing to hoist.
				lp.dropped[n] = true
			} else {
				lp.slots[n] = liveSlot{rp, rref}
			}
			return
		}
	}
	if _, ok := lp.slots[n]; ok {
		return
	}
	if lp.dsd && isTag(r, "template") && !lp.seenDSD[n] {
		if lp.seenDSD == nil {
			lp.seenDSD = make(map[*html.Node]bool)
		}
		lp.seenDSD[n] = true
		if lp.attachDSD(parent, n, r) {
			return
		}
	}
	if c.isDocument(rp) && !docAccepts(rp, r) {
		return // script left the document a child the node can't join
	}
	if r.Parent != nil {
		if fresh && !lp.fragment && !c.isDocument(rp) {
			// A callback (a custom element's constructor or reactions)
			// already gave the new element a parent: the parser leaves it
			// there (whatwg/html#12494). The <html> element is appended to
			// the document all the same.
			return
		}
		c.removeNode(r)
	}
	if r.Parent != nil || rref != nil && rref.Parent != rp || c.hostIncludingContains(r, rp) {
		return
	}
	c.ceScope(func() {
		prev := rp.LastChild
		if rref != nil {
			prev = rref.PrevSibling
		}
		rp.InsertBefore(r, rref)
		c.queueMutation(mutationRecord{typ: "childList", target: rp, added: []*html.Node{r}, prev: prev, next: rref})
		c.afterInsert([]*html.Node{r})
	})
}

// attachDSD makes template n a declarative shadow root of parent's DOM
// node, if it can be one; the template itself is not inserted.
func (lp *liveParser) attachDSD(parent, n, r *html.Node) bool {
	mode := strings.ToLower(attr(r, "shadowrootmode"))
	if mode != "open" && mode != "closed" {
		return false
	}
	if _, slot := lp.slots[parent]; slot || (lp.fragment && parent == lp.ps.Root()) {
		return false // the host would be the fragment's root
	}
	host := lp.container(parent)
	if host.Type != html.ElementNode || lp.c.shadowRoots.get(host) != nil {
		return false
	}
	root, msg := lp.c.attachShadowRoot(host, shadowInit{mode: mode,
		delegatesFocus: hasAttr(r, "shadowrootdelegatesfocus"),
		clonable:       hasAttr(r, "shadowrootclonable"),
		serializable:   hasAttr(r, "shadowrootserializable"),
		declarative:    true})
	if msg != "" {
		return false
	}
	if lp.content == nil {
		lp.content = make(map[*html.Node]*html.Node)
	}
	lp.content[n] = root
	return true
}

func (lp *liveParser) onRemove(parent, n *html.Node) {
	if lp.stopped {
		return
	}
	lp.flushText()
	if lp.merged[n] {
		// A parser Text node merged into an existing DOM one moves out
		// as a node of its own.
		delete(lp.merged, n)
		delete(lp.real, n)
		return
	}
	if r := lp.real[n]; r != nil && r.Parent != nil && lp.content[n] == nil {
		lp.c.removeNode(r)
	}
}

func (lp *liveParser) onAppendText(n *html.Node, s string) {
	if lp.stopped {
		return
	}
	// The parser already accumulated this run in n.Data.
	if lp.text.parserNode == n {
		return
	}
	lp.flushText()
	r := lp.real[n]
	if r == nil {
		return
	}
	lp.text = liveText{n: r, from: len(n.Data) - len(s), parserNode: n}
}

func (lp *liveParser) onAddAttrs(n *html.Node, attrs []html.Attribute) {
	if lp.stopped {
		return
	}
	lp.flushText()
	r := lp.real[n]
	if r == nil {
		return
	}
	for _, a := range attrs {
		if _, ok := getAttr(r, a.Key); !ok {
			lp.c.setAttribute(r, a.Key, a.Val)
		}
	}
}

// flushText puts pending character data into the DOM.
func (lp *liveParser) flushText() {
	if lp.text.n == nil {
		return
	}
	t := lp.text
	lp.text = liveText{}
	c := lp.c
	data := t.parserNode.Data[t.from:]
	if t.parent == nil {
		if data != "" {
			c.setData(t.n, t.n.Data+data)
		}
		return
	}
	if t.ref != nil && t.ref.Parent != t.parent {
		lp.refLost()
		return
	}
	t.n.Data = data
	c.ceScope(func() {
		prev := t.parent.LastChild
		if t.ref != nil {
			prev = t.ref.PrevSibling
		}
		t.parent.InsertBefore(t.n, t.ref)
		if isTag(t.parent, "style") {
			c.cssStyleImports(t.parent, data)
		}
		c.queueMutation(mutationRecord{typ: "childList", target: t.parent, added: []*html.Node{t.n}, prev: prev, next: t.ref})
		c.afterInsert([]*html.Node{t.n})
	})
}

// write feeds markup: at the insertion point of the running script, else
// at the end.
func (lp *liveParser) write(markup string) {
	lp.writing++
	defer func() { lp.writing-- }()
	lp.inputs++
	lp.ps.Insert(markup)
	lp.run()
}

// close ends the input and parses the rest.
func (lp *liveParser) close() {
	lp.ps.Close()
	lp.run()
}

// run parses what the input allows, running scripts at their end tags. It
// returns once the input available is parsed, at the insertion point of a
// nested write, and while the pending parsing-blocking script is not ready
// to run (the parser then resumes from a task once it is).
func (lp *liveParser) run() {
	c := lp.c
	for !lp.stopped && !c.disposed {
		if lp.blocking != nil {
			if lp.scriptDepth > 0 {
				return // a nested write: the outer parser runs it
			}
			if lp.wait() {
				return
			}
			b := lp.blocking
			lp.blocking = nil
			// The script runs with the insertion point just before the
			// next input character.
			lp.ps.EnterScript()
			lp.scriptDepth++
			lp.withParser(func() { c.runBlocking(b) })
			lp.scriptDepth--
			lp.ps.LeaveScript()
			if lp.yields {
				lp.yields = false
				lp.postResume()
				return
			}
			if lp.main && lp.writing == 0 && c.page.yieldScripts() {
				c.page.resumeScripts = lp.resume
				return
			}
			continue
		}
		if lp.sheetWait {
			if lp.scriptDepth > 0 || lp.wait() {
				return // (a nested write: the outer parser waits)
			}
			lp.sheetWait = false
		}
		if lp.main && lp.scriptDepth == 0 && c.page.pendingNav != nil {
			// A navigation replaces the document after this task: parsing
			// goes on only if it doesn't.
			lp.postResume()
			return
		}
		budget := 0
		if lp.main && lp.scriptDepth == 0 && lp.writing == 0 {
			budget = parserBudget
		}
		s, paused := lp.ps.PumpLimit(budget)
		lp.flushText()
		if paused && lp.sheetWait && !lp.stopped {
			continue
		}
		if paused && !lp.stopped {
			if budget != 0 && c.page.tasks.hasInput.Load() && c.page.yieldScripts() {
				c.page.resumeScripts = lp.resume
				return
			}
			if lp.main {
				// the preload scanner reads the rest of a long document
				// ahead, as Chrome's does whatever the parser waits for
				lp.speculate()
			}
			lp.postResume() // the rest of the input from a later task
			return
		}
		if s == nil || lp.stopped {
			return
		}
		lp.runScript(s)
		if budget != 0 && lp.blocking == nil && !lp.stopped && c.page.yieldScripts() {
			c.page.resumeScripts = lp.resume
			return
		}
	}
}

// resume runs the parser and calls onDone once the input has been parsed
// and no script is pending.
func (lp *liveParser) resume() {
	c := lp.c
	if lp.stopped || c.disposed {
		return
	}
	lp.run()
	if lp.onDone != nil && !lp.stopped && !c.disposed && lp.scriptDepth == 0 && lp.blocking == nil && lp.ps.Done() {
		lp.onDone()
	}
}

// parserBudget is how many tokens the parser of a document's source
// parses per task. Between tasks the event loop runs (timers, async
// scripts, mutation observer callbacks), as in browsers, which parse a long
// document in several tasks.
const parserBudget = 1000

// postResume resumes the parser from a task.
func (lp *liveParser) postResume() {
	if lp.posted {
		return
	}
	lp.posted = true
	lp.c.post(func() {
		lp.posted = false
		lp.resume()
	})
}

// wait reports whether the pending parsing-blocking script, or the parser
// after a style sheet in the body, has to wait: for the script's download,
// or for style sheets that block scripts. The event loop
// runs meanwhile, and a task resumes the parser once they arrived.
func (lp *liveParser) wait() bool {
	c := lp.c
	var pending []chan struct{}
	if b := lp.blocking; b != nil && b.fetch != nil {
		select {
		case <-b.fetch.done:
		default:
			pending = append(pending, b.fetch.done)
		}
	}
	if len(pending) == 0 && !c.cssBlocksScripts() {
		return false
	}
	if lp.waiting {
		return true
	}
	if lp.main {
		lp.speculate()
	}
	lp.waiting = true
	lp.waitGen++
	if len(pending) == 0 {
		return true // (cssArrived wakes it)
	}
	gen := lp.waitGen
	p := c.page
	go func() {
		for _, ch := range pending {
			select {
			case <-ch:
			case <-p.closed:
				return
			}
		}
		c.post(func() { lp.wake(gen) })
	}()
	return true
}

// wake resumes a parser still in the wait numbered gen.
func (lp *liveParser) wake(gen int) {
	if !lp.waiting || lp.waitGen != gen {
		return
	}
	lp.waiting = false
	lp.resume()
}

// kick resumes a waiting parser from a task queued now, before the wait's
// own wake-up: the download it waited for has just been processed.
func (lp *liveParser) kick() {
	if !lp.waiting {
		return
	}
	gen := lp.waitGen
	lp.c.post(func() { lp.wake(gen) })
}

// withParser runs fn as the parser: scripts prepared meanwhile report
// blocking and deferred scripts to lp.
func (lp *liveParser) withParser(fn func()) {
	c := lp.c
	prevSp := c.sp
	c.sp = lp.sp
	defer func() { c.sp = prevSp }()
	fn()
}

// runScript prepares the script element whose end tag was just parsed.
func (lp *liveParser) runScript(s *html.Node) {
	c := lp.c
	r := lp.real[s]
	if r == nil || !lp.scripts {
		return
	}
	// Pending microtasks (mutation observers of the nodes parsed so far)
	// run first.
	c.microtaskCheckpoint()
	if lp.stopped || c.disposed {
		return
	}
	lp.ps.EnterScript()
	lp.scriptDepth++
	lp.withParser(func() {
		lp.sp.blocking = nil
		c.prepareScript(r)
		if b := lp.sp.blocking; b != nil {
			lp.sp.blocking = nil
			lp.blocking = b
		}
	})
	lp.scriptDepth--
	lp.ps.LeaveScript()
}

// refLost stops a streaming parser whose reference node left the target.
func (lp *liveParser) refLost() {
	lp.refGone = true
	lp.stopped = true
}

// stop aborts the parser: nothing more is inserted.
func (lp *liveParser) stop() {
	lp.flushText()
	lp.stopped = true
}

// docAccepts reports whether document d can take n as a child: one doctype,
// before any element, and one element.
func docAccepts(d, n *html.Node) bool {
	for ch := d.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch == n {
			continue
		}
		switch {
		case n.Type == html.DoctypeNode && (ch.Type == html.DoctypeNode || ch.Type == html.ElementNode):
			return false
		case n.Type == html.ElementNode && ch.Type == html.ElementNode:
			return false
		}
	}
	return true
}
