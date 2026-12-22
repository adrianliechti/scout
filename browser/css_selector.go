package browser

// Selector analysis for the cascade and the CSSOM: validation, specificity,
// serialization, nesting (`&`) resolution and the keys of the rule index.
// Matching itself is delegated to the DOM selector engine (cssMatchSelector).

import (
	"slices"
	"strings"
)

type cssSimpleKind uint8

const (
	cssSelType      cssSimpleKind = iota // tag or *
	cssSelID                             // #id
	cssSelClass                          // .class
	cssSelAttr                           // [attr...]
	cssSelPseudo                         // :pseudo or :pseudo(args)
	cssSelPseudoElt                      // ::pseudo
	cssSelNesting                        // &
)

type cssSimpleSel struct {
	kind cssSimpleKind
	name string     // tag (as written), id, class, attribute name, pseudo name (lowercased)
	text string     // serialized form
	args []cssValue // pseudo-class/element arguments
	sub  []*cssComplexSel
}

type cssCompound struct {
	simples []cssSimpleSel
}

type cssComplexSel struct {
	// compounds[i] is preceded by combs[i] (combs[0] is "" or a leading
	// combinator of a relative selector)
	compounds []cssCompound
	combs     []string
	// the selector compiled for matching (compiled)
	compiledOK  bool
	mtext       string
	compiledSel *selectorList
	compileErr  error
}

// cssSelectorList is a parsed selector list.
type cssSelectorList struct {
	list []*cssComplexSel
}

var cssKnownPseudoClasses = map[string]bool{
	"active": true, "any-link": true, "autofill": true, "blank": true, "checked": true, "current": true,
	"default": true, "defined": true, "dir": true, "disabled": true, "empty": true, "enabled": true,
	"first": true, "first-child": true, "first-of-type": true, "focus": true, "focus-visible": true,
	"focus-within": true, "fullscreen": true, "future": true, "has": true, "host": true, "host-context": true,
	"hover": true, "in-range": true, "indeterminate": true, "invalid": true, "is": true, "lang": true,
	"last-child": true, "last-of-type": true, "left": true, "link": true, "local-link": true, "modal": true,
	"not": true, "nth-child": true, "nth-col": true, "nth-last-child": true, "nth-last-col": true,
	"nth-last-of-type": true, "nth-of-type": true, "only-child": true, "only-of-type": true, "optional": true,
	"out-of-range": true, "past": true, "paused": true, "picture-in-picture": true, "placeholder-shown": true,
	"playing": true, "popover-open": true, "read-only": true, "read-write": true, "required": true,
	"right": true, "root": true, "scope": true, "state": true, "target": true, "target-within": true,
	"user-invalid": true, "user-valid": true, "valid": true, "visited": true, "where": true, "open": true,
	"closed": true, "muted": true, "seeking": true, "stalled": true, "buffering": true, "volume-locked": true,
	"-webkit-any-link": true, "-webkit-autofill": true, "-webkit-full-screen": true, "-moz-focusring": false,
	"xr-overlay": true, "matches": false, "-webkit-any": true, "active-view-transition": true,
	"active-view-transition-type": true, "target-current": true, "has-slotted": true,
	"heading": true,
}

var cssKnownPseudoElements = map[string]bool{
	"after": true, "before": true, "first-letter": true, "first-line": true, "marker": true,
	"placeholder": true, "selection": true, "backdrop": true, "file-selector-button": true,
	"cue": true, "cue-region": true, "part": true, "slotted": true, "highlight": true, "grammar-error": true,
	"spelling-error": true, "target-text": true, "view-transition": true, "view-transition-group": true,
	"view-transition-image-pair": true, "view-transition-old": true, "view-transition-new": true,
	"details-content": true, "scroll-marker": true, "scroll-marker-group": true, "column": true,
	"picker": true, "picker-icon": true, "checkmark": true, "search-text": true, "scroll-button": true,
}

// legacy single-colon pseudo-elements
var cssLegacyPseudoElements = map[string]bool{"before": true, "after": true, "first-letter": true, "first-line": true}

