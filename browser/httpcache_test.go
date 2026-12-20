package browser

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"
)

// origin is a server for the cache's tests: it answers each path with the
// headers handler gives, and counts the requests that reach it.
type origin struct {
	mu      sync.Mutex
	hits    map[string]int
	last    map[string]*http.Request
	handler func(r *http.Request) (status int, h http.Header, body string)
}

func (o *origin) RoundTrip(r *http.Request) (*http.Response, error) {
	o.mu.Lock()
	if o.hits == nil {
		o.hits, o.last = map[string]int{}, map[string]*http.Request{}
	}
	o.hits[r.URL.Path]++
	o.last[r.URL.Path] = r
	o.mu.Unlock()
	status, hdr, body := o.handler(r)
	h := http.Header{} // (canonical keys, as net/http gives them)
	for k, vs := range hdr {
		h[http.CanonicalHeaderKey(k)] = vs
	}
	return &http.Response{StatusCode: status, Status: fmt.Sprintf("%d %s", status, http.StatusText(status)), Header: h,
		Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)), Request: r}, nil
}

func (o *origin) count(path string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.hits[path]
}

// get requests URL u through the cache as a document of site does.
func get(t *testing.T, rt http.RoundTripper, site, u string, h ...string) (int, string, http.Header) {
	t.Helper()
	return getMode(t, rt, site, "", u, h...)
}

func getMode(t *testing.T, rt http.RoundTripper, site, mode, u string, h ...string) (int, string, http.Header) {
	t.Helper()
	initiator, _ := url.Parse(site)
	ctx := withCache(context.Background(), cacheRequest{partition: cachePartition(resourceRequest{initiator: initiator}), mode: mode})
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	for i := 0; i+1 < len(h); i += 2 {
		req.Header.Set(h[i], h[i+1])
	}
	res, err := rt.RoundTrip(req)
	if err != nil {
		return 0, err.Error(), nil
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b), res.Header
}

func cached(next http.RoundTripper, fsys CacheFS, size int64) http.RoundTripper {
	return &cacheTransport{cache: newHTTPCache(fsys, size), next: next}
}

func TestHTTPCacheFreshness(t *testing.T) {
	lastModified := time.Now().Add(-100 * time.Hour).UTC().Format(http.TimeFormat)
	o := &origin{handler: func(r *http.Request) (int, http.Header, string) {
		date := time.Now().UTC().Format(http.TimeFormat)
		switch r.URL.Path {
		case "/max-age":
			return 200, http.Header{"Cache-Control": {"max-age=60"}, "Date": {date}}, "fresh"
		case "/expires":
			return 200, http.Header{"Expires": {time.Now().Add(time.Hour).UTC().Format(http.TimeFormat)}, "Date": {date}}, "fresh"
		case "/expired":
			return 200, http.Header{"Expires": {"0"}, "Date": {date}}, "stale"
		case "/no-store":
			return 200, http.Header{"Cache-Control": {"no-store, max-age=60"}}, "secret"
		case "/heuristic":
			// a tenth of 100 hours: fresh for 10 hours
			return 200, http.Header{"Last-Modified": {lastModified}, "Date": {date}}, "old"
		case "/moved":
			return 301, http.Header{"Location": {"/max-age"}}, ""
		case "/found":
			return 302, http.Header{"Location": {"/max-age"}}, ""
		case "/aged":
			return 200, http.Header{"Cache-Control": {"max-age=60"}, "Age": {"120"}, "Date": {date}}, "aged"
		case "/error":
			return 500, http.Header{"Cache-Control": {"max-age=60"}}, "error"
		}
		return 404, nil, ""
	}}
	rt := cached(o, MemoryCache(), 0)
	for _, tc := range []struct {
		path string
		hits int // after two requests
	}{
		{"/max-age", 1},
		{"/expires", 1},
		{"/expired", 2},
		{"/no-store", 2},
		{"/heuristic", 1},
		{"/moved", 1},
		{"/found", 2},
		{"/aged", 2},
		{"/error", 2},
	} {
		for range 2 {
			get(t, rt, "https://a.test", "https://a.test"+tc.path)
		}
		if n := o.count(tc.path); n != tc.hits {
			t.Errorf("%s: %d requests reached the server, want %d", tc.path, n, tc.hits)
		}
	}
	// a response from the cache is the response
	if code, body, h := get(t, rt, "https://a.test", "https://a.test/max-age"); code != 200 || body != "fresh" || h.Get("Cache-Control") != "max-age=60" {
		t.Errorf("from the cache: %d %q %v", code, body, h)
	}
	// the request's own directives
	get(t, rt, "https://a.test", "https://a.test/max-age", "Cache-Control", "no-cache")
	get(t, rt, "https://a.test", "https://a.test/max-age", "Pragma", "no-cache")
	get(t, rt, "https://a.test", "https://a.test/max-age", "Cache-Control", "max-age=0")
	if n := o.count("/max-age"); n != 4 {
		t.Errorf("no-cache, Pragma and max-age=0 requests: %d requests reached the server, want 4", n)
	}
}

