//go:build !js

package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/engine"
)

// Exercise the web page with the desktop app's shared address bar. A small
// worker answers as the engine would, without building Scout for WASM.
func TestWebAddressBar(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("/", http.FileServer(http.Dir("web")))
	shared := http.FileServer(http.Dir("../desktop/web"))
	for _, name := range []string{"omnibar.js", "omnibar.css"} {
		mux.Handle("/"+name, shared)
	}
	mux.HandleFunc("/page.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		io.WriteString(w, engine.PageJS)
	})
	mux.HandleFunc("/scout.wasm", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/wasm")
		w.Write([]byte("\x00asm\x01\x00\x00\x00")) // an empty module
	})
	mux.HandleFunc("/worker.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		io.WriteString(w, `
			const send = (Type, Data) => postMessage(JSON.stringify({ Type, Data }));
			onmessage = e => {
				if (e.data instanceof WebAssembly.Module) return send('ready', { Search: 'Example' });
				const { Type, Seq, Text } = JSON.parse(e.data);
				if (Type === 'suggest') send('suggestions', {
					Seq, Search: true, Pages: [{ URL: 'https://guide.example/intro', Title: 'Guide' }]
				});
				if (Type === 'navigate') send('location', { URL: Text, Title: 'Guide' });
			};`)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	b := browser.New(browser.Options{})
	defer b.Close()
	p := b.NewPage()
	p.SetViewport(900, 600)
	if err := p.Navigate(t.Context(), server.URL); err != nil {
		t.Fatal(err)
	}
	eval := func(script string) (out string) {
		t.Helper()
		if err := p.Do(func(c *browser.Context) {
			v, err := c.Evaluate(script)
			if err != nil {
				t.Errorf("%s: %v", script, err)
			}
			out = v.String()
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	wait := func(expr, want string) {
		t.Helper()
		var got string
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if got = eval(expr); got == want {
				return
			}
		}
		t.Fatalf("%s = %q, want %q (status: %s)", expr, got, want, eval("document.getElementById('status').textContent"))
	}
	eval(`const field = document.getElementById('address'); 0`)
	wait("field.placeholder", "Search Example or enter an address")
	eval(`field.focus(); field.value = 'gui'; field.dispatchEvent(new Event('input')); 0`)
	wait(`document.querySelector('#suggestions [data-search]')?.textContent`, "Search Example")
	wait(`document.querySelector('#completion:not([hidden]) span:last-child')?.textContent`, "de.example/intro")
	eval(`field.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab' })); field.form.requestSubmit(); 0`)
	wait("document.title", "Guide – Scout")
	wait("field.value", "https://guide.example/intro")
}
