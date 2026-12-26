package browser

// Style invalidation: computed styles are kept across DOM mutations, and
// each mutation record drops only the styles it changes: those of the
// elements for which a rule matches otherwise than when they were styled
// (css_invalidate_rules.go), and of the elements below that read a
// declaration of these (css_invalidate_decls.go). So does a change of the
// hovered, pressed or focused element, of the target or of the state of a
// form control (cssStatesChanged). Other changes that are not DOM mutation
// records (slot assignment...), style sheet and viewport changes drop every
// style.
// Dropped styles are kept: cssStyleOf takes one back when its element still
// matches the same declarations and inherits from the same style
// (reuseStyle), with its computed values and the layout style mapped from
// them; children of an element whose new style only changes what they do
// not read keep theirs too (cssStandIn).

import (
	"cmp"
	"slices"
	"strings"

	"github.com/adrianliechti/scout/html"
)

// cssFeatures are the selector features that make a style depend on
// more than the element's own attributes and its ancestors.
type cssFeatures uint32

const (
	cssFeatNext        cssFeatures = 1 << iota // '+', :first-child, :only-child: the next element sibling
	cssFeatAllNext                             // '~', :nth-child()...: all following siblings
	cssFeatPrev                                // :last-child, :only-child: the previous element sibling
	cssFeatAllPrev                             // :nth-last-child()...: all preceding siblings
	cssFeatAttrNext                            // '+': a sibling's attributes, next sibling
	cssFeatAttrAllNext                         // '~', nth-child(of S): all following siblings
	cssFeatAttrAllPrev                         // nth-last-child(of S): all preceding siblings
	cssFeatEmpty                               // :empty: the parent's children
	cssFeatForm                                // :valid/:invalid/:default of forms: descendants
	cssFeatDir                                 // :dir(): text (dir=auto)
	cssFeatFormState                           // :checked, :placeholder-shown...: form state
	cssFeatDefined                             // :defined: custom element upgrades
	cssFeatHas                                 // :has(), including inside logical pseudo-classes
)

// cssSelFeatures returns the features of a compiled selector list.
func cssSelFeatures(l *selectorList) cssFeatures {
	if l == nil {
		return 0
	}
	var f cssFeatures
	for _, cs := range l.sels {
		run := 0 // consecutive sibling combinators
		for _, comb := range cs.combs {
			switch comb {
			case '+', '~':
				run++
				if comb == '~' || run > 1 {
					f |= cssFeatAllNext | cssFeatAttrAllNext
				} else {
					f |= cssFeatNext | cssFeatAttrNext
				}
			default:
				run = 0
			}
		}
		if cs.rel == '+' || cs.rel == '~' {
			f |= cssFeatAllNext | cssFeatAttrAllNext
		}
		for _, comp := range cs.comps {
			typ := ""
			for i := range comp.simples {
				if s := &comp.simples[i]; s.kind == skType {
					typ = s.lname
				}
			}
			for i := range comp.simples {
				s := &comp.simples[i]
				if s.kind != skPseudo {
					continue
				}
				switch s.pc {
				case pcFirstChild:
					f |= cssFeatNext
				case pcLastChild:
					f |= cssFeatPrev
				case pcOnlyChild:
					f |= cssFeatNext | cssFeatPrev
				case pcFirstOfType, pcNthOfType:
					f |= cssFeatAllNext
				case pcLastOfType, pcNthLastOfType:
					f |= cssFeatAllPrev
				case pcOnlyOfType:
					f |= cssFeatAllNext | cssFeatAllPrev
				case pcNthChild:
					f |= cssFeatAllNext
					if s.list != nil {
						f |= cssFeatAttrAllNext
					}
				case pcNthLastChild:
					f |= cssFeatAllPrev
					if s.list != nil {
						f |= cssFeatAttrAllPrev
					}
				case pcEmpty:
					f |= cssFeatEmpty
				case pcValid, pcInvalid, pcUserValid, pcUserInvalid:
					if typ == "" || typ == "form" || typ == "fieldset" {
						f |= cssFeatForm
					}
				case pcDefault:
					if typ != "option" {
						f |= cssFeatForm
					}
				case pcDir:
					f |= cssFeatDir
				case pcDefined:
					f |= cssFeatDefined
				case pcHas:
					f |= cssFeatHas
				}
				if cssStateOf(s.pc) == stateForm {
					f |= cssFeatFormState
				}
				f |= cssSelFeatures(s.list)
			}
		}
	}
	return f
}

// cssFeaturesInUse is the union of the features of the compiled scopes.
func (c *Context) cssFeaturesInUse(st *cssState) cssFeatures {
	f := c.cssUAScope().features
	for _, sc := range st.scopes {
		f |= sc.features
	}
	return f
}

// cssMutation updates the style cache after a DOM mutation record
// (queueMutation, after the change). inert reports that the change is out
// of the rendered tree, or that it changes no style: no selector's result
// changes (an attribute or a text change only).
func (c *Context) cssMutation(rec *mutationRecord) (inert bool) {
	st := c.css
	if st == nil {
		return false
	}
	if rec.target != nil && !c.isConnected(rec.target) {
		// a disconnected tree: no style is cached in it, and its <style>
		// elements are no tree's sheets (building a tree bottom-up must not
		// walk it at each step)
		if st.accounted == c.mutationVersion-1 {
			st.accounted = c.mutationVersion
		}
		return true
	}
	if st.accounted != c.mutationVersion-1 {
		// an earlier change drops every style already
		c.cssMutationSheets(rec)
		return false
	}
	st.accounted = c.mutationVersion
	if len(st.styles) == 0 && len(st.pseudoStyles) == 0 {
		// nothing cached: only sheet changes matter, and every dropped
		// style is matched again (its matched rules may no longer hold)
		st.matchKept = nil
		st.changedAll()
		c.cssMutationSheets(rec)
		return false
	}
	// (past a budget of dropped styles, dropping them all is cheaper)
	inv := cssInvalidator{c: c, st: st, all: st.dropAll, budget: 2*len(st.styles) + 1024}
	inv.record(rec)
	if inv.all {
		st.dropAll = true
	}
	inv.sheetsChanged()
	return inv.inert && !inv.all && len(inv.sheets) == 0
}

// cssMutationSheets only notes the trees whose style sheets a mutation may
// change.
func (c *Context) cssMutationSheets(rec *mutationRecord) {
	inv := cssInvalidator{c: c, st: c.css, scanOnly: true}
	inv.record(rec)
	inv.sheetsChanged()
}

func (inv *cssInvalidator) sheetsChanged() {
	for _, root := range inv.sheets {
		inv.c.cssTreeChanged(root)
	}
}

// sheet notes that the style sheets of a tree may have changed.
func (inv *cssInvalidator) sheet(root *html.Node) {
	if !slices.Contains(inv.sheets, root) {
		inv.sheets = append(inv.sheets, root)
	}
}

type cssInvalidator struct {
	c        *Context
	st       *cssState
	feat     cssFeatures
	all      bool         // drop every style
	sheets   []*html.Node // the trees whose style sheets may have changed
	scanOnly bool         // only look for sheet changes
	inert    bool         // the change cannot change what any selector matches
	ownDecls bool         // only the declarations of the element change (no selector's result)
	visits   int          // elements visited to drop styles
	budget   int
	slotted  map[*html.Node]bool     // the hosts whose children were dropped, and whether they kept their rules (dropSlotted)
	checked  map[cssAnchorCheck]bool // :has() checks in one change of element states
}

type cssAnchorCheck struct {
	element *html.Node
	anchor  *cssHasAnchor
}

