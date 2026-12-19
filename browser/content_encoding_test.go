package browser

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/andybalholm/brotli"
)

// TestBrotliResponses checks that responses with Content-Encoding: br are
// decoded, as Chrome does: CDNs serve pre-compressed .br files whatever the
// request asked for (cdn.amplitude.com on zoom.com, cdn.qwtag.com on
// tagesanzeiger.ch), and scout ran their compressed bytes as script.
func TestBrotliResponses(t *testing.T) {
	br := func(s string) []byte {
		var b bytes.Buffer
		w := brotli.NewWriter(&b)
		w.Write([]byte(s))
		w.Close()
		return b.Bytes()
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte(`<!doctype html><link rel=stylesheet href=/s.css.br><p id=p>p</p><script src=/a.js.br></script>`))
		case "/a.js.br":
			w.Header().Set("Content-Type", "application/javascript")
			w.Header().Set("Content-Encoding", "br")
			w.Write(br(`window.ran = 'script ran';`))
		case "/s.css.br":
			w.Header().Set("Content-Type", "text/css")
			w.Header().Set("Content-Encoding", "br")
			w.Write(br(`#p { color: rgb(1, 2, 3) }`))
		case "/d.json.br":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Encoding", "br")
			w.Write(br(`{"ok": true}`))
		}
	}))
	defer srv.Close()
	b := New(Options{})
	defer b.Close()
	p := b.NewPage()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{
		{`window.ran`, "script ran"},
		{`getComputedStyle(p).color`, "rgb(1, 2, 3)"},
	})
	if got := await(t, p, `fetch('/d.json.br').then(async (r) => (await r.json()).ok + ' ' + r.headers.get('content-encoding'))`); got != "true br" {
		t.Errorf("fetch = %q", got)
	}
}
