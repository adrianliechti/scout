package browser

import (
	"hash/fnv"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"unsafe"

	"github.com/adrianliechti/scout/html"
)

// Arbitrary substitution functions (CSS Values 5 §3): var(), env(), attr(),
// if() and calls of @function functions (css_function.go) make a declaration
// valid as long as they are well-formed; their results are put in their
// place when the value is computed. sibling-index(), sibling-count() and
// random() are replaced the same way, but only in the values of properties of
// a type: a custom property passes them on to what reads it.

// cssIsSubst reports whether a function of this name is replaced when the
// value it is in is computed.
func cssIsSubst(name string) bool {
	if strings.HasPrefix(name, "--") {
		return len(name) > 2
	}
	switch len(name) {
	case 2:
		return strings.EqualFold(name, "if")
	case 3:
		return strings.EqualFold(name, "var") || strings.EqualFold(name, "env")
	case 4:
		return strings.EqualFold(name, "attr")
	case 7:
		return strings.EqualFold(name, "inherit")
	case 6, 13:
		return cssIsLateFn(name)
	}
	return false
}

// cssIsLateFn reports whether a function has a value of a known type that
// depends on the element whose property is computed.
func cssIsLateFn(name string) bool {
	return strings.EqualFold(name, "sibling-index") || strings.EqualFold(name, "sibling-count") || strings.EqualFold(name, "random")
}

// cssHasSubstFn reports whether vals contain functions cssSubstVals
// replaces.
func cssHasSubstFn(vals []cssValue) bool {
	for i := range vals {
		v := &vals[i]
		if v.fn && cssIsSubst(v.tok.value) || len(v.children) > 0 && cssHasSubstFn(v.children) {
			return true
		}
	}
	return false
}

// cssHasSubstText is cssHasSubstFn of a value's text.
func cssHasSubstText(s string) bool {
	for i := 0; ; i++ {
		j := strings.IndexByte(s[i:], '(')
		if j < 0 {
			return false
		}
		i += j
		k := i
		for k > 0 && (s[k-1] == '-' || s[k-1] == '_' || s[k-1] >= 0x80 || cssIsAlnum(s[k-1])) {
			k--
		}
		if cssIsSubst(s[k:i]) {
			return true
		}
	}
}

func cssIsAlnum(b byte) bool {
	return 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' || '0' <= b && b <= '9'
}

// cssSubstValid reports whether the substitution functions in vals are
// well-formed. of notes in elem whether they depend on the element itself,
// not only on its declarations and what it inherits.
func cssSubstValid(vals []cssValue, elem *bool) bool {
	for i := range vals {
		v := &vals[i]
		if v.fn && cssIsSubst(v.tok.value) {
			args := cssTrimWS(v.children)
			ok := true
			switch name := strings.ToLower(v.tok.value); name {
			case "var", "inherit":
				if name == "inherit" {
					*elem = true
				}
				ok = len(args) > 0 && args[0].isToken(tkIdent) && len(args[0].tok.value) > 2 && strings.HasPrefix(args[0].tok.value, "--")
				if rest := cssTrimWS(args[min(1, len(args)):]); ok && len(rest) > 0 {
					ok = rest[0].isToken(tkComma)
					if name == "inherit" {
						fallback := cssTrimWS(rest[1:])
						if len(fallback) > 1 && slices.ContainsFunc(fallback, func(v cssValue) bool { return v.block == '{' }) {
							return false
						}
					}
				}
			case "env":
				ok = len(args) > 0 && args[0].isToken(tkIdent)
				for _, a := range args[min(1, len(args)):] {
					if a.isToken(tkComma) {
						break
					}
					ok = ok && (a.isWS() || a.isToken(tkNumber) && a.tok.isInt && a.tok.num >= 0)
				}
			case "attr":
				*elem = true
				_, ok = cssParseAttrFn(args)
			case "if":
				_, ok = cssParseIf(v.children)
			case "sibling-index", "sibling-count":
				*elem = true
				ok = len(args) == 0
			case "random":
				*elem = true
				_, _, ok = cssParseRandom(v)
			default:
				*elem = true // (what its body reads)
			}
			if !ok {
				return false
			}
		}
		if len(v.children) > 0 && !cssSubstValid(v.children, elem) {
			return false
		}
	}
	return true
}

