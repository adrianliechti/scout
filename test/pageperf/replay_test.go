package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

// A script can load a second script from the same path. Replaying the
// first response for both can make the script load itself indefinitely.
func TestReplayExecutableURLs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		io.WriteString(w, req.URL.RawQuery)
	}))
	defer srv.Close()
	r := &replay{record: true, dir: t.TempDir(), next: http.DefaultTransport}
	client := &http.Client{Transport: r}
	get := func(dest, query string) (string, error) {
		t.Helper()
		req, err := http.NewRequest("GET", srv.URL+"/asset?"+query, nil)
		if err != nil {
			t.Fatal(err)
		}
		if dest == "prefetch" {
			req.Header.Set("Sec-Purpose", "prefetch")
			dest = "empty"
		}
		req.Header.Set("Sec-Fetch-Dest", dest)
		res, err := client.Do(req)
		if err != nil {
			return "", err
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		return string(body), err
	}
	if got, err := get("image", "cache=1"); err != nil || got != "cache=1" {
		t.Fatalf("record fallback: got %q, %v", got, err)
	}
	for _, record := range []bool{true, false} {
		r.record = record
		for _, query := range []string{"part=1", "part=2"} {
			if got, err := get("script", query); err != nil || got != query {
				t.Fatalf("record=%t, %q: got %q, %v", record, query, got, err)
			}
		}
	}
	for _, dest := range []string{"script", "worker", "document", "iframe", "prefetch"} {
		if _, err := get(dest, "part=3"); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("unknown %s: got %v, want replay miss", dest, err)
		}
	}
}
