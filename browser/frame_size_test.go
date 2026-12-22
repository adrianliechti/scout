package browser

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestCrossOriginFrameSize checks that a cross-origin document gets the size
// of its frame, and changes of it, without laying out the page around it
// each time it reads it.
func TestCrossOriginFrameSize(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/frame" {
			fmt.Fprint(w, `<!DOCTYPE html><style>@media (max-width: 250px) { p { width: 7px } }</style><p id=p>p</p><script>
const sizes = [], tell = (m) => parent.postMessage(m, '*'), at = () => innerWidth + 'x' + innerHeight + ' ' + (getComputedStyle(p).width == '7px' ? 'narrow' : 'wide');
tell('load ' + at()); addEventListener('resize', () => tell('resize ' + at()));
addEventListener('message', () => { for (let i = 0; i < 50; i++) p.offsetHeight; tell('read ' + at()) });</script>`)
			return
		}
		fmt.Fprintf(w, `<!DOCTYPE html><style>#f { width: 400px; height: 100px; border: 0 }</style><iframe id=f src="%s/frame"></iframe><div id=d></div>
<script>window.log = []; addEventListener('message', (e) => log.push(e.data))</script>`, strings.Replace("http://"+r.Host, "127.0.0.1", "localhost", 1))
	}))
	defer srv.Close()
	_, p := newTestPage(t)
	if err := p.Navigate(t.Context(), srv.URL); err != nil {
		t.Fatal(err)
	}
	waitFor(t, p, `log.join()`, "load 400x100 wide")
	eval(t, p, `log.length = 0; f.style.width = '200px'; 0`)
	waitFor(t, p, `log.join()`, "resize 200x100 narrow")
	eval(t, p, `log.length = 0; f.style.display = 'none'; 0`)
	waitFor(t, p, `log.join()`, "resize 0x0 narrow")
	eval(t, p, `log.length = 0; f.style = ''; 0`)
	waitFor(t, p, `log.join()`, "resize 400x100 wide")

	// the page changes before each of the frame's reads: they do not lay it out
	time.Sleep(300 * time.Millisecond)
	layouts := func() (n int) {
		_ = p.Do(func(c *Context) { n = c.lyState().layouts })
		return n
	}
	before := layouts()
	eval(t, p, `log.length = 0; for (let i = 0; i < 100; i++) setTimeout(() => { d.append('x '); f.contentWindow.postMessage('read', '*') }, i); 0`)
	waitFor(t, p, `log.length + ' ' + new Set(log).size + ' ' + log[0]`, "100 1 read 400x100 wide")
	if n := layouts() - before; n > 40 {
		t.Errorf("the page was laid out %d times for 100 reads in its frame", n)
	} else {
		t.Logf("%d layouts", n)
	}
	// a screenshot shows the frame at its size now
	eval(t, p, `log.length = 0; f.style.width = '100px'; 0`)
	if _, err := p.Screenshot(t.Context(), ScreenshotOptions{}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, p, `log.join()`, "resize 100x100 narrow")
}
