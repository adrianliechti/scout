package browser

import (
	"slices"
	"strings"

	"github.com/adrianliechti/scout/js"
)

// Custom functions (CSS Mixins 1): @function rules and their calls.

// cssFunction is what an @function rule declares.
type cssFunction struct {
	params  []cssParam
	returns *cssRegProp
}

// cssParam is a parameter of a function: its type, and its default value.
type cssParam struct {
	name   string
	typ    *cssRegProp
	def    string
	hasDef bool
}

// cssUniversal is the type any value has.
var cssUniversal = &cssRegProp{syntax: "*"}

// cssParseFunctionType parses the type of a parameter or result at the
// start of vals, and returns what follows: <length>, ident, or
// type(<length> | auto).
func cssParseFunctionType(vals []cssValue) (*cssRegProp, []cssValue, bool) {
	vals = cssTrimWS(vals)
	if len(vals) == 0 {
		return nil, nil, false
	}
	n := 1
	text := ""
	if v := &vals[0]; v.fn && strings.EqualFold(v.tok.value, "type") {
		text = cssRawText(v.children)
	} else {
		if v.isDelim("<") {
			for n < len(vals) && !vals[n-1].isDelim(">") {
				n++
			}
		}
		if n < len(vals) && (vals[n].isDelim("+") || vals[n].isDelim("#")) {
			n++
		}
		text = cssRawText(vals[:n])
	}
	p := &cssRegProp{syntax: strings.TrimSpace(text)}
	var ok bool
	p.types, ok = cssParseSyntax(p.syntax)
	return p, cssTrimWS(vals[n:]), ok
}

// cssParseFunctionPrelude parses --name(parameters) [returns type]?.
func cssParseFunctionPrelude(vals []cssValue) (string, *cssFunction, bool) {
	vals = cssTrimWS(vals)
	if len(vals) == 0 || !vals[0].fn || !strings.HasPrefix(vals[0].tok.value, "--") {
		return "", nil, false
	}
	f := &cssFunction{returns: cssUniversal}
	if args := cssTrimWS(vals[0].children); len(args) > 0 {
		for _, a := range cssSplitCommas(args) {
			a = cssTrimWS(a)
			if len(a) == 0 || !a[0].isToken(tkIdent) || !strings.HasPrefix(a[0].tok.value, "--") {
				return "", nil, false
			}
			p := cssParam{name: a[0].tok.value, typ: cssUniversal}
			rest := cssTrimWS(a[1:])
			if len(rest) > 0 && !rest[0].isToken(tkColon) {
				var ok bool
				if p.typ, rest, ok = cssParseFunctionType(rest); !ok {
					return "", nil, false
				}
			}
			if len(rest) > 0 {
				if !rest[0].isToken(tkColon) {
					return "", nil, false
				}
				p.def, p.hasDef = strings.TrimSpace(cssRawText(cssTrimWS(rest[1:]))), true
			}
			f.params = append(f.params, p)
		}
	}
	if rest := cssTrimWS(vals[1:]); len(rest) > 0 {
		if !rest[0].isIdent("returns") {
			return "", nil, false
		}
		var ok bool
		if f.returns, rest, ok = cssParseFunctionType(rest[1:]); !ok || len(rest) > 0 {
			return "", nil, false
		}
	}
	return vals[0].tok.value, f, true
}

func (t *cssRegProp) typeText() string {
	if len(t.types) > 1 {
		return "type(" + t.syntax + ")"
	}
	return t.syntax
}

// text serializes the prelude of the rule.
func (f *cssFunction) text(name string) string {
	var ps []string
	for _, p := range f.params {
		s := p.name
		if p.typ.types != nil {
			s += " " + p.typ.typeText()
		}
		if p.hasDef {
			s += ": " + p.def
		}
		ps = append(ps, s)
	}
	s := name + "(" + strings.Join(ps, ", ") + ")"
	if f.returns.types != nil {
		s += " returns " + f.returns.typeText()
	}
	return s
}

// cssFnScope holds the custom properties of a call: its arguments and the
// body's, which hide those of the element and of the functions calling it.
type cssFnScope struct {
	outer      *cssFnScope
	vars       map[string]*cssLocal
	evaluating []*cssLocal

	caller *cssFnScope
	rule   *cssRule
	cyclic bool
}

