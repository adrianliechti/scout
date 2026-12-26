package browser

import (
	"context"
	"fmt"
	"image/color"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestIntegrityMetadata(t *testing.T) {
	body := []byte("\xef\xbb\xbf\x00\xff")
	h := "sha256-" + hashOf("sha256", body)
	g := "sha512-" + hashOf("sha512", body)
	for _, tc := range []struct {
		meta         string
		opaque, want bool
	}{
		{"", true, true},
		{"unknown-bad", false, true},
		{h + "?foo", false, true},
		{h, true, false},
		{h + " sha512-bad", false, false},
		{"sha512-bad " + g + " " + h, false, true},
		{"sha256-" + hashOf("sha256", body[3:]), false, false},
	} {
		if got := checkIntegrity(tc.meta, nil, body, tc.opaque) == nil; got != tc.want {
			t.Errorf("metadata %q, opaque %t: got %t", tc.meta, tc.opaque, got)
		}
	}
	if !integrityCompatible(h+" "+g, g+" "+h+"?foo") || !integrityCompatible(h, "") ||
		integrityCompatible("", h) || integrityCompatible(h, g) || integrityCompatible(h+" "+g, h) {
		t.Error("wrong integrity comparison for preload")
	}
}

func TestIntegrityPreload(t *testing.T) {
	const script = "window.runs++"
	const style = "body { color: blue }"
	image := solidPNG(t, color.RGBA{A: 255})
	var mu sync.Mutex
	counts := map[string]int{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		counts[r.URL.Path]++
		mu.Unlock()
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprintf(w, `<!doctype html><script>window.runs=0;window.failed=[]</script>
<link rel=preload as=script href=a integrity="sha256-%s?foo">
<link rel=preload as=script href=b integrity=sha256-bad>
<link rel=preload as=style href=c integrity=sha256-bad>
<link rel=preload as=style href=d integrity=sha256-bad>
<link rel=preload as=image href=e integrity=sha256-bad>
<script src=a integrity="sha256-%[1]s"></script>
<script src=b onerror="failed.push('b')"></script>
<link rel=stylesheet href=c onerror="failed.push('c')">
<link rel=stylesheet href=d integrity="sha384-%[2]s">
<body><img src=e onerror="failed.push('e')">`, hashOf("sha256", []byte(script)), hashOf("sha384", []byte(style)))
		case "/a", "/b":
			w.Header().Set("Content-Type", "text/javascript")
			fmt.Fprint(w, script)
		case "/c", "/d":
			w.Header().Set("Content-Type", "text/css")
			fmt.Fprint(w, style)
		case "/e":
			w.Header().Set("Content-Type", "image/png")
			w.Write(image)
		default:
			http.NotFound(w, r)
		}
	}))
	defer s.Close()
	b := New(Options{LoadImages: true})
	defer b.Close()
	p := b.NewPage()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, s.URL); err != nil {
		t.Fatal(err)
	}
	waitEval(t, p, "[runs,failed.sort().join(''),getComputedStyle(document.body).color].join('|')", "1|bce|rgb(0, 0, 255)")
	// (nothing on the page waits for the preload of d that it can't use)
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		mu.Lock()
		d := counts["/d"]
		mu.Unlock()
		if d == 2 {
			break
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for path, want := range map[string]int{"/a": 1, "/b": 1, "/c": 1, "/d": 2, "/e": 1} {
		if got := counts[path]; got != want {
			t.Errorf("%s requested %d times, want %d", path, got, want)
		}
	}
}

func TestIntegrityBufferedFetch(t *testing.T) {
	site := &policySite{pages: map[string]string{
		"page.test/":        "\n\n<!doctype html>",
		"other.test/data":   "\n\nhello",
		"page.test/blocked": "Content-Security-Policy: connect-src 'none'\n\n<!doctype html>",
	}}
	p, _ := policyPage(t, site, Options{}, "https://page.test/")
	digest := "sha256-" + hashOf("sha256", []byte("hello"))
	got := evalAsync(t, p, fmt.Sprintf(`
		const url = URL.createObjectURL(new Blob(["hello"], {type:"text/plain"}));
		const integrity = %q;
		const read = (u, init) => fetch(u,init).then(r => r.text(), e => e.name);
		const ok = await fetch(url, {integrity});
		const buffer = new Uint8Array(await ok.arrayBuffer());
		buffer[0] = 0;
		const same = await read(url, {integrity});
		const wrong = await read(url, {integrity:"sha256-AAAA"});
		const opaque = await read("https://other.test/data", {mode:"no-cors", integrity});
		const post = await read(url, {method:"POST"});
		const oversize = await read("/", {method:"POST", keepalive:true, body:"x".repeat(65537), integrity});
		const held = read(url, {integrity});
		URL.revokeObjectURL(url);
		const revoked = await read(url, {integrity});
		const out = [ok.headers.get("content-length"), same, wrong, opaque, post, oversize, await held, revoked]; out.join()`, digest))
	if got != "5,hello,TypeError,TypeError,TypeError,TypeError,hello,TypeError" {
		t.Errorf("integrity, opacity, upload size and revocation = %s", got)
	}
	site.mu.Lock()
	if len(site.sent) != 0 {
		t.Errorf("oversize keepalive request reached the server")
	}
	site.mu.Unlock()
	policyLoad(t, p, "https://page.test/blocked")
	got = evalAsync(t, p, `
		const url = URL.createObjectURL(new Blob(["secret"]));
		const f = fetch(url).then(()=>"sent",e=>e.name);
		const xhr = new XMLHttpRequest();
		xhr.open("GET",url,false);
		let x = "sent";
		try {xhr.send()} catch (e) {x=e.name}
		const out = [x,await f]; out.join()`)
	if got != "NetworkError,TypeError" {
		t.Errorf("blob request escaped connect-src restriction = %s", got)
	}
}
