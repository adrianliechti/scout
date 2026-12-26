package browser

// The cascade: style sheets of each tree scope are flattened into indexed
// rule lists, matched against elements, and the winning declaration of each
// property is found by origin, importance, tree context, element-attached
// styles, layers, specificity and order.

import (
	"cmp"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"weak"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/adblock"
	"github.com/adrianliechti/scout/js"
)

// cssState is a context's style state.
type cssState struct {
	version int       // bumped on any change to sheets, rules or declarations
	ua      *cssScope // user agent sheet with element hiding rules (blocker.go)
	hiding  *adblock.Elements

	// <style>/<link> element -> its current sheet
	elemSheets map[*html.Node]*cssSheet
	// what the texts of the sheets parse to (css_contents.go)
	contents     map[cssContentsKey]weak.Pointer[cssContents]
	contentsMax  int
	links        map[*html.Node]*cssLinkState
	moduleSheets map[*scriptFetch]*cssSheet
	// document or shadow root -> adopted sheets
	adopted    nodeMap[[]*cssSheet]
	adoptedArr nodeMap[*js.Object]

	sheetObjs  js.ObjectMap[*cssSheet]
	ruleObjs   js.ObjectMap[*cssRule]
	listObjs   nodeMap[*js.Object] // StyleSheetList per root
	mediaObjs  js.ObjectMap[*cssMediaList]
	ruleLists  js.ObjectMap[*cssRuleList]
	sheetLists js.ObjectMap[*cssStyleSheetList]
	inlineObjs nodeMap[*js.Object]

	// cascade cache
	cacheKey cssCacheKey
	scopes   map[*html.Node]*cssScope
	// compiled scopes by their sheets: roots with the same sheets share
	// one (cssScopeFor)
	compiled     map[string]*cssScope                    // the compiled rules by cssScopeKey
	scopesMax    int                                     // (cssForgetScopes)
	styles       map[*html.Node]*cssElemStyle            // element styles
	blooms       map[*html.Node]*cssBloomEntry           // ancestor filters (css_match.go)
	pseudoStyles map[*html.Node]map[string]*cssElemStyle // by element, then pseudo-element
	// styles dropped by DOM mutations and element state changes, which
	// cssStyleOf reuses while their inputs hold (reuseStyle)
	staleStyles map[*html.Node]*cssElemStyle
	stalePseudo map[*html.Node]map[string]*cssElemStyle
	// new styles that give children the same values as the dropped style
	// they replace (cssStandIn), so the children keep their styles
	standIns map[*cssElemStyle]cssStandIn
	// elements whose dropped styles still have their matched rules: only
	// what they inherit may have changed (cssInvalidator.dropInherited)
	matchKept map[*html.Node]bool
	// the attributes attr() read, and whether sibling-index() or
	// sibling-count() was computed
	attrReads map[string]bool
	attrUses  uint64 // increases on each substitution derived from attr()
	// Each of the first 32 missing inherited custom property names
	// gets one bit in cssElemStyle.missing for this document.
	missingCustom map[string]uint32
	siblingReads  bool
	passesLate    bool // a style has a block that does (cssDeclBlock.passesLate)
	substCustom   bool // replacing the functions of a custom property
	substDepth    int  // substitutions that start a fresh token sequence
	randomSeed    uint64
	randomCalls   int  // the calls of random() in the value being computed
	rematch       bool // they are matched again nevertheless: other query containers
	// styles that other rules dropped before they were computed again:
	// no computed value is reusable, but a transition starts from them
	// (the before-change style, CSS Transitions 1 §3)
	befores     map[*html.Node]*cssElemStyle
	matches     map[cssMatchKey][]cssMatched // shared immutable rule lists (keepMatches)
	share       map[cssShareKey]*cssVals     // shared computed values (cssShare)
	inline      nodeMap[*cssInlineCache]
	inlineRules map[cssInlineKey]*cssInlineCache
	hints       nodeMap[*cssInlineCache]         // presentational hints (css_hints.go)
	shorthands  map[string]cssShorthandExpansion // last substituted value of each shorthand
	hintBlocks  map[string]*cssDeclBlock         // hint blocks by text
	quirkBlocks map[string]*cssDeclBlock
	// style invalidation (css_invalidate.go)
	accounted  int  // the mutationVersion the cached styles reflect
	dropAll    bool // a mutation dropped every style
	stale      bool // the sheets of a scope may have changed (cssScope.stale)
	looked     int  // what the walks for changed rules looked at since the last validation (css_invalidate_rules.go)
	resets     int  // changes that no compiled rule or computed value outlives (cssChanged)
	validMut   int  // mutationVersion at the last validation
	formState  bool // a compiled selector reads form state (formStateChanged)
	fontUnits  bool // font metrics changed since styles were last read
	layoutSize int  // elements in the last layout (layout.go)
	pinned     bool // validated for a layout pass (layout.go)
	// while pinned: the elements that match the start of an @scope, of an
	// element and its ancestors, the nearest first (cssStartRoots)
	startRoots map[cssScopeRootsKey][]*html.Node
	// the elements whose styles were dropped since the last layout began
	// (all: every one may have), which a layout update styles again (lyUpdate)
	dropped    []*html.Node
	droppedAll bool
	// subtrees that were dropped whole and had nothing computed in them
	// since: dropping them again finds nothing (cssInvalidator.drop)
	cleared map[*html.Node]struct{}
	candBuf []int
	// the form controls whose state changed since the last validation
	// (formAll: too many) (css_invalidate_form.go)
	formChanged []*html.Node
	formAll     bool
	// Custom elements that changed their :defined state since validation.
	definedChanged []*html.Node
	definitions    uint64

	ruleSeq    int
	registered map[string]*cssRegProp
	delays     int      // load-event delays held by style sheet loads
	inflight   int      // style sheet downloads not applied yet (css_link.go)
	waiting    []func() // for the sheets that block scripts (cssWhenUnblocked)
	anim       *cssAnimState
	animRules  bool     // a sheet or style attribute declares animations
	transRules bool     // a sheet or style attribute declares transitions (css_anim.go)
	animDirty  cssDirty // for cssAnimUpdate
	transDirty cssDirty // for cssTransFlush
	imports    []*cssImportFetch
	cq         cssCQ // container queries (css_container.go)
	// the page's color schemes (css_scheme.go), known until a <meta>
	// changes
	metaScheme string
	metaKnown  bool
}

type cssStyleKey struct {
	n      *html.Node
	pseudo string
}

type cssInlineKey struct {
	text   string
	quirks bool
}

type cssInlineCache struct {
	text  string
	block *cssDeclBlock
}

type cssCacheKey struct {
	css                          int
	focused, hovered, pressed, t *html.Node
	shown                        focusLook
	form, elems, definitions     uint64
	designMode                   string
	vw, vh                       float64
	pageScheme                   string // <meta name=color-scheme>
}

func (c *Context) cssState() *cssState {
	if c.css == nil {
		c.css = &cssState{
			elemSheets: map[*html.Node]*cssSheet{},
			links:      map[*html.Node]*cssLinkState{},
		}
		if c.page != nil && c.page.b != nil && c.page.b.opts.ContentBlocker != nil {
			c.page.b.opts.ContentBlocker.styles(c.css, c.siteURL())
		}
	}
	return c.css
}

// cssChanged invalidates the cascade after a change that any rule or
// computed value may depend on: a declaration changed in place, a property
// registered, another color scheme...
func (c *Context) cssChanged() {
	c.cssState().resets++
	c.cssSheetsMoved()
}

// cssSheetsMoved notes that sheets came, went or changed: what depends on
// any of them follows (fonts, animations, the layout).
func (c *Context) cssSheetsMoved() {
	st := c.cssState()
	st.version++
	st.matches, st.share = nil, nil // release rules of sheets that have gone
	c.layoutCache = nil
	c.cssAnimSchedule()
}

// cssSheetChanged invalidates the trees s styles after its rules changed,
// or after it came, went, or was enabled or disabled. Other rules match,
// but the declarations of the rules that stay are the same: elements for
// which the same ones match keep their computed values.
func (c *Context) cssSheetChanged(s *cssSheet) {
	st := c.cssState()
	c.cssSheetsMoved()
	s.rev++
	for s.ownerRule != nil && s.ownerRule.sheet != nil {
		s = s.ownerRule.sheet // (@import)
		s.rev++
	}
	var owner *html.Node
	if s.ownerNode != nil {
		owner = rootOf(s.ownerNode)
		c.cssTreeChanged(owner)
	}
	for root, sc := range st.scopes {
		if root != owner && slices.Contains(sc.sheets, s) {
			c.cssTreeChanged(root)
		}
	}
}

// cssTreeChanged notes that the sheets of a tree (a document's or a shadow
// root's) may have changed. Before a style is read again, those that they
// decide otherwise are dropped (cssSheetsChanged).
func (c *Context) cssTreeChanged(root *html.Node) {
	st := c.cssState()
	if sc := st.scopes[root]; sc != nil {
		sc.stale, st.stale = true, true
		return
	}
	c.cssTreeDropped(root) // (no style knows its rules)
}

// cssTreeDropped drops the styles that the sheets of a tree may decide. A
// shadow root's style its tree, its host and the host's children
// (::slotted).
func (c *Context) cssTreeDropped(root *html.Node) {
	st := c.cssState()
	if st.dropAll || st.accounted != c.mutationVersion {
		return // every style is dropped already
	}
	if host := c.shadowHosts.get(root); host != nil {
		c.cssDropTree(host)
	} else {
		st.dropAll = true
	}
}

// ---------------------------------------------------------------------------
// User-agent style sheet

