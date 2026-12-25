package browser

// A CSS selector engine (Selectors Level 4 as browsers implement it).
//
// Selector strings are tokenized per CSS Syntax 3, parsed into an immutable
// selectorList (cached per string and shared by all contexts) and matched
// right-to-left against the x/net/html tree. Matching takes the *Context so
// pseudo-classes can consult state scout keeps outside attributes (form
// state, focus, hover, custom elements, dialogs, popovers...).
//
// Entry points:
//   - compileSelector(sel) (*selectorList, error): parse (cached).
//   - c.querySelectorAll / c.matches / closest (js_dom.go) for the DOM APIs.
//   - c.matchesSelector(n, sel): does n match sel as a document style rule.
//   - c.matchStyleSelector(n, sel, host, pseudo): cascade entry point with
//     shadow-host context, pseudo-element targeting and specificity.

import (
	"errors"
	"iter"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

// ---------------------------------------------------------------------------

var selTokenBuffers = sync.Pool{New: func() any { return new([32]cssTk) }}

// Selectors share the CSS Syntax tokenizer with stylesheets. Only the
// parser needs tokens. The compiled selector keeps the names it uses.
func parseSelector(sel string) (*selectorList, error) {
	t := cssTkz{s: cssPreprocess(sel)}
	buf := selTokenBuffers.Get().(*[32]cssTk)
	toks := buf[:0]
	for {
		tok := t.next()
		if tok.typ == tkEOF {
			break
		}
		toks = append(toks, tok)
	}
	var l *selectorList
	err := errBadSelector
	if trimmed := selTrimWS(toks); len(trimmed) > 0 {
		l, err = parseSelectorList(trimmed, selParseCtx{}, false)
	}
	clear(buf[:min(len(toks), len(buf))])
	selTokenBuffers.Put(buf)
	return l, err
}

func (t *cssTk) signed() bool {
	return len(t.repr) != 0 && (t.repr[0] == '+' || t.repr[0] == '-')
}

// selBlockEnd returns the index of the token closing the block or function
// opened at toks[i], or len(toks) when the end of input closes it.
func selBlockEnd(toks []cssTk, i int) int {
	var small [8]cssTT
	stack := small[:0]
	for j := i; j < len(toks); j++ {
		switch toks[j].typ {
		case tkFunction, tkLParen:
			stack = append(stack, tkRParen)
		case tkLBracket:
			stack = append(stack, tkRBracket)
		case tkLBrace:
			stack = append(stack, tkRBrace)
		case tkRParen, tkRBracket, tkRBrace:
			if len(stack) > 0 && stack[len(stack)-1] == toks[j].typ {
				stack = stack[:len(stack)-1]
				if len(stack) == 0 {
					return j
				}
			}
		}
	}
	return len(toks)
}

// selSplitCommas splits a token list at commas outside blocks.
func selSplitCommas(toks []cssTk) iter.Seq[[]cssTk] {
	return func(yield func([]cssTk) bool) {
		start := 0
		for j := 0; j < len(toks); j++ {
			switch toks[j].typ {
			case tkFunction, tkLParen, tkLBracket, tkLBrace:
				j = selBlockEnd(toks, j)
			case tkComma:
				if !yield(toks[start:j]) {
					return
				}
				start = j + 1
			}
		}
		yield(toks[start:])
	}
}

func selTrimWS(toks []cssTk) []cssTk {
	for len(toks) > 0 && toks[0].typ == tkWhitespace {
		toks = toks[1:]
	}
	for len(toks) > 0 && toks[len(toks)-1].typ == tkWhitespace {
		toks = toks[:len(toks)-1]
	}
	return toks
}

func selLower(s string) string {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c >= 'A' && c <= 'Z' {
			b := []byte(s)
			for j := i; j < len(b); j++ {
				if b[j] >= 'A' && b[j] <= 'Z' {
					b[j] += 'a' - 'A'
				}
			}
			return string(b)
		}
	}
	return s
}

func selEqualFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		x, y := a[i], b[i]
		if x >= 'A' && x <= 'Z' {
			x += 'a' - 'A'
		}
		if y >= 'A' && y <= 'Z' {
			y += 'a' - 'A'
		}
		if x != y {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// Selector representation

type simpleKind uint8

const (
	skType simpleKind = iota
	skUniversal
	skID
	skClass
	skAttr
	skPseudo
)

const (
	nsAny  int8 = iota // no namespace constraint
	nsNone             // |name: no namespace
)

type pcKind uint8

const (
	pcNever pcKind = iota // valid, never matches
	pcRoot
	pcEmpty
	pcFirstChild
	pcLastChild
	pcOnlyChild
	pcFirstOfType
	pcLastOfType
	pcOnlyOfType
	pcNthChild
	pcNthLastChild
	pcNthOfType
	pcNthLastOfType
	pcLink
	pcVisited
	pcTarget
	pcTargetWithin
	pcScope
	pcHover
	pcActive
	pcFocus
	pcFocusVisible
	pcFocusWithin
	pcEnabled
	pcDisabled
	pcReadOnly
	pcReadWrite
	pcPlaceholderShown
	pcDefault
	pcChecked
	pcIndeterminate
	pcValid
	pcInvalid
	pcUserValid
	pcUserInvalid
	pcInRange
	pcOutOfRange
	pcRequired
	pcOptional
	pcDefined
	pcModal
	pcFullscreen
	pcOpen
	pcPopoverOpen
	pcHost
	pcHostFn
	pcHostContext
	pcNot
	pcIs
	pcWhere
	pcHas
	pcLang
	pcDir
	pcState
	pcHeading   // :heading
	pcHeadingFn // :heading(levels)
)

type simpleSel struct {
	kind   simpleKind
	ns     int8
	nsWild bool // attribute selector written [*|name]
	op     byte // attribute operator: 0 (presence), '=', '~', '|', '^', '$', '*'
	flag   byte // attribute modifier: 0, 'i' or 's'
	ciVal  bool // value matches case-insensitively on HTML elements (HTML's list)
	pc     pcKind
	name   string // type/attribute name, id, class
	lname  string // ASCII-lowercased name
	val    string
	lval   string
	list   *selectorList // :is/:where/:not/:has args, nth "of S", :host()/:host-context()
	a, b   int64         // An+B
	args   []string      // :lang() ranges, :dir(), :state()
}

type compoundSel struct {
	simples []simpleSel
	pseudo  []string // pseudo-elements (only on a selector's last compound)
}

type complexSel struct {
	comps  []*compoundSel // left to right
	combs  []byte         // combs[i] joins comps[i] and comps[i+1]: ' ', '>', '+', '~'
	pseudo string         // pseudo-element the selector targets, e.g. "before" or "before::marker"
	// :has() search bounds
	maxDepth int // descendant depth bound when only child combinators are used (-1: none)
	spec     uint32
	deep     bool // reaches into descendants
	rel      byte // leading combinator of a relative selector (:has)

	// Keep short chains such as .list > li in the selector itself.
	links [2]byte
	first [2]*compoundSel
}

type selectorList struct {
	sels  []*complexSel
	first [1]*complexSel
}

func newSelectorList() *selectorList {
	l := new(selectorList)
	l.sels = l.first[:0]
	return l
}

// ---------------------------------------------------------------------------
// Parser

var errBadSelector = errors.New("invalid selector")

// pseudo-classes taking no argument
var pseudoClassNames = map[string]pcKind{
	"root": pcRoot, "empty": pcEmpty,
	"first-child": pcFirstChild, "last-child": pcLastChild, "only-child": pcOnlyChild,
	"first-of-type": pcFirstOfType, "last-of-type": pcLastOfType, "only-of-type": pcOnlyOfType,
	"link": pcLink, "any-link": pcLink, "-webkit-any-link": pcLink, "visited": pcVisited,
	"target": pcTarget, "target-within": pcTargetWithin, "scope": pcScope,
	"hover": pcHover, "active": pcActive, "focus": pcFocus, "focus-visible": pcFocusVisible,
	"focus-within": pcFocusWithin, "enabled": pcEnabled, "disabled": pcDisabled,
	"read-only": pcReadOnly, "read-write": pcReadWrite, "placeholder-shown": pcPlaceholderShown,
	"default": pcDefault, "checked": pcChecked, "indeterminate": pcIndeterminate,
	"valid": pcValid, "invalid": pcInvalid, "user-valid": pcUserValid, "user-invalid": pcUserInvalid,
	"in-range": pcInRange, "out-of-range": pcOutOfRange, "required": pcRequired, "optional": pcOptional,
	"autofill": pcNever, "-webkit-autofill": pcNever, "defined": pcDefined, "modal": pcModal,
	"open": pcOpen, "popover-open": pcPopoverOpen, "fullscreen": pcFullscreen, "-webkit-full-screen": pcFullscreen,
	"picture-in-picture": pcNever, "host": pcHost, "heading": pcHeading,
}

// pseudo-classes only valid right after some pseudo-elements
var restrictedPseudoClasses = map[string]bool{
	"window-inactive": true, "horizontal": true, "vertical": true, "decrement": true, "increment": true,
	"start": true, "end": true, "double-button": true, "single-button": true, "no-button": true,
	"corner-present": true, "target-current": true, "current": true,
}

var userActionPseudoClasses = map[string]bool{
	"hover": true, "active": true, "focus": true, "focus-visible": true, "focus-within": true,
}

var scrollbarPseudoClasses = map[string]bool{
	"horizontal": true, "vertical": true, "decrement": true, "increment": true, "start": true, "end": true,
	"double-button": true, "single-button": true, "no-button": true, "corner-present": true,
	"window-inactive": true, "hover": true, "active": true, "enabled": true, "disabled": true,
}

// tree-structural pseudo-classes, not allowed after ::part()
var structuralPseudoClasses = map[string]bool{
	"root": true, "empty": true, "first-child": true, "last-child": true, "only-child": true,
	"first-of-type": true, "last-of-type": true, "only-of-type": true, "nth-child": true,
	"nth-last-child": true, "nth-of-type": true, "nth-last-of-type": true, "scope": true,
	"has": true, "host": true, "host-context": true,
}

type peArg uint8

const (
	peNoArg peArg = iota
	peArgRequired
	peArgOptional
)

type peInfo struct {
	arg   peArg
	sub   map[string]bool // pseudo-elements allowed after this one
	allow func(pc string) bool
}

func allowNone(string) bool          { return false }
func allowUserAction(pc string) bool { return userActionPseudoClasses[pc] }

var pseudoElements = map[string]*peInfo{
	"before":                     {sub: map[string]bool{"marker": true}, allow: allowNone},
	"after":                      {sub: map[string]bool{"marker": true}, allow: allowNone},
	"first-line":                 {allow: allowNone},
	"first-letter":               {allow: allowNone},
	"marker":                     {allow: allowNone},
	"placeholder":                {allow: allowNone},
	"backdrop":                   {allow: allowNone},
	"grammar-error":              {allow: allowNone},
	"spelling-error":             {allow: allowNone},
	"target-text":                {allow: allowNone},
	"details-content":            {allow: allowNone},
	"cue-region":                 {allow: allowNone},
	"picker-icon":                {allow: allowNone},
	"checkmark":                  {allow: allowNone},
	"scroll-marker-group":        {allow: allowNone},
	"view-transition":            {allow: allowNone},
	"selection":                  {allow: func(pc string) bool { return pc == "window-inactive" }},
	"search-text":                {allow: func(pc string) bool { return pc == "current" }},
	"file-selector-button":       {allow: allowUserAction},
	"-webkit-file-upload-button": {allow: allowUserAction},
	"scroll-marker":              {allow: func(pc string) bool { return pc == "target-current" }},
	"column":                     {sub: map[string]bool{"scroll-marker": true}, allow: allowNone},
	"cue":                        {arg: peArgOptional, allow: allowNone},
	"highlight":                  {arg: peArgRequired, allow: allowNone},
	"picker":                     {arg: peArgRequired, allow: allowNone},
	"scroll-button": {arg: peArgRequired, allow: func(pc string) bool {
		return userActionPseudoClasses[pc] || pc == "enabled" || pc == "disabled"
	}},
	"view-transition-group":      {arg: peArgRequired, allow: func(pc string) bool { return pc == "only-child" }},
	"view-transition-image-pair": {arg: peArgRequired, allow: func(pc string) bool { return pc == "only-child" }},
	"view-transition-old":        {arg: peArgRequired, allow: func(pc string) bool { return pc == "only-child" }},
	"view-transition-new":        {arg: peArgRequired, allow: func(pc string) bool { return pc == "only-child" }},
	"part": {arg: peArgRequired, sub: map[string]bool{
		"before": true, "after": true, "marker": true, "placeholder": true, "selection": true,
		"first-line": true, "first-letter": true, "file-selector-button": true, "backdrop": true,
		"details-content": true, "-webkit-*": true,
	}, allow: func(pc string) bool { return !structuralPseudoClasses[pc] && !restrictedPseudoClasses[pc] }},
	"slotted": {arg: peArgRequired, sub: map[string]bool{
		"before": true, "after": true, "marker": true, "placeholder": true, "file-selector-button": true,
		"details-content": true,
	}, allow: allowNone},
}

var scrollbarPseudoElements = map[string]bool{
	"-webkit-scrollbar": true, "-webkit-scrollbar-button": true, "-webkit-scrollbar-thumb": true,
	"-webkit-scrollbar-track": true, "-webkit-scrollbar-track-piece": true,
	"-webkit-scrollbar-corner": true, "-webkit-resizer": true,
}

var scrollbarPE = &peInfo{allow: func(pc string) bool { return scrollbarPseudoClasses[pc] }}
var webkitCustomPE = &peInfo{allow: allowUserAction}

// lookupPseudoElement resolves a lowercased pseudo-element name; unknown
// -webkit- names are accepted (as Blink does) unless they name a pseudo-class.
func lookupPseudoElement(name string) *peInfo {
	if pe := pseudoElements[name]; pe != nil {
		return pe
	}
	if strings.HasPrefix(name, "-webkit-") && len(name) > len("-webkit-") {
		if scrollbarPseudoElements[name] {
			return scrollbarPE
		}
		if _, isClass := pseudoClassNames[name]; isClass || name == "-webkit-any" || name == "-webkit-drag" {
			return nil
		}
		return webkitCustomPE
	}
	return nil
}

var legacyPseudoElements = map[string]bool{"before": true, "after": true, "first-line": true, "first-letter": true}

// Attribute names whose values match case-insensitively on HTML elements
// (HTML Standard, case-sensitivity of selectors).
var caseInsensitiveAttrs = map[string]bool{
	"accept": true, "accept-charset": true, "align": true, "alink": true, "axis": true, "bgcolor": true,
	"charset": true, "checked": true, "clear": true, "codetype": true, "color": true, "compact": true,
	"declare": true, "defer": true, "dir": true, "direction": true, "disabled": true, "enctype": true,
	"face": true, "frame": true, "hreflang": true, "http-equiv": true, "lang": true, "language": true,
	"link": true, "media": true, "method": true, "multiple": true, "nohref": true, "noresize": true,
	"noshade": true, "nowrap": true, "readonly": true, "rel": true, "rev": true, "rules": true,
	"scope": true, "scrolling": true, "selected": true, "shape": true, "target": true, "text": true,
	"type": true, "valign": true, "valuetype": true, "vlink": true,
}

type selParseCtx struct {
	noPseudoElement bool    // inside :is()/:not()/:has()/nth "of S"/...
	inHas           bool    // :has() can't nest
	afterPE         *peInfo // inside a logical pseudo-class that follows a pseudo-element
}

// parseSelectorList parses a (non-forgiving) selector list.
func parseSelectorList(toks []cssTk, ctx selParseCtx, relative bool) (*selectorList, error) {
	l := newSelectorList()
	for part := range selSplitCommas(toks) {
		cs, err := parseComplex(selTrimWS(part), ctx, relative)
		if err != nil {
			return nil, err
		}
		l.sels = append(l.sels, cs)
	}
	return l, nil
}

// parseForgivingList parses the argument of :is()/:where(), dropping
// invalid entries.
func parseForgivingList(toks []cssTk, ctx selParseCtx) *selectorList {
	l := newSelectorList()
	if len(selTrimWS(toks)) == 0 {
		return l
	}
	for part := range selSplitCommas(toks) {
		if cs, err := parseComplex(selTrimWS(part), ctx, false); err == nil {
			l.sels = append(l.sels, cs)
		}
	}
	return l
}

func selIsCombinator(t cssTk) bool {
	return t.typ == tkDelim && (t.value == ">" || t.value == "+" || t.value == "~")
}

func parseComplex(toks []cssTk, ctx selParseCtx, relative bool) (*complexSel, error) {
	if len(toks) == 0 {
		return nil, errBadSelector
	}
	cs := new(complexSel)
	cs.comps = cs.first[:0]
	cs.combs = cs.links[:0]
	i := 0
	if relative {
		cs.rel = ' '
		if selIsCombinator(toks[0]) {
			cs.rel = toks[0].value[0]
			i++
			for i < len(toks) && toks[i].typ == tkWhitespace {
				i++
			}
		}
	}
	for {
		if i >= len(toks) {
			return nil, errBadSelector
		}
		if len(cs.comps) > 0 && len(cs.comps[len(cs.comps)-1].pseudo) > 0 {
			return nil, errBadSelector // a pseudo-element must end the selector
		}
		comp, next, err := parseCompound(toks, i, ctx)
		if err != nil {
			return nil, err
		}
		cs.comps = append(cs.comps, comp)
		i = next
		ws := false
		for i < len(toks) && toks[i].typ == tkWhitespace {
			i++
			ws = true
		}
		if i >= len(toks) {
			break
		}
		if ctx.afterPE != nil {
			return nil, errBadSelector
		}
		switch {
		case selIsCombinator(toks[i]):
			cs.combs = append(cs.combs, toks[i].value[0])
			i++
			for i < len(toks) && toks[i].typ == tkWhitespace {
				i++
			}
		case ws:
			cs.combs = append(cs.combs, ' ')
		default:
			return nil, errBadSelector
		}
	}
	if last := cs.comps[len(cs.comps)-1]; len(last.pseudo) > 0 {
		cs.pseudo = strings.Join(last.pseudo, "::")
	}
	// Include the leading relative combinator without allocating a
	// temporary slice. A descendant combinator removes the depth bound.
	bound := func(comb byte) {
		switch comb {
		case ' ':
			cs.deep, cs.maxDepth = true, -1
		case '>':
			cs.deep = true
			if cs.maxDepth >= 0 {
				cs.maxDepth++
			}
		}
	}
	bound(cs.rel)
	for _, comb := range cs.combs {
		bound(comb)
	}
	cs.spec = cs.computeSpecificity()
	return cs, nil
}

// parseNamespacePrefix parses an optional "prefix|" before a type or
// attribute name. Only "*|" and "|" are valid: querySelector() has no
// declared namespace prefixes.
func parseNamespacePrefix(toks []cssTk, i int) (ns int8, wild bool, next int, err error) {
	nameAfter := func(j int) bool {
		return j < len(toks) && (toks[j].typ == tkIdent || toks[j].typ == tkDelim && toks[j].value == "*")
	}
	t := toks[i]
	if t.typ == tkDelim && t.value == "|" {
		if i+1 < len(toks) && toks[i+1].typ == tkDelim && toks[i+1].value == "=" {
			return nsAny, false, i, nil // "|=" operator, not a prefix
		}
		if nameAfter(i + 1) {
			return nsNone, false, i + 1, nil
		}
		return 0, false, i, errBadSelector
	}
	if (t.typ == tkIdent || t.typ == tkDelim && t.value == "*") && i+1 < len(toks) &&
		toks[i+1].typ == tkDelim && toks[i+1].value == "|" && nameAfter(i+2) {
		if t.typ == tkIdent {
			return 0, false, i, errBadSelector
		}
		return nsAny, true, i + 2, nil
	}
	return nsAny, false, i, nil
}

func parseCompound(toks []cssTk, i int, ctx selParseCtx) (*compoundSel, int, error) {
	var pseudo []string
	// Most compounds have only a type, a class and a pseudo-class.
	// Copy the finished list once instead of growing it per selector.
	var local [3]simpleSel
	simples := local[:0]
	start := i
	pe := ctx.afterPE // the pseudo-element governing what may follow
	// type selector
	if t := toks[i]; ctx.afterPE == nil && (t.typ == tkIdent || t.typ == tkDelim && (t.value == "*" || t.value == "|")) {
		ns, _, next, err := parseNamespacePrefix(toks, i)
		if err != nil {
			return nil, i, err
		}
		i = next
		t = toks[i]
		switch {
		case t.typ == tkIdent:
			simples = append(simples, simpleSel{kind: skType, ns: ns, name: t.value, lname: selLower(t.value)})
		case t.typ == tkDelim && t.value == "*":
			simples = append(simples, simpleSel{kind: skUniversal, ns: ns})
		default:
			return nil, i, errBadSelector
		}
		i++
	}
loop:
	for i < len(toks) {
		t := toks[i]
		switch {
		case t.typ == tkHash:
			if pe != nil || !t.idHash {
				return nil, i, errBadSelector
			}
			simples = append(simples, simpleSel{kind: skID, name: t.value})
			i++
		case t.typ == tkDelim && t.value == ".":
			if pe != nil || i+1 >= len(toks) || toks[i+1].typ != tkIdent {
				return nil, i, errBadSelector
			}
			simples = append(simples, simpleSel{kind: skClass, name: toks[i+1].value, lname: selLower(toks[i+1].value)})
			i += 2
		case t.typ == tkDelim && t.value == "&":
			if pe != nil {
				return nil, i, errBadSelector
			}
			// the nesting selector outside of nesting represents :scope
			simples = append(simples, simpleSel{kind: skPseudo, pc: pcScope})
			i++
		case t.typ == tkLBracket:
			if pe != nil {
				return nil, i, errBadSelector
			}
			end := selBlockEnd(toks, i)
			s, err := parseAttributeSelector(selTrimWS(toks[i+1 : end]))
			if err != nil {
				return nil, i, err
			}
			simples = append(simples, s)
			i = end + 1
		case t.typ == tkColon:
			if i+1 >= len(toks) {
				return nil, i, errBadSelector
			}
			nt := toks[i+1]
			if nt.typ == tkColon || nt.typ == tkIdent && legacyPseudoElements[selLower(nt.value)] {
				if ctx.noPseudoElement || ctx.afterPE != nil {
					return nil, i, errBadSelector
				}
				var name string
				var info *peInfo
				next := i + 2
				if nt.typ == tkColon {
					var err error
					name, info, next, err = parsePseudoElement(toks, i+2)
					if err != nil {
						return nil, i, err
					}
				} else {
					name = selLower(nt.value)
					info = pseudoElements[name]
				}
				if pe != nil {
					base := name
					if k := strings.IndexByte(base, '('); k >= 0 {
						base = base[:k]
					}
					if !pe.sub[base] && !(pe.sub["-webkit-*"] && strings.HasPrefix(base, "-webkit-")) {
						return nil, i, errBadSelector
					}
				}
				pe = info
				pseudo = append(pseudo, name)
				i = next
				continue
			}
			s, next, err := parsePseudoClass(toks, i+1, ctx, pe)
			if err != nil {
				return nil, i, err
			}
			simples = append(simples, s)
			i = next
		case t.typ == tkWhitespace || selIsCombinator(t):
			break loop
		default:
			return nil, i, errBadSelector
		}
	}
	if i == start {
		return nil, i, errBadSelector
	}
	// A single type, class, etc. needs just one object including its data.
	if len(simples) == 1 {
		p := new(struct {
			comp compoundSel
			one  [1]simpleSel
		})
		p.one[0] = simples[0]
		p.comp = compoundSel{simples: p.one[:], pseudo: pseudo}
		return &p.comp, i, nil
	}
	if len(simples) > 1 {
		sortSimples(simples)
	}
	return &compoundSel{simples: slices.Clone(simples), pseudo: pseudo}, i, nil
}

// sortSimples orders a compound's simple selectors cheapest first.
func sortSimples(s []simpleSel) {
	cost := func(x *simpleSel) int {
		switch x.kind {
		case skType, skUniversal:
			return 0
		case skID:
			return 1
		case skClass:
			return 2
		case skAttr:
			return 3
		}
		switch x.pc {
		case pcHas, pcValid, pcInvalid, pcUserValid, pcUserInvalid, pcNthChild, pcNthLastChild,
			pcNthOfType, pcNthLastOfType, pcIs, pcWhere, pcNot, pcLang, pcDir, pcDefault, pcState,
			pcIndeterminate, pcChecked, pcInRange, pcOutOfRange, pcFirstOfType, pcLastOfType, pcOnlyOfType:
			return 5
		}
		return 4
	}
	slices.SortStableFunc(s, func(a, b simpleSel) int { return cost(&a) - cost(&b) })
}

func parseAttributeSelector(toks []cssTk) (simpleSel, error) {
	s := simpleSel{kind: skAttr}
	if len(toks) == 0 {
		return s, errBadSelector
	}
	ns, wild, i, err := parseNamespacePrefix(toks, 0)
	if err != nil {
		return s, err
	}
	if i >= len(toks) || toks[i].typ != tkIdent {
		return s, errBadSelector
	}
	s.ns, s.nsWild, s.name, s.lname = ns, wild, toks[i].value, selLower(toks[i].value)
	i++
	skip := func() {
		for i < len(toks) && toks[i].typ == tkWhitespace {
			i++
		}
	}
	skip()
	if i >= len(toks) {
		return s, nil
	}
	t := toks[i]
	if t.typ != tkDelim {
		return s, errBadSelector
	}
	switch t.value[0] {
	case '=':
		s.op = '='
		i++
	case '~', '|', '^', '$', '*':
		if i+1 >= len(toks) || toks[i+1].typ != tkDelim || toks[i+1].value != "=" {
			return s, errBadSelector
		}
		s.op = t.value[0]
		i += 2
	default:
		return s, errBadSelector
	}
	skip()
	if i >= len(toks) || toks[i].typ != tkIdent && toks[i].typ != tkString {
		return s, errBadSelector
	}
	s.val, s.lval = toks[i].value, selLower(toks[i].value)
	i++
	skip()
	if i < len(toks) {
		if toks[i].typ != tkIdent {
			return s, errBadSelector
		}
		switch selLower(toks[i].value) {
		case "i":
			s.flag = 'i'
		case "s":
			s.flag = 's'
		default:
			return s, errBadSelector
		}
		i++
		skip()
		if i < len(toks) {
			return s, errBadSelector
		}
	}
	s.ciVal = caseInsensitiveAttrs[s.lname]
	return s, nil
}

// parsePseudoElement parses the name (and argument) after "::".
func parsePseudoElement(toks []cssTk, i int) (string, *peInfo, int, error) {
	if i >= len(toks) {
		return "", nil, i, errBadSelector
	}
	t := toks[i]
	switch t.typ {
	case tkIdent:
		name := selLower(t.value)
		info := lookupPseudoElement(name)
		if info == nil || info.arg == peArgRequired {
			return "", nil, i, errBadSelector
		}
		return name, info, i + 1, nil
	case tkFunction:
		name := selLower(t.value)
		info := lookupPseudoElement(name)
		if info == nil || info.arg == peNoArg {
			return "", nil, i, errBadSelector
		}
		end := selBlockEnd(toks, i)
		args := selTrimWS(toks[i+1 : end])
		if len(args) == 0 {
			return "", nil, i, errBadSelector
		}
		var arg strings.Builder
		switch name {
		case "part":
			for _, a := range args {
				switch a.typ {
				case tkIdent:
					if arg.Len() > 0 {
						arg.WriteByte(' ')
					}
					arg.WriteString(a.value)
				case tkWhitespace:
				default:
					return "", nil, i, errBadSelector
				}
			}
		case "highlight", "picker":
			if len(args) != 1 || args[0].typ != tkIdent || name == "picker" && selLower(args[0].value) != "select" {
				return "", nil, i, errBadSelector
			}
			arg.WriteString(args[0].value)
		case "slotted":
			cs, err := parseComplex(args, selParseCtx{noPseudoElement: true}, false)
			if err != nil || len(cs.comps) != 1 {
				return "", nil, i, errBadSelector
			}
		case "cue":
			if _, err := parseSelectorList(args, selParseCtx{noPseudoElement: true}, false); err != nil {
				return "", nil, i, errBadSelector
			}
		default:
			for _, a := range args {
				if a.typ != tkIdent && a.typ != tkWhitespace && !(a.typ == tkDelim && (a.value == "*" || a.value == ".")) {
					return "", nil, i, errBadSelector
				}
			}
		}
		return name + "(" + arg.String() + ")", info, end + 1, nil
	}
	return "", nil, i, errBadSelector
}

// parsePseudoClass parses the pseudo-class at toks[i] (just after ':').
func parsePseudoClass(toks []cssTk, i int, ctx selParseCtx, pe *peInfo) (simpleSel, int, error) {
	s := simpleSel{kind: skPseudo}
	t := toks[i]
	switch t.typ {
	case tkIdent:
		name := selLower(t.value)
		if restrictedPseudoClasses[name] {
			if pe == nil || !pe.allow(name) {
				return s, i, errBadSelector
			}
			s.pc = pcNever
			return s, i + 1, nil
		}
		k, ok := pseudoClassNames[name]
		if !ok || pe != nil && !pe.allow(name) {
			return s, i, errBadSelector
		}
		s.pc = k
		return s, i + 1, nil
	case tkFunction:
	default:
		return s, i, errBadSelector
	}
	name := selLower(t.value)
	end := selBlockEnd(toks, i)
	args := toks[i+1 : end]
	next := end + 1
	switch name {
	case "is", "where", "-webkit-any":
		s.pc = pcIs
		if name == "where" {
			s.pc = pcWhere
		}
		s.list = parseForgivingList(args, selParseCtx{noPseudoElement: true, inHas: ctx.inHas, afterPE: pe})
		return s, next, nil
	case "not":
		l, err := parseSelectorList(args, selParseCtx{noPseudoElement: true, inHas: ctx.inHas, afterPE: pe}, false)
		if err != nil {
			return s, i, err
		}
		s.pc, s.list = pcNot, l
		return s, next, nil
	}
	if pe != nil && !pe.allow(name) {
		return s, i, errBadSelector
	}
	args = selTrimWS(args)
	switch name {
	case "has":
		if ctx.inHas || len(args) == 0 {
			return s, i, errBadSelector
		}
		l, err := parseSelectorList(args, selParseCtx{noPseudoElement: true, inHas: true}, true)
		if err != nil {
			return s, i, err
		}
		s.pc, s.list = pcHas, l
	case "nth-child", "nth-last-child", "nth-of-type", "nth-last-of-type":
		a, b, rest, ok := parseAnB(args)
		if !ok {
			return s, i, errBadSelector
		}
		s.a, s.b = a, b
		switch name {
		case "nth-child":
			s.pc = pcNthChild
		case "nth-last-child":
			s.pc = pcNthLastChild
		case "nth-of-type":
			s.pc = pcNthOfType
		default:
			s.pc = pcNthLastOfType
		}
		if len(rest) > 0 {
			if s.pc != pcNthChild && s.pc != pcNthLastChild || rest[0].typ != tkIdent || selLower(rest[0].value) != "of" {
				return s, i, errBadSelector
			}
			sub := selTrimWS(rest[1:])
			if len(sub) == 0 {
				return s, i, errBadSelector
			}
			l, err := parseSelectorList(sub, selParseCtx{noPseudoElement: true, inHas: ctx.inHas}, false)
			if err != nil {
				return s, i, err
			}
			s.list = l
		}
	case "lang":
		for part := range selSplitCommas(args) {
			part = selTrimWS(part)
			if len(part) != 1 || part[0].typ != tkIdent && part[0].typ != tkString {
				return s, i, errBadSelector
			}
			s.args = append(s.args, selLower(part[0].value))
		}
		s.pc = pcLang
	case "heading":
		for part := range selSplitCommas(args) {
			part = selTrimWS(part)
			if len(part) != 1 || part[0].typ != tkNumber || !part[0].isInt {
				return s, i, errBadSelector
			}
			s.args = append(s.args, strconv.FormatFloat(part[0].num, 'f', 0, 64))
		}
		s.pc = pcHeadingFn
	case "dir":
		if len(args) != 1 || args[0].typ != tkIdent {
			return s, i, errBadSelector
		}
		s.pc, s.args = pcDir, []string{selLower(args[0].value)}
	case "state":
		if len(args) != 1 || args[0].typ != tkIdent {
			return s, i, errBadSelector
		}
		s.pc, s.args = pcState, []string{args[0].value}
	case "host", "host-context":
		if len(args) == 0 {
			return s, i, errBadSelector
		}
		cs, err := parseComplex(args, selParseCtx{noPseudoElement: true}, false)
		if err != nil || len(cs.comps) != 1 {
			return s, i, errBadSelector
		}
		s.pc, s.list = pcHostFn, &selectorList{sels: []*complexSel{cs}}
		if name == "host-context" {
			s.pc = pcHostContext
		}
	default:
		return s, i, errBadSelector
	}
	return s, next, nil
}

// An+B values past half the 32-bit range never match (as in Blink).
const (
	nthMax = math.MaxInt32 / 2
	nthMin = math.MinInt32 / 2
)

func selClampInt32(v float64) int64 {
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	if v < math.MinInt32 {
		return math.MinInt32
	}
	return int64(v)
}

type anbParser struct {
	toks []cssTk
	i    int
	a, b int64
}

// parseAnB parses the An+B microsyntax (CSS Syntax 3 §6) at the start of
// toks; rest holds the tokens after it (leading whitespace removed).
// Integers are clamped to 32 bits, except the digits inside an "n-<digits>"
// token, which must fit.
func parseAnB(toks []cssTk) (a, b int64, rest []cssTk, ok bool) {
	p := &anbParser{toks: toks}
	if !p.parse() {
		return 0, 0, nil, false
	}
	return p.a, p.b, p.toks[p.i:], true
}

func (p *anbParser) skip() {
	for p.i < len(p.toks) && p.toks[p.i].typ == tkWhitespace {
		p.i++
	}
}

func (p *anbParser) tok() *cssTk {
	if p.i < len(p.toks) {
		return &p.toks[p.i]
	}
	return nil
}

func signlessInt(t *cssTk) bool {
	return t != nil && t.typ == tkNumber && t.isInt && !t.signed()
}

func (p *anbParser) parse() bool {
	p.skip()
	t := p.tok()
	if t == nil {
		return false
	}
	switch t.typ {
	case tkNumber:
		if !t.isInt {
			return false
		}
		p.b = selClampInt32(t.num)
		p.i++
	case tkDimension:
		if !t.isInt {
			return false
		}
		p.a = selClampInt32(t.num)
		p.i++
		if !p.afterN(t.value) {
			return false
		}
	case tkIdent:
		ls := selLower(t.value)
		p.i++
		switch {
		case ls == "odd":
			p.a, p.b = 2, 1
		case ls == "even":
			p.a, p.b = 2, 0
		case strings.HasPrefix(ls, "-"):
			p.a = -1
			if !p.afterN(t.value[1:]) {
				return false
			}
		default:
			p.a = 1
			if !p.afterN(t.value) {
				return false
			}
		}
	case tkDelim:
		// '+' immediately followed by an n-identifier
		if t.value != "+" || p.i+1 >= len(p.toks) {
			return false
		}
		nt := p.toks[p.i+1]
		if nt.typ != tkIdent || strings.HasPrefix(nt.value, "-") {
			return false
		}
		p.a = 1
		p.i += 2
		if !p.afterN(nt.value) {
			return false
		}
	default:
		return false
	}
	p.skip()
	return true
}

// afterN handles the already consumed "n", "n-" or "n-<digits>" (dimension
// unit or identifier) and the B that may follow it.
func (p *anbParser) afterN(s string) bool {
	ls := selLower(s)
	switch {
	case ls == "n":
		save := p.i
		p.skip()
		t := p.tok()
		switch {
		case t == nil:
		case t.typ == tkNumber && t.isInt && t.signed():
			p.b = selClampInt32(t.num)
			p.i++
		case t.typ == tkDelim && (t.value == "+" || t.value == "-"):
			p.i++
			p.skip()
			nt := p.tok()
			if !signlessInt(nt) {
				return false
			}
			p.b = selClampInt32(nt.num)
			if t.value == "-" {
				p.b = -p.b
			}
			p.i++
		default:
			p.i = save
		}
		return true
	case ls == "n-":
		p.skip()
		t := p.tok()
		if !signlessInt(t) {
			return false
		}
		p.b = -selClampInt32(t.num)
		p.i++
		return true
	case strings.HasPrefix(ls, "n-"):
		digits := s[2:]
		for _, r := range digits {
			if !cssIsDigit(r) {
				return false
			}
		}
		v, err := strconv.ParseInt("-"+digits, 10, 32)
		if err != nil {
			return false
		}
		p.b = v
		return true
	}
	return false
}

func nthMatches(a, b, idx int64) bool {
	if a > nthMax || a < nthMin || b > nthMax || b < nthMin {
		return false
	}
	if a == 0 {
		return idx == b
	}
	d := idx - b
	return d%a == 0 && d/a >= 0
}

// ---------------------------------------------------------------------------
// Specificity: a<<16 | b<<8 | c, each saturating at 255.

const (
	specA = 1 << 16
	specB = 1 << 8
	specC = 1
)

func selSpecAdd(x, y uint32) uint32 {
	var out uint32
	for shift := uint(0); shift < 24; shift += 8 {
		v := (x>>shift)&0xff + (y>>shift)&0xff
		if v > 0xff {
			v = 0xff
		}
		out |= v << shift
	}
	return out
}

func (l *selectorList) maxSpecificity() uint32 {
	var m uint32
	if l != nil {
		for _, cs := range l.sels {
			if cs.spec > m {
				m = cs.spec
			}
		}
	}
	return m
}

func (cs *complexSel) computeSpecificity() uint32 {
	var spec uint32
	for _, comp := range cs.comps {
		for i := range comp.simples {
			s := &comp.simples[i]
			switch s.kind {
			case skType:
				spec = selSpecAdd(spec, specC)
			case skID:
				spec = selSpecAdd(spec, specA)
			case skClass, skAttr:
				spec = selSpecAdd(spec, specB)
			case skPseudo:
				switch s.pc {
				case pcWhere:
				case pcIs, pcNot, pcHas:
					spec = selSpecAdd(spec, s.list.maxSpecificity())
				case pcNthChild, pcNthLastChild, pcHostFn, pcHostContext:
					spec = selSpecAdd(spec, selSpecAdd(specB, s.list.maxSpecificity()))
				default:
					spec = selSpecAdd(spec, specB)
				}
			}
		}
		for range comp.pseudo {
			spec = selSpecAdd(spec, specC)
		}
	}
	return spec
}

// ---------------------------------------------------------------------------
// Compilation cache

type selCacheEntry struct {
	l   *selectorList
	err error
}

var selCache = struct {
	sync.Mutex
	m map[string]selCacheEntry
}{m: map[string]selCacheEntry{}}

// compileSelector parses a selector list, caching the result per string.
// The result is immutable and safe to share between contexts.
func compileSelector(sel string) (*selectorList, error) {
	selCache.Lock()
	e, ok := selCache.m[sel]
	selCache.Unlock()
	if ok {
		return e.l, e.err
	}
	l, err := parseSelector(sel)
	selCache.Lock()
	if len(selCache.m) >= 8192 {
		clear(selCache.m)
	}
	selCache.m[sel] = selCacheEntry{l, err}
	selCache.Unlock()
	return l, err
}

// validSelector reports whether sel parses as a selector list.
func validSelector(sel string) bool {
	_, err := compileSelector(sel)
	return err == nil
}

// ---------------------------------------------------------------------------
// Matching

type matchResult uint8

const (
	mrMatch        matchResult = iota
	mrFailLocal                // this element failed; others may still match
	mrFailSiblings             // no earlier sibling can match either
	mrFailAll                  // no ancestor can match either
)

const (
	nthKindChild uint8 = iota
	nthKindLastChild
	nthKindType
	nthKindLastType
)

type nthKey struct {
	n    *html.Node
	kind uint8
	of   *selectorList
}

type hasKey struct {
	cs *complexSel
	n  *html.Node
}

// selMatcher carries per-query matching state and caches; it is not shared.
type selMatcher struct {
	c        *Context
	scope    *html.Node // the :scope element (nil: :scope matches nothing)
	host     *html.Node // shadow host, when matching a shadow tree's style rules
	hostRoot *html.Node
	hostFeat bool       // the host is matched with its own features (:host() args)
	anchor   *html.Node // :has() anchor
	htmlDoc  bool
	quirks   bool
	nthCache map[nthKey]int64
	hasMemo  map[hasKey]bool
	// the element whose class set hasClass looked up last
	lastNode *html.Node
	lastSet  *selClassSet
	// the scoping roots of @scope conditions, by element (css_cascade.go)
	scopeRoots map[cssScopeRootsKey][]*html.Node
}

// newSelMatcher prepares matching for elements of ref's document; scope is
// the scoping root (an element, a document, a fragment or nil).
func (c *Context) newSelMatcher(ref, scope *html.Node) *selMatcher {
	m := new(selMatcher)
	m.init(c, ref, scope)
	return m
}

// Keep the constructor small enough to inline. The matcher for a single
// query or rule match can then live on the caller's stack.
func (m *selMatcher) init(c *Context, ref, scope *html.Node) {
	m.c, m.htmlDoc = c, true
	doc := c.ownerDocument(ref)
	if doc != nil && c.xmlDocs.get(doc) {
		m.htmlDoc = false
	}
	if m.htmlDoc && doc != nil && !c.fragments.get(doc) {
		m.quirks = true
		for ch := doc.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type == html.DoctypeNode {
				m.quirks = false
				break
			}
		}
	}
	switch {
	case scope == nil:
	case scope.Type == html.ElementNode:
		m.scope = scope
	case scope.Type == html.DocumentNode && !c.fragments.get(scope):
		m.scope = documentElement(scope)
	}
}

