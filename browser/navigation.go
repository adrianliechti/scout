package browser

import (
	"context"
	_ "embed"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"weak"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// Session history (HTML "session history", "History interface") and the
// Navigation API ("navigation API").
//
// Every navigable has a list of session history entries: the page's
// top-level browsing context uses Page.hist, child frames and popups a list
// of their own (Page.frameHist). Entries of one document share its Context.
// Fragments and pushState/replaceState commit synchronously. History
// traversal queues a task. Cross-document navigations are committed by
// Page.navigate (top level) or frames.go.
//
// The Navigation API objects, the navigate event and its promises live in
// navigation.js; the natives below give it the entry list and let Go fire
// the navigate event (fireNavigate) and report entry changes
// (navEntriesChanged) at the points the HTML algorithms do.

//go:embed navigation.js
var navigationSource string

// historyEntry is a session history entry.
type historyEntry struct {
	url          *url.URL
	emptyFrag    bool       // the URL ends with an empty fragment ("#")
	state        entryState // classic history API state, undefined: null
	navState     entryState // navigation API state
	key, id      string
	step         uint64      // order of pushes across the frame tree
	automatic    bool        // an unactivated iframe pushed state while loading
	scroll       *[2]float64 // viewport position on leaving the entry, including (0, 0)
	manualScroll bool        // history.scrollRestoration was manual for this entry
	// doc is the entry's document. It is held weakly: entries outlive their
	// document (a later traversal loads it anew), and a discarded document
	// must not stay in memory for them. docOrigin keeps its origin.
	doc        weak.Pointer[Context]
	docOrigin  string
	policy     *securityPolicy // the document's, if it comes from no server (makerPolicy)
	blob       *blobEntry      // the resolved blob URL, independent of the creator lifetime
	openedWith sandboxFlags    // the document's sandbox from Page.OpenHere
	nested     []nestedHistory // histories of child frames while this document is away
	srcdoc     string          // original HTML shared by entries of an about:srcdoc document
	initial    bool            // the initial about:blank document
	askedBy    string          // the origin that navigated here first, "" for the user (samesite.go)
}

// ctx returns the entry's document, nil once it has been collected.
func (e *historyEntry) ctx() *Context { return e.doc.Value() }

// setCtx makes c the entry's document.
func (e *historyEntry) setCtx(c *Context) {
	e.doc = weak.Make(c)
	if c != nil {
		e.docOrigin, e.askedBy, e.openedWith = c.origin(), c.askedBy, c.openedWith
		e.blob = nil
		if c.fr != nil && c.url != nil && c.url.Scheme == "blob" {
			e.blob = c.fr.blob
		}
		if inheritsPolicy(c.url) {
			e.policy = c.policy()
		}
	}
}

// entryState is a history entry's state value (a structured clone): a value
// of the realm that stored it while that document is around, then a copy
// held outside any realm (release), so that the entry does not keep a
// discarded document's realm.
type entryState struct {
	v     js.Value
	realm *Context
	kept  *keptValue
}

// newEntryState returns state v of realm.
func newEntryState(v js.Value, realm *Context) entryState {
	s := entryState{v: v, realm: realm}
	if realm != nil && realm.disposed {
		s.release(realm)
	}
	return s
}

func (s entryState) isUndefined() bool { return s.kept == nil && s.v.IsUndefined() }

// in returns the state as a value of c's realm.
func (s entryState) in(c *Context) js.Value {
	if s.kept != nil {
		return c.unkeep(s.kept)
	}
	return c.adoptValue(s.realm, s.v)
}

// pair returns the state and its realm, for a navRequest or a navFire made
// by c.
func (s entryState) pair(c *Context) (js.Value, *Context) {
	if s.kept != nil {
		return c.unkeep(s.kept), c
	}
	return s.v, s.realm
}

// release copies the state out of c's realm when it is c's (c is being
// discarded).
func (s *entryState) release(c *Context) {
	if s.realm != c || c == nil {
		return
	}
	if !s.v.IsUndefined() {
		s.kept = keepValue(s.v)
	}
	s.v, s.realm = js.Undefined, nil
}

// saveScroll snapshots the outgoing entry. A same-document navigation
// inherits the mode, but changing it later affects only the new entry.
func (e *historyEntry) saveScroll(c *Context) {
	if e == nil || e.ctx() != c {
		return
	}
	x, y := c.windowScroll()
	e.scroll = &[2]float64{x, y}
	e.manualScroll = c.scrollRestoration == "manual"
}

// releaseDocument drops the references the page's session histories hold
// to document c, which is being discarded: its entries keep its origin,
// and states stored by it are copied out of its realm.
func (p *Page) releaseDocument(c *Context) {
	var release func(*sessionHistory)
	release = func(h *sessionHistory) {
		h.current().saveScroll(c)
		for _, e := range h.entries {
			if e.ctx() == c {
				e.docOrigin = c.origin()
			}
			e.state.release(c)
			e.navState.release(c)
			for _, child := range e.nested {
				release(child.hist)
			}
		}
	}
	release(&p.hist)
	for _, h := range p.frameHist {
		release(h)
	}
}

// The document's frame tree is destroyed on navigation. Retain the
// child histories, never the frame elements or their browsing contexts.
type nestedHistory struct {
	index int
	name  string
	hist  *sessionHistory
}

// sessionHistory is a navigable's list of session history entries.
type sessionHistory struct {
	entries []*historyEntry
	idx     int
}

func newEntryID() string {
	b := newID()
	return b[:8] + "-" + b[8:12] + "-" + b[12:16] + "-" + b[16:20] + "-" + b[20:32]
}

func newHistoryEntry(u *url.URL, c *Context) *historyEntry {
	nu := *u
	e := &historyEntry{url: &nu, key: newEntryID(), id: newEntryID()}
	e.setCtx(c)
	return e
}

// A fragment or history update normally records who asked for it. For a
// local file keep who opened the document, so a user reload or traversal
// still checks the original document grant (developer.go).
func sameDocumentEntry(u *url.URL, c, initiator *Context) *historyEntry {
	e := newHistoryEntry(u, c)
	if u.Scheme == "about" && u.Opaque == "srcdoc" {
		if prev := c.histFor().current(); prev != nil {
			e.srcdoc = prev.srcdoc
		}
	}
	if u.Scheme == "file" {
		return e
	}
	e.askedBy = ""
	if initiator != nil {
		e.askedBy = initiator.origin()
	}
	return e
}

func (e *historyEntry) href() string { return hrefOf(e.url, e.emptyFrag) }

func (e *historyEntry) origin() string {
	if c := e.ctx(); c != nil {
		return c.origin()
	}
	if e.docOrigin != "" {
		return e.docOrigin
	}
	return urlOrigin(e.url)
}

// hrefOf serializes u, keeping an empty fragment Go's URL type drops.
func hrefOf(u *url.URL, emptyFrag bool) string {
	if emptyFrag && u.Fragment == "" {
		return u.String() + "#"
	}
	return u.String()
}

func (h *sessionHistory) current() *historyEntry {
	if h == nil || h.idx < 0 || h.idx >= len(h.entries) {
		return nil
	}
	return h.entries[h.idx]
}

func (h *sessionHistory) indexOf(e *historyEntry) int {
	for i, x := range h.entries {
		if x == e {
			return i
		}
	}
	return -1
}

func (h *sessionHistory) byID(id string) *historyEntry {
	for _, x := range h.entries {
		if x.id == id {
			return x
		}
	}
	return nil
}

// maxHistoryEntries caps a session history, like Chrome: the oldest
// entries go first.
const maxHistoryEntries = 50

// push adds e after the current entry, dropping the entries forward of it
// and those over the cap (returned).
func (h *sessionHistory) push(e *historyEntry) (dropped []*historyEntry) {
	if c := e.ctx(); c != nil {
		h.current().saveScroll(c)
		c.page.historySeq++
		e.step = c.page.historySeq
		if f := c.bctx(); f != nil && f.parent != nil && !c.completelyLoaded() {
			active, _ := c.activationState()
			if prev := h.current(); !active && prev != nil && prev.ctx() == c {
				e.automatic = true
			}
		}
	}
	dropped = h.pruneForward()
	if len(h.entries) == maxHistoryEntries {
		dropped = append(dropped, h.entries[0])
		h.entries = h.entries[:copy(h.entries, h.entries[1:])]
	}
	h.entries = append(h.entries, e)
	h.idx = len(h.entries) - 1
	return dropped
}

// pruneForward preserves the backing array for subsequent pushes. Keep
// the removed entries separate because a dispose handler can itself push.
func (h *sessionHistory) pruneForward() []*historyEntry {
	start := h.idx + 1
	if start >= len(h.entries) {
		return nil
	}
	removed := append([]*historyEntry(nil), h.entries[start:]...)
	clear(h.entries[start:])
	h.entries = h.entries[:start]
	return removed
}

// replace puts e in place of the current entry, keeping its navigation API
// key, and returns the replaced entry.
func (h *sessionHistory) replace(e *historyEntry) *historyEntry {
	old := h.current()
	if old == nil {
		h.entries = append(h.entries, e)
		h.idx = len(h.entries) - 1
		return nil
	}
	e.key, e.step, e.automatic = old.key, old.step, old.automatic
	h.entries[h.idx] = e
	return old
}

// adopt points the entries of document old at its replacement nc (a
// traversal reloaded one of them).
func (h *sessionHistory) adopt(old weak.Pointer[Context], nc *Context) {
	if old == (weak.Pointer[Context]{}) {
		return
	}
	for _, e := range h.entries {
		if e.doc == old {
			e.setCtx(nc)
		}
	}
}

// ---------------------------------------------------------------------------
// The session history of a navigable

// histFor returns the session history of the navigable showing c.
func (c *Context) histFor() *sessionHistory {
	p := c.page
	f := c.bctx()
	if f == nil || (f.parent == nil && !f.popup) {
		return &p.hist
	}
	return p.frameHistory(f)
}

// isTopTraversable reports whether c is shown in the page's top-level
// browsing context.
func (c *Context) isTopTraversable() bool {
	f := c.bctx()
	return f == nil || (f.parent == nil && !f.popup)
}

// frameHistory starts with the initial about:blank document. All further
// entries, including cross-document ones, are recorded at commit time.
func (p *Page) frameHistory(f *frame) *sessionHistory {
	if p.frameHist == nil {
		p.frameHist = map[*frame]*sessionHistory{}
	}
	h := p.frameHist[f]
	if h == nil {
		h = &sessionHistory{idx: -1}
		p.frameHist[f] = h
		if c := f.ctx; c != nil && (f.creating || c.fr != nil && c.fr.initialBlank) {
			e := newHistoryEntry(c.url, c)
			e.initial = true
			h.replace(e)
		}
	}
	return h
}

// restoreChildHistory reconnects a parser-created iframe to its session
// history during traversal. Require the original slot, name and source.
// The parent origin was checked at commit. A new or changed iframe must
// load its own attributes instead.
func (c *Context) restoreChildHistory(f *frame) bool {
	e := c.histFor().current()
	if e == nil || len(e.nested) == 0 || c.mainParser != nil && c.mainParser.scriptDepth > 0 {
		return false
	}
	for i, child := range e.nested {
		if child.index != len(c.fr.children)-1 || child.name != f.name {
			continue
		}
		h := child.hist
		first := h.entries[0]
		if srcdoc, ok := getAttr(f.element, "srcdoc"); ok {
			if !sameDocumentURL(first.url, aboutSrcdocURL) || srcdoc != first.srcdoc {
				return false
			}
		} else {
			u, err := c.resolve(attr(f.element, "src"))
			if err != nil || !sameDocumentURL(u, first.url) {
				return false
			}
		}
		e.nested = slices.Delete(e.nested, i, i+1)
		*c.page.frameHistory(f) = *h
		target := h.current()
		f.navigate(&navRequest{url: target.url, method: http.MethodGet, histEntry: target,
			histIndex: h.idx, browserUI: true}, c)
		return true
	}
	return false
}

// fullyActive reports whether c is the active document of its navigable.
func (c *Context) fullyActive() bool {
	if c.disposed {
		return false
	}
	if f := c.bctx(); f != nil {
		return f.ctx == c && !f.discarded
	}
	return c.page.ctx == c
}

// target returns the entry that req traverses to, nil if it does not.
func (h *sessionHistory) target(req *navRequest) *historyEntry {
	if req.histEntry == nil && req.histIndex >= 0 && req.histIndex < len(h.entries) {
		return h.entries[req.histIndex]
	}
	return req.histEntry
}

// commitHistory records the document c, loaded for req, in its navigable's
// session history and returns the navigation type.
func (h *sessionHistory) commitHistory(req *navRequest, c *Context, u *url.URL) string {
	if t := h.target(req); t != nil {
		if i := h.indexOf(t); i >= 0 {
			// Entries of the same document share its child histories.
			for _, e := range h.entries {
				if e.doc == t.doc && e != t && len(e.nested) > 0 {
					t.nested, e.nested = e.nested, nil
				}
			}
			if t.docOrigin != c.origin() || c.origin() == "null" {
				t.nested, t.scroll, t.manualScroll = nil, nil, false
			}
			// Wait for the restored document to lay out. Even a manual
			// entry suppresses a second jump to its fragment.
			if t.scroll != nil {
				c.reloadScroll = new(*t.scroll)
			}
			if t.manualScroll {
				c.scrollRestoration = "manual"
			}
			h.adopt(t.doc, c)
			t.setCtx(c)
			t.url = u
			h.idx = i
			return "traverse"
		}
	}
	cur := h.current()
	if req.reload && cur != nil {
		// Reloads in frames, popups and the top document keep the
		// viewport unless the page opted out or the request redirected.
		if pos := cur.scroll; pos != nil && !cur.manualScroll && cur.url.String() == u.String() &&
			(*pos != [2]float64{} || u.Fragment != "") {
			c.reloadScroll = new(*pos)
		}
		cur.setCtx(c)
		cur.nested = nil
		cur.url = u
		if !req.navState.IsUndefined() {
			cur.navState = newEntryState(req.navState, req.navRealm)
		}
		return "reload"
	}
	e := newHistoryEntry(u, c)
	e.initial = req.initialBlank
	e.emptyFrag = c.emptyFragment
	if u.Scheme == "about" && u.Opaque == "srcdoc" && req.content != nil {
		e.srcdoc = string(req.content.body)
	}
	if !req.navState.IsUndefined() {
		e.navState = newEntryState(req.navState, req.navRealm)
	}
	if req.replace || cur == nil || cur.initial {
		h.replace(e)
		return "replace"
	}
	h.push(e)
	return "push"
}

// restoreClassicState is "restore the history object state": history.state
// becomes a fresh deserialization of the entry's classic state.
func (c *Context) restoreClassicState(e *historyEntry) js.Value {
	if e == nil || e.state.isUndefined() {
		return js.Null
	}
	v := e.state.in(c)
	if c.helpers.structuredClone != nil {
		if cl, err := c.helpers.structuredClone(js.Undefined, v); err == nil {
			return cl
		}
	}
	return v
}

// adoptValue copies a structured-clone value of realm src into c's realm
// (primitives, arrays, plain objects and dates).
func (c *Context) adoptValue(src *Context, v js.Value) js.Value {
	if v.IsUndefined() || src == nil || src == c {
		return v
	}
	seen := map[*js.Object]js.Value{}
	var walk func(v js.Value) js.Value
	walk = func(v js.Value) js.Value {
		o, ok := asObj(v)
		if !ok {
			return v
		}
		if r, ok := seen[o]; ok {
			return r
		}
		switch o.ClassName() {
		case "Array":
			n := int(toInt(jsGet(o, "length")))
			arr := c.realm().NewArray()
			seen[o] = arr.Value()
			for i := 0; i < n; i++ {
				_ = arr.Set(strconv.Itoa(i), walk(jsGet(o, strconv.Itoa(i))))
			}
			return arr.Value()
		case "Date":
			t, _ := o.DateValue()
			r := c.realm().NewDate(t).Value()
			seen[o] = r
			return r
		}
		out := c.realm().NewObject()
		seen[o] = out.Value()
		for _, k := range keysOf(o) {
			_ = out.Set(k, walk(jsGet(o, k)))
		}
		return out.Value()
	}
	return walk(v)
}

// keptValue is a state value copied out of a discarded document's realm:
// what adoptValue carries between realms (primitives, arrays, dates and
// objects' own keys), with shared and cyclic references kept.
type keptValue struct {
	kind byte     // 0: a primitive, 'a': array, 'd': date, 'o': object
	prim js.Value // a primitive
	date float64  // a date's time value
	keys []string // an object's keys
	vals []*keptValue
}

func keepValue(v js.Value) *keptValue {
	seen := map[*js.Object]*keptValue{}
	var walk func(v js.Value) *keptValue
	walk = func(v js.Value) *keptValue {
		o, ok := asObj(v)
		if !ok {
			return &keptValue{prim: v}
		}
		if k, ok := seen[o]; ok {
			return k
		}
		k := &keptValue{kind: 'o'}
		seen[o] = k
		switch o.ClassName() {
		case "Array":
			k.kind = 'a'
			n := int(toInt(jsGet(o, "length")))
			k.vals = make([]*keptValue, n)
			for i := range n {
				k.vals[i] = walk(jsGet(o, strconv.Itoa(i)))
			}
		case "Date":
			k.kind = 'd'
			k.date, _ = o.DateValue()
		default:
			for _, key := range keysOf(o) {
				k.keys = append(k.keys, key)
				k.vals = append(k.vals, walk(jsGet(o, key)))
			}
		}
		return k
	}
	return walk(v)
}

// unkeep makes a value of c's realm from a kept one.
func (c *Context) unkeep(k *keptValue) js.Value {
	seen := map[*keptValue]js.Value{}
	var walk func(k *keptValue) js.Value
	walk = func(k *keptValue) js.Value {
		if k.kind == 0 {
			return k.prim
		}
		if v, ok := seen[k]; ok {
			return v
		}
		switch k.kind {
		case 'a':
			arr := c.realm().NewArray()
			seen[k] = arr.Value()
			for i, x := range k.vals {
				_ = arr.Set(strconv.Itoa(i), walk(x))
			}
			return arr.Value()
		case 'd':
			v := c.realm().NewDate(k.date).Value()
			seen[k] = v
			return v
		}
		o := c.realm().NewObject()
		seen[k] = o.Value()
		for i, key := range k.keys {
			_ = o.Set(key, walk(k.vals[i]))
		}
		return o.Value()
	}
	return walk(k)
}

// ---------------------------------------------------------------------------
// URL rules

// canRewriteURL is HTML "can have its URL rewritten" for a document at doc.
func canRewriteURL(doc, target *url.URL) bool {
	if doc.Scheme != target.Scheme || doc.User.String() != target.User.String() ||
		!strings.EqualFold(doc.Hostname(), target.Hostname()) || effectivePort(doc) != effectivePort(target) {
		return false
	}
	switch doc.Scheme {
	case "http", "https":
		return true
	case "file":
		return doc.EscapedPath() == target.EscapedPath()
	}
	x, y := *doc, *target
	x.Fragment, y.Fragment, x.RawFragment, y.RawFragment = "", "", "", ""
	return x.String() == y.String()
}

func effectivePort(u *url.URL) string {
	p := u.Port()
	switch {
	case p == "80" && (u.Scheme == "http" || u.Scheme == "ws"),
		p == "443" && (u.Scheme == "https" || u.Scheme == "wss"):
		return ""
	}
	return p
}

// fragmentOf returns u's fragment and whether it has one.
func fragmentOf(u *url.URL, emptyFrag bool) (string, bool) {
	if u.Fragment != "" {
		return u.Fragment, true
	}
	return "", emptyFrag
}

func isFetchScheme(s string) bool {
	switch s {
	case "about", "blob", "data", "file", "http", "https":
		return true
	}
	return false
}

// navDisabled is "has entries and events disabled": the initial about:blank
// document and documents with an opaque origin have no Navigation API
// entries and fire no navigate events.
func (c *Context) navDisabled() bool {
	return c.disposed || c.realmIfMade == nil || c.worker != nil || (c.fr != nil && c.fr.initialBlank) || c.origin() == "null"
}

// navEntries returns the entries the Navigation API exposes: the contiguous
// run of same-origin entries around the current one, and the index of the
// current one in it.
func (c *Context) navEntries() ([]*historyEntry, int) {
	if c.navDisabled() || !c.fullyActive() {
		return nil, -1
	}
	h := c.histFor()
	cur := h.current()
	if cur == nil || cur.ctx() != c {
		return nil, -1
	}
	o := c.origin()
	lo, hi := h.idx, h.idx
	for lo > 0 && h.entries[lo-1].origin() == o {
		lo--
	}
	for hi+1 < len(h.entries) && h.entries[hi+1].origin() == o {
		hi++
	}
	return h.entries[lo : hi+1], h.idx - lo
}

// navCurrent returns the current entry as the Navigation API sees it (nil
// when entries are disabled).
func (c *Context) navCurrent() *historyEntry {
	if c.navDisabled() || !c.fullyActive() {
		return nil
	}
	if e := c.histFor().current(); e != nil && e.ctx() == c {
		return e
	}
	return nil
}

// ---------------------------------------------------------------------------
// The navigate event

// navFire describes a navigate event to fire (HTML "fire a push/replace/
// reload navigate event", "fire a traverse navigate event").
type navFire struct {
	typ          string // push, replace, reload or traverse
	url          *url.URL
	emptyFrag    bool
	sameDocument bool
	dest         *historyEntry // traverse: the destination entry
	navState     js.Value      // destination's navigation API state, nil: undefined
	navRealm     *Context
	classic      *js.Value // pushState/replaceState: cloned state, never a hashChange
	cancelable   bool
	canIntercept bool
	source       *html.Node
	formEntries  []formEntry
	hasForm      bool
}

// fireNavigate fires the navigate event at c's Navigation and reports
// whether the navigation goes on as usual (false: canceled, or intercepted
// and committed by commit).
func (c *Context) fireNavigate(f navFire) bool {
	if c.navDisabled() || c.nativeIfMade == nil {
		return true
	}
	fn, ok := assertFunction(jsGet(c.native(), "navFire"))
	if !ok {
		return true
	}
	// Before anyone has read window.navigation there is nothing to
	// intercept this navigation. Only the timing of a later success or
	// abort is observable. Leave the event, state and commit closure out.
	if !jsGet(c.native(), "navObserved").Truthy() {
		if _, err := fn(js.Undefined, js.Bool(f.sameDocument)); err != nil {
			c.reportException(err)
		}
		return true
	}
	vm := c.realm()
	o := vm.NewObject()
	_ = o.Set("type", js.Str(f.typ))
	_ = o.Set("url", js.Str(hrefOf(f.url, f.emptyFrag)))
	_ = o.Set("sameDocument", js.Bool(f.sameDocument))
	if f.dest != nil {
		_ = o.Set("destId", js.Str(f.dest.id))
	}
	if !f.navState.IsUndefined() {
		_ = o.Set("state", c.adoptValue(f.navRealm, f.navState))
		_ = o.Set("hasState", js.Bool(true))
	}
	hash := false
	if f.sameDocument && f.classic == nil && sameDocumentURL(f.url, c.url) {
		a, ah := fragmentOf(f.url, f.emptyFrag)
		b, bh := fragmentOf(c.url, c.emptyFragment)
		hash = a != b || ah != bh
	}
	_ = o.Set("hashChange", js.Bool(hash))
	_ = o.Set("cancelable", js.Bool(f.cancelable))
	_ = o.Set("canIntercept", js.Bool(f.canIntercept))
	if f.source != nil {
		_ = o.Set("source", c.wrap(f.source))
	}
	if f.hasForm {
		list := make([]any, 0, len(f.formEntries))
		for _, e := range f.formEntries {
			var v any = e.value
			if e.obj != nil {
				v = e.obj
			}
			list = append(list, vm.NewArray(js.Str(e.name), toValue(vm, v)))
		}
		_ = o.Set("formData", toValue(vm, list).Object().Value())
	}
	if f.canIntercept {
		_ = o.Set("commit", newFn(vm, "commit", func(call *js.Call) (js.Value, error) {
			return js.Bool(c.commitIntercepted(f, call)), nil
		}))
		// Intercepted traversals defer restoration to NavigateEvent.scroll()
		// or successful completion of the transition. Let an intervening
		// scroll take precedence, including a scroll away and back again.
		var generation uint64
		if f.typ == "traverse" {
			generation = c.scrollState().generation
		}
		_ = o.Set("scroll", newFn(vm, "scroll", func(*js.Call) (js.Value, error) {
			if c.fullyActive() {
				if f.typ != "traverse" {
					c.scrollToIndicatedPart(true)
				} else if pos := f.dest.scroll; pos != nil && c.scrollState().generation == generation {
					c.scrollTo(documentElement(c.doc), pos[0], pos[1], "auto")
				}
			}
			return js.Undefined, nil
		}))
	}
	v, err := fn(js.Undefined, o.Value())
	if err != nil {
		c.reportException(err)
		return true
	}
	return v.Truthy()
}

// commitIntercepted runs only for a navigation the page intercepted.
// The event may have waited for promises. Recheck that the document
// and, for a traversal, the destination entry are still there.
func (c *Context) commitIntercepted(f navFire, call *js.Call) bool {
	if !c.fullyActive() {
		return false
	}
	switch f.typ {
	case "traverse":
		h := c.histFor()
		i := h.indexOf(f.dest)
		if i < 0 || f.dest.ctx() != c || h.idx == i {
			return false
		}
		c.applyTraversal(h, i, true)
	case "reload":
		c.navEntriesChanged("reload", c.histFor().current(), nil)
	default:
		if !call.Arg(0).IsUndefined() {
			// The controller resolved the redirect relative to the
			// document's base when it was requested.
			w := c.parseURLW(call.String(0))
			if w == nil {
				return false
			}
			f.url, f.emptyFrag = w.toNetURL(), w.hasFrag && w.frag == ""
			if !canRewriteURL(c.url, f.url) {
				return false
			}
			f.typ = call.String(1)
			if call.Bool(3) {
				f.navState, f.navRealm = call.Arg(2), c
			}
		}
		if c.page.ctx == c {
			c.page.abortFetch()
		}
		c.urlAndHistoryUpdate(f.url, f.emptyFrag, f.classic, f.typ == "replace", f.navState, f.navRealm)
	}
	return true
}

type historyDisposal struct {
	doc     *Context
	entries []*historyEntry
}

// A push cuts off forward history in the other frames of the same
// traversable too. Finish updating all of the lists before firing any
// events. A dispose handler may navigate, or remove a frame in the list.
func (c *Context) pruneOtherFrames() []historyDisposal {
	var changes []historyDisposal
	var oldest *sessionHistory
	var owner *Context
	steps := 1
	c.eachHistory(func(doc *Context, h *sessionHistory) {
		if doc != c {
			if removed := h.pruneForward(); doc != nil && len(removed) > 0 {
				changes = append(changes, historyDisposal{doc, removed})
			}
		}
		// Each navigable has an initial entry on an existing step.
		// At the cap, drop the oldest transition across all of them.
		if h.idx > 0 {
			steps += h.idx
			if oldest == nil || h.entries[1].step < oldest.entries[1].step {
				oldest, owner = h, doc
			}
		}
	})
	if steps > maxHistoryEntries {
		if owner != nil {
			changes = append(changes, historyDisposal{owner, []*historyEntry{oldest.entries[0]}})
		}
		oldest.entries[0] = nil
		oldest.entries = oldest.entries[1:]
		oldest.idx--
	}
	return changes
}

func notifyDisposals(changes []historyDisposal) {
	for _, change := range changes {
		if change.doc.fullyActive() {
			change.doc.navEntriesChanged("dispose", nil, change.entries)
		}
	}
}

// navEntriesChanged is "update the navigation API entries for a
// same-document navigation": navigation.js resolves the committed promise
// and fires currententrychange (and dispose at the dropped entries).
func (c *Context) navEntriesChanged(typ string, from *historyEntry, disposed []*historyEntry) {
	if typ == "push" {
		if changes := c.pruneOtherFrames(); len(changes) != 0 {
			defer notifyDisposals(changes)
		}
	}
	if c.navDisabled() || c.nativeIfMade == nil {
		return
	}
	if !jsGet(c.native(), "navObserved").Truthy() {
		return // neither Navigation nor an entry can have listeners yet
	}
	fn, ok := assertFunction(jsGet(c.native(), "navEntriesChanged"))
	if !ok {
		return
	}
	ids := make([]any, 0, len(disposed))
	for _, e := range disposed {
		ids = append(ids, e.id)
	}
	var fromInfo js.Value = js.Null
	if from != nil {
		fromInfo = c.navEntryInfo(from)
	}
	if _, err := fn(js.Undefined, js.Str(typ), fromInfo, toValue(c.realm(), ids).Object().Value()); err != nil {
		c.reportException(err)
	}
}

// navAbortOngoing aborts the ongoing navigate event, if any ("inform the
// navigation API about aborting navigation").
func (c *Context) navAbortOngoing(onlyIntercepted bool) {
	if c.navDisabled() || c.nativeIfMade == nil {
		return
	}
	if fn, ok := assertFunction(jsGet(c.native(), "navAbortOngoing")); ok {
		if _, err := fn(js.Undefined, js.Bool(onlyIntercepted), js.Bool(c.disposing)); err != nil {
			c.reportException(err)
		}
	}
}

func (c *Context) navEntryInfo(e *historyEntry) js.Value {
	o := c.realm().NewObject()
	_ = o.Set("id", js.Str(e.id))
	_ = o.Set("key", js.Str(e.key))
	_ = o.Set("url", js.Str(e.href()))
	_ = o.Set("sameDocument", js.Bool(e.ctx() == c))
	return o.Value()
}

// ---------------------------------------------------------------------------
// Navigations of c's navigable

// beginNavigation runs the steps of HTML "navigate" that happen in the
// navigable's active document c before anything is fetched: javascript:
// URLs, fragment navigations and the navigate event. It reports whether the
// cross-document load of req should go ahead. initiator is the document
// that started it (nil: the incumbent realm's).
func (c *Context) beginNavigation(req *navRequest, initiator *Context) bool {
	if c.disposing || c.inBeforeUnload {
		return false
	}
	u := req.url
	if req.initiator == nil {
		req.initiator = initiator
	}
	if u.Scheme == "javascript" {
		c.queueJavascriptURL(req)
		return false
	}
	if req.histEntry != nil || req.histIndex >= 0 || req.content != nil {
		return true // traversal (fired its event already) or literal content
	}
	if req.submitter == c && !c.completelyLoaded() {
		req.replace = true
	}
	if !req.replace && !req.push && !req.reload && urlEqualForReplace(c, req) {
		req.replace = true // history handling "auto"
	}
	if req.downloadName == nil && !req.reload && req.method != http.MethodPost && (u.Fragment != "" || req.emptyFragment) && sameDocumentURL(c.url, u) {
		c.navigateFragment(req)
		return false
	}
	src := req.initiator
	if src == nil {
		src = c.incumbent()
	}
	if req.browserUI || !sameOrigin(src, c) || !isFetchScheme(u.Scheme) {
		return true
	}
	typ := "push"
	switch {
	case req.reload:
		typ = "reload"
	case req.replace:
		typ = "replace"
	}
	f := navFire{typ: typ, url: u, emptyFrag: req.emptyFragment, navState: req.navState, navRealm: req.navRealm,
		cancelable: true, canIntercept: canRewriteURL(c.url, u), source: req.source}
	if req.method == http.MethodPost {
		f.hasForm, f.formEntries = true, req.formEntries
	}
	if !c.fireNavigate(f) {
		return false
	}
	return true
}

// urlEqualForReplace: navigating to the document's own URL replaces its
// entry, as does any navigation away from the initial about:blank document.
func urlEqualForReplace(c *Context, req *navRequest) bool {
	if c.fr != nil && c.fr.initialBlank {
		return true
	}
	if cur := c.histFor().current(); cur != nil && cur.initial {
		return true
	}
	return hrefOf(req.url, req.emptyFragment) == c.href()
}

// queueJavascriptURL is "navigate to a javascript: URL": the script runs
// in c in a queued task; a string result replaces the document.
func (c *Context) queueJavascriptURL(req *navRequest) {
	src := req.initiator
	if src == nil {
		src = c.incumbent()
	}
	if !sameOrigin(src, c) {
		return
	}
	raw := strings.TrimPrefix(req.url.String(), req.url.Scheme+":")
	code := percentDecode(raw)
	c.queueTask(0, func() {
		if !c.fullyActive() || !c.javascriptURLAllowed(code, src) {
			return
		}
		v, err := c.runScriptSource(code, "javascript:")
		if err != nil || v.IsUndefined() {
			return
		}
		if s, ok := stringOf(v); ok && c.isTopTraversable() && c.page.ctx == c {
			u := *c.url
			c.page.pendingNav = &navRequest{url: &u, content: literalHTML(s), replace: true, histIndex: -1, initiator: c}
		}
	})
}

// percentDecode decodes %XX sequences, leaving invalid ones as they are.
func percentDecode(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	unhex := func(b byte) (byte, bool) {
		switch {
		case b >= '0' && b <= '9':
			return b - '0', true
		case b >= 'a' && b <= 'f':
			return b - 'a' + 10, true
		case b >= 'A' && b <= 'F':
			return b - 'A' + 10, true
		}
		return 0, false
	}
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if hi, ok := unhex(s[i+1]); ok {
				if lo, ok := unhex(s[i+2]); ok {
					out = append(out, hi<<4|lo)
					i += 2
					continue
				}
			}
		}
		out = append(out, s[i])
	}
	return string(out)
}

