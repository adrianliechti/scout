package browser

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type downloadSite func(*http.Request) *http.Response

func (s downloadSite) RoundTrip(r *http.Request) (*http.Response, error) {
	res := s(r)
	res.Request = r
	if res.StatusCode == 0 {
		res.StatusCode = 200
	}
	if res.Header == nil {
		res.Header = make(http.Header)
	}
	if res.Body == nil {
		res.Body = http.NoBody
	}
	return res, nil
}

type downloadZeros struct{}

func (downloadZeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestDownloadReleaseAsset(t *testing.T) {
	const source = "https://releases.test/tag/1"
	const asset = "https://assets.test/file?token=secret"
	const size = maxBodySize + 123
	var requests atomic.Int32
	site := downloadSite(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/tag/1":
			return &http.Response{Header: http.Header{"Content-Type": {"text/html"}, "Set-Cookie": {"session=1; Path=/"}},
				Body: io.NopCloser(strings.NewReader(`<title>Release</title><a id="asset" href="/download">Asset</a>`))}
		case "/download":
			if r.Header.Get("Cookie") != "session=1" || r.Referer() != source {
				t.Errorf("download headers %v", r.Header)
			}
			return &http.Response{StatusCode: 302, Header: http.Header{"Location": {asset}}}
		case "/file":
			requests.Add(1)
			return &http.Response{Header: http.Header{"Content-Type": {"application/octet-stream"}, "Content-Disposition": {`attachment; filename="archive.zip"; filename*=UTF-8''..%2Fm%C3%BCnchen.zip`}},
				Body: io.NopCloser(io.LimitReader(downloadZeros{}, size)), ContentLength: size}
		}
		return &http.Response{StatusCode: 404}
	})
	started := make(chan Download, 1)
	proceed := make(chan struct{})
	finished := make(chan int64, 1)
	b := New(Options{Transport: site, Download: func(ctx context.Context, d Download) error {
		started <- d
		select {
		case <-proceed:
		case <-ctx.Done():
			return ctx.Err()
		}
		n, err := io.Copy(io.Discard, d.Body)
		if err != nil {
			t.Error(err)
		}
		finished <- n
		return err
	}})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(t.Context(), source); err != nil {
		t.Fatal(err)
	}
	before, i := p.HistoryEntries()
	if err := p.Do(func(c *Context) { c.Click(c.byID("asset")) }); err != nil {
		t.Fatal(err)
	}
	select {
	case d := <-started:
		if d.Name != "münchen.zip" || d.URL != asset || d.Size != size || d.ContentType != "application/octet-stream" {
			t.Fatalf("download %+v", d)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no download")
	}
	// The save panel is still open. The page must already be usable.
	if after, j := p.HistoryEntries(); !slices.Equal(before, after) || i != j || p.Title() != "Release" || p.URL() != source {
		t.Fatalf("page changed: %v at %d", after, j)
	}
	p.Close()
	close(proceed)
	select {
	case n := <-finished:
		if n != size || requests.Load() != 1 {
			t.Fatalf("%d bytes from %d requests", n, requests.Load())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("download stalled")
	}
}

func TestDownloadLinks(t *testing.T) {
	for _, tc := range []struct{ label, markup, name, body string }{
		{"data", `<a id="a" href="data:text/plain,one%20two" download="../test.txt">save</a>`, "test.txt", "one two"},
		{"revoked blob", `<button id="a" onclick="const a=document.createElement('a'); a.download='blob.txt'; a.href=window.URL.createObjectURL(new Blob(['hello'])); a.click(); window.URL.revokeObjectURL(a.href)">save</button>`, "blob.txt", "hello"},
		{"same origin", `<a id="a" href="/file" download="file.txt" target="_blank">save</a>`, "file.txt", "contents"},
		{"same document", `<a id="a" href="#section" download="here.txt">save</a>`, "here.txt", "contents"},
		{"server name", `<a id="a" href="/attachment" download="client.txt">save</a>`, "server.txt", "contents"},
		{"cross origin attachment", `<a id="a" href="https://other.test/attachment" download="client.txt">save</a>`, "server.txt", "contents"},
		{"binary", `<a id="a" href="/release%201.zip?key=value">save</a>`, "release 1.zip", "contents"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			got := make(chan string, 1)
			b := New(Options{Transport: downloadSite(downloadResponse), Download: func(ctx context.Context, d Download) error {
				data, err := io.ReadAll(d.Body)
				got <- d.Name + "=" + string(data)
				return err
			}})
			defer b.Close()
			p := b.NewPage()
			if err := p.Navigate(t.Context(), "https://test.test/"); err != nil {
				t.Fatal(err)
			}
			if err := p.SetContent(t.Context(), tc.markup); err != nil {
				t.Fatal(err)
			}
			if err := p.Do(func(c *Context) { c.Click(c.byID("a")) }); err != nil {
				t.Fatal(err)
			}
			select {
			case s := <-got:
				if s != tc.name+"="+tc.body {
					t.Fatalf("saved %q", s)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("no download")
			}
			if eval(t, p, "navigator.userActivation.isActive") != "false" {
				t.Error("gesture still active after download")
			}
			if p.URL() != "https://test.test/" {
				t.Fatalf("navigated to %s", p.URL())
			}
		})
	}
}

func downloadResponse(r *http.Request) *http.Response {
	res := &http.Response{Header: http.Header{"Content-Type": {"text/plain"}}, Body: io.NopCloser(strings.NewReader("contents")), ContentLength: 8}
	switch r.URL.Path {
	case "/attachment", "/missing":
		res.Header.Set("Content-Disposition", `attachment; filename="server.txt"`)
		if r.URL.Path == "/missing" {
			res.StatusCode = 404
		}
	case "/release 1.zip":
		res.Header.Set("Content-Type", "application/zip")
	}
	return res
}

func TestDownloadRequiresUserNavigation(t *testing.T) {
	var calls atomic.Int32
	b := New(Options{Transport: downloadSite(downloadResponse), Download: func(context.Context, Download) error { calls.Add(1); return nil }})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(t.Context(), "https://test.test/missing"); err != nil {
		t.Fatal(err)
	}
	if err := p.SetContent(t.Context(), `<a id="a" href="https://other.test/file" download="spoof.txt">other</a>
		<a id="b" href="data:,x" download="x.txt">file</a>`); err != nil {
		t.Fatal(err)
	}
	eval(t, p, `document.getElementById("b").click()`)
	if err := p.Do(func(c *Context) { c.Click(c.byID("a")) }); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := p.WaitIdle(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if p.URL() != "https://other.test/file" {
		t.Fatalf("cross-origin link did not navigate: %q", p.URL())
	}
	u, _ := p.resolveURL("https://other.test/attachment")
	res, err := p.doRequest(t.Context(), resourceRequest{url: u, typ: "Fetch"})
	if err != nil || string(res.body) != "contents" {
		t.Fatalf("subresource: %v %v", res, err)
	}
	if calls.Load() != 0 {
		t.Fatal("unexpected download")
	}
}

func TestDownloadShutdown(t *testing.T) {
	done := make(chan error, 1)
	b := New(Options{Transport: downloadSite(downloadResponse), Download: func(ctx context.Context, d Download) error {
		<-ctx.Done()
		done <- ctx.Err()
		return ctx.Err()
	}})
	p := b.NewPage()
	err := p.Navigate(t.Context(), "https://test.test/attachment")
	b.Close()
	if !errors.Is(err, ErrDownload) {
		t.Fatalf("Navigate: %v", err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("download not canceled")
	}
}
