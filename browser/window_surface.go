package browser

import (
	"net/http"
	"strings"

	"github.com/adrianliechti/scout/js"
)

// The global object's own properties as Chrome shows them, which scripts
// that fingerprint the browser enumerate (Object.keys(window)).

// esGlobals are the global's ECMAScript-defined and namespace properties
// with lowercase names: not enumerable, unlike the window's WebIDL members.
var esGlobals = map[string]bool{
	"globalThis": true, "undefined": true, "eval": true, "isFinite": true, "isNaN": true,
	"parseFloat": true, "parseInt": true, "decodeURI": true, "decodeURIComponent": true,
	"encodeURI": true, "encodeURIComponent": true, "escape": true, "unescape": true,
	"console": true, "offscreenBuffering": true,
}

// arrangeGlobal gives the global object the attributes of a [Global]
// interface (WebIDL §3.7.2): its attributes and operations are enumerable
// own properties, while interface objects (Event, webkitURL), namespaces
// (CSS, console) and the ECMAScript globals are not. It also takes away
// SharedArrayBuffer outside cross-origin isolated browsing context groups,
// as browsers do since Spectre.
func (c *Context) arrangeGlobal() {
	g := c.window()
	if !c.isolatedGroup {
		_ = g.Delete("SharedArrayBuffer")
	}
	// Keys Chrome's table lacks (chromesurface.txt): WebIDL members of
	// the window are enumerable, interface objects and ECMAScript globals
	// not.
	enumerable := func(key string, v js.Value, cur bool) bool {
		if key == "" {
			return cur
		}
		switch ch := key[0]; {
		case ch >= 'A' && ch <= 'Z':
			return false
		case ch < 'a' || ch > 'z':
			return cur // not a platform name
		case esGlobals[key]:
			return false
		}
		if o := v.Object(); o != nil && o.IsConstructor() {
			return false // an interface object under a legacy name (webkitURL)
		}
		return true
	}
	if c.worker != nil {
		g.SetEnumerable(enumerable)
	}
	c.conformSurface(enumerable) // surface.go
}

// isolationHeaders reports whether a document response asks for the
// opener and embedder policies that make it cross-origin isolated.
func isolationHeaders(h http.Header) (coop, coep bool) {
	token := func(name string) string {
		v, _, _ := strings.Cut(h.Get(name), ";")
		return strings.ToLower(strings.TrimSpace(v))
	}
	coop = token("Cross-Origin-Opener-Policy") == "same-origin"
	switch token("Cross-Origin-Embedder-Policy") {
	case "require-corp", "credentialless":
		coep = true
	}
	return coop, coep
}
