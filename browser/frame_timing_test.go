package browser

import (
	"io"
	"net/http"
	"strings"
	"testing"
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
