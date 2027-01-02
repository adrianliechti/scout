package browser

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/adrianliechti/scout/js"
)

// ES modules run natively in the engine. The engine's module fetcher
// (Page.jsRuntime installs fetchModule) resolves specifiers against the
// referrer and the document's import map, and downloads sources through
// the page's network stack: synchronously when a link already prefetched
// them, else from a task once they arrive. Module maps are per realm.

// inlineModuleTag marks the URL fragment that makes an inline module's
// name unique (runModule); import.meta.url leaves it out.
const inlineModuleTag = "scout-inline-"

// Network failures fire error on the script element. Parsing and evaluation
// failures instead report the JavaScript exception to the window.
type moduleFetchError struct{ error }

func (e *moduleFetchError) Unwrap() error { return e.error }

// A module inherits its fetch options from the request that populated
// the module map. Classic scripts with the same URL can each have their
// own options, even when their import() calls happen much later.
type scriptOptions struct {
	nonce       string
	credentials bool // sent to other origins too
	omit        bool // sent to none (the option of a module worker)
}

func (c *Context) setImportOptions(key string, options scriptOptions) {
	if options == (scriptOptions{}) {
		return
	}
	if c.importOptions == nil {
		c.importOptions = map[string]scriptOptions{}
	}
	c.importOptions[key] = options
}

// classicKey identifies the usual base for compilation even on a loading
// thread. Never include a nonce value in shared code, traces or a URL.
func (o scriptOptions) classicKey(base string, external bool) string {
	switch {
	case o.nonce != "":
		return base + "\x00nonce"
	case o.credentials:
		return base + "\x00include"
	case external:
		return base + "\x00classic"
	default:
		return base
	}
}

func (c *Context) classicImportBase(base string, r *scriptRun) string {
	key := r.options.classicKey(base, r.external)
	// Multiple scripts with the same URL may import with different
	// options. Keep the earlier script's imports bound to its own options.
	if r.options.nonce != "" {
		if old, used := c.importOptions[key]; used && old != r.options {
			key = fmt.Sprintf("%s\x00%d", base, len(c.importOptions))
		}
	}
	c.setImportOptions(key, r.options)
	return key
}

// fetchModule implements js.ModuleSourceFetcher.
func (p *Page) fetchModule(re *js.Realm, specifier, referrer, typ string, done func(js.ModuleSource, error)) {
	c := ctxOf(re)
	if c == nil || c.disposed {
		done(js.ModuleSource{}, js.Errorf("Cannot import module from an inactive browsing context."))
		return
	}
	// HTML allows text, JSON and CSS imports alongside JavaScript.
	// The standalone engine's bytes proposal has no HTML fetch destination.
	if typ == "bytes" {
		done(js.ModuleSource{}, js.TypeError("Unsupported module type 'bytes'"))
		return
	}
	// "Module type allowed" depends on the importing global. Workers
	// don't expose CSSStyleSheet, so reject before issuing a request.
	if typ == "css" && c.worker != nil {
		done(js.ModuleSource{}, js.TypeError("CSS modules are unavailable in workers."))
		return
	}
	base := c.baseURL()
	if referrer != "" {
		name, _, _ := strings.Cut(referrer, "\x00")
		name, _, _ = strings.Cut(name, "#"+inlineModuleTag)
		if u, err := url.Parse(name); err == nil {
			base = u
		}
	}
	target, err := c.resolveModuleSpecifier(specifier, base, true)
	if err != nil {
		done(js.ModuleSource{}, js.TypeError("%s", err.Error()))
		return
	}
	cors := "anonymous"
	options := c.importOptions[referrer]
	if options.credentials {
		cors = "use-credentials"
	} else if options.omit {
		cors = "omit"
	}
	req := c.importRequest(cors, base)
	req.nonce = options.nonce
	if ws := c.worker; ws != nil && ws.outside != nil {
		// The imports of its first module are requests of the realm that
		// made the worker, for a worker, by that one's policies. What the
		// module asks for when it runs are the worker's own.
		req.outside, req.dest = ws.outside, ws.dest()
		if req.ref.policy == "" {
			req.ref.policy = ws.owner.referrer
		}
	}
	if typ == "css" {
		req.dest = "style"
	} else if typ != "" {
		req.dest = typ
	}
	f := c.moduleSource(target.toNetURL(), req)
	finish := func() {
		if f.err != nil || !req.acceptsType(f.ctype) {
			done(js.ModuleSource{}, &moduleFetchError{js.TypeError("Failed to fetch dynamically imported module: %s", target)})
			return
		}
		source := f.moduleSource()
		if typ == "css" {
			sheet := c.moduleSheet(f)
			if sheet == nil {
				done(js.ModuleSource{}, &moduleFetchError{js.TypeError("Invalid CSS module: %s", target)})
				return
			}
			v := c.cssSheetObject(sheet)
			source.Default = &v
		}
		c.setImportOptions(source.Name, f.options)
		done(source, nil)
	}
	// A preload or a previous import may already have the response.
	select {
	case <-f.done:
		finish()
		return
	default:
	}
	c.afterScript(f, func() {
		if c.disposed {
			return
		}
		_, _ = c.guard(func() (js.Value, error) {
			finish()
			return js.Undefined, nil
		})
	})
}

