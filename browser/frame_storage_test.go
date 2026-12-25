package browser

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/adrianliechti/scout/js"
)

func TestBlobFetchHeaders(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, "<body>")
	got := evalAsync(t, p, `
		const results = [];
		for (const type of ["", "bad", "Text/Plain;charset=utf-8"]) {
			const url = URL.createObjectURL(new Blob(["test"], {type}));
			const request = fetch(url);
			URL.revokeObjectURL(url);
			const response = await request;
			results.push([response.headers.get("content-type"), response.headers.get("content-length"), await response.text()]);
		};
		JSON.stringify(results)`)
	if got != `[["","4","test"],["","4","test"],["text/plain;charset=utf-8","4","test"]]` {
		t.Errorf("blob headers and body = %s", got)
	}
}

func TestBlobSnapshots(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, "<body>")
	got := evalAsync(t, p, `
		const input=new Uint8Array([65,66,67]);
		const source=new Blob([input], {type:"text/plain"});
		const copy=new Blob([source], {type:"IMAGE/GIF"});
		const full=copy.slice();
		const file=new File([full],"data.txt");
		input[0]=0;
		(await file.bytes())[1]=0;
		new Uint8Array(await full.arrayBuffer())[2]=0;
		(await copy.stream().getReader().read()).value[0]=0;
		[await source.text(),await copy.text(),await full.text(),await file.text(),
		 source.type,copy.type,full.type,file.type,file.name,await file.slice(1,-1).text()].join("|")
	`)
	if got != "ABC|ABC|ABC|ABC|text/plain|image/gif|||data.txt|B" {
		t.Fatal(got)
	}
}

func TestBlobCopyLimit(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, "<body>")
	// Test the boundary without allocating an enormous source buffer.
	if err := p.Do(func(c *Context) {
		if err := c.nativeIfMade.Set("maxBlobBytes", js.Int(8)); err != nil {
			t.Error(err)
		}
	}); err != nil {
		t.Fatal(err)
	}
	got := eval(t, p, `
		(() => {
			const a=new Uint8Array(6), b=new Blob(["ab"]);
			const result=[];
			for (const fn of [
				()=>new Blob([a,b]), ()=>new Blob([new ArrayBuffer(9)]),
				()=>new Blob([a,b,"x"]), ()=>new File(["é",a],"ok"),
				()=>new File([a,"é","é"],"big"), ()=>new Blob(["ab",a]).slice(1)
			]) {
				try {result.push(fn().size)} catch(e) {result.push(e.name)}
			}
			return result.join(" ");
		})()
	`)
	if got != "8 RangeError RangeError 8 RangeError 7" {
		t.Fatal(got)
	}
}

