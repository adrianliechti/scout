package passwords

import (
	"net"
	"net/url"
	"regexp"
	"strings"

	"github.com/adrianliechti/scout/browser"
	"golang.org/x/net/publicsuffix"
)

// Mode is how a rule's URL is compared with a page's.
type Mode int

const (
	SameSite  Mode = iota // the host, or another of the same registrable domain
	SameHost              // the host
	SamePath              // the origin and the path
	PathStart             // the origin, and the start of the path
	Glob                  // * is within a label or a path segment, ** crosses them
	Regexp                // anywhere in the page's URL
	Never                 // the login is not for this origin and path
)

// Rule says which pages a login is for.
type Rule struct {
	URL  string
	Mode Mode
}

// matcher is a rule ready to compare.
type matcher struct {
	mode Mode
	url  *url.URL // of all but Glob and Regexp

	scheme, port string // of a Glob ("" any scheme, the default port)
	host, path   *regexp.Regexp
}

// matchers compiles rules, leaving out those that can match no page.
func matchers(rules []Rule) []matcher {
	var out []matcher
	for _, r := range rules {
		m := matcher{mode: r.Mode}
		switch r.Mode {
		case Glob:
			if !m.glob(r.URL) {
				continue
			}
		case Regexp:
			re, err := regexp.Compile("(?i)(?:" + r.URL + ")")
			if err != nil || r.URL == "" {
				continue
			}
			m.path = re
		default:
			if m.url = webURL(r.URL); m.url == nil {
				continue
			}
		}
		out = append(out, m)
	}
	return out
}

// webURL parses the address of a login, which may lack its scheme (nil:
// it is no web page's).
func webURL(s string) *url.URL {
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsAny(s, " \t\r\n") {
		return nil
	}
	if !strings.Contains(s, "://") {
		s = "https://" + strings.TrimPrefix(s, "//")
	}
	u, err := browser.ParseURL(s, nil)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" {
		return nil
	}
	return u
}

func (m *matcher) glob(s string) bool {
	s = strings.TrimSpace(s)
	if scheme, rest, ok := strings.Cut(s, "://"); ok {
		if m.scheme = strings.ToLower(scheme); m.scheme != "http" && m.scheme != "https" {
			return false
		}
		s = rest
	}
	host, path := s, ""
	if i := strings.IndexByte(s, '/'); i >= 0 {
		host, path = s[:i], s[i:]
	}
	if i := strings.LastIndexByte(host, ':'); i >= 0 && !strings.HasSuffix(host, "]") {
		host, m.port = host[:i], host[i+1:]
	}
	if host == "" {
		return false
	}
	m.host = globRegexp(strings.ToLower(host), '.')
	if path != "" {
		m.path = globRegexp(path, '/')
	}
	return m.host != nil && (path == "" || m.path != nil)
}

func globRegexp(glob string, separator byte) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("(?s)^")
	for i := 0; i < len(glob); {
		switch {
		case strings.HasPrefix(glob[i:], "**"):
			b.WriteString(".*")
			i += 2
		case glob[i] == '*':
			b.WriteString("[^" + regexp.QuoteMeta(string(separator)) + "]*")
			i++
		default:
			j := i
			for j < len(glob) && glob[j] != '*' {
				j++
			}
			b.WriteString(regexp.QuoteMeta(glob[i:j]))
			i = j
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil
	}
	return re
}

// bestScore is of a login saved for the very host, or by a rule.
const bestScore = 1000

// match tells how well the best of a login's rules fits a page, 0 if none
// does or one says never.
func match(rules []matcher, page *url.URL) int {
	best := 0
	for i := range rules {
		m := &rules[i]
		if m.mode == Never {
			if sameOrigin(m.url, page) && pathOf(m.url) == pathOf(page) {
				return 0
			}
			continue
		}
		best = max(best, m.score(page))
	}
	return best
}

func (m *matcher) score(page *url.URL) int {
	ok := false
	switch m.mode {
	case SameSite:
		if !compatible(m.url, page) {
			return 0
		}
		a, b := m.url.Hostname(), page.Hostname()
		if site := siteOf(a); a == b || site != "" && site == siteOf(b) {
			return closeness(a, b)
		}
	case SameHost:
		ok = compatible(m.url, page) && bareHost(m.url.Hostname()) == bareHost(page.Hostname())
	case SamePath:
		ok = sameOrigin(m.url, page) && pathOf(m.url) == pathOf(page)
	case PathStart:
		ok = sameOrigin(m.url, page) && strings.HasPrefix(pathOf(page), pathOf(m.url))
	case Glob:
		ok = (m.scheme == "" || m.scheme == page.Scheme) && samePort(m.port, page) &&
			m.host.MatchString(page.Hostname()) && (m.path == nil || m.path.MatchString(pathOf(page)))
	case Regexp:
		ok = m.path.MatchString(page.String())
	}
	if !ok {
		return 0
	}
	return bestScore
}

// compatible reports whether what is saved for a URL may go to a page's
// scheme and port: never to http what is saved for https.
func compatible(saved, page *url.URL) bool {
	return (saved.Scheme == page.Scheme || page.Scheme == "https") &&
		(explicitPort(page) == "" || portOf(saved) == portOf(page))
}

func sameOrigin(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && a.Hostname() == b.Hostname() && portOf(a) == portOf(b)
}

func samePort(port string, page *url.URL) bool {
	if port == defaultPort(page.Scheme) {
		port = ""
	}
	return port == explicitPort(page)
}

func defaultPort(scheme string) string {
	if scheme == "http" {
		return "80"
	}
	return "443"
}

func portOf(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	return defaultPort(u.Scheme)
}

// explicitPort is a URL's port if it is not its scheme's own.
func explicitPort(u *url.URL) string {
	if p := u.Port(); p != defaultPort(u.Scheme) {
		return p
	}
	return ""
}

func pathOf(u *url.URL) string {
	if p := u.EscapedPath(); p != "" {
		return p
	}
	return "/"
}

func bareHost(h string) string { return strings.TrimPrefix(h, "www.") }

// siteOf is the registrable domain of a host, "" where only the host itself
// is a site: an address, or a public suffix.
func siteOf(host string) string {
	if net.ParseIP(strings.Trim(host, "[]")) != nil {
		return ""
	}
	site, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil {
		return ""
	}
	return site
}

// closeness ranks the hosts of a site: the best is the same one, and each
// label that differs is one less.
func closeness(a, b string) int {
	x, y := strings.Split(bareHost(a), "."), strings.Split(bareHost(b), ".")
	score := bestScore
	for i := 1; i <= max(len(x), len(y)); i++ {
		if i > len(x) || i > len(y) || x[len(x)-i] != y[len(y)-i] {
			score--
		}
	}
	return score
}