// cssLocal is a custom property of a call.
type cssLocal struct {
	argument  *cssLocal // the initial value of a parameter shadowed in the body
	text      string
	typ       *cssRegProp
	value     string
	ok        bool
	computing bool
	done      bool
}

// cssVar returns the value var(name) reads for es: a local one of the
// function called, or the element's property.
func (c *Context) cssVar(es *cssElemStyle, name string) (string, bool) {
	saved := c.fnScope
	defer func() { c.fnScope = saved }()
	for s := saved; s != nil; s = s.outer {
		l := s.vars[name]
		if l == nil {
			continue
		}
		if !l.done {
			if l.computing {
				// Invalidate every local on the cycle, even when one
				// of the references has a fallback.
				for _, v := range s.evaluating[slices.Index(s.evaluating, l):] {
					v.done = true
				}
				return "", false
			}
			l.computing = true
			s.evaluating = append(s.evaluating, l)
			c.fnScope = s
			v, ok := c.cssSubstitute(es, l.text, true)
			if ok {
				switch strings.ToLower(v) {
				case "inherit":
					v, ok = c.cssInheritedVar(es, name)
				case "initial", "unset", "revert", "revert-layer", "revert-rule":
					v, ok = l.initial()
				}
			}
			if ok && l.typ != nil {
				v, ok = c.cssRegisteredValue(es, l.typ, v)
			}
			s.evaluating = s.evaluating[:len(s.evaluating)-1]
			l.computing = false
			if !l.done {
				l.value, l.ok, l.done = v, ok, true
			}
		}
		return l.value, l.ok
	}
	c.fnScope = nil
	return c.cssCustom(es, name)
}

func (l *cssLocal) initial() (string, bool) {
	if l.argument == nil {
		return "", false
	}
	return l.argument.value, l.argument.ok
}

// cssInheritedVar reads the parent of the current function or, outside
// one, the element's inherited value, including a registered initial value.
func (c *Context) cssInheritedVar(es *cssElemStyle, name string) (string, bool) {
	if scope := c.fnScope; scope != nil {
		c.fnScope = scope.outer
		defer func() { c.fnScope = scope }()
		return c.cssVar(es, name)
	}
	if parent := c.cssParentStyle(es); parent != nil {
		return c.cssCustom(parent, name)
	}
	if reg := c.cssRegisteredProperty(name); reg != nil && reg.hasInitial {
		return c.cssRegisteredInitial(es, reg), true
	}
	return "", false
}

// cssCall evaluates a call of a custom function.
func (c *Context) cssCall(es *cssElemStyle, v *cssValue, depth int) ([]cssValue, bool) {
	r := c.cssFunctionNamed(es, v.tok.value)
	if r == nil {
		return nil, false
	}
	// the arguments, computed where the call is
	call := &cssFnScope{outer: c.fnScope, vars: map[string]*cssLocal{}}
	var args [][]cssValue
	if a := cssTrimWS(v.children); len(a) > 0 {
		args = cssSplitCommas(a)
	}
	if len(args) > len(r.fn.params) {
		return nil, false
	}
	for i, p := range r.fn.params {
		l := &cssLocal{typ: p.typ, done: true}
		if i < len(args) {
			a := cssTrimWS(args[i])
			if len(a) == 1 && a[0].block == '{' {
				a = a[0].children
			}
			if a, ok := c.cssSubstVals(es, a, depth); ok {
				l.value, l.ok = c.cssRegisteredValue(es, p.typ, strings.TrimSpace(cssRawText(a)))
			}
		}
		if !l.ok {
			if p.hasDef {
				*l = cssLocal{typ: p.typ, text: p.def} // (it may read other parameters)
			} else if i >= len(args) {
				return nil, false
			}
			// An invalid supplied argument still shadows the caller. The
			// body may provide its own var() fallback for that parameter.
		}
		call.vars[p.name] = l
	}
	// Only the body and parameter defaults are guarded: --f(--f(x))
	// is valid. Follow active calls, not the lexical scopes: var() can
	// hide the caller while computing a local or an element property.
	for active := c.fnCall; active != nil; active = active.caller {
		if active.rule == r {
			for f := c.fnCall; f != active.caller; f = f.caller {
				f.cyclic = true
			}
			return nil, false
		}
	}
	call.rule, call.caller = r, c.fnCall
	c.fnScope, c.fnCall = call, call
	defer func() { c.fnScope, c.fnCall = call.outer, call.caller }()
	// Defaults see the other arguments, before body declarations shadow
	// them. Resolve even unused definitions, which can cycle with the call.
	for _, p := range r.fn.params {
		if !call.vars[p.name].done {
			c.cssVar(es, p.name)
		}
	}
	result, found := "", false
	c.cssFunctionDecls(es, r.children, func(d *cssDecl) {
		if d.name == "result" {
			result, found = d.value, true
		} else {
			l := &cssLocal{text: d.value}
			if old := call.vars[d.name]; old != nil {
				l.argument = old.argument
				if old.done {
					l.argument = old
				}
			}
			call.vars[d.name] = l
		}
	})
	if !found || call.cyclic {
		return nil, false
	}
	for name, l := range call.vars {
		if !l.done {
			c.cssVar(es, name)
		}
	}
	out, ok := c.cssSubstVals(es, cssParseComponents(result), depth)
	if call.cyclic {
		return nil, false
	}
	if !ok || r.fn.returns.types == nil {
		return out, ok
	}
	s, ok := c.cssRegisteredValue(es, r.fn.returns, strings.TrimSpace(cssRawText(out)))
	return cssParseComponents(s), ok
}

