package browser

import (
	"slices"
	"strings"
)

// Style queries (css-conditional-5 §4.3): style() conditions of @container
// rules and of if(), which compare an element's custom properties.

// styleQueried reports whether a style() condition of an @container rule
// reads one of the custom properties names, or any with nil.
func (st *cssState) styleQueried(names []string) bool {
	for _, sc := range st.scopes {
		if len(sc.styleQueries) > 0 && (names == nil || cssAnyIn(sc.styleQueries, names)) {
			return true
		}
	}
	return false
}

// cssParseStyleQuery parses style(...), adding the custom properties it
// reads to names.
func cssParseStyleQuery(v *cssValue, names *[]string) (*cssMCond, bool) {
	var g cssCondGrammar
	g = cssCondGrammar{fn: cssEnclosed, parens: func(children []cssValue) (*cssMCond, bool) {
		return cssParseStyleFeature(children, names)
	}}
	var toks []cssValue
	for _, t := range v.children {
		if !t.isWS() {
			toks = append(toks, t)
		}
	}
	if len(toks) == 0 {
		return nil, false
	}
	var m *cssMCond
	ok := false
	if toks[0].block == '(' || toks[0].fn || toks[0].isIdent("not") {
		m, ok = g.parse(toks, true)
	} else if m, ok = cssParseStyleFeature(v.children, names); ok {
		m.text = strings.TrimSuffix(strings.TrimPrefix(m.text, "("), ")")
	}
	if !ok {
		return cssEnclosed(v)
	}
	return &cssMCond{op: m.op, kids: m.kids, test: m.test, text: "style(" + m.text + ")"}, true
}

// cssParseStyleFeature parses a feature of a style query: a custom property
// that has a value, one equal to a value, or a comparison of them.
func cssParseStyleFeature(children []cssValue, names *[]string) (*cssMCond, bool) {
	vals := cssTrimWS(children)
	if len(vals) == 0 {
		return nil, false
	}
	note := func(v []cssValue) {
		for i := range v {
			if v[i].isToken(tkIdent) && strings.HasPrefix(v[i].tok.value, "--") && !slices.Contains(*names, v[i].tok.value) {
				*names = append(*names, v[i].tok.value)
			}
			if len(v[i].children) > 0 {
				cssNoteVars(v[i].children, names)
			}
		}
	}
	text := "(" + cssRawText(vals) + ")"
	custom := vals[0].isToken(tkIdent) && strings.HasPrefix(vals[0].tok.value, "--")
	name := vals[0].tok.value
	rest := cssTrimWS(vals[1:])
	if custom && len(rest) == 0 {
		note(vals[:1])
		return &cssMCond{op: "test", text: text, test: func(c *Context) int {
			v, ok := c.cssVar(c.cqEval.es, name)
			if reg := c.cssRegisteredProperty(name); ok && reg != nil && reg.hasInitial {
				ok = v != c.cssRegisteredInitial(c.cqEval.es, reg)
			}
			return cssTruth(ok)
		}}, true
	}
	if vals[0].isToken(tkIdent) && len(rest) > 0 && rest[0].isToken(tkColon) {
		want := cssTrimWS(rest[1:])
		if !custom {
			if !cssKnownProperty(strings.ToLower(name)) {
				return nil, false
			}
			return &cssMCond{op: "unknown", text: text}, true // (custom properties only, as Chrome)
		}
		if n := len(want); n > 1 && want[n-1].isIdent("important") && want[n-2].isDelim("!") {
			want = cssTrimWS(want[:n-2])
		}
		text = "(" + name + ": " + cssRawText(want) + ")"
		note(vals[:1])
		cssNoteVars(want, names)
		return &cssMCond{op: "test", text: text, test: func(c *Context) int {
			return cssTruth(c.cssCustomEquals(c.cqEval.es, name, want))
		}}, true
	}
	parts, ops := cssSplitComparisons(vals)
	if len(ops) == 0 || len(ops) > 2 || len(ops) == 2 && (ops[0] == "=" || ops[1] == "=" || ops[0][0] != ops[1][0]) ||
		slices.ContainsFunc(parts, func(p []cssValue) bool { return len(p) == 0 }) {
		return nil, false
	}
	for _, p := range parts {
		note(p)
	}
	return &cssMCond{op: "test", text: text, test: func(c *Context) int {
		es := c.cqEval.es
		var nums []cssQuantity
		for _, p := range parts {
			if len(p) == 1 && p[0].isToken(tkIdent) && strings.HasPrefix(p[0].tok.value, "--") {
				v, ok := c.cssVar(es, p[0].tok.value)
				if !ok {
					return 0
				}
				p = cssTrimWS(cssParseComponents(v))
			} else if cssHasSubstFn(p) {
				var ok bool
				if p, ok = c.cssSubstVals(es, p, 0); !ok {
					return 0
				}
				p = cssTrimWS(p)
			}
			if len(p) != 1 {
				return 0
			}
			q, ok := cssQuantityOf(&p[0], c.cssUnitsOf(es))
			if !ok {
				return 0
			}
			nums = append(nums, q)
		}
		for i, op := range ops {
			if nums[i].kind != nums[i+1].kind || !cssMCompare(nums[i].n, op, nums[i+1].n) {
				return 0
			}
		}
		return 1
	}}, true
}

func cssTruth(b bool) int {
	if b {
		return 1
	}
	return 0
}