func TestHTTPCacheRevalidation(t *testing.T) {
	version := "1"
	o := &origin{handler: func(r *http.Request) (int, http.Header, string) {
		etag := `"v` + version + `"`
		if r.Header.Get("If-None-Match") == etag {
			return 304, http.Header{"ETag": {etag}, "Cache-Control": {"max-age=0"}, "X-Checked": {"yes"}}, ""
		}
		return 200, http.Header{"ETag": {etag}, "Cache-Control": {"no-cache"}, "Content-Type": {"text/plain"}, "Set-Cookie": {"a=b"}}, "body " + version
	}}
	rt := cached(o, MemoryCache(), 0)
	if _, body, h := get(t, rt, "https://a.test", "https://a.test/r"); body != "body 1" || h.Get("Set-Cookie") != "a=b" {
		t.Fatalf("first: %q %v", body, h)
	}
	code, body, h := get(t, rt, "https://a.test", "https://a.test/r")
	if code != 200 || body != "body 1" || h.Get("X-Checked") != "yes" || h.Get("Content-Type") != "text/plain" {
		t.Errorf("revalidated: %d %q %v", code, body, h)
	}
	if h.Get("Set-Cookie") != "" {
		t.Errorf("a stored response sets cookies again: %v", h)
	}
	if got := o.last["/r"].Header.Get("If-None-Match"); got != `"v1"` {
		t.Errorf("If-None-Match = %q", got)
	}
	version = "2"
	if _, body, _ := get(t, rt, "https://a.test", "https://a.test/r"); body != "body 2" {
		t.Errorf("changed: %q", body)
	}
	// the page's own conditional request is the page's
	if code, _, _ := get(t, rt, "https://a.test", "https://a.test/r", "If-None-Match", `"v2"`); code != 304 {
		t.Errorf("the page's conditional request: %d", code)
	}
	if n := o.count("/r"); n != 4 {
		t.Errorf("%d requests reached the server, want 4", n)
	}
}

func TestHTTPCacheVaryAndPartitions(t *testing.T) {
	o := &origin{handler: func(r *http.Request) (int, http.Header, string) {
		return 200, http.Header{"Cache-Control": {"max-age=60"}, "Vary": {"Accept-Language"}}, r.Header.Get("Accept-Language")
	}}
	rt := cached(o, MemoryCache(), 0)
	get(t, rt, "https://a.test", "https://cdn.test/v", "Accept-Language", "de")
	if _, body, _ := get(t, rt, "https://a.test", "https://cdn.test/v", "Accept-Language", "de"); body != "de" {
		t.Errorf("same Accept-Language: %q", body)
	}
	if _, body, _ := get(t, rt, "https://a.test", "https://cdn.test/v", "Accept-Language", "fr"); body != "fr" {
		t.Errorf("another Accept-Language: %q", body)
	}
	if n := o.count("/v"); n != 2 {
		t.Errorf("Vary: %d requests reached the server, want 2", n)
	}
	// the same URL from another site's documents is another entry
	get(t, rt, "https://b.test", "https://cdn.test/v", "Accept-Language", "fr")
	if n := o.count("/v"); n != 3 {
		t.Errorf("partitions: %d requests reached the server, want 3", n)
	}
	// subdomains are the same site
	get(t, rt, "https://www.b.test", "https://cdn.test/v", "Accept-Language", "fr")
	if n := o.count("/v"); n != 3 {
		t.Errorf("same site: %d requests reached the server, want 3", n)
	}
}

