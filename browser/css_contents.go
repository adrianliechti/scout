package browser

// Sheets with the same text share the rules it parses to, and the compiled
// ones, as in Blink: every instance of a component puts the same <style> in
// its shadow tree. A sheet gets rules of its own once a script asks for
// them, or changes them.

import (
	"hash/maphash"
	"slices"
	"weak"
)

// cssContents is what the text of sheets of a document parses to.
type cssContents struct {
	rules []*cssRule // whose sheet is the first one (nil: the rules are its own now)
	users int        // the sheets that got them
}

// cssContentsKey identifies a text by two hashes, and what else its rules
// depend on.
type cssContentsKey struct {
	hash   [2]uint64
	size   int
	base   string // the base URL of the sheet, if not the document's
	quirks bool
}

var cssContentsSeeds = [2]maphash.Seed{maphash.MakeSeed(), maphash.MakeSeed()}

// cssSetText parses the text of a sheet, or shares what another sheet with
// the same text parsed.
func (c *Context) cssSetText(s *cssSheet, text string) {
	c.cssInstallText(s, text, nil)
}

// cssInstallText adopts rules prepared on a loading goroutine. Only
// the page loop touches the document's contents cache and CSSOM.
func (c *Context) cssInstallText(s *cssSheet, text string, prepared *cssSheet) {
	if ct := s.contents; ct != nil {
		s.contents = nil
		ct.users--
	}
	st := c.cssState()
	key := cssContentsKey{size: len(text), quirks: s.quirks}
	for i, seed := range cssContentsSeeds {
		key.hash[i] = maphash.String(seed, text)
	}
	if s.base != nil {
		key.base = s.base.String()
	}
	ct := st.contents[key].Value()
	if ct != nil && ct.rules != nil {
		ct.users++
		s.rules, s.contents = ct.rules, ct
		return
	}
	if prepared != nil && prepared.quirks == s.quirks {
		st.animRules = st.animRules || prepared.animRules
		st.transRules = st.transRules || prepared.transRules
		s.rules = prepared.rules
		for _, r := range s.rules {
			r.setSheet(s)
		}
	} else {
		s.rules = cssParseSheetText(s, text)
	}
	if !cssShareable(s.rules) {
		return
	}
	ct = &cssContents{rules: s.rules, users: 1}
	s.contents = ct
	if len(st.contents) >= st.contentsMax {
		for k, p := range st.contents {
			if p.Value() == nil {
				delete(st.contents, k)
			}
		}
		st.contentsMax = 2*len(st.contents) + 64
	}
	if st.contents == nil {
		st.contents = map[cssContentsKey]weak.Pointer[cssContents]{}
	}
	st.contents[key] = weak.Make(ct)
}

// cssShareable reports whether rules mean the same in every sheet: they
// import no sheet, and no @scope of theirs is about where the <style> is.
func cssShareable(rules []*cssRule) bool {
	return !slices.ContainsFunc(rules, func(r *cssRule) bool {
		return r.kind == cssRuleImport || r.kind == cssRuleScope && r.scopeStart == nil || !cssShareable(r.children)
	})
}

// own returns the sheet's rules for a script to read and change, or for the
// CSSOM to: they are no longer shared then.
func (s *cssSheet) own() []*cssRule {
	if ct := s.contents; ct != nil {
		s.contents = nil
		if ct.users--; ct.users > 0 {
			s.rules = cssCopyRules(s.rules, nil, s)
		} else {
			ct.rules = nil
			for _, r := range s.rules {
				r.setSheet(s) // (they may have been the first one's)
			}
		}
	}
	return s.rules
}

// cssCopyRules copies rules no script has seen for a sheet.
func cssCopyRules(rules []*cssRule, parent *cssRule, s *cssSheet) []*cssRule {
	if rules == nil {
		return nil
	}
	out := make([]*cssRule, len(rules))
	for i, r := range rules {
		x := *r
		x.parent, x.sheet = parent, s
		if r.decls != nil {
			x.decls = r.decls.clone()
			x.decls.rule = &x
		}
		if r.cssAtRule != nil {
			meta := *r.cssAtRule
			if r.media != nil {
				meta.media = &cssMediaList{queries: slices.Clone(r.media.queries)}
			}
			x.cssAtRule = &meta
		}
		x.children = cssCopyRules(r.children, &x, s)
		out[i] = &x
	}
	return out
}