func selPrevElem(n *html.Node) *html.Node {
	for s := n.PrevSibling; s != nil; s = s.PrevSibling {
		if s.Type == html.ElementNode {
			return s
		}
	}
	return nil
}

func selNextElem(n *html.Node) *html.Node {
	for s := n.NextSibling; s != nil; s = s.NextSibling {
		if s.Type == html.ElementNode {
			return s
		}
	}
	return nil
}

// parentOf is the parent element used by combinators. In a shadow tree's
// style scope the shadow root's parent is the (featureless) host.
func (m *selMatcher) parentOf(n *html.Node) *html.Node {
	if n == m.host && m.host != nil {
		return nil // the host is the top of a shadow tree's selector scope
	}
	p := n.Parent
	if p == nil {
		return nil
	}
	if p.Type == html.ElementNode {
		return p
	}
	if m.host != nil && p == m.hostRoot {
		return m.host
	}
	return nil
}

// prevElem is the previous element sibling for combinators; in a shadow
// tree's style scope the host has no siblings.
func (m *selMatcher) prevElem(n *html.Node) *html.Node {
	if n == m.host && m.host != nil {
		return nil
	}
	return selPrevElem(n)
}

// selFlatParent crosses from a shadow root to its host, for state that
// propagates along the composed tree (hover, focus-within, lang, dir).
func (c *Context) selFlatParent(n *html.Node) *html.Node {
	p := n.Parent
	if p == nil {
		return nil
	}
	if p.Type == html.ElementNode {
		return p
	}
	if p.Type == html.DocumentNode {
		return c.shadowHosts.get(p)
	}
	return nil
}

