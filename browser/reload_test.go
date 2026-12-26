package browser

import (
	"context"
	"net/url"
	"testing"
	"time"
)

func TestReloadScroll(t *testing.T) {
	for _, tc := range []struct {
		name, before, after, want string
	}{
		{"auto", "", "", "60,850"},
		{"manual", "history.scrollRestoration = 'manual'", "", "0,0"},
		{"new document opts out", "", "history.scrollRestoration = 'manual'", "0,0"},
		{"script scroll", "", "scrollTo(0, 25)", "0,25"},
		{"explicit top", "", "scrollTo(0, 0)", "0,0"},
		{"shorter", "", "document.body.style.height = '500px'", "60,200"},
		{"grows", "", `document.body.style.height = '500px'
			addEventListener('DOMContentLoaded', () => document.body.style.height = '2000px')`, "60,850"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, p := newTestPage(t)
			p.SetViewport(400, 300)
			src := `<!doctype html><body style="margin:0;width:800px;height:2000px">
				<script>if (performance.getEntriesByType('navigation')[0].type === 'reload') {
					` + tc.after + `
				}</script>`
			u, err := url.Parse("data:text/html," + url.PathEscape(src))
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := p.Navigate(ctx, u.String()); err != nil {
				t.Fatal(err)
			}
			eval(t, p, "scrollTo(60,850);"+tc.before)
			if err := p.navigateAndWait(ctx, &navRequest{url: u, reload: true, replace: true, histIndex: -1}); err != nil {
				t.Fatal(err)
			}
			if got := eval(t, p, "[scrollX,scrollY].join()"); got != tc.want {
				t.Errorf("scroll after reload = %s, want %s", got, tc.want)
			}
			// Loading the same address again is a fresh navigation.
			if err := p.Navigate(ctx, u.String()); err != nil {
				t.Fatal(err)
			}
			if got := eval(t, p, "[scrollX,scrollY].join()"); got != "0,0" {
				t.Errorf("fresh navigation inherited scroll %s", got)
			}
		})
	}
}

// The window can keep scrolling while the new document is still parsing.
func TestReloadWhileScrolling(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(400, 300)
	u, err := url.Parse("data:text/html," + url.PathEscape(`<!doctype html><body style="height:4000px">content`))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, u.String()); err != nil {
		t.Fatal(err)
	}
	scrollPage(t, p, 0, 250)
	cp := p.NewCompositor(nil)
	opts := CompositeOptions{Live: true}
	if _, err := cp.Frame(opts); err != nil {
		t.Fatal(err)
	}
	unsubscribe := p.Subscribe(func(ev Event) {
		if e, ok := ev.(ContextCreatedEvent); ok {
			e.Context.ScrollViewportTo(0, 900)
			if f, err := cp.frame(e.Context, opts, time.Now()); err != nil || !f.Deferred {
				t.Errorf("frame before layout: deferred=%t err=%v", f.Deferred, err)
			}
		}
	})
	defer unsubscribe()
	if err := p.navigateAndWait(ctx, &navRequest{url: u, reload: true, replace: true, histIndex: -1}); err != nil {
		t.Fatal(err)
	}
	f, err := cp.Frame(opts)
	if err != nil || !f.Reset || f.ScrollY != 900 {
		t.Errorf("first frame: reset=%t scroll=%v err=%v", f.Reset, f.ScrollY, err)
	}
}