const cssUASheetText = `
html, address, blockquote, body, center, dialog, div, figure, figcaption, footer, form, header, hr, legend,
listing, main, p, plaintext, pre, search, xmp, details, summary, article, aside, h1, h2, h3, h4, h5, h6, hgroup,
nav, section, dir, dd, dl, dt, menu, ol, ul, fieldset, optgroup, option, frameset, frame { display: block; }
area, base, basefont, datalist, head, link, meta, noembed, noframes, param, rp, script, style, template, title { display: none; }
[hidden]:not([hidden=until-found i]) { display: none; }
[hidden=until-found i] { content-visibility: hidden; }
input[type=hidden i] { display: none !important; }
audio:not([controls]) { display: none; }
dialog:not([open]) { display: none; }
[popover]:not(:popover-open):not(dialog[open]) { display: none; }
dialog:popover-open { display: block; }
li { display: list-item; text-align: match-parent; }
[contenteditable=""], [contenteditable=true i], [contenteditable=plaintext-only i] { -webkit-user-modify: read-write; overflow-wrap: break-word; line-break: after-white-space; }
[contenteditable=plaintext-only i] { -webkit-user-modify: read-write-plaintext-only; white-space-collapse: preserve !important; }
[contenteditable=false i] { -webkit-user-modify: read-only; }
table { display: table; box-sizing: border-box; border-spacing: 2px; border-collapse: separate; text-indent: initial; }
thead, tbody, tfoot, tr { border-color: inherit; }
caption { display: table-caption; text-align: -webkit-center; }
colgroup { display: table-column-group; }
col { display: table-column; }
thead { display: table-header-group; vertical-align: middle; }
tbody { display: table-row-group; vertical-align: middle; }
table > tr { vertical-align: middle; }
tfoot { display: table-footer-group; vertical-align: middle; }
tr { display: table-row; vertical-align: inherit; }
td, th { display: table-cell; vertical-align: inherit; padding: 1px; }
th { font-weight: bold; text-align: -internal-center; }
input, select, button, textarea, meter, progress, marquee, keygen { display: inline-block; }
ruby { display: ruby; text-indent: 0; }
rt { line-height: normal; text-emphasis: none; text-indent: 0; }
ruby > rt { display: ruby-text; font-size: 50%; text-align: start; }
details > summary:first-of-type { display: list-item; counter-increment: list-item 0; list-style: inside disclosure-closed; }
details[open] > summary:first-of-type { list-style-type: disclosure-open; }
::marker { unicode-bidi: isolate; font-variant-numeric: tabular-nums; text-transform: none; text-indent: 0 !important; }
slot { display: contents; }
body { margin: 8px; }
p, blockquote, figure, dl, ul, ol, menu, dir, pre, xmp, listing, plaintext { margin-block: 1em; }
blockquote, figure { margin-inline: 40px; }
dd { margin-inline-start: 40px; }
ul, ol, menu, dir { padding-inline-start: 40px; }
ol { list-style-type: decimal; }
:is(ul, ol, menu, dir) :is(ul, menu, dir) { list-style-type: circle; }
:is(ul, ol, menu, dir) :is(ul, ol, menu, dir) :is(ul, menu, dir) { list-style-type: square; }
:is(dl, ul, ol, menu, dir) :is(dl, ul, ol, menu, dir) { margin-block: 0; }
h1 { font-size: 2em; margin-block: 0.67em; font-weight: bold; }
h2 { font-size: 1.5em; margin-block: 0.83em; font-weight: bold; }
h3 { font-size: 1.17em; margin-block: 1em; font-weight: bold; }
h4 { margin-block: 1.33em; font-weight: bold; }
h5 { font-size: 0.83em; margin-block: 1.67em; font-weight: bold; }
h6 { font-size: 0.67em; margin-block: 2.33em; font-weight: bold; }
b, strong { font-weight: bolder; }
i, cite, em, var, dfn, address { font-style: italic; }
pre, xmp, listing, plaintext, code, kbd, samp, tt { font-family: monospace; }
pre, xmp, listing, plaintext { white-space: pre; }
textarea { white-space: pre-wrap; overflow: auto; }
small { font-size: smaller; }
big { font-size: larger; }
sub { vertical-align: sub; font-size: smaller; }
sup { vertical-align: super; font-size: smaller; }
center { text-align: -webkit-center; }
u, ins { text-decoration: underline; }
abbr[title], acronym[title] { text-decoration: underline dotted; }
nobr { white-space: nowrap; }
label { cursor: default; }
video { object-fit: contain; }
marquee { inline-size: -webkit-fill-available; overflow: hidden !important; white-space: nowrap !important; text-align: initial; }
s, strike, del { text-decoration: line-through; }
mark { background-color: Mark; color: MarkText; }
a:any-link { color: LinkText; text-decoration: underline; cursor: pointer; }
hr { color: gray; border-style: inset; border-width: 1px; margin-block: 0.5em; margin-inline: auto; overflow: hidden; }
fieldset { margin-inline: 2px; border: 2px groove ThreeDFace; padding-block: 0.35em 0.625em; padding-inline: 0.75em; min-inline-size: min-content; }
legend { padding-inline: 2px; }
iframe { border: 2px inset; }
img, video, canvas, iframe, embed, object, select { overflow: clip; overflow-clip-margin: content-box; }
iframe, embed, object { overflow: clip !important; overflow-clip-margin: content-box !important; }
input:not([type="image" i], [type="range" i], [type="checkbox" i], [type="radio" i]) { overflow: clip !important; overflow-clip-margin: 0px !important; }
option { padding-block: 0 1px; padding-inline: 2px; white-space: nowrap; font-weight: normal; min-block-size: 1.2em; }
optgroup { font-weight: bolder; }
select option { min-block-size: 24px; }
select optgroup, select hr { white-space: normal; }
select:is([multiple], [size]:not([size="0"], [size="1"], [size=""])) :is(option, optgroup) { line-height: initial !important; min-block-size: 1.2em; white-space: nowrap; }
select:is([multiple], [size]:not([size="0"], [size="1"], [size=""])) optgroup { min-block-size: 0; }
select:is([multiple], [size]:not([size="0"], [size="1"], [size=""])) optgroup option { padding-inline-start: 20px; }
optgroup::before { content: attr(label); display: block; min-block-size: 1.2em; padding-block: 0 1px; padding-inline: 2px; }
select:is([multiple], [size]:not([size="0"], [size="1"], [size=""])) hr { white-space: nowrap; border: none; margin: 0.5em 0 0; }
select:is([multiple], [size]:not([size="0"], [size="1"], [size=""])) option:disabled { color: light-dark(rgb(128, 128, 128), rgb(170, 170, 170)); }
img:is([sizes="auto" i], [sizes^="auto," i]) { contain: size !important; contain-intrinsic-size: 300px 150px; }
dialog { position: absolute; inset-inline: 0; margin: auto; border: solid; padding: 1em; background-color: Canvas; color: CanvasText; width: fit-content; height: fit-content; }
/* Fullscreen elements occupy the viewport independently of their ancestors. */
:not(:root):fullscreen {
	position: fixed !important; inset: 0 !important; margin: 0 !important; box-sizing: border-box !important;
	width: 100% !important; height: 100% !important; min-width: 0 !important; min-height: 0 !important;
	max-width: none !important; max-height: none !important; transform: none !important; object-fit: contain;
}
iframe:fullscreen { border: none !important; padding: 0 !important; }
:not(:root):fullscreen::backdrop { position: fixed; inset: 0; background: black; }
dialog:modal { position: fixed; overflow: auto; inset-block: 0; max-width: calc(100% - 6px - 2em); max-height: calc(100% - 6px - 2em); }
dialog:modal::backdrop { position: fixed; inset: 0; background-color: rgba(0, 0, 0, 0.1); }
[popover]:popover-open::backdrop { position: fixed; inset: 0; pointer-events: none !important; background-color: transparent !important; }
[popover] { position: fixed; inset: 0; width: fit-content; height: fit-content; margin: auto; border: solid; padding: 0.25em; overflow: auto; color: CanvasText; background-color: Canvas; }
:focus-visible { outline: auto 1px -webkit-focus-ring-color; }
a:any-link:focus-visible { outline-offset: 1px; }
input:is([type="checkbox" i], [type="radio" i]):focus-visible { outline-offset: 2px; }
html:focus-visible, body:focus-visible, dialog:modal:focus-visible { outline: none; }
q::before { content: open-quote; }
q::after { content: close-quote; }
bdi, output { unicode-bidi: isolate; }
bdo, bdo[dir] { unicode-bidi: isolate-override; }
[dir] { unicode-bidi: isolate; }
[dir="rtl" i] { direction: rtl; }
[dir="ltr" i] { direction: ltr; }
[dir="auto" i]:dir(ltr), bdi:not([dir]):dir(ltr), input[type="tel" i]:not([dir]):dir(ltr) { direction: ltr; }
[dir="auto" i]:dir(rtl), bdi:not([dir]):dir(rtl) { direction: rtl; }
address, article, aside, blockquote, caption, center, col, colgroup, dd, dir, div, dl, dt, figcaption, figure, footer, form, h1, h2, h3, h4, h5, h6, header, hgroup, hr, legend, li, listing, main, menu, nav, ol, p, plaintext, pre, search, section, summary, table, tbody, td, tfoot, th, thead, tr, ul, xmp { unicode-bidi: isolate; }
textarea[dir="auto" i], pre[dir="auto" i] { unicode-bidi: plaintext; }
button { text-align: center; }
input, textarea, select, button { margin: 0em; font: -webkit-small-control; color: FieldText; letter-spacing: normal; word-spacing: normal; line-height: normal; text-transform: none; text-indent: 0; text-shadow: none; text-align: start; appearance: auto; }
input { padding-block: 1px; padding-inline: 2px; background-color: Field; border: 2px inset light-dark(rgb(118, 118, 118), rgb(133, 133, 133)); cursor: text; }
input[type=search i] { box-sizing: border-box; }
input::placeholder, textarea::placeholder { color: #757575; }
input[type=date i], input[type=time i], input[type=datetime-local i], input[type=month i], input[type=week i] { font-family: monospace; padding-block: 0; padding-inline: 1px 0; cursor: default; }
input[type=hidden i], input[type=file i], input[type=image i] { appearance: none; padding: 0; background-color: transparent; border: none; cursor: default; }
input[type=file i] { align-items: baseline; white-space: pre; text-align: start !important; text-overflow: ellipsis !important; }
input[type=file i]::file-selector-button { display: inline-block; font: -webkit-small-control; font-size: inherit; color: ButtonText; letter-spacing: normal; word-spacing: normal; line-height: normal; text-transform: none; text-indent: 0; text-shadow: none; text-align: center; white-space: nowrap; appearance: auto; user-select: none; cursor: default; margin-inline-end: 4px; padding-block: 1px; padding-inline: 6px; border: 2px outset ButtonBorder; background-color: ButtonFace; box-sizing: border-box; overflow: clip; }
input[type=image i] { cursor: pointer; }
input[type=image i] { overflow: clip; overflow-clip-margin: content-box; }
input::-webkit-inner-spin-button { appearance: auto; display: inline-block; cursor: default; flex: none; align-self: stretch; opacity: 0; pointer-events: none; }
input:not(:disabled, [readonly]):is(:focus, :hover)::-webkit-inner-spin-button { opacity: 1; pointer-events: auto; }
input[type=search i]::-webkit-search-cancel-button { appearance: auto; display: block; cursor: default; flex: none; margin-inline: 1px 3px; opacity: 0; pointer-events: none; user-select: none; }
input[type=search i]:not(:disabled, [readonly]):is(:focus, :hover)::-webkit-search-cancel-button { opacity: 1; pointer-events: auto; }
input::-webkit-calendar-picker-indicator { display: list-item; list-style: inside disclosure-open; counter-increment: list-item 0; inline-size: 0.66em; block-size: 1em; padding-block: 0.17em; padding-inline: 0.34em; box-sizing: content-box; opacity: 0; cursor: default; pointer-events: none; flex: none; color: FieldText; }
input:not(:disabled, [readonly]):is(:focus, :hover)::-webkit-calendar-picker-indicator { opacity: 1; pointer-events: auto; }
input:is([type=date i], [type=datetime-local i], [type=month i], [type=week i], [type=time i])::-webkit-calendar-picker-indicator { display: inline-block; opacity: 1; pointer-events: auto; block-size: 1em; inline-size: 1em; padding: 2px; }
input[type=time i]::-webkit-calendar-picker-indicator { block-size: 1.05em; inline-size: 1.05em; padding: 3px; margin-inline-start: 8px; }
input:is([type=date i], [type=datetime-local i], [type=month i], [type=week i], [type=time i]):is(:disabled, [readonly])::-webkit-calendar-picker-indicator { visibility: hidden; }
input::-webkit-datetime-edit-fields-wrapper { padding: 1px 0; }
input::-webkit-datetime-edit-year-field, input::-webkit-datetime-edit-month-field, input::-webkit-datetime-edit-week-field, input::-webkit-datetime-edit-day-field, input::-webkit-datetime-edit-hour-field, input::-webkit-datetime-edit-minute-field, input::-webkit-datetime-edit-second-field, input::-webkit-datetime-edit-millisecond-field, input::-webkit-datetime-edit-ampm-field { padding: 1px; }
input::-webkit-color-swatch-wrapper { display: flex; padding: 4px 2px; box-sizing: border-box; inline-size: 100%; block-size: 100%; }
input::-webkit-color-swatch { background-color: #000000; border: 1px solid #777777; flex: 1; min-inline-size: 0; }
input[type=password i] { -webkit-text-security: disc !important; }
input[type=checkbox i], input[type=radio i] { background-color: transparent; cursor: default; padding: 0; border: none; box-sizing: border-box; }
input[type=checkbox i] { margin: 3px 3px 3px 4px; }
input[type=radio i] { margin: 3px 3px 0px 5px; border-radius: 50%; }
input[type=range i] { margin: 2px; padding: 0; border: none; cursor: default; color: light-dark(rgb(16, 16, 16), rgb(255, 255, 255)); }
input[type=color i] { color: ButtonText; background-color: ButtonFace; cursor: default; border: 1px solid; padding: 1px 2px; box-sizing: border-box; inline-size: 50px; block-size: 27px; }
button, input[type=button i], input[type=submit i], input[type=reset i] { text-align: center; cursor: default; padding-block: 1px; padding-inline: 6px; border: 2px outset ButtonBorder; color: ButtonText; background-color: ButtonFace; box-sizing: border-box; }
input[type=button i], input[type=submit i], input[type=reset i] { white-space: pre; user-select: none; }
textarea { background-color: Field; border: 1px solid light-dark(rgb(118, 118, 118), rgb(133, 133, 133)); padding: 2px; resize: both; cursor: text; overflow-wrap: break-word; font-family: monospace; }
select { box-sizing: border-box; align-items: center; border: 1px solid light-dark(rgb(118, 118, 118), rgb(133, 133, 133)); white-space: pre; background-color: Field; cursor: default; }
select:is([multiple], [size]:not([size="0"], [size="1"], [size=""])) { background-color: Field; border-radius: 2px; white-space: nowrap; vertical-align: text-bottom; overflow-inline: hidden; overflow-block: scroll; }
input:disabled, textarea:disabled { cursor: default; color: light-dark(rgb(84, 84, 84), rgb(170, 170, 170)); background-color: light-dark(rgba(239, 239, 239, 0.3), rgba(59, 59, 59, 0.3)); border-color: rgba(118, 118, 118, 0.3); }
input:is([type=checkbox i], [type=radio i], [type=range i], [type=file i], [type=image i], [type=hidden i]):disabled { background-color: transparent; }
input:is([type=checkbox i], [type=radio i]):disabled { border-color: currentcolor; }
input[type=range i]:disabled { color: rgb(197, 197, 197); }
button:disabled, input[type=button i]:disabled, input[type=submit i]:disabled, input[type=reset i]:disabled, input[type=color i]:disabled, input[type=file i]:disabled::file-selector-button { color: light-dark(rgba(16, 16, 16, 0.3), rgba(255, 255, 255, 0.3)); background-color: light-dark(rgba(239, 239, 239, 0.3), rgba(19, 1, 1, 0.3)); border-color: light-dark(rgba(118, 118, 118, 0.3), rgba(195, 195, 195, 0.3)); }
select:disabled { opacity: 0.7; color: light-dark(rgb(128, 128, 128), rgb(170, 170, 170)); border-color: rgba(118, 118, 118, 0.3); }
progress, meter { appearance: auto; box-sizing: border-box; block-size: 1em; inline-size: 10em; vertical-align: -0.2em; }
meter { inline-size: 5em; }
input[type=range i]::-webkit-slider-runnable-track { display: block; box-sizing: border-box; min-inline-size: 0; }
input[type=range i]::-webkit-slider-thumb { display: block; box-sizing: border-box; appearance: auto; }
progress::-webkit-progress-bar { display: block; box-sizing: border-box; block-size: 100%; inline-size: 100%; background-color: gray; }
progress::-webkit-progress-value { display: block; box-sizing: border-box; block-size: 100%; background-color: green; }
meter::-webkit-meter-bar { display: block; box-sizing: border-box; block-size: 100%; inline-size: 100%; overflow: hidden; background: linear-gradient(to bottom, #ddd, #eee 20%, #ccc 45%, #ccc 55%, #ddd); }
meter::-webkit-meter-optimum-value, meter::-webkit-meter-suboptimum-value, meter::-webkit-meter-even-less-good-value { display: block; box-sizing: border-box; block-size: 100%; }
meter::-webkit-meter-optimum-value { background: linear-gradient(to bottom, #ad7, #cea 20%, #7a3 45%, #7a3 55%, #ad7); }
meter::-webkit-meter-suboptimum-value { background: linear-gradient(to bottom, #fe7, #ffc 20%, #db3 45%, #db3 55%, #fe7); }
meter::-webkit-meter-even-less-good-value { background: linear-gradient(to bottom, #f77, #fcc 20%, #d44 45%, #d44 55%, #f77); }
`