// selFlatContains reports whether d is a composed-tree inclusive descendant of a.
func (c *Context) selFlatContains(a, d *html.Node) bool {
	for x := d; x != nil; x = c.selFlatParent(x) {
		if x == a {
			return true
		}
	}
	return false
}

// matchList reports whether n matches any element (non-pseudo-element)
// selector of l.
func (m *selMatcher) matchList(l *selectorList, n *html.Node) bool {
	for _, cs := range l.sels {
		if cs.pseudo == "" && m.matchFrom(cs, len(cs.comps)-1, n) == mrMatch {
			return true
		}
	}
	return false
}

// matchNested matches a selector-list argument (:is, :not, nth "of S"...):
// its complex selectors aren't bounded by an enclosing :has() anchor.
func (m *selMatcher) matchNested(l *selectorList, n *html.Node) bool {
	save := m.anchor
	m.anchor = nil
	ok := m.matchList(l, n)
	m.anchor = save
	return ok
}

func (m *selMatcher) matchFrom(cs *complexSel, i int, n *html.Node) matchResult {
	if !m.matchCompound(cs.comps[i], n) {
		return mrFailLocal
	}
	if i == 0 {
		if cs.rel == 0 {
			return mrMatch
		}
		return m.matchAnchor(cs.rel, n)
	}
	switch cs.combs[i-1] {
	case ' ':
		for p := m.parentOf(n); p != nil; p = m.parentOf(p) {
			if p == m.anchor {
				return mrFailAll
			}
			if r := m.matchFrom(cs, i-1, p); r == mrMatch || r == mrFailAll {
				return r
			}
		}
		return mrFailAll
	case '>':
		p := m.parentOf(n)
		if p == nil || p == m.anchor {
			return mrFailAll
		}
		return m.matchFrom(cs, i-1, p)
	case '+':
		s := m.prevElem(n)
		if s == nil {
			return mrFailSiblings
		}
		return m.matchFrom(cs, i-1, s)
	case '~':
		for s := m.prevElem(n); s != nil; s = m.prevElem(s) {
			if r := m.matchFrom(cs, i-1, s); r != mrFailLocal {
				return r
			}
		}
		return mrFailSiblings
	}
	return mrFailAll
}