// navigateFragment is HTML "navigate to a fragment".
func (c *Context) navigateFragment(req *navRequest) {
	h := c.histFor()
	cur := h.current()
	empty := req.emptyFragment || c.nextEmptyFragment
	c.nextEmptyFragment = false
	u := *req.url
	replace := req.replace
	navState, navRealm := req.navState, req.navRealm
	if navState.IsUndefined() && cur != nil {
		navState, navRealm = cur.navState.pair(c)
	}
	typ := "push"
	if replace {
		typ = "replace"
	}
	ok := c.fireNavigate(navFire{typ: typ, url: &u, emptyFrag: empty, sameDocument: true, navState: navState, navRealm: navRealm,
		cancelable: true, canIntercept: true, source: req.source})
	if !ok || !c.fullyActive() {
		return
	}
	if c.page.ctx == c {
		c.page.abortFetch()
	}
	cur = h.current()
	oldHref := c.href()
	oldFrag, oldHas := fragmentOf(c.url, c.emptyFragment)
	e := sameDocumentEntry(&u, c, req.initiator)
	e.emptyFrag = empty
	e.navState = newEntryState(navState, navRealm)
	var disposed []*historyEntry
	if replace || (cur != nil && cur.initial) {
		if old := h.replace(e); old != nil {
			disposed = append(disposed, old)
		}
	} else {
		disposed = h.push(e)
	}
	c.url = e.url
	c.emptyFragment = empty
	c.historyState = js.Null
	c.swURLChanged() // serviceworker.go
	if c == c.page.ctx {
		c.page.emit(NavigatedEvent{URL: c.href(), LoaderID: c.loaderID, Context: c, SameDocument: true})
	}
	c.emitFrame(FrameFragment)
	c.updateTarget()
	c.navEntriesChanged(typ, cur, disposed)
	newFrag, newHas := fragmentOf(c.url, empty)
	c.fireHistoryEvents(js.Null, oldHref, c.href(), oldFrag != newFrag || oldHas != newHas)
	if !c.disposed && h.current() == e {
		c.scrollToFragment()
	}
}

