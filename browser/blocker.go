package browser

import (
	"hash/maphash"
	"net/url"
	"strings"
	"sync/atomic"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/adblock"
)

// ContentBlocker filters subresource requests and hides page elements.
// Its zero value lets everything through. Browsers can share one blocker.
type ContentBlocker struct {
	current atomic.Pointer[contentRules]
	consent atomic.Bool
}

// ContentStyles adds static page layout fixes alongside hiding rules.
// Match returns the CSS for a hostname and must be safe for concurrent use.
type ContentStyles struct {
	CSS   string
	Match func(host string) string
}

type contentRules struct {
	*adblock.Rules
	styles    *ContentStyles
	selectors [][]*cssComplexSel // parsed once, including for sites with exceptions
	generic   *cssScope          // shared by documents with no site-specific rules
	seed      maphash.Seed
	sites     [8]atomic.Pointer[siteStyle] // bounded, discarded when lists change
}

type siteStyle struct {
	key    adblock.ElementKey
	hiding *adblock.Elements
	ua     *cssScope
}

// SetLists replaces the active filters with the combined text of the
// supplied Adblock Plus lists, one string per list. Call with no lists
// to turn filtering off. Changes affect subsequent requests and newly
// styled documents. It is safe to call while pages are using the blocker.
func (b *ContentBlocker) SetLists(lists ...string) {
	b.SetFilters(lists, nil)
}

// SetFilters atomically replaces the lists and optional content styles.
// The caller must not change styles after installing them.
func (b *ContentBlocker) SetFilters(lists []string, styles *ContentStyles) {
	if len(lists) == 0 && styles == nil {
		b.current.Store(nil)
		return
	}
	f := &contentRules{Rules: adblock.Parse(lists...), styles: styles, seed: maphash.MakeSeed()}
	// Build the shared selector index on the caller's update goroutine,
	// away from the first page's render and mutation hooks.
	generic := f.GenericSelectors()
	if len(generic) > 0 || styles != nil {
		f.selectors = make([][]*cssComplexSel, len(generic))
		for i, text := range generic {
			f.selectors[i] = hidingSelectors(text)
		}
		f.generic = f.hidingScope(&adblock.Elements{Generic: generic}, "", true)
	}
	b.current.Store(f)
}

func (b *ContentBlocker) blocks(r *resourceRequest, target *url.URL) bool {
	if b == nil || r.dest == "document" || r.typ == "Preflight" {
		return false
	}
	f := b.current.Load()
	if f == nil || target == nil {
		return false
	}
	switch target.Scheme {
	case "http", "https", "ws", "wss":
	default:
		return false
	}
	kind := adblock.Other
	switch r.typ {
	case "Document":
		kind = adblock.Subdocument
		if r.dest == "object" || r.dest == "embed" {
			kind = adblock.Object
		}
	case "Script":
		kind = adblock.Script
	case "Image":
		kind = adblock.Image
		if r.dest == "object" || r.dest == "embed" {
			kind = adblock.Object
		}
	case "Stylesheet":
		kind = adblock.Stylesheet
	case "Font":
		kind = adblock.Font
	case "Media":
		kind = adblock.Media
	case "XHR", "Fetch", "EventSource":
		kind = adblock.XHR
	case "Ping", "Beacon":
		kind = adblock.Ping
	case "Popup":
		kind = adblock.Popup
	case "WebSocket":
		kind = adblock.WebSocket
	}
	return f.Blocks(target, r.initiator, kind)
}

// The hiding rules are part of the user agent style, outside the DOM and
// its styleSheets. This also handles elements a script inserts later.
func (b *ContentBlocker) styles(st *cssState, u *url.URL) {
	f := b.current.Load()
	if f == nil || u == nil || u.Scheme != "http" && u.Scheme != "https" {
		return
	}
	key := f.ElementKey(u)
	if key.SkipAll {
		return
	}
	slot := &f.sites[maphash.Comparable(f.seed, key)%uint64(len(f.sites))]
	style := slot.Load()
	if style == nil || style.key != key {
		style = f.siteStyle(key)
		slot.Store(style)
	}
	st.hiding, st.ua = style.hiding, style.ua
}