// matchAnchor checks a relative selector's leading combinator against the
// :has() anchor.
func (m *selMatcher) matchAnchor(rel byte, n *html.Node) matchResult {
	switch rel {
	case ' ':
		for p := m.parentOf(n); p != nil; p = m.parentOf(p) {
			if p == m.anchor {
				return mrMatch
			}
		}
		return mrFailAll
	case '>':
		if m.parentOf(n) == m.anchor {
			return mrMatch
		}
	case '+':
		if m.prevElem(n) == m.anchor {
			return mrMatch
		}
	case '~':
		for s := m.prevElem(n); s != nil; s = m.prevElem(s) {
			if s == m.anchor {
				return mrMatch
			}
		}
		return mrFailSiblings
	}
	return mrFailLocal
}

func selLocalName(n *html.Node) string {
	if n.Namespace != "" {
		if i := strings.IndexByte(n.Data, ':'); i > 0 {
			return n.Data[i+1:]
		}
	}
	return n.Data
}

func selIsSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f'
}

// selClassSet is the classes of a class attribute, split once: a style
// computation tests one class per candidate rule (and per ancestor a
// descendant combinator reaches), and utility-class pages have elements
// with dozens of rules and hundreds of bytes of classes (Blink keeps class
// lists split, as atoms). In quirks mode, which matches classes ASCII
// case-insensitively, the classes are lowercased.
type selClassSet struct {
	val    string   // the attribute value split
	folded bool     // the classes are ASCII-lowercased (quirks mode)
	list   []string // the classes, when they are few
	set    map[string]struct{}
}

// selClassSetMin is the attribute length from which splitting it pays off;
// selClassListMax the number of classes up to which a list is searched
// rather than a set.
const (
	selClassSetMin  = 16
	selClassListMax = 12
)

// hasClass reports whether n, with class attribute v, has class name
// (lname: name ASCII-lowercased).
func (m *selMatcher) hasClass(n *html.Node, v, name, lname string) bool {
	c := m.c
	if len(v) < selClassSetMin || c == nil {
		return selHasToken(v, name, m.quirks)
	}
	cs := m.lastSet
	if m.lastNode != n || cs == nil || cs.val != v || cs.folded != m.quirks {
		cs = c.classSets.get(n)
		// (an unchanged attribute is the same string: compared by pointer)
		if cs == nil || cs.val != v || cs.folded != m.quirks {
			cs = newSelClassSet(v, m.quirks)
			c.classSets.set(n, cs)
		}
		m.lastNode, m.lastSet = n, cs
	}
	if m.quirks {
		name = lname
	}
	if cs.set != nil {
		_, ok := cs.set[name]
		return ok
	}
	for _, x := range cs.list {
		if x == name {
			return true
		}
	}
	return false
}

// newSelClassSet splits a class attribute.
func newSelClassSet(v string, fold bool) *selClassSet {
	cs := &selClassSet{val: v, folded: fold}
	for i := 0; i < len(v); {
		for i < len(v) && selIsSpace(v[i]) {
			i++
		}
		j := i
		for j < len(v) && !selIsSpace(v[j]) {
			j++
		}
		if j > i {
			tok := v[i:j]
			if fold {
				tok = selLower(tok)
			}
			cs.list = append(cs.list, tok)
		}
		i = j
	}
	if len(cs.list) > selClassListMax {
		cs.set = make(map[string]struct{}, len(cs.list))
		for _, x := range cs.list {
			cs.set[x] = struct{}{}
		}
		cs.list = nil
	}
	return cs
}

// selHasToken reports whether the whitespace-separated list v contains tok
// (ASCII case-insensitively: ci).
func selHasToken(v, tok string, ci bool) bool {
	for i := 0; i < len(v); {
		for i < len(v) && selIsSpace(v[i]) {
			i++
		}
		j := i
		for j < len(v) && !selIsSpace(v[j]) {
			j++
		}
		if j > i && (v[i:j] == tok || ci && selEqualFold(v[i:j], tok)) {
			return true
		}
		i = j
	}
	return false
}

func (m *selMatcher) matchCompound(comp *compoundSel, n *html.Node) bool {
	if m.host != nil && n == m.host && !m.hostFeat {
		// the host is featureless in its shadow tree's style scope: only
		// :host and friends (possibly inside :is/:where) match it
		ok := false
		for i := range comp.simples {
			s := &comp.simples[i]
			switch {
			case s.kind == skUniversal:
			case s.kind == skPseudo && (s.pc == pcHost || s.pc == pcHostFn || s.pc == pcHostContext ||
				s.pc == pcIs || s.pc == pcWhere):
				if !m.matchPseudo(s, n) {
					return false
				}
				ok = true
			default:
				return false
			}
		}
		return ok
	}
	for i := range comp.simples {
		if !m.matchSimple(&comp.simples[i], n) {
			return false
		}
	}
	return true
}

func (m *selMatcher) isHTMLElem(n *html.Node) bool { return n.Namespace == "" && m.htmlDoc }

func (m *selMatcher) matchSimple(s *simpleSel, n *html.Node) bool {
	switch s.kind {
	case skUniversal:
		return s.ns != nsNone || n.Namespace == "\x00none"
	case skType:
		if s.ns == nsNone && n.Namespace != "\x00none" {
			return false
		}
		if m.isHTMLElem(n) {
			return n.Data == s.lname
		}
		// Like browsers, match foreign elements in HTML documents (whose
		// names the parser camel-cases, e.g. foreignObject) ASCII
		// case-insensitively.
		return selLocalName(n) == s.name || m.htmlDoc && selEqualFold(selLocalName(n), s.name)
	case skID:
		for _, a := range n.Attr {
			if a.Key == "id" && a.Namespace == "" {
				return a.Val == s.name || m.quirks && selEqualFold(a.Val, s.name)
			}
		}
		return false
	case skClass:
		for _, a := range n.Attr {
			if a.Key == "class" && a.Namespace == "" {
				return m.hasClass(n, a.Val, s.name, s.lname)
			}
		}
		return false
	case skAttr:
		return m.matchAttr(s, n)
	}
	return m.matchPseudo(s, n)
}