func TestHTTPCacheModes(t *testing.T) {
	o := &origin{handler: func(r *http.Request) (int, http.Header, string) {
		return 200, http.Header{"Cache-Control": {"max-age=60"}, "ETag": {`"x"`}}, "x"
	}}
	rt := cached(o, MemoryCache(), 0)
	u := "https://a.test/m"
	if code, msg, _ := getMode(t, rt, "https://a.test", "only-if-cached", u); code != 0 || !strings.Contains(msg, "only-if-cached") {
		t.Errorf("only-if-cached before: %d %q", code, msg)
	}
	get(t, rt, "https://a.test", u)
	for _, tc := range []struct {
		mode string
		hits int
	}{{"", 1}, {"force-cache", 1}, {"only-if-cached", 1}, {"no-store", 2}, {"reload", 3}, {"no-cache", 4}} {
		getMode(t, rt, "https://a.test", tc.mode, u)
		if n := o.count("/m"); n != tc.hits {
			t.Errorf("cache mode %q: %d requests reached the server, want %d", tc.mode, n, tc.hits)
		}
	}
	if got := o.last["/m"].Header.Get("If-None-Match"); got != `"x"` {
		t.Errorf("no-cache revalidates: If-None-Match = %q", got)
	}
	// an unsafe method invalidates the URL
	ctx := withCache(context.Background(), cacheRequest{partition: "https://a.test"})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader("x"))
	if res, err := rt.RoundTrip(req); err == nil {
		res.Body.Close()
	}
	get(t, rt, "https://a.test", u)
	if n := o.count("/m"); n != 6 {
		t.Errorf("after a POST: %d requests reached the server, want 6", n)
	}
}

// Concurrent requests for an entry wait for the first: one reaches the
// server.
func TestHTTPCacheLock(t *testing.T) {
	release := make(chan struct{})
	o := &origin{handler: func(r *http.Request) (int, http.Header, string) {
		<-release
		return 200, http.Header{"Cache-Control": {"max-age=60"}}, "once"
	}}
	rt := cached(o, MemoryCache(), 0)
	var wg sync.WaitGroup
	var ok atomic.Int32
	for range 5 {
		wg.Go(func() {
			if _, body, _ := get(t, rt, "https://a.test", "https://a.test/l"); body == "once" {
				ok.Add(1)
			}
		})
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if ok.Load() != 5 || o.count("/l") != 1 {
		t.Errorf("%d answers, %d requests reached the server", ok.Load(), o.count("/l"))
	}
}

func TestHTTPCacheEviction(t *testing.T) {
	o := &origin{handler: func(r *http.Request) (int, http.Header, string) {
		return 200, http.Header{"Cache-Control": {"max-age=60"}}, strings.Repeat("x", 1000)
	}}
	fsys := MemoryCache()
	rt := cached(o, fsys, 8000) // (an entry may take 1000 bytes)
	for i := range 20 {
		get(t, rt, "https://a.test", fmt.Sprintf("https://a.test/%d", i))
		get(t, rt, "https://a.test", "https://a.test/0") // (kept in use)
	}
	entries, _ := fs.ReadDir(fsys, ".")
	var total int64
	for _, e := range entries {
		info, _ := e.Info()
		total += info.Size()
	}
	if total > 8000 || len(entries) < 3 {
		t.Errorf("%d entries, %d bytes", len(entries), total)
	}
	if n := o.count("/0"); n != 1 {
		t.Errorf("the entry used most was evicted: %d requests", n)
	}
	// a response larger than an eighth of the cache is not stored, and
	// reaches the page whole
	big := &origin{handler: func(r *http.Request) (int, http.Header, string) {
		return 200, http.Header{"Cache-Control": {"max-age=60"}}, strings.Repeat("y", 5000)
	}}
	rt = cached(big, MemoryCache(), 8000)
	for range 2 {
		if _, body, _ := get(t, rt, "https://a.test", "https://a.test/big"); len(body) != 5000 {
			t.Fatalf("large body: %d bytes", len(body))
		}
	}
	if n := big.count("/big"); n != 2 {
		t.Errorf("large body: %d requests, want 2", n)
	}
}

func TestCacheFS(t *testing.T) {
	dir, err := DirCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dir.(io.Closer).Close() })
	for name, fsys := range map[string]CacheFS{"memory": MemoryCache(), "dir": dir} {
		if err := fsys.WriteFile("a", []byte("one"), 0o600); err != nil {
			t.Fatal(name, err)
		}
		if err := fsys.WriteFile("b", []byte("two"), 0o600); err != nil {
			t.Fatal(name, err)
		}
		if err := fsys.WriteFile("a", []byte("three"), 0o600); err != nil {
			t.Fatal(name, err)
		}
		if err := fstest.TestFS(fsys, "a", "b"); err != nil {
			t.Error(name, err)
		}
		if b, _ := fs.ReadFile(fsys, "a"); string(b) != "three" {
			t.Errorf("%s: a = %q", name, b)
		}
		if err := fsys.Remove("b"); err != nil {
			t.Error(name, err)
		}
		if _, err := fs.Stat(fsys, "b"); !errorsIsNotExist(err) {
			t.Errorf("%s: b after Remove: %v", name, err)
		}
		if err := fsys.WriteFile("../x", nil, 0o600); err == nil {
			t.Errorf("%s: wrote outside", name)
		}
	}
}

