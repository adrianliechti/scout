package browser

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A form on one origin posts to another with the original search in its
// action. Follow the redirect back with the new cookie and without the
// POST headers. Exercise the label's click, including a hidden checkbox.
func TestFormPostRedirect(t *testing.T) {
	var start, check *httptest.Server
	check = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Method != "POST" || r.URL.RawQuery != "q=two%20words&next=%2F" || string(body) != "choice=on&submit=ok" {
			t.Errorf("submission: %s %s %q", r.Method, r.URL, body)
		}
		if r.Header.Get("Origin") != start.URL || r.Referer() != start.URL+"/" {
			t.Errorf("submission headers: %v", r.Header)
		}
		http.SetCookie(w, &http.Cookie{Name: "confirmed", Value: "yes", Path: "/"})
		http.Redirect(w, r, start.URL+"/continue", http.StatusTemporaryRedirect)
	}))
	defer check.Close()
	start = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/continue":
			body, _ := io.ReadAll(r.Body)
			if r.Method != "POST" || string(body) != "choice=on&submit=ok" || r.Header.Get("Origin") != "null" ||
				r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
				t.Errorf("redirected POST: %s %q %v", r.Method, body, r.Header)
			}
			w.Header().Set("Location", "/results?q=two words")
			w.WriteHeader(http.StatusSeeOther)
			return
		case "/results":
			if r.Method != "GET" || r.Header.Get("Content-Type") != "" || r.Header.Get("Origin") != "" || r.Header.Get("Cookie") != "confirmed=yes" {
				t.Errorf("after redirect: %s %v", r.Method, r.Header)
			}
			io.WriteString(w, "<title>Results</title>")
			return
		}
		fmt.Fprintf(w, `<!DOCTYPE html><form method="POST" action="%s/check?q=two words&amp;next=%%2F">
			<label for="one"><input type="checkbox" id="one" name="choice" style="display:none"><span id="tile">One</span></label>
			<input type="checkbox" name="other"><button id="submit" name="submit" value="ok">Submit</button>
		</form>`, strings.TrimPrefix(check.URL, "http:"))
	}))
	defer start.Close()
	b := New(Options{Cache: MemoryCache()})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(t.Context(), start.URL+"/search"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"tile", "submit"} {
		var x, y float64
		if _, err := fmt.Sscan(eval(t, p, `{const r = document.getElementById("`+id+`").getBoundingClientRect(); (r.x + 2) + ' ' + (r.y + 2)}`), &x, &y); err != nil {
			t.Fatal(err)
		}
		click(t, p, x, y)
	}
	waitEval(t, p, "location.href", start.URL+"/results?q=two%20words")
	waitEval(t, p, "document.title", "Results")
}

func TestDocumentRefresh(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/meta":
			io.WriteString(w, `<base href="/dir/"><meta http-equiv="refresh" content="0;url=javascript:alert(1)">
				<meta http-equiv="Refresh" content=" 0; URL = 'results?q=two words&amp;n=2' ">
				<meta http-equiv="refresh" content="0;url=/wrong">`)
		case "/header":
			w.Header().Set("Refresh", "0, /dir/results?q=two%20words&n=2")
			io.WriteString(w, `<meta http-equiv="refresh" content="0;url=/wrong">`)
		case "/dir/results":
			io.WriteString(w, "<title>Results</title>")
		}
	}))
	defer srv.Close()
	b := New(Options{})
	defer b.Close()
	for _, path := range []string{"/meta", "/header"} {
		t.Run(path, func(t *testing.T) {
			p := b.NewPage()
			defer p.Close()
			if err := p.Navigate(t.Context(), srv.URL+path); err != nil {
				t.Fatal(err)
			}
			waitEval(t, p, "location.href", srv.URL+"/dir/results?q=two%20words&n=2")
			if got := eval(t, p, "document.referrer + ' ' + history.length"); got != srv.URL+path+" 1" {
				t.Errorf("refresh referrer and session history: %s", got)
			}
		})
	}
}

func TestRefreshNavigationType(t *testing.T) {
	for _, test := range []struct{ refresh, want string }{
		{"0", "reload,false"},
		{"0;url=/current", "reload,false"},
		{"0;url=#", "replace,true"},
		{"0;url=#here", "replace,true"},
		{"0;url=/different", "replace,false"},
	} {
		t.Run(test.refresh, func(t *testing.T) {
			site := &policySite{pages: map[string]string{
				"page.test/current": "Content-Type: text/html\n\n" + `<script>
					navigation.onnavigate = e => {
						e.preventDefault();
						window.observed = [e.navigationType, e.destination.sameDocument].join();
					};
				</script><meta http-equiv="refresh" content="` + test.refresh + `">`,
			}}
			p, _ := policyPage(t, site, Options{}, "https://page.test/current")
			waitEval(t, p, "window.observed", test.want)
		})
	}
}

func TestRefreshDelay(t *testing.T) {
	for _, tc := range []struct {
		value  string
		delay  time.Duration
		target string
	}{
		{"30", 30 * time.Second, ""},
		{"1.5; URL=/next?x=1;y=2", time.Second, "/next?x=1;y=2"},
		{` 0 , "/quoted path" `, 0, "/quoted path"},
		{"0 /next", 0, "/next"},
	} {
		if delay, target, ok := parseRefresh(tc.value); !ok || delay != tc.delay || target != tc.target {
			t.Errorf("parseRefresh(%q) = %v, %q, %v", tc.value, delay, target, ok)
		}
	}
	for _, invalid := range []string{"", "-1;url=/bad", "url=/bad", "0invalid", "9999999999999999"} {
		if _, _, ok := parseRefresh(invalid); ok {
			t.Errorf("accepted malformed refresh %q", invalid)
		}
	}
}
