package browser

import (
	"context"
	"errors"
	"image/color"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Keep the source readable. Like a PDF edited by hand this has a trailer
// but needs the reader to rebuild the cross-reference table.
const testPDF = `%PDF-1.4
1 0 obj
<< /Type /Catalog /Pages 2 0 R /OpenAction << /S /JavaScript /JS (alert) >> >>
endobj
2 0 obj
<< /Type /Pages /MediaBox [0 0 300 300] /Kids [3 0 R 4 0 R] /Count 2
   /Resources << /Font << /F1 << /Type /Font /Subtype /Type1 /BaseFont /Helvetica >> >> >> >>
endobj
3 0 obj
<< /Type /Page /Parent 2 0 R /Contents 5 0 R
   /Annots [<< /Subtype /Link /Rect [30 210 150 235] /Dest [4 0 R /Fit] >>
            << /Subtype /Link /Rect [30 150 180 175] /A << /S /URI /URI (https://example.org/) >> >>
            << /Subtype /Link /Rect [30 90 120 115] /A << /S /URI /URI (javascript:alert) >> >>
            << /Subtype /Link /Rect [30 40 120 55] /A << /S /URI /URI (file:///etc/passwd) >> >>] >>
endobj
4 0 obj
<< /Type /Page /Parent 2 0 R /Contents 6 0 R >>
endobj
5 0 obj
<< >>
stream
q 1 0 0 rg 15 255 270 30 re f Q
BT /F1 18 Tf 30 216 Td (Next page) Tj 0 -60 Td (Example) Tj
0 -60 Td (<script>bad</script>) Tj ET
endstream
endobj
6 0 obj
<< >>
stream
BT /F1 18 Tf 30 216 Td (Page two) Tj ET
q 120 0 0 120 90 90 cm BI /W 1 /H 1 /CS /RGB /BPC 8 /F /AHx ID 0080ff> EI Q
endstream
endobj
7 0 obj
<< /Title (Report <img src=x>) /Author (Scout) >>
endobj
trailer
<< /Root 1 0 R /Info 7 0 R /Size 8 >>
%%EOF`

func TestPDFNavigation(t *testing.T) {
	const u = "https://docs.test/view"
	b := New(Options{Transport: siteFunc(func(r *http.Request) *http.Response {
		if r.URL.String() != u {
			t.Errorf("unexpected request %v", r.URL)
		}
		return siteResponse(r, 200, "application/pdf; version=1.4", []byte(testPDF),
			"Content-Disposition", `inline; filename="report.pdf"`, "Content-Security-Policy", "default-src 'none'")
	})})
	defer b.Close()
	p := b.NewPage()
	p.SetViewport(600, 300)
	if err := p.Navigate(t.Context(), u); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{
		{`document.contentType`, "application/pdf"},
		{`document.title`, "Report <img src=x>"},
		{`document.querySelector('meta[name=author]').content`, "Scout"},
		{`document.querySelectorAll('script,img').length`, "0"},
		{`document.querySelectorAll('section').length`, "2"},
		{`document.body.textContent.includes('Next page') && document.body.textContent.includes('<script>bad</script>')`, "true"},
		{`Array.from(document.querySelectorAll('a')).map(a=>a.getAttribute('href')).join(' ')`, "#page=2 https://example.org/"},
		{`document.querySelector('a').textContent`, "Next page"},
		{`document.querySelector('section').offsetWidth`, "400"},
	})
	shot, err := p.ScreenshotImage(t.Context(), ScreenshotOptions{FullPage: true})
	if err != nil {
		t.Fatal(err)
	}
	if shot.Bounds().Dy() < 832 {
		t.Fatalf("expected two sheets, got %v", shot.Bounds())
	}
	for pt, want := range map[[2]int]color.RGBA{
		{110, 23}:  {255, 255, 255, 255},
		{180, 50}:  {255, 0, 0, 255},
		{300, 632}: {0, 128, 255, 255},
	} {
		if got := shot.RGBAAt(pt[0], pt[1]); got != want {
			t.Errorf("at %v: %v, want %v", pt, got, want)
		}
	}
	ink := 0
	for y := 100; y < 136; y++ {
		for x := 140; x < 268; x++ {
			if shot.RGBAAt(x, y).R < 100 {
				ink++
			}
		}
	}
	if ink < 50 {
		t.Errorf("missing text: %d ink pixels", ink)
	}
	if err := p.Navigate(t.Context(), u+"#page=2"); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `scrollY>400 && document.querySelector(':target').id==='page=2'`); got != "true" {
		t.Errorf("fragment did not scroll: %v", got)
	}
	p.SetViewport(250, 300)
	if got := eval(t, p, `let r=document.querySelector('section').getBoundingClientRect(); [r.width,r.height].join()`); got != "240,240" {
		t.Errorf("resized page: %v", got)
	}
}