// cssParseSelectorList parses a selector list. nested allows `&` and relative
// selectors (a nested rule's prelude).
func cssParseSelectorList(vals []cssValue, nested bool) (*cssSelectorList, bool) {
	parts := cssSplitCommas(vals)
	sl := &cssSelectorList{}
	for _, part := range parts {
		cs, ok := cssParseComplex(cssTrimWS(part), nested)
		if !ok {
			return nil, false
		}
		sl.list = append(sl.list, cs)
	}
	return sl, len(sl.list) > 0
}

func cssParseComplex(vals []cssValue, relative bool) (*cssComplexSel, bool) {
	if len(vals) == 0 {
		return nil, false
	}
	cs := &cssComplexSel{}
	i := 0
	comb := ""
	sawWS := false
	for i < len(vals) {
		v := &vals[i]
		if v.isWS() {
			sawWS = true
			i++
			continue
		}
		if v.isDelim(">") || v.isDelim("+") || v.isDelim("~") {
			if comb != "" && comb != " " {
				return nil, false
			}
			if len(cs.compounds) == 0 && !relative {
				return nil, false
			}
			comb = v.tok.value
			sawWS = false
			i++
			continue
		}
		if v.isDelim("|") && i+1 < len(vals) && vals[i+1].isDelim("|") {
			return nil, false // column combinator unsupported
		}
		if len(cs.compounds) > 0 && comb == "" {
			if !sawWS {
				return nil, false
			}
			comb = " "
		}
		comp, n, ok := cssParseCompound(vals[i:], relative)
		if !ok || n == 0 {
			return nil, false
		}
		cs.compounds = append(cs.compounds, comp)
		cs.combs = append(cs.combs, comb)
		comb = ""
		sawWS = false
		i += n
	}
	if comb != "" && comb != " " {
		return nil, false // trailing combinator
	}
	if len(cs.compounds) == 0 {
		return nil, false
	}
	// a pseudo-element must be in the last compound
	for ci, comp := range cs.compounds {
		for _, s := range comp.simples {
			if s.kind == cssSelPseudoElt && ci != len(cs.compounds)-1 && s.name != "part" && s.name != "slotted" {
				return nil, false
			}
		}
	}
	return cs, true
}

