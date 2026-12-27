package browser

// The CSS object model's data: style sheets, rules and declaration blocks,
// built from the syntax tree, mutated through the CSSOM and read by the
// cascade.

import (
	"net/url"
	"slices"
	"strings"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/js"
)

type cssRuleKind uint8

const (
	cssRuleStyle cssRuleKind = iota
	cssRuleImport
	cssRuleMedia
	cssRuleFontFace
	cssRulePage
	cssRuleKeyframes
	cssRuleKeyframe
	cssRuleNamespace
	cssRuleSupports
	cssRuleLayerBlock
	cssRuleLayerStatement
	cssRuleContainer
	cssRuleScope
	cssRuleNestedDecls
	cssRuleCounterStyle
	cssRuleProperty
	cssRuleFontFeatureValues
	cssRuleStartingStyle
	cssRuleFontPaletteValues
	cssRuleViewTransition
	cssRulePositionTry
	cssRuleMargin
	cssRuleFunction      // css_function.go
	cssRuleFunctionDecls // the declarations in one
)

// cssMaxNesting bounds nested grouping rules: deeper ones are dropped.
const cssMaxNesting = 32

// cssSheet is a CSSStyleSheet.
type cssSheet struct {
	c         *Context
	rules     []*cssRule   // (scripts get those of own())
	contents  *cssContents // set while other sheets may share the rules (css_contents.go)
	rev       int          // changes of the rules and of disabled (cssSheetChanged)
	ownerNode *html.Node
	ownerRule *cssRule
	href      string
	hasHref   bool
	base      *url.URL
	media     *cssMediaList
	title     string
	disabled  bool
	// what waits for the sheets that an element's sheet imports, and
	// whether one failed (cssWhenImported)
	onImported   []func(ok bool)
	importFailed bool
	constructed  bool
	ua           bool
	quirks       bool // owned by a quirks mode document
	// A sheet parsed before attachment records what its document must track.
	animRules, transRules bool
	// adopters are the documents/shadow roots whose adoptedStyleSheets hold it
	obj      *js.Object
	rulesObj *js.Object
	// the <style> text the sheet was parsed from
	srcText  string
	srcMedia string
	// a link's or @import's sheet is only listed once loaded
	loaded bool
	// refused: the policy does not allow the <style> element's text
	refused bool
	// replace() in progress
	pending int
	// the sheet's documents for constructed sheets
	constructorDoc *html.Node
}

// cssRule is any CSSRule.
type cssRule struct {
	kind   cssRuleKind
	sheet  *cssSheet
	parent *cssRule

	// style rules
	sel      *cssSelectorList // as written (relative to the parent when nested)
	selText  string
	decls    *cssDeclBlock
	children []*cssRule // grouping rules and nested rules
	*cssAtRule

	// resolved for the cascade
	resolved    []*cssComplexSel
	resolvedFor *cssSelectorList
	resolvedIn  []*cssComplexSel // the parent selectors

	obj      *js.Object
	rulesObj *js.Object
	styleObj *js.Object
}

// The many ordinary style rules need none of the fields of at-rules
// and individual keyframes.
type cssAtRule struct {
	features []featureBlock // nested blocks of @font-feature-values
	reg      *cssRegProp    // of @property
	fn       *cssFunction

	name                         string // at-rule name (unknown rules), layer name, keyframes name, keyText
	prelude                      string // raw prelude text (unknown rules, @page selector, @container/@scope text)
	media                        *cssMediaList
	condition                    string // @supports / @container condition text
	layerNames                   []string
	href                         string
	importSheet                  *cssSheet
	importLayer                  string
	hasLayer                     bool
	supportsText                 string
	nsPrefix                     string
	scopeStart                   *cssSelectorList
	scopeEnd                     *cssSelectorList
	scopeStartText, scopeEndText string
}

// cssDecl is one declaration of a block.
type cssDecl struct {
	name      string
	value     string
	important bool
	pending   *cssPending
}

// A shorthand with var() shares its text among its longhands until the
// substitution at computed-value time.
type cssPending struct {
	name, text string
}

func (p *cssPending) equal(other *cssPending) bool {
	return p == other || p != nil && other != nil && *p == *other
}

func (d *cssDecl) animates() bool {
	return d.name == "animation" || d.name == "animation-name" || d.pending != nil && d.pending.name == "animation"
}

// cssDeclBlock is a CSSStyleDeclaration's declarations.
type cssDeclBlock struct {
	decls []cssDecl
	rule  *cssRule // owner rule, nil for inline styles
	// The cascade reuses decls unless there are shorthands left to
	// expand. Only larger blocks need an index.
	expandedList  []cssDecl
	expandedIndex map[string]int
	svg           []string // longhands that paint SVG (svgProps)
	version       int
	vars          []string         // the custom properties it reads (varNames)
	declVars      map[int][]string // and those that each of its longhands does
	// a block of descriptors (@font-face...) keeps any declaration
	descriptors bool
	// quirks: parsed for a quirks mode document (the unitless length quirk)
	quirks    bool
	varsKnown bool
	elemDep   bool // see cssState.elemDep
	// a custom property may pass on functions whose value depends on the
	// element that reads it (cssIsLateFn)
	passesLate   bool
	counts       bool
	sharedInline bool // parsed from an attribute and cached by its text // declares counters
}

// elemDep reports whether a value declared depends on the element itself
// (its attributes, its place among its siblings), not only on the
// declarations that match and what it inherits.
func (st *cssState) elemDep(matched []cssMatched) bool {
	for i := range matched {
		b := matched[i].block
		if st.passesLate = st.passesLate || b.passesLate; b.elemDep || st.passesLate && len(b.varNames()) > 0 {
			return true
		}
	}
	return false
}

// clone copies the declarations of a block, without its caches.
func (b *cssDeclBlock) clone() *cssDeclBlock {
	return &cssDeclBlock{decls: slices.Clone(b.decls), rule: b.rule, descriptors: b.descriptors, quirks: b.quirks, elemDep: b.elemDep, passesLate: b.passesLate, counts: b.counts}
}

func (b *cssDeclBlock) touch() {
	b.version++
	if b.expandedList != nil {
		b.expandedList, b.expandedIndex, b.svg = nil, nil, nil
		b.vars, b.declVars, b.varsKnown = nil, nil, false
	}
}

func (b *cssDeclBlock) find(name string) int {
	for i := range b.decls {
		if b.decls[i].name == name {
			return i
		}
	}
	return -1
}

