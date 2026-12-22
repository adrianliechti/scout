package browser

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

var coded = map[string]string{
	"gzip":    "H4sIAAAAAAAAA7NRTMlPLqksSFXIKMnNsbMpySzJSbVzzk9JTbHRh3BsCuw8UnNy8nUUkkHCCuX5RTkpegqjYgMnBgBn6bQMtgEAAA==",
	"deflate": "eJyzUUzJTy6pLEhVyCjJzbGzKcksyUm1c85PSU2x0YdwbArsPFJzcvJ1FJJBwgrl+UU5KXoKo2IDJwYAeoGWPQ==",
	"raw":     "s1FMyU8uqSxIVcgoyc2xsynJLMlJtXPOT0lNsdGHcGwK7DxSc3LydRSSQcIK5flFOSl6CqNiAycGAA==",
	"br":      "G7UBGIzTZbRX+aYmexuDm2VDPrABB04BJbjYRgvBsAEHGjewT1YjnsMV+BJrFlLQbQY=",
	"zstd":    "KLUv/WC2AOUBAAQDPCFkb2N0eXBlIGh0bWw+PHRpdGxlPkNvZGVkPC88cD5IZWxsbywgYyB3b3JsZC4gAxAEeadclw8wJw==",
}

// The page of coded, compressed in the codings the browser asks for.
func TestContentCoding(t *testing.T) {
	want := "<!doctype html><title>Coded</title><p>" + strings.Repeat("Hello, coded world. ", 20)
	var accept string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		accept = r.Header.Get("Accept-Encoding")
		name := strings.TrimPrefix(r.URL.Path, "/")
		body, _ := base64.StdEncoding.DecodeString(coded[name])
		if name == "raw" {
			name = "deflate"
		}
		if name == "empty" {
			name = "br"
		}
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Encoding", name)
		w.Header().Set("Cache-Control", "max-age=60")
		w.Write(body)
	}))
	defer server.Close()
	b := New(Options{})
	defer b.Close()
	for name := range coded {
		res, err := b.Client().Get(server.URL + "/" + name)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || string(got) != want || res.Header.Get("Content-Encoding") != "" {
			t.Errorf("%s: %q, %v, %v", name, got, err, res.Header)
		}
		body, _ := base64.StdEncoding.DecodeString(coded[name])
		if name != "raw" {
			if got, err := decodeContent(name, body); err != nil || string(got) != want {
				t.Errorf("decodeContent %s: %q, %v", name, got, err)
			}
		}
	}
	if accept != "gzip, deflate, br, zstd" {
		t.Errorf("Accept-Encoding: %q", accept)
	}
	if res, err := b.Client().Get(server.URL + "/empty"); err != nil {
		t.Error(err)
	} else if got, err := io.ReadAll(res.Body); err != nil || len(got) != 0 {
		t.Errorf("empty: %q, %v", got, err)
	}
	p := b.NewPage()
	openSite(t, p, server.URL+"/zstd")
	// The page sees the headers as they were sent, from the cache too.
	expectEval(t, p, [][2]string{{"document.title", "Coded"}})
	for range 2 {
		got := await(t, p, `fetch('/br').then(async (r) => (await r.text()).length + ' ' + r.headers.get('content-encoding') + ' ' + r.headers.get('content-length'))`)
		if want := fmt.Sprintf("%d br %d", len(want), base64.StdEncoding.DecodedLen(len(coded["br"]))-strings.Count(coded["br"], "=")); got != want {
			t.Errorf("fetch: %q, want %q", got, want)
		}
	}
}