func (inv *cssInvalidator) record(rec *mutationRecord) {
	c, t := inv.c, rec.target
	if t == nil {
		inv.all = true
		return
	}
	if !inv.scanOnly {
		inv.feat = c.cssFeaturesInUse(inv.st)
		if !inv.all {
			defer inv.hasAnchors(rec, nil)
		}
	}
	switch rec.typ {
	case "childList":
		if cssIsSheetOwner(t) {
			inv.sheet(rootOf(t)) // <style> text
			return
		}
		for _, n := range rec.removed {
			inv.drop(n, rootOf(t), false)
		}
		for _, n := range rec.added {
			inv.drop(n, rootOf(t), false)
		}
		if inv.scanOnly || inv.all {
			return
		}
		if t.Type == html.DocumentNode && c.shadowHosts.get(t) == nil {
			inv.all = true // the root element
			return
		}
		if inv.feat&(cssFeatForm|cssFeatFormState) != 0 {
			// the value of a textarea or option, the options of a select
			if own := isTag(t, "textarea", "option", "select", "datalist", "optgroup"); inv.formTrees(rec) || own {
				if own {
					inv.elementChanged(t)
				}
				inv.formChanged(t)
			}
		}
		if inv.all {
			return
		}
		// the siblings around the inserted or removed nodes
		var before, after *html.Node
		if len(rec.added) > 0 {
			before = rec.added[0].PrevSibling
			after = rec.added[len(rec.added)-1].NextSibling
		} else {
			before, after = rec.prev, rec.next
			if after == nil && before != nil && before.Parent == t {
				after = before.NextSibling
			}
			if before == nil && after == nil {
				after = t.FirstChild
			}
		}
		if inv.st.siblingReads && cssHasElement(rec.added, rec.removed) {
			for ch := t.FirstChild; ch != nil; ch = ch.NextSibling {
				if es := inv.st.styles[ch]; es != nil && es.siblings {
					inv.dropTree(ch)
				}
			}
		}
		const places = cssFeatNext | cssFeatAllNext | cssFeatPrev | cssFeatAllPrev
		if inv.feat&places != 0 && cssHasElement(rec.added, rec.removed) && !inv.placesChanged(t, before, after) {
			inv.siblings(before, after, inv.feat&cssFeatNext != 0, inv.feat&cssFeatAllNext != 0,
				inv.feat&cssFeatPrev != 0, inv.feat&cssFeatAllPrev != 0)
		}
		if inv.feat&cssFeatEmpty != 0 && t.Type == html.ElementNode && cssWasEmpty(rec) != cssIsEmpty(t) {
			inv.emptyChanged(t)
		}
	case "attributes":
		if t.Type != html.ElementNode {
			return
		}
		if cssIsSheetOwner(t) {
			inv.sheet(rootOf(t)) // media, type, rel, href...
			return
		}
		if cssIsMetaScheme(t) {
			inv.st.metaKnown = false // name, content: the page's color schemes
		}
		if isTag(t, "base") {
			inv.st.resets++ // the URLs in <style> elements
		}
		if inv.scanOnly || inv.all {
			return
		}
		// attr() read it
		read := inv.st.attrReads[strings.ToLower(rec.attrName)]
		if read {
			inv.dropTree(t)
		}
		reslot := true
		switch {
		case rec.attrName == "slot":
			inv.dropTree(t) // it may inherit from another slot now
		case rec.attrName == "name" && isTag(t, "slot"):
			inv.dropSlotted(rootOf(t), false)
		default:
			reslot = false
		}
		if rec.attrName == "style" && !inv.styleAttrRead(t, rec) {
			// only the element's own declarations change
			inv.ownDecls = true
			if !inv.styleAttr(t) {
				inv.dropInherited(t)
			}
			return
		}
		if inv.feat&(cssFeatForm|cssFeatFormState) != 0 && inv.formy(t) {
			// any attribute may change the element's validity or state
			if isTag(t, "input") && cssInputGroupChanged(t, rec) ||
				rec.attrName == "form" || rec.attrName == "id" && isTag(t, "form") {
				inv.all = true // radio groups, default buttons, form owners
				return
			}
			inv.elementChanged(t)
			inv.formChanged(t)
			return
		}
		names, only := inv.attrNames(t, rec)
		if only && len(names) == 0 {
			inv.inert = !reslot && !read // no selector reads it, in :has() neither
			return
		}
		if !only || !inv.namesChanged(t, names) {
			inv.elementChanged(t)
		}
	case "characterData":
		p := t.Parent
		if p == nil {
			return
		}
		if cssIsSheetOwner(p) {
			inv.sheet(rootOf(p))
			return
		}
		if inv.scanOnly || inv.all {
			return
		}
		// text is read by :dir() of a dir=auto element, :empty (whether
		// there is any), and form controls
		inv.inert = true
		if a := cssDirAutoOf(t); a != nil && inv.feat&cssFeatDir != 0 {
			inv.inert = false
			inv.elementChanged(a)
		}
		old := ""
		if rec.oldValue != nil {
			old = *rec.oldValue
		}
		switch {
		case p.Type != html.ElementNode:
		case isTag(p, "textarea", "option"):
			inv.inert = false
			inv.elementChanged(p)
		case inv.feat&cssFeatEmpty != 0 && (old == "") != (t.Data == ""):
			inv.inert = false
			inv.emptyChanged(p)
		}
		if isTag(p, "textarea", "option") && inv.feat&(cssFeatForm|cssFeatFormState) != 0 {
			inv.formChanged(p)
		}
	default:
		inv.all = true
	}
}

// cssInputGroupChanged reports whether a mutation can change the state
// of other inputs, including controls outside the form. Setting the name
// or type of a text field only requires the ordinary control invalidation.
func cssInputGroupChanged(n *html.Node, rec *mutationRecord) bool {
	typ := inputType(n)
	if typ == "radio" {
		return true
	}
	if rec.attrName != "type" {
		return false
	}
	old := ""
	if rec.oldValue != nil {
		old = strings.ToLower(*rec.oldValue)
	}
	return old == "radio" || old == "submit" || old == "image" || typ == "submit" || typ == "image"
}

// formy reports whether an element's validity or form state may depend on
// its attributes, or those of a form or fieldset on it.
func (inv *cssInvalidator) formy(e *html.Node) bool {
	return e.Type == html.ElementNode && e.Namespace == "" && (isTag(e, "input", "select", "option", "optgroup", "textarea",
		"button", "form", "fieldset", "output", "object", "datalist") || inv.c.isFACE(e))
}