// ---------------------------------------------------------------------------
// Building rules from the syntax tree

type cssBuildCtx struct {
	sheet *cssSheet
	// state for rules that must come first (@import, @namespace)
	sawOther bool
}

// cssParseSheetText parses a stylesheet's text into rules.
func cssParseSheetText(sheet *cssSheet, text string) []*cssRule {
	p := cssParser{t: cssTkz{s: cssPreprocess(text)}, borrow: true}
	bc := &cssBuildCtx{sheet: sheet}
	var out []*cssRule
	for raw, ok := p.nextRule(true); ok; raw, ok = p.nextRule(true) {
		r := bc.buildRule(&raw, nil, 0, true)
		if r == nil {
			continue
		}
		switch r.kind {
		case cssRuleImport, cssRuleLayerStatement:
			if r.kind == cssRuleImport && bc.sawOther {
				continue
			}
		case cssRuleNamespace:
			if bc.sawOther {
				continue
			}
		default:
			bc.sawOther = true
		}
		if r.kind == cssRuleImport || r.kind == cssRuleNamespace {
			// layer statements may precede imports without ending them
		}
		out = append(out, r)
	}
	return out
}

// buildRule turns a raw rule into a CSSOM rule; parent is the enclosing rule.
func (bc *cssBuildCtx) buildRule(raw *cssRawRule, parent *cssRule, depth int, top bool) *cssRule {
	if raw.group != nil {
		defer raw.skipGroup() // if the rule is rejected before buildChildren
	}
	if depth > cssMaxNesting {
		return nil
	}
	// in a style rule (not in an @scope of one): Blink's kNesting context
	inStyle := parent != nil && parent.inStyleNesting()
	if !raw.at {
		return bc.buildStyleRule(raw, parent, depth, parent != nil && parent.relativeSelectors())
	}
	prelude := cssTrimWS(raw.prelude)
	r := &cssRule{parent: parent, sheet: bc.sheet, cssAtRule: &cssAtRule{}}
	switch raw.name {
	case "media":
		if !raw.hasBody {
			return nil
		}
		r.kind = cssRuleMedia
		r.media = cssParseMediaList(prelude)
		bc.buildChildren(r, raw, depth, inStyle)
	case "supports":
		if !raw.hasBody {
			return nil
		}
		r.kind = cssRuleSupports
		r.condition = strings.TrimSpace(cssRawText(prelude))
		if !cssValidSupportsCondition(prelude) {
			return nil
		}
		bc.buildChildren(r, raw, depth, inStyle)
	case "container":
		if !raw.hasBody {
			return nil
		}
		r.kind = cssRuleContainer
		if cc := cssParseContainerCond(cssRawText(prelude)); cc != nil {
			r.condition = cc.text()
		} else {
			r.condition = strings.TrimSpace(cssSerializeValues(prelude))
		}
		bc.buildChildren(r, raw, depth, inStyle)
	case "layer":
		names, ok := cssParseLayerNames(prelude)
		if !ok {
			return nil
		}
		if raw.hasBody {
			if len(names) > 1 {
				return nil
			}
			r.kind = cssRuleLayerBlock
			if len(names) == 1 {
				r.name = names[0]
			}
			bc.buildChildren(r, raw, depth, inStyle)
		} else {
			if len(names) == 0 || inStyle {
				return nil
			}
			r.kind = cssRuleLayerStatement
			r.layerNames = names
		}
	case "scope":
		if !raw.hasBody {
			return nil
		}
		r.kind = cssRuleScope
		if !bc.parseScopePrelude(r, prelude) {
			return nil
		}
		bc.buildChildren(r, raw, depth, true)
	case "starting-style":
		if !raw.hasBody || len(prelude) != 0 {
			return nil
		}
		r.kind = cssRuleStartingStyle
		bc.buildChildren(r, raw, depth, inStyle)
	case "font-face":
		if !raw.hasBody || inStyle || len(prelude) > 0 {
			return nil
		}
		r.kind = cssRuleFontFace
		r.decls = bc.descriptorBlock(raw.srcBody, r)
	case "page":
		if !raw.hasBody || inStyle {
			return nil
		}
		r.kind = cssRulePage
		r.prelude = cssRoundNumbers(cssSerializeValues(prelude))
		r.decls = bc.descriptorBlock(raw.srcBody, r)
	case "keyframes", "-webkit-keyframes", "-moz-keyframes", "-o-keyframes":
		if !raw.hasBody || inStyle || len(prelude) != 1 {
			return nil
		}
		r.kind = cssRuleKeyframes
		switch {
		case prelude[0].isToken(tkIdent):
			name := prelude[0].tok.value
			switch strings.ToLower(name) {
			case "none", "initial", "inherit", "unset", "default", "revert", "revert-layer":
				return nil
			}
			r.name = name
		case prelude[0].isToken(tkString):
			if prelude[0].tok.value == "" {
				return nil
			}
			r.name = prelude[0].tok.value
		default:
			return nil
		}
		r.prelude = raw.name
		for _, kr := range cssSplitKeyframes(raw.srcBody) {
			k := bc.buildKeyframe(kr, r)
			if k != nil {
				r.children = append(r.children, k)
			}
		}
	case "import":
		if parent != nil || !top {
			return nil
		}
		r.kind = cssRuleImport
		if !bc.parseImport(r, prelude) {
			return nil
		}
	case "namespace":
		if parent != nil || !top || raw.hasBody {
			return nil
		}
		r.kind = cssRuleNamespace
		rest := prelude
		if len(rest) > 0 && rest[0].isToken(tkIdent) {
			r.nsPrefix = rest[0].tok.value
			rest = cssTrimWS(rest[1:])
		}
		if len(rest) != 1 {
			return nil
		}
		switch {
		case rest[0].isToken(tkString), rest[0].isToken(tkURL):
			r.href = rest[0].tok.value
		case rest[0].fn && strings.EqualFold(rest[0].tok.value, "url"):
			ch := cssTrimWS(rest[0].children)
			if len(ch) != 1 || !ch[0].isToken(tkString) {
				return nil
			}
			r.href = ch[0].tok.value
		default:
			return nil
		}
	case "charset":
		return nil
	case "counter-style":
		if !raw.hasBody || len(prelude) != 1 || !prelude[0].isToken(tkIdent) || inStyle {
			return nil
		}
		switch strings.ToLower(prelude[0].tok.value) {
		case "none", "decimal", "disc", "square", "circle", "disclosure-open", "disclosure-closed":
			return nil // (not overridable, css-counter-styles-3 §2)
		}
		r.kind = cssRuleCounterStyle
		r.name = prelude[0].tok.value
		r.decls = bc.descriptorBlock(raw.srcBody, r)
	case "property":
		if !raw.hasBody || len(prelude) != 1 || !prelude[0].isToken(tkIdent) || !strings.HasPrefix(prelude[0].tok.value, "--") || inStyle {
			return nil
		}
		r.kind = cssRuleProperty
		r.name = prelude[0].tok.value
		r.decls = bc.descriptorBlock(raw.srcBody, r)
		if r.reg = r.registration(); r.reg == nil {
			return nil
		}
	case "function":
		if !raw.hasBody {
			return nil
		}
		var ok bool
		if r.name, r.fn, ok = cssParseFunctionPrelude(prelude); !ok {
			return nil
		}
		r.kind = cssRuleFunction
		bc.buildChildren(r, raw, depth, true)
	case "font-feature-values", "font-palette-values", "view-transition", "position-try":
		// @view-transition is one of the nested group rules
		if !raw.hasBody || inStyle && raw.name != "view-transition" {
			return nil
		}
		switch raw.name {
		case "font-feature-values":
			r.kind = cssRuleFontFeatureValues
			r.features = parseFeatureBlocks(raw.srcBody)
		case "font-palette-values":
			r.kind = cssRuleFontPaletteValues
		case "view-transition":
			r.kind = cssRuleViewTransition
		default:
			// @position-try <dashed-ident>: a declaration block of the
			// properties it may set (css-anchor-position-1 §5.1.2)
			if len(prelude) != 1 || !cssIsDashedIdent(&prelude[0]) {
				return nil
			}
			r.kind = cssRulePositionTry
			r.name = prelude[0].tok.value
			r.prelude = r.name
			r.decls = bc.declBlock(raw.srcBody, r, false)
			return r
		}
		if r.kind == cssRulePositionTry || r.kind == cssRuleFontPaletteValues {
			// named by one <dashed-ident>
			if len(prelude) != 1 || !prelude[0].isToken(tkIdent) || !strings.HasPrefix(prelude[0].tok.value, "--") {
				return nil
			}
			r.name = prelude[0].tok.value
		}
		r.prelude = cssRoundNumbers(cssSerializeValues(prelude))
		r.decls = bc.descriptorBlock(raw.srcBody, r)
	default:
		return nil
	}
	return r
}