// updateTarget makes the element the URL's fragment names the document's
// target element (:target).
func (c *Context) updateTarget() {
	c.target, _ = c.indicatedPart()
}

// indicatedPart is HTML's "indicated part" of the document for its URL's
// fragment: the element it names (by id, else the first <a> with that
// name; as written, then percent-decoded), or the top of the document
// for an empty fragment and "top".
func (c *Context) indicatedPart() (el *html.Node, top bool) {
	if c.url == nil || c.doc == nil {
		return nil, false
	}
	raw := c.url.EscapedFragment()
	if raw == "" {
		return nil, c.emptyFragment
	}
	if el = c.indicatedElement(raw); el != nil {
		return el, false
	}
	dec := c.url.Fragment
	if dec != raw {
		if el = c.indicatedElement(dec); el != nil {
			return el, false
		}
	}
	return nil, strings.EqualFold(dec, "top")
}

// revealAncestors implements HTML's ancestor revealing algorithm. Snapshot
// the path before dispatching events, since a beforematch listener can
// reparent the target or remove one of the remaining ancestors.
func (c *Context) revealAncestors(target *html.Node) {
	type step struct {
		n       *html.Node
		details bool
	}
	var steps []step
	untilFound := func(n *html.Node) bool {
		return n.Type == html.ElementNode && n.Namespace == "" && strings.EqualFold(attr(n, "hidden"), "until-found")
	}
	for n := target; n != nil; {
		p := c.lyFlatParent(n)
		if p == nil {
			break
		}
		if untilFound(n) {
			steps = append(steps, step{n: n})
		}
		if isTag(p, "details") && !hasAttr(p, "open") && !isMainSummary(n) {
			steps = append(steps, step{n: p, details: true})
		}
		n = p
	}
	for _, s := range steps {
		n := s.n
		if c.disposed || !c.isConnected(n) {
			return
		}
		if s.details {
			if hasAttr(n, "open") {
				return
			}
			c.setAttribute(n, "open", "")
			continue
		}
		if !untilFound(n) {
			return
		}
		c.fire(n, "beforematch", true, false)
		if c.disposed || !c.isConnected(n) || !untilFound(n) {
			return
		}
		c.removeAttribute(n, "hidden")
	}
}