// formTrees reports whether the trees a childList record inserted or
// removed have form-associated elements, and drops the styles of the forms
// those name by their form attribute.
func (inv *cssInvalidator) formTrees(rec *mutationRecord) bool {
	found := false
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if inv.formy(n) {
			found = true
			if id, ok := getAttr(n, "form"); ok && rec.target != nil {
				if f := findFirst(rootOf(rec.target), func(x *html.Node) bool { return isTag(x, "form") && attr(x, "id") == id }); f != nil {
					inv.elementChanged(f)
				}
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	for _, list := range [2][]*html.Node{rec.added, rec.removed} {
		for _, n := range list {
			walk(n)
		}
	}
	return found
}

// formChanged drops the styles that the validity or state of a form
// control (or of the controls below e) may change: those of the select or
// datalist it is in, its form and fieldset ancestors (whose :valid,
// :invalid and :default read their controls) and its form owner.
func (inv *cssInvalidator) formChanged(e *html.Node) {
	for p := e; p != nil && p.Type == html.ElementNode; p = p.Parent {
		if p != e && isTag(p, "select", "datalist") || inv.feat&cssFeatForm != 0 && isTag(p, "form", "fieldset") {
			inv.elementChanged(p)
		}
	}
	if inv.feat&cssFeatForm != 0 {
		if f := inv.c.formOwner(e); f != nil {
			inv.elementChanged(f)
		}
	}
}

// cssDirAutoOf returns the element whose directionality the data of a text
// node may decide: its nearest ancestor with a dir attribute, when that is
// auto (or a <bdi> without one).
func cssDirAutoOf(t *html.Node) *html.Node {
	for p := t.Parent; p != nil && p.Type == html.ElementNode; p = p.Parent {
		if p.Namespace != "" {
			continue
		}
		switch d := strings.ToLower(strings.TrimSpace(attr(p, "dir"))); {
		case d == "auto" || d == "" && isTag(p, "bdi"):
			return p
		case d == "ltr" || d == "rtl":
			return nil
		}
	}
	return nil
}

// attrNames returns the names (".class", "#id", "[attr", lowercased) of
// what an attribute change changed that some selector reads: a class or id
// one names, an attribute one compares and gets another result for. only
// is false when pseudo-classes, presentational hints or style attributes
// may read it too.
func (inv *cssInvalidator) attrNames(t *html.Node, rec *mutationRecord) (names []string, only bool) {
	name := rec.attrName
	old := ""
	if rec.oldValue != nil {
		old = *rec.oldValue
	}
	cur, has := getAttr(t, name)
	if rec.oldValue != nil && has && old == cur {
		return nil, true // set to the same value (an empty value is not an absent one)
	}
	if inv.st.hiding != nil && inv.st.hides(t.Data, name, old) != inv.st.hides(t.Data, name, cur) {
		return nil, false // a simple element hiding rule changed its match
	}
	add := func(kind byte, name string) {
		if name = strings.ToLower(name); inv.refHas(kind, name) {
			if key := string(kind) + name; !slices.Contains(names, key) {
				names = append(names, key)
			}
		}
	}
	lname := strings.ToLower(name)
	if inv.attrSelsChange(lname, old, rec.oldValue != nil, cur, has) {
		names = append(names, "["+lname)
	}
	switch name {
	case "class":
		cssEachToken(old, func(tok string) {
			if !cssHasToken(cur, tok) {
				add('.', tok)
			}
		})
		cssEachToken(cur, func(tok string) {
			if !cssHasToken(old, tok) {
				add('.', tok)
			}
		})
		return names, true
	case "id":
		add('#', old)
		add('#', cur)
		return names, true
	}
	if strings.HasPrefix(lname, "data-") || strings.HasPrefix(lname, "aria-") || strings.HasPrefix(lname, "on") {
		return names, true
	}
	switch lname {
	case "role", "title", "alt", "src", "srcset", "sizes", "loading", "decoding", "tabindex", "draggable",
		"translate", "spellcheck", "autocomplete", "autocapitalize", "itemprop", "itemscope", "itemtype",
		"itemid", "itemref", "nonce", "integrity", "crossorigin", "referrerpolicy", "fetchpriority",
		"target", "download", "ping", "rel", "hreflang", "allow", "sandbox", "poster", "preload",
		"autoplay", "controls", "loop", "muted", "playsinline", "enterkeyhint", "inputmode", "accesskey":
		return names, true
	}
	if t.Namespace == "svg" && !svgStyleAttr(t, name) {
		return names, true // (the drawing's: transform, d, points...)
	}
	return names, false
}

// cssRefs are the class names and ids selectors name, and their attribute
// selectors by attribute name (ASCII-lowercased).
type cssRefs struct {
	classes, ids map[string]int
	attrs        map[string][]*simpleSel
	n, has       int // estimated ordinary and :has() references in the index
}

func newCSSRefs() *cssRefs {
	return &cssRefs{classes: map[string]int{}, ids: map[string]int{}, attrs: map[string][]*simpleSel{}}
}

// Selector matching already folded ASCII class and attribute names.
// Invalidation also folds non-ASCII names conservatively.
func cssRefName(s *simpleSel) string {
	if s.lname != "" && isASCII(s.lname) {
		return s.lname
	}
	return strings.ToLower(s.name)
}

// add collects the names of a selector list.
func (r *cssRefs) add(l *selectorList) {
	r.collect(l, 1)
}

// Names inside :has() and shadow selectors still affect invalidation.
// Their references use separate keys, so omit them from ordinary bucket sizes.
func (r *cssRefs) collect(l *selectorList, count int) {
	if l == nil {
		return
	}
	for _, cs := range l.sels {
		for _, comp := range cs.comps {
			for i := range comp.simples {
				s := &comp.simples[i]
				switch s.kind {
				case skClass:
					r.classes[cssRefName(s)] += count
					r.n += count
				case skID:
					r.ids[cssRefName(s)] += count
					r.n += count
				case skAttr:
					ln := cssRefName(s)
					r.attrs[ln] = append(r.attrs[ln], s)
					r.n += count
				}
				if s.list != nil {
					switch s.pc {
					case pcHas:
						r.has += count
						r.collect(s.list, 0)
					case pcHostFn, pcHostContext:
						r.collect(s.list, 0)
					default:
						r.collect(s.list, count)
					}
				}
			}
		}
	}
}

// refHas reports whether a compiled scope's selectors name a class ('.')
// or an id ('#'), given lowercased.
func (inv *cssInvalidator) refHas(kind byte, name string) bool {
	has := func(r *cssRefs) bool {
		if r == nil {
			return false
		}
		if kind == '.' {
			_, ok := r.classes[name]
			return ok
		}
		_, ok := r.ids[name]
		return ok
	}
	if has(inv.c.cssUAScope().refs) {
		return true
	}
	for _, sc := range inv.st.scopes {
		if has(sc.refs) {
			return true
		}
	}
	return false
}

// attrSelsChange reports whether an attribute selector naming the
// attribute (lname) matches one of its values and not the other: a
// [class*=icon] does not make every class change matter. (The values are
// compared both ways of case, as the element's namespace decides that.)
func (inv *cssInvalidator) attrSelsChange(lname, old string, had bool, cur string, has bool) bool {
	change := func(r *cssRefs) bool {
		if r == nil {
			return false
		}
		for _, s := range r.attrs[lname] {
			for _, ci := range [2]bool{false, true} {
				if (had && selAttrValueMatches(s, old, ci)) != (has && selAttrValueMatches(s, cur, ci)) {
					return true
				}
			}
		}
		return false
	}
	if change(inv.c.cssUAScope().refs) {
		return true
	}
	for _, sc := range inv.st.scopes {
		if change(sc.refs) {
			return true
		}
	}
	return false
}

func cssEachToken(v string, fn func(string)) {
	for i := 0; i < len(v); {
		for i < len(v) && selIsSpace(v[i]) {
			i++
		}
		j := i
		for j < len(v) && !selIsSpace(v[j]) {
			j++
		}
		if j > i {
			fn(v[i:j])
		}
		i = j
	}
}

func cssHasToken(v, tok string) bool {
	found := false
	cssEachToken(v, func(t string) {
		if t == tok {
			found = true
		}
	})
	return found
}

// cssHasAnchor is a compound with :has(): the tag, id, classes and
// attribute names an element needs to be its anchor (ASCII-lowercased),
// and how far its relative selectors reach from it.
type cssHasAnchor struct {
	tag, id string
	classes []string
	attrs   []string
	// how far a relative selector reaches along the following siblings
	// (+ + is 2): 0 none, -1 all (~)
	reach int
	// how many levels down a relative selector reaches (> > is 2): -1 any
	// (a descendant combinator, a nested :has())
	depth int
	// next: a sibling combinator follows the compound (the styles of the
	// anchor's following siblings depend on its :has()); up: an argument
	// reads what an insertion changes one level up (:empty, the state of a
	// select or textarea)
	next, up bool
	host     bool            // a shadow host (:host)
	args     *cssHasArgs     // what its :has() arguments read
	lists    []*selectorList // these arguments (cssRefIndex.has)
}

// cssHasArgs is what the arguments of a :has() read: the classes, ids
// and attributes they name, and whether they read other attributes through
// pseudo-classes or depend on where elements are (sibling combinators,
// :empty, :nth-child()...).
type cssHasArgs struct {
	classes, ids          map[string]bool
	attrs                 []cssHasAttr
	attrState, structural bool
	text                  bool // :dir(), which dir=auto reads from text
	outside               bool // a selector inside an argument may start outside the anchor
	outsideTree           bool // a tree edit can change that part of the selector
	// :valid, :checked, :placeholder-shown...: form state, which the text
	// of a textarea or option and the options of a select change too
	form bool
	// The compounds that read element states (1<<stateHover...).
	states []cssHasState
}

type cssHasAttr struct {
	name string
	comp *compoundSel // what else the element with this attribute has to match
}

type cssHasState struct {
	mask uint8
	comp *compoundSel
}

// collectHas adds the anchors of the :has() of a selector list to the
// scope.
func (sc *cssScope) collectHas(l *selectorList) {
	sc.hasAnchors = cssCollectHas(l, &cssHasAnchor{}, sc.hasAnchors)
}

// cssCollectHas adds the anchors of the :has() of a selector list. outer
// is what is known of the element the list's subjects are: for the list of
// an :is(), :where() or :not(), the keys of its compound (the anchor of a
// :has() in a subject compound has them too) and whether a sibling
// combinator follows it; for a :has() or :nth-child(of) argument, nothing
// but that following siblings may count.
func cssCollectHas(l *selectorList, outer *cssHasAnchor, out []cssHasAnchor) []cssHasAnchor {
	if l == nil {
		return out
	}
	other := &cssHasAnchor{next: true}
	for _, cs := range l.sels {
		for ci, comp := range cs.comps {
			var keys cssHasAnchor
			keys.addKeys(comp)
			if ci < len(cs.comps)-1 {
				keys.next = cs.combs[ci] == '+' || cs.combs[ci] == '~'
			} else {
				keys.tag = cmp.Or(keys.tag, outer.tag)
				keys.id = cmp.Or(keys.id, outer.id)
				keys.classes = append(keys.classes, outer.classes...)
				keys.attrs = append(keys.attrs, outer.attrs...)
				keys.next = outer.next
				keys.host = keys.host || outer.host
			}
			var a *cssHasAnchor
			for i := range comp.simples {
				s := &comp.simples[i]
				if s.kind != skPseudo || s.list == nil {
					continue
				}
				switch s.pc {
				case pcHas:
					if a == nil {
						a = &cssHasAnchor{tag: keys.tag, id: keys.id, classes: keys.classes, attrs: keys.attrs, next: keys.next, host: keys.host,
							args: &cssHasArgs{classes: map[string]bool{}, ids: map[string]bool{}}}
					}
					for _, rel := range s.list.sels {
						reach, depth := cssSiblingReach(rel), rel.maxDepth
						if cssSelReads(rel, pcHas) || cssSelReads(rel, pcDir) || cssSelReads(rel, pcValid) ||
							cssSelReads(rel, pcInvalid) || cssSelReads(rel, pcUserValid) || cssSelReads(rel, pcUserInvalid) ||
							cssSelReads(rel, pcDefault) {
							// a nested :has() reaches further; dir=auto reads text
							// below the element, a form's validity its controls
							reach, depth = -1, -1
						}
						if reach < 0 || a.reach < 0 {
							a.reach = -1
						} else if reach > a.reach {
							a.reach = reach
						}
						if depth < 0 || a.depth < 0 {
							a.depth = -1
						} else if depth > a.depth {
							a.depth = depth
						}
						// the :empty of the parent of inserted nodes changes, and the
						// state of a select, textarea or option whose contents do
						a.up = a.up || cssSelReads(rel, pcEmpty) || cssSelReads(rel, pcChecked) ||
							cssSelReads(rel, pcPlaceholderShown) || cssSelReads(rel, pcIndeterminate)
					}
					a.args.add(s.list, nil)
					a.lists = append(a.lists, s.list)
					out = cssCollectHas(s.list, other, out)
				case pcIs, pcWhere, pcNot:
					out = cssCollectHas(s.list, &keys, out)
				default:
					out = cssCollectHas(s.list, other, out)
				}
			}
			if a != nil {
				out = append(out, *a)
			}
		}
	}
	return out
}

// cssSelReads reports whether a selector has the pseudo-class pc, in its
// arguments too.
func cssSelReads(cs *complexSel, pc pcKind) bool {
	for _, comp := range cs.comps {
		for i := range comp.simples {
			s := &comp.simples[i]
			if s.kind != skPseudo {
				continue
			}
			if s.pc == pc {
				return true
			}
			if s.list != nil {
				for _, inner := range s.list.sels {
					if cssSelReads(inner, pc) {
						return true
					}
				}
			}
		}
	}
	return false
}

// addKeys collects the tag, id, classes and attribute names a compound
// requires (lowercased).
func (k *cssHasAnchor) addKeys(comp *compoundSel) {
	for i := range comp.simples {
		switch s := &comp.simples[i]; s.kind {
		case skType:
			if s.lname != "*" {
				k.tag = s.lname
			}
		case skID:
			k.id = strings.ToLower(s.name)
		case skClass:
			k.classes = append(k.classes, strings.ToLower(s.name))
		case skAttr:
			k.attrs = append(k.attrs, strings.ToLower(s.name))
		case skPseudo:
			k.host = k.host || s.pc == pcHost || s.pc == pcHostFn || s.pc == pcHostContext
			// In :where(.group):has(...), only .group elements can
			// anchor the :has(). With a single alternative its subject
			// is required, even when it has combinators to its left.
			if (s.pc == pcWhere || s.pc == pcIs) && s.list != nil && len(s.list.sels) == 1 {
				comps := s.list.sels[0].comps
				k.addKeys(comps[len(comps)-1])
			}
		}
	}
}

// add collects what the relative selectors of a :has() read. An argument
// of :is(), :where() or :not() has the same subject as its outer compound,
// so in [role]:not([hidden]) a change of hidden only matters on [role].
func (h *cssHasArgs) add(l *selectorList, outer *compoundSel) {
	for _, cs := range l.sels {
		for _, c := range append([]byte{cs.rel}, cs.combs...) {
			if c == '+' || c == '~' {
				h.structural = true
			}
		}
		for j, comp := range cs.comps {
			required := comp
			if outer != nil && j == len(cs.comps)-1 {
				required = outer
			}
			var states uint8
			for i := range comp.simples {
				switch s := &comp.simples[i]; s.kind {
				case skID:
					h.ids[strings.ToLower(s.name)] = true
				case skClass:
					h.classes[strings.ToLower(s.name)] = true
				case skAttr:
					h.attrs = append(h.attrs, cssHasAttr{strings.ToLower(s.name), required})
				case skPseudo:
					switch s.pc {
					case pcHas, pcEmpty, pcFirstChild, pcLastChild, pcOnlyChild, pcFirstOfType, pcLastOfType, pcOnlyOfType,
						pcNthChild, pcNthLastChild, pcNthOfType, pcNthLastOfType:
						h.structural = true
					case pcDir:
						h.attrState, h.text = true, true
					case pcValid, pcInvalid, pcUserValid, pcUserInvalid, pcDefault, pcChecked, pcPlaceholderShown,
						pcIndeterminate:
						h.attrState, h.form = true, true
					case pcIs, pcWhere, pcNot, pcNever, pcRoot, pcScope, pcDefined, pcHover, pcActive, pcFocus, pcFocusVisible,
						pcFocusWithin, pcHost, pcHostFn, pcHostContext:
						// their arguments count, and the states (cssStatesChanged)
					default:
						h.attrState = true // :disabled, :checked, :lang(), :open...: attributes
					}
					if g := cssStateOf(s.pc); g >= 0 {
						states |= 1 << g
					}
					if s.list != nil {
						var subject *compoundSel
						if s.pc == pcIs || s.pc == pcWhere || s.pc == pcNot {
							subject = required
						}
						for _, arg := range s.list.sels {
							if len(arg.combs) != 0 {
								h.outside = true
								h.outsideTree = h.outsideTree || !cssStaticAncestors(arg)
							}
						}
						h.add(s.list, subject)
					}
				}
			}
			if states != 0 {
				h.states = append(h.states, cssHasState{states, comp})
			}
		}
	}
}

// In :has(.x:not(.a > .b .y)), inserting or removing a subtree cannot
// change the .a > .b ancestors of an existing .y outside that subtree.
// The inserted/removed subtree itself is already checked along the path
// to its anchors. Sibling combinators and pseudo-classes such as
// :first-child on an ancestor still need the wider check.
func cssStaticAncestors(arg *complexSel) bool {
	for i, comb := range arg.combs {
		if comb != ' ' && comb != '>' {
			return false
		}
		for _, s := range arg.comps[i].simples {
			if s.kind == skPseudo {
				return false
			}
		}
	}
	return true
}

// cssMutation is what a mutation touched, for the arguments of :has():
// the attribute and the class tokens and ids that changed, or the tags,
// classes, ids and attribute names of the inserted and removed trees.
type cssMutation struct {
	typ                       string
	elems                     bool       // childList: elements were inserted or removed
	one                       *html.Node // the only element in a small change
	attr                      string
	tags, classes, ids, attrs map[string]bool
	states                    uint8 // not a mutation: these element states changed (cssHasArgs.states)
}

func newCSSMutation(rec *mutationRecord) *cssMutation {
	m := &cssMutation{typ: rec.typ}
	switch rec.typ {
	case "attributes":
		m.attr = strings.ToLower(rec.attrName)
		old := ""
		if rec.oldValue != nil {
			old = *rec.oldValue
		}
		switch m.attr {
		case "class":
			m.classes = map[string]bool{}
			cur := attr(rec.target, rec.attrName)
			for _, v := range [2][2]string{{old, cur}, {cur, old}} {
				cssEachToken(v[0], func(tok string) {
					if !cssHasToken(v[1], tok) {
						m.classes[strings.ToLower(tok)] = true
					}
				})
			}
		case "id":
			m.ids = map[string]bool{strings.ToLower(old): true, strings.ToLower(attr(rec.target, rec.attrName)): true}
		}
	case "childList":
		if len(rec.added)+len(rec.removed) == 1 {
			nodes := rec.added
			if len(nodes) == 0 {
				nodes = rec.removed
			}
			if n := nodes[0]; n.FirstChild == nil {
				m.elems, m.one = n.Type == html.ElementNode, n
				return m
			}
		}
		m.tags, m.classes, m.ids, m.attrs = map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
		var walk func(n *html.Node)
		walk = func(n *html.Node) {
			if n.Type == html.ElementNode {
				m.elems = true
				m.tags[strings.ToLower(selLocalName(n))] = true
				for _, a := range n.Attr {
					name := strings.ToLower(a.Key)
					m.attrs[name] = true
					switch name {
					case "id":
						m.ids[strings.ToLower(a.Val)] = true
					case "class":
						cssEachToken(a.Val, func(tok string) { m.classes[strings.ToLower(tok)] = true })
					}
				}
			}
			for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
				walk(ch)
			}
		}
		for _, list := range [2][]*html.Node{rec.added, rec.removed} {
			for _, n := range list {
				walk(n)
			}
		}
	}
	return m
}

// relevant reports whether a mutation may change what an argument of a
// :has() matches.
func (a *cssHasAnchor) relevant(m *cssMutation, target *html.Node) bool {
	h := a.args
	if m.states != 0 {
		// For :has(.button:hover) only a .button changing hover can
		// matter. Attribute changes are accounted for separately.
		for _, s := range h.states {
			if s.mask&m.states != 0 && cssMayMatch(s.comp, target, nil) {
				return true
			}
		}
		return false
	}
	switch m.typ {
	case "attributes":
		if h.attrState {
			return true
		}
		for _, attr := range h.attrs {
			if attr.name == m.attr && (m.attr == "class" || m.attr == "id" || cssMayMatch(attr.comp, target, []string{"[" + m.attr})) {
				return true
			}
		}
		return cssMapsMeet(h.classes, m.classes) || cssMapsMeet(h.ids, m.ids)
	case "childList":
		if h.structural || h.text || h.form {
			return true
		}
		// With only child and descendant combinators, an insertion
		// or removal can change the result only if the subtree has
		// a subject of the relative selector. In :has(> [role] .x)
		// adding [role] alone cannot change any anchor.
		if m.elems {
			for _, l := range a.lists {
				for _, rel := range l.sels {
					if m.mayContain(rel.comps[len(rel.comps)-1]) {
						return true
					}
				}
			}
		}
		return false
	case "characterData":
		return h.structural || h.text || h.form // text only matters to :empty, :dir() and form controls
	}
	return true
}

// mayContain checks necessary names only. They may belong to different
// elements in the subtree, in which case the selector is checked as usual.
func (m *cssMutation) mayContain(comp *compoundSel) bool {
	if m.one != nil {
		return cssMayMatch(comp, m.one, nil)
	}
	for i := range comp.simples {
		switch s := &comp.simples[i]; s.kind {
		case skType:
			if s.lname != "*" && !m.tags[s.lname] {
				return false
			}
		case skID:
			if !m.ids[strings.ToLower(s.name)] {
				return false
			}
		case skClass:
			if !m.classes[strings.ToLower(s.name)] {
				return false
			}
		case skAttr:
			if !m.attrs[strings.ToLower(s.name)] {
				return false
			}
		}
	}
	return true
}

func cssMapsMeet(a, b map[string]bool) bool {
	if len(b) < len(a) {
		a, b = b, a
	}
	for k := range a {
		if b[k] {
			return true
		}
	}
	return false
}

// cssSiblingReach returns how far a relative selector reaches along the
// anchor's following siblings: its leading sibling combinators (combinators
// after a descendant one reach into a sibling's or the anchor's subtree).
func cssSiblingReach(rel *complexSel) int {
	n := 0
	for i := -1; i < len(rel.combs); i++ {
		c := rel.rel
		if i >= 0 {
			c = rel.combs[i]
		}
		switch c {
		case '+':
			n++
		case '~':
			return -1
		default:
			return n
		}
	}
	return n
}

// matches reports whether e may be the anchor.
func (a *cssHasAnchor) matches(e *html.Node) bool {
	if a.tag != "" && !selEqualFold(selLocalName(e), a.tag) {
		return false
	}
	if a.id != "" && !selEqualFold(attr(e, "id"), a.id) {
		return false
	}
	if len(a.classes) > 0 {
		cls := attr(e, "class")
		for _, k := range a.classes {
			if !selHasToken(cls, k, true) {
				return false
			}
		}
	}
	for _, k := range a.attrs {
		if !hasAttrFold(e, k) {
			return false
		}
	}
	return true
}

// hasAttrFold reports whether e has an attribute named name (lowercased),
// in any case (SVG attributes keep theirs).
func hasAttrFold(e *html.Node, name string) bool {
	for _, a := range e.Attr {
		if a.Namespace == "" && strings.EqualFold(a.Key, name) {
			return true
		}
	}
	return false
}

// hasAnchors drops the styles that :has() may change after a mutation:
// those of the elements for which the rules with a :has() match otherwise,
// where these are from the anchors whose descendants (or siblings) changed.
// Like Blink, it first asks whether the change touches anything the
// arguments of :has() read, and an anchor is only looked for where its
// relative selectors reach from the change (m: what it touches, nil to find
// out).
func (inv *cssInvalidator) hasAnchors(rec *mutationRecord, m *cssMutation) {
	if inv.all || inv.scanOnly || inv.inert || inv.ownDecls {
		return
	}
	// the anchors whose arguments the mutation touches
	type anchor struct {
		*cssHasAnchor
		sc *cssScope
	}
	var anchors []anchor
	tree := rootOf(rec.target)
	add := func(sc *cssScope, own bool) {
		var outside []int
		for i := range sc.hasAnchors {
			if a := &sc.hasAnchors[i]; own || a.host {
				if m == nil {
					m = newCSSMutation(rec)
				}
				if !a.relevant(m, rec.target) {
					continue
				}
				if a.args.outside && (a.args.outsideTree || a.reach != 0 || a.host || m.typ == "attributes" || m.states != 0) {
					// In :has(.x:not([data-q] .y)), [data-q] can be
					// on or above the anchor. Check the subjects of
					// these rules anywhere in the tree.
					ix := sc.refIndex()
					if a.host || sc.stale || ix.wide[cssRefHas] {
						inv.all = true
						return
					}
					for _, l := range a.lists {
						for _, r := range ix.has[l] {
							outside = append(outside, r.entry)
						}
					}
					continue
				}
				anchors = append(anchors, anchor{a, sc})
			}
		}
		// Check the subjects of all the affected rules in a single walk.
		if len(outside) > 0 {
			w := inv.ruleWalk(sc, tree, "")
			w.below(tree, w.index(outside))
		}
	}
	add(inv.c.cssUAScope(), true)
	for root, sc := range inv.st.scopes {
		add(sc, root == tree)
	}
	walks := map[*cssScope]*cssRuleWalk{}
	if inv.all || len(anchors) == 0 {
		return
	}
	sibling := false
	for i := range anchors {
		sibling = sibling || anchors[i].reach != 0
	}
	// check drops e when it may be an anchor whose :has() changed: e an
	// ancestor of the change, level levels above it (dist 0), or a previous
	// sibling of the change or of one of its ancestors, dist elements
	// before it. An insertion or removal changes the :empty of its parent,
	// one level above the inserted or removed nodes.
	slack := 0
	if rec.typ != "attributes" {
		slack = 1
	}
	var dropped *html.Node
	check := func(e *html.Node, level, dist int) {
		for _, a := range anchors {
			if dist > 0 && (a.reach == 0 || a.reach > 0 && dist > a.reach) {
				continue
			}
			if a.depth >= 0 && level > a.depth && !(a.up && level <= a.depth+slack) {
				continue
			}
			if !a.matches(e) {
				continue
			}
			// A single pointer move can flip :hover on two long chains
			// of ancestors. Each check matches against the final state,
			// so follow the rules from a given anchor just once. Check
			// reach and depth first: a later flip may be closer.
			if m.states != 0 {
				key := cssAnchorCheck{e, a.cssHasAnchor}
				if inv.checked[key] {
					continue
				}
				if inv.checked == nil {
					inv.checked = make(map[cssAnchorCheck]bool)
				}
				inv.checked[key] = true
			}
			if ix := a.sc.refIndex(); !a.host && !a.sc.stale && !ix.wide[cssRefHas] {
				for _, l := range a.lists {
					if refs := ix.has[l]; len(refs) > 0 {
						w := walks[a.sc]
						if w == nil {
							w = inv.ruleWalk(a.sc, e, "")
							walks[a.sc] = w
						}
						w.follow(e, refs, nil)
					}
				}
				continue
			}
			if dropped != e {
				inv.dropTree(e)
				dropped = e
			}
			if a.next {
				for s := e.NextSibling; s != nil; s = s.NextSibling {
					if s.Type == html.ElementNode {
						inv.dropTree(s)
					}
				}
				return
			}
		}
	}
	checkPrev := func(s *html.Node, level int) {
		for dist := 1; s != nil; s = s.PrevSibling {
			if s.Type == html.ElementNode {
				check(s, level, dist)
				dist++
			}
		}
	}
	// the changed node, level 0: the inserted or removed nodes, the element
	// whose attributes changed, the changed text
	t := rec.target
	var first *html.Node // the lowest ancestor whose ancestors (and their previous siblings) may anchor
	level := 0           // first's
	switch rec.typ {
	case "childList":
		if t.Type == html.ElementNode {
			check(t, 1, 0)
		}
		if sibling {
			prev := rec.prev
			if len(rec.added) > 0 {
				prev = rec.added[0].PrevSibling
			}
			checkPrev(prev, 0)
		}
		first, level = t, 1
	case "attributes":
		first = t
	default:
		first, level = t.Parent, 1
		if first != nil && first.Type == html.ElementNode {
			check(first, 1, 0)
		}
	}
	for x := first; x != nil && x.Type == html.ElementNode; x, level = x.Parent, level+1 {
		if x != first {
			check(x, level, 0)
		}
		if sibling {
			checkPrev(x.PrevSibling, level)
		}
	}
}

// elementChanged drops the styles that depend on an element's attributes
// or children: its subtree and, for sibling selectors, its siblings'.
func (inv *cssInvalidator) elementChanged(e *html.Node) {
	inv.dropTree(e)
	f := inv.feat
	inv.siblings(e, e, f&cssFeatAttrNext != 0, f&cssFeatAttrAllNext != 0, false, f&cssFeatAttrAllPrev != 0)
}

// siblings drops the subtrees of the element siblings after `after`
// (inclusive) and before `before` (inclusive).
func (inv *cssInvalidator) siblings(before, after *html.Node, next, allNext, prev, allPrev bool) {
	if allNext || next {
		for s := after; s != nil; s = s.NextSibling {
			if s == before && before == after {
				continue // the changed element itself
			}
			if s.Type != html.ElementNode {
				continue
			}
			inv.dropTree(s)
			if !allNext {
				break
			}
		}
	}
	if allPrev || prev {
		for s := before; s != nil; s = s.PrevSibling {
			if s == after && before == after {
				continue
			}
			if s.Type != html.ElementNode {
				continue
			}
			inv.dropTree(s)
			if !allPrev {
				break
			}
		}
	}
}

// cssHasElement reports whether one of the lists has an element.
func cssHasElement(lists ...[]*html.Node) bool {
	for _, l := range lists {
		for _, n := range l {
			if n.Type == html.ElementNode {
				return true
			}
		}
	}
	return false
}

// cssIsEmpty reports whether :empty matches an element: no element and no
// non-empty text child.
func cssIsEmpty(n *html.Node) bool {
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if !cssEmptyChild(ch) {
			return false
		}
	}
	return true
}

