package browser

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// TestSameOriginCredentials follows a request in credentials mode
// "same-origin" (fetch's default, and an anonymous image's) from its own
// origin to another and back: the cookies of the first request are the last
// it has.
func TestSameOriginCredentials(t *testing.T) {
	var mu sync.Mutex
	got := map[string][]string{}
	var here, there string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", "*")
		if r.URL.Path == "/" {
			h.Set("Set-Cookie", "who="+strings.Split(r.Host, ":")[0])
			h.Set("Content-Type", "text/html")
			return
		}
		name, _, _ := strings.Cut(r.URL.Path[1:], "/")
		mu.Lock()
		got[name] = append(got[name], r.Header.Get("Cookie"))
		n := len(got[name])
		mu.Unlock()
		switch n {
		case 1:
			http.Redirect(w, r, there+"/"+name+"/2", http.StatusFound)
		case 2:
			http.Redirect(w, r, here+"/"+name+"/3", http.StatusFound)
		default:
			h.Set("Content-Type", "image/svg+xml")
			_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="1" height="1"/>`))
		}
	}))
	t.Cleanup(srv.Close)
	here, there = srv.URL, strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)
	b := New(Options{LoadImages: true})
	t.Cleanup(b.Close)
	p := b.NewPage()
	for _, u := range []string{there, here} { // (each sets its cookie)
		if err := p.Navigate(t.Context(), u+"/"); err != nil {
			t.Fatal(err)
		}
	}
	said := evalAsync(t, p, `const image = (cors) => new Promise((done) => { const i = new Image(); i.crossOrigin = cors; i.onload = () => done('ok'); i.onerror = () => done('error'); i.src = '/image'; }); const all = [await fetch('/fetch').then((r) => r.type), await image('anonymous')]; all.join()`)
	if want := "cors,ok"; said != want {
		t.Errorf("got %s, want %s", said, want)
	}
	for name, want := range map[string]string{"fetch": "who=127.0.0.1||", "image": "who=127.0.0.1||"} {
		if s := strings.Join(got[name], "|"); s != want {
			t.Errorf("%s: cookies %q, want %q", name, s, want)
		}
	}
}
