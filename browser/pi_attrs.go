package browser

import (
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/htmlparse"
	"github.com/adrianliechti/scout/js"
)

// Processing instruction attributes (DOM): a processing instruction's
// attribute list is its data parsed as xml-stylesheet pseudo-attributes
// (https://www.w3.org/TR/xml-stylesheet/#dt-parsing), and changing the list
// rewrites the data. The list is derived from the data on demand, so data
// changes of any kind (data setter, CharacterData methods, ranges, cloning)
// keep the two in step.

type piAttr struct{ name, value string }

// parsePIAttrs parses data as PseudoAtts. Data that does not match, or that
// names an attribute twice, has no attributes.
func parsePIAttrs(data string) []piAttr {
	var out []piAttr
	for _, a := range htmlparse.PseudoAttributes(data) {
		out = append(out, piAttr{a.Key, a.Val})
	}
	return out
}

// piData serializes attributes back into data.
func piData(attrs []piAttr) string {
	var b strings.Builder
	esc := strings.NewReplacer("&", "&amp;", `"`, "&quot;", "<", "&lt;", ">", "&gt;")
	for i, a := range attrs {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(a.name + `="` + esc.Replace(a.value) + `"`)
	}
	return b.String()
}

func piAttrIndex(attrs []piAttr, name string) int {
	for i, a := range attrs {
		if a.name == name {
			return i
		}
	}
	return -1
}

// isXMLNameString reports whether s matches the Name production; v is the
// JS string it came from, which must have no lone surrogates.
func isXMLNameString(s string, v js.Value) bool {
	if s == "" || !v.WellFormed() {
		return false
	}
	for i, r := range s {
		if i == 0 && !xmlNameStartChar(r) || !xmlNameChar(r) {
			return false
		}
	}
	return true
}

func (c *Context) installPIAttributes(pi *class) {
	node := func(call *js.Call) *html.Node { return c.thisNode(call.This()) }
	validName := func(call *js.Call) string {
		name := call.String(0)
		if !isXMLNameString(name, call.Arg(0)) {
			c.throwDOM("InvalidCharacterError", "The string contains invalid characters.")
		}
		return name
	}
	pi.method("getAttribute", func(call *js.Call) (js.Value, error) {
		attrs := parsePIAttrs(node(call).Data)
		if i := piAttrIndex(attrs, call.String(0)); i >= 0 {
			return js.Str(attrs[i].value), nil
		}
		return js.Null, nil
	})
	pi.method("hasAttribute", func(call *js.Call) (js.Value, error) {
		return js.Bool(piAttrIndex(parsePIAttrs(node(call).Data), call.String(0)) >= 0), nil
	})
	pi.method("hasAttributes", func(call *js.Call) (js.Value, error) {
		return js.Bool(len(parsePIAttrs(node(call).Data)) > 0), nil
	})
	pi.method("getAttributeNames", func(call *js.Call) (js.Value, error) {
		var names []js.Value
		for _, a := range parsePIAttrs(node(call).Data) {
			names = append(names, js.Str(a.name))
		}
		return c.realm().NewArray(names...).Value(), nil
	})
	pi.method("setAttribute", func(call *js.Call) (js.Value, error) {
		n := node(call)
		name := validName(call)
		value := call.String(1)
		ok := call.Arg(1).WellFormed()
		for _, r := range value {
			ok = ok && xmlIsChar(r)
		}
		if !ok {
			c.throwDOM("InvalidCharacterError", "The string contains invalid characters.")
		}
		attrs := parsePIAttrs(n.Data)
		if i := piAttrIndex(attrs, name); i >= 0 {
			attrs[i].value = value
		} else {
			attrs = append(attrs, piAttr{name, value})
		}
		c.setData(n, piData(attrs))
		return js.Undefined, nil
	})
	pi.method("removeAttribute", func(call *js.Call) (js.Value, error) {
		n := node(call)
		attrs := parsePIAttrs(n.Data)
		if i := piAttrIndex(attrs, call.String(0)); i >= 0 {
			c.setData(n, piData(append(attrs[:i], attrs[i+1:]...)))
		}
		return js.Undefined, nil
	})
	pi.method("toggleAttribute", func(call *js.Call) (js.Value, error) {
		n := node(call)
		name := validName(call)
		force := call.Arg(1)
		attrs := parsePIAttrs(n.Data)
		i := piAttrIndex(attrs, name)
		if i >= 0 {
			if force.IsUndefined() || !force.Truthy() {
				c.setData(n, piData(append(attrs[:i], attrs[i+1:]...)))
				return js.False, nil
			}
			return js.True, nil
		}
		if force.IsUndefined() || force.Truthy() {
			c.setData(n, piData(append(attrs, piAttr{name, ""})))
			return js.True, nil
		}
		return js.False, nil
	})
}
