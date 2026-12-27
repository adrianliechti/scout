package browser

import (
	"bytes"
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/adrianliechti/scout/html"
)

// Inspection for developer tools (package devtools): what a web inspector
// shows of a document besides its DOM and script values, read without
// running page script. Everything here runs on the page's event loop
// (Page.Do).

// ---------------------------------------------------------------------------
// Styles

// ComputedStyle returns n's computed style: the properties
// getComputedStyle lists, by name, with their resolved values. It is nil
// for a node without a computed style (not an element, or not in a
// document).
func (c *Context) ComputedStyle(n *html.Node) [][2]string {
	if n == nil || n.Type != html.ElementNode || !c.cssHasComputedStyle(n) {
		return nil
	}
	out := make([][2]string, 0, len(cssComputedList))
	for _, name := range cssComputedList {
		out = append(out, [2]string{name, cssExposedValue(name, c.cssComputedValue(n, "", name))})
	}
	return out
}

// StyleRule is a declaration block that applies to an element, as a web
// inspector's styles pane shows it.
type StyleRule struct {
	// Origin is "inline" (the style attribute), "author" (a style sheet
	// of the document), "attributes" (presentational attributes such as
	// width or bgcolor) or "user-agent" (the browser's own style sheet).
	Origin string
	// Selector is the rule's selector as written ("" for inline styles and
	// attributes).
	Selector string
	// Source is the URL of the rule's style sheet, "" for one of a
	// <style> element (Owner).
	Source string
	Owner  *html.Node
	// Conditions are the at-rules the rule is nested in, outermost first:
	// "@media (min-width: 600px)", "@supports (display: grid)", "@layer
	// base", "@container card (width > 30em)".
	Conditions   []string
	Declarations []StyleDeclaration
}

// StyleDeclaration is a declaration of a StyleRule. Shorthands of which the
// rule sets all longhands are shown whole, as CSSStyleDeclaration.cssText
// serializes them.
type StyleDeclaration struct {
	Name, Value string
	Important   bool
	// Overridden: the declaration loses the cascade, to a declaration of
	// a rule with precedence (or, for an inherited declaration, to a value
	// the element or an ancestor nearer to it sets), for each longhand it
	// sets.
	Overridden bool
}

// InheritedStyles are the rules of an ancestor of an element with
// declarations of inherited properties, which the element may inherit.
type InheritedStyles struct {
	From  *html.Node
	Rules []StyleRule // the declarations of inherited properties only
}

// MatchedStyles returns the rules that apply to n, most precedent first, as
// a web inspector lists them (the style attribute first, the user agent's
// rules last); and the rules of its ancestors that set inherited
// properties, nearest ancestor first.
func (c *Context) MatchedStyles(n *html.Node) (rules []StyleRule, inherited []InheritedStyles) {
	if n == nil || n.Type != html.ElementNode || !c.cssHasComputedStyle(n) {
		return nil, nil
	}
	es := c.cssStyleOf(n, "")
	rules = c.styleRules(es, nil)
	var between []*cssElemStyle // the element and its ancestors nearer than the one at hand
	between = append(between, es)
	for p := c.cssInheritParent(n); p != nil && p.Type == html.ElementNode; p = c.cssInheritParent(p) {
		if !c.cssHasComputedStyle(p) {
			break
		}
		pes := c.cssStyleOf(p, "")
		if rs := c.styleRules(pes, between); len(rs) > 0 {
			inherited = append(inherited, InheritedStyles{From: p, Rules: rs})
		}
		between = append(between, pes)
	}
	return rules, inherited
}

// cssSheetOfRule returns the sheet with a rule that matches n: of the sheets
// that share it (css_contents.go) the one in the tree of n.
func (c *Context) cssSheetOfRule(r *cssRule, n *html.Node) *cssSheet {
	s := r.sheet
	if s == nil || s.contents == nil {
		return s
	}
	if sc := c.cssState().scopes[rootOf(n)]; sc != nil {
		for _, x := range sc.sheets {
			if x.contents == s.contents {
				return x
			}
		}
	}
	return s
}

