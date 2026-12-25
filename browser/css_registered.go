package browser

import (
	"math"
	"strings"
)

// Registered custom properties (@property, CSS.registerProperty; CSS
// Properties and Values API): their values are checked against the syntax
// they are registered with, and computed as values of its types.

// cssRegProp is a registered custom property.
type cssRegProp struct {
	syntax     string
	types      []cssSyntaxType // of a syntax other than "*"
	inherits   bool
	initial    string
	hasInitial bool
}

// cssSyntaxType is a component of a syntax: a type (<length>) or a keyword,
// and + or # for lists of it.
type cssSyntaxType struct {
	name string
	list byte
}

var cssSyntaxTypes = map[string]bool{"<length>": true, "<number>": true, "<percentage>": true, "<length-percentage>": true,
	"<color>": true, "<image>": true, "<url>": true, "<integer>": true, "<angle>": true, "<time>": true,
	"<resolution>": true, "<transform-function>": true, "<transform-list>": true, "<custom-ident>": true, "<string>": true}

// cssParseSyntax parses a syntax definition; it has no types for "*".
func cssParseSyntax(s string) ([]cssSyntaxType, bool) {
	if s = strings.TrimSpace(s); s == "*" {
		return nil, true
	}
	var out []cssSyntaxType
	for _, p := range strings.Split(s, "|") {
		t := cssSyntaxType{name: strings.TrimSpace(p)}
		if n := len(t.name); n > 0 && (t.name[n-1] == '+' || t.name[n-1] == '#') {
			t.name, t.list = t.name[:n-1], t.name[n-1]
		}
		if strings.HasPrefix(t.name, "<") {
			if !cssSyntaxTypes[t.name] || t.name == "<transform-list>" && t.list != 0 {
				return nil, false
			}
		} else if v := cssParseComponents(t.name); len(v) != 1 || !v[0].isToken(tkIdent) || cssIsWideKeyword(t.name) || strings.EqualFold(t.name, "default") {
			return nil, false
		}
		out = append(out, t)
	}
	return out, len(out) > 0
}

// cssRegisteredProperty returns the registration of a custom property, nil
// without one.
func (c *Context) cssRegisteredProperty(name string) *cssRegProp {
	st := c.cssState()
	if p := st.registered[name]; p != nil {
		return p
	}
	if c.doc == nil {
		return nil
	}
	return c.cssScopeFor(c.doc).registeredProperty(name)
}

func (sc *cssScope) registeredProperty(name string) *cssRegProp {
	for i := len(sc.properties) - 1; i >= 0; i-- { // the last rule counts
		if r := sc.properties[i]; r.name == name && r.reg != nil {
			return r.reg
		}
	}
	return nil
}

// registration returns what an @property rule registers, nil if it is
// invalid.
func (r *cssRule) registration() *cssRegProp {
	inherits := strings.ToLower(r.decls.get("inherits"))
	syntax := cssTrimWS(cssParseComponents(r.decls.get("syntax")))
	if len(syntax) != 1 || !syntax[0].isToken(tkString) || inherits != "true" && inherits != "false" {
		return nil
	}
	p := &cssRegProp{syntax: strings.TrimSpace(syntax[0].tok.value), inherits: inherits == "true"}
	if r.decls.find("initial-value") >= 0 {
		p.initial, p.hasInitial = r.decls.get("initial-value"), true
	}
	if !p.parse() {
		return nil
	}
	return p
}

// parse reads the syntax and checks the initial value, which must not
// depend on an element (§3.3).
func (p *cssRegProp) parse() bool {
	var ok bool
	if p.types, ok = cssParseSyntax(p.syntax); !ok {
		return false
	}
	if p.types == nil {
		return true
	}
	if !p.hasInitial || cssHasSubstFn(cssParseComponents(p.initial)) {
		return false
	}
	_, ok = p.compute(p.initial, func(float64, string) (float64, bool) { return 0, false }, nil)
	return ok
}

