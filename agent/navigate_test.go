package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
)

func TestNavigateFileURLWithoutAuthority(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	s := New(b, Options{})
	defer s.Close()
	for _, raw := range []string{"file:/page.html", "FILE:/page.html", "file:///page.html"} {
		if _, err := s.Navigate(t.Context(), raw, false); err == nil || err.Error() != `scheme "file" is not allowed` {
			t.Errorf("Navigate(%q) = %v, want file scheme blocked", raw, err)
		}
	}
}

// TestNavigateFollowsReplacedDocument checks every WaitUntil mode against
// a document that navigates away while it loads (location.replace while
// parsing, then a redirect), as Google's search challenge does on its way
// to the captcha page: Navigate lands on the final document instead of
// waiting for the first one to load, which it never does.
func TestNavigateFollowsReplacedDocument(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/challenge":
			w.Write([]byte(`<!doctype html><title>challenge</title><script>location.replace('/search?sei=1')</script>`))
		case "/search":
			http.Redirect(w, r, "/sorry", http.StatusFound)
		case "/sorry":
			w.WriteHeader(http.StatusTooManyRequests)
			w.Write([]byte(`<!doctype html><title>sorry</title><p>unusual traffic`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	for _, mode := range []string{"", "load", "domcontentloaded"} {
		b := browser.New(browser.Options{})
		s := New(b, Options{WaitUntil: mode, NavigationWait: 5 * time.Second, StopScriptsAfterLoad: mode != ""})
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		res, err := s.Navigate(ctx, srv.URL+"/challenge", false)
		cancel()
		if err != nil {
			t.Errorf("WaitUntil %q: %v", mode, err)
		} else if !strings.HasSuffix(res.Summary, "/sorry") {
			t.Errorf("WaitUntil %q: %s, want the /sorry page", mode, res.Summary)
		}
		s.Close()
		b.Close()
	}
}

// Pages can tell that an agent drives the browser.
func TestAutomated(t *testing.T) {
	b := browser.New(browser.Options{})
	defer b.Close()
	s := New(b, Options{})
	defer s.Close()
	if err := b.NewPage().Do(func(c *browser.Context) {
		if v, err := c.Evaluate("navigator.webdriver"); err != nil || v.String() != "true" {
			t.Errorf("navigator.webdriver = %v, %v", v, err)
		}
	}); err != nil {
		t.Fatal(err)
	}
}
