package browser

import (
	"strings"
	"testing"
)

func TestWhatwgURLParse(t *testing.T) {
	cases := []struct{ in, base, want string }{
		{"http://example.com/path", "", "http://example.com/path"},
		{"about:blank", "", "about:blank"},
		{"", "http://example.com/path?q=1#frag", "http://example.com/path?q=1"},
		{"http://example.com/a/./b/../c", "", "http://example.com/a/c"},
		{"../../../../../foo", "http://example.com/a/b/c/d", "http://example.com/foo"},
		{"http:\\\\example.com\\path", "", "http://example.com/path"},
		{"http://[::1]:80/", "", "http://[::1]/"},
		{"http://[0:0:0:0:0:0:13.1.68.3]/", "", "http://[::d01:4403]/"},
		{"http://[1:0::]/", "", "http://[1::]/"},
		{"http://0x7f.1/", "", "http://127.0.0.1/"},
		{"http://192.168.0.257/", "", ""},
		{"http://4294967295/", "", "http://255.255.255.255/"},
		{"http://4294967296/", "", ""},
		{"https://räksmörgås.se/", "", "https://xn--rksmrgs-5wao1o.se/"},
		{"https://faß.de/", "", "https://xn--fa-hia.de/"},
		{"http://EXAMPLE.COM:8080/", "", "http://example.com:8080/"},
		{"file:///C|/foo", "", "file:///C:/foo"},
		{"file://localhost/x", "", "file:///x"},
		{"..", "file:///C:/", "file:///C:/"},
		{"sc://ñ.test/", "", "sc://%C3%B1.test/"},
		{"web+demo:/.//not-a-host/", "", "web+demo:/.//not-a-host/"},
		{"mailto:foo@bar.com", "", "mailto:foo@bar.com"},
		{"http://user@domain@host/", "", "http://user%40domain@host/"},
		{"http://a b/", "", ""},
		{"http://ex%41mple.com/", "", "http://example.com/"},
		{"http://example.com/%zz?a b#c d", "", "http://example.com/%zz?a%20b#c%20d"},
		{"//other.com/p", "http://example.com/x", "http://other.com/p"},
		{"#x", "data:text/plain,hi", "data:text/plain,hi#x"},
		{"x", "data:text/plain,hi", ""},
		{"http://", "", ""},
		{"foo.js", "", ""},
		{"http://example.com/?a='b'", "", "http://example.com/?a=%27b%27"},
		{"sc://example.com/?a='b'", "", "sc://example.com/?a='b'"},
	}
	for _, tc := range cases {
		var base *wURL
		if tc.base != "" {
			b, err := whatwgParse(tc.base, nil)
			if err != nil {
				t.Fatalf("base %q: %v", tc.base, err)
			}
			base = b
		}
		u, err := whatwgParse(tc.in, base)
		got := ""
		if err == nil {
			got = u.String()
		}
		if got != tc.want {
			t.Errorf("parse(%q, %q) = %q, want %q", tc.in, tc.base, got, tc.want)
		}
	}
}

func TestWhatwgURLSetters(t *testing.T) {
	cases := []struct{ href, comp, val, want string }{
		{"https://example.com:81/path", "host", "a.com:8080abc", "https://a.com:8080/path"},
		{"https://example.com:8080/path", "host", "b.com:abc", "https://b.com:8080/path"},
		{"https://example.com:8080/path", "host", "c.com:65536", "https://c.com:8080/path"},
		{"https://example.com/path", "host", "d.com:\t90\n", "https://d.com:90/path"},
		{"http://example.net/path", "host", "example.com/stuff", "http://example.com/path"},
		{"sc://x/", "hostname", "\t", "sc:///"},
		{"https://example.com/path", "hostname", "", "https://example.com/path"},
		{"https://example.com/path", "protocol", "ftp:x", "ftp://example.com/path"},
		{"http://example.com/path", "protocol", "ssh", "http://example.com/path"},
		{"https://example.com:8080/path", "port", "443", "https://example.com/path"},
		{"https://example.com/path", "port", "+82", "https://example.com/path"},
		{"file:///tmp/x", "port", "8080", "file:///tmp/x"},
		{"https://example.com/path", "pathname", "a b/c", "https://example.com/a%20b/c"},
		{"https://example.com/path", "username", "user@domain", "https://user%40domain@example.com/path"},
		{"https://example.com/path?a=b#hash", "search", "", "https://example.com/path#hash"},
		{"https://example.com/path", "hash", "a b", "https://example.com/path#a%20b"},
		{"mailto:foo@bar.com", "username", "user", "mailto:foo@bar.com"},
	}
	for _, tc := range cases {
		u, err := whatwgParse(tc.href, nil)
		if err != nil {
			t.Fatalf("%q: %v", tc.href, err)
		}
		u.set(tc.comp, tc.val, false)
		if got := u.String(); got != tc.want {
			t.Errorf("%q.%s = %q: got %q, want %q", tc.href, tc.comp, tc.val, got, tc.want)
		}
	}
}

// Long opaque paths and fragments (data: URLs of megabytes) parse in
// linear time, with the same encoding.
func TestURLLongOpaquePath(t *testing.T) {
	data := strings.Repeat("ab c\x01é", 1<<18)
	u := &wURL{}
	if err := u.parse("data:text/plain,"+data+" #fr ag\x01", nil, 0); err != nil {
		t.Fatal(err)
	}
	want := "text/plain," + strings.ReplaceAll(strings.ReplaceAll(data, "\x01", "%01"), "é", "%C3%A9") + "%20"
	if u.opath != want || u.frag != "fr%20ag%01" {
		t.Errorf("opaque path %q..., fragment %q", u.opath[:40], u.frag)
	}
}

// TestResolveHost: what elements load has the host that their URL properties
// tell.
func TestResolveHost(t *testing.T) {
	b := New(Options{})
	defer b.Close()
	p := b.NewPage()
	defer p.Close()
	if err := p.Navigate(t.Context(), "data:text/html,x"); err != nil {
		t.Fatal(err)
	}
	for ref, want := range map[string]string{
		"http://0x7f.1:81/x":      "http://127.0.0.1:81/x",
		"http://2130706433/":      "http://127.0.0.1/",
		"http://EXAMPLE.com/A":    "http://example.com/A",
		"http://ex%61mple.com/":   "http://example.com/",
		"https://münchen.de/":     "https://xn--mnchen-3ya.de/",
		"http://[0:0::1]/":        "http://[::1]/",
		"http://example.com:81/a": "http://example.com:81/a",
	} {
		if err := p.Do(func(c *Context) {
			if u, err := c.resolve(ref); err != nil || u.String() != want {
				t.Errorf("resolve(%q) = %v (%v), want %s", ref, u, err, want)
			}
		}); err != nil {
			t.Fatal(err)
		}
	}
}
