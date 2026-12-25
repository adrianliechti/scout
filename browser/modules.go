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
// the page's network stack: synchronously when loadModuleGraph prefetched
// them, else from a task once they arrive. Module maps are per realm.

// inlineModuleTag marks the URL fragment that makes an inline module's
// name unique (runModule); import.meta.url leaves it out.
const inlineModuleTag = "scout-inline-"

// fetchModule implements js.ModuleFetcher.
func (p *Page) fetchModule(re *js.Realm, specifier, referrer string, done func(name, src string, err error)) {
	c := ctxOf(re)
	if c == nil || c.disposed {
		done("", "", js.Errorf("Cannot import module from an inactive browsing context."))
		return
	}
	base := c.baseURL()
	if referrer != "" {
		if u, err := url.Parse(referrer); err == nil {
			base = u
		}
	}
	target, err := c.resolveModuleSpecifier(specifier, base)
	if err != nil {
		done("", "", js.TypeError("%s", err.Error()))
		return
	}
	cors := "anonymous"
	if referrer == "" && c.importCredentials || c.credentialed[referrer] {
		cors = "use-credentials"
	}
	by := c.importTrust
	if t, ok := c.scriptTrust[referrer]; ok && by.directive == "" {
		by = t
	}
	by = by.imports()
	by.parserMade = false // (what import() loads; the other imports are loading already)
	f := c.moduleSource(target, cors, base, by)
	finish := func() {
		if f.err != nil {
			done("", "", js.TypeError("Failed to fetch dynamically imported module: %s", target))
			return
		}
		done(f.url.String(), f.src, nil)
	}
	// Prefetched (a module script's static graph): link it now. import()
	// already runs in a task of its own (importScheduler).
	select {
	case <-f.done:
		finish()
		return
	default:
	}
	go func() {
		<-f.done
		c.post(func() {
			if c.disposed {
				return
			}
			_, _ = c.guard(func() (js.Value, error) {
				finish()
				return js.Undefined, nil
			})
		})
	}()
}

// moduleSource returns the (pending) download of the module at u, shared by
// every import of it in this realm: a cors request with the credentials of
// the importing script's (scriptCORS), at base, for by.
func (c *Context) moduleSource(u *url.URL, cors string, base *url.URL, by cspSubject) *scriptFetch {
	if c.moduleSrc == nil {
		c.moduleSrc = map[string]*scriptFetch{}
	}
	key := u.String()
	f := c.moduleSrc[key]
	if f == nil {
		f = c.fetchScript(u, cors, base, by)
		c.moduleSrc[key] = f
	}
	return f
}

// setCredentialed records that the script at URL or module name k was
// fetched or run with crossorigin=use-credentials.
func (c *Context) setCredentialed(k string) {
	if c.credentialed == nil {
		c.credentialed = map[string]bool{}
	}
	c.credentialed[k] = true
}

// trustScript records what the document's policy knows of the script at URL
// or module name k, which what it imports inherits.
func (c *Context) trustScript(k string, by cspSubject) {
	if by.nonce == "" && !by.parserMade {
		return
	}
	if c.scriptTrust == nil {
		c.scriptTrust = map[string]cspSubject{}
	}
	c.scriptTrust[k] = by
}

// imports is what the policy knows of the scripts that the script by
// imports: its nonce is theirs too.
func (by cspSubject) imports() cspSubject {
	return cspSubject{directive: "script-src-elem", nonce: by.nonce, parserMade: by.parserMade, node: by.node}
}

// importScheduler runs an import() from a task of its own: even a module
// map hit settles in a later task, as in browsers.
func (p *Page) importScheduler(re *js.Realm, cont func()) {
	c := ctxOf(re)
	if c == nil {
		cont()
		return
	}
	// An import() from a classic script uses its credentials mode.
	cred := c.currentScript != nil && scriptCORS(c.currentScript) == "use-credentials"
	var by cspSubject
	if c.currentScript != nil {
		by = c.scriptSubject(c.currentScript)
	}
	c.post(func() {
		if c.disposed {
			// The fetcher rejects it ("inactive browsing context").
			cont()
			return
		}
		c.importCredentials, c.importTrust = cred, by
		defer func() { c.importCredentials, c.importTrust = false, cspSubject{} }()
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
		target, err := c.resolveModuleSpecifier(call.String(0), u)
		if err != nil {
			return js.Undefined, js.TypeError("%s", err.Error())
		}
		return js.Str(target.String()), nil
	}))
}

func (c *Context) resolveModuleSpecifier(spec string, base *url.URL) (*url.URL, error) {
	ref, err := url.Parse(spec)
	if err != nil {
		return nil, fmt.Errorf("bad module specifier %q", spec)
	}
	if !strings.HasPrefix(spec, ".") && !strings.HasPrefix(spec, "/") && ref.Scheme == "" {
		mapped := ""
		if !c.disposed { // the import map goes with the realm
			mapped = c.importMap(spec)
		}
		if mapped == "" {
			return nil, fmt.Errorf("Failed to resolve module specifier %q. Relative references must start with either \"/\", \"./\", or \"../\".", spec)
		}
		ref, _ = url.Parse(mapped)
	}
	return base.ResolveReference(ref), nil
}

// ---------------------------------------------------------------------------
// Module graph prefetching: the static imports of a module are downloaded
// before it runs, while the event loop keeps going (timers, other scripts),
// so that the engine then links the graph synchronously.

