package adblock

import (
	"net/url"
	"regexp"
	"regexp/syntax"
	"strings"
)

// Resource is the kind of request, known before any response arrives.
type Resource uint16

const (
	Other Resource = 1 << iota
	Script
	Image
	Stylesheet
	Font
	Media
	Object
	Subdocument
	XHR
	Ping
	WebSocket
	document
	elemHide
	genericHide
	Popup
	subresources = document - 1
)

var resources = map[string]Resource{
	"other": Other, "script": Script, "image": Image, "stylesheet": Stylesheet,
	"font": Font, "media": Media, "object": Object, "subdocument": Subdocument,
	"xmlhttprequest": XHR, "ping": Ping, "websocket": WebSocket, "document": document,
	"elemhide": elemHide, "generichide": genericHide, "popup": Popup,
}

type networkRule struct {
	literal               string
	re                    *regexp.Regexp
	domains               domains
	kinds                 Resource
	party                 uint8 // 0 either, 1 first party, 3 third party
	exception, important  bool
	matchCase, hostAnchor bool
}

// options handles the common ABP modifiers. Unknown ones may change a
// rule's meaning entirely (e.g. $popup or $rewrite).
func (r *networkRule) options(opts string) bool {
	var omit Resource
	for opt := range strings.SplitSeq(strings.ToLower(opts), ",") {
		switch {
		case opt == "third-party":
			r.party = 3
		case opt == "~third-party":
			r.party = 1
		case opt == "match-case":
			r.matchCase = true
		case opt == "important":
			r.important = true
		case strings.HasPrefix(opt, "domain="):
			if !r.domains.parse(opt[len("domain="):], "|") {
				return false
			}
		default:
			name, neg := strings.CutPrefix(opt, "~")
			kind, ok := resources[name]
			if !ok {
				return false
			}
			if neg {
				omit |= kind
			} else {
				r.kinds |= kind
			}
		}
	}
	if r.kinds == 0 {
		r.kinds = subresources
	}
	r.kinds &^= omit
	return r.kinds != 0
}

func (f *Rules) addNetwork(line string) {
	var r networkRule
	pat, exception := strings.CutPrefix(line, "@@")
	r.exception, r.kinds = exception, subresources
	if i := strings.LastIndexByte(pat, '$'); i >= 0 && !strings.HasSuffix(pat, "/") {
		r.kinds = 0
		if !r.options(pat[i+1:]) {
			return
		}
		pat = pat[:i]
	}
	if len(pat) > 4096 || strings.ContainsAny(pat, " \t") {
		return
	}
	switch pat {
	case "|", "||", "||^":
		return
	case "":
		// Lists also use a modifier alone, for instance $ping,third-party.
		if r.kinds == subresources && r.party == 0 && len(r.domains.allowed) == 0 {
			return
		}
	}
	// Exact domain anchors account for most of EasyList and EasyPrivacy.
	// One suffix lookup per label replaces thousands of regexps.
	if strings.HasPrefix(pat, "||") && strings.HasSuffix(pat, "^") {
		name := strings.ToLower(pat[2 : len(pat)-1])
		if name != "" && !strings.ContainsAny(name, "*/^:|?") {
			if pat == line {
				f.blocked[name] = true
			} else {
				f.hosts[name] = append(f.hosts[name], r)
			}
			return
		}
	}
	var key string
	if len(pat) > 2 && pat[0] == '/' && pat[len(pat)-1] == '/' {
		exp := pat[1 : len(pat)-1]
		if !r.matchCase {
			exp = "(?i)" + exp
		}
		r.re, _ = regexp.Compile(exp)
		if r.re == nil {
			return
		}
		if re, err := syntax.Parse(exp, syntax.Perl); err == nil {
			key = f.key(strings.ToLower(requiredLiteral(re)))
		}
	} else {
		if !r.matchCase {
			pat = strings.ToLower(pat)
		}
		key = f.key(strings.ToLower(pat))
		if prefix, ok := strings.CutPrefix(pat, "||"); ok && !strings.ContainsAny(prefix, "^*|") {
			r.hostAnchor, r.literal = true, prefix
		} else if strings.ContainsAny(pat, "^*|") {
			r.re = compilePattern(pat)
			if r.re == nil {
				return
			}
		} else {
			r.literal = pat
		}
	}
	if exception && r.kinds&(document|elemHide|genericHide) != 0 {
		f.pages = append(f.pages, r)
	}
	if r.kinds&(subresources|Popup) != 0 {
		if key != "" {
			k := keyHash(key)
			f.present[k/64] |= 1 << (k % 64)
		}
		f.parts[key] = append(f.parts[key], r)
	}
}

// A literal from a required part of a regexp can use the same index as
// plain patterns. Optional branches and alternatives cannot supply a key.
func requiredLiteral(re *syntax.Regexp) string {
	var best string
	switch re.Op {
	case syntax.OpLiteral:
		return string(re.Rune)
	case syntax.OpConcat, syntax.OpCapture, syntax.OpPlus:
		for _, sub := range re.Sub {
			if s := requiredLiteral(sub); len(s) > len(best) {
				best = s
			}
		}
	}
	return best
}

