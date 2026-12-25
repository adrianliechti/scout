package browser

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Async scripts let the parser go first, that the page shows sooner, but
// run while it waits for something, and before the load event.
func TestAsyncScriptsAfterParsing(t *testing.T) {
	slow := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/", r.URL.Path == "/waits":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<!DOCTYPE html><script>log = []; addEventListener('load', () => log.push('load'))</script>`)
			for i := range 5 {
				fmt.Fprintf(w, `<script async src="/a%d.js"></script>`, i)
			}
			if r.URL.Path == "/waits" {
				fmt.Fprint(w, `<body><script src="/slow.js"></script>`)
			}
			fmt.Fprint(w, `<body>`, strings.Repeat("<p>text</p>", 20000), `<script>log.push('parsed')</script>`)
		case r.URL.Path == "/slow.js":
			<-slow
			fmt.Fprint(w, `log.push('slow')`)
		default:
			fmt.Fprintf(w, `log.push('async')`)
		}
	}))
	defer srv.Close()
	run := func(path string) string {
		_, p := newTestPage(t)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := p.Navigate(ctx, srv.URL+path); err != nil {
			t.Fatal(err)
		}
		if err := p.WaitIdle(ctx, 0); err != nil {
			t.Fatal(err)
		}
		return eval(t, p, "log.join(' ')")
	}
	if got := run("/"); strings.Count(got, "async") != 5 || !strings.HasSuffix(got, "load") {
		t.Errorf("scripts ran as %q", got)
	}
	// they do not wait for a script the parser waits for
	time.AfterFunc(300*time.Millisecond, func() { close(slow) })
	if got, want := run("/waits"), "async async async async async slow parsed load"; got != want {
		t.Errorf("scripts ran as %q, want %q", got, want)
	}
}

func TestSmallDataScriptsInOrder(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, "<!doctype html><body>")
	got := evalAsync(t, p, `
		window.order = [];
		const loaded = [];
		for (let i = 0; i < 20; ++i) {
			const s = document.createElement("script");
			s.src = "data:text/javascript,order.push(" + i + ")";
			loaded.push(new Promise((resolve, reject) => {
				s.onload = resolve;
				s.onerror = reject;
			}));
			document.body.append(s);
			s.remove();
		}
		order.push("inline");
		await Promise.all(loaded);
		order.join()`)
	if got != "inline,0,1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19" {
		t.Errorf("script execution order = %q", got)
	}
}