func TestPDFMouseInteraction(t *testing.T) {
	_, p := newTestPage(t)
	p.SetViewport(600, 340)
	if err := p.SetPDF(t.Context(), []byte(testPDF)); err != nil {
		t.Fatal(err)
	}
	// The first sheet starts at (100, 16). Select a word in the last
	// line at its painted position, then follow the first annotation.
	m := &testMouse{t: t, p: p}
	click := func(x, y float64, n int) {
		m.event("mouseMoved", x, y, MouseInit{Button: -1})
		for i := 1; i <= n; i++ {
			m.event("mousePressed", x, y, MouseInit{Buttons: 1, ClickCount: i})
			m.event("mouseReleased", x, y, MouseInit{ClickCount: i})
		}
	}
	click(175, 280, 2)
	if got := eval(t, p, `String(getSelection())`); got != "script" {
		t.Errorf("selected text = %q", got)
	}
	click(175, 118, 1)
	if got := eval(t, p, `location.hash === '#page=2' && scrollY > 400`); got != "true" {
		t.Errorf("internal link click did not scroll to page two, URL = %q", p.URL())
	}
}

func TestPDFContentTypes(t *testing.T) {
	b := New(Options{Transport: siteFunc(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/page.pdf":
			return siteResponse(r, 200, "text/html", []byte("<title>HTML</title><iframe src='/frame'></iframe>"))
		case "/encrypted":
			return siteResponse(r, 200, "application/pdf", []byte(strings.Replace(testPDF, "/Size 8", "/Size 8 /Encrypt 9 0 R", 1)))
		case "/broken":
			return siteResponse(r, 200, "application/pdf", []byte("<script>bad</script>"), "Content-Disposition", "inline; filename=broken.pdf")
		case "/binary":
			return siteResponse(r, 200, "application/octet-stream", []byte(testPDF))
		case "/frame":
			return siteResponse(r, 200, "application/x-pdf", []byte(testPDF))
		case "/legacy":
			return siteResponse(r, 200, "text/pdf", []byte(testPDF))
		}
		return siteResponse(r, 200, "", []byte(testPDF))
	})})
	defer b.Close()
	p := b.NewPage()
	for _, tc := range []struct{ path, expr, want string }{
		{"/page.pdf", `document.title+' '+frames[0].document.contentType+' '+frames[0].document.querySelectorAll('section').length`, "HTML application/pdf 2"},
		{"/binary", `document.contentType`, "application/pdf"},
		{"/legacy", `document.contentType`, "application/pdf"},
		{"/sniff", `document.contentType`, "application/pdf"},
		{"/broken", `document.title+' '+document.querySelectorAll('script').length+' '+document.body.textContent.includes('open this PDF')`, "broken.pdf 0 true"},
		{"/encrypted", `document.body.textContent.includes('encrypted')`, "true"},
	} {
		if err := p.Navigate(t.Context(), "https://docs.test"+tc.path); err != nil {
			t.Fatal(err)
		}
		if got := eval(t, p, tc.expr); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.path, got, tc.want)
		}
	}
}

func TestPDFLocalFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "document.pdf")
	if err := os.WriteFile(path, []byte(testPDF), 0600); err != nil {
		t.Fatal(err)
	}
	b := New(Options{AllowFileURLs: true})
	defer b.Close()
	p := b.NewPage()
	p.SetViewport(600, 300)
	u := &url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(path), "/"), Fragment: "page=2"}
	if err := p.Navigate(t.Context(), u.String()); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `document.contentType+' '+document.querySelector('[data-page="2"]').textContent`); got != "application/pdf Page two" {
		t.Fatal(got)
	}
	if got := eval(t, p, `scrollY>400`); got != "true" {
		t.Fatal("opening a PDF at a page fragment did not scroll")
	}
}

func TestPDFFetchAndBlob(t *testing.T) {
	b := New(Options{Transport: siteFunc(func(r *http.Request) *http.Response {
		if r.URL.Path == "/" {
			return siteResponse(r, 200, "text/html", []byte(`<!doctype html><body>`))
		}
		return siteResponse(r, 200, "application/pdf", []byte(testPDF))
	})})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(t.Context(), "https://docs.test/"); err != nil {
		t.Fatal(err)
	}
	// Ordinary fetch exposes the original bytes. Only navigating the
	// iframe to the resulting object URL creates a viewer.
	got := evalAsync(t, p, `const pdf = await (await fetch('/report')).blob();
		const url = URL.createObjectURL(pdf), frame = document.createElement('iframe');
		frame.src = url;
		await new Promise(resolve => { frame.onload = resolve; document.body.appendChild(frame) });
		URL.revokeObjectURL(url);
		[(await pdf.text()).slice(0, 5), frame.contentDocument.contentType,
		 frame.contentDocument.querySelectorAll("section").length].join()`)
	if got != "%PDF-,application/pdf,2" {
		t.Fatalf("blob viewer = %q", got)
	}
}