func (c *Context) importRequest(cors string, base *url.URL) scriptRequest {
	return scriptRequest{dynamic: true, kind: scriptModule, cors: cors, dest: "script", ref: navigationReferrer{source: base, policy: c.referrerPolicy()}}
}

// Module maps are keyed by URL and module type, independent of credentials.
func (r scriptRequest) moduleKey(u *url.URL) string {
	switch r.dest {
	case "style", "json", "text":
		return u.String() + "\x00" + r.dest
	}
	return u.String()
}

// moduleSource returns the (pending) download of the module at u, shared by
// modulepreload, script elements and every import in this realm. The
// first request determines the credentials and referrer.
func (c *Context) moduleSource(u *url.URL, r scriptRequest) *scriptFetch {
	r = c.scriptIntegrity(u, r)
	if !c.scriptAllowed(u, r, true) {
		return refusedScript(u, errCSP)
	}
	if c.moduleSrc == nil {
		c.moduleSrc = map[string]*scriptFetch{}
	}
	key := r.moduleKey(u)
	f := c.moduleSrc[key]
	if f == nil {
		f = c.takeScript(u, r)
		f.options = c.scriptOptions(r.nonce, r.cors)
		c.moduleSrc[key] = f
	}
	return f
}

// Resolve and start loading import() at its call site. Even a module map
// hit evaluates and settles in a later task.
func (p *Page) importScheduler(re *js.Realm, cont func()) {
	c := ctxOf(re)
	if c == nil {
		cont()
		return
	}
	c.post(func() {
		if c.disposed {
			return
		}
		_, _ = c.guard(func() (js.Value, error) {
			cont()
			return js.Undefined, nil
		})
	})
}

// importMetaHook implements the engine's import.meta hook: url (preset by
// the engine) and resolve().
func (p *Page) importMetaHook(module string, meta *js.Object) {
	c := p.currentContext()
	if c == nil {
		return
	}
	if c.disposed {
		// First used after its realm is gone: an empty object, as in
		// browsers.
		_ = meta.Delete("url")
		return
	}
	name := module
	if i := strings.Index(name, "#"+inlineModuleTag); i >= 0 {
		name = name[:i]
		_ = meta.Set("url", js.Str(name))
	}
	u, err := url.Parse(name)
	if err != nil {
		u = c.url
	}
	_ = meta.Set("resolve", newFn(c.realm(), "resolve", func(call *js.Call) (js.Value, error) {
		target, err := c.resolveModuleSpecifier(call.String(0), u, true)
		if err != nil {
			return js.Undefined, js.TypeError("%s", err.Error())
		}
		return js.Str(target.String()), nil
	}))
}

func (f *scriptFetch) moduleSource() js.ModuleSource {
	if f.parsed != nil {
		return *f.parsed
	}
	return js.ModuleSource{Name: f.url.String(), Source: f.src}
}

// Start the graph when the element is prepared. A deferred or ordered
// module can download all its dependencies while the parser continues and
// earlier scripts run. Only executeScript will evaluate the graph.
func (c *Context) startModuleGraph(r *scriptRun) {
	ready := func(g *js.ModuleGraph, err error) {
		r.graph, r.graphErr, r.graphLoaded = g, err, true
		if fn := r.graphWait; fn != nil {
			r.graphWait = nil
			c.post(fn)
		}
	}
	load := func() {
		if c.disposed {
			return
		}
		var source js.ModuleSource
		if f := r.fetch; f != nil {
			if f.err != nil {
				ready(nil, f.err)
				return
			}
			if !isJavaScriptMIME(f.ctype) {
				ready(nil, &moduleFetchError{js.TypeError("Expected a JavaScript module script.")})
				return
			}
			source = f.moduleSource()
			r.options = f.options
		} else {
			source = js.ModuleSource{Name: inlineModuleName(r.base), Source: r.source}
		}
		c.setImportOptions(source.Name, r.options)
		_, err := c.guard(func() (js.Value, error) {
			c.realm().FetchModuleGraph(source, ready)
			return js.Undefined, nil
		})
		if err != nil {
			ready(nil, err)
		}
	}
	// The preload scanner may already have the entry script, just
	// as it may have an import (fetchModule). Prepare the graph now
	// so a ready deferred module can run at the end of parsing. Its
	// execution still follows the script element's normal ordering.
	if r.external {
		select {
		case <-r.fetch.done:
		default:
			c.afterScript(r.fetch, load)
			return
		}
	}
	load()
}
