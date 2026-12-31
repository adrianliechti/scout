package engine

import (
	"image/color"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/providers/search"
)

// The first frame is visible, even when the next one arrives immediately.
func TestTabFirstFrame(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	for _, tc := range []struct {
		name, input string
		dark        bool
		want        color.NRGBA
	}{
		{"dark start", "", true, color.NRGBA{26, 28, 32, 255}},
		{"light start", "", false, color.NRGBA{250, 249, 246, 255}},
		{"direct navigation", dataURL("<body style='background:teal'>"), true, color.NRGBA{0, 128, 128, 255}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := newTestView()
			tab := NewTab(b, v, browser.Window{}, 360, 300, 1, tc.dark, tc.input)
			defer tab.Close()
			first := v.wait(t, "first frame", func(shown) bool { return true })
			if got := first.f.Background; got != tc.want {
				t.Errorf("first frame background = %v, want %v", got, tc.want)
			}
		})
	}
}

type searchSite chan *http.Request

func (site searchSite) RoundTrip(r *http.Request) (*http.Response, error) {
	site <- r.Clone(r.Context())
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/html"}},
		Body: io.NopCloser(strings.NewReader("<title>Results</title>")), Request: r}, nil
}

// Exercise the actual data: start page and the tab's keyboard input queue.
// Switching appearance must not reload the page or lose the query.
func TestStartPageSearch(t *testing.T) {
	requests := make(searchSite, 4)
	b := browser.New(browser.Options{Transport: requests})
	defer b.Close()
	v := newTestView()
	tab := NewTab(b, v, browser.Window{}, 360, 300, 1, true, "")
	defer tab.Close()
	v.waitFor(t, "start page", func() bool { return v.loc.Title == "Scout" && !v.loc.Loading })
	check := func(expr, want string) {
		t.Helper()
		if !tab.do(func(c *browser.Context) {
			got, err := c.Evaluate(expr)
			if err != nil || got.String() != want {
				t.Errorf("%s = %q (%v), want %q", expr, got.String(), err, want)
			}
		}) {
			t.Fatal("start page closed")
		}
	}
	check(`document.querySelectorAll("body a, h1, header, ul").length`, "0")
	check(`document.documentElement.scrollWidth <= innerWidth && document.documentElement.scrollHeight <= innerHeight`, "true")
	check(`getComputedStyle(document.body).backgroundColor`, "rgb(26, 28, 32)")
	check(`const field=document.querySelector('input[name=q]'), dark=matchMedia('(prefers-color-scheme: dark)');
		let changes=0; dark.onchange=()=>changes++; field.focus(); dark.matches`, "true")
	const query = "Zürich & Go + Scout"
	tab.InsertText(query)
	tab.SetPrefersDark(false)
	tab.SetPrefersDark(false)
	done := make(chan struct{})
	tab.post(func() { close(done) })
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("appearance change timed out")
	}
	check(`[dark.matches,changes,field===document.activeElement,field.value].join('|')`, "false|1|true|"+query)
	check(`getComputedStyle(document.body).backgroundColor`, "rgb(250, 249, 246)")
	k := browser.KeyInit{Key: "Enter", Code: "Enter", Text: "\r", KeyCode: 13}
	tab.Key(true, k)
	tab.Key(false, k)
	select {
	case r := <-requests:
		if r.Method != "GET" || r.URL.String() != search.DuckDuckGo.URL(query) || len(r.Header.Values("Referer")) != 0 {
			t.Fatalf("search sent %s %s with %d referrer bytes", r.Method, r.URL, len(r.Referer()))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Enter did not submit a search")
	}
	v.waitFor(t, "search results", func() bool { return v.loc.Title == "Results" && !v.loc.Loading })
}
