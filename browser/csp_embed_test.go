package browser

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestRequiredCSPAttribute(t *testing.T) {
	for _, value := range []string{"", " ; ", "script-src *\r\nX-Test: 1", "script-src *\x00", "img-src *, style-src *", "img-src 'none';report-uri /here", "REPORT-TO group", "style-src%20example.org", strings.Repeat("x", 4097)} {
		if parseRequiredCSP(value) != nil {
			t.Errorf("accepted %q", value)
		}
	}
	for _, value := range []string{"style-src\t'self'; img-src https:", "future-directive a", strings.Repeat("x", 4096)} {
		if p := parseRequiredCSP(value); p == nil || p.text != value {
			t.Errorf("dropped %q", value)
		}
	}
}

func TestRequiredCSPIntersection(t *testing.T) {
	u, _ := url.Parse("http://a.test/")
	for _, tt := range []struct {
		required, served string
		ok               bool
	}{
		{"default-src 'none'", "", false},
		{"img-src 'none'", "default-src 'none'", true},
		{"default-src 'none'", "default-src 'none'; img-src *", false},
		{"img-src 'self'", "img-src https://a.test", true},
		{"img-src https://*.a.test", "img-src https://a.test", false},
		{"style-src https://x.a.test:443/ui/", "style-src https://*.a.test:443/ui/, style-src https://x.a.test:*", true},
		{"style-src https://x.a.test:443/ui/", "style-src https://*.a.test:443/, style-src https://x.a.test:*/ui", false},
		{"style-src 'nonce-a'", "style-src 'nonce-b'", true},
		{"style-src 'none'", "style-src 'nonce-a', style-src 'nonce-b'", true},
		{"style-src 'none'", "style-src 'nonce-a', style-src 'unsafe-inline'", false},
		{"style-src 'unsafe-inline'", "style-src 'nonce-a', style-src 'unsafe-inline'", true},
		{"style-src 'unsafe-inline'", "style-src 'nonce-a', style-src 'nonce-a'", false},
		{"script-src 'none'", "script-src 'unsafe-eval', script-src 'wasm-unsafe-eval'", false},
		{"script-src 'nonce-a' 'strict-dynamic'", "script-src https: 'nonce-b' 'strict-dynamic'", true},
		{"script-src 'none'", "script-src 'none';script-src-elem *", false},
	} {
		p := parseRequiredCSP(tt.required)
		got := p.subsumes(parseCSP([]string{tt.served}, u, false), u)
		if got != tt.ok {
			t.Errorf("required %q, served %q: got %v", tt.required, tt.served, got)
		}
	}
}

func TestFrameRequiredCSP(t *testing.T) {
	const policy = "script-src 'none'"
	headers := map[string]string{}
	s := &policySite{heard: func(r *http.Request) { headers[r.URL.Path] = r.Header.Get("Sec-Required-CSP") }, pages: map[string]string{
		"a.test/": "\n\n" + `<!doctype html>
			<iframe id=blocked src=/blocked csp="script-src 'none'"></iframe>
			<iframe id=allowed src=/allowed csp="script-src 'none'"></iframe>
			<iframe id=matching src=/matching csp="script-src 'none'"></iframe>
			<iframe id=local srcdoc="<script>parent.ran=true</script>" csp="script-src 'none'"></iframe>
			<iframe id=plain src=/plain></iframe>`,
		"a.test/blocked":  "Content-Security-Policy-Report-Only: " + policy + "\nAllow-CSP-From: https://other.test\n\n<script>parent.ran=true</script>",
		"a.test/allowed":  "Allow-CSP-From: https://a.test\n\n<script>parent.ran=true</script><iframe csp=\"script-src *\" src=/nested></iframe>",
		"a.test/nested":   "Allow-CSP-From: *\n\n<script>top.ran=true</script>",
		"a.test/matching": "Content-Security-Policy: default-src 'none'\n\n<p>matched</p>",
		"a.test/plain":    "\n\n<script>parent.plainRan=true</script>",
	}}
	p, _ := policyPage(t, s, Options{}, "https://a.test/")
	expect(t, p, `[blocked.contentDocument===null,allowed.contentDocument!==null,matching.contentDocument.body.textContent,!!window.ran,plainRan].join()`, "true,true,matched,false,true")
	expect(t, p, `performance.getEntriesByType("resource").filter(t=>t.initiatorType==="iframe").map(t=>new URL(t.name).pathname+":"+t.responseStatus).sort().join()`, "/allowed:200,/blocked:0,/matching:200,/plain:200")
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, path := range []string{"/blocked", "/allowed", "/matching", "/nested"} {
		if headers[path] != policy {
			t.Errorf("%s: header %q", path, headers[path])
		}
	}
	if headers["/plain"] != "" {
		t.Error("required policy leaked to a sibling")
	}
}

func TestFrameBlockedResponseTiming(t *testing.T) {
	site := downloadSite(func(r *http.Request) *http.Response {
		if r.URL.Path == "/" {
			return siteResponse(r, 200, "text/html", []byte(`<!doctype html>
				<iframe src=/empty csp="default-src 'none'"></iframe>
				<iframe src=/204 csp="default-src 'none'"></iframe>
				<iframe src=/205 csp="default-src 'none'"></iframe>`))
		}
		status := map[string]int{"/empty": 200, "/204": 204, "/205": 205}[r.URL.Path]
		return siteResponse(r, status, "text/html", nil)
	})
	b := New(Options{Transport: site})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(t.Context(), "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	expect(t, p, `Array.from(document.querySelectorAll("iframe"),f=>f.contentDocument===null).join()`, "true,true,true")
	expect(t, p, `performance.getEntriesByType("resource").filter(e=>e.initiatorType==="iframe").map(e=>e.responseStatus+e.domainLookupStart+e.transferSize).join()`, "0,0,0")
}
