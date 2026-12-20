package proxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestProxy(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/echo", http.StatusFound)
		case "/echo":
			// two cookies, which a browser would join or hide
			w.Header().Add("Set-Cookie", "a=1; Expires=Wed, 21 Oct 2037 07:28:00 GMT")
			w.Header().Add("Set-Cookie", "b=2")
			w.Header().Set("Connection", "close")
			body, _ := io.ReadAll(r.Body)
			io.WriteString(w, r.Method+" "+r.Header.Get("User-Agent")+" "+r.Header.Get("Cookie")+" "+string(body))
		}
	}))
	defer site.Close()
	proxy := httptest.NewServer(Handler(nil))
	defer proxy.Close()

	do := func(method, target string, header http.Header, body string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, proxy.URL+"?url="+url.QueryEscape(target), strings.NewReader(body))
		req.Header.Set(RequestHeader, Encode(Request{Method: method, Header: header}))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	decode := func(resp *http.Response) Response {
		t.Helper()
		var r Response
		if err := Decode(resp.Header.Get(ResponseHeader), &r); err != nil {
			t.Fatalf("%s: %v", ResponseHeader, err)
		}
		return r
	}

	// Redirects come back to Scout, to follow.
	resp := do(http.MethodGet, site.URL+"/redirect", nil, "")
	resp.Body.Close()
	if r := decode(resp); resp.StatusCode != http.StatusOK || r.Status != http.StatusFound || r.Header.Get("Location") != "/echo" {
		t.Fatalf("redirect: got %d, %+v", resp.StatusCode, r)
	}

	// Scout's method, headers and body go to the site; its headers come
	// back as they were, but for the connection's.
	resp = do(http.MethodPut, site.URL+"/echo", http.Header{"User-Agent": {"Scout"}, "Cookie": {"c=3"}}, "data")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	r := decode(resp)
	if string(body) != "PUT Scout c=3 data" {
		t.Fatalf("got body %q", body)
	}
	if got := r.Header.Values("Set-Cookie"); len(got) != 2 || got[0] != "a=1; Expires=Wed, 21 Oct 2037 07:28:00 GMT" || got[1] != "b=2" {
		t.Fatalf("got cookies %q", got)
	}
	if r.Header.Get("Connection") != "" {
		t.Fatal("passed on a hop-by-hop header")
	}

	// A site that can't be reached is an error, not a response.
	resp = do(http.MethodGet, "http://127.0.0.1:1/", nil, "")
	resp.Body.Close()
	if r := decode(resp); resp.StatusCode != http.StatusBadGateway || r.Error == "" {
		t.Fatalf("unreachable: got %d, %+v", resp.StatusCode, r)
	}

	// The page finds the proxy with a HEAD.
	if resp, err := http.Head(proxy.URL); err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("probe: %v %v", resp, err)
	}
}

func TestProxyRefuses(t *testing.T) {
	proxy := httptest.NewServer(Handler(nil))
	defer proxy.Close()
	for _, tc := range []struct {
		name   string
		target string
		header map[string]string
		want   int
	}{
		{"another site's page", "http://example.com/", map[string]string{"Sec-Fetch-Site": "cross-site", RequestHeader: Encode(Request{Method: "GET"})}, http.StatusForbidden},
		{"no request header", "http://example.com/", nil, http.StatusBadRequest},
		{"not http", "file:///etc/passwd", map[string]string{RequestHeader: Encode(Request{Method: "GET"})}, http.StatusBadRequest},
	} {
		req, _ := http.NewRequest(http.MethodPost, proxy.URL+"?url="+url.QueryEscape(tc.target), nil)
		for k, v := range tc.header {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, resp.StatusCode, tc.want)
		}
	}
}