// scrollToFragment is HTML "scroll to the fragment": the indicated element
// becomes the target (:target) and scrolls to the start of the viewport;
// the top of the document scrolls the viewport to its start. A URL
// without a fragment changes nothing.
func (c *Context) scrollToFragment() {
	c.scrollToIndicatedPart(false)
}

// The Navigation API also returns to the beginning of the document if
// no element matches the new URL.
func (c *Context) scrollToIndicatedPart(defaultTop bool) {
	el, top := c.indicatedPart()
	c.target = el
	switch {
	case el != nil:
		nav := c.url
		c.revealAncestors(el)
		if c.disposed || c.url != nav || !c.isConnected(el) {
			return
		}
		c.target = el // beforematch can remove the node and reinsert it
		// (it gets the focus, or else Tab goes on from there)
		if c.isFocusable(el) || c.delegatesFocus(el) {
			c.Focus(el)
		} else {
			c.blur()
			c.focus.start = focusStart{node: el}
		}
		if !c.disposed {
			c.scrollIntoViewIn(el, "start", "nearest", "auto", reachSameOrigin)
		}
	case top || defaultTop:
		c.scrollTo(documentElement(c.doc), 0, 0, "auto")
	}
}

// urlAndHistoryUpdate is the HTML "URL and history update steps"
// (pushState/replaceState and intercepted navigations). hasState: state is
// the new classic history state (nil: null); otherwise the entry keeps the
// current one.
func (c *Context) urlAndHistoryUpdate(u *url.URL, emptyFrag bool, state *js.Value, replace bool, navState js.Value, navRealm *Context) {
	h := c.histFor()
	cur := h.current()
	e := sameDocumentEntry(u, c, c)
	e.emptyFrag = emptyFrag
	e.navState = newEntryState(navState, navRealm)
	if state != nil {
		if !(*state).IsNull() && !(*state).IsUndefined() {
			e.state = newEntryState(*state, c)
		}
	} else if cur != nil {
		e.state = cur.state
	}
	typ := "push"
	var disposed []*historyEntry
	if replace || (cur != nil && cur.initial) || (c.fr != nil && c.fr.initialBlank) {
		typ = "replace"
		if old := h.replace(e); old != nil {
			disposed = append(disposed, old)
		}
	} else {
		disposed = h.push(e)
	}
	if state != nil {
		c.historyState = c.restoreClassicState(e)
	}
	c.url = e.url
	c.emptyFragment = emptyFrag
	c.swURLChanged()
	if c == c.page.ctx {
		c.page.emit(NavigatedEvent{URL: c.href(), LoaderID: c.loaderID, Context: c, SameDocument: true})
	}
	c.emitFrame(FrameHistoryUpdated)
	c.navEntriesChanged(typ, cur, disposed)
}