func errorsIsNotExist(err error) bool { return errors.Is(err, fs.ErrNotExist) }

// A browser with a DirCache answers from it in a later run, and a page's
// fetch() goes through it, partitioned by the page's site.
func TestHTTPCacheBrowser(t *testing.T) {
	dir := t.TempDir()
	o := &origin{handler: func(r *http.Request) (int, http.Header, string) {
		switch r.URL.Path {
		case "/":
			return 200, http.Header{"Content-Type": {"text/html"}}, `<!DOCTYPE html><title>t</title>`
		case "/data.json":
			return 200, http.Header{"Content-Type": {"application/json"}, "Cache-Control": {"max-age=600"}, "Access-Control-Allow-Origin": {"*"}}, `{"n":1}`
		}
		return 404, nil, ""
	}}
	run := func() {
		fsys, err := DirCache(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer fsys.(io.Closer).Close()
		b := New(Options{Transport: o, Cache: fsys})
		defer b.Close()
		p := b.NewPage()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := p.Navigate(ctx, "http://site.test/"); err != nil {
			t.Fatal(err)
		}
		got := await(t, p, `fetch('/data.json').then(r => r.text())`)
		if got != `{"n":1}` {
			t.Fatalf("fetch: %q", got)
		}
		await(t, p, `fetch('/data.json', {cache: 'no-store'}).then(r => r.text())`)
	}
	run()
	run()
	// the first run's fetch, and the two no-store ones
	if n := o.count("/data.json"); n != 3 {
		t.Errorf("%d requests reached the server, want 3", n)
	}
}

func TestHTTPCachePartition(t *testing.T) {
	a, _ := url.Parse("https://www.a.test/page")
	for _, tc := range []struct {
		r    resourceRequest
		want string
	}{
		{resourceRequest{initiator: a}, "https://a.test"},
		{resourceRequest{initiator: a, noCookie: true}, "https://a.test _cn"},
		{resourceRequest{dest: "document", initiator: a, url: mustParse("https://b.test/")}, "https://b.test"},
		{resourceRequest{url: mustParse("https://b.test/")}, ""},
		{resourceRequest{initiator: mustParse("file:///x")}, ""},
	} {
		if got := cachePartition(tc.r); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.r, got, tc.want)
		}
	}
}

