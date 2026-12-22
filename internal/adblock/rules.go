// Package adblock matches the network and element hiding rules used by
// EasyList and the Fanboy lists. Lists are data: no includes, snippets,
// scriptlets, redirects or style declarations are executed.
package adblock

import (
	"net/netip"
	"net/url"
	"strings"

	"golang.org/x/net/publicsuffix"
)

// Rules is immutable once parsed. Pages and their downloads share it.
type Rules struct {
	blocked map[string]bool          // unconditional ||host^ rules
	hosts   map[string][]networkRule // ||host^ with conditions or exceptions
	present [1024]uint64             // keys that might occur in parts
	parts   map[string][]networkRule // by a required substring of the URL
	pages   []networkRule            // @@ exceptions for whole documents

	simple  map[string]bool // generic #id and .class
	links   map[string][]linkRule
	complex []string // the other generic selectors
	sites   map[string][]elementRule
}

// Parse combines lists so that an exception in one can override a rule
// in another. Skip unsupported rules rather than dropping their conditions.
func Parse(lists ...string) *Rules {
	r := &Rules{
		blocked: make(map[string]bool),
		hosts:   make(map[string][]networkRule),
		parts:   make(map[string][]networkRule),
		simple:  make(map[string]bool),
		links:   make(map[string][]linkRule),
		sites:   make(map[string][]elementRule),
	}
	for _, list := range lists {
		for line := range strings.SplitSeq(strings.TrimPrefix(list, "\ufeff"), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || line[0] == '!' || line[0] == '[' || len(line) > 64<<10 {
				continue
			}
			if strings.Contains(line, "#") {
				r.addElement(line)
			} else {
				r.addNetwork(line)
			}
		}
	}
	return r
}

// Host names in the lists apply at label boundaries, including on
// subdomains. An entity like example.* stands for example under any
// public suffix, including a multi-label one like co.uk.
func host(u *url.URL) string {
	if u == nil {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
}

func site(h string) string {
	if len(h) != 0 && (h[len(h)-1] <= '9' || strings.Contains(h, ":")) {
		if _, err := netip.ParseAddr(h); err == nil {
			return h
		}
	}
	if domain, err := publicsuffix.EffectiveTLDPlusOne(h); err == nil {
		return domain
	}
	return h
}

func entity(h string) string {
	suffix, _ := publicsuffix.PublicSuffix(h)
	if base, ok := strings.CutSuffix(h, "."+suffix); ok {
		return base + ".*"
	}
	return ""
}

func within(h, domain string) bool {
	i := len(h) - len(domain)
	return (i == 0 || i > 0 && h[i-1] == '.') && strings.HasSuffix(h, domain)
}

type domains struct {
	allowed, excluded []string
}

func (d *domains) parse(text, sep string) bool {
	for part := range strings.SplitSeq(strings.ToLower(text), sep) {
		name, neg := strings.CutPrefix(strings.TrimSpace(part), "~")
		if name == "" || strings.ContainsAny(strings.TrimSuffix(name, ".*"), "* /:|,#") {
			return false
		}
		if neg {
			d.excluded = append(d.excluded, name)
		} else {
			d.allowed = append(d.allowed, name)
		}
	}
	return true
}

func matchesDomain(h string, names []string) bool {
	for _, name := range names {
		if strings.HasSuffix(name, ".*") {
			if within(entity(h), name) {
				return true
			}
		} else if within(h, name) {
			return true
		}
	}
	return false
}

func (d domains) matches(h string) bool {
	return (len(d.allowed) == 0 || matchesDomain(h, d.allowed)) && !matchesDomain(h, d.excluded)
}