// cssParseCompound parses one compound selector, returning the number of
// component values consumed.
func cssParseCompound(vals []cssValue, nested bool) (cssCompound, int, bool) {
	var comp cssCompound
	i := 0
	sawPseudoElt := false
	for i < len(vals) {
		v := &vals[i]
		switch {
		case v.isWS() || v.isDelim(">") || v.isDelim("+") || v.isDelim("~") || v.isToken(tkComma):
			return comp, i, len(comp.simples) > 0
		case v.isDelim("&"):
			comp.simples = append(comp.simples, cssSimpleSel{kind: cssSelNesting, text: "&"})
			i++
		case v.isDelim("*"):
			if len(comp.simples) > 0 {
				return comp, 0, false
			}
			comp.simples = append(comp.simples, cssSimpleSel{kind: cssSelType, name: "*", text: "*"})
			i++
			// namespace prefix *|x
			if i < len(vals) && vals[i].isDelim("|") {
				i++
				if i < len(vals) && (vals[i].isToken(tkIdent) || vals[i].isDelim("*")) {
					comp.simples[0].name = vals[i].tok.value
					comp.simples[0].text = "*|" + cssTokenString(vals[i].tok)
					i++
				} else {
					return comp, 0, false
				}
			}
		case v.isToken(tkIdent):
			if len(comp.simples) > 0 && !(len(comp.simples) == 1 && comp.simples[0].kind == cssSelNesting) {
				return comp, 0, false
			}
			name := v.tok.value
			text := cssEscapeIdent(name)
			i++
			if i+1 < len(vals) && vals[i].isDelim("|") && !vals[i+1].isDelim("|") {
				// ns|tag
				if vals[i+1].isToken(tkIdent) || vals[i+1].isDelim("*") {
					text += "|" + cssTokenString(vals[i+1].tok)
					name = vals[i+1].tok.value
					i += 2
				}
			}
			if len(comp.simples) == 1 {
				// &div is invalid: a type selector must come first
				return comp, 0, false
			}
			comp.simples = append(comp.simples, cssSimpleSel{kind: cssSelType, name: name, text: text})
		case v.isToken(tkHash):
			if !v.tok.idHash {
				return comp, 0, false
			}
			comp.simples = append(comp.simples, cssSimpleSel{kind: cssSelID, name: v.tok.value, text: "#" + cssEscapeIdent(v.tok.value)})
			i++
		case v.isDelim("."):
			if i+1 >= len(vals) || !vals[i+1].isToken(tkIdent) {
				return comp, 0, false
			}
			comp.simples = append(comp.simples, cssSimpleSel{kind: cssSelClass, name: vals[i+1].tok.value, text: "." + cssEscapeIdent(vals[i+1].tok.value)})
			i += 2
		case v.block == '[':
			s, ok := cssParseAttrSel(v.children)
			if !ok {
				return comp, 0, false
			}
			comp.simples = append(comp.simples, s)
			i++
		case v.isToken(tkColon):
			i++
			elt := false
			if i < len(vals) && vals[i].isToken(tkColon) {
				elt = true
				i++
			}
			if i >= len(vals) {
				return comp, 0, false
			}
			pv := &vals[i]
			i++
			var name string
			var args []cssValue
			isFn := false
			switch {
			case pv.isToken(tkIdent):
				name = strings.ToLower(pv.tok.value)
			case pv.fn:
				name = strings.ToLower(pv.tok.value)
				args = pv.children
				isFn = true
			default:
				return comp, 0, false
			}
			if !elt && cssLegacyPseudoElements[name] && !isFn {
				elt = true
			}
			if elt {
				if !cssKnownPseudoElements[name] && !strings.HasPrefix(name, "-webkit-") {
					return comp, 0, false
				}
				s := cssSimpleSel{kind: cssSelPseudoElt, name: name, args: args}
				if isFn {
					s.text = "::" + name + "(" + cssRoundNumbers(cssSerializeValues(cssTrimWS(args))) + ")"
					if name == "slotted" {
						sub, ok := cssParseSelectorList(args, false)
						if !ok || len(sub.list) != 1 || len(sub.list[0].compounds) != 1 {
							return comp, 0, false
						}
						s.sub = sub.list
						s.text = "::slotted(" + sub.list[0].String() + ")"
					}
				} else {
					s.text = "::" + name
				}
				sawPseudoElt = true
				comp.simples = append(comp.simples, s)
				continue
			}
			if !cssKnownPseudoClasses[name] && !strings.HasPrefix(name, "-webkit-") {
				return comp, 0, false
			}
			if sawPseudoElt {
				// only user-action pseudo-classes may follow a pseudo-element
				switch name {
				case "hover", "active", "focus", "focus-visible", "focus-within":
				default:
					return comp, 0, false
				}
			}
			s := cssSimpleSel{kind: cssSelPseudo, name: name, args: args}
			if isFn {
				switch name {
				case "not", "is", "where", "matches", "-webkit-any", "host", "host-context":
					sub, ok := cssParseForgivingList(args, nested || name == "not" || name == "is" || name == "where")
					if !ok && (name == "not" || name == "host" || name == "host-context") {
						return comp, 0, false
					}
					if sub != nil {
						s.sub = sub.list
					}
					parts := make([]string, len(s.sub))
					for k, c := range s.sub {
						parts[k] = c.String()
					}
					s.text = ":" + name + "(" + strings.Join(parts, ", ") + ")"
				case "has":
					sub, ok := cssParseSelectorList(args, true)
					if !ok {
						return comp, 0, false
					}
					s.sub = sub.list
					parts := make([]string, len(s.sub))
					for k, c := range s.sub {
						parts[k] = c.String()
					}
					s.text = ":has(" + strings.Join(parts, ", ") + ")"
				case "nth-child", "nth-last-child", "nth-of-type", "nth-last-of-type", "nth-col", "nth-last-col":
					if name != "nth-col" && name != "nth-last-col" && !nested {
						// the selector engine's An+B rules (ranges, "n-<digits>"...)
						if _, err := compileSelector(":" + name + "(" + cssSourceText(cssTrimWS(args)) + ")"); err != nil {
							return comp, 0, false
						}
					}
					s.text = ":" + name + "(" + cssSerializeNth(args) + ")"
				case "heading":
					if _, err := compileSelector(":heading(" + cssSourceText(cssTrimWS(args)) + ")"); err != nil {
						return comp, 0, false
					}
					s.text = ":" + name + "(" + cssRoundNumbers(cssSerializeValues(cssTrimWS(args))) + ")"
				default:
					s.text = ":" + name + "(" + cssRoundNumbers(cssSerializeValues(cssTrimWS(args))) + ")"
				}
			} else {
				switch name {
				case "not", "is", "where", "has", "nth-child", "nth-last-child", "nth-of-type", "nth-last-of-type",
					"lang", "dir", "host-context", "state":
					return comp, 0, false
				}
				s.text = ":" + name
			}
			comp.simples = append(comp.simples, s)
		default:
			return comp, 0, false
		}
	}
	return comp, i, len(comp.simples) > 0
}

