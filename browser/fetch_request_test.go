package browser

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func TestFetchReferrerOptions(t *testing.T) {
	const origin = "https://app.test"
	site := siteFunc(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/document":
			return siteResponse(r, 200, "text/html", nil, "Referrer-Policy", "origin")
		case "/restrict":
			return siteResponse(r, 302, "text/plain", nil, "Location", "/relax",
				"Referrer-Policy", "unsafe-url", "Referrer-Policy", "invalid, origin, invalid")
		case "/relax":
			return siteResponse(r, 302, "text/plain", nil, "Location", "/target", "Referrer-Policy", "unsafe-url")
		}
		return siteResponse(r, 200, "text/plain", []byte(r.Referer()))
	})
	p := openStream(t, Options{Transport: site}, origin+"/document#private")
	for _, tc := range []struct{ path, init, want string }{
		{"/target", "{}", origin + "/"},
		{"/target", "{referrerPolicy:'unsafe-url'}", origin + "/document"},
		{"/target", "{referrerPolicy:'no-referrer'}", ""},
		{"/target", "{referrer:'',referrerPolicy:'unsafe-url'}", ""},
		{"/target", "{referrer:'https://user:pass@app.test/path?a#private',referrerPolicy:'same-origin'}", origin + "/path?a"},
		{"/target", "{referrer:'https://other.test/',referrerPolicy:'same-origin'}", origin + "/document"},
		{"/target", "{referrer:'/'+ 'x'.repeat(4096),referrerPolicy:'unsafe-url'}", origin + "/"},
		{"/restrict", "{referrerPolicy:'unsafe-url'}", origin + "/"},
		{"/relax", "{referrerPolicy:'no-referrer'}", ""},
	} {
		js := fmt.Sprintf("fetch(new Request(%q,%s)).then(r=>r.text())", tc.path, tc.init)
		if got := await(t, p, js); got != tc.want {
			t.Errorf("%s: Referer = %q, want %q", js, got, tc.want)
		}
	}
}

// Only POST on 301/302, and methods other than GET and HEAD on 303,
// lose the body. The next hop's Origin follows the resulting method.
func TestFetchRedirectMethodAndOrigin(t *testing.T) {
	const origin = "https://app.test"
	site := siteFunc(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/":
			return siteResponse(r, 200, "text/html", nil)
		case "/first":
			status, _ := strconv.Atoi(r.URL.RawQuery)
			return siteResponse(r, status, "text/plain", nil, "Location", "/second", "Referrer-Policy", "no-referrer")
		case "/second":
			return siteResponse(r, 307, "text/plain", nil, "Location", "/echo")
		}
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(r.Body)
		}
		if r.Referer() != "" {
			t.Errorf("lost redirect policy, Referer = %q", r.Referer())
		}
		return siteResponse(r, 200, "text/plain", []byte(strings.Join([]string{
			r.Method, r.Header.Get("Origin"), r.Header.Get("Content-Type"), string(body),
		}, "|")))
	})
	p := openStream(t, Options{Transport: site}, origin+"/")
	for _, method := range []string{"POST", "PUT"} {
		for _, status := range []int{301, 302, 303, 307, 308} {
			want := method + "|" + origin + "|application/json|{}"
			if status == 303 || method == "POST" && (status == 301 || status == 302) {
				want = "GET|||"
			}
			js := fmt.Sprintf("fetch('/first?%d',{method:%q,headers:{'Content-Type':'application/json'},body:'{}'}).then(r=>r.text())", status, method)
			if got := await(t, p, js); got != want {
				t.Errorf("%s %d: got %q, want %q", method, status, got, want)
			}
		}
	}
}