// styleRules lists the rules matched by es in a styles pane's order. With
// nearer (es is an ancestor's style), only declarations of inherited
// properties are listed, overridden when one of nearer sets the property.
func (c *Context) styleRules(es *cssElemStyle, nearer []*cssElemStyle) []StyleRule {
	matched := es.baseMatched()
	order := make([]int, len(matched))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool {
		return cssKeyOf(&matched[order[j]], false).less(cssKeyOf(&matched[order[i]], false))
	})
	var out []StyleRule
	for _, i := range order {
		m := &matched[i]
		r := StyleRule{Origin: "author"}
		switch {
		case m.inline:
			r.Origin = "inline"
		case m.ua:
			r.Origin = "user-agent"
		case m.block.rule == nil:
			r.Origin = "attributes"
		}
		if rule := m.block.rule; rule != nil {
			r.Selector = ruleSelector(rule)
			r.Conditions = ruleConditions(rule)
			if s := c.cssSheetOfRule(rule, es.n); s != nil {
				for s.ownerRule != nil && s.ownerRule.sheet != nil && s.href == "" {
					s = s.ownerRule.sheet
				}
				r.Source, r.Owner = s.href, s.ownerNode
			}
		}
		for _, d := range blockDeclarations(m.block) {
			if nearer != nil && !cssInheritable(d.Name) {
				continue
			}
			d.Overridden = !c.declarationWins(es, m, d)
			if !d.Overridden && nearer != nil {
				for _, near := range nearer {
					if c.setsAny(near, declarationLonghands(m.block, d.Name)) {
						d.Overridden = true
						break
					}
				}
			}
			r.Declarations = append(r.Declarations, d)
		}
		if nearer != nil && len(r.Declarations) == 0 {
			continue
		}
		out = append(out, r)
	}
	return out
}

// ruleSelector is the selector of a style rule; a nested one's is its
// parent's.
func ruleSelector(r *cssRule) string {
	for r != nil && r.kind == cssRuleNestedDecls {
		r = r.parent
	}
	if r == nil {
		return ""
	}
	return r.selText
}

// ruleConditions lists the at-rules around a rule, outermost first.
func ruleConditions(r *cssRule) []string {
	var out []string
	for p := r.parent; p != nil; p = p.parent {
		var s string
		switch p.kind {
		case cssRuleMedia:
			if p.media != nil {
				s = "@media " + p.media.text()
			}
		case cssRuleSupports:
			s = "@supports " + p.condition
		case cssRuleLayerBlock:
			s = strings.TrimSpace("@layer " + p.name)
		case cssRuleContainer:
			s = "@container " + strings.TrimSpace(p.prelude)
		case cssRuleScope:
			s = strings.TrimSpace("@scope " + p.prelude)
		case cssRuleStartingStyle:
			s = "@starting-style"
		}
		if s != "" {
			out = append([]string{s}, out...)
		}
	}
	return out
}

// blockDeclarations lists a block's declarations, shorthands whole when the
// block sets all their longhands alike (as cssText does).
func blockDeclarations(b *cssDeclBlock) []StyleDeclaration {
	var out []StyleDeclaration
	done := map[string]bool{}
	for _, d := range b.decls {
		if done[d.name] {
			continue
		}
		if sh := cssExpandedShorthandOf(d.name); sh != "" && !b.descriptors {
			longs := cssBlockExpansion(sh)
			if v, imp, ok := b.shorthandValue(sh, longs); ok {
				out = append(out, StyleDeclaration{Name: sh, Value: cssExposedValue(sh, v), Important: imp})
				for _, l := range longs {
					done[l] = true
				}
				continue
			}
			if d.pending != nil {
				continue
			}
		}
		out = append(out, StyleDeclaration{Name: d.name, Value: cssExposedValue(d.name, d.value), Important: d.important})
		done[d.name] = true
	}
	return out
}

// declarationLonghands are the longhands a declaration of a block sets.
func declarationLonghands(b *cssDeclBlock, name string) []string {
	if strings.HasPrefix(name, "--") {
		return []string{name}
	}
	if longs := cssBlockExpansion(name); longs != nil {
		return longs
	}
	if longs := cssWholeShorthands[name]; longs != nil {
		var out []string
		for _, l := range longs {
			if b.index(l) >= 0 {
				out = append(out, l)
			}
		}
		return out
	}
	return []string{name}
}

