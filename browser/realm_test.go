package browser

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestFrameRealmOnDemand checks that a frame's document that no script
// looks at has no realm, and gets one as soon as something needs it.
func TestFrameRealmOnDemand(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/":
			fmt.Fprint(w, `<!DOCTYPE html><body><script>var got = []</script>
<iframe id=blank></iframe><iframe id=still src=/still></iframe><iframe id=handler src=/handler></iframe><iframe id=script src=/script></iframe>`)
		case "/still":
			fmt.Fprint(w, `<!DOCTYPE html><title>still</title><style>p{color:red}@media (min-width:1px){p{margin:3px}}</style><link rel=stylesheet href=/css><p>text <a href="#x">link</a><img src=/img><input value=1><form action=/><select><option>a</select></form><svg width=5 height=5><rect width=3 height=3 /></svg><canvas></canvas><noscript>none</noscript><iframe src=/leaf></iframe>`)
		case "/leaf":
			fmt.Fprint(w, `leaf`)
		case "/handler":
			fmt.Fprint(w, `<!DOCTYPE html><img src=/img onload="parent.got.push('img '+this.complete)"><body onload="parent.got.push('body ' + event.type + ' ' + document.readyState)">`)
		case "/script":
			fmt.Fprint(w, `<!DOCTYPE html><p>1</p><script>parent.got.push('script ' + document.querySelectorAll('p').length + ' ' + document.readyState)</script><p>2</p>`)
		case "/css":
			w.Header().Set("Content-Type", "text/css")
			fmt.Fprint(w, `p{padding:1px}`)
		case "/img":
			w.Header().Set("Content-Type", "image/svg+xml")
			fmt.Fprint(w, `<svg xmlns="http://www.w3.org/2000/svg" width="7" height="7"/>`)
		}
	}))
	defer srv.Close()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL); err != nil {
		t.Fatal(err)
	}
	p.WaitIdle(ctx, 200*time.Millisecond)
	if _, err := p.Screenshot(ctx, ScreenshotOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := p.Do(func(c *Context) {
		c.mouseInput("mouseMoved", MouseInit{X: 320, Y: 20}, inputRoute{root: c})
	}); err != nil {
		t.Fatal(err)
	}
	made := func() (s string) {
		t.Helper()
		if err := p.Do(func(c *Context) {
			var l []string
			for _, d := range p.frameContexts() {
				l = append(l, fmt.Sprintf("%s:%v", d.url.Path+d.url.Opaque, d.realmIfMade != nil))
			}
			slices.Sort(l)
			s = strings.Join(l, " ")
		}); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if got, want := made(), "/handler:true /leaf:false /script:true /still:false blank:false"; got != want {
		t.Errorf("realms: %s\nwant    %s", got, want)
	}
	if got := eval(t, p, `got.sort().join()`); got != "body load complete,img true,script 1 loading" {
		t.Errorf("events: %s", got)
	}

	// Counting frames and measuring their elements needs none of theirs.
	if got := eval(t, p, `frames.length + ' ' + still.offsetWidth + ' ' + (still.contentWindow === frames[1])`); got != "4 304 true" {
		t.Errorf("frames: %s", got)
	}
	if got, want := made(), "/handler:true /leaf:false /script:true /still:false blank:false"; got != want {
		t.Errorf("realms: %s\nwant    %s", got, want)
	}
	if got := eval(t, p, `(() => { const d = still.contentDocument, w = still.contentWindow; const nav = w.performance.getEntriesByType('navigation')[0];
		return [d.title, d.readyState, d.querySelector('p').textContent, d instanceof w.Document, w.getComputedStyle(d.querySelector('p')).padding,
			nav.loadEventEnd > 0, nav.domInteractive > 0, w.performance.getEntriesByType('resource').length, d.styleSheets.length, w.length, w.parent === window] })().join('|')`); got !=
		"still|complete|text link|true|1px|true|true|3|2|1|true" {
		t.Errorf("the still frame: %s", got)
	}
	if got := eval(t, p, `blank.contentDocument.body.append('x'), blank.contentDocument.URL + ' ' + blank.contentDocument.body.innerHTML`); got != "about:blank x" {
		t.Errorf("the blank frame: %s", got)
	}
	if got, want := made(), "/handler:true /leaf:false /script:true /still:true blank:true"; got != want {
		t.Errorf("realms: %s\nwant    %s", got, want)
	}
}