func (m *selMatcher) matchAttr(s *simpleSel, n *html.Node) bool {
	htmlEl := m.isHTMLElem(n)
	name := s.name
	if htmlEl {
		name = s.lname
	}
	ci := s.flag == 'i' || s.flag == 0 && s.ciVal && htmlEl
	for _, a := range n.Attr {
		if a.Key != name || a.Namespace != "" && !s.nsWild {
			continue
		}
		if selAttrValueMatches(s, a.Val, ci) {
			return true
		}
	}
	return false
}

func selAttrValueMatches(s *simpleSel, v string, ci bool) bool {
	want := s.val
	if ci {
		want = s.lval
		if s.op != '=' && s.op != 0 {
			v = selLower(v)
		}
	}
	switch s.op {
	case 0:
		return true
	case '=':
		if ci {
			return selEqualFold(v, want)
		}
		return v == want
	case '~':
		if want == "" || strings.ContainsAny(want, " \t\n\r\f") {
			return false
		}
		return selHasToken(v, want, false)
	case '|':
		return v == want || len(v) > len(want) && v[len(want)] == '-' && v[:len(want)] == want
	case '^':
		return want != "" && strings.HasPrefix(v, want)
	case '$':
		return want != "" && strings.HasSuffix(v, want)
	case '*':
		return want != "" && strings.Contains(v, want)
	}
	return false
}

// nthIndex returns n's 1-based position among its element siblings (from
// the end for the "last" kinds), counting only same-type siblings for the
// "type" kinds and siblings matching of when given. Long sibling lists are
// indexed once per query.
func (m *selMatcher) nthIndex(n *html.Node, kind uint8, of *selectorList) int64 {
	if n.Parent == nil {
		return 1
	}
	if cache := m.nthCacheFor(of, false); cache != nil {
		if v, ok := cache[nthKey{n, kind, of}]; ok {
			return v
		}
	}
	fromEnd := kind == nthKindLastChild || kind == nthKindLastType
	ofType := kind == nthKindType || kind == nthKindLastType
	sib := func(x *html.Node) *html.Node {
		if fromEnd {
			return x.NextSibling
		}
		return x.PrevSibling
	}
	idx, steps := int64(1), 0
	for s := sib(n); s != nil; s = sib(s) {
		if s.Type != html.ElementNode {
			continue
		}
		if steps++; steps > 32 {
			return m.fillNthCache(n, kind, of)
		}
		if ofType && (s.Data != n.Data || s.Namespace != n.Namespace) {
			continue
		}
		if of != nil && !m.matchNested(of, s) {
			continue
		}
		idx++
	}
	return idx
}

// nthCacheFor is the cache of sibling indexes: without "of S" the indexes
// only depend on the tree's child lists, so one cache serves every matcher
// until the next one changes (a matcher is made per element when styles are computed);
// with "of S" they may depend on element states, so the matcher's own.
func (m *selMatcher) nthCacheFor(of *selectorList, create bool) map[nthKey]int64 {
	if of == nil && m.c != nil {
		c := m.c
		if c.nthSharedVer != c.childListVersion {
			c.nthShared, c.nthSharedVer = nil, c.childListVersion
		}
		if c.nthShared == nil && create {
			c.nthShared = map[nthKey]int64{}
		}
		return c.nthShared
	}
	if m.nthCache == nil && create {
		m.nthCache = map[nthKey]int64{}
	}
	return m.nthCache
}

func (m *selMatcher) fillNthCache(n *html.Node, kind uint8, of *selectorList) int64 {
	cache := m.nthCacheFor(of, true)
	fromEnd := kind == nthKindLastChild || kind == nthKindLastType
	ofType := kind == nthKindType || kind == nthKindLastType
	p := n.Parent
	ch := p.FirstChild
	if fromEnd {
		ch = p.LastChild
	}
	var count int64
	var perType map[string]int64
	if ofType {
		perType = map[string]int64{}
	}
	step := func(x *html.Node) *html.Node {
		if fromEnd {
			return x.PrevSibling
		}
		return x.NextSibling
	}
	for ; ch != nil; ch = step(ch) {
		if ch.Type != html.ElementNode {
			continue
		}
		if ofType {
			k := ch.Namespace + "\x00" + ch.Data
			perType[k]++
			cache[nthKey{ch, kind, of}] = perType[k]
			continue
		}
		if of == nil || m.matchNested(of, ch) {
			count++
		}
		cache[nthKey{ch, kind, of}] = count
	}
	return cache[nthKey{n, kind, of}]
}

// matchHas evaluates :has(): whether any relative selector matches with e
// as the anchor.
func (m *selMatcher) matchHas(l *selectorList, e *html.Node) bool {
	for _, cs := range l.sels {
		if m.hasRelative(cs, e) {
			return true
		}
	}
	return false
}

func (m *selMatcher) hasRelative(cs *complexSel, e *html.Node) bool {
	last := len(cs.comps) - 1
	if last == 0 {
		comp := cs.comps[0]
		switch cs.rel {
		case '>':
			for ch := e.FirstChild; ch != nil; ch = ch.NextSibling {
				if ch.Type == html.ElementNode && m.matchCompound(comp, ch) {
					return true
				}
			}
			return false
		case '+':
			s := selNextElem(e)
			return s != nil && m.matchCompound(comp, s)
		case '~':
			for s := selNextElem(e); s != nil; s = selNextElem(s) {
				if m.matchCompound(comp, s) {
					return true
				}
			}
			return false
		}
		return m.hasDescendant(cs, e)
	}
	save := m.anchor
	m.anchor = e
	defer func() { m.anchor = save }()
	try := func(x *html.Node) bool { return m.matchFrom(cs, last, x) == mrMatch }
	var walk func(n *html.Node, depth int) bool
	walk = func(n *html.Node, depth int) bool {
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type != html.ElementNode {
				continue
			}
			if try(ch) {
				return true
			}
			if (cs.maxDepth < 0 || depth < cs.maxDepth) && walk(ch, depth+1) {
				return true
			}
		}
		return false
	}
	if cs.rel == ' ' || cs.rel == '>' {
		return walk(e, 1)
	}
	for s := selNextElem(e); s != nil; s = selNextElem(s) {
		if try(s) || cs.deep && walk(s, 1) {
			return true
		}
	}
	return false
}

// hasDescendant evaluates :has(compound): memoized per element so that a
// whole-document query stays linear.
func (m *selMatcher) hasDescendant(cs *complexSel, e *html.Node) bool {
	if m.hasMemo == nil {
		m.hasMemo = map[hasKey]bool{}
	}
	key := hasKey{cs, e}
	if v, ok := m.hasMemo[key]; ok {
		return v
	}
	res := false
	for ch := e.FirstChild; ch != nil && !res; ch = ch.NextSibling {
		if ch.Type == html.ElementNode && (m.matchCompound(cs.comps[0], ch) || m.hasDescendant(cs, ch)) {
			res = true
		}
	}
	m.hasMemo[key] = res
	return res
}

// matchHostArg matches a :host()/:host-context() argument against x as a
// regular (featureful) element.
func (m *selMatcher) matchHostArg(l *selectorList, x *html.Node) bool {
	saveHost, saveFeat := m.host, m.hostFeat
	m.host, m.hostFeat = nil, true
	ok := m.matchNested(l, x)
	m.host, m.hostFeat = saveHost, saveFeat
	return ok
}

func (m *selMatcher) matchPseudo(s *simpleSel, n *html.Node) bool {
	c := m.c
	switch s.pc {
	case pcNever:
		return false
	case pcRoot:
		p := n.Parent
		return p != nil && p.Type == html.DocumentNode && !c.fragments.get(p)
	case pcEmpty:
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type == html.ElementNode || ch.Type == html.TextNode && ch.Data != "" {
				return false
			}
		}
		return true
	case pcFirstChild:
		return selPrevElem(n) == nil
	case pcLastChild:
		return selNextElem(n) == nil
	case pcOnlyChild:
		return selPrevElem(n) == nil && selNextElem(n) == nil
	case pcFirstOfType:
		return m.nthIndex(n, nthKindType, nil) == 1
	case pcLastOfType:
		return m.nthIndex(n, nthKindLastType, nil) == 1
	case pcOnlyOfType:
		return m.nthIndex(n, nthKindType, nil) == 1 && m.nthIndex(n, nthKindLastType, nil) == 1
	case pcNthChild, pcNthLastChild, pcNthOfType, pcNthLastOfType:
		if s.a > nthMax || s.a < nthMin || s.b > nthMax || s.b < nthMin {
			return false
		}
		if s.list != nil && !m.matchNested(s.list, n) {
			return false
		}
		kind := nthKindChild
		switch s.pc {
		case pcNthLastChild:
			kind = nthKindLastChild
		case pcNthOfType:
			kind = nthKindType
		case pcNthLastOfType:
			kind = nthKindLastType
		}
		return nthMatches(s.a, s.b, m.nthIndex(n, kind, s.list))
	case pcLink:
		return selIsLink(n)
	case pcVisited:
		return false
	case pcTarget:
		return c.target != nil && n == c.target
	case pcTargetWithin:
		return c.target != nil && c.selFlatContains(n, c.target)
	case pcScope:
		return m.scope != nil && n == m.scope
	case pcHover:
		return c.hovered != nil && c.selFlatContains(n, c.hovered)
	case pcActive:
		return c.pressed != nil && c.selFlatContains(n, c.pressed)
	case pcFocus:
		return c.selFocused(n)
	case pcFocusVisible:
		return c.focused != nil && c.focused == n && c.focus.shown && !c.dateButtonFocused()
	case pcFocusWithin:
		return c.focused != nil && c.selFlatContains(n, c.focused)
	case pcEnabled, pcDisabled:
		applies, disabled := c.selDisabledState(n)
		return applies && disabled == (s.pc == pcDisabled)
	case pcReadWrite:
		return c.selReadWrite(n)
	case pcReadOnly:
		return !c.selReadWrite(n)
	case pcPlaceholderShown:
		return c.selPlaceholderShown(n)
	case pcDefault:
		return c.selDefault(n)
	case pcChecked:
		if isTag(n, "input") && isCheckable(n) {
			return c.isChecked(n)
		}
		return isTag(n, "option") && c.optionSelected(n)
	case pcIndeterminate:
		return c.selIndeterminate(n)
	case pcValid, pcInvalid:
		applies, valid := c.selValidity(n)
		return applies && valid == (s.pc == pcValid)
	case pcUserValid, pcUserInvalid:
		if isTag(n, "form", "fieldset") || !c.userValidity.get(n) {
			return false
		}
		applies, valid := c.selValidity(n)
		return applies && valid == (s.pc == pcUserValid)
	case pcInRange, pcOutOfRange:
		applies, in := c.selRangeState(n)
		return applies && in == (s.pc == pcInRange)
	case pcRequired:
		return selRequiredApplies(n) && hasAttr(n, "required")
	case pcOptional:
		return isTag(n, "input", "select", "textarea", "button") && !(selRequiredApplies(n) && hasAttr(n, "required"))
	case pcDefined:
		return c.isDefinedElement(n)
	case pcFullscreen:
		return c.fullscreenElement() == n
	case pcModal:
		return c.selIsModal(n)
	case pcOpen:
		return isTag(n, "details", "dialog") && hasAttr(n, "open")
	case pcPopoverOpen:
		return c.selPopoverOpen(n)
	case pcHost:
		return m.host != nil && n == m.host
	case pcHostFn:
		return m.host != nil && n == m.host && m.matchHostArg(s.list, n)
	case pcHostContext:
		if m.host == nil || n != m.host {
			return false
		}
		for x := n; x != nil; x = c.selFlatParent(x) {
			if m.matchHostArg(s.list, x) {
				return true
			}
		}
		return false
	case pcIs, pcWhere:
		return m.matchNested(s.list, n)
	case pcNot:
		return !m.matchNested(s.list, n)
	case pcHas:
		return m.matchHas(s.list, n)
	case pcHeading, pcHeadingFn:
		level := c.headingLevel(n)
		if level == 0 || s.pc == pcHeading {
			return level != 0
		}
		return slices.Contains(s.args, strconv.Itoa(level))
	case pcLang:
		lang, ok := c.selLanguage(n)
		if !ok || lang == "" {
			return false
		}
		for _, r := range s.args {
			if selLangMatches(lang, r) {
				return true
			}
		}
		return false
	case pcDir:
		return c.selDirectionality(n) == s.args[0]
	case pcState:
		return c.selHasCustomState(n, s.args[0])
	}
	return false
}

