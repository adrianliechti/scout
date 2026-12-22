package browser

import (
	"errors"
	"net/url"
	"sync"
	"sync/atomic"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/adblock"
)

// ContentBlocker filters subresource requests and hides page elements.
// Its zero value lets everything through. Browsers can share one blocker.
type ContentBlocker struct {
	current atomic.Pointer[contentRules]
}

type contentRules struct {
	*adblock.Rules
	once      sync.Once
	selectors [][]*cssComplexSel // parsed once, including for sites with exceptions
	generic   *cssScope          // shared by documents with no site-specific rules
}

// SetLists replaces the active filters with the combined text of the
// supplied Adblock Plus lists, one string per list. Call with no lists
// to turn filtering off. Changes affect subsequent requests and newly
// styled documents. It is safe to call while pages are using the blocker.
func (b *ContentBlocker) SetLists(lists ...string) {
	if len(lists) == 0 {
		b.current.Store(nil)
		return
	}
	b.current.Store(&contentRules{Rules: adblock.Parse(lists...)})
}

var errBlocked = errors.New("net::ERR_BLOCKED_BY_CLIENT")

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
	case "Stylesheet":
		kind = adblock.Stylesheet
	case "Font":
		kind = adblock.Font
	case "Media":
		kind = adblock.Media
	case "XHR", "Fetch", "EventSource":
		kind = adblock.XHR
	case "Ping":
		kind = adblock.Ping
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
	e := f.Elements(u)
	if e == nil {
		return
	}
	st.hiding = e
	if len(e.Generic)+len(e.Specific) == 0 {
		return
	}
	if len(e.Generic) > 0 {
		f.once.Do(func() {
			for _, text := range e.Generic {
				f.selectors = append(f.selectors, hidingSelectors(text))
			}
			// Compile all the selectors before sharing them with other pages.
			f.generic = f.hidingScope(&adblock.Elements{Generic: e.Generic})
		})
		if len(e.Specific)+len(e.Exceptions) == 0 {
			st.ua = f.generic
			return
		}
	}
	st.ua = f.hidingScope(e)
}

// Only parse a selector. A list cannot supply declarations, imports or scripts.
func hidingSelectors(text string) []*cssComplexSel {
	if sl, ok := cssParseSelectorList(cssParseComponents(text), false); ok {
		return sl.list
	}
	return nil
}

func (f *contentRules) hidingScope(e *adblock.Elements) *cssScope {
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
	return sc.shared()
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
