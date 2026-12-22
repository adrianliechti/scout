package engine

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
)

func TestDownloadKeepsTab(t *testing.T) {
	// Delay the body past the navigation deadline while the user chooses
	// where to save. The tab should already be back on the release page.
	send := make(chan struct{})
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/asset" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Disposition", `attachment; filename="asset.txt"`)
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		select {
		case <-send:
			fmt.Fprint(w, "release")
		case <-r.Context().Done():
		}
	}))
	defer site.Close()
	started := make(chan struct{}, 1)
	saved := make(chan string, 1)
	const timeout = 250 * time.Millisecond
	b := browser.New(browser.Options{NavigationTimeout: timeout, Download: func(ctx context.Context, d browser.Download) error {
		started <- struct{}{}
		body, err := io.ReadAll(d.Body)
		saved <- d.Name + "=" + string(body)
		return err
	}})
	defer b.Close()
	v := newTestView()
	page := dataURL(`<title>Release</title><body style="margin:0"><a style="display:block;height:100px" href="` + site.URL + `/asset">Save</a>`)
	tab := NewTab(b, v, browser.Window{}, 400, 300, 1, false, page)
	defer tab.Close()
	ready := func() bool { return v.loc.Title == "Release" && v.loc.URL == page && !v.loc.Loading }
	v.waitFor(t, "release page", ready)
	tab.MouseDown(20, 10, 0, 1, 0)
	tab.MouseUp(20, 10, 0, 1, 0)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("no download before the body arrived")
	}
	v.waitFor(t, "tab to stop loading", ready)
	time.Sleep(timeout)
	close(send)
	select {
	case got := <-saved:
		if got != "asset.txt=release" {
			t.Fatalf("saved %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("transfer stalled")
	}
}
