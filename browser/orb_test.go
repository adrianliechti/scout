package browser

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestScriptResponseBlocking checks which script responses run, as in
// Chrome 158: image, audio, video and CSV types never run, nosniff ones
// only with a JavaScript type, and a cross-origin no-cors response that
// sniffs as JSON, HTML or XML is blocked by ORB, whatever its type. A
// blocked script fires error and throws nothing. www.163.com loads a
// `{ "result": 0 }` text/plain reply through <script src>, which threw
// "SyntaxError: Unexpected token ':'".
func TestScriptResponseBlocking(t *testing.T) {
	files := func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Has("nosniff") {
			w.Header().Set("X-Content-Type-Options", "nosniff")
		}
		if q.Has("acao") {
			w.Header().Set("Access-Control-Allow-Origin", "*")
		}
		w.Header().Set("Content-Type", q.Get("ct"))
		body := map[string]string{
			"js":    "window.ran = (window.ran || 0) + 1;",
			"json":  `{ "result": 0 }`,
			"wsjs":  "  \n\t{\"a\":1}",
			"html":  "<!doctype html><html><body>x</body></html>",
			"tag":   "<script>x</script>",
			"xml":   `<?xml version="1.0"?><a/>`,
			"pb":    ")]}'\n{\"a\":1}",
			"pbws":  "{} && {\"a\":1}",
			"arr":   "[1, 2, 3]",
			"block": "{}",
		}[strings.TrimPrefix(r.URL.Path, "/")]
		fmt.Fprint(w, body)
	}
	other := httptest.NewServer(http.HandlerFunc(files))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			files(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!DOCTYPE html><body>`)
	}))
	defer srv.Close()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	x := other.URL
	cases := []struct{ src, want string }{
		{"/js?ct=image/png", "error"},
		{"/js?ct=text/csv", "error"},
		{"/js?ct=video/mp4", "error"},
		{"/js?ct=text/plain&nosniff", "error"},
		{"/js?ct=text/javascript&nosniff", "load 1"},
		{"/json?ct=text/plain", "load SyntaxError"}, // same origin: no ORB
		{x + "/json?ct=text/plain", "error"},
		{x + "/json?ct=application/json", "error"},
		{x + "/json?ct=text/javascript", "error"},
		{x + "/json?ct=text/css", "load *"}, // (Chrome mutes the error: "Script error.")
		{x + "/wsjs?ct=text/plain", "error"},
		{x + "/html?ct=text/html", "error"},
		{x + "/html?ct=text/javascript", "error"},
		{x + "/tag?ct=text/plain", "error"},
		{x + "/xml?ct=application/xml", "error"},
		{x + "/pb?ct=text/plain", "error"},
		{x + "/pbws?ct=text/javascript", "error"},
		{x + "/js?ct=application/pdf", "error"},
		{x + "/js?ct=text/html", "load 1"},
		{x + "/js?ct=application/json", "load 1"},
		{x + "/js?ct=", "load 1"},
		{x + "/arr?ct=text/plain", "load"},
		{x + "/block?ct=text/plain", "load"},
		{x + "/json?ct=text/plain&acao", "load SyntaxError"}, // crossorigin: CORS, not ORB
	}
	for _, tc := range cases {
		co := ""
		if strings.Contains(tc.src, "acao") {
			co = "s.crossOrigin = 'anonymous';"
		}
		src := `new Promise(done => { window.ran = 0; let err = '';
			const onerr = e => { err = ' ' + (e.error ? e.error.name : e.message); e.preventDefault(); };
			window.addEventListener('error', onerr);
			const s = document.createElement('script'); ` + co + ` s.src = ` + jsQuote(tc.src) + `;
			const end = ev => { window.removeEventListener('error', onerr); done(ev.type + (window.ran ? ' ' + window.ran : '') + err); };
			s.onload = s.onerror = end; document.body.append(s); })`
		got := await(t, p, src)
		if prefix, ok := strings.CutSuffix(tc.want, "*"); ok && strings.HasPrefix(got, prefix) {
			continue
		}
		if got != tc.want {
			t.Errorf("%s: %q, want %q", tc.src, got, tc.want)
		}
	}
}

func TestSniffJSONObject(t *testing.T) {
	for in, want := range map[string]bool{
		`{"a":1}`: true, ` { "a" : 1 }`: true, `{"a\"b": 1}`: true, `{"a"`: false, `{'a': 1}`: false,
		`{}`: false, `[1]`: false, `{"a" + 1}`: false, `{a: 1}`: false,
	} {
		if got := sniffJSONObject([]byte(in)); got != want {
			t.Errorf("sniffJSONObject(%q) = %v", in, got)
		}
	}
}