// cssFunctionDecls gives the declarations of a function's body that apply
// for es to fn, in order.
func (c *Context) cssFunctionDecls(es *cssElemStyle, rules []*cssRule, fn func(d *cssDecl)) {
	for _, r := range rules {
		switch r.kind {
		case cssRuleFunctionDecls:
			for i := range r.decls.decls {
				fn(&r.decls.decls[i])
			}
			continue
		case cssRuleMedia:
			if !c.cssMediaMatches(r.media) {
				continue
			}
		case cssRuleSupports:
			if !cssSupportsCondition(r.condition) {
				continue
			}
		case cssRuleContainer:
			if cc := cssParseContainerCond(r.condition); cc == nil || !c.cssContainerCondMatches(cc, es.n, es.pseudo != "") {
				continue
			}
		}
		c.cssFunctionDecls(es, r.children, fn)
	}
}

// cssLayeredRule is a rule and the cascade layer it is in.
type cssLayeredRule struct {
	rule  *cssRule
	layer *cssLayer
}

// cssFunctionNamed returns the @function rule for name, nil without one:
// the last of those in the strongest layer, in the tree of es or, failing
// that, in those of its hosts.
func (c *Context) cssFunctionNamed(es *cssElemStyle, name string) *cssRule {
	root := rootOf(es.n)
	for root != nil {
		fns := c.cssScopeFor(root).functions
		var best *cssLayeredRule
		for i := range fns {
			if f := &fns[i]; f.rule.name == name && (best == nil || f.layer.rank >= best.layer.rank) {
				best = f
			}
		}
		if best != nil {
			return best.rule
		}
		h := c.shadowHosts.get(root)
		if h == nil {
			break
		}
		root = rootOf(h)
	}
	return nil
}

// cssInstallFunctionRules defines the objects of @function rules.
func (c *Context) cssInstallFunctionRules(rule, grouping *class) {
	vm := c.realm()
	fr := c.defineClass("CSSFunctionRule", grouping, nil)
	fr.getter("name", func(this js.Value) (js.Value, error) { return js.Str(c.cssThisAtRule(this, cssRuleFunction).name), nil })
	fr.getter("returnType", func(this js.Value) (js.Value, error) {
		return js.Str(c.cssThisAtRule(this, cssRuleFunction).fn.returns.syntax), nil
	})
	fr.method("getParameters", func(call *js.Call) (js.Value, error) {
		var out []js.Value
		for _, p := range c.cssThisAtRule(call.This(), cssRuleFunction).fn.params {
			o := vm.NewObject()
			if p.hasDef {
				_ = o.Set("defaultValue", js.Str(p.def))
			}
			_ = o.Set("name", js.Str(p.name))
			_ = o.Set("type", js.Str(p.typ.syntax))
			out = append(out, o.Value())
		}
		return vm.NewArray(out...).Value(), nil
	})
	c.defineClass("CSSFunctionDeclarations", rule, nil).getter("style", func(this js.Value) (js.Value, error) {
		return c.cssRuleStyle(c.cssThisRule(this)), nil
	})
}
