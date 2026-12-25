package browser

// CSSOM bindings: style sheets, rules, rule lists, media lists and
// declaration blocks.

import (
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

var cssRuleTypeNumbers = map[cssRuleKind]int{
	cssRuleStyle: 1, cssRuleImport: 3, cssRuleMedia: 4, cssRuleFontFace: 5, cssRulePage: 6, cssRuleKeyframes: 7,
	cssRuleKeyframe: 8, cssRuleMargin: 9, cssRuleNamespace: 10, cssRuleCounterStyle: 11, cssRuleSupports: 12,
	cssRuleFontFeatureValues: 14,
}

var cssRuleClassNames = map[cssRuleKind]string{
	cssRuleStyle: "CSSStyleRule", cssRuleImport: "CSSImportRule", cssRuleMedia: "CSSMediaRule",
	cssRuleFontFace: "CSSFontFaceRule", cssRulePage: "CSSPageRule", cssRuleKeyframes: "CSSKeyframesRule",
	cssRuleKeyframe: "CSSKeyframeRule", cssRuleNamespace: "CSSNamespaceRule", cssRuleSupports: "CSSSupportsRule",
	cssRuleLayerBlock: "CSSLayerBlockRule", cssRuleLayerStatement: "CSSLayerStatementRule",
	cssRuleContainer: "CSSContainerRule", cssRuleScope: "CSSScopeRule", cssRuleNestedDecls: "CSSNestedDeclarations",
	cssRuleCounterStyle: "CSSCounterStyleRule", cssRuleProperty: "CSSPropertyRule",
	cssRuleFontFeatureValues: "CSSFontFeatureValuesRule", cssRuleStartingStyle: "CSSStartingStyleRule",
	cssRuleFontPaletteValues: "CSSFontPaletteValuesRule", cssRuleViewTransition: "CSSViewTransitionRule",
	cssRulePositionTry: "CSSPositionTryRule", cssRuleMargin: "CSSMarginRule",
	cssRuleFunction: "CSSFunctionRule", cssRuleFunctionDecls: "CSSFunctionDeclarations",
}

// ---------------------------------------------------------------------------
// Wrappers

func (c *Context) cssSheetObject(s *cssSheet) js.Value {
	if s == nil {
		return js.Null
	}
	if s.obj != nil {
		return s.obj.Value()
	}
	o := c.classes()["CSSStyleSheet"].instance()
	s.obj = o
	c.cssState().sheetObjs.Set(o, s)
	return o.Value()
}

func (c *Context) cssSheetOf(v js.Value) *cssSheet {
	o, _ := asObj(v)
	if o == nil {
		return nil
	}
	return c.cssState().sheetObjs.Get(o)
}

func (c *Context) cssThisSheet(v js.Value) *cssSheet {
	if s := c.cssSheetOf(v); s != nil {
		return s
	}
	c.throwType("Illegal invocation")
	return nil
}

func (c *Context) cssRuleObject(r *cssRule) js.Value {
	if r == nil {
		return js.Null
	}
	if r.obj != nil {
		return r.obj.Value()
	}
	name := cssRuleClassNames[r.kind]
	cl := c.classes()[name]
	if cl == nil {
		cl = c.classes()["CSSRule"]
	}
	var o *js.Object
	if r.kind == cssRuleKeyframes {
		o = c.newDynamic(dynKindList, &cssKeyframesList{c: c, r: r}, cl.proto)
	} else {
		o = cl.instance()
	}
	r.obj = o
	c.cssState().ruleObjs.Set(o, r)
	return o.Value()
}

// A prototype change cannot give a rule the backing fields of another
// at-rule (such as a media list or a function's parameters).
func (c *Context) cssThisAtRule(v js.Value, kinds ...cssRuleKind) *cssRule {
	r := c.cssThisRule(v)
	if r.cssAtRule == nil || !slices.Contains(kinds, r.kind) {
		c.throwType("Illegal invocation")
	}
	return r
}

func (c *Context) cssThisRule(v js.Value) *cssRule {
	o, _ := asObj(v)
	if o != nil {
		if r := c.cssState().ruleObjs.Get(o); r != nil {
			return r
		}
	}
	c.throwType("Illegal invocation")
	return nil
}

// cssRuleList is a live CSSRuleList over a sheet's or a rule's children.
type cssRuleList struct {
	c     *Context
	rules func() []*cssRule
}

func (l *cssRuleList) Get(key string) js.Value {
	if i, err := strconv.Atoi(key); err == nil && strconv.Itoa(i) == key {
		rs := l.rules()
		if i >= 0 && i < len(rs) {
			return l.c.cssRuleObject(rs[i])
		}
		return js.Undefined
	}
	return js.Undefined
}
func (l *cssRuleList) Set(key string, val js.Value) bool { return false }
func (l *cssRuleList) Has(key string) bool {
	if i, err := strconv.Atoi(key); err == nil && strconv.Itoa(i) == key {
		return i >= 0 && i < len(l.rules())
	}
	return false
}
func (l *cssRuleList) Delete(key string) bool { return !l.Has(key) }
func (l *cssRuleList) Keys() []string {
	n := len(l.rules())
	keys := make([]string, n)
	for i := range keys {
		keys[i] = strconv.Itoa(i)
	}
	return keys
}

func (c *Context) cssRuleListObject(holder **js.Object, rules func() []*cssRule) *js.Object {
	if *holder != nil {
		return *holder
	}
	l := &cssRuleList{c: c, rules: rules}
	o := c.newDynamic(dynKindList, l, c.classes()["CSSRuleList"].proto)
	c.cssState().ruleLists.Set(o, l)
	*holder = o
	return o
}

func (c *Context) cssSheetRules(s *cssSheet) *js.Object {
	return c.cssRuleListObject(&s.rulesObj, s.own)
}

func (c *Context) cssChildRules(r *cssRule) *js.Object {
	return c.cssRuleListObject(&r.rulesObj, func() []*cssRule { return r.children })
}

// cssKeyframesList makes a CSSKeyframesRule indexable.
type cssKeyframesList struct {
	c *Context
	r *cssRule
}

func (k *cssKeyframesList) Get(key string) js.Value {
	if i, err := strconv.Atoi(key); err == nil && strconv.Itoa(i) == key {
		if i >= 0 && i < len(k.r.children) {
			return k.c.cssRuleObject(k.r.children[i])
		}
	}
	return js.Undefined
}
func (k *cssKeyframesList) Set(key string, val js.Value) bool { return false }
func (k *cssKeyframesList) Has(key string) bool {
	if i, err := strconv.Atoi(key); err == nil && strconv.Itoa(i) == key {
		return i >= 0 && i < len(k.r.children)
	}
	return false
}
func (k *cssKeyframesList) Delete(key string) bool { return !k.Has(key) }
func (k *cssKeyframesList) Keys() []string {
	keys := make([]string, len(k.r.children))
	for i := range keys {
		keys[i] = strconv.Itoa(i)
	}
	return keys
}

// cssStyleSheetList is a live StyleSheetList of a document or shadow root.
type cssStyleSheetList struct {
	c    *Context
	root *html.Node
}

func (l *cssStyleSheetList) sheets() []*cssSheet { return l.c.cssOwnerSheets(l.root, false) }

func (l *cssStyleSheetList) Get(key string) js.Value {
	if i, err := strconv.Atoi(key); err == nil && strconv.Itoa(i) == key {
		ss := l.sheets()
		if i >= 0 && i < len(ss) {
			return l.c.cssSheetObject(ss[i])
		}
	}
	return js.Undefined
}
func (l *cssStyleSheetList) Set(key string, val js.Value) bool { return false }
func (l *cssStyleSheetList) Has(key string) bool {
	if i, err := strconv.Atoi(key); err == nil && strconv.Itoa(i) == key {
		return i >= 0 && i < len(l.sheets())
	}
	return false
}
func (l *cssStyleSheetList) Delete(key string) bool { return !l.Has(key) }
func (l *cssStyleSheetList) Keys() []string {
	keys := make([]string, len(l.sheets()))
	for i := range keys {
		keys[i] = strconv.Itoa(i)
	}
	return keys
}

// cssStyleSheets returns the StyleSheetList of a document or shadow root.
func (c *Context) cssStyleSheets(root *html.Node) js.Value {
	st := c.cssState()
	if o := st.listObjs.get(root); o != nil {
		return o.Value()
	}
	l := &cssStyleSheetList{c: c, root: root}
	o := c.newDynamic(dynKindList, l, c.classes()["StyleSheetList"].proto)
	st.listObjs.set(root, o)
	st.sheetLists.Set(o, l)
	return o.Value()
}

// cssMediaListObj is the MediaList binding.
type cssMediaListObj struct {
	c  *Context
	ml *cssMediaList
}

func (m *cssMediaListObj) Get(key string) js.Value {
	if i, err := strconv.Atoi(key); err == nil && strconv.Itoa(i) == key {
		if i >= 0 && i < len(m.ml.queries) {
			return js.Str(m.ml.queries[i].text)
		}
	}
	return js.Undefined
}
func (m *cssMediaListObj) Set(key string, val js.Value) bool { return false }
func (m *cssMediaListObj) Has(key string) bool {
	if i, err := strconv.Atoi(key); err == nil && strconv.Itoa(i) == key {
		return i >= 0 && i < len(m.ml.queries)
	}
	return false
}
func (m *cssMediaListObj) Delete(key string) bool { return !m.Has(key) }
func (m *cssMediaListObj) Keys() []string {
	keys := make([]string, len(m.ml.queries))
	for i := range keys {
		keys[i] = strconv.Itoa(i)
	}
	return keys
}

func (c *Context) cssMediaObject(ml *cssMediaList) js.Value {
	if ml == nil {
		return js.Null
	}
	if ml.obj != nil {
		return ml.obj.Value()
	}
	o := c.newDynamic(dynKindList, &cssMediaListObj{c: c, ml: ml}, c.classes()["MediaList"].proto)
	ml.obj = o
	c.cssState().mediaObjs.Set(o, ml)
	return o.Value()
}

func (c *Context) cssThisMedia(v js.Value) *cssMediaList {
	o, _ := asObj(v)
	if o != nil {
		if ml := c.cssState().mediaObjs.Get(o); ml != nil {
			return ml
		}
	}
	c.throwType("Illegal invocation")
	return nil
}

// ---------------------------------------------------------------------------
// Sheet operations

// cssInsertRule inserts a rule into a sheet (parent nil) or a grouping rule.
func (c *Context) cssInsertRule(sheet *cssSheet, parent *cssRule, text string, index int, clamp bool) int {
	var list []*cssRule
	if parent != nil {
		list = parent.children
	} else {
		list = sheet.own()
	}
	if index < 0 || index > len(list) {
		if !clamp || index < 0 {
			c.throwDOM("IndexSizeError", "The index provided ("+strconv.Itoa(index)+") is larger than the maximum index ("+strconv.Itoa(len(list))+").")
		}
		index = len(list)
	}
	depth := 0
	if parent != nil {
		depth = parent.depth()
		if depth >= cssMaxNesting {
			c.throwDOM("HierarchyRequestError", "Nesting is too deep.")
		}
	}
	r, errName := cssParseOneRule(sheet, text, parent, depth+1)
	if errName != "" {
		c.throwDOM(errName, "Failed to parse the rule '"+text+"'.")
	}
	if parent != nil && parent.kind == cssRuleStyle && r.kind == cssRuleStyle {
		// nested style rules are relative
	}
	if parent == nil {
		// @import and @namespace ordering
		switch r.kind {
		case cssRuleImport:
			if sheet.constructed {
				c.throwDOM("SyntaxError", "Can't insert @import rules into a constructed stylesheet.")
			}
			for _, x := range list[:index] {
				if x.kind != cssRuleImport && x.kind != cssRuleLayerStatement {
					c.throwDOM("HierarchyRequestError", "Failed to insert the rule.")
				}
			}
		case cssRuleNamespace:
			for _, x := range list[:index] {
				if x.kind != cssRuleImport && x.kind != cssRuleLayerStatement && x.kind != cssRuleNamespace {
					c.throwDOM("HierarchyRequestError", "Failed to insert the rule.")
				}
			}
			for _, x := range list {
				if x.kind != cssRuleImport && x.kind != cssRuleLayerStatement && x.kind != cssRuleNamespace {
					c.throwDOM("InvalidStateError", "Failed to insert the rule.")
				}
			}
		default:
			for _, x := range list[index:] {
				if x.kind == cssRuleImport || x.kind == cssRuleNamespace {
					c.throwDOM("HierarchyRequestError", "Failed to insert the rule.")
				}
			}
		}
	}
	r.parent = parent
	r.setSheet(sheet)
	list = append(list, nil)
	copy(list[index+1:], list[index:])
	list[index] = r
	if parent != nil {
		parent.children = list
	} else {
		sheet.rules = list
	}
	if r.kind == cssRuleImport {
		c.cssLoadImport(sheet, r)
	}
	c.cssSheetChanged(sheet)
	return index
}

func (c *Context) cssDeleteRule(sheet *cssSheet, parent *cssRule, index int) {
	var list []*cssRule
	if parent != nil {
		list = parent.children
	} else {
		list = sheet.own()
	}
	if index < 0 || index >= len(list) {
		c.throwDOM("IndexSizeError", "The index provided ("+strconv.Itoa(index)+") is larger than the maximum index ("+strconv.Itoa(len(list)-1)+").")
	}
	r := list[index]
	if parent == nil && r.kind == cssRuleNamespace {
		for _, x := range list {
			if x.kind != cssRuleImport && x.kind != cssRuleLayerStatement && x.kind != cssRuleNamespace {
				c.throwDOM("InvalidStateError", "Failed to delete the rule.")
			}
		}
	}
	list = without(list, index)
	if parent != nil {
		parent.children = list
	} else {
		sheet.rules = list
	}
	r.parent = nil
	r.setSheet(nil)
	c.cssSheetChanged(sheet)
}

// cssReplaceSheet parses new text into a constructed sheet (@import rules
// are dropped).
func (c *Context) cssReplaceSheet(s *cssSheet, text string) {
	if s.contents == nil {
		for _, r := range s.rules {
			r.setSheet(nil)
		}
	}
	c.cssSetText(s, text)
	if s.contents == nil {
		s.rules = slices.DeleteFunc(s.rules, func(r *cssRule) bool { return r.kind == cssRuleImport })
	}
	c.cssSheetChanged(s)
}

// cssArgIndex converts an optional unsigned long argument.
func cssArgIndex(v js.Value, def int) int {
	if v.IsUndefined() {
		return def
	}
	f := toNum(v)
	if f != f {
		return 0
	}
	u := uint32(int64(f))
	return int(u)
}

// ---------------------------------------------------------------------------
// Installation

func (c *Context) cssInstall() {
	vm := c.realm()
	st := c.cssState()
	_ = st

	// MediaList
	mlc := c.defineClass("MediaList", nil, nil)
	mlc.accessor("mediaText", func(this js.Value) (js.Value, error) {
		return js.Str(c.cssThisMedia(this).text()), nil
	}, func(this js.Value, v js.Value) error {
		ml := c.cssThisMedia(this)
		s := ""
		if !v.IsNull() {
			s = toStr(v)
		}
		ml.setText(s)
		if ml.onChange != nil {
			ml.onChange()
		}
		c.cssChanged()
		return nil
	})
	mlc.getter("length", func(this js.Value) (js.Value, error) { return js.Int(int64(len(c.cssThisMedia(this).queries))), nil })
	mlc.method("item", func(call *js.Call) (js.Value, error) {
		ml := c.cssThisMedia(call.This())
		i := cssArgIndex(call.Arg(0), 0)
		if i < 0 || i >= len(ml.queries) {
			return js.Null, nil
		}
		return js.Str(ml.queries[i].text), nil
	})
	mlc.method("toString", func(call *js.Call) (js.Value, error) { return js.Str(c.cssThisMedia(call.This()).text()), nil })
	mlc.method("appendMedium", func(call *js.Call) (js.Value, error) {
		ml := c.cssThisMedia(call.This())
		q := cssParseMQ(cssTrimWS(cssParseComponents(call.String(0))))
		if q.invalid {
			return js.Undefined, nil
		}
		for _, x := range ml.queries {
			if x.text == q.text {
				return js.Undefined, nil
			}
		}
		ml.queries = append(ml.queries, q)
		if ml.onChange != nil {
			ml.onChange()
		}
		c.cssChanged()
		return js.Undefined, nil
	})
	mlc.method("deleteMedium", func(call *js.Call) (js.Value, error) {
		ml := c.cssThisMedia(call.This())
		q := cssParseMQ(cssTrimWS(cssParseComponents(call.String(0))))
		found := false
		out := ml.queries[:0]
		for _, x := range ml.queries {
			if x.text == q.text {
				found = true
				continue
			}
			out = append(out, x)
		}
		ml.queries = out
		if !found {
			return js.Undefined, js.DOMException("NotFoundError", "Failed to delete the medium.")
		}
		if ml.onChange != nil {
			ml.onChange()
		}
		c.cssChanged()
		return js.Undefined, nil
	})

	// StyleSheetList / CSSRuleList
	ssl := c.defineClass("StyleSheetList", nil, nil)
	sslThis := func(v js.Value) *cssStyleSheetList {
		o, _ := asObj(v)
		if l := st.sheetLists.Get(o); l != nil {
			return l
		}
		c.throwType("Illegal invocation")
		return nil
	}
	ssl.getter("length", func(this js.Value) (js.Value, error) { return js.Int(int64(len(sslThis(this).sheets()))), nil })
	ssl.method("item", func(call *js.Call) (js.Value, error) {
		ss := sslThis(call.This()).sheets()
		i := cssArgIndex(call.Arg(0), 0)
		if i < 0 || i >= len(ss) {
			return js.Null, nil
		}
		return c.cssSheetObject(ss[i]), nil
	})
	rl := c.defineClass("CSSRuleList", nil, nil)
	rlThis := func(v js.Value) *cssRuleList {
		o, _ := asObj(v)
		if l := st.ruleLists.Get(o); l != nil {
			return l
		}
		c.throwType("Illegal invocation")
		return nil
	}
	rl.getter("length", func(this js.Value) (js.Value, error) { return js.Int(int64(len(rlThis(this).rules()))), nil })
	rl.method("item", func(call *js.Call) (js.Value, error) {
		rs := rlThis(call.This()).rules()
		i := cssArgIndex(call.Arg(0), 0)
		if i < 0 || i >= len(rs) {
			return js.Null, nil
		}
		return c.cssRuleObject(rs[i]), nil
	})

	// StyleSheet / CSSStyleSheet
	ss := c.defineClass("StyleSheet", nil, nil)
	ss.getter("type", func(this js.Value) (js.Value, error) { c.cssThisSheet(this); return js.Str("text/css"), nil })
	ss.getter("href", func(this js.Value) (js.Value, error) {
		s := c.cssThisSheet(this)
		if !s.hasHref {
			return js.Null, nil
		}
		return js.Str(s.href), nil
	})
	ss.getter("ownerNode", func(this js.Value) (js.Value, error) {
		s := c.cssThisSheet(this)
		if s.ownerNode == nil {
			return js.Null, nil
		}
		return c.wrap(s.ownerNode), nil
	})
	ss.getter("parentStyleSheet", func(this js.Value) (js.Value, error) {
		s := c.cssThisSheet(this)
		if s.ownerRule == nil || s.ownerRule.sheet == nil {
			return js.Null, nil
		}
		return c.cssSheetObject(s.ownerRule.sheet), nil
	})
	ss.getter("title", func(this js.Value) (js.Value, error) {
		s := c.cssThisSheet(this)
		if s.title == "" {
			return js.Null, nil
		}
		return js.Str(s.title), nil
	})
	ss.accessor("media", func(this js.Value) (js.Value, error) {
		s := c.cssThisSheet(this)
		if s.media == nil {
			s.media = &cssMediaList{}
		}
		return c.cssMediaObject(s.media), nil
	}, func(this js.Value, v js.Value) error {
		s := c.cssThisSheet(this)
		if s.media == nil {
			s.media = &cssMediaList{}
		}
		txt := ""
		if !v.IsNull() {
			txt = toStr(v)
		}
		s.media.setText(txt)
		c.cssChanged()
		return nil
	})
	ss.accessor("disabled", func(this js.Value) (js.Value, error) {
		return js.Bool(c.cssThisSheet(this).disabled), nil
	}, func(this js.Value, v js.Value) error {
		s := c.cssThisSheet(this)
		if s.disabled != v.Truthy() {
			s.disabled = v.Truthy()
			c.cssSheetChanged(s)
		}
		return nil
	})

	css := c.defineClass("CSSStyleSheet", ss, func(call *js.Call, this *js.Object) (*js.Object, error) {
		s := &cssSheet{c: c, constructed: true, loaded: true, constructorDoc: c.doc, media: &cssMediaList{}}
		s.base = c.baseURL()
		if opts, ok := asObj(call.Arg(0)); ok {
			if b := jsGet(opts, "baseURL"); !b.IsUndefined() {
				u, err := url.Parse(toStr(b))
				if err != nil {
					return nil, js.DOMException("NotAllowedError", "Invalid base URL.")
				}
				s.base = c.baseURL().ResolveReference(u)
			}
			if m := jsGet(opts, "media"); !m.IsUndefined() {
				if ml := st.mediaObjs.Get(toObject(m)); ml != nil {
					s.media.setText(ml.text())
				} else {
					s.media.setText(toStr(m))
				}
			}
			if d := jsGet(opts, "disabled"); !d.IsUndefined() {
				s.disabled = d.Truthy()
			}
		}
		o := this
		if proto := call.NewTarget(); proto != nil {
			if p, ok := asObj(jsGet(proto, "prototype")); ok {
				_ = o.SetPrototype(p)
			}
		}
		s.obj = o
		st.sheetObjs.Set(o, s)
		return o, nil
	})
	css.getter("ownerRule", func(this js.Value) (js.Value, error) {
		s := c.cssThisSheet(this)
		if s.ownerRule == nil {
			return js.Null, nil
		}
		return c.cssRuleObject(s.ownerRule), nil
	})
	css.getter("cssRules", func(this js.Value) (js.Value, error) { return c.cssSheetRules(c.cssThisSheet(this)).Value(), nil })
	css.getter("rules", func(this js.Value) (js.Value, error) { return c.cssSheetRules(c.cssThisSheet(this)).Value(), nil })
	css.method("insertRule", func(call *js.Call) (js.Value, error) {
		s := c.cssThisSheet(call.This())
		if call.Len() == 0 {
			return js.Undefined, js.TypeError("Failed to execute 'insertRule' on 'CSSStyleSheet': 1 argument required, but only 0 present.")
		}
		i := c.cssInsertRule(s, nil, call.String(0), cssArgIndex(call.Arg(1), 0), true)
		return js.Int(int64(i)), nil
	})
	css.method("deleteRule", func(call *js.Call) (js.Value, error) {
		s := c.cssThisSheet(call.This())
		if call.Len() == 0 {
			return js.Undefined, js.TypeError("Failed to execute 'deleteRule' on 'CSSStyleSheet': 1 argument required, but only 0 present.")
		}
		c.cssDeleteRule(s, nil, cssArgIndex(call.Arg(0), 0))
		return js.Undefined, nil
	})
	css.method("addRule", func(call *js.Call) (js.Value, error) {
		s := c.cssThisSheet(call.This())
		sel := "undefined"
		if call.Len() > 0 {
			sel = call.String(0)
		}
		block := "undefined"
		if call.Len() > 1 {
			block = call.String(1)
		}
		text := sel + " { " + block + " }"
		if block == "" {
			text = sel + " { }"
		}
		c.cssInsertRule(s, nil, text, cssArgIndex(call.Arg(2), len(s.own())), true)
		return js.Int(-1), nil
	})
	css.method("removeRule", func(call *js.Call) (js.Value, error) {
		s := c.cssThisSheet(call.This())
		c.cssDeleteRule(s, nil, cssArgIndex(call.Arg(0), 0))
		return js.Undefined, nil
	})
	css.method("replaceSync", func(call *js.Call) (js.Value, error) {
		s := c.cssThisSheet(call.This())
		if !s.constructed {
			return js.Undefined, js.DOMException("NotAllowedError", "Can't call replaceSync on non-constructed CSSStyleSheets.")
		}
		c.cssReplaceSheet(s, call.String(0))
		return js.Undefined, nil
	})
	css.method("replace", func(call *js.Call) (js.Value, error) {
		s := c.cssThisSheet(call.This())
		if !s.constructed {
			return c.rejectedPromise(c.domExceptionValue("NotAllowedError", "Can't call replace on non-constructed CSSStyleSheets.")), nil
		}
		if s.pending > 0 {
			return c.rejectedPromise(c.domExceptionValue("NotAllowedError", "Can't call replace on a CSSStyleSheet that is being replaced.")), nil
		}
		c.cssReplaceSheet(s, call.String(0))
		return c.resolvedPromise(s.obj.Value()), nil
	})

	// CSSRule and subclasses
	rule := c.defineClass("CSSRule", nil, nil)
	for name, v := range map[string]int{"STYLE_RULE": 1, "CHARSET_RULE": 2, "IMPORT_RULE": 3, "MEDIA_RULE": 4,
		"FONT_FACE_RULE": 5, "PAGE_RULE": 6, "KEYFRAMES_RULE": 7, "KEYFRAME_RULE": 8, "MARGIN_RULE": 9,
		"NAMESPACE_RULE": 10, "COUNTER_STYLE_RULE": 11, "SUPPORTS_RULE": 12, "FONT_FEATURE_VALUES_RULE": 14} {
		rule.constant(name, v)
	}
	rule.getter("type", func(this js.Value) (js.Value, error) {
		return js.Int(int64(cssRuleTypeNumbers[c.cssThisRule(this).kind])), nil
	})
	rule.accessor("cssText", func(this js.Value) (js.Value, error) { return js.Str(c.cssThisRule(this).cssText()), nil },
		func(this js.Value, v js.Value) error {
			return nil
		})
	rule.getter("parentRule", func(this js.Value) (js.Value, error) {
		r := c.cssThisRule(this)
		if r.parent == nil {
			return js.Null, nil
		}
		return c.cssRuleObject(r.parent), nil
	})
	rule.getter("parentStyleSheet", func(this js.Value) (js.Value, error) {
		r := c.cssThisRule(this)
		if r.sheet == nil {
			return js.Null, nil
		}
		return c.cssSheetObject(r.sheet), nil
	})

	grouping := c.defineClass("CSSGroupingRule", rule, nil)
	groupMethods := func(cl *class) {
		cl.getter("cssRules", func(this js.Value) (js.Value, error) { return c.cssChildRules(c.cssThisRule(this)).Value(), nil })
		cl.method("insertRule", func(call *js.Call) (js.Value, error) {
			r := c.cssThisRule(call.This())
			if call.Len() == 0 {
				return js.Undefined, js.TypeError("Failed to execute 'insertRule': 1 argument required, but only 0 present.")
			}
			return js.Int(int64(c.cssInsertRule(r.sheet, r, call.String(0), cssArgIndex(call.Arg(1), 0), false))), nil
		})
		cl.method("deleteRule", func(call *js.Call) (js.Value, error) {
			r := c.cssThisRule(call.This())
			c.cssDeleteRule(r.sheet, r, cssArgIndex(call.Arg(0), 0))
			return js.Undefined, nil
		})
	}
	groupMethods(grouping)
	cond := c.defineClass("CSSConditionRule", grouping, nil)
	cond.getter("conditionText", func(this js.Value) (js.Value, error) {
		r := c.cssThisAtRule(this, cssRuleMedia, cssRuleSupports, cssRuleContainer)
		switch r.kind {
		case cssRuleMedia:
			return js.Str(r.media.text()), nil
		case cssRuleContainer:
			return js.Str(cssRoundNumbers(r.condition)), nil
		}
		return js.Str(r.condition), nil
	})
	media := c.defineClass("CSSMediaRule", cond, nil)
	media.accessor("media", func(this js.Value) (js.Value, error) {
		r := c.cssThisAtRule(this, cssRuleMedia)
		return c.cssMediaObject(r.media), nil
	}, func(this js.Value, v js.Value) error {
		r := c.cssThisAtRule(this, cssRuleMedia)
		s := ""
		if !v.IsNull() {
			s = toStr(v)
		}
		r.media.setText(s)
		c.cssChanged()
		return nil
	})
	c.defineClass("CSSSupportsRule", cond, nil)
	container := c.defineClass("CSSContainerRule", cond, nil)
	container.getter("containerName", func(this js.Value) (js.Value, error) {
		name, _ := cssSplitContainerPrelude(c.cssThisAtRule(this, cssRuleContainer).condition)
		return js.Str(name), nil
	})
	container.getter("containerQuery", func(this js.Value) (js.Value, error) {
		_, q := cssSplitContainerPrelude(c.cssThisAtRule(this, cssRuleContainer).condition)
		return js.Str(cssRoundNumbers(q)), nil
	})

	styleRule := c.defineClass("CSSStyleRule", grouping, nil)
	styleRule.accessor("selectorText", func(this js.Value) (js.Value, error) {
		return js.Str(c.cssThisRule(this).selText), nil
	}, func(this js.Value, v js.Value) error {
		r := c.cssThisRule(this)
		nested := r.parent != nil && r.parent.relativeSelectors()
		sl, ok := cssParseSelectorList(cssParseComponents(toStr(v)), nested)
		if !ok {
			return nil
		}
		r.sel = sl
		r.selText = sl.String()
		if r.parent != nil && r.parent.inStyleNesting() {
			r.selText = sl.nestedString()
		}
		r.resolved, r.resolvedFor = nil, nil
		if r.sheet != nil {
			c.cssSheetChanged(r.sheet)
		}
		return nil
	})
	// style is [PutForwards=cssText]: assigning it sets the declarations.
	styleGetter := func(this js.Value) (js.Value, error) { return c.cssRuleStyle(c.cssThisRule(this)), nil }
	styleSetter := func(this js.Value, v js.Value) error {
		st, err := styleGetter(this)
		if err != nil {
			return err
		}
		return toObj(st).Set("cssText", v)
	}
	styleRule.accessor("style", styleGetter, styleSetter)

	importRule := c.defineClass("CSSImportRule", rule, nil)
	importRule.getter("href", func(this js.Value) (js.Value, error) { return js.Str(c.cssThisAtRule(this, cssRuleImport).href), nil })
	importRule.accessor("media", func(this js.Value) (js.Value, error) {
		r := c.cssThisAtRule(this, cssRuleImport)
		if r.media == nil {
			r.media = &cssMediaList{}
		}
		return c.cssMediaObject(r.media), nil
	}, func(this js.Value, v js.Value) error {
		r := c.cssThisAtRule(this, cssRuleImport)
		if r.media == nil {
			r.media = &cssMediaList{}
		}
		r.media.setText(toStr(v))
		c.cssChanged()
		return nil
	})
	importRule.getter("styleSheet", func(this js.Value) (js.Value, error) {
		r := c.cssThisAtRule(this, cssRuleImport)
		if r.importSheet == nil {
			return js.Null, nil
		}
		return c.cssSheetObject(r.importSheet), nil
	})
	importRule.getter("layerName", func(this js.Value) (js.Value, error) {
		r := c.cssThisAtRule(this, cssRuleImport)
		if !r.hasLayer {
			return js.Null, nil
		}
		return js.Str(r.importLayer), nil
	})
	importRule.getter("supportsText", func(this js.Value) (js.Value, error) {
		r := c.cssThisAtRule(this, cssRuleImport)
		if r.supportsText == "" {
			return js.Null, nil
		}
		return js.Str(r.supportsText), nil
	})

	c.defineClass("CSSFontFaceRule", rule, nil).getter("style", styleGetter)
	page := c.defineClass("CSSPageRule", grouping, nil)
	page.accessor("style", styleGetter, styleSetter)
	page.accessor("selectorText", func(this js.Value) (js.Value, error) { return js.Str(c.cssThisAtRule(this, cssRulePage).prelude), nil },
		func(this js.Value, v js.Value) error {
			r := c.cssThisAtRule(this, cssRulePage)
			s := strings.TrimSpace(toStr(v))
			if s == "" || strings.HasPrefix(s, ":") || cssValidIdentStart(s) {
				r.prelude = s
			}
			return nil
		})
	c.defineClass("CSSMarginRule", rule, nil).accessor("style", styleGetter, styleSetter).getter("name", func(this js.Value) (js.Value, error) {
		return js.Str(c.cssThisAtRule(this, cssRuleMargin).name), nil
	})
	nd := c.defineClass("CSSNestedDeclarations", rule, nil)
	nd.accessor("style", styleGetter, styleSetter)

	kfs := c.defineClass("CSSKeyframesRule", rule, nil)
	kfs.accessor("name", func(this js.Value) (js.Value, error) {
		return js.Str(c.cssThisAtRule(this, cssRuleKeyframes).name), nil
	},
		func(this js.Value, v js.Value) error {
			c.cssThisAtRule(this, cssRuleKeyframes).name = toStr(v)
			c.cssChanged()
			return nil
		})
	kfs.getter("cssRules", func(this js.Value) (js.Value, error) {
		return c.cssChildRules(c.cssThisAtRule(this, cssRuleKeyframes)).Value(), nil
	})
	kfs.getter("length", func(this js.Value) (js.Value, error) {
		return js.Int(int64(len(c.cssThisAtRule(this, cssRuleKeyframes).children))), nil
	})
	kfs.method("appendRule", func(call *js.Call) (js.Value, error) {
		r := c.cssThisAtRule(call.This(), cssRuleKeyframes)
		bc := &cssBuildCtx{sheet: r.sheet}
		p := cssParser{vals: cssParseComponents(call.String(0))}
		raw, ok := p.nextRule(false)
		if _, more := p.nextRule(false); !ok || raw.at || more {
			return js.Undefined, nil
		}
		if k := bc.buildKeyframe(raw, r); k != nil {
			k.parent = r
			k.sheet = r.sheet
			r.children = append(r.children, k)
			c.cssChanged()
		}
		return js.Undefined, nil
	})
	findKey := func(r *cssRule, key string) int {
		kt, ok := cssParseKeyText(cssParseComponents(key))
		if !ok {
			return -1
		}
		for i := len(r.children) - 1; i >= 0; i-- {
			if r.children[i].name == kt {
				return i
			}
		}
		return -1
	}
	kfs.method("deleteRule", func(call *js.Call) (js.Value, error) {
		r := c.cssThisAtRule(call.This(), cssRuleKeyframes)
		if i := findKey(r, call.String(0)); i >= 0 {
			r.children[i].parent = nil
			r.children = without(r.children, i)
			c.cssChanged()
		}
		return js.Undefined, nil
	})
	kfs.method("findRule", func(call *js.Call) (js.Value, error) {
		r := c.cssThisAtRule(call.This(), cssRuleKeyframes)
		if i := findKey(r, call.String(0)); i >= 0 {
			return c.cssRuleObject(r.children[i]), nil
		}
		return js.Null, nil
	})
	kf := c.defineClass("CSSKeyframeRule", rule, nil)
	kf.accessor("keyText", func(this js.Value) (js.Value, error) {
		return js.Str(cssRoundNumbers(c.cssThisAtRule(this, cssRuleKeyframe).name)), nil
	},
		func(this js.Value, v js.Value) error {
			r := c.cssThisAtRule(this, cssRuleKeyframe)
			kt, ok := cssParseKeyText(cssParseComponents(toStr(v)))
			if !ok {
				return js.DOMException("SyntaxError", "The key '"+toStr(v)+"' is invalid and cannot be parsed")
			}
			r.name = kt
			c.cssChanged()
			return nil
		})
	kf.accessor("style", styleGetter, styleSetter)

	ns := c.defineClass("CSSNamespaceRule", rule, nil)
	ns.getter("namespaceURI", func(this js.Value) (js.Value, error) {
		return js.Str(c.cssThisAtRule(this, cssRuleNamespace).href), nil
	})
	ns.getter("prefix", func(this js.Value) (js.Value, error) {
		return js.Str(c.cssThisAtRule(this, cssRuleNamespace).nsPrefix), nil
	})

	lb := c.defineClass("CSSLayerBlockRule", grouping, nil)
	lb.getter("name", func(this js.Value) (js.Value, error) {
		return js.Str(c.cssThisAtRule(this, cssRuleLayerBlock).name), nil
	})
	ls := c.defineClass("CSSLayerStatementRule", rule, nil)
	ls.getter("nameList", func(this js.Value) (js.Value, error) {
		r := c.cssThisAtRule(this, cssRuleLayerStatement)
		items := make([]any, len(r.layerNames))
		for i, n := range r.layerNames {
			items[i] = n
		}
		arr := toValue(vm, items).Object()
		c.cssFreeze(arr)
		return arr.Value(), nil
	})
	scope := c.defineClass("CSSScopeRule", grouping, nil)
	scope.getter("start", func(this js.Value) (js.Value, error) {
		r := c.cssThisAtRule(this, cssRuleScope)
		if r.scopeStart == nil {
			return js.Null, nil
		}
		return js.Str(r.scopeStartText), nil
	})
	scope.getter("end", func(this js.Value) (js.Value, error) {
		r := c.cssThisAtRule(this, cssRuleScope)
		if r.scopeEnd == nil {
			return js.Null, nil
		}
		return js.Str(r.scopeEndText), nil
	})
	c.defineClass("CSSStartingStyleRule", grouping, nil)
	cs := c.defineClass("CSSCounterStyleRule", rule, nil)
	cs.accessor("name", func(this js.Value) (js.Value, error) {
		return js.Str(c.cssThisAtRule(this, cssRuleCounterStyle).name), nil
	},
		func(this js.Value, v js.Value) error {
			// a <counter-style-name> other than the names @counter-style may
			// not redefine; anything else leaves the rule unchanged
			r := c.cssThisAtRule(this, cssRuleCounterStyle)
			s := strings.TrimSpace(toStr(v))
			if !cssValidIdentStart(s) || strings.ContainsAny(s, " \t\n;{}()") {
				return nil
			}
			switch strings.ToLower(s) {
			case "none", "inherit", "initial", "unset", "revert", "revert-layer", "default",
				"decimal", "disc", "square", "circle", "disclosure-open", "disclosure-closed":
				return nil
			}
			r.name = s
			c.cssChanged()
			return nil
		})
	for _, d := range []string{"system", "symbols", "additiveSymbols", "negative", "prefix", "suffix", "range", "pad", "speakAs", "fallback"} {
		desc := cssPropName(d)
		cs.accessor(d, func(this js.Value) (js.Value, error) {
			r := c.cssThisAtRule(this, cssRuleCounterStyle)
			if r.decls == nil {
				return js.Str(""), nil
			}
			return js.Str(cssExposedValue(desc, r.decls.get(desc))), nil
		}, func(this js.Value, v js.Value) error {
			// one declaration of this descriptor; anything else is ignored
			r := c.cssThisAtRule(this, cssRuleCounterStyle)
			ds := cssParseDeclList(desc + ":" + toStr(v))
			if len(ds) != 1 || ds[0].name != desc || ds[0].important {
				return nil
			}
			if r.decls == nil {
				r.decls = &cssDeclBlock{rule: r, descriptors: true}
			}
			if cssBlockSet(r.decls, desc, ds[0].value, false, false) {
				c.cssChanged()
			}
			return nil
		})
	}
	c.cssInstallFunctionRules(rule, grouping)
	prop := c.defineClass("CSSPropertyRule", rule, nil)
	prop.getter("name", func(this js.Value) (js.Value, error) { return js.Str(c.cssThisAtRule(this, cssRuleProperty).name), nil })
	prop.getter("syntax", func(this js.Value) (js.Value, error) {
		r := c.cssThisAtRule(this, cssRuleProperty)
		s := r.decls.get("syntax")
		return js.Str(strings.Trim(s, "\"")), nil
	})
	prop.getter("inherits", func(this js.Value) (js.Value, error) {
		return js.Bool(c.cssThisAtRule(this, cssRuleProperty).decls.get("inherits") == "true"), nil
	})
	prop.getter("initialValue", func(this js.Value) (js.Value, error) {
		r := c.cssThisAtRule(this, cssRuleProperty)
		if r.decls.find("initial-value") < 0 {
			return js.Null, nil
		}
		return js.Str(cssExposedValue("initial-value", r.decls.get("initial-value"))), nil
	})
	ffv := c.defineClass("CSSFontFeatureValuesRule", rule, nil)
	ffv.accessor("fontFamily", func(this js.Value) (js.Value, error) {
		return js.Str(c.cssThisAtRule(this, cssRuleFontFeatureValues).prelude), nil
	},
		func(this js.Value, v js.Value) error {
			if s := strings.TrimSpace(toStr(v)); s != "" && !strings.ContainsAny(s, ";{}") {
				c.cssThisAtRule(this, cssRuleFontFeatureValues).prelude = s
				c.cssChanged()
			}
			return nil
		})
	fpv := c.defineClass("CSSFontPaletteValuesRule", rule, nil)
	fpv.getter("name", func(this js.Value) (js.Value, error) {
		return js.Str(c.cssThisAtRule(this, cssRuleFontPaletteValues).name), nil
	})
	c.defineClass("CSSViewTransitionRule", rule, nil)
	c.defineClass("CSSPositionTryRule", rule, nil).accessor("style", styleGetter, styleSetter).getter("name", func(this js.Value) (js.Value, error) {
		return js.Str(c.cssThisAtRule(this, cssRulePositionTry).name), nil
	})

	c.cssInstallStyleDecl()
	_ = defineData(c.window(), "__scoutCSS", c.cssNatives().Value(), true, true, false)
}

func toObject(v js.Value) *js.Object {
	o, _ := asObj(v)
	return o
}

func cssValidIdentStart(s string) bool {
	if s == "" {
		return false
	}
	r := s[0]
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_' || r == '-' || r >= 0x80
}

// cssSplitContainerPrelude separates an optional container name from the
// query.
func cssSplitContainerPrelude(cond string) (string, string) {
	vals := cssTrimWS(cssParseComponents(cond))
	if len(vals) > 0 && vals[0].isToken(tkIdent) && !vals[0].isIdent("not") && !vals[0].isIdent("style") {
		return vals[0].tok.value, strings.TrimSpace(cssSerializeValues(vals[1:]))
	}
	return "", cond
}

func (c *Context) cssFreeze(o *js.Object) {
	if freeze, ok := assertFunction(jsGet(jsGet(c.realm().Global(), "Object").Object(), "freeze")); ok {
		_, _ = freeze(js.Undefined, o.Value())
	}
}

// ---------------------------------------------------------------------------
// Element sheets

// A script can keep the old sheet long after the element has been
// removed or has a different sheet. Only reflect to a live owner.
func (s *cssSheet) reflectMedia() {
	if s.ownerNode != nil {
		s.srcMedia = s.media.text()
		setAttrRaw(s.ownerNode, "media", s.srcMedia)
	}
}

// cssStyleSheetFor returns the sheet of a connected <style> element,
// creating or re-creating it when its text or media changed. It may be in
// a document without a browsing context (createHTMLDocument, DOMParser):
// google.com reads the sheet of a <style> it puts in one.
func (c *Context) cssStyleSheetFor(n *html.Node) *cssSheet {
	st := c.cssState()
	if !c.inAnyDocument(n) || !cssStyleTypeOK(n) {
		if s := st.elemSheets[n]; s != nil {
			s.ownerNode = nil
			delete(st.elemSheets, n)
		}
		return nil
	}
	text := cssChildText(n)
	media, _ := getAttr(n, "media")
	title := ""
	if rootOf(n) == c.doc {
		title = attr(n, "title")
	}
	s := st.elemSheets[n]
	if s != nil && s.srcText == text && (s.srcMedia == media || s.refused) {
		s.title = title
		if s.refused {
			return nil
		}
		return s
	}
	if text != "" && !c.inlineAllowed(inlineCode{directive: "style-src-elem", refused: "apply inline style",
		src: text, node: n, nonce: nonceOf(n), element: true}) {
		if s != nil {
			s.ownerNode = nil
		}
		st.elemSheets[n] = &cssSheet{c: c, ownerNode: n, srcText: text, refused: true, importFailed: true}
		st.version++
		return nil
	}
	disabled := false
	if s != nil {
		s.ownerNode = nil
		disabled = s.disabled
		_ = disabled
	}
	s = &cssSheet{c: c, ownerNode: n, srcText: text, srcMedia: media, title: title, loaded: true, quirks: c.cssQuirksMode(n)}
	s.media = cssParseMediaListText(media)
	s.media.onChange = s.reflectMedia
	c.cssSetText(s, text)
	st.elemSheets[n] = s
	st.version++
	if c.isConnected(n) {
		// (a document without a browsing context fetches nothing)
		c.cssLoadImports(s)
	}
	return s
}

// cssStyleImports starts loading what the text of the <style> element n
// imports: nothing may ask for its sheet for a while. A policy decides
// about the style now, too.
func (c *Context) cssStyleImports(n *html.Node, text string) {
	if (strings.Contains(text, "@import") || len(c.cspList()) > 0) && c.isConnected(n) {
		c.cssStyleSheetFor(n)
	}
}

// cssStyleLoaded fires load at the <style> element n in a task, or error,
// once the sheets that it imports have loaded.
func (c *Context) cssStyleLoaded(n *html.Node) {
	p := c.page
	if p == nil {
		return
	}
	requests := p.requestStarted()
	c.cssDelayLoad()
	c.post(func() {
		if c.disposed {
			requests.finished()
			return
		}
		c.cssWhenImported(c.cssState().elemSheets[n], func(ok bool) {
			defer requests.finished()
			defer c.cssUndelayLoad()
			c.fire(n, map[bool]string{true: "load", false: "error"}[ok], false, false)
			c.microtaskCheckpoint()
		})
	})
}

// cssChildText is the concatenation of an element's text node children.
func cssChildText(n *html.Node) string {
	var sb strings.Builder
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type == html.TextNode {
			sb.WriteString(ch.Data)
		}
	}
	return sb.String()
}