// cssParseForgivingList parses :is()/:where() arguments, dropping invalid
// entries.
func cssParseForgivingList(vals []cssValue, nested bool) (*cssSelectorList, bool) {
	sl := &cssSelectorList{}
	allOK := true
	for _, part := range cssSplitCommas(vals) {
		cs, ok := cssParseComplex(cssTrimWS(part), nested)
		if !ok {
			allOK = false
			continue
		}
		sl.list = append(sl.list, cs)
	}
	return sl, allOK && len(sl.list) > 0
}

func cssParseAttrSel(vals []cssValue) (cssSimpleSel, bool) {
	vals = cssTrimWS(vals)
	s := cssSimpleSel{kind: cssSelAttr}
	i := 0
	ns := ""
	if i < len(vals) && (vals[i].isDelim("*") || vals[i].isDelim("|")) {
		if vals[i].isDelim("*") {
			ns = "*|"
			i += 2
		} else {
			ns = "|"
			i++
		}
	}
	if i >= len(vals) || !vals[i].isToken(tkIdent) {
		return s, false
	}
	s.name = vals[i].tok.value
	if i+2 < len(vals) && vals[i+1].isDelim("|") && vals[i+2].isToken(tkIdent) {
		ns = cssEscapeIdent(s.name) + "|"
		s.name = vals[i+2].tok.value
		i += 2
	}
	i++
	for i < len(vals) && vals[i].isWS() {
		i++
	}
	if i == len(vals) {
		s.text = "[" + ns + cssEscapeIdent(s.name) + "]"
		return s, true
	}
	op := ""
	if vals[i].isDelim("=") {
		op = "="
		i++
	} else if i+1 < len(vals) && vals[i].isToken(tkDelim) && strings.Contains("~|^$*", vals[i].tok.value) && vals[i+1].isDelim("=") {
		op = vals[i].tok.value + "="
		i += 2
	} else {
		return s, false
	}
	for i < len(vals) && vals[i].isWS() {
		i++
	}
	if i >= len(vals) || !(vals[i].isToken(tkIdent) || vals[i].isToken(tkString)) {
		return s, false
	}
	val := vals[i].tok.value
	i++
	for i < len(vals) && vals[i].isWS() {
		i++
	}
	flag := ""
	if i < len(vals) && vals[i].isToken(tkIdent) {
		f := strings.ToLower(vals[i].tok.value)
		if f != "i" && f != "s" {
			return s, false
		}
		flag = " " + f
		i++
	}
	for i < len(vals) && vals[i].isWS() {
		i++
	}
	if i != len(vals) {
		return s, false
	}
	s.text = "[" + ns + cssEscapeIdent(s.name) + op + cssQuoteString(val) + flag + "]"
	return s, true
}

func cssSerializeNth(args []cssValue) string {
	args = cssTrimWS(args)
	// split at " of "
	var head, tail []cssValue
	for i := range args {
		if args[i].isIdent("of") {
			head, tail = args[:i], args[i+1:]
			break
		}
	}
	if head == nil {
		head = args
	}
	s := strings.ReplaceAll(strings.ToLower(cssRawText(cssTrimWS(head))), " ", "")
	switch s {
	case "even":
		s = "2n"
	case "odd":
		s = "2n+1"
	}
	if tail != nil {
		if sl, ok := cssParseSelectorList(cssTrimWS(tail), false); ok {
			parts := make([]string, len(sl.list))
			for k, c := range sl.list {
				parts[k] = c.String()
			}
			s += " of " + strings.Join(parts, ", ")
		}
	}
	return s
}

