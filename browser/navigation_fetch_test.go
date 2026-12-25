package browser

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNavigationWithoutDocument(t *testing.T) {
	const start = "https://example.org/"
	var reads, preloads atomic.Int32
	site := downloadSite(func(r *http.Request) *http.Response {
		res := &http.Response{Header: http.Header{"Content-Type": {"text/html"}}}
		switch r.URL.Path {
		case "/":
			res.Body = io.NopCloser(strings.NewReader("<title>original</title>"))
			return res
		case "/204":
			res.StatusCode = http.StatusNoContent
		case "/205":
			res.StatusCode = http.StatusResetContent
		case "/attachment":
			res.Header.Set("Content-Disposition", `Attachment; filename="report.html"`)
		default:
			preloads.Add(1)
			return res
		}
		res.Header.Set("Link", "</unused.js>; rel=preload; as=script")
		res.Body = io.NopCloser(unwantedBody{&reads})
		return res
	})
	b := New(Options{Transport: site})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(t.Context(), start); err != nil {
		t.Fatal(err)
	}
	before, i := p.HistoryEntries()
	aborted, failed := 0, 0
	p.Subscribe(func(e Event) {
		switch e := e.(type) {
		case FrameEvent:
			if e.Kind == FrameAborted {
				aborted++
			}
		case NavigationFailedEvent, NavigationDownloadEvent:
			failed++
		}
	})
	for _, path := range []string{"204", "205", "attachment"} {
		if err := p.Navigate(t.Context(), start+path); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: got %v, want canceled navigation", path, err)
		}
		if after, j := p.HistoryEntries(); !slices.Equal(before, after) || i != j || p.Title() != "original" || p.URL() != start {
			t.Fatalf("%s replaced the document or changed history: %v at %d", path, after, j)
		}
	}
	if aborted != 3 || failed != 0 || reads.Load() != 0 || preloads.Load() != 0 {
		t.Errorf("aborted=%d failed=%d reads=%d preloads=%d", aborted, failed, reads.Load(), preloads.Load())
	}
}

type unwantedBody struct{ reads *atomic.Int32 }

func (r unwantedBody) Read([]byte) (int, error) {
	r.reads.Add(1)
	return 0, io.EOF
}

// Even with a server that sends no headers, input reaches the previous
// document. Stopping or superseding the fetch ends it exactly once.
func TestNavigationDuringFetch(t *testing.T) {
	for _, action := range []string{"stop", "fragment", "back", "replace", "close"} {
		t.Run(action, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			started, stopped := make(chan struct{}), make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/held" {
					w.Header().Set("Content-Type", "text/html")
					fmt.Fprint(w, "<title>live</title>")
					return
				}
				close(started)
				select {
				case <-r.Context().Done():
					close(stopped)
				case <-ctx.Done():
				}
			}))
			defer srv.Close()
			defer cancel()
			b := New(Options{})
			defer b.Close()
			p := b.NewPage()
			for _, path := range []string{"/one", "/two"} {
				if err := p.Navigate(ctx, srv.URL+path); err != nil {
					t.Fatal(err)
				}
			}
			aborted, failed := 0, 0
			p.Subscribe(func(e Event) {
				switch e := e.(type) {
				case FrameEvent:
					if e.Kind == FrameAborted {
						aborted++
					}
				case NavigationFailedEvent:
					failed++
				}
			})
			commits := make(chan error, 2)
			p.StartNavigation(srv.URL+"/held", "", func(_ string, err error) { commits <- err })
			wait := func(ch <-chan struct{}, what string) {
				t.Helper()
				select {
				case <-ch:
				case <-ctx.Done():
					t.Fatalf("waiting for %s", what)
				}
			}
			wait(started, "request")
			if err := p.DoFirst(func(c *Context) {
				nav, loaded, _ := c.LoadState()
				if !nav || !loaded || !p.TopFrame().Loading() || c.url.Path != "/two" || c.Title() != "live" {
					t.Errorf("old document unavailable during navigation: %v %v %s", nav, loaded, c.url)
				}
			}); err != nil {
				t.Fatal(err)
			}
			want := "/two"
			switch action {
			case "stop":
				eval(t, p, "window.stop()")
			case "fragment":
				want = "/two#section"
				if err := p.Navigate(ctx, srv.URL+want); err != nil {
					t.Fatal(err)
				}
			case "back":
				want = "/one"
				p.GoHistory(-1)
			case "replace":
				want = "/next"
				if err := p.Navigate(ctx, srv.URL+want); err != nil {
					t.Fatal(err)
				}
			case "close":
				p.Close()
			}
			wait(stopped, "network cancellation")
			select {
			case err := <-commits:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("commit: %v", err)
				}
			case <-ctx.Done():
				t.Fatal("no cancellation callback")
			}
			if !p.Closed() {
				if err := p.WaitIdle(ctx, 0); err != nil {
					t.Fatal(err)
				}
				if got := p.URL(); got != srv.URL+want {
					t.Errorf("landed on %s", got)
				}
				if urls, _ := p.HistoryEntries(); slices.Contains(urls, srv.URL+"/held") {
					t.Errorf("stale entry: %v", urls)
				}
			}
			if aborted != 1 || failed != 0 || len(commits) != 0 {
				t.Errorf("aborts %d, failures %d, extra callbacks %d", aborted, failed, len(commits))
			}
		})
	}
}