func (f *contentRules) siteStyle(key adblock.ElementKey) *siteStyle {
	var css string
	if f.styles != nil && f.styles.Match != nil {
		css = f.styles.Match(key.Host)
	}
	e := f.ElementsFor(key)
	s := &siteStyle{key: key, hiding: e}
	if e == nil {
		e = &adblock.Elements{}
	}
	if css == "" && len(e.Specific)+len(e.Exceptions) == 0 {
		if !key.SkipGeneric {
			s.ua = f.generic
		}
	} else {
		s.ua = f.hidingScope(e, css, !key.SkipGeneric)
	}
	return s
}

// Only parse a selector. A list cannot supply declarations, imports or scripts.
func hidingSelectors(text string) []*cssComplexSel {
	if sl, ok := cssParseSelectorList(cssParseComponents(text), false); ok {
		return sl.list
	}
	return nil
}

func (f *contentRules) hidingScope(e *adblock.Elements, css string, generic bool) *cssScope {
	defaultUAScope() // fill the shared user agent sheet's selector caches first
	sc := cssCompileScope(nil, nil, []*cssSheet{cssUserAgentSheet()}, true)
	cc := cssCompiler{sc: sc, ua: true, order: sc.order}
	for i, text := range e.Generic {
		if !e.Exceptions[text] {
			cc.addBlockSels(f.selectors[i], cssDisplayNone(), nil, sc.layers, nil, nil)
		}
	}
	for _, text := range e.Specific {
		if !e.Exceptions[text] {
			cc.addBlockSels(hidingSelectors(text), cssDisplayNone(), nil, sc.layers, nil, nil)
		}
	}
	if generic && f.styles != nil {
		cc.contentCSS(f.styles.CSS)
	}
	cc.contentCSS(css)
	return sc.shared()
}

// Accept only static layout declarations. Never load imports, fonts,
// external images, or other resources on behalf of a filter.
func (cc *cssCompiler) contentCSS(css string) {
	if css == "" {
		return
	}
	sheet := &cssSheet{ua: true, loaded: true}
	for _, r := range cssParseSheetText(sheet, css) {
		if r.kind != cssRuleStyle {
			continue
		}
		var block cssDeclBlock
		for _, d := range r.decls.decls {
			switch d.name {
			case "display", "visibility", "overflow", "overflow-x", "overflow-y", "height", "min-height", "max-height", "width", "max-width",
				"pointer-events", "position", "opacity", "top", "left", "bottom", "right", "margin", "margin-top", "margin-right", "margin-left",
				"padding", "padding-top", "padding-right", "padding-bottom", "z-index", "touch-action", "border-top", "overscroll-behavior":
				if !strings.ContainsAny(d.value, "()") {
					block.decls = append(block.decls, d)
				}
			}
		}
		if len(block.decls) != 0 {
			cc.addBlockSels(r.resolvedSelectors(nil), &block, sheet, cc.sc.layers, nil, nil)
		}
	}
}

// Single ids and classes make up tens of thousands of generic rules.
// Look them up directly instead of compiling a selector for each.
func (st *cssState) hiddenElement(n *html.Node) bool {
	for _, a := range n.Attr {
		if a.Namespace == "" && st.hides(n.Data, a.Key, a.Val) {
			return true
		}
	}
	return false
}

func (st *cssState) hides(tag, name, value string) bool {
	if value == "" {
		return false
	}
	switch name {
	case "id":
		return st.hiding.Hides("#" + value)
	case "href":
		return st.hiding.HidesLink(tag, value)
	case "class":
		hidden := false
		cssEachToken(value, func(tok string) {
			hidden = hidden || st.hiding.Hides("."+tok)
		})
		return hidden
	}
	return false
}