func cssEmptyChild(ch *html.Node) bool {
	return ch.Type != html.ElementNode && (ch.Type != html.TextNode || ch.Data == "")
}

// cssWasEmpty reports whether the target of a childList record was empty
// before it: its children but the added ones, and the removed ones.
func cssWasEmpty(rec *mutationRecord) bool {
	added := map[*html.Node]bool{}
	for _, n := range rec.added {
		added[n] = true
	}
	for ch := rec.target.FirstChild; ch != nil; ch = ch.NextSibling {
		if !added[ch] && !cssEmptyChild(ch) {
			return false
		}
	}
	for _, n := range rec.removed {
		if !cssEmptyChild(n) {
			return false
		}
	}
	return true
}

// dropTree drops the cached styles of a subtree (with its shadow trees).
func (inv *cssInvalidator) dropTree(root *html.Node) { inv.drop(root, nil, false) }

// dropInherited drops the cached styles of a subtree after a change of the
// root's own declarations: below the root, the matched rules still hold
// (only what the elements inherit may change), so cssStyleOf does not
// match them again.
func (inv *cssInvalidator) dropInherited(root *html.Node) { inv.drop(root, nil, true) }

// styleAttrRead reports whether a change of the style attribute changes
// what a selector matches ([style] selectors).
func (inv *cssInvalidator) styleAttrRead(t *html.Node, rec *mutationRecord) bool {
	old := ""
	if rec.oldValue != nil {
		old = *rec.oldValue
	}
	cur, has := getAttr(t, "style")
	return inv.attrSelsChange("style", old, rec.oldValue != nil, cur, has)
}