// inStyleNesting reports whether the rules in r (r included) are nested in
// a style rule rather than in an @scope rule: whether the nearest style or
// @scope rule is a style rule. Blink parses them as CSSNestingType::kNesting:
// group rules hold declarations, only the nested group rules are allowed,
// and @layer statements are not. In @scope (kScope) they are, and the group
// rules nested in one hold rules of every kind but no declarations.
func (r *cssRule) inStyleNesting() bool {
	for p := r; p != nil; p = p.parent {
		switch p.kind {
		case cssRuleStyle, cssRuleFunction:
			return true
		case cssRuleScope:
			return false
		}
	}
	return false
}

// inFunction reports whether r is an @function rule or in one.
func (r *cssRule) inFunction() bool {
	for ; r != nil; r = r.parent {
		if r.kind == cssRuleFunction {
			return true
		}
	}
	return false
}

// relativeSelectors reports whether style rules in r (r included) take
// relative selectors: whether r is a style or @scope rule or nested in one.
func (r *cssRule) relativeSelectors() bool {
	for p := r; p != nil; p = p.parent {
		if p.kind == cssRuleStyle || p.kind == cssRuleScope {
			return true
		}
	}
	return false
}

// cssSplitKeyframes splits a block's contents into raw rules (for @keyframes).
func cssSplitKeyframes(vals []cssValue) []cssRawRule {
	var out []cssRawRule
	start := 0
	for i := range vals {
		if vals[i].block == '{' {
			out = append(out, cssRawRule{prelude: vals[start:i:i], hasBody: true, srcBody: vals[i].children})
			start = i + 1
		} else if vals[i].isToken(tkSemicolon) {
			start = i + 1
		}
	}
	return out
}

func (bc *cssBuildCtx) buildKeyframe(raw cssRawRule, parent *cssRule) *cssRule {
	keys, ok := cssParseKeyText(cssTrimWS(raw.prelude))
	if !ok {
		return nil
	}
	r := &cssRule{kind: cssRuleKeyframe, parent: parent, sheet: bc.sheet, cssAtRule: &cssAtRule{name: keys}}
	r.decls = bc.declBlock(raw.srcBody, r, false)
	return r
}

func cssParseKeyText(vals []cssValue) (string, bool) {
	var keys []string
	for _, part := range cssSplitCommas(vals) {
		part = cssTrimWS(part)
		if len(part) != 1 {
			return "", false
		}
		v := part[0]
		switch {
		case v.isIdent("from"):
			keys = append(keys, "0%")
		case v.isIdent("to"):
			keys = append(keys, "100%")
		case v.isToken(tkPercentage) && v.tok.num >= 0 && v.tok.num <= 100:
			keys = append(keys, cssNumberString(v.tok.num)+"%")
		default:
			return "", false
		}
	}
	return strings.Join(keys, ", "), len(keys) > 0
}

func (bc *cssBuildCtx) parseImport(r *cssRule, prelude []cssValue) bool {
	if len(prelude) == 0 {
		return false
	}
	v := prelude[0]
	switch {
	case v.isToken(tkString), v.isToken(tkURL):
		r.href = v.tok.value
	case v.fn && strings.EqualFold(v.tok.value, "url"):
		ch := cssTrimWS(v.children)
		if len(ch) != 1 || !ch[0].isToken(tkString) {
			return false
		}
		r.href = ch[0].tok.value
	default:
		return false
	}
	rest := cssTrimWS(prelude[1:])
	if len(rest) > 0 && (rest[0].isIdent("layer") || rest[0].fn && strings.EqualFold(rest[0].tok.value, "layer")) {
		r.hasLayer = true
		if rest[0].fn {
			names, ok := cssParseLayerNames(cssTrimWS(rest[0].children))
			if !ok || len(names) != 1 {
				return false
			}
			r.importLayer = names[0]
		}
		rest = cssTrimWS(rest[1:])
	}
	if len(rest) > 0 && rest[0].fn && strings.EqualFold(rest[0].tok.value, "supports") {
		r.supportsText = strings.TrimSpace(cssRawText(cssTrimWS(rest[0].children)))
		rest = cssTrimWS(rest[1:])
	}
	r.media = cssParseMediaList(rest)
	return true
}