var (
	cssUAOnce  sync.Once
	cssUASheet *cssSheet
)

func cssUserAgentSheet() *cssSheet {
	cssUAOnce.Do(func() {
		s := &cssSheet{ua: true, loaded: true}
		s.rules = cssParseSheetText(s, cssUASheetText)
		cssUASheet = s
	})
	return cssUASheet
}

// ---------------------------------------------------------------------------
// Sheets of a tree scope

// cssTreeRoot returns the document or shadow root n is in.
func (c *Context) cssTreeRoot(n *html.Node) *html.Node {
	return rootOf(n)
}

// isCSSStyleElement reports whether n is a <style> that has a style sheet.
func cssStyleTypeOK(n *html.Node) bool {
	t, ok := getAttr(n, "type")
	if !ok {
		return true
	}
	t = strings.ToLower(strings.TrimSpace(t))
	return t == "" || t == "text/css"
}

// cssOwnerSheets lists the sheets of a tree root in order: <style> and
// <link> sheets in tree order, then adopted sheets.
func (c *Context) cssOwnerSheets(root *html.Node, active bool) []*cssSheet {
	if root == nil {
		return nil
	}
	var out []*cssSheet
	if c.inAnyDocument(root) || c.shadowHosts.get(root) != nil {
		walkDescendants(root, func(n *html.Node) bool {
			if n.Type != html.ElementNode {
				return true
			}
			if n.Namespace == "" || n.Namespace == "svg" {
				switch n.Data {
				case "style":
					if s := c.cssStyleSheetFor(n); s != nil {
						out = append(out, s)
					}
					return false
				case "link":
					if n.Namespace == "" {
						if s := c.cssLinkSheet(n); s != nil {
							if active && s.constructed && hasAttr(n, "media") && !c.cssMediaTextMatches(attr(n, "media")) {
								return false
							}
							out = append(out, s)
						}
					}
					return false
				case "template":
					return false
				}
			}
			return true
		})
	}
	return out
}

func (c *Context) cssAllSheets(root *html.Node) []*cssSheet {
	out := c.cssOwnerSheets(root, true)
	return append(out, c.cssAdoptedSheets(root)...)
}

// ---------------------------------------------------------------------------
// Compiled scopes

type cssLayer struct {
	name     string
	parent   *cssLayer
	children []*cssLayer
	byName   map[string]*cssLayer
	rank     int
}

func newCSSLayer(name string, parent *cssLayer) *cssLayer {
	return &cssLayer{name: name, parent: parent, byName: map[string]*cssLayer{}}
}

func (l *cssLayer) child(name string) *cssLayer {
	if name != "" {
		if ch := l.byName[name]; ch != nil {
			return ch
		}
	}
	ch := newCSSLayer(name, l)
	l.children = append(l.children, ch)
	if name != "" {
		l.byName[name] = ch
	}
	return ch
}

// path resolves a dotted layer name under l, creating the layers.
func (l *cssLayer) path(name string) *cssLayer {
	cur := l
	for _, part := range strings.Split(name, ".") {
		cur = cur.child(part)
	}
	return cur
}

// assignRanks numbers layers in precedence order: sub-layers before their
// parent's own styles, the root (unlayered styles) last.
func (l *cssLayer) assignRanks(next *int) {
	for _, ch := range l.children {
		ch.assignRanks(next)
	}
	l.rank = *next
	*next++
}

type cssEntry struct {
	*cssSelInfo
	block *cssDeclBlock
	order int
	layer *cssLayer
	scope *cssScopeCond
	cq    *cssContainerCond
	base  *url.URL
	ua    bool
}

// cssSelInfo is what follows from a selector alone, in whichever scope its
// rule is compiled (cssComplexSel.info).
type cssSelInfo struct {
	sel      *cssComplexSel
	compiled *selectorList // nil: the selector is invalid
	spec     cssSpecificity
	pseudo   string
	state    bool
	host     bool // the selector can match the shadow host (from its own tree)
	hostCtx  bool // it has a :host-context()
	// how the selector of a rule in @scope depends on the scoping root
	usesScope    bool // it has a :scope
	scopeSubject bool // only the scoping root itself can match
	slotted      *cssComplexSel
	// of a ::slotted() rule: what the slotted element matches (nil: nothing);
	// of a ::part() rule, the names of the part, and what it matches (nil:
	// anything). The slot, or the host of the part, matches compiled.
	slotArg  *selectorList
	part     []string
	partSel  *selectorList
	anc      []uint64 // features needed among the ancestors (css_match.go)
	features cssFeatures
	keys     []string // of a rule not in @scope (cssComplexSel.keys)
	has      []cssHasAnchor
}

// info returns the facts about the selector (cached).
func (cs *cssComplexSel) info() *cssSelInfo {
	if cs.facts != nil {
		return cs.facts
	}
	e := &cssSelInfo{sel: cs}
	cs.facts = e
	text := cs.matchText()
	compiled, err := compileSelector(text)
	if err != nil {
		return e
	}
	if e.compiled, e.pseudo = compiled, cs.pseudoElement(); e.pseudo == "-webkit-file-upload-button" {
		e.pseudo = fileButton // (its older name)
	}
	e.usesScope, e.scopeSubject = selUsesScope(compiled), selSubjectIsScope(compiled)
	e.anc = cssAncestorHashes(compiled)
	e.spec = cs.specificity(0)
	if len(compiled.sels) == 1 {
		// the selector engine drops the invalid arguments of :is() and
		// :where()
		x := compiled.sels[0].spec
		e.spec = cssSpec(int(x>>16), int(x>>8&255), int(x&255)).add(cs.omittedSpec())
	}
	e.state = cs.stateDependent()
	for _, comp := range cs.compounds {
		for _, s := range comp.simples {
			if s.kind == cssSelPseudo && (s.name == "host" || s.name == "host-context") {
				e.host = true
			}
			if strings.Contains(s.text, ":host-context") {
				e.hostCtx = true
			}
		}
	}
	if pe, rest := cs.elsewhere(); pe != nil {
		e.compileElsewhere(cs, pe, rest)
	}
	e.features = cssSelFeatures(compiled)
	if e.part == nil && e.slotted != nil {
		e.features |= cssSelFeatures(e.slotArg)
	}
	if e.partSel != nil {
		e.features |= cssSelFeatures(e.partSel) & cssFeatDefined
	}
	e.keys = cs.keys(false)
	if e.features&cssFeatHas != 0 {
		e.has = cssCollectHas(compiled, &cssHasAnchor{}, nil)
	}
	return e
}

type cssScopeCond struct {
	start, end  []*selectorList
	parent      *cssScopeCond
	rootIsScope bool // @scope without a prelude in a <style>: the parent element
	owner       *html.Node
}

type cssScope struct {
	root         *html.Node
	entries      []*cssEntry
	cssIndex                          // of the entries of elements (not pseudo-elements)
	pseudoIdx    map[string]*cssIndex // of the entries of each pseudo-element
	hostIdx      []int                // entries that may match the host
	slotted      []int
	parts        []int // entries with ::part()
	partStates   bool  // one has a state after it (::part(p):hover)
	layers       *cssLayer
	hasState     bool
	hasForm      bool
	fontFaces    []*cssRule
	keyframes    []*cssRule
	properties   []*cssRule
	tryRules     []*cssRule       // @position-try rules (css_anchor.go)
	functions    []cssLayeredRule // @function rules
	animIdx      []int            // entries whose block declares animations (css_anim.go)
	anim         cssIndex         // of those
	features     cssFeatures
	ancFeat      *cssAncFeat  // the features entries need among ancestors (css_match.go)
	containers   bool         // container-type or @container rules (css_container.go)
	styleQueries []string     // the custom properties style() conditions read
	refs         *cssRefs     // names its selectors use (css_invalidate.go)
	ix           *cssRefIndex // where they use them (css_invalidate_rules.go)
	hostCtx      bool         // a selector has :host-context()
	hasAnchors   []cssHasAnchor
	// the sheets it was compiled from and what the rules depended on
	// besides them (cssState.scopeKey), to reuse it when neither changed;
	// stale: the tree's sheets may have changed since
	sheets  []*cssSheet
	adopted []*cssSheet
	key     string
	stale   bool
	media   []cssMediaUse // the media queries around the rules (css_viewport.go)
	order   int           // of the last rule in the cascade
}

// pin has the styles stay valid until unpin: nothing changes meanwhile.
func (st *cssState) pin() { st.pinned, st.startRoots = true, nil }

func (st *cssState) unpin() { st.pinned, st.startRoots = false, nil }

func (c *Context) cssValidateCache() *cssState {
	if c.css != nil && c.css.pinned {
		return c.css // a layout pass: nothing changes meanwhile
	}
	st := c.cssState()
	vw, vh := c.viewport()
	key := cssCacheKey{css: st.resets, focused: c.focused, shown: c.focusLook(), hovered: c.hovered,
		pressed: c.pressed, t: c.target, vw: vw, vh: vh}
	if st.scopes == nil || st.formState {
		key.form = c.cssFormFingerprint()
	}
	key.elems = c.cssElemStateFingerprint()
	key.definitions = st.definitions
	key.designMode = c.designMode
	key.pageScheme = c.cssPageScheme()
	if st.validMut != c.mutationVersion {
		st.validMut, st.looked = c.mutationVersion, 0
		if !c.cssAdoptedUnchanged(st) {
			// the document's adoptedStyleSheets changed in place
			c.cssSheetsMoved()
			c.cssTreeChanged(c.doc)
		}
	}
	moved := false // an element state, a sheet or the viewport: what no mutation tells
	if (vw != st.cacheKey.vw || vh != st.cacheKey.vh) && st.scopes != nil && !st.dropAll && st.accounted == c.mutationVersion {
		c.cssViewportChanged(st, vw, vh)
		moved = true
	}
	if st.stale {
		st.stale = false
		if same := key; st.scopes != nil {
			same.focused, same.shown, same.hovered, same.pressed, same.t = st.cacheKey.focused, st.cacheKey.shown, st.cacheKey.hovered, st.cacheKey.pressed, st.cacheKey.t
			same.form, same.definitions = st.cacheKey.form, st.cacheKey.definitions
			if same == st.cacheKey && !st.dropAll && st.accounted == c.mutationVersion {
				if c.cssSheetsChanged(st); st.formState {
					key.form = c.cssFormFingerprint()
				}
			}
		}
	}
	if st.fontUnits {
		st.fontUnits = false
		c.cssUnitsChanged(st, cssFontUnits)
		moved = true
	}
	if st.scopes == nil || key != st.cacheKey || st.dropAll || st.accounted != c.mutationVersion {
		moved = moved || key != st.cacheKey
		// scopes only depend on the tree's sheets (cssScopeFor)
		rules := st.scopes == nil || key.css != st.cacheKey.css || key.vw != st.cacheKey.vw || key.vh != st.cacheKey.vh ||
			key.pageScheme != st.cacheKey.pageScheme // (every color may change)
		if rules {
			// another viewport or color scheme: other rules (other sheets
			// change those of their tree only: cssTreeChanged)
			st.scopes = map[*html.Node]*cssScope{}
			st.compiled = nil
			st.formState = c.cssFeaturesInUse(st)&cssFeatFormState != 0
			switch {
			case !st.formState:
				// no selector reads form state: the key has none, as the
				// next ones will (it was computed before the rules were
				// known, else the next validation drops every style)
				key.form = 0
			case key.form == 0:
				key.form = c.cssFormFingerprint()
			}
		}
		switch {
		case !rules && c.cssStatesChanged(st, st.cacheKey, key):
			// element states changed: the styles they may change are
			// dropped
		default:
			if rules {
				// other values or another viewport: no computed value is
				// reusable
				st.dropForRules()
				st.cq.nearest = nil
			} else {
				// other sheets, a mutation or a state change: only which
				// rules match changes
				st.keepStyles()
			}
			st.styles = map[*html.Node]*cssElemStyle{}
			st.pseudoStyles = map[*html.Node]map[string]*cssElemStyle{}
			st.share = nil
			st.blooms = nil
			st.droppedAll = true
			st.changedAll()
			st.formChanged, st.formAll = nil, false
		}
		clear(st.definedChanged)
		st.definedChanged = st.definedChanged[:0]
		st.cacheKey = key
		st.accounted = c.mutationVersion
		st.dropAll = false
	}
	if sc := st.scopes[c.doc]; sc != nil && sc.stale && sc.otherValues(c.cssTreeScope(st, c.doc)) {
		st.dropValues()
	}
	if a := st.anim; a != nil {
		if (a.scheduled || moved) && !a.updating {
			c.cssAnimRunUpdate(a) // animations the changes start
		}
		c.cssAnimTick(st)
	}
	return st
}

// cssAdoptedUnchanged reports whether the document's adoptedStyleSheets
// are the ones its scope was compiled with; a shadow root's changed in
// place restyle its host's subtree (cssAdoptedChanged).
func (c *Context) cssAdoptedUnchanged(st *cssState) bool {
	same := true
	for root, sc := range st.scopes {
		if st.adoptedArr.get(root) == nil && len(sc.adopted) == 0 {
			continue
		}
		if !slices.Equal(c.cssAdoptedSheets(root), sc.adopted) {
			if c.shadowHosts.get(root) == nil {
				same = false
			} else {
				c.cssAdoptedChanged(root)
			}
		}
	}
	return same
}

// cssElemStateFingerprint summarizes element states that selectors read:
// popovers, modal dialogs, custom states. A version bumped when one changes.
func (c *Context) cssElemStateFingerprint() uint64 {
	return c.elemStateVersion
}

// cssFormFingerprint summarizes form state selectors may depend on.
func (c *Context) cssFormFingerprint() uint64 {
	return c.formChanges
}

