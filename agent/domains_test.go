package agent

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
)

// TestDomainsLimitEverything: what a page of an allowed domain links to,
// loads, sends or opens stays in the allowed domains, not only what the
// agent opens itself.
func TestDomainsLimitEverything(t *testing.T) {
	var mu sync.Mutex
	var leaks []string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		leaks = append(leaks, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.Header().Set("Access-Control-Allow-Origin", "*")
	}))
	defer other.Close()
	// The allowed site is localhost, the other one 127.0.0.1.
	out := other.URL
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, out+"/redirected", http.StatusFound)
		case "/worker.js":
			w.Header().Set("Content-Type", "text/javascript")
			_, _ = w.Write([]byte("fetch('" + out + "/worker').catch(() => 0).then(() => postMessage('done'))"))
		case "/same":
			_, _ = w.Write([]byte("<h1>allowed page</h1>"))
		default:
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(strings.ReplaceAll(`<!doctype html><title>start</title><h1>start</h1>
<script src="OUT/script.js"></script><link rel=stylesheet href="OUT/style.css"><img src="OUT/image.png"><iframe src="OUT/frame"></iframe>
<a href="OUT/link">link</a><a href="/redirect">redirect</a><a href="OUT/popup" target=_blank>popup</a><a href="/same">same</a>
<form action="OUT/form" method=post><input name=q value=secret><button>send</button></form>
<button onclick="location = 'OUT/script-nav'">navigate</button><button onclick="window.open('OUT/open')">open</button>`, "OUT", out)))
		}
	}))
	defer site.Close()
	u, _ := url.Parse(site.URL)
	start := "http://localhost:" + u.Port() + "/"

	for name, o := range map[string]Options{"allowed": {AllowedDomains: []string{"localhost"}}, "blocked": {BlockedDomains: []string{"127.0.0.1"}}} {
		t.Run(name, func(t *testing.T) {
			b := browser.New(browser.Options{LoadImages: true})
			defer b.Close()
			s := New(b, o)
			defer s.Close()
			ctx := t.Context()
			if _, err := s.Navigate(ctx, start, false); err != nil {
				t.Fatal(err)
			}
			click := func(text string) Result {
				t.Helper()
				state, err := s.State(ctx, StateOptions{})
				if err != nil {
					t.Fatal(err)
				}
				m := regexp.MustCompile(`\[(\d+)\]\*? (?:link|button) "` + text + `"`).FindStringSubmatch(state)
				if m == nil {
					t.Fatalf("no %q in %s", text, state)
				}
				id, _ := strconv.Atoi(m[1])
				r, err := s.Click(ctx, id)
				if err != nil {
					t.Fatalf("click on %s: %v", text, err)
				}
				return r
			}
			for _, text := range []string{"link", "redirect", "popup", "send", "navigate", "open"} {
				r := click(text)
				if got := s.Active().Page.URL(); got != start || len(s.Tabs()) != 1 {
					t.Fatalf("%s: at %s, %d tabs", text, got, len(s.Tabs()))
				}
				if !strings.Contains(r.String(), "domain 127.0.0.1 is") || strings.Count(r.String(), "BLOCKED") > 1 {
					t.Errorf("%s: the agent is told %q", text, r)
				}
			}
			got, _, err := s.Eval(ctx, strings.ReplaceAll(`(async () => {
				const no = p => p.then(() => 'REACHED', () => 'no');
				navigator.sendBeacon('OUT/beacon', 'secret');
				return [await no(fetch('OUT/fetch')), await no(fetch('/redirect')), await no(fetch('OUT/post', {method: 'POST', body: 'secret', mode: 'no-cors'})),
					await new Promise(r => { const w = new WebSocket('OUT/ws'.replace('http', 'ws')); w.onopen = () => r('REACHED'); w.onerror = () => r('no') }),
					await new Promise(r => { const w = new Worker('/worker.js'); w.onmessage = e => r(e.data) })].join();
			})()`, "OUT", out), 10*time.Second)
			if err != nil || !strings.Contains(got, "no,no,no,no,done") {
				t.Error("scripts:", got, err)
			}
			// (the last refused navigation is not the next action's outcome)
			if r := click("same"); strings.Contains(r.String(), "domain") {
				t.Error("same:", r)
			}
			if got := s.Active().Page.URL(); got != start+"same" {
				t.Error("an allowed link leads to", got)
			}
			if _, err := s.Navigate(ctx, out, false); err == nil || !strings.Contains(err.Error(), "domain") {
				t.Error("navigate:", err)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(leaks) > 0 {
				t.Error("the other site got", leaks)
				leaks = nil
			}
		})
	}
}