func (bc *cssBuildCtx) parseScopePrelude(r *cssRule, prelude []cssValue) bool {
	i := 0
	parseParen := func() (*cssSelectorList, string, bool) {
		if i >= len(prelude) || prelude[i].block != '(' {
			return nil, "", false
		}
		sl, ok := cssParseSelectorList(cssTrimWS(prelude[i].children), true)
		i++
		for i < len(prelude) && prelude[i].isWS() {
			i++
		}
		if !ok {
			return nil, "", true
		}
		return sl, sl.String(), true
	}
	if i < len(prelude) && prelude[i].block == '(' {
		sl, text, ok := parseParen()
		if !ok {
			return false
		}
		r.scopeStart, r.scopeStartText = sl, text
	}
	if i < len(prelude) && prelude[i].isIdent("to") {
		i++
		for i < len(prelude) && prelude[i].isWS() {
			i++
		}
		sl, text, ok := parseParen()
		if !ok {
			return false
		}
		r.scopeEnd, r.scopeEndText = sl, text
	}
	return i == len(prelude)
}

func cssParseLayerNames(vals []cssValue) ([]string, bool) {
	if len(vals) == 0 {
		return nil, true
	}
	var names []string
	for _, part := range cssSplitCommas(vals) {
		part = cssTrimWS(part)
		if len(part) == 0 {
			return nil, false
		}
		var sb strings.Builder
		expectIdent := true
		for _, v := range part {
			switch {
			case expectIdent && v.isToken(tkIdent):
				// the CSS-wide keywords are reserved (layer names are
				// <ident>s, not <custom-ident>s: "default" is allowed)
				switch strings.ToLower(v.tok.value) {
				case "initial", "inherit", "unset", "revert", "revert-layer":
					return nil, false
				}
				sb.WriteString(cssEscapeIdent(v.tok.value))
				expectIdent = false
			case !expectIdent && v.isDelim("."):
				sb.WriteByte('.')
				expectIdent = true
			case !expectIdent && v.isToken(tkDimension) && false:
			default:
				return nil, false
			}
		}
		if expectIdent {
			return nil, false
		}
		names = append(names, sb.String())
	}
	return names, true
}

func (bc *cssBuildCtx) buildChildren(r *cssRule, raw *cssRawRule, depth int, inStyle bool) {
	if inStyle {
		// a group in a style rule: declarations and nested rules
		bc.buildNestedContents(r, raw.srcBody, depth)
		return
	}
	p := raw.group
	if p == nil {
		p = &cssParser{vals: raw.srcBody, borrow: true}
	} else {
		raw.group = nil // the group is being consumed
	}
	for cr, ok := p.nextRule(false); ok; cr, ok = p.nextRule(false) {
		child := bc.buildRule(&cr, r, depth+1, false)
		if child != nil && cssAllowedChild(r, child.kind) {
			r.children = append(r.children, child)
		}
	}
}

// Estimate the declarations before the first nested rule. Blocks have
// already been grouped so a colon in e.g. a function is not counted.
// Cap the hint even for a long string of invalid declarations.
func cssDeclStorage(vals []cssValue) []cssDecl {
	n := 0
	for i := 1; i < len(vals) && n < 32; i++ {
		if vals[i].block == '{' {
			break
		}
		if vals[i].isToken(tkColon) && vals[i-1].isToken(tkIdent) {
			n += max(1, len(cssBlockExpansion(vals[i-1].tok.value)))
		}
	}
	if n < 2 {
		return nil
	}
	return make([]cssDecl, 0, min(n, 32))
}

func (bc *cssBuildCtx) buildStyleRule(raw *cssRawRule, parent *cssRule, depth int, nested bool) *cssRule {
	if !raw.hasBody {
		return nil
	}
	prelude := cssTrimWS(raw.prelude)
	sl, ok := cssParseSelectorList(prelude, nested)
	if !ok {
		return nil
	}
	// A style rule and its declaration block own each other.
	pair := new(struct {
		rule  cssRule
		block cssDeclBlock
	})
	r := &pair.rule
	*r = cssRule{kind: cssRuleStyle, parent: parent, sheet: bc.sheet, sel: sl, selText: sl.String(), decls: &pair.block}
	if nested && parent != nil && parent.inStyleNesting() {
		r.selText = sl.nestedString()
	}
	pair.block = cssDeclBlock{rule: r, decls: cssDeclStorage(raw.srcBody)}
	// The declarations before the first nested rule are the rule's own;
	// each run after a nested rule is a CSSNestedDeclarations rule, which
	// the cascade orders after that rule (an invalid rule ends no run).
	decls := r.decls
	var nd *cssRule
	for d, rr := range cssParseBlock(raw.srcBody, true) {
		if rr == nil {
			if decls == nil {
				nd = &cssRule{kind: cssRuleNestedDecls, parent: r, sheet: bc.sheet}
				nd.decls = &cssDeclBlock{rule: nd}
				r.children = append(r.children, nd)
				decls = nd.decls
			}
			cssBlockAppendRaw(decls, d)
			continue
		}
		child := bc.buildRule(rr, r, depth+1, false)
		if child == nil {
			continue
		}
		if !cssAllowedChild(r, child.kind) {
			continue
		}
		r.children = append(r.children, child)
		decls = nil
	}
	if nd != nil {
		// an empty nested declarations rule is not kept
		out := r.children[:0]
		for _, ch := range r.children {
			if ch.kind != cssRuleNestedDecls || len(ch.decls.decls) > 0 {
				out = append(out, ch)
			}
		}
		r.children = out
	}
	return r
}