// A navigation by Location, a form or the frame's src can replace an
// entry while the previous document is still loading (including pageshow).
func (c *Context) completelyLoaded() bool {
	return c.readyState == "complete" && c.firingLoad == 0 && !c.iframeLoadInProgress
}

func (c *Context) locationReplaces() bool {
	_, active := c.activationState()
	return !active && !c.completelyLoaded()
}

// eachHistory visits the session histories in this traversable. Popups are
// independent, even when they have the same origin and opener.
func (c *Context) eachHistory(visit func(*Context, *sessionHistory)) {
	f := c.bctx()
	if f == nil {
		visit(c, c.histFor())
		return
	}
	root := f.top()
	if root.ctx == nil {
		return
	}
	var walk func(*Context, *sessionHistory)
	walk = func(doc *Context, h *sessionHistory) {
		visit(doc, h)
		for _, e := range h.entries {
			for _, child := range e.nested {
				walk(nil, child.hist)
			}
		}
	}
	walk(root.ctx, root.ctx.histFor())
	for child, h := range c.page.frameHist {
		if child.parent != nil && !child.discarded && child.ctx != nil && child.top() == root {
			walk(child.ctx, h)
		}
	}
}

// A new child starts on an existing history step. Only pushes contribute
// additional steps to history.length.
func (c *Context) historyLength() int {
	n := 1
	c.eachHistory(func(_ *Context, h *sessionHistory) { n += max(0, len(h.entries)-1) })
	return min(n, maxHistoryEntries)
}

