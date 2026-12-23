package browser

import (
	"context"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestAsChrome asks scout what testdata/compare/chrome.mjs asked Chrome:
// name.js evaluated in name.html gives the lines of name.txt, but for those
// in name.scout.txt, "number<tab>line" each, which are scout's.
// UPDATE_COMPARE=1 writes the latter.
func TestAsChrome(t *testing.T) {
	const dir = "testdata/compare/"
	files, err := filepath.Glob(dir + "*.html")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	site := http.NewServeMux()
	site.Handle("/", http.FileServer(http.Dir(dir)))
	for _, font := range []string{"/good.woff2", "/lazy.woff2"} { // font-faces.html's
		site.HandleFunc(font, func(w http.ResponseWriter, r *http.Request) {
			http.ServeFile(w, r, "../layout/font/testdata/woff/notoserif-latin.woff2")
		})
	}
	site.Handle("/ot/", http.StripPrefix("/ot/", http.FileServer(http.Dir("../layout/font/testdata/ot")))) // font-features.html's
	site.HandleFunc("/pixel", func(w http.ResponseWriter, r *http.Request) {                               // image-origins.html's
		q, h := r.URL.Query(), w.Header()
		if q.Has("cors") {
			h.Set("Access-Control-Allow-Origin", q.Get("cors"))
		}
		if q.Has("credentials") {
			h.Set("Access-Control-Allow-Credentials", "true")
		}
		if q.Has("to") {
			http.Redirect(w, r, q.Get("to"), http.StatusFound)
			return
		}
		h.Set("Content-Type", "image/png")
		_ = png.Encode(w, image.NewRGBA(image.Rect(0, 0, 1, 1)))
	})
	srv := httptest.NewServer(site)
	t.Cleanup(srv.Close)
	read := func(t *testing.T, file string) string {
		b, err := os.ReadFile(dir + file)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return strings.TrimSuffix(string(b), "\n")
	}
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".html")
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := New(Options{LoadFonts: strings.HasPrefix(name, "font-f"), LoadImages: strings.HasPrefix(name, "image-"), ScriptTimeout: time.Minute})
			t.Cleanup(b.Close)
			p := b.NewPage()
			p.SetViewport(1280, 720)
			p.SetDeviceScaleFactor(1)
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			if err := p.Navigate(ctx, srv.URL+"/"+name+".html"); err != nil {
				t.Fatal(err)
			}
			if v := eval(t, p, "Promise.resolve("+read(t, name+".js")+"\n).then(v => { window.result = v }, e => { window.result = 'failed: ' + e }); 0"); v != "0" {
				t.Fatal(v)
			}
			said := "undefined"
			for said == "undefined" && ctx.Err() == nil {
				if said = eval(t, p, "String(window.result)"); said == "undefined" {
					time.Sleep(5 * time.Millisecond)
				}
			}
			said = strings.ReplaceAll(said, srv.URL, "http://host")
			said = strings.ReplaceAll(said, strings.Replace(srv.URL, "127.0.0.1", "localhost", 1), "http://other")
			got := strings.Split(strings.TrimRight(said, "\n "), "\n")
			want := strings.Split(read(t, name+".txt"), "\n")
			if len(got) != len(want) {
				t.Fatalf("%d lines, Chrome says %d", len(got), len(want))
			}
			if os.Getenv("UPDATE_COMPARE") != "" {
				var own strings.Builder
				for i := range want {
					if got[i] != want[i] {
						fmt.Fprintf(&own, "%d\t%s\n", i+1, got[i])
					}
				}
				if out := dir + name + ".scout.txt"; own.Len() > 0 {
					err = os.WriteFile(out, []byte(own.String()), 0o644)
				} else if err = os.Remove(out); os.IsNotExist(err) {
					err = nil
				}
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			chrome := append([]string(nil), want...)
			for _, line := range strings.Split(read(t, name+".scout.txt"), "\n") {
				if n, own, ok := strings.Cut(line, "\t"); ok {
					i, _ := strconv.Atoi(n)
					want[i-1] = own
				}
			}
			for i, shown := 0, 0; i < len(want) && shown < 10; i++ {
				if got[i] != want[i] {
					t.Errorf("line %d:\n   got %s\n  want %s\nChrome %s", i+1, got[i], want[i], chrome[i])
					shown++
				}
			}
		})
	}
}