// buildNestedContents fills a group rule nested in a style rule: runs of
// declarations become CSSNestedDeclarations rules.
func (bc *cssBuildCtx) buildNestedContents(r *cssRule, body []cssValue, depth int) {
	var cur *cssRule
	kind := cssRuleNestedDecls
	if r.inFunction() {
		kind = cssRuleFunctionDecls
	}
	for d, rr := range cssParseBlock(body, true) {
		if rr == nil {
			if cur == nil {
				cur = &cssRule{kind: kind, parent: r, sheet: bc.sheet}
				cur.decls = &cssDeclBlock{rule: cur}
				r.children = append(r.children, cur)
			}
			cssBlockAppendRaw(cur.decls, d)
			continue
		}
		cur = nil
		child := bc.buildRule(rr, r, depth+1, false)
		if child == nil || !cssAllowedChild(r, child.kind) {
			continue
		}
		r.children = append(r.children, child)
	}
	// an empty nested declarations block isn't kept
	out := r.children[:0]
	for _, ch := range r.children {
		if ch.kind == kind && len(ch.decls.decls) == 0 {
			continue
		}
		out = append(out, ch)
	}
	r.children = out
}

// cssAllowedChild reports whether a rule of kind k is kept in parent (a
// group or style rule), as Blink's parser keeps it:
//   - in a style rule, and in the group rules in one, the nested group rules
//     and declarations;
//   - in an @scope rule in a style rule, the same and @layer statements;
//   - in any other @scope rule, declarations and rules of every kind but
//     @import and @namespace;
//   - in other group rules, rules of every kind but @import and @namespace.
func cssAllowedChild(parent *cssRule, k cssRuleKind) bool {
	switch k {
	case cssRuleImport, cssRuleNamespace:
		return false
	case cssRuleNestedDecls:
		return parent.kind == cssRuleScope || parent.inStyleNesting()
	}
	if parent.inFunction() {
		return k == cssRuleMedia || k == cssRuleSupports || k == cssRuleContainer
	}
	inStyle := parent.inStyleNesting()
	if !inStyle && (parent.kind != cssRuleScope || parent.parent == nil || !parent.parent.inStyleNesting()) {
		return true
	}
	switch k {
	case cssRuleStyle, cssRuleMedia, cssRuleSupports, cssRuleContainer, cssRuleLayerBlock, cssRuleScope,
		cssRuleStartingStyle, cssRuleViewTransition:
		return true
	case cssRuleLayerStatement:
		return !inStyle
	}
	return false
}

func (bc *cssBuildCtx) declBlock(vals []cssValue, owner *cssRule, descriptors bool) *cssDeclBlock {
	b := &cssDeclBlock{rule: owner, descriptors: descriptors}
	for d := range cssParseBlock(vals, false) {
		cssBlockAppendRaw(b, d)
	}
	return b
}

func (bc *cssBuildCtx) descriptorBlock(vals []cssValue, owner *cssRule) *cssDeclBlock {
	b := &cssDeclBlock{rule: owner, descriptors: true}
	for d := range cssParseBlock(vals, false) {
		if b.isFace() {
			cssBlockSet(b, d.name, d.value, d.important, true)
			continue
		}
		v := strings.TrimSpace(cssSerializeValues(d.value))
		if v == "" {
			continue
		}
		if i := b.find(d.name); i >= 0 {
			b.decls = append(b.decls[:i], b.decls[i+1:]...)
		}
		b.decls = append(b.decls, cssDecl{name: d.name, value: v, important: d.important})
	}
	return b
}

func (s *cssSheet) baseURL() *url.URL {
	if s.base != nil {
		return s.base
	}
	if s.ownerRule != nil && s.ownerRule.sheet != nil {
		return s.ownerRule.sheet.baseURL()
	}
	if s.c != nil {
		if s.ownerNode != nil {
			return s.c.baseURLFor(s.ownerNode)
		}
		return s.c.baseURL()
	}
	return nil
}

// baseURLFor is the document base URL of a node's document.
func (c *Context) baseURLFor(n *html.Node) *url.URL {
	return c.baseURL()
}

// ---------------------------------------------------------------------------
// Serialization

func (r *cssRule) cssText() string {
	switch r.kind {
	case cssRuleStyle:
		parts := []string{}
		if t := r.decls.cssText(); t != "" {
			parts = append(parts, t)
		}
		for _, ch := range r.children {
			parts = append(parts, ch.cssText())
		}
		if len(parts) == 0 {
			return r.selText + " { }"
		}
		return r.selText + " { " + strings.Join(parts, " ") + " }"
	case cssRuleNestedDecls, cssRuleFunctionDecls:
		return r.decls.cssText()
	case cssRuleFunction:
		head := "@function " + r.fn.text(r.name) + " { "
		for _, ch := range r.children {
			head += ch.cssText() + " "
		}
		return head + "}"
	case cssRuleMedia:
		return cssGroupText("@media "+r.media.text()+" ", r.children)
	case cssRuleSupports:
		return cssGroupText("@supports "+r.condition+" ", r.children)
	case cssRuleContainer:
		return cssGroupText("@container "+cssRoundNumbers(r.condition)+" ", r.children)
	case cssRuleLayerBlock:
		if r.name == "" {
			return cssGroupText("@layer ", r.children)
		}
		return cssGroupText("@layer "+r.name+" ", r.children)
	case cssRuleLayerStatement:
		return "@layer " + strings.Join(r.layerNames, ", ") + ";"
	case cssRuleScope:
		head := "@scope "
		if r.scopeStartText != "" {
			head += "(" + r.scopeStartText + ") "
		}
		if r.scopeEndText != "" {
			head += "to (" + r.scopeEndText + ") "
		}
		return cssGroupText(head, r.children)
	case cssRuleStartingStyle:
		return cssGroupText("@starting-style ", r.children)
	case cssRuleFontFace:
		return cssDescriptorText("@font-face", r.decls)
	case cssRulePage:
		if r.prelude != "" {
			return cssDescriptorText("@page "+r.prelude, r.decls)
		}
		return cssDescriptorText("@page", r.decls)
	case cssRuleCounterStyle:
		return cssDescriptorText("@counter-style "+cssEscapeIdent(r.name), r.decls)
	case cssRuleProperty:
		return cssDescriptorText("@property "+r.name, r.decls)
	case cssRuleFontFeatureValues:
		return r.featureText()
	case cssRuleFontPaletteValues:
		return cssDescriptorText("@font-palette-values "+r.prelude, r.decls)
	case cssRuleViewTransition:
		return cssDescriptorText("@view-transition", r.decls)
	case cssRulePositionTry:
		return cssDescriptorText("@position-try "+r.prelude, r.decls)
	case cssRuleKeyframes:
		var sb strings.Builder
		sb.WriteString("@" + r.prelude + " " + cssKeyframesName(r.name) + " {\n")
		for _, ch := range r.children {
			sb.WriteString("  " + ch.cssText() + "\n")
		}
		sb.WriteString("}")
		return sb.String()
	case cssRuleKeyframe:
		t := r.decls.cssText()
		if t == "" {
			return cssRoundNumbers(r.name) + " { }"
		}
		return cssRoundNumbers(r.name) + " { " + t + " }"
	case cssRuleImport:
		s := "@import url(" + cssQuoteString(r.href) + ")"
		if r.hasLayer {
			if r.importLayer != "" {
				s += " layer(" + r.importLayer + ")"
			} else {
				s += " layer"
			}
		}
		if r.supportsText != "" {
			s += " supports(" + r.supportsText + ")"
		}
		if m := r.media.text(); m != "" {
			s += " " + m
		}
		return s + ";"
	case cssRuleNamespace:
		if r.nsPrefix != "" {
			return "@namespace " + cssEscapeIdent(r.nsPrefix) + " url(" + cssQuoteString(r.href) + ");"
		}
		return "@namespace url(" + cssQuoteString(r.href) + ");"
	}
	return ""
}