// cssOnlyLate reports whether the functions in vals that are replaced later
// all have a known type.
func cssOnlyLate(vals []cssValue) bool {
	for i := range vals {
		v := &vals[i]
		if v.fn && cssIsSubst(v.tok.value) && !cssIsLateFn(v.tok.value) || len(v.children) > 0 && !cssOnlyLate(v.children) {
			return false
		}
	}
	return true
}

// cssOnlyEarly reports whether vals have no late function, nor a call that
// may return one.
func cssOnlyEarly(vals []cssValue) bool {
	for i := range vals {
		v := &vals[i]
		if v.fn && (cssIsLateFn(v.tok.value) || strings.HasPrefix(v.tok.value, "--")) || len(v.children) > 0 && !cssOnlyEarly(v.children) {
			return false
		}
	}
	return true
}

// A direct math function in steps() still has calculated-value range
// rules after substitution. Preserve that distinction from a literal.
func cssSubstChildren(v *cssValue) []cssValue {
	parts := v.children
	if v.fn && strings.EqualFold(v.tok.value, "steps") {
		for i := range parts {
			if parts[i].isWS() {
				continue
			}
			if p := &parts[i]; p.fn && cssIsLateFn(p.tok.value) {
				parts = slices.Clone(parts)
				parts[i] = cssValue{fn: true, tok: cssTk{typ: tkFunction, value: "calc"}, children: []cssValue{*p}}
			}
			break
		}
	}
	return parts
}

// cssLateSample puts sample values in the place of the late functions in
// vals, to check the types.
func cssLateSample(vals []cssValue) []cssValue {
	out := slices.Clone(vals)
	for i := range out {
		v := &out[i]
		if len(v.children) > 0 {
			v.children = cssLateSample(cssSubstChildren(v))
		}
		switch {
		case !v.fn || !cssIsLateFn(v.tok.value):
		case strings.EqualFold(v.tok.value, "random"):
			if _, args, ok := cssParseRandom(v); ok {
				*v = cssFixedRandom(0, args)
			}
		default:
			*v = cssInteger(1)
		}
	}
	return out
}

// cssParseRandom splits random() into what says which calls share a value
// (nil: by default none) and the rest: its minimum, maximum and step.
func cssParseRandom(v *cssValue) (key, args []cssValue, ok bool) {
	parts := cssSplitCommas(cssTrimWS(v.children))
	if len(parts) > 2 {
		for _, k := range parts[0] {
			if !k.isWS() {
				key = append(key, k)
			}
		}
		switch {
		case len(key) == 0:
			return nil, nil, false
		case len(key) == 1 && key[0].isIdent("auto"):
			key, parts = nil, parts[1:]
		case len(key) == 2 && key[0].isIdent("fixed"):
			if !key[1].isToken(tkNumber) || key[1].tok.num < 0 || key[1].tok.num > 1 {
				return nil, nil, false
			}
			parts = parts[1:]
		default:
			seen := [3]bool{}
			for _, k := range key {
				i := 0
				switch {
				case !k.isToken(tkIdent):
					key = nil
				case strings.HasPrefix(k.tok.value, "--"):
				case k.isIdent("element-scoped"):
					i = 1
				case k.isIdent("property-scoped"), k.isIdent("property-index-scoped"):
					i = 2
				default:
					key = nil
				}
				if key == nil {
					break
				}
				if seen[i] {
					return nil, nil, false
				}
				seen[i] = true
			}
			if key != nil {
				parts = parts[1:]
			}
		}
	}
	if len(parts) < 2 || len(parts) > 3 {
		return nil, nil, false
	}
	for i, p := range parts {
		if i > 0 {
			args = append(args, cssValue{tok: cssTk{typ: tkComma, value: ","}}, cssSpace)
		}
		args = append(args, cssTrimWS(p)...)
	}
	return key, args, true
}

// cssRandomFn is the name random() has once its number is drawn: always with
// fixed.
const cssRandomFn = "-scout-random"

// cssFixedRandom returns random(fixed r, args).
func cssFixedRandom(r float64, args []cssValue) cssValue {
	kids := append([]cssValue{{tok: cssTk{typ: tkIdent, value: "fixed"}}, cssSpace,
		{tok: cssTk{typ: tkNumber, num: r, repr: strconv.FormatFloat(r, 'f', -1, 64)}},
		{tok: cssTk{typ: tkComma, value: ","}}, cssSpace}, args...)
	return cssValue{fn: true, tok: cssTk{typ: tkFunction, value: cssRandomFn}, children: kids}
}