// cssNodeHash mixes a node's address (state fingerprints).
func cssNodeHash(n *html.Node) uint64 {
	x := uint64(reflect.ValueOf(n).Pointer())
	x ^= x >> 33
	x *= 0xff51afd7ed558ccd
	x ^= x >> 33
	return x
}

var cssUAScope struct {
	once  sync.Once
	scope *cssScope
}

func (c *Context) cssUAScope() *cssScope {
	if c.css != nil && c.css.ua != nil {
		return c.css.ua
	}
	return defaultUAScope()
}

func defaultUAScope() *cssScope {
	cssUAScope.once.Do(func() {
		cssUAScope.scope = cssCompileScope(nil, nil, []*cssSheet{cssUserAgentSheet()}, true).shared()
	})
	return cssUAScope.scope
}

// cssSVGUA is the user agent style sheet of SVG elements (Chrome's
// svg.css, the parts scout's layout uses). An inline <svg> clips: as a
// flex or grid item its automatic minimum size is 0.
const cssSVGUA = `svg:not(:root), symbol, image, marker, pattern, foreignObject { overflow: hidden; }
text, foreignObject { display: block; }
svg:not(:root) { overflow-clip-margin: content-box; }
text { white-space: nowrap; }
:focus-visible { outline: auto 5px -webkit-focus-ring-color; }
`

var cssHidden struct {
	once  sync.Once
	block *cssDeclBlock
}

func cssDisplayNone() *cssDeclBlock {
	cssHidden.once.Do(func() {
		cssHidden.block = cssParseInlineStyle("display: none !important", false).shared()
	})
	return cssHidden.block
}

var cssSVGUAScope struct {
	once  sync.Once
	scope *cssScope
}

func (c *Context) cssSVGUAScope() *cssScope {
	cssSVGUAScope.once.Do(func() {
		s := &cssSheet{ua: true, loaded: true}
		s.rules = cssParseSheetText(s, cssSVGUA)
		cssSVGUAScope.scope = cssCompileScope(nil, nil, []*cssSheet{s}, true).shared()
	})
	return cssSVGUAScope.scope
}

func (c *Context) cssScopeFor(root *html.Node) *cssScope {
	return c.cssTreeScope(c.cssValidateCache(), root)
}

func (c *Context) cssTreeScope(st *cssState, root *html.Node) *cssScope {
	old := st.scopes[root]
	if old != nil && !old.stale {
		return old
	}
	sheets := c.cssAllSheets(root)
	key := c.cssScopeKey(sheets)
	if old != nil && old.key == key {
		old.stale = false
		return old
	}
	// roots with the same sheets (the shadow roots of a component's
	// instances, which adopt the same sheets) share the compiled rules, as
	// Blink shares a sheet's rule set: a copy gets its own root's fields
	var sc *cssScope
	if base := st.compiled[key]; base != nil {
		cp := *base
		sc = &cp
		sc.root, sc.stale = root, false
	} else {
		if sc = c.cssExtendScope(st, old, sheets, key); sc == nil {
			sc = cssCompileScope(c, root, sheets, false)
		}
		sc.key = key
		c.cssForgetScopes(st)
		if st.compiled == nil {
			st.compiled = map[string]*cssScope{}
		}
		st.compiled[key] = sc
	}
	sc.sheets = sheets
	sc.adopted = c.cssAdoptedSheets(root)
	st.scopes[root] = sc
	if old != nil {
		st.version++
		if root == c.doc && c.unitReads.font != 0 && (len(sc.fontFaces) != 0 || len(old.fontFaces) != 0) {
			// Removing or replacing an @font-face can change the
			// metrics before another download or layout takes place.
			c.updateWebFaces(c.webFontState(), sc.fontFaces)
		}
		if old.containers || sc.containers {
			st.cq.nearest = nil
		}
	}
	if sc.features&cssFeatFormState != 0 && !st.formState {
		st.formState = true
		st.cacheKey.form = c.cssFormFingerprint()
	}
	return sc
}

// cssScopeKey identifies what the rules of sheets are compiled from: the
// sheets as they are now, which of them apply, and where a <style> element
// is, which the @scope rules in it are about.
func (c *Context) cssScopeKey(sheets []*cssSheet) string {
	key := make([]byte, 0, 40*len(sheets))
	for _, s := range sheets {
		if s.contents != nil {
			// (as every sheet with this text)
			key = fmt.Appendf(key, "%p.%t,", s.contents, !s.disabled && c.cssMediaMatches(s.media))
			continue
		}
		var in *html.Node
		if s.ownerNode != nil {
			in = s.ownerNode.Parent
		}
		key = fmt.Appendf(key, "%p.%d%t%p,", s, s.rev, !s.disabled && c.cssMediaMatches(s.media), in)
	}
	return string(key)
}

// cssForgetScopes forgets the compiled rules of trees that are gone, and
// of sheets no tree has any more, when there are twice as many as there
// were left the last time.
func (c *Context) cssForgetScopes(st *cssState) {
	if len(st.scopes)+len(st.compiled) < st.scopesMax {
		return
	}
	used := map[string]bool{}
	for root, sc := range st.scopes {
		if host := c.shadowHosts.get(root); host != nil && !c.isConnected(host) {
			delete(st.scopes, root)
			continue
		}
		used[sc.key] = true
	}
	for key := range st.compiled {
		if !used[key] {
			delete(st.compiled, key)
		}
	}
	st.scopesMax = 2*(len(st.scopes)+len(st.compiled)) + 16
}

type cssCompiler struct {
	c     *Context
	sc    *cssScope
	ua    bool
	order int
	bases map[*cssSheet]*url.URL
	// layer statements in non-matching conditions must not register: the
	// first pass collects the layer tree from active rules only
	collectOnly bool
	cq          *cssContainerCond // the @container rules around the rules added
	entries     []cssEntry        // unused storage local to this compilation
	added       int
}

func cssCompileScope(c *Context, root *html.Node, sheets []*cssSheet, ua bool) *cssScope {
	sc := &cssScope{root: root, layers: newCSSLayer("", nil), refs: newCSSRefs(), ix: &cssRefIndex{}}
	cc := &cssCompiler{c: c, sc: sc, ua: ua}
	cc.addSheets(sheets)
	return sc
}

// cssExtendScope compiles the rules of sheets by adding to those of old,
// whose sheets they are but for more at the end: a page whose body has a
// style sheet for each of its parts gets them one after the other. It
// returns nil if that is not what changed. old can't be used any more.
func (c *Context) cssExtendScope(st *cssState, old *cssScope, sheets []*cssSheet, key string) *cssScope {
	if old == nil || old.key == "" || len(old.sheets) >= len(sheets) || !strings.HasPrefix(key, old.key) || st.compiled[old.key] == nil {
		return nil
	}
	for _, sc := range st.scopes {
		if sc != old && sc.key == old.key {
			return nil // (it shares the rules)
		}
	}
	delete(st.compiled, old.key)
	sc := new(cssScope)
	*sc = *old
	sc.stale = false
	if old.ancFeat != nil {
		// (the filters made before don't have the features to come)
		sc.ancFeat = &cssAncFeat{m: old.ancFeat.m}
	}
	cc := &cssCompiler{c: c, sc: sc, order: sc.order}
	cc.addSheets(sheets[len(old.sheets):])
	return sc
}

// addSheets adds the rules of sheets after those there are.
func (cc *cssCompiler) addSheets(sheets []*cssSheet) {
	for _, s := range sheets {
		if s.disabled || !cc.mediaMatches(s.media) {
			continue
		}
		if len(s.rules) > 8 {
			cc.sc.entries = slices.Grow(cc.sc.entries, min(len(s.rules), 16384))
		}
		cc.addRules(s.rules, s, cc.sc.layers, nil, nil, 0)
	}
	next := 0
	cc.sc.layers.assignRanks(&next)
	cc.sc.order = cc.order
}

func (cc *cssCompiler) addRules(rules []*cssRule, sheet *cssSheet, layer *cssLayer, parents []*cssComplexSel, scope *cssScopeCond, depth int) {
	if depth > cssMaxNesting {
		return
	}
	for _, r := range rules {
		cc.addRule(r, sheet, layer, parents, scope, depth)
	}
}

func (cc *cssCompiler) addRule(r *cssRule, sheet *cssSheet, layer *cssLayer, parents []*cssComplexSel, scope *cssScopeCond, depth int) {
	switch r.kind {
	case cssRuleStyle:
		resolved := r.resolvedSelectors(parents)
		cc.addStyle(resolved, r, sheet, layer, parents, scope)
		cc.addRules(r.children, sheet, layer, resolved, scope, depth+1)
	case cssRuleNestedDecls:
		if parents == nil {
			// top-level nested declarations act like `:where(:scope)`
			return
		}
		// (in @scope, parents is cssScopeParents: :where(:scope))
		cc.addBlock(parents, r.decls, r, sheet, layer, scope, true)
	case cssRuleMedia:
		if cc.mediaMatches(r.media) {
			cc.addRules(r.children, sheet, layer, parents, scope, depth+1)
		}
	case cssRuleSupports:
		if cssSupportsCondition(r.condition) {
			cc.addRules(r.children, sheet, layer, parents, scope, depth+1)
		}
	case cssRuleContainer:
		// evaluated for each element against its query container
		cond := cssParseContainerCond(r.condition)
		if cond == nil {
			return
		}
		cond.parent = cc.cq
		cc.cq = cond
		cc.sc.containers = true
		cc.sc.styleQueries = append(cc.sc.styleQueries, cond.styles...)
		cc.addRules(r.children, sheet, layer, parents, scope, depth+1)
		cc.cq = cond.parent
	case cssRuleLayerBlock:
		var l *cssLayer
		if r.name == "" {
			l = layer.child("")
		} else {
			l = layer.path(r.name)
		}
		cc.addRules(r.children, sheet, l, parents, scope, depth+1)
	case cssRuleLayerStatement:
		for _, n := range r.layerNames {
			layer.path(n)
		}
	case cssRuleScope:
		// the prelude's :scope is the root of the @scope around (matched
		// with it), its & the parent style rule's selector or, in an @scope,
		// :where(:scope); the limit's selectors are relative to the root
		cond := &cssScopeCond{parent: scope}
		inScope := cssIsScopeParents(parents)
		if r.scopeStart != nil {
			for _, cs := range r.scopeStart.list {
				var res []*cssComplexSel
				if inScope {
					res = cs.resolveScoped()
				} else {
					res = cs.resolveNesting(parents)
				}
				for _, x := range res {
					if l, err := compileSelector(x.matchText()); err == nil {
						cond.start = append(cond.start, l)
					}
				}
			}
		} else if sheet != nil && sheet.ownerNode != nil {
			cond.owner = sheet.ownerNode.Parent
			cond.rootIsScope = true
		}
		if r.scopeEnd != nil {
			for _, cs := range r.scopeEnd.list {
				var res []*cssComplexSel
				if parents != nil && !inScope && cs.hasNesting() {
					res = cs.resolveNesting(parents)
				} else {
					res = cs.resolveScoped()
				}
				for _, x := range res {
					if l, err := compileSelector(x.matchText()); err == nil {
						cond.end = append(cond.end, l)
					}
				}
			}
		}
		for _, l := range append(cond.start[:len(cond.start):len(cond.start)], cond.end...) {
			features := cssSelFeatures(l)
			cc.sc.features |= features
			cc.sc.refs.add(l)
			if features&cssFeatHas != 0 {
				cc.sc.collectHas(l)
			}
		}
		cc.addRules(r.children, sheet, layer, cssScopeParents, cond, depth+1)
	case cssRuleImport:
		if r.importSheet == nil || !r.importSheet.loaded || !cc.mediaMatches(r.media) {
			return
		}
		if r.supportsText != "" && !cssSupportsCondition(r.supportsText) {
			return
		}
		l := layer
		if r.hasLayer {
			if r.importLayer == "" {
				l = layer.child("")
			} else {
				l = layer.path(r.importLayer)
			}
		}
		cc.addRules(r.importSheet.rules, r.importSheet, l, nil, scope, depth+1)
	case cssRuleFontFace:
		cc.sc.fontFaces = append(cc.sc.fontFaces, r)
	case cssRuleKeyframes:
		cc.sc.keyframes = append(cc.sc.keyframes, r)
	case cssRulePositionTry:
		cc.sc.tryRules = append(cc.sc.tryRules, r)
	case cssRuleProperty:
		cc.sc.properties = append(cc.sc.properties, r)
	case cssRuleFunction:
		cc.sc.functions = append(cc.sc.functions, cssLayeredRule{r, layer})
	}
}

// cssScopeParents stands for the parent selectors of the rules directly in
// an @scope rule: their selectors are scoped (cssComplexSel.resolveScoped),
// and their nested declarations are :where(:scope)'s.
var cssScopeParents = []*cssComplexSel{cssWhereScope}

func cssIsScopeParents(parents []*cssComplexSel) bool {
	return len(parents) == 1 && parents[0] == cssWhereScope
}

// resolvedSelectors returns the rule's selectors made absolute (cached).
func (r *cssRule) resolvedSelectors(parents []*cssComplexSel) []*cssComplexSel {
	if r.resolvedFor == r.sel && r.resolved != nil && len(parents) == len(r.resolvedIn) && (len(parents) == 0 || &parents[0] == &r.resolvedIn[0]) {
		return r.resolved
	}
	// Top-level rules without & are already absolute. Keep the parsed
	// list so their children can also reuse the same parent identity.
	if len(parents) == 0 && !slices.ContainsFunc(r.sel.list, (*cssComplexSel).hasNesting) {
		r.resolved, r.resolvedFor, r.resolvedIn = r.sel.list, r.sel, nil
		return r.resolved
	}
	scoped := cssIsScopeParents(parents)
	var out []*cssComplexSel
	for _, cs := range r.sel.list {
		if scoped {
			out = append(out, cs.resolveScoped()...)
		} else {
			out = append(out, cs.resolveNesting(parents)...)
		}
	}
	r.resolved, r.resolvedFor, r.resolvedIn = out, r.sel, parents
	return out
}

