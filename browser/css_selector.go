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
	name string // tag (as written), id, class, attribute name, pseudo name (lowercased)
	text string // serialized form
	fn   *cssPseudoArgs
}

// Only functional pseudo-classes and pseudo-elements need arguments.
// Keep the parsed selector list or the raw tokens used by :nth-child
// and ::part, whichever the matcher needs after serialization.
type cssPseudoArgs struct {
	sub []*cssComplexSel
	raw []cssValue
}

func (s *cssSimpleSel) subs() []*cssComplexSel {
	if s.fn == nil {
		return nil
	}
	return s.fn.sub
}

func (s *cssSimpleSel) arguments() []cssValue {
	if s.fn == nil {
		return nil
	}
	return s.fn.raw
}

type cssCompound struct {
	simples []cssSimpleSel
	comb    string // preceding combinator, empty for the start of an absolute selector
}

type cssComplexSel struct {
	compounds []cssCompound
	facts     *cssSelInfo // (info)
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
	return cssSelectorParts(vals, nested, false)
}

// Parse one comma-separated entry at a time. Forgiving selector lists
// (as for :is and :where) keep all their valid entries.
func cssSelectorParts(vals []cssValue, nested, forgiving bool) (*cssSelectorList, bool) {
	// Most style rules have one selector. Keep the first pointer in the
	// same allocation as the list, even if append later grows it.
	storage := new(struct {
		cssSelectorList
		first [1]*cssComplexSel
	})
	sl := &storage.cssSelectorList
	sl.list = storage.first[:0]
	allOK := true
	start := 0
	for i := 0; i <= len(vals); i++ {
		if i < len(vals) && !vals[i].isToken(tkComma) {
			continue
		}
		cs, ok := cssParseComplex(cssTrimWS(vals[start:i]), nested)
		if ok {
			sl.list = append(sl.list, cs)
		} else if !forgiving {
			return nil, false
		} else {
			allOK = false
		}
		start = i + 1
	}
	return sl, allOK && len(sl.list) > 0
}

func cssParseComplex(vals []cssValue, relative bool) (*cssComplexSel, bool) {
	if len(vals) == 0 {
		return nil, false
	}
	var local [4]cssCompound
	compounds := local[:0]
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
			if len(compounds) == 0 && !relative {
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
		if len(compounds) > 0 && comb == "" {
			if !sawWS {
				return nil, false
			}
			comb = " "
		}
		comp, n, ok := cssParseCompound(vals[i:], relative)
		if !ok || n == 0 {
			return nil, false
		}
		comp.comb = comb
		compounds = append(compounds, comp)
		comb = ""
		sawWS = false
		i += n
	}
	if comb != "" && comb != " " {
		return nil, false // trailing combinator
	}
	if len(compounds) == 0 {
		return nil, false
	}
	// a pseudo-element must be in the last compound
	for ci, comp := range compounds {
		for _, s := range comp.simples {
			if s.kind == cssSelPseudoElt && ci != len(compounds)-1 && s.name != "part" && s.name != "slotted" {
				return nil, false
			}
		}
	}
	if len(compounds) == 1 {
		storage := new(struct {
			cssComplexSel
			first [1]cssCompound
		})
		storage.first[0] = compounds[0]
		storage.compounds = storage.first[:]
		return &storage.cssComplexSel, true
	}
	return &cssComplexSel{compounds: slices.Clone(compounds)}, true
}

