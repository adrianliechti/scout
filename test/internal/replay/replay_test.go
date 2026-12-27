package replay

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

// A script can load a second script from the same path. Replaying the
// first response for both can make the script load itself indefinitely.
func TestReplayExecutableURLs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		io.WriteString(w, req.URL.RawQuery)
	}))
	defer srv.Close()
	r := &Transport{Record: true, Dir: t.TempDir(), Next: http.DefaultTransport}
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
		r.Record = record
		for _, query := range []string{"part=1", "part=2"} {
			if got, err := get("script", query); err != nil || got != query {
				t.Fatalf("record=%t, %q: got %q, %v", record, query, got, err)
			}
		}
	}
	if got, err := get("iframe", "part=1#theme=dark"); err != nil || got != "part=1" {
		t.Errorf("themed iframe: got %q, %v", got, err)
	}
	for _, dest := range []string{"script", "worker", "document", "iframe", "prefetch"} {
		if _, err := get(dest, "part=3"); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("unknown %s: got %v, want replay miss", dest, err)
		}
	}
}

func TestDelays(t *testing.T) {
	d := Delay{All: 10, Font: 5, Image: 7, Style: 9}
	for dest, want := range map[string]time.Duration{"font": 15, "image": 17, "style": 19, "document": 10, "script": 10, "": 10} {
		if got := d.latency(dest); got != want {
			t.Errorf("%s delay %s, want %s", dest, got, want)
		}
	}
	if !d.Valid() || (Delay{All: -1}).Valid() || (Delay{Style: -1}).Valid() {
		t.Fatal("incorrect delay validation")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := (Delay{Image: time.Hour}).wait(ctx, "image"); !errors.Is(err, context.Canceled) {
		t.Fatalf("delay did not respect cancellation: %v", err)
	}
}

func TestRecordingIdentity(t *testing.T) {
	dir := t.TempDir()
	r := &Transport{Dir: dir}
	name := r.file("GET", "https://example.test/", nil)
	hash := func() string {
		t.Helper()
		id, err := Digest(dir)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	before := hash()
	if err := r.keep(name, []byte("one")); err != nil {
		t.Fatal(err)
	}
	first := hash()
	if err := r.keep(name, []byte("two")); err != nil {
		t.Fatal(err)
	}
	if next := hash(); next == first || next != hash() || first == before {
		t.Fatal("expected a stable digest sensitive to response contents")
	}
}
