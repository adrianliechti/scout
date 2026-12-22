package browser

// CSSStyleDeclaration: inline styles (element.style), rule styles
// (rule.style) and computed styles (getComputedStyle).

import (
	"strconv"
	"strings"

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
	c      *Context
	kind   cssDeclKind
	n      *html.Node
	pseudo string
	rule   *cssRule
	blk    *cssDeclBlock
	// inline: the attribute text blk was parsed from
	inlineText string
	parsed     bool
	extra      map[string]js.Value
	extraKeys  []string
}

func (d *cssStyleDecl) block() *cssDeclBlock {
	switch d.kind {
	case sdInline:
		s := attr(d.n, "style")
		if !d.parsed || s != d.inlineText {
			d.blk = cssParseInlineStyle(s, d.c.cssQuirksMode(d.n))
			d.inlineText = s
			d.parsed = true
		}
		return d.blk
	case sdRule:
		if d.rule.decls == nil {
			d.rule.decls = &cssDeclBlock{rule: d.rule}
		}
		return d.rule.decls
	}
	if d.blk == nil {
		d.blk = &cssDeclBlock{}
	}
	return d.blk
}

// changed propagates a mutation of the block.
func (d *cssStyleDecl) changed() {
	switch d.kind {
	case sdInline:
		// The attribute gets the text a script reads, numbers rounded as
		// in Chrome; the cascade takes a copy of this block, every digit
		// of its numbers, for as long as the attribute has that text (a
		// copy: the cascade's blocks are replaced, not changed, when the
		// declarations change).
		text := d.blk.cssText()
		d.inlineText = text
		d.c.cssState().inline.set(d.n, &cssInlineCache{text: text, block: d.blk.clone()})
		d.c.setAttribute(d.n, "style", text)
		d.inlineText = attr(d.n, "style")
	case sdRule:
		d.c.cssChanged()
	}
}

// cssJSPropName maps a JS property key of a CSSStyleDeclaration to a CSS
// property name.
func cssJSPropName(key string) (string, bool) {
	if key == "" || len(key) > 64 {
		return "", false
	}
	if key == "cssFloat" {
		return "float", true
	}
	var name string
	if strings.ContainsRune(key, '-') {
		for _, r := range key {
			if r >= 'A' && r <= 'Z' {
				return "", false
			}
		}
		name = key
	} else {
		var sb strings.Builder
		for i, r := range key {
			switch {
			case r >= 'A' && r <= 'Z':
				if i == 0 {
					if !strings.HasPrefix(key, "Webkit") {
						return "", false
					}
					sb.WriteByte('-')
					sb.WriteRune(r + 32)
					continue
				}
				sb.WriteByte('-')
				sb.WriteRune(r + 32)
			case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
				sb.WriteRune(r)
			default:
				return "", false
			}
		}
		name = sb.String()
		if strings.HasPrefix(name, "webkit-") {
			name = "-" + name
		}
	}
	if strings.HasPrefix(name, "--") || !cssKnownProperty(name) {
		return "", false
	}
	return name, true
}

// get returns a property's value (name lowercase, or a custom property) as
// a script reads it.
func (d *cssStyleDecl) get(name string) string {
	if d.kind == sdComputed {
		return cssExposedValue(name, d.c.cssComputedValue(d.n, d.pseudo, name))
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
	if strings.TrimSpace(value) == "" {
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
	if i, err := strconv.Atoi(key); err == nil && strconv.Itoa(i) == key {
		ns := d.names()
		if i >= 0 && i < len(ns) {
			return js.Str(ns[i])
		}
		return js.Undefined
	}
	if v, ok := d.extra[key]; ok {
		return v
	}
	name, ok := cssJSPropName(key)
	if !ok {
		return js.Undefined
	}
	return js.Str(d.get(name))
}

func (d *cssStyleDecl) Set(key string, val js.Value) bool {
	if _, err := strconv.Atoi(key); err == nil {
		return true
	}
	name, ok := cssJSPropName(key)
	if !ok {
		if d.extra == nil {
			d.extra = map[string]js.Value{}
		}
		if _, had := d.extra[key]; !had {
			d.extraKeys = append(d.extraKeys, key)
		}
		d.extra[key] = val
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
	if i, err := strconv.Atoi(key); err == nil && strconv.Itoa(i) == key {
		return i >= 0 && i < len(d.names())
	}
	if _, ok := d.extra[key]; ok {
		return true
	}
	_, ok := cssJSPropName(key)
	return ok
}

func (d *cssStyleDecl) Delete(key string) bool {
	if _, ok := d.extra[key]; ok {
		delete(d.extra, key)
		for i, k := range d.extraKeys {
			if k == key {
				d.extraKeys = append(d.extraKeys[:i], d.extraKeys[i+1:]...)
				break
			}
		}
		return true
	}
	if _, ok := cssJSPropName(key); ok {
		return false
	}
	return true
}

func (d *cssStyleDecl) Keys() []string {
	n := len(d.names())
	keys := make([]string, 0, n+len(d.extraKeys))
	for i := 0; i < n; i++ {
		keys = append(keys, strconv.Itoa(i))
	}
	return append(keys, d.extraKeys...)
}

func (c *Context) cssDeclObject(d *cssStyleDecl) *js.Object {
	o := c.newDynamic(dynKindDecl, d, c.classes()["CSSStyleDeclaration"].proto)
	c.cssState().declObjs.Set(o, d)
	return o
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
	o := c.cssDeclObject(&cssStyleDecl{c: c, kind: sdRule, rule: r})
	r.styleObj = o
	return o.Value()
}

// cssComputedStyle returns a new live computed style object.
func (c *Context) cssComputedStyle(n *html.Node, pseudo string) js.Value {
	return c.cssDeclObject(&cssStyleDecl{c: c, kind: sdComputed, n: n, pseudo: pseudo}).Value()
}

func (c *Context) cssInstallStyleDecl() {
	st := c.cssState()
	cl := c.defineClass("CSSStyleDeclaration", nil, nil)
	get := func(this js.Value) *cssStyleDecl {
		o, _ := asObj(this)
		if d := st.declObjs.Get(o); d != nil {
			return d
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
			return c.cssRuleObject(d.rule), nil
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