// The same host on another port is a different origin. Once it redirects
// home, even subsequent same-origin hops remain CORS-tainted.
func TestFetchRedirectThroughAnotherOrigin(t *testing.T) {
	const origin = "https://app.test"
	var preflights atomic.Int32
	site := siteFunc(func(r *http.Request) *http.Response {
		if r.URL.Path == "/" {
			return siteResponse(r, 200, "text/html", nil, "Set-Cookie", "session=test; Path=/; Secure")
		}
		if r.URL.Path == "/start" {
			if r.Header.Get("Authorization") == "" || r.Header.Get("Cookie") == "" {
				t.Error("missing initial credentials")
			}
			return siteResponse(r, 307, "text/plain", nil, "Location", origin+":8443/other")
		}
		want := "null"
		if r.URL.Path == "/other" {
			want = origin
		}
		if got := r.Header.Get("Origin"); got != want || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("%s %s: Origin = %q, want %q, sent credentials = %v", r.Method, r.URL, got, want,
				r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "")
		}
		if r.Method == "OPTIONS" {
			preflights.Add(1)
			if got := r.Header.Get("Access-Control-Request-Headers"); got != "content-type" {
				t.Errorf("preflight requested headers = %q", got)
			}
			return siteResponse(r, 204, "text/plain", nil, "Access-Control-Allow-Origin", want, "Access-Control-Allow-Headers", "content-type")
		}
		switch r.URL.Path {
		case "/other":
			return siteResponse(r, 307, "text/plain", nil, "Location", origin+"/home", "Access-Control-Allow-Origin", want)
		case "/home":
			return siteResponse(r, 307, "text/plain", nil, "Location", "/end", "Access-Control-Allow-Origin", want)
		}
		return siteResponse(r, 200, "text/plain", []byte(r.Header.Get("Sec-Fetch-Site")), "Access-Control-Allow-Origin", want)
	})
	p := openStream(t, Options{Transport: site}, origin+"/")
	got := await(t, p, `fetch('/start',{method:'POST',headers:{'Content-Type':'application/json',Authorization:'test'},body:'{}'})
		.then(async r=>[r.type,await r.text()])`)
	if got != "cors,same-site" || preflights.Load() != 3 {
		t.Errorf("result %q, preflights %d, want cors,same-site and 3", got, preflights.Load())
	}
}

func TestFetchBlocksBeforeDispatch(t *testing.T) {
	site := siteFunc(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/":
			return siteResponse(r, 200, "text/html", nil)
		case "/away":
			return siteResponse(r, 302, "text/plain", nil, "Location", "https://other.test/blocked")
		case "/userinfo":
			return siteResponse(r, 302, "text/plain", nil, "Location", "https://user@other.test/blocked")
		}
		t.Errorf("unexpected %s %s", r.Method, r.URL)
		return siteResponse(r, 200, "text/plain", nil)
	})
	p := openStream(t, Options{Transport: site}, "https://app.test/")
	for _, js := range []string{
		"fetch('https://other.test/blocked',{mode:'same-origin'})",
		"fetch('/away',{mode:'same-origin'})",
		"fetch('/userinfo')",
		"fetch('https://other.test/blocked',{mode:'no-cors',redirect:'manual'})",
		"fetch('https://app.test:0/blocked')",
		"fetch('/away',{method:'POST',body:new ReadableStream({start(c){c.close()}}),duplex:'half'})",
	} {
		if got := await(t, p, js+".then(()=> 'sent', e=>e.name)"); got != "TypeError" {
			t.Errorf("%s: got %q, want TypeError", js, got)
		}
	}
}

func TestFetchCORSResponseHeaders(t *testing.T) {
	site := siteFunc(func(r *http.Request) *http.Response {
		if r.URL.Host == "app.test" {
			return siteResponse(r, 200, "text/html", nil)
		}
		res := siteResponse(r, 200, "text/plain", nil, "Access-Control-Allow-Origin", "https://app.test",
			"Access-Control-Allow-Credentials", "true", "X-Test", "\xc3\xa9", "Content-Language", "en")
		switch r.URL.Path {
		case "/duplicate":
			res.Header.Add("Access-Control-Allow-Credentials", "true")
		case "/invalid":
			res.Header.Add("Access-Control-Expose-Headers", "X-Test, bad name")
		case "/wildcard":
			res.Header.Add("Access-Control-Expose-Headers", "*")
		default:
			res.Header.Add("Access-Control-Expose-Headers", "X-Test")
		}
		return res
	})
	p := openStream(t, Options{Transport: site}, "https://app.test/")
	for _, tc := range []struct{ path, want string }{
		{"/valid", "en,195,169"},
		{"/invalid", "en,"},
		{"/wildcard", "en,"},
		{"/duplicate", "blocked"},
	} {
		for _, api := range []string{
			`fetch(url,{credentials:'include'}).then(r=>read(k=>r.headers.get(k)),()=> 'blocked')`,
			`new Promise(ok=>{const x=new XMLHttpRequest(); x.open("GET",url); x.withCredentials=true;
				x.onload=()=>ok(read(k=>x.getResponseHeader(k))); x.onerror=()=>ok("blocked"); x.send()})`,
		} {
			js := fmt.Sprintf(`(()=>{ const url="https://other.test%s";
				const read=get=>[get("content-language"), [...(get("x-test")||"")].map(c=>c.charCodeAt(0))];
				return %s })()`, tc.path, api)
			if got := await(t, p, js); got != tc.want {
				t.Errorf("%s %s: got %q, want %q", api, tc.path, got, tc.want)
			}
		}
	}
}