func TestBlobModuleOrigin(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<base href="https://other.test/"><body>`)
	got := evalAsync(t, p, `
		const make = () => URL.createObjectURL(new Blob(["window.ran = true"], {type: "text/javascript"}));
		const read = src => new Promise(resolve => {
			const s = document.createElement("script");
			s.type = "module";
			s.onload = () => resolve(window.ran ? "ran" : "missing");
			s.onerror = () => resolve("blocked");
			s.src = src;
			document.body.append(s);
		});
		const outer = make();
		const reply = new Promise(resolve => onmessage = e => resolve(e.data));
		const frame = document.createElement("iframe");
		frame.setAttribute("sandbox", "allow-scripts");
		frame.srcdoc = '<body><script>' +
			'const s = document.createElement("script"); s.type = "module";' +
			's.src = URL.createObjectURL(new Blob(["window.ran=true"], {type:"text/javascript"}));' +
			's.onload = () => parent.postMessage([s.src,window.ran ? "ran" : "missing"], "*");' +
			's.onerror = () => parent.postMessage([s.src,"failed"], "*"); document.body.append(s);<\/script>';
		document.body.append(frame);
		const [inner, result] = await reply;
		const denied = await read(inner);
		const own = await read(outer);
		const out = [new URL(outer).origin === origin, new URL(inner).origin, result, denied, own]; out.join()`)
	if got != "true,null,ran,blocked,ran" {
		t.Errorf("Blob modules across opaque origins = %s", got)
	}
}

// TestFrameStorage: which documents share localStorage and sessionStorage,
// and their events, as recorded in Chrome (with storage partitioning).
func TestFrameStorage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<body>x<script>onmessage = (e) => { let v; try { v = String(eval(e.data)); } catch (x) { v = x.name + ': ' + x.message; } e.source.postMessage(v, '*'); }</script>`))
	}))
	t.Cleanup(srv.Close)
	other := strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)
	b := New(Options{})
	t.Cleanup(b.Close)
	p := b.NewPage()
	visit := func(u string) {
		if err := p.Navigate(t.Context(), u); err != nil {
			t.Fatal(err)
		}
	}
	visit(other)
	eval(t, p, `localStorage.a = 'own'; sessionStorage.a = 'own'`)
	visit(srv.URL)
	got := evalAsync(t, p, `const B = '`+other+`', out = []; localStorage.a = 'top'; sessionStorage.a = 'top';
const add = (o) => new Promise((r) => { const f = document.createElement('iframe'); f.onload = () => r(f); for (const k in o) f.setAttribute(k, o[k]); document.body.append(f); });
const ask = (f, code) => new Promise((r) => { onmessage = (e) => r(e.data); f.contentWindow.postMessage(code, '*'); });
const read = "localStorage.a + '/' + sessionStorage.a";
const blank = await add({}); out.push('blank ' + blank.contentWindow.eval(read));
const doc = await add({ srcdoc: 'x' }); out.push('srcdoc ' + doc.contentWindow.eval(read));
const same = await add({ src: '/' }); out.push('same ' + await ask(same, read));
const other = await add({ src: B }); out.push('other ' + await ask(other, read)); out.push('other sets ' + await ask(other, "localStorage.a = 'in'; sessionStorage.a = 'in'; " + read));
const box = await add({ src: '/', sandbox: 'allow-scripts' }); out.push(await ask(box, 'localStorage.a')); out.push(await ask(box, 'sessionStorage.a'));
const data = await add({ src: 'data:text/html,<script>onmessage=(e)=>{let v;try{v=String(eval(e.data))}catch(x){v=x.name+": "+x.message}e.source.postMessage(v,"*")}</' + 'script>' }); out.push(await ask(data, 'localStorage.a'));
const n = []; for (const f of [same, blank]) f.contentWindow.addEventListener('storage', (e) => n.push(e.newValue)); await ask(other, 'window.onstorage = (e) => { window.got = e.newValue; }; 1');
localStorage.b = '1'; await new Promise((r) => setTimeout(r, 100)); out.push('events ' + n + ' other ' + await ask(other, 'window.got')); out.join('\n')`)
	if want := `blank top/top
srcdoc top/top
same top/top
other undefined/undefined
other sets in/in
SecurityError: Failed to read the 'localStorage' property from 'Window': The document is sandboxed and lacks the 'allow-same-origin' flag.
SecurityError: Failed to read the 'sessionStorage' property from 'Window': The document is sandboxed and lacks the 'allow-same-origin' flag.
SecurityError: Failed to read the 'localStorage' property from 'Window': Storage is disabled inside 'data:' URLs.
events 1,1 other undefined`; got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	visit(other)
	if s := eval(t, p, `localStorage.a + '/' + sessionStorage.a`); s != "own/own" {
		t.Errorf("the other site itself has %s", s)
	}
}

func TestBlobNavigationRevocation(t *testing.T) {
	for _, start := range []string{"opaque", "http"} {
		t.Run(start, func(t *testing.T) {
			_, p := newTestPage(t)
			if start == "http" {
				ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					_, _ = w.Write([]byte("<!doctype html><body>"))
				}))
				defer ts.Close()
				if err := p.Navigate(t.Context(), ts.URL); err != nil {
					t.Fatal(err)
				}
			} else {
				loadHTML(t, p, "<body>")
			}
			got := evalAsync(t, p, `
				const url=URL.createObjectURL(new Blob(["<p>loaded</p>"],{type:"text/html"}));
				const f=document.createElement("iframe");
				const ready=()=>new Promise(r=>f.onload=()=>r(f.contentDocument?.body.textContent || "empty"));
				const first=ready();
				f.src=url+"#mark";
				document.body.append(f);
				URL.revokeObjectURL(url);
				const result=[await first];
				if (result[0]==="loaded"){
					f.contentDocument.body.textContent="changed";
					const again=ready();
					f.contentWindow.location.reload();
					result.push(await again);
					const next=document.createElement("iframe");
					const fresh=new Promise(r=>next.onload=()=>r(next.contentDocument?.body.textContent || "empty"));
					next.src=url;
					document.body.append(next);
					result.push(await fresh);
				}
				result.push(await fetch(url).then(()=>"found",()=>"revoked"));
				result.join(",")`)
			if got != "loaded,loaded,empty,revoked" {
				t.Errorf("navigate, reload, new navigation, fetch = %q", got)
			}
		})
	}
}