func (cc *cssCompiler) addStyle(sels []*cssComplexSel, r *cssRule, sheet *cssSheet, layer *cssLayer, parents []*cssComplexSel, scope *cssScopeCond) {
	cc.addBlockSels(sels, r.decls, sheet, layer, scope, parents)
}

func (cc *cssCompiler) addBlock(sels []*cssComplexSel, b *cssDeclBlock, r *cssRule, sheet *cssSheet, layer *cssLayer, scope *cssScopeCond, nestedDecls bool) {
	cc.addBlockSels(sels, b, sheet, layer, scope, nil)
}

func (cc *cssCompiler) addBlockSels(sels []*cssComplexSel, b *cssDeclBlock, sheet *cssSheet, layer *cssLayer, scope *cssScopeCond, parents []*cssComplexSel) {
	cc.order++
	if len(b.decls) == 0 {
		return
	}
	if !cc.sc.containers {
		for _, d := range b.decls {
			if d.name == "container-type" || d.name == "container" {
				cc.sc.containers = true
				break
			}
		}
	}
	animates := !cc.ua && cssBlockAnimates(b)
	var base *url.URL
	if sheet != nil && !sheet.ua {
		// (once per sheet: the document base URL is looked up in the tree)
		if cc.bases == nil {
			cc.bases = map[*cssSheet]*url.URL{}
		}
		var ok bool
		if base, ok = cc.bases[sheet]; !ok {
			base = sheet.baseURL()
			cc.bases[sheet] = base
		}
	}
	for _, cs := range sels {
		info := cs.info()
		if info.compiled == nil {
			continue
		}
		// Entries live and die with the scope. Grow in bounded chunks to
		// keep their addresses stable when sheets are added.
		if len(cc.entries) == 0 {
			cc.entries = make([]cssEntry, min(128, max(1, cc.added)))
		}
		e := &cc.entries[0]
		cc.entries = cc.entries[1:]
		cc.added++
		*e = cssEntry{cssSelInfo: info, block: b, order: cc.order, layer: layer, ua: cc.ua, scope: scope, base: base, cq: cc.cq}
		cc.sc.features |= e.features
		cc.sc.refs.add(e.compiled)
		cc.sc.hasAnchors = append(cc.sc.hasAnchors, e.has...)
		cc.sc.hasState = cc.sc.hasState || e.state
		cc.sc.hostCtx = cc.sc.hostCtx || e.hostCtx
		if len(e.anc) > 0 && cc.sc.ancFeat == nil {
			cc.sc.ancFeat = &cssAncFeat{m: map[uint64]struct{}{}}
		}
		for _, h := range e.anc {
			cc.sc.ancFeat.m[h] = struct{}{}
		}
		idx := len(cc.sc.entries)
		cc.sc.entries = append(cc.sc.entries, e)
		keys := e.keys
		if scope != nil {
			keys = cs.keys(true)
		}
		if animates {
			cc.sc.animIdx = append(cc.sc.animIdx, idx)
			if e.slotted != nil || e.part != nil || e.host {
				cc.sc.anim.add("", idx) // the key is not the element's
			} else {
				cc.sc.anim.addAll(keys, idx)
			}
		}
		if e.part != nil {
			cc.sc.parts = append(cc.sc.parts, idx)
			cc.sc.partStates = cc.sc.partStates || e.partSel != nil
			continue
		}
		if e.slotted != nil {
			cc.sc.refs.add(e.slotArg)
			cc.sc.slotted = append(cc.sc.slotted, idx)
			continue
		}
		if e.host {
			cc.sc.hostIdx = append(cc.sc.hostIdx, idx)
		}
		cc.sc.indexFor(e.pseudo).addAll(keys, idx)
	}
}

// indexFor returns the index of the entries for a pseudo-element ("" for
// the element itself), as Blink keeps the rules of pseudo-elements apart:
// an element's ::before is not matched against every rule of the element.
func (sc *cssScope) indexFor(pseudo string) *cssIndex {
	if pseudo == "" {
		return &sc.cssIndex
	}
	ix := sc.pseudoIdx[pseudo]
	if ix == nil {
		if sc.pseudoIdx == nil {
			sc.pseudoIdx = map[string]*cssIndex{}
		}
		ix = &cssIndex{}
		sc.pseudoIdx[pseudo] = ix
	}
	return ix
}

// candidatesFor returns the entries for pseudo whose subject compound may
// match n, in source order.
func (sc *cssScope) candidatesFor(n *html.Node, pseudo string, buf []int) []int {
	if pseudo == "" {
		return sc.candidates(n, buf)
	}
	ix := sc.pseudoIdx[pseudo]
	if ix == nil {
		return buf
	}
	return ix.candidates(n, buf)
}

// cssIndex finds the entries whose subject compound may match an element
// by the id, class, tag or attribute name the compound requires (Blink's
// rule set buckets), or because it requires the root element.
type cssIndex struct {
	other                        []int // entries with no key
	root                         []int // entries for the root element (cssRootKey)
	byID, byClass, byTag, byAttr map[string]int
	// Most generated names match just one rule. Positive values store its
	// index plus one, negative values refer to lists shared by this index.
	groups [][]int
}

func (ix *cssIndex) appendBucket(buf []int, bucket int) []int {
	if bucket > 0 {
		return append(buf, bucket-1)
	}
	if bucket < 0 {
		return append(buf, ix.groups[-bucket-1]...)
	}
	return buf
}

// addAll indexes entry idx by each of keys (cssComplexSel.keys), or as
// one with no key.
func (ix *cssIndex) addAll(keys []string, idx int) {
	if len(keys) == 0 {
		ix.add("", idx)
	}
	for _, k := range keys {
		ix.add(k, idx)
	}
}

// add indexes entry idx by key, its subject compound's id, class, tag or
// attribute name (cssComplexSel.key; lowercased: quirks mode matches
// classes and ids that way).
func (ix *cssIndex) add(key string, idx int) {
	put := func(m *map[string]int, k string) {
		if *m == nil {
			*m = map[string]int{}
		}
		switch bucket := (*m)[k]; {
		case bucket == 0:
			(*m)[k] = idx + 1
		case bucket > 0:
			ix.groups = append(ix.groups, []int{bucket - 1, idx})
			(*m)[k] = -len(ix.groups)
		default:
			i := -bucket - 1
			ix.groups[i] = append(ix.groups[i], idx)
		}
	}
	switch {
	case key == "":
		ix.other = append(ix.other, idx)
	case key == cssRootKey:
		ix.root = append(ix.root, idx)
	case key[0] == '#':
		put(&ix.byID, key[1:])
	case key[0] == '.':
		put(&ix.byClass, key[1:])
	case key[0] == '[':
		put(&ix.byAttr, key[1:])
	default:
		put(&ix.byTag, key)
	}
}