// cssRegisteredInitial returns the computed initial value of p.
func (c *Context) cssRegisteredInitial(es *cssElemStyle, p *cssRegProp) string {
	v, _ := c.cssRegisteredValue(es, p, p.initial)
	return v
}

// cssRegisteredValue computes the value v of the property registered as p
// for es, reporting false when it doesn't match its syntax.
func (c *Context) cssRegisteredValue(es *cssElemStyle, p *cssRegProp, v string) (string, bool) {
	if p.types == nil {
		return v, true
	}
	if cssHasSubstText(v) {
		var ok bool
		if v, ok = c.cssSubstituteVars(es, v); !ok {
			return "", false
		}
	}
	return p.compute(v, c.cssUnitsOf(es), func(color string) string { return c.cssRegisteredColor(es, color) })
}

// compute computes v as a value of p's syntax; unit converts lengths to px,
// color (if not nil) computes colors.
func (p *cssRegProp) compute(v string, unit func(n float64, u string) (float64, bool), color func(string) string) (string, bool) {
	vals := cssTrimWS(cssParseComponents(v))
	if len(vals) == 0 {
		return "", false
	}
	for _, t := range p.types {
		items := [][]cssValue{vals}
		sep := ""
		switch {
		case t.list == '#':
			items, sep = cssSplitCommas(vals), ", "
		case t.list == '+', t.name == "<transform-list>":
			items, sep = cssSplitSpaces(cssSeparate(vals)), " "
		}
		var out []string
		for _, it := range items {
			s, ok := t.compute(cssTrimWS(it), unit, color)
			if !ok {
				break
			}
			out = append(out, s)
		}
		if len(out) == len(items) {
			return strings.Join(out, sep), true
		}
	}
	return "", false
}

// compute computes one value of the type t.
func (t *cssSyntaxType) compute(vals []cssValue, unit func(n float64, u string) (float64, bool), color func(string) string) (string, bool) {
	if len(vals) != 1 {
		return "", false
	}
	v := &vals[0]
	if t.name[0] != '<' {
		return t.name, v.isToken(tkIdent) && v.tok.value == t.name
	}
	switch t.name {
	case "<custom-ident>":
		return v.tok.value, v.isToken(tkIdent) && !cssIsWideKeyword(v.tok.value) && !v.isIdent("default")
	case "<string>":
		return cssSerializeValues(vals), v.isToken(tkString)
	case "<url>":
		return cssSerializeValues(vals), v.isToken(tkURL) || v.fn && strings.EqualFold(v.tok.value, "url")
	case "<color>":
		s, ok := cssColorSpecified(v)
		if ok && color != nil {
			s = color(s)
		}
		return s, ok
	case "<image>":
		return cssNormalizeValue("list-style-image", vals)
	case "<transform-function>", "<transform-list>":
		if !v.fn {
			return "", false
		}
		if _, ok := cssNormalizeValue("transform", vals); !ok {
			return "", false
		}
		f := *v
		f.children = nil
		for _, a := range v.children {
			if q, ok := cssQuantityOf(&a, unit); ok {
				a = cssValue{tok: cssTk{typ: tkDelim, value: q.String()}}
			}
			f.children = append(f.children, a)
		}
		return cssSerializeValues([]cssValue{f}), true
	}
	if t.name == "<length-percentage>" && v.fn {
		if s, ok := cssCalcPct(v, unit); ok {
			return s, true
		}
	}
	q, ok := cssQuantityOf(v, unit)
	if !ok {
		return "", false
	}
	switch want := strings.Trim(t.name, "<>"); want {
	case "length-percentage":
		ok = q.kind == "length" || q.kind == "percentage"
	case "integer":
		if v.fn {
			q.n = math.Floor(q.n + 0.5)
		} else if ok = v.tok.isInt; !ok {
			return "", false
		}
		ok = q.kind == "number"
	case "length":
		// (0 is a length, too)
		if q.kind == "number" && q.n == 0 && !v.fn {
			q.kind = want
		}
		ok = q.kind == want
	default:
		ok = q.kind == want
	}
	return q.String(), ok
}
