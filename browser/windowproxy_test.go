package browser

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A same-origin WindowProxy forwards symbol keys and the prototype to the
// frame's Window (Object.prototype.toString used to recurse forever).
func TestWindowProxySymbols(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/f" {
			fmt.Fprint(w, `<p>in frame</p>`)
			return
		}
		fmt.Fprint(w, `<iframe id=fr src="/f"></iframe>`)
	}))
	defer srv.Close()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL+"/"); err != nil {
		t.Fatal(err)
	}
	const w = `document.getElementById('fr').contentWindow`
	cases := map[string]string{
		w + ` === window.frames[0]`:                                       "true",
		`Object.prototype.toString.call(` + w + `)`:                       "[object Window]",
		`String(` + w + `[Symbol.toStringTag])`:                           "Window",
		`typeof ` + w + `[Symbol.iterator]`:                               "undefined",
		`Object.getPrototypeOf(` + w + `) === ` + w + `.Window.prototype`: "true",
		`Object.keys(` + w + `).includes('document')`:                     "true",
	}
	for src, want := range cases {
		if got := eval(t, p, src); got != want {
			t.Errorf("%s = %q, want %q", src, got, want)
		}
	}
}

// A same-origin WindowProxy has the Window's own properties, as they are:
// HTML's [[GetOwnProperty]] and [[DefineOwnProperty]] violate a proxy's
// invariants. washingtonpost.com's ad checker (geoedge's grumi.js) defines
// a non-configurable accessor on the top window from an ad frame, which
// threw "cannot define a non-configurable property that does not exist on
// the target". Chrome 158's results for the same expressions.
func TestWindowProxyOwnProperties(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!DOCTYPE html><iframe id=fr></iframe>`); err != nil {
		t.Fatal(err)
	}
	eval(t, p, `window.w = fr.contentWindow; window.desc = k => { const d = Object.getOwnPropertyDescriptor(w, k);
		return d ? Object.keys(d).map(n => n + '=' + (typeof d[n] == 'function' ? 'fn' : d[n])).join(',') : 'none'; }; ''`)
	cases := []struct{ src, want string }{
		{`desc('document')`, "get=fn,set=undefined,enumerable=true,configurable=false"},
		{`desc('top')`, "get=fn,set=undefined,enumerable=true,configurable=false"},
		{`desc('alert')`, "value=fn,writable=true,enumerable=true,configurable=true"},
		{`Object.defineProperty(w, 'grumi', { get() { return 1 }, set(v) {}, configurable: false }); desc('grumi') + ' ' + w.grumi`,
			"get=fn,set=fn,enumerable=false,configurable=false 1"},
		{`try { Object.defineProperty(w, 'grumi', { value: 3 }); 'redefined' } catch (e) { e.message }`, "Cannot redefine property: grumi"},
		{`delete w.grumi`, "false"},
		{`Object.defineProperty(w, 'ro', { value: 5 }); w.ro = 6; desc('ro') + ' ' + w.ro`,
			"value=5,writable=false,enumerable=false,configurable=false 5"},
		{`(() => { 'use strict'; try { w.ro = 6; return 'set' } catch (e) { return e.name } })()`, "TypeError"},
		{`const s = w.document.createElement('script'); s.textContent = "Object.defineProperty(parent, 'pg', { get() { return 7 }, configurable: false })";
			w.document.body.append(s); window.pg + ' ' + Object.getOwnPropertyDescriptor(window, 'pg').configurable`, "7 false"},
	}
	for _, tc := range cases {
		if got := eval(t, p, tc.src); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.src, got, tc.want)
		}
	}
}