func cssKeyframesName(name string) string {
	switch strings.ToLower(name) {
	case "none", "initial", "inherit", "unset", "default", "revert", "revert-layer":
		return cssQuoteString(name)
	}
	ok := name != ""
	for i, r := range name {
		if !cssIsNameChar(r) || i == 0 && cssIsDigit(r) {
			ok = false
		}
	}
	if !ok {
		return cssQuoteString(name)
	}
	return name
}

func cssGroupText(head string, children []*cssRule) string {
	var sb strings.Builder
	sb.WriteString(head)
	sb.WriteString("{\n")
	for _, ch := range children {
		sb.WriteString("  ")
		sb.WriteString(ch.cssText())
		sb.WriteString("\n")
	}
	sb.WriteString("}")
	return sb.String()
}

func cssDescriptorText(head string, b *cssDeclBlock) string {
	t := b.cssText()
	if t == "" {
		return head + " { }"
	}
	return head + " { " + t + " }"
}

// ---------------------------------------------------------------------------
// Parsing a single rule (insertRule)

// cssParseOneRule parses exactly one rule; nested is the parent rule (nil at
// the sheet level). It returns a DOMException name on failure.
func cssParseOneRule(sheet *cssSheet, text string, parent *cssRule, depth int) (*cssRule, string) {
	p := cssParser{t: cssTkz{s: cssPreprocess(text)}}
	first := p.next()
	for first.isWS() {
		first = p.next()
	}
	raw, ok := p.consumeRule(first, false)
	if !ok {
		return nil, "SyntaxError"
	}
	// Trailing whitespace and semicolons are tolerated.
	for v := p.next(); !v.isToken(tkEOF); v = p.next() {
		if !v.isWS() && !v.isToken(tkSemicolon) {
			return nil, "SyntaxError"
		}
	}
	inStyle := parent != nil && parent.inStyleNesting()
	if raw.at {
		switch raw.name {
		case "charset":
			return nil, "SyntaxError"
		case "import", "namespace":
			if parent != nil {
				return nil, "HierarchyRequestError"
			}
		case "font-face", "keyframes", "-webkit-keyframes", "page", "counter-style", "property", "font-feature-values":
			if inStyle {
				return nil, "HierarchyRequestError"
			}
		}
	}
	bc := &cssBuildCtx{sheet: sheet}
	r := bc.buildRule(&raw, parent, depth, parent == nil)
	if r == nil {
		if raw.at && raw.name == "import" && parent == nil {
			return nil, "SyntaxError"
		}
		return nil, "SyntaxError"
	}
	if parent != nil && !cssAllowedChild(parent, r.kind) {
		return nil, "HierarchyRequestError"
	}
	return r, ""
}

// ruleDepth is the number of grouping rules around r (r included).
func (r *cssRule) depth() int {
	d := 0
	for p := r; p != nil; p = p.parent {
		d++
	}
	return d
}

// setSheet sets the parent style sheet of a rule tree.
func (r *cssRule) setSheet(s *cssSheet) {
	r.sheet = s
	for _, ch := range r.children {
		ch.setSheet(s)
	}
}

// ---------------------------------------------------------------------------
// Declaration blocks

// cssBlockAppendRaw adds a parsed declaration to a block (stylesheet or
// attribute parsing): invalid ones are dropped, a later one replaces an
// earlier one unless that is !important and it isn't.
func cssBlockAppendRaw(b *cssDeclBlock, d cssRawDecl) {
	cssBlockSet(b, d.name, d.value, d.important, true)
}