// candidates returns the entries whose subject compound may match n, in
// source order.
func (ix *cssIndex) candidates(n *html.Node, buf []int) []int {
	buf = append(buf, ix.other...)
	if p := n.Parent; p != nil && p.Type == html.DocumentNode {
		buf = append(buf, ix.root...) // (a superset of what :root matches)
	}
	// (duplicates are removed below)
	for _, a := range n.Attr {
		key := a.Key
		if a.Namespace != "" {
			if i := strings.LastIndexByte(key, ':'); i >= 0 {
				key = key[i+1:]
			}
		} else {
			switch key {
			case "id":
				if a.Val != "" && len(ix.byID) > 0 {
					buf = ix.appendBucket(buf, ix.byID[cssLowerASCII(a.Val)])
				}
			case "class":
				if len(ix.byClass) == 0 {
					break
				}
				cls := a.Val
				for i := 0; i < len(cls); {
					for i < len(cls) && selIsSpace(cls[i]) {
						i++
					}
					j := i
					for j < len(cls) && !selIsSpace(cls[j]) {
						j++
					}
					if j > i {
						buf = ix.appendBucket(buf, ix.byClass[cssLowerASCII(cls[i:j])])
					}
					i = j
				}
			}
		}
		if len(ix.byAttr) > 0 {
			buf = ix.appendBucket(buf, ix.byAttr[cssLowerASCII(key)])
		}
	}
	buf = ix.appendBucket(buf, ix.byTag[cssLowerASCII(n.Data)])
	sort.Ints(buf)
	// dedupe
	out := buf[:0]
	for i, v := range buf {
		if i == 0 || v != buf[i-1] {
			out = append(out, v)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Matching an element

// cssMatched is a declaration block that applies to an element.
type cssMatched struct {
	block  *cssDeclBlock
	ua     bool
	ctx    int // tree context: 0 the element's own tree, 1 an inner (shadow) tree
	inline bool
	layer  int
	spec   cssSpecificity
	order  int
	base   *url.URL
	anim   uint8 // the animation or transition origin (css_anim.go), not a matched rule
	// scope proximity: 0 outside @scope, else 0xffff less the generations
	// between the element and its scoping root (the nearer, the stronger)
	prox uint16
}

// The origins of the effect values css_anim.go adds to an element's
// matched declarations.
const (
	cssOriginAnimation  = 1 // above normal declarations, below !important ones
	cssOriginTransition = 2 // above every declaration
)

type cssElemStyle struct {
	n       *html.Node
	pseudo  string
	matched []cssMatched
	base    []cssMatched  // the matched declarations without the effects (css_anim.go), when it has some
	vals    *cssVals      // computed values, maybe shared (cssShare)
	parent  *cssElemStyle // the inherited style (cssParentStyle) when matched
	dropped bool          // no longer the element's style: it inherits from parent, whatever the element inherits now
	// a value of the element or of a pseudo-element of it has
	// sibling-index() or sibling-count()
	siblings   bool
	missing    uint32
	inProgress []string // the properties being computed (cycles), innermost last
	cyclic     []string // those of them in a cycle

	// the values of custom properties inherited so far. (Not in vals: the
	// elements that share those may be below others that declare them, when
	// no declaration of theirs reads them.)
	inherited map[string]string
	// env tells apart, for the elements that inherit from this one and one
	// with the same vals, other values of the custom properties inherited
	env *cssEnv
	// changed are the properties whose values changed with those of an
	// ancestor, though the element matches the same declarations; kept that
	// elements that inherit from this one kept their styles (cssDeclWalk)
	changed map[string]bool
	kept    bool
}

// cssEnv is an identity (cssElemStyle.env).
type cssEnv struct{ _ byte }

// begin marks prop as being computed, reporting false when it is already
// (a cycle). The properties being computed at once are few (a value
// depending on another), so a list is cheaper than a set.
func (es *cssElemStyle) begin(prop string) bool {
	for _, p := range es.inProgress {
		if p == prop {
			return false
		}
	}
	es.inProgress = append(es.inProgress, prop)
	return true
}

// end marks prop as computed.
func (es *cssElemStyle) end(prop string) {
	for i := len(es.inProgress) - 1; i >= 0; i-- {
		if es.inProgress[i] == prop {
			es.inProgress = append(es.inProgress[:i], es.inProgress[i+1:]...)
			return
		}
	}
}

// cssVals holds the computed values of an element (and of its custom
// properties, cssInvalidCustom for one invalid at computed-value time),
// filled as they are asked for.
type cssVals struct {
	// Before layout, computing display and zoom normally needs just a
	// handful of longhands. Keep them here until the slot table is built.
	early [6]struct {
		prop  *cssPropInfo
		value string
	}
	props *cssLayoutVals      // longhands once needed by layout
	m     map[string]string   // the remaining values, including custom properties
	uses  cssUnits            // dependencies on viewport and font metrics (css_viewport.go)
	units map[string]cssUnits // per property, for values that read them
	zoom  float64             // the element's effective zoom (cssZoom); 0: not computed yet
	// a child inherits one explicitly, of a property that is not inherited
	given bool
	// what the font size comes from and whether the font family is the
	// generic monospace (cssComputeFontSize)
	size uint8
	mono bool
}

const cssLayoutSlots = 512

// Layout reads hundreds of longhands, usually only a few dozen with
// values other than their initial ones. A byte per property records an
// initial value (1) or an index in values (2 and up). A zero means to
// consult the ordinary map, which also handles overflow of either array.
type cssLayoutVals struct {
	values [40]string
	slots  [cssLayoutSlots]uint8
	n      uint8
	// Layout requests hundreds of longhands. Skip searching matched
	// rules for the ones none of them declare, even via a shorthand.
	declared [(cssLayoutSlots + 63) / 64]uint64
	twins    bool // a logical or legacy property can set another one
}

func (l *cssLayoutVals) mayDeclare(p *cssPropInfo) bool {
	if p == nil || !p.listed || p.slot >= len(l.slots) || p.hasTwin && l.twins {
		return true
	}
	return l.declared[p.slot/64]&(1<<(p.slot%64)) != 0
}

func (l *cssLayoutVals) store(p *cssPropInfo, value string) bool {
	if p == nil || !p.listed || p.slot >= len(l.slots) {
		return false
	}
	if value == p.initial {
		l.slots[p.slot] = 1
		return true
	}
	i := l.slots[p.slot]
	if i < 2 {
		if int(l.n) == len(l.values) {
			l.slots[p.slot] = 0
			return false
		}
		i = 2 + l.n
		l.slots[p.slot] = i
		l.n++
	}
	l.values[i-2] = value
	return true
}

// Styles queried for only a few properties (e.g. display: none) never
// need this table.
func (v *cssVals) forLayout(matched []cssMatched) {
	if v.props != nil {
		return
	}
	v.props = new(cssLayoutVals)
	for i := range matched {
		decls := matched[i].block.longhands()
		for j := range decls {
			if p := cssProps[decls[j].name]; p != nil {
				if p.listed && p.slot < len(v.props.slots) {
					v.props.declared[p.slot/64] |= 1 << (p.slot % 64)
				}
				v.props.twins = v.props.twins || p.isTwin
			}
		}
	}
	for i := range v.early {
		e := &v.early[i]
		if e.prop == nil {
			break
		}
		v.props.store(e.prop, e.value)
		e.prop, e.value = nil, ""
	}
	for name, value := range v.m {
		if v.props.store(cssProps[name], value) {
			delete(v.m, name)
		}
	}
}

func (v *cssVals) lookup(prop string) (string, bool) {
	if l := v.props; l != nil {
		if p := cssProps[prop]; p != nil && p.listed && p.slot < len(l.slots) {
			switch i := l.slots[p.slot]; i {
			case 0:
				if int(l.n) < len(l.values) {
					if p.directInitial && !l.mayDeclare(p) {
						return p.initial, true
					}
					return "", false
				}
			case 1:
				return p.initial, true
			default:
				return l.values[i-2], true
			}
		}
	}
	if v.props == nil {
		for i := range v.early {
			e := &v.early[i]
			if e.prop == nil {
				break
			}
			if e.prop.name == prop {
				return e.value, true
			}
		}
	}
	value, ok := v.m[prop]
	return value, ok
}

func (v *cssVals) store(prop, value string) {
	p := cssProps[prop]
	if v.props != nil {
		if v.props.store(p, value) {
			return
		}
	} else if p != nil && p.listed && p.slot < cssLayoutSlots {
		for i := range v.early {
			e := &v.early[i]
			if e.prop == nil || e.prop == p {
				e.prop, e.value = p, value
				return
			}
		}
	}
	v.extra()[prop] = value
}

func (v *cssVals) extra() map[string]string {
	if v.m == nil {
		v.m = map[string]string{}
	}
	return v.m
}

// cssInvalidCustom marks a custom property invalid at computed-value time.
const cssInvalidCustom = "\x00"

// CSS Syntax replaces NUL in the input. This prefix is internal to the
// computed-value cache, and survives inheritance without changing the
// text observed by scripts.
const cssAttrCustom = "\x00a"

// baseMatched returns the declarations matched by es, without the
// animation and transition origins.
func (es *cssElemStyle) baseMatched() []cssMatched {
	if es.base != nil {
		return es.base
	}
	return es.matched
}

// computedVals returns es's computed values and what goes with them.
func (es *cssElemStyle) computedVals() *cssVals {
	if es.vals == nil {
		es.vals = new(cssVals)
	}
	return es.vals
}

func (c *Context) cssStyleOf(n *html.Node, pseudo string) *cssElemStyle {
	st := c.cssValidateCache()
	if pseudo == "" {
		if es := st.styles[n]; es != nil {
			return es
		}
	} else if es := st.pseudoStyles[n][pseudo]; es != nil {
		return es
	}
	es := &cssElemStyle{n: n, pseudo: pseudo}
	st.putStyle(es)
	old := st.takeStale(n, pseudo)
	before := old
	if pseudo == "" && st.befores != nil {
		if b := st.befores[n]; b != nil {
			delete(st.befores, n)
			if before == nil {
				before = b
			}
		}
	}
	if old != nil && st.matchKept[n] && !st.rematch && !st.styleQueried(nil) {
		es.matched = old.baseMatched()
	} else {
		es.matched = c.cssMatch(n, pseudo)
	}
	if es.parent = c.cssParentStyle(es); es.parent != nil {
		es.env = es.parent.env
	}
	if st.anim != nil || st.transRules {
		c.cssAnimApply(st, es, before)
	}
	if old != nil && st.reuseStyle(old, es) {
		old.parent, old.matched, old.base = es.parent, es.matched, es.base // (the rules' order may be another)
		old.dropped, old.kept, old.env = false, false, es.env
		st.putStyle(old)
		return old
	}
	if pseudo == "" {
		c.cssShare(st, es)
	}
	if old != nil {
		if old.kept {
			c.cssReparent(old, es)
		}
		st.standIn(old, es)
	}
	return es
}

func (st *cssState) putStyle(es *cssElemStyle) {
	st.cleared = nil
	if es.pseudo == "" {
		st.styles[es.n] = es
		return
	}
	m := st.pseudoStyles[es.n]
	if m == nil {
		m = map[string]*cssElemStyle{}
		st.pseudoStyles[es.n] = m
	}
	m[es.pseudo] = es
}

// takeStale removes and returns the dropped style of n, if any.
func (st *cssState) takeStale(n *html.Node, pseudo string) *cssElemStyle {
	if pseudo == "" {
		es := st.staleStyles[n]
		delete(st.staleStyles, n)
		return es
	}
	es := st.stalePseudo[n][pseudo]
	delete(st.stalePseudo[n], pseudo)
	return es
}

// reuseStyle reports whether a dropped style can stand for a new one.
// Computed values only depend on the declarations that match (rules,
// presentational hints and the style attribute, each a block replaced
// when it changes) and on the inherited style; style sheet and viewport
// changes discard the dropped styles. Keeping the old style keeps its
// computed values, and the layout styles mapped from it (layout_style.go).
func (st *cssState) reuseStyle(old, es *cssElemStyle) bool {
	return old.changed == nil && st.sameInherited(old, es) && st.sameMatched(old.matched, es.matched)
}

// sameMatched reports whether two lists have the same declarations in the
// same order of the cascade, which have the same values for an element.
func (st *cssState) sameMatched(a, b []cssMatched) bool {
	if len(a) != len(b) || st.elemDep(b) {
		return false
	}
	for i := range a {
		if !a[i].same(&b[i]) {
			return false
		}
	}
	return cssSameLayers(a, b)
}

// same reports whether two lists of declarations have the same one in m and
// x. A sheet more or less gives the rules of the others another number and
// rank (order and layer). Each list is in the rules' order.
func (m *cssMatched) same(x *cssMatched) bool {
	return m.block == x.block && m.ua == x.ua && m.ctx == x.ctx && m.inline == x.inline && m.spec == x.spec && m.anim == x.anim &&
		m.prox == x.prox && (m.base == x.base || m.base != nil && x.base != nil && *m.base == *x.base)
}

// cssSameLayers reports whether the layers of the declarations of two lists
// of the same length are in the same order.
func cssSameLayers(a, b []cssMatched) bool {
	i := 0
	for i < len(a) && a[i].layer == b[i].layer {
		i++
	}
	if i == len(a) {
		return true
	}
	for i := range a {
		for j := range a[:i] {
			if cmp.Compare(a[i].layer, a[j].layer) != cmp.Compare(b[i].layer, b[j].layer) {
				return false
			}
		}
	}
	return true
}

// cssMatchedDiff returns the declarations of a that b does not have and
// those of b that a does not have: all of both when those they share are in
// another order.
func cssMatchedDiff(a, b []cssMatched) []*cssMatched {
	// Updating element.style usually changes just the final declaration
	// block. Borrow the common prefix, with no capacity for append to
	// overwrite the inputs if more matches follow a difference.
	j := 0
	for j < len(a) && j < len(b) && a[j].same(&b[j]) {
		j++
	}
	as, bs := a[:j:j], b[:j:j]
	var out []*cssMatched
	if j != len(a) || j != len(b) {
		out = make([]*cssMatched, 0, 2)
	}
	for i := j; i < len(a); i++ {
		k := j
		for k < len(b) && !a[i].same(&b[k]) {
			k++
		}
		if k == len(b) {
			out = append(out, &a[i])
			continue
		}
		for ; j < k; j++ {
			out = append(out, &b[j])
		}
		as, bs = append(as, a[i]), append(bs, b[k])
		j = k + 1
	}
	for ; j < len(b); j++ {
		out = append(out, &b[j])
	}
	if cssSameLayers(as, bs) {
		return out // (one that moved is in it twice)
	}
	out = out[:0]
	for i := range a {
		out = append(out, &a[i])
	}
	for i := range b {
		out = append(out, &b[i])
	}
	return out
}

// sameInherited reports whether es inherits the values old inherited:
// from the same parent style, or from a stand-in for it whose changed
// properties es does not inherit explicitly.
func (st *cssState) sameInherited(old, es *cssElemStyle) bool {
	if old.parent == es.parent {
		return true
	}
	si, ok := st.standIns[es.parent]
	return ok && si.old == old.parent && len(cssInherited(es.matched, si.changed)) == 0
}

// cssStandIn is a style replacing a dropped style old of the same element
// whose declarations differ only in changed, properties children do not
// read unless they inherit them explicitly (cssChildBlind). The children
// of the element then keep their styles: a class that only gives the
// element a background or a border does not restyle its subtree.
type cssStandIn struct {
	old     *cssElemStyle
	changed map[string]bool
}

// standIn records es as a stand-in for the dropped style old when it is
// one.
func (st *cssState) standIn(old, es *cssElemStyle) {
	delete(st.standIns, old) // (no chains: old is gone)
	if !st.sameInherited(old, es) {
		return
	}
	changed := map[string]bool{}
	for _, m := range cssMatchedDiff(old.matched, es.matched) {
		for _, e := range m.block.longhands() {
			if !cssChildBlind(e.name) {
				return
			}
			changed[cssFamily(e.name)] = true
		}
	}
	for name := range old.changed {
		if !cssChildBlind(name) {
			return
		}
		changed[cssFamily(name)] = true
	}
	if st.standIns == nil || len(st.standIns) >= cssMaxStale {
		st.standIns = map[*cssElemStyle]cssStandIn{}
	}
	st.standIns[es] = cssStandIn{old, changed}
}

// cssChildBlind reports whether the computed values and layout styles of
// an element's children do not depend on the element's value of prop,
// unless they inherit it explicitly: a known non-inherited property that
// does not change their display (blockification, flex and grid items) or
// the text decorations they draw.
func cssChildBlind(prop string) bool {
	info := cssProps[prop]
	if info == nil || info.inherited {
		return false // also custom properties
	}
	switch prop {
	case "display", "float", "position", "zoom", "content-visibility":
		return false
	}
	return !strings.HasPrefix(prop, "text-decoration") && !strings.HasPrefix(prop, "container")
}

// cssReparent has the styles of the elements that inherit from the element
// of old and kept theirs (cssInvalidator.styleAttr) inherit from es.
func (c *Context) cssReparent(old, es *cssElemStyle) {
	st, n := c.css, es.n
	child := func(ch *html.Node) {
		if s := st.styles[ch]; s != nil && s.parent == old {
			s.parent = es
		}
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		child(ch)
	}
	if sr := c.shadowRoots.get(n); sr != nil {
		for ch := sr.FirstChild; ch != nil; ch = ch.NextSibling {
			child(ch)
		}
	}
	if isSlot(n) {
		for _, ch := range c.slottables(n) {
			child(ch)
		}
	}
}

// cssNoShare turns style sharing off (tests compare with it).
var cssNoShare bool

// cssShareKey identifies the inputs of an element's computed values: its
// parent's values and its matched declarations.
type cssShareKey struct {
	parent  *cssVals
	env     *cssEnv
	ns      string
	matched *cssMatched // identity of the shared, immutable list (keepMatches)
	cq      *html.Node  // the nearest query container, on pages with any
}

// cssShare gives es the computed values of an element with the same
// matched declarations whose parent has the same values: it would compute
// the same ones (Blink's style sharing), so a table's rows compute their
// styles once. Values depend on the element only through its matched
// declarations and its ancestors' values (the root element, which never
// shares, ends every chain of shared parents), and are never changed in
// place: a mutation drops the styles it affects.
func (c *Context) cssShare(st *cssState, es *cssElemStyle) {
	n := es.n
	if cssNoShare || es.vals != nil || n.Type != html.ElementNode || n == documentElement(c.ownerDocument(n)) {
		return
	}
	for i := range es.matched {
		if m := &es.matched[i]; m.inline && !m.block.sharedInline {
			return // a private style, e.g. a CSSOM edit
		}
	}
	if st.elemDep(es.matched) {
		return
	}
	p := c.cssInheritParent(n)
	if p == nil {
		return
	}
	ps := c.cssStyleOf(p, "")
	k := cssShareKey{parent: ps.computedVals(), env: ps.env, ns: n.Namespace}
	if len(es.matched) != 0 {
		k.matched = &es.matched[0]
	}
	if c.cssUsesContainers(st) {
		k.cq = c.cssNearestContainer(n)
	}
	if v := st.share[k]; v != nil {
		es.vals = v
		return
	}
	if st.share == nil || len(st.share) > 2*len(st.styles)+1024 {
		st.share = map[cssShareKey]*cssVals{} // forget dropped styles'
	}
	st.share[k] = es.computedVals()
}

type cssMatchKey struct {
	order  uint64
	inline *cssDeclBlock
}

// keepMatches shares identical lists of matched declarations. They are
// immutable: a change of rules or an animation creates a new list. Rule
// order picks a candidate cheaply, but every field (including layer,
// specificity, scope proximity and base URL) has to agree before reuse.
func (st *cssState) keepMatches(ms []cssMatched) []cssMatched {
	if len(ms) == 0 {
		return nil
	}
	var key cssMatchKey
	if last := &ms[len(ms)-1]; last.inline {
		if !last.block.sharedInline {
			return slices.Clip(slices.Clone(ms))
		}
		key.inline = last.block
	}
	for i := range ms {
		key.order = key.order*16777619 + uint64(ms[i].order) + 1
	}
	if old := st.matches[key]; slices.Equal(old, ms) {
		return old
	}
	if st.matches == nil || len(st.matches) > 2*len(st.styles)+1024 {
		st.matches = map[cssMatchKey][]cssMatched{}
	}
	matched := slices.Clip(slices.Clone(ms))
	st.matches[key] = matched
	return matched
}

func (c *Context) cssMatch(n *html.Node, pseudo string) []cssMatched {
	// collected in a buffer, and kept at their size
	buf := cssMatchBufs.Get().(*[]cssMatched)
	out := c.cssMatchInto((*buf)[:0], n, pseudo)
	matched := c.css.keepMatches(out)
	clear(out)
	*buf = out[:0]
	cssMatchBufs.Put(buf)
	return matched
}

var cssMatchBufs = sync.Pool{New: func() any { return new([]cssMatched) }}

// cssMatchInto appends the declarations that match n (one of its
// pseudo-elements) to out.
func (c *Context) cssMatchInto(out []cssMatched, n *html.Node, pseudo string) []cssMatched {
	connected := c.isConnected(n)
	if n.Namespace == "svg" && pseudo == "" {
		ua := c.cssSVGUAScope()
		m := c.newSelMatcher(n, c.doc)
		for _, e := range ua.entries {
			if e.pseudo == "" && m.matchList(e.compiled, n) {
				out = append(out, cssMatched{block: e.block, ua: true, spec: e.spec, order: e.order})
			}
		}
	}
	// user agent rules (HTML elements only)
	if n.Namespace == "" {
		ua := c.cssUAScope()
		m := c.newSelMatcher(n, c.doc)
		st := c.cssState()
		buf := ua.candidatesFor(n, pseudo, st.takeCandBuf())
		for _, i := range buf {
			e := ua.entries[i]
			if e.pseudo != pseudo {
				continue
			}
			if m.matchList(e.compiled, n) {
				out = append(out, cssMatched{block: e.block, ua: true, spec: e.spec, order: e.order})
			}
		}
		st.candBuf = buf
		if pseudo == "" && n.Data == "noscript" && c.scripting {
			// HTML's rendering section: noscript { display: none !important }
			// only while scripting is enabled
			out = append(out, cssMatched{block: cssDisplayNone(), ua: true, spec: cssSpec(0, 0, 1), order: 1 << 29})
		}
		if pseudo == "" && connected {
			if b := c.cssQuirksBlock(n); b != nil {
				out = append(out, cssMatched{block: b, ua: true, spec: cssSpec(0, 0, 1), order: 1 << 29})
			}
			// presentational hints: author level, before every author rule
			if b := c.cssHintBlock(n); b != nil {
				out = append(out, cssMatched{block: b, layer: -1, order: -1})
			}
		}
	} else if n.Namespace == "svg" {
		if !connected {
			return out
		}
		// presentation attributes: author level, before every author rule
		if pseudo == "" {
			if b := c.cssHintBlock(n); b != nil {
				out = append(out, cssMatched{block: b, layer: -1, order: -1})
			}
		}
	}
	if !connected {
		return out
	}
	if st := c.css; pseudo == "" && st != nil && st.hiding != nil && st.hiddenElement(n) {
		out = append(out, cssMatched{block: cssDisplayNone(), ua: true, order: 1 << 29})
	}
	root := rootOf(n)
	sc := c.cssScopeFor(root)
	m := c.newSelMatcher(n, c.doc)
	if c.shadowHosts.get(root) != nil {
		m.host, m.hostRoot = c.shadowHosts.get(root), root
	}
	var bloom *cssBloom
	st := c.css
	buf := sc.candidatesFor(n, pseudo, st.takeCandBuf())
	defer func() { st.candBuf = buf }()
	for _, i := range buf {
		e := sc.entries[i]
		if e.pseudo != pseudo {
			continue
		}
		if e.anc != nil {
			if bloom == nil {
				bloom = c.cssAncestorBloom(c.css, n, sc.ancFeat)
			}
			if !bloom.hasAll(e.anc) {
				continue
			}
		}
		if ok, prox := c.cssEntryMatchesProx(m, e, n); ok {
			out = append(out, cssMatched{block: e.block, layer: e.layer.rank, spec: e.spec, order: e.order, base: e.base, prox: prox})
		}
	}
	// a shadow host: its shadow tree's :host rules
	if sr := c.shadowRoots.get(n); sr != nil {
		inner := c.cssScopeFor(sr)
		hm := c.newSelMatcher(n, c.doc)
		hm.host, hm.hostRoot = n, sr
		for _, i := range inner.hostIdx {
			e := inner.entries[i]
			if e.pseudo != pseudo {
				continue
			}
			if ok, prox := c.cssEntryMatchesProx(hm, e, n); ok {
				out = append(out, cssMatched{block: e.block, ctx: 1, layer: e.layer.rank, spec: e.spec, order: e.order, base: e.base, prox: prox})
			}
		}
	}
	// a slotted element: ::slotted() rules of the host's shadow tree
	if p := n.Parent; p != nil {
		if sr := c.shadowRoots.get(p); sr != nil {
			if slot := c.cssAssignedSlot(n); slot != nil {
				inner := c.cssScopeFor(sr)
				hm := c.newSelMatcher(slot, c.doc)
				hm.host, hm.hostRoot = p, sr
				for _, i := range inner.slotted {
					e := inner.entries[i]
					if e.pseudo == pseudo && c.cssSlottedMatches(hm, e, n, slot) {
						out = append(out, cssMatched{block: e.block, ctx: 1, layer: e.layer.rank, spec: e.spec, order: e.order, base: e.base})
					}
				}
			}
		}
	}
	if m.host != nil {
		if v, ok := getAttr(n, "part"); ok {
			out = c.cssMatchParts(out, n, m.host, strings.Fields(v), pseudo)
		}
	}
	// the style attribute
	if b := c.cssInlineBlock(n); b != nil && pseudo == "" {
		out = append(out, cssMatched{block: b, inline: true, layer: 1 << 30})
	}
	return out
}

func (c *Context) cssEntryMatches(m *selMatcher, e *cssEntry, n *html.Node) bool {
	ok, _ := c.cssEntryMatchesProx(m, e, n)
	return ok
}

// cssEntryMatchesProx matches an entry against n, and returns the scope
// proximity of the match (cssMatched.prox). A rule in @scope matches with
// :scope set to one of n's scoping roots, the nearest first.
func (c *Context) cssEntryMatchesProx(m *selMatcher, e *cssEntry, n *html.Node) (bool, uint16) {
	ok, prox := c.cssEntrySelMatches(m, e, n)
	if ok && e.cq != nil {
		return c.cssContainerCondMatches(e.cq, n, e.pseudo != ""), prox
	}
	return ok, prox
}

// cssEntrySelMatches is cssEntryMatchesProx without the conditions of the
// @container rules around the entry.
func (c *Context) cssEntrySelMatches(m *selMatcher, e *cssEntry, n *html.Node) (bool, uint16) {
	var prox uint16
	if e.scope == nil {
		if !m.matchList(e.compiled, n) {
			return false, 0
		}
	} else {
		top := m.scope
		// Finding the scoping roots takes matching every ancestor: rule out
		// what the selector or the element alone tells first.
		if !e.usesScope && !m.matchList(e.compiled, n) {
			return false, 0
		}
		if e.scopeSubject && !e.scope.rootIsScope {
			root := c.cssIsScopeRoot(e.scope, n, m, top)
			cssSetScope(m, top)
			if !root {
				return false, 0
			}
		}
		ok := false
		for _, r := range c.cssScopeRoots(e.scope, n, m, top) {
			if !e.usesScope {
				ok, prox = true, cssScopeProximity(r, n)
				break
			}
			cssSetScope(m, r)
			if m.matchList(e.compiled, n) {
				ok, prox = true, cssScopeProximity(r, n)
				break
			}
		}
		cssSetScope(m, top)
		if !ok {
			return false, 0
		}
	}
	return true, prox
}

// selUsesScope reports whether a selector has a :scope anywhere.
func selUsesScope(l *selectorList) bool {
	if l == nil {
		return false
	}
	for _, cs := range l.sels {
		for _, comp := range cs.comps {
			for i := range comp.simples {
				if s := &comp.simples[i]; s.kind == skPseudo && s.pc == pcScope || selUsesScope(s.list) {
					return true
				}
			}
		}
	}
	return false
}

// selSubjectIsScope reports whether all that a selector can match is the
// :scope element: each of its alternatives has a :scope in its last
// compound, itself or as all an :is() or :where() there takes.
func selSubjectIsScope(l *selectorList) bool {
	if l == nil || len(l.sels) == 0 {
		return false
	}
	for _, cs := range l.sels {
		if len(cs.comps) == 0 {
			return false
		}
		found := false
		last := cs.comps[len(cs.comps)-1]
		for i := range last.simples {
			s := &last.simples[i]
			if s.kind == skPseudo && (s.pc == pcScope || (s.pc == pcIs || s.pc == pcWhere) && selSubjectIsScope(s.list)) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// cssSetScope sets the element :scope matches.
func cssSetScope(m *selMatcher, scope *html.Node) {
	if m.scope != scope {
		m.scope = scope
		m.hasMemo = nil // :has() results may depend on it
	}
}

// cssScopeProximity is cssMatched.prox for an element and its scoping root.
func cssScopeProximity(root, n *html.Node) uint16 {
	d := 0
	for p := n; p != nil && p != root; p = p.Parent {
		d++
	}
	return uint16(0xffff - min(d, 0xfffe))
}

type cssScopeRootsKey struct {
	sc *cssScopeCond
	n  *html.Node
}

// cssScopeRoots returns the scoping roots of an @scope condition that n is
// in scope of, the nearest first: n and the ancestors that match the
// scope's start, with no element matching its limit between them and n (n
// included). The start of an @scope in another is matched with :scope set
// to a root of the outer one, which the inner root must be in scope of;
// top is the :scope of a top-level @scope's start (the document element).
func (c *Context) cssScopeRoots(sc *cssScopeCond, n *html.Node, m *selMatcher, top *html.Node) []*html.Node {
	key := cssScopeRootsKey{sc, n}
	if roots, ok := m.scopeRoots[key]; ok {
		return roots
	}
	saved := m.scope
	var roots []*html.Node
	if sc.rootIsScope {
		r := sc.owner
		if r == nil || r.Type != html.ElementNode {
			r = documentElement(c.doc)
		}
		if r != nil && containsNode(r, n) && (sc.parent == nil || len(c.cssScopeRoots(sc.parent, r, m, top)) > 0) {
			roots = append(roots, r)
		}
	} else {
		roots = c.cssStartRoots(sc, n, m, top)
		if len(roots) == 0 || len(sc.end) == 0 && c.css.pinned {
			cssSetScope(m, saved)
			return roots // (nothing worth a memo)
		}
	}
	if len(sc.end) > 0 {
		var out []*html.Node
		for _, r := range roots {
			cssSetScope(m, r)
			limited := false
			for p := n; p != nil && p != r && !limited; p = p.Parent {
				for _, l := range sc.end {
					if m.matchList(l, p) {
						limited = true
						break
					}
				}
			}
			if !limited {
				out = append(out, r)
			}
		}
		roots = out
	}
	cssSetScope(m, saved)
	if m.scopeRoots == nil {
		m.scopeRoots = map[cssScopeRootsKey][]*html.Node{}
	}
	m.scopeRoots[key] = roots
	return roots
}

// cssStartRoots returns n and its ancestors that match the start of an
// @scope, the nearest first. A layout pass, which asks for one element
// after the other, finds those of n's parent once.
func (c *Context) cssStartRoots(sc *cssScopeCond, n *html.Node, m *selMatcher, top *html.Node) []*html.Node {
	if !c.css.pinned || m.host != nil || sc.parent != nil {
		var roots []*html.Node
		for p := n; p != nil && p.Type == html.ElementNode; p = p.Parent {
			if c.cssIsScopeRoot(sc, p, m, top) {
				roots = append(roots, p)
			}
		}
		return roots
	}
	if n == nil || n.Type != html.ElementNode {
		return nil
	}
	key := cssScopeRootsKey{sc, n}
	roots, ok := c.css.startRoots[key]
	if !ok {
		roots = c.cssStartRoots(sc, n.Parent, m, top)
		if c.cssIsScopeRoot(sc, n, m, top) {
			roots = append([]*html.Node{n}, roots...)
		}
		if c.css.startRoots == nil {
			c.css.startRoots = map[cssScopeRootsKey][]*html.Node{}
		}
		c.css.startRoots[key] = roots
	}
	return roots
}

// cssIsScopeRoot reports whether p matches an @scope's start.
func (c *Context) cssIsScopeRoot(sc *cssScopeCond, p *html.Node, m *selMatcher, top *html.Node) bool {
	match := func() bool {
		for _, l := range sc.start {
			if m.matchList(l, p) {
				return true
			}
		}
		return false
	}
	if sc.parent == nil {
		cssSetScope(m, top)
		return match()
	}
	for _, pr := range c.cssScopeRoots(sc.parent, p, m, top) {
		cssSetScope(m, pr)
		if match() {
			return true
		}
	}
	return false
}

// omittedSpec is the specificity of the simple selectors matchText leaves
// out: pseudo-elements, and what follows a ::slotted() or ::part().
func (cs *cssComplexSel) omittedSpec() cssSpecificity {
	var sp cssSpecificity
	for _, comp := range cs.compounds {
		other := false
		for i := range comp.simples {
			s := &comp.simples[i]
			if s.kind == cssSelPseudoElt || other {
				sp = sp.add(s.specificity(0))
				other = other || s.name == "slotted" || s.name == "part"
			}
		}
	}
	return sp
}

// compileElsewhere compiles what the elements that the ::slotted() or
// ::part() pe of cs stands for match: its argument, and the pseudo-classes
// rest after it.
func (e *cssSelInfo) compileElsewhere(cs *cssComplexSel, pe *cssSimpleSel, rest []cssSimpleSel) {
	var comp cssCompound
	if pe.name == "slotted" {
		e.slotted = cs
		if len(pe.subs()) != 1 {
			return
		}
		comp = pe.subs()[0].compounds[0]
		comp.comb = ""
	}
	comp.simples = slices.Clip(comp.simples)
	for _, s := range rest {
		if s.kind != cssSelPseudoElt {
			comp.simples = append(comp.simples, s)
		}
	}
	var l *selectorList
	if len(comp.simples) > 0 {
		l, _ = compileSelector((&cssComplexSel{compounds: []cssCompound{comp}}).matchText())
	}
	if pe.name == "slotted" {
		e.slotArg = l
	} else {
		e.part, e.partSel = cssIdents(pe.arguments()), l
	}
}

// cssSlottedMatches matches a ::slotted() rule against an element in slot;
// m matches for the slot's tree.
func (c *Context) cssSlottedMatches(m *selMatcher, e *cssEntry, n, slot *html.Node) bool {
	return e.slotArg != nil && m.matchList(e.compiled, slot) && c.newSelMatcher(n, c.doc).matchList(e.slotArg, n)
}

// cssMatchParts adds the ::part() declarations that match n, an element of
// the shadow tree of host with the part names: those of the rules of the
// host's tree, of the trees around it as far as each host exports the part
// (exportparts), and :host::part() in these shadow trees.
func (c *Context) cssMatchParts(out []cssMatched, n, host *html.Node, names []string, pseudo string) []cssMatched {
	for ctx := 0; host != nil && len(names) > 0; ctx-- {
		tree := rootOf(host)
		outer := c.shadowHosts.get(tree)
		for _, in := range [...]struct {
			root, host *html.Node // the scope's tree and its host
			ctx        int
		}{{c.shadowRoots.get(host), host, ctx}, {tree, outer, ctx - 1}} {
			sc := c.cssScopeFor(in.root)
			var m *selMatcher
			for _, i := range sc.parts {
				e := sc.entries[i]
				if e.pseudo != pseudo || ctx-in.ctx == 0 && !e.host || !cssAllIn(e.part, names) {
					continue
				}
				if m == nil {
					m = c.newSelMatcher(host, c.doc)
					if in.host != nil {
						m.host, m.hostRoot = in.host, in.root
					}
				}
				if e.partSel != nil && !c.newSelMatcher(n, c.doc).matchList(e.partSel, n) {
					continue
				}
				if ok, prox := c.cssEntryMatchesProx(m, e, host); ok {
					out = append(out, cssMatched{block: e.block, ctx: in.ctx, layer: e.layer.rank, spec: e.spec, order: e.order, base: e.base, prox: prox})
				}
			}
		}
		names = cssExportedParts(attr(host, "exportparts"), names)
		host = outer
	}
	return out
}

func cssAllIn(list, names []string) bool {
	for _, v := range list {
		if !slices.Contains(names, v) {
			return false
		}
	}
	return true
}

// cssExportedParts returns the names an exportparts attribute gives the
// parts names outside: "inner: outer", or the name itself.
func cssExportedParts(v string, names []string) []string {
	var out []string
	if v == "" {
		return out
	}
	for _, item := range strings.Split(v, ",") {
		inner, outer, ok := strings.Cut(item, ":")
		inner = strings.TrimSpace(inner)
		if !ok {
			outer = inner
		}
		if outer = strings.TrimSpace(outer); outer != "" && slices.Contains(names, inner) {
			out = append(out, outer)
		}
	}
	return out
}

// cssAssignedSlot finds the slot a host's child is assigned to.
func (c *Context) cssAssignedSlot(n *html.Node) *html.Node {
	p := n.Parent
	if p == nil {
		return nil
	}
	sr := c.shadowRoots.get(p)
	if sr == nil {
		return nil
	}
	return c.assignedSlot(n) // named or manual assignment (shadow.go)
}

// styleVerdict is what a policy says about a style attribute's text.
type styleVerdict struct {
	text    string
	allowed bool
}

// styleAttr is n's style attribute, "" if the policy does not allow it: one
// of the markup or that setAttribute set, as opposed to what scripts do
// through the CSSOM (allowStyle).
func (c *Context) styleAttr(n *html.Node) string {
	s := attr(n, "style")
	if s == "" || len(c.cspList()) == 0 {
		return s
	}
	v, ok := c.styleAttrs.lookup(n)
	if !ok || v.text != s {
		v = styleVerdict{s, c.inlineAllowed(inlineCode{directive: "style-src-attr", refused: "apply inline style", src: s, node: n})}
		c.styleAttrs.set(n, v)
	}
	if !v.allowed {
		return ""
	}
	return s
}

// allowStyle allows n the style attribute s, whatever the policy says.
func (c *Context) allowStyle(n *html.Node, s string) {
	if len(c.policy().csp) > 0 {
		c.styleAttrs.set(n, styleVerdict{s, true})
	}
}

// setStyleText sets n's style attribute as a script does with style.cssText.
func (c *Context) setStyleText(n *html.Node, s string) {
	c.allowStyle(n, s)
	c.setAttribute(n, "style", s)
}

// cssInlineBlock returns the parsed style attribute of n.
func (c *Context) cssInlineBlock(n *html.Node) *cssDeclBlock {
	s := c.styleAttr(n)
	if s == "" {
		return nil
	}
	st := c.cssState()
	if ic := st.inline.get(n); ic != nil && ic.text == s {
		return ic.block
	}
	// Repeated rows and icons often carry exactly the same declarations.
	// Share only immutable blocks parsed from the original attribute.
	// CSSOM edits install a private block that can hold more precision
	// than the serialized text (cssStyleDecl.changed).
	key := cssInlineKey{s, c.cssQuirksMode(n)}
	if len(s) <= 1024 {
		if ic := st.inlineRules[key]; ic != nil {
			st.inline.set(n, ic)
			return ic.block
		}
	}
	ic := &cssInlineCache{text: s, block: cssParseInlineStyle(s, key.quirks)}
	if len(s) <= 1024 {
		if st.inlineRules == nil || len(st.inlineRules) >= 256 {
			st.inlineRules = make(map[cssInlineKey]*cssInlineCache)
		}
		ic.block.sharedInline = true
		st.inlineRules[key] = ic
	}
	st.inline.set(n, ic)
	return ic.block
}

// ---------------------------------------------------------------------------
// The cascade

type cssWinner struct {
	value     string
	important bool
	m         *cssMatched
	found     bool
	shorthand string
	raw       string
}

// cssKey orders declarations: a greater key wins.
type cssKey struct {
	tier   int
	ctx    int
	inline int
	layer  int
	spec   cssSpecificity
	prox   uint16 // scope proximity, after specificity (css-cascade-6)
	order  int
}

func (a cssKey) less(b cssKey) bool {
	if a.tier != b.tier {
		return a.tier < b.tier
	}
	if a.ctx != b.ctx {
		return a.ctx < b.ctx
	}
	if a.inline != b.inline {
		return a.inline < b.inline
	}
	if a.layer != b.layer {
		return a.layer < b.layer
	}
	if a.spec != b.spec {
		return a.spec < b.spec
	}
	if a.prox != b.prox {
		return a.prox < b.prox
	}
	return a.order < b.order
}

func cssKeyOf(m *cssMatched, important bool) cssKey {
	k := cssKey{spec: m.spec, prox: m.prox, order: m.order}
	switch {
	case m.anim == cssOriginAnimation:
		k.tier = 2
		return k
	case m.anim == cssOriginTransition:
		k.tier = 5
		return k
	case m.ua && !important:
		k.tier = 0
	case !m.ua && !important:
		k.tier = 1
	case !m.ua && important:
		k.tier = 3
	default:
		k.tier = 4
	}
	if important {
		k.ctx = m.ctx
		k.layer = -m.layer
	} else {
		k.ctx = -m.ctx
		k.layer = m.layer
	}
	if m.inline {
		k.inline = 1
	}
	return k
}

// cascaded finds the winning declaration of a longhand (or custom property).
// below, when set, only considers declarations with a smaller key
// (revert-rule/revert-layer).
func (es *cssElemStyle) cascaded(prop string, below *cssKey, layerOnly bool) (cssDecl, cssKey, *cssMatched, bool) {
	var best cssDecl
	var bestKey cssKey
	var bestM *cssMatched
	found := false
	for i := range es.matched {
		m := &es.matched[i]
		ex, ok := m.block.lookup(prop)
		if !ok {
			continue
		}
		k := cssKeyOf(m, ex.important)
		if below != nil {
			if layerOnly {
				// revert-layer: an earlier layer (or origin)
				kk := k
				kk.spec, kk.order = 0, 0
				bb := *below
				bb.spec, bb.order = 0, 0
				if !kk.less(bb) {
					continue
				}
			} else if !k.less(*below) {
				continue
			}
		}
		if !found || bestKey.less(k) {
			best, bestKey, bestM, found = ex, k, m, true
		}
	}
	return best, bestKey, bestM, found
}

// lookup returns the declaration of a longhand in a block, expanding
// shorthands kept whole (cached per block version).
func (b *cssDeclBlock) lookup(prop string) (cssDecl, bool) {
	i := b.index(prop)
	if i < 0 {
		return cssDecl{}, false
	}
	return b.expandedList[i], true
}

// shared fills the caches of a block that pages share: they use it at the
// same time.
func (b *cssDeclBlock) shared() *cssDeclBlock {
	b.varNames() // (and longhands)
	return b
}

// shared fills the caches of a scope that pages share.
func (sc *cssScope) shared() *cssScope {
	for _, e := range sc.entries {
		if e.block != nil {
			e.block.shared()
		}
	}
	sc.refIndex()
	return sc
}

// longhands returns the declarations of a block with shorthands kept
// whole expanded (cached per block version).
func (b *cssDeclBlock) longhands() []cssDecl {
	if b.expandedList == nil {
		b.expand()
	}
	return b.expandedList
}

func (b *cssDeclBlock) index(prop string) int {
	if b.expandedList == nil {
		b.expand()
	}
	if b.expandedIndex != nil {
		if i, ok := b.expandedIndex[prop]; ok {
			return i
		}
	} else {
		for i := range b.expandedList {
			if b.expandedList[i].name == prop {
				return i
			}
		}
	}
	return -1
}

func (b *cssDeclBlock) expand() {
	// cssBlockPut has already resolved duplicates and importance.
	// A shorthand can introduce new duplicates, so only in that case
	// build a separate list.
	b.expandedList = b.decls
	for i := range b.decls {
		d := &b.decls[i]
		if d.pending == nil && cssWholeShorthands[d.name] != nil {
			b.expandShorthands(i)
			break
		}
	}
	if b.expandedList == nil {
		b.expandedList = []cssDecl{}
	}
	if len(b.expandedList) > 4 && b.expandedIndex == nil {
		b.expandedIndex = make(map[string]int, len(b.expandedList))
		for i := range b.expandedList {
			b.expandedIndex[b.expandedList[i].name] = i
		}
	}
	for i := range b.expandedList {
		if name := b.expandedList[i].name; svgPropNames[name] {
			b.svg = append(b.svg, name)
		}
	}
}

func (b *cssDeclBlock) expandShorthands(first int) {
	// Reserve the longhands up front. Declarations before first are
	// already longhands. Duplicates can reduce the final count.
	n := len(b.decls)
	for i := first; i < len(b.decls); i++ {
		d := &b.decls[i]
		if longs := cssWholeShorthands[d.name]; d.pending == nil && len(longs) > 1 {
			n += len(longs) - 1
		}
	}
	n = min(n, len(b.decls)+len(cssProps))
	b.expandedList = make([]cssDecl, 0, n)
	b.expandedIndex = make(map[string]int, n)
	put := func(d cssDecl) {
		if i, ok := b.expandedIndex[d.name]; ok {
			l := b.expandedList
			if l[i].important && !d.important {
				return
			}
			// The later declaration moves to the end. Order decides
			// between a longhand and its logical twin (cssDeclFor).
			copy(l[i:], l[i+1:])
			l[len(l)-1] = d
			for j := i; j < len(l); j++ {
				b.expandedIndex[l[j].name] = j
			}
			return
		}
		b.expandedIndex[d.name] = len(b.expandedList)
		b.expandedList = append(b.expandedList, d)
	}
	for _, d := range b.decls {
		if d.pending != nil || cssWholeShorthands[d.name] == nil {
			put(d)
			continue
		}
		if cssHasSubstText(d.value) {
			pending := &cssPending{name: d.name, text: d.value}
			for _, l := range cssLeafLonghands(d.name) {
				put(cssDecl{name: l, important: d.important, pending: pending})
			}
			continue
		}
		if exp, ok := cssExpandWholeText(d.name, d.value); ok {
			for _, kv := range exp {
				put(cssDecl{name: kv[0], value: kv[1], important: d.important})
			}
		}
	}
}

// cssBlockAnimates reports whether a block declares animations.
func cssBlockAnimates(b *cssDeclBlock) bool {
	for _, d := range b.decls {
		if d.animates() {
			return true
		}
	}
	return false
}

// cssLowerASCII lowercases ASCII letters, without allocating when there are
// none.
func cssLowerASCII(s string) string {
	for i := 0; i < len(s); i++ {
		if c := s[i]; 'A' <= c && c <= 'Z' {
			b := []byte(s)
			for j := i; j < len(b); j++ {
				if c := b[j]; 'A' <= c && c <= 'Z' {
					b[j] = c + 'a' - 'A'
				}
			}
			return string(b)
		}
	}
	return s
}

// takeCandBuf lends the scratch buffer of candidates (a nested match, if
// any, allocates its own).
func (st *cssState) takeCandBuf() []int {
	b := st.candBuf
	st.candBuf = nil
	return b[:0]
}