// cssRandom draws the number of a random() of a property of es: the same one
// for calls with the same key.
func (c *Context) cssRandom(es *cssElemStyle, key []cssValue) float64 {
	if len(key) == 2 && key[0].isIdent("fixed") {
		return key[1].tok.num
	}
	st := c.cssState()
	if st.randomSeed == 0 {
		st.randomSeed = rand.Uint64() | 1
	}
	st.randomCalls++
	prop := ""
	if n := len(es.inProgress); n > 0 {
		prop = es.inProgress[n-1]
	}
	h := fnv.New64a()
	add := func(s string) { h.Write([]byte(s)); h.Write([]byte{0}) }
	element := func() {
		add(strconv.FormatUint(uint64(uintptr(unsafe.Pointer(es.n))), 36))
		add(es.pseudo)
	}
	index := func() { add(prop); add(strconv.Itoa(st.randomCalls)) }
	add(strconv.FormatUint(st.randomSeed, 36))
	if key == nil {
		element()
		index()
	}
	for _, k := range key {
		switch {
		case k.isIdent("element-scoped"):
			element()
		case k.isIdent("property-scoped"):
			add(prop)
		case k.isIdent("property-index-scoped"):
			index()
		default:
			add(k.tok.value)
		}
	}
	x := h.Sum64() // (mixed: similar keys have similar sums)
	x ^= x >> 33
	x *= 0xff51afd7ed558ccd
	x ^= x >> 33
	return float64(x>>11) / (1 << 53)
}

func cssInteger(n int) cssValue {
	return cssValue{tok: cssTk{typ: tkNumber, num: float64(n), isInt: true, repr: cssNumberString(float64(n))}}
}

// cssSubstituteVars replaces the substitution functions in a value. It
// reports false when the value is invalid at computed-value time.
func (c *Context) cssSubstituteVars(es *cssElemStyle, text string) (string, bool) {
	return c.cssSubstitute(es, text, false)
}

// cssSubstitute is cssSubstituteVars. In the value of a custom property the
// late functions stay.
func (c *Context) cssSubstitute(es *cssElemStyle, text string, custom bool) (string, bool) {
	st := c.cssState()
	// A local, a custom property or a typed attribute can start a new
	// substitution. Keep the depth limit across these boundaries too.
	if st.substDepth >= 256 {
		return "", false
	}
	st.substDepth++
	defer func() { st.substDepth-- }()
	vals := cssParseComponents(text)
	savedCustom, savedCalls := st.substCustom, st.randomCalls
	st.substCustom, st.randomCalls = custom, 0
	defer func() { st.substCustom, st.randomCalls = savedCustom, savedCalls }()
	out, ok := c.cssSubstVals(es, vals, 0)
	if !ok {
		return "", false
	}
	return strings.TrimSpace(cssRawText(out)), true
}

// CSS Values 5, "Long Substitutions": cap the expanded sequence, including
// nested blocks. A short chain of variables can double in size at each
// step, without ever reaching the recursion limit. Charge both token
// storage and the text it refers to before appending or serializing it.
const (
	cssMaxSubstTokens = 1 << 14
	cssMaxSubstBytes  = 1 << 20
)

type cssSubstSize struct {
	tokens, bytes int
}

func (size *cssSubstSize) add(vals []cssValue) bool {
	size.tokens += len(vals)
	if size.tokens > cssMaxSubstTokens {
		return false
	}
	for i := range vals {
		v := &vals[i]
		size.bytes += len(v.tok.value) + len(v.tok.repr)
		if size.bytes > cssMaxSubstBytes || len(v.children) != 0 && !size.add(v.children) {
			return false
		}
	}
	return true
}

func (c *Context) cssSubstVals(es *cssElemStyle, vals []cssValue, depth int) ([]cssValue, bool) {
	return c.cssSubstSequence(es, vals, depth, false)
}

