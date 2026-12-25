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

// nestedFramePage gives each frame the width of the one containing it.
func nestedFramePage(t testing.TB, depth int) *Page {
	t.Helper()
	b := New(Options{ViewportWidth: 800, Transport: siteFunc(func(r *http.Request) *http.Response {
		path := r.URL.Path
		src := "<!doctype html><style>body{margin:0}iframe{border:0;width:100%}</style><body>"
		if len(path) <= depth {
			src += `<iframe id="child" src="` + path + `x"></iframe>`
		}
		return siteResponse(r, 200, "text/html", []byte(src))
	})})
	t.Cleanup(b.Close)
	p := b.NewPage()
	if err := p.Navigate(t.Context(), "https://page.test/"); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestNestedFrameSize(t *testing.T) {
	p := nestedFramePage(t, 4)
	got := eval(t, p, `(() => {
		const f = document.getElementById('child');
		const leaf = frames[0][0][0][0];
		const widths = [leaf.innerWidth];
		f.style.width = "317px";
		widths.push(leaf.innerWidth);
		f.hidden = true;
		widths.push(leaf.innerWidth);
		f.hidden = false;
		widths.push(leaf.innerWidth);
		return widths.join();
	})()`)
	if got != "800,317,0,317" {
		t.Errorf("nested viewport widths = %s", got)
	}
}

func BenchmarkNestedFrameViewport(b *testing.B) {
	for _, depth := range []int{2, 4, 6} {
		b.Run(fmt.Sprint(depth), func(b *testing.B) {
			p := nestedFramePage(b, depth)
			if err := p.Do(func(c *Context) {
				for range depth {
					children := c.childFrames()
					if len(children) != 1 {
						b.Error("missing child frame")
						return
					}
					c = children[0].ctx
				}
				b.ReportAllocs()
				for b.Loop() {
					if w, _ := c.viewport(); w != 800 {
						b.Errorf("width = %g", w)
						break
					}
				}
			}); err != nil {
				b.Fatal(err)
			}
		})
	}
}
