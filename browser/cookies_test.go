package browser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"
)

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// TestCookieValues checks that cookies keep the names and values Chrome
// keeps, which net/http's parser drops (JSON, UTF-8, brackets) or quotes
// (spaces, commas).
func TestCookieValues(t *testing.T) {
	j := newCookieJar()
	u := mustURL(t, "https://example.com/")
	for _, line := range []string{`json={"a":1,"b":"x"}`, `space=hello world`, `utf=café`, `comma=a,b`, `quoted="q"`,
		"tab=a\tb", "\ttrim=\tv\t", `br[0]=1`, `sp ace=1`, `back=a\b`, ` padded = v ; Path=/`, `nameless`, "ctl=a\x01b", `=`} {
		j.SetCookieString(u, line, true)
	}
	want := "json={\"a\":1,\"b\":\"x\"}; space=hello world; utf=café; comma=a,b; quoted=\"q\"; trim=v; br[0]=1; sp ace=1; back=a\\b; padded=v; nameless"
	if got := j.CookieHeader(u); got != want {
		t.Errorf("Cookie header\n got %q\nwant %q", got, want)
	}
}

// TestCookieRules checks the storage and retrieval rules of RFC 6265bis.
func TestCookieRules(t *testing.T) {
	sec := mustURL(t, "https://www.example.com/a/b/page")
	plain := mustURL(t, "http://www.example.com/a/b/page")
	cases := []struct {
		name, line string
		at         *url.URL
		http       bool
		stored     bool
	}{
		{"secure over https", "s=1; Secure", sec, true, true},
		{"secure over http", "s2=1; Secure", plain, true, false},
		{"httponly from DOM", "h=1; HttpOnly", sec, false, false},
		{"httponly from HTTP", "h=1; HttpOnly", sec, true, true},
		{"overwrite httponly from DOM", "h=2", sec, false, false},
		{"__Secure- without Secure", "__Secure-a=1", sec, true, false},
		{"__Secure- lowercase without Secure", "__secure-a=1", sec, true, false},
		{"__Host- with Domain", "__Host-a=1; Secure; Path=/; Domain=example.com", sec, true, false},
		{"__Host- with a path", "__Host-a=1; Secure; Path=/a", sec, true, false},
		{"__Host- valid", "__Host-a=1; Secure; Path=/", sec, true, true},
		{"__Http- from DOM", "__Http-a=1; Secure", sec, false, false},
		{"nameless looking prefixed", "__Host-x", sec, true, false},
		{"SameSite=None without Secure", "n=1; SameSite=None", sec, true, false},
		{"public suffix domain", "p=1; Domain=com", sec, true, false},
		{"foreign domain", "f=1; Domain=other.com", sec, true, false},
		{"parent domain", "d=1; Domain=.Example.com", sec, true, true},
		{"shadowing a secure cookie over http", "s=evil", plain, true, false},
		{"too long", "big=" + string(make([]byte, 4100)), sec, true, false},
	}
	j := newCookieJar()
	for _, c := range cases {
		if got := j.SetCookieString(c.at, c.line, c.http); got != c.stored {
			t.Errorf("%s: stored = %v, want %v", c.name, got, c.stored)
		}
	}
	// s and d have the default path /a/b, longer than __Host-a's.
	if got, want := j.header(sec, false, sameSite), "s=1; d=1; __Host-a=1"; got != want {
		t.Errorf("document.cookie = %q, want %q", got, want)
	}
	if got, want := j.CookieHeader(plain), "h=1; d=1"; got != want {
		t.Errorf("http Cookie header = %q, want %q", got, want)
	}
	if got, want := j.CookieHeader(mustURL(t, "https://example.com/a/b/c")), "d=1"; got != want {
		t.Errorf("parent domain Cookie header = %q, want %q", got, want)
	}
}