func (c *Context) cssSubstSequence(es *cssElemStyle, vals []cssValue, depth int, imageSet bool) ([]cssValue, bool) {
	if depth > 32 {
		return nil, false
	}
	if !cssHasSubstFn(vals) {
		return vals, true
	}
	// Substitution is of tokens: words meeting at its edges stay apart
	// ("4px" and "solid" in "var(--w)solid" with --w: 4px), and the text
	// the result serializes to is re-tokenized, so spaces keep them apart.
	st := c.cssState()
	var size cssSubstSize
	var out []cssValue
	if len(vals) > 1 {
		out = make([]cssValue, 0, min(len(vals), cssMaxSubstTokens))
	}
	subst := false // the last values appended were substituted
	for i := range vals {
		v := vals[i]
		if subst && len(out) > 0 && cssWordLike(&out[len(out)-1]) && cssWordLike(&v) {
			out = append(out, cssSpace)
		}
		subst = false
		if v.fn && cssIsSubst(v.tok.value) && !(cssIsLateFn(v.tok.value) && st.substCustom) {
			before := st.attrUses
			sub, ok := c.cssSubstFn(es, &v, depth+1)
			// The whole substitution is attr()-tainted, including a URL
			// selected by a condition that read an attribute.
			if !ok || !st.substCustom && before != st.attrUses && (imageSet || cssSubstHasURL(sub)) {
				return nil, false
			}
			sub = cssTrimWS(sub)
			if !size.add(sub) {
				return nil, false
			}
			if len(vals) == 1 {
				// A lone var() can use the same immutable components
				// as its value or fallback, just like a literal.
				return sub, true
			}
			if len(sub) > 0 && len(out) > 0 && cssWordLike(&out[len(out)-1]) && cssWordLike(&sub[0]) {
				out = append(out, cssSpace)
			}
			out = append(out, sub...)
			subst = true
			continue
		}
		if v.fn || v.block != 0 {
			before := st.attrUses
			children := v.children
			if !st.substCustom {
				children = cssSubstChildren(&v)
			}
			ch, ok := c.cssSubstSequence(es, children, depth, cssIsImageSet(&v))
			if !ok {
				return nil, false
			}
			if !st.substCustom && before != st.attrUses {
				// An image-set's type or resolution can select a URL.
				// A color in a gradient can't influence that selection.
				if cssURLFunction(&v) || imageSet && !cssGradientFns[strings.ToLower(v.tok.value)] {
					return nil, false
				}
			}
			v.children = ch
		}
		if !size.add([]cssValue{v}) {
			return nil, false
		}
		out = append(out, v)
	}
	return out, true
}

func cssURLFunction(v *cssValue) bool {
	return v.fn && (strings.EqualFold(v.tok.value, "url") || strings.EqualFold(v.tok.value, "src"))
}

func cssSubstHasURL(vals []cssValue) bool {
	for i := range vals {
		v := &vals[i]
		if v.isToken(tkURL) || cssURLFunction(v) || cssIsImageSet(v) || len(v.children) > 0 && cssSubstHasURL(v.children) {
			return true
		}
	}
	return false
}

// cssSubstFn returns what a substitution function is replaced by.
func (c *Context) cssSubstFn(es *cssElemStyle, v *cssValue, depth int) ([]cssValue, bool) {
	args := cssTrimWS(v.children)
	switch name := strings.ToLower(v.tok.value); name {
	case "var", "inherit":
		if len(args) == 0 || !args[0].isToken(tkIdent) || !strings.HasPrefix(args[0].tok.value, "--") {
			return nil, false
		}
		// An empty value is a valid one (the "space toggle" idiom relies
		// on it): only the guaranteed-invalid value takes the fallback.
		var val string
		var ok bool
		if name == "inherit" {
			val, ok = c.cssInheritedVar(es, args[0].tok.value)
		} else {
			val, ok = c.cssVar(es, args[0].tok.value)
		}
		if ok {
			if len(val) > cssMaxSubstBytes {
				return nil, false
			}
			return c.cssSubstVals(es, cssParseComponents(val), depth)
		}
		if rest := cssTrimWS(args[1:]); len(rest) > 0 && rest[0].isToken(tkComma) {
			fallback := cssTrimWS(rest[1:])
			if name == "inherit" && len(fallback) == 1 && fallback[0].block == '{' {
				fallback = fallback[0].children
			}
			return c.cssSubstVals(es, fallback, depth)
		}
		return nil, false
	case "env":
		// env(name [, fallback]): a known variable is used even when its
		// fallback is invalid
		comma := slices.IndexFunc(args, func(a cssValue) bool { return a.isToken(tkComma) })
		name := args
		if comma >= 0 {
			name = cssTrimWS(args[:comma])
		}
		if len(name) == 1 && name[0].isToken(tkIdent) {
			if tk, ok := cssEnvVars[name[0].tok.value]; ok {
				return []cssValue{{tok: tk}}, true
			}
		}
		if comma < 0 {
			return nil, false
		}
		return c.cssSubstVals(es, args[comma+1:], depth)
	case "attr":
		return c.cssAttrValue(es, args, depth)
	case "if":
		branches, ok := cssParseIf(v.children)
		if !ok {
			return nil, false
		}
		saved := c.cqEval
		defer func() { c.cqEval = saved }()
		for _, b := range branches {
			c.cqEval = &cssCQEval{es: es}
			if b.cond == nil || c.cssEvalMCond(b.cond) == 1 {
				c.cqEval = saved
				return c.cssSubstVals(es, b.value, depth)
			}
		}
		return nil, false
	case "sibling-index":
		return []cssValue{cssInteger(c.cssSiblingIndex(es))}, true
	case "sibling-count":
		return []cssValue{cssInteger(c.cssSiblingCount(es))}, true
	case "random":
		key, rest, ok := cssParseRandom(v)
		if !ok {
			return nil, false
		}
		r := c.cssRandom(es, key)
		rest, ok = c.cssSubstVals(es, rest, depth)
		return []cssValue{cssFixedRandom(r, rest)}, ok
	}
	return c.cssCall(es, v, depth)
}