// String serializes a complex selector.
func (cs *cssComplexSel) String() string {
	var sb strings.Builder
	for i, comp := range cs.compounds {
		switch cs.combs[i] {
		case "":
		case " ":
			sb.WriteByte(' ')
		default:
			if i > 0 {
				sb.WriteString(" " + cs.combs[i] + " ")
			} else {
				sb.WriteString(cs.combs[i] + " ")
			}
		}
		for j, s := range comp.simples {
			// the universal selector goes unwritten before others (*.x is .x)
			if s.text == "*" && j == 0 && len(comp.simples) > 1 {
				continue
			}
			sb.WriteString(s.text)
		}
	}
	return sb.String()
}

func (sl *cssSelectorList) String() string {
	parts := make([]string, len(sl.list))
	for i, c := range sl.list {
		parts[i] = c.String()
	}
	return strings.Join(parts, ", ")
}

// nestedString serializes the selector list of a nested style rule as
// Chrome does: a selector without & gets the implicit one written out
// (.b is "& .b", > .c is "& > .c").
func (sl *cssSelectorList) nestedString() string {
	parts := make([]string, len(sl.list))
	for i, c := range sl.list {
		parts[i] = c.String()
		if !c.hasNesting() {
			parts[i] = "& " + parts[i]
		}
	}
	return strings.Join(parts, ", ")
}

// specificity as a, b, c packed into one comparable number.
type cssSpecificity uint32

func cssSpec(a, b, c int) cssSpecificity {
	clamp := func(x int) uint32 {
		if x > 1023 {
			return 1023
		}
		return uint32(x)
	}
	return cssSpecificity(clamp(a)<<20 | clamp(b)<<10 | clamp(c))
}

func (s cssSpecificity) add(o cssSpecificity) cssSpecificity {
	return cssSpec(int(s>>20)+int(o>>20), int(s>>10&1023)+int(o>>10&1023), int(s&1023)+int(o&1023))
}

// specificity computes a complex selector's specificity; nesting is the
// specificity `&` stands for.
func (cs *cssComplexSel) specificity(nesting cssSpecificity) cssSpecificity {
	var total cssSpecificity
	for _, comp := range cs.compounds {
		for _, s := range comp.simples {
			total = total.add(s.specificity(nesting))
		}
	}
	return total
}

func cssMaxSpec(list []*cssComplexSel, nesting cssSpecificity) cssSpecificity {
	var m cssSpecificity
	for _, c := range list {
		if s := c.specificity(nesting); s > m {
			m = s
		}
	}
	return m
}

func (s *cssSimpleSel) specificity(nesting cssSpecificity) cssSpecificity {
	switch s.kind {
	case cssSelID:
		return cssSpec(1, 0, 0)
	case cssSelClass, cssSelAttr:
		return cssSpec(0, 1, 0)
	case cssSelType:
		if s.name == "*" {
			return 0
		}
		return cssSpec(0, 0, 1)
	case cssSelPseudoElt:
		if s.name == "slotted" {
			return cssSpec(0, 0, 1).add(cssMaxSpec(s.sub, nesting))
		}
		return cssSpec(0, 0, 1)
	case cssSelNesting:
		return nesting
	case cssSelPseudo:
		switch s.name {
		case "where":
			return 0
		case "is", "not", "has", "matches", "-webkit-any":
			return cssMaxSpec(s.sub, nesting)
		case "host", "host-context":
			return cssSpec(0, 1, 0).add(cssMaxSpec(s.sub, nesting))
		case "nth-child", "nth-last-child":
			sp := cssSpec(0, 1, 0)
			for i := range s.args {
				if s.args[i].isIdent("of") {
					if sl, ok := cssParseSelectorList(cssTrimWS(s.args[i+1:]), false); ok {
						sp = sp.add(cssMaxSpec(sl.list, nesting))
					}
					break
				}
			}
			return sp
		}
		return cssSpec(0, 1, 0)
	}
	return 0
}

