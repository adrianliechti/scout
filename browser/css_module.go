package browser

import "github.com/adrianliechti/scout/html"

// CSS modules are constructed once in the document. A link, a modulepreload
// and import() with type "css" all use the same module map entry. Only
// the element carries its media, title and disabled state.
func (c *Context) moduleSheet(f *scriptFetch) *cssSheet {
	st := c.cssState()
	if s := st.moduleSheets[f]; s != nil {
		return s
	}
	if f.err != nil || mimeEssence(f.ctype) != "text/css" || len(f.src) > cssMaxSheetSize {
		return nil
	}
	s := &cssSheet{c: c, constructed: true, loaded: true, constructorDoc: c.doc, base: f.url, media: &cssMediaList{}}
	c.cssReplaceSheet(s, f.src)
	if st.moduleSheets == nil {
		st.moduleSheets = make(map[*scriptFetch]*cssSheet)
	}
	st.moduleSheets[f] = s
	return s
}

func (c *Context) connectModuleSheet(n *html.Node, spec, key string) {
	st := c.cssState()
	ls := &cssLinkState{key: key}
	st.links[n] = ls
	current := func() bool { return !c.disposed && st.links[n] == ls && c.isConnected(n) }
	target, err := c.resolveModuleSpecifier(spec, c.baseURL(), true)
	if err != nil {
		c.cssQueueEvent(n, "error", current)
		return
	}
	r := c.scriptRequest(n, scriptModule)
	r.dest = "style"
	if r.cors == "" {
		r.cors = "anonymous"
	}
	u := target.toNetURL()
	f := c.moduleSource(u, r)
	connect := func(s *cssSheet) {
		ls.sheet = s
		c.cssSheetsMoved()
		c.cssTreeChanged(rootOf(n))
	}
	if s := st.moduleSheets[f]; s != nil {
		connect(s)
		c.cssQueueEvent(n, "load", current)
		return
	}
	c.cssDelayLoad()
	c.afterScript(f, func() {
		defer c.cssUndelayLoad()
		if !current() {
			return
		}
		event := "error"
		if s := c.moduleSheet(f); s != nil {
			connect(s)
			event = "load"
		} else if key := r.moduleKey(u); c.moduleSrc[key] == f {
			delete(c.moduleSrc, key)
		}
		c.fire(n, event, false, false)
		c.microtaskCheckpoint()
	})
}