// cssSiblingIndex returns the place of the element of es among its element
// siblings, from 1.
func (c *Context) cssSiblingIndex(es *cssElemStyle) int {
	n, st := es.n, c.cssState()
	st.siblingReads, es.siblings = true, true
	if own := st.styles[n]; own != nil {
		own.siblings = true
	}
	i := 1
	for p := n.PrevSibling; p != nil; p = p.PrevSibling {
		if p.Type == html.ElementNode {
			i++
		}
	}
	return i
}

func (c *Context) cssSiblingCount(es *cssElemStyle) int {
	i := c.cssSiblingIndex(es)
	for p := es.n.NextSibling; p != nil; p = p.NextSibling {
		if p.Type == html.ElementNode {
			i++
		}
	}
	return i
}

// cssIfBranch is a branch of if(): cond is nil for else.
type cssIfBranch struct {
	cond  *cssMCond
	value []cssValue
	names []string // the custom properties cond reads
}

// cssIfGrammar reads the tests of if(): style(), media() and supports(), and
// others, which never match.
var cssIfGrammar cssCondGrammar

func init() {
	cssIfGrammar = cssCondGrammar{
		parens: func([]cssValue) (*cssMCond, bool) { return nil, false },
		fn: func(v *cssValue) (*cssMCond, bool) {
			text := cssSerializeValues([]cssValue{*v})
			switch strings.ToLower(v.tok.value) {
			case "style":
				var names []string
				return cssParseStyleQuery(v, &names)
			case "media":
				if m, ok := cssMediaGrammar.parens(v.children); ok {
					return &cssMCond{op: "test", text: text, test: func(c *Context) int {
						c.unitReads.view++ // (it may read the size of the viewport)
						return c.cssEvalMCond(m)
					}}, true
				}
			case "supports":
				r, ok := cssParseSupports(v.children)
				if !ok {
					r, ok = cssParseSupports([]cssValue{{block: '(', children: v.children}})
				}
				return &cssMCond{op: "test", text: text, test: func(*Context) int { return cssTruth(r) }}, ok
			}
			return cssEnclosed(v)
		},
	}
}

// cssParseIf parses the branches of if().
func cssParseIf(vals []cssValue) ([]cssIfBranch, bool) {
	var out []cssIfBranch
	for vals = cssTrimWS(vals); len(vals) > 0; {
		part := vals
		if i := slices.IndexFunc(vals, func(v cssValue) bool { return v.isToken(tkSemicolon) }); i >= 0 {
			part, vals = vals[:i], cssTrimWS(vals[i+1:])
		} else {
			vals = nil
		}
		i := slices.IndexFunc(part, func(v cssValue) bool { return v.isToken(tkColon) })
		if i < 0 {
			return nil, false
		}
		var toks []cssValue
		for _, t := range part[:i] {
			if !t.isWS() {
				toks = append(toks, t)
			}
		}
		b := cssIfBranch{value: cssTrimWS(part[i+1:])}
		cssNoteVars(toks, &b.names)
		if len(toks) != 1 || !toks[0].isIdent("else") {
			var ok bool
			if b.cond, ok = cssIfGrammar.parse(toks, true); !ok {
				return nil, false
			}
		}
		out = append(out, b)
	}
	return out, len(out) > 0
}

