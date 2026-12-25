package browser

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newStreamSite serves /stream, whose parts the test releases one by one,
// and reports when its client went.
func newStreamSite(t *testing.T) (srv *httptest.Server, next chan string, gone chan bool) {
	next, gone = make(chan string), make(chan bool, 10)
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, `<!doctype html><title>s</title>`)
		case "/big":
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("Cache-Control", "max-age=60")
			w.Header().Set("X-Time", fmt.Sprint(time.Now().UnixNano()))
			for i := range 40 {
				w.Write(bytes.Repeat([]byte{byte('a' + i%26)}, 50000))
				if i%10 == 0 {
					w.(http.Flusher).Flush()
					time.Sleep(5 * time.Millisecond)
				}
			}
		default:
			w.Header().Set("Content-Type", "text/plain")
			if r.URL.Path == "/cut" {
				w.Header().Set("Content-Length", "100")
			}
			w.(http.Flusher).Flush()
			for {
				select {
				case s := <-next:
					if s == "" {
						return
					}
					io.WriteString(w, s)
					w.(http.Flusher).Flush()
				case <-r.Context().Done():
					gone <- true
					return
				}
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv, next, gone
}

func openStream(t *testing.T, opts Options, url string) *Page {
	t.Helper()
	b := New(opts)
	t.Cleanup(func() { b.Close() })
	p := b.NewPage()
	if err := p.Navigate(t.Context(), url); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestKeepaliveBodyQuota(t *testing.T) {
	srv, _, gone := newStreamSite(t)
	p := openStream(t, Options{}, srv.URL)
	got := evalAsync(t, p, `
		const post = body => ({keepalive:true, method:"POST", body});
		const controller = new AbortController();
		const first = fetch("/stream", {...post("x".repeat(65536)), signal:controller.signal});
		const full = navigator.sendBeacon("/", "1");
		const over = await fetch("/", post("1")).then(()=>"sent", e=>e.name);
		await first;
		controller.abort();
		const free = navigator.sendBeacon("/", "2");
		const shared = await fetch("/", post("x".repeat(65536))).then(()=>"sent", e=>e.name);
		const out = [full, over, free, shared]; out.join()`)
	if got != "false,TypeError,true,TypeError" {
		t.Errorf("keepalive budget = %s", got)
	}
	select {
	case <-gone:
	case <-time.After(3 * time.Second):
		t.Error("aborting keepalive did not close the stream")
	}
}

func TestCrossFrameRequest(t *testing.T) {
	_, p := newTestPage(t)
	loadHTML(t, p, `<iframe></iframe>`)
	got := evalAsync(t, p, `
		const child = frames[0];
		const fields = new FormData();
		fields.append("label", "value");
		const controller = new AbortController();
		const request = new child.Request("https://shop.test/", {
			method: "POST", body: fields, keepalive: true, signal: controller.signal
		});
		const content = await request.text();
		controller.abort("stop");
		const out = [request.headers.get("content-type").startsWith("multipart/form-data; boundary="),
			content.includes('name="label"\r\n\r\nvalue'), request.signal.aborted, request.signal.reason]; out.join()`)
	if got != "true,true,true,stop" {
		t.Errorf("cross-frame form and signal = %s", got)
	}
}

func TestKeepaliveAfterNavigation(t *testing.T) {
	started, release, closed := make(chan string, 2), make(chan struct{}), make(chan string, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			io.WriteString(w, "<!doctype html><body>")
			return
		}
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			return
		}
		started <- r.URL.Path
		select {
		case <-release:
			w.(http.Flusher).Flush()
		case <-r.Context().Done():
		case <-t.Context().Done():
			return
		}
		select {
		case <-r.Context().Done():
			closed <- r.URL.Path
		case <-t.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	p := openStream(t, Options{}, srv.URL)
	wait := func(ch chan string) string {
		t.Helper()
		select {
		case path := <-ch:
			return path
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for request")
			return ""
		}
	}
	eval(t, p, `fetch("/normal"); fetch("/keep", {method:"POST", body:"data", keepalive:true}); 0`)
	wait(started)
	wait(started)
	if err := p.Navigate(t.Context(), srv.URL); err != nil {
		t.Fatal(err)
	}
	if path := wait(closed); path != "/normal" {
		t.Errorf("first request canceled = %s", path)
	}
	close(release)
	if path := wait(closed); path != "/keep" {
		t.Errorf("second request canceled = %s", path)
	}
}

// fetch() resolves with the response's head, and its body is read as it
// arrives.
func TestFetchStream(t *testing.T) {
	srv, next, gone := newStreamSite(t)
	p := openStream(t, Options{}, srv.URL+"/")
	step := func(src, want string) {
		t.Helper()
		if got := await(t, p, src); got != want {
			t.Errorf("%s = %q, want %q", src, got, want)
		}
	}
	const read = `rd.read().then(({value, done}) => done + ' ' + (value ? new TextDecoder().decode(value) : ''))`
	step(`fetch('/stream').then((r) => { globalThis.res = r; globalThis.copy = r.clone(); return r.status + ' ' + r.bodyUsed; })`, "200 false")
	next <- "one"
	step(`globalThis.rd = res.body.getReader(), `+read, "false one")
	next <- "two"
	step(read, "false two")
	eval(t, p, `globalThis.text = copy.text(), globalThis.copy2 = copy.bodyUsed`)
	next <- "three"
	step(read, "false three")
	next <- ""
	step(read, "true ")
	step(`text.then((x) => x + ' ' + copy2)`, "onetwothree true")

	// A body nobody wants ends the request.
	step(`fetch('/stream').then((r) => r.body.cancel()).then(() => 'canceled')`, "canceled")
	left := func(what string) {
		t.Helper()
		select {
		case <-gone:
		case <-time.After(5 * time.Second):
			t.Errorf("%s: the request goes on", what)
		}
	}
	left("cancel")

	// Nor does it survive its signal, which errors the body.
	step(`globalThis.ac = new AbortController(), fetch('/stream', {signal: ac.signal}).then((r) => { globalThis.res = r; return r.ok; })`, "true")
	next <- "part"
	step(`setTimeout(() => ac.abort(), 20), res.text().catch((e) => e.name)`, "AbortError")
	left("abort")

	// One that breaks off is an error for its reader only.
	step(`fetch('/cut').then((r) => { globalThis.res = r; return r.status; })`, "200")
	next <- "part"
	next <- ""
	step(`res.text().catch((e) => e.name + ': ' + e.message)`, "TypeError: network error")
}

func TestXHRDocumentTypeFromFrame(t *testing.T) {
	site := siteFunc(func(r *http.Request) *http.Response {
		if r.URL.Path == "/echo" {
			return siteResponse(r, 200, "text/plain", []byte(r.Header.Get("Content-Type")))
		}
		return siteResponse(r, 200, "text/html", []byte(`<!doctype html><iframe srcdoc="<p>ok"></iframe>`))
	})
	p := openStream(t, Options{Transport: site}, "https://shop.test/")
	got := eval(t, p, `(() => {
		const frame = document.querySelector("iframe").contentWindow;
		function send(body, type) {
			const req = new XMLHttpRequest();
			req.open("POST", "/echo", false);
			if (type) req.setRequestHeader("Content-Type", type);
			req.send(body);
			return req.responseText;
		}
		return [
			send(frame.document),
			send(new frame.DOMParser().parseFromString("<xml/>", "application/xml")),
			send(new frame.URLSearchParams("a=b"), "text/plain;charset=latin1")
		].join();
	})()`)
	if got != "text/html;charset=UTF-8,application/xml;charset=UTF-8,text/plain;charset=UTF-8" {
		t.Fatal(got)
	}
}

// XMLHttpRequest reports a response as it arrives.
func TestXHRStream(t *testing.T) {
	srv, next, _ := newStreamSite(t)
	p := openStream(t, Options{}, srv.URL+"/")
	eval(t, p, `globalThis.log = []; globalThis.x = new XMLHttpRequest();
		x.onreadystatechange = () => log.push(x.readyState + ':' + x.responseText);
		x.onload = (e) => log.push('load ' + e.loaded); x.onerror = () => log.push('error');
		x.open('GET', '/stream'); x.send(); 0`)
	until := func(want string) {
		t.Helper()
		got := ""
		for range 250 {
			if got = eval(t, p, `log.join()`); got == want {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("log = %q, want %q", got, want)
	}
	until("1:,2:")
	next <- "one"
	until("1:,2:,3:one")
	next <- "two"
	until("1:,2:,3:one,3:onetwo")
	next <- ""
	until("1:,2:,3:one,3:onetwo,4:onetwo,load 6")

	eval(t, p, `log = []; x.onreadystatechange = null; x.open('GET', '/cut'); x.send(); 0`)
	next <- "part"
	next <- ""
	until("error")
}

// A large response is complete, however it arrives, and is stored in the
// HTTP cache at its end. Listeners of page events get its body too.
func TestFetchStreamLarge(t *testing.T) {
	srv, _, _ := newStreamSite(t)
	p := openStream(t, Options{Cache: MemoryCache()}, srv.URL+"/")
	sizes := make(chan string, 10)
	defer p.Subscribe(func(ev Event) {
		if ev, ok := ev.(RequestFinishedEvent); ok {
			sizes <- fmt.Sprint(ev.Size, " ", len(ev.Body))
		}
	})()
	const get = `fetch('/big').then(async (r) => { const t = await r.text(); let ok = t.length === 2000000;
		for (let i = 0; i < 40; i++) ok = ok && t.slice(i * 50000, (i + 1) * 50000) === String.fromCharCode(97 + i % 26).repeat(50000);
		return ok + ' ' + r.headers.get('x-time'); })`
	first := await(t, p, get)
	if !strings.HasPrefix(first, "true ") {
		t.Fatalf("got %q", first)
	}
	if got := await(t, p, get); got != first {
		t.Errorf("again: %q, want %q from the cache", got, first)
	}
	for range 2 {
		if got := <-sizes; got != "2000000 2000000" {
			t.Errorf("event: %s", got)
		}
	}
}

func BenchmarkCachedFetchStream(b *testing.B) {
	data := make([]byte, 2<<20)
	b.ReportAllocs()
	for b.Loop() {
		s := &responseStream{arrived: func() {}, ready: func() {}}
		if err := s.read(&resourceResponse{}, newBufferedBody(data)); err != nil {
			b.Fatal(err)
		}
		if head, rest := s.rest(); head == nil || len(rest) != len(data) {
			b.Fatal("incomplete response")
		}
	}
}

func TestReportedStreamLimit(t *testing.T) {
	data := make([]byte, maxReportedBody+1)
	for _, body := range []io.Reader{newBufferedBody(data), bytes.NewReader(data)} {
		s := &responseStream{arrived: func() {}, ready: func() {}}
		if err := s.read(&resourceResponse{}, body); err != nil {
			t.Fatal(err)
		}
		head, rest := s.rest()
		if head == nil || s.size != len(data) || len(rest) != len(data) || s.whole != nil {
			t.Errorf("%T: received %d, retained %d for listeners", body, len(rest), len(s.whole))
		}
	}
}