// Some transports finish successfully despite cancellation. The later
// document, its request count and its history must all survive.
func TestLateNavigationResponse(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started, release := make(chan struct{}), make(chan struct{})
	var old *documentRequests
	var attempts atomic.Int32
	site := downloadSite(func(r *http.Request) *http.Response {
		if r.URL.Path == "/late" {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return downloadResponse(r)
	})
	b := New(Options{Transport: site})
	defer b.Close()
	p := b.NewPage()
	if err := p.Do(func(*Context) { old = p.requestStarted() }); err != nil {
		t.Fatal(err)
	}
	p.StartNavigation("https://test.test/late", "", func(_ string, err error) {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("commit: %v", err)
		}
		attempts.Add(1)
	})
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("no request")
	}
	if err := p.Navigate(ctx, "https://test.test/current"); err != nil {
		t.Fatal(err)
	}
	if err := p.Do(func(c *Context) {
		current := p.requestStarted()
		old.finished()
		if _, _, n := c.LoadState(); n != 1 {
			t.Errorf("inflight %d", n)
		}
		current.finished()
	}); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := p.WaitIdle(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if urls, idx := p.HistoryEntries(); !slices.Equal(urls, []string{"https://test.test/current"}) || idx != 0 || attempts.Load() != 1 {
		t.Fatalf("history: %v at %d, callbacks: %d", urls, idx, attempts.Load())
	}
}

func TestNavigationWorkerFailure(t *testing.T) {
	b := New(Options{Transport: downloadSite(func(*http.Request) *http.Response { panic("failed transport") })})
	defer b.Close()
	p := b.NewPage()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, "https://test.test/"); err == nil || ctx.Err() != nil {
		t.Fatalf("navigation error: %v", err)
	}
	if err := p.Navigate(ctx, "data:text/html,<title>recovered</title>"); err != nil || p.Title() != "recovered" {
		t.Fatalf("cannot recover: %v", err)
	}
}

// A failing transport should leave neither a blocked parser nor a
// dangling network request, even if the load was started speculatively.
func TestResourceWorkerFailures(t *testing.T) {
	site := downloadSite(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/":
			return &http.Response{Header: http.Header{"Content-Type": {"text/html"}}, Body: io.NopCloser(strings.NewReader(`<!doctype html>
<script>window.log = []</script>
<link rel="stylesheet" href="/broken.css" onerror="log.push('css')">
<script src="/broken.js" onerror="log.push('js')"></script>
<img src="/broken.png" onerror="log.push('png')">
<script>
new FontFace("Broken","url(/broken.ttf)").load().catch(()=>log.push('font'))
fetch("/broken.txt").catch(()=>log.push('fetch'))
</script>
<script src="/good.js"></script>`))}
		case "/good.js":
			return &http.Response{Header: http.Header{"Content-Type": {"text/javascript"}}, Body: io.NopCloser(strings.NewReader("log.push('ok')"))}
		default:
			panic("broken transport")
		}
	})
	b := New(Options{Transport: site, LoadImages: true, LoadFonts: true})
	defer b.Close()
	p := b.NewPage()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, "https://resource.test/"); err != nil {
		t.Fatal(err)
	}
	if err := p.WaitIdle(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, "log.sort().join()"); got != "css,fetch,font,js,ok,png" {
		t.Error(got)
	}
}