// ---------------------------------------------------------------------------
// Element state used by pseudo-classes

func selIsLink(n *html.Node) bool {
	if isTag(n, "a", "area") {
		return hasAttr(n, "href")
	}
	if n.Namespace == "svg" && selLocalName(n) == "a" {
		for _, a := range n.Attr {
			if a.Key == "href" {
				return true
			}
		}
	}
	return false
}

// selFocused implements :focus: the focused element, and shadow hosts whose
// shadow tree contains it.
func (c *Context) selFocused(n *html.Node) bool {
	f := c.focused
	if f == nil {
		return false
	}
	if f == n {
		return !c.dateButtonFocused()
	}
	if c.shadowRoots.get(n) == nil {
		return false
	}
	for x := f; x != nil; {
		h := c.shadowHosts.get(rootOf(x))
		if h == nil {
			return false
		}
		if h == n {
			return true
		}
		x = h
	}
	return false
}

// selDisabledState reports whether :enabled/:disabled apply to n and
// whether it is disabled (HTML "actually disabled").
func (c *Context) selDisabledState(n *html.Node) (applies, disabled bool) {
	if n.Type != html.ElementNode || n.Namespace != "" {
		return false, false
	}
	switch n.Data {
	case "button", "input", "select", "textarea", "fieldset":
		return true, c.isDisabled(n)
	default:
		if c.isFACE(n) {
			return true, c.isDisabled(n)
		}
	case "option":
		if hasAttr(n, "disabled") || isTag(n.Parent, "optgroup") && hasAttr(n.Parent, "disabled") {
			return true, true
		}
	case "optgroup":
		if hasAttr(n, "disabled") {
			return true, true
		}
	}
	if n.Data != "option" && n.Data != "optgroup" {
		return false, false
	}
	// options and optgroups of a disabled select are disabled (whatwg/html#12205)
	sel := selOwnerSelect(n)
	return true, sel != nil && c.isDisabled(sel)
}

// selOwnerSelect returns the select element an option or optgroup belongs
// to: its nearest select ancestor, unless a datalist comes first.
func selOwnerSelect(n *html.Node) *html.Node {
	for p := n.Parent; p != nil && p.Type == html.ElementNode; p = p.Parent {
		switch {
		case isTag(p, "select"):
			return p
		case isTag(p, "datalist"):
			return nil
		}
	}
	return nil
}

// selEditable reports whether n is an editing host or editable
// (contenteditable or designMode).
func (c *Context) selEditable(n *html.Node) bool {
	for p := n; p != nil && p.Type == html.ElementNode; p = p.Parent {
		if p.Namespace != "" {
			continue
		}
		if v, ok := getAttr(p, "contenteditable"); ok {
			switch selLower(v) {
			case "", "true", "plaintext-only":
				return true
			case "false":
				return false
			}
		}
	}
	return c.designMode == "on" && rootOf(n) == c.doc
}

func (c *Context) selReadWrite(n *html.Node) bool {
	if isTag(n, "input") {
		switch inputType(n) {
		case "text", "search", "url", "tel", "email", "password", "date", "month", "week", "time",
			"datetime-local", "number":
			return !hasAttr(n, "readonly") && !c.isDisabled(n)
		}
		return false
	}
	if isTag(n, "textarea") {
		return !hasAttr(n, "readonly") && !c.isDisabled(n)
	}
	return c.selEditable(n)
}

func (c *Context) selPlaceholderShown(n *html.Node) bool {
	if isTag(n, "input") {
		switch inputType(n) {
		case "text", "search", "url", "tel", "email", "password", "number":
		default:
			return false
		}
	} else if !isTag(n, "textarea") {
		return false
	}
	ph, ok := getAttr(n, "placeholder")
	if !ok || strings.Trim(ph, "\r\n") == "" {
		return false
	}
	return c.fieldText(n) == ""
}

func (c *Context) selDefault(n *html.Node) bool {
	switch {
	case isTag(n, "input") && isCheckable(n):
		return hasAttr(n, "checked")
	case isTag(n, "option"):
		return hasAttr(n, "selected")
	case c.isSubmitButton(n):
		form := c.formOwner(n)
		if form == nil {
			return false
		}
		for _, x := range c.listedElements(form) {
			if c.isSubmitButton(x) {
				return x == n
			}
		}
	}
	return false
}

func (c *Context) selIndeterminate(n *html.Node) bool {
	if isTag(n, "input") {
		switch inputType(n) {
		case "checkbox":
			return c.indeterminate.get(n)
		case "radio":
			for _, r := range c.radioGroup(n) {
				if c.isChecked(r) {
					return false
				}
			}
			return true
		}
		return false
	}
	return isTag(n, "progress") && !hasAttr(n, "value")
}

var selListedTags = map[string]bool{
	"button": true, "fieldset": true, "input": true, "object": true, "output": true, "select": true, "textarea": true,
}

// selValidity reports whether :valid/:invalid apply to n and whether it
// satisfies its constraints. Forms and fieldsets are invalid when one of
// their controls (by form owner, resp. descendants) is.
func (c *Context) selValidity(n *html.Node) (applies, valid bool) {
	if n.Type != html.ElementNode || n.Namespace != "" {
		return false, false
	}
	invalid := func(x *html.Node) bool { return c.willValidate(x) && !c.validityOf(x).valid() }
	switch n.Data {
	case "form":
		for _, x := range c.listedElements(n) {
			if invalid(x) {
				return true, false
			}
		}
		return true, true
	case "fieldset":
		bad := findFirst(n, func(x *html.Node) bool {
			return (isTag(x, "button", "input", "select", "textarea") || c.isFACE(x)) && invalid(x)
		})
		return true, bad == nil
	}
	if !selListedTags[n.Data] && !c.isFACE(n) || !c.willValidate(n) {
		return false, false
	}
	return true, c.validityOf(n).valid()
}

func selRequiredApplies(n *html.Node) bool {
	if isTag(n, "select", "textarea") {
		return true
	}
	if isTag(n, "input") {
		switch inputType(n) {
		case "hidden", "range", "color", "submit", "image", "reset", "button":
			return false
		}
		return true
	}
	return false
}

// selRangeState reports whether :in-range/:out-of-range apply to n (a
// candidate for constraint validation with range limitations) and whether
// its value is within them.
func (c *Context) selRangeState(n *html.Node) (applies, inRange bool) {
	if !isTag(n, "input") {
		return false, false
	}
	t := inputType(n)
	switch t {
	case "number", "range", "date", "month", "week", "time", "datetime-local":
	default:
		return false, false
	}
	if !c.willValidate(n) {
		return false, false
	}
	minV, hasMin := selRangeValue(t, attr(n, "min"))
	maxV, hasMax := selRangeValue(t, attr(n, "max"))
	if t == "range" {
		if !hasMin {
			minV, hasMin = 0, true
		}
		if !hasMax {
			maxV, hasMax = 100, true
			if minV > 100 {
				maxV = minV
			}
		}
	}
	if !hasMin && !hasMax {
		return false, false
	}
	v, ok := selRangeValue(t, c.controlValue(n))
	if !ok {
		return true, true
	}
	if t == "time" && hasMin && hasMax && minV > maxV {
		// a reversed range wraps around midnight
		return true, !(v < minV && v > maxV)
	}
	return true, !(hasMin && v < minV || hasMax && v > maxV)
}

// selRangeValue parses a value of the given input type into a number that
// orders like the value.
func selRangeValue(t, s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	switch t {
	case "number", "range":
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsInf(f, 0) || math.IsNaN(f) || strings.ContainsAny(s, "xX_") {
			return 0, false
		}
		return f, true
	case "date":
		d, err := time.Parse("2006-01-02", s)
		if err != nil {
			return 0, false
		}
		return float64(d.Unix()), true
	case "month":
		d, err := time.Parse("2006-01", s)
		if err != nil {
			return 0, false
		}
		return float64(d.Year()*12 + int(d.Month())), true
	case "week":
		var y, w int
		if len(s) < 8 || s[4] != '-' || s[5] != 'W' {
			return 0, false
		}
		y, err1 := strconv.Atoi(s[:4])
		w, err2 := strconv.Atoi(s[6:])
		if err1 != nil || err2 != nil || w < 1 || w > 53 {
			return 0, false
		}
		return float64(y*53 + w), true
	case "time":
		return selTimeOfDay(s)
	case "datetime-local":
		k := strings.IndexAny(s, "T ")
		if k < 0 {
			return 0, false
		}
		d, err := time.Parse("2006-01-02", s[:k])
		if err != nil {
			return 0, false
		}
		tod, ok := selTimeOfDay(s[k+1:])
		if !ok {
			return 0, false
		}
		return float64(d.Unix()) + tod, true
	}
	return 0, false
}

