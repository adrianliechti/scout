package adblock

import (
	"net/url"
	"regexp"
	"strings"
)

type elementRule struct {
	selector  string
	excluded  []string
	exception bool
}

// Most generic filters are single ids and classes. Keep these in one
// shared lookup table, even for a page with exceptions.
var simpleSelector = regexp.MustCompile(`^[.#][a-zA-Z_-][a-zA-Z0-9_-]*$`)

// Hundreds of generic rules compare href prefixes. Group the literal
// prefixes by their first bytes so a link visits just its candidates.
const linkKeySize = 12

var linkSelector = regexp.MustCompile(`^a?\[href\^="([^"\\]+)"\]$`)

type linkRule struct {
	selector, prefix string
}

func (f *Rules) addElement(line string) {
	var r elementRule
	i := strings.IndexByte(line, '#')
	switch {
	case strings.HasPrefix(line[i:], "#@#"):
		r.exception = true
		r.selector = strings.TrimSpace(line[i+3:])
	case strings.HasPrefix(line[i:], "##"):
		r.selector = strings.TrimSpace(line[i+2:])
	default:
		return // extended CSS, snippets, etc.
	}
	if r.selector == "" || len(r.selector) > 4096 || strings.ContainsAny(r.selector, "{}") || strings.HasPrefix(r.selector, "+js(") {
		return
	}
	if i == 0 && !r.exception {
		if simpleSelector.MatchString(r.selector) {
			f.simple[r.selector] = true
		} else if m := linkSelector.FindStringSubmatch(r.selector); m != nil && len(m[1]) >= linkKeySize {
			k := m[1][:linkKeySize]
			f.links[k] = append(f.links[k], linkRule{r.selector, m[1]})
		} else {
			f.complex = append(f.complex, r.selector)
		}
		return
	}
	var d domains
	if i != 0 && !d.parse(line[:i], ",") {
		return
	}
	r.excluded = d.excluded
	if len(d.allowed) == 0 {
		f.sites[""] = append(f.sites[""], r)
	}
	for _, h := range d.allowed {
		f.sites[h] = append(f.sites[h], r)
	}
}

// Elements holds the element hiding rules of one document. Generic and
// site-specific selectors are kept apart so the browser can share the
// compiled generic selectors across documents.
type Elements struct {
	simple            map[string]bool
	links             map[string][]linkRule
	Generic, Specific []string
	Exceptions        map[string]bool
}

func (e *Elements) Hides(selector string) bool {
	return e.simple[selector] && !e.Exceptions[selector]
}

func (e *Elements) HidesLink(tag, href string) bool {
	if len(href) >= linkKeySize {
		for _, r := range e.links[href[:linkKeySize]] {
			if (tag == "a" || r.selector[0] != 'a') && strings.HasPrefix(href, r.prefix) && !e.Exceptions[r.selector] {
				return true
			}
		}
	}
	return false
}

// GenericSelectors returns the shared selectors requiring CSS compilation.
func (f *Rules) GenericSelectors() []string { return f.complex }

// ElementKey identifies documents that may share one compiled stylesheet.
// Check the whole URL first since exceptions can depend on the path.
type ElementKey struct {
	Host                 string
	SkipAll, SkipGeneric bool
}

func (f *Rules) ElementKey(u *url.URL) ElementKey {
	except := f.except(u, document|elemHide|genericHide)
	return ElementKey{Host: host(u), SkipAll: except&(document|elemHide) != 0, SkipGeneric: except&genericHide != 0}
}

func (f *Rules) Elements(u *url.URL) *Elements {
	return f.ElementsFor(f.ElementKey(u))
}

func (f *Rules) ElementsFor(k ElementKey) *Elements {
	if k.SkipAll {
		return nil
	}
	e := &Elements{}
	if !k.SkipGeneric {
		e.simple, e.links, e.Generic = f.simple, f.links, f.complex
	}
	h := k.Host
	add := func(key string) {
		for _, r := range f.sites[key] {
			if matchesDomain(h, r.excluded) {
				continue
			}
			if r.exception {
				if e.Exceptions == nil {
					e.Exceptions = make(map[string]bool)
				}
				e.Exceptions[r.selector] = true
			} else if key != "" || !k.SkipGeneric {
				e.Specific = append(e.Specific, r.selector)
			}
		}
	}
	add("")
	for name := h; name != ""; {
		add(name)
		_, name, _ = strings.Cut(name, ".")
	}
	for name := entity(h); name != "" && name != "*"; {
		add(name)
		_, name, _ = strings.Cut(name, ".")
	}
	if len(e.simple)+len(e.links)+len(e.Generic)+len(e.Specific) == 0 {
		return nil
	}
	return e
}