func TestFailureDuringCommit(t *testing.T) {
	for _, target := range []string{"https://example.test/page", "about:blank"} {
		t.Run(target, func(t *testing.T) {
			b := New(Options{Transport: downloadSite(downloadResponse)})
			defer b.Close()
			p := b.NewPage()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			commit, queued := make(chan error, 1), make(chan error, 1)
			if err := p.Do(func(c *Context) {
				c.onDispose = append(c.onDispose, func() {
					p.Reload(func(_ string, err error) { queued <- err })
					panic("discard failed")
				})
			}); err != nil {
				t.Fatal(err)
			}
			p.StartNavigation(target, "", func(_ string, err error) {
				commit <- err
				panic("callback failed")
			})
			check := func(ch chan error) {
				t.Helper()
				select {
				case err := <-ch:
					if !errors.Is(err, ErrPageClosed) {
						t.Fatalf("commit %v", err)
					}
				case <-ctx.Done():
					t.Fatal("navigation callback did not run")
				}
			}
			check(commit)
			check(queued)
			p.StartNavigation(target, "", func(_ string, err error) { commit <- err })
			check(commit)
		})
	}
}

// Image load notifications run as timers, outside runTask. A failure in
// one must close just this page and release all of its registrations.
func TestTimerFailureReleasesPage(t *testing.T) {
	b := New(Options{Transport: downloadSite(downloadResponse)})
	defer b.Close()
	p, other := b.NewPage(), b.NewPage()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, "https://example.test/"); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `typeof navigator.serviceWorker`); got != "object" {
		t.Fatalf("service worker client unavailable: %s", got)
	}
	var released atomic.Int32
	if err := p.Do(func(c *Context) {
		c.onDispose = append(c.onDispose, func() {
			released.Add(1)
			panic("cleanup failed")
		}, func() { released.Add(1) })
		c.queueTask(0, func() { panic("timer failed") })
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.Done():
	case <-ctx.Done():
		t.Fatal("timer failure did not close the page")
	}
	if got := released.Load(); got != 2 {
		t.Fatalf("released %d of 2 resources", got)
	}
	b.sw.mu.Lock()
	for c := range b.sw.clients {
		if c.page == p {
			t.Error("failed tab still registered as a service worker client")
		}
	}
	b.sw.mu.Unlock()
	if err := other.SetContent(ctx, "<title>alive</title>"); err != nil || other.Title() != "alive" {
		t.Fatalf("other page failed: %v", err)
	}
}

// Internal page tasks can fail while a navigation is still awaiting its
// response. The old page must release its loader and every waiter.
func TestTaskFailureDuringNavigation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started, stopped := make(chan struct{}), make(chan struct{})
	site := downloadSite(func(r *http.Request) *http.Response {
		close(started)
		select {
		case <-r.Context().Done():
			close(stopped)
		case <-ctx.Done():
		}
		return downloadResponse(r)
	})
	b := New(Options{Transport: site})
	defer b.Close()
	p, other := b.NewPage(), b.NewPage()
	commit := make(chan error, 1)
	sawClose := make(chan struct{})
	p.Subscribe(func(e Event) {
		switch e.(type) {
		case RequestEvent, PageClosedEvent:
			panic("observer failed")
		}
	})
	p.Subscribe(func(e Event) {
		if _, ok := e.(PageClosedEvent); ok {
			close(sawClose)
		}
	})
	p.StartNavigation("https://example.test/held", "", func(_ string, err error) { commit <- err })
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("navigation did not start")
	}
	p.post(func() { panic("internal error") })
	select {
	case err := <-commit:
		if !errors.Is(err, ErrPageClosed) {
			t.Fatalf("commit %v", err)
		}
	case <-ctx.Done():
		t.Fatal("missing failure notification")
	}
	for _, done := range []<-chan struct{}{p.Done(), sawClose, stopped} {
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatal("failed tab did not release its resources")
		}
	}
	if err := other.SetContent(ctx, "<title>alive</title>"); err != nil || other.Title() != "alive" {
		t.Fatalf("other page failed: %v", err)
	}
}
