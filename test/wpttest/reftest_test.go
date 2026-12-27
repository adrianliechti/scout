package main

import (
	"fmt"
	"image"
	"image/color"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReferenceManifest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "MANIFEST.json")
	const manifest = `{"version":9,"items":{"reftest":{"css":{"a.html":["hash",
	 [null,[["/css/b.html","=="],["/css/c.html","!="]],{"timeout":"long",
	  "fuzzy":[[null,[[0,2],[0,30]]],[["/css/a.html","/css/b.html","=="],[[0,1],[0,4]]]]}]]}}}}`
	if err := os.WriteFile(path, []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := loadManifest(path, false, true)
	if err != nil || len(got) != 1 || got[0].url != "/css/a.html" || !got[0].long {
		t.Fatalf("%+v, %v", got, err)
	}
	r := got[0].refs
	if len(r.links) != 2 || r.tolerance(got[0].url, r.links[0]) != (limits{{0, 1}, {0, 4}}) ||
		r.tolerance(got[0].url, r.links[1]) != (limits{{0, 2}, {0, 30}}) {
		t.Fatalf("bad fuzzy references: %+v", r)
	}
	a, b := image.NewRGBA(image.Rect(0, 0, 3, 3)), image.NewRGBA(image.Rect(0, 0, 3, 3))
	a.SetRGBA(1, 1, color.RGBA{R: 2, A: 255})
	if ok, _ := compareReference(a, b, r.tolerance(got[0].url, r.links[0])); ok {
		t.Error("allowed an out of range channel")
	}
	if ok, _ := compareReference(a, b, r.tolerance(got[0].url, r.links[1])); !ok {
		t.Error("rejected an in-range channel")
	}
}

func TestReferenceResults(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/test":
			fmt.Fprint(w, `<!doctype html><html class="reftest-wait"><style>html { background: red }</style>
			<script>document.addEventListener("TestRendered", () => requestAnimationFrame(() => {
				document.documentElement.style.background = "green";
				document.documentElement.classList.remove("reftest-wait");
			}));</script>`)
		case "/green", "/red":
			fmt.Fprintf(w, `<!doctype html><style>html{background:%s}</style>`, strings.TrimPrefix(r.URL.Path, "/"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	for _, tc := range []struct {
		links [][2]string
		want  string
	}{
		{[][2]string{{"red", "=="}, {"green", "=="}, {"red", "!="}}, "PASS"},
		{[][2]string{{"red", "!="}}, "PASS"},
		{[][2]string{{"red", "=="}}, "FAIL"},
		{[][2]string{{"green", "=="}, {"green", "!="}}, "FAIL"},
		{[][2]string{{"missing", "!="}}, "ERROR"},
	} {
		result := runReference(testCase{url: "/test", refs: &referenceSet{links: tc.links}}, srv.URL+"/test", 3*time.Second, http.DefaultTransport)
		if result.Status != tc.want {
			t.Errorf("%v: got %s, want %s", tc.links, result.Status, tc.want)
			if result.Message != nil {
				t.Log(*result.Message)
			}
		}
	}
}