// pseudoElement returns the pseudo-element a complex selector targets ("" for
// the element itself, which ::slotted() and ::part() name another way).
func (cs *cssComplexSel) pseudoElement() string {
	last := cs.compounds[len(cs.compounds)-1]
	for _, s := range last.simples {
		if s.kind == cssSelPseudoElt && s.name != "slotted" && s.name != "part" {
			return s.name
		}
	}
	return ""
}

// elsewhere returns the ::slotted() or ::part() of the subject compound, and
// the pseudo-classes after it, which the elements it stands for match.
func (cs *cssComplexSel) elsewhere() (s *cssSimpleSel, rest []cssSimpleSel) {
	last := cs.compounds[len(cs.compounds)-1]
	for i := range last.simples {
		if s := &last.simples[i]; s.kind == cssSelPseudoElt && (s.name == "slotted" || s.name == "part") {
			return s, last.simples[i+1:]
		}
	}
	return nil, nil
}

// cssIdents returns the identifiers among component values.
func cssIdents(vals []cssValue) []string {
	var out []string
	for i := range vals {
		if vals[i].isToken(tkIdent) {
			out = append(out, vals[i].tok.value)
		}
	}
	return out
}

func (cs *cssComplexSel) hasNesting() bool {
	for _, comp := range cs.compounds {
		for _, s := range comp.simples {
			if s.kind == cssSelNesting {
				return true
			}
			for _, sub := range s.sub {
				if sub.hasNesting() {
					return true
				}
			}
		}
	}
	return false
}

// hasScope reports whether a selector holds :scope, in any compound or
// argument.
func (cs *cssComplexSel) hasScope() bool {
	for _, comp := range cs.compounds {
		for _, s := range comp.simples {
			if s.kind == cssSelPseudo && s.name == "scope" {
				return true
			}
			for _, sub := range s.sub {
				if sub.hasScope() {
					return true
				}
			}
		}
	}
	return false
}

// cssWhereScope is :where(:scope): what & stands for in an @scope rule, and
// what the selectors in one are relative to.
var cssWhereScope = &cssComplexSel{
	compounds: []cssCompound{{simples: []cssSimpleSel{{kind: cssSelPseudo, name: "where", text: ":where(:scope)",
		sub: []*cssComplexSel{{compounds: []cssCompound{{simples: []cssSimpleSel{{kind: cssSelPseudo, name: "scope", text: ":scope"}}}}, combs: []string{""}}}}}}},
	combs: []string{""},
}

// resolveScoped makes a selector of a style rule in @scope absolute, as
// css-cascade-6 scopes it: & is :where(:scope), and a selector that starts
// with a combinator or holds neither & nor :scope is relative to the
// scoping root (`.b` is `:where(:scope) .b`, and does not match the root).
// The caller matches it with :scope set to the root.
func (cs *cssComplexSel) resolveScoped() []*cssComplexSel {
	if cs.combs[0] == "" && !cs.hasNesting() && cs.hasScope() {
		return []*cssComplexSel{cs}
	}
	return cs.resolveNesting([]*cssComplexSel{cssWhereScope})
}

// resolveNesting makes a nested selector absolute: `&` is replaced by the
// parent selector, and a selector without `&` is relative to it. The result
// is a list because a parent list is expanded rather than wrapped in :is().
func (cs *cssComplexSel) resolveNesting(parents []*cssComplexSel) []*cssComplexSel {
	if len(parents) == 0 {
		// top level: & is :scope (the root)
		if !cs.hasNesting() {
			return []*cssComplexSel{cs}
		}
		return cs.substituteNesting(&cssComplexSel{compounds: []cssCompound{{simples: []cssSimpleSel{{kind: cssSelPseudo, name: "root", text: ":root"}}}}, combs: []string{""}})
	}
	var out []*cssComplexSel
	for _, p := range parents {
		if !cs.hasNesting() {
			// relative: `& <comb> sel`
			r := &cssComplexSel{}
			r.compounds = append(r.compounds, p.compounds...)
			r.combs = append(r.combs, p.combs...)
			comb := cs.combs[0]
			if comb == "" {
				comb = " "
			}
			r.compounds = append(r.compounds, cs.compounds...)
			r.combs = append(r.combs, comb)
			r.combs = append(r.combs, cs.combs[1:]...)
			out = append(out, r)
			continue
		}
		out = append(out, cs.substituteNesting(p)...)
	}
	return out
}

