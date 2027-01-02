package browser

import (
	"context"
	"image/color"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestObjectImageTiming(t *testing.T) {
	const page = `<style>body{margin:0}object,embed{display:block}</style>
	<script>let events=[]; onload=()=>events.push("page")</script>
	<object data="/object" onload="events.push('object')"></object>
	<embed src="/embed" onload="events.push('embed')">`
	png := solidPNG(t, color.RGBA{R: 255, A: 255})
	var hits atomic.Int32
	site := downloadSite(func(r *http.Request) *http.Response {
		if r.URL.Path == "/" {
			return siteResponse(r, 200, "text/html", []byte(page))
		}
		if dest := r.Header.Get("Sec-Fetch-Dest"); "/"+dest != r.URL.Path {
			t.Errorf("%s fetched as %q", r.URL.Path, dest)
		}
		hits.Add(1)
		return siteResponse(r, 200, "image/png", png)
	})
	b := New(Options{Transport: site, LoadImages: true})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(t.Context(), "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	expect(t, p, `[...events.slice(0,2).sort(),events[2]].join()`, "embed,object,page")
	expect(t, p, `performance.getEntriesByType("resource").map(e=>e.initiatorType).sort().join()`, "embed,object")
	expect(t, p, `Array.from(document.querySelectorAll("object,embed"), n=>n.offsetWidth+"x"+n.offsetHeight).join()`, "8x8,8x8")
	im, err := p.ScreenshotImage(t.Context(), ScreenshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, y := range []int{4, 12} {
		if got := im.RGBAAt(4, y); got != (color.RGBA{R: 255, A: 255}) {
			t.Errorf("pixel at 4,%d = %v", y, got)
		}
	}
	if n := hits.Load(); n != 2 {
		t.Errorf("got %d image requests, want 2", n)
	}
}

func TestObjectImageRemoval(t *testing.T) {
	const page = `<script>let events=[]; onload=()=>events.push("page")</script>
	<div id="wrap"><object data="/slow" onload="events.push('load')" onerror="events.push('error')"></object></div>
	<script>wrap.remove()</script>`
	png := solidPNG(t, color.RGBA{B: 255, A: 255})
	release := make(chan struct{})
	site := downloadSite(func(r *http.Request) *http.Response {
		if r.URL.Path == "/" {
			return siteResponse(r, 200, "text/html", []byte(page))
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
		return siteResponse(r, 200, "image/png", png)
	})
	b := New(Options{Transport: site, LoadImages: true})
	defer b.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	p := b.NewPage()
	err := p.Navigate(ctx, "https://a.test/")
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	if err = p.WaitIdle(ctx, 10*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	expect(t, p, `events.join()`, "page")
}

func TestObjectImageCSP(t *testing.T) {
	s := &policySite{pages: map[string]string{
		"a.test/": "Content-Security-Policy: object-src 'none'\n\n" + `<img src="/allowed">
		<object data="/blocked"></object><embed src="/blocked">`,
		"a.test/allowed": "Content-Type: image/png\n\n" + string(solidPNG(t, color.RGBA{G: 255, A: 255})),
	}}
	p, _ := policyPage(t, s, Options{LoadImages: true}, "https://a.test/")
	if _, err := p.ScreenshotImage(t.Context(), ScreenshotOptions{}); err != nil {
		t.Fatal(err)
	}
	if s.saw("https://a.test/blocked") || !s.saw("https://a.test/allowed") {
		t.Error("object-src should block object and embed, and allow img")
	}
}

// A policy installed after an object loaded still applies to a new
// object at the same URL, even though img-src hasn't changed.
func TestObjectImagePolicyChange(t *testing.T) {
	const page = `<script>let events=[]</script>
	<object data="/picture" onload="events.push('first')"></object>`
	s := &policySite{pages: map[string]string{
		"a.test/":        "\n\n" + page,
		"a.test/picture": "Content-Type: image/png\n\n" + string(solidPNG(t, color.RGBA{R: 255, A: 255})),
	}}
	p, _ := policyPage(t, s, Options{LoadImages: true}, "https://a.test/")
	expect(t, p, `events.join()`, "first")
	eval(t, p, `
		let meta=document.createElement("meta");
		meta.httpEquiv="Content-Security-Policy";
		meta.content="object-src 'none'";
		document.head.append(meta);
		let next=document.createElement("object");
		next.data="/picture";
		next.onload=()=>events.push("loaded");
		next.onerror=()=>events.push("blocked");
		document.body.append(next);
	`)
	waitEval(t, p, `events.join()`, "first,blocked")
}
