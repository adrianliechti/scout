package browser

import (
	"strings"

	"github.com/adrianliechti/scout/html"
)

// Sandboxing (HTML 7.1.5): what an <iframe sandbox> or a policy's sandbox
// directive takes from a document. A document's flags are fixed when it is
// created: those of its frame, of the document that embeds or opened it,
// and of its own policy.

type sandboxFlags uint16

const (
	sandboxNavigation   sandboxFlags = 1 << iota // navigate other browsing contexts than its own and those in it
	sandboxTopNav                                // navigate the top-level one
	sandboxTopNavUser                            // with user activation
	sandboxPopups                                // open windows
	sandboxOrigin                                // be of its origin
	sandboxForms                                 // submit forms
	sandboxScripts                               // run scripts
	sandboxModals                                // show dialogs, print
	sandboxDownloads                             // download files
	sandboxPopupsEscape                          // open windows that are not sandboxed
	sandboxEverything   = 1<<iota - 1
)

// Sandbox is the sandboxing that a window has from the sandboxed document
// that opened it (WindowOpenEvent). The zero value takes nothing away.
type Sandbox struct{ flags sandboxFlags }

// SetSandbox sandboxes the documents that the page shows from now on.
func (p *Page) SetSandbox(s Sandbox) { p.sandbox.Store(uint32(s.flags)) }

var sandboxTokens = map[string]sandboxFlags{
	"allow-top-navigation":                    sandboxTopNav | sandboxTopNavUser,
	"allow-top-navigation-by-user-activation": sandboxTopNavUser,
	"allow-popups":                            sandboxPopups,
	"allow-same-origin":                       sandboxOrigin,
	"allow-forms":                             sandboxForms,
	"allow-scripts":                           sandboxScripts,
	"allow-modals":                            sandboxModals,
	"allow-downloads":                         sandboxDownloads,
	"allow-popups-to-escape-sandbox":          sandboxPopupsEscape,
}

// parseSandbox parses a sandboxing directive: the attribute's value.
func parseSandbox(v string) sandboxFlags {
	flags := sandboxFlags(sandboxEverything)
	for _, t := range strings.Fields(strings.ToLower(v)) {
		flags &^= sandboxTokens[t]
	}
	return flags
}

// sandboxOf is the flags the <iframe sandbox> attribute gives the documents
// of the element n.
func sandboxOf(n *html.Node) sandboxFlags {
	if n == nil || !isTag(n, "iframe") {
		return 0
	}
	if v, ok := getAttr(n, "sandbox"); ok {
		return parseSandbox(v)
	}
	return 0
}

// sandboxFor is the flags of a new document in f, its policy's aside.
func (f *frame) sandboxFor() sandboxFlags {
	flags := f.sandbox | sandboxOf(f.element)
	if f.parent != nil && f.parent.ctx != nil {
		flags |= f.parent.ctx.sandbox
	}
	return flags
}

// sandboxed reports whether c's document is sandboxed without the keyword
// that allows what flag stands for.
func (c *Context) sandboxed(flag sandboxFlags) bool { return c.sandbox&flag != 0 }

// scriptsSandboxed reports whether c's sandbox keeps its scripts from
// running, and tells the console what did not run.
func (c *Context) scriptsSandboxed(what string) bool {
	if !c.sandboxed(sandboxScripts) {
		return false
	}
	c.consoleError("Blocked " + what + " in '" + c.href() + "' because the document's frame is sandboxed and the 'allow-scripts' permission is not set.")
	return true
}

// mayNavigate reports whether the sandbox of the document c allows it to
// navigate f (HTML's "allowed by sandboxing to navigate").
func (c *Context) mayNavigate(f *frame) bool {
	own := c.bctx()
	if c.sandbox == 0 || f == own || own == nil {
		return true
	}
	for a := f.parent; a != nil; a = a.parent {
		if a == own {
			return true // a frame in c
		}
	}
	if f == own.top() {
		if !c.sandboxed(sandboxTopNav) {
			return true
		}
		if _, active := c.activationState(); active && !c.sandboxed(sandboxTopNavUser) {
			return true
		}
		c.consoleError("Unsafe attempt to initiate navigation for frame with URL '" + f.href() + "' from frame with URL '" + c.href() + "'. The frame attempting navigation of the top-level window is sandboxed, but the flag of 'allow-top-navigation' or 'allow-top-navigation-by-user-activation' is not set.")
		return false
	}
	if f.parent == nil && f.opener == own && f.popup {
		return true // a window that c opened
	}
	if c.sandboxed(sandboxNavigation) {
		c.consoleError("Unsafe attempt to initiate navigation for frame with URL '" + f.href() + "' from frame with URL '" + c.href() + "'. The frame attempting navigation is sandboxed, and is therefore disallowed from navigating its ancestors.")
		return false
	}
	return true
}

// href is the URL of the document that f shows.
func (f *frame) href() string {
	if f.ctx == nil {
		return "about:blank"
	}
	return f.ctx.href()
}

// popupSandbox is the flags that the documents of a window opened by c get.
func (c *Context) popupSandbox() sandboxFlags {
	if c.sandboxed(sandboxPopupsEscape) {
		return c.sandbox
	}
	return 0
}

// mayOpenPopup reports whether c's sandbox lets it open windows.
func (c *Context) mayOpenPopup(url string) bool {
	if !c.sandboxed(sandboxPopups) {
		return true
	}
	c.consoleError("Blocked opening '" + url + "' in a new window because the request was made in a sandboxed frame whose 'allow-popups' permission is not set.")
	return false
}

// mayShowDialog reports whether c's sandbox lets it show the dialog of the
// named function.
func (c *Context) mayShowDialog(name string) bool {
	if !c.sandboxed(sandboxModals) {
		return true
	}
	c.consoleError("Ignored call to '" + name + "()'. The document is sandboxed, and the 'allow-modals' keyword is not set.")
	return false
}
