package browser

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	officeNS   = `xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" `
	officeRels = `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`
	relType    = `http://schemas.openxmlformats.org/officeDocument/2006/relationships/`
	docxType   = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	pptxType   = "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	xlsxType   = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
)

func officeZip(t testing.TB, main, mainType string, parts map[string]string) []byte {
	t.Helper()
	parts["[Content_Types].xml"] = `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/><Default Extension="png" ContentType="image/png"/><Override PartName="/` + main + `" ContentType="` + mainType + `.main+xml"/></Types>`
	parts["_rels/.rels"] = officeRels + `<Relationship Id="m" Type="` + relType + `officeDocument" Target="` + main + `"/></Relationships>`
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, s := range parts {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(w, s)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// testDocx has a page of 400 by 400 px with a header, a page break, a link
// and a script nobody runs.
func testDocx(t testing.TB) []byte {
	p := func(s string) string { return `<w:p><w:r><w:t>` + s + `</w:t></w:r></w:p>` }
	return officeZip(t, "word/document.xml", docxType, map[string]string{
		"word/document.xml": `<w:document ` + officeNS + `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` +
			p("First page") + p("&lt;script&gt;bad&lt;/script&gt;") +
			`<w:p><w:hyperlink r:id="l"><w:r><w:t>Example</w:t></w:r></w:hyperlink></w:p>` +
			`<w:p><w:r><w:br w:type="page"/></w:r></w:p>` + p("Second page") +
			`<w:sectPr><w:headerReference w:type="default" r:id="h"/><w:pgSz w:w="6000" w:h="6000"/><w:pgMar w:top="900" w:bottom="900" w:left="900" w:right="900" w:header="300" w:footer="300"/></w:sectPr></w:body></w:document>`,
		"word/header1.xml": `<w:hdr xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:p><w:r><w:t xml:space="preserve">Page </w:t></w:r><w:fldSimple w:instr=" PAGE "><w:r><w:t>9</w:t></w:r></w:fldSimple><w:r><w:t xml:space="preserve"> of </w:t></w:r><w:fldSimple w:instr=" NUMPAGES "><w:r><w:t>9</w:t></w:r></w:fldSimple></w:p></w:hdr>`,
		"word/_rels/document.xml.rels": officeRels + `<Relationship Id="h" Type="` + relType + `header" Target="header1.xml"/>` +
			`<Relationship Id="l" Type="` + relType + `hyperlink" Target="https://example.org/" TargetMode="External"/></Relationships>`,
	})
}

// testPptx has slides of 400 by 300 px; each has a red box, and the picture
// of one blue pixel at 200,100, 100 by 100.
func testPptx(t testing.TB, slides int) []byte {
	blue := image.NewRGBA(image.Rect(0, 0, 1, 1))
	blue.Set(0, 0, color.RGBA{0, 128, 255, 255})
	var pic bytes.Buffer
	if err := png.Encode(&pic, blue); err != nil {
		t.Fatal(err)
	}
	const ns = `xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" ` + officeNS
	parts := map[string]string{"ppt/media/a.png": pic.String()}
	ids, rels := "", ""
	box := func(x, y, w, h int) string {
		return fmt.Sprintf(`<a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom>`, x*9525, y*9525, w*9525, h*9525)
	}
	for i := 1; i <= slides; i++ {
		ids += fmt.Sprintf(`<p:sldId id="%d" r:id="s%d"/>`, 255+i, i)
		rels += fmt.Sprintf(`<Relationship Id="s%d" Type="%sslide" Target="slides/slide%d.xml"/>`, i, relType, i)
		parts[fmt.Sprintf("ppt/slides/slide%d.xml", i)] = `<p:sld ` + ns + `><p:cSld><p:spTree><p:nvGrpSpPr/><p:grpSpPr/>` +
			`<p:sp><p:nvSpPr><p:cNvPr id="2" name="Box"/></p:nvSpPr><p:spPr>` + box(20, 20, 150, 60) + `<a:solidFill><a:srgbClr val="FF0000"/></a:solidFill></p:spPr><p:txBody><a:bodyPr/><a:p><a:r><a:t>Slide ` + fmt.Sprint(i) + `</a:t></a:r></a:p></p:txBody></p:sp>` +
			`<p:pic><p:nvPicPr><p:cNvPr id="3" name="Pic" descr="A blue square"/></p:nvPicPr><p:blipFill><a:blip r:embed="i"/><a:stretch><a:fillRect/></a:stretch></p:blipFill><p:spPr>` + box(200, 100, 100, 100) + `</p:spPr></p:pic></p:spTree></p:cSld></p:sld>`
		parts[fmt.Sprintf("ppt/slides/_rels/slide%d.xml.rels", i)] = officeRels + `<Relationship Id="i" Type="` + relType + `image" Target="../media/a.png"/></Relationships>`
	}
	parts["ppt/presentation.xml"] = `<p:presentation ` + ns + `><p:sldIdLst>` + ids + `</p:sldIdLst><p:sldSz cx="3810000" cy="2857500"/></p:presentation>`
	parts["ppt/_rels/presentation.xml.rels"] = officeRels + rels + `</Relationships>`
	return officeZip(t, "ppt/presentation.xml", pptxType, parts)
}

func testXlsx(t testing.TB) []byte {
	const ns = `xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" `
	return officeZip(t, "xl/workbook.xml", xlsxType, map[string]string{
		"xl/workbook.xml":            `<workbook ` + ns + officeNS + `><sheets><sheet name="Prices" sheetId="1" r:id="a"/><sheet name="Notes" sheetId="2" r:id="b"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": officeRels + `<Relationship Id="a" Type="` + relType + `worksheet" Target="worksheets/sheet1.xml"/><Relationship Id="b" Type="` + relType + `worksheet" Target="worksheets/sheet2.xml"/><Relationship Id="s" Type="` + relType + `styles" Target="styles.xml"/></Relationships>`,
		"xl/styles.xml":              `<styleSheet ` + ns + `><fonts><font/></fonts><fills><fill/></fills><borders><border/></borders><cellXfs><xf/><xf numFmtId="4" applyNumberFormat="1"/></cellXfs></styleSheet>`,
		"xl/worksheets/sheet1.xml":   `<worksheet ` + ns + `><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>Apples</t></is></c><c r="B1" s="1"><v>1234.5</v></c></row><row r="2"><c r="B2" t="b"><v>1</v></c></row></sheetData></worksheet>`,
		"xl/worksheets/sheet2.xml":   `<worksheet ` + ns + `><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>Second sheet</t></is></c></row></sheetData></worksheet>`,
	})
}

func officePage(t *testing.T, data []byte, contentType string, headers ...string) *Page {
	t.Helper()
	b := New(Options{Transport: siteFunc(func(r *http.Request) *http.Response {
		if r.URL.Path != "/file" && !strings.HasPrefix(r.URL.Path, "/file.") {
			t.Errorf("unexpected request %v", r.URL)
		}
		return siteResponse(r, 200, contentType, data, headers...)
	})})
	t.Cleanup(func() { b.Close() })
	return b.NewPage()
}

func TestOfficeText(t *testing.T) {
	p := officePage(t, testDocx(t), docxType, "Content-Security-Policy", "default-src 'none'")
	p.SetViewport(500, 400)
	if err := p.Navigate(t.Context(), "https://docs.test/file"); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{
		{`document.contentType`, docxType},
		{`document.querySelectorAll('script').length`, "0"},
		{`document.querySelectorAll('[data-page]').length`, "2"},
		{`document.body.textContent.includes('<script>bad</script>')`, "true"},
		{`document.body.textContent.includes('Page 1 of 2') && document.body.textContent.includes('Page 2 of 2')`, "true"},
		{`document.querySelector('a').href`, "https://example.org/"},
		{`Math.round(document.querySelector('[data-page]').getBoundingClientRect().width)`, "400"},
		// the text after the page break is on the second sheet
		{`(()=>{const w=document.createTreeWalker(document.body,4);let n;while((n=w.nextNode())&&n.data!=='Second page');
			const r=document.createRange();r.selectNode(n);const a=r.getBoundingClientRect(),b=document.querySelector('[data-page="2"]').getBoundingClientRect();
			return a.top>=b.top+59&&a.top<b.top+80&&a.left>=b.left+59})()`, "true"},
	})
	if err := p.Navigate(t.Context(), "https://docs.test/file#page=2"); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `scrollY>300`); got != "true" {
		t.Errorf("#page=2 did not scroll: %v", eval(t, p, `scrollY+' of '+document.documentElement.scrollHeight`))
	}
	// pages shrink with the window and keep their breaks
	p.SetViewport(250, 400)
	if got := eval(t, p, `[document.querySelectorAll('[data-page]').length,Math.round(document.querySelector('[data-page]').getBoundingClientRect().width)].join()`); got != "2,240" {
		t.Errorf("narrow window: %s", got)
	}
}

func TestOfficeSlides(t *testing.T) {
	p := officePage(t, testPptx(t, 2), pptxType, "Content-Security-Policy", "default-src 'none'")
	p.SetViewport(500, 700)
	if err := p.Navigate(t.Context(), "https://docs.test/file"); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{
		{`document.querySelectorAll('section').length`, "2"},
		{`document.querySelector('section').offsetWidth+' '+document.querySelector('section').offsetHeight`, "400 300"},
		{`document.querySelector('section').textContent.trim()`, "Slide 1"},
		{`document.querySelector('img').alt`, "A blue square"},
	})
	for _, scale := range []float64{1, 2} {
		img, err := p.ScreenshotImage(t.Context(), ScreenshotOptions{Selector: `[data-page="2"]`, Scale: scale})
		if err != nil {
			t.Fatal(err)
		}
		for pt, want := range map[[2]int]color.RGBA{{160, 70}: {255, 0, 0, 255}, {250, 150}: {0, 128, 255, 255}, {350, 250}: {255, 255, 255, 255}} {
			if got := img.RGBAAt(int(float64(pt[0])*scale), int(float64(pt[1])*scale)); got != want {
				t.Errorf("scale %v at %v: %v, want %v", scale, pt, got, want)
			}
		}
	}
}

func TestOfficeLoadsVisibleSlides(t *testing.T) {
	p := officePage(t, testPptx(t, 30), pptxType)
	p.SetViewport(500, 400)
	if err := p.Navigate(t.Context(), "https://docs.test/file"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.ScreenshotImage(t.Context(), ScreenshotOptions{}); err != nil {
		t.Fatal(err)
	}
	n := 0
	if err := p.Do(func(c *Context) {
		for i := 1; i <= 30; i++ {
			if strings.Contains(textContent(docBody(c.doc)), fmt.Sprintf("Slide %d", i)) {
				n++
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	if n == 0 || n > 10 {
		t.Errorf("%d of 30 slides loaded for the first screen", n)
	}
	if got := eval(t, p, `document.body.textContent.includes('Slide 30')`); got != "true" {
		t.Error("a script does not see all slides")
	}
}

func TestOfficeSheets(t *testing.T) {
	_, p := newTestPage(t)
	if err := p.SetOffice(t.Context(), testXlsx(t)); err != nil {
		t.Fatal(err)
	}
	expectEval(t, p, [][2]string{
		{`document.contentType`, xlsxType},
		{`document.querySelectorAll('section').length`, "2"},
		{`Array.from(document.querySelectorAll('nav a')).map(a=>a.textContent+a.getAttribute('href')).join()`, "Prices#page=1,Notes#page=2"},
		{`Array.from(document.querySelector('section').querySelectorAll('td')).map(c=>c.textContent).join('|')`, "Apples|1,234.50||TRUE"},
		{`document.querySelectorAll('section')[1].textContent.includes('Second sheet')`, "true"},
	})
}

func TestOfficeContentTypes(t *testing.T) {
	data := testDocx(t)
	for _, c := range []struct{ name, typ, disposition string }{
		{"file", docxType, `inline; filename="a.docx"`},
		{"file.docx", "application/octet-stream", ""},
		{"file.docx", "application/zip", ""},
	} {
		p := officePage(t, data, c.typ, "Content-Disposition", c.disposition)
		if err := p.Navigate(t.Context(), "https://docs.test/"+c.name); err != nil {
			t.Errorf("%v: %v", c, err)
		} else if got := eval(t, p, `document.body.textContent.includes('First page')`); got != "true" {
			t.Errorf("%v: not shown", c)
		}
	}
	// other archives and attachments are downloads
	for _, c := range []struct{ name, typ, disposition string }{
		{"file.zip", "application/zip", ""},
		{"file.docx", docxType, "attachment"},
	} {
		saved := make(chan []byte, 1)
		b := New(Options{
			Transport: siteFunc(func(r *http.Request) *http.Response {
				return siteResponse(r, 200, c.typ, data, "Content-Disposition", c.disposition)
			}),
			Download: func(_ context.Context, d Download) error {
				got, err := io.ReadAll(d.Body)
				saved <- got
				return err
			},
		})
		if err := b.NewPage().Navigate(t.Context(), "https://docs.test/"+c.name); !errors.Is(err, ErrDownload) {
			t.Errorf("%v: %v, want a download", c, err)
		} else if !bytes.Equal(<-saved, data) {
			t.Errorf("%v: bytes changed", c)
		}
		b.Close()
	}
}

func TestOfficeLocalAndUnreadable(t *testing.T) {
	name := filepath.Join(t.TempDir(), "report #1.docx")
	if err := os.WriteFile(name, testDocx(t), 0o600); err != nil {
		t.Fatal(err)
	}
	b := New(Options{AllowFileURLs: true})
	defer b.Close()
	p := b.NewPage()
	if err := p.Navigate(t.Context(), "file://"+strings.ReplaceAll(strings.ReplaceAll(filepath.ToSlash(name), " ", "%20"), "#", "%23")+"#page=2"); err != nil {
		t.Fatal(err)
	}
	if got := eval(t, p, `document.title+' '+document.querySelectorAll('[data-page]').length`); got != "report #1.docx 2" {
		t.Errorf("local file: %s", got)
	}
	for name, data := range map[string]string{
		"text": "hello", "legacy": "\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1" + strings.Repeat("\x00", 1024), "cut": string(testDocx(t)[:200]),
	} {
		if err := p.SetOffice(t.Context(), []byte(data)); err != nil {
			t.Errorf("%s: %v", name, err)
		} else if got := eval(t, p, `document.querySelectorAll('[data-page]').length+' '+(document.body.textContent.trim().length>20)`); got != "0 true" {
			t.Errorf("%s: no message (%s)", name, got)
		}
	}
}