// declarationWins reports whether a declaration of the matched block m
// wins the cascade of es for one of its longhands.
func (c *Context) declarationWins(es *cssElemStyle, m *cssMatched, d StyleDeclaration) bool {
	for _, l := range declarationLonghands(m.block, d.Name) {
		var w *cssMatched
		var ok bool
		if strings.HasPrefix(l, "--") {
			_, _, w, ok = es.cascaded(l, nil, false)
		} else {
			_, _, w, ok = c.cssDeclFor(es, l)
		}
		if ok && w.block == m.block {
			return true
		}
	}
	return false
}

// setsAny reports whether the cascade of es has a declaration, other than
// inherit, for one of props.
func (c *Context) setsAny(es *cssElemStyle, props []string) bool {
	for _, l := range props {
		var ex cssDecl
		var ok bool
		if strings.HasPrefix(l, "--") {
			ex, _, _, ok = es.cascaded(l, nil, false)
		} else {
			ex, _, _, ok = c.cssDeclFor(es, l)
		}
		if ok && !strings.EqualFold(strings.TrimSpace(ex.value), "inherit") && !strings.EqualFold(strings.TrimSpace(ex.value), "unset") {
			return true
		}
	}
	return false
}

// cssInheritable reports whether a property (or a shorthand of such) is
// inherited, so an element can show it inherited from an ancestor.
func cssInheritable(name string) bool {
	if strings.HasPrefix(name, "--") {
		return true
	}
	if p := cssProps[name]; p != nil && p.inherited {
		return true
	}
	for _, l := range cssBlockExpansion(name) {
		if p := cssProps[l]; p != nil && p.inherited {
			return true
		}
	}
	for _, l := range cssWholeShorthands[name] {
		if p := cssProps[l]; p != nil && p.inherited {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Web Storage

// StorageItems returns the items of the document's localStorage, or of its
// sessionStorage with session, in the order they were added.
func (c *Context) StorageItems(session bool) [][2]string {
	a := c.storageArea(session)
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([][2]string, len(a.keys))
	for i, k := range a.keys {
		out[i] = [2]string{k, a.items[k]}
	}
	return out
}

// SetStorageItem sets an item of the document's localStorage or
// sessionStorage, as a web inspector edits it: no storage event fires.
func (c *Context) SetStorageItem(session bool, key, value string) {
	if a := c.storageArea(session); a != nil {
		a.set(key, value)
	}
}

// RemoveStorageItem removes an item of localStorage or sessionStorage.
func (c *Context) RemoveStorageItem(session bool, key string) {
	if a := c.storageArea(session); a != nil {
		a.remove(key)
	}
}

// ClearStorage removes every item of localStorage or sessionStorage.
func (c *Context) ClearStorage(session bool) {
	if a := c.storageArea(session); a != nil {
		a.clear()
	}
}

func (c *Context) storageArea(session bool) *storageArea {
	if session {
		return c.sessionStorage
	}
	return c.localStorage
}

// ---------------------------------------------------------------------------
// IndexedDB

// IndexedDBDatabase is a committed IndexedDB database of an origin.
type IndexedDBDatabase struct {
	Name    string
	Version float64
	Stores  []IndexedDBStore // by name
}

// IndexedDBStore is an object store of an IndexedDB database.
type IndexedDBStore struct {
	Name          string
	KeyPath       string // "" none; a sequence of key paths joined by ", " in brackets
	AutoIncrement bool
	Indexes       []IndexedDBIndex
	Records       int
}

// IndexedDBIndex is an index of an object store.
type IndexedDBIndex struct {
	Name, KeyPath      string
	Unique, MultiEntry bool
}

// IndexedDBRecord is a record of an object store: its key and value,
// described as a web inspector shows them (a JavaScript literal such as
// {name: "Ann", tags: ["a", "b"]}).
type IndexedDBRecord struct {
	Key, Value string
}

// IndexedDB lists the IndexedDB databases of the document's origin, by
// name, as committed (without the changes of transactions not finished).
func (c *Context) IndexedDB() []IndexedDBDatabase {
	s := c.storage()
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	names := make([]string, 0, len(s.idb))
	for n := range s.idb {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]IndexedDBDatabase, 0, len(names))
	for _, name := range names {
		db := s.idb[name]
		d := IndexedDBDatabase{Name: name, Version: nnum(db.version)}
		for _, st := range db.stores {
			is := IndexedDBStore{
				Name:          nstr(nget(st.spec, "name")),
				KeyPath:       idbKeyPathString(nget(st.spec, "keyPath")),
				AutoIncrement: nget(st.spec, "autoIncrement") == true,
				Records:       len(st.records),
			}
			for _, ix := range nlist(nget(st.spec, "indexes")) {
				is.Indexes = append(is.Indexes, IndexedDBIndex{
					Name: nstr(nget(ix, "name")), KeyPath: idbKeyPathString(nget(ix, "keyPath")),
					Unique: nget(ix, "unique") == true, MultiEntry: nget(ix, "multiEntry") == true,
				})
			}
			d.Stores = append(d.Stores, is)
		}
		sort.Slice(d.Stores, func(i, j int) bool { return d.Stores[i].Name < d.Stores[j].Name })
		out = append(out, d)
	}
	return out
}

// IndexedDBRecords returns records of an object store in key order: count
// of them (all when count < 0) from the skip-th on, and how many there are.
func (c *Context) IndexedDBRecords(db, store string, skip, count int) ([]IndexedDBRecord, int, error) {
	s := c.storage()
	if s == nil {
		return nil, 0, errors.New("the document has no storage")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.idb[db]
	if d == nil {
		return nil, 0, errors.New("no database " + strconv.Quote(db))
	}
	var st *idbStore
	for _, x := range d.stores {
		if nstr(nget(x.spec, "name")) == store {
			st = x
		}
	}
	if st == nil {
		return nil, 0, errors.New("no object store " + strconv.Quote(store))
	}
	recs := make([]idbRecord, 0, len(st.records))
	for _, r := range st.records {
		recs = append(recs, r)
	}
	sort.Slice(recs, func(i, j int) bool { return idbCompareKeys(recs[i].key, recs[j].key) < 0 })
	total := len(recs)
	skip = max(0, min(skip, total))
	recs = recs[skip:]
	if count >= 0 && count < len(recs) {
		recs = recs[:count]
	}
	out := make([]IndexedDBRecord, len(recs))
	for i, r := range recs {
		out[i] = IndexedDBRecord{Key: idbDescribeKey(r.key), Value: describeStored(r.value)}
	}
	return out, total, nil
}

// DeleteIndexedDB deletes a database of the document's origin, as a web
// inspector does: connections the page has open keep their copy.
func (c *Context) DeleteIndexedDB(name string) {
	if s := c.storage(); s != nil {
		s.idbDelete(name)
	}
}

func idbKeyPathString(p any) string {
	switch p := p.(type) {
	case string:
		return p
	case []any:
		parts := make([]string, len(p))
		for i, x := range p {
			parts[i] = nstr(x)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	return ""
}

// The key types of idb.js's encoded keys ([type, value]), in key order.
const (
	idbKeyNumber = 1
	idbKeyDate   = 2
	idbKeyString = 3
	idbKeyBinary = 4
	idbKeyArray  = 5
)

func idbCompareKeys(a, b any) int {
	ea, eb := nlist(a), nlist(b)
	if len(ea) != 2 || len(eb) != 2 {
		return len(ea) - len(eb)
	}
	ta, tb := int(nnum(ea[0])), int(nnum(eb[0]))
	if ta != tb {
		return ta - tb
	}
	switch ta {
	case idbKeyNumber, idbKeyDate:
		x, y := nnum(ea[1]), nnum(eb[1])
		switch {
		case x < y:
			return -1
		case x > y:
			return 1
		}
		return 0
	case idbKeyString:
		return strings.Compare(nstr(ea[1]), nstr(eb[1]))
	case idbKeyBinary:
		x, _ := ea[1].([]byte)
		y, _ := eb[1].([]byte)
		return bytes.Compare(x, y)
	case idbKeyArray:
		x, y := nlist(ea[1]), nlist(eb[1])
		for i := 0; i < len(x) && i < len(y); i++ {
			if c := idbCompareKeys(x[i], y[i]); c != 0 {
				return c
			}
		}
		return len(x) - len(y)
	}
	return 0
}

func idbDescribeKey(k any) string {
	e := nlist(k)
	if len(e) != 2 {
		return "?"
	}
	switch int(nnum(e[0])) {
	case idbKeyNumber:
		return jsNumberString(nnum(e[1]))
	case idbKeyDate:
		return describeDate(nnum(e[1]))
	case idbKeyString:
		return strconv.Quote(nstr(e[1]))
	case idbKeyBinary:
		b, _ := e[1].([]byte)
		return "ArrayBuffer(" + strconv.Itoa(len(b)) + ")"
	case idbKeyArray:
		items := nlist(e[1])
		parts := make([]string, len(items))
		for i, x := range items {
			parts[i] = idbDescribeKey(x)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	return "?"
}

func jsNumberString(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case f == 0 && math.Signbit(f):
		return "-0"
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

func describeDate(ms float64) string {
	if math.IsNaN(ms) {
		return "Invalid Date"
	}
	return "Date(" + time.UnixMilli(int64(ms)).UTC().Format("2006-01-02T15:04:05.000Z") + ")"
}

// describeStored describes a value as N.storableEncode stored it
// ({root, objs, ports}, worker.js) in JavaScript literal syntax.
func describeStored(x any) string {
	objs := nlist(nget(x, "objs"))
	var b strings.Builder
	seen := map[int]bool{}
	var val func(v any, depth int)
	val = func(v any, depth int) {
		if b.Len() > 4000 {
			return
		}
		switch v := v.(type) {
		case nil:
			b.WriteString("null")
		case bool:
			b.WriteString(strconv.FormatBool(v))
		case float64:
			b.WriteString(jsNumberString(v))
		case string:
			b.WriteString(strconv.Quote(v))
		case *neutralObj:
			switch {
			case nget(v, "u") != nil:
				b.WriteString("undefined")
			case nget(v, "n") != nil:
				b.WriteString(nstr(nget(v, "n")) + "n")
			case nget(v, "r") != nil:
				i := int(nnum(nget(v, "r")))
				if i < 0 || i >= len(objs) {
					b.WriteString("?")
					return
				}
				if seen[i] || depth > 8 {
					b.WriteString("…")
					return
				}
				seen[i] = true
				record(nlist(objs[i]), depth, val, &b)
				delete(seen, i)
			default:
				b.WriteString("?")
			}
		default:
			b.WriteString("?")
		}
	}
	val(nget(x, "root"), 0)
	if b.Len() > 4000 {
		return b.String()[:4000] + "…"
	}
	return b.String()
}

// record describes a record of the storable encoding (worker.js's
// encodeCloned): ['O', keys, values], ['A', length, keys, values], ['D',
// time]...
func record(r []any, depth int, val func(any, int), b *strings.Builder) {
	if len(r) == 0 {
		b.WriteString("?")
		return
	}
	pairs := func(keys, vals []any, array bool) {
		for i, k := range keys {
			if i > 0 {
				b.WriteString(", ")
			}
			if !array {
				name := nstr(k)
				if jsIdentifier(name) {
					b.WriteString(name)
				} else {
					b.WriteString(strconv.Quote(name))
				}
				b.WriteString(": ")
			}
			if i < len(vals) {
				val(vals[i], depth+1)
			}
		}
	}
	switch nstr(r[0]) {
	case "O":
		if len(r) == 3 {
			b.WriteString("{")
			pairs(nlist(r[1]), nlist(r[2]), false)
			b.WriteString("}")
			return
		}
	case "A":
		if len(r) == 4 {
			b.WriteString("[")
			pairs(nlist(r[2]), nlist(r[3]), true)
			b.WriteString("]")
			return
		}
	case "D":
		if len(r) == 2 {
			b.WriteString(describeDate(nnum(r[1])))
			return
		}
	case "R":
		if len(r) == 3 {
			b.WriteString("/" + nstr(r[1]) + "/" + nstr(r[2]))
			return
		}
	case "M":
		if len(r) == 3 {
			keys, vals := nlist(r[1]), nlist(r[2])
			b.WriteString("Map(" + strconv.Itoa(len(keys)) + ") {")
			for i := range keys {
				if i > 0 {
					b.WriteString(", ")
				}
				val(keys[i], depth+1)
				b.WriteString(" => ")
				if i < len(vals) {
					val(vals[i], depth+1)
				}
			}
			b.WriteString("}")
			return
		}
	case "S":
		if len(r) == 2 {
			items := nlist(r[1])
			b.WriteString("Set(" + strconv.Itoa(len(items)) + ") {")
			pairs(items, items, true)
			b.WriteString("}")
			return
		}
	case "B":
		if len(r) == 2 {
			n, _ := r[1].([]byte)
			b.WriteString("ArrayBuffer(" + strconv.Itoa(len(n)) + ")")
			return
		}
	case "V":
		if len(r) == 5 {
			b.WriteString(nstr(r[1]) + "(" + jsNumberString(nnum(r[4])) + ")")
			return
		}
	case "E", "X":
		if len(r) >= 3 {
			name, msg := nstr(r[1]), nstr(r[2])
			if nstr(r[0]) == "X" {
				name, msg = nstr(r[2]), nstr(r[1])
			}
			b.WriteString(name + ": " + msg)
			return
		}
	case "F":
		if len(r) >= 4 {
			b.WriteString("File(" + strconv.Quote(nstr(r[3])) + ")")
			return
		}
	case "b":
		if len(r) >= 2 {
			n, _ := r[1].([]byte)
			b.WriteString("Blob(" + strconv.Itoa(len(n)) + ")")
			return
		}
	case "W":
		if len(r) == 2 {
			b.WriteString("Object(")
			val(r[1], depth+1)
			b.WriteString(")")
			return
		}
	case "I":
		if len(r) >= 4 {
			b.WriteString("ImageData(" + jsNumberString(nnum(r[2])) + "×" + jsNumberString(nnum(r[3])) + ")")
			return
		}
	case "G", "H":
		if len(r) >= 2 {
			b.WriteString(nstr(r[1]) + " {…}")
			return
		}
	}
	b.WriteString("{…}")
}

func jsIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if r == '_' || r == '$' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r > 0x7f || i > 0 && r >= '0' && r <= '9' {
			continue
		}
		return false
	}
	return true
}

// ---------------------------------------------------------------------------
// The origin private file system

// OPFSEntry is a file or a directory of an origin private file system.
type OPFSEntry struct {
	Name     string
	Dir      bool
	Size     int64 // a file's size; a directory's files' sizes
	Modified time.Time
	Children []OPFSEntry // a directory's entries, in creation order
}

// OPFS returns the root directory of the origin private file system of the
// document's storage (false when it has none: an opaque origin).
func (c *Context) OPFS() (OPFSEntry, bool) {
	s := c.storage()
	if s == nil {
		return OPFSEntry{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var walk func(n *opfsNode) OPFSEntry
	walk = func(n *opfsNode) OPFSEntry {
		e := OPFSEntry{Name: n.name, Dir: n.dir, Size: n.data.size, Modified: n.modified}
		for _, k := range n.kids {
			ke := walk(k)
			e.Size += ke.Size
			e.Children = append(e.Children, ke)
		}
		return e
	}
	return walk(s.root()), true
}

// ReadOPFSFile returns the contents and the MIME type (by its extension;
// "" unknown) of the file at path, the names of the directories from the
// root and the file's.
func (c *Context) ReadOPFSFile(path []string) ([]byte, string, error) {
	s := c.storage()
	if s == nil {
		return nil, "", errors.New("the document has no file system")
	}
	snap, e := s.opfsSnapshot(path)
	if e != "" {
		return nil, "", errors.New(e)
	}
	data, e := snap.read(0, snap.data.size)
	if e != "" {
		return nil, "", errors.New(e)
	}
	return data, snap.typ, nil
}

// RemoveOPFSEntry removes the file or directory (with its entries) at path.
// It fails for an entry a script has open for writing.
func (c *Context) RemoveOPFSEntry(path []string) error {
	s := c.storage()
	if s == nil {
		return errors.New("the document has no file system")
	}
	if len(path) == 0 {
		return errors.New("the root directory cannot be removed")
	}
	if e := s.opfsRemove(path[:len(path)-1], path[len(path)-1], true); e != "" {
		return errors.New(e)
	}
	return nil
}
