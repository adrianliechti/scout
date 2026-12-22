package browser

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/scout/html"
)

// TestStateEffects checks that animations and transitions start when an
// element's state or the viewport changes, without a change of the document
// (as in Chrome, whose events these are).
func TestStateEffects(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<!DOCTYPE html><style>@keyframes k { from { opacity: 0 } to { opacity: 1 } } body { margin: 0 }
#a, #t { width: 100px; height: 100px } #a:hover { animation: k 50s } #t { transition: opacity 50s } #t:hover { opacity: 0 }
#b:focus { animation: k 50s } #u { transition: opacity 50s } #u:focus { opacity: 0 }
#x:checked + #y { opacity: 0 } #y { transition: opacity 50s } #x:checked { animation: k 50s }
#d { transition: opacity 50s } @media (max-width: 500px) { #c { animation: k 90s } #d { opacity: 0 } }
</style><div id=a></div><div id=t></div><input id=b><input id=u><input id=x type=checkbox><i id=y>y</i><div id=c>c</div><div id=d>d</div>
<script>window.log = []; for (const n of ['animationstart', 'animationcancel', 'transitionrun', 'transitioncancel']) addEventListener(n, (e) => log.push(n + ' ' + e.target.id));</script>`)
	mouse := func(x, y float64) func(c *Context) {
		return func(c *Context) { c.MouseEvent("mouseMoved", MouseInit{X: x, Y: y}) }
	}
	run := func(src string) func(c *Context) { return func(c *Context) { _, _ = c.Evaluate(src) } }
	for _, s := range []struct {
		name string
		do   func(c *Context)
		vw   int
		want string
	}{
		{"hover a", mouse(25, 25), 0, "animationstart a"},
		{"hover t", mouse(25, 125), 0, "animationcancel a,transitionrun t"},
		{"leave", mouse(225, 125), 0, "transitioncancel t,transitionrun t"},
		{"focus b", run(`b.focus()`), 0, "animationstart b"},
		{"focus u", run(`u.focus()`), 0, "animationcancel b,transitionrun u"},
		{"blur", run(`u.blur()`), 0, "transitioncancel u,transitionrun u"},
		{"check", run(`x.checked = true`), 0, "animationstart x,transitionrun y"},
		{"narrow", nil, 400, "animationstart c,transitionrun d"},
		{"wide", nil, 800, "animationcancel c,transitioncancel d,transitionrun d"},
	} {
		if s.vw != 0 {
			p.SetViewport(s.vw, 600)
		} else if err := p.Do(s.do); err != nil {
			t.Fatal(err)
		}
		got := ""
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if got = eval(t, p, `[...log].sort().join()`); got == s.want {
				break
			}
		}
		if got != s.want {
			t.Errorf("%s: %q, want %q", s.name, got, s.want)
		}
		eval(t, p, `log.length = 0`)
		time.Sleep(50 * time.Millisecond) // (one that has not moved yet does not run back)
	}
}

// TestEffectsRandom checks that the steps for animations and transitions,
// which look at the elements that changed, do what looking at every element
// does, across random changes of nested shadow trees and their sheets.
func TestEffectsRandom(t *testing.T) {
	effectsRandom(t, 114, 60) // (fallback content rendered when a slot loses its nodes)
	for seed := 1; seed <= 10; seed++ {
		effectsRandom(t, seed, 60)
	}
}

func effectsRandom(t *testing.T, seed, n int) {
	_, p := newTestPage(t)
	defer p.Close()
	loadHTML(t, p, `<!DOCTYPE html><style>.a { color: maroon } @keyframes k { to { opacity: .5 } } @keyframes m { to { left: 5px } } p { animation: k 90s } b { transition: color 90s }</style><body>`)
	script := strings.Replace(shadowRandomScript, "SEED", fmt.Sprint(seed*7919), 1)
	script = strings.Replace(script, `const css = [`, `const css = ['.a { animation: k 80s; transition: all 80s }', '.b { animation: m 80s, k 70s }', '.b::before { content: "x"; animation: m 60s }',
'@keyframes k { from { opacity: 0 } }', '.a { display: none }', ':host(.a) { animation: k 50s }', '::slotted(.b) { animation: n 40s }', '@keyframes n { to { top: 1px } }', '.a .b { animation: none }', ':host { display: none }', 'span:hover { animation: k 30s } section:hover .a { display: block }', `, 1)
	eval(t, p, script+`; 0`)
	dump := func(c *Context) []string {
		var out []string
		for k, list := range c.cssAnims().anims {
			for _, a := range list {
				out = append(out, fmt.Sprintf("%s.%s %p::%s %s", k.n.Data, attr(k.n, "class"), k.n, k.pseudo, a.name))
			}
		}
		slices.Sort(out)
		return out
	}
	var log []string
	for i := 0; i < n; i++ {
		log = append(log, eval(t, p, `step()`))
		if len(log) > 8 {
			log = log[1:]
		}
		if err := p.Do(func(c *Context) {
			if i%3 == 0 {
				var els []*html.Node
				for e := range c.cssState().styles {
					els = append(els, e)
				}
				slices.SortFunc(els, func(a, b *html.Node) int { return strings.Compare(fmt.Sprintf("%p", a), fmt.Sprintf("%p", b)) })
				if len(els) > 0 {
					c.hovered = els[i*31%len(els)]
				}
			}
			a := c.cssAnims()
			c.cssAnimUpdate()
			got := dump(c)
			c.css.changedAll()
			c.cssAnimUpdate()
			if want := dump(c); !slices.Equal(got, want) {
				t.Errorf("seed %d step %d: animations %s\nlooking at every element: %s\nlast steps: %s", seed, i, strings.Join(got, ", "), strings.Join(want, ", "), strings.Join(log, "; "))
				return
			}
			c.cssTransFlush(a)
			st := c.cssValidateCache()
			var walk func(n *html.Node)
			walk = func(root *html.Node) {
				for e := root.FirstChild; e != nil; e = e.NextSibling {
					if e.Type == html.ElementNode && st.styles[e] == nil && c.isRendered(e) {
						t.Errorf("seed %d step %d: no style for <%s class=%q>\nlast steps: %s", seed, i, e.Data, attr(e, "class"), strings.Join(log, "; "))
						return
					}
					if sr := c.shadowRoots.get(e); sr != nil {
						walk(sr)
					}
					walk(e)
				}
			}
			walk(c.doc)
		}); err != nil {
			t.Fatal(err)
		}
		if t.Failed() {
			return
		}
	}
}