func TestServiceWorkerFetchOptions(t *testing.T) {
	const script = `addEventListener("fetch", event => {
		const r = event.request;
		if (r.mode !== "navigate") event.respondWith(fetch(r).then(async res => new Response(
			[r.credentials, r.referrerPolicy, r.cache, r.destination, await res.text()].join("|"))));
	});`
	site := siteFunc(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/sw.js":
			if r.Referer() != "" {
				t.Errorf("worker script received Referer %q", r.Referer())
			}
			return siteResponse(r, 200, "text/javascript", []byte(script))
		case "/preview":
			return siteResponse(r, 200, "text/plain", []byte(
				strings.Join([]string{r.Header.Get("Origin"), r.Referer(), r.Header.Get("Cookie")}, "|")))
		}
		return siteResponse(r, 200, "text/html", nil, "Referrer-Policy", "no-referrer", "Set-Cookie", "session=test; Path=/; Secure")
	})
	p := openStream(t, Options{Transport: site}, "https://app.test/")
	await(t, p, `navigator.serviceWorker.register('/sw.js').then(()=>navigator.serviceWorker.ready)`)
	swNavigate(t, p, "https://app.test/next")
	for _, creds := range []string{"same-origin", "omit", "include"} {
		js := fmt.Sprintf(`fetch('/preview',{method:'POST',credentials:%q,referrerPolicy:'no-referrer',cache:'no-store'}).then(r=>r.text())`, creds)
		want := creds + "|no-referrer|no-store||https://app.test||"
		if creds != "omit" {
			want += "session=test"
		}
		if got := await(t, p, js); got != want {
			t.Errorf("%s: got %q, want %q", creds, got, want)
		}
	}
}

func TestCORSPreflightPermissions(t *testing.T) {
	var cache preflightCache
	key := preflightKey{partition: "top", origin: "https://app.test", url: "https://other.test/data"}
	put := func(credentials bool, method, header string) {
		t.Helper()
		grant, err := parsePreflight(http.Header{
			"Access-Control-Allow-Methods": {method},
			"Access-Control-Allow-Headers": {header},
		})
		if err != nil {
			t.Fatal(err)
		}
		cache.put(key, credentials, grant)
	}
	put(true, "PUT", "X-Test")
	put(false, "DELETE", "X-Other")
	other := key
	other.partition = "another top-level site"
	for _, tc := range []struct {
		key            preflightKey
		include        bool
		method, header string
		want           bool
	}{
		{key, false, "PUT", "x-other", true},
		{key, true, "PUT", "x-test", true},
		{key, true, "DELETE", "x-test", false},
		{key, true, "PUT", "x-other", false},
		{other, false, "PUT", "x-test", false},
	} {
		if got := cache.allows(tc.key, &corsState{credentials: tc.include}, tc.method, []string{tc.header}); got != tc.want {
			t.Errorf("cached permission %+v = %t", tc, got)
		}
	}
	cache.clear(key)
	if cache.allows(key, &corsState{}, "PUT", []string{"x-test"}) || cache.allows(key, &corsState{}, "DELETE", []string{"x-other"}) {
		t.Error("retained grants after network error")
	}
	for _, name := range []string{"Access-Control-Allow-Headers", "Access-Control-Allow-Methods"} {
		if _, err := parsePreflight(http.Header{name: {"X-Allowed, invalid token"}}); err == nil {
			t.Errorf("accepted malformed %s", name)
		}
	}
}

func TestFetchLocalBodies(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, "<body>")
	got := await(t, p, `(async () => {
		const url = URL.createObjectURL(new Blob(["abcdef"]));
		try {
			const res = await fetch(url, {headers:{Range:"bytes= 1 - 3"}});
			const byob = res.body.getReader({mode:"byob"});
			const {value} = await byob.read(new Uint8Array(8));
			const invalid = await fetch(url,{headers:{Range:"bytes=2-1"}}).then(()=>"ok", e=>e.name);
			return [res.status,res.headers.get("Content-Range"),new TextDecoder().decode(value),invalid];
		} finally { URL.revokeObjectURL(url); }
	})()`)
	if got != "206,bytes 1-3/6,bcd,TypeError" {
		t.Errorf("blob body = %q", got)
	}
	got = await(t, p, `(async () => {
		const r = await fetch('data:;CHARSET=utf-8;  BASE64,Y%0CQ==#ignored');
		const invalid = await fetch('data:;base64,YQ===').then(()=>"ok", e=>e.name);
		return [r.headers.get('content-type'),await r.text(),invalid];
	})()`)
	if got != "text/plain;charset=utf-8,a,TypeError" {
		t.Errorf("data URL = %q", got)
	}
}

