package browser

import (
	"slices"
	"strings"
	"time"

	"github.com/adrianliechti/scout/html"
)

// SetCookieConsent opts into Scout's automatic cookie prompt handling.
// It is independent of list subscriptions. Disabling it also cancels
// pending decisions on open pages. Enable it before navigating.
func (b *ContentBlocker) SetCookieConsent(enabled bool) { b.consent.Store(enabled) }

// Look for buttons once after parsing, then only in changed subtrees.
// No injected script, polling timer or work in the style matcher. Batch
// the candidates so a later Reject button wins over an earlier Accept.
type cookiePrompt struct {
	buttons []*html.Node
}

func (c *Context) watchCookiePrompts() {
	b := c.page.b.opts.ContentBlocker
	if b == nil || !b.consent.Load() || !c.scripting || c.url == nil || (c.url.Scheme != "http" && c.url.Scheme != "https") {
		return
	}
	c.cookiePrompt = new(cookiePrompt)
	c.cookieButtons(c.doc)
}

func (c *Context) cookieMutation(rec *mutationRecord) {
	if !c.page.b.opts.ContentBlocker.consent.Load() {
		c.cookiePrompt = nil
		return
	}
	n := rec.target
	switch rec.typ {
	case "childList":
		for _, added := range rec.added {
			if isElement(added) {
				c.cookieButtons(added)
			}
		}
	case "attributes":
		switch rec.attrName {
		case "id", "class", "hidden", "open", "style", "aria-hidden", "inert":
			if cookieContainer(n) {
				c.cookieButtons(n)
				return
			}
		case "disabled", "aria-disabled", "aria-label", "value", "role":
		default:
			return
		}
	case "characterData":
		n = n.Parent
	}
	// A button's label may be added or edited in a separate step.
	for i := 0; i < 4 && isElement(n); i++ {
		if cookieControl(n) {
			c.cookieButton(n)
			break
		}
		n = n.Parent
	}
}

func (c *Context) cookieButtons(n *html.Node) {
	if n.Type == html.ElementNode {
		if cookieControl(n) {
			c.cookieButton(n)
		}
		if root := c.shadowRoots.get(n); root != nil {
			c.cookieButtons(root)
		}
	}
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		if isElement(child) {
			c.cookieButtons(child)
		}
	}
}

func cookieControl(n *html.Node) bool {
	if n.Namespace != "" {
		return false
	}
	switch n.Data {
	case "button":
		return true
	case "input":
		return strings.EqualFold(attr(n, "type"), "button")
	case "div", "span":
		return attr(n, "role") == "button"
	}
	return false
}

func (c *Context) cookieButton(n *html.Node) {
	p := c.cookiePrompt
	if len(p.buttons) >= 32 || cookieAction(n) == 0 || slices.Contains(p.buttons, n) || !c.inCookiePrompt(n) {
		return
	}
	if len(p.buttons) == 0 {
		c.queueTask(200*time.Millisecond, c.dismissCookies)
	}
	p.buttons = append(p.buttons, n)
}

func (c *Context) dismissCookies() {
	p := c.cookiePrompt
	if p == nil || !c.page.b.opts.ContentBlocker.consent.Load() {
		c.cookiePrompt = nil
		return
	}
	var best *html.Node
	rank := 0
	for _, n := range p.buttons {
		action := cookieAction(n)
		if action <= rank || !c.isConnected(n) || !c.inCookiePrompt(n) || !c.cookieClickable(n) {
			continue
		}
		best, rank = n, action
	}
	p.buttons = nil
	if best != nil {
		c.cookiePrompt = nil // at most one untrusted click in a document
		c.clickFromScript(best)
	}
}