func TestPDFAttachment(t *testing.T) {
	delivered := make(chan string, 1)
	b := New(Options{
		Transport: siteFunc(func(r *http.Request) *http.Response {
			return siteResponse(r, 200, "application/pdf", []byte(testPDF), "Content-Disposition", "attachment; filename=report.pdf")
		}),
		Download: func(_ context.Context, d Download) error {
			data, err := io.ReadAll(d.Body)
			delivered <- string(data)
			return err
		},
	})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(t.Context(), "https://docs.test/report.pdf"); !errors.Is(err, ErrDownload) {
		t.Fatal(err)
	}
	if got := <-delivered; got != testPDF {
		t.Fatal("attachment bytes changed")
	}
}

func TestPDFObjects(t *testing.T) {
	b := New(Options{Transport: siteFunc(func(r *http.Request) *http.Response {
		switch r.URL.Path {
		case "/":
			return siteResponse(r, 200, "text/html", []byte(`<!doctype html><style>body{margin:0}object,embed{display:block;width:420px;height:220px}</style>
				<object type="application/pdf" id="o" data="/report"></object>
				<embed src="/report.pdf?inline=1" id="e">
				<embed src="/bad" type="application/pdf">
				<embed src="javascript:parent.executed=1" type="application/pdf">`))
		case "/bad":
			return siteResponse(r, 200, "text/html", []byte(`<script>parent.executed=1</script>`))
		case "/report", "/report.pdf":
			if dest := r.Header.Get("Sec-Fetch-Dest"); dest != "object" && dest != "embed" {
				t.Errorf("duplicate or unexpected request %s for %s", dest, r.URL)
			}
			return siteResponse(r, 200, "application/pdf", []byte(testPDF))
		}
		t.Errorf("unexpected request %s", r.URL)
		return siteResponse(r, 404, "", nil)
	})})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(t.Context(), "https://docs.test/"); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{
		{`document.getElementById("o").contentDocument.contentType`, "application/pdf"},
		{`frames[1].document.querySelector('[data-page="2"]').textContent`, "Page two"},
		{`typeof window.executed`, "undefined"},
	})
	img, err := p.ScreenshotImage(t.Context(), ScreenshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, y := range []int{50, 270} {
		if c := img.RGBAAt(200, y); c != (color.RGBA{255, 0, 0, 255}) {
			t.Errorf("expected red ink at y=%d, got %v", y, c)
		}
	}
	if got := eval(t, p, `let o=document.getElementById("o");o.removeAttribute("data");o.contentDocument===null`); got != "true" {
		t.Fatal(got)
	}
	eval(t, p, `document.getElementById("o").data="/report"`)
	waitEval(t, p, `document.getElementById("o").contentDocument?.contentType`, "application/pdf")
}

func TestPDFObjectPolicy(t *testing.T) {
	b := New(Options{Transport: siteFunc(func(r *http.Request) *http.Response {
		if r.URL.Path != "/" {
			t.Errorf("blocked object requested %v", r.URL)
		}
		return siteResponse(r, 200, "text/html", []byte(`<object type="application/pdf" data="/blocked"></object><embed src="/blocked.pdf">`), "Content-Security-Policy", "object-src 'none'")
	})})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(t.Context(), "https://docs.test/"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.ScreenshotImage(t.Context(), ScreenshotOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestSetPDF(t *testing.T) {
	_, p := newTestPage(t)
	data := []byte(testPDF)
	if err := p.SetPDF(t.Context(), data); err != nil {
		t.Fatal(err)
	}
	clear(data) // the caller may reuse the buffer before an image is painted
	img, err := p.ScreenshotImage(t.Context(), ScreenshotOptions{Selector: `[data-page="2"]`})
	if err != nil || img.RGBAAt(200, 200) != (color.RGBA{0, 128, 255, 255}) {
		t.Fatalf("failed to paint previously supplied image: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := p.SetPDF(ctx, []byte("%PDF-")); !errors.Is(err, context.Canceled) {
		t.Fatalf("loading a canceled document: %v", err)
	}
	if got := eval(t, p, `document.contentType+' '+location.href+' '+document.title`); got != "application/pdf about:blank Report <img src=x>" {
		t.Fatal(got)
	}
	if err := p.SetContent(t.Context(), "%PDF-1.0 <title>plain HTML</title>"); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `document.contentType+' '+document.title`); got != "text/html plain HTML" {
		t.Fatal(got)
	}
}