// TestCookieOrderAndExpiry checks Cookie header order (longer paths first,
// then older cookies), path matching, Max-Age and Expires.
func TestCookieOrderAndExpiry(t *testing.T) {
	j := newCookieJar()
	u := mustURL(t, "https://example.com/docs/page")
	j.SetCookieString(u, "a=1; Path=/", true)
	j.SetCookieString(u, "b=2", true) // default path /docs
	j.SetCookieString(u, "c=3; Path=/docs/page", true)
	j.SetCookieString(u, "d=4; Path=/do", true) // /do does not path-match /docs
	j.SetCookieString(u, "e=5; Path=/", true)
	if got, want := j.CookieHeader(u), "c=3; b=2; a=1; e=5"; got != want {
		t.Errorf("order = %q, want %q", got, want)
	}
	j.SetCookieString(u, "a=1; Path=/; Max-Age=0", true)
	j.SetCookieString(u, "e=5; Path=/; Expires=Thu, 01 Jan 1970 00:00:00 GMT", true)
	j.SetCookieString(u, "f=6; Path=/; Max-Age=60", true)
	j.SetCookieString(u, "g=7; Path=/; Expires=Wed, 21 Oct 2099 07:28:00 GMT", true)
	if got, want := j.CookieHeader(u), "c=3; b=2; f=6; g=7"; got != want {
		t.Errorf("after expiry = %q, want %q", got, want)
	}
	for _, r := range j.All() {
		if r.Name == "g" && r.Expires.After(time.Now().Add(401*24*time.Hour)) {
			t.Errorf("expiry not capped at 400 days: %v", r.Expires)
		}
	}
}

func TestCookieDate(t *testing.T) {
	for s, want := range map[string]string{
		"Wed, 21 Oct 2015 07:28:00 GMT": "2015-10-21T07:28:00Z",
		"Wednesday, 21-Oct-15 07:28:00": "2015-10-21T07:28:00Z",
		"Sun Nov  6 08:49:37 1994":      "1994-11-06T08:49:37Z",
		"21 oct 69 1:2:3":               "2069-10-21T01:02:03Z",
		"Feb 31 2020 00:00:00":          "",
		"21 Oct 2015":                   "",
		"21 Oct 1600 00:00:00":          "",
	} {
		got, ok := parseCookieDate(s)
		g := ""
		if ok {
			g = got.Format(time.RFC3339)
		}
		if g != want {
			t.Errorf("parseCookieDate(%q) = %q, want %q", s, g, want)
		}
	}
}

// TestCookiesOverHTTP checks cookies end to end: set by responses (a
// redirect's too) with values net/http rejects, sent back as they were
// set, and shown to document.cookie without the HttpOnly ones.
func TestCookiesOverHTTP(t *testing.T) {
	var mu sync.Mutex
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		sent = append(sent, r.URL.Path+" "+r.Header.Get("Cookie"))
		mu.Unlock()
		switch r.URL.Path {
		case "/start":
			w.Header().Add("Set-Cookie", `consent={"ads":false}; Path=/`)
			http.Redirect(w, r, "/page", http.StatusFound)
		case "/page":
			w.Header().Add("Set-Cookie", "session=abc def; HttpOnly; Path=/")
			w.Header().Add("Set-Cookie", "cart[0]=42; Path=/")
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte(`<!doctype html><script>document.cookie = 'name=Zoë'</script>`))
		default:
			w.WriteHeader(204)
		}
	}))
	defer srv.Close()
	b := New(Options{})
	defer b.Close()
	p := b.NewPage()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL+"/start"); err != nil {
		t.Fatal(err)
	}
	if got, want := eval(t, p, `document.cookie`), `consent={"ads":false}; cart[0]=42; name=Zoë`; got != want {
		t.Errorf("document.cookie = %q, want %q", got, want)
	}
	eval(t, p, `fetch('/api').then(() => fetch('/omit', {credentials: 'omit'}))`)
	want := []string{"/start ", `/page consent={"ads":false}`, `/api consent={"ads":false}; session=abc def; cart[0]=42; name=Zoë`, "/omit "}
	for i := 0; i < 200; i++ {
		mu.Lock()
		n := len(sent)
		mu.Unlock()
		if n >= len(want) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(sent) != len(want) {
		t.Fatalf("requests = %q, want %q", sent, want)
	}
	for i := range want {
		if sent[i] != want[i] {
			t.Errorf("request %d = %q, want %q", i, sent[i], want[i])
		}
	}
}