func TestBlobHistoryAfterRevocation(t *testing.T) {
	_, p := newTestPage(t)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<!doctype html><body>server"))
	}))
	defer ts.Close()
	if err := p.Navigate(t.Context(), ts.URL); err != nil {
		t.Fatal(err)
	}
	id := eval(t, p, `const id=URL.createObjectURL(new Blob(["<body>snapshot"],{type:"text/html"}));
 location.href=id+"#mark"; URL.revokeObjectURL(id); id`)
	waitURL(t, p, id+"#mark")
	expect(t, p, "document.body.textContent", "snapshot")
	if err := p.Navigate(t.Context(), ts.URL+"/next"); err != nil {
		t.Fatal(err)
	}
	p.GoHistory(-1)
	waitURL(t, p, id+"#mark")
	expect(t, p, "document.body.textContent", "snapshot")
	if got := evalAsync(t, p, `await fetch(location.href).then(()=>"readable",e=>e.name)`); got != "TypeError" {
		t.Errorf("fresh fetch of revoked URL after traversal = %q", got)
	}
}

func TestPopupInitialHandlers(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, "<body>")
	got := evalAsync(t, p, `
		const url=URL.createObjectURL(new Blob(["<body>opened"],{type:"text/html"}));
		const w=open(url);
		const events=[];
		const done=new Promise(r=>{
			w.addEventListener("load",()=>events.push("first"));
			w.onload=()=>events.push("replaced");
			w.addEventListener("load",()=>r(events.join()));
			w.onload=()=>events.push(w.document.body.textContent);
		});
		URL.revokeObjectURL(url);
		const value=await done;
		w.close();
		value`)
	if got != "first,opened" {
		t.Errorf("initial popup load listeners = %q", got)
	}
}

func TestBlobURLDiscard(t *testing.T) {
	b, p := newTestPage(t)
	loadHTML(t, p, "<body>")
	got := evalAsync(t, p, `
		const f=document.createElement("iframe");
		document.body.append(f);
		const make=()=>f.contentWindow.URL.createObjectURL(new f.contentWindow.Blob(["text"]));
		const url=make();
		const revoked=make();
		URL.revokeObjectURL(revoked);
		const fresh=make();
		const started=fetch(url);
		f.remove();
		const read=async u=>{try{return await (await fetch(u)).text()}catch(e){return e.name}};
		const result=[await (await started).text(),await read(url),await read(revoked),await read(fresh)];
		result.join(",")`)
	if got != "text,TypeError,TypeError,TypeError" {
		t.Errorf("after dropping creator = %q", got)
	}
	id := eval(t, p, `URL.createObjectURL(new Blob(["release"]))`)
	if b.lookupBlob(id) == nil {
		t.Fatal("missing live URL")
	}
	p.Close()
	if b.lookupBlob(id) != nil {
		t.Error("retained Blob after page close")
	}
}

func TestBlobWorkerURLSnapshot(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, "<body>")
	got := evalAsync(t, p, `
		const src=URL.createObjectURL(new Blob(["\uFEFFpostMessage('worker')"],{type:"text/javascript"}));
		const worker=new Worker(src+"#worker");
		const first=new Promise(r=>{worker.onmessage=e=>r(e.data);worker.onerror=e=>r("error")});
		const f=document.createElement("iframe");
		document.body.append(f);
		f.contentWindow.URL.revokeObjectURL(src);
		const again=new Worker(src);
		const second=new Promise(r=>{again.onmessage=e=>r(e.data);again.onerror=e=>{e.preventDefault();r("revoked")}});
		const vals=await Promise.all([first,second]);
		worker.terminate();again.terminate();f.remove();
		vals.join(",")`)
	if got != "worker,revoked" {
		t.Errorf("worker before and after cross-window revocation = %q", got)
	}
}

func TestBlobRequestSnapshot(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, "<body>")
	got := evalAsync(t, p, `
		const url=URL.createObjectURL(new Blob(["snapshot"],{type:"text/plain"}));
		const xhr=new XMLHttpRequest();
		const request=new Request(url+"#part");
		xhr.open("GET",url);
		URL.revokeObjectURL(url);
		const send=()=>new Promise(r=>{
			xhr.onload=()=>r(xhr.responseText);
			xhr.onerror=()=>r("error");
			xhr.send();
		});
		const read=async r=>{try {return await (await fetch(r)).text()} catch(e) {return e.name}};
		const clone=request.clone();
		const one=await send();
		xhr.open("GET",url);
		const result=await Promise.all([read(request),read(clone),read(new Request(request)),read(url),read(new Request(request,{method:"POST"})),one,send()]);
		result.join(",")`)
	if got != "snapshot,snapshot,snapshot,TypeError,TypeError,snapshot,error" {
		t.Errorf("Blob requests = %q", got)
	}
}
