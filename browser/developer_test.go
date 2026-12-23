package browser

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
)

func TestDeveloperLocalFiles(t *testing.T) {
	dir := t.TempDir()
	fileURL := func(name, data string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		path = filepath.ToSlash(path)
		if runtime.GOOS == "windows" {
			path = "/" + path
		}
		return (&url.URL{Scheme: "file", Path: path}).String()
	}
	doc := fileURL("my page.html", `<!doctype html><title>Local</title><script src="app.js"></script>`)
	fileURL("app.js", `document.title += " JS"`)
	other := fileURL("example.txt", "local content")
	dev := new(DeveloperSettings)
	b := New(Options{Developer: dev})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(t.Context(), doc); err == nil {
		t.Fatal("local page allowed by default")
	}
	dev.AllowLocalFiles.Store(true)
	if err := p.Navigate(t.Context(), doc); err != nil || p.Title() != "Local JS" {
		t.Fatalf("loading local page: %q, %v", p.Title(), err)
	}
	read := fmt.Sprintf("fetch(%q).then(r=>r.text(),()=> 'denied')", other)
	if got := await(t, p, read); got != "local content" {
		t.Fatalf("file-to-file fetch: %s", got)
	}
	dev.AllowLocalFiles.Store(false)
	if got := await(t, p, read); got != "denied" {
		t.Errorf("file access after disabling: %s", got)
	}
	dev.AllowLocalFiles.Store(true)
	dev.DisableCORS.Store(true)
	httpPage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "<!doctype html>network") }))
	defer httpPage.Close()
	if err := p.Navigate(t.Context(), httpPage.URL); err != nil {
		t.Fatal(err)
	}
	if got := await(t, p, read); got != "denied" {
		t.Errorf("network page read a local file: %q", got)
	}
	if _, err := p.doRequest(t.Context(), resourceRequest{typ: "Document", url: mustParse(other), dest: "iframe", initiator: mustParse(httpPage.URL)}); err == nil {
		t.Error("network page embedded local file")
	}
	var opened atomic.Int32
	p.Subscribe(func(e Event) {
		if _, ok := e.(WindowOpenEvent); ok {
			opened.Add(1)
		}
	})
	if got := eval(t, p, fmt.Sprintf("window.open(%q) === null", other)); got != "true" || opened.Load() != 0 {
		t.Error("network page passed a local path to the desktop as a new tab")
	}
	if _, ok := localFilePath(mustParse("file://server/share/file.txt")); ok {
		t.Error("remote file host accepted")
	}
}

func TestDeveloperCrossOrigin(t *testing.T) {
	dev := new(DeveloperSettings)
	var preflights atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "OPTIONS" {
			preflights.Add(1)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/data", http.StatusTemporaryRedirect)
			return
		}
		w.Header().Set("X-Example", "result")
		w.Header().Set("Set-Cookie", "private=value")
		io.WriteString(w, "data")
	}))
	defer api.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "<!doctype html>page") }))
	defer server.Close()
	b := New(Options{Developer: dev})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(t.Context(), server.URL); err != nil {
		t.Fatal(err)
	}
	fetch := fmt.Sprintf(`fetch(%q,{method:"PUT",headers:{"X-Test":"yes"}}).then(async r=>[await r.text(),r.headers.get("X-Example"),r.headers.get("Set-Cookie")].join(),()=> "denied")`, api.URL+"/redirect")
	xhr := fmt.Sprintf(`new Promise(resolve=>{let req=new XMLHttpRequest(); req.open('GET',%q);req.onload=()=>resolve(req.responseText);req.onerror=()=>resolve("denied");req.send()})`, api.URL)
	for _, enabled := range []bool{false, true, false} {
		dev.DisableCORS.Store(enabled)
		wantFetch, wantXHR := "denied", "denied"
		if enabled {
			wantFetch, wantXHR = "data,result,", "data"
		}
		if got := await(t, p, fetch); got != wantFetch {
			t.Errorf("CORS disabled=%v fetch: %q, want %q", enabled, got, wantFetch)
		}
		if got := await(t, p, xhr); got != wantXHR {
			t.Errorf("CORS disabled=%v XHR: %q, want %q", enabled, got, wantXHR)
		}
		if got := await(t, p, fmt.Sprintf(`fetch(%q,{mode:"no-cors"}).then(r=>r.type)`, api.URL)); got != "opaque" {
			t.Errorf("no-cors fetch: %s", got)
		}
	}
	if n := preflights.Load(); n != 2 {
		t.Errorf("got %d preflights, want 2", n)
	}
}

func TestFileDocumentGrant(t *testing.T) {
	const doc = "file:///tmp/selected.html"
	b := New(Options{AllowFileDocument: func(raw string) bool { return raw == doc }})
	defer b.Close()
	r := resourceRequest{typ: "Document", dest: "document", userNav: true, url: mustParse(doc)}
	if !b.localFileAllowed(&r) {
		t.Fatal("a user navigation to a granted document was blocked")
	}
	for _, denied := range []resourceRequest{
		{typ: "Document", dest: "document", userNav: true, url: mustParse("file:///tmp/other.html")},
		{typ: "Document", dest: "iframe", userNav: true, url: r.url},
		{typ: "Document", dest: "document", url: r.url},
		{typ: "Document", dest: "document", userNav: true, url: r.url, initiator: r.url},
		{typ: "Document", dest: "document", userNav: true, url: r.url, initiator: mustParse("https://example.org")},
		{typ: "Fetch", url: r.url},
		{typ: "Script", url: r.url},
	} {
		if b.localFileAllowed(&denied) {
			t.Errorf("file document grant leaked to %+v", denied)
		}
	}
}
