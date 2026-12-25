package browser

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// Maps are JSON data. Once prepared, removing or changing the element,
// changing the document base or adding more maps cannot replace its rules.
func TestImportMapRegistration(t *testing.T) {
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := p.SetContent(ctx, `<!doctype html><base href="https://example.org/app/">
<script>window.results=[];window.onerror=(_m,_s,_l,_c,e)=>results.push(e.name)</script>
<script type=importmap>({"imports":{"bad":(results.push("evaluated"),"./bad.js")}})</script>
<script type=importmap id=map>
{"imports":{"pkg/":"./lib/","pkg/tools/":"./tools/","/old.js":"./new.js","blocked":null,"blocked/":"./blocked/","bare":"not-a-url","slash/":"./file.js"},
 "scopes":{"./area/":{"pkg/":"./scoped/"}, "./area/inner/":{"pkg/foo":"./exact.js","pkg/bar":null}}}
</script>
<script>
const el=document.getElementById('map');
el.textContent='{"imports":{"blocked":"./allowed.js"}}';el.remove();
document.querySelector("base").href="https://example.org/app/area/inner/page.html";
</script>
<script type=importmap>{"imports":{"pkg/":"./ignored/","extra":"./extra.js"}}</script>
<script type=module>
for(const k of ["bad","blocked","bare","slash/file","pkg/foo","pkg/bar","pkg/other","pkg/../escape","pkg/%2e%2e/escape","extra","/dir/../old.js"]) {
  try {results.push(import.meta.resolve(k).replace("https://example.org/app/",""))} catch(e){results.push(e.name)}
}
</script>
<script>document.querySelector("base").href="https://example.org/work/"</script>
<script type=module>results.push(import.meta.resolve("pkg/tools/a"),import.meta.resolve("pkg/b"))</script>`); err != nil {
		t.Fatal(err)
	}
	want := "SyntaxError,TypeError,TypeError,TypeError,TypeError,exact.js,TypeError,scoped/other,TypeError,TypeError,area/inner/extra.js,new.js,https://example.org/app/tools/a,https://example.org/app/lib/b"
	if got := eval(t, p, "results.join()"); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestImportMapModuleGraph(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<!doctype html><script type=importmap>{"imports":{"lib":"./dep.js","entry":"./main.js"}}</script>
<script type=module src="./main.js"></script>
<script type=module>import "entry"; import "lib";</script>`)
		case "/dep.js":
			fmt.Fprint(w, `import "entry"; document.title+="d";`)
		case "/main.js":
			fmt.Fprint(w, `import "lib"; document.title+="m";`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL); err != nil {
		t.Fatal(err)
	}
	if got := p.Title(); got != "dm" {
		t.Errorf("got %q, want dm", got)
	}
}

// Other downloads must proceed while an earlier deferred script waits,
// without executing the module first or mistaking text for imports.
func TestModuleFetchWhileDeferred(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	arrived := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<!doctype html><script defer src="/wait.js"></script>
<script type=module src="/entry.js"></script>`)
		case "/wait.js":
			select {
			case <-arrived:
			case <-ctx.Done():
				return
			}
			fmt.Fprint(w, "document.title='a'")
		case "/entry.js":
			fmt.Fprint(w, `// import "./comment.js"
import "./dep.js";
document.title+="c";`)
		case "/dep.js":
			close(arrived)
			fmt.Fprint(w, `document.title+="b";`)
		case "/comment.js":
			t.Error("fetched code inside a comment")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer cancel()
	_, p := newTestPage(t)
	if err := p.Navigate(ctx, srv.URL); err != nil {
		t.Fatal(err)
	}
	if got := p.Title(); got != "abc" {
		t.Errorf("got %q, want abc", got)
	}
}

// The base URL is the same for all inline scripts. Closures and string
// timers must remember the options of the script which created them.
func TestInlineImportCredentials(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		w.Header().Set("Access-Control-Allow-Origin", r.Header.Get("Origin"))
		w.Header().Set("Access-Control-Allow-Credentials", "true")
		_, err := r.Cookie("included")
		fmt.Fprintf(w, "results.push(%q + ( %t ? '1':'0'))", r.URL.Path[1:], err == nil)
	}))
	defer other.Close()
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Set-Cookie", "included=test; Path=/")
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<!doctype html>
<script>window.results=[]; const url=%q; const later=(key,run)=>run('import("'+url+'/'+key+'")')
const start=()=>import(url+'/a')</script>
<script crossorigin="use-credentials">const withCookies=()=>import(url+'/b'); document.currentScript.removeAttribute("crossorigin")</script>
<script>setTimeout(start,0);setTimeout(withCookies,0);later('c',s=>setTimeout(s,0))</script>
<script type=module crossorigin="use-credentials">later('d',s=>setTimeout(s,0))</script>
<script type=module>later('e',s=>setTimeout(s,0))</script>`, other.URL)
	}))
	defer site.Close()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, site.URL); err != nil {
		t.Fatal(err)
	}
	waitEval(t, p, "results.sort().join()", "a0,b1,c0,d1,e0")
}

func TestSharedModuleStylesheet(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<!doctype html><script type=importmap>{"imports":{"colors":"./colors.css"}}</script>
<link rel=modulepreload as=style href=/colors.css>
<link rel=stylesheet import=colors href=/ignore id=sheet>
<link rel=stylesheet import=colors id=other media=print>
<body><script type=module>
import colors from "colors" with {type:"css"};
window.colors=colors;
</script>`)
		case "/colors.css":
			requests.Add(1)
			w.Header().Set("Content-Type", "text/css")
			fmt.Fprint(w, `@import url("/ignore");body {color:blue}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	_, p := newTestPage(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, srv.URL); err != nil {
		t.Fatal(err)
	}
	waitEval(t, p, `[window.colors===sheet.sheet, sheet.sheet===other.sheet, window.colors?.ownerNode===null,window.colors?.cssRules.length, getComputedStyle(document.body).color].join('|')`, "true|true|true|1|rgb(0, 0, 255)")
	if got := eval(t, p, `sheet.disabled=true;[sheet.sheet,colors.disabled,other.sheet===colors,getComputedStyle(document.body).color].join('|')`); got != "|false|true|rgb(0, 0, 0)" {
		t.Errorf("disabled: %s", got)
	}
	if got := eval(t, p, `other.media="all";colors.replaceSync("body{color:green}"); getComputedStyle(document.body).color`); got != "rgb(0, 128, 0)" {
		t.Errorf("changed: %s", got)
	}
	if requests.Load() != 1 {
		t.Errorf("%d downloads, want one", requests.Load())
	}
}
