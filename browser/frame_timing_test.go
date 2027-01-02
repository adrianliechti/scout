package browser

import (
	"io"
	"net/http"
	"net/http/httptrace"
	"strings"
	"testing"
	"time"
)

func TestFrameDownloadTiming(t *testing.T) {
	site := downloadSite(func(r *http.Request) *http.Response {
		res := &http.Response{Header: http.Header{"Content-Type": {"text/html"}}}
		body := ""
		switch r.URL.Path {
		case "/":
			body = `<!doctype html><script>
				let loads = [];
				onload = () => loads.push("parent");
			</script>
			<iframe src="/attachment" onload="loads.push('attachment')"></iframe>
			<iframe src="/binary" onload="loads.push('binary')"></iframe>
			<iframe src="/unhandled" onload="loads.push('unhandled')"></iframe>
			<iframe src="/204" onload="loads.push('204')"></iframe>
			<iframe src="/205" onload="loads.push('205')"></iframe>
			<iframe src="/empty" onload="loads.push('empty')"></iframe>`
		case "/attachment":
			res.Header.Set("Content-Disposition", "attachment")
		case "/binary":
			res.Header.Set("Content-Type", "application/octet-stream")
			body = "binary data"
		case "/unhandled":
			res.Header.Set("Content-Type", "application/x-unknown")
		case "/204":
			res.StatusCode = http.StatusNoContent
		case "/205":
			res.StatusCode = http.StatusResetContent
		}
		res.Body = io.NopCloser(strings.NewReader(body))
		return res
	})
	b := New(Options{Transport: site})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(t.Context(), "https://example.org/"); err != nil {
		t.Fatal(err)
	}
	expect(t, p, "loads.join()", "empty,parent")
	expect(t, p, `Array.from(document.querySelectorAll("iframe"), f=>f.contentWindow.location.href).join()`, "about:blank,about:blank,about:blank,about:blank,about:blank,https://example.org/empty")
	expect(t, p, `performance.getEntriesByType("resource").filter(e=>e.initiatorType==="iframe").map(e=>e.responseStatus).sort().join()`, "200,204,205")
}

// A redirect through another origin can grant timing independently of
// response visibility, even when it returns to a same-origin URL.
func TestFrameTimingVisibility(t *testing.T) {
	const tao = "Timing-Allow-Origin: *\n"
	const back = "Location: https://a.test/last\n\n"
	s := &policySite{pages: map[string]string{
		"a.test/": "\n\n" + `<iframe src="/same"></iframe>
			<iframe src="https://b.test/child"></iframe>
			<iframe src="https://b.test/granted"></iframe>
			<iframe src="https://b.test/denied"></iframe>
			<iframe src="https://b.test/partial"></iframe>
			<iframe src="/there"></iframe>`,
		"a.test/same":    "\n\nhello",
		"b.test/child":   tao + "Access-Control-Allow-Origin: *\n\nhello",
		"b.test/granted": tao + back,
		"b.test/denied":  back,
		"b.test/partial": tao + "Location: https://a.test/same\n\n",
		"a.test/there":   "Location: https://b.test/denied\n\n",
		"a.test/last":    tao + "\nhello",
	}}
	p, _ := policyPage(t, s, Options{}, "https://a.test/")
	expect(t, p, `performance.getEntriesByType("resource").filter(e=>e.initiatorType==="iframe")
		.map(e=>[new URL(e.name).pathname,e.responseStatus,e.contentType,e.transferSize>0].join(":")).sort().join()`,
		"/child:0::true,/denied:0::false,/granted:0::true,/partial:0::false,/same:200:text/html:true,/there:0::false")
}

func TestResourceTimingVisibility(t *testing.T) {
	const page = `<img src="https://b.test/visible" crossorigin>
		<img src="https://b.test/opaque"><object data="https://b.test/object"></object>`
	s := &policySite{pages: map[string]string{
		"a.test/":        "\n\n" + page,
		"b.test/visible": "Access-Control-Allow-Origin: *\nContent-Type: image/png\n\nbytes",
		"b.test/opaque":  "Timing-Allow-Origin: *\nContent-Type: image/png\n\nbytes",
		"b.test/object":  "Timing-Allow-Origin: *\nContent-Type: image/png\n\nbytes",
	}}
	p, _ := policyPage(t, s, Options{LoadImages: true}, "https://a.test/")
	expect(t, p, `performance.getEntriesByType("resource").map(e=>[new URL(e.name).pathname,e.responseStatus,e.contentType,e.transferSize].join(":")).sort().join()`,
		"/object:0::305,/opaque:0::305,/visible:200:image/png:0")
}

// A first byte on the redirect is not the final response. Simulate
// Early Hints on the final hop and a transport that buffers the final
// headers. Separate the observations by several performance clock ticks.
func TestFrameTimingPhases(t *testing.T) {
	site := downloadSite(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/":
			return siteResponse(r, 200, "text/html", []byte(`<iframe src="/go"></iframe><iframe src="data:text/html,local"></iframe><img src="data:image/gif,none">`))
		case "/go":
			time.Sleep(2 * time.Millisecond)
			httptrace.ContextClientTrace(r.Context()).GotFirstResponseByte()
			return siteResponse(r, 302, "text/plain", nil, "Location", "/child")
		}
		trace := httptrace.ContextClientTrace(r.Context())
		time.Sleep(2 * time.Millisecond)
		trace.GotFirstResponseByte()
		if err := trace.Got1xxResponse(http.StatusEarlyHints, nil); err != nil {
			t.Error(err)
		}
		time.Sleep(2 * time.Millisecond)
		return siteResponse(r, 200, "text/html", []byte("done"))
	})
	b := New(Options{Transport: site, LoadImages: true})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(t.Context(), "https://a.test/"); err != nil {
		t.Fatal(err)
	}
	expect(t, p, `performance.getEntriesByType("resource").map(e=>e.name).join()`, "https://a.test/go")
	expect(t, p, `performance.getEntriesByName("https://a.test/go").every(e=>
		e.redirectStart===e.startTime && e.redirectEnd>e.redirectStart &&
		e.fetchStart>=e.redirectEnd && e.firstInterimResponseStart>e.fetchStart &&
		e.responseStart===e.firstInterimResponseStart &&
		e.finalResponseHeadersStart>e.responseStart && e.responseEnd>=e.finalResponseHeadersStart)`, "true")
}