type historyStep struct {
	doc   *Context
	h     *sessionHistory
	entry *historyEntry
	index int
}

// jointSteps projects the navigables' own entries onto a timeline for the
// classic History API and the browser controls. The Navigation API still
// exposes each navigable's own list.
func (c *Context) jointSteps() ([]historyStep, int) {
	var steps []historyStep
	current := -1
	c.eachHistory(func(doc *Context, h *sessionHistory) {
		first := 0
		if len(steps) != 0 {
			first = 1
		}
		for i := first; i < len(h.entries); i++ {
			steps = append(steps, historyStep{doc, h, h.entries[i], i})
			if i <= h.idx {
				current++
			}
		}
	})
	if len(steps) > 1 {
		rest := steps[1:]
		sort.Slice(rest, func(i, j int) bool { return rest[i].entry.step < rest[j].entry.step })
	}
	return steps, current
}

// The Back and Forward controls group automatic state changes during an
// iframe's load with the entry that loaded it. Scripts can still traverse
// every step. Use the same grouping for the menu and for its deltas.
type browserStep struct {
	top *historyEntry
	end int // last joint step in the group
}

func browserSteps(steps []historyStep, current int) ([]browserStep, int) {
	var top *historyEntry
	var visible []browserStep
	idx := -1
	for i, s := range steps {
		if s.h == steps[0].h {
			top = s.entry
		}
		if i > 0 && s.entry.automatic {
			visible[len(visible)-1].end = i
		} else {
			visible = append(visible, browserStep{top, i})
		}
		if i == current {
			idx = len(visible) - 1
		}
	}
	return visible, idx
}

// traverseBy queues classic History traversals. A following history.go
// is relative to the previous destination. A synchronous fragment or
// pushState, however, must not move an already queued destination.
func (c *Context) traverseBy(delta int, browserUI bool) bool {
	steps, from := c.jointSteps()
	if browserUI {
		visible, current := browserSteps(steps, from)
		to := current + delta
		if current < 0 || to < 0 || to >= len(visible) {
			return false
		}
		return c.applyHistoryStep(steps, from, visible[to].end, true, false)
	}
	f := c.bctx()
	if f == nil {
		return false
	}
	root := f.top()
	if root.traversal != nil {
		if i := stepIndex(steps, *root.traversal); i >= 0 {
			from = i
		}
	}
	to := from + delta
	if from < 0 || to < 0 || to >= len(steps) || !c.mayTraverse(steps, from, to) {
		return false
	}
	step := steps[to].entry.step
	root.traversal = &step
	c.post(func() {
		later := root.traversal != &step
		if !later {
			root.traversal = nil
		}
		if c.fullyActive() {
			steps, from := c.jointSteps()
			c.applyHistoryStep(steps, from, stepIndex(steps, step), false, later)
		}
	})
	return true
}

func stepIndex(steps []historyStep, step uint64) int {
	return slices.IndexFunc(steps, func(s historyStep) bool { return s.entry.step == step })
}

// Check before reserving a destination: a forbidden request must not
// change where a later traversal starts. Check again when applying it,
// since intervening navigations can change which frames would move.
func (c *Context) mayTraverse(steps []historyStep, from, to int) bool {
	if c.sandbox == 0 {
		return true
	}
	for _, s := range steps[min(from, to)+1 : max(from, to)+1] {
		if s.doc == nil || !c.mayNavigate(s.doc.bctx()) {
			return false
		}
	}
	return true
}