// cssNoteVars adds the custom properties that the var() functions, style()
// conditions and calls in vals read to names.
func cssNoteVars(vals []cssValue, names *[]string) {
	for i := range vals {
		v := &vals[i]
		if v.fn && (strings.EqualFold(v.tok.value, "var") || strings.EqualFold(v.tok.value, "inherit")) {
			if args := cssTrimWS(v.children); len(args) > 0 && args[0].isToken(tkIdent) && !slices.Contains(*names, args[0].tok.value) {
				*names = append(*names, args[0].tok.value)
			}
		}
		if v.fn && strings.EqualFold(v.tok.value, "style") {
			_, _ = cssParseStyleQuery(v, names)
		}
		cssNoteVars(v.children, names)
	}
}

// cssCustomEquals reports whether the custom property name of es has the
// value want.
func (c *Context) cssCustomEquals(es *cssElemStyle, name string, want []cssValue) bool {
	got, ok := c.cssVar(es, name)
	reg := c.cssRegisteredProperty(name)
	if len(want) == 1 && want[0].isToken(tkIdent) && cssIsWideKeyword(want[0].tok.value) {
		if scope := c.fnScope; scope != nil {
			var v string
			var valid bool
			switch strings.ToLower(want[0].tok.value) {
			case "inherit":
				v, valid = c.cssInheritedVar(es, name)
			case "initial", "unset":
				if l := scope.vars[name]; l != nil {
					if l.argument != nil || l.typ == nil {
						v, valid = l.initial()
					} else {
						v, valid = l.value, l.ok
					}
				}
			default:
				return false
			}
			return ok == valid && got == v
		}
		inherits := reg == nil || reg.inherits
		v, valid := "", false
		switch kw := strings.ToLower(want[0].tok.value); {
		case kw == "inherit" || kw == "unset" && inherits:
			if ps := c.cssParentStyle(es); ps != nil {
				v, valid = c.cssCustom(ps, name)
			}
		case kw != "initial" && kw != "unset":
			return false
		}
		if !valid && reg != nil && reg.hasInitial {
			v, valid = c.cssRegisteredInitial(es, reg), true
		}
		return ok == valid && got == v
	}
	if !ok {
		return false
	}
	if cssHasSubstFn(want) {
		var valid bool
		if want, valid = c.cssSubstVals(es, want, 0); !valid {
			return false
		}
	}
	text := strings.TrimSpace(cssRawText(cssTrimWS(want)))
	if reg != nil && reg.syntax != "*" {
		v, valid := c.cssRegisteredValue(es, reg, text)
		return valid && got == v
	}
	return got == text || cssSerializeValues(cssTrimWS(cssParseComponents(got))) == cssSerializeValues(cssTrimWS(want))
}

// cssSplitComparisons splits values at their comparison operators.
func cssSplitComparisons(vals []cssValue) (parts [][]cssValue, ops []string) {
	cur := []cssValue{}
	for i := 0; i < len(vals); i++ {
		v := vals[i]
		if v.isDelim("<") || v.isDelim(">") || v.isDelim("=") {
			op := v.tok.value
			if op != "=" && i+1 < len(vals) && vals[i+1].isDelim("=") {
				op += "="
				i++
			}
			parts = append(parts, cssTrimWS(cur))
			ops = append(ops, op)
			cur = []cssValue{}
			continue
		}
		cur = append(cur, v)
	}
	return append(parts, cssTrimWS(cur)), ops
}

// cssQuantity is a computed number: a "number", "percentage", "length" (px),
// "angle" (deg), "time" (s) or "resolution" (dppx).
type cssQuantity struct {
	n    float64
	kind string
}

// String serializes q as a computed value.
func (q cssQuantity) String() string {
	switch q.kind {
	case "percentage":
		return cssNum(q.n) + "%"
	case "length":
		return cssPx(q.n)
	case "angle":
		return cssNum(q.n) + "deg"
	case "time":
		return cssNum(q.n) + "s"
	case "resolution":
		return cssNum(q.n) + "dppx"
	}
	return cssNum(q.n)
}

// cssQuantityOf computes a single numeric value; unit converts lengths to
// px.
func cssQuantityOf(v *cssValue, unit func(n float64, u string) (float64, bool)) (cssQuantity, bool) {
	res := func(n float64, u string) (float64, bool) {
		if u == "" || u == "%" {
			return n, true
		}
		if t, ok := calcUnits[strings.ToLower(u)]; ok && t.canon != "" {
			return n * t.f, true
		}
		return unit(n, u)
	}
	switch {
	case v.isToken(tkNumber):
		return cssQuantity{v.tok.num, "number"}, true
	case v.isToken(tkPercentage):
		return cssQuantity{v.tok.num, "percentage"}, true
	case v.isToken(tkDimension):
		n, ok := res(v.tok.num, v.tok.value)
		return cssQuantity{n, cssUnitKind(v.tok.value)}, ok
	case v.fn:
		cl, ok := cssParseCalc(v)
		if !ok {
			return cssQuantity{}, false
		}
		kind := cl.kind()
		n, ok := cl.eval(res)
		return cssQuantity{n, kind}, ok && kind != "length-percentage"
	}
	return cssQuantity{}, false
}

// cssUnitsOf returns what converts lengths to px for es.
func (c *Context) cssUnitsOf(es *cssElemStyle) func(n float64, u string) (float64, bool) {
	fs := -1.0
	return func(n float64, u string) (float64, bool) {
		if fs < 0 {
			fs = c.cssFontSize(es)
		}
		return c.cssLengthPx(es, &cssValue{tok: cssTk{typ: tkDimension, num: n, value: u}}, fs, -1)
	}
}