// cssAttrFn is a parsed attr().
type cssAttrFn struct {
	name     string
	unit     string // what the attribute's number is given
	typ      *cssRegProp
	raw      bool // raw-string
	fallback []cssValue
	hasFB    bool
}

// cssParseAttrFn parses attr(name type? [, fallback]?).
func cssParseAttrFn(args []cssValue) (*cssAttrFn, bool) {
	f := &cssAttrFn{}
	if i := slices.IndexFunc(args, func(v cssValue) bool { return v.isToken(tkComma) }); i >= 0 {
		f.fallback, f.hasFB = cssTrimWS(args[i+1:]), true
		args = cssTrimWS(args[:i])
	}
	if len(args) == 0 || !args[0].isToken(tkIdent) {
		return nil, false
	}
	f.name = args[0].tok.value
	switch t := cssTrimWS(args[1:]); {
	case len(t) == 0:
	case len(t) > 1 || len(args) == 2:
		return nil, false
	case t[0].isDelim("%"):
		f.unit = "%"
	case t[0].isIdent("raw-string"):
		f.raw = true
	case t[0].isIdent("number"):
		f.unit = "number"
	case t[0].isToken(tkIdent):
		if f.unit = strings.ToLower(t[0].tok.value); cssUnitKind(f.unit) == "" {
			return nil, false
		}
	case t[0].fn && strings.EqualFold(t[0].tok.value, "type"):
		f.typ = &cssRegProp{syntax: strings.TrimSpace(cssRawText(t[0].children))}
		var ok bool
		if f.typ.types, ok = cssParseSyntax(f.typ.syntax); !ok || slices.ContainsFunc(f.typ.types, func(t cssSyntaxType) bool {
			return t.name == "<url>" || t.name == "<image>" // (an attribute cannot name what to load)
		}) {
			return nil, false
		}
	default:
		return nil, false
	}
	return f, true
}

// cssAttrValue returns what attr() is replaced by: the attribute as a
// string, or as a value of a type.
func (c *Context) cssAttrValue(es *cssElemStyle, args []cssValue, depth int) ([]cssValue, bool) {
	f, ok := cssParseAttrFn(args)
	if !ok {
		return nil, false
	}
	name := f.name
	if es.n.Namespace == "" {
		name = strings.ToLower(name)
	}
	st := c.cssState()
	st.attrUses++
	if st.attrReads == nil {
		st.attrReads = map[string]bool{}
	}
	st.attrReads[strings.ToLower(name)] = true
	val, has := getAttr(es.n, name)
	str := func(s string) []cssValue { return []cssValue{{tok: cssTk{typ: tkString, value: s}}} }
	switch {
	case !has:
	case f.unit != "":
		if v := cssParseComponents(val); len(v) == 1 && v[0].isToken(tkNumber) {
			if f.unit == "number" {
				return v, true
			}
			return cssParseComponents(cssNumberString(v[0].tok.num) + f.unit), true
		}
	case f.typ != nil:
		if v, ok := c.cssSubstVals(es, cssParseComponents(val), depth); ok {
			if f.typ.types == nil {
				return v, true
			}
			if _, ok := c.cssRegisteredValue(es, f.typ, cssRawText(v)); ok {
				return v, true
			}
		}
	default:
		return str(val), true
	}
	if f.hasFB {
		return c.cssSubstVals(es, f.fallback, depth)
	}
	if !has && f.typ == nil && f.unit == "" && !f.raw {
		return str(""), true
	}
	return nil, false
}

// cssEnvVars are the environment variables Chrome defines on a desktop
// screen (css-env §2): no unsafe area, no virtual keyboard. Other names
// (titlebar-area-*, viewport-segment-*) are undefined there and take the
// fallback. Names are case-sensitive.
var cssEnvVars = func() map[string]cssTk {
	zero := cssTk{typ: tkDimension, value: "px", repr: "0", isInt: true}
	m := map[string]cssTk{"preferred-text-scale": {typ: tkNumber, num: 1, repr: "1", isInt: true}}
	for _, side := range []string{"top", "right", "bottom", "left"} {
		m["safe-area-inset-"+side] = zero
		m["safe-area-max-inset-"+side] = zero
		m["keyboard-inset-"+side] = zero
	}
	m["keyboard-inset-width"] = zero
	m["keyboard-inset-height"] = zero
	return m
}()
