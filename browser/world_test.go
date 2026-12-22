package browser

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"
)

func evalIn(t *testing.T, p *Page, world, src string) string {
	t.Helper()
	var out string
	err := p.Do(func(c *Context) {
		if world != "" {
			c = c.IsolatedWorld(world)
		}
		v, err := c.Evaluate(src)
		if err != nil {
			out = "ERR: " + err.Error()
			return
		}
		out = v.String()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// An isolated world shares the document with the page's scripts, and
// nothing else: the page cannot see or intercept what runs in it.
func TestIsolatedWorld(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!doctype html><title>w</title><button id=b style="width:50px">B</button><script>
		window.hits = []; window.pageGlobal = 1;
		const map = Array.prototype.map;
		Array.prototype.map = function () { hits.push('map'); return map.apply(this, arguments); };
		const gbcr = Element.prototype.getBoundingClientRect;
		Element.prototype.getBoundingClientRect = function () { hits.push('gbcr'); return gbcr.call(this); };
		const qs = Document.prototype.querySelector;
		Document.prototype.querySelector = function (s) { hits.push('qs'); return qs.call(this, s); };
		b.addEventListener('click', e => hits.push('page click ' + e.target.id));
	</script>`); err != nil {
		t.Fatal(err)
	}

	// Creating a world leaves the document's state as it was.
	var before, after docState
	_ = p.Do(func(c *Context) { before = *c.docState; c.IsolatedWorld("w"); after = *c.docState })
	bv, av := reflect.ValueOf(before), reflect.ValueOf(after)
	for i := 0; i < bv.NumField(); i++ {
		f, g := bv.Field(i), av.Field(i)
		name := bv.Type().Field(i).Name
		switch f.Kind() {
		case reflect.Map, reflect.Pointer, reflect.Slice, reflect.Func:
			if f.Pointer() != g.Pointer() && name != "worldState" {
				t.Errorf("creating a world replaced docState.%s", name)
			}
		case reflect.Struct:
		default:
			if fmt.Sprint(f) != fmt.Sprint(g) {
				t.Errorf("creating a world changed docState.%s: %v -> %v", name, f, g)
			}
		}
	}

	for _, c := range [][2]string{
		{`typeof pageGlobal + typeof hits`, "undefinedundefined"},
		{`window.worldGlobal = 2; [1, 2].map(x => x * 2).join()`, "2,4"},
		{`document.querySelector('#b').getBoundingClientRect().width`, "50"},
		{`document.title + document.querySelectorAll('button').length`, "w1"},
		{`document.querySelector('#b') === document.getElementById('b')`, "true"},
		{`Object.getPrototypeOf(document.body) === HTMLBodyElement.prototype`, "true"},
	} {
		if g := evalIn(t, p, "w", c[0]); g != c[1] {
			t.Errorf("in the world, %s = %q, want %q", c[0], g, c[1])
		}
	}
	if g := eval(t, p, `typeof worldGlobal + ' ' + hits.join()`); g != "undefined " {
		t.Errorf("the page saw the world: %q", g)
	}

	// Listeners of both worlds hear an event, each with its own objects.
	evalIn(t, p, "w", `window.seen = [];
		const b = document.getElementById('b');
		b.addEventListener('click', e => seen.push([e.type, e.target === b, e.currentTarget === b,
			e.composedPath()[0] === b, e.view === window, e instanceof MouseEvent].join()));
		new MutationObserver(recs => seen.push('mutation ' + recs[0].addedNodes[0].nodeName + ' ' + (recs[0].target === document.body)))
			.observe(document.body, {childList: true});
		setTimeout(() => seen.push('timeout'), 0);
		1`)
	eval(t, p, `b.click(); document.body.append(document.createElement('i')); 1`)
	time.Sleep(50 * time.Millisecond)
	if g := eval(t, p, `hits.join()`); g != "page click b" {
		t.Errorf("page hits = %q", g)
	}
	if g := evalIn(t, p, "w", `seen.sort().join('|')`); g != "click,true,true,true,true,true|mutation I true|timeout" {
		t.Errorf("world saw %q", g)
	}
	// A click from the world reaches the page's listener too.
	evalIn(t, p, "w", `document.getElementById('b').click(); 1`)
	if g := eval(t, p, `hits.join()`); g != "page click b,page click b" {
		t.Errorf("page hits after the world's click = %q", g)
	}

	// The world goes with its document.
	var worlds int
	_ = p.Do(func(c *Context) { worlds = len(c.IsolatedWorlds()) })
	if worlds != 1 {
		t.Errorf("%d worlds", worlds)
	}
	if err := p.SetContent(ctx, `<p>next</p>`); err != nil {
		t.Fatal(err)
	}
	_ = p.Do(func(c *Context) { worlds = len(c.IsolatedWorlds()) })
	if worlds != 0 {
		t.Errorf("%d worlds after navigating", worlds)
	}
}

// Scripts and bindings registered for a world run in it in every new
// document, before the page's scripts.
func TestWorldInitScripts(t *testing.T) {
	_, p := newTestPage(t)
	p.AddWorldInitScript("util", `window.ready = document.readyState`)
	p.AddWorldBinding("util", "__report")
	var created []string
	p.Subscribe(func(e Event) {
		if cc, ok := e.(ContextCreatedEvent); ok {
			created = append(created, "["+cc.Context.WorldName()+"]")
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<script>window.pageSaw = typeof ready + typeof __report</script>`); err != nil {
		t.Fatal(err)
	}
	if g := evalIn(t, p, "util", `ready + ' ' + typeof __report`); g != "loading function" {
		t.Errorf("world init = %q", g)
	}
	if g := eval(t, p, `pageSaw`); g != "undefinedundefined" {
		t.Errorf("page saw %q", g)
	}
	if len(created) != 2 || created[0] != "[]" || created[1] != "[util]" {
		t.Errorf("contexts created: %v", created)
	}
}

// document.open(), write() and close() called from an isolated world
// (Playwright's page.setContent) replace the page's document, which loads.
func TestIsolatedWorldWritesDocument(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!doctype html><p>before`); err != nil {
		t.Fatal(err)
	}
	evalIn(t, p, "w", `document.open(); document.write('<!doctype html><p id=x>new</p><script>window.ran = "main"; addEventListener("load", () => { window.loaded = document.readyState })</'+'script>'); document.close()`)
	for end := time.Now().Add(5 * time.Second); eval(t, p, `window.loaded || ''`) == ""; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no load event:", eval(t, p, `document.readyState + ' ' + document.documentElement.outerHTML`))
		}
	}
	if got := eval(t, p, `[ran, loaded, x.textContent].join()`); got != "main,complete,new" {
		t.Error(got)
	}
	if got := evalIn(t, p, "w", `[typeof ran, x.textContent].join()`); got != "undefined,new" {
		t.Error(got)
	}
}