// cssBlockSet sets a property from component values. parsing is true while
// a whole block is parsed (an earlier !important declaration then wins over a
// later normal one). It reports whether the value was valid.
func cssBlockSet(b *cssDeclBlock, name string, vals []cssValue, important bool, parsing bool) bool {
	if b.isFace() {
		if name = cssFaceProperty(name); name == "" || important {
			return false
		}
		v, ok := cssFaceValue(name, vals)
		if ok {
			cssBlockPut(b, cssDecl{name: name, value: v}, parsing)
		}
		return ok
	}
	inFunction := b.rule != nil && b.rule.kind == cssRuleFunctionDecls
	if strings.HasPrefix(name, "--") || inFunction && strings.EqualFold(name, "result") {
		if cssHasSubstFn(vals) {
			if !cssSubstValid(vals, &b.elemDep) {
				return false
			}
			b.passesLate = b.passesLate || !cssOnlyEarly(vals)
		}
		v := cssCustomValueText(vals)
		if inFunction {
			name, important = strings.Replace(name, "RESULT", "result", 1), false
		}
		cssBlockPut(b, cssDecl{name: name, value: v, important: important}, parsing)
		return true
	}
	if inFunction {
		return false
	}
	if b.descriptors {
		v := strings.TrimSpace(cssSerializeValues(cssTrimWS(vals)))
		if v == "" {
			return false
		}
		cssBlockPut(b, cssDecl{name: name, value: v, important: important}, parsing)
		return true
	}
	alias := name
	name = cssCanonicalProperty(name)
	if name == "" || b.rule != nil && b.rule.kind == cssRulePositionTry && !cssPositionTryAllowed(name) {
		return false
	}
	if b.rule != nil && b.rule.kind == cssRuleKeyframe {
		// A keyframe cannot set the properties that define the animation.
		// Timing, composition and timeline are allowed.
		if parsing && important {
			return false
		}
		switch name {
		case "animation", "animation-name", "animation-duration", "animation-delay", "animation-iteration-count",
			"animation-direction", "animation-fill-mode", "animation-play-state", "animation-range", "animation-range-start", "animation-range-end":
			return false
		}
	}
	vals = cssSeparate(cssTrimWS(vals))
	if len(vals) == 0 {
		return false
	}
	if cssQuirkyProps[name] && (b.quirks || b.rule != nil && b.rule.sheet != nil && b.rule.sheet.quirks) {
		vals = cssQuirkyLengths(vals)
	}
	// CSS-wide keywords and var() are valid for any property
	if cssHasSubstFn(vals) {
		if !cssSubstValid(vals, &b.elemDep) {
			return false
		}
		var text string
		if cssOnlyLate(vals) {
			if !cssBlockSet(&cssDeclBlock{rule: b.rule, quirks: b.quirks}, name, cssLateSample(vals), important, true) {
				return false
			}
			text = strings.TrimSpace(cssSerializeValues(vals))
		} else {
			// The grammar of the property applies after substitution.
			// Preserve the original tokens, even an empty fallback.
			text = cssCustomValueText(vals)
		}
		if longs := cssBlockExpansion(name); longs != nil {
			pending := &cssPending{name: name, text: text}
			for _, l := range longs {
				cssBlockPut(b, cssDecl{name: l, important: important, pending: pending}, parsing)
			}
			return true
		}
		cssBlockPut(b, cssDecl{name: name, value: text, important: important}, parsing)
		return true
	}
	if len(vals) == 1 && vals[0].isToken(tkIdent) && cssIsWideKeyword(vals[0].tok.value) {
		kw := strings.ToLower(vals[0].tok.value)
		if longs := cssBlockExpansion(name); longs != nil {
			for _, l := range longs {
				cssBlockPut(b, cssDecl{name: l, value: kw, important: important}, parsing)
			}
			return true
		}
		cssBlockPut(b, cssDecl{name: name, value: kw, important: important}, parsing)
		return true
	}
	if longs := cssBlockExpansion(name); longs != nil {
		parts, ok := cssExpandShorthand(name, vals)
		if !ok {
			return false
		}
		for i, l := range longs {
			cssBlockPut(b, cssDecl{name: l, value: parts[i], important: important}, parsing)
		}
		return true
	}
	if !cssMaskKeywords(alias, vals) {
		return false
	}
	v, ok := cssNormalizeValue(name, vals)
	if !ok {
		return false
	}
	// A shorthand kept whole is valid only if it expands: one scout cannot
	// read is dropped like an invalid declaration, keeping what came before
	// it (a fallback). One that stands for a single longhand is stored as
	// that longhand, as Chrome does (-webkit-column-break-inside: avoid
	// is break-inside: avoid).
	if subs := cssWholeShorthands[name]; subs != nil && !cssShorthandFromTokens(name) {
		exp, ok := cssExpandWholeText(name, v)
		if !ok {
			return false
		}
		if len(subs) == 1 && len(exp) == 1 {
			cssBlockPut(b, cssDecl{name: exp[0][0], value: exp[0][1], important: important}, parsing)
			return true
		}
	}
	// a shorthand kept whole overrides the longhands set before it
	if subs := cssShorthandLonghands(name); subs != nil {
		for _, l := range subs {
			if i := b.find(l); i >= 0 && (!parsing || !b.decls[i].important || important) {
				b.decls = append(b.decls[:i], b.decls[i+1:]...)
			}
		}
	}
	cssBlockPut(b, cssDecl{name: name, value: v, important: important}, parsing)
	return true
}

func cssBlockPut(b *cssDeclBlock, d cssDecl, parsing bool) {
	b.touch()
	b.counts = b.counts || strings.HasPrefix(d.name, "counter-")
	if r := b.rule; r != nil && r.sheet != nil {
		s := r.sheet
		if d.animates() {
			if s.c != nil {
				s.c.cssState().animRules = true // css_anim.go
			} else {
				s.animRules = true
			}
		}
		if strings.HasPrefix(d.name, "transition") {
			if s.c != nil {
				s.c.cssState().transRules = true
			} else {
				s.transRules = true
			}
		}
	}
	if i := b.find(d.name); i >= 0 {
		if parsing && b.decls[i].important && !d.important {
			return
		}
		if parsing {
			// a later declaration moves to the end (it's the one that counts)
			b.decls = append(b.decls[:i], b.decls[i+1:]...)
			b.decls = append(b.decls, d)
			return
		}
		b.decls[i] = d
		return
	}
	b.decls = append(b.decls, d)
}

func cssIsWideKeyword(s string) bool {
	switch strings.ToLower(s) {
	case "initial", "inherit", "unset", "revert", "revert-layer":
		return true
	}
	return false
}

// cssCustomValueText serializes a custom property's value: as written, with
// surrounding whitespace trimmed.
func cssCustomValueText(vals []cssValue) string {
	return strings.TrimSpace(cssRawText(cssTrimWS(vals)))
}

// get returns a property's value as the CSSOM serializes it.
func (b *cssDeclBlock) get(name string) string {
	if b.isFace() {
		if i := b.find(name); i >= 0 {
			return b.decls[i].value
		}
		return ""
	}
	if strings.HasPrefix(name, "--") {
		if i := b.find(name); i >= 0 {
			return b.decls[i].value
		}
		return ""
	}
	if i := b.find(name); i >= 0 && (b.decls[i].pending != nil || cssWholeShorthands[name] != nil) {
		if b.decls[i].pending != nil {
			return ""
		}
		return b.decls[i].value // a shorthand kept whole
	}
	if longs := cssBlockExpansion(name); longs != nil {
		v, _, ok := b.shorthandValue(name, longs)
		if ok {
			return v
		}
		return ""
	}
	// a longhand: the last declaration of it, a shorthand kept whole
	// (font: inherit after font-size: 100%) included; "" while it waits
	// for var()
	if e, ok := b.lookup(name); ok && e.pending == nil {
		return e.value
	}
	return ""
}

func (b *cssDeclBlock) priority(name string) string {
	if i := b.find(name); i >= 0 {
		if b.decls[i].important {
			return "important"
		}
		return ""
	}
	if longs := cssBlockExpansion(name); longs != nil {
		_, imp, ok := b.shorthandValue(name, longs)
		if ok && imp {
			return "important"
		}
		return ""
	}
	if e, ok := b.lookup(name); ok && e.important {
		return "important"
	}
	return ""
}