// substituteNesting replaces `&` in a compound by the parent: the parent's
// leading compounds come before, its last compound merges with this one.
func (cs *cssComplexSel) substituteNesting(p *cssComplexSel) []*cssComplexSel {
	r := &cssComplexSel{}
	for i, comp := range cs.compounds {
		comb := cs.combs[i]
		hasAmp := false
		var rest []cssSimpleSel
		for _, s := range comp.simples {
			if s.kind == cssSelNesting {
				hasAmp = true
				continue
			}
			if len(s.sub) > 0 {
				s = s.withResolvedSubs(p)
			}
			rest = append(rest, s)
		}
		if !hasAmp {
			r.compounds = append(r.compounds, cssCompound{simples: rest})
			r.combs = append(r.combs, comb)
			continue
		}
		// & here: the parent's compounds, the last merged with the rest
		for k, pc := range p.compounds {
			pcomb := p.combs[k]
			if k == 0 {
				pcomb = comb
				if pcomb == "" && i > 0 {
					pcomb = " "
				}
			}
			simples := append([]cssSimpleSel(nil), pc.simples...)
			if k == len(p.compounds)-1 {
				simples = cssMergeCompound(simples, rest)
			}
			r.compounds = append(r.compounds, cssCompound{simples: simples})
			r.combs = append(r.combs, pcomb)
		}
	}
	if len(r.combs) > 0 && r.combs[0] == " " {
		r.combs[0] = ""
	}
	return []*cssComplexSel{r}
}

// cssMergeCompound appends simple selectors to a compound, keeping a type
// selector first.
func cssMergeCompound(base, extra []cssSimpleSel) []cssSimpleSel {
	out := append([]cssSimpleSel(nil), base...)
	for _, s := range extra {
		if s.kind == cssSelType {
			if len(out) > 0 && out[0].kind == cssSelType {
				// two type selectors: the compound can't match unless equal
				if !strings.EqualFold(out[0].name, s.name) && s.name != "*" {
					out = append(out, cssSimpleSel{kind: cssSelPseudo, name: "not", text: ":not(*)"})
				}
				continue
			}
			out = append([]cssSimpleSel{s}, out...)
			continue
		}
		out = append(out, s)
	}
	return out
}

func (s cssSimpleSel) withResolvedSubs(p *cssComplexSel) cssSimpleSel {
	var subs []*cssComplexSel
	for _, sub := range s.sub {
		if sub.hasNesting() {
			subs = append(subs, sub.substituteNesting(p)...)
		} else {
			subs = append(subs, sub)
		}
	}
	s.sub = subs
	parts := make([]string, len(subs))
	for i, c := range subs {
		parts[i] = c.String()
	}
	if s.kind == cssSelPseudoElt {
		s.text = "::" + s.name + "(" + strings.Join(parts, ", ") + ")"
	} else {
		s.text = ":" + s.name + "(" + strings.Join(parts, ", ") + ")"
	}
	return s
}

// matchText serializes a complex selector for the matching engine, without
// its pseudo-element.
func (cs *cssComplexSel) matchText() string {
	var sb strings.Builder
	for i, comp := range cs.compounds {
		switch cs.combs[i] {
		case "":
		case " ":
			if i > 0 {
				sb.WriteByte(' ')
			}
		default:
			if i > 0 {
				sb.WriteString(" " + cs.combs[i] + " ")
			}
		}
		n := 0
		for _, s := range comp.simples {
			if s.kind == cssSelPseudoElt {
				if s.name == "slotted" || s.name == "part" {
					break // (what follows is about another element: elsewhere)
				}
				continue
			}
			sb.WriteString(s.text)
			n++
		}
		if n == 0 {
			sb.WriteByte('*')
		}
	}
	return sb.String()
}

// compiled returns matchText and the selector it compiles to, cached: a
// tree's rules are compiled again whenever its style sheets change, and
// with more selectors than compileSelector's cache keeps (sites have tens
// of thousands), each would be parsed again every time.
func (cs *cssComplexSel) compiled() (string, *selectorList, error) {
	if !cs.compiledOK {
		cs.mtext = cs.matchText()
		cs.compiledSel, cs.compileErr = compileSelector(cs.mtext)
		cs.compiledOK = true
	}
	return cs.mtext, cs.compiledSel, cs.compileErr
}