// cssParseCompound parses one compound selector, returning the number of
// component values consumed.
func cssParseCompound(vals []cssValue, nested bool) (cssCompound, int, bool) {
	var local [3]cssSimpleSel
	simples := local[:0]
	i := 0
	sawPseudoElt := false
compound:
	for i < len(vals) {
		v := &vals[i]
		switch {
		case v.isWS() || v.isDelim(">") || v.isDelim("+") || v.isDelim("~") || v.isToken(tkComma):
			break compound
		case v.isDelim("&"):
			simples = append(simples, cssSimpleSel{kind: cssSelNesting, text: "&"})
			i++
		case v.isDelim("*"):
			if len(simples) > 0 {
				return cssCompound{}, 0, false
			}
			simples = append(simples, cssSimpleSel{kind: cssSelType, name: "*", text: "*"})
			i++
			// namespace prefix *|x
			if i < len(vals) && vals[i].isDelim("|") {
				i++
				if i < len(vals) && (vals[i].isToken(tkIdent) || vals[i].isDelim("*")) {
					simples[0].name = vals[i].tok.value
					simples[0].text = "*|" + cssTokenString(vals[i].tok)
					i++
				} else {
					return cssCompound{}, 0, false
				}
			}
		case v.isToken(tkIdent):
			if len(simples) > 0 && !(len(simples) == 1 && simples[0].kind == cssSelNesting) {
				return cssCompound{}, 0, false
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
			if len(simples) == 1 {
				// &div is invalid: a type selector must come first
				return cssCompound{}, 0, false
			}
			simples = append(simples, cssSimpleSel{kind: cssSelType, name: name, text: text})
		case v.isToken(tkHash):
			if !v.tok.idHash {
				return cssCompound{}, 0, false
			}
			simples = append(simples, cssSimpleSel{kind: cssSelID, name: v.tok.value, text: "#" + cssEscapeIdent(v.tok.value)})
			i++
		case v.isDelim("."):
			if i+1 >= len(vals) || !vals[i+1].isToken(tkIdent) {
				return cssCompound{}, 0, false
			}
			simples = append(simples, cssSimpleSel{kind: cssSelClass, name: vals[i+1].tok.value, text: "." + cssEscapeIdent(vals[i+1].tok.value)})
			i += 2
		case v.block == '[':
			s, ok := cssParseAttrSel(v.children)
			if !ok {
				return cssCompound{}, 0, false
			}
			simples = append(simples, s)
			i++
		case v.isToken(tkColon):
			i++
			elt := false
			if i < len(vals) && vals[i].isToken(tkColon) {
				elt = true
				i++
			}
			if i >= len(vals) {
				return cssCompound{}, 0, false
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
				return cssCompound{}, 0, false
			}
			if !elt && cssLegacyPseudoElements[name] && !isFn {
				elt = true
			}
			if elt {
				if !cssKnownPseudoElements[name] && !strings.HasPrefix(name, "-webkit-") {
					return cssCompound{}, 0, false
				}
				s := cssSimpleSel{kind: cssSelPseudoElt, name: name}
				if isFn {
					s.text = "::" + name + "(" + cssRoundNumbers(cssSerializeValues(cssTrimWS(args))) + ")"
					if name == "part" {
						s.fn = &cssPseudoArgs{raw: args}
					} else if name == "slotted" {
						sub, ok := cssParseSelectorList(args, false)
						if !ok || len(sub.list) != 1 || len(sub.list[0].compounds) != 1 {
							return cssCompound{}, 0, false
						}
						s.fn = &cssPseudoArgs{sub: sub.list}
						s.text = "::slotted(" + sub.list[0].String() + ")"
					}
				} else {
					s.text = "::" + name
				}
				sawPseudoElt = true
				simples = append(simples, s)
				continue
			}
			if !cssKnownPseudoClasses[name] && !strings.HasPrefix(name, "-webkit-") {
				return cssCompound{}, 0, false
			}
			if sawPseudoElt {
				// only user-action pseudo-classes may follow a pseudo-element
				switch name {
				case "hover", "active", "focus", "focus-visible", "focus-within":
				default:
					return cssCompound{}, 0, false
				}
			}
			s := cssSimpleSel{kind: cssSelPseudo, name: name}
			if isFn {
				switch name {
				case "not", "is", "where", "matches", "-webkit-any", "host", "host-context":
					sub, ok := cssSelectorParts(args, nested || name == "not" || name == "is" || name == "where", true)
					if !ok && (name == "not" || name == "host" || name == "host-context") {
						return cssCompound{}, 0, false
					}
					s.fn = &cssPseudoArgs{sub: sub.list}
					s.text = ":" + name + "(" + sub.String() + ")"
				case "has":
					sub, ok := cssParseSelectorList(args, true)
					if !ok {
						return cssCompound{}, 0, false
					}
					s.fn = &cssPseudoArgs{sub: sub.list}
					s.text = ":has(" + sub.String() + ")"
				case "nth-child", "nth-last-child", "nth-of-type", "nth-last-of-type", "nth-col", "nth-last-col":
					if name != "nth-col" && name != "nth-last-col" && !nested {
						// the selector engine's An+B rules (ranges, "n-<digits>"...)
						if _, err := compileSelector(":" + name + "(" + cssSourceText(cssTrimWS(args)) + ")"); err != nil {
							return cssCompound{}, 0, false
						}
					}
					if name == "nth-child" || name == "nth-last-child" {
						s.fn = &cssPseudoArgs{raw: args}
					}
					s.text = ":" + name + "(" + cssSerializeNth(args) + ")"
				case "heading":
					if _, err := compileSelector(":heading(" + cssSourceText(cssTrimWS(args)) + ")"); err != nil {
						return cssCompound{}, 0, false
					}
					s.text = ":" + name + "(" + cssRoundNumbers(cssSerializeValues(cssTrimWS(args))) + ")"
				default:
					s.text = ":" + name + "(" + cssRoundNumbers(cssSerializeValues(cssTrimWS(args))) + ")"
				}
			} else {
				switch name {
				case "not", "is", "where", "has", "nth-child", "nth-last-child", "nth-of-type", "nth-last-of-type",
					"lang", "dir", "host-context", "state":
					return cssCompound{}, 0, false
				}
				s.text = ":" + name
			}
			simples = append(simples, s)
		default:
			return cssCompound{}, 0, false
		}
	}
	return cssCompound{simples: slices.Clone(simples)}, i, len(simples) > 0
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
	if len(cs.compounds) == 1 && cs.compounds[0].comb == "" && len(cs.compounds[0].simples) == 1 {
		return cs.compounds[0].simples[0].text
	}
	var sb strings.Builder
	for i, comp := range cs.compounds {
		switch comp.comb {
		case "":
		case " ":
			sb.WriteByte(' ')
		default:
			if i > 0 {
				sb.WriteString(" " + comp.comb + " ")
			} else {
				sb.WriteString(comp.comb + " ")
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
	if len(sl.list) == 1 {
		return sl.list[0].String()
	}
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
			return cssSpec(0, 0, 1).add(cssMaxSpec(s.subs(), nesting))
		}
		return cssSpec(0, 0, 1)
	case cssSelNesting:
		return nesting
	case cssSelPseudo:
		switch s.name {
		case "where":
			return 0
		case "is", "not", "has", "matches", "-webkit-any":
			return cssMaxSpec(s.subs(), nesting)
		case "host", "host-context":
			return cssSpec(0, 1, 0).add(cssMaxSpec(s.subs(), nesting))
		case "nth-child", "nth-last-child":
			sp := cssSpec(0, 1, 0)
			args := s.arguments()
			for i := range args {
				if args[i].isIdent("of") {
					if sl, ok := cssParseSelectorList(cssTrimWS(args[i+1:]), false); ok {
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
			for _, sub := range s.subs() {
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
			for _, sub := range s.subs() {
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
var cssWhereScope, _ = cssParseComplex(cssParseOwned(":where(:scope)"), false)

// resolveScoped makes a selector of a style rule in @scope absolute, as
// css-cascade-6 scopes it: & is :where(:scope), and a selector that starts
// with a combinator or holds neither & nor :scope is relative to the
// scoping root (`.b` is `:where(:scope) .b`, and does not match the root).
// The caller matches it with :scope set to the root.
func (cs *cssComplexSel) resolveScoped() []*cssComplexSel {
	if cs.compounds[0].comb == "" && !cs.hasNesting() && cs.hasScope() {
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
		return cs.substituteNesting(&cssComplexSel{compounds: []cssCompound{{simples: []cssSimpleSel{{kind: cssSelPseudo, name: "root", text: ":root"}}}}})
	}
	var out []*cssComplexSel
	for _, p := range parents {
		if !cs.hasNesting() {
			// relative: `& <comb> sel`
			r := &cssComplexSel{compounds: slices.Concat(p.compounds, cs.compounds)}
			if first := &r.compounds[len(p.compounds)]; first.comb == "" {
				first.comb = " "
			}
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
		comb := comp.comb
		hasAmp := false
		var rest []cssSimpleSel
		for _, s := range comp.simples {
			if s.kind == cssSelNesting {
				hasAmp = true
				continue
			}
			if len(s.subs()) > 0 {
				s = s.withResolvedSubs(p)
			}
			rest = append(rest, s)
		}
		if !hasAmp {
			r.compounds = append(r.compounds, cssCompound{simples: rest, comb: comb})
			continue
		}
		// & here: the parent's compounds, the last merged with the rest
		for k, pc := range p.compounds {
			pcomb := pc.comb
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
			r.compounds = append(r.compounds, cssCompound{simples: simples, comb: pcomb})
		}
	}
	if len(r.compounds) > 0 && r.compounds[0].comb == " " {
		r.compounds[0].comb = ""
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
	for _, sub := range s.subs() {
		if sub.hasNesting() {
			subs = append(subs, sub.substituteNesting(p)...)
		} else {
			subs = append(subs, sub)
		}
	}
	s.fn = &cssPseudoArgs{sub: subs}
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
	if len(cs.compounds) == 1 && len(cs.compounds[0].simples) == 1 {
		if s := &cs.compounds[0].simples[0]; s.kind != cssSelPseudoElt {
			return s.text
		}
	}
	var sb strings.Builder
	for i, comp := range cs.compounds {
		switch comp.comb {
		case "":
		case " ":
			if i > 0 {
				sb.WriteByte(' ')
			}
		default:
			if i > 0 {
				sb.WriteString(" " + comp.comb + " ")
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

// indexKey returns the key for an ID or class, reusing the serialized
// selector if the name did not need escaping. Quirks mode only folds ASCII.
func (s *cssSimpleSel) indexKey(prefix string) string {
	if len(s.text) > 0 && s.text[:1] == prefix && s.text[1:] == s.name {
		return cssLowerASCII(s.text)
	}
	return prefix + cssLowerASCII(s.name)
}

// key returns the rule-index key of a complex selector's subject compound.
func (cs *cssComplexSel) key() string {
	last := cs.compounds[len(cs.compounds)-1]
	var cls *cssSimpleSel
	var tag, att string
	for i := range last.simples {
		s := &last.simples[i]
		switch s.kind {
		case cssSelID:
			return s.indexKey("#")
		case cssSelClass:
			if cls == nil {
				cls = s
			}
		case cssSelType:
			if s.name != "*" && !strings.Contains(s.name, "|") {
				tag = s.name
			}
		case cssSelAttr:
			if att == "" {
				att = s.name
			}
		}
	}
	if cls != nil {
		return cls.indexKey(".")
	}
	if tag != "" {
		return cssLowerASCII(tag)
	}
	if att != "" {
		return "[" + cssLowerASCII(att)
	}
	return ""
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
		if s.kind != cssSelPseudo || s.name != "is" && s.name != "where" || len(s.subs()) == 0 {
			continue
		}
		var out []string
		for _, arg := range s.subs() {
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
			for _, sub := range s.subs() {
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