// shorthandValue serializes an expanded shorthand from its longhands.
func (b *cssDeclBlock) shorthandValue(name string, longs []string) (string, bool, bool) {
	var small [4]string
	vals := small[:0]
	imp := false
	var pending *cssPending
	for i, l := range longs {
		k := b.find(l)
		if k < 0 {
			return "", false, false
		}
		d := b.decls[k]
		if i == 0 {
			imp = d.important
			if d.pending != nil {
				if d.pending.name != name {
					return "", false, false
				}
				pending = d.pending
			}
		} else if d.important != imp {
			return "", false, false
		}
		if !pending.equal(d.pending) {
			return "", false, false
		}
		vals = append(vals, d.value)
	}
	if pending != nil {
		return pending.text, imp, true
	}
	v, ok := cssCombineShorthand(name, vals)
	return v, imp, ok
}

func (b *cssDeclBlock) remove(name string) string {
	old := b.get(name)
	if b.isFace() {
		// (font-variant is one descriptor)
	} else if longs := cssBlockExpansion(name); longs != nil {
		for _, l := range longs {
			if i := b.find(l); i >= 0 {
				b.decls = append(b.decls[:i], b.decls[i+1:]...)
			}
		}
		b.touch()
		return old
	}
	if i := b.find(name); i >= 0 {
		b.decls = append(b.decls[:i], b.decls[i+1:]...)
		b.touch()
	}
	return old
}

// cssText serializes the block (CSSOM "serialize a CSS declaration block"),
// using expanded shorthands where all their longhands are present, as a
// script reads it: numbers rounded as Chrome serializes them.
func (b *cssDeclBlock) cssText() string { return b.serialize(true) }

// exactText is cssText with every digit of the numbers scout keeps.
func (b *cssDeclBlock) exactText() string { return b.serialize(false) }

func (b *cssDeclBlock) serialize(round bool) string {
	// Reserve the longhands' text once. Shorthands and rounding may
	// change its length.
	var out strings.Builder
	size := 0
	for _, d := range b.decls {
		size += len(d.name) + len(d.value) + 4 // ": ", ";" and a space
		if d.important {
			size += len(" !important")
		}
	}
	out.Grow(size)
	write := func(name, v string, important bool) {
		if out.Len() > 0 {
			out.WriteByte(' ')
		}
		out.WriteString(name)
		out.WriteString(": ")
		if round {
			v = cssExposedValue(name, v)
		}
		out.WriteString(v)
		if important {
			out.WriteString(" !important")
		}
		out.WriteByte(';')
	}
	done := map[string]bool{}
	for _, d := range b.decls {
		if done[d.name] {
			continue
		}
		if sh := cssExpandedShorthandOf(d.name); sh != "" && !b.descriptors {
			longs := cssBlockExpansion(sh)
			if v, imp, ok := b.shorthandValue(sh, longs); ok {
				write(sh, v, imp)
				for _, l := range longs {
					done[l] = true
				}
				continue
			}
			if d.pending != nil {
				// a longhand of a var() shorthand no longer whole
				continue
			}
		}
		write(d.name, d.value, d.important)
		done[d.name] = true
	}
	return out.String()
}

// setCSSText replaces all declarations.
func (b *cssDeclBlock) setCSSText(s string) {
	b.decls = nil
	b.touch()
	for _, d := range cssParseDeclList(s) {
		cssBlockSet(b, d.name, d.value, d.important, true)
	}
}

// names lists the block's properties in order (item(), length): its
// longhands, a shorthand kept whole (border-radius, flex, background...)
// standing for its longhands as in Chrome.
func (b *cssDeclBlock) names() []string {
	if b.isFace() {
		out := make([]string, len(b.decls))
		for i, d := range b.decls {
			out[i] = d.name
		}
		return out
	}
	ls := b.longhands()
	out := make([]string, len(ls))
	for i, d := range ls {
		out[i] = d.name
	}
	return out
}

// cssParseInlineStyle parses a style attribute into a block.
func cssParseInlineStyle(s string, quirks bool) *cssDeclBlock {
	b := &cssDeclBlock{quirks: quirks}
	for _, d := range cssParseDeclList(s) {
		cssBlockSet(b, d.name, d.value, d.important, true)
	}
	return b
}

// cssQuirkyProps are the properties with the unitless length quirk.
var cssQuirkyProps = map[string]bool{
	"background-position": true, "border-spacing": true, "border-top-width": true, "border-right-width": true,
	"border-bottom-width": true, "border-left-width": true, "border-width": true, "border-top": true,
	"border-right": true, "border-bottom": true, "border-left": true, "border": true, "bottom": true,
	"clip": true, "font-size": true, "height": true, "left": true, "letter-spacing": true, "margin": true,
	"margin-top": true, "margin-right": true, "margin-bottom": true, "margin-left": true, "max-height": true,
	"max-width": true, "min-height": true, "min-width": true, "padding": true, "padding-top": true,
	"padding-right": true, "padding-bottom": true, "padding-left": true, "right": true, "text-indent": true,
	"top": true, "vertical-align": true, "width": true, "word-spacing": true,
	"background-position-x": true, "background-position-y": true,
}

// cssQuirkyLengths makes the numbers of a value px lengths (not inside
// functions other than rect()).
func cssQuirkyLengths(vals []cssValue) []cssValue {
	out := make([]cssValue, len(vals))
	copy(out, vals)
	for i := range out {
		v := &out[i]
		switch {
		case v.isToken(tkNumber) && v.tok.num != 0:
			v.tok = cssTk{typ: tkDimension, num: v.tok.num, isInt: v.tok.isInt, repr: v.tok.repr, value: "px"}
		case v.fn && strings.EqualFold(v.tok.value, "rect"):
			v.children = cssQuirkyLengths(v.children)
		}
	}
	return out
}

// cssQuirksMode reports whether n's document is in quirks mode (as
// document.compatMode reports it).
func (c *Context) cssQuirksMode(n *html.Node) bool {
	if n == nil {
		return false
	}
	d := c.ownerDocument(n)
	if d == nil || c.xmlDocs.get(d) {
		return false
	}
	for ch := d.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type == html.DoctypeNode {
			return false
		}
	}
	return true
}
