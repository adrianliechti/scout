package browser

import (
	"bytes"
	"encoding/json/jsontext"
	"fmt"
	"iter"
	"net/url"
	"slices"
	"strings"

	"github.com/adrianliechti/scout/js"
)

// Import maps live with the realm, independently of the script elements
// which registered them. Resolve addresses against each map's original base
// once. Looking up a bare package then costs a map lookup in the usual case.
type importMap struct {
	integrity map[string]string       // resolved module URL -> default integrity metadata
	scopes    []importScope           // longest scope first, "" (unscoped imports) last
	resolved  map[resolvedImport]bool // may participate in prefix matching
}

type importScope struct {
	base     string
	entries  map[string]*wURL // nil targets explicitly block resolution
	prefixes []string         // package keys ending in '/', longest first
}

type resolvedImport struct {
	base, spec string
}

// importPairs walks a previously validated JSON object in source order.
// Different spellings may normalize to the same URL, in which case the
// last entry in this map wins.
func importPairs(obj jsontext.Value) iter.Seq2[string, jsontext.Value] {
	return func(yield func(string, jsontext.Value) bool) {
		d := jsontext.NewDecoder(bytes.NewReader(obj), jsontext.AllowDuplicateNames(true))
		_, _ = d.ReadToken()
		for d.PeekKind() == '"' {
			key, _ := d.ReadToken()
			name := key.String()
			v, err := d.ReadValue()
			if err != nil || !yield(name, v) {
				return
			}
		}
	}
}

func (c *Context) registerImportMap(source string) error {
	raw := jsontext.Value(source)
	if !raw.IsValid(jsontext.AllowDuplicateNames(true)) {
		return js.SyntaxError("Failed to parse import map: invalid JSON")
	}
	if raw.Kind() != '{' {
		return js.TypeError("Failed to parse import map: expected an object")
	}
	base, _ := whatwgParse(c.baseURLText(), nil)
	// Validate all sections before making any entries visible.
	var imports, scopes, integrity jsontext.Value
	for name, v := range importPairs(raw) {
		switch name {
		case "imports":
			imports = v.Clone()
		case "scopes":
			scopes = v.Clone()
		case "integrity":
			integrity = v.Clone()
			if v.Kind() != '{' {
				return js.TypeError("The integrity property must be an object")
			}
		}
	}
	add := map[string]map[string]*wURL{}
	if imports != nil {
		if imports.Kind() != '{' {
			return js.TypeError("The imports property must be an object")
		}
		add[""] = importEntries(imports, base)
	}
	if scopes != nil {
		if scopes.Kind() != '{' {
			return js.TypeError("The scopes property must be an object")
		}
		for k, v := range importPairs(scopes) {
			if v.Kind() != '{' {
				return js.TypeError("An import map scope must be an object")
			}
			if u, err := whatwgParse(k, base); err == nil {
				add[u.String()] = importEntries(v, base)
			}
		}
	}
	if c.imports == nil {
		c.imports = &importMap{}
	}
	if integrity != nil {
		if c.imports.integrity == nil {
			c.imports.integrity = map[string]string{}
		}
		for key, v := range importPairs(integrity) {
			u := moduleURL(key, base)
			if u == nil || v.Kind() != '"' {
				continue
			}
			k := u.String()
			if _, exists := c.imports.integrity[k]; !exists {
				metadata, _ := jsontext.AppendUnquote(nil, v)
				c.imports.integrity[k] = string(metadata)
			}
		}
	}
	for scope, entries := range add {
		c.imports.merge(scope, entries)
	}
	slices.SortFunc(c.imports.scopes, func(a, b importScope) int { return len(b.base) - len(a.base) })
	return nil
}

// A path relative to a module must start with one of these three sigils.
// Other strings are parsed as absolute URLs or left as bare specifiers.
func moduleURL(s string, base *wURL) *wURL {
	if !strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "./") && !strings.HasPrefix(s, "../") {
		if !strings.Contains(s, ":") {
			return nil
		}
		base = nil
	}
	u, _ := whatwgParse(s, base)
	return u
}

