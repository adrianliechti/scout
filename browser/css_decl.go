package browser

// CSSStyleDeclaration: inline styles (element.style), rule styles
// (rule.style) and computed styles (getComputedStyle).

import (
	"strconv"
	"strings"
	"sync"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

type cssDeclKind uint8

const (
	sdInline cssDeclKind = iota
	sdRule
	sdComputed
)

type cssStyleDecl struct {
	c    *Context
	kind cssDeclKind
	n    *html.Node
	data *cssDeclData
}

// The common getComputedStyle(element) result needs only the element
// and context. Keep rule, pseudo and mutable state off that path.
type cssDeclData struct {
	rule   *cssRule
	pseudo string
	blk    *cssDeclBlock
	// inline: the attribute text blk was parsed from
	inlineText string
	parsed     bool
	extra      map[string]js.Value
	extraKeys  []string
}

func (d *cssStyleDecl) mutable() *cssDeclData {
	if d.data == nil {
		d.data = &cssDeclData{}
	}
	return d.data
}

func (d *cssStyleDecl) block() *cssDeclBlock {
	switch d.kind {
	case sdInline:
		data := d.mutable()
		s := d.c.styleAttr(d.n)
		if !data.parsed || s != data.inlineText {
			data.blk = cssParseInlineStyle(s, d.c.cssQuirksMode(d.n))
			data.inlineText = s
			data.parsed = true
		}
		return data.blk
	case sdRule:
		r := d.data.rule
		if r.decls == nil {
			r.decls = &cssDeclBlock{rule: r}
		}
		return r.decls
	}
	data := d.mutable()
	if data.blk == nil {
		data.blk = &cssDeclBlock{}
	}
	return data.blk
}

// changed propagates a mutation of the block.
func (d *cssStyleDecl) changed() {
	switch d.kind {
	case sdInline:
		data := d.mutable()
		// The attribute gets the text a script reads, numbers rounded as
		// in Chrome; the cascade takes a copy of this block, every digit
		// of its numbers, for as long as the attribute has that text (a
		// copy: the cascade's blocks are replaced, not changed, when the
		// declarations change).
		text := data.blk.cssText()
		data.inlineText = text
		d.c.cssState().inline.set(d.n, &cssInlineCache{text: text, block: data.blk.clone()})
		d.c.setStyleText(d.n, text)
		data.inlineText = attr(d.n, "style")
	case sdRule:
		d.c.cssChanged()
	}
}

// CSS properties have a fixed set of JavaScript spellings. Build the
// table on first use and share the strings with the property registry.
// Probing a method like getPropertyValue must not build a new CSS name.
var cssJSNames = sync.OnceValue(func() map[string]string {
	names := make(map[string]string, 2*(len(cssProps)+len(cssAliases)))
	names["cssFloat"] = "float"
	add := func(name string) {
		names[name] = name
		if !strings.Contains(name, "-") {
			return
		}
		var b strings.Builder
		b.Grow(len(name))
		upper := false
		for i := 0; i < len(name); i++ {
			ch := name[i]
			if ch == '-' {
				upper = true
				continue
			}
			if upper && ch >= 'a' && ch <= 'z' {
				ch -= 'a' - 'A'
			}
			upper = false
			b.WriteByte(ch)
		}
		key := b.String()
		if strings.HasPrefix(name, "-webkit-") {
			names["w"+key[1:]] = name
		} else if name[0] == '-' {
			return
		}
		names[key] = name
	}
	for name := range cssProps {
		add(name)
	}
	for name := range cssAliases {
		add(name)
	}
	return names
})

func cssJSPropName(key string) (string, bool) {
	name, ok := cssJSNames()[key]
	return name, ok
}

// get returns a property's value (name lowercase, or a custom property) as
// a script reads it.
func (d *cssStyleDecl) get(name string) string {
	if d.kind == sdComputed {
		var pseudo string
		if d.data != nil {
			pseudo = d.data.pseudo
		}
		return cssExposedValue(name, d.c.cssComputedValue(d.n, pseudo, name))
	}
	if d.block().isFace() {
		return d.block().get(name)
	}
	if !strings.HasPrefix(name, "--") {
		name = cssCanonicalProperty(name)
		if name == "" {
			return ""
		}
	}
	return cssExposedValue(name, d.block().get(name))
}

func (d *cssStyleDecl) names() []string {
	if d.kind == sdComputed {
		if !d.c.cssHasComputedStyle(d.n) {
			return nil
		}
		return cssComputedList
	}
	return d.block().names()
}

func (d *cssStyleDecl) readOnly(prop string) {
	if d.kind == sdComputed {
		d.c.throwDOM("NoModificationAllowedError", "Failed to set the '"+prop+"' property on 'CSSStyleDeclaration': These styles are computed, and therefore the '"+prop+"' property is read-only.")
	}
}

// setProperty implements CSSStyleDeclaration.setProperty.
func (d *cssStyleDecl) setProperty(name, value, priority string) {
	d.readOnly(name)
	if !strings.HasPrefix(name, "--") {
		name = strings.ToLower(name)
		if !cssKnownProperty(name) && !(d.block().isFace() && cssFaceProperty(name) != "") {
			return
		}
	}
	// Only the empty string removes a declaration. Whitespace can be a
	// valid empty value for a custom property, suppressing a var() fallback.
	if value == "" {
		d.removeProperty(name)
		return
	}
	priority = strings.ToLower(priority)
	if priority != "" && priority != "important" {
		return
	}
	vals := cssParseComponents(value)
	for i := range vals {
		v := &vals[i]
		if v.isToken(tkSemicolon) || v.isToken(tkRBrace) || v.block == '{' {
			return
		}
		if v.isDelim("!") && !strings.HasPrefix(name, "--") {
			return
		}
	}
	b := d.block()
	// Setting a single inline property replaces it in place or appends
	// it. Compare the declaration itself, including its unrounded value,
	// instead of serializing the whole block twice on each animation step.
	// Shorthands and their expanded longhands can change other entries
	// or how the block serializes.
	if d.kind == sdInline && cssCanonicalProperty(name) == name &&
		cssBlockExpansion(name) == nil && cssShorthandLonghands(name) == nil && cssExpandedShorthandOf(name) == "" {
		i := b.find(name)
		var old cssDecl
		if i >= 0 {
			old = b.decls[i]
		}
		if cssBlockSet(b, name, vals, priority == "important", false) && (i < 0 || b.decls[i] != old) {
			d.changed()
		}
		return
	}
	before := b.exactText()
	if !cssBlockSet(b, name, vals, priority == "important", false) {
		return
	}
	if b.exactText() == before {
		return // not updated: the style attribute keeps its text
	}
	d.changed()
}

func (d *cssStyleDecl) removeProperty(name string) string {
	d.readOnly(name)
	if !strings.HasPrefix(name, "--") {
		name = strings.ToLower(name)
		if c := cssCanonicalProperty(name); c != "" {
			name = c
		}
	}
	b := d.block()
	old := cssExposedValue(name, b.get(name))
	before := len(b.decls)
	b.remove(name)
	if len(b.decls) != before {
		d.changed()
	}
	return old
}

func (d *cssStyleDecl) Get(key string) js.Value {
	v, _ := d.lookup(key)
	return v
}

func (d *cssStyleDecl) lookup(key string) (js.Value, bool) {
	if i, ok := domIndex(key); ok {
		if ns := d.names(); i < len(ns) {
			return js.Str(ns[i]), true
		}
		return js.Undefined, false
	}
	if d.data != nil {
		if v, ok := d.data.extra[key]; ok {
			return v, true
		}
	}
	if name, ok := cssJSPropName(key); ok {
		return js.Str(d.get(name)), true
	}
	return js.Undefined, false
}

func (d *cssStyleDecl) Set(key string, val js.Value) bool {
	if _, ok := domIndex(key); ok {
		return true
	}
	name, ok := cssJSPropName(key)
	if !ok {
		data := d.mutable()
		if data.extra == nil {
			data.extra = map[string]js.Value{}
		}
		if _, had := data.extra[key]; !had {
			data.extraKeys = append(data.extraKeys, key)
		}
		data.extra[key] = val
		return true
	}
	v := ""
	if !val.IsUndefined() && !val.IsNull() {
		v = toStr(val)
	}
	d.c.ceScope(func() { d.setProperty(name, v, "") })
	return true
}

func (d *cssStyleDecl) Has(key string) bool {
	if i, ok := domIndex(key); ok {
		return i < len(d.names())
	}
	if d.data != nil {
		if _, ok := d.data.extra[key]; ok {
			return true
		}
	}
	_, ok := cssJSPropName(key)
	return ok
}

func (d *cssStyleDecl) Delete(key string) bool {
	if _, ok := cssJSPropName(key); ok {
		return false
	}
	if data := d.data; data != nil {
		delete(data.extra, key)
		for i, k := range data.extraKeys {
			if k == key {
				data.extraKeys = append(data.extraKeys[:i], data.extraKeys[i+1:]...)
				break
			}
		}
	}
	return true
}

func (d *cssStyleDecl) Keys() []string {
	n := len(d.names())
	var extra []string
	if d.data != nil {
		extra = d.data.extraKeys
	}
	keys := make([]string, 0, n+len(extra))
	for i := 0; i < n; i++ {
		keys = append(keys, strconv.Itoa(i))
	}
	return append(keys, extra...)
}

func (c *Context) cssDeclObject(d *cssStyleDecl) *js.Object {
	return c.newDynamic(dynKindDecl, d, c.classes()["CSSStyleDeclaration"].proto)
}

// cssInlineStyle returns element.style.
func (c *Context) cssInlineStyle(n *html.Node) js.Value {
	st := c.cssState()
	if o := st.inlineObjs.get(n); o != nil {
		return o.Value()
	}
	o := c.cssDeclObject(&cssStyleDecl{c: c, kind: sdInline, n: n})
	st.inlineObjs.set(n, o)
	return o.Value()
}

// cssRuleStyle returns rule.style.
func (c *Context) cssRuleStyle(r *cssRule) js.Value {
	if r.styleObj != nil {
		return r.styleObj.Value()
	}
	if r.decls == nil {
		r.decls = &cssDeclBlock{rule: r}
	}
	o := c.cssDeclObject(&cssStyleDecl{c: c, kind: sdRule, data: &cssDeclData{rule: r}})
	r.styleObj = o
	return o.Value()
}

// cssComputedStyle returns a new live computed style object.
func (c *Context) cssComputedStyle(n *html.Node, pseudo string) js.Value {
	d := &cssStyleDecl{c: c, kind: sdComputed, n: n}
	if pseudo != "" {
		d.data = &cssDeclData{pseudo: pseudo}
	}
	return c.cssDeclObject(d).Value()
}

func (c *Context) cssInstallStyleDecl() {
	cl := c.defineClass("CSSStyleDeclaration", nil, nil)
	get := func(this js.Value) *cssStyleDecl {
		if o, ok := asObj(this); ok {
			if d, ok := o.Host().(*cssStyleDecl); ok && d.c == c {
				return d
			}
		}
		c.throwType("Illegal invocation")
		return nil
	}
	cl.accessor("cssText", func(this js.Value) (js.Value, error) {
		d := get(this)
		if d.kind == sdComputed {
			return js.Str(""), nil
		}
		return js.Str(d.block().cssText()), nil
	}, func(this js.Value, v js.Value) error {
		d := get(this)
		if d.kind == sdComputed {
			return js.DOMException("NoModificationAllowedError", "Failed to set the 'cssText' property on 'CSSStyleDeclaration': These styles are computed, and therefore read-only.")
		}
		s := ""
		if !v.IsNull() {
			s = toStr(v)
		}
		d.block().setCSSText(s)
		d.changed()
		return nil
	})
	cl.getter("length", func(this js.Value) (js.Value, error) { return js.Int(int64(len(get(this).names()))), nil })
	cl.getter("parentRule", func(this js.Value) (js.Value, error) {
		d := get(this)
		if d.kind == sdRule {
			return c.cssRuleObject(d.data.rule), nil
		}
		return js.Null, nil
	})
	cl.accessor("cssFloat", func(this js.Value) (js.Value, error) { return js.Str(get(this).get("float")), nil },
		func(this js.Value, v js.Value) error {
			s := ""
			if !v.IsNull() {
				s = toStr(v)
			}
			get(this).setProperty("float", s, "")
			return nil
		})
	cl.method("getPropertyValue", func(call *js.Call) (js.Value, error) {
		name := call.String(0)
		if !strings.HasPrefix(name, "--") {
			name = strings.ToLower(name)
		}
		return js.Str(get(call.This()).get(name)), nil
	})
	cl.method("getPropertyPriority", func(call *js.Call) (js.Value, error) {
		d := get(call.This())
		if d.kind == sdComputed {
			return js.Str(""), nil
		}
		name := call.String(0)
		if !strings.HasPrefix(name, "--") {
			name = cssCanonicalProperty(strings.ToLower(name))
		}
		return js.Str(d.block().priority(name)), nil
	})
	cl.method("setProperty", func(call *js.Call) (js.Value, error) {
		d := get(call.This())
		val := ""
		if v := call.Arg(1); !v.IsNull() && !v.IsUndefined() {
			val = toStr(v)
		} else if v.IsUndefined() && call.Len() > 1 {
			val = "undefined"
		}
		prio := ""
		if p := call.Arg(2); !p.IsUndefined() && !p.IsNull() {
			prio = toStr(p)
		}
		d.setProperty(call.String(0), val, prio)
		return js.Undefined, nil
	})
	cl.method("removeProperty", func(call *js.Call) (js.Value, error) {
		return js.Str(get(call.This()).removeProperty(call.String(0))), nil
	})
	cl.method("item", func(call *js.Call) (js.Value, error) {
		ns := get(call.This()).names()
		i := cssArgIndex(call.Arg(0), 0)
		if i < 0 || i >= len(ns) {
			return js.Str(""), nil
		}
		return js.Str(ns[i]), nil
	})
}