// Change only the navigables whose steps were crossed. Gather all
// destinations before firing events: a listener can remove a sibling.
func (c *Context) applyHistoryStep(steps []historyStep, from, to int, browserUI, later bool) bool {
	if to < 0 || to >= len(steps) || from < 0 || !browserUI && !c.mayTraverse(steps, from, to) {
		return false
	}
	var targets []historyStep
	seen := make(map[*sessionHistory]bool)
	// Start at the destination, so the first step for a navigable gives
	// its final entry, even on a traversal by more than one step.
	for i := to; i != from; {
		var s historyStep
		if i < from {
			i++
			s = steps[i]
			s.entry = s.h.entries[s.index-1]
		} else {
			s = steps[i]
			i--
		}
		if seen[s.h] {
			continue
		}
		seen[s.h] = true
		targets = append(targets, s)
	}
	for _, s := range targets {
		if i := s.h.indexOf(s.entry); i >= 0 {
			if s.doc == nil {
				// The ancestor navigation will re-create this frame.
				s.h.idx = i
			} else if !later || s.entry.ctx() == s.doc {
				// Consecutive cross-document traversals coalesce. Each
				// same-document step still dispatches its own popstate.
				s.doc.traverseTo(s.h, s.entry, browserUI)
			}
		}
	}
	return true
}

// historyGo is History.go(delta) (and back/forward) called in document c.
func (c *Context) historyGo(delta int) {
	if delta == 0 {
		u := *c.url
		c.requestNavigation(&navRequest{url: &u, method: http.MethodGet, reload: true, replace: true, histIndex: -1, initiator: c})
		return
	}
	c.traverseBy(delta, false)
}

// traverseTo moves c's navigable to entry e of its session history h
// (HTML "traverse the history by a delta"/"apply the history step"; done
// synchronously). browserUI: the traversal comes from the user agent.
func (c *Context) traverseTo(h *sessionHistory, e *historyEntry, browserUI bool) {
	if !c.fullyActive() {
		return
	}
	sameDoc := e.ctx() == c
	navState, navRealm := e.navState.pair(c)
	ok := c.fireNavigate(navFire{typ: "traverse", url: e.url, emptyFrag: e.emptyFrag, sameDocument: sameDoc, dest: e,
		navState: navState, navRealm: navRealm,
		cancelable: sameDoc && c.isTopTraversable() && !browserUI, canIntercept: sameDoc && canRewriteURL(c.url, e.url)})
	if !ok || !c.fullyActive() {
		return
	}
	i := h.indexOf(e)
	if i < 0 || i == h.idx {
		return
	}
	if sameDoc {
		c.applyTraversal(h, i, false)
		return
	}
	req := &navRequest{url: e.url, method: http.MethodGet, histEntry: e, histIndex: i, browserUI: true, userActivated: browserUI}
	if c.isTopTraversable() {
		c.page.pendingNav = req
		return
	}
	if f := c.bctx(); f != nil {
		f.navigate(req, c)
	}
}

// applyTraversal makes entry i, an entry of c's own document, current
// ("update document for history step application").
func (c *Context) applyTraversal(h *sessionHistory, i int, intercepted bool) {
	if c.page.ctx == c {
		c.page.abortFetch()
	} else if f := c.bctx(); f != nil && f.cancelNav != nil {
		f.cancelNavigation()
		f.stopDelay()
	}
	from := h.current()
	from.saveScroll(c)
	e := h.entries[i]
	// The restoration choice belongs to this traversal. A popstate
	// handler can change the mode or even replace the current entry.
	pos := e.scroll
	c.scrollRestoration = "auto"
	if e.manualScroll {
		c.scrollRestoration = "manual"
		pos = nil
	}
	oldHref := c.href()
	oldFrag, oldHas := fragmentOf(c.url, c.emptyFragment)
	h.idx = i
	nu := *e.url
	c.url = &nu
	c.emptyFragment = e.emptyFrag
	c.swURLChanged()
	c.historyState = c.restoreClassicState(e)
	if c == c.page.ctx {
		c.page.emit(NavigatedEvent{URL: c.href(), LoaderID: c.loaderID, Context: c, SameDocument: true})
	}
	c.emitFrame(FrameHistoryUpdated)
	c.updateTarget()
	c.navEntriesChanged("traverse", from, nil)
	newFrag, newHas := fragmentOf(c.url, c.emptyFragment)
	c.fireHistoryEvents(c.historyState, oldHref, c.href(), oldFrag != newFrag || oldHas != newHas)
	// popstate observes the old offset, the queued hashchange the restored one.
	if !intercepted && pos != nil && c.fullyActive() {
		c.scrollTo(documentElement(c.doc), pos[0], pos[1], "auto")
	}
}

// pushOrReplaceState is history.pushState/replaceState ("shared history
// push/replace state steps").
func (c *Context) pushOrReplaceState(call *js.Call, replace bool) {
	method := "pushState"
	if replace {
		method = "replaceState"
	}
	if !c.fullyActive() {
		c.throwDOM("SecurityError", "Failed to execute '"+method+"' on 'History': May not use a History object associated with a Document that is not fully active")
	}
	// A navigate listener can synchronously call replaceState, causing
	// another navigate event. Bound reentrancy, not sequential URL updates.
	if c.historyDepth >= 32 {
		c.throwDOM("SecurityError", "Too many nested history updates.")
	}
	c.historyDepth++
	defer func() { c.historyDepth-- }()
	state := call.Arg(0)
	if c.helpers.structuredClone != nil {
		v, err := c.helpers.structuredClone(js.Undefined, state)
		if err != nil {
			throwErr(err)
		}
		state = v
	}
	nu := *c.url
	emptyFrag := c.emptyFragment
	if raw := call.Arg(2); !isNullish(raw) {
		s := toStr(raw)
		u, err := c.resolve(s)
		if err != nil {
			c.throwDOM("SecurityError", "Failed to execute '"+method+"' on 'History': A history state object with URL '"+s+"' cannot be created in a document with origin '"+c.origin()+"'.")
		}
		if !canRewriteURL(c.url, u) {
			c.throwDOM("SecurityError", "Failed to execute '"+method+"' on 'History': A history state object with URL '"+u.String()+"' cannot be created in a document with origin '"+c.origin()+"' and URL '"+c.href()+"'.")
		}
		nu = *u
		emptyFrag = u.Fragment == "" && strings.HasSuffix(strings.TrimSpace(s), "#")
	}
	typ := "push"
	if replace {
		typ = "replace"
	}
	if !c.fireNavigate(navFire{typ: typ, url: &nu, emptyFrag: emptyFrag, sameDocument: true, classic: &state,
		cancelable: true, canIntercept: true}) {
		return
	}
	if c.fullyActive() {
		c.urlAndHistoryUpdate(&nu, emptyFrag, &state, replace, js.Undefined, nil)
	}
}

// stoppableLoad returns the context of a fetch of c's (a script or image) that
// window.stop() cancels; untrack (called on the event loop) forgets it.
func (c *Context) stoppableLoad() (context.Context, func()) {
	p := c.page
	ctx, cancel := context.WithCancel(c.resourceContext())
	if p.loads == nil {
		p.loads = map[*Context]map[int]context.CancelFunc{}
	}
	m := p.loads[c]
	if m == nil {
		for k := range p.loads {
			if k.disposed {
				delete(p.loads, k)
			}
		}
		m = map[int]context.CancelFunc{}
		p.loads[c] = m
	}
	p.loadSeq++
	id := p.loadSeq
	m[id] = cancel
	return ctx, func() {
		delete(m, id)
		if len(m) == 0 {
			delete(p.loads, c)
		}
		cancel()
	}
}