func TestFetchBodyStreams(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, "<body>")
	got := await(t, p, `(async () => {
		const bytes = new Uint8Array([65]);
		const body = new ReadableStream({start(c) { c.enqueue(bytes); c.close(); }});
		const a = new Response(body);
		const b = a.clone();
		const first = await a.body.getReader().read();
		first.value[0] = 66;
		const req = new Request("https://app.test/",{method:"POST",body:"xyz"});
		const stream = req.body;
		const next = new Request(req);
		return [await b.text(), req.bodyUsed, stream === next.body, await next.text()];
	})()`)
	if got != "A,true,false,xyz" {
		t.Errorf("cloned response and transferred request = %q", got)
	}
}

func TestFetchEmptyLocation(t *testing.T) {
	site := siteFunc(func(r *http.Request) *http.Response {
		if r.URL.Path == "/" {
			return siteResponse(r, 200, "text/html", nil)
		}
		if r.Method == "POST" {
			res := siteResponse(r, 302, "text/plain", []byte(r.Method))
			if r.URL.Path == "/empty" {
				res.Header.Set("Location", "")
			}
			return res
		}
		return siteResponse(r, 200, "text/plain", []byte(r.Method))
	})
	p := openStream(t, Options{Transport: site}, "https://app.test/")
	for _, tc := range []struct{ path, want string }{
		{"/empty", "200,true,GET"},
		{"/missing", "302,false,POST"},
	} {
		js := fmt.Sprintf("fetch(%q,{method:'POST'}).then(async r=>[r.status,r.redirected,await r.text()])", tc.path)
		if got := await(t, p, js); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.path, got, tc.want)
		}
	}
}

func TestServiceWorkerFetchResponseType(t *testing.T) {
	const script = `addEventListener("fetch", event => {
		const r = event.request;
		if (r.mode === "navigate") return;
		switch (new URL(r.url).pathname) {
		case "/local": event.respondWith(new Response("local")); break;
		case "/opaque": event.respondWith(fetch(r.url, {mode:"no-cors"})); break;
		default: event.respondWith(fetch(r));
		}
	});`
	site := siteFunc(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/sw.js":
			return siteResponse(r, 200, "text/javascript", []byte(script))
		case "/forward", "/opaque":
			return siteResponse(r, 200, "text/plain", []byte("network"), "Access-Control-Allow-Origin", "*", "X-Private", "hidden")
		}
		return siteResponse(r, 200, "text/html", nil)
	})
	p := openStream(t, Options{Transport: site}, "https://app.test/")
	await(t, p, `navigator.serviceWorker.register('/sw.js').then(()=>navigator.serviceWorker.ready)`)
	swNavigate(t, p, "https://app.test/next")
	for _, tc := range []struct{ path, mode, want string }{
		{"local", "cors", "basic,200,,local"},
		{"forward", "cors", "cors,200,,network"},
		{"forward", "no-cors", "opaque,0,,"},
		{"opaque", "cors", "TypeError"},
	} {
		js := fmt.Sprintf(`fetch('https://other.test/%s',{mode:%q}).then(async r=>
			[r.type,r.status,r.headers.get('x-private'),await r.text()], e=>e.name)`, tc.path, tc.mode)
		if got := await(t, p, js); got != tc.want {
			t.Errorf("%s %s: got %q, want %q", tc.path, tc.mode, got, tc.want)
		}
	}
}

func TestWorkerFetchResult(t *testing.T) {
	site := siteFunc(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/worker.js":
			return siteResponse(r, 200, "text/javascript", []byte(`
				Object.defineProperty(Object.prototype, "type", {get(){ throw Error("type getter"); }});
				fetch("/value").then(r=>postMessage({type:r.type, status:r.status})).catch(e=>postMessage(e.message));
			`))
		}
		return siteResponse(r, 200, "text/html", nil)
	})
	p := openStream(t, Options{Transport: site}, "https://app.test/")
	got := await(t, p, `new Promise(ok=>{
		const w=new Worker('/worker.js');
		w.onmessage=e=>{ok([e.data.type,e.data.status]);w.terminate()};
		w.onerror=e=>ok(e.message);
	})`)
	if got != "basic,200" {
		t.Errorf("worker result = %q", got)
	}
}