func importEntries(obj jsontext.Value, base *wURL) map[string]*wURL {
	m := map[string]*wURL{}
	for k, v := range importPairs(obj) {
		if k == "" {
			continue
		}
		if u := moduleURL(k, base); u != nil {
			k = u.String()
		}
		var target *wURL
		if v.Kind() == '"' {
			s, _ := jsontext.AppendUnquote(nil, v)
			target = moduleURL(string(s), base)
			if target != nil && strings.HasSuffix(k, "/") && !strings.HasSuffix(target.String(), "/") {
				target = nil
			}
		}
		m[k] = target
	}
	return m
}

func inImportScope(scope, base string) bool {
	return scope == "" || scope == base || strings.HasSuffix(scope, "/") && strings.HasPrefix(base, scope)
}

// Later maps add rules, but cannot change an earlier rule or a specifier
// that has already been resolved in that scope.
func (m *importMap) merge(scope string, entries map[string]*wURL) {
	for ref, prefix := range m.resolved {
		if !inImportScope(scope, ref.base) {
			continue
		}
		delete(entries, ref.spec)
		if prefix {
			for i := range len(ref.spec) {
				if ref.spec[i] == '/' {
					delete(entries, ref.spec[:i+1])
				}
			}
		}
	}
	if len(entries) == 0 {
		return
	}
	i := slices.IndexFunc(m.scopes, func(s importScope) bool { return s.base == scope })
	if i < 0 {
		i = len(m.scopes)
		m.scopes = append(m.scopes, importScope{base: scope, entries: make(map[string]*wURL, len(entries))})
	}
	s := &m.scopes[i]
	for k, u := range entries {
		if _, exists := s.entries[k]; exists {
			continue
		}
		s.entries[k] = u
		if strings.HasSuffix(k, "/") {
			s.prefixes = append(s.prefixes, k)
		}
	}
	slices.SortFunc(s.prefixes, func(a, b string) int { return len(b) - len(a) })
}

func (s *importScope) match(spec string, prefix bool) (*wURL, bool) {
	if target, ok := s.entries[spec]; ok {
		return target, true
	}
	if prefix {
		for _, k := range s.prefixes {
			if !strings.HasPrefix(spec, k) {
				continue
			}
			target := s.entries[k]
			if target == nil {
				return nil, true
			}
			// A package suffix must not navigate out of the mapped directory.
			u, err := whatwgParse(spec[len(k):], target)
			if err != nil || !strings.HasPrefix(u.String(), target.String()) {
				return nil, true
			}
			return u, true
		}
	}
	return nil, false
}

// Only real resolutions constrain subsequent maps. The speculative graph
// scanner may find import-like text inside comments or quoted strings.
func (c *Context) resolveModuleSpecifier(spec string, base *url.URL, remember bool) (*wURL, error) {
	baseURL := base.String()
	var b *wURL
	if strings.HasPrefix(spec, "/") || strings.HasPrefix(spec, ".") {
		b, _ = whatwgParse(baseURL, nil)
	}
	u := moduleURL(spec, b)
	if u != nil {
		spec = u.String()
	}
	prefix := u == nil || u.special()
	if c.imports != nil && !c.disposed {
		for i := range c.imports.scopes {
			s := &c.imports.scopes[i]
			if !inImportScope(s.base, baseURL) {
				continue
			}
			if target, found := s.match(spec, prefix); found {
				if target == nil {
					return nil, fmt.Errorf("Import map blocked module specifier %q", spec)
				}
				u = target
				break
			}
		}
	}
	if u == nil {
		return nil, fmt.Errorf("Failed to resolve module specifier %q. Relative references must start with either \"/\", \"./\", or \"../\".", spec)
	}
	if remember && !c.disposed {
		if c.imports == nil {
			c.imports = &importMap{}
		}
		if c.imports.resolved == nil {
			c.imports.resolved = map[resolvedImport]bool{}
		}
		c.imports.resolved[resolvedImport{baseURL, spec}] = prefix
	}
	return u, nil
}