func mustParse(s string) *url.URL {
	u, err := url.Parse(s)
	if err != nil {
		panic(err)
	}
	return u
}

// A stale response with stale-while-revalidate answers at once within its
// window, and the cache revalidates it in the background, once, for the
// next request. Past the window, or when the response or the request asks
// for a revalidation, the server answers first.
func TestHTTPCacheStaleWhileRevalidate(t *testing.T) {
	var mu sync.Mutex
	version, age := "1", "0"
	cc := "max-age=0, stale-while-revalidate=60"
	release := make(chan struct{}, 10)
	slow := false
	o := &origin{handler: func(r *http.Request) (int, http.Header, string) {
		mu.Lock()
		v, a, c, s := version, age, cc, slow
		mu.Unlock()
		if s {
			<-release
		}
		etag := `"` + v + `"`
		h := http.Header{"Cache-Control": {c}, "ETag": {etag}, "Age": {a}, "Date": {time.Now().UTC().Format(http.TimeFormat)}}
		if r.Header.Get("If-None-Match") == etag {
			return 304, h, ""
		}
		return 200, h, "v" + v
	}}
	set := func(f func()) {
		mu.Lock()
		f()
		mu.Unlock()
	}
	c := newHTTPCache(MemoryCache(), 0)
	defer c.close()
	rt := &cacheTransport{cache: c, next: o}
	u := "https://a.test/swr"
	get(t, rt, "https://a.test", u)

	// stale, within the window: the stored response, then the new one
	set(func() { version = "2" })
	if _, body, _ := get(t, rt, "https://a.test", u); body != "v1" {
		t.Errorf("within the window: %q, want the stored v1", body)
	}
	c.bg.Wait()
	if n := o.count("/swr"); n != 2 {
		t.Errorf("revalidations: %d requests reached the server, want 2", n)
	}
	if got := o.last["/swr"].Header.Get("If-None-Match"); got != `"1"` {
		t.Errorf("background revalidation: If-None-Match = %q", got)
	}
	if _, body, _ := get(t, rt, "https://a.test", u); body != "v2" {
		t.Errorf("after the revalidation: %q, want v2", body)
	}
	c.bg.Wait()

	// concurrent stale requests: one revalidation, and none waits for it
	set(func() { slow = true })
	before := o.count("/swr")
	for range 3 {
		done := make(chan string)
		go func() { _, body, _ := get(t, rt, "https://a.test", u); done <- body }()
		select {
		case body := <-done:
			if body != "v2" {
				t.Errorf("concurrent: %q", body)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("a stale request waited for the revalidation")
		}
	}
	release <- struct{}{}
	c.bg.Wait()
	set(func() { slow = false })
	if n := o.count("/swr") - before; n != 1 {
		t.Errorf("concurrent: %d revalidations, want 1", n)
	}

	// past the window: the server answers first
	set(func() { version, age = "3", "100" })
	get(t, rt, "https://a.test", u)
	c.bg.Wait() // (stores v3, 100s old)
	set(func() { version = "4" })
	if _, body, _ := get(t, rt, "https://a.test", u); body != "v4" {
		t.Errorf("past the window: %q, want v4", body)
	}

	// must-revalidate, and a request's no-cache, revalidate first
	set(func() { version, age, cc = "5", "0", "max-age=0, stale-while-revalidate=60, must-revalidate" })
	get(t, rt, "https://a.test", u)
	c.bg.Wait()
	set(func() { version = "6" })
	if _, body, _ := get(t, rt, "https://a.test", u); body != "v6" {
		t.Errorf("must-revalidate: %q, want v6", body)
	}
	set(func() { cc = "max-age=0, stale-while-revalidate=60" })
	get(t, rt, "https://a.test", u)
	c.bg.Wait()
	set(func() { version = "7" })
	if _, body, _ := get(t, rt, "https://a.test", u, "Cache-Control", "no-cache"); body != "v7" {
		t.Errorf("a no-cache request: %q, want v7", body)
	}
	c.bg.Wait()
}
