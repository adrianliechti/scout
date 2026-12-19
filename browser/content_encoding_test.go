package browser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// brotliScript is a script long enough for the encoder to compress (the
// others are stored in uncompressed meta-blocks).
var brotliScript = `window.ran = 'script ran'; // ` + strings.Repeat("compressed ", 40)

// brotliStreams are the responses' Brotli streams, made with the
// reference encoder at quality 11.
var brotliStreams = map[string]string{
	brotliScript:                 "\x1b\xd5\x01`\x1c\av,\xf8\r*+M.\x1a\x8eP\xe9\r\xf2r2\xb6wz\xda\xdcd\u061b\x1cl\xc0\x81S\x10J\xb6\xb8\x1d\x8f\x16dF*\xd8\xd9\xf4Yh\x87\xf2\n\xec\xd1\x00",
	`#p { color: rgb(1, 2, 3) }`: "\x8b\f\x80#p { color: rgb(1, 2, 3) }\x03",
	`{"ok": true}`:               "\x8b\x05\x80{\"ok\": true}\x03",
}

// TestBrotliResponses checks that responses with Content-Encoding: br are
// decoded, as Chrome does: CDNs serve pre-compressed .br files whatever the
// request asked for (cdn.amplitude.com on zoom.com, cdn.qwtag.com on
// tagesanzeiger.ch), and scout ran their compressed bytes as script.
func TestBrotliResponses(t *testing.T) {
	br := func(s string) []byte {
		b, ok := brotliStreams[s]
		if !ok {
			t.Fatalf("no Brotli stream for %q", s)
		}
		return []byte(b)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte(`<!doctype html><link rel=stylesheet href=/s.css.br><p id=p>p</p><script src=/a.js.br></script>`))
		case "/a.js.br":
			w.Header().Set("Content-Type", "application/javascript")
			w.Header().Set("Content-Encoding", "br")
			w.Write(br(brotliScript))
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