// moduleDeps lists the static import specifiers of module source code (a
// cheap scan; the engine does the real parse): the strings of
//
//	import "x"; import a, {b} from "x"; export * as n from "x"; export {a} from "x"
//
// after the start, a newline, ';', '}' or a space. (A hand-written scan:
// a regular expression took seconds on megabytes of bundles.)
func moduleDeps(code string) []string {
	var out []string
	for i := 0; ; {
		k := strings.Index(code[i:], "port")
		if k < 0 {
			return out
		}
		at := i + k - 2 // of "import" or "export"
		i += k + 4
		if at < 0 || at > 0 && !moduleSpaceByte(code[at-1]) && code[at-1] != ';' && code[at-1] != '}' {
			continue
		}
		rest := code[i:]
		var n int
		switch code[at : at+2] {
		case "im":
			n = moduleImportLen(rest)
		case "ex":
			n = moduleExportLen(rest)
		}
		if n > 0 {
			q := strings.LastIndexAny(rest[:n-1], `"'`)
			out = append(out, rest[q+1:n-1])
			i += n
		}
	}
}

// moduleImportLen returns the length of the rest of an import declaration
// up to its specifier's closing quote: `"x"` or `a, {b as c} from "x"` (0:
// none).
func moduleImportLen(s string) int {
	if n := moduleSpecLen(s); n > 0 {
		return n
	}
	// a clause of names, braces, stars, commas and spaces, then from
	for j := 1; j < len(s) && moduleClauseByte(s[j-1]); j++ {
		if s[j] != 'f' && !moduleSpaceByte(s[j]) {
			continue
		}
		r := moduleSkipSpace(s[j:])
		if r, ok := strings.CutPrefix(r, "from"); ok {
			if n := moduleSpecLen(r); n > 0 {
				return len(s) - len(r) + n
			}
		}
	}
	return 0
}

// moduleExportLen is moduleImportLen for a re-export: `* from "x"`,
// `* as n from "x"` or `{a, b} from "x"`.
func moduleExportLen(s string) int {
	r := moduleSkipSpace(s)
	switch {
	case strings.HasPrefix(r, "*"):
		r = r[1:]
		if a := moduleSkipSpace(r); strings.HasPrefix(a, "as") && len(a) > 2 && moduleSpaceByte(a[2]) {
			a = moduleSkipSpace(a[2:])
			n := 0
			for n < len(a) && (moduleWordByte(a[n]) || a[n] == '$') {
				n++
			}
			if n > 0 {
				r = a[n:]
			}
		}
	case strings.HasPrefix(r, "{"):
		end := strings.IndexByte(r, '}')
		if end < 0 {
			return 0
		}
		r = r[end+1:]
	default:
		return 0
	}
	r, ok := strings.CutPrefix(moduleSkipSpace(r), "from")
	if !ok {
		return 0
	}
	if n := moduleSpecLen(r); n > 0 {
		return len(s) - len(r) + n
	}
	return 0
}

// moduleSpecLen returns the length of spaces and a quoted specifier at the
// start of s, closing quote included (either quote ends it, as the
// pattern this replaced had it); 0 if there is none.
func moduleSpecLen(s string) int {
	r := moduleSkipSpace(s)
	if r == "" || r[0] != '"' && r[0] != '\'' {
		return 0
	}
	n := 1
	for n < len(r) && r[n] != '"' && r[n] != '\'' && r[n] != '\n' {
		n++
	}
	if n == 1 || n == len(r) || r[n] == '\n' {
		return 0
	}
	return len(s) - len(r) + n + 1
}

func moduleSkipSpace(s string) string {
	for len(s) > 0 && moduleSpaceByte(s[0]) {
		s = s[1:]
	}
	return s
}

func moduleSpaceByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\f' || b == '\r'
}

func moduleWordByte(b byte) bool {
	return b == '_' || '0' <= b && b <= '9' || 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z'
}

func moduleClauseByte(b byte) bool {
	return moduleWordByte(b) || moduleSpaceByte(b) || b == '$' || b == '*' || b == '{' || b == '}' || b == ','
}

// loadModuleGraph fetches every module statically imported (transitively)
// by code at base, then calls then: synchronously when nothing needs
// downloading, else from a task once everything arrived. The imports are
// cors requests with credentials cors (scriptCORS), the root script's, for
// by.
func (c *Context) loadModuleGraph(base *url.URL, code, cors string, by cspSubject, then func()) {
	pending := 0
	finished := false
	visited := map[string]bool{}
	var visit func(base *url.URL, code string)
	done := func() {
		if pending == 0 && !finished {
			finished = true
			then()
		}
	}
	visit = func(base *url.URL, code string) {
		for _, spec := range moduleDeps(code) {
			target, err := c.resolveModuleSpecifier(spec, base)
			if err != nil {
				continue // reported when the module is linked
			}
			key := target.String()
			if visited[key] {
				continue
			}
			visited[key] = true
			f := c.moduleSource(target, cors, base, by)
			select {
			case <-f.done:
				if f.err == nil {
					visit(f.url, f.src)
				}
				continue
			default:
			}
			pending++
			go func() {
				<-f.done
				c.post(func() {
					pending--
					if c.disposed {
						return
					}
					if f.err == nil {
						visit(f.url, f.src)
					}
					done()
				})
			}()
		}
	}
	visit(base, code)
	done()
}
