package browser

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
)

// The embedder shows a page's windows in tabs of its own. It learns of each
// document that the page shows in one, also when the window is there
// already, and the page itself stays where it is.
func TestWindowEvents(t *testing.T) {
	const home = "https://a.test/"
	b := New(Options{Transport: siteFunc(func(r *http.Request) *http.Response {
		if r.URL.Path != "/" {
			return siteResponse(r, 200, "text/html", []byte("<script>if (location.pathname === '/moves') location = '/moved'</script>"))
		}
		return siteResponse(r, 200, "text/html", []byte(`<!doctype html>
			<a id=blank target=_blank href=/1></a>
			<a id=noreferrer target=_BLANK rel=noreferrer href=/2></a>
			<a id=named target=win href=/3></a>
			<a id=named2 target=win href=/4></a>`))
	})})
	defer b.Close()
	p := b.NewPage()
	defer p.Close()
	var got []string
	p.Subscribe(func(ev Event) { // (on the event loop, as what eval runs)
		switch ev := ev.(type) {
		case WindowOpenEvent:
			got = append(got, fmt.Sprintf("open %s %d", ev.URL, ev.Window))
		case WindowNavigatedEvent:
			got = append(got, fmt.Sprintf("show %s %d", ev.URL, ev.Window))
			if ev.Origin != "https://a.test" {
				t.Errorf("origin = %q", ev.Origin)
			}
		}
	})
	openSite(t, p, home)
	for _, tc := range []struct {
		script string
		want   []string
	}{
		{`blank.click()`, []string{"open " + home + "1 1"}},
		{`blank.click()`, []string{"open " + home + "1 2"}},
		{`noreferrer.click()`, []string{"open " + home + "2 3"}},
		{`named.click()`, []string{"open " + home + "3 4"}},
		{`named.click()`, []string{"show " + home + "3 4"}},
		{`named2.click()`, []string{"show " + home + "4 4"}},
		{`window.open('/5', 'win')`, []string{"show " + home + "5 4"}},
		{`window.w = window.open('/6')`, []string{"open " + home + "6 5"}},
		{`w.location = '/7'`, []string{"show " + home + "7 5"}},
		{`window.w = window.open('about:blank'); w.location.href = '/8'`, []string{"open about:blank 6", "show " + home + "8 6"}},
		{`w.location = 'about:blank'`, nil},
		{`w.location = 'javascript:void 0'`, nil},
		{`window.open('/moves')`, []string{"open " + home + "moves 7"}}, // (and moves on by itself)
	} {
		_ = p.Do(func(*Context) { got = nil })
		eval(t, p, tc.script+`; 0`)
		settled(t, p, `new Promise(r => setTimeout(() => r(''), 60))`)
		_ = p.Do(func(*Context) {
			if !slices.Equal(got, tc.want) {
				t.Errorf("%s: %q, want %q", tc.script, got, tc.want)
			}
		})
	}
	if p.URL() != home {
		t.Errorf("the page went to %s", p.URL())
	}
}