// stopLoading is window.stop() ("stop loading" the navigable): a pending
// navigation is dropped (and its navigate event aborted), and the
// document's requests in flight end as aborted.
func (c *Context) stopLoading() {
	if !c.fullyActive() {
		return
	}
	if c.refresh != nil {
		c.clearTimer(c.refresh.timer)
		c.refresh = nil
	}
	p := c.page
	if c.isTopTraversable() && p.ctx == c && p.navigating() {
		p.pendingNav = nil
		p.abortFetch()
	} else if f := c.bctx(); f != nil && f.ctx == c {
		if f.cancelNav != nil {
			f.cancelNavigation()
			f.stopDelay()
		}
		if f.element != nil && c.loadPending {
			f.stopDelay()
			c.abortFrameLoad()
		}
	}
	// An intercepted navigation can be waiting for a promise without
	// any network request in flight.
	c.navAbortOngoing(false)
	c.stopPrefetch()
	if loads := p.loads[c]; len(loads) > 0 {
		ids := make([]int, 0, len(loads))
		for id := range loads {
			ids = append(ids, id)
		}
		sort.Ints(ids)
		for _, id := range ids {
			if cancel := loads[id]; cancel != nil {
				delete(loads, id)
				cancel()
			}
		}
	}
	if c.nativeIfMade != nil {
		if fn, ok := assertFunction(jsGet(c.native(), "stopRequests")); ok { // netreq.go
			if _, err := fn(js.Undefined); err != nil {
				throwErr(err)
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Natives for navigation.js

func (c *Context) installNavigationNatives(n *js.Object) {
	if c.worker != nil {
		return
	}
	vm := c.realm()
	find := func(id string) *historyEntry {
		if c.disposed {
			return nil
		}
		return c.histFor().byID(id)
	}
	_ = n.Set("navEntries", newFn(vm, "navEntries", func(*js.Call) (js.Value, error) {
		list, _ := c.navEntries()
		out := make([]any, len(list))
		for i, e := range list {
			out[i] = c.navEntryInfo(e)
		}
		return toValue(vm, out).Object().Value(), nil
	}))
	_ = n.Set("navEntry", newFn(vm, "navEntry", func(call *js.Call) (js.Value, error) {
		if e := find(call.String(0)); e != nil {
			return c.navEntryInfo(e), nil
		}
		return js.Null, nil
	}))
	_ = n.Set("navIndexOf", newFn(vm, "navIndexOf", func(call *js.Call) (js.Value, error) {
		id := call.String(0)
		list, _ := c.navEntries()
		for i, e := range list {
			if e.id == id {
				return js.Int(int64(i)), nil
			}
		}
		return js.Int(-1), nil
	}))
	_ = n.Set("navCurrentId", newFn(vm, "navCurrentId", func(*js.Call) (js.Value, error) {
		if e := c.navCurrent(); e != nil {
			return js.Str(e.id), nil
		}
		return js.Null, nil
	}))
	// navCanGo(delta): canGoBack (-1) and canGoForward (1).
	_ = n.Set("navCanGo", newFn(vm, "navCanGo", func(call *js.Call) (js.Value, error) {
		e := c.navCurrent()
		if e == nil {
			return js.Bool(false), nil
		}
		h := c.histFor()
		i := h.idx + int(toInt(call.Arg(0)))
		return js.Bool(i >= 0 && i < len(h.entries) && h.entries[i].origin() == c.origin()), nil
	}))
	_ = n.Set("navGetState", newFn(vm, "navGetState", func(call *js.Call) (js.Value, error) {
		e := find(call.String(0))
		if e == nil || e.navState.isUndefined() {
			return js.Undefined, nil
		}
		return e.navState.in(c), nil
	}))
	_ = n.Set("navSetState", newFn(vm, "navSetState", func(call *js.Call) (js.Value, error) {
		if e := find(call.String(0)); e != nil {
			e.navState = newEntryState(call.Arg(1), c)
		}
		return js.Undefined, nil
	}))
	// Locate an error only on failure. For a rejected Error use its
	// creation site. For cancellation prefer the script calling stop()
	// or detaching the frame, falling back to the current document.
	_ = n.Set("navErrorInit", newFn(vm, "navErrorInit", func(call *js.Call) (js.Value, error) {
		file, line, col := errorPosition(call.String(0))
		if line == 0 || file == "" || strings.HasPrefix(file, "scout:") {
			file, line, col = c.callerPosition()
		}
		if file == "" {
			file = c.href()
		}
		o := vm.NewObject()
		_ = o.Set("filename", js.Str(file))
		_ = o.Set("lineno", js.Int(int64(line)))
		_ = o.Set("colno", js.Int(int64(col)))
		return o.Value(), nil
	}))
	_ = n.Set("navActive", newFn(vm, "navActive", func(*js.Call) (js.Value, error) { return js.Bool(c.fullyActive()), nil }))
	_ = n.Set("navLoadType", newFn(vm, "navLoadType", func(*js.Call) (js.Value, error) {
		if c.loadType != "" {
			return js.Str(c.loadType), nil
		}
		return js.Str("push"), nil
	}))
	_ = n.Set("navRedirectURL", newFn(vm, "navRedirectURL", func(call *js.Call) (js.Value, error) {
		w := c.parseURLW(call.String(0))
		if w == nil {
			return js.Undefined, js.DOMException("SyntaxError", "Invalid navigation redirect URL")
		}
		u := w.toNetURL()
		if !canRewriteURL(c.url, u) {
			return js.Undefined, js.DOMException("SecurityError", "The document cannot change its URL to the redirect destination")
		}
		return js.Str(hrefOf(u, w.hasFrag && w.frag == "")), nil
	}))
	// navNavigate(url, history, state, hasState): navigation.navigate().
	_ = n.Set("navNavigate", newFn(vm, "navNavigate", func(call *js.Call) (js.Value, error) {
		raw := call.String(0)
		u, err := c.resolve(raw)
		if err != nil {
			return js.Undefined, js.DOMException("SyntaxError", "Failed to execute 'navigate' on 'Navigation': Invalid URL '"+raw+"'.")
		}
		mode := call.String(1)
		req := &navRequest{url: u, method: http.MethodGet, referrer: c.navigationReferrer(nil), histIndex: -1,
			replace: mode == "replace", push: mode == "push", initiator: c,
			emptyFragment: u.Fragment == "" && strings.HasSuffix(raw, "#")}
		if call.Bool(3) {
			req.navState, req.navRealm = call.Arg(2), c
		}
		disabled := c.navDisabled()
		c.requestNavigation(req)
		return js.Bool(disabled), nil
	}))
	// navReload(state, hasState): navigation.reload().
	_ = n.Set("navReload", newFn(vm, "navReload", func(call *js.Call) (js.Value, error) {
		u := *c.url
		req := &navRequest{url: &u, method: http.MethodGet, histIndex: -1, reload: true, replace: true, initiator: c,
			emptyFragment: c.emptyFragment}
		if call.Bool(1) {
			req.navState, req.navRealm = call.Arg(0), c
		} else if cur := c.histFor().current(); cur != nil && !cur.navState.isUndefined() {
			req.navState, req.navRealm = cur.navState.pair(c)
		}
		c.requestNavigation(req)
		return js.Undefined, nil
	}))
	// navTraverseTo(key): navigation.traverseTo() once the key is known to
	// be another entry of the list.
	_ = n.Set("navTraverseTo", newFn(vm, "navTraverseTo", func(call *js.Call) (js.Value, error) {
		key := call.String(0)
		gone, _ := assertFunction(call.Arg(1))
		// Look up the destination in the traversal task. Until then a
		// second call for the same key shares the pending API tracker.
		c.queueTask(0, func() {
			// The navigate event and the history update are a single
			// operation. Defer promise reactions until both have run.
			c.queueMicrotask(func() {
				list, _ := c.navEntries()
				for _, e := range list {
					if e.key == key && e != c.histFor().current() {
						c.traverseTo(c.histFor(), e, false)
						return
					}
				}
				if _, err := gone(js.Undefined); err != nil {
					c.reportException(err)
				}
			})
		})
		return js.Undefined, nil
	}))
	// navCancelEvent(event) sets an event's canceled flag ("abort the
	// ongoing navigation" while it is dispatched).
	_ = n.Set("navCancelEvent", newFn(vm, "navCancelEvent", func(call *js.Call) (js.Value, error) {
		if o, ok := asObj(call.Arg(0)); ok {
			if es := c.events.Get(o); es != nil {
				es.defaultPrevented = true
			}
		}
		return js.Undefined, nil
	}))
}