// dropSlotted drops the cached styles of the elements that may be in the
// slots of a tree: the children of its shadow host.
func (inv *cssInvalidator) dropSlotted(tree *html.Node, kept bool) {
	host := inv.c.shadowHosts.get(tree)
	if was, done := inv.slotted[host]; host == nil || done && (kept || !was) {
		return
	}
	if inv.slotted == nil {
		inv.slotted = map[*html.Node]bool{}
	}
	inv.slotted[host] = kept
	for ch := host.FirstChild; ch != nil; ch = ch.NextSibling {
		if kept {
			inv.dropInherited(ch)
		} else {
			inv.dropTree(ch)
		}
	}
}

// drop drops the cached styles of a subtree. For one inserted in or removed
// from a tree (in), it also looks for <style> and <link> elements. kept
// keeps the matched rules of the elements below the root (dropInherited).
//
// Changes come in bursts with no style read in between: a list whose items
// are checked one after the other, each of which drops its siblings. So the
// subtrees dropped whole are remembered until a style is computed.
func (inv *cssInvalidator) drop(root, in *html.Node, kept bool) {
	sheets := in != nil
	if !sheets && (inv.all || inv.scanOnly) {
		return
	}
	c, st := inv.c, inv.st
	if _, done := st.cleared[root]; done && !sheets {
		return
	}
	visits := inv.visits
	depth := 0 // of shadow trees in the subtree
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if !sheets && inv.all {
			return
		}
		if n.Type == html.ElementNode {
			if _, done := st.cleared[n]; done && !sheets {
				return
			}
			if sheets && cssIsSheetOwner(n) {
				inv.sheet(in)
			}
			if sheets && cssIsMetaScheme(n) {
				st.metaKnown = false // the page's color schemes
			}
			if sheets && isTag(n, "base") {
				st.resets++ // the URLs in <style> elements
			}
			if !inv.scanOnly && !inv.all {
				if depth == 0 && isTag(n, "slot") {
					// slotted elements inherit from it (those of the shadow
					// trees in the subtree are in it too)
					if in != nil {
						inv.dropSlotted(in, false) // (others are assigned)
					} else {
						inv.dropSlotted(rootOf(n), kept)
					}
				}
				dropped := true
				if kept && n != root {
					st.dropKept(n)
				} else {
					dropped = st.dropStyles(n)
				}
				delete(st.blooms, n)
				// Insertions and removals must walk the whole subtree
				// for sheets anyway. Unstyled nodes in a new subtree
				// need not consume the budget for invalidating styles.
				if !sheets || dropped {
					inv.visits++
					if inv.visits > inv.budget {
						inv.all = true
					}
				}
			}
			if sr := c.shadowRoots.get(n); sr != nil {
				tree := in
				if sheets {
					in = sr
				}
				depth++
				walk(sr)
				depth--
				in = tree
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(root)
	if !kept && !inv.all && !inv.scanOnly && inv.visits-visits >= cssClearedMin {
		if st.cleared == nil {
			st.cleared = map[*html.Node]struct{}{}
		}
		st.cleared[root] = struct{}{}
	}
}

// cssClearedMin is the size of a subtree worth remembering as dropped.
const cssClearedMin = 4

// cssMaxStale bounds the dropped styles kept for reuse (removed elements
// add to them; layoutTree clears them after each layout pass).
const cssMaxStale = 1 << 17

// dropStyles moves the styles of n (and of its pseudo-elements, which
// inherit from it) to the dropped styles cssStyleOf may reuse.
func (st *cssState) dropStyles(n *html.Node) bool {
	delete(st.matchKept, n)
	st.changed(n)
	return st.moveStale(n)
}

// dropKept drops the styles of n keeping their matched rules: an
// ancestor's declarations changed, n's are the same (dropInherited). The
// mark covers every dropped style of n: one dropped by an earlier change
// that changed what matches leaves them all to be matched again.
func (st *cssState) dropKept(n *html.Node) {
	st.changed(n)
	_, had := st.staleStyles[n]
	had = had || len(st.stalePseudo[n]) > 0
	if !st.moveStale(n) || had && !st.matchKept[n] {
		return
	}
	if st.matchKept == nil {
		st.matchKept = map[*html.Node]bool{}
	}
	st.matchKept[n] = true
}

// moveStale moves the styles of n to the dropped styles, reporting whether
// it had any.
func (st *cssState) moveStale(n *html.Node) bool {
	es, ps := st.styles[n], st.pseudoStyles[n]
	if es == nil && ps == nil {
		return false
	}
	if st.staleStyles == nil || len(st.staleStyles) >= cssMaxStale {
		befores, rematch := st.befores, st.rematch // (not dropped styles to reuse)
		st.clearStale()
		st.befores, st.rematch = befores, rematch
		st.staleStyles = map[*html.Node]*cssElemStyle{}
		st.stalePseudo = map[*html.Node]map[string]*cssElemStyle{}
	}
	if es != nil {
		es.dropped = true
		st.staleStyles[n] = es
		delete(st.styles, n)
	}
	if ps != nil {
		for _, es := range ps {
			es.dropped = true
		}
		st.stalePseudo[n] = ps
		delete(st.pseudoStyles, n)
	}
	st.noteDropped(n)
	return true
}

// cssDirty is what a step for animations or transitions has to look at: the
// elements something may have styled anew since it last ran, in the order
// they changed. known is false when that is every element.
type cssDirty struct {
	known bool
	nodes []*html.Node
	in    map[*html.Node]bool
}

func (d *cssDirty) note(n *html.Node, limit int) {
	switch {
	case !d.known || d.in[n]:
	case len(d.nodes) >= limit:
		*d = cssDirty{} // (looking at every element is cheaper)
	default:
		if d.in == nil {
			d.in = map[*html.Node]bool{}
		}
		d.in[n] = true
		d.nodes = append(d.nodes, n)
	}
}

// take returns the elements (all: every one) and starts anew.
func (d *cssDirty) take() (nodes []*html.Node, all bool) {
	nodes, all = d.nodes, !d.known
	*d = cssDirty{known: true}
	return nodes, all
}

// changed notes that n may match other rules or inherit other values,
// whether or not it had a style.
func (st *cssState) changed(n *html.Node) {
	if st.animDirty.known || st.transDirty.known {
		limit := len(st.styles)/2 + 64
		st.animDirty.note(n, limit)
		st.transDirty.note(n, limit)
	}
}

// cssChangedTree notes every element rendered in a subtree as changed: with
// its shadow trees and the nodes its slots take.
func (c *Context) cssChangedTree(n *html.Node) {
	if n.Type != html.ElementNode {
		return
	}
	c.css.changed(n)
	if sr := c.shadowRoots.get(n); sr != nil {
		for ch := sr.FirstChild; ch != nil; ch = ch.NextSibling {
			c.cssChangedTree(ch)
		}
	}
	if isSlot(n) {
		for _, s := range c.slottables(n) {
			c.cssChangedTree(s)
		}
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		c.cssChangedTree(ch)
	}
}

// changedAll notes that every element may.
func (st *cssState) changedAll() {
	st.animDirty, st.transDirty = cssDirty{}, cssDirty{}
}

// cssMaxDropped bounds the dropped elements a restyle styles again: past
// it, it styles all.
const cssMaxDropped = 1 << 14

// noteDropped records that the styles of n were dropped (lyUpdate).
func (st *cssState) noteDropped(n *html.Node) {
	if st.droppedAll {
		return
	}
	if len(st.dropped) >= cssMaxDropped {
		st.dropped, st.droppedAll = nil, true
		return
	}
	st.dropped = append(st.dropped, n)
}

// takeDropped returns the elements whose styles were dropped since the
// last call (all: maybe any), and starts recording anew.
func (st *cssState) takeDropped() (dropped []*html.Node, all bool) {
	dropped, all = st.dropped, st.droppedAll
	st.dropped, st.droppedAll = nil, false
	return dropped, all
}

// clearStale forgets the dropped styles.
func (st *cssState) clearStale() {
	st.staleStyles, st.stalePseudo, st.standIns, st.matchKept = nil, nil, nil, nil
	st.befores, st.rematch = nil, false
}

// dropForRules clears the dropped styles as other rules (or another
// viewport) make every computed value of the cached and dropped styles
// stale, keeping the element styles as before-change styles when a sheet
// or style attribute declares transitions: an element changed since its
// style was last computed transitions from that style, as in a browser,
// whose next style change event still has it.
func (st *cssState) dropForRules() {
	var befores map[*html.Node]*cssElemStyle
	if st.transRules {
		befores = st.befores
		keep := func(n *html.Node, es *cssElemStyle) {
			if befores == nil {
				befores = make(map[*html.Node]*cssElemStyle, len(st.styles)+len(st.staleStyles))
			}
			if befores[n] == nil {
				es.dropped = true
				befores[n] = es
			}
		}
		for n, es := range st.staleStyles {
			keep(n, es)
		}
		for n, es := range st.styles {
			keep(n, es)
		}
	}
	st.clearStale()
	st.befores = befores
}

// keepStyles drops every cached style, keeping them for reuse.
func (st *cssState) keepStyles() {
	st.matchKept = nil // (a state or a sheet changes what matches)
	for n := range st.styles {
		st.dropStyles(n)
	}
	for n := range st.pseudoStyles {
		st.dropStyles(n)
	}
}

// cssIsSheetOwner reports whether n is a <style> or <link> element.
func cssIsSheetOwner(n *html.Node) bool {
	if n.Type != html.ElementNode {
		return false
	}
	switch n.Namespace {
	case "":
		return n.Data == "style" || n.Data == "link" && linkRel(n).stylesheet
	case "svg":
		return n.Data == "style"
	}
	return false
}

// Element states: :hover, :active, the :focus pseudo-classes and :target
// read the hovered, pressed and focused elements and the target (:checked,
// :valid and the like the state of controls: css_invalidate_form.go). When
// one of these changes, the state flips for the elements of one flat
// tree chain and not the other's, and only the styles that rules with the
// state decide from there change (cssStatesChanged): moving the mouse
// from one link to the next restyles the two links, not the document.

// The states, grouped by the elements whose matches can change.
const (
	stateHover = iota
	stateActive
	stateFocusWithin
	stateTargetWithin
	stateFocus // :focus, :focus-visible
	stateTarget
	stateForm // :checked, :valid, :placeholder-shown... (css_invalidate_form.go)
	stateDefined
	stateCount
)

// cssStateNames are the names of the states in a cssRefIndex.
var cssStateNames = [stateCount]string{":hover", ":active", ":focus-within", ":target-within", ":focus", ":target", ":form", ":defined"}

func cssStateOf(pc pcKind) int {
	switch pc {
	case pcHover:
		return stateHover
	case pcActive:
		return stateActive
	case pcFocusWithin:
		return stateFocusWithin
	case pcTargetWithin:
		return stateTargetWithin
	case pcFocus, pcFocusVisible:
		return stateFocus
	case pcTarget:
		return stateTarget
	case pcDefined:
		return stateDefined
	case pcChecked, pcDefault, pcIndeterminate, pcPlaceholderShown, pcValid, pcInvalid,
		pcUserValid, pcUserInvalid, pcInRange, pcOutOfRange:
		return stateForm
	}
	return -1
}

// cssDefinedChanged records an upgrade for the rules that read :defined.
// Before insertion the element has no styles, and may never be inserted.
func (c *Context) cssDefinedChanged(n *html.Node) {
	st := c.css
	if st == nil || st.scopes == nil || !c.isConnected(n) || c.cssFeaturesInUse(st)&cssFeatDefined == 0 {
		return
	}
	st.definitions++
	if len(st.definedChanged) >= cssMaxDropped {
		st.dropAll = true
		return
	}
	st.definedChanged = append(st.definedChanged, n)
}

// cssStatesChanged drops the styles that a change of the element states
// from those of the cache key old to key's may change (the keys being
// otherwise the same): for each element whose state flips, those of the
// elements for which a rule with that state matches otherwise. It reports
// false when it cannot tell.
func (c *Context) cssStatesChanged(st *cssState, old, key cssCacheKey) bool {
	k := old
	k.focused, k.shown, k.hovered, k.pressed, k.t, k.form = key.focused, key.shown, key.hovered, key.pressed, key.t, key.form
	k.definitions = key.definitions
	if k != key || st.formAll || st.dropAll || st.accounted != c.mutationVersion || st.scopes == nil {
		return false
	}
	defer st.hold()()
	st.looked = 0
	inv := cssInvalidator{c: c, st: st, budget: 2*len(st.styles) + 1024}
	// changed drops what the state g of e, which is another, decides
	changed := func(g int, e *html.Node) bool {
		if !inv.namesChanged(e, cssStateNames[g:g+1]) {
			return false
		}
		inv.hasAnchors(&mutationRecord{typ: "attributes", target: e}, &cssMutation{states: 1 << g})
		return !inv.all
	}
	for g, pair := range [...][2]*html.Node{
		stateHover: {old.hovered, key.hovered}, stateActive: {old.pressed, key.pressed},
		stateFocusWithin: {old.focused, key.focused}, stateTargetWithin: {old.t, key.t},
		stateFocus: {old.focused, key.focused}, stateTarget: {old.t, key.t},
	} {
		if pair[0] == pair[1] && (g != stateFocus || old.shown == key.shown) {
			continue
		}
		var flips []*html.Node
		switch g {
		case stateFocus, stateTarget:
			// :focus follows shadow hosts but only :focus-within and
			// :target-within follow the whole flat tree chain.
			for _, e := range pair {
				for e != nil && !slices.Contains(flips, e) {
					flips = append(flips, e)
					if g == stateTarget {
						break
					}
					e = c.shadowHosts.get(rootOf(e))
				}
			}
		default:
			flips = c.cssStateFlips(pair[0], pair[1])
		}
		for _, e := range flips {
			if c.isConnected(e) && !changed(g, e) {
				return false
			}
		}
	}
	for _, e := range c.cssFormReaders(st.takeFormChanged()) {
		if !changed(stateForm, e) {
			return false
		}
	}
	for _, e := range st.definedChanged {
		if c.isConnected(e) && !changed(stateDefined, e) {
			return false
		}
	}
	return true
}

// cssStateFlips returns the elements of the flat tree chain of a or the
// one of b (from the element up) that are not in both.
func (c *Context) cssStateFlips(a, b *html.Node) []*html.Node {
	in := map[*html.Node]bool{}
	for x := b; x != nil; x = c.selFlatParent(x) {
		in[x] = true
	}
	var out []*html.Node
	for x := a; x != nil; x = c.selFlatParent(x) {
		if in[x] {
			delete(in, x)
		} else if x.Type == html.ElementNode {
			out = append(out, x)
		}
	}
	for x := b; x != nil; x = c.selFlatParent(x) {
		if in[x] && x.Type == html.ElementNode {
			out = append(out, x)
		}
	}
	return out
}