func compilePattern(pat string) *regexp.Regexp {
	var prefix, suffix string
	if strings.HasPrefix(pat, "||") {
		prefix, pat = `^[a-z]+://(?:[^/?#@]*\.)?`, pat[2:]
	} else if strings.HasPrefix(pat, "|") {
		prefix, pat = "^", pat[1:]
	}
	if strings.HasSuffix(pat, "|") {
		suffix, pat = "$", pat[:len(pat)-1]
	}
	// ^ is a separator (or the end), including a port's colon.
	body := strings.ReplaceAll(regexp.QuoteMeta(pat), `\*`, ".*")
	body = strings.ReplaceAll(body, `\^`, `(?:[^a-zA-Z0-9_.%-]|$)`)
	re, _ := regexp.Compile(prefix + body + suffix)
	return re
}

const keySize = 5

// A small bitset rules out most windows of a URL without hashing a
// string or touching the full index. A hit still checks the exact key.
func keyHash(key string) uint16 {
	return uint16(key[0])<<8 ^ uint16(key[1])<<5 ^ uint16(key[2])<<2 ^ uint16(key[3])*71 ^ uint16(key[4])*283
}

// key picks a short literal the address must contain, preferring a bucket
// with few candidates. Only short patterns and regexps need the "" bucket.
func (f *Rules) key(pat string) string {
	var best string
	for _, s := range strings.FieldsFunc(pat, func(r rune) bool { return r == '*' || r == '^' || r == '|' }) {
		for i := 0; i+keySize <= len(s); i++ {
			k := s[i : i+keySize]
			if len(f.parts[k]) == 0 {
				return k
			}
			if best == "" || len(f.parts[k]) < len(f.parts[best]) {
				best = k
			}
		}
	}
	return best
}

type request struct {
	raw, lower, source, target string
	party                      uint8
}

func newRequest(u *url.URL, source string) request {
	clean := *u
	clean.User, clean.Fragment, clean.RawFragment = nil, "", ""
	raw := clean.String()
	return request{raw: raw, lower: strings.ToLower(raw), source: source, target: host(u)}
}

func (r *networkRule) matches(q *request) bool {
	if r.party != 0 && q.party == 0 {
		// Most URLs don't need a public suffix lookup.
		q.party = 1
		if q.source != "" && q.source != q.target && site(q.source) != site(q.target) {
			q.party = 3
		}
	}
	if r.party != 0 && r.party != q.party || !r.domains.matches(q.source) {
		return false
	}
	s := q.lower
	if r.matchCase {
		s = q.raw
	}
	if r.re != nil {
		return r.re.MatchString(s)
	}
	// A literal after || may start at any label of the host and run
	// into the path. Avoid compiling a regexp for each of these.
	if r.hostAnchor {
		_, rest, _ := strings.Cut(s, "://")
		for !strings.HasPrefix(rest, r.literal) {
			i := strings.IndexAny(rest, ".:/?")
			if i < 0 || rest[i] != '.' {
				return false
			}
			rest = rest[i+1:]
		}
		return true
	}
	return strings.Contains(s, r.literal)
}

func (f *Rules) except(u *url.URL, kinds Resource) Resource {
	if u == nil {
		return 0
	}
	q := newRequest(u, host(u))
	var except Resource
	check := func(rules []networkRule) {
		for i := range rules {
			r := &rules[i]
			if r.exception && r.kinds&kinds != 0 && r.matches(&q) {
				except |= r.kinds
			}
		}
	}
	check(f.pages)
	for h := q.source; h != ""; {
		check(f.hosts[h])
		_, h, _ = strings.Cut(h, ".")
	}
	return except
}

// Blocks tests a subresource of a document. Exceptions win independently
// of list order, unless a blocking rule is marked important.
func (f *Rules) Blocks(target, source *url.URL, kind Resource) bool {
	q := newRequest(target, host(source))
	var block, allow, important bool
	check := func(rules []networkRule) {
		for i := range rules {
			r := &rules[i]
			if r.kinds&kind == 0 || !r.matches(&q) {
				continue
			}
			if r.exception {
				allow = true
			} else {
				block = true
				important = important || r.important
			}
		}
	}
	for h := q.target; h != ""; {
		block = block || kind&subresources != 0 && f.blocked[h]
		check(f.hosts[h])
		_, h, _ = strings.Cut(h, ".")
	}
	check(f.parts[""])
	// On long URLs, avoid matching the same patterns over and over for
	// repeated path or query segments.
	var seen map[string]bool
	if len(q.lower) > 256 {
		seen = make(map[string]bool)
	}
	for i := 0; i+keySize <= len(q.lower); i++ {
		key := q.lower[i : i+keySize]
		k := keyHash(key)
		if f.present[k/64]&(1<<(k%64)) == 0 {
			continue
		}
		if rules := f.parts[key]; len(rules) > 0 {
			if seen != nil {
				if seen[key] {
					continue
				}
				seen[key] = true
			}
			check(rules)
		}
	}
	return important || block && !allow && f.except(source, document)&document == 0
}