// key returns the rule-index key of a complex selector's subject compound:
// "#id", ".class", "tag" or "" for the universal bucket.
func (cs *cssComplexSel) key() string {
	last := cs.compounds[len(cs.compounds)-1]
	tag := ""
	cls := ""
	att := ""
	for _, s := range last.simples {
		switch s.kind {
		case cssSelID:
			return "#" + s.name
		case cssSelClass:
			if cls == "" {
				cls = "." + s.name
			}
		case cssSelType:
			if s.name != "*" && !strings.Contains(s.name, "|") {
				tag = strings.ToLower(s.name)
			}
		case cssSelAttr:
			if att == "" {
				att = "[" + strings.ToLower(s.name)
			}
		}
	}
	if cls != "" {
		return cls
	}
	if tag != "" {
		return tag
	}
	return att
}

// cssRootKey is the rule-index key of the subject compounds that only the
// root element matches.
const cssRootKey = ":root"

// keys returns the rule-index keys of a complex selector's subject
// compound: its key, else cssRootKey for :root (and for :scope outside
// @scope rules, where it is the root: scoped tells), else the keys of the
// arguments of an :is() or :where() when each has some (an element that
// matches the compound matches one of them), else none.
func (cs *cssComplexSel) keys(scoped bool) []string {
	if k := cs.key(); k != "" {
		return []string{k}
	}
	last := cs.compounds[len(cs.compounds)-1]
	for _, s := range last.simples {
		if s.kind == cssSelPseudo && (s.name == "root" || s.name == "scope" && !scoped) {
			return []string{cssRootKey}
		}
	}
	for _, s := range last.simples {
		if s.kind != cssSelPseudo || s.name != "is" && s.name != "where" || len(s.sub) == 0 {
			continue
		}
		var out []string
		for _, arg := range s.sub {
			ks := arg.keys(scoped)
			if len(ks) == 0 {
				out = nil
				break
			}
			for _, k := range ks {
				if !slices.Contains(out, k) {
					out = append(out, k)
				}
			}
		}
		if out != nil {
			return out
		}
	}
	return nil
}

// stateDependent reports whether matching depends on state other than the
// tree and attributes (focus, hover, form state...).
func (cs *cssComplexSel) stateDependent() bool {
	for _, comp := range cs.compounds {
		for _, s := range comp.simples {
			if s.kind == cssSelPseudo {
				switch s.name {
				case "is", "where", "not", "has", "matches", "-webkit-any", "host", "host-context":
				default:
					switch s.name {
					case "first-child", "last-child", "only-child", "nth-child", "nth-last-child", "first-of-type",
						"last-of-type", "only-of-type", "nth-of-type", "nth-last-of-type", "root", "empty", "scope",
						"link", "any-link", "-webkit-any-link", "lang", "dir", "disabled", "enabled", "required",
						"optional", "read-only", "read-write", "defined", "open", "closed", "popover-open":
					default:
						return true
					}
				}
			}
			for _, sub := range s.sub {
				if sub.stateDependent() {
					return true
				}
			}
		}
	}
	return false
}

// cssSourceText serializes component values keeping numbers as written (the
// selector engine re-parses An+B from it).
func cssSourceText(vals []cssValue) string {
	var sb strings.Builder
	for i := range vals {
		v := &vals[i]
		if !v.fn && v.block == 0 {
			switch v.tok.typ {
			case tkNumber:
				sb.WriteString(v.tok.repr)
				continue
			case tkPercentage:
				sb.WriteString(v.tok.repr + "%")
				continue
			case tkDimension:
				sb.WriteString(v.tok.repr + cssEscapeIdent(v.tok.value))
				continue
			case tkWhitespace:
				sb.WriteByte(' ')
				continue
			case tkDelim:
				sb.WriteString(v.tok.value)
				continue
			}
		}
		sb.WriteString(cssSerializeValues(vals[i : i+1]))
	}
	return sb.String()
}