func selTimeOfDay(s string) (float64, bool) {
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 || len(parts[0]) != 2 || len(parts[1]) != 2 {
		return 0, false
	}
	h, err1 := strconv.Atoi(parts[0])
	mi, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h > 23 || mi > 59 {
		return 0, false
	}
	sec := 0.0
	if len(parts) == 3 {
		f, err := strconv.ParseFloat(parts[2], 64)
		if err != nil || f >= 60 {
			return 0, false
		}
		sec = f
	}
	return float64(h*3600+mi*60) + sec, true
}

// selLanguage returns the language of n: the nearest xml:lang or lang
// attribute along the composed tree.
func (c *Context) selLanguage(n *html.Node) (string, bool) {
	for p := n; p != nil; p = c.selFlatParent(p) {
		if p.Type != html.ElementNode {
			continue
		}
		for _, a := range p.Attr {
			if a.Key == "lang" && a.Namespace == "xml" {
				return a.Val, true
			}
		}
		for _, a := range p.Attr {
			if a.Key == "lang" && a.Namespace == "" {
				return a.Val, true
			}
		}
	}
	return "", false
}

// selLangMatches implements RFC 4647 extended filtering of a language tag
// by a language range (both case-insensitive).
func selLangMatches(tag, rng string) bool {
	ts := strings.Split(selLower(strings.TrimSpace(tag)), "-")
	rs := strings.Split(selLower(rng), "-")
	if rs[0] != "*" && rs[0] != ts[0] {
		return false
	}
	i, j := 1, 1
	for i < len(rs) {
		switch {
		case rs[i] == "*":
			i++
		case j >= len(ts):
			return false
		case rs[i] == ts[j]:
			i++
			j++
		case len(ts[j]) == 1:
			return false
		default:
			j++
		}
	}
	return true
}

// selDirectionality computes an element's directionality for :dir().
func (c *Context) selDirectionality(n *html.Node) string {
	for p := n; p != nil; p = c.selFlatParent(p) {
		if p.Type != html.ElementNode || p.Namespace != "" {
			continue
		}
		switch d := selLower(strings.TrimSpace(attr(p, "dir"))); {
		case d == "ltr" || d == "rtl":
			return d
		case d == "auto" || isTag(p, "bdi") && d == "":
			return c.selAutoDirection(p)
		case isTag(p, "input") && inputType(p) == "tel" && d == "":
			return "ltr"
		}
	}
	return "ltr"
}

func (c *Context) selAutoDirection(n *html.Node) string {
	if isTag(n, "textarea") || isTextLike(n) {
		return selStrongDirection(c.controlValue(n))
	}
	dir := ""
	walkDescendants(n, func(x *html.Node) bool {
		if dir != "" {
			return false
		}
		switch x.Type {
		case html.TextNode:
			if d := selStrongDirection(x.Data); d != "" {
				dir = d
			}
			return false
		case html.ElementNode:
			if isTag(x, "script", "style", "textarea", "bdi") {
				return false
			}
			if d := selLower(attr(x, "dir")); x.Namespace == "" && (d == "ltr" || d == "rtl" || d == "auto") {
				return false
			}
		}
		return true
	})
	if dir == "" {
		return "ltr"
	}
	return dir
}

// selStrongDirection returns the direction of the first strong character
// of s ("" when there is none).
func selStrongDirection(s string) string {
	for _, r := range s {
		switch {
		case r >= 0x0590 && r <= 0x08FF, r >= 0xFB1D && r <= 0xFDFF, r >= 0xFE70 && r <= 0xFEFF,
			r >= 0x10800 && r <= 0x10FFF, r >= 0x1E800 && r <= 0x1EFFF:
			if unicode.IsLetter(r) {
				return "rtl"
			}
		case unicode.IsLetter(r):
			return "ltr"
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// State hooks maintained by element implementations

// Element flags for state that isn't reflected in attributes; element
// implementations maintain them with setElemFlag.
type elemFlag uint8

const (
	elemFlagModal elemFlag = 1 << iota // dialog in the modal state (:modal)
)

// selectorState is the Context's selector-related state (Context.sel).
type selectorState struct {
	flags        nodeMap[elemFlag]
	popovers     nodeMap[*popoverState] // popover.go
	autoPopovers []*html.Node           // showing auto popovers, oldest first
	hintPopovers []*html.Node           // and hint popovers
	topLayer     []*html.Node           // top_layer.go
	openDialogs  []*html.Node           // the first opened first
	watchers     closeWatchers          // close_watcher.go
	// what the pointer went down in (lightDismiss)
	pressedPopover, pressedDialog *html.Node
}

func (c *Context) setElemFlag(n *html.Node, f elemFlag, on bool) {
	if c.hasElemFlag(n, f) != on {
		c.elemStateVersion++
	}
	if on {
		c.sel.flags.set(n, c.sel.flags.get(n)|f)
	} else if c.sel.flags.some() {
		if v := c.sel.flags.get(n) &^ f; v == 0 {
			c.sel.flags.del(n)
		} else {
			c.sel.flags.set(n, v)
		}
	}
}

func (c *Context) hasElemFlag(n *html.Node, f elemFlag) bool {
	return c.sel.flags.some() && c.sel.flags.get(n)&f != 0
}

// selIsModal reports whether n is a dialog in the modal state.
// A dialog stops being modal when closed or removed from the document.
func (c *Context) selIsModal(n *html.Node) bool {
	return c.hasElemFlag(n, elemFlagModal) && hasAttr(n, "open") && c.isConnected(n)
}

// selPopoverOpen reports whether n is a popover in the showing state.
func (c *Context) selPopoverOpen(n *html.Node) bool {
	return popoverMode(n) != "" && c.popoverShowing(n)
}

// selHasCustomState implements :state(name) with the element's
// ElementInternals custom states (internals.go).
func (c *Context) selHasCustomState(n *html.Node, name string) bool {
	return c.hasCustomState(n, name)
}

// ---------------------------------------------------------------------------
// Entry points

// selSetLength sets the length of the method proto[name].
func (c *Context) selSetLength(proto *js.Object, name string, n int) {
	if f, ok := asObj(jsGet(proto, name)); ok {
		_ = defineData(f, "length", js.Int(int64(n)), false, true, false)
	}
}

// queryAll returns the descendants of root matching l, in tree order.
func (m *selMatcher) queryAll(l *selectorList, root *html.Node, first bool) []*html.Node {
	var out []*html.Node
	n := root.FirstChild
	for n != nil {
		if n.Type == html.ElementNode {
			if m.matchList(l, n) {
				out = append(out, n)
				if first {
					return out
				}
			}
			if n.FirstChild != nil {
				n = n.FirstChild
				continue
			}
		}
		for n != nil && n != root && n.NextSibling == nil {
			n = n.Parent
		}
		if n == nil || n == root {
			break
		}
		n = n.NextSibling
	}
	return out
}

// matchesSelector reports whether n matches the selector list sel as a
// style rule of n's document would (:scope is the root element).
func (c *Context) matchesSelector(n *html.Node, sel string) (bool, error) {
	l, err := compileSelector(sel)
	if err != nil {
		return false, err
	}
	return c.newSelMatcher(n, c.ownerDocument(n)).matchList(l, n), nil
}

// matchStyleSelector is the cascade entry point. host is the shadow host
// when the rule comes from a shadow tree's style sheet (:host matches it,
// and it is featureless there), nil for document style sheets. pseudo
// selects rules targeting that pseudo-element of n ("before", "after",
// "marker", "placeholder"...; "" for n itself). It returns whether a
// selector of the list matches and the highest specificity among those that
// do (a<<16 | b<<8 | c).
func (c *Context) matchStyleSelector(n *html.Node, sel string, host *html.Node, pseudo string) (bool, uint32, error) {
	l, err := compileSelector(sel)
	if err != nil {
		return false, 0, err
	}
	matched, spec := c.newStyleMatcher(n, host).matchRule(l, n, pseudo)
	return matched, spec, nil
}

// newStyleMatcher returns a matcher for style rules of ref's document (or
// of host's shadow tree when host is set). Reusing one matcher for many
// elements shares the :has() and nth-index caches; it must not outlive a
// DOM mutation or a state change.
func (c *Context) newStyleMatcher(ref, host *html.Node) *selMatcher {
	m := c.newSelMatcher(ref, c.ownerDocument(ref))
	if host != nil {
		m.host, m.hostRoot = host, c.shadowRoots.get(host)
	}
	return m
}

// matchRule matches n (or its pseudo-element) against a compiled selector
// list, returning the highest specificity among the matching selectors.
func (m *selMatcher) matchRule(l *selectorList, n *html.Node, pseudo string) (bool, uint32) {
	matched, spec := false, uint32(0)
	for _, cs := range l.sels {
		if cs.pseudo != pseudo {
			continue
		}
		if m.matchFrom(cs, len(cs.comps)-1, n) == mrMatch {
			matched = true
			if cs.spec > spec {
				spec = cs.spec
			}
		}
	}
	return matched, spec
}

// headingLevel returns the heading level (1 to 9) of an h1-h6 element, or
// 0: its tag's level plus the headingoffset values (negative ones count as
// 0) of its shadow-including inclusive ancestors up to the first one with
// headingreset.
func (c *Context) headingLevel(n *html.Node) int {
	if n.Type != html.ElementNode || n.Namespace != "" || len(n.Data) != 2 || n.Data[0] != 'h' || n.Data[1] < '1' || n.Data[1] > '6' {
		return 0
	}
	level := int(n.Data[1] - '0')
	for x := n; x != nil && level < 9; x = c.parentOrHost(x) {
		if x.Type != html.ElementNode {
			continue
		}
		if v, ok := parseHTMLInt(attr(x, "headingoffset")); ok && v > 0 {
			level += int(min(v, 9))
		}
		if hasAttr(x, "headingreset") {
			break
		}
	}
	return min(level, 9)
}
