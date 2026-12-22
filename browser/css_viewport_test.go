package browser

import (
	"context"
	"testing"
	"time"
)

// A child that inherits a value an animation of its parent changes follows
// it, though the property is not an inherited one.
func TestAnimationInheritedExplicitly(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>
@keyframes k { from { margin-left: 0px } to { margin-left: 1000px } }
#a { animation: k 10s linear } #b { margin-left: inherit }
</style><div id=a><div id=b>x</div></div>`); err != nil {
		t.Fatal(err)
	}
	eval(t, p, `(async () => {
  const seen = new Set();
  for (let i = 0; i < 5; i++) {
    await new Promise(r => requestAnimationFrame(r));
    const m = getComputedStyle(b).marginLeft;
    if (m != getComputedStyle(a).marginLeft) return 'frame ' + i + ': ' + m;
    seen.add(m);
  }
  return seen.size > 2 ? 'ok' : 'still ' + [...seen];
})().then(r => globalThis.done = r); 0`)
	for range 200 {
		if eval(t, p, `String(globalThis.done)`) != "undefined" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := eval(t, p, `String(globalThis.done)`); got != "ok" {
		t.Error(got)
	}
}

// Another size of the viewport drops the styles that depend on it, and
// keeps the others and their boxes.
func TestCSSViewportKept(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><style>
#a { width: 100px } #b { width: 10vw } #c { width: 50% } #d { font-size: 2vw } #e { width: 2em } #g { width: inherit } .x { color: red }
@media (min-width: 900px) { #f { width: 30px } }
@media (min-width: 200px) { #a { height: 10px } }
</style><body><div id=a></div><div id=b><p id=b2>x</p><p id=g>y</p></div><div id=c></div><div id=d><p id=e>x</p></div><div id=f></div></body>`); err != nil {
		t.Fatal(err)
	}
	const sizes = `[a, b, b2, g, c, e, f].map(e => e.offsetWidth).join()`
	p.SetViewport(1000, 600)
	waitFor(t, p, sizes, "100,100,100,100,492,40,30")
	ids := []string{"a", "b", "b2", "g", "c", "d", "e", "f"}
	styles := map[string]*cssElemStyle{}
	p.Do(func(c *Context) {
		for _, id := range ids {
			styles[id] = c.cssStyleOf(findByID(c.doc, id), "")
		}
		// (dropped, and matching the same rules as before when it is read next)
		c.Evaluate(`b.className = 'x'; b.className = ''`)
		p.viewportW = 800
	})
	waitFor(t, p, sizes, "100,80,80,80,392,32,784")
	p.Do(func(c *Context) {
		for _, id := range ids {
			want := id == "a" || id == "b2" || id == "c"
			if kept := c.cssStyleOf(findByID(c.doc, id), "") == styles[id]; kept != want {
				t.Errorf("the style of #%s is kept: %v, want %v", id, kept, want)
			}
		}
	})
}
