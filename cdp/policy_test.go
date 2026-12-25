package cdp

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestBypassCSP: a page's Content Security Policy holds until the client
// bypasses it, for the documents that load from then on.
func TestBypassCSP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Security-Policy", "script-src 'none'")
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<title>closed</title><script>document.title = 'open'</script>"))
	}))
	defer srv.Close()
	c, session := dialPage(t)
	c.call(session, "Page.enable", nil)
	title := func(want string) {
		t.Helper()
		c.call(session, "Page.navigate", map[string]any{"url": srv.URL})
		c.waitEvent("Page.loadEventFired")
		// (what the client evaluates is not the page's code)
		r := c.call(session, "Runtime.evaluate", map[string]any{"expression": "document.title"})
		if got := r["result"].(map[string]any)["value"]; got != want {
			t.Errorf("title %v, want %s", got, want)
		}
	}
	title("closed")
	c.call(session, "Page.setBypassCSP", map[string]any{"enabled": true})
	title("open")
	c.call(session, "Page.setBypassCSP", map[string]any{"enabled": false})
	title("closed")
}
