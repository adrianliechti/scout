package passwords

import (
	"testing"

	"github.com/adrianliechti/scout/browser"
)

func TestMatch(t *testing.T) {
	const none = 0
	for _, tt := range []struct {
		mode      Mode
		rule      string
		page      string
		wantScore int
	}{
		{SameSite, "https://example.com", "https://example.com/login?x#y", 1000},
		{SameSite, "example.com/deep/path", "https://example.com/", 1000},
		{SameSite, "https://www.example.com", "https://example.com/", 1000},
		{SameSite, "https://example.com", "https://login.example.com/", 999},
		{SameSite, "https://login.example.com", "https://a.b.example.com/", 998},
		{SameSite, "https://example.com", "https://example.com.evil.net/", none},
		{SameSite, "https://example.com", "https://badexample.com/", none},
		{SameSite, "https://a.co.uk", "https://b.co.uk/", none},
		{SameSite, "https://ada.github.io", "https://eve.github.io/", none},
		{SameSite, "https://bücher.example", "https://xn--bcher-kva.example/", 1000},
		{SameSite, "https://example.com", "http://example.com/", none},
		{SameSite, "http://example.com", "https://example.com/", 1000},
		{SameSite, "http://example.com", "http://example.com/", 1000},
		{SameSite, "https://example.com:8443", "https://example.com/", 1000},
		{SameSite, "https://example.com", "https://example.com:8443/", none},
		{SameSite, "https://example.com:8443", "https://example.com:8443/", 1000},
		{SameSite, "http://localhost:3000", "http://localhost:3000/", 1000},
		{SameSite, "http://localhost:3000", "http://localhost:4000/", none},
		{SameSite, "http://192.168.1.1", "http://192.168.1.1/", 1000},
		{SameSite, "http://192.168.1.1", "http://10.168.1.1/", none},
		{SameSite, "http://[::1]:80", "http://[::1]/", 1000},
		{SameSite, "javascript:alert(1)", "https://example.com/", none},
		{SameSite, "file:///etc/passwd", "https://example.com/", none},
		{SameSite, "not a url", "https://example.com/", none},
		{SameSite, "", "https://example.com/", none},

		{SameHost, "https://example.com", "https://www.example.com/x", 1000},
		{SameHost, "https://example.com", "https://login.example.com/", none},
		{SamePath, "https://example.com/a", "https://example.com/a?b", 1000},
		{SamePath, "https://example.com/a", "https://example.com/a/b", none},
		{SamePath, "https://example.com", "https://example.com/", 1000},
		{PathStart, "https://example.com/a", "https://example.com/a/b", 1000},
		{PathStart, "https://example.com/a", "https://example.com/b", none},
		{PathStart, "https://example.com", "https://example.com.evil.net/", none},

		{Glob, "*.example.com", "https://a.example.com/p", 1000},
		{Glob, "*.example.com", "https://a.b.example.com/", none},
		{Glob, "**.example.com", "https://a.b.example.com/", 1000},
		{Glob, "*.example.com", "https://example.com/", none},
		{Glob, "**.example.com", "https://evil.net/x.example.com", none},
		{Glob, "**.example.com/*", "https://evil.net/x.example.com/p", none},
		{Glob, "https://example.com/*/login", "https://example.com/en/login", 1000},
		{Glob, "https://example.com/*/login", "https://example.com/en/us/login", none},
		{Glob, "https://*.example.com", "http://a.example.com/", none},
		{Glob, "*.example.com:8443", "https://a.example.com:8443/", 1000},
		{Glob, "*.example.com", "https://a.example.com:8443/", none},
		{Glob, "a+b.example.com", "https://aab.example.com/", none},
		{Glob, "ftp://example.com", "https://example.com/", none},

		{Regexp, `^https://(a|b)\.example\.com/`, "https://A.example.com/x", 1000},
		{Regexp, `^https://(a|b)\.example\.com/`, "https://c.example.com/x", none},
		{Regexp, `a|^$`, "https://xyz.net/", none},
		{Regexp, `(`, "https://example.com/", none},
	} {
		page, err := browser.ParseURL(tt.page, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := match(matchers([]Rule{{tt.rule, tt.mode}}), page); got != tt.wantScore {
			t.Errorf("mode %d %q at %s: got %d, want %d", tt.mode, tt.rule, tt.page, got, tt.wantScore)
		}
	}
	rules := matchers([]Rule{{"https://example.com", SameSite}, {"https://example.com/admin", Never}})
	for page, want := range map[string]int{"https://example.com/": 1000, "https://example.com/admin?x": 0, "https://example.com/admin/x": 1000} {
		u, _ := browser.ParseURL(page, nil)
		if got := match(rules, u); got != want {
			t.Errorf("never: %s: got %d, want %d", page, got, want)
		}
	}
}