func (c *Context) cookieClickable(n *html.Node) bool {
	if !cookieControl(n) || c.isDisabled(n) || hasAttr(n, "disabled") || attr(n, "aria-disabled") == "true" {
		return false
	}
	// Do not submit a form or follow a link on the user's behalf.
	if isTag(n, "button") && !strings.EqualFold(attr(n, "type"), "button") && c.formOwner(n) != nil {
		return false
	}
	if !c.IsVisible(n) || c.cssProp(n, "visibility") != "visible" || c.cssProp(n, "pointer-events") == "none" {
		return false
	}
	for p := n; p != nil; p = c.cssInheritParent(p) {
		if hasAttr(p, "hidden") || hasAttr(p, "inert") || attr(p, "aria-hidden") == "true" || isTag(p, "a") || c.cssProp(p, "opacity") == "0" {
			return false
		}
	}
	return true
}

func (c *Context) inCookiePrompt(n *html.Node) bool {
	for i := 0; i < 16 && n != nil && !isTag(n, "body", "html"); i++ {
		if cookieContainer(n) {
			return true
		}
		if isTag(n, "dialog") || attr(n, "role") == "dialog" || attr(n, "role") == "alertdialog" {
			if strings.Contains(strings.ToLower(attr(n, "aria-label")+" "+textContent(n)), "cookie") {
				return true
			}
		}
		if n.Parent != nil {
			n = n.Parent
		} else {
			n = c.shadowHosts.get(n)
		}
	}
	return false
}

func cookieContainer(n *html.Node) bool {
	if !isElement(n) || isTag(n, "html", "body") {
		return false
	}
	for _, a := range n.Attr {
		switch a.Key {
		case "id", "class", "data-testid", "data-cy", "aria-label":
			v := strings.ToLower(a.Val)
			if strings.Contains(v, "cookie") {
				for _, keyword := range []string{"banner", "notice", "consent", "popup", "prompt", "modal", "dialog", "message", "alert", "cookiebar", "cookie-bar", "cookie_bar", "cookiebot", "cookiescript", "cookieyes"} {
					if strings.Contains(v, keyword) {
						return true
					}
				}
			}
			for _, cmp := range []string{"onetrust-", "didomi-", "usercentrics-", "qc-cmp2-", "cc-window", "gdpr-consent", "consent-banner", "consent-dialog", "consent-modal", "consent-popup"} {
				if strings.Contains(v, cmp) {
					return true
				}
			}
		}
	}
	return false
}

// Use complete labels within cookie prompts. A generic "OK", "continue",
// "agree" or "save" might approve something unrelated to cookies.
func cookieAction(n *html.Node) int {
	label := attr(n, "value")
	if !isTag(n, "input") {
		label = textContent(n)
	}
	if strings.TrimSpace(label) == "" {
		label = attr(n, "aria-label")
	}
	if len(label) > 128 {
		return 0
	}
	switch strings.ToLower(strings.Join(strings.Fields(label), " ")) {
	case "reject all", "reject all cookies", "reject optional cookies", "decline all", "decline all cookies", "decline", "reject",
		"alle ablehnen", "alle cookies ablehnen", "ablehnen", "optionale cookies ablehnen",
		"tout refuser", "refuser tout", "refuser tous les cookies", "continuer sans accepter",
		"rifiuta tutti", "rifiuta tutti i cookie", "rifiuta", "rechazar todo", "rechazar todas", "alles weigeren":
		return 3
	case "necessary only", "only necessary", "necessary cookies only", "only necessary cookies", "accept necessary cookies only",
		"essential only", "essential cookies only", "only essential cookies", "allow only necessary cookies", "use necessary cookies only",
		"nur notwendige", "nur notwendige cookies", "nur erforderliche cookies", "nur essenzielle cookies", "nur notwendige akzeptieren",
		"uniquement les cookies nécessaires", "solo necessari", "solo cookie necessari", "solo necesarias":
		return 2
	case "accept all", "accept all cookies", "allow all cookies", "accept cookies", "allow all",
		"alle akzeptieren", "alle cookies akzeptieren", "alle zulassen", "tout accepter", "accepter tous les cookies",
		"accetta tutti", "accetta tutti i cookie", "aceptar todo", "aceptar todas", "alles accepteren":
		return 1
	}
	return 0
}
